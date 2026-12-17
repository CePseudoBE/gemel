package gemel

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/store"
)

// applyModel checks everything before writing, so a bad model leaves nothing behind.
func applyModel(ctx context.Context, s closableStore, model []core.Entity, logger *slog.Logger) error {
	if len(model) == 0 {
		return nil
	}
	listed, err := s.List(ctx)
	if err != nil {
		return fmt.Errorf("read the stored entities: %w", err)
	}
	stored := make(map[core.EntityID]core.Entity, len(listed))
	for _, e := range listed {
		stored[e.ID] = e
	}
	ordered, err := checkHierarchy(stored, model)
	if err != nil {
		return fmt.Errorf("%w: model: %w", ErrInvalidConfig, err)
	}
	var created, updated []core.Entity
	for _, e := range ordered {
		current, ok := stored[e.ID]
		if !ok {
			created = append(created, e)
			continue
		}
		if e.Properties, err = changedProperties(ctx, s, current, e); err != nil {
			return err
		}
		if _, err := core.Revise(current, e); err != nil {
			return fmt.Errorf("%w: model entity %s does not fit what is stored, whose properties are kept: %w", ErrInvalidConfig, e.ID, err)
		}
		if len(e.Properties) > 0 || !maps.Equal(current.Relationships, e.Relationships) || current.Place != e.Place || current.Anchor != e.Anchor {
			updated = append(updated, e)
		}
	}
	for _, e := range created {
		if err := s.Create(ctx, e); err != nil {
			return fmt.Errorf("create model entity %s: %w", e.ID, err)
		}
	}
	if err := s.Update(ctx, updated); err != nil {
		return fmt.Errorf("update the model entities: %w", err)
	}
	for _, e := range updated {
		logger.InfoContext(ctx, "stored entity updated from the model file", "id", e.ID.String())
	}
	return nil
}

// checkHierarchy returns model parents first, once its entities fit among the stored ones without a missing parent or a loop.
func checkHierarchy(stored map[core.EntityID]core.Entity, model []core.Entity) ([]core.Entity, error) {
	known := maps.Clone(stored)
	for _, e := range model {
		known[e.ID] = e
	}
	for _, e := range model {
		if parent, ok := e.Relationships[core.IsPartOf]; ok {
			if _, found := known[parent]; !found {
				return nil, fmt.Errorf("entity %s: parent %s must be in the model or already stored", e.ID, parent)
			}
		}
	}
	if _, err := core.OrderByPartOf(slices.Collect(maps.Values(known))); err != nil {
		return nil, err
	}
	return core.OrderByPartOf(model)
}

// changedProperties leaves out a property with history: it belongs to a source, whose readings the model must not replace.
func changedProperties(ctx context.Context, history store.HistoryStore, stored, model core.Entity) (map[string]core.Property, error) {
	changed := make(map[string]core.Property)
	for name, p := range model.Properties {
		current, ok := stored.Properties[name]
		if ok && current.Value == p.Value && current.Unit == p.Unit {
			continue
		}
		points, err := history.Range(ctx, stored.ID, name, time.Unix(0, math.MinInt64), time.Unix(0, math.MaxInt64), 1)
		if err != nil {
			return nil, fmt.Errorf("read history of %s of %s: %w", name, stored.ID, err)
		}
		if len(points) == 0 {
			changed[name] = p
		}
	}
	return changed, nil
}
