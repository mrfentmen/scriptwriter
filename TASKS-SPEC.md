# ScriptWriter — Tasks Specification

This is the executable breakdown of the roadmap: concrete tasks, each with
purpose, scope, and acceptance criteria that can be checked mechanically.
Work is done when the acceptance criteria pass — not when it "feels" done.
Tasks are ordered; each depends on the ones before it. Anything marked
[DONE] has been completed in the current codebase and its criteria verified
by the test suite.

---

## Task 0 — SQLite persistence for users and scripts [DONE]

**Purpose.** The prototype stored the entire script inside the session
cookie (max ~4 KB), so any real screenplay overflowed the cookie and was
silently dropped by the browser. Scripts must live in durable storage keyed
to the user.

**Scope.**
- `db.go`: `Store` type wrapping `modernc.org/sqlite` (pure Go, no CGO).
- `users` and `scripts` tables, `PRAGMA journal_mode=WAL`, index on
  `scripts(user_id, updated_at DESC)`.
- Methods: `UpsertUser`, `CreateScript`, `ListScripts`, `GetScript`,
  `SaveScript`, `DeleteScript`. Every script method takes `userID` and scopes
  the SQL by `AND user_id = ?`.
- DB path from `SCRIPTWRITER_DB` env var (default `scriptwriter.db`).

**Acceptance criteria.**
1. `openStore` on a fresh path creates the tables; running it twice is
   idempotent.
2. `UpsertUser` returns the same id for the same `google_sub` on repeat
   calls and refreshes email/name.
3. `ListScripts` returns newest-first, and only the requesting user's rows.
4. `SaveScript` on a script owned by another user affects 0 rows.
5. All of the above are covered by `TestStoreUserAndScriptCRUD`.

---

## Task 1 — Per-user scripts with a list page [DONE]

**Purpose.** Users need more than one script and a way to find them.

**Scope.**
- Session cookie now carries `user_id` (identity only); the legacy `script`
  field exists solely for one-time migration of old cookies.
- `handleCallback` upserts the user, imports a legacy cookie script if one
  exists, and issues the new session.
- Routes: `GET /scripts` (list), `GET /scripts/new`, `GET /scripts/{id}`
  (workspace), `POST /scripts/{id}/delete`.
- `scriptsListHTML` template: table of title / updated / actions, "+ New
  Script" button, delete with a confirm dialog.

**Acceptance criteria.**
1. Logged out: `GET /scripts` redirects to `/`.
2. Logged in: `GET /scripts` renders the list with "My Scripts".
3. `GET /scripts/new` creates a script and 302s to `/scripts/{id}`.
4. `GET /scripts/{id}` for another user's script returns 404.
5. `POST /scripts/{id}/delete` removes it and redirects to `/scripts`;
   afterwards the workspace 404s.

---

## Task 2 — Save endpoint (DB-backed, bounded, acknowledged) [DONE]

**Purpose.** Auto-save must persist to the database, reject oversized input,
and tell the user the outcome.

**Scope.**
- `POST /scripts/{id}/save` accepts `{content, title}` JSON, body capped at
   2 MiB with `io.LimitReader`, saves via `SaveScript`, returns
   `{"status":"ok","scriptLength":N}`.
- Zero rows affected (wrong owner / missing script) → 404.
- Unauthenticated → redirect to `/`.

**Acceptance criteria.**
1. Save returns 200 + `status:ok` for the owner.
2. Save by a non-owner returns 404 and does not modify the row.
3. Unauthenticated save redirects (no crash, no write).
4. Invalid JSON returns `{"status":"error"}` with 200 (editor-facing).
5. Covered by `TestScriptLifecycleViaHandlers` and `TestAuthGuardRedirects`.

---

## Task 3 — Lossless .txt export [DONE]

**Purpose.** The old download reassembled the script through a regex parser,
silently dropping lines it did not recognize (FADE IN:, CUT TO:, transitions,
short character names). Export must preserve every line and lay it out as a
readable screenplay.

**Scope.**
- `format.go`: `formatForTxt` — a view over raw text. Scene headings
  (`INT./EXT.`) and transitions uppercase; character cues (short all-caps
  line followed by non-caps text) indented; following dialogue indented;
  parentheticals indented; everything unrecognized verbatim. Never drops a
  non-empty line.
- `handleDownloadScript` returns `text/plain`, filename from
  `slugify(title) + ".txt"`.
- `handleExportFountain` returns the raw text with a `.fountain` filename
  (this route previously rendered the workspace page because it had no
  handler).

**Acceptance criteria.**
1. For every test input, every non-empty input line appears in the output
   (`TestFormatForTxtIsLossless`).
2. Layout: headings uppercased with a blank line before, cues/dialogue/
   parentheticals indented (`TestFormatForTxtLayout`).
3. Download content-type is `text/plain`, disposition contains
   `filename="my-movie.txt"` for a title "My Movie".
4. Fountain export equals the raw content.
5. Ownership: non-owner download 404s.

---

## Task 4 — Workspace UI bug fixes [DONE]

**Purpose.** Three defects made the editor hostile: a file-picker opened on
every page load; leaving the page force-downloaded a file; the save-status
element did not exist, so auto-save threw and showed nothing.

**Scope.**
- Import is triggered only by the Import button (hidden `<input type=file>`).
- `beforeunload` no longer downloads; it flushes a pending save via
  `navigator.sendBeacon`.
