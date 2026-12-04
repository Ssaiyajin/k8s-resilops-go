package resilops

import (
	"testing"
	"time"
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
