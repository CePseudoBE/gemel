package core_test

import (
	"errors"
	"testing"

	"github.com/CePseudoBE/gemel/core"
)

func TestCanRead(t *testing.T) {
	site, floor1, floor2 := mustParseID(t, "urn:ngsi-ld:Site:k"), mustParseID(t, "urn:ngsi-ld:Floor:1"), mustParseID(t, "urn:ngsi-ld:Floor:2")
	room, orphan := mustParseID(t, "urn:ngsi-ld:Room:1"), mustParseID(t, "urn:ngsi-ld:Room:orphan")
	loopA, loopB := mustParseID(t, "urn:ngsi-ld:Room:a"), mustParseID(t, "urn:ngsi-ld:Room:b")
	parents := map[core.EntityID]core.EntityID{floor1: site, floor2: site, room: floor1, loopA: loopB, loopB: loopA}
	parentOf := func(id core.EntityID) (core.EntityID, bool, error) {
		parent, ok := parents[id]
		return parent, ok, nil
	}
	under := func(id core.EntityID) core.Grant { return core.Grant{Role: core.RoleViewer, Under: id} }
	tests := []struct {
		name   string
		grants []core.Grant
		id     core.EntityID
		want   bool
	}{
		{name: "no grant", id: room},
		{name: "grant on everything", grants: []core.Grant{{Role: core.RoleViewer}}, id: orphan, want: true},
		{name: "the entity itself", grants: []core.Grant{under(room)}, id: room, want: true},
		{name: "a parent", grants: []core.Grant{under(floor1)}, id: room, want: true},
		{name: "a grandparent", grants: []core.Grant{under(site)}, id: room, want: true},
		{name: "a sibling of the parent", grants: []core.Grant{under(floor2)}, id: room},
		{name: "the second grant", grants: []core.Grant{under(floor2), under(floor1)}, id: room, want: true},
		{name: "above the subtree", grants: []core.Grant{under(floor1)}, id: site},
		{name: "entity without a parent", grants: []core.Grant{under(site)}, id: orphan},
		{name: "cycle", grants: []core.Grant{under(site)}, id: loopA},
		{name: "admin of a subtree", grants: []core.Grant{{Role: core.RoleAdmin, Under: floor1}}, id: room, want: true},
		{name: "unknown role", grants: []core.Grant{{Role: "guest"}}, id: room},
		{name: "no role", grants: []core.Grant{{Under: floor1}}, id: room},
		{name: "unknown role beside a valid grant elsewhere", grants: []core.Grant{{Role: "guest", Under: floor1}, under(floor2)}, id: room},
		{name: "zero ID", grants: []core.Grant{under(site)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.CanRead(tt.grants, tt.id, parentOf)
			if err != nil || got != tt.want {
				t.Errorf("CanRead() = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

func TestCanReadReportsALookupError(t *testing.T) {
	errLookup := errors.New("store down")
	site, floor, room := mustParseID(t, "urn:ngsi-ld:Site:k"), mustParseID(t, "urn:ngsi-ld:Floor:1"), mustParseID(t, "urn:ngsi-ld:Room:1")
	parentOf := func(id core.EntityID) (core.EntityID, bool, error) {
		if id == room {
			return floor, true, nil
		}
		return core.EntityID{}, false, errLookup
	}
	tests := []struct {
		name  string
		under core.EntityID
		id    core.EntityID
		want  bool
	}{
		{name: "first lookup fails", under: site, id: floor},
		{name: "second lookup fails", under: site, id: room},
		{name: "grant on everything needs no lookup", id: floor, want: true},
		{name: "grant on the entity needs no lookup", under: floor, id: floor, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.CanRead([]core.Grant{{Role: core.RoleViewer, Under: tt.under}}, tt.id, parentOf)
			if got != tt.want || errors.Is(err, errLookup) == tt.want {
				t.Errorf("CanRead() = %v, %v, want %v and the lookup error only when denied", got, err, tt.want)
			}
		})
	}
}

func TestCanReadSources(t *testing.T) {
	floor := mustParseID(t, "urn:ngsi-ld:Floor:1")
	tests := []struct {
		name   string
		grants []core.Grant
		want   bool
	}{
		{name: "no grant"},
		{name: "viewer", grants: []core.Grant{{Role: core.RoleViewer}}},
		{name: "admin of a subtree", grants: []core.Grant{{Role: core.RoleAdmin, Under: floor}}},
		{name: "admin", grants: []core.Grant{{Role: core.RoleViewer, Under: floor}, {Role: core.RoleAdmin}}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := core.CanReadSources(tt.grants); got != tt.want {
				t.Errorf("CanReadSources() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateGrant(t *testing.T) {
	for _, role := range []core.Role{core.RoleViewer, core.RoleAdmin} {
		if err := core.ValidateGrant(core.Grant{Role: role}); err != nil {
			t.Errorf("ValidateGrant(%q) error = %v", role, err)
		}
	}
	for _, role := range []core.Role{"", "Admin", "editor"} {
		if err := core.ValidateGrant(core.Grant{Role: role}); !errors.Is(err, core.ErrInvalidGrant) {
			t.Errorf("ValidateGrant(%q) error = %v, want ErrInvalidGrant", role, err)
		}
	}
}
