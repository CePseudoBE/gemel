# Gemel

**A digital twin runtime in one Go binary.** Gemel keeps a live, spatial copy of real
places in sync with real data (sensors, APIs, MQTT) and serves it through an NGSI-LD API,
without the five services and gigabytes of RAM a classic stack needs.

> **Status: early development.** Milestone M0 (walking skeleton) is in progress.
> Nothing here is usable yet. Follow the [roadmap](docs/milestones.md).

## Why

- **One process to start.** SQLite and a local folder for a researcher with ten sensors;
  Postgres, S3 and OIDC for a facility team with a thousand.
- **Run it or extend it.** Use the binary with config files, or import it as a Go library
  to add your own collectors, harvesters and storage adapters.
- **Data in space.** Entities form a hierarchy (site, building, floor, room, device),
  each with a GPS or local position and an optional link to a node in a 3D model.
- **Standard API.** A documented subset of NGSI-LD, so existing tools can read your twin.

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
