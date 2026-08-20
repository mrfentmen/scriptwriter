# ScriptWriter

Write movie scripts in screenplay format, export them as **auto-formatted
plain .txt files**, and keep writing in any text editor. Google sign-in, $0
storage (SQLite is a file, not a service), offline-first editing, and a
one-click .txt export that is your durable, portable copy.

- **Stack:** Go 1.25 single static binary, pure-Go SQLite (`modernc.org/sqlite`), no framework, no frontend build step.
- **Auth:** Google OAuth. No password storage, no email verification flows to run.
- **Storage:** Hybrid. Every keystroke is cached in the browser (`localStorage`) so editing works offline; a debounced save syncs to the server database when online. Server SQLite is free — a file on your host's disk.
- **Export:** `.txt` (auto-formatted screenplay layout, lossless — no line is ever dropped), raw `.fountain`, **FDX** (Final Draft XML), **HTML** (self-contained, print-friendly), **PDF** (Courier 12pt, 1" margins, dependency-free, title page, **Letter or A4**), a **per-script JSON backup** (metadata + content + history), **Export all** (every script as a formatted .txt in one `.zip`), and a full **account export** (`export-account`) that dumps your profile + scripts + version history as JSON — nothing is ever locked in at any granularity. FDX files also **import** back into the editor.
- **Writer tools:** share read-only links (revocable, with .txt + PDF downloads), autosave version history with restore + compare, a scene/character index (Stats) with a 7-day writing trend, word-goal progress + a daily word tracker, keyboard shortcuts (Tab indent, Cmd/Ctrl+B/I bold/italic, Cmd/Ctrl+F find, Cmd/Ctrl+S save), focus mode, bulk delete + trash with bulk restore, client-side list sorting, full-text search with result highlighting, and a manual dark-mode toggle on top of `prefers-color-scheme`. "Log out everywhere" is on the Account page.
- **Beginner on-ramp:** six one-click starter **templates** (feature film, TV pilot, short film, stage play, YouTube, blank) offered in a picker modal when you create a script; a **formatting toolbar** that inserts scene headings, action, character cues, dialogue, parentheticals, and transitions at the cursor — no Fountain syntax needed; a **"How to write" cheat sheet** dialog explaining each element with a live example; and a **beat-sheet starter** that turns six answers (hero, goal, obstacle, setting, stakes, ending) into a scene-by-scene first-draft skeleton.

## Quick start

```bash
# 1. Required env vars
export SCRIPTWRITER_SESSION_SECRET="$(openssl rand -hex 32)"
export GOOGLE_OAUTH_CLIENT_ID="your-client-id"          # from Google Cloud Console
export GOOGLE_OAUTH_CLIENT_SECRET="your-client-secret"
export GOOGLE_OAUTH_REDIRECT_URL="http://localhost:8080/auth/callback"

# 2. Run
make dev            # or: go run .
# open http://localhost:8080
```

The app **refuses to start** without `SCRIPTWRITER_SESSION_SECRET` — that is
deliberate (a default secret would be forgeable by anyone who read the
source). `make dev` generates one for local work.

> Note: session cookies are `Secure`, so over plain `http://localhost` the
> cookie is not sent. For local testing either serve behind HTTPS or use a
> proxy like `ngrok http 8080` / Caddy. In production you must terminate TLS.

## Environment variables

| Variable | Required | Purpose |
|---|---|---|
| `SCRIPTWRITER_SESSION_SECRET` | yes | HMAC key for session cookies. No default. |
| `GOOGLE_OAUTH_CLIENT_ID` | for login | Google OAuth client id |
| `GOOGLE_OAUTH_CLIENT_SECRET` | for login | Google OAuth client secret |
| `GOOGLE_OAUTH_REDIRECT_URL` | for login | Must match the authorized redirect URI in the Google console |
| `GOOGLE_OAUTH_REDIRECT_WORKSPACE` | no | Post-login landing (default `/scripts`) |
| `SCRIPTWRITER_DB` | no | SQLite file path (default `scriptwriter.db`) |
| `PORT` | no | Listen port (default `8080`) |

## Google OAuth setup (5 minutes)

1. Go to the [Google Cloud Console](https://console.cloud.google.com/) → create a project.
2. **APIs & Services → OAuth consent screen** → External → add your app name, your email, and scope `.../auth/userinfo.email` + `.../auth/userinfo.profile`.
3. **Credentials → Create credentials → OAuth client ID** → Web application.
4. Authorized redirect URI: `https://your-domain/auth/callback` (and `http://localhost:8080/auth/callback` for local dev).
5. Copy the client id + secret into the env vars above.

## Deploy

Any host that can run a container or a static Go binary works. The image is
`alpine`, static, no CGO.

### Docker

```bash
docker build -t scriptwriter .
docker run -d --name scriptwriter \
  -p 8080:8080 \
  -e SCRIPTWRITER_SESSION_SECRET="$(openssl rand -hex 32)" \
  -e GOOGLE_OAUTH_CLIENT_ID="..." \
  -e GOOGLE_OAUTH_CLIENT_SECRET="..." \
  -e GOOGLE_OAUTH_REDIRECT_URL="https://your-domain/auth/callback" \
  -v "$(pwd)/data:/data" \
  -e SCRIPTWRITER_DB=/data/scriptwriter.db \
  scriptwriter
```

### Reverse proxy + TLS (required — cookies are `Secure`)

Caddy (automatic HTTPS):

```
your-domain.com {
    reverse_proxy localhost:8080
}
```

nginx: proxy `localhost:8080`, terminate TLS with a certbot certificate.

### systemd (bare binary)

```ini
[Unit]
Description=ScriptWriter
After=network.target

[Service]
WorkingDirectory=/opt/scriptwriter
EnvironmentFile=/etc/scriptwriter.env
ExecStart=/opt/scriptwriter/scriptwriting-app
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

Put all env vars in `/etc/scriptwriter.env` (`KEY=value` lines, no
`export`). Then `systemctl enable --now scriptwriter`.

### Health check

`GET /healthz` returns `200 ok` only when the database is reachable. Point
your uptime monitor or load balancer at it. The Docker image ships a
`HEALTHCHECK` that curls `/healthz`, so orchestrators get liveness and
readiness from one probe.

### Uptime monitoring (free)

[UptimeRobot](https://uptimerobot.com/) (free tier: 50 monitors) or
[Better Stack](https://betterstack.com/uptime) (free tier) both work:

1. Create an HTTP(s) monitor for `https://your-domain/healthz`.
2. Expected status: `200 OK`.
3. Alert contacts: email (and/or the free SMS/webhook quota).

A monitor on `/healthz` catches the two failure modes that matter: the
process dying and the database becoming unreachable.

## Backups

SQLite is one file; `sqlite3` makes consistent snapshots even while the app
is running. One command:

```bash
./scripts/backup.sh                # DB, ./backups, keep 14
./scripts/backup.sh /data/db.sqlite /backups 30
```

Cron: `0 3 * * * /opt/scriptwriter/scripts/backup.sh >> /var/log/sw-backup.log 2>&1`

Restore is one command too, and it is deliberately careful — it refuses to
run while the app is still writing to the DB, snapshots the current database
first so the restore is reversible, and requires an explicit `--yes`:

```bash
./scripts/restore.sh ./backups/scriptwriter-2026-08-20T030000.db --yes
```

(There is no `-f`: replacing the live database is a moment of truth.)

**Also tell your users:** the .txt export is the durable copy. Backups are
the safety net; the export is the point.

## Tests & checks

```bash
make test     # hermetic: temp DB, no network
make vet
```

CI runs vet + tests + a Docker build on every push/PR
(`.github/workflows/ci.yml`). Note: the app currently lives inside a larger
Desktop git repository that ignores it — to use CI, move this folder to its
own repository (see "Make it its own repo" below).

## Project docs

| Doc | What it is |
|---|---|
| `ROADMAP.md` | Phased production plan with acceptance criteria |
| `VOWS.md` | The promises (never lose a word, lossless export, fail loudly, …) |
| `CONSTITUTION.md` | Architecture rules (stack, data model, routing, sessions) |
| `TASKS-SPEC.md` | Task-by-task spec with mechanical acceptance criteria |
| `SOURCE-OF-TRUTH.md` | Canonical reference: routes, schema, env vars, decisions |

## Troubleshooting

- **"Fatal: SCRIPTWRITER_SESSION_SECRET is required"** — the app refuses to
  start without it on purpose. Generate one: `openssl rand -hex 32`. Use the
  *same* value across restarts, or every existing session cookie becomes
  invalid.
- **Login says "Secure cookies require HTTPS" or cookies don't stick** —
  session cookies are `Secure`; over plain `http://localhost` they are not
  sent. Serve behind HTTPS (Caddy/ngrok) or a local TLS proxy. In
  production TLS is required.
- **`sqlite3: not found` when running backup/restore** — install the CLI
  (`apt install sqlite3` / `brew install sqlite3`). The Go app itself is
  pure Go and needs nothing.
- **Port already in use** — `PORT=8081` to move it. The container listens
  on `PORT` (default 8080).
- **A share link shows the homepage instead of the script** — this was a
  real bug (URL-unsafe share tokens) and is fixed; if you ever see it on an
  old link, revoke and re-share. New links are safe.

## Known limitations (honest)

- OAuth login state and rate limiting are stored in the database / in
  memory respectively; multiple app instances must share one SQLite file
  (e.g. a mounted volume) — true multi-node needs Postgres (ROADMAP Phase 3).
- The "My Scripts" list requires connectivity (script creation is
  server-side); editing individual scripts works offline via the local cache.
- The formatted editor view is a client-side rendering; the raw text is
  never modified, and the server .txt export remains the canonical formatter.
- Smart import normalizes detected scene headings/cues/transitions to
  uppercase; every line is kept, but case changes are applied on import.
- PDF export uses the base-14 Courier font (no embedding); non-Latin-1
  characters render as `?`. The .txt export is the canonical copy.
- Dark mode follows the OS setting by default, with a manual auto → dark →
  light toggle (🌓 on the workspace, Theme on the list; persisted in
  `localStorage['sw:theme']`).
- Ad slots show a "your ad here — contactae2000@gmail.com" custom banner (a banner + 4 pinned corner ads on every page);
  the site has no third-party ad network. Replacing the mailto link with a
  sponsor's details is the whole integration.
- The save and share rate limiters are per-instance (in-memory); a
  multi-replica deploy would need a shared limiter.

## Git

The surrounding Desktop folder is one large git repository that ignores
everything except the neural-network projects. This folder is now its own
repository (`.gitignore` covers `*.db`, backups, and build artifacts), so CI
works and history is clean.

To push to GitHub once you have an account/token:

```bash
git remote add origin git@github.com:YOUR_USER/scriptwriter.git
git push -u origin main
```

Then the `.github/workflows/ci.yml` pipeline runs vet + tests + a Docker
build on every push and pull request.
