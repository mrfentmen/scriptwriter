# ScriptWriter — Production Readiness Roadmap

**Status: v2.0 (static client-side app, live on Cloudflare Workers).** This
document is the living plan for ScriptWriter: where it has been, where it is
now, and what is left before it is genuinely production-ready. It is honest
about what is done, what is half-done, and what does not exist yet. Items are
ordered by dependency: the foundation must be solid before the features on
top of it.

## Phase 0 — Foundation (complete)

The original prototype was a single-file Go app that stored the user's entire
script inside a signed browser cookie. Cookies cap out around 4 KB, so any
real screenplay silently overflowed the cookie and the browser dropped it —
total data loss, with no warning. The export endpoint also "re-formatted" the
script by running it through a crude parser, which threw away any line it did
not recognize.

Those problems are gone. The history since then:

- **SQLite persistence (db.go).** Users and scripts lived in a database
  keyed to the Google account, with per-user ownership, versioning, and
  trash. This phase proved the storage model.
- **Lossless export (format.go).** The .txt download became a view over the
  raw text — every line preserved, laid out with scene headings and indented
  dialogue. Export tests asserted byte-losslessness.
- **Hybrid local-first storage.** Every keystroke was written to
  `localStorage`, then synced to the server SQLite database by a debounced
  save. An edit survived a tab crash, a lost network, or a server outage.

## Phase 1 — The architecture change (complete)

Two forces pushed us to a new architecture. First, the free hosting tier
(Cloudflare Workers) has hard limits — 3 MiB for a compiled Worker, 10 ms of
CPU per request, no runtime wasm loading — and the Go backend had to be
cross-compiled to TinyGo wasm and run in a Durable Object to fit. That stack
worked, but it was fragile: TinyGo's `reflect` had to be patched, `net/http`
didn't support method-prefixed routes, and the runtime had to be kept alive
past the first request. Second, the user decided there was no point to
accounts or server storage at all: writers keep their scripts locally and
download them.

So we removed the server entirely. **ScriptWriter is now a fully static,
client-side app:**

- **No login, no accounts, no server storage.** Google OAuth was removed.
  Users open the site and write immediately.
- **Everything lives in the browser.** Scripts are stored in `localStorage`
  (the `sw:scripts` list, with a `deletedAt` flag for the trash). No data
  ever leaves the device unless the user exports it.
- **Exports are generated in the browser.** .txt, Fountain, FDX, HTML, and
  JSON are all built client-side and downloaded as files — the user's
  durable, portable copy.
- **The entire Go/wasm/DO/D1 stack was deleted.** `main.go`, `db.go`,
  `format.go`, `fdx.go`, the worker shims, the TinyGo build scripts, and
  D1 are gone. The site is plain HTML/JS served as static assets. This
  removed every failure mode of the previous stack at once.

## Phase 2 — Shipped and verified (complete)

- **List page** (`/`) — create a blank script or from 12 premade structural
  templates (Feature Film, TV Pilot, Short Film, Stage Play, YouTube,
  Horror, Comedy, Documentary, Music Video, Thriller, Rom-Com), each with
  a description in the dropdown; see all local scripts with search, open,
  duplicate, or trash them.
- **Editor** (`/editor.html`) — full-screen writing surface with a live
  formatted view (scene headings, character cues, dialogue, transitions,
  parentheticals, action), starter content, find/replace, stats (word
  count), dark mode, autosave on every keystroke, and offline support.
- **Trash** (`/trash.html`) — deleted scripts with permanent delete or
  restore.
- **Export** — .txt (screenplay-formatted), Fountain, FDX, HTML, and JSON,
  all generated client-side; per-script downloads plus a "Backup all
  (.zip)" and "Backup (.json)" for the whole library.
- **Undo/redo** — Ctrl/Cmd+Z and Ctrl/Cmd+Shift+Z that survive reloads
  (bounded snapshots per script, coalesced typing bursts).
- **Ads** — the banner + four-corner ad placements (`contactae2000@gmail.com
  your ad here`) on every page.
- **Legal** — privacy policy, terms of service, robots.txt, sitemap.xml.
- **Cloudflare Workers static deploy** — live at
  `https://scriptwriter.contactae2000.workers.dev`, verified end-to-end in a
  real browser (create → type → autosave → list → trash → restore → export).

## Phase 3 — Hardening (mostly complete)

The following production-hardening items shipped and are verified in a real
browser:

- **Backup affordances.** The list page carries a one-time dismissible
  notice — "Your scripts are saved only in this browser" — plus two
  one-click backups: **Backup all (.zip)** (every script as a formatted
  .txt inside a valid zip, built client-side with a dependency-free zip
  writer) and **Backup (.json)** (full fidelity, importable).
- **Persistent undo/redo.** Ctrl/Cmd+Z and Ctrl/Cmd+Shift+Z (or Ctrl+Y)
  now undo/redo across reloads — snapshots are stored under
  `sw:undo:{id}`, bounded to 40 steps with typing-burst coalescing. Undo
  history is deleted when a script is purged from the trash.
- **Print-to-PDF.** The editor's Print button renders the formatted view
  and opens the browser print dialog (save as PDF), with ad corners hidden
  on paper.

## Phase 4 — What is left before production-ready (current)

These are the honest gaps. None blocks basic use; each blocks "real people
rely on it for real work."

1. **A custom domain.** The site lives on a `workers.dev` subdomain. For a
   production product you want a real domain (and HTTPS via Cloudflare,
   which is free). This is the single highest-impact remaining item.
2. **Cross-device story.** *Done.* The landing page footer now states
   plainly: "No cloud, no accounts — your scripts stay in this browser"
   (with a hover note that scripts do not sync across devices).
3. **Editor polish.** *Mostly done.* The template picker is a dropdown with
   per-template descriptions, every screenplay element is click-to-explain,
   and keyboard-first editing is covered: Tab indent, Ctrl/Cmd+B/I bold/
   italic, Ctrl/Cmd+F find, Ctrl/Cmd+S save, Ctrl/Cmd+Z undo, Ctrl/Cmd+1..6
   insert elements, Ctrl/Cmd+D duplicate line/selection, Ctrl+Space floating
   insert menu, Esc closes menus/popups. Remaining: more template categories
   and a more robust print-to-PDF path than browser print.
4. **Testing depth.** *Done.* Two suites, both run by `npm test`: 40 unit
   tests (formatter byte-losslessness, storage CRUD against a localStorage
   shim, zip writer validity + round-trips, insert logic) with Node's built-
   in runner, and 30 Playwright browser tests (15 scenarios × desktop +
   mobile viewports) covering the full flow. CI runs both on every push.
   The browser suite has already caught two real bugs: list-page actions
   were hidden on phones, and FADE OUT. wasn't classified as a transition.
5. **Analytics (optional).** If you ever want to know how many people use
   it, a privacy-respecting counter (e.g. Cloudflare Web Analytics, free)
   is a small add.
6. **Ad inventory.** The placeholder ad blocks are in place everywhere; the
   actual ad seller needs to replace the placeholder text.

## Done means verified

Nothing on this roadmap counts as done from writing it down. The
verification story for each phase is: load the live site, create a script,
type into it, reload, confirm it persists, export a .txt, read the file,
confirm every line survived, and repeat for the trash/restore flow. That
battery was run in a real browser for Phase 2 and should be re-run after any
future change.

## What is deliberately not on the roadmap

- Server-side accounts or sync (user decision — local only, $0).
- Any paid service (storage, auth, hosting). The site is free to run.
- A backend. The static architecture is the point; reintroducing a server
  would be a regression, not an improvement.
