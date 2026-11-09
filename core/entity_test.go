package core_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestParseEntityID(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantString string
		wantType   string
		wantErr    bool
	}{
		{name: "simple", input: "urn:ngsi-ld:Room:K2.05", wantString: "urn:ngsi-ld:Room:K2.05", wantType: "Room"},
		{name: "colon in local id", input: "urn:ngsi-ld:Sensor:a:b", wantString: "urn:ngsi-ld:Sensor:a:b", wantType: "Sensor"},
		{name: "uppercase prefix normalized", input: "URN:NGSI-LD:Room:K2.05", wantString: "urn:ngsi-ld:Room:K2.05", wantType: "Room"},
		{name: "type case preserved", input: "urn:ngsi-ld:room:k2", wantString: "urn:ngsi-ld:room:k2", wantType: "room"},
		{name: "empty", input: "", wantErr: true},
		{name: "missing prefix", input: "Room:K2.05", wantErr: true},
		{name: "empty type", input: "urn:ngsi-ld::K2.05", wantErr: true},
		{name: "empty id", input: "urn:ngsi-ld:Room:", wantErr: true},
		{name: "no id", input: "urn:ngsi-ld:Room", wantErr: true},
		{name: "space in type", input: "urn:ngsi-ld:My Room:K2", wantErr: true},
		{name: "space in id", input: "urn:ngsi-ld:Room:K2 05", wantErr: true},
		{name: "leading space", input: " urn:ngsi-ld:Room:K2", wantErr: true},
		{name: "trailing tab", input: "urn:ngsi-ld:Room:K2\t", wantErr: true},
		{name: "control char", input: "urn:ngsi-ld:Room:K2\x00", wantErr: true},
		{name: "invalid utf8", input: "urn:ngsi-ld:Room:\xff", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.ParseEntityID(tt.input)
			if tt.wantErr {
				if !errors.Is(err, core.ErrInvalidEntityID) {
					t.Fatalf("ParseEntityID(%q) error = %v, want ErrInvalidEntityID", tt.input, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseEntityID(%q) unexpected error: %v", tt.input, err)
			}
			if got.String() != tt.wantString {
				t.Errorf("String() = %q, want %q", got.String(), tt.wantString)
			}
			if got.Type() != tt.wantType {
				t.Errorf("Type() = %q, want %q", got.Type(), tt.wantType)
			}
		})
	}
}

func TestEntityIDJSON(t *testing.T) {
	id, err := core.ParseEntityID("urn:ngsi-ld:Room:K2.05")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("marshal", func(t *testing.T) {
		b, err := json.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		if want := `"urn:ngsi-ld:Room:K2.05"`; string(b) != want {
			t.Errorf("Marshal = %s, want %s", b, want)
		}
	})

	t.Run("round trip", func(t *testing.T) {
		b, err := json.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		var got core.EntityID
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got != id {
			t.Errorf("round trip = %v, want %v", got, id)
		}
	})

	t.Run("unmarshal invalid", func(t *testing.T) {
		var got core.EntityID
		err := json.Unmarshal([]byte(`"Room:K2"`), &got)
		if !errors.Is(err, core.ErrInvalidEntityID) {
			t.Errorf("error = %v, want ErrInvalidEntityID", err)
		}
	})
}

func TestEntityIDZeroMarshalText(t *testing.T) {
	_, err := core.EntityID{}.MarshalText()
	if !errors.Is(err, core.ErrInvalidEntityID) {
		t.Errorf("error = %v, want ErrInvalidEntityID", err)
	}
}
