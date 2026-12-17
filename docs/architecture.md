# Gemel architecture

Gemel is a self-hostable digital twin runtime in one Go binary. It keeps a live, spatial
copy of real places in sync with real data and serves it through an NGSI-LD API.
The domain core depends on nothing; every outside system sits behind an interface with
at least two implementations in v1.

## Users in v1

- **Researcher**: about 10 sensors in a lab. One binary, SQLite, local files, local login.
- **Facility team**: about 1 000 sensors across buildings. Postgres, S3, OIDC login.

## Non-goals for v1

No clustering, no editing of 3D models, no device management, no actuation (data flows in only),
no simulation, no archive to object storage, no IFC import.

## Core concepts

The runtime knows these concepts and nothing else. It never knows what a "room" or "CO₂" is.

| Concept | What it is | Example |
| --- | --- | --- |
| Entity | A real thing with a stable ID and a type | `urn:ngsi-ld:Room:K2.05`, type `Room` |
| Property | A value on an entity, with a unit and an `observedAt` time | `co2 = 1180 ppm` at 10:00 |
| Relationship | A typed link to another entity | `K2.05 isPartOf Floor:K2` |
| Place | Where an entity is: GPS, local meters from an anchor, or a 3D model node | footprint in meters |
| Asset | A file stored outside the database | `building-k.glb`, version 3 |
| Collector | Brings data in and outputs changes | polls an API every 5 minutes |
| Harvester | Reacts to changes and writes derived values | `comfort-score`, `co2-alert` |

Every change becomes the same event: entity, property, new value, time. Storage, history,
harvesters and subscribers all consume that one event type.

Rules for changes:
- Idempotent: the same reading (entity, property, `observedAt`) is stored once.
- Late data goes into history but never overwrites a newer current value.

## Packages

| Package | Role | May import |
| --- | --- | --- |
| `core` | Entity, Property, Relationship, Place, Change, validation | standard library only |
| `store` | `EntityStore`, `EntityLister`, `EntityUpdater`, `HistoryStore`, `SubscriptionStore` ports; `store/storetest` contract suite | `core` |
| `objectstore` | `ObjectStore` port | `core` |
| `bus` | `EventBus` port | `core` |
| `internal/<port>/<impl>` | Adapters: `store/memory`, `store/sqlite`, `store/postgres`, `objectstore/localfs`, `objectstore/s3`, `bus/memory` | `core` + own port |
| `internal/ingest` | Collector runtime: pull, push, MQTT, mapping files | `core`, ports |
| `internal/model` | Building model file (YAML) to `core.Entity` | `core` |
| `internal/process` | Harvester and webhook runtime | `core`, ports |
| `internal/api` | NGSI-LD HTTP API, SSE stream, places ([api.md](api.md)) | `core`, ports |
| `internal/auth` | OIDC, local users, API keys | `core`, ports |
| `internal/web` | Embedded viewer (`embed.FS`) | over HTTP only |
| `gemel` (root) | Public library entry point; wires everything | anything |
| `cmd/gemel` | The binary: reads config, calls `gemel.New` | anything |

## Port sketches

```go
type EntityStore interface {
    Get(ctx context.Context, id core.EntityID) (core.Entity, error)
    Query(ctx context.Context, q Query) ([]core.Entity, error)
    Apply(ctx context.Context, changes []core.Change) error
}

type HistoryStore interface {
    Append(ctx context.Context, changes []core.Change) error
    Range(ctx context.Context, id core.EntityID, prop string, from, to time.Time, limit int) ([]Point, error)
    Hourly(ctx context.Context, id core.EntityID, prop string, from, to time.Time) ([]core.HourlyBucket, error)
}

type EventBus interface {
    Publish(ctx context.Context, event Event) error
    Subscribe(ctx context.Context) (<-chan Event, error)
}

type ObjectStore interface {
    Put(ctx context.Context, key string, r io.Reader) error
    SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}
```

These are starting points; M0 needs only a small part of `EntityStore`.

## Storage model

History uses a long layout: one row per reading (series, time, value), so any new property
works without a schema change. The same tables exist in SQLite and Postgres
(Postgres types below; SQLite uses `INTEGER`, `REAL` and `TEXT`). Times are Unix nanoseconds, because
`timestamptz` keeps only microseconds, and JSON is stored as `text`, because `jsonb` rejects the NUL
characters a text value may hold.

```mermaid
erDiagram
  entities ||--o{ relationships : from
  entities ||--o{ series : has
  series ||--|| latest : "current value"
  series ||--o{ history : "raw points"
  series ||--o{ history_hourly : "hourly rollups"
  entities {
    text id PK
    text type
    text place
    bigint updated_at
  }
  relationships {
    text from_id FK
    text name
    text to_id "not enforced: only isPartOf targets must exist"
  }
  series {
    bigint id PK
    text entity_id FK
    text property
    text unit
  }
  latest {
    bigint series_id PK
    bigint observed_at
    double value_num
    text value_json
  }
  history {
    bigint series_id PK
    bigint observed_at PK
    double value_num
    text value_json
  }
  history_hourly {
    bigint series_id PK
    bigint hour PK
    double avg
    double min
    double max
    integer count
  }
```

