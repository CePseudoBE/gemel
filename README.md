# Gemel

**A digital twin runtime in one Go binary.** Gemel keeps a live, spatial copy of real
places in sync with real data (sensors, APIs, MQTT) and serves it through an NGSI-LD API,
without the five services and gigabytes of RAM a classic stack needs.

> **Status: early development.** Milestone M1 (core model) works end to end: a building model
> with relationships and places, MQTT readings, and hourly history over the NGSI-LD API.
> Follow the [roadmap](docs/milestones.md).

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

Press Ctrl+C in the Gemel terminal to stop it.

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
