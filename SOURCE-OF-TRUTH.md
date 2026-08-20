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
domain and Google OAuth keys).** Done and verified: SQLite
persistence with per-user ownership, lossless .txt export, hybrid
local-first storage (offline editing + server sync, $0), DB-backed OAuth
state (logins survive restarts), CSRF tokens, per-user rate limiting,
`/healthz`, `log/slog` request logging, `scripts/backup.sh`, a CI workflow,
loglines + duplicate, an offline scripts list, a formatted editor view, an
AdSense env-flag, privacy/terms pages, PDF + FDX export, export-all zip,
smart import, list search, dark mode with a manual toggle, a word count +
word-goal progress bar, custom "your ad here" banners (no ad network),
keyboard shortcuts (Tab, Cmd/Ctrl+B/I), read-only
share links, and autosave version history with restore. Remaining: an
external uptime monitor, multi-instance Postgres (only if traffic demands),
and — critically — actually deploying it (README has the steps). The full
checklist is in `ROADMAP.md` and `TASKS-SPEC.md`.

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
reverse proxy (nginx / Caddy / Cloudflare); cookies are `Secure` there (via
`X-Forwarded-Proto`) and non-Secure over plain http so localhost login
works too.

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

## Routes (from `newMux()`)

| Method | Path | Handler | Auth |
|--------|------|---------|------|
| GET | `/` | `handleHome` | public → login page or redirect to `/scripts` |
| GET | `/healthz` | `handleHealth` | public (DB ping) |
| GET | `/favicon.svg` | `handleFavicon` | public (inline SVG, cached) |
| GET | `/robots.txt` | `handleRobots` | public |
| GET | `/login` | `limitLogin(handleLogin)` | public (per-IP 30/min) |
| GET | `/auth/callback` | `limitLogin(handleCallback)` | public (state-checked, per-IP) |
| GET | `/logout` | `handleLogout` | public |
| GET | `/privacy` | `handleLegal("privacy")` | public |
| GET | `/terms` | `handleLegal("terms")` | public |
| GET | `/scripts` | `handleScriptsList` | required |
| GET | `/scripts/search` | `handleSearch` | required (title/logline/content search) |
| GET | `/scripts/new` | `handleNewScript` | required (`?template=` seeds starter content; unknown key → blank) |
| GET | `/scripts/{id}` | `handleWorkspace` | required + owner |
| POST | `/scripts/{id}/save` | `rateLimited(handleSaveScript)` | required + owner + CSRF + rate-limited |
| POST | `/scripts/{id}/delete` | `handleDeleteScript` | required + owner + CSRF |
| POST | `/scripts/{id}/duplicate` | `handleDuplicateScript` | required + owner + CSRF |
| GET | `/scripts/{id}/download` | `handleDownloadScript` | required + owner |
| GET | `/scripts/{id}/download/pdf` | `handleDownloadPDF` | required + owner (`?size=a4` for A4) |
| GET | `/scripts/{id}/export/fountain` | `handleExportFountain` | required + owner |
| GET | `/scripts/{id}/export/fdx` | `handleExportFDX` | required + owner (Final Draft XML) |
| GET | `/scripts/{id}/export/html` | `handleExportHTML` | required + owner (self-contained HTML) |
| GET | `/scripts/{id}/export/json` | `handleExportScriptJSON` | required + owner (single-script JSON backup: meta + content + versions) |
| GET | `/scripts/export-all` | `handleExportAll` | required (zip of all scripts) |
| GET | `/scripts/export-account` | `handleExportAccount` | required (full JSON export: profile + scripts + versions) |
| GET | `/scripts/trash` | `handleTrashList` | required (soft-deleted scripts) |
| GET | `/account` | `handleAccountPage` | required (profile + delete form) |
| POST | `/account/delete` | `handleAccountDelete` | required + CSRF + `confirm=DELETE` |
| POST | `/scripts/{id}/restore` | `handleRestoreFromTrash` | required + owner + CSRF |
| POST | `/scripts/bulk-restore` | `handleBulkRestore` | required + CSRF (comma-separated ids out of trash) |
| POST | `/scripts/{id}/purge` | `handlePurgeScript` | required + owner + CSRF (irreversible) |
| POST | `/scripts/bulk-delete` | `handleBulkDelete` | required + CSRF (comma-separated ids → trash) |
| POST | `/scripts/trash/empty` | `handleEmptyTrash` | required + CSRF (purge all trash, irreversible) |
| POST | `/scripts/{id}/share` | `handleShareCreate` | required + owner + CSRF |
| POST | `/scripts/{id}/share/revoke` | `handleShareRevoke` | required + owner + CSRF |
| GET | `/scripts/{id}/history` | `handleHistory` | required + owner (version list) |
| GET | `/scripts/{id}/version/{version}` | `handleVersionContent` | required + owner (full snapshot for compare) |
| POST | `/scripts/{id}/restore/{version}` | `handleRestore` | required + owner + CSRF |
| GET | `/share/{token}` | `limitShare(handleSharePage)` | public (token is the capability, per-IP limited) |
| GET | `/share/{token}/download` | `limitShare(handleShareDownload)` | public (token is the capability, per-IP limited) |
| GET | `/share/{token}/download/pdf` | `limitShare(handleSharePDF)` | public (PDF, token is the capability) |
| POST | `/account/logout-everywhere` | `handleLogoutEverywhere` | required + CSRF (bumps `sess_version`, invalidates all sessions) |
| GET | `/sitemap.xml` | `handleSitemap` | public (indexable pages only) |

