# Gemel

**A digital twin runtime in one Go binary.** Gemel keeps a live, spatial copy of real
places in sync with real data (sensors, APIs, MQTT) and serves it through an NGSI-LD API,
without the five services and gigabytes of RAM a classic stack needs.

> **Status: early development.** Milestone M3 (facility tier) works end to end: a building model,
> readings from MQTT, HTTP APIs and pushes, history in SQLite or Postgres over the NGSI-LD API,
> and access limited to parts of the building. Follow the [roadmap](docs/milestones.md).

## Why

- **One process to start.** SQLite and a local folder for a researcher with ten sensors;
  Postgres, S3 and OIDC for a facility team with a thousand.
- **Run it or extend it.** Use the binary with config files, or import it as a Go library
  to add your own collectors, harvesters and storage adapters.
- **Data in space.** Entities form a hierarchy (site, building, floor, room, device),
  each with a GPS or local position and an optional link to a node in a 3D model.
- **Standard API.** A documented subset of NGSI-LD, so existing tools can read your twin.

## Quickstart

You need Go 1.27 or later and [Mosquitto](https://mosquitto.org/download/), which provides
the `mosquitto` broker and the `mosquitto_pub` client. The commands below are for a POSIX
shell; on Windows, use Git Bash.

On Windows, add `C:\Program Files\mosquitto` to your PATH. The installer also runs Mosquitto
as a service on port 1883, so skip the `mosquitto` step below while that service is running.

Build Gemel and copy the example config:

```sh
git clone https://github.com/CePseudoBE/gemel.git
cd gemel
go build -o gemel ./cmd/gemel
cp gemel.example.yaml gemel.yaml
```

In a first terminal, start a local broker on port 1883:

```sh
mosquitto
```

In a second terminal, start Gemel:

```sh
./gemel -config gemel.yaml
```

Gemel loads the building model in `examples/building.yaml`: a site, a building, two floors and
three rooms, linked by `isPartOf`.

In a third terminal, publish a temperature reading on the topic mapped in `gemel.yaml`:

```sh
mosquitto_pub -t sensors/k205/temperature -m '{"value": 21.5}'
```

Read it back through the NGSI-LD API, with the floor the room is part of:

```sh
curl http://127.0.0.1:8080/ngsi-ld/v1/entities/urn:ngsi-ld:Room:k205
```

Or watch it live at <http://127.0.0.1:8080/?id=urn:ngsi-ld:Room:k205>, which refreshes every
2 seconds.

Every reading is kept in history. Publish two readings with their own observation times, then
ask for the hourly average, minimum and maximum:

```sh
mosquitto_pub -t sensors/k205/temperature -m '{"value": 20, "observedAt": "2026-01-01T10:10:00Z"}'
mosquitto_pub -t sensors/k205/temperature -m '{"value": 22, "observedAt": "2026-01-01T10:40:00Z"}'
curl "http://127.0.0.1:8080/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:k205?attrs=temperature&timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T11:00:00Z&options=aggregatedValues&aggrPeriodDuration=PT1H&aggrMethods=avg,min,max"
```

The `temperature` attribute holds one bucket from 10:00 to 11:00 with `avg` 21, `min` 20 and
`max` 22.

Sources read several properties from each JSON payload, from MQTT, from an HTTP API Gemel
polls, or from payloads pushed to Gemel. Stop Gemel with Ctrl+C, add the two example sources to
the config, and start it again with a push token and a status token:

```sh
cat >> gemel.yaml <<'END'
sources:
  - examples/sources/weather.yaml
  - examples/sources/meter.yaml
statusToken: ${GEMEL_STATUS_TOKEN}
END
export METER_TOKEN=$(openssl rand -hex 32) GEMEL_STATUS_TOKEN=$(openssl rand -hex 32)
./gemel -config gemel.yaml
```

The weather source polls [Open-Meteo](https://open-meteo.com/) at startup and then every 15
minutes, so the site soon has an outside temperature and wind speed. The meter source takes
pushed readings; in the third terminal, export the same `METER_TOKEN` and push one:

```sh
curl -X POST http://127.0.0.1:8080/ingest/meter \
  -H "Authorization: Bearer $METER_TOKEN" -H "Content-Type: application/json" \
  -d '{"power": {"kw": 42.5, "at": "2026-01-01T10:00:00Z"}}'
curl http://127.0.0.1:8080/ngsi-ld/v1/entities/urn:ngsi-ld:Site:solbosch
curl http://127.0.0.1:8080/ngsi-ld/v1/entities/urn:ngsi-ld:Building:k
```

`examples/sources/sparc.yaml` reads the latest observations of every public SPARC sensor, one
`Device` entity per sensor, created on its first reading, with one property per measurement. It
polls `${SPARC_URL}` every 30 seconds without authentication; add it under `sources:` and set
`SPARC_URL` to the SPARC API base URL before starting Gemel.

`GET /api/sources` shows what each source stored and skipped, and its last error:

```sh
curl -H "Authorization: Bearer $GEMEL_STATUS_TOKEN" http://127.0.0.1:8080/api/sources
```

Gemel serves plain HTTP: put it behind a TLS reverse proxy before tokens cross a network.
Custom Go collectors are shown in `examples/collector`.

Press Ctrl+C in the Gemel terminal to stop it.

## Facility setup

**Postgres.** Replace the `sqlite:` line of the config with `postgres: ${GEMEL_POSTGRES_URL}`.
For development, `docker compose up --wait` starts one on port 5433 (`GEMEL_POSTGRES_PORT`
changes the port):

```sh
export GEMEL_POSTGRES_URL='postgres://gemel:gemel@localhost:5433/gemel?sslmode=disable'
```

**Access control.** Without an `auth:` section, everyone who can reach Gemel reads every entity.
Hash a password (12 characters or more):

```sh
read -rs PASSWORD && printf '%s' "$PASSWORD" | ./gemel hash-password
```

Then add a user who reads one floor only:

```yaml
auth:
  publicURL: http://localhost:8080
  users:
    - name: ada
      passwordHash: "<the hash>"
      grants: [{role: viewer, under: "urn:ngsi-ld:Floor:k2"}]
```

Open <http://localhost:8080/login>: Ada sees the room `k205`, while `k105`, on another floor,
looks missing. API keys and OpenID Connect login are described in `gemel.example.yaml`.
`publicURL` must use https unless it is localhost; [SECURITY.md](SECURITY.md) lists what to check
before opening Gemel to a network.

## Roadmap

| Milestone | Goal |
| --- | --- |
| M0 | Walking skeleton: one MQTT source, SQLite, one entity over HTTP, one live page |
| M1 | Core model: entities, relationships, places, history |
| M2 | Ingestion: pull, push and MQTT from config files |
| M3 | Facility tier: Postgres, S3, OIDC, roles |
| M4 | v1 release |

Details and gates: [docs/milestones.md](docs/milestones.md). Design: [docs/architecture.md](docs/architecture.md).

## Contributing

Contributions are welcome once M0 lands. Read [CONTRIBUTING.md](CONTRIBUTING.md) first.

## License

[Apache License 2.0](LICENSE).
