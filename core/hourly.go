package core

import "time"

// Hour returns the start of the UTC hour that holds t.
func Hour(t time.Time) time.Time {
	return t.UTC().Truncate(time.Hour)
}

// HourlyBucket rolls up the numeric readings of one property within one UTC hour.
type HourlyBucket struct {
	Hour  time.Time
	Avg   float64
	Min   float64
	Max   float64
	Count int
}

// Add returns a copy of b that includes v; v must be finite and observed within b.Hour, which ValidateEntity and Apply ensure.
func (b HourlyBucket) Add(v float64) HourlyBucket {
	if b.Count <= 0 {
		return HourlyBucket{Hour: b.Hour, Avg: v, Min: v, Max: v, Count: 1}
	}
	b.Count++
	// Buckets store a mean, not a sum, so the mean is updated incrementally.
	b.Avg += (v - b.Avg) / float64(b.Count)
	b.Min = min(b.Min, v)
	b.Max = max(b.Max, v)
	return b
}
