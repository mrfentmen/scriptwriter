# ScriptWriter — Source of Truth

This file is the canonical reference for the project. If a document disagrees
with this one, this one wins until it is corrected in the same commit as the
code change that made it wrong. Read this before reading the code, and read
the code before trusting a memory of the code. Last verified against the
codebase on **2026-08-20** (v0.1).

## What this is

ScriptWriter is a web app where a writer signs in with Google, writes a
screenplay in a plain-text editor, and exports it as a **plain .txt file,
auto-formatted as a readable screenplay** (scene headings, indented character
cues and dialogue) so they can keep working in any text editor. It also
exports raw Fountain markup. It is written in Go (1.25) as a single static
binary with SQLite storage — no framework, no frontend build step, no other
services.

## Current status (honest)

**It is a feature-complete prototype on the production path — Phase 1
hardening is done; what remains needs the user's deployment choices (a
domain, Google OAuth keys, an AdSense account).** Done and verified: SQLite
persistence with per-user ownership, lossless .txt export, hybrid
local-first storage (offline editing + server sync, $0), DB-backed OAuth
state (logins survive restarts), CSRF tokens, per-user rate limiting,
`/healthz`, `log/slog` request logging, `scripts/backup.sh`, a CI workflow,
loglines + duplicate, an offline scripts list, a formatted editor view, an
AdSense env-flag, and privacy/terms pages. Remaining: smart import, a
`LICENSE`, an external uptime monitor, multi-instance Postgres (only if
traffic demands), and — critically — actually deploying it (README has the
steps). The full checklist is in `ROADMAP.md` and `TASKS-SPEC.md`.

## Running it

```bash
export SCRIPTWRITER_SESSION_SECRET="$(openssl rand -hex 32)"   # required
export GOOGLE_OAUTH_CLIENT_ID="..."                            # from Google Cloud Console
export GOOGLE_OAUTH_CLIENT_SECRET="..."                        # from Google Cloud Console
export GOOGLE_OAUTH_REDIRECT_URL="https://your-domain/auth/callback"
export SCRIPTWRITER_DB="./scriptwriter.db"                     # optional
export PORT="8080"                                             # optional
go run .
```

