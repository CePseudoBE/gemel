package core_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestOrderByPartOf(t *testing.T) {
	entity := func(id, parent string) core.Entity {
		e := core.Entity{ID: mustParseID(t, "urn:ngsi-ld:"+id)}
		if parent != "" {
			e.Relationships = map[string]core.EntityID{core.IsPartOf: mustParseID(t, "urn:ngsi-ld:"+parent)}
		}
		return e
	}
	tests := []struct {
		name    string
		in      []core.Entity
		want    []string
		wantErr error
	}{
		{name: "empty", in: nil, want: nil},
		{name: "already ordered", in: []core.Entity{entity("Site:s", ""), entity("Building:b", "Site:s")}, want: []string{"Site:s", "Building:b"}},
		{
			name: "children before parents",
			in: []core.Entity{
				entity("Room:r1", "Floor:f"), entity("Floor:f", "Building:b"), entity("Room:r2", "Floor:f"), entity("Building:b", ""),
			},
			want: []string{"Building:b", "Floor:f", "Room:r1", "Room:r2"},
		},
		{name: "no dependencies keeps order", in: []core.Entity{entity("Room:b", ""), entity("Room:a", "")}, want: []string{"Room:b", "Room:a"}},
		{name: "parent outside the list", in: []core.Entity{entity("Room:r", "Floor:stored")}, want: []string{"Room:r"}},
		{
			name: "other relationships are ignored",
			in: []core.Entity{
				{ID: mustParseID(t, "urn:ngsi-ld:Room:a"), Relationships: map[string]core.EntityID{"adjacentTo": mustParseID(t, "urn:ngsi-ld:Room:b")}},
				{ID: mustParseID(t, "urn:ngsi-ld:Room:b"), Relationships: map[string]core.EntityID{"adjacentTo": mustParseID(t, "urn:ngsi-ld:Room:a")}},
			},
			want: []string{"Room:a", "Room:b"},
		},
		{
			name:    "three-entity cycle",
			in:      []core.Entity{entity("Room:a", "Room:b"), entity("Room:b", "Room:c"), entity("Room:c", "Room:a")},
			wantErr: core.ErrCycle,
		},
		{name: "parent is itself", in: []core.Entity{entity("Room:a", "Room:a")}, wantErr: core.ErrCycle},
		{
			name:    "entity pointing into a cycle",
			in:      []core.Entity{entity("Room:x", "Room:a"), entity("Room:a", "Room:b"), entity("Room:b", "Room:a")},
			wantErr: core.ErrCycle,
		},
		{name: "zero id without parent", in: []core.Entity{{}, entity("Room:a", "")}, want: []string{":", "Room:a"}},
		{name: "duplicate id", in: []core.Entity{entity("Room:a", ""), entity("Room:a", "")}, wantErr: core.ErrDuplicateEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.OrderByPartOf(tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("OrderByPartOf() error = %v, want %v", err, tt.wantErr)
			}
			var ids []string
			for _, e := range got {
				ids = append(ids, strings.TrimPrefix(e.ID.String(), "urn:ngsi-ld:"))
			}
			if !slices.Equal(ids, tt.want) {
				t.Errorf("OrderByPartOf() = %v, want %v", ids, tt.want)
			}
		})
	}
}

func TestOrderByPartOfLongChain(t *testing.T) {
	const n = 100_000
	entities := make([]core.Entity, n)
	for i := range n {
		e := core.Entity{ID: mustParseID(t, fmt.Sprintf("urn:ngsi-ld:Room:%d", i))}
		if i+1 < n {
			e.Relationships = map[string]core.EntityID{core.IsPartOf: mustParseID(t, fmt.Sprintf("urn:ngsi-ld:Room:%d", i+1))}
		}
		entities[i] = e
	}
	got, err := core.OrderByPartOf(entities)
	if err != nil {
		t.Fatalf("OrderByPartOf() error = %v", err)
	}
	if len(got) != n || got[0].ID != entities[n-1].ID || got[n-1].ID != entities[0].ID {
		t.Errorf("chain not reversed: first %v, last %v", got[0].ID, got[len(got)-1].ID)
	}
}
