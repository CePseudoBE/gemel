# Security policy

## Supported versions

Only the latest release receives security fixes.

## Running Gemel on a network

- Set `auth:`. Without it, everyone who can reach Gemel reads every entity and its history.
- Put Gemel behind a TLS reverse proxy, since it serves plain HTTP, and make it listen on an
  address that only the proxy reaches.
- Limit the rate of `/login` and the paths below it in the proxy. Gemel checks only a few logins
  at a time to protect itself, so a flood can keep people from logging in.
- Keep password hashes, tokens, the MQTT password and the OIDC client secret in the environment (`${NAME}`).
- Sessions last 12 hours and live in memory: a restart logs everyone out, and a person removed at
  the OIDC provider keeps access until the session ends. Restart Gemel to cut access at once.
- An entity that someone may read names its parent and its other relationships, even when they are
  outside what that person may read.
- Anyone who may read one room of a building model gets the whole 3D file its place names. Split the file
  when that is too much. A link works for whoever holds it, for one minute.
- Run `gemel upload` as the user that runs Gemel: files in the assets folder are readable by their owner only.
- Gemel serves at most 100 live streams and does not limit how many one person opens. Limit connections
  per address in the proxy.
- An admin of the whole twin can create subscriptions, which make Gemel call any http or https address it
  can reach, on private networks too. Subscriptions do not work without `auth:`.
- A subscription outlives the admin who created it. After removing an admin, review
  `GET /ngsi-ld/v1/subscriptions` and delete what is no longer wanted. The log names the host of each
  new webhook, and counts the stored ones at startup.

## Reporting a vulnerability

Please **do not open a public issue**. Use GitHub's private vulnerability reporting:
go to the repository's **Security** tab, then **Report a vulnerability**.

Include what you found, how to reproduce it, and the impact you expect.
You will get an acknowledgement within 72 hours. We will agree on a disclosure date
together once a fix is ready.
