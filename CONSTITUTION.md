# ScriptWriter — The Constitution

The Vows are the *what* — the promises to users. The Constitution is the
*how* — the architecture, data model, and routing rules that make those
promises structurally unavoidable. Where the Vows say "we will never lose a
word," the Constitution says "here is the shape of the system that makes
that true even when a future developer is careless." Amending the
Constitution requires amending this document in the same commit as the code,
with a reason. Everything here is a rule; things that are merely nice-to-have
live in `ROADMAP.md`.

## Article I — The stack, and why

The application is a single Go binary with three production dependencies:
the standard library, `golang.org/x/oauth2` for Google sign-in, and
`modernc.org/sqlite` for storage. There is no web framework, no ORM, no
JavaScript build step, no separate frontend server. Rationale, which must be
restated before it can be overturned:

1. One binary, one database file, one process = one thing to deploy, debug,
   and back up. The Dockerfile produces a static alpine image with no CGO.
2. The templates are Go `html/template` strings compiled at startup, so the
   UI cannot drift from the server, and the server does the escaping.
3. Every route is readable top to bottom in `main.go`; there is no
   indirection between a URL and the code that serves it.

Adding a framework, an ORM, or a frontend build step is a constitutional
amendment, not a routine change.

## Article II — The data model

Four tables. That is the entire schema, by design.

- `users(id, google_sub UNIQUE, email, name, sess_version, created_at)` —
  one row per Google account. `google_sub` is the stable identity; email and
  name are refreshed on every login. `sess_version` increments on "log out
  everywhere" so every older session cookie is rejected at once.
- `scripts(id, user_id FK, title, logline, byline, contact, word_goal,
  share_token, deleted_at, content, created_at, updated_at)` — one row per
  screenplay. `content` is the raw text, always, unformatted. `deleted_at`
  is the soft-delete marker; non-NULL rows are the trash.
- `oauth_state(state PK, created_at)` — one row per in-flight Google login.
  Short-lived (15-minute TTL, purged opportunistically); its only job is to
  make the login callback verifiable across restarts and instances.
- `script_versions(id, script_id FK CASCADE, title, content, created_at)` —
  autosave snapshots, capped at `maxVersionsPerScript`; the undo history.

Rules:

- **All** script queries are scoped by `user_id`. There is no code path that
  fetches a script by id alone. The `Store` methods take `(userID, scriptID)`
  and the SQL always includes `AND user_id = ?`. This single convention
  enforces ownership at the data layer, which is Article III.
- `content` is stored exactly as the user wrote it. The database never
  stores a "formatted" version. If a future feature needs formatted text it
  computes it at render time; see Article IV.
- Timestamps are SQLite `datetime('now')` strings. `updated_at` is bumped on
  every save and is the sort key for the scripts list.
- The schema is migrated with `CREATE TABLE IF NOT EXISTS` statements run at
  startup. A migration that must *change* existing rows belongs in a
  numbered migration block with a comment; destructive migrations require
  the backup documented in `ROADMAP.md` Phase 1.

## Article III — Identity and ownership

- The session cookie contains exactly three fields: `user_id`, `user_name`,
  and an `omitempty` legacy `script` field used only for the one-time
  migration of pre-database cookies. The legacy field is never written to
  new cookies. Article III is enforced by the field's comment in the code.
- The cookie is HMAC-SHA256 signed, `HttpOnly`, `Secure`, `SameSite=Strict`,
  with a 30-day lifetime. The signing key is `SCRIPTWRITER_SESSION_SECRET`,
  which the server refuses to start without.
- The Google OAuth flow uses a server-side state store, a state cookie, and
  a strict compare-and-delete on callback. The state cookie and the session
  cookie are distinct.
- **Every handler that touches user data begins with `requireUser`, which
  redirects to `/` when there is no session.** Handlers that act on a
  specific script then pass the session's `user_id` into the store. A
  handler that reads or writes a script without the `user_id` scoping is a
  constitutional violation and a release blocker.

## Article IV — The raw text is the source of truth