"required + owner" means: no session → 302 to `/`; session but not the
script's owner → 404.

## Files

| File | Role |
|------|------|
| `main.go` | Routes, handlers, session signing, templates (workspace, list, login, legal, share), slog logging |
| `db.go` | `Store` — SQLite schema and all persistence (users, scripts, oauth_state, script_versions) |
| `format.go` | `formatForTxt` — lossless .txt layout; `formatForHTML` — self-contained HTML export |
| `pdf.go` | Dependency-free Courier-12pt PDF writer + title page; Letter + A4 sizes |
| `fdx.go` | Final Draft XML exporter (`formatForFDX`) |
| `ratelimit.go` | Save limiter + share/login per-IP limiters (`clientIP`/`ipKey`/`limitShare`/`limitLogin`) |
| `scripts/smoke.sh` | Deploy-time smoke test of the public surface (14 checks) |
| `e2e_test.go` | The enforcement arm: lifecycle, ownership, losslessness, OAuth, CSRF, rate limit, health, legal, share, history, FDX, PDF title |
| `Dockerfile` | Static alpine image, copies all `*.go`, builds `scriptwriting-app` |
| `Makefile` | `make dev/test/vet/backup/docker` |
| `scripts/backup.sh` | Consistent SQLite snapshot + integrity check + retention |
| `scripts/restore.sh` | Verified, guarded restore from a backup (integrity check, refuses while app runs, pre-restore snapshot, requires `--yes`) |
| `deploy/` | systemd unit + Caddyfile + deploy README (bare-binary and Docker paths) |
| `.github/workflows/ci.yml` | vet + test (-race) + docker build + boot-and-smoke on push/PR |
| `README.md` | Setup, OAuth console steps, deploy, backup, docs index |
| `ROADMAP.md` | Phased production plan with acceptance criteria |
| `VOWS.md` | The promises (losslessness, ownership, fail-loud, simplicity, honesty) |
| `CONSTITUTION.md` | Architecture rules (stack, data model, routing, sessions) |
| `TASKS-SPEC.md` | Task-by-task spec with mechanical acceptance criteria |
| `SOURCE-OF-TRUTH.md` | This file |

## Schema (SQLite, migrated at startup)

```sql
users(id INTEGER PK, google_sub TEXT UNIQUE, email TEXT, name TEXT,
      sess_version INTEGER DEFAULT 0, created_at TEXT);  -- bumped by "log out everywhere"
scripts(id INTEGER PK, user_id INTEGER REFERENCES users(id), title TEXT,
        logline TEXT DEFAULT '', byline TEXT DEFAULT '', contact TEXT DEFAULT '',
        word_goal INTEGER DEFAULT 0, share_token TEXT, deleted_at TEXT,
        content TEXT, created_at TEXT, updated_at TEXT);
-- index: scripts(user_id, updated_at DESC); partial: scripts(share_token) where not empty

oauth_state(state TEXT PK, created_at TEXT);       -- 15-min TTL, purged on save
script_versions(id INTEGER PK, script_id INTEGER REFERENCES scripts(id) ON DELETE CASCADE,
               title TEXT, content TEXT, created_at TEXT);  -- capped at maxVersionsPerScript
-- PRAGMA journal_mode=WAL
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
   defense-in-depth. The `Secure` flag is set by `isHTTPS(r)` (direct TLS or
   `X-Forwarded-Proto: https`), not hardcoded: browsers silently drop
   `Secure` cookies on plain http, which broke the OAuth state round-trip
   on localhost. Behind Caddy (TLS) everything stays `Secure`; over
   `http://localhost` the cookies work so login completes.
8. **OAuth state in the database.** Login state lives in `oauth_state` with
   a 15-minute TTL; `ConsumeOAuthState` is one atomic DELETE (existence +
   freshness + single-use claim in a single statement). In-flight logins
   survive server restarts, and multiple instances sharing the DB can all
   serve callbacks without racing.
