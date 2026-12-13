# Running Linnet

Everything Linnet stores is in one directory, `LINNET_DATA_DIR`:

| Path            | What                                                    |
|-----------------|---------------------------------------------------------|
| `linnet.db`     | The SQLite database, with `-wal` and `-shm` beside it while running |
| `attachments/`  | Uploaded files, named by ID (unless they're in a bucket: see below) |
| `linnet.lock`   | Held while Linnet runs, so a second copy can't start    |

The only other thing to keep is the **secret key** (`LINNET_SECRET_KEY`).
It encrypts TOTP and identity-provider secrets in the database, and
attachments kept in a bucket, so a backup can't be used without it.

## Storage: use a local disk

SQLite's locking and write-ahead log need a local filesystem. On a network
share, two writers can corrupt the database, and a dropped connection can
lose committed data. Linnet won't start if the data directory is on NFS,
SMB/CIFS, AFS, Ceph or another network filesystem it recognises. It logs a
warning for FUSE and 9p mounts, where it can't tell what's underneath.

Local disks, RAID, LVM, ZFS, a VM's virtual disk and a Docker volume on the
host's disk are all fine. A Docker volume backed by an NFS driver is not.

## Attachments in an S3 bucket

Attachments can live in an S3-compatible bucket (AWS S3, Backblaze B2,
Cloudflare R2, Wasabi, MinIO…) instead of `attachments/`. Set it up in
**Administration → Attachment storage**: enter the bucket, test it, then
**Move attachments to the bucket**.

- The move copies every file in the background, then switches over. Linnet
  keeps serving: files are read from the old place until the copy is done,
  and uploads meanwhile go to both. A restart carries on where it left off;
  **Stop** leaves everything where it was.
- The old files are kept. Delete them yourself once you're happy.
- **Move attachments back to this server** reverses it. While files are in
  the bucket, only its keys can be changed; to use another bucket, move them
  back first.
- Linnet encrypts each file (AES-256-GCM, a key derived from
  `LINNET_SECRET_KEY` and the file's ID) before it leaves the server: the
  provider sees only sizes and IDs. **Without the secret key the files
  can't be read.** Uploads are encrypted in `attachments-staging/` in the
  data directory before they're sent.
- Give the key access to this bucket only (list, read, write, delete). Use
  a different bucket, or at least a different key, from the backups one.

**Backups then hold the database only**: the archive's manifest says
`"attachment_store": "s3"`. Turn on the bucket's versioning (or
replication) so that deleted and overwritten files can be recovered; a
lifecycle rule can expire old versions after, say, 90 days. A restore
points Linnet back at the same bucket. If you restore an older backup,
files deleted since then show as missing until you restore their earlier
versions in the bucket (the object key is the attachment ID, under
`<folder>/<first 2>/<next 2>/`).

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
- every attachment file the database refers to (none when attachments are
  in a bucket: see above);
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

**Scheduled backups.** Set them up under Administration, Backups. Choose:

- daily, or weekly on a chosen day, at a time in the instance time zone;
- how many archives to keep (older ones are deleted);
- one destination or both:
  - **a directory on the server**: another disk or a NAS mount, outside
    the data directory, writable by Linnet's account. Encryption is
    optional here. With Docker, mount a host directory into the container
    (see `compose.yaml`) and use the path inside it, such as `/backups`.
  - **an S3-compatible bucket**: AWS S3, Backblaze B2, Cloudflare R2,
    Wasabi, MinIO and so on. Copies there are always encrypted. Give the
    access key rights to this bucket only (list, upload, delete). Bucket
    versioning or object lock keeps deleted backups too, which helps if the
    key is ever stolen.

**Test destinations** writes and deletes a small file at each destination.
**Back up now** runs a backup straight away. The page lists recent runs,
with what happened at each destination. If Linnet was down at the
scheduled time, it runs once when it next starts. The metric
`linnet_backup_last_success_timestamp_seconds` is worth an alert:
`time() - linnet_backup_last_success_timestamp_seconds > 2 * 86400`.

Archives are named `linnet-backup-<time>.tar.gz`, with `.age` added when
encrypted. Pruning only ever deletes files with those names.

**Encrypted backups** are [age](https://age-encryption.org) files. Their
passphrase is derived from `LINNET_SECRET_KEY`, so there's no second secret
to keep, but keep the key somewhere other than the backups.
`linnet restore` decrypts them when `LINNET_SECRET_KEY` is set. To decrypt
by hand, run `linnet backup-key` to print the passphrase, then
`age -d linnet-backup-….tar.gz.age > backup.tar.gz`. `linnet backup --encrypt`
makes an encrypted archive from the command line.

cron or a systemd timer works too, if you'd rather schedule outside Linnet:

```cron
# crontab -e on the Docker host (% must be escaped in crontab)
15 2 * * * cd /srv/linnet && umask 077 && docker compose exec -T linnet /linnet backup - > /srv/backups/linnet-$(date -u +\%Y\%m\%dT\%H\%M\%SZ).tar.gz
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

Releases are on GitHub (<https://github.com/kate-0713/linnet/releases>):
Linux binaries for amd64 and arm64, a `SHA256SUMS` file with its signature,
SBOMs, and images at `ghcr.io/kate-0713/linnet:<version>`. Linnet checks for
a new release once a day and shows system admins a banner when one is out.
It never upgrades itself on its own. To turn the check off (it only asks GitHub which
release is newest; nothing about your server is sent), use Administration,
General, Updates.

1. Take a backup.
2. Replace the binary or image:
   - Docker: set the new version in `compose.yaml`, then
     `docker compose pull && docker compose up -d`.
   - Binary: download it and `SHA256SUMS`, check it with
     `sha256sum --ignore-missing -c SHA256SUMS`, replace the old binary,
     and restart the service.
3. Migrations run on start.

### Updating from the app (native installs)

When a newer release is out, Administration, General, Updates offers
**Install vX and restart** to system admins. It only ever runs when an
admin clicks it. It:

1. downloads `SHA256SUMS` and checks its signature against the release key
   built into Linnet;
2. downloads the binary for this machine, checks it against `SHA256SUMS`,
   and runs it once to check it reports the new version;
3. writes a backup to `<data dir>/backups/pre-update-<old version>-<time>.tar.gz`
   (the newest two are kept);
4. keeps the current binary beside it as `linnet.previous`, and moves the
   new one into its place;
5. shuts down like a normal stop, then starts the new binary in the same
   process. Migrations run, and everyone is back within seconds.

If any check fails, nothing changes and the page says why.

It needs the account Linnet runs as to be able to write the binary's
directory. It's not offered in the container image (pull the new image),
for Nix installs (update your configuration) or for development builds.

To go back: stop Linnet, `mv linnet.previous linnet`, and start it.
Rolling back one minor version is safe. Further back, restore the
pre-update backup with the old binary.

A systemd unit that allows this:

```ini
# /etc/systemd/system/linnet.service
[Service]
User=linnet
EnvironmentFile=/etc/linnet.env
ExecStart=/opt/linnet/linnet serve
Restart=on-failure
# The binary's directory is the linnet user's, so updates can replace it.
# /opt/linnet: owner linnet, mode 0755. The data directory: owner linnet, 0700.
ProtectSystem=strict
ReadWritePaths=/opt/linnet /var/lib/linnet
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

If you'd rather the service account couldn't change its own binary, leave
`/opt/linnet` owned by root. The page then says it can't update, and you
upgrade by hand as above.

To check an image's signature, use cosign 3 or newer:

```sh
cosign verify ghcr.io/kate-0713/linnet:<version> \
  --certificate-identity-regexp '^https://github.com/kate-0713/linnet/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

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
