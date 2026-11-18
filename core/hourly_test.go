package core_test

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/CePseudoBE/gemel/core"
)

func TestHour(t *testing.T) {
	brussels := time.FixedZone("CET", 3600)
	tests := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{name: "inside an hour", in: time.Date(2026, 1, 1, 10, 59, 59, 999, time.UTC), want: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)},
		{name: "on the hour", in: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), want: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)},
		{name: "other zone", in: time.Date(2026, 1, 1, 11, 30, 0, 0, brussels), want: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)},
		{name: "before 1970", in: time.Date(1969, 12, 31, 23, 30, 0, 0, time.UTC), want: time.Date(1969, 12, 31, 23, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := core.Hour(tt.in)
			if !got.Equal(tt.want) || got.Location() != time.UTC {
				t.Errorf("Hour(%v) = %v, want %v in UTC", tt.in, got, tt.want)
			}
		})
	}
}

func TestHourlyBucketAdd(t *testing.T) {
	hour := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		values []float64
		want   core.HourlyBucket
	}{
		{name: "one value", values: []float64{4}, want: core.HourlyBucket{Hour: hour, Avg: 4, Min: 4, Max: 4, Count: 1}},
		{name: "three values", values: []float64{400, 600, 500}, want: core.HourlyBucket{Hour: hour, Avg: 500, Min: 400, Max: 600, Count: 3}},
		{name: "negative values", values: []float64{-2, -8}, want: core.HourlyBucket{Hour: hour, Avg: -5, Min: -8, Max: -2, Count: 2}},
		{name: "equal values", values: []float64{3, 3, 3}, want: core.HourlyBucket{Hour: hour, Avg: 3, Min: 3, Max: 3, Count: 3}},
		{name: "opposite float limits", values: []float64{-math.MaxFloat64, math.MaxFloat64}, want: core.HourlyBucket{Hour: hour, Avg: 0, Min: -math.MaxFloat64, Max: math.MaxFloat64, Count: 2}},
		{name: "float limit twice", values: []float64{math.MaxFloat64, math.MaxFloat64}, want: core.HourlyBucket{Hour: hour, Avg: math.MaxFloat64, Min: math.MaxFloat64, Max: math.MaxFloat64, Count: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := core.HourlyBucket{Hour: hour}
			for _, v := range tt.values {
				got = got.Add(v)
			}
			if !sameBucket(got, tt.want) {
				t.Errorf("bucket = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHourlyBucketOrderDoesNotMatter(t *testing.T) {
	hour := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	values := []float64{1e9, 1e-3, 21.5, -3.25, 22.75}
	var want core.HourlyBucket
	for order := range permutations(values) {
		got := core.HourlyBucket{Hour: hour}
		for _, v := range order {
			got = got.Add(v)
		}
		if want.Count == 0 {
			want = got
		}
		if !sameBucket(got, want) {
			t.Errorf("order %v gives %+v, want %+v", order, got, want)
		}
	}
}

func permutations(values []float64) func(yield func([]float64) bool) {
	return func(yield func([]float64) bool) {
		if len(values) <= 1 {
			yield(slices.Clone(values))
			return
		}
		for i := range values {
			rest := slices.Concat(values[:i], values[i+1:])
			for tail := range permutations(rest) {
				if !yield(append([]float64{values[i]}, tail...)) {
					return
				}
			}
		}
	}
}

func TestHourlyBucketAddResetsACorruptCount(t *testing.T) {
	hour := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	got := core.HourlyBucket{Hour: hour, Avg: 9, Min: 9, Max: 9, Count: -1}.Add(4)
	want := core.HourlyBucket{Hour: hour, Avg: 4, Min: 4, Max: 4, Count: 1}
	if !sameBucket(got, want) {
		t.Errorf("bucket = %+v, want %+v", got, want)
	}
}

func TestHourlyBucketAddDoesNotMutate(t *testing.T) {
	b := core.HourlyBucket{Hour: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}.Add(1)
	_ = b.Add(5)
	if b.Count != 1 || b.Max != 1 {
		t.Errorf("Add mutated its receiver: %+v", b)
	}
}

// sameBucket compares averages relatively, since a float64 at 1e8 cannot hold a 1e-9 difference.
func sameBucket(a, b core.HourlyBucket) bool {
	return a.Hour.Equal(b.Hour) && a.Count == b.Count && a.Min == b.Min && a.Max == b.Max && math.Abs(a.Avg-b.Avg) <= 1e-9*max(1, math.Abs(b.Avg))
}
