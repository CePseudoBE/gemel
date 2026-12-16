package postgres

import (
	"math"
	"testing"
	"time"
)

func TestPartitionOf(t *testing.T) {
	tests := []struct {
		name     string
		at       time.Time
		want     string
		from, to string
	}{
		{name: "first week", at: firstWeek, want: "history_20200106", from: "1578268800000000000", to: "1578873600000000000"},
		{name: "end of first week", at: firstWeek.Add(week - 1), want: "history_20200106", from: "1578268800000000000", to: "1578873600000000000"},
		{name: "second week", at: firstWeek.Add(week), want: "history_20200113", from: "1578873600000000000", to: "1579478400000000000"},
		{name: "just before the first week", at: firstWeek.Add(-1), want: "history_before_2020", from: "MINVALUE", to: "1578268800000000000"},
		{name: "earliest time", at: time.Unix(0, math.MinInt64), want: "history_before_2020", from: "MINVALUE", to: "1578268800000000000"},
		{name: "latest time", at: time.Unix(0, math.MaxInt64), want: "history_22620407", from: "9222940800000000000", to: "MAXVALUE"},
		{name: "other time zone", at: firstWeek.Add(week).In(time.FixedZone("", -5*3600)), want: "history_20200113", from: "1578873600000000000", to: "1579478400000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, from, to := partitionOf(tt.at)
			if name != tt.want || from != tt.from || to != tt.to {
				t.Errorf("partitionOf() = %s [%s, %s), want %s [%s, %s)", name, from, to, tt.want, tt.from, tt.to)
			}
		})
	}
}