Without `SCRIPTWRITER_SESSION_SECRET` the server refuses to start — that is
deliberate (see VOWS #4). Missing OAuth env vars print a warning at startup
and fail at login time. The app expects to sit behind a TLS-terminating
reverse proxy (nginx / Caddy / Cloudflare) because session cookies are
`Secure`.

### Docker

```bash
docker build -t scriptwriter .
docker run -p 8080:8080 -e SCRIPTWRITER_SESSION_SECRET=... -e GOOGLE_OAUTH_CLIENT_ID=... \
  -e GOOGLE_OAUTH_CLIENT_SECRET=... -e GOOGLE_OAUTH_REDIRECT_URL=... \
  -v "$(pwd)/data:/root/data" -e SCRIPTWRITER_DB=/root/data/scriptwriter.db scriptwriter
```

The image is `alpine:3.19`, static, no CGO.

### Tests

```bash
go test ./...    # hermetic: temp DB, no network
go vet ./...
```

## Environment variables

| Variable | Required | Purpose |
|----------|----------|---------|
| `SCRIPTWRITER_SESSION_SECRET` | yes, at startup | HMAC key for session cookies. No default. |
| `GOOGLE_OAUTH_CLIENT_ID` | for login | Google OAuth client id |
| `GOOGLE_OAUTH_CLIENT_SECRET` | for login | Google OAuth client secret |
| `GOOGLE_OAUTH_REDIRECT_URL` | for login | Must match the authorized redirect in the console |
| `GOOGLE_OAUTH_REDIRECT_WORKSPACE` | no | Post-login landing (default `/scripts`) |
| `SCRIPTWRITER_DB` | no | SQLite file path (default `scriptwriter.db`) |
| `PORT` | no | Listen port (default `8080`) |
| `ADSENSE_CLIENT` | no | If set (e.g. `ca-pub-…`), ad slots render real AdSense tags |
| `ADSENSE_SLOT` | no | Ad unit id used when `ADSENSE_CLIENT` is set |

## Routes (from `newMux()`)

| Method | Path | Handler | Auth |
|--------|------|---------|------|
| GET | `/` | `handleHome` | public → login page or redirect to `/scripts` |
| GET | `/healthz` | `handleHealth` | public (DB ping) |
| GET | `/login` | `handleLogin` | public |
| GET | `/auth/callback` | `handleCallback` | public (state-checked) |
| GET | `/logout` | `handleLogout` | public |
| GET | `/privacy` | `handleLegal("privacy")` | public |
| GET | `/terms` | `handleLegal("terms")` | public |
| GET | `/scripts` | `handleScriptsList` | required |
| GET | `/scripts/new` | `handleNewScript` | required |
| GET | `/scripts/{id}` | `handleWorkspace` | required + owner |
| POST | `/scripts/{id}/save` | `rateLimited(handleSaveScript)` | required + owner + CSRF + rate-limited |
| POST | `/scripts/{id}/delete` | `handleDeleteScript` | required + owner + CSRF |
| POST | `/scripts/{id}/duplicate` | `handleDuplicateScript` | required + owner + CSRF |
| GET | `/scripts/{id}/download` | `handleDownloadScript` | required + owner |
| GET | `/scripts/{id}/download/pdf` | `handleDownloadPDF` | required + owner |
| GET | `/scripts/{id}/export/fountain` | `handleExportFountain` | required + owner |
| GET | `/scripts/export-all` | `handleExportAll` | required (zip of all scripts) |

"required + owner" means: no session → 302 to `/`; session but not the
script's owner → 404.

## Files

| File | Role |
|------|------|
| `main.go` | Routes, handlers, session signing, templates (workspace, list, login, legal), slog logging |
| `db.go` | `Store` — SQLite schema and all persistence (incl. logline, oauth_state) |
| `format.go` | `formatForTxt` — lossless screenplay layout for .txt export |
| `pdf.go` | Dependency-free Courier-12pt PDF writer for `.pdf` export |
| `ratelimit.go` | Per-user fixed-window limiter for the save endpoint |
| `e2e_test.go` | The enforcement arm: lifecycle, ownership, losslessness, OAuth, CSRF, rate limit, health, legal |
| `Dockerfile` | Static alpine image, copies all `*.go`, builds `scriptwriting-app` |
| `Makefile` | `make dev/test/vet/backup/docker` |
| `scripts/backup.sh` | Consistent SQLite snapshot + integrity check + retention |
| `.github/workflows/ci.yml` | vet + test + docker build on push/PR |
| `README.md` | Setup, OAuth console steps, deploy, backup, docs index |
| `ROADMAP.md` | Phased production plan with acceptance criteria |
| `VOWS.md` | The promises (losslessness, ownership, fail-loud, simplicity, honesty) |
| `CONSTITUTION.md` | Architecture rules (stack, data model, routing, sessions) |
| `TASKS-SPEC.md` | Task-by-task spec with mechanical acceptance criteria |
| `SOURCE-OF-TRUTH.md` | This file |

## Schema (SQLite, migrated at startup)

```sql
users(id INTEGER PK, google_sub TEXT UNIQUE, email TEXT, name TEXT, created_at TEXT);
scripts(id INTEGER PK, user_id INTEGER REFERENCES users(id), title TEXT,
        logline TEXT DEFAULT '', content TEXT, created_at TEXT, updated_at TEXT);
-- index: scripts(user_id, updated_at DESC); PRAGMA journal_mode=WAL

oauth_state(state TEXT PK, created_at TEXT); -- 15-min TTL, purged on save
```

## Key decisions (and why)

1. **SQLite via `modernc.org/sqlite`** — pure Go, so the binary has no CGO
   and the Docker build stays static. Good for one-to-few instances; the
   multi-instance question is deferred to ROADMAP Phase 3.
2. **Zero-paid-storage mandate, met with hybrid storage.** The user's hard
   constraint is no storage bill. SQLite is a file on the host's disk — not
   a managed service — so the server copy costs $0. On top of it, the editor
   is local-first: every keystroke writes to `localStorage`
   (`sw:script:{id}`) synchronously, edits work fully offline, and a
   debounced save syncs to the server with a timestamp-based reconcile
   (local newer by > 5 s wins and is pushed; server newer refreshes the
   cache). The .txt download is the durable, portable copy — Vow #9.
2b. **Script content never in cookies.** The old design stored the script in a
   signed cookie and hit the ~4 KB limit, silently losing scripts. The
   cookie now carries only `user_id` (+ a legacy `script` field read once
   for migration and never written again).
3. **Ownership in the SQL, not the UI.** Every store method takes
   `user_id` and every query filters by it. A wrong-owner request is
   indistinguishable from a missing row (404). This is Article III of the
   Constitution.
4. **Export is a view, not a transformation.** `formatForTxt` may indent and
   uppercase recognized elements but never drops a line; the tests assert
   losslessness per input line. Fountain export is the raw text.
5. **Fail-fast secret.** `SCRIPTWRITER_SESSION_SECRET` is required; a default
   secret would be forgeable by anyone who read the source.
6. **`sendBeacon` on unload.** Leaving the page flushes a pending save; it
   never downloads a file. (The old `beforeunload` handler downloaded a
   `.fountain` file on every page exit.)
7. **Session cookies are `HttpOnly`, `Secure`, `SameSite=Strict`, 30-day,
   plus a per-session CSRF token.** Strict same-site blocks the classic
   cross-site POST; the token (header or JSON body for save, `_csrf` form
   field for delete/duplicate, compared with `hmac.Equal`) is
   defense-in-depth.
8. **OAuth state in the database.** Login state lives in `oauth_state` with
   a 15-minute TTL; `ConsumeOAuthState` is one atomic DELETE (existence +
   freshness + single-use claim in a single statement). In-flight logins
   survive server restarts, and multiple instances sharing the DB can all
   serve callbacks without racing.
9. **Ads behind an env flag.** `ADSENSE_CLIENT` set → real AdSense auto-ad
   tags in every slot; unset → the "your ad here" placeholder. The user
   supplies real ad unit ids.
10. **Rate limiting is per-instance by design.** A fixed-window in-memory
    limiter (120 saves/min/user) on the save endpoint. Sufficient for one
    instance; a shared limiter would be needed only with multiple replicas.

## Known gaps (tracked, not hidden)

- No external uptime monitor *running* yet (needs the live deployment; README
  documents the free UptimeRobot / Better Stack setup).
- Real AdSense account + ad unit ids not supplied yet (flag is ready).
- Multi-instance Postgres — only if traffic demands; SQLite shared-file is
  the current model.
- Dark mode follows the OS setting only (no manual toggle); PDF export maps
  non-Latin-1 characters to `?`.
- This project is now its own git repository (the surrounding Desktop
  folder ignores it); the remote has not been added/pushed — that needs the
  user's GitHub account.

## The bar

This repository is allowed to call itself production ready only when every
[PENDING] item in `TASKS-SPEC.md` is done, CI is green, and the app is
actually deployed and serving real users. Until then, the honest label —
the one used everywhere in these docs — is **feature-complete prototype on
the production path**.

