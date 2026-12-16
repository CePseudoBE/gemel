package postgres

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/CePseudoBE/gemel/core"
)

var errNoValue = errors.New("no value")

// encodeValue splits v into the value_num and value_json columns, exactly one of which is set.
func encodeValue(v core.Value) (sql.NullFloat64, sql.NullString, error) {
	if n, ok := v.Number(); ok {
		return sql.NullFloat64{Float64: n, Valid: true}, sql.NullString{}, nil
	}
	if s, ok := v.Text(); ok {
		return encodeJSON(s)
	}
	if b, ok := v.Bool(); ok {
		return encodeJSON(b)
	}
	return sql.NullFloat64{}, sql.NullString{}, fmt.Errorf("encode value: %w", core.ErrEmptyValue)
}

func encodeJSON(raw any) (sql.NullFloat64, sql.NullString, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return sql.NullFloat64{}, sql.NullString{}, fmt.Errorf("encode value: %w", err)
	}
	return sql.NullFloat64{}, sql.NullString{String: string(encoded), Valid: true}, nil
}

func decodeValue(number sql.NullFloat64, encoded sql.NullString) (core.Value, error) {
	if number.Valid {
		return core.NumberValue(number.Float64), nil
	}
	if !encoded.Valid {
		return core.Value{}, fmt.Errorf("decode value: %w", errNoValue)
	}
	var raw any
	if err := json.Unmarshal([]byte(encoded.String), &raw); err != nil {
		return core.Value{}, fmt.Errorf("decode value %q: %w", encoded.String, err)
	}
	switch v := raw.(type) {
	case string:
		return core.TextValue(v), nil
	case bool:
		return core.BoolValue(v), nil
	}
	return core.Value{}, fmt.Errorf("decode value: unsupported JSON %q", encoded.String)
}
