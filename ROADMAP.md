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

9b. **Share, history, FDX, title page, goals, shortcuts — DONE.** The
    writer's-workbench layer landed in one batch, all verified by
    `TestShareHistoryFDXAndWordGoal`:
    - **Read-only share links.** `/share/{token}` renders a formatted view
      + `.txt` download for anyone with the link; revoke kills it (404).
    - **Autosave version history.** Every save snapshots the previous state
      (capped); history lists them, restore rolls back and is itself
      undoable. Owner-gated (404 for non-owners).
    - **FDX export.** Final Draft XML — the industry standard — with the
      same line classification as every other export.
    - **PDF title page.** Title/byline/contact/logline lead the PDF on a
      centered page before the script.
    - **Word goal.** Set a target; the footer shows a live progress bar.
    - **Keyboard shortcuts.** Tab indents; Cmd/Ctrl+B and Cmd/Ctrl+I insert
      Fountain bold/italic markers that survive plain-text export.
    - **Manual dark-mode toggle.** CSS custom properties everywhere, a
      pre-paint script, and auto → dark → light toggle buttons on the
      workspace and list (OS dark stays the default).

9d. **Trash, stats depth, and site polish — DONE.** Delete is now
    recoverable: scripts go to a trash page (with version history) and only
    leave forever on an explicit, double-confirmed purge. The Stats panel
    reports per-character spoken words and jumps the cursor to a clicked
    scene. A Sample button loads a starter screenplay; the site gained a
    favicon, OpenGraph previews on share links, robots.txt, branded
    error pages, and an actionable "session expired" message.
9c. **Reading, exporting, and hardening extras — DONE.** The export
    family is complete: HTML (self-contained, print-friendly), FDX, PDF
    with a title page, .txt, Fountain, and a whole-library .zip — plus a
    full account JSON export so nothing is ever locked in. The workspace
    gains a Stats panel (scene index with per-scene word counts, character
    index with cue counts) and the list gains client-side sorting. The
    public share endpoints are now rate-limited by IP, every response
    carries hardening headers (CSP, nosniff, frame, referrer), version
    history shows content snippets, and the backup script is proven by an
    automated test.

9e. **Editing ergonomics + transport efficiency — DONE.** The editor gained
    find &amp; replace (Cmd/Ctrl+F, match counting, replace-all), a synced
    line-number gutter, a shortcuts help popup, immediate Cmd/Ctrl+S, and
    a concurrent-edit banner that offers "keep my version" instead of
    silently overwriting. FDX files now import back into the editor. Every
    HTML/JSON response is gzip-encoded when the client accepts it, and PDFs
    export in both Letter and A4 with correct layout per size. Mobile
    layout wraps cleanly under 720px.

9f. **Search, compare, account control, deployability — DONE.** Search
    now covers full text (title/logline/content) via a debounced server
    endpoint, the history panel can diff any two versions, and account
    deletion is self-service (typed confirmation, CSRF, cascade). Login
    endpoints are rate-limited per IP, Fountain imports lift their title
    page into metadata, the editor got a print button and screen-reader
    status announcements, and `scripts/smoke.sh` (14 checks) proves a
    deployed instance is serving correctly.

9g. **Session control, trash ergonomics, writing focus — DONE.** "Log out
    everywhere" bumps a per-user session version so every older cookie dies
    instantly — no session registry needed. The trash gained an Empty
    Trash purge and the list gained bulk delete (checkboxes → one request).
    Share links now carry a PDF download alongside the .txt. Focus mode
    hides everything but the editor; the footer tracks "today: N words";
    find &amp; replace navigates with Enter/Shift+Enter. The server drains
    in-flight saves on SIGTERM. A real regression was caught and fixed
    here: share tokens were minted with `base64.StdEncoding`, whose `/`
    could split the `/share/{token}` route and silently land on the
    homepage — now URL-safe, with a 200-token guard test.

9h. **Reliability and ops hygiene — DONE.** SQLite now waits up to 5 s for
    the write lock (`busy_timeout`) instead of 500-ing on overlapping
    autosaves — proven by a 12-goroutine concurrent-write test. The save,
    share, and login rate limiters advertise `X-RateLimit-Limit`/
    `X-RateLimit-Remaining` so clients back off before the 429. Google
    denying OAuth consent now shows a friendly branded page. Hiding the
    tab flushes a pending save; search results highlight matches in the
    list; every response carries a correlatable `X-Request-Id` echoed in
    the access log. The Docker image ships a HEALTHCHECK against
    `/healthz` and `make check` gates build+vet+test locally.

9i. **Deployability, backups, polish — DONE.** CI now runs the race
    detector and boots the real binary to run the smoke script; the repo
    ships a hardened systemd unit, a Caddyfile, and a deploy README for
    both bare-binary and Docker paths. Each script can be backed up alone
    as JSON (meta + content + history), the trash gained bulk restore to
    mirror bulk delete, a sitemap lists the public pages (robots.txt
    points at it), the Stats panel shows a 7-day writing trend, the
    overlay panels are keyboard/screen-reader friendly (focus + Esc), and
    rate-limit hits render the branded error page instead of plain text.

9j. **Last-mile polish — DONE.** 429s carry the standard `Retry-After`
    header; the footer shows a writing streak; the share page prints
    cleanly (button + print CSS); every main page has a skip-to-content
    link; the Docker image runs as an unprivileged user;
    `scripts/restore.sh` restores from a backup safely (integrity check,
    refuses while the app runs, reversible, `--yes` required); responses
    identify their build via `X-App-Version`. Browser dogfooding of the
    public surface caught two real bugs, both fixed: unknown paths
    silently returned the login page with 200 (now a branded 404), and
    the access log's request_id was always `<nil>` (now read from the
    stamped header).

9k. **Beginner on-ramp — DONE.** People who have never written a script
    now have four crutches: (1) six one-click **templates** (feature /
    TV / short / stage / YouTube / blank) offered in a picker modal when
    creating a script; (2) a **formatting toolbar** that inserts scene
    headings, action, character cues, dialogue, parentheticals, and
    transitions at the cursor — no Fountain syntax needed; (3) a
    **"How to write" cheat sheet** dialog explaining each element with a
    live example and an insert button; and (4) a **beat-sheet starter**
    that turns six answers (hero, goal, obstacle, setting, stakes,
    ending) into a scene-by-scene first-draft skeleton. Everything
    degrades gracefully: templates fall back to blank on an unknown
    key, and starter placeholders work even when a field is left empty.

## Phase 3 — Monetization and scale

10. **Ads — DONE (custom banners).** Every slot renders the site's own
    "your ad here — contactae2000@gmail.com" creative (a mailto link), rendered as one banner plus four pinned corner ads on every page. The
    user chose custom banners over Google AdSense, so there is no ad
    network integration at all — a real sponsor just replaces the mailto
    link in `adSlotHTML`.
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
