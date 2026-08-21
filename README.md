# ScriptWriter

Write movie scripts in screenplay format, export them as **auto-formatted
plain .txt files**, and keep writing in any text editor. No account, no
server, no database — every script lives in **your browser's local storage**
and exports are generated on your device.

## What it is

- **Stack:** a fully static website (plain HTML + JS, no build step, no
  backend). Deployed on Cloudflare Workers as static assets.
- **No accounts.** Google sign-in was removed — there is nothing to sign up
  for, and nothing to store server-side.
- **Storage:** every keystroke autosaves to `localStorage` in your browser.
  Your scripts never leave your device unless you export them. (Clearing
  site data in the browser removes them, so **export regularly** — the
  .txt export is your durable, portable copy.)
- **Export:** `.txt` (auto-formatted screenplay layout, lossless — no line
  is ever dropped), raw `.fountain`, **FDX** (Final Draft XML), **HTML**
  (self-contained, print-friendly), and a per-script **JSON backup**. On the
  list page you can also **Backup all** — every script as one JSON file.
  FDX files **import** back into the editor, as do .txt and .fountain.
- **Writer tools:** a formatting toolbar (scene heading, action, character,
  dialogue, parenthetical, transition — inserted at the cursor), a live
  formatted view, a scene/character index (Stats) with a 7-day writing
  trend, word-goal progress + a daily word tracker + writing streak,
  keyboard shortcuts (Tab indent, Cmd/Ctrl+B/I bold/italic, Cmd/Ctrl+F
  find, Cmd/Ctrl+S save), find & replace, focus mode, print, trash with
  restore + bulk restore + empty, client-side list sorting + search, and a
  manual dark-mode toggle on top of `prefers-color-scheme`.
- **Beginner on-ramp:** six one-click starter **templates** (feature film,
  TV pilot, short film, stage play, YouTube, blank) in a picker when you
  create a script; a **"How to write" cheat sheet** explaining each element;
  a **beat-sheet starter** that turns six answers (hero, goal, obstacle,
  setting, stakes, ending) into a first-draft skeleton; and a **Sample**
  screenplay button.

## Pages

| Page | File | What it does |
|---|---|---|
| My Scripts | `index.html` | List, search, sort, create, duplicate, delete, download, backup all |
| Editor | `editor.html?id=…` | Write, autosave, format, export, print |
| Trash | `trash.html` | Restore or permanently delete trashed scripts |
| Privacy / Terms | `privacy.html`, `terms.html` | Legal pages (with ads) |

## Local development

```bash
python3 -m http.server 8080 --directory public
# open http://localhost:8080
```

That's it — no build step, no environment variables, no dependencies.

## Deploy

The site is pure static assets, so any static host works (Cloudflare Pages,
Workers static assets, S3, nginx…). The repo's `wrangler.toml` serves
`public/` as a Cloudflare Worker static asset:

```bash
npx wrangler deploy
```

Deployed at **https://scriptwriter.contactae2000.workers.dev**

## Data notes

- Scripts are stored per-browser under the `sw:scripts` key in
  `localStorage`.
- The `.txt` download is the canonical export: formatted screenplay layout,
  every line preserved.
- Use **Backup all (.json)** on the list page to back up everything in one
  file; per-script **Backup (.json)** covers a single script.

## License

MIT — see LICENSE.
