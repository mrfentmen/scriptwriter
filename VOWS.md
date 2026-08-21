# ScriptWriter — The Vows

These are the commitments this project makes to its users and to itself. They
are not aspirational prose; they are the testable rules that every change to
this codebase must respect. When a feature, a refactor, or a "quick fix"
conflicts with a vow, the vow wins — or the vow is amended deliberately, in
writing, here, with a reason. A vow we are unwilling to write down is a
preference, not a promise.

## 1. We vow to never lose a user's words.

The user's script is the entire product. Everything else — the editor, the
formatting, the exports — exists to protect and present that text.
Concretely:

- Every keystroke is written synchronously to the browser's `localStorage`
  (the `sw:scripts` list). An edit survives a tab crash, a reload, or a
  network outage, because the data lives on the device, not on a server.
- The save is acknowledged to the user — a "Saved ✓" indicator that appears
  on every change and disappears after a moment. Never silence.
- Deletion is two-step: deleting stamps the script's `deletedAt` flag (the
  Trash page), where the user can restore it. Only an explicit "Delete
  forever" on the Trash page destroys it, and that action asks for
  confirmation.
- Export is byte-lossless. Any code path that produces a downloadable file
  must be provably unable to drop a line of input. The `.txt` formatter
  iterates every line of the raw text; nothing is filtered, truncated, or
  "cleaned up." If a line is not a recognized element, it is preserved as
  action text rather than discarded.
- The `.txt` download is the user's durable, portable copy, and the app says
  so. "Download a copy" is always available and never requires an account.

## 2. We vow to never sell or surveil our users.

There is no account system, no server, and no database. The user's script
never leaves their device unless they choose to download it. The only
monetization is a plain-text ad placeholder (`contactae2000@gmail.com — your
ad here`) rendered on each page; it is static HTML, not a tracker. We will
not add analytics, cookies, fingerprinting, or any network call that
transmits the user's content. If this ever changes, this vow must be amended
here first, in writing, with the reason.

## 3. We vow to be honest about where data lives.

localStorage is not a cloud. It is tied to one browser on one device, and it
can be cleared. The app must never pretend otherwise:

- The landing page and the editor state clearly that scripts are stored
  locally in the browser and that the .txt download is the way to keep a
  durable copy.
- If a script's localStorage entry is missing when the editor loads (data
  was cleared), the app must say so rather than silently presenting an empty
  page.

## 4. We vow to keep it free and unbreakable.

The entire point of the static architecture is that there is no backend to
pay for and no backend to go down. We vow to keep it that way:

- No paid services. Hosting is Cloudflare's free static tier. If a change
  requires a paid service, it must be justified in the roadmap before it is
  built.
- No build step at runtime. The app is plain HTML/CSS/JS; it works from any
  static file server and even from `file://` in most browsers.
- The site must keep working through any Cloudflare outage or account
  problem, because once the user has the page open, it needs nothing else.

## 5. We vow to keep the ads honest.

The ad placement is a promise to the site owner (a banner plus four corner
slots on every page) and a limit on the user. Concretely:

- Every page — list, editor, trash, privacy, terms, and error — renders the
  banner and four corners with the exact contact text.
- Ads must never obscure, intercept, or resize the writing surface, and they
  must never be inserted into the middle of the editor pane.
- If a real ad network is ever added, it must respect vow 2 (no surveillance
  of script content) and must never break vow 1 (a failed ad must not
  interfere with saving).

## 6. We vow to keep the script the source of truth.

The raw text the user types is canonical. The formatted view, the exports,
the stats, and the previews are all derived presentations of that raw text —
never independent copies that can drift. If a fix requires changing how a
line is interpreted, it must change the formatter, not the stored text. A
user who exports .txt, re-imports it, and exports again must get their
original lines back.

## 7. We vow to write the debt down.

Every shortcut, every known gap, and every "good enough for now" goes on the
roadmap in the same change that creates it. A vow we are unwilling to write
down is a preference, not a promise; a debt we are unwilling to list is a
bug we have not admitted to. The roadmap's Phase 3 exists for exactly this.
