# Running Linnet

Everything Linnet stores is in one directory, `LINNET_DATA_DIR`:

| Path            | What                                                    |
|-----------------|---------------------------------------------------------|
| `linnet.db`     | The SQLite database, with `-wal` and `-shm` beside it while running |
| `attachments/`  | Uploaded files, named by ID                             |
| `linnet.lock`   | Held while Linnet runs, so a second copy can't start    |

The only other thing to keep is the **secret key** (`LINNET_SECRET_KEY`).
It encrypts TOTP and identity-provider secrets in the database, so a backup
can't be used without it.

## Storage: use a local disk

SQLite's locking and write-ahead log need a local filesystem. On a network
share, two writers can corrupt the database, and a dropped connection can
lose committed data. Linnet won't start if the data directory is on NFS,
SMB/CIFS, AFS, Ceph or another network filesystem it recognises. It logs a
warning for FUSE and 9p mounts, where it can't tell what's underneath.

Local disks, RAID, LVM, ZFS, a VM's virtual disk and a Docker volume on the
host's disk are all fine. A Docker volume backed by an NFS driver is not.

## With Docker Compose

```sh
cp .env.example .env      # set LINNET_BASE_URL and LINNET_SECRET_KEY
docker compose up -d
docker compose logs linnet   # first start: the setup token
```

The data is in the `linnet-data` named volume. The container runs as an
unprivileged user on a read-only root filesystem. Its health check runs
`linnet healthcheck`, which asks `/readyz`.

The port is published on `127.0.0.1` only. Put a TLS-terminating reverse
proxy in front, and set `LINNET_BASE_URL` to its `https://` address so that
cookies are marked Secure.

## Backups

`linnet backup` writes one `.tar.gz` file containing:

- a consistent copy of the database, taken with SQLite's `VACUUM INTO`;
- every attachment file the database refers to;
- a manifest recording the Linnet and schema versions.

The backup runs while Linnet keeps serving. It doesn't block writes for
longer than a normal read.

```sh
# Docker: write the archive to the host
umask 077
docker compose exec -T linnet /linnet backup - > linnet-$(date -u +%Y%m%dT%H%M%SZ).tar.gz

# Binary: needs only LINNET_DATA_DIR. With no file name, it writes
# linnet-backup-<time>.tar.gz in the current directory.
LINNET_DATA_DIR=/var/lib/linnet linnet backup /srv/backups/linnet-$(date -u +%Y%m%dT%H%M%SZ).tar.gz
```

The archive is created with mode 0600 and never overwrites an existing
file. If the backup fails, no partial file is left behind.

Copying `linnet.db` while Linnet runs is **not** a backup. Without its
`-wal` file the copy can be missing recent changes, and it can be corrupt.
A disk or VM snapshot is safe only if it captures the whole data directory
at a single instant.

**What to keep, and where.** The archive contains password hashes, ticket
content and encrypted secrets. Store it as carefully as the live server.
Keep the secret key somewhere else, such as a password manager. Anyone who
has both the archive and the key can decrypt the secrets. Encrypt any copy
you send off the machine.

**Scheduling.** Linnet doesn't schedule its own backups yet. Use cron or a
systemd timer on the host, for example nightly:

```cron
# crontab -e on the Docker host (% must be escaped in crontab)
15 2 * * * cd /srv/linnet && umask 077 && docker compose exec -T linnet /linnet backup - > /srv/backups/linnet-$(date -u +\%Y\%m\%dT\%H\%M\%SZ).tar.gz
# keep 30 days
45 2 * * * find /srv/backups -name 'linnet-*.tar.gz' -mtime +30 -delete
```

If a backup reports `attachments recorded in the database had no file`,
someone deleted files from `attachments/` by hand. The archive is still
consistent: those attachments are listed but have no file.

**Test your restores.** Restore into a scratch directory now and then (see
below) and start Linnet against it.

## Restore

Restore needs Linnet **stopped**. It takes the same lock as the server and
refuses if Linnet is running.

```sh
# Docker
docker compose stop linnet
docker compose run --rm -T linnet restore --force - < linnet-20261210T021500Z.tar.gz
docker compose start linnet

# Binary
systemctl stop linnet
LINNET_DATA_DIR=/var/lib/linnet linnet restore --force /srv/backups/linnet-20261210T021500Z.tar.gz
systemctl start linnet
```

Restore unpacks and checks the whole archive before it touches anything.
It checks every entry's name, the database's integrity, the schema version
and the attachment count. A damaged or tampered archive is rejected and
leaves the data directory as it was.

Without `--force`, restore works only into an empty data directory. With
`--force`, the current `linnet.db`, its `-wal` and `-shm` files and
`attachments/` are **renamed**, not deleted, with a
`.pre-restore-<time>` suffix. Delete them once you're happy with the
restore. To undo it, stop Linnet and rename them back, all four together.

Then restore opens the database. This applies any migrations newer than the
backup and rebuilds the search indexes if needed. A backup from a **newer**
Linnet than the binary doing the restore is refused: upgrade first.

Use the same `LINNET_SECRET_KEY` as when the backup was taken. With a
different key, TOTP and single sign-on stop working until they are set up
again.

## Monitoring

`/healthz` answers while the process is up, and `/readyz` while the
database is reachable. Neither needs signing in.

**Prometheus metrics** are at `/metrics`, off by default. A system admin
turns them on under Administration, General, which shows a scrape token
once. While metrics are off, `/metrics` answers 404; with a wrong or
missing token, 401. Point Prometheus at Linnet with the token:

```yaml
scrape_configs:
  - job_name: linnet
    scheme: https
    static_configs:
      - targets: [help.example.org]
    authorization:
      credentials: lnm_…   # the token from the admin page
```

Worth alerting on:

| Metric | Meaning |
|---|---|
| `up == 0` | Linnet is down, or the token was replaced or metrics turned off. |
| `linnet_outbox_oldest_pending_seconds > 3600` | Notifications (webhooks, Matrix, email) are stuck. |
| `linnet_inbound_errors > 0` | A department mailbox or alert source is failing. |
| `linnet_sla_breached` | Unresolved tickets past their SLA. |
| `process_resident_memory_bytes > 150e6` | Over the memory target. |
| `rate(linnet_http_requests_total{code=~"5.."}[5m]) > 0` | Server errors. |

Departments are labelled by slug; archived departments are left out.
Request metrics are labelled by route pattern (`/api/v1/tickets/{n}`),
never by full URL, so they stay few.

## Upgrades

1. Take a backup.
2. Replace the binary or image (`docker compose pull` or
   `docker compose build`, then `docker compose up -d`).
3. Migrations run on start.

Schema changes are expand-then-contract, so going back one minor version
is safe: run the previous binary or image against the same data. To go
back further, stop Linnet and restore the backup from step 1 with the
older binary. `linnet restore` refuses a backup whose schema is newer than
the binary doing the restore, so restore with the version that took the
backup (or later).

## Moving to a new server

Take a backup on the old server, then stop it. Copy the archive and the
secret key across, restore into an empty data directory on the new server,
and start Linnet.
