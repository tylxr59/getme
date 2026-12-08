# AGENTS.md

## Stack

Single Go binary (no CGO, pure-Go `modernc.org/sqlite`) with vanilla JS embedded in the binary and no frontend build step. See [docs/architecture.md](docs/architecture.md) and [docs/api.md](docs/api.md).

## Commands

```sh
go run ./cmd/getme                 # dev server on :8080, data in ./data
go test -race ./...                # server tests
node --test tests/web.test.js      # browser client tests
docker build -t getme .            # container image
```

## Conventions and pitfalls

- **Keep `docs/api.md` in sync.** External clients ([getme-for-pebble](https://github.com/tylxr59/getme-for-pebble) and [CookMe](https://github.com/tylxr59/CookMe)) depend on the `/api` contract, especially the offline sync endpoints and idempotent `POST /api/list/operations`. Do not break response shapes or operation-ID deduplication.
- **No frontend build step.** Keep the browser app plain JS without bundlers or npm build pipelines.
- **No shell in container + automatic UID drop.** The image starts as root only to match the data directory owner (or `PUID`/`PGID`, falling back to UID 65532) before opening SQLite. CLI tools (`users`, `reset-password`, `healthcheck`) are subcommands on the `getme` binary.
- **Security defaults.** Passwords use bcrypt; session cookies and API tokens are hashed at rest. Cross-origin mutations stay blocked by default even on open lists (only allowed when explicitly toggled on an open list).
- **Legacy v2 database import.** Startup must continue migrating getme 2 SQLite databases cleanly without losing item order or checked state.

## Releases

Push a `v<version>` tag. `.github/workflows/release.yml` runs tests, publishes multi-arch images (`amd64`, `arm64`, `arm/v7`) to `ghcr.io/tylxr59/getme` (`latest`, major, minor, exact), and attaches standalone binaries to a GitHub Release with generated notes.
