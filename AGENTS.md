# AGENTS.md — Gemel

Gemel is a self-hostable digital twin runtime: a single Go binary and an importable
library (`github.com/CePseudoBE/gemel`). Read `CONTRIBUTING.md` (including the AI policy)
and `docs/architecture.md` before changing code.

## Commands

- Go 1.27+. `make tools` installs the pinned dev tools and git hooks.
- `make check`: build, vet, golangci-lint, unit tests. Must pass before any PR.
- `make test-integration`: Postgres, S3 and MQTT through testcontainers (needs Docker).
- `make bench`: performance claims in PRs must cite benchstat output.

## Architecture (enforced by depguard and `internal/archtest`; CI fails on violations)

- `core/` imports the standard library only.
- Ports `store/`, `cache/`, `objectstore/`, `bus/` are interfaces that import only `core`.
- Adapters live in `internal/<port>/<impl>/` and import only `core` and their own port:
  never each other, never `api`, `ingest`, `process`, `auth` or `web`.
- `internal/ingest`, `internal/process`, `internal/api` and `internal/auth` depend on ports,
  never on adapters.
- Only the root `gemel` package and `cmd/gemel` construct adapters.
- New dependencies need an issue first.

## Testing

- `core`: test-first, table-driven, standard `testing` package only.
- Every adapter passes its port's contract suite (`store/storetest`, ...).
  Never change a suite to make an adapter pass.
- HTTP through `httptest`; MQTT through an embedded broker; one end-to-end test per milestone gate.
- No `time.Sleep` for synchronization: use channels, polling with a deadline, or `testing/synctest`.

## Conventions

- gofumpt and goimports; wrap errors with `%w`; `context.Context` first for I/O; `log/slog`; no globals.
- Comments are rare: one line, only where the code is not obvious, and they explain *why*,
  never *what*. Exported identifiers get a one-sentence doc comment.
- Simple code over clever code. No speculative abstractions.
- Conventional Commits with a DCO sign-off (`git commit -s`). Agents commit only when the
  contributor asks; the sign-off is the contributor's own certification. No co-author or AI trailers.
- Never rewrite published history, force push, or skip git hooks (`--no-verify`).
- Do not edit CI, lint or release configuration in feature PRs.
