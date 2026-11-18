# Changelog

All notable changes to Gemel are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [0.2.0] - 2026-11-18

Milestone M1: the core model.

### Added

- Text and boolean property values, next to numbers.
- Relationships between entities, with `isPartOf` building the site, building, floor and room
  hierarchy. An `isPartOf` parent must exist, so the hierarchy has no cycles.
- Places: GPS, local meters from an anchor, or a node in a glTF model. `core.LocalToGPS`
  converts a local place to GPS from an anchor; only GPS places are served, as the NGSI-LD
  `location` GeoProperty.
- History of every ingested reading, stored once per entity, property and `observedAt`, with
  hourly average, minimum, maximum and count kept in SQLite (`store.HistoryStore`). Static
  properties from a model file are current values only, not history.
- `GET /ngsi-ld/v1/temporal/entities/{id}`: raw readings over up to 7 days, or hourly
  aggregates (`aggrPeriodDuration=PT1H`) over up to 400 days, at most 100 000 values per
  response and two queries at a time (others get 503). Raw readings carry no `unitCode`.
- Building model files in YAML (`model:` in the config, `gemel.Config.Model` in the library),
  with an example in `examples/building.yaml`. Entities already stored are kept, with a warning
  when their relationships, place or anchor differ from the model file; property edits in the
  file are not applied to stored entities.
- Startup rejects with `ErrInvalidConfig` a model property observed in the future, a model
  parent that is neither in the model nor stored, and a mapping whose property is the name of a
  relationship or of the GPS `location` of its entity. `gemel.Config.Now` injects the clock.

### Changed

- The live page shows properties only, not relationships or the location.
- `storetest.RunEntityStore` checks more rules (values, names, units, relationships, places), so
  an outside adapter that passed it for 0.1.0 may need changes.
- Property names and units must be valid UTF-8 without control characters, at most 256 bytes,
  like relationship and model node names. Changes, entities and mappings that break this rule
  are now rejected (`core.ErrInvalidName`, `core.ErrInvalidUnit`).

## [0.1.0] - 2026-11-16

Milestone M0: the walking skeleton.

### Added

- Core model: entity IDs (`urn:ngsi-ld:<Type>:<id>`), entities, numeric properties with unit
  and `observedAt`, and changes that never let a late reading overwrite a newer one.
- `EntityStore` port with its contract suite, and two adapters: in memory and SQLite (no CGO).
- `GET /ngsi-ld/v1/entities/{id}` returning the entity in NGSI-LD normalized form, with
  NGSI-LD problem details on errors.
- MQTT ingest: each configured topic feeds one entity property from a `{"value": ...}` JSON
  payload; malformed messages are logged and skipped.
- `gemel.New` to embed Gemel as a Go library, and the `gemel` command, which reads a YAML
  config and shuts down cleanly on Ctrl+C or SIGTERM.
- A live page at `/` that shows an entity's properties, refreshed every 2 seconds through the
  public API.

[0.2.0]: https://github.com/CePseudoBE/gemel/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/CePseudoBE/gemel/releases/tag/v0.1.0
