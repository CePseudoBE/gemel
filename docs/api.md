# HTTP API

Gemel serves a subset of [NGSI-LD](https://www.etsi.org/deliver/etsi_gs/CIM/001_099/009/) under
`/ngsi-ld/v1/`, plus a few routes of its own. NGSI-LD routes outside this page, and
unknown parameters of the entity list, answer `501 Not Implemented`. Other routes ignore parameters they do not know.

## Access

Without `auth:` in the config, every reading route is open and subscriptions are refused, and so is managing 3D files. With it, send
the session cookie of `/login` or `Authorization: Bearer <API key>`:

- no login or key: `401`
- an entity outside your grants: `404`, as if it did not exist. Lists, counts and streams leave it out.
- too many requests at once for history, entity lists, streams or 3D files: `503` with `Retry-After`.

Log out, or see who you are, at `/login`.

## Entities

`GET /ngsi-ld/v1/entities/{id}` returns one entity with its current values:

```json
{
  "id": "urn:ngsi-ld:Room:k205",
  "type": "Room",
  "isPartOf": {"type": "Relationship", "object": "urn:ngsi-ld:Floor:k2"},
  "co2": {"type": "Property", "value": 640, "unitCode": "59", "observedAt": "2026-01-01T10:00:00Z"}
}
```

`GET /ngsi-ld/v1/entities` lists entities ordered by ID. Every parameter that is set must match:

| Parameter | Meaning |
| --- | --- |
| `type=Room,Floor` | One of these types, at most 16 |
| `q=co2>=1000;bookable==true` | Conditions joined by `;`, at most 16: an attribute that exists (`co2`) or one compared with `==`, `!=`, `<`, `<=`, `>`, `>=` to a number, `true`, `false`, a `"text"` or, for a relationship, an entity ID (`isPartOf==urn:ngsi-ld:Floor:k2`) |
| `georel=within&geometry=Polygon&coordinates=[[[4.3,50.8],[4.4,50.8],[4.4,50.9],[4.3,50.9],[4.3,50.8]]]` | Inside a rectangle of meridians and parallels, longitude first |
| `limit=100&offset=200` | One page: 20 by default, at most 1000 |
| `count=true` | The number of matches in the `NGSILD-Results-Count` header |

URL-encode `;` as `%3B`. Local places count in an area query when you may read the ancestor whose anchor places them.

```sh
curl "http://127.0.0.1:8080/ngsi-ld/v1/entities?type=Room&q=co2%3E=1000"
```

## History

`GET /ngsi-ld/v1/temporal/entities/{id}` needs `attrs` (at most 16 names), `timerel=between`, `timeAt`
and `endTimeAt`. It returns every value, over at most 7 days, 100,000 values and 8 MB of text; a longer
answer is refused with `400`. With `options=aggregatedValues`,
`aggrPeriodDuration=PT1H` and `aggrMethods` among `avg,min,max,totalCount`, it returns hourly values,
over at most 400 days.

## Subscriptions

A subscription calls your webhook when a matching change is stored. It needs `auth:` and an admin grant over the
whole twin. There are at most 100.

```sh
curl -X POST http://127.0.0.1:8080/ngsi-ld/v1/subscriptions \
  -H "Authorization: Bearer $GEMEL_ADMIN_KEY" -H "Content-Type: application/json" \
  -d '{"type": "Subscription", "entities": [{"type": "Room"}], "watchedAttributes": ["co2Alert"],
       "notification": {"endpoint": {"uri": "https://example.org/hook"}}}'
```

- `entities` (a `type`, or a `type` and an `id`) and `watchedAttributes` limit the changes; set at least one.
- `GET` on `/ngsi-ld/v1/subscriptions` and `/ngsi-ld/v1/subscriptions/{id}` reads them, `DELETE` removes one.
- Each call is a `Notification` whose `data` holds the changed entities with their changed properties only.
- Answer with a 2xx status within 10 seconds. Connection errors, 5xx and 429 get two more tries, after 1 and 5
  seconds. Redirects are not followed.
- Calls may be lost: after the last try, when 1000 wait for one endpoint (the oldest go first), and when Gemel
  stops. Read the entity again if you need certainty.

## Live changes

`GET /api/stream` sends [server-sent events](https://developer.mozilla.org/docs/Web/API/Server-sent_events).
`?under={id}` limits them to an entity and everything that is part of it. Each event is an entity with the one
property that changed:

```sh
curl -N "http://127.0.0.1:8080/api/stream?under=urn:ngsi-ld:Floor:k2"
```

Late readings are sent too: compare `observedAt` before you replace a value. Missed events are not sent again, so
read the entities each time the stream opens. Gemel closes a stream that cannot keep up.

## Places and 3D files

`GET /api/places/{id}` returns the place of an entity as the building model file writes it: `gps`, `local`,
`node`, or `{}` without one. `GET /api/places` returns the places of every entity you may read, by entity ID; entities
without a place are left out.

When `node.hasFile` is true, `GET /api/places/{id}/file` leads to the 3D file: follow its redirect, which expires after
one minute. With S3, Gemel passes the file on itself, so nobody else needs access to the bucket. The answer is `404`
until someone uploads the file. Whoever may read an entity may read the whole file that its place names.

Admins of the whole twin manage the files, with `auth:` and `assets:` configured:

| Route | Purpose |
| --- | --- |
| `GET /api/files` | Name, size in bytes and last change of every file |
| `PUT /api/files/{name}` | Store the request body under this name, replacing any previous file; at most 1 GiB, within 15 minutes, two at a time |
| `DELETE /api/files/{name}` | Remove the file |

```sh
curl -T building-k.glb -H "Authorization: Bearer $GEMEL_ADMIN_KEY" http://127.0.0.1:8080/api/files/building-k.glb
```

## Other routes

| Route | Purpose |
| --- | --- |
| `POST /ingest/{source}` | Readings for a push source, with its token |
| `GET /api/sources` | What each source stored and skipped: the status token, or an admin of the whole twin |
| `GET /api/access` | Whether `/login` exists, and whether you may manage the 3D files |
| `GET /healthz` | 200 while Gemel runs |
| `GET /readyz` | 200 while the database answers, else 503 |
