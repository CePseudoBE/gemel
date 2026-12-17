# Changelog

All notable changes to Gemel are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.1.0] - 2026-12-17

Milestone M5: the building in 3D. Before upgrading, read the first two entries under "Changed": S3 keys need more
rights, and edits of the model file now reach the stored entities.

### Added

- The viewer shows the building in 3D: each node of the GLB file is colored by a property or an alert, live, and a click
  selects its entity.
- The viewer lets admins of the whole twin upload, replace and delete 3D files, and links to login and logout.
- Admins of the whole twin list, upload and delete 3D files over HTTP, under `/api/files`.
- `GET /api/places` returns every place at once, and `GET /api/access` what the sender may do.
- `objectstore.ObjectManager` with its contract suite, and `core.CanManageFiles`.
- `store.EntityUpdater` with its contract suite, and `core.Revise`.
- `broker:` reads `${NAME}` from the environment, so the MQTT password can stay out of the config file.
- The log and `GET /api/sources` show a lost MQTT connection, and the log names the host of each new webhook.

### Changed

- 3D files in S3 pass through Gemel instead of a redirect to the bucket. The S3 keys now also need the right to list
  the bucket and to delete its objects.
- An edited model file now reaches the entities already stored, at the next start: their relationships, place and
  anchor, and the properties that never had a reading. History stays. The first start after the upgrade applies every
  edit made since the entities were created, and moving an entity also moves it between the grants of `auth:`.
- Gemel refuses to start when the model gives an entity a relationship or a GPS `location` under the name of a
  property that is already stored.
- A history answer holds at most 8 MB of text values; a longer one is refused with 400.
- Gemel tries a lost MQTT broker again at least every 30 seconds instead of every 10 minutes.

### Fixed

- Postgres stores a payload of 1,000 entities in time: each batch takes a few statements instead of several per reading.
- A few requests for long text histories no longer take gigabytes of memory, and slow readers leave history to others.
- The error for an unreachable MQTT broker no longer contains the broker URL and its password.
- A broker URL with unescaped special characters in its password is refused at startup.
- An entity without an ID is refused instead of breaking every entity list.
- The viewer no longer freezes on a chart of almost equal values, shows large numbers in full, and keeps
  the stored value when two readings have the same time.

## [1.0.0] - 2026-12-16

Milestone M4: first stable release.

### Added

- The viewer at `/` shows the whole twin: a tree of entities with a search, current values that update
  live, history charts over a day to a year, and the 3D file of a place.
- `GET /ngsi-ld/v1/entities` queries entities by type, property values and area, with paging and a count.
- `GET /api/stream` sends changes as server-sent events, for the twin or everything under one entity.
- Webhooks: `/ngsi-ld/v1/subscriptions` for admins of the whole twin, with `auth:` configured.
- Alerts (`alerts:` in the config, `gemel.Config.Alerts`) keep a true or false property above or below a
  limit, and `gemel.Config.Harvesters` runs Go code that derives values from each stored change.
- 3D files (`assets:` in the config, `gemel.Config.Assets`) in a folder or an S3 bucket, added with
  `gemel upload`. `GET /api/places/{id}` returns the place of an entity and leads to its file.
- `GET /healthz` and `GET /readyz`.
- `core.Threshold`, `core.Subscription`, `core.Locate` and `core.CanSubscribe`; the `bus` port with its contract
  suite; `store.EntityLister` and `store.SubscriptionStore`. The databases get one new table at startup.
- Release archives for Linux, macOS and Windows, and the image `ghcr.io/cepseudobe/gemel` for amd64 and arm64.
- `examples/quickstart.yaml`, and the API reference in `docs/api.md`.

### Changed

- NGSI-LD routes outside the supported subset answer 501, or 401 without a login.
- A history request whose query string is malformed answers 400 instead of ignoring a part of it.

## [0.4.0] - 2026-12-16

Milestone M3: facility tier.

### Added

- PostgreSQL instead of SQLite (`postgres:` in the config, `gemel.Config.PostgresURL`), with raw
  history partitioned by week. Moving data from an SQLite file is not supported yet.
- Access control (`auth:` in the config, `gemel.Config.Auth`): local users, API keys and login
  through an OpenID Connect provider. Each has grants, a `viewer` or `admin` role over the whole
  twin or over one entity and everything that is part of it. An entity outside the grants answers
  404, like a missing one. Without `auth:` the API stays open, with a warning at startup when it
  listens beyond localhost.
- `gemel hash-password` writes the password hash of a local user.
- `GET /api/sources` also answers admins of the whole twin.
- `core.Role`, `core.Grant`, `core.ValidateGrant`, `core.CanRead` and `core.CanReadSources`.
- The `objectstore` port with its contract suite, a local folder adapter and an S3 adapter. Gemel
  does not use them yet: the viewer will. The S3 adapter is tested against an S3-compatible
  server, not yet against Amazon S3.
- `compose.yaml` with PostgreSQL and an S3 server for development.

### Changed

- API answers are sent with `Cache-Control: no-store`.
- The `store/storetest` contract suite is stricter: it checks nanosecond times, text with control
  characters, readings centuries apart and concurrent batches in opposite order.

## [0.3.1] - 2026-12-16

### Security

- Build with Go 1.27.5, which fixes GO-2026-7038, GO-2026-7049, GO-2026-7051 and GO-2026-7052
  in `encoding/json` and `net/http`.

### Changed

- Update the MQTT client to 1.5.2, which fixes a race on reconnect, and the SQLite driver to 1.63.0.

## [0.3.0] - 2026-11-21

Milestone M2: ingestion.

### Added

- Source files (`sources:` in the config, `gemel.Config.Sources` in the library). A source reads
  several properties from each JSON payload through dotted paths (`current.temperature_2m`,
  `items.0.value`), as numbers, text or booleans, with `observedAt` from an RFC 3339 string or
  Unix seconds. Examples in `examples/sources/`.
- `each:` sources read a JSON array, one element per entity: the entity ID comes from the
  element (an NGSI-LD URN, created when it is not stored yet) and every key of its measurements
  map becomes a property with its value and unit. `examples/sources/sparc.yaml` reads the latest
  public SPARC observations this way, from `${SPARC_URL}`.
- Three inputs for a source: an MQTT topic, an HTTP JSON API polled every 10 seconds to 24
  hours, or payloads pushed to `POST /ingest/{name}` with a bearer token.
- `${NAME}` in pull URLs, pull headers, push tokens and `statusToken` is read from the
  environment at startup; a missing variable fails startup and values are never logged.
- Custom Go collectors (`gemel.Collector`, `gemel.Config.Collectors`), restarted with a growing
  pause when they fail or panic. Example in `examples/collector`.
- At-least-once MQTT delivery: a persistent session under `clientID` (default
  `gemel-<hostname>`) and manual acks, so a reading whose write fails is redelivered.
- `GET /api/sources`: what each source and collector stored and skipped, and its last error.
  Served only when `statusToken` is set, to requests that present it.
- `core.ValidateProperty`.

### Changed

- The broker URL is needed only when a mapping or a source reads MQTT.
- MQTT topics with `+` or `#` wildcards are rejected at startup, for mappings too.
- Pull sources follow at most 3 redirects, only on the same host and never from https to http.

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
