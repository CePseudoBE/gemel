# Milestones

Each milestone ends with a gate: a test you can run, not a feeling.
A milestone is done when every criterion below is met and `/milestone-gate` reports PASS.

## Common criteria for every gate

- `make check` passes.
- `make test-integration` passes (from M3).
- `go test -race ./...` passes.
- `govulncheck ./...` reports nothing.
- The README quickstart works exactly as written.
- `CHANGELOG.md` has an entry for the release.

## M0 — Walking skeleton

One MQTT source, SQLite, one entity over HTTP, one live page.

**Gate:** `e2e/m0_test.go` starts Gemel with SQLite and an embedded MQTT broker, publishes one
reading, and gets it back from `GET /ngsi-ld/v1/entities/{id}` within 2 seconds.
Breaking any layer (mapping, store, API) makes the test fail.

## M1 — Core model

Entities, properties, relationships, places and history, all test-driven.

**Gate:** a building model file imports, and history queries return correct hourly buckets.

## M2 — Ingestion

Pull, push and MQTT from mapping files; custom Go collectors; idempotency; source status.
At-least-once MQTT: manual acks with a persistent session and a stable client ID, so a message
whose store write fails is redelivered; idempotent ingestion makes the redelivery safe.

**Gate:** two real sources (for example SPARC's public API and a weather API) feed the twin
from config files only.

## M3 — Facility tier

Postgres and S3 adapters, OIDC login, roles scoped by subtree.

**Gate:** the same contract suites pass on SQLite and Postgres, and on the local folder and S3.
`e2e/m3_test.go` runs Gemel on Postgres: a person who logs in through OIDC reads one floor and gets
404 for another, and a pushed reading survives a restart.

## M4 — v1 release

Harvesters, subscriptions, the full embedded viewer, docs, release binaries and Docker image.

**Gate:** a new user goes from download to live data by following the README. `e2e/m4_test.go` follows the
quickstart: the example config alone brings the weather in, and a pushed reading raises an alert on the live stream.

## M5 — The building in 3D

The viewer shows the building itself, not only a tree and charts, and the building can change without
losing its history.

- **3D view.** The viewer opens the GLB file of a place, colors each node by a chosen property or alert,
  follows the live stream, and selects the entity of a clicked node. The tree and the tables stay, so
  nothing is reachable only through 3D.
- **Model updates.** A changed name, place or parent in the model file reaches the entities already
  stored, and their history stays.
- **Asset management.** An admin of the whole twin lists, uploads and deletes 3D files over HTTP, and the
  viewer offers it.
- **Account link.** The viewer leads to login and logout when `auth:` is set.

To decide first:

- The 3D library: it would be the first dependency of the viewer, shipped inside the binary.
- Files in S3: the browser must be allowed to read them, through CORS on the bucket and a wider
  `Content-Security-Policy`, or Gemel must pass them on itself.
- How the model update enters the `store` port, whose API is stable since 1.0.0.
- The tool for browser tests, which the viewer does not have yet.

**Gate:** `e2e/m5_test.go` starts Gemel with a small GLB file and drives a headless browser: a pushed
reading changes the color of its room, and a click on the room shows its history. After a restart with
the room under another floor in the model file, the room has moved and its history is still there.

## M6 — Running unattended

Gemel keeps running for months without someone reading its logs.

- **Start in any order.** Without its MQTT broker, Gemel starts, serves what it has and connects once the
  broker is there. An invalid config still stops it at once.
- **Silent sensors.** An alert can watch the age of a value, so a sensor that stops sending raises one.
- **Metrics.** `GET /metrics` gives Prometheus what each source stored and skipped, its last success, and
  the notifications each webhook lost.
- **Retention.** Raw history older than a configured age is removed, and the hourly values stay. Without
  the setting, nothing is removed.
- **Backup.** The docs explain how to back up and restore SQLite, Postgres and the 3D files.

To decide first:

- Who may read `/metrics`: an admin, a token as for `/api/sources`, or everyone on the local network.
- What happens to a late reading older than the retention, which must not be counted twice in an hour.

**Gate:** `e2e/m6_test.go` starts Gemel before its broker, then starts the broker: a reading arrives, and the
metrics count it. When the sensor stops, its alert rises without any new reading. Raw values past the
retention are gone, and their hourly values are still there.

## M7 — A thousand sensors from a short config

The facility tier holds in practice: about 1 000 sensors without a config of thousands of lines.

- **Topic patterns.** One MQTT source covers many topics, and a part of the topic names the entity.
- **Limits.** A source that creates entities stops at a configured number and reports what it skipped.
- **Removal.** An admin of the whole twin deletes an entity with its history, such as one created by mistake.
- **Entity lookup in one query.** A large payload no longer asks the store for each entity on its own.

To decide first:

- How removal and the grouped lookup enter the `store` port, whose API is stable since 1.0.0.
- Whether entities of the model file can be removed over HTTP, since a restart creates them again.

**Gate:** `e2e/m7_test.go` runs Gemel on Postgres with a config under 50 lines: 1 000 sensors with 3 values
each publish on their own topics, and every value is served within 10 seconds. Sensors past the limit are
refused and reported, and a removed entity is gone from every list.
