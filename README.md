# Linnet

A lightweight, self-hosted helpdesk and ITSM tool: recurring tickets,
departments with their own roles, public replies and private notes, in one Go
binary with an embedded SQLite database. It is built to run on under an hour of
admin a month.

> **Status:** early development. Not ready for production use.

## Design in one paragraph

One static binary serves the REST API (`/api/v1`) and the embedded Svelte UI.
Its state is one SQLite database (through the pure-Go `modernc.org/sqlite`
driver) and the attachments, both in the data directory; SQLite's FTS5 does the
full-text search. There is no database server, no Redis, no queue and no
sidecar. Migrations are embedded and applied on start.

## Running

```sh
cp .env.example .env    # then set LINNET_SECRET_KEY
set -a; . ./.env; set +a
make run
```

| Variable              | Required | Default | Notes                                                        |
|-----------------------|----------|---------|--------------------------------------------------------------|
| `LINNET_BASE_URL`     | yes      |         | Public URL; `https` turns on Secure cookies                  |
| `LINNET_SECRET_KEY`   | yes      |         | ≥ 32 bytes; encrypts secrets at rest, so back it up          |
| `LINNET_LISTEN_ADDR`  | no       | `:8080` |                                                              |
| `LINNET_DATA_DIR`     | no       | `data`  | All state: `linnet.db` and `attachments/`. Must be a local disk: Linnet refuses to start on a network share |

Linnet holds a lock on the data directory while it runs, so a second process
pointed at the same directory refuses to start.

On first start with an empty database, Linnet logs a one-time **setup
token**. Open Linnet in a browser and the setup page asks for it, then
creates the first admin and department (or use `POST /api/v1/setup`).

`make run` builds the web UI (Node 22) and embeds it in the binary;
`make build-go` builds the API alone, which then serves a short notice
instead of the UI.

Commands: `linnet serve` (default), `linnet migrate`, `linnet backup`,
`linnet restore`, `linnet healthcheck`, `linnet version`.

Probes: `/healthz` (liveness) and `/readyz` (database reachable).

With Docker: `docker compose up -d` builds the image and runs it with the
data in a named volume. [OPERATIONS.md](OPERATIONS.md) covers storage,
backups, restores and upgrades.

## Development

```sh
make test        # unit + integration tests (each on its own SQLite database)
make test-short  # the same tests without the race detector (faster)
make lint        # golangci-lint v2
make web-check   # UI: type check, formatting, unit tests
make e2e         # browser tests against the real binary (Playwright)
```

`make e2e` builds the binary, starts it on a throwaway data directory and
port 18080, seeds it through the API (an admin with two-factor, a second
department, a ticket, a technician and a requester) and runs `web/e2e` in
Chromium: first-run setup and sign-in (on a second instance, port 18081),
invites and membership, a ticket's life including internal-note isolation,
search, administration and the recurring scheduler, and every page's menus.
It takes about two minutes, most of it waiting for the scheduler. Install the browser
once with `cd web && npx playwright install chromium`; where Playwright's
browser can't run (NixOS), set `LINNET_E2E_CHROME` to an installed Chrome
or Chromium instead.

The UI is a SvelteKit single-page app in `web/` (Svelte 5, Bits UI). For
live reloading, run the server (`make run`) and, in `web/`, `npm run dev`:
Vite proxies `/api` to `localhost:8080` (or `LINNET_API`).

Integration tests use `internal/testutil/storetest`: each test gets a fresh,
migrated SQLite database in a temporary directory, so they need nothing
installed and run in parallel.

## Licence

[AGPL-3.0-or-later](LICENSE). Every file carries an SPDX header or is
listed in [`REUSE.toml`](REUSE.toml), following the [REUSE](https://reuse.software)
specification.
