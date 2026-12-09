# Linnet

A lightweight, self-hosted helpdesk and ITSM tool: recurring tickets,
departments with their own roles, public replies and private notes, in one Go
binary plus PostgreSQL. It is built to run on under an hour of admin a month.

> **Status:** early development. Not ready for production use.

## Design in one paragraph

One static binary serves the REST API (`/api/v1`) and the embedded Svelte UI.
PostgreSQL is the only datastore: it also handles full-text search and
background-job coordination (advisory locks). There is no Redis, no queue and
no sidecar. Migrations are embedded and applied on start.

## Running

```sh
cp .env.example .env    # then set LINNET_SECRET_KEY
set -a; . ./.env; set +a
make run
```

| Variable              | Required | Default | Notes                                                        |
|-----------------------|----------|---------|--------------------------------------------------------------|
| `LINNET_DATABASE_URL` | yes      |         | Postgres 16 or newer                                         |
| `LINNET_BASE_URL`     | yes      |         | Public URL; `https` turns on Secure cookies                  |
| `LINNET_SECRET_KEY`   | yes      |         | ≥ 32 bytes; encrypts secrets at rest, so back it up          |
| `LINNET_LISTEN_ADDR`  | no       | `:8080` |                                                              |
| `LINNET_DATA_DIR`     | no       | `data`  | Attachments live in `attachments/` here; back it up with the database |

On first start with an empty database, Linnet logs a one-time **setup
token**. Open Linnet in a browser and the setup page asks for it, then
creates the first admin and department (or use `POST /api/v1/setup`).

`make run` builds the web UI (Node 22) and embeds it in the binary;
`make build-go` builds the API alone, which then serves a short notice
instead of the UI.

Commands: `linnet serve` (default), `linnet migrate`, `linnet version`.

Probes: `/healthz` (liveness) and `/readyz` (database reachable).

## Development

```sh
make test        # unit + integration tests (needs Docker for Testcontainers)
make test-short  # unit tests only
make lint        # golangci-lint v2
make web-check   # UI: type check, formatting, unit tests
```

The UI is a SvelteKit single-page app in `web/` (Svelte 5, Bits UI). For
live reloading, run the server (`make run`) and, in `web/`, `npm run dev`:
Vite proxies `/api` to `localhost:8080` (or `LINNET_API`).

Integration tests start one Postgres container per test binary and give
each test its own database. To use an existing server instead, set
`LINNET_TEST_DATABASE_URL` to an admin connection string (a role that can
`CREATE DATABASE`).

## Licence

[AGPL-3.0-or-later](LICENSE). Every file carries an SPDX header or is
listed in [`REUSE.toml`](REUSE.toml), following the [REUSE](https://reuse.software)
specification.