- `scripts.content` is the single source of truth for the writer's words.
  The editor textarea loads from it and saves to it; nothing else in the
  system writes words.
- `format.go` produces the .txt export as a *view*: scene headings are
  uppercased, character cues and dialogue are indented, blank lines separate
  blocks. It may adjust whitespace and case on recognized elements only. It
  must never drop, reorder, or reword a non-empty line, and it emits
  anything unrecognized verbatim.
- The Fountain export (`/scripts/{id}/export/fountain`) is the raw content
  with a `.fountain` filename. No transformation whatsoever.
- The editor renders a plain textarea today. When a formatted/preview view
  is built (ROADMAP Phase 2), it must be a client-side rendering of the raw
  text with a toggle back to source — the raw text in the textarea is never
  rewritten by the view.

## Article V — Routing

All routes are registered in `newMux()` using Go 1.22+ method-and-pattern
routing. The canonical table:

| Method | Path                             | Handler                 |
|--------|----------------------------------|-------------------------|
| GET    | `/`                              | `handleHome` (login or redirect to list) |
| GET    | `/healthz`                       | `handleHealth`          |
| GET    | `/login`                         | `handleLogin`           |
| GET    | `/auth/callback`                 | `handleCallback`        |
| GET    | `/logout`                        | `handleLogout`          |
| GET    | `/privacy`, `/terms`             | `handleLegal`           |
| GET    | `/scripts`                       | `handleScriptsList`     |
| GET    | `/scripts/new`                   | `handleNewScript`       |
| GET    | `/scripts/{id}`                  | `handleWorkspace`       |
| POST   | `/scripts/{id}/save`             | `rateLimited(handleSaveScript)` |
| POST   | `/scripts/{id}/delete`           | `handleDeleteScript`    |
| POST   | `/scripts/{id}/duplicate`        | `handleDuplicateScript` |
| GET    | `/scripts/{id}/download`         | `handleDownloadScript`  |
| GET    | `/scripts/{id}/export/fountain`  | `handleExportFountain`  |
| GET    | `/scripts/{id}/export/fdx`       | `handleExportFDX`       |
| GET    | `/scripts/{id}/export/html`      | `handleExportHTML`      |
| GET    | `/scripts/{id}/export/json`      | `handleExportScriptJSON`|
| GET    | `/scripts/export-all`            | `handleExportAll`       |
| GET    | `/scripts/export-account`        | `handleExportAccount`   |
| POST   | `/scripts/{id}/share`            | `handleShareCreate`     |
| POST   | `/scripts/{id}/share/revoke`     | `handleShareRevoke`     |
| GET    | `/scripts/{id}/history`          | `handleHistory`         |
| POST   | `/scripts/{id}/restore/{version}`| `handleRestore`         |
| GET    | `/scripts/trash`                 | `handleTrashList`       |
| POST   | `/scripts/{id}/restore`          | `handleRestoreFromTrash`|
| POST   | `/scripts/bulk-restore`          | `handleBulkRestore`     |
| POST   | `/scripts/{id}/purge`            | `handlePurgeScript`     |
| POST   | `/scripts/bulk-delete`           | `handleBulkDelete`      |
| POST   | `/scripts/trash/empty`           | `handleEmptyTrash`      |
| POST   | `/account/logout-everywhere`     | `handleLogoutEverywhere`|
| GET    | `/share/{token}`                 | `limitShare(handleSharePage)` |
| GET    | `/share/{token}/download`        | `limitShare(handleShareDownload)` |
| GET    | `/share/{token}/download/pdf`    | `limitShare(handleSharePDF)` |
| GET    | `/favicon.svg`, `/robots.txt`, `/sitemap.xml` | `handleFavicon` / `handleRobots` / `handleSitemap` |

Rules:

- New routes must follow the `/scripts/{id}/...` shape for script-scoped
  actions and must be method-scoped (`GET`, `POST`, …). A route without a
  method that mutates state is a violation.
- `{id}` is validated (`strconv.ParseInt`, `> 0`) before use; a bad id is a
  404, never a query against the DB.