- The `#status` element exists; auto-save shows "Saving…" then "Saved ✓" or
  "Save failed"; saves are debounced 800 ms.
- Download link flushes a pending save before navigating.
- Title input in the toolbar saves the script title.

**Acceptance criteria.**
1. On page load, no file dialog appears and no download starts.
2. Typing in the editor updates the status element and persists via
   `/scripts/{id}/save`.
3. Leaving the page fires `sendBeacon` (no download).
4. No reference to a non-existent DOM id remains in the workspace template.

---

## Task 4b — Hybrid storage: local-first cache with server sync [DONE]

**Purpose.** The user's constraint is zero paid storage. Server-side SQLite is
already free (a file on disk, not a service), so the storage layer stays. But
editing should also be *local-first*: instant writes to the browser cache,
full offline editing, and a graceful sync back to the server when
connectivity returns. The .txt download is the user's durable, portable copy.

**Scope.**
- The workspace renders `serverTs` (server's last-save epoch-ms) and
  `downloadName` (slugged .txt filename).
- Every keystroke writes `{content, title, savedAt}` to `localStorage`
  (key `sw:script:{id}`) synchronously, so even a tab crash or lost network
  cannot lose keystrokes.
- The debounced server save adopts the server's `updatedAtMs` on success so
  the cache never looks newer than the server once actually synced; on
  failure the cache keeps a `Date.now()` timestamp, marking the edit pending.
- On page load, hydration compares cache vs server: local newer by > 5 s is
  shown immediately and pushed up; server newer refreshes the cache.
- The `online` event flushes pending edits; `beforeunload` writes the cache
  and `sendBeacon`s a final save (never downloads a file).
- Download fetches the formatted .txt from the server; if offline, it falls
  back to a raw-text blob download straight from the editor.

**Acceptance criteria.**
1. Save response includes `updatedAtMs` (asserted in
   `TestScriptLifecycleViaHandlers`).
2. Workspace HTML includes `serverTs` and `downloadName` (asserted in the
   same test).
3. Offline edit → reload → the offline text is shown and synced on the next
   successful save (hydration + reconnect logic).
4. Offline download produces a raw-text .txt with the correct filename
   instead of failing silently.
5. Clearing the server DB after a session still recovers the script from
   localStorage on the next load.

## Task 4c — Script metadata: logline + duplicate [DONE]

**Purpose.** Let writers pitch and organize: a one-sentence logline per
script, and one-click duplication for variants.

**Scope.**
- `logline` column on `scripts` with a forward migration (`PRAGMA
  table_info` check + `ALTER TABLE` for databases created before the field).
- Save endpoint accepts `logline`; workspace has a logline input; the list
  page shows the logline under each title.
- `POST /scripts/{id}/duplicate` (CSRF-protected) copies title, logline, and
  content as "X (Copy)" and redirects to the new script.

**Acceptance criteria.**
1. Save round-trips logline (`TestStoreUserAndScriptCRUD`).
2. Duplicate copies all fields, appends "(Copy)", and 404s for a foreign
   script (store-level and handler-level, asserted in tests).
3. The workspace renders the logline input and the list renders loglines.

## Task 4d — Offline scripts list [DONE]

**Purpose.** The editor already works offline; the list should at least not
be a dead end.

**Scope.**
- The list page embeds `window.SW_SCRIPTS` (template.JS of the scripts) and
  caches it to `localStorage` (`sw:scripts-list`).
- The workspace "My Scripts" link intercepts offline clicks and shows the
  cached list in an overlay instead of navigating to an unreachable page.
- "+ New Script" guards against offline clicks with an explanatory alert
  (script creation requires the server — it needs a row id).

**Acceptance criteria.**
1. The list page HTML contains the embedded cache (`window.SW_SCRIPTS`).
2. Offline "My Scripts" renders from the cache; offline "New Script"
   explains instead of silently failing.
3. Online behavior is unchanged (normal navigation).

## Task 5 — Fail-fast secrets and server hardening [DONE]

**Purpose.** A hardcoded default signing secret means anyone with the source
can forge sessions; the server had no timeouts or body limits.

**Scope.**
- `SCRIPTWRITER_SESSION_SECRET` required at startup; `run()` returns an
  error and the process exits non-zero without it.
- `http.Server` with `ReadHeaderTimeout` and `IdleTimeout`.
- Session cookie gains a 30-day `MaxAge`.

**Acceptance criteria.**
1. `go run .` with no secret exits non-zero with a clear message.
2. Smoke test (server start + unauthenticated `/`, `/scripts`, `/login`)
   behaves as documented.

---

## Task 6 — CI pipeline [DONE]

**Purpose.** Green-check every push: vet, test, build, docker.

**Scope.** `.github/workflows/ci.yml`: checkout, setup-go 1.25 (version from
`go.mod`), `go vet ./...`, `go test -count=1 ./...`, then a `docker build`
job that depends on the test job.

**Acceptance criteria.** A push with a failing test blocks merge. Note: the
workflow only runs once this folder is its own git repository (the Desktop
repo ignores it) — see the README's "Make it its own repo" section.

---

## Task 7 — OAuth state in durable storage [DONE]

**Purpose.** The in-memory state map broke logins after a restart or with two
instances sharing one domain.

**Scope.**
- `oauth_state(state TEXT PK, created_at)` table, created by the same
  startup migration as everything else.
- `SaveOAuthState` inserts the token and opportunistically purges rows older
  than the 15-minute TTL.
- `ConsumeOAuthState` is a single atomic `DELETE … WHERE state = ? AND
  created_at >= TTL` — existence check, freshness check, and claim in one
  statement. A token can never be replayed, and with multiple app instances
  sharing the database only one can accept a given callback.
- The in-memory map and its mutex are gone from `main.go`.

**Acceptance criteria.**
1. A state saved before a server restart is consumable from a fresh
   connection to the same DB file (`TestOAuthStateSurvivesRestart`).
2. Replay of a consumed token fails (single-use).
3. Unknown tokens are rejected; tokens older than the TTL are rejected by
   the `created_at >=` clause and purged on the next save.
4. Verified live: `/login` → state row appears; callback with the real state
   passes validation; restart → new login still passes.

---

## Task 8 — CSRF token on save [DONE]

**Purpose.** Defense-in-depth beyond `SameSite=Strict`.

**Scope.** Each session carries a random `CSRFToken` (minted in
`ensureCSRFToken`). `handleSaveScript` requires it via the `X-CSRF-Token`
header or the JSON `csrf` field (the `beforeunload` beacon cannot set
headers); `handleDeleteScript`/`handleDuplicateScript` require the `_csrf`
form field. `csrfValid` compares with constant-time `hmac.Equal`.

**Acceptance criteria.**
1. A save without a valid token returns `{"status":"csrf"}` and writes
   nothing (asserted in `TestScriptLifecycleViaHandlers`).
2. The editor's own saves (header) and beacon (body field) still work.
3. Delete/duplicate without `_csrf` return 403.

---

## Task 9 — Rate limiting [DONE]

**Purpose.** Protect the DB from runaway clients.

**Scope.** `ratelimit.go`: per-user fixed-window limiter (120 saves/minute
per user) wrapping `handleSaveScript`; returns 429 when exceeded and GCs
stale windows. In-memory by design — documented as per-instance.

**Acceptance criteria.** `TestRateLimiter` verifies the window, the limit,
per-user isolation, and window reset; a burst over 120/min returns 429 via
the `rateLimited` wrapper.

---

## Task 10 — Backups, health check, structured logging [DONE]

**Purpose.** Operability: prove the DB is alive, back it up, and log
requests.

**Scope.**
- `GET /healthz` pings the database and returns `200 ok` (or 503).
- `scripts/backup.sh`: `sqlite3 .backup` snapshot + `PRAGMA integrity_check`
  + retention (default keep 14). Verified live: backup then restore returns
  the data.
- `log/slog` per-request lines (method, path, status, duration_ms, remote)
  via `withLogging`, plus a startup line.
- `Makefile` with `make dev/test/vet/backup/docker`.

**Acceptance criteria.** `/healthz` returns 200 iff DB reachable; the backup
command restores to a working copy (verified); logs include
method/path/duration.

---

## Task 11 — Live screenplay formatting in the editor [DONE — v1]

**Purpose.** The product promise: auto-formatted script format as you type.

**Scope.** A "Formatted view" checkbox in the workspace toolbar. When on,
the textarea is hidden and a styled rendering takes its place: scene
headings (`INT./EXT.`) bold+uppercase, character cues centered, dialogue and
parentheticals indented, transitions right-aligned. The JS renderer mirrors
`format.go`'s heuristics and re-renders on every keystroke. The raw text in
the textarea is never modified — it is a pure view, per Vow #2.

**Acceptance criteria.**
1. Typing `INT. KITCHEN - DAY` with the view on styles it as a heading
   immediately (re-render on `input`).
2. Toggling back to source shows the identical raw text (lossless).
3. Works offline after load (pure client-side rendering).
4. The workspace template contains the toggle (`format-toggle`) — asserted
   in `TestScriptLifecycleViaHandlers`.

---

## Task 12 — Smart import [DONE]

**Purpose.** Importing a .txt should mark up screenplay elements, not just
paste.

**Scope.** `normalizeImport` runs on every file import: lines matching a
scene heading, transition, or character-cue pattern are uppercased; every
other line is left exactly as written. No line is dropped or reordered.

**Acceptance criteria.**
1. Importing a plain script uppercases detected headings and cues.
2. Everything else — action lines, dialogue text, spacing — is untouched;
   every line survives (same losslessness contract as export).
3. Runs purely client-side before the first save.

---

## Task 12b — PDF export + export-all [DONE]

**Purpose.** A presentation-quality PDF and a one-click backup of the whole
library.

**Scope.**
- `pdf.go`: a dependency-free PDF writer using the base-14 Courier font
  (8.5x11", 1" margins, 12pt, 65 chars/line, 54 lines/page, uncompressed
  content streams). `GET /scripts/{id}/download/pdf` serves it; verified
  structurally (header, EOF, xref offsets, multi-page).
- `GET /scripts/export-all` zips every script as a formatted .txt using
  `archive/zip`; the list page gains an "Export all (.zip)" button.

**Acceptance criteria.** `TestFormatScriptPDF` (header, content present,
multi-page) and `TestExportAllAndPDFRoutes` (zip with one entry per script
containing formatted text; PDF route content-type/filename) pass.

---

## Task 12c — List search, dark mode, word count [DONE]

**Purpose.** Everyday UX: find scripts, comfortable night reading, and a
sense of script length.

**Scope.** A live search/filter box on the My Scripts list (filters rows by
title or logline); `prefers-color-scheme` dark stylesheets for all four
templates; a live word count + page estimate (≈ 500 words/page) in the
workspace footer.

**Acceptance criteria.** Typing in the search box hides non-matching rows;
dark OS setting renders dark pages; the word count updates on every
keystroke. All client-side.

---

## Task 13 — Ads: custom banners (no ad network) [DONE]

**Purpose.** Monetize without breaking dev. All pages render a visible
placeholder creative ("Your ad here — contactae2000@gmail.com",
mailto-linked) in their ad slots; the workspace carries both a banner and an
interstitial slot. Every page also renders four pinned corner ads (top-left,
top-right, bottom-left, bottom-right) built from the same single source of
truth (`cornerAdsHTML` wraps `adSlotHTML`).

**Scope.** The user chose custom banners over Google AdSense: `adSlotHTML`
(a startup constant) renders the site's own "your ad here" creative in every
slot — there is no ad network integration, no third-party script, and no
CSP exception for ad origins. A real sponsor replaces the mailto link.

**Acceptance criteria.** Every page renders the banner with the mailto link
(verified by the smoke test's "login ad slot" check); the CSP allows no
third-party origins. AdSense env vars (`ADSENSE_CLIENT`/`ADSENSE_SLOT`)
were removed from the code and docs.

---

## Task 14 — Legal and ops hygiene [DONE — pages + license; monitor pending]

**Purpose.** Ship responsibly: privacy policy, terms, license, uptime
check.

**Scope.**
- `/privacy` and `/terms` static pages (Google sign-in data, cookies/local
  storage, ownership of scripts, no data selling, contact email) linked
  from the footer of every page.
- `LICENSE` (MIT) added.
- Uptime monitoring documented in the README (UptimeRobot / Better Stack
  free tiers pointed at `/healthz`) — the actual monitor requires the live
  deployment, which needs the user's keys/domain.

**Acceptance criteria.** Both pages render at `/privacy` and `/terms`
(asserted in `TestHealthAndLegalPages`) and are linked from login, list, and
workspace footers.

---

## Task 15 — Sharing, version history, FDX, title page, goals, shortcuts [DONE]

**Purpose.** Turn the editor from a single-user scratchpad into a writer's
workbench: share drafts read-only, never lose a save, and export to the
industry-standard Final Draft format.

**Scope.**
- **Sharing.** `POST /scripts/{id}/share` mints a random 128-bit token
  (`generateOAuthState`, cryptographically random; refuses on RNG failure)
  stored in `scripts.share_token`; the public, unauthenticated
  `/share/{token}` page renders a formatted read-only view plus a `.txt`
  download. `POST /scripts/{id}/share/revoke` clears the token and kills
  the link (verified 404). CSRF-protected; `Duplicate` deliberately does
  NOT copy the token.
- **Version history.** Every save snapshots the previous state into
  `script_versions` (capped via `maxVersionsPerScript`, pruned oldest
  first); `GET /scripts/{id}/history` lists them (owner-gated, `errNotFound`
  → 404 for non-owners); `POST /scripts/{id}/restore/{version}` rolls back
  the text — and now snapshots the current state first so the restore
  itself is undoable.
- **FDX export.** `fdx.go` renders Final Draft XML (paragraph Types 1–6,
  same line classification as format.go), XML-escaped throughout, served at
  `/scripts/{id}/export/fdx`.
- **PDF title page.** `formatScriptPDF` emits a centered title page
  (title/byline/contact/logline) when any metadata exists; script starts on
  a fresh page.
- **Word goal.** `scripts.word_goal` column; the workspace footer shows a
  progress bar against a target, live word count included.
- **Keyboard shortcuts.** Tab indents, Cmd/Ctrl+B inserts `**bold**`,
  Cmd/Ctrl+I inserts `*italic*` — Fountain markers that survive plain-text
  export (Vow #2).
- **Manual dark-mode toggle.** All four templates refactored to CSS custom
  properties (`--bg`, `--card`, …); a head script applies
  `localStorage['sw:theme']` (auto/dark/light) before first paint; toggle
  buttons on the workspace (🌓) and list (Theme) cycle auto → dark → light.
  `prefers-color-scheme` remains the default via `:root:not(.light)`.

**Acceptance criteria.** `TestShareHistoryFDXAndWordGoal` covers: word
goal/byline/contact persist; share create → public page/download → revoke →
404; history lists versions and restore rolls back; history 404s for
non-owners; FDX is valid `FinalDraft` XML with content; PDF starts with
`%PDF-` and carries title + byline. All assertions green in CI.

---

## Task 16 — Reading, exporting, and hardening extras [DONE]

**Purpose.** Finish the writer's workflow: read the script anywhere (HTML),
understand it at a glance (scene/character index, sort), and never be locked
in (full account export) — while hardening the public surface (share rate
limit, security headers) and proving the backup story with a test.

**Scope.**
- **HTML export.** `formatForHTML` renders a self-contained, print-friendly
  page (`/scripts/{id}/export/html`) with the same element classification
  as the .txt/PDF/FDX exports — headings/transitions/cues uppercased,
  dialogue indented — plus a workspace button. Every line preserved.
- **Script stats.** Workspace "Stats" button opens a panel with a scene
  index (heading + per-scene word count) and a character index (cue
  counts), computed client-side from the raw text with the same heuristics
  as `normalizeImport`. Zero network calls.
- **List sorting.** My Scripts gains a client-side sort control: recently
  updated (default), title A–Z, oldest first. Rows carry
  `data-title`/`data-updated` attributes.
- **Account data export.** `/scripts/export-account` returns the user's
  whole history as JSON — profile (name/email), every script with all
  metadata, and each script's version history — served as an attachment.
  Nothing is ever locked in.
- **Share rate limiting.** The public `/share/{token}` and
  `/share/{token}/download` routes are wrapped in a per-IP fixed-window
  limiter (60/min, `limitShare` + `ipKey` honoring `X-Forwarded-For`),
  because those routes have no session to limit by.
- **Security headers.** Every response gets `X-Content-Type-Options:
  nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and a
  CSP that permits inline styles/scripts (the templates need them) and no
  third-party origins — the site loads nothing external.
- **Backup test.** `TestBackupScript` seeds a temp DB, runs
  `scripts/backup.sh`, and asserts the snapshot exists, passes integrity,
  and reads back the script via a fresh store connection. Skips gracefully
  when the `sqlite3` CLI is absent.
- **History snippets.** The version list JSON now includes a whitespace-
  normalized 140-char snippet per version, shown in the history panel so a
  writer can tell versions apart before restoring.

**Acceptance criteria.** `TestHTMLExportAndAccountExport` (HTML export
renders element classes + content, owner-gated 404; account export is valid
JSON with scripts + versions), `TestSecurityHeaders` (all four headers set
on every response), `TestShareRateLimiter` (burst past limit → rejected;
different IP unaffected), `TestBackupScript` (backup written, restorable),
and the workspace/list live smoke (stats button, sort control, export
buttons present). All green in CI.

---

## Task 17 — Trash, stats depth, sample, and site polish [DONE]

**Purpose.** Complete the "never lose a word" promise with a recoverable
soft delete; make the Stats panel genuinely useful; and give the site a
finished feel (sample content, favicon, link previews, branded errors).

**Scope.**
- **Trash (soft delete).** `scripts.deleted_at` column (fresh schema + one-
  line forward migration). `DeleteScript` now soft-deletes (marks the row),
  clears any share token (a trashed script's public link dies), and the
  script disappears from the active list, workspace, and share lookups
  (`deleted_at IS NULL` filters everywhere). `GET /scripts/trash` lists
  trashed scripts; `POST /scripts/{id}/restore` un-deletes; `POST
  /scripts/{id}/purge` is the single irreversible action, only for
  owner-owned trashed rows. Version history rides along (FK cascade on
  purge).
- **Stats depth.** The Stats panel now reports per-character *spoken words*
  (dialogue after a cue, parentheticals excluded) alongside cue counts, and
  each scene in the index is clickable — it jumps the editor cursor to that
  scene's line.
- **Sample screenplay.** A "Sample" toolbar button loads a starter
  screenplay (with confirm when the editor has content), so a new writer
  immediately sees the formatting contract.
- **Favicon + meta.** `/favicon.svg` (inline SVG clapperboard, cached) is
  linked from every template head; the share page carries `og:title` /
  `og:description` (logline, else a content snippet) so pasted links
  preview; the login page carries site-level OG tags.
- **robots.txt + branded errors.** `/robots.txt` disallows crawlers from
  the session-scoped `/scripts` and `/auth` paths. `renderError` now emits
  a branded page with the correct status code, a message, and a way back
  (this replaced the old bare-text `http.Error`).
- **Session-expiry UX.** A CSRF rejection in the editor now shows
  "Session expired — sign in again" with a working link instead of a dead
  message.

**Acceptance criteria.** `TestTrashLifecycle` (delete → hidden from list,
404 workspace, visible in trash; restore → back with content; purge → gone
from both; non-owner restore → 404). `TestStaticAssetsAndErrorPage`
(favicon/robots public, branded 404 carries the right status + page, login
has favicon + OG). Stats logic verified with node (cue counts, spoken word
counts, scene line numbers). All green in CI.

---

## Task 18 — Editing ergonomics and transport efficiency [DONE]

**Purpose.** Make the editor feel like a real writing tool (find/replace,
line numbers, shortcuts help, FDX interop) and make the transport cheap for
every visitor (gzip) and every region (A4 PDFs).

**Scope.**
- **FDX import.** The file picker now accepts `.fdx`; `parseFDX` (client-
  side `DOMParser`) converts Final Draft XML paragraphs back into raw
  editor text. Scene headings / characters / dialogue / action /
  parentheticals all become plain lines — the same losslessness contract as
  every other import; an unparseable file shows a clear error instead of
  clobbering the editor. Round-trip verified against the Go `formatForFDX`
  output shape.
- **Find & replace.** A Find bar (toolbar button or Cmd/Ctrl+F) offers
  find / replace-one / replace-all with match counting (n/total) and
  case-insensitive matching; edits flow through the normal save pipeline.
- **Line numbers.** A gutter next to the textarea updates on input and
  scrolls in sync with the editor.
- **Concurrent-edit warning.** When hydration finds the server version
  newer than this browser's cache (an edit on another device), a banner
  explains the situation and offers "Keep my version instead" — no silent
  clobbering either way.
- **gzip.** `withCompression` serves HTML/JSON gzip-encoded when the client
  advertises it (with `Vary: Accept-Encoding`); binary downloads pass
  through untouched. Compose order in `newMux()`:
  `withSecurityHeaders(withCompression(mux))`.
- **PDF page sizes.** `formatScriptPDFSize(script, page)` derives character
  and line capacities from the page; the toolbar offers **PDF (Letter)**
  and **PDF (A4)**; filenames carry the size (`title-letter.pdf`,
  `title-a4.pdf`).
- **Shortcuts help.** A `?` button opens a popup listing Tab / B / I / F /
  S shortcuts. Cmd/Ctrl+S now saves immediately.
- **Mobile responsive.** The workspace toolbar, title/logline inputs, meta
  row, and header wrap gracefully under 720px; the editor scales its
  height.

**Acceptance criteria.** `TestCompression` (gzip round-trip on `/privacy`,
`Vary` header, identity when not requested), `TestPDFPageSizes` (Letter
filename + MediaBox 612x792; `?size=a4` → `-a4.pdf` + MediaBox 595x842),
`TestWorkspaceNewUIHooks` (find bar, help, line numbers, parseFDX, `.fdx`
accept, Letter/A4 PDF links all present). All green in CI.

---

## Task 19 — Search, compare, account control, and deployability [DONE]

**Purpose.** Close the remaining workflow and operations gaps: find anything
in any script, diff drafts, hand a writer full control over their account,
and give operations a deploy-time smoke check.

**Scope.**
- **Full-text search.** `GET /scripts/search?q=` matches title, logline,
  AND content (case-insensitive LIKE) and returns a light JSON row list;
  the My Scripts search box now calls it debounced while online (content
  search), with the instant client-side title/logline filter as offline
  fallback.
- **Version compare.** `GET /scripts/{id}/version/{versionID}` returns one
  snapshot's full content (owner-gated); the history panel gains
  checkboxes + a Compare button that renders a line diff (green added, red
  removed) without touching the editor.
- **Self-service account deletion.** `/account` shows profile, script
  count, and a delete form that requires typing `DELETE` (CSRF-protected,
  double-safe). `store.DeleteUser` removes the user and — with
  `PRAGMA foreign_keys=ON` now enabled — cascades to scripts and versions.
  The session cookie is cleared before redirecting.
- **Login rate limiting.** `/login` and `/auth/callback` are wrapped in a
  per-IP 30/min limiter (`limitLogin`) so a scripted OAuth flood is cheap
  to stop.
- **Fountain title-page import.** Importing a `.fountain` file lifts
  `Title:` and `Author:`/`Credit:` lines into the title/byline fields
  before normalizing the body.
- **Accessibility.** The save status is `role="status" aria-live="polite"`;
  the editor and title inputs carry labels; screen readers hear save
  state changes.
- **Print.** A Print button renders the formatted view and calls
  `window.print()` with print CSS that hides everything but the script
  (`#print-zone`).
- **Smoke test.** `scripts/smoke.sh [BASE_URL]` checks the public surface
  of a *deployed* instance — health, ad slot, legal pages, security
  headers, gzip, favicon/robots, branded 404 — and `make smoke
  BASE_URL=…` runs it.

**Acceptance criteria.** `TestSearchAndVersionContent` (search matches
across all three fields, owner-gated 404s, version content endpoint),
`TestAccountDeletion` (page renders, wrong confirm → 400, correct confirm
removes user + scripts), `TestCompression` etc. stay green; the smoke script
passes against a live server (14 checks). All verified live.

---

## Task 20 — Session control, trash ergonomics, and writing focus [DONE]

**Purpose.** Give writers control over their session and their dead scripts,
and make long writing sessions distraction-free.

**Scope.**
- **Session versioning.** `users.sess_version` column; every session cookie
  carries the version it was minted at; `requireUser` rejects cookies whose
  version is older than the user's current one (treated as logged out).
  `/account` gains a **Log out everywhere** button that bumps the version,
  instantly invalidating every other device's session.
- **Share-page PDF.** `GET /share/{token}/download/pdf` serves the same
  PDF the owner can download — no login needed (the token is the
  capability); the share page offers both .txt and PDF.
- **Empty trash.** `POST /scripts/trash/empty` permanently purges every
  trashed script (owner + CSRF); the trash page gets an "Empty Trash"
  button with a hard double-confirm.
- **Bulk delete.** The My Scripts list gains row checkboxes + a select-all;
  "Delete selected" submits one `POST /scripts/bulk-delete` (comma-
  separated ids) that soft-deletes the batch and clears each share token.
- **Graceful shutdown.** `run()` now listens for SIGINT/SIGTERM and calls
  `server.Shutdown` with a drain timeout, so in-flight saves finish before
  the process exits (verified live: SIGTERM logs "draining connections").
- **Focus mode.** A Focus toolbar button toggles `body.focus-mode`, hiding
  everything but the editor (toolbar, ads, footer, panels) for distraction-
  free drafting; the button flips to "Exit focus".
- **Daily word tracking.** The footer shows "today: N words" — the max
  words seen in any script today, tracked in localStorage per calendar
  day, alongside the per-script word count and goal bar.
- **Find-bar keyboard nav.** Enter = next match, Shift+Enter = previous
  match, in addition to the ↑/↓ buttons.
- **URL-safe share tokens (regression).** `generateOAuthState` — reused
  for share tokens — emitted `/` via `base64.StdEncoding`, which split the
  `/share/{token}` path so a share link could silently fall through to the
  homepage (a flaky test exposed it). Switched to `base64.RawURLEncoding`;
  `TestShareTokenIsURLSafe` guards it (200 tokens, none contain `/`, `+`,
  or `=`).

**Acceptance criteria.** `TestLogoutEverywhere` (old cookie rejected after
bump, fresh cookie works), `TestBulkDeleteAndEmptyTrash` (batch soft-delete
→ trash, empty-trash purge), `TestSharePagePDF` (public PDF + share-page
link), `TestWorkspaceBatchHooks` (focus/today/find ids present), and the
share-token URL-safety guard are green; the suite is stable across repeated
runs (the pre-existing share flake is gone). SIGTERM drain verified live.

---

## Task 21 — Reliability and ops hygiene [DONE]

**Purpose.** Make the running service resilient under load and over time:
no "database is locked" 500s from overlapping autosaves, honest rate-limit
signals to clients, correlated request logs, a container health probe, and
friendlier failure pages.

**Scope.**
- **SQLite busy_timeout.** The DSN now carries `?_pragma=busy_timeout(5000)`
  so a writer that hits WAL's single-writer lock waits up to 5 s instead of
  failing with SQLITE_BUSY. Auto-save, history snapshots, and backups can
  overlap in production; `TestBusyTimeoutConcurrentWrites` fires 12
  goroutines of overlapping create+save and expects all of them to land.
- **Rate-limit headers.** The save, share, and login limiters all emit
  `X-RateLimit-Limit` / `X-RateLimit-Remaining` on every response they
  guard, so clients (and proxies) can back off before the 429.
- **OAuth error handling.** `handleCallback` now checks Google's
  `?error=` query first (e.g. `access_denied` when a user declines consent)
  and renders a branded 401 explaining the decline instead of trying to
  exchange a code that doesn't exist. `TestOAuthDeniedError` covers it.
- **Visibility-change flush.** Hiding the tab (switch/background/close)
  flushes the local cache and fires an immediate save if online — the
  debounce timer may not have fired yet, and sendBeacon is the backstop.
- **Search highlighting.** My Scripts search results wrap matches in
  `<mark>` (case-insensitive, regex-escaped, HTML-escaped first) in titles
  and loglines, server-side results and the instant client filter alike.
- **Request IDs.** `withRequestID` stamps every response with
  `X-Request-Id` (honoring a trusted proxy's inbound id, else generating
  one) and the access log echoes it, so a reported error can be correlated
  across logs and proxy layers.
- **Docker HEALTHCHECK.** The image now runs `curl -fsS
  http://127.0.0.1:8080/healthz` every 30 s — `/healthz` checks DB
  reachability, so an orchestrator sees liveness AND readiness in one
  probe. `make check` runs build + vet + test as the local gate.

**Acceptance criteria.** `TestRequestIDAndRateHeaders` (id present + proxy
id honored + login budget headers), `TestOAuthDeniedError` (401 + friendly
body), `TestBusyTimeoutConcurrentWrites` (no SQLITE_BUSY under overlap),
and the workspace hook tests stay green; the 14-check smoke script still
passes live with the new headers present. All verified live.

---

## Task 22 — Deployability, backups, and polish [DONE]

**Purpose.** Hand a deployer everything they need to go live, and close the
last small gaps: per-script backups, a search-engine story, bulk recovery
from the trash, writing analytics, and friendlier rate-limit pages.

**Scope.**
- **CI hardening.** The test job runs `go test -race -count=1 ./...`; a new
  `smoke` job builds the binary, boots it with a throwaway secret, and runs
  `scripts/smoke.sh` against the live instance — CI now proves the server
  starts and serves correctly, not just that the unit tests pass.
- **Deploy bundle.** `deploy/scriptwriter.service` (hardened systemd unit:
  `NoNewPrivileges`, `ProtectSystem=strict` with the DB dir writable),
  `deploy/Caddyfile` (automatic HTTPS reverse proxy), and `deploy/README.md`
  (both bare-binary and Docker paths, env file, backups cron, upgrade
  steps).
- **Single-script JSON backup.** `GET /scripts/{id}/export/json` downloads
  one script — metadata + content + full version history — as a JSON
  attachment (`Backup (.json)` button in the workspace). Owner-gated like
  every other export.
- **Sitemap + robots.** `GET /sitemap.xml` lists the public, indexable
  pages (`/`, `/login`, `/privacy`, `/terms`); `/robots.txt` now points at
  it. Everything under `/scripts` and `/share` stays unlisted — login or a
  capability token gates it.
- **Bulk restore.** The trash page gains row checkboxes + select-all and a
  "Restore selected" form posting to `POST /scripts/bulk-restore` (comma-
  separated ids, owner + CSRF) — the mirror of the list page's bulk delete.
- **7-day writing trend.** The Stats panel renders a bar chart of the last
  7 days from the existing `sw:daily` localStorage tracker (proportional
  bars, min-height for light days, MM-DD labels). Pure client-side, zero
  network.
- **Panel accessibility.** The share, history, and stats panels are now
  `role="dialog"` with a label, the close control receives focus on open,
  focus returns to the opening button on close, and Esc closes any panel.
- **Branded 429 pages.** The save/share/login rate limiters render the
  themed error page (real 429 status) instead of a bare text response.
- **Workspace Duplicate** was already present from the list page era —
  verified, no change needed.

**Acceptance criteria.** `TestSingleScriptJSONExportAndSitemap` (export
content + non-owner 404 + sitemap/robots), `TestBulkRestoreFromTrash`
(batch restore returns all three scripts), and `TestBranded429` (30
allowed, 31st is a branded 429 with 0 remaining) are green; the full suite
is stable across repeated runs; the live smoke still passes with the new
routes. All verified live.

---

## Task 24 — Beginner on-ramp: templates, format bar, cheat sheet, starter [DONE]

**Purpose.** Make the app usable by someone who has never written a
screenplay — the mechanics of Fountain syntax should not be a barrier.

**Scope.**
- **Script templates.** `?template=` seeds a new script with title +
  starter content. Six templates: `blank`, `feature` (three-act skeleton
  with beat prompts), `tv` (cold open + acts), `short`, `stage`
  (ACT/SCENE + CURTAIN), and `youtube` (hook/intro/points/outro).
  Unknown template falls back to blank. `TestScriptTemplates` covers
  title, content fragment, and the blank fallback for every template.
- **Template picker.** The list page's "+ New Script" now opens a modal
  with one-click template cards instead of immediately creating a blank
  script. `TestListTemplatePicker` asserts every template link is present.
- **Formatting toolbar.** A second toolbar row in the workspace
  (Insert: Scene heading / Action / Character / Dialogue / ( ) /
  Transition) drops a Fountain element at the cursor and selects the
  part to type over (e.g. LOCATION in a scene heading). Selected text is
  reused, with character cues uppercased. Elements land on their own
  line with blank-line separation. Logic verified in node (empty
  editor, append, selection reuse, mid-text insertion).
- **"How to write" cheat sheet.** A dialog explaining the six elements
  (what each is, a live example, a tip) with an Insert button per row
  that drops the element into the page. Focus + Esc managed like the
  other panels. `TestWorkspaceBeginnerHooks` asserts the buttons and
  format bar exist.
- **Beat-sheet starter.** A six-question wizard (hero / goal / obstacle /
  setting / stakes / ending) generates a scene-by-scene first-draft
  skeleton — headings, an all-caps character cue, and bracket
  placeholders that weave in the answers — inserted at the cursor.
  Placeholder answers make it work even when a field is left blank.

**Acceptance.** `TestScriptTemplates`, `TestWorkspaceBeginnerHooks`, and
`TestListTemplatePicker` pass; suite green with `-race`; `smoke.sh`
passes against a fresh build.

## Task 23 — Last-mile polish: retry semantics, streaks, a11y, restore [DONE]

**Purpose.** Close the remaining day-one gaps: standards-compliant backoff
signals, writer motivation, screen-reader navigation, a reversible restore
path, container hardening, and honest version identity.

**Scope.**
- **Retry-After on 429s.** All three rate limiters (save/share/login) emit
  the standard `Retry-After` header (seconds until the window resets)
  alongside `X-RateLimit-*`, so proxies and client code can back off
  precisely. `TestBranded429` asserts it is present and >= 1 second.
- **Writing streak.** The workspace footer shows "streak: N day(s)" —
  consecutive days with words written, counted from `sw:daily` (an
  untouched morning doesn't reset the streak; a gap does). Logic verified
  in node against real calendar data.
- **Share-page printing.** The public share page gains a "Print / Save as
  PDF" button and `@media print` CSS that hides the actions/footer and
  prints just the script.
- **Skip-to-content links.** Workspace, list, trash, account, and login
  pages open with a visually-hidden "Skip to content" link that appears
  on keyboard focus and jumps to `#main` (the a11y-recommended nav
  bypass). Audited: no external links use `target="_blank"` without
  protection — there are none, so nothing to fix.
- **Docker runs unprivileged.** The final image creates a `scriptwriter`
  user (uid 10001), `USER scriptwriter`, with the app + DB under
  `/home/scriptwriter`. `apk add curl` runs before the privilege drop.
  deploy/README documents the volume chown.
- **Restore script.** `scripts/restore.sh BACKUP [DB_PATH] [--yes]`
  verifies the backup with `integrity_check`, refuses to run while the app
  is writing (WAL present), snapshots the pre-restore DB
  (`*.pre-restore-*`) so the restore is itself reversible, and requires an
  explicit `--yes`. `TestRestoreScript` covers the refusal and a real
  restore round-trip.
- **Version identity.** Every response carries `X-App-Version` (from Go
  build info; `dev` under a plain build, overrideable via `-ldflags`), and
  the startup log reports it — knowing exactly which build is serving is
  the first step of any incident.
- **Real bug found by browser dogfooding: unknown paths returned 200.**
  `handleHome` is registered at `/`, which also catches *every* unmatched
  path — so `/nope` rendered the login page with 200. It now renders the
  branded 404 for any non-root path. `TestUnknownPathIs404` guards it.
  The dogfood also caught `request_id=<nil>` in the access log: the
  logging middleware read the id from a context it never received; it now
  reads the stamped response header.

**Acceptance criteria.** `TestUnknownPathIs404`, `TestAppVersionHeader`,
`TestRestoreScript`, and the extended `TestBranded429` (Retry-After) are
all green; the full suite passes with `-race`; `scripts/smoke.sh` passes
live; the public surface (login, privacy, terms, branded 404, sitemap) was
verified in a real browser with screenshots.

---

## Definition of done for the whole effort

Every [PENDING] task above is checked off, `go test ./...` is green in CI,
the smoke test passes from a fresh clone, and `SOURCE-OF-TRUTH.md` matches
the code. At that point — and only then — the word "production ready" is
allowed in this repository.
