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

## M5 — The building in 3D (proposed)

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

## Later

Not planned in a milestone yet, in no order:

- `GET /metrics` for Prometheus, and alerts for sensors that went silent.
- One MQTT topic pattern for many sensors, instead of one mapping for each topic.
- Automatic removal of old raw history.
- Start without the MQTT broker and connect once it is there.
- A limit on the entities that one `each:` source creates.
