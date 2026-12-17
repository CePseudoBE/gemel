# Gemel

**A digital twin runtime in one Go binary.** Gemel keeps a live, spatial copy of real
places in sync with real data (sensors, APIs, MQTT) and serves it through an NGSI-LD API,
without the five services and gigabytes of RAM a classic stack needs.

A building model, readings from MQTT, HTTP APIs and pushes, history in SQLite or Postgres, alerts and
webhooks, access limited to parts of the building, and a live viewer, all in that one binary.

## Why

- **One process to start.** SQLite and a local folder for a researcher with ten sensors;
  Postgres, S3 and OIDC for a facility team with a thousand.
- **Run it or extend it.** Use the binary with config files, or import it as a Go library
  to add your own collectors and harvesters.
- **Data in space.** Entities form a hierarchy (site, building, floor, room, device),
  each with a GPS or local position and an optional link to a node in a 3D model.
- **Standard API.** A documented subset of NGSI-LD, so existing tools can read your twin.

## Quickstart

1. Download the archive for your system from the
   [releases page](https://github.com/CePseudoBE/gemel/releases), or build Gemel yourself (below).
2. Unpack it, open a terminal in its folder, and start Gemel:

   ```sh
   ./gemel -config examples/quickstart.yaml
   ```

   On Windows, unpack with `tar -xf` and the file name, and type `.\gemel.exe` instead of `./gemel`. On macOS, if
   the system refuses to open a downloaded program, run `xattr -d com.apple.quarantine gemel` first.

3. Open <http://127.0.0.1:8080>. The tree shows the example building: a site, a building, two floors and
   three rooms. Select **Solbosch campus**: its outside temperature and wind speed come live from
   [Open-Meteo](https://open-meteo.com/), polled every 15 minutes.
4. Select **Lab K2.05** and push a CO2 reading from a second terminal:

   ```sh
   curl -X POST http://127.0.0.1:8080/ingest/desk -H "Authorization: Bearer demo-demo-demo-demo" -H "Content-Type: application/json" -d '{"co2": 1200}'
   ```

   In PowerShell:

   ```powershell
   Invoke-WebRequest -UseBasicParsing -Method Post http://127.0.0.1:8080/ingest/desk -ContentType application/json -Headers @{Authorization = "Bearer demo-demo-demo-demo"} -Body '{"co2": 1200}'
   ```

   The value appears at once, and the alert `stuffy` turns true because it is above 1000.

Press Ctrl+C in the first terminal to stop Gemel. The data stays in `quickstart.db`, in the folder you started it from.

Everything the page shows comes from the [HTTP API](docs/api.md):

```sh
curl http://127.0.0.1:8080/ngsi-ld/v1/entities/urn:ngsi-ld:Room:k205
```

### Build from source

You need Go 1.27 or later:

```sh
git clone https://github.com/CePseudoBE/gemel.git
cd gemel
go build -o gemel ./cmd/gemel
```

On Windows, name it `gemel.exe`.

### Docker

Run the quickstart from the image, in the folder of the archive or in a clone. The container has its own network, so
Gemel must listen on every address there; the port stays limited to your machine:

```sh
export MSYS_NO_PATHCONV=1   # only for Git Bash on Windows, which rewrites the paths below
mkdir config
cp -r examples/building.yaml examples/sources config/
sed 's/127.0.0.1:8080/0.0.0.0:8080/' examples/quickstart.yaml > config/gemel.yaml
docker run -d --name gemel -p 127.0.0.1:8080:8080 -v gemel-data:/data -v "$PWD/config:/etc/gemel:ro" \
  ghcr.io/cepseudobe/gemel:1.0.0
docker logs gemel
```

The image runs as an unprivileged user that writes only to the `/data` volume: the database lands there, and the
folder of 3D files must be `/data/assets`. In the container, `localhost` is the container itself, so give `broker:`
and `postgres:` an address that it can reach. To build the image yourself, run `docker build -t gemel .` in a clone.

## Your own twin

Copy `gemel.example.yaml`, which describes every option, to `gemel.yaml`, and write your building model after
`examples/building.yaml`. Gemel applies the model at startup: edit a name, a place or a parent, restart, and the
stored entity follows with its history. Readings always win over the properties of the model, and an entity removed
from the model stays. The commands below are for a POSIX shell; on Windows, use Git Bash.

**MQTT.** The example config maps the topic `sensors/k205/temperature`. Start a broker such as
[Mosquitto](https://mosquitto.org/download/) on port 1883, then Gemel:

```sh
./gemel -config gemel.yaml
```

Publish a reading from another terminal:

```sh
mosquitto_pub -t sensors/k205/temperature -m '{"value": 21.5}'
```

**History.** Every reading is kept. Publish two readings with their own observation times, then
ask for the hourly average, minimum and maximum:

```sh
mosquitto_pub -t sensors/k205/temperature -m '{"value": 20, "observedAt": "2026-01-01T10:10:00Z"}'
mosquitto_pub -t sensors/k205/temperature -m '{"value": 22, "observedAt": "2026-01-01T10:40:00Z"}'
curl "http://127.0.0.1:8080/ngsi-ld/v1/temporal/entities/urn:ngsi-ld:Room:k205?attrs=temperature&timerel=between&timeAt=2026-01-01T10:00:00Z&endTimeAt=2026-01-01T11:00:00Z&options=aggregatedValues&aggrPeriodDuration=PT1H&aggrMethods=avg,min,max"
```

The `temperature` attribute holds one bucket from 10:00 to 11:00 with `avg` 21, `min` 20 and
`max` 22.

**Sources** read several properties from each JSON payload, from MQTT, from an HTTP API Gemel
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
echo "export METER_TOKEN=$METER_TOKEN GEMEL_STATUS_TOKEN=$GEMEL_STATUS_TOKEN"
./gemel -config gemel.yaml
```

The weather source polls [Open-Meteo](https://open-meteo.com/) at startup and then every 15
minutes, so the site soon has an outside temperature and wind speed. The meter source takes
pushed readings; in another terminal, paste the `export` line printed above and push one:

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

**Alerts and webhooks.** `alerts:` turns a limit into a true or false property, as `stuffy` above. A
[subscription](docs/api.md#subscriptions) calls a webhook when it changes. In Go, a `gemel.Harvester` derives any
other value.

**3D files.** Keep them in a folder or an S3 bucket:

```yaml
assets:
  folder: assets
```

Upload the GLB file that the `node` places of the model name. The viewer opens it, colors each node by a property or an
alert, live, and a click on a node selects its entity:

```sh
./gemel upload building-k.glb path/to/building-k.glb
```

With `auth:` set, an admin of the whole twin can also upload, replace and delete files in the viewer. Files compressed
with Draco or Meshopt, files with KTX2 textures and files with several scenes do not open in the viewer.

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
| M5 | The building in 3D in the viewer, model updates that keep history |
| M6 | Next: running unattended, with silent sensor alerts, metrics, retention, backup |
| M7 | A thousand sensors from a short config: topic patterns, limits, removal |

The API is documented in [docs/api.md](docs/api.md). Details and gates: [docs/milestones.md](docs/milestones.md). Design: [docs/architecture.md](docs/architecture.md).

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first.

## License

[Apache License 2.0](LICENSE).
