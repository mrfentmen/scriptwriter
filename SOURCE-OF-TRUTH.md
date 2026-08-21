# ScriptWriter — Source of Truth

This file is the canonical reference for the project. If a document disagrees
with this one, this one wins until it is corrected in the same commit as the
code change that made it wrong. Read this before reading the code, and read
the code before trusting a memory of the code. Last verified against the
codebase on **2026-08-20** (v2.0).

## What this is

ScriptWriter is a free web app where a writer types a screenplay in a
plain-text editor and exports it as a **plain .txt file, auto-formatted as a
readable screenplay** (scene headings, indented character cues and dialogue)
so they can keep working in any text editor. It also exports Fountain, FDX,
HTML, and JSON.

The entire app is **static HTML/CSS/JS served by Cloudflare Workers' free
static-assets tier**. There is no server, no database, no login, and no
network dependency for writing: scripts live in the browser's `localStorage`
and never leave the device unless the user downloads them. The original Go +
SQLite + Google OAuth backend was removed deliberately; see ROADMAP.md Phase
1 for why.

## Architecture

```
public/
  app.js        Shared client logic: localStorage CRUD, screenplay formatter,
                starter templates, stats, find/replace, dark mode, exports.
  index.html    List page — create (blank or 12 templates), search, open,
                duplicate, trash. No login.
  editor.html   Writing surface — autosave on every keystroke, live
                formatted view, export buttons, find/replace, stats.
  trash.html    Deleted scripts — restore or permanent delete.
  privacy.html  Privacy policy (static).
  terms.html    Terms of service (static).
  404.html      Error page.
  robots.txt, sitemap.xml, favicon.svg
wrangler.toml   Cloudflare Workers config — serves public/ statically.
README.md, ROADMAP.md, VOWS.md, TASKS-SPEC.md, SOURCE-OF-TRUTH.md
```

## Storage model (the part that matters)

- A script is a JSON object `{ id, title, byline, logline, contact, content,
  wordGoal, createdAt, updatedAt, deletedAt }`.
- The canonical text is `content` — the raw plain-text screenplay. The
  formatted view and every export are derived from it; nothing is stored
  twice.
- All scripts live in one list at `localStorage["sw:scripts"]` (an array
  of script objects). Each object carries a `deletedAt` timestamp; a
  non-null `deletedAt` means the script is in the trash. The list page
  shows `!deletedAt`, the trash page shows `deletedAt`, and restore simply
  clears the flag — so deletion and restore are byte-lossless.
- Saving is synchronous on every keystroke. The "Saved ✓" indicator is
  driven by the same write.
- **This is the one true copy.** If browser data is cleared, the scripts are
  gone — that is why the .txt download is pushed as the durable copy and why
  "Download all" is a roadmap item (TASKS-SPEC 4b).

## Formatting rules (the formatter in app.js)

The formatter classifies each raw line into a screenplay element:

- **Scene headings** — lines starting with `INT.`, `EXT.`, `INT./EXT.`,
  `I/E`, or `EST.` (case-insensitive).
- **Character cues** — all-caps lines followed by dialogue (with optional
  `(CONT'D)` and similar).
- **Parentheticals** — lines in parentheses.
- **Transitions** — all-caps lines ending in `:` or matching `FADE IN:`,
  `FADE OUT.`, `CUT TO:`, `DISSOLVE TO:`.
- **Dialogue** — indented under a character cue.
- **Action** — everything else (including unknown lines; never dropped).

Every input line maps to exactly one output line. The .txt exporter is a
pure transform of `content` and cannot discard a line. This property is a
vow (VOWS.md §1 and §6) and a future test target (TASKS-SPEC 4d).

## Templates

Twelve starter templates ship in `app.js`: Untitled Script (blank),
Feature Film, TV Pilot, Short Film, Stage Play, YouTube Script, Horror,
Comedy, Documentary, Music Video, Thriller, and Rom-Com. Each is a
structural skeleton — scene headings, character cues, dialogue
placeholders, and act-level beats with bracketed instructions — not a
finished story.
Selecting one (via the "+ New Script" dropdown, which shows a description
of each template) creates a script whose `content` is the template text;
the user's own words replace it from that point on.

## Click-to-explain

Every screenplay element can explain itself. In the formatted view, each
classified element (scene heading, character, dialogue, parenthetical,
transition, action) is clickable; in the raw textarea, clicking any line
classifies it the same way. Either way a popup explains what the element
is, how to write it, and shows an example. The dictionary lives in
`elementExplain` in `editor.html`.

