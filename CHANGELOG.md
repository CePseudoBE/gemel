# Changelog

All notable changes to Gemel are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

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

[0.1.0]: https://github.com/CePseudoBE/gemel/releases/tag/v0.1.0
