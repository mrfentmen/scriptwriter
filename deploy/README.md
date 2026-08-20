# Deploying ScriptWriter

Two supported layouts, both $0 storage (SQLite is a file on your host's
disk, not a managed service):

1. **Bare binary + systemd + Caddy** (the simple, cheap path)
2. **Docker container** behind any TLS-terminating reverse proxy

The app **refuses to start** without `SCRIPTWRITER_SESSION_SECRET`. There is
no default — that is deliberate.

## Prerequisites (both paths)

- A domain name pointing at your server (A/AAAA record).
- The Google OAuth client id + secret from the [Google Cloud Console]
  (OAuth consent screen → Credentials → OAuth client ID → Web application),
  with the authorized redirect URI set to
  `https://your-domain/auth/callback`.

[Google Cloud Console]: https://console.cloud.google.com/

## Path 1 — bare binary + systemd + Caddy

```bash
# 1. Build on your machine (or on the server):
make build                      # -> scriptwriting-app (static, pure Go)

# 2. Copy to the server:
scp scriptwriting-app root@server:/opt/scriptwriter/
mkdir -p /opt/scriptwriter
cp scriptwriting-app /opt/scriptwriter/

# 3. Env file — all KEY=value lines, no `export`:
cat > /etc/scriptwriter.env <<'EOF'
SCRIPTWRITER_SESSION_SECRET=<openssl rand -hex 32>
GOOGLE_OAUTH_CLIENT_ID=...
GOOGLE_OAUTH_CLIENT_SECRET=...
GOOGLE_OAUTH_REDIRECT_URL=https://your-domain/auth/callback
SCRIPTWRITER_DB=/opt/scriptwriter/scriptwriter.db
PORT=8080
ADSENSE_CLIENT=ca-pub-...        # optional: real ads instead of placeholders
ADSENSE_SLOT=...                 # optional
EOF

# 4. Install the unit (from deploy/scriptwriter.service) and start:
cp deploy/scriptwriter.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now scriptwriter
journalctl -u scriptwriter -f   # watch logs

# 5. Caddy for HTTPS (from deploy/Caddyfile):
cp deploy/Caddyfile /etc/caddy/Caddyfile   # edit the domain first
systemctl enable --now caddy
```

Verify: `curl -fsS https://your-domain/healthz` → `ok`. Then run
`make smoke BASE_URL=https://your-domain` — it checks the public surface
(headers, gzip, ads slot, legal pages, branded 404s).

## Path 2 — Docker

```bash
docker build -t scriptwriter .
docker run -d --name scriptwriter \
  -p 8080:8080 \
  -v /opt/scriptwriter:/root \
  -e SCRIPTWRITER_SESSION_SECRET="$(openssl rand -hex 32)" \
  -e GOOGLE_OAUTH_CLIENT_ID=... \
  -e GOOGLE_OAUTH_CLIENT_SECRET=... \
  -e GOOGLE_OAUTH_REDIRECT_URL=https://your-domain/auth/callback \
  -e SCRIPTWRITER_DB=/root/scriptwriter.db \
  --restart unless-stopped \
  scriptwriter
```

The image ships a `HEALTHCHECK` that curls `/healthz` (DB-reachable check),
so `docker ps` shows `(healthy)` and orchestrators get liveness + readiness
from one probe. Terminate TLS with Caddy/nginx in front — cookies are
`Secure`.

## Backups

`scripts/backup.sh <db-path> <backup-dir> [keep]` snapshots the SQLite file
with `sqlite3` (consistent even under WAL) and prunes to `keep` copies.
Point a cron or systemd timer at it:

```
# /etc/cron.d/scriptwriter-backup
15 3 * * * root /opt/scriptwriter/scripts/backup.sh /opt/scriptwriter/scriptwriter.db /opt/scriptwriter/backups 5
```

## Upgrading

```bash
systemctl stop scriptwriter
make build && scp scriptwriting-app server:/opt/scriptwriter/
systemctl start scriptwriter
```

Migrations run automatically at startup; the DB file is backward compatible.

## Restoring from a backup

```bash
systemctl stop scriptwriter                     # required — see below
/opt/scriptwriter/scripts/restore.sh /opt/scriptwriter/backups/scriptwriter-2026-08-20T030000.db --yes
systemctl start scriptwriter
```

`restore.sh` refuses to run while the app is writing (it checks for a WAL
file), snapshots the current database first (`*.pre-restore-*`), and needs
an explicit `--yes`. There is no `-f`; replacing the live database is a
moment of truth.

## Container security

The image runs as an unprivileged user (`scriptwriter`, uid 10001) with the
DB under `/home/scriptwriter`. If you mount a volume for the database,
chown it to that uid: `docker run -v /opt/scriptwriter:/home/scriptwriter`
works when `/opt/scriptwriter` is writable by uid 10001 (`chown 10001:10001`
on the host).
