package core

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestThresholdCheck(t *testing.T) {
	low, high := 10.0, 20.0
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	room := EntityID{typ: "Room", local: "1"}
	tests := []struct {
		name         string
		threshold    Threshold
		property     string
		value        Value
		want, wantOK bool
	}{
		{"over the limit", Threshold{Above: &high}, "co2", NumberValue(20.1), true, true},
		{"at the limit", Threshold{Above: &high}, "co2", NumberValue(20), false, true},
		{"under the limit", Threshold{Below: &low}, "co2", NumberValue(9.9), true, true},
		{"in range", Threshold{Below: &low, Above: &high}, "co2", NumberValue(15), false, true},
		{"over the range", Threshold{Below: &low, Above: &high}, "co2", NumberValue(21), true, true},
		{"same type", Threshold{Above: &high, Type: "Room"}, "co2", NumberValue(21), true, true},
		{"other type", Threshold{Above: &high, Type: "Floor"}, "co2", NumberValue(21), false, false},
		{"other property", Threshold{Above: &high}, "temperature", NumberValue(21), false, false},
		{"text", Threshold{Above: &high}, "co2", TextValue("21"), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.threshold.Name, tt.threshold.Property = "co2Alert", "co2"
			got, ok := tt.threshold.Check(Change{EntityID: room, Name: tt.property, Property: Property{Value: tt.value, ObservedAt: at}})
			if ok != tt.wantOK {
				t.Fatalf("Check() ok = %v, want %v", ok, tt.wantOK)
			}
			want := Change{EntityID: room, Name: "co2Alert", Property: Property{Value: BoolValue(tt.want), ObservedAt: at}}
			if ok && got != want {
				t.Errorf("Check() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestValidateThreshold(t *testing.T) {
	low, high, nan := 10.0, 20.0, math.NaN()
	valid := Threshold{Name: "co2Alert", Property: "co2", Type: "Room", Below: &low, Above: &high}
	if err := ValidateThreshold(valid); err != nil {
		t.Fatalf("ValidateThreshold() error = %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*Threshold)
	}{
		{"no name", func(t *Threshold) { t.Name = "" }},
		{"reserved name", func(t *Threshold) { t.Name = "type" }},
		{"no property", func(t *Threshold) { t.Property = "" }},
		{"writes what it watches", func(t *Threshold) { t.Name = t.Property }},
		{"type with a colon", func(t *Threshold) { t.Type = "Room:1" }},
		{"type with a space", func(t *Threshold) { t.Type = "A room" }},
		{"no limit", func(t *Threshold) { t.Above, t.Below = nil, nil }},
		{"limit not a number", func(t *Threshold) { t.Above = &nan }},
		{"limits the wrong way round", func(t *Threshold) { t.Above, t.Below = &low, &high }},
		{"empty range", func(t *Threshold) { t.Below = &high }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			threshold := valid
			tt.mutate(&threshold)
			if err := ValidateThreshold(threshold); !errors.Is(err, ErrInvalidThreshold) {
				t.Errorf("ValidateThreshold() error = %v, want ErrInvalidThreshold", err)
			}
		})
	}
}
