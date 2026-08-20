# ScriptWriter — The Vows

These are the commitments this project makes to its users and to itself. They
are not aspirational prose; they are the testable rules that every change to
this codebase must respect. When a feature, a refactor, or a "quick fix"
conflicts with a vow, the vow wins — or the vow is amended deliberately, in
writing, here, with a reason. A vow we are unwilling to write down is a
preference, not a promise.

## 1. We vow to never lose a user's words.

The user's script is the entire product. Everything else — the editor, the
formatting, the login — exists to protect and present that text. Concretely:

- Storage is hybrid and redundant: every keystroke is written synchronously
  to the browser's `localStorage` (`sw:script:{id}`), then synced to the
  free server SQLite database by a debounced save. An edit survives a tab
  crash, a lost network, or a server outage, and syncs back when
  connectivity returns. The .txt download is the user's durable, portable
  copy.
- The save is acknowledged to the user — "Saved ✓", "Saving…", "Offline —
  saved locally", or "Save failed" — never silence. The status element
  exists and is used.
- When the user leaves the page, we flush an unsaved change via `sendBeacon`
  after writing it to the local cache. We never intercept leaving the page
  to download a file, and we never open a file-picker the user did not ask
  for.
- Export is byte-lossless. Any code path that produces a downloadable file
  must be provably unable to drop a line of input. The `formatForTxt` tests
  assert this property on every non-empty input line, and they are part of
  the test suite, not a suggestion.
- Data that predates a migration is imported, not abandoned. When storage
  changed from cookie to database, the migration ran automatically and
  imported old work.

Violating this vow is a release-blocking bug. No feature ships on top of a
known data-loss path.

## 2. We vow that formatting is a view, never a transformation.

A screenplay formatter that rewrites the user's text is a trap: it "fixes"
what the user wrote and silently destroys what it does not understand. The
raw text is the source of truth; layout is a rendering of it. The .txt
export may indent, uppercase headings, and insert blank lines between
blocks, but it must never add, remove, or reword content. If a line is
ambiguous, we emit it verbatim rather than guess. The Fountain export is the
raw text, period.

## 3. We vow to keep user data out of cookies.

Cookies are for identity, not content. They are sent to the server on every
request, can be read by the browser, and silently vanish or truncate. The
session cookie carries exactly one thing: the user's row id, signed. If a
future feature is tempted to stash data in a cookie, the answer is a
database table. This vow is what makes the 4 KB cookie overflow — the
original data-loss bug — permanently impossible.

## 4. We vow to fail loudly rather than fail quietly.

A system that degrades silently is a system that betrays its users politely.
Concretely:

- The signing secret is required. If `SCRIPTWRITER_SESSION_SECRET` is
  unset, the server refuses to start. There is no default, because a default
  secret is a forgeable session for anyone who reads the source.
- Save failures surface in the UI. The status line says "Save failed", not
  nothing.
- Missing or misconfigured OAuth environment variables print a warning at
  startup rather than failing at first login with a confusing error.
- Errors are real HTTP status codes with plain messages, not silent 200s.

## 5. We vow that a user can only touch their own work.

Ownership is enforced in the data layer, not just the UI. Every script query
is scoped by `user_id`; a request for someone else's script returns 404 as
if it did not exist, and a write to someone else's script affects zero rows
and is rejected. The tests verify this with an "evil user" who must be able
to neither read, write, nor delete another user's scripts. We will never
ship a route that forgets the `WHERE user_id = ?`.

## 6. We vow to keep it simple on purpose.

The entire app is a handful of Go files, one database, no framework, no
frontend build step, no services to orchestrate. We will not add a database
we do not need, a framework that hides the request path, or a frontend
toolchain that requires a second build system. Every dependency must earn its
place: `modernc.org/sqlite` is here because it is pure Go, meaning the
binary stays one static artifact with no CGO. When a problem gets complex,
we prefer to make the code simpler rather than add machinery.

## 7. We vow to test what we promise.

Claims in these vows and in the roadmap are backed by tests in
`e2e_test.go`: losslessness, ownership, lifecycle, OAuth state, auth guards,
slugging. A vow without a test is a wish. When a bug is fixed, the fix ships
with a test that would have caught it; when a feature lands, the acceptance
criteria from the roadmap land with it.

## 8. We vow to be honest about what is done.

This repository carries `ROADMAP.md`, `SOURCE-OF-TRUTH.md`, and this file,
and they describe reality, not ambition. We do not mark an item done because
it is close; we mark it done when its acceptance criteria pass. We do not
describe the site as production ready while a known data-loss path or a
known crash exists. Honesty in the docs is a feature, because the next
person to open this repo — possibly ourselves, six months from now — will
trust the words.

## 9. We vow that the user's work survives the product.

The entire point of the .txt export is that a script written here is never
trapped here. Export is one click, produces a standard plain-text file that
any editor can open, and preserves the screenplay structure. If ScriptWriter
disappears tomorrow, every script it ever stored must be recoverable as a
plain .txt file. Nothing about the format may ever depend on proprietary
tooling.

## 10. We vow to treat the writer as the expert.

The tool formats and stores; it does not lecture. We never auto-capitalize
something the writer deliberately lowercased, never auto-correct their
spelling, never reformat on save, and never overwrite a line they typed. The
writer is the author; the tool is the clerk. Clerks do not edit manuscripts,
they file them.
