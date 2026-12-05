package resilops

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const StateKey = "state.json"

type RestartObservation struct {
	Count      int32
	Timestamps []time.Time
}

type ControllerState struct {
	Cooldowns           map[string]time.Time
	RestartObservations map[string]RestartObservation
}

type serializedState struct {
	Cooldowns           map[string]float64 `json:"cooldowns"`
	RestartObservations map[string]struct {
		Count      int32     `json:"count"`
		Timestamps []float64 `json:"timestamps"`
	} `json:"restart_observations"`
}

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
		if t, ok := timeFromSeconds(timestamp); ok {
			state.Cooldowns[uid] = t
		}
	}
	for key, record := range saved.RestartObservations {
		if record.Count < 0 {
			continue
		}
		observation := RestartObservation{Count: record.Count}
		for _, timestamp := range record.Timestamps {
			if t, ok := timeFromSeconds(timestamp); ok {
				observation.Timestamps = append(observation.Timestamps, t)
			}
		}
		state.RestartObservations[key] = observation
	}
	return state, nil
}

func FormatControllerState(state ControllerState) (map[string]string, error) {
	saved := serializedState{
		Cooldowns: make(map[string]float64, len(state.Cooldowns)),
		RestartObservations: make(map[string]struct {
			Count      int32     `json:"count"`
			Timestamps []float64 `json:"timestamps"`
		}, len(state.RestartObservations)),
	}
	for uid, timestamp := range state.Cooldowns {
		saved.Cooldowns[uid] = seconds(timestamp)
	}
	for key, record := range state.RestartObservations {
		timestamps := make([]float64, 0, len(record.Timestamps))
		for _, timestamp := range record.Timestamps {
			timestamps = append(timestamps, seconds(timestamp))
		}
		saved.RestartObservations[key] = struct {
			Count      int32     `json:"count"`
			Timestamps []float64 `json:"timestamps"`
		}{Count: record.Count, Timestamps: timestamps}
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return nil, fmt.Errorf("encode persisted controller state: %w", err)
	}
	return map[string]string{StateKey: string(raw)}, nil
}

func PruneControllerState(state ControllerState, now time.Time, cooldown, window time.Duration) ControllerState {
	pruned := EmptyState()
	for uid, timestamp := range state.Cooldowns {
		if now.Sub(timestamp) < cooldown {
			pruned.Cooldowns[uid] = timestamp
		}
	}
	cutoff := now.Add(-window)
	for key, record := range state.RestartObservations {
		record.Timestamps = pruneTimestamps(record.Timestamps, cutoff)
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
		if !exists {
			state.RestartObservations[key] = RestartObservation{Count: status.RestartCount}
			changed = true
			continue
		}
		switch {
		case status.RestartCount < record.Count:
			record.Count = status.RestartCount
			record.Timestamps = nil
			changed = true
		case status.RestartCount > record.Count:
			delta := int64(status.RestartCount) - int64(record.Count)
			record.Count = status.RestartCount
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
		record.Timestamps = pruneTimestamps(record.Timestamps, cutoff)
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

func pruneTimestamps(timestamps []time.Time, cutoff time.Time) []time.Time {
	fresh := make([]time.Time, 0, len(timestamps))
	for _, timestamp := range timestamps {
		if timestamp.After(cutoff) {
			fresh = append(fresh, timestamp)
		}
	}
	return fresh
}

func seconds(timestamp time.Time) float64 {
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
		if now.Sub(t) < cooldown {
			fresh[uid] = t
		}
	}
	return fresh
}

// FormatState preserves the earlier flat cooldown format for migration tests.
func FormatState(state map[string]time.Time) map[string]string {
	data := make(map[string]string, len(state))
	for uid, t := range state {
		data[uid] = strconv.FormatFloat(seconds(t), 'f', 3, 64)
	}
	return data
}
