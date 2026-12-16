package gemel

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/CePseudoBE/gemel/core"
	"github.com/CePseudoBE/gemel/internal/process"
	"github.com/CePseudoBE/gemel/store"
)

// Harvester is custom Go code that derives new values from stored changes, such as a comfort score of a room.
type Harvester interface {
	// Harvest returns the changes that one stored change causes; get reads an entity with its current values.
	// Late and redelivered readings come through too, so derive each value for the observation time of change.
	// Derived changes are stored like readings, but never passed to harvesters. A call that
	// fails or panics is logged and skipped; Harvest has 5 seconds and must return when ctx is done.
	Harvest(ctx context.Context, change core.Change, get func(context.Context, core.EntityID) (core.Entity, error)) ([]core.Change, error)
}

// Alert writes a property that is true while a number is out of range; values written by harvesters raise no alert.
type Alert = core.Threshold

// alertsName is the harvester that runs every alert.
const alertsName = "alerts"

func (cfg Config) validateHarvesters() error {
	for name, h := range cfg.Harvesters {
		switch {
		case !validSourceName(name):
			return fmt.Errorf("%w: harvester name %q must be 1 to %d letters, digits, '.', '_' or '-'", ErrInvalidConfig, name, maxSourceNameLen)
		case name == alertsName && len(cfg.Alerts) > 0:
			return fmt.Errorf("%w: harvester name %q is taken by the alerts", ErrInvalidConfig, name)
		case h == nil:
			return fmt.Errorf("%w: harvester %q is nil", ErrInvalidConfig, name)
		}
	}
	for i, alert := range cfg.Alerts {
		if err := core.ValidateThreshold(alert); err != nil {
			return fmt.Errorf("%w: alert: %w", ErrInvalidConfig, err)
		}
		if err := cfg.validateAlertTarget(alert, cfg.Alerts[:i]); err != nil {
			return fmt.Errorf("%w: alert %q: %w", ErrInvalidConfig, alert.Name, err)
		}
	}
	return nil
}

// validateAlertTarget checks that alert is the only writer of its property and can write it on every model entity.
func (cfg Config) validateAlertTarget(alert Alert, previous []Alert) error {
	for _, other := range cfg.Alerts {
		if other.Name == alert.Property && alert.Overlaps(other) {
			return fmt.Errorf("it watches %q, which another alert writes", alert.Property)
		}
	}
	if slices.ContainsFunc(previous, func(other Alert) bool { return other.Name == alert.Name && alert.Overlaps(other) }) {
		return errors.New("another alert writes the same property")
	}
	for _, t := range cfg.targets() {
		if t.property == alert.Name && alert.AppliesTo(t.entityID.Type()) {
			return fmt.Errorf("%s writes the same property on %s", t.origin, t.entityID)
		}
	}
	return validateAlertEntities(alert, cfg.Model)
}

func validateAlertEntities(alert Alert, entities []core.Entity) error {
	for _, e := range entities {
		if !alert.AppliesTo(e.ID.Type()) {
			continue
		}
		if err := core.ValidateChangeName(e, alert.Name); err != nil {
			return fmt.Errorf("entity %s: %w", e.ID, err)
		}
	}
	return nil
}

// checkAlertsAgainstStore catches alerts that clash with stored entities, which outlive changes of the model file.
func checkAlertsAgainstStore(ctx context.Context, entities store.EntityLister, alerts []Alert) error {
	if len(alerts) == 0 {
		return nil
	}
	stored, err := entities.List(ctx)
	if err != nil {
		return fmt.Errorf("check alerts: %w", err)
	}
	for _, alert := range alerts {
		if err := validateAlertEntities(alert, stored); err != nil {
			return fmt.Errorf("%w: alert %q: stored %w", ErrInvalidConfig, alert.Name, err)
		}
	}
	return nil
}

func checkAlerts(alerts []Alert) process.HarvestFunc {
	return func(_ context.Context, change core.Change, _ process.GetFunc) ([]core.Change, error) {
		var derived []core.Change
		for _, alert := range alerts {
			if raised, ok := alert.Check(change); ok {
				derived = append(derived, raised)
			}
		}
		return derived, nil
	}
}
