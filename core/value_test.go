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