- Mutating endpoints (`save`, `delete`, `duplicate`, `share`, `revoke`,
  `restore`) are `POST` and **must validate the per-session CSRF token**
  (header/JSON body for save, `_csrf` form field for the rest). Downloads
  are `GET`. There is no `PUT`/`PATCH`/`DELETE` HTTP verb usage; do not add
  verbs without a constitutional amendment.
- The save endpoint is wrapped in `rateLimited` (120 saves/min/user); the
  public `/share/*` endpoints are wrapped in `limitShare` (60/min/IP).
- Every response passes through `withSecurityHeaders` (CSP, nosniff,
  X-Frame-Options, Referrer-Policy).

## Article VI — The session and request lifecycle

- Requests are handled by a single `http.ServeMux` with an `http.Server`
  that sets `ReadHeaderTimeout` and `IdleTimeout` (slow-loris hygiene) —
  these exist and must not be removed.
- Every session carries a CSRF token minted in `ensureCSRFToken`. All
  mutating requests must present it (header/JSON body for save, `_csrf`
  form field for delete/duplicate); `csrfValid` compares with constant-time
  `hmac.Equal`. `SameSite=Strict` is the first line of defense; the token is
  the second.
- The save endpoint caps the request body at 2 MiB via `io.LimitReader`; a
  larger body is rejected, not buffered. The cap exists because the same
  endpoint serves the auto-save from the editor, which sends only the
  current script. It is additionally rate-limited per user (Article VI
  applies to the wrapper in `ratelimit.go`).
- The server is stateless except for the database. OAuth login state lives
  in the `oauth_state` table (15-minute TTL); `ConsumeOAuthState` is a
  single atomic DELETE, so tokens are single-use and multiple app instances
  sharing the database can all serve login callbacks without clobbering one
  another. Running multiple replicas still requires them to share one SQLite
  file (e.g. a mounted volume) or a move to Postgres (ROADMAP Phase 3).

## Article VII — Concurrency

- The store uses `database/sql`, which is safe for concurrent use; each
  handler gets its own connection from the pool.
- OAuth state is claimed atomically by a single DELETE in the database (no
  mutex needed). Session signing is stateless. The rate limiter is the only
  in-memory shared state and owns its own mutex.
- The workspace page's auto-save uses a single debounce timer and
  `sendBeacon` for the final flush — there is deliberately no locking in the
  browser code, because the server serializes saves per script row.

## Article VIII — Observability and errors

- Every user-facing error is an HTTP status code with a plain-text message.
  Handlers never return 200 with an error payload except the save endpoint,
  which returns `{"status":"error",...}` by design so the editor can show
  "Save failed".
- Startup logs the port, DB path, and whether ads are enabled via
  `log/slog`; fatal startup errors exit non-zero with a message on stderr.
- Every request produces one structured log line (method, path, status,
  duration_ms, remote) via the `withLogging` middleware wrapping the mux in
  `run()`.
- `GET /healthz` verifies DB connectivity with a 2-second pinging context
  and returns `200 ok` or 503. It must never be removed or stubbed; uptime
  monitors depend on it.

## Article IX — Testing

- `e2e_test.go` is the constitution's enforcement arm. It tests: lossless
  export (every input line present in output), ownership (an "evil" second
  user gets 404s and zero-row writes), the full script lifecycle through the
  real mux (create → save → workspace → download → fountain → duplicate →
  delete), OAuth state validation + restart survival, CSRF rejection,
  rate limiting, healthz, legal pages, auth guards, store CRUD (incl.
  logline + duplicate), and slugify.
- Any change to the data model, routing, or export must keep these tests
  green. Any new handler must come with a test through `newMux()`, not a
  unit test of an internal function alone.
- `TestMain` initializes the signing secret and a temp-file store so tests
  run hermetically — no network, no real database path.

## Article X — Amendment procedure

To change this constitution: change the code and this document in the same
commit, state the reason in the commit message, and update any affected
acceptance criteria in `ROADMAP.md`. Unwritten rules do not exist. A rule
that lives only in someone's head will be violated by someone else's hands.
