# ScriptWriter — Production Readiness Roadmap

**Status: v0.1 (working prototype → production path).** This document is the
living plan for taking ScriptWriter from "it runs on my laptop" to "real
people can rely on it." It is honest about what is done, what is half-done,
and what does not exist yet. Each item lists the goal, why it matters, and the
acceptance criteria that define "done." Items are ordered by dependency: the
foundation must be solid before the features on top of it.

## Phase 0 — Foundation (mostly done as of this writing)

The prototype was a single-file Go app that stored the user's entire script
inside a signed browser cookie. Cookies cap out around 4 KB, so any real
screenplay silently overflowed the cookie and the browser dropped it — total
data loss, with no warning. The export endpoint additionally "re-formatted"
the script by running it through a crude parser and reassembling it, which
threw away any line it did not recognize (FADE IN:, CUT TO:, transitions,
short character names). These two defects made the app unsafe to trust with
real work.

What has been fixed in this pass:

- **SQLite persistence (db.go).** Users and scripts live in a database, keyed
  to the Google account. Scripts are no longer in the cookie; the cookie now
  carries only the user id. There is a per-user "My Scripts" list, create,
  save, rename, and delete.
- **Lossless export (format.go).** The .txt download is now a *view* over the
  raw text: every line the user typed is preserved, laid out with scene
  headings, indented character cues and dialogue. The Fountain export returns
  the raw text untouched.
- **Workspace JS bugs fixed.** The file-picker no longer pops open on page
  load, leaving the page no longer force-downloads a file, and the save
  status indicator actually exists now.
- **Hybrid local-first storage.** The editor writes every keystroke to
  `localStorage` immediately, works fully offline, and syncs to the free
  server SQLite when online (timestamp-based reconcile; offline edits win
  on reconnect). Storage stays at $0 — SQLite is a file, not a paid
  service — and the .txt download is the user's durable copy.
- **Fail-fast secrets.** The app refuses to start without
  `SCRIPTWRITER_SESSION_SECRET` instead of falling back to a hardcoded
  default that would let anyone forge sessions.
- **Hardened server.** Request body size limit on save (2 MiB), read-header
  and idle timeouts, and tests that verify ownership (user B cannot read or
  modify user A's scripts) and export losslessness.

Acceptance criteria for Phase 0 being *done*: `go test ./...` passes, the
smoke test in the docs runs clean, and a script can be created, saved,
downloaded, and deleted through the real HTTP routes with every line of text
surviving the round trip.

## Phase 1 — Hardening (complete as of this writing)

The app is now safe to *use* and safe to *operate*.

1. **OAuth state in shared storage — DONE.** State lives in an `oauth_state`
   table with a 15-minute TTL. `ConsumeOAuthState` is one atomic DELETE
   (existence + freshness + claim), so tokens are single-use and, with
   multiple instances sharing the database, only one instance can accept a
   given callback. Verified: logins survive a server restart; a token saved
   through one connection is consumable from a fresh one.
2. **CSRF defense-in-depth — DONE.** Every session carries a CSRF token
   (minted in `ensureCSRFToken`); save requires it via header or JSON body,
   delete/duplicate via the `_csrf` form field, all compared with
   constant-time `hmac.Equal`. A save without a token is rejected with
   `{"status":"csrf"}` and writes nothing.
3. **Rate limiting — DONE.** Per-user fixed-window limiter (120
   saves/minute) wrapping the save endpoint, returning 429; stale windows
   are GC'd. In-memory by design — documented as per-instance.
4. **Backups + a DB story — DONE.** `scripts/backup.sh` takes a consistent
   `sqlite3 .backup` snapshot, verifies it with `PRAGMA integrity_check`,
   and prunes to the newest N (default 14). `/healthz` returns 200 only when
   the DB answers a ping. Both verified live.
5. **Structured logging — DONE.** `log/slog` per-request lines
   (method/path/status/duration_ms/remote) via a middleware, plus a startup
   line; no more fmt.Printf.
6. **CI — DONE.** `.github/workflows/ci.yml` runs vet + tests, then a Docker
   build, on every push/PR. (The workflow needs this folder to become its own
   git repo to actually trigger — see README.)

## Phase 2 — The actual product (the user-facing promise)

The core promise is "write movie scripts in script format, auto-formatted,
and export to .txt to continue in a text file."

7. **Live screenplay formatting in the editor — DONE (v1).** A "Formatted
   view" toggle renders scene headings, centered character cues, indented
   dialogue, and right-aligned transitions live as you type, re-rendered on
   every keystroke. It is a pure client-side view: the raw text in the
   textarea is never altered (Vow #2). Acceptance: typing a heading styles it
   instantly; toggling back shows identical raw text.
8. **Better import — DONE.** Importing a .txt now runs `normalizeImport`:
   detected scene headings, transitions, and character cues are uppercased;
   every line is kept exactly as written otherwise. No lines dropped, no
   reordering.
9. **Script metadata + organization — DONE.** Loglines, one-click duplicate
   ("X (Copy)"), live search/filter on the list, dark mode, word count +
   page estimate, and **Export all** (every script as a formatted .txt in
   one .zip) all shipped. List shows title + logline + updated time.

## Phase 2 — The actual product (the user-facing promise)

The core promise is "write movie scripts in script format, auto-formatted,
and export to .txt to continue in a text file." Today the app stores text
and exports it readably, but it does not *format as you type*.

7. **Live screenplay formatting in the editor.** The textarea should render
   scene headings, character cues, and dialogue with proper styling (centered
   character names, indented dialogue) as the user types, with a toggle to
   switch between "source" and "formatted" views. This is the feature that
   makes the site feel like a screenplay tool rather than a notepad.
   Acceptance: typing `INT. KITCHEN - DAY` styles it as a heading instantly;
   the raw text is never altered by the view layer.
8. **Better import.** Importing a .txt currently dumps the file into the
   editor. It should attempt to *detect* screenplay elements on import and
   normalize them, while keeping everything the user typed. Acceptance:
   importing a plain .txt marks up scene headings and cues without dropping
   lines.
9. **Script metadata + organization.** A title, logline, and maybe a "last
   edited" sort already exist; add duplicate and export-all. Acceptance:
   users can find, rename, duplicate, and download any of their scripts in
   two clicks.

## Phase 3 — Monetization and scale

10. **Ads — DONE (scaffolding).** Every slot renders a real AdSense auto-ad
    tag when `ADSENSE_CLIENT` is set; otherwise the "your ad here — contact
    ae2000@gmail.com" placeholder. Real ad unit ids are the user's to supply.
11. **Multi-instance readiness — PENDING.** With OAuth state in the DB and
    SQLite being single-writer, scaling horizontally needs either a shared
    Postgres (the clean long-term move) or sticky sessions. Decide based on
    traffic.
12. **Legal + ops hygiene — MOSTLY DONE.** `/privacy` and `/terms` pages
    live and linked from every footer; `LICENSE` (MIT) added; uptime
    monitoring documented in the README (free UptimeRobot / Better Stack
    setup on `/healthz`). Remaining: actually running the monitor once the
    site is deployed.

## Never

- Never store user script content in cookies again.
- Never export through a parser that can drop lines — formatting is a view,
  the raw text is the source of truth.
- Never silently fall back to a default secret.

## Definition of "production ready"

This site is production ready when: data loss is impossible in normal use
(DB-backed, tested, backed up), logins work across restarts and replicas, the
export is byte-lossless, CI is green, the docs in `SOURCE-OF-TRUTH.md` match
reality, and a fresh clone can deploy from the README alone. Everything above
is the checklist; this list is the bar.
