package sqlite

import (
	"database/sql"
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestDecodeValue(t *testing.T) {
	text := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	tests := []struct {
		name    string
		number  sql.NullFloat64
		encoded sql.NullString
		want    core.Value
		wantErr bool
	}{
		{name: "number", number: sql.NullFloat64{Float64: 2.5, Valid: true}, want: core.NumberValue(2.5)},
		{name: "text", encoded: text(`"open"`), want: core.TextValue("open")},
		{name: "boolean", encoded: text(`false`), want: core.BoolValue(false)},
		{name: "both NULL", wantErr: true},
		{name: "corrupt JSON", encoded: text(`"open`), wantErr: true},
		{name: "JSON number", encoded: text(`3`), wantErr: true},
		{name: "JSON null", encoded: text(`null`), wantErr: true},
		{name: "JSON object", encoded: text(`{"a":1}`), wantErr: true},
		{name: "JSON array", encoded: text(`[1]`), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeValue(tt.number, tt.encoded)
			if (err != nil) != tt.wantErr {
				t.Fatalf("decodeValue() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("decodeValue() = %v, want %v", got, tt.want)
			}
		})
	}
}
