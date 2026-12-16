# Security policy

## Supported versions

Gemel is in early development. Until v1.0, only the latest release receives security fixes.

## Running Gemel on a network

- Set `auth:`. Without it, everyone who can reach Gemel reads every entity and its history.
- Put Gemel behind a TLS reverse proxy, since it serves plain HTTP, and make it listen on an
  address that only the proxy reaches.
- Limit the rate of `/login` and the paths below it in the proxy. Gemel checks only a few logins
  at a time to protect itself, so a flood can keep people from logging in.
- Keep password hashes, tokens and the OIDC client secret in the environment (`${NAME}`).
- Sessions last 12 hours and live in memory: a restart logs everyone out, and a person removed at
  the OIDC provider keeps access until the session ends. Restart Gemel to cut access at once.
- An entity that someone may read names its parent and its other relationships, even when they are
  outside what that person may read.

## Reporting a vulnerability

Please **do not open a public issue**. Use GitHub's private vulnerability reporting:
go to the repository's **Security** tab, then **Report a vulnerability**.

Include what you found, how to reproduce it, and the impact you expect.
You will get an acknowledgement within 72 hours. We will agree on a disclosure date
together once a fix is ready.
