package core_test

import (
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestValueNumber(t *testing.T) {
	tests := []struct {
		name   string
		value  core.Value
		want   float64
		wantOK bool
	}{
		{name: "fractional", value: core.NumberValue(3.5), want: 3.5, wantOK: true},
		{name: "zero number", value: core.NumberValue(0), want: 0, wantOK: true},
		{name: "zero value", value: core.Value{}, want: 0, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.value.Number()
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Number() = (%v, %v), want (%v, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestValueKinds(t *testing.T) {
	tests := []struct {
		name       string
		value      core.Value
		wantNumber bool
		wantText   string
		wantTextOK bool
		wantBool   bool
		wantBoolOK bool
	}{
		{name: "text", value: core.TextValue("open"), wantText: "open", wantTextOK: true},
		{name: "empty text", value: core.TextValue(""), wantText: "", wantTextOK: true},
		{name: "true", value: core.BoolValue(true), wantBool: true, wantBoolOK: true},
		{name: "false", value: core.BoolValue(false), wantBool: false, wantBoolOK: true},
		{name: "number", value: core.NumberValue(1), wantNumber: true},
		{name: "zero value", value: core.Value{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := tt.value.Number(); ok != tt.wantNumber {
				t.Errorf("Number() ok = %v, want %v", ok, tt.wantNumber)
			}
			if got, ok := tt.value.Text(); got != tt.wantText || ok != tt.wantTextOK {
				t.Errorf("Text() = (%q, %v), want (%q, %v)", got, ok, tt.wantText, tt.wantTextOK)
			}
			if got, ok := tt.value.Bool(); got != tt.wantBool || ok != tt.wantBoolOK {
				t.Errorf("Bool() = (%v, %v), want (%v, %v)", got, ok, tt.wantBool, tt.wantBoolOK)
			}
		})
	}
}

func TestValueEquality(t *testing.T) {
	tests := []struct {
		name string
		a, b core.Value
		want bool
	}{
		{name: "same text", a: core.TextValue("a"), b: core.TextValue("a"), want: true},
		{name: "different text", a: core.TextValue("a"), b: core.TextValue("b"), want: false},
		{name: "empty text is not the zero value", a: core.TextValue(""), b: core.Value{}, want: false},
		{name: "false is not the zero value", a: core.BoolValue(false), b: core.Value{}, want: false},
		{name: "zero number is not false", a: core.NumberValue(0), b: core.BoolValue(false), want: false},
		{name: "zero number is not empty text", a: core.NumberValue(0), b: core.TextValue(""), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.a == tt.b; got != tt.want {
				t.Errorf("%v == %v is %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}
