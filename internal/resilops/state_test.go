package resilops

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestParseStateSkipsBadValues(t *testing.T) {
	got := ParseState(map[string]string{
		"good":     "1000.5",
		"text":     "oops",
		"empty":    "",
		"nan":      "NaN",
		"negative": "-5",
	})

	if len(got) != 1 {
		t.Fatalf("want 1 entry, got %v", got)
	}
	if want := time.Unix(1000, 500_000_000); !got["good"].Equal(want) {
		t.Errorf("got %v, want %v", got["good"], want)
	}
}

func TestParseStateAcceptsNil(t *testing.T) {
	if got := ParseState(nil); len(got) != 0 {
		t.Errorf("want an empty map, got %v", got)
	}
}

func TestPruneStateKeepsOnlyFreshEntries(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	state := map[string]time.Time{
		"fresh": now.Add(-1 * time.Minute),
		"old":   now.Add(-10 * time.Minute),
	}

	got := PruneState(state, now, 5*time.Minute)

	if len(got) != 1 || got["fresh"].IsZero() {
		t.Errorf("want only the fresh entry, got %v", got)
	}
	if len(state) != 2 {
		t.Error("PruneState must not change the map it was given")
	}
}

func TestFormatThenParseRoundTrip(t *testing.T) {
	want := time.Unix(1733145600, 123_000_000)

	got := ParseState(FormatState(map[string]time.Time{"a": want}))["a"]

	if diff := got.Sub(want); diff < -time.Millisecond || diff > time.Millisecond {
		t.Errorf("round trip drifted by %v", diff)
	}
}

func TestControllerStateRoundTrip(t *testing.T) {
	want := ControllerState{
		Cooldowns: map[string]time.Time{
			"deployment-1": time.Unix(1733145600, 123_000_000),
		},
		RestartObservations: map[string]RestartObservation{
			"pod-1.app": {
				Count:      6,
				Timestamps: []time.Time{time.Unix(1733145600, 123_000_000)},
			},
		},
	}
	data, err := FormatControllerState(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseControllerState(data)
	if err != nil {
		t.Fatal(err)
	}
	if diff := got.Cooldowns["deployment-1"].Sub(want.Cooldowns["deployment-1"]); diff < -time.Microsecond || diff > time.Microsecond {
		t.Errorf("cooldown did not round-trip: %v", got.Cooldowns)
	}
	gotObservation := got.RestartObservations["pod-1.app"]
	wantObservation := want.RestartObservations["pod-1.app"]
	if gotObservation.Count != 6 || len(gotObservation.Timestamps) != 1 {
		t.Errorf("restart observations did not round-trip: %v", got.RestartObservations)
	}
	if len(gotObservation.Timestamps) == 1 {
		if diff := gotObservation.Timestamps[0].Sub(wantObservation.Timestamps[0]); diff < -time.Microsecond || diff > time.Microsecond {
			t.Errorf("restart timestamp did not round-trip: %v", gotObservation.Timestamps)
		}
	}
}

func TestParseControllerStateReadsLegacyFlatCooldowns(t *testing.T) {
	got, err := ParseControllerState(map[string]string{"deployment-1": "1000.5"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Cooldowns["deployment-1"].Unix() != 1000 || len(got.RestartObservations) != 0 {
		t.Errorf("unexpected legacy state: %+v", got)
	}
}

func TestParseControllerStateRejectsMalformedJSON(t *testing.T) {
	if _, err := ParseControllerState(map[string]string{StateKey: "not-json"}); err == nil {
		t.Fatal("expected malformed persisted state to return an error")
	}
}

func TestObserveRestartsUsesBaselineAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	state := EmptyState()
	status := []corev1.ContainerStatus{{Name: "app", RestartCount: 6}}

	recent, changed := ObserveRestarts(&state, "pod-1", status, now, 10*time.Minute, 5)
	if !changed || recent["app"] != 0 {
		t.Fatalf("first observation must establish a zero-count baseline: %v %v", recent, changed)
	}

	status[0].RestartCount = 11
	recent, changed = ObserveRestarts(&state, "pod-1", status, now.Add(time.Second), 10*time.Minute, 5)
	if !changed || recent["app"] != 5 {
		t.Fatalf("expected 5 observed increases, got %v %v", recent, changed)
	}

	recent, _ = ObserveRestarts(&state, "pod-1", status, now.Add(10*time.Minute+time.Second), 10*time.Minute, 5)
	if recent["app"] != 0 {
		t.Errorf("observations outside the rolling window should expire, got %v", recent)
	}
}

func TestObserveRestartsResetClearsHistory(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	state := EmptyState()
	status := []corev1.ContainerStatus{{Name: "app", RestartCount: 0}}
	ObserveRestarts(&state, "pod-1", status, now, time.Minute, 5)

	status[0].RestartCount = 3
	ObserveRestarts(&state, "pod-1", status, now.Add(time.Second), time.Minute, 5)
	status[0].RestartCount = 0
	recent, changed := ObserveRestarts(&state, "pod-1", status, now.Add(2*time.Second), time.Minute, 5)
	if !changed || recent["app"] != 0 {
		t.Errorf("a reset restart count should clear its history, got %v %v", recent, changed)
	}
}