8b. **Share tokens are capabilities.** A random 128-bit token in
    `scripts.share_token` IS the access key to the public `/share/{token}`
    page (formatted read-only + `.txt` download). Revoking clears it. The
    token is minted via the same crypto/rand source as OAuth state and the
    app refuses (500) if the RNG ever fails rather than mint an empty
    token. The alphabet is `base64.RawURLEncoding` — never `/`, `+`, or
    `=` — so a token can never split a `/share/{token}` route (a regression
    where `base64.StdEncoding` could emit `/` and silently fall through to
    the homepage is fixed and guarded by `TestShareTokenIsURLSafe`).
    token. Duplicate never copies the token.
8c. **History is autosave + undo.** Each save snapshots the previous state
    into `script_versions` (pruned to `maxVersionsPerScript`); restore
    writes the snapshot back and snapshots the current state first, so
    restores are themselves undoable. `ListVersions`/`GetVersion` return
    `errNotFound` for non-owners, which handlers map to 404.
8d. **Manual theme override on top of `prefers-color-scheme`.** All
    templates use CSS custom properties; a pre-paint script applies
    `localStorage['sw:theme']` (auto/dark/light) and `:root:not(.light)`
    keeps OS dark as the default.
8e. **Security headers on every response.** `X-Content-Type-Options:
    nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and
    a CSP scoped to `'self'` plus inline styles/scripts — no third-party
    origins, because the site loads nothing external. `newMux` returns
    `http.Handler` (the headers wrap the mux).
8f. **Public endpoints are rate-limited by IP.** `/share/*` has no session,
    so the limiter keys on the client IP (honoring `X-Forwarded-For` from
    the trusted proxy) at 60/min.
8g. **Account export is the lock-in escape hatch.**
    `/scripts/export-account` dumps profile + all scripts + version history
    as one JSON attachment — the same promise as Vow #9, at the whole-
    account level.
8h. **Delete is recoverable; purge is the only irreversible act.**
    `scripts.deleted_at` implements soft delete: deleted scripts leave the
    active list, workspace, and share lookups immediately, but stay in the
    trash with their version history until the writer explicitly purges
    them. Deleting also clears the share token so a public link can't
    outlive a hidden script.
8i. **Errors are branded pages with real status codes.** `renderError`
    writes a themed 404/500 page (`errorTmpl`) and calls `WriteHeader` — a
    bare `http.Error` would return 200 and break both monitoring and the
    ownership tests.
8j. **Text responses are gzip-encoded when the client asks.**
    `withCompression` sets `Content-Encoding: gzip` + `Vary:
    Accept-Encoding` and streams through a `gzipResponseWriter`; the
    `statusRecorder`/logging middleware still sees the real status because
    the writer's `WriteHeader` deletes the stale `Content-Length`. Binary
    downloads are untouched.
8k. **PDF is rendered at the requested page size.** Letter (612x792) is the
    default; `?size=a4` selects A4 (595x842). Characters-per-line and
    lines-per-page derive from the dimensions, so layout stays correct on
    both.
8l. **Foreign keys are enforced.** `PRAGMA foreign_keys=ON` at connect;
    `ON DELETE CASCADE` now actually cascades user → scripts → versions,
    which is what makes `DeleteUser` complete (and `PurgeScript` clean).
8m. **Full-text search is server-side LIKE.** At this scale (thousands of
    rows) `LIKE '%q%'` over title/logline/content is instant and needs no
    index; the list page searches full text while online and filters the
    on-screen rows offline.
8n. **Account deletion is deliberate.** The `/account/delete` form requires
    typing `DELETE` and a valid CSRF token; the session is cleared after so
    a stale cookie can't resurrect the account.
8o. **Sessions are versioned so "log out everywhere" is instant.**
    `users.sess_version` increments on `/account/logout-everywhere`; every
    cookie carries the version it was minted at and `requireUser` rejects
    older ones (redirect home). No session registry needed — just one
    integer per user.
8p. **Bulk operations are soft where possible.** `POST /scripts/bulk-delete`
    and `POST /scripts/trash/empty` follow the trash rules: bulk delete
    soft-deletes (recoverable) and clears share tokens; empty trash is the
    single irreversible purge-all.
8q. **The server drains on shutdown.** `run()` uses
    `signal.NotifyContext` (SIGINT/SIGTERM) and `server.Shutdown` with a
    5 s timeout, so an in-flight save finishes before exit — important
    because the client's `sendBeacon` relies on the request completing.
8r. **Share links carry the same export surface as the owner view.**
    `/share/{token}/download/pdf` reuses `formatScriptPDF`, so a recipient
    of a share link gets the same PDF the author would.
8s. **SQLite waits for the write lock.** The DSN appends
    `?_pragma=busy_timeout(5000)` so overlapping writers (autosave + history
    snapshot + backup) block up to 5 s rather than failing with
    SQLITE_BUSY. Verified by a 12-goroutine concurrent-write test.
8t. **Rate limiters advertise their budget.** Every limited endpoint sets
    `X-RateLimit-Limit` / `X-RateLimit-Remaining` so clients can back off
    before the 429 — cheap, standard, and testable.
8u. **Every request has an id.** `withRequestID` stamps `X-Request-Id`
    (honoring a trusted proxy's id, else generating one) and the access log
    echoes it — a user-reported error can be correlated across layers.
8v. **OAuth failures are user-facing.** Google's `?error=` (access_denied
    etc.) renders a branded 401 before any state/code handling, instead of
    a confusing exchange failure.
8w. **Docker ships a health probe.** The image's HEALTHCHECK curls
    `/healthz` (DB-reachable check), so orchestrators get liveness and
    readiness from one endpoint; `make check` is the local build+vet+test
    gate.
8x. **The sitemap is deliberately small.** Only `/`, `/login`, `/privacy`,
    `/terms` are indexable; `/scripts/*` needs a login and `/share/*` is
    gated by a capability token, so listing them would leak nothing and
    invite crawling. robots.txt points at the sitemap.
8y. **Every export level exists.** Whole account (`export-account`), whole
    library (`export-all`), one script (`export/json` — meta + content +
    version history), and plain views (.txt / Fountain / FDX / HTML / PDF).
    Vow #9 (nothing locked in) is met at every granularity.
8z. **Rate-limit pages are branded, not bare.** The limiters render the
    themed error template with a real 429 (and the X-RateLimit headers), so
    a throttled user gets an explanation, not a plain text wall. The
    standard `Retry-After` header tells proxies exactly when the window
    resets.
8aa. **Unknown paths are true 404s.** `handleHome` is the catch-all for
    `/`, which previously swallowed every unmatched path and rendered the
    login page with 200. Any non-root path now renders the branded 404.
8ab. **Versions travel with responses.** `X-App-Version` (Go build info;
    `-ldflags` overridable) and the access log's `request_id` (read from
    the stamped header, not a context the logger never saw) mean every
    incident can be pinned to a build and a request.
9. **Custom ad banners, no ad network.** Every slot renders the site's own
   "your ad here — contactae2000@gmail.com" creative (a mailto link), rendered as one banner plus four pinned corner ads on every page. The
   user explicitly chose custom banners over Google AdSense; a real sponsor
   replaces the mailto link in `adSlotHTML`.
10. **Rate limiting is per-instance by design.** A fixed-window in-memory
    limiter (120 saves/min/user) on the save endpoint. Sufficient for one
    instance; a shared limiter would be needed only with multiple replicas.
11. **Templates seed, never trap.** `?template=` on `/scripts/new` creates
    a script with starter content the writer owns immediately (it is plain
    editable text in their script). An unknown template key falls back to
    blank, so the picker can evolve without breaking deep links. The
    six templates (feature / tv / short / stage / youtube / blank) live in
    `scriptTemplates` — one map, single source of truth.
12. **Insert-at-cursor, select-the-placeholder.** The formatting toolbar
    and cheat sheet insert Fountain elements at the caret and select the
    part to replace (e.g. `LOCATION`), so a beginner types over the
    placeholder instead of editing markup. Selected text is reused, with
    character cues uppercased; elements are always separated by blank
    lines so the formatter parses them correctly. The beat-sheet starter
    generates the same bracket-placeholder style, so the skeleton reads
    as guidance until real words replace it.

## Known gaps (tracked, not hidden)

- No external uptime monitor *running* yet (needs the live deployment; README
  documents the free UptimeRobot / Better Stack setup).

- Multi-instance Postgres — only if traffic demands; SQLite shared-file is
  the current model.
- PDF export maps non-Latin-1 characters to `?` (Courier base-14 can't
  encode them; the .txt export is the canonical copy).
- The share and save rate limiters are in-memory, so they are per-instance;
  a multi-replica deploy would need a shared limiter (Phase 3 item).
- Request ids honor an inbound `X-Request-Id` from any client; behind a
  proxy that doesn't strip/rewrite the header, a caller-supplied id wins.
  Fine for correlation; not an auth boundary.
- The stats scene/character detection is heuristic (mirrors the export
  classifier) — a line that looks like an all-caps cue will be counted as a
  character even if the writer intended action text.
- The history diff is a simple line diff (not LCS); good enough to see
  what changed, not a review tool.
- This project is now its own git repository (the surrounding Desktop
  folder ignores it); the remote has not been added/pushed — that needs the
  user's GitHub account.

## The bar

This repository is allowed to call itself production ready only when every
[PENDING] item in `TASKS-SPEC.md` is done, CI is green, and the app is
actually deployed and serving real users. Until then, the honest label —
the one used everywhere in these docs — is **feature-complete prototype on
the production path**.

