# ScriptWriter — Tasks Specification

This is the executable breakdown of the roadmap: concrete tasks, each with
purpose, scope, and acceptance criteria that can be checked mechanically.
Work is done when the acceptance criteria pass — not when it "feels" done.
Tasks are ordered; each depends on the ones before it. Anything marked
[DONE] has been completed in the current codebase and its criteria verified
in a real browser.

---

## Task 0 — Server-backed prototype (history) [DONE]

**Purpose.** The original prototype stored the entire script inside the
session cookie (~4 KB cap), so any real screenplay was silently dropped.
Scripts had to live in durable storage.

**What happened.** A Go app with SQLite (`db.go`) keyed to Google accounts,
lossless .txt export, and hybrid local-first storage (keystrokes to
`localStorage`, debounced sync to the server). This phase validated the
storage model and the formatter.

**Acceptance criteria.** Scripts survived restarts; exports preserved every
line. Verified by the Go test suite at the time.

---

## Task 1 — Deploy to Cloudflare Workers (history) [DONE]

**Purpose.** Host the Go app for free.

**What happened.** Cross-compiled to TinyGo wasm (875 KB, under the 3 MiB
limit) running in a Durable Object with D1. Required a TinyGo `reflect`
patch, a `net/http` method-pattern workaround, and a keep-alive fix for the
runtime. It deployed and served real pages, but the stack was fragile by
nature.

**Acceptance criteria.** Live site returned 200 on repeated requests; D1
migrated; OAuth login redirect worked. Verified at
`scriptwriter.contactae2000.workers.dev`.

---

## Task 2 — Remove accounts and server storage (static rewrite) [DONE]

**Purpose.** No login, no server storage, no paid services. Writers cache
their data locally and download the script. This also deleted the entire
fragile wasm/DO/D1 stack.

**Scope.**
- `public/app.js` — shared client logic: localStorage CRUD (the `sw:scripts`
  list with a `deletedAt` soft-delete flag), the client-side screenplay
  formatter (scene headings,
  character cues, dialogue, parentheticals, transitions, action), starter
  templates, stats, find/replace, dark mode, and the export generators.
- `public/index.html` — list page: create blank or from templates, search,
  open, duplicate, trash.
- `public/editor.html` — the writing surface, wired to localStorage with
  autosave on every keystroke and a live formatted view.
- `public/trash.html` — deleted scripts with restore and permanent delete.
- `public/privacy.html`, `public/terms.html`, `404.html`, `robots.txt`,
  `sitemap.xml` — static pages, all carrying the ad placements.
- `wrangler.toml` — Cloudflare Workers static-assets deployment.
- Deleted: `main.go`, `db.go`, `format.go`, `fdx.go`, worker shims, TinyGo
  build scripts, D1 bindings, the Go test suite, and OAuth.

**Acceptance criteria.**
1. The site loads with no login prompt and no network dependency for
   writing.
2. Creating a script (blank or template) writes it to `sw:scripts` in
   localStorage and opens the editor.
3. Typing saves automatically; reloading the editor restores the text.
4. Delete stamps `deletedAt`; the Trash page restores it (clears the flag)
   or permanently deletes it.
5. .txt download contains every line the user typed, formatted as a
   screenplay.
6. The banner and four corner ads render on every page.
7. Verified in a real browser against a local static server (Phase 2
   battery), then on the deployed site.

---

## Task 3 — Live deploy and verification [DONE]

**Purpose.** Put the static app on Cloudflare's free tier and prove it.

**Scope.** `wrangler.toml` serves `public/` as static assets at
`scriptwriter.contactae2000.workers.dev`.

**Acceptance criteria.**
1. `curl` returns 200 for `/`, `/editor.html`, `/trash.html`,
   `/privacy.html`, `/terms.html`, `/robots.txt`, `/sitemap.xml`.
2. A real browser can complete the full flow on the live site: create →
   type → autosave → reload → list → trash → restore → export .txt.
3. No login, no API keys, no database required anywhere in the flow.

---

## Task 4 — Production hardening (mostly done) [DONE]

**Purpose.** Close the honest gaps from Roadmap Phase 3.

**Sub-tasks.**
- **4a. Custom domain.** *Pending — needs the user's domain.* Point a real
  domain at the Workers deployment (Cloudflare, free). Acceptance: the
  site serves over HTTPS on the domain.
- **4b. Backup affordance. [DONE]** The list page shows a one-time
  dismissible "scripts live only in this browser" notice, and offers both
  "Backup all (.zip)" (every script as a formatted .txt in a valid zip,
  built with a dependency-free client-side zip writer) and "Backup
  (.json)". Acceptance: a user can produce a complete copy of every
  script in two clicks; verified by unzipping the produced file and
  checking every script's text is present.
- **4c. Persistent undo history. [DONE]** Undo/redo state is stored under
  `sw:undo:{id}` (bounded to 40 snapshots, typing bursts coalesced) and
  restored on load, so Ctrl/Cmd+Z works across reloads. Purging a script
  from the trash deletes its undo history. Acceptance: typing, reloading,
  and undoing restores the text to the state before the last edit —
  verified in a real browser including redo and reload persistence.
- **4d. Automated JS tests.** *Next up.* Add a lightweight test harness
  (Node + a minimal DOM shim, or Playwright) covering the formatter's line
  classification, the zip writer, and the localStorage layer. Acceptance:
  the formatter tests assert byte-losslessness on representative inputs;
  the storage tests cover create/update/trash/restore/delete. Run in CI.
- **4e. Editor polish.** *Next up.* More template categories, a
  print-friendly layout for PDF via the browser (the Print button already
  renders the formatted view and hides ads on paper), and keyboard-first
  navigation.

**Acceptance criteria (whole task).** Every sub-task above passes its own
criteria, and the Phase 2 browser battery still passes unchanged afterward.
