package core

import (
	"errors"
	"fmt"
	"slices"
)

// ErrInvalidGrant reports a grant with an unknown role.
var ErrInvalidGrant = errors.New("invalid grant")

// Role names what a grant allows.
type Role string

const (
	// RoleViewer reads entities and their history.
	RoleViewer Role = "viewer"
	// RoleAdmin reads what a viewer reads and, when not limited to a subtree, the source status.
	RoleAdmin Role = "admin"
)

// Grant gives a role over Under and everything that is part of it, or over every entity when Under is zero.
type Grant struct {
	Role  Role
	Under EntityID
}

// ValidateGrant rejects a grant with an unknown role.
func ValidateGrant(g Grant) error {
	if g.Role != RoleViewer && g.Role != RoleAdmin {
		return fmt.Errorf("%w: role %q must be %q or %q", ErrInvalidGrant, g.Role, RoleViewer, RoleAdmin)
	}
	return nil
}

// CanRead reports whether one of grants covers id or an ancestor of it. parentOf returns the isPartOf target
// of an entity, if any; its error denies access and is returned wrapped.
func CanRead(grants []Grant, id EntityID, parentOf func(EntityID) (EntityID, bool, error)) (bool, error) {
	covers := func(root EntityID) bool {
		return slices.ContainsFunc(grants, func(g Grant) bool { return g.Under == root && ValidateGrant(g) == nil })
	}
	if covers(EntityID{}) {
		return true, nil
	}
	visited := make(map[EntityID]bool)
	for !visited[id] {
		if covers(id) {
			return true, nil
		}
		visited[id] = true
		parent, ok, err := parentOf(id)
		if err != nil {
			return false, fmt.Errorf("find parent of %s: %w", id, err)
		}
		if !ok {
			return false, nil
		}
		id = parent
	}
	return false, nil
}

// CanSubscribe reports whether one of grants is an admin role over every entity, since a webhook sends data out and
// makes the server call an address of the subscriber's choice.
func CanSubscribe(grants []Grant) bool {
	return CanReadSources(grants)
}

// CanManageFiles reports whether one of grants is an admin role over every entity, since one file may show the whole twin.
func CanManageFiles(grants []Grant) bool {
	return CanReadSources(grants)
}

// CanReadSources reports whether one of grants is an admin role over every entity, which the source status needs.
func CanReadSources(grants []Grant) bool {
	return slices.Contains(grants, Grant{Role: RoleAdmin})
}
