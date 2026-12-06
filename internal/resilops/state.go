package resilops

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// StateKey is the ConfigMap data key for serialized controller state.
const StateKey = "state.json"

const persistedTimestampTolerance = time.Millisecond

// RestartObservation tracks a container's restart count and recent increases.
type RestartObservation struct {
	Count        int32
	Timestamps   []time.Time
	LastObserved time.Time
}

// ControllerState contains persisted cooldowns and restart observations.
type ControllerState struct {
	Cooldowns           map[string]time.Time
	RestartObservations map[string]RestartObservation
}

type serializedRestartObservation struct {
	Count        int32     `json:"count"`
	Timestamps   []float64 `json:"timestamps"`
	LastObserved float64   `json:"last_observed,omitempty"`
}

type serializedState struct {
	Cooldowns           map[string]float64                      `json:"cooldowns"`
	RestartObservations map[string]serializedRestartObservation `json:"restart_observations"`
}

// EmptyState returns controller state with initialized maps.
func EmptyState() ControllerState {
	return ControllerState{
		Cooldowns:           map[string]time.Time{},
		RestartObservations: map[string]RestartObservation{},
	}
}

// ParseControllerState reads the current JSON format and the earlier flat
// cooldown format used by the Go implementation.
func ParseControllerState(data map[string]string) (ControllerState, error) {
	state := EmptyState()
	raw, ok := data[StateKey]
	if !ok {
		state.Cooldowns = ParseState(data)
		return state, nil
	}

	var saved serializedState
	if err := json.Unmarshal([]byte(raw), &saved); err != nil {
		return ControllerState{}, fmt.Errorf("decode persisted controller state: %w", err)
	}
	for uid, timestamp := range saved.Cooldowns {
		t, ok := timeFromSeconds(timestamp)
		if !ok {
			return ControllerState{}, fmt.Errorf("decode persisted cooldown for %q: invalid timestamp", uid)
		}
		state.Cooldowns[uid] = t
	}
	for key, record := range saved.RestartObservations {
		if record.Count < 0 {
			return ControllerState{}, fmt.Errorf("decode persisted restart observation for %q: negative restart count", key)
		}
		observation := RestartObservation{Count: record.Count}
		if record.LastObserved != 0 {
			t, ok := timeFromSeconds(record.LastObserved)
			if !ok {
				return ControllerState{}, fmt.Errorf("decode persisted restart observation for %q: invalid last-observed timestamp", key)
			}
			observation.LastObserved = t
		}
		for _, timestamp := range record.Timestamps {
			t, ok := timeFromSeconds(timestamp)
			if !ok {
				return ControllerState{}, fmt.Errorf("decode persisted restart observation for %q: invalid restart timestamp", key)
			}
			observation.Timestamps = append(observation.Timestamps, t)
		}
		state.RestartObservations[key] = observation
	}
	return state, nil
}

// FormatControllerState serializes controller state for ConfigMap storage.
func FormatControllerState(state ControllerState) (map[string]string, error) {
	saved := serializedState{
		Cooldowns:           make(map[string]float64, len(state.Cooldowns)),
		RestartObservations: make(map[string]serializedRestartObservation, len(state.RestartObservations)),
	}
	for uid, timestamp := range state.Cooldowns {
		saved.Cooldowns[uid] = seconds(timestamp)
	}
	for key, record := range state.RestartObservations {
		timestamps := make([]float64, 0, len(record.Timestamps))
		for _, timestamp := range record.Timestamps {
			timestamps = append(timestamps, seconds(timestamp))
		}
		lastObserved := float64(0)
		if !record.LastObserved.IsZero() {
			lastObserved = seconds(record.LastObserved)
		}
		saved.RestartObservations[key] = serializedRestartObservation{
			Count:        record.Count,
			Timestamps:   timestamps,
			LastObserved: lastObserved,
		}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return nil, fmt.Errorf("encode persisted controller state: %w", err)
	}
	return map[string]string{StateKey: string(raw)}, nil
}

// PruneControllerState returns state without expired cooldowns or observations.
func PruneControllerState(state ControllerState, now time.Time, cooldown, window time.Duration) ControllerState {
	pruned := EmptyState()
	for uid, timestamp := range state.Cooldowns {
		age := now.Sub(timestamp)
		if age >= -persistedTimestampTolerance && age < cooldown {
			pruned.Cooldowns[uid] = timestamp
		}
	}
	cutoff := now.Add(-window)
	for key, record := range state.RestartObservations {
		if record.LastObserved.IsZero() {
			for _, timestamp := range record.Timestamps {
				if timestamp.After(record.LastObserved) {
					record.LastObserved = timestamp
				}
			}
		}
		if record.LastObserved.IsZero() || record.LastObserved.After(now.Add(persistedTimestampTolerance)) ||
			now.Sub(record.LastObserved) >= window {
			continue
		}
		record.Timestamps = pruneTimestamps(record.Timestamps, cutoff, now)
		pruned.RestartObservations[key] = record
	}
	return pruned
}