| Table | Purpose |
| --- | --- |
| `entities`, `relationships` | The model: what exists and how it nests |
| `series` | One small integer per (entity, property), so big tables never repeat long IDs and names |
| `latest` | Current value. Late data is ignored: `ON CONFLICT (series_id) DO UPDATE ... WHERE excluded.observed_at > latest.observed_at` |
| `history` | Raw points. Primary key `(series_id, observed_at)` makes ingestion idempotent (`ON CONFLICT DO NOTHING`) |
| `history_hourly` | Hourly avg, min, max and count, kept forever; long-range charts read it |
| `subscriptions` | One JSON document per webhook subscription |

- Numbers go in `value_num` (aggregatable); strings, booleans, objects and geometry go in
  `value_json`. Exactly one of the two is set.
- Volumes, assuming 3 properties per sensor and one reading per minute: ~43 000 rows per day for
  10 sensors (SQLite, retention by `DELETE`); ~4.3 million per day for 1 000 sensors (Postgres,
  `history` partitioned by week with one partition for everything before 2020,
  retention by dropping old partitions).
- City scale later: a TimescaleDB adapter with the same tables plus compression, behind `HistoryStore`.
- Rejected: a wide table per entity type (needs `ALTER TABLE` whenever a property appears) and one
  JSON snapshot per entity and time (aggregates dig into JSON; every update copies all properties).
- M0 needs only `entities`, `series`, `latest` and `history`.

## Spatial model

- **Hierarchy** through `isPartOf`: site, building, floor, room, device. No cycles.
- **Places**, one per entity: GPS (WGS84), local (meters from the nearest ancestor anchor),
  or a 3D model node (asset ID + node name).
- **Anchors**: a GPS origin, a rotation from north and a floor height convert local places to GPS.
- v1 queries: children of an entity, entities in a GPS bounding box, entities on a floor.

## API (v1 subset)

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/ngsi-ld/v1/entities` | Query by type, property filter or area |
| GET | `/ngsi-ld/v1/entities/{id}` | One entity with current values |
| GET | `/ngsi-ld/v1/temporal/entities/{id}` | History over a time range |
| POST, GET, DELETE | `/ngsi-ld/v1/subscriptions` | Webhook on matching changes |
| GET | `/api/stream?under={id}` | Live changes for a subtree (SSE) |
| GET | `/api/places/{id}`, `/api/places/{id}/file` | Place of an entity, and its 3D file |
| GET, PUT, DELETE | `/api/files` | 3D files, for admins of the whole twin |
| GET | `/healthz`, `/readyz` | Probes |

Anything outside the documented subset returns `501 Not Implemented`.
Details: [api.md](api.md).

Not in v1: writing entities over HTTP, which needs a writing role; deleting old history; a state cache.

## Deployment tiers

| | Researcher | Facility team | City (later) |
| --- | --- | --- | --- |
| Entities + history | SQLite | Postgres | Postgres + TimescaleDB |
| Current state cache | in-process | in-process | Redis or NATS KV |
| Events | in-process | in-process | NATS JetStream |
| Files | local folder | S3 / MinIO | S3 |
| Login | local users | OIDC + local | OIDC |

## Decisions

| Topic | Decision |
| --- | --- |
| License | Apache-2.0, DCO sign-off |
| Events | Batches published after the store kept them, with a flag on derived ones; a subscriber that falls behind is dropped instead of slowing ingest |
| Derived values | Never harvested again, so harvesters cannot loop |
| Harvesters without code | Go-only in v1, plus one built-in threshold-alert harvester |
| History retention | Raw data is kept forever in v1; later for a configurable period, with hourly averages forever |
| Building import | YAML model file; entities link to node names in a glTF file |
| SQLite driver | `modernc.org/sqlite` (no CGO), so cross-builds stay static |
| Access control | A grant is a role over the whole twin or over one entity and what is part of it, checked along `isPartOf` by `core.CanRead` on every read. Outside a grant, an entity answers 404 like a missing one. No `auth` config leaves the API open, with a warning beyond localhost |
| Sessions | In memory, 12 hours, in a Secure `__Host-` cookie, so login needs https or localhost. Grants are fixed at login. Sharing sessions between processes is out of scope, as clustering is |
| S3 client | `minio-go`: far fewer dependencies than the AWS SDK. Folders end in `=` in object names, because file-backed servers cannot keep both `a` and `a/b` |
| 3D files in S3 | Gemel passes them on instead of redirecting to the bucket: no CORS to configure, no S3 host in the `Content-Security-Policy`, and the bucket can stay private. Their traffic goes through Gemel |
| 3D library | three.js, bundled into one committed file, so a build needs no JavaScript tools. It is loaded only when the twin has a 3D file |
| Browser tests | `chromedp` with the installed Chrome, behind the `integration` tag, so `make check` needs no browser |
| Model edits | Applied to stored entities at startup. The model owns relationships, places and anchors, and the properties without history: a property with history belongs to a source. What the model no longer names stays |
| History layout | Long format through a `series` table (see Storage model) |
| MQTT delivery | At least once: QoS 1, a persistent session under a stable client ID, and manual acks. A message is acknowledged once stored or skipped as invalid; a message whose store write fails stays unacknowledged, and ingest opens a new session after a short delay so the broker redelivers it. Messages on topics no longer configured are acknowledged and skipped. Idempotent history makes the redelivery safe. Set `clientID` when the hostname is not stable (containers) |
