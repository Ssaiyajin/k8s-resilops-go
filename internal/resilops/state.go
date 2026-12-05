package resilops

import (
	"math"
	"strconv"
	"time"
)

// ParseState turns ConfigMap data (owner UID -> unix seconds as text) into
// owner UID -> time. Values that are not sensible numbers are skipped.
func ParseState(data map[string]string) map[string]time.Time {
	state := map[string]time.Time{}
	for uid, raw := range data {
		secs, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 || secs > 1e10 {
			continue
		}
		state[uid] = time.Unix(0, int64(secs*1e9))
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

// FormatState is the reverse of ParseState. It writes unix seconds with three
// decimals, the same shape the Python version stores.
func FormatState(state map[string]time.Time) map[string]string {
	data := make(map[string]string, len(state))
	for uid, t := range state {
		data[uid] = strconv.FormatFloat(float64(t.UnixNano())/1e9, 'f', 3, 64)
	}
	return data
}