// ObserveRestarts counts only increases observed after a pod's initial
// baseline, and expires observations outside the rolling window.
func ObserveRestarts(state *ControllerState, podKey string, statuses []corev1.ContainerStatus, now time.Time, window time.Duration, threshold int32) (map[string]int, bool) {
	recent := map[string]int{}
	if podKey == "" {
		return recent, false
	}
	if state.RestartObservations == nil {
		state.RestartObservations = map[string]RestartObservation{}
	}
	changed := false
	cutoff := now.Add(-window)
	for _, status := range statuses {
		key := podKey + "." + status.Name
		record, exists := state.RestartObservations[key]
		if !exists || record.LastObserved.IsZero() ||
			record.LastObserved.After(now.Add(persistedTimestampTolerance)) ||
			now.Sub(record.LastObserved) >= window {
			state.RestartObservations[key] = RestartObservation{
				Count:        status.RestartCount,
				LastObserved: now,
			}
			changed = true
			recent[status.Name] = 0
			continue
		}
		switch {
		case status.RestartCount < record.Count:
			record.Count = status.RestartCount
			record.Timestamps = nil
			record.LastObserved = now
			changed = true
		case status.RestartCount > record.Count:
			delta := int64(status.RestartCount) - int64(record.Count)
			record.Count = status.RestartCount
			record.LastObserved = now
			capCount := int64(threshold) + 1
			if delta > capCount {
				delta = capCount
			}
			for i := int64(0); i < delta; i++ {
				record.Timestamps = append(record.Timestamps, now)
			}
			changed = true
		}
		oldLength := len(record.Timestamps)
		record.Timestamps = pruneTimestamps(record.Timestamps, cutoff, now)
		if len(record.Timestamps) != oldLength {
			changed = true
		}
		if excess := int64(len(record.Timestamps)) - (int64(threshold) + 1); excess > 0 {
			record.Timestamps = record.Timestamps[int(excess):]
			changed = true
		}
		state.RestartObservations[key] = record
		recent[status.Name] = len(record.Timestamps)
	}
	return recent, changed
}

func pruneTimestamps(timestamps []time.Time, cutoff, now time.Time) []time.Time {
	fresh := make([]time.Time, 0, len(timestamps))
	for _, timestamp := range timestamps {
		if timestamp.After(cutoff) && !timestamp.After(now.Add(persistedTimestampTolerance)) {
			fresh = append(fresh, timestamp)
		}
	}
	return fresh
}

func seconds(timestamp time.Time) float64 {
	if timestamp.IsZero() {
		return 0
	}
	return float64(timestamp.Unix()) + float64(timestamp.Nanosecond())/1e9
}

func timeFromSeconds(value float64) (time.Time, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1e10 {
		return time.Time{}, false
	}
	whole, fraction := math.Modf(value)
	nanoseconds := int64(math.Round(fraction * 1e9))
	if nanoseconds == 1e9 {
		whole++
		nanoseconds = 0
	}
	return time.Unix(int64(whole), nanoseconds), true
}

// ParseState turns ConfigMap data (owner UID -> unix seconds as text) into
// owner UID -> time. Values that are not sensible numbers are skipped.
func ParseState(data map[string]string) map[string]time.Time {
	state := map[string]time.Time{}
	for uid, raw := range data {
		secs, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 || secs > 1e10 {
			continue
		}
		if timestamp, ok := timeFromSeconds(secs); ok {
			state[uid] = timestamp
		}
	}
	return state
}

// PruneState returns a new map with only the entries whose cooldown has not
// expired yet.
func PruneState(state map[string]time.Time, now time.Time, cooldown time.Duration) map[string]time.Time {
	fresh := make(map[string]time.Time, len(state))
	for uid, t := range state {
		age := now.Sub(t)
		if age >= -persistedTimestampTolerance && age < cooldown {
			fresh[uid] = t
		}
	}
	return fresh
}

// FormatState encodes cooldowns in the earlier flat format for migration compatibility.
func FormatState(state map[string]time.Time) map[string]string {
	data := make(map[string]string, len(state))
	for uid, t := range state {
		data[uid] = strconv.FormatFloat(seconds(t), 'f', 3, 64)
	}
	return data
}