## Quick insert (for writers who know the format)

The editor's "Insert:" bar (sticky at the top of the writing area) drops a
screenplay element at the cursor with the placeholder pre-selected so the
writer just types over it: Scene heading → `INT. LOCATION - DAY` (LOCATION
selected), Character → `CHARACTER NAME`, Dialogue → `Dialogue line here.`,
Action, ( ), Transition. Keyboard shortcuts: Ctrl/Cmd+1..6 insert each
element, and Ctrl/Cmd+Space opens a floating + menu (bottom-right button)
with the same options. Selecting text first makes the insert reuse it (e.g.
a highlighted name becomes an all-caps character cue). On screens under
500px wide the toolbar wraps into compact rows (title/logline stay
full-width), the Ctrl hints hide, the format bar stays sticky at the top,
and the floating button and menu items are sized for touch targets —
verified at 393×852 (iPhone-size viewport).

## Undo/redo

Each script keeps a bounded undo stack at `sw:undo:{id}` (40 snapshots max,
typing bursts coalesced into one step). Ctrl/Cmd+Z undoes, Ctrl/Cmd+Shift+Z
or Ctrl+Y redoes, and both survive reloads because the stack is stored in
localStorage. The stack is deleted when the script is purged from the trash.

## Backup

The list page shows a one-time dismissible notice that scripts live only in
this browser, plus two whole-library backups: "Backup all (.zip)" (every
script as a formatted .txt inside a valid zip, built by the dependency-free
`buildZip` writer in `app.js`) and "Backup (.json)" (full fidelity,
importable).

## Ads

Every page renders one banner and four corner slots with the text
`contactae2000@gmail.com your ad here`. These are static HTML in each page —
there is no ad network, no tracking, and no network call. The promise about
them is VOWS.md §5.

## Live deployment

- URL: `https://scriptwriter.contactae2000.workers.dev`
- Hosting: Cloudflare Workers (free), static assets from `public/`.
- Deploy: `npx wrangler deploy` from the repo root (needs Cloudflare
  credentials).
- No secrets, no env vars, no bindings, no D1 — the deploy is a static
  file upload and cannot fail on configuration that does not exist.

## Automated tests

The project has two test suites, both run by `npm test`:

- **Unit tests** — the pure logic (formatter, storage, zip writer, insert
  logic) run with Node's built-in test runner (`test/*.test.js`, 40 tests,
  no dependencies).
- **Browser tests** — Playwright drives a real Chromium against a local
  static server (`test/server.js` mirrors Cloudflare's extensionless
  `.html` routing) and exercises the full user flow in both a desktop and
  a 393×852 mobile viewport (`test/browser/flow.test.js`, 15 scenarios ×
  2 viewports). These caught two real bugs: list-page action buttons were
  hidden on phones, and the delete flow needed the confirm dialog handled.

CI (`.github/workflows/ci.yml`) installs Playwright's Chromium and runs
`npm test` on every push and PR to `main`. The editor's `insertElement`
and the unit tests share one source of truth — `computeInsert` in `app.js`.

Unit-test layout: `test/helpers.js` loads `public/app.js` into a Node VM
with a localStorage shim; `test/formatter.test.js` asserts txt
byte-losslessness, classification, and FDX/HTML escaping;
`test/storage.test.js` covers create/upsert/delete/restore/purge/duplicate
plus undo cleanup; `test/zip.test.js` parses the produced archive with a
minimal reader and verifies byte-exact content and CRC32;
`test/insert.test.js` covers all six insert elements, spacing, and
selection reuse.

## How to verify the app is working

The acceptance battery (used for TASKS-SPEC 2 and 3):

1. Open the site — the list page loads with ad banner + four corners, no
   login prompt.
2. Create a script from a template — the editor opens with the template
   text and a title.
3. Type a scene heading, a character cue, and dialogue — the formatted view
   re-renders and "Saved ✓" appears.
4. Reload — the text and title are restored from localStorage.
5. Export .txt — every typed line is in the file, formatted.
6. Delete the script — it appears in Trash. Restore it, then delete it
   forever with confirmation.

## Deleted history

The following lived in earlier versions and are gone on purpose (see
ROADMAP.md and VOWS.md): Google OAuth and accounts, SQLite/D1 storage,
server-side share pages, script version history, the Go backend, TinyGo
wasm, and the Cloudflare Durable Object. Nothing in this file or in the app
should reintroduce them without amending VOWS.md first.
