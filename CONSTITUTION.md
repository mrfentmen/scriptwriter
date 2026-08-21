# ScriptWriter — The Constitution

The Vows are the *what* — the promises to users. The Constitution is the
*how* — the architecture, data model, and rules that make those promises
structurally unavoidable. Where the Vows say "we will never lose a word," the
Constitution says "here is the shape of the system that makes that true even
when a future developer is careless." Amending the Constitution requires
amending this document in the same commit as the code, with a reason.
Everything here is a rule; things that are merely nice-to-have live in
`ROADMAP.md`.

## Article I — The stack, and why

The application is **static HTML, CSS, and JavaScript** with zero build step
and zero runtime dependencies. It is served by Cloudflare Workers' free
static-assets tier. There is no server code, no database, no framework, no
package manager, and no accounts. Rationale, which must be restated before it
can be overturned:

1. The user's script never leaves the device. With no backend, there is no
   backend that can lose data, be hacked, go down, or cost money.
2. Static assets cannot fail at runtime the way a compiled Worker can: no
   wasm boot, no CPU limits, no Durable Object lifecycle, no bindings to
   misconfigure. The previous Go-in-wasm-on-Workers stack died from exactly
   those classes of failure and was removed.
3. The whole app is readable by opening `public/`. A URL maps directly to a
   file; there is no indirection between a route and the code that serves
   it.

Adding a backend, a framework, a build step, a database, or any runtime
service is a **constitutional amendment**, not a routine change — and it
conflicts with VOWS.md §2 and §4 until this article is amended in the same
commit.

## Article II — The data model

There is exactly one persistent structure: **the script object**, stored in
the browser's `localStorage`.

- A script is `{ id, title, byline, logline, contact, content, createdAt,
  updatedAt }`. `content` is the raw plain-text screenplay — the canonical
  truth. The formatted view and every export are derived from it and never
  stored separately.
- All scripts live in the single `sw:scripts` list, each carrying a
  `deletedAt` field. A non-null `deletedAt` marks the trash. The Trash
  page is a filter over the same list, **with full content intact**, so
  restore (clearing the flag) is byte-lossless. Only an explicit
  "Delete forever" removes the text, and it must ask for confirmation.

Rules:

- **All** script access goes through the CRUD helpers in `app.js`. No page
  reaches into `localStorage` with ad-hoc code. There is one place that
  knows the shape of a script.
- The editor writes synchronously on every keystroke. A write is the save;
  there is no separate "save" step that can be forgotten.
- `localStorage` is the only copy. If browser data is cleared, the scripts
  are gone — which is why the .txt download is the promoted durable copy
  (VOWS.md §3, TASKS-SPEC 4b). The app must never pretend otherwise.

## Article III — The formatter

The screenplay formatter in `app.js` is a pure function: raw text in,
formatted elements out. Rules:

- Line classification is deterministic: scene headings (`INT.`, `EXT.`,
  `INT./EXT.`, `I/E`, `EST.`), character cues (all-caps before dialogue),
  parentheticals, transitions, dialogue, and action.
- **Every input line produces exactly one output line.** No line is ever
  dropped, merged, or rewritten. Unrecognized lines become action text.
- The .txt exporter is the same pure transform, so export can never
  diverge from the formatted view. This is VOWS.md §6 made structural.
- Any change to classification is a change to one function, and it must not
  break the one-line-in/one-line-out property.

## Article IV — Routing and pages

The site is a small set of static files:

- `/` → `index.html` — list of local scripts, create (blank or template),
  search, open, duplicate, trash.
- `/editor.html` — the writing surface (autosave, formatted view, exports).
- `/trash.html` — deleted scripts (restore, permanent delete).
- `/privacy.html`, `/terms.html`, `/404.html` — static legal/error pages.
- `/robots.txt`, `/sitemap.xml`, `/favicon.svg`.

Rules:

- The editor is reachable only from the list (or directly by URL with a
  `?id=`), and it must handle a missing/unknown id gracefully — a clear
  message, never a blank page or a crash (VOWS.md §3).
- Every page — including legal and error pages — renders the ad banner and
  the four corner slots (VOWS.md §5). Ads are static HTML; they are never
  injected into the editor pane and never intercept the writing surface.

## Article V — Deployment

- `wrangler.toml` serves `public/` as static assets with a 404-page
  handler. There are no secrets, env vars, or bindings. Deploying cannot
  fail on configuration that does not exist.
- The app must also work from any static file server and from `file://` in
  browsers that allow it — a consequence of having no server dependency.
- If a deploy requires anything beyond uploading files, the deploy story
  has regressed and this article must be amended with the reason.

## Article VI — What is deliberately absent

The following existed in earlier versions and are constitutionally absent
now: Google OAuth and accounts, server-side storage (SQLite, D1), share
pages, script version history, the Go backend, TinyGo wasm, and the Durable
Object. Reintroducing any of them requires amending Articles I and II — and
therefore amending VOWS.md §2, §3, and §4 in the same commit, with a reason
on the record.
