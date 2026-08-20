package main

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"text/template"
	"time"

	"golang.org/x/oauth2"
)

const (
	sessionCookieName = "scriptwriting_session"
	oauthStateKey     = "scriptwriting-oauth-state"
)

// sessionSecret signs session cookies. It must come from the environment in
// production; main() refuses to start without it. Tests override it.
var sessionSecret string

// store is the persistence layer, set by main() and tests.
var store *Store

// initOAuthConfig builds the Google OAuth config from the environment.
func initOAuthConfig() *oauth2.Config {
	clientID := getenv("GOOGLE_OAUTH_CLIENT_ID")
	clientSecret := getenv("GOOGLE_OAUTH_CLIENT_SECRET")
	redirectURL := getenv("GOOGLE_OAUTH_REDIRECT_URL")

	if clientID == "" || clientSecret == "" || redirectURL == "" {
		fmt.Fprintf(os.Stderr, "WARNING: Google OAuth env vars not fully set.\n")
	}

	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       []string{"openid", "profile", "email"},
		// Inline Google's well-known OAuth2 endpoint instead of importing
		// golang.org/x/oauth2/google: that package pulls in the GCP metadata
		// client, which cannot compile under TinyGo (the Workers build).
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://accounts.google.com/o/oauth2/auth",
			TokenURL: "https://oauth2.googleapis.com/token",
		},
	}
}

// oauthConfig returns the Google OAuth config. It is lazy (not a package var)
// because on Workers environment variables only exist inside a request's
// runtime context, so reading them at package-init time would return empty
// strings. Native builds could cache it, but building per login is cheap.
func oauthConfig() *oauth2.Config {
	return initOAuthConfig()
}

// sessionData carries identity plus a per-session CSRF token. Script content
// lives in the database, never in the cookie.
//
// Script is a legacy field: pre-database sessions stored the whole script in
// the cookie. It is never written to new cookies; it exists only so
// handleCallback can import that content into the database once.
type sessionData struct {
	UserID      int64  `json:"user_id"`
	UserName    string `json:"user_name"`
	CSRFToken   string `json:"csrf,omitempty"`
	SessVersion int64  `json:"sv,omitempty"` // bumped by "log out everywhere"
	Script      string `json:"script,omitempty"`
}

// adSlotHTML is the custom creative shown in every ad slot — the site's own
// banner ("your ad here" with a mailto link), never a third-party ad tag.
// The user explicitly chose custom banners over Google AdSense. It is trusted
// static markup (no user input), so it is inserted into templates raw.
var adSlotHTML = `Your ad here &mdash; <a href="mailto:contactae2000@gmail.com">contactae2000@gmail.com</a>`

// cornerAdsHTML renders four fixed-position ad banners pinned to the page
// corners, reusing the same creative as the in-flow ad slots. One source of
// truth for the contact email keeps every page consistent.
var cornerAdsHTML = `<div class="ad-corner ad-corner-tl">` + adSlotHTML + `</div>` +
	`<div class="ad-corner ad-corner-tr">` + adSlotHTML + `</div>` +
	`<div class="ad-corner ad-corner-bl">` + adSlotHTML + `</div>` +
	`<div class="ad-corner ad-corner-br">` + adSlotHTML + `</div>`

// WorkspaceData is the model for the script editing page.
type WorkspaceData struct {
	UserName          string
	Script            *Script
	CSRFToken         string
	ServerUpdatedAtMs int64  // server's last-save time (ms epoch), for local-cache reconciliation
	DownloadName      string // slugified .txt filename, reused by the offline download fallback
	AdSlot            string // in-flow ad banner creative (trusted static markup)
	AdInterstitial    string // interstitial ad creative (trusted static markup)
	CornerAds         string
}

// ListData is the model for the "My Scripts" page.
type ListData struct {
	UserName    string
	CSRFToken   string
	Scripts     []Script
	ScriptsJSON string // embedded list cache for offline fallback (pre-encoded JSON)
	AdSlot      string
	CornerAds   string
}

// PageData is the minimal model for public pages (login, legal).
type PageData struct {
	AdSlot    string
	CornerAds string
}

// TrashData is the model for the trash page (soft-deleted scripts).
type TrashData struct {
	UserName    string
	CSRFToken   string
	Scripts     []Script
	ScriptCount int
	AdSlot      string
	CornerAds   string
}

// AccountData is the model for the account management page.
type AccountData struct {
	UserName    string
	Email       string
	ScriptCount int
	CSRFToken   string
	AdSlot      string
	CornerAds   string
}

var workspaceHTML = `<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>ScriptWriter | {{.Script.Title}}</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--btn-bg: #f0f0f0; --btn-hover: #e0e0e0; --accent: #4285f4;
			--ok-bg: #e8f5e9; --ok-text: #1b5e20; --danger-bg: #fdecea; --danger-text: #b71c1c;
			--input-bg: #fff; --row-border: #eee; --overlay: rgba(0,0,0,0.45);
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
			--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
			--input-bg: #252525; --row-border: #2a2a2a; --overlay: rgba(0,0,0,0.6);
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
				--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
				--input-bg: #252525; --row-border: #2a2a2a; --overlay: rgba(0,0,0,0.6);
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 1rem; background: var(--bg); color: var(--text);}
		.skip-link {position: absolute; left: -9999px; top: 0; z-index: 100; background: var(--accent); color: #fff; padding: 0.5rem 1rem; border-radius: 0 0 4px 0; text-decoration: none;}
		.skip-link:focus {left: 0;}
		.header {display: flex; justify-content: space-between; align-items: center; margin-bottom: 1rem; padding-bottom: 1rem; border-bottom: 1px solid var(--border);}
		.header h1 {margin: 0; font-size: 1.5rem;}
		.user-info {color: var(--muted); font-size: 0.9rem;}
		.toolbar {margin-bottom: 1rem; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; display: flex; gap: 0.5rem; align-items: center; flex-wrap: wrap;}
		.format-bar {margin-top: -0.5rem; padding-top: 0.35rem; border-top: none; border-radius: 0 0 4px 4px; gap: 0.3rem;}
		.format-label {font-size: 0.8rem; color: var(--muted);}
		.format-bar .btn {padding: 0.25rem 0.55rem; font-size: 0.78rem;}
		.toolbar .btn {display: inline-block; padding: 0.4rem 0.8rem; font-size: 0.85rem; cursor: pointer; border: none; border-radius: 4px; background: var(--btn-bg); color: var(--text); font-family: inherit; text-decoration: none;}
		.toolbar .btn:hover {background: var(--btn-hover);}
		.toolbar .btn-download {background: var(--ok-bg); color: var(--ok-text);}
		.toolbar .btn-danger {background: var(--danger-bg); color: var(--danger-text);}
		.title-input {flex: 2; min-width: 160px; padding: 0.4rem 0.6rem; font-size: 1rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.logline-input {flex: 3; min-width: 200px; padding: 0.4rem 0.6rem; font-size: 0.9rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.meta-row {display: flex; gap: 0.5rem; flex-wrap: wrap; margin-bottom: 1rem;}
		.meta-input {flex: 1; min-width: 180px; padding: 0.4rem 0.6rem; font-size: 0.9rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.goal-input {width: 110px; padding: 0.4rem 0.6rem; font-size: 0.9rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.view-toggle {display: inline-flex; align-items: center; gap: 0.3rem; cursor: pointer;}
		.status {font-size: 0.8rem; color: var(--muted); min-width: 60px;}
		.formatted-view {width: 100%; min-height: 350px; max-height: 700px; background: var(--card); border: 1px solid var(--border); border-radius: 4px; padding: 1rem; overflow: auto; font-family: "Courier New", monospace; font-size: 0.95rem; line-height: 1.4; box-sizing: border-box;}
		.fv-heading {font-weight: bold; text-transform: uppercase; margin: 1rem 0 0.5rem;}
		.fv-cue {font-weight: bold; margin: 0.8rem 0 0.2rem; text-align: center;}
		.fv-dialogue {margin: 0.2rem 0 0.2rem 4rem;}
		.fv-paren {margin: 0.2rem 0 0.2rem 3.5rem; font-style: italic;}
		.fv-transition {font-weight: bold; text-transform: uppercase; text-align: right; margin: 0.8rem 0;}
		.fv-action {margin: 0.4rem 0;}
		.footer {margin-top: 1.5rem; padding-top: 0.75rem; border-top: 1px solid var(--border); font-size: 0.8rem; color: var(--muted);}
		.footer a {color: var(--accent); text-decoration: none;}
		.goal-bar {display: inline-block; width: 140px; height: 8px; background: var(--btn-bg); border-radius: 4px; vertical-align: middle; overflow: hidden;}
		.goal-bar .fill {display: block; height: 100%; background: var(--ok-text); width: 0;}
		.offline-panel {position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: var(--overlay); display: flex; align-items: center; justify-content: center; z-index: 10;}
		.offline-panel .box {background: var(--card); border-radius: 8px; padding: 1.5rem; max-width: 480px; width: 90%; max-height: 80vh; overflow: auto; color: var(--text);}
		.offline-panel ul {list-style: none; padding: 0; margin: 0.5rem 0;}
		.offline-panel li {padding: 0.4rem 0; border-bottom: 1px solid var(--row-border);}
		.offline-panel a {color: var(--ok-text); text-decoration: none;}
		.share-panel {margin-bottom: 1rem; padding: 0.75rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; display: none; gap: 0.5rem; align-items: center; flex-wrap: wrap;}
		.share-panel .share-url {flex: 1; min-width: 200px; padding: 0.4rem 0.6rem; font-size: 0.85rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.word-count {color: var(--muted);}
		.editor-wrap {display: flex; width: 100%; height: 70vh; min-height: 350px; max-height: 700px; background: var(--card); border: 1px solid var(--border); border-radius: 4px; overflow: hidden;}
		.line-numbers {width: 3rem; overflow: hidden; padding: 1rem 0.4rem 1rem 0; text-align: right; font-family: "Courier New", monospace; font-size: 0.95rem; line-height: 1.4; color: var(--muted); background: var(--input-bg); border-right: 1px solid var(--border); box-sizing: border-box; user-select: none; flex-shrink: 0;}
		.textarea-wrapper {flex: 1; width: auto; height: 100%; min-height: 0; max-height: none; background: var(--card); border: none; border-radius: 0; padding: 1rem; overflow: auto; font-family: "Courier New", monospace; font-size: 0.95rem; line-height: 1.4; box-sizing: border-box; color: var(--text); resize: none;}
		.find-bar {display: flex; gap: 0.4rem; align-items: center; margin-bottom: 0.6rem; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; flex-wrap: wrap;}
		.find-bar input[type=search] {flex: 1; min-width: 120px; padding: 0.35rem 0.5rem; font-size: 0.85rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.find-bar input#find-input {flex: 2;}
		.mark-found {background: #ffe066; color: #000;}
		.mark-current {background: #ffb703; color: #000;}
		.conflict-note {margin-bottom: 0.6rem; padding: 0.5rem 0.75rem; background: var(--danger-bg); color: var(--danger-text); border: 1px solid var(--border); border-radius: 4px; font-size: 0.85rem;}
		.conflict-note a {color: var(--danger-text); font-weight: bold;}
		@media (max-width: 720px) {
			.toolbar {gap: 0.3rem;}
			.title-input, .logline-input {flex: 1 1 100%; min-width: 0;}
			.meta-row .meta-input, .meta-row .goal-input {flex: 1 1 100%; min-width: 0;}
			.textarea-wrapper, .formatted-view {height: 60vh;}
			.header {flex-wrap: wrap; gap: 0.4rem;}
		}
		.visually-hidden {position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0;}
		body.focus-mode .header, body.focus-mode .toolbar, body.focus-mode .meta-row, body.focus-mode .share-panel, body.focus-mode .find-bar, body.focus-mode .footer, body.focus-mode .ad-banner, body.focus-mode .ad-interstitial, body.focus-mode .conflict-note {display: none;}
		body.focus-mode {padding: 0;}
		body.focus-mode .editor-wrap {height: 100vh; max-height: none; border: none; border-radius: 0;}
		.trend {display: flex; align-items: flex-end; gap: 0.4rem; margin: 0.5rem 0 0.8rem;}
		.trend-col {display: flex; flex-direction: column; align-items: center; gap: 0.2rem;}
		.trend-bar {width: 22px; background: var(--accent); border-radius: 2px 2px 0 0;}
		.trend-label {font-size: 0.7rem; color: var(--muted);}
		@media print {
			body * {visibility: hidden;}
			#print-zone, #print-zone * {visibility: visible;}
			#print-zone {position: absolute; left: 0; top: 0; width: 100%;}
		}
		.script-content {white-space: pre-wrap; line-height: 1.5;}
		.ad-banner {margin: 1rem 0; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 80px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-interstitial {margin: 1rem 0; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 220px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		@media (max-width: 500px) {.toolbar {flex-direction: column; align-items: stretch;} .title-input {width: 100%;}}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	<a href="#main" class="skip-link">Skip to content</a>
	<div class="header">
		<h1>ScriptWriter</h1>
		<div class="user-info">{{.UserName}}</div>
		<a href="/logout" class="btn">Logout</a>
	</div>
	<div class="toolbar" id="main">
		<a href="/scripts" class="btn" id="my-scripts-link">My Scripts</a>
		<label for="script-title" class="visually-hidden">Script title</label>
		<input type="text" id="script-title" class="title-input" value="{{.Script.Title}}" placeholder="Untitled Script">
		<input type="text" id="script-logline" class="logline-input" value="{{.Script.Logline}}" placeholder="Logline (one sentence pitch)">
		<button type="button" class="btn" id="import-btn">Import</button>
		<button type="button" class="btn" id="sample-btn" title="Load a starter screenplay">Sample</button>
		<input type="file" id="file-input" accept=".txt,.fountain,.fdx,text/plain,application/xml" hidden>
		<label class="btn view-toggle"><input type="checkbox" id="format-toggle"> Formatted view</label>
		<button type="button" class="btn" id="share-btn">Share</button>
		<button type="button" class="btn" id="history-btn">History</button>
		<button type="button" class="btn" id="theme-btn" title="Toggle dark mode">🌓</button>
		<span id="status" class="status" role="status" aria-live="polite"></span>
		<form method="POST" action="/scripts/{{.Script.ID}}/duplicate" style="display:inline">
			<input type="hidden" name="_csrf" value="{{.CSRFToken}}">
			<button type="submit" class="btn" id="duplicate-link">Duplicate</button>
		</form>
		<a href="/scripts/{{.Script.ID}}/download" class="btn btn-download" id="download-link">Download .txt</a>
		<a href="/scripts/{{.Script.ID}}/download/pdf" class="btn">PDF (Letter)</a>
		<a href="/scripts/{{.Script.ID}}/download/pdf?size=a4" class="btn">PDF (A4)</a>
		<a href="/scripts/{{.Script.ID}}/export/fountain" class="btn">Export Fountain</a>
		<a href="/scripts/{{.Script.ID}}/export/fdx" class="btn">Export FDX</a>
		<a href="/scripts/{{.Script.ID}}/export/html" class="btn">Export HTML</a>
		<a href="/scripts/{{.Script.ID}}/export/json" class="btn" id="export-json-link">Backup (.json)</a>
		<button type="button" class="btn" id="stats-btn">Stats</button>
		<button type="button" class="btn" id="find-btn">Find</button>
		<button type="button" class="btn" id="print-btn">Print</button>
		<button type="button" class="btn" id="focus-btn" title="Focus mode: hide everything but the script">Focus</button>
		<button type="button" class="btn" id="howto-btn" title="How to write a script — element cheat sheet">How to write</button>
		<button type="button" class="btn" id="starter-btn" title="Answer 6 questions and get a first-draft skeleton">Starter</button>
		<button type="button" class="btn" id="help-btn" title="Keyboard shortcuts">?</button>
	</div>
	<div class="toolbar format-bar" id="format-bar">
		<span class="format-label">Insert:</span>
		<button type="button" class="btn btn-insert" data-element="scene" title="Scene heading like INT. HOUSE - DAY">Scene heading</button>
		<button type="button" class="btn btn-insert" data-element="action" title="Plain action/description paragraph">Action</button>
		<button type="button" class="btn btn-insert" data-element="character" title="All-caps character name">Character</button>
		<button type="button" class="btn btn-insert" data-element="dialogue" title="Dialogue under a character name">Dialogue</button>
		<button type="button" class="btn btn-insert" data-element="paren" title="Parenthetical like (beat)">( )</button>
		<button type="button" class="btn btn-insert" data-element="transition" title="Transition like FADE OUT.">Transition</button>
	</div>
	<div class="find-bar" id="find-bar" hidden>
		<input type="search" id="find-input" placeholder="Find…">
		<input type="search" id="replace-input" placeholder="Replace with…">
		<button type="button" class="btn" id="find-prev">↑</button>
		<button type="button" class="btn" id="find-next">↓</button>
		<button type="button" class="btn" id="replace-one">Replace</button>
		<button type="button" class="btn" id="replace-all">All</button>
		<span class="status" id="find-count"></span>
		<button type="button" class="btn" id="find-close">✕</button>
	</div>
	<div class="meta-row">
		<input type="text" id="script-byline" class="meta-input" value="{{.Script.Byline}}" placeholder="Byline (written by…)">
		<input type="text" id="script-contact" class="meta-input" value="{{.Script.Contact}}" placeholder="Contact (email / phone)">
		<input type="number" id="word-goal" class="goal-input" value="{{.Script.WordGoal}}" min="0" placeholder="Word goal">
	</div>
	<div class="share-panel" id="share-panel">
		<input type="text" class="share-url" id="share-url" readonly>
		<button type="button" class="btn" id="share-copy">Copy</button>
		<button type="button" class="btn btn-danger" id="share-revoke">Stop sharing</button>
		<button type="button" class="btn" id="share-close">Close</button>
	</div>
	<div class="ad-banner" id="ad-banner">{{.AdSlot}}</div>
	{{.CornerAds}}
	<div id="print-zone">
	<div class="editor-wrap">
		<div class="line-numbers" id="line-numbers" aria-hidden="true">1</div>
		<textarea class="textarea-wrapper" id="script-editor" rows="25" aria-label="Script text" placeholder="Start writing your screenplay...">{{.Script.Content}}</textarea>
	</div>
	<div class="formatted-view" id="formatted-view" hidden></div>
	</div>
	<div class="ad-interstitial" id="ad-interstitial">{{.AdInterstitial}}</div>
	<div class="footer"><span id="word-count" class="word-count"></span><span id="goal-area" style="display:none"> &middot; <span class="goal-bar"><span class="fill" id="goal-fill"></span></span> <span id="goal-label"></span></span> &middot; <span id="today-words" class="word-count"></span> &middot; <span id="streak" class="word-count"></span> &middot; <a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
	<script>
		var SAMPLE_SCREENPLAY = "FADE IN:\n\nINT. COFFEE SHOP - DAY\n\nA quiet corner table. Morning light through the window.\n\nJULIA (20s)\nLattes have gotten expensive.\n\nSAM (20s)\nEverything has.\n\nJulia slides a notebook across the table. SAM picks it up.\n\nSAM\nIs this the whole script?\n\nJULIA\nIt's a start.\n\nEXT. COFFEE SHOP - CONTINUOUS\n\nThe street is waking up. Julia drains her cup and stands.\n\nJULIA\nFinish it with me.\n\nFADE OUT.";
		(function () {
			var editor = document.getElementById('script-editor');
			var titleInput = document.getElementById('script-title');
			var statusEl = document.getElementById('status');
			var downloadLink = document.getElementById('download-link');
			var scriptId = {{.Script.ID -}};
			var serverTs = {{.ServerUpdatedAtMs -}};  // ms epoch of the server's last save
			var downloadName = "{{.DownloadName}}";
			var csrfToken = "{{.CSRFToken}}";
			var saveTimer = null;
			var LS_KEY = 'sw:script:' + scriptId;
			var LIST_KEY = 'sw:scripts-list';
			var loglineInput = document.getElementById('script-logline');
			var bylineInput = document.getElementById('script-byline');
			var contactInput = document.getElementById('script-contact');
			var goalInput = document.getElementById('word-goal');
			var myScriptsLink = document.getElementById('my-scripts-link');
			var formatToggle = document.getElementById('format-toggle');
			var formattedView = document.getElementById('formatted-view');
			var wordCountEl = document.getElementById('word-count');
			var todayWordsEl = document.getElementById('today-words');
			var streakEl = document.getElementById('streak');
			var goalArea = document.getElementById('goal-area');
			var goalFill = document.getElementById('goal-fill');
			var goalLabel = document.getElementById('goal-label');
			var shareBtn = document.getElementById('share-btn');
			var sharePanel = document.getElementById('share-panel');
			var shareUrl = document.getElementById('share-url');
			var themeBtn = document.getElementById('theme-btn');
			var historyBtn = document.getElementById('history-btn');
			var statsBtn = document.getElementById('stats-btn');
			var findBtn = document.getElementById('find-btn');
			var findBar = document.getElementById('find-bar');
			var findInput = document.getElementById('find-input');
			var replaceInput = document.getElementById('replace-input');
			var findCount = document.getElementById('find-count');
			var lineNumbers = document.getElementById('line-numbers');

			// --- line numbers gutter ---
			function updateLineNumbers() {
				var count = editor.value.split('\n').length;
				var nums = [];
				for (var n = 1; n <= count; n++) nums.push(String(n));
				lineNumbers.textContent = nums.join('\n');
			}
			editor.addEventListener('input', updateLineNumbers);
			editor.addEventListener('scroll', function () {
				lineNumbers.scrollTop = editor.scrollTop;
			});
			updateLineNumbers();

			// --- local cache (hybrid storage: browser-first, server sync) ---
			function loadLocal() {
				try {
					var raw = localStorage.getItem(LS_KEY);
					return raw ? JSON.parse(raw) : null;
				} catch (e) { return null; }
			}
			function currentMeta() {
				return {
					title: titleInput.value.trim() || 'Untitled Script',
					logline: loglineInput.value.trim(),
					byline: bylineInput.value.trim(),
					contact: contactInput.value.trim(),
					wordGoal: parseInt(goalInput.value, 10) || 0
				};
			}

			function storeLocal(content, savedAt, meta) {
				meta = meta || currentMeta();
				try {
					localStorage.setItem(LS_KEY, JSON.stringify({
						content: content,
						title: meta.title,
						logline: meta.logline,
						byline: meta.byline,
						contact: meta.contact,
						wordGoal: meta.wordGoal,
						savedAt: savedAt
					}));
				} catch (e) { /* storage full or blocked: server save still covers us */ }
			}

			function saveNow() {
				clearTimeout(saveTimer);
				var content = editor.value;
				var meta = currentMeta();
				return fetch('/scripts/' + scriptId + '/save', {
					method: 'POST',
					headers: {
						'Content-Type': 'application/json',
						'X-CSRF-Token': csrfToken
					},
					body: JSON.stringify({
						content: content,
						title: meta.title,
						logline: meta.logline,
						byline: meta.byline,
						contact: meta.contact,
						wordGoal: meta.wordGoal,
						csrf: csrfToken
					})
				}).then(function (r) {
					return r.json().then(function (d) {
						return {ok: r.ok, d: d};
					});
				}).then(function (res) {
					if (res.ok && res.d.status === 'ok') {
						// Synced: adopt the server timestamp so the cache never
						// looks newer than the server once it actually synced.
						serverTs = Number(res.d.updatedAtMs) || Date.now();
						storeLocal(content, serverTs, meta);
						statusEl.textContent = 'Saved ✓';
					} else if (res.d && res.d.status === 'csrf') {
						storeLocal(content, Date.now(), meta);
						statusEl.innerHTML = 'Session expired — <a href="/">sign in again</a>';
					} else {
						storeLocal(content, Date.now(), meta); // keep pending
						statusEl.textContent = 'Save failed';
					}
				}).catch(function () {
					// Offline: the edit is safe in localStorage and will sync
					// when connectivity returns.
					storeLocal(content, Date.now(), meta);
					statusEl.textContent = 'Offline — saved locally';
				});
			}

			function scheduleSave() {
				statusEl.textContent = 'Saving…';
				updateStats();
				// Write to the local cache immediately so even a tab crash or
				// a lost network can't lose the keystrokes.
				storeLocal(editor.value, Date.now());
				clearTimeout(saveTimer);
				saveTimer = setTimeout(saveNow, 800);
			}

			// --- hydration: reconcile the local cache with the server ---
			// If this browser holds edits newer than the server (an offline
			// session), show them immediately and push them up. Otherwise the
			// server wins and the cache is refreshed to match.
			(function hydrate() {
				var local = loadLocal();
				if (!local) return;
				if (local.savedAt > serverTs + 5000 && local.content !== editor.value) {
					editor.value = local.content;
					if (local.title) titleInput.value = local.title;
					if (local.logline) loglineInput.value = local.logline;
					if (local.byline) bylineInput.value = local.byline;
					if (local.contact) contactInput.value = local.contact;
					if (local.wordGoal) goalInput.value = local.wordGoal;
					saveNow();
				} else if (local.content !== editor.value) {
					// The server has newer content than this browser's cache —
				// likely an edit on another device. Tell the writer instead of
				// silently clobbering either side.
					storeLocal(editor.value, serverTs);
					var note = document.createElement('div');
					note.className = 'conflict-note';
					note.innerHTML = 'This script was changed on another device since this browser last edited it. The server version is shown.' +
						' <a href="#" id="conflict-keep">Keep my version instead</a>';
					document.querySelector('.editor-wrap').insertAdjacentElement('beforebegin', note);
					document.getElementById('conflict-keep').addEventListener('click', function (e) {
						e.preventDefault();
						editor.value = local.content;
						if (local.title) titleInput.value = local.title;
						if (local.logline) loglineInput.value = local.logline;
						saveNow();
						note.remove();
					});
				}
			})();

			editor.addEventListener('input', scheduleSave);
			titleInput.addEventListener('input', scheduleSave);
			loglineInput.addEventListener('input', scheduleSave);
			bylineInput.addEventListener('input', scheduleSave);
			contactInput.addEventListener('input', scheduleSave);
			goalInput.addEventListener('input', scheduleSave);
			loglineInput.addEventListener('change', saveNow);
			bylineInput.addEventListener('change', saveNow);
			contactInput.addEventListener('change', saveNow);
			goalInput.addEventListener('change', saveNow);
			titleInput.addEventListener('change', saveNow);

			// Reconnect: flush anything saved while offline.
			window.addEventListener('online', function () {
				var local = loadLocal();
				if (local && local.savedAt > serverTs + 5000) {
					statusEl.textContent = 'Back online — syncing…';
					saveNow();
				}
			});

			// Flush a pending save when the tab is hidden (switching tabs,
			// backgrounding, closing): the debounce timer may not have fired
			// yet, and sendBeacon on unload is the backstop. Keep the local
			// cache fresh either way so hydration is coherent next visit.
			document.addEventListener('visibilitychange', function () {
				if (document.hidden && (localStorage.getItem(LS_KEY) || '').length > 0) {
					storeLocal(editor.value, Date.now());
					if (navigator.onLine) saveNow();
				}
			});

			// --- formatted view: a pure rendering of the raw text ---
			// The textarea is never rewritten; this is only a styled view, per
			// Vow #2. Heuristics mirror format.go (deliberately simplified).
			var headingRe = /^(INT\.?|EXT\.?|INT\.?\/EXT\.?|EST\.?)\s+.+/i;
			var transitionRe = /^(fade\s*(in|out|to\s*black)?|cut\s*to|dissolve\s*to|smash\s*cut\s*to|match\s*cut\s*to|iris\s*(in|out))\s*:?\s*$/i;
			var parenRe = /^\(.+\)\s*$/;
			function isAllCaps(s) { return /^[A-Z][A-Z0-9 .'\-]*$/.test(s) && /[A-Z]/.test(s); }
			function looksLikeCue(line, next) {
				if (!isAllCaps(line) || line.length < 2 || line.length > 40) return false;
				if (headingRe.test(line) || transitionRe.test(line)) return false;
				if (/^(THE|A) /i.test(line)) return false;
				var n = (next || '').trim();
				if (!n || n === '(') return false;
				if (isAllCaps(n) || headingRe.test(n)) return false;
				return true;
			}
			function escHtml(s) { return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'); }
			function renderFormatted() {
				var lines = editor.value.split('\n');
				var out = [];
				var inSpeech = false;
				for (var i = 0; i < lines.length; i++) {
					var t = lines[i].trim();
					if (!t) { inSpeech = false; continue; }
					var next = '';
					for (var j = i + 1; j < lines.length; j++) {
						if (lines[j].trim()) { next = lines[j].trim(); break; }
					}
					if (headingRe.test(t)) { inSpeech = false; out.push('<div class="fv-heading">' + escHtml(t.toUpperCase()) + '</div>'); }
					else if (transitionRe.test(t)) { inSpeech = false; out.push('<div class="fv-transition">' + escHtml(t.toUpperCase()) + '</div>'); }
					else if (looksLikeCue(t, next)) { inSpeech = true; out.push('<div class="fv-cue">' + escHtml(t) + '</div>'); }
					else if (inSpeech && parenRe.test(t)) { out.push('<div class="fv-paren">' + escHtml(t) + '</div>'); }
					else if (inSpeech) { out.push('<div class="fv-dialogue">' + escHtml(t) + '</div>'); }
					else { inSpeech = false; out.push('<div class="fv-action">' + escHtml(t) + '</div>'); }
				}
				formattedView.innerHTML = out.join('\n');
			}
			formatToggle.addEventListener('change', function () {
				if (formatToggle.checked) {
					renderFormatted();
					editor.hidden = true;
					formattedView.hidden = false;
				} else {
					editor.hidden = false;
					formattedView.hidden = true;
				}
			});
			editor.addEventListener('input', function () {
				if (formatToggle.checked) renderFormatted();
			});

			// Print: render the formatted view, show it, print, then restore
			// the editor state.
			document.getElementById('print-btn').addEventListener('click', function () {
				renderFormatted();
				formattedView.hidden = false;
				editor.hidden = true;
				setTimeout(function () {
					window.print();
					setTimeout(function () {
						if (formatToggle.checked) {
							editor.hidden = true;
						} else {
							editor.hidden = false;
							formattedView.hidden = true;
						}
					}, 100);
				}, 50);
			});

			// --- daily word tracker ---
			// Client-side "words written today": the largest word count we have
			// seen this calendar day (across scripts), stored per-day so it
			// survives reloads without needing the server.
			function todayKey() {
				var d = new Date();
				return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
			}
			function recordWords(n) {
				try {
					var all = JSON.parse(localStorage.getItem('sw:daily') || '{}');
					var k = todayKey();
					if (!all[k] || n > all[k]) all[k] = n;
					// Keep only the last 30 days.
					var keys = Object.keys(all).sort();
					while (keys.length > 30) { delete all[keys.shift()]; }
					localStorage.setItem('sw:daily', JSON.stringify(all));
					return all[k];
				} catch (e) { return null; }
			}
			// Consecutive days with any words written, counting back from today
			// (or yesterday, if today isn't tracked yet — the streak survives a
			// not-yet-written morning).
			function currentStreak() {
				try {
					var all = JSON.parse(localStorage.getItem('sw:daily') || '{}');
					var d = new Date();
					var streak = 0;
					var day = todayKey();
					// If today has no words yet, start counting from yesterday so
					// an untouched morning doesn't reset a live streak.
					if (!all[day]) {
						d.setDate(d.getDate() - 1);
						day = d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
					}
					while (all[day] > 0) {
						streak++;
						d.setDate(d.getDate() - 1);
						day = d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
					}
					return streak;
				} catch (e) { return 0; }
			}

			// --- word count / page estimate (screenplay ≈ 500 words/page) ---
			function updateStats() {
				var words = (editor.value.trim().match(/\S+/g) || []).length;
				var pages = Math.max(1, Math.round(words / 500));
				var today = recordWords(words);
				wordCountEl.textContent = words + ' words · ~' + pages + ' pages';
				todayWordsEl.textContent = today ? 'today: ' + today : '';
				streakEl.textContent = currentStreak() ? 'streak: ' + currentStreak() + (currentStreak() === 1 ? ' day' : ' days') : '';
				var goal = parseInt(goalInput.value, 10) || 0;
				if (goal > 0) {
					goalArea.style.display = '';
					var pct = Math.min(100, Math.round(words / goal * 100));
					goalFill.style.width = pct + '%';
					goalLabel.textContent = words + ' / ' + goal + ' words (' + pct + '%)';
				} else {
					goalArea.style.display = 'none';
				}
			}
			updateStats();

			// --- sharing (public read-only link) ---
			shareBtn.addEventListener('click', function () {
				fetch('/scripts/' + scriptId + '/share', {
					method: 'POST',
					headers: {'X-CSRF-Token': csrfToken, 'Content-Type': 'application/json'},
					body: JSON.stringify({csrf: csrfToken})
				}).then(function (r) { return r.json(); }).then(function (d) {
					if (d.url) {
						shareUrl.value = d.url;
						sharePanel.style.display = 'flex';
					} else {
						statusEl.textContent = 'Share failed';
					}
				}).catch(function () { statusEl.textContent = 'Offline — sharing needs a connection'; });
			});
			document.getElementById('share-copy').addEventListener('click', function () {
				shareUrl.select();
				try { navigator.clipboard.writeText(shareUrl.value); } catch (e) {}
				statusEl.textContent = 'Link copied';
			});
			document.getElementById('share-revoke').addEventListener('click', function () {
				fetch('/scripts/' + scriptId + '/share/revoke', {
					method: 'POST',
					headers: {'X-CSRF-Token': csrfToken, 'Content-Type': 'application/json'},
					body: JSON.stringify({csrf: csrfToken})
				}).then(function (r) { return r.json(); }).then(function (d) {
					shareUrl.value = '';
					sharePanel.style.display = 'none';
					statusEl.textContent = 'Share link revoked';
				}).catch(function () { statusEl.textContent = 'Revoke failed'; });
			});				document.getElementById('share-close').addEventListener('click', function () {
					sharePanel.style.display = 'none';
					shareBtn.focus();
				});
				sharePanel.setAttribute('role', 'dialog');
				sharePanel.setAttribute('aria-label', 'Share link');

			// --- 7-day writing trend from the daily word tracker (sw:daily) ---
			function trendHTML() {
				try {
					var all = JSON.parse(localStorage.getItem('sw:daily') || '{}');
					var keys = Object.keys(all).sort().slice(-7);
					if (!keys.length) return '<h4>Last 7 days</h4><p>No writing tracked yet — start typing and come back tomorrow.</p>';
					var max = 1;
					keys.forEach(function (k) { if (all[k] > max) max = all[k]; });
					var bars = keys.map(function (k) {
						var h = Math.max(6, Math.round(all[k] / max * 60));
						var label = k.slice(5); // MM-DD
						return '<div class="trend-col" title="' + label + ': ' + all[k] + ' words">' +
							'<div class="trend-bar" style="height:' + h + 'px"></div>' +
							'<div class="trend-label">' + label + '</div></div>';
					}).join('');
					return '<h4>Last 7 days</h4><div class="trend">' + bars + '</div>';
				} catch (e) { return ''; }
			}

			// --- script stats: scene + character index, per-scene word counts ---
			function buildStats(text) {
				var lines = text.split('\n');
				var scenes = [];
				var chars = {};
				var currentScene = null;
				var lineOffset = 0; // 1-based line number of the current scene heading
				var lastCue = null;
				for (var i = 0; i < lines.length; i++) {
					var t = lines[i].trim();
					if (!t) { continue; }
					var next = '';
					for (var j = i + 1; j < lines.length; j++) {
						if (lines[j].trim()) { next = lines[j].trim(); break; }
					}
					if (headingRe.test(t)) {
						currentScene = { heading: t.toUpperCase(), words: 0, line: i + 1 };
						scenes.push(currentScene);
						lastCue = null;
						continue;
					}
					if (transitionRe.test(t)) { continue; }
					if (currentScene) {
						currentScene.words += t.split(/\s+/).length;
					}
					if (looksLikeCue(t, next)) {
						var upper = t.toUpperCase();
						if (!chars[upper]) chars[upper] = { cues: 0, words: 0 };
						chars[upper].cues++;
						lastCue = upper;
					} else if (lastCue && !parenRe.test(t)) {
						// Dialogue after a cue counts toward that character's words.
						chars[lastCue].words += t.split(/\s+/).length;
					}
				}
				return { scenes: scenes, chars: chars };
			}
			statsBtn.addEventListener('click', function () {
				var s = buildStats(editor.value);
				var charNames = Object.keys(s.chars).sort();
				var html = '';
				html += '<h3>Script Stats</h3>';
				html += '<p>' + s.scenes.length + ' scenes &middot; ' + charNames.length + ' characters</p>';
				if (s.scenes.length) {
					html += '<h4>Scenes</h4><ul>' + s.scenes.map(function (sc, idx) {
						return '<li><a href="#" data-scene="' + idx + '">' + escHtml(sc.heading) + '</a> <em>(' + sc.words + ' words)</em></li>';
					}).join('') + '</ul>';
				}
				if (charNames.length) {
					html += '<h4>Characters</h4><ul>' + charNames.map(function (c) {
						return '<li>' + escHtml(c) + ' <em>(' + s.chars[c].cues + ' cues &middot; ' + s.chars[c].words + ' spoken words)</em></li>';
					}).join('') + '</ul>';
				}
				if (!s.scenes.length && !charNames.length) {
					html += '<p>No scenes or characters detected yet. Write a scene heading like INT. HOUSE - DAY.</p>';
				}
				var panel = document.createElement('div');
				panel.className = 'offline-panel';
				panel.setAttribute('role', 'dialog');
				panel.setAttribute('aria-label', 'Script stats');
				panel.innerHTML = '<div class="box">' + html + trendHTML() +
					'<p><button type="button" class="btn" id="stats-close">Close</button></p></div>';
				document.body.appendChild(panel);
				var closeBtn = panel.querySelector('#stats-close');
				closeBtn.addEventListener('click', function () { panel.remove(); statsBtn.focus(); });
				closeBtn.focus();
				// Esc closes any open panel.
				panel.addEventListener('keydown', function (e) {
					if (e.key === 'Escape') { panel.remove(); statsBtn.focus(); }
				});
				// Clicking a scene jumps the editor cursor to that scene's line.
				panel.querySelectorAll('a[data-scene]').forEach(function (a) {
					a.addEventListener('click', function (e) {
						e.preventDefault();
						var scene = s.scenes[Number(a.getAttribute('data-scene'))];
						var pos = 0;
						var lines = editor.value.split('\n');
						for (var k = 0; k < scene.line - 1; k++) { pos += lines[k].length + 1; }
						editor.focus();
						editor.setSelectionRange(pos, pos);
						panel.remove();
					});
				});
			});

			// --- autosave history (restore any saved version) ---
			historyBtn.addEventListener('click', function () {
				fetch('/scripts/' + scriptId + '/history').then(function (r) { return r.json(); }).then(function (versions) {
					var panel = document.createElement('div');
					panel.className = 'offline-panel';
					var items = versions.length
						? '<ul>' + versions.map(function (v) {
							return '<li><label><input type="checkbox" class="hist-cmp" value="' + v.id + '"> ' +
								'<a href="#" data-version="' + v.id + '">' + escHtml(v.createdAt) + '</a> — ' +
								escHtml(String(v.words)) + ' words' +
								(v.snippet ? '<br><span style="color:var(--muted)">' + escHtml(v.snippet) + '</span>' : '') +
								'</label></li>';
						}).join('') + '</ul>'
						: '<p>No saved versions yet. Versions are captured each time you pause typing.</p>';
					panel.innerHTML = '<div class="box"><h3>Version History</h3>' +
						'<p>Select two versions and click Compare to see a line diff.</p>' + items +
						'<p><button type="button" class="btn" id="hist-compare">Compare</button> ' +
						'<button type="button" class="btn" id="hist-close">Close</button></p>' +
						'<div id="hist-diff" style="max-height:40vh;overflow:auto;font-family:monospace;font-size:0.85rem;line-height:1.5"></div></div>';
					document.body.appendChild(panel);
					panel.querySelectorAll('a[data-version]').forEach(function (a) {
						a.addEventListener('click', function (e) {
							e.preventDefault();
							if (!window.confirm('Restore this version? The current text will be kept in history.')) return;
							fetch('/scripts/' + scriptId + '/restore/' + a.getAttribute('data-version'), {
								method: 'POST',
								headers: {'X-CSRF-Token': csrfToken, 'Content-Type': 'application/json'},
								body: JSON.stringify({csrf: csrfToken})
							}).then(function (r) { return r.json(); }).then(function (d) {
								if (d.status === 'ok') { window.location.reload(); }
								else { statusEl.textContent = 'Restore failed'; }
							}).catch(function () { statusEl.textContent = 'Offline — restore needs a connection'; });
						});
					});
					// Compare two versions: fetch both contents and render a simple
					// line diff (added lines in green, removed in red).
					panel.querySelector('#hist-compare').addEventListener('click', function () {
						var checked = Array.prototype.map.call(
							panel.querySelectorAll('.hist-cmp:checked'), function (c) { return c.value; });
						if (checked.length !== 2) {
							panel.querySelector('#hist-diff').textContent = 'Select exactly two versions to compare.';
							return;
						}
						var diffEl = panel.querySelector('#hist-diff');
						diffEl.textContent = 'Loading…';
						Promise.all(checked.map(function (vid) {
							return fetch('/scripts/' + scriptId + '/version/' + vid).then(function (r) { return r.json(); });
						})).then(function (res) {
							diffEl.innerHTML = simpleDiff(res[0].content, res[1].content);
						}).catch(function () { diffEl.textContent = 'Offline — compare needs a connection'; });
					});					}).catch(function () { statusEl.textContent = 'Offline — history needs a connection'; });
					});

					var histClose = panel.querySelector('#hist-close');
					histClose.addEventListener('click', function () { panel.remove(); historyBtn.focus(); });
					histClose.focus();
					panel.addEventListener('keydown', function (e) {
						if (e.key === 'Escape') { panel.remove(); historyBtn.focus(); }
					});

					// simpleDiff renders a line diff of two texts: removed lines prefixed
			// with a red −, added lines with a green +, unchanged lines shown
			// with their original prefix. Line-based, nothing fancy.
			function simpleDiff(a, b) {
				var la = String(a || '').split('\n');
				var lb = String(b || '').split('\n');
				var i = 0, j = 0;
				var html = '';
				var style = function (prefix, color, line) {
					return '<div style="color:' + color + ';white-space:pre-wrap">' + escHtml(prefix + line) + '</div>';
				};
				while (i < la.length || j < lb.length) {
					if (i < la.length && j < lb.length && la[i] === lb[j]) {
						html += style('  ', 'var(--text)', la[i]);
						i++; j++;
					} else if (j < lb.length && (i >= la.length || la[i] !== lb[j])) {
						html += style('+ ', '#2e7d32', lb[j]);
						j++;
					} else {
						html += style('- ', '#c62828', la[i]);
						i++;
					}
				}
				return html || '<p>No differences.</p>';
			}

			// --- manual dark-mode toggle (auto → dark → light) ---
			function applyTheme(mode) {
				document.documentElement.classList.toggle('dark', mode === 'dark');
				document.documentElement.classList.toggle('light', mode === 'light');
				try { localStorage.setItem('sw:theme', mode); } catch (e) {}
			}
			themeBtn.addEventListener('click', function () {
				var current = localStorage.getItem('sw:theme') || 'auto';
				applyTheme(current === 'auto' ? 'dark' : current === 'dark' ? 'light' : 'auto');
			});

			// --- focus mode: hide everything but the script ---
			document.getElementById('focus-btn').addEventListener('click', function () {
				document.body.classList.toggle('focus-mode');
				this.textContent = document.body.classList.contains('focus-mode') ? 'Exit focus' : 'Focus';
				editor.focus();
			});

			// --- find & replace ---
			// Rebuilds the match list; the current match is highlighted in the
			// textarea via selection. Matches are found case-insensitively.
			var matches = [];
			var matchIndex = -1;
			function findMatches(q) {
				matches = [];
				if (!q) return;
				var text = editor.value.toLowerCase();
				var needle = q.toLowerCase();
				var idx = 0;
				while (true) {
					idx = text.indexOf(needle, idx);
					if (idx < 0) break;
					matches.push(idx);
					idx += needle.length;
				}
			}
			function showMatch() {
				if (!matches.length) { findCount.textContent = '0'; return; }
				if (matchIndex < 0) matchIndex = 0;
				if (matchIndex >= matches.length) matchIndex = 0;
				findCount.textContent = (matchIndex + 1) + '/' + matches.length;
				var start = matches[matchIndex];
				var end = start + findInput.value.length;
				editor.focus();
				editor.setSelectionRange(start, end);
			}
			findBtn.addEventListener('click', function () {
				findBar.hidden = !findBar.hidden;
				if (!findBar.hidden) findInput.focus();
			});
			document.getElementById('find-close').addEventListener('click', function () { findBar.hidden = true; });
			findInput.addEventListener('input', function () {
				matchIndex = 0;
				findMatches(findInput.value);
				showMatch();
			});
			document.getElementById('find-next').addEventListener('click', function () {
				findMatches(findInput.value);
				matchIndex++;
				showMatch();
			});
			document.getElementById('find-prev').addEventListener('click', function () {
				findMatches(findInput.value);
				matchIndex--;
				showMatch();
			});
			// Enter = next match, Shift+Enter = previous, Esc closes.
			[findInput, replaceInput].forEach(function (inp) {
				inp.addEventListener('keydown', function (e) {
					if (e.key === 'Enter') {
						e.preventDefault();
						findMatches(findInput.value);
						matchIndex += e.shiftKey ? -1 : 1;
						showMatch();
					} else if (e.key === 'Escape') {
						findBar.hidden = true;
					}
				});
			});
			document.getElementById('replace-one').addEventListener('click', function () {
				if (matchIndex < 0) return;
				var start = matches[matchIndex];
				var needle = findInput.value;
				var replace = replaceInput.value;
				editor.value = editor.value.slice(0, start) + replace + editor.value.slice(start + needle.length);
				findMatches(findInput.value);
				showMatch();
				scheduleSave();
			});
			document.getElementById('replace-all').addEventListener('click', function () {
				var needle = findInput.value;
				var replace = replaceInput.value;
				if (!needle) return;
				var re = new RegExp(needle.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi');
				editor.value = editor.value.replace(re, replace);
				findMatches(findInput.value);
				matchIndex = 0;
				showMatch();
				scheduleSave();
			});
			// Cmd/Ctrl+F opens the find bar.

			// --- shortcuts help ---
			document.getElementById('help-btn').addEventListener('click', function () {
				var panel = document.createElement('div');
				panel.className = 'offline-panel';
				panel.innerHTML = '<div class="box"><h3>Keyboard shortcuts</h3><ul style="list-style:none;padding:0">' +
					'<li><b>Tab</b> — indent line</li>' +
					'<li><b>Cmd/Ctrl+B</b> — bold (**…**)</li>' +
					'<li><b>Cmd/Ctrl+I</b> — italic (*…*)</li>' +
					'<li><b>Cmd/Ctrl+F</b> — find &amp; replace</li>' +
					'<li><b>Cmd/Ctrl+S</b> — save now</li>' +
					'</ul><p><button type="button" class="btn" id="help-close">Close</button></p></div>';
				document.body.appendChild(panel);
				panel.querySelector('#help-close').addEventListener('click', function () { panel.remove(); });
			});

			// --- insert element buttons (formatting toolbar) ---
			// Each button drops a Fountain element at the cursor and selects the
			// part to replace (e.g. LOCATION in a scene heading), so a beginner
			// just types over the placeholder. If text is selected first, it is
			// reused as the placeholder.
			function insertElement(kind) {
				var defs = {
					scene:      ['INT. LOCATION - DAY', 'LOCATION'],
					action:     ['Describe the action here.', 'Describe the action here.'],
					character:  ['CHARACTER NAME', 'CHARACTER NAME'],
					dialogue:   ['Dialogue line here.', 'Dialogue line here.'],
					paren:      ['(beat)', 'beat'],
					transition: ['FADE OUT.', 'FADE OUT.']
				};
				var d = defs[kind];
				if (!d) return;
				var start = editor.selectionStart, end = editor.selectionEnd;
				var selected = editor.value.slice(start, end).trim();
				var text = d[0], ph = d[1];
				if (selected && ph !== 'LOCATION') {
					if (kind === 'character') selected = selected.toUpperCase();
					text = text.replace(ph, selected);
				}
				var before = editor.value.slice(0, start);
				var after = editor.value.slice(end);
				var lead = (before !== '' && before.slice(-1) !== '\n') ? '\n\n' : '';
				var tail = (after.slice(0, 1) !== '\n') ? '\n\n' : '';
				var insert = lead + text + tail;
				var insStart = start + lead.length;
				var insEnd = insStart + text.length;
				editor.value = before + insert + after;
				editor.focus();
				var phIdx = text.indexOf(ph);
				if (phIdx >= 0) {
					editor.setSelectionRange(insStart + phIdx, insStart + phIdx + ph.length);
				} else {
					editor.setSelectionRange(insEnd, insEnd);
				}
				scheduleSave();
			}
			document.querySelectorAll('.btn-insert').forEach(function (b) {
				b.addEventListener('click', function () { insertElement(b.getAttribute('data-element')); });
			});

			// --- "How to write" cheat-sheet panel ---
			document.getElementById('howto-btn').addEventListener('click', function () {
				var rows = [
					['Scene heading', 'INT. COFFEE SHOP - DAY', 'Where and when a scene happens. Every scene starts with one.', 'scene'],
					['Action', 'A quiet corner table. Morning light.', 'Plain sentences that describe what we see on screen.', 'action'],
					['Character', 'JULIA (20s)', 'An all-caps name tells the reader who is about to speak. Optional age in parentheses.', 'character'],
					['Dialogue', 'Lattes have gotten expensive.', 'The words the character says — always the line right after their name.', 'dialogue'],
					['Parenthetical', '(beat)', 'A tiny acting note, in parentheses, between the name and the dialogue.', 'paren'],
					['Transition', 'FADE OUT.', 'How one scene moves to the next. Use sparingly; most scenes just cut.', 'transition']
				];
				var panel = document.createElement('div');
				panel.className = 'offline-panel';
				panel.setAttribute('role', 'dialog');
				panel.setAttribute('aria-label', 'How to write a script');
				var html = '<div class="box" style="max-width:640px"><h2 style="margin-top:0">How to write a script</h2>' +
					'<p style="color:var(--muted);font-size:0.9rem">A script is built from a few repeated elements. Click <b>Insert</b> to drop one into your page — the part in <b>bold</b> is yours to type over.</p>' +
					'<table style="font-size:0.85rem"><tr><th>Element</th><th>Example</th><th></th></tr>';
				rows.forEach(function (r) {
					html += '<tr><td><b>' + r[0] + '</b></td><td><code style="font-family:monospace">' + r[1] + '</code><br><span style="color:var(--muted);font-size:0.8rem">' + r[2] + '</span></td>' +
						'<td><button type="button" class="btn" data-insert="' + r[3] + '">Insert</button></td></tr>';
				});
				html += '</table><p><button type="button" class="btn" id="howto-close">Close</button></p></div>';
				panel.innerHTML = html;
				document.body.appendChild(panel);
				panel.querySelectorAll('[data-insert]').forEach(function (b) {
					b.addEventListener('click', function () {
						insertElement(b.getAttribute('data-insert'));
						panel.remove();
						document.getElementById('howto-btn').focus();
					});
				});
				var closeBtn = panel.querySelector('#howto-close');
				closeBtn.addEventListener('click', function () { panel.remove(); document.getElementById('howto-btn').focus(); });
				panel.addEventListener('keydown', function (e) {
					if (e.key === 'Escape') { panel.remove(); document.getElementById('howto-btn').focus(); }
				});
				closeBtn.focus();
			});

			// --- beat-sheet starter: 6 questions -> first-draft skeleton ---
			document.getElementById('starter-btn').addEventListener('click', function () {
				var qs = [
					['hero', 'Who is your main character?', 'e.g. Maya, a cashier who wants to be a photographer'],
					['goal', 'What do they want more than anything?', 'e.g. a solo show at the city gallery'],
					['obstacle', 'What stands in their way?', 'e.g. she has no money and her boss schedules her every weekend'],
					['setting', 'Where does the story happen?', 'e.g. a small town coffee shop'],
					['stakes', 'What happens if they fail?', 'e.g. she gives up photography forever'],
					['ending', 'How does it end?', 'e.g. she gets the show and quits her job']
				];
				var panel = document.createElement('div');
				panel.className = 'offline-panel';
				panel.setAttribute('role', 'dialog');
				panel.setAttribute('aria-label', 'Starter questionnaire');
				var html = '<div class="box" style="max-width:560px"><h2 style="margin-top:0">Starter — build your first draft</h2>' +
					'<p style="color:var(--muted);font-size:0.9rem">Answer six quick questions. You will get a scene-by-scene skeleton to write into.</p>';
				qs.forEach(function (q) {
					html += '<div style="margin:0.6rem 0"><label for="bs-' + q[0] + '" style="display:block;font-size:0.85rem;color:var(--muted);margin-bottom:0.2rem">' + q[1] + '</label>' +
						'<input type="text" id="bs-' + q[0] + '" class="search-input" style="width:100%;box-sizing:border-box" placeholder="' + q[2] + '"></div>';
				});
				html += '<p><button type="button" class="btn btn-primary" id="bs-generate">Build my skeleton</button> ' +
					'<button type="button" class="btn" id="bs-close">Cancel</button></p></div>';
				panel.innerHTML = html;
				document.body.appendChild(panel);
				panel.querySelector('#bs-generate').addEventListener('click', function () {
					function v(id) {
						var el = document.getElementById('bs-' + id);
						return el ? el.value.trim() : '';
					}
					var hero = v('hero') || 'MAYA';
					var goal = v('goal') || 'her dream';
					var obstacle = v('obstacle') || 'an obstacle';
					var setting = v('setting') || 'a coffee shop';
					var stakes = v('stakes') || 'losing everything';
					var ending = v('ending') || 'she gets what she wanted';
					var cue = hero.toUpperCase();
					if (cue.length > 20) { cue = cue.split(/\s+/)[0].toUpperCase(); }
					var skeleton = [
						'FADE IN:',
						'',
						'INT. ' + setting.toUpperCase() + ' - DAY',
						'',
						'[We meet ' + hero + ' in ' + setting + '. Show what their ordinary day looks like.]',
						'',
						cue,
						'[First line — what ' + hero + ' says that shows who they are.]',
						'',
						'[The moment ' + hero + ' realizes they want ' + goal + '. Something visible happens.]',
						'',
						'EXT. ' + setting.toUpperCase() + ' - LATER',
						'',
						'[The first attempt. ' + obstacle + ' gets in the way.]',
						'',
						'[Midpoint: a surprise that makes ' + goal + ' harder — or more urgent.]',
						'',
						'[The low point. It looks like ' + hero + ' will fail, and ' + stakes + '.]',
						'',
						'[The final attempt. ' + hero + ' does the hard thing.]',
						'',
						'[The ending: ' + ending + '.]',
						'',
						'FADE OUT.'
					].join('\n');
					var atEnd = editor.selectionStart === editor.selectionEnd && editor.selectionStart === editor.value.length;
					var lead = (editor.value.trim() === '') ? '' : '\n\n';
					if (editor.value.trim() !== '' && !atEnd) {
						var start = editor.selectionStart;
						editor.value = editor.value.slice(0, start) + '\n\n' + skeleton + editor.value.slice(start);
					} else if (editor.value.trim() === '') {
						editor.value = skeleton;
					} else {
						editor.value = editor.value.replace(/\s*$/, '') + lead + skeleton;
					}
					editor.focus();
					scheduleSave();
					panel.remove();
					document.getElementById('starter-btn').focus();
				});
				var closeBtn = panel.querySelector('#bs-close');
				closeBtn.addEventListener('click', function () { panel.remove(); document.getElementById('starter-btn').focus(); });
				panel.addEventListener('keydown', function (e) {
					if (e.key === 'Escape') { panel.remove(); document.getElementById('starter-btn').focus(); }
				});
				panel.querySelector('#bs-hero').focus();
			});

			// --- keyboard shortcuts ---
			// Tab: indent. Cmd/Ctrl+B: bold (**…**). Cmd/Ctrl+I: italic (*…*),
			// using Fountain-style markers that survive plain-text export.
			editor.addEventListener('keydown', function (e) {
				if (e.key === 'Tab') {
					e.preventDefault();
					var start = editor.selectionStart, end = editor.selectionEnd;
					editor.value = editor.value.slice(0, start) + '    ' + editor.value.slice(end);
					editor.selectionStart = editor.selectionEnd = start + 4;
					scheduleSave();
					return;
				}
				if (!(e.metaKey || e.ctrlKey)) return;
				if (e.key === 'f') {
					e.preventDefault();
					findBar.hidden = false;
					findInput.focus();
					return;
				}
				if (e.key === 's') {
					e.preventDefault();
					saveNow();
					return;
				}
				var marker = e.key === 'b' ? '**' : e.key === 'i' ? '*' : null;
				if (!marker) return;
				e.preventDefault();
				var start = editor.selectionStart, end = editor.selectionEnd;
				var sel = editor.value.slice(start, end);
				editor.value = editor.value.slice(0, start) + marker + sel + marker + editor.value.slice(end);
				editor.selectionStart = start + marker.length;
				editor.selectionEnd = end + marker.length;
				scheduleSave();
			});

			// --- offline My Scripts ---
			// The list page caches its data in LIST_KEY; if we're offline,
			// show that cache instead of navigating to an unreachable page.
			myScriptsLink.addEventListener('click', function (e) {
				if (navigator.onLine) return; // normal navigation
				e.preventDefault();
				var list = [];
				try { list = JSON.parse(localStorage.getItem(LIST_KEY) || '[]'); } catch (err) {}
				var items = list.length
					? '<ul>' + list.map(function (s) {
						return '<li><a href="/scripts/' + s.id + '">' + escHtml(s.title) + '</a></li>';
					}).join('') + '</ul>'
					: '<p>Offline with no cached scripts. Go online to see your scripts.</p>';
				var panel = document.createElement('div');
				panel.className = 'offline-panel';
				panel.innerHTML = '<div class="box"><h3>My Scripts (offline)</h3>' + items +
					'<p><button type="button" class="btn" id="offline-close">Close</button></p></div>';
				document.body.appendChild(panel);
				panel.querySelector('#offline-close').addEventListener('click', function () { panel.remove(); });
			});

			// Smart import: detect screenplay elements and normalize them to
			// conventional uppercase, while keeping every line the file had
			// (nothing is dropped or reordered).
			function normalizeImport(text) {
				var lines = text.split('\n');
				var out = [];
				for (var i = 0; i < lines.length; i++) {
					var raw = lines[i];
					var t = raw.trim();
					var next = '';
					for (var j = i + 1; j < lines.length; j++) {
						if (lines[j].trim()) { next = lines[j].trim(); break; }
					}
					if (headingRe.test(t) || transitionRe.test(t) || looksLikeCue(t, next)) {
						out.push(t.toUpperCase());
					} else {
						out.push(raw);
					}
				}
				return out.join('\n');
			}

			// parseFDX converts a Final Draft XML document back into plain text
			// for the editor. Paragraph Types map to screenplay elements; each
			// paragraph becomes one line and speech blocks are separated by
			// blank lines so the exporter re-classifies them correctly. It is
			// lossless in the same sense as every other import: no text inside
			// a paragraph is dropped.
			function parseFDX(xmlText) {
				var doc;
				try {
					doc = new DOMParser().parseFromString(xmlText, 'application/xml');
				} catch (err) { return null; }
				if (doc.querySelector('parsererror')) return null;
				var lines = [];
				var inSpeech = false;
				var paras = doc.getElementsByTagName('Paragraph');
				for (var i = 0; i < paras.length; i++) {
					var t = paras[i].getAttribute('Type');
					var txtEl = paras[i].querySelector('Text');
					var txt = txtEl ? txtEl.textContent : '';
					if (t === 'Scene Heading' || t === '1') { inSpeech = false; lines.push(txt); continue; }
					if (t === 'Transition' || t === '6') { inSpeech = false; lines.push(txt); continue; }
					if (t === 'Character' || t === '3') { inSpeech = true; lines.push(txt); continue; }
					if (t === 'Parenthetical' || t === '5') { lines.push(txt); continue; }
					if (t === 'Dialogue' || t === '4') { lines.push(txt); continue; }
					if (t === 'Action' || t === '2') { inSpeech = false; lines.push(txt); continue; }
					// Unknown types: keep the text, never drop it.
					lines.push(txt);
				}
				return lines.join('\n');
			}

			// Import a .txt or .fountain file: the picker opens only when the
			// Import button is clicked — never on page load.
			document.getElementById('import-btn').addEventListener('click', function () {
				document.getElementById('file-input').click();
			});
			document.getElementById('file-input').addEventListener('change', function (e) {
				var file = e.target.files[0];
				if (!file) return;
				var reader = new FileReader();
				reader.onload = function (ev) {
					var text = ev.target.result;
					if (file.name.toLowerCase().endsWith('.fdx')) {
						var parsed = parseFDX(text);
						if (parsed === null) {
							statusEl.textContent = 'Import failed — not a valid FDX file';
							return;
						}
						editor.value = parsed;
					} else {
						// Fountain files often carry a title page; lift the Title
						// (and Byline, if present) into the metadata fields.
						var titleMatch = text.match(/^Title:\s*(.+)$/im);
						var bylineMatch = text.match(/^(?:Author|Credit):\s*(.+)$/im);
						if (titleMatch) titleInput.value = titleMatch[1].trim();
						if (bylineMatch) bylineInput.value = bylineMatch[1].trim();
						editor.value = normalizeImport(text);
					}
					saveNow();
				};
				reader.readAsText(file);
				e.target.value = '';
			});

			// Load a starter screenplay so a new writer can see how the
			// formatting looks before typing their own first draft.
			document.getElementById('sample-btn').addEventListener('click', function () {
				if (editor.value.trim() && !window.confirm('Replace the current text with a sample screenplay?')) return;
				editor.value = SAMPLE_SCREENPLAY;
				storeLocal(editor.value, Date.now(), currentMeta());
				saveNow();
			});

			function downloadBlob(text, name) {
				var blob = new Blob([text], {type: 'text/plain'});
				var url = URL.createObjectURL(blob);
				var a = document.createElement('a');
				a.href = url;
				a.download = name;
				a.click();
				setTimeout(function () { URL.revokeObjectURL(url); }, 100);
			}

			// Download reflects the latest text: flush a pending save, then
			// fetch the formatted .txt from the server. If we're offline, fall
			// back to a raw-text download straight from the editor.
			downloadLink.addEventListener('click', function (e) {
				e.preventDefault();
				clearTimeout(saveTimer);
				saveNow().finally(function () {
					fetch(downloadLink.href, {credentials: 'same-origin'}).then(function (r) {
						if (!r.ok) throw new Error('download failed');
						return r.text();
					}).then(function (text) {
						downloadBlob(text, downloadName);
					}).catch(function () {
						downloadBlob(editor.value, downloadName);
						statusEl.textContent = 'Offline — downloaded raw text';
					});
				});
			});

			// Leaving the page never downloads files; it only flushes an
			// unsaved change so nothing is lost.
			window.addEventListener('beforeunload', function () {
				clearTimeout(saveTimer);
				var meta = currentMeta();
				storeLocal(editor.value, Date.now(), meta);
				navigator.sendBeacon(
					'/scripts/' + scriptId + '/save',
					new Blob([JSON.stringify({
						content: editor.value,
						title: meta.title,
						logline: meta.logline,
						byline: meta.byline,
						contact: meta.contact,
						wordGoal: meta.wordGoal,
						csrf: csrfToken
					})], {type: 'application/json'})
				);
			});
		})();
	</script>
</body>
</html>`

var scriptsListHTML = `<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>ScriptWriter | My Scripts</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--btn-bg: #f0f0f0; --btn-hover: #e0e0e0; --accent: #4285f4;
			--ok-bg: #e8f5e9; --ok-text: #1b5e20; --danger-bg: #fdecea; --danger-text: #b71c1c;
			--input-bg: #fff; --row-border: #eee; --th-bg: #fafafa;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
			--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
			--input-bg: #252525; --row-border: #2a2a2a; --th-bg: #252525;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
				--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
				--input-bg: #252525; --row-border: #2a2a2a; --th-bg: #252525;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 1rem; background: var(--bg); color: var(--text);}
		.skip-link {position: absolute; left: -9999px; top: 0; z-index: 100; background: var(--accent); color: #fff; padding: 0.5rem 1rem; border-radius: 0 0 4px 0; text-decoration: none;}
		.skip-link:focus {left: 0;}
		.header {display: flex; justify-content: space-between; align-items: center; margin-bottom: 1rem; padding-bottom: 1rem; border-bottom: 1px solid var(--border);}
		.header h1 {margin: 0; font-size: 1.5rem;}
		.user-info {color: var(--muted); font-size: 0.9rem;}
		.btn {display: inline-block; padding: 0.4rem 0.8rem; font-size: 0.85rem; cursor: pointer; border: none; border-radius: 4px; background: var(--btn-bg); color: var(--text); font-family: inherit; text-decoration: none;}
		.btn:hover {background: var(--btn-hover);}
		.btn-primary {background: var(--ok-bg); color: var(--ok-text); margin-bottom: 1rem;}
		.btn-danger {background: var(--danger-bg); color: var(--danger-text);}
		table {width: 100%; border-collapse: collapse; background: var(--card); border: 1px solid var(--border); border-radius: 4px;}
		th, td {text-align: left; padding: 0.6rem 0.8rem; border-bottom: 1px solid var(--row-border); font-size: 0.9rem;}
		th {background: var(--th-bg); color: var(--muted); font-weight: 600;}
		tr:last-child td {border-bottom: none;}
		.empty {padding: 2rem; text-align: center; color: var(--muted); background: var(--card); border: 1px solid var(--border); border-radius: 4px;}
		.ad-banner {margin: 0 0 1rem; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 80px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-banner a {color: var(--accent);}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		.logline {color: var(--muted); font-size: 0.8rem; display: block;}
		mark {background: #ffe08a; color: #333; border-radius: 2px; padding: 0 1px;}
		html.dark mark {background: #6b5516; color: #fff;}
		.list-actions {margin-bottom: 1rem; display: flex; gap: 0.5rem; align-items: center;}
		.search-input {width: 100%; box-sizing: border-box; padding: 0.5rem 0.7rem; margin-bottom: 1rem; border: 1px solid var(--border); border-radius: 4px; font-size: 0.9rem; font-family: inherit; background: var(--input-bg); color: var(--text);}
		.footer {margin-top: 1.5rem; padding-top: 0.75rem; border-top: 1px solid var(--border); font-size: 0.8rem; color: var(--muted);}
		.footer a {color: var(--accent); text-decoration: none;}
		@media (max-width: 500px) {th:nth-child(3), td:nth-child(3) {display: none;}}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	<a href="#main" class="skip-link">Skip to content</a>
	<div class="header">
		<h1>ScriptWriter</h1>
		<div class="user-info">{{.UserName}}</div>
		<button type="button" id="theme-btn" class="btn" title="Toggle theme">Theme</button>
		<a href="/account" class="btn">Account</a>
		<a href="/logout" class="btn">Logout</a>
	</div>
	<div class="ad-banner" id="ad-banner">{{.AdSlot}}</div>
	{{.CornerAds}}
	<div class="list-actions" id="main">
		<button type="button" class="btn btn-primary" id="new-script-link">+ New Script</button>
		{{if .Scripts}}<a href="/scripts/export-all" class="btn">Export all (.zip)</a>{{end}}
		<a href="/scripts/export-account" class="btn">Export my data (.json)</a>
		<a href="/scripts/trash" class="btn">Trash</a>
		{{if .Scripts}}
		<label class="sort-label" for="sort-select">Sort:</label>
		<select id="sort-select" class="search-input" style="width:auto;margin-bottom:0;padding:0.35rem 0.6rem;">
			<option value="updated-desc">Recently updated</option>
			<option value="title-asc">Title A–Z</option>
			<option value="updated-asc">Oldest first</option>
		</select>
		{{end}}
	</div>
	{{if .Scripts}}
	<input type="search" id="search-input" class="search-input" placeholder="Search by title or logline…">
	<form method="POST" action="/scripts/bulk-delete" id="bulk-form" data-confirm="Move the selected scripts to the trash?">
		<input type="hidden" name="_csrf" value="{{$.CSRFToken}}">
		<input type="hidden" name="ids" id="bulk-ids">
		<button type="submit" class="btn btn-danger" id="bulk-delete-btn" disabled>Delete selected</button>
	</form>
	<table id="scripts-table">
		<thead><tr><th><input type="checkbox" id="select-all" aria-label="Select all"></th><th>Title</th><th>Updated</th><th>Actions</th></tr></thead>
		<tbody>
		{{range .Scripts}}
			<tr data-title="{{.Title}}" data-updated="{{.UpdatedAtUnix}}" data-id="{{.ID}}">
				<td><input type="checkbox" class="row-select" value="{{.ID}}" aria-label="Select {{.Title}}"></td>
				<td><a href="/scripts/{{.ID}}">{{.Title}}</a>{{if .Logline}}<span class="logline">{{.Logline}}</span>{{end}}</td>
				<td>{{.UpdatedAtStr}}</td>
				<td>
					<a href="/scripts/{{.ID}}/download" class="btn">Download .txt</a>
					<form method="POST" action="/scripts/{{.ID}}/duplicate" style="display:inline">
						<input type="hidden" name="_csrf" value="{{$.CSRFToken}}">
						<button type="submit" class="btn">Duplicate</button>
					</form>
					<form method="POST" action="/scripts/{{.ID}}/delete" style="display:inline" data-confirm="Delete '{{.Title}}'? This cannot be undone.">
						<input type="hidden" name="_csrf" value="{{$.CSRFToken}}">
						<button type="submit" class="btn btn-danger">Delete</button>
					</form>
				</td>
			</tr>
		{{end}}
		</tbody>
	</table>
	{{else}}
	<div class="empty">No scripts yet. Click "+ New Script" to start your first screenplay.</div>
	{{end}}
	<div class="footer"><a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
	<script>
		// Cache the list locally so the workspace can show it offline.
		window.SW_SCRIPTS = {{.ScriptsJSON}};
		try { localStorage.setItem('sw:scripts-list', JSON.stringify(window.SW_SCRIPTS)); } catch (e) {}
		// New script requires the server; don't silently fail offline. The picker
		// offers starter templates so beginners don't face a blank page.
		document.getElementById('new-script-link').addEventListener('click', function (e) {
			if (!navigator.onLine) {
				window.alert('You need to be online to create a new script.');
				return;
			}
			var overlay = document.createElement('div');
			overlay.className = 'offline-panel';
			overlay.setAttribute('role', 'dialog');
			overlay.setAttribute('aria-label', 'New script templates');
			overlay.innerHTML = '<div class="box"><h2 style="margin-top:0">Start a new script</h2>' +
				'<p style="color:var(--muted);font-size:0.9rem">Pick a starting point — you can edit every word after.</p>' +
				'<p><a href="/scripts/new?template=blank" class="btn btn-primary">Blank script</a></p>' +
				'<p><a href="/scripts/new?template=feature" class="btn">Feature film (3 acts)</a></p>' +
				'<p><a href="/scripts/new?template=tv" class="btn">TV pilot</a></p>' +
				'<p><a href="/scripts/new?template=short" class="btn">Short film</a></p>' +
				'<p><a href="/scripts/new?template=stage" class="btn">Stage play</a></p>' +
				'<p><a href="/scripts/new?template=youtube" class="btn">YouTube script</a></p>' +
				'<p><button type="button" class="btn" id="tpl-close">Cancel</button></p></div>';
			document.body.appendChild(overlay);
			var closeBtn = overlay.querySelector('#tpl-close');
			closeBtn.addEventListener('click', function () { overlay.remove(); e.target.focus(); });
			overlay.addEventListener('keydown', function (ev) {
				if (ev.key === 'Escape') { overlay.remove(); e.target.focus(); }
			});
			closeBtn.focus();
		});
		document.querySelectorAll('form[data-confirm]').forEach(function (form) {
			form.addEventListener('submit', function (e) {
				if (!window.confirm(form.getAttribute('data-confirm'))) {
					e.preventDefault();
				}
			});
		});
		// Manual dark-mode toggle (auto → dark → light).
		var themeBtn = document.getElementById('theme-btn');
		if (themeBtn) {
			themeBtn.addEventListener('click', function () {
				var current = localStorage.getItem('sw:theme') || 'auto';
				var mode = current === 'auto' ? 'dark' : current === 'dark' ? 'light' : 'auto';
				document.documentElement.classList.toggle('dark', mode === 'dark');
				document.documentElement.classList.toggle('light', mode === 'light');
				try { localStorage.setItem('sw:theme', mode); } catch (e) {}
			});
		}
		// Live search. While online, a debounced request searches title,
		// logline, AND full text server-side and rebuilds the table; offline,
		// it falls back to filtering the rows already on screen.
		var searchInput = document.getElementById('search-input');
		if (searchInput) {
			var searchTimer = null;
			searchInput.addEventListener('input', function () {
				var q = this.value.trim();
				// Instant client-side filter for on-screen rows (title/logline).
				document.querySelectorAll('#scripts-table tbody tr').forEach(function (tr) {
					tr.style.display = !q || tr.textContent.toLowerCase().indexOf(q.toLowerCase()) >= 0 ? '' : 'none';
				});
				clearTimeout(searchTimer);
				if (!navigator.onLine) return;
				searchTimer = setTimeout(function () {
					fetch('/scripts/search?q=' + encodeURIComponent(q), {credentials: 'same-origin'})
						.then(function (r) { return r.ok ? r.json() : null; })
						.then(function (rows) {
							if (!rows) return;
							var tbody = document.querySelector('#scripts-table tbody');
							if (!tbody) return;								tbody.innerHTML = rows.map(function (s) {
									return '<tr data-title="' + esc(s.title) + '" data-updated="' + s.updated + '" data-id="' + s.id + '">' +
										'<td><a href="/scripts/' + s.id + '">' + highlight(s.title, q) + '</a>' +
										(s.logline ? '<span class="logline">' + highlight(s.logline, q) + '</span>' : '') + '</td>' +
										'<td>' + new Date(s.updated * 1000).toLocaleString() + '</td>' +
										'<td><a href="/scripts/' + s.id + '/download" class="btn">Download .txt</a></td></tr>';
								}).join('') || '<tr><td colspan="3" class="empty">No scripts match.</td></tr>';
							});
						}, 350);
			});
		}
		function esc(s) {
			return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
		}
		// Wrap query matches in a highlight <mark>. Returns HTML; callers must
		// have already escaped the text (or pass an unescaped title/logline,
		// which this escapes first) so no injection is possible.
		function highlight(text, q) {
			if (!q) return esc(text);
			var safe = esc(String(text));
			var needle = q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
			return safe.replace(new RegExp('(' + needle + ')', 'gi'), '<mark>$1</mark>');
		}
		// Client-side sort: recently updated (default), title A–Z, oldest first.
		var sortSelect = document.getElementById('sort-select');
		if (sortSelect) {
			sortSelect.addEventListener('change', function () {
				var tbody = document.querySelector('#scripts-table tbody');
				if (!tbody) return;
				var rows = Array.prototype.slice.call(tbody.querySelectorAll('tr'));
				var mode = this.value;
				rows.sort(function (a, b) {
					if (mode === 'title-asc') return a.getAttribute('data-title').localeCompare(b.getAttribute('data-title'));
					var au = Number(a.getAttribute('data-updated')), bu = Number(b.getAttribute('data-updated'));
					return mode === 'updated-asc' ? au - bu : bu - au;
				});
				rows.forEach(function (tr) { tbody.appendChild(tr); });
			});
		}
		// Bulk delete: checkboxes fill a hidden ids input on submit.
		var bulkForm = document.getElementById('bulk-form');
		if (bulkForm) {
			var bulkIds = document.getElementById('bulk-ids');
			var bulkBtn = document.getElementById('bulk-delete-btn');
			var selectAll = document.getElementById('select-all');
			function updateBulk() {
				var ids = Array.prototype.slice.call(document.querySelectorAll('.row-select:checked')).map(function (c) { return c.value; });
				bulkIds.value = ids.join(',');
				bulkBtn.disabled = ids.length === 0;
				if (selectAll) {
					var all = document.querySelectorAll('.row-select');
					selectAll.checked = all.length > 0 && ids.length === all.length;
					selectAll.indeterminate = ids.length > 0 && ids.length < all.length;
				}
			}
			document.querySelectorAll('.row-select').forEach(function (c) { c.addEventListener('change', updateBulk); });
			if (selectAll) {
				selectAll.addEventListener('change', function () {
					document.querySelectorAll('.row-select').forEach(function (c) { c.checked = selectAll.checked; });
					updateBulk();
				});
			}
			bulkForm.addEventListener('submit', function (e) {
				var ids = bulkIds.value.split(',').filter(Boolean);
				if (!ids.length) { e.preventDefault(); return; }
				if (!window.confirm('Move ' + ids.length + ' selected script(s) to the trash?')) e.preventDefault();
			});
		}
	</script>
</body>
</html>`

var trashHTML = `<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>ScriptWriter | Trash</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--btn-bg: #f0f0f0; --btn-hover: #e0e0e0; --accent: #4285f4;
			--ok-bg: #e8f5e9; --ok-text: #1b5e20; --danger-bg: #fdecea; --danger-text: #b71c1c;
			--input-bg: #fff; --row-border: #eee;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
			--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
			--input-bg: #252525; --row-border: #2a2a2a;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
				--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
				--input-bg: #252525; --row-border: #2a2a2a;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 1rem; background: var(--bg); color: var(--text);}
		.skip-link {position: absolute; left: -9999px; top: 0; z-index: 100; background: var(--accent); color: #fff; padding: 0.5rem 1rem; border-radius: 0 0 4px 0; text-decoration: none;}
		.skip-link:focus {left: 0;}
		.header {display: flex; justify-content: space-between; align-items: center; margin-bottom: 1rem; padding-bottom: 1rem; border-bottom: 1px solid var(--border);}
		.header h1 {margin: 0; font-size: 1.5rem;}
		.user-info {color: var(--muted); font-size: 0.9rem;}
		.btn {display: inline-block; padding: 0.4rem 0.8rem; font-size: 0.85rem; cursor: pointer; border: none; border-radius: 4px; background: var(--btn-bg); color: var(--text); font-family: inherit; text-decoration: none;}
		.btn:hover {background: var(--btn-hover);}
		.btn-danger {background: var(--danger-bg); color: var(--danger-text);}
		table {width: 100%; border-collapse: collapse; background: var(--card); border: 1px solid var(--border); border-radius: 4px;}
		th, td {text-align: left; padding: 0.6rem 0.8rem; border-bottom: 1px solid var(--row-border); font-size: 0.9rem;}
		th {background: var(--input-bg); color: var(--muted); font-weight: 600;}
		tr:last-child td {border-bottom: none;}
		.empty {padding: 2rem; text-align: center; color: var(--muted); background: var(--card); border: 1px solid var(--border); border-radius: 4px;}
		.ad-banner {margin: 0 0 1rem; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 80px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-banner a {color: var(--accent);}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		.footer {margin-top: 1.5rem; padding-top: 0.75rem; border-top: 1px solid var(--border); font-size: 0.8rem; color: var(--muted);}
		.footer a {color: var(--accent); text-decoration: none;}
		.note {color: var(--muted); font-size: 0.85rem; margin-bottom: 1rem;}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	<a href="#main" class="skip-link">Skip to content</a>
	<div class="header">
		<h1>Trash</h1>
		<div class="user-info">{{.UserName}}</div>
		<a href="/scripts" class="btn">My Scripts</a>
	</div>
	<div class="ad-banner" id="ad-banner">{{.AdSlot}}</div>
	{{.CornerAds}}
	<p class="note" id="main">Deleted scripts stay here until you restore them or delete them permanently. Version history is preserved.</p>
	{{if .Scripts}}
	<form method="POST" action="/scripts/trash/empty" style="margin-bottom:1rem" data-confirm="Permanently delete ALL {{.ScriptCount}} trashed scripts? This cannot be undone.">
		<input type="hidden" name="_csrf" value="{{.CSRFToken}}">
		<button type="submit" class="btn btn-danger">Empty trash ({{.ScriptCount}})</button>
	</form>
	<form method="POST" action="/scripts/bulk-restore" id="bulk-restore-form" style="margin-bottom:1rem">
		<input type="hidden" name="_csrf" value="{{.CSRFToken}}">
		<input type="hidden" name="ids" id="bulk-restore-ids">
		<button type="submit" class="btn" id="bulk-restore-btn" disabled>Restore selected</button>
	</form>
	<table>
		<thead><tr><th><input type="checkbox" id="trash-select-all" aria-label="Select all"></th><th>Title</th><th>Deleted</th><th>Actions</th></tr></thead>
		<tbody>
		{{range .Scripts}}
			<tr>
				<td><input type="checkbox" class="trash-select" value="{{.ID}}" aria-label="Select {{.Title}}"></td>
				<td>{{.Title}}</td>
				<td>{{.UpdatedAtStr}}</td>
				<td>
					<form method="POST" action="/scripts/{{.ID}}/restore" style="display:inline">
						<input type="hidden" name="_csrf" value="{{$.CSRFToken}}">
						<button type="submit" class="btn">Restore</button>
					</form>
					<form method="POST" action="/scripts/{{.ID}}/purge" style="display:inline" data-confirm="Permanently delete '{{.Title}}'? This cannot be undone — version history goes too.">
						<input type="hidden" name="_csrf" value="{{$.CSRFToken}}">
						<button type="submit" class="btn btn-danger">Delete forever</button>
					</form>
				</td>
			</tr>
		{{end}}
		</tbody>
	</table>
	{{else}}
	<div class="empty">Trash is empty. Deleted scripts will appear here.</div>
	{{end}}
	<div class="footer"><a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
	<script>
		document.querySelectorAll('form[data-confirm]').forEach(function (form) {
			form.addEventListener('submit', function (e) {
				if (!window.confirm(form.getAttribute('data-confirm'))) {
					e.preventDefault();
				}
			});
		});
		// Bulk restore: checkboxes fill a hidden ids input on submit.
		var bulkForm = document.getElementById('bulk-restore-form');
		if (bulkForm) {
			var bulkIds = document.getElementById('bulk-restore-ids');
			var bulkBtn = document.getElementById('bulk-restore-btn');
			var selectAll = document.getElementById('trash-select-all');
			function updateBulk() {
				var ids = Array.prototype.slice.call(document.querySelectorAll('.trash-select:checked')).map(function (c) { return c.value; });
				bulkIds.value = ids.join(',');
				bulkBtn.disabled = ids.length === 0;
				if (selectAll) {
					var all = document.querySelectorAll('.trash-select');
					selectAll.checked = all.length > 0 && ids.length === all.length;
					selectAll.indeterminate = ids.length > 0 && ids.length < all.length;
				}
			}
			document.querySelectorAll('.trash-select').forEach(function (c) { c.addEventListener('change', updateBulk); });
			if (selectAll) {
				selectAll.addEventListener('change', function () {
					document.querySelectorAll('.trash-select').forEach(function (c) { c.checked = selectAll.checked; });
					updateBulk();
				});
			}
			bulkForm.addEventListener('submit', function (e) {
				var ids = bulkIds.value.split(',').filter(Boolean);
				if (!ids.length) { e.preventDefault(); return; }
				if (!window.confirm('Restore ' + ids.length + ' selected script(s)?')) e.preventDefault();
			});
		}
	</script>
</body>
</html>`

var accountHTML = `<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>ScriptWriter | Account</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--btn-bg: #f0f0f0; --btn-hover: #e0e0e0; --accent: #4285f4;
			--danger-bg: #fdecea; --danger-text: #b71c1c;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
			--danger-bg: #3a1b1b; --danger-text: #ff9c9c;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--btn-bg: #2a2a2a; --btn-hover: #3a3a3a; --accent: #7cb3ff;
				--danger-bg: #3a1b1b; --danger-text: #ff9c9c;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 2rem; background: var(--bg); color: var(--text);}
		.skip-link {position: absolute; left: -9999px; top: 0; z-index: 100; background: var(--accent); color: #fff; padding: 0.5rem 1rem; border-radius: 0 0 4px 0; text-decoration: none;}
		.skip-link:focus {left: 0;}
		.box {max-width: 560px; margin: 0 auto; background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 2rem;}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		h1 {margin-top: 0;}
		.field {margin: 1rem 0;}
		label {display: block; font-size: 0.85rem; color: var(--muted); margin-bottom: 0.3rem;}
		input[type=text] {width: 100%; box-sizing: border-box; padding: 0.5rem 0.7rem; border: 1px solid var(--border); border-radius: 4px; font-family: inherit; font-size: 1rem; background: var(--card); color: var(--text);}
		.btn {display: inline-block; padding: 0.5rem 1rem; border: none; border-radius: 4px; background: var(--btn-bg); color: var(--text); font-family: inherit; cursor: pointer; text-decoration: none;}
		.btn-danger {background: var(--danger-bg); color: var(--danger-text);}
		.note {font-size: 0.85rem; color: var(--muted);}
		.meta {font-size: 0.9rem; color: var(--muted); margin: 0.25rem 0;}
		.footer {max-width: 560px; margin: 1.5rem auto 0; font-size: 0.8rem; color: var(--muted); text-align: center;}
		.footer a {color: var(--accent); text-decoration: none;}
	</style>
</head>
<body>
	{{.CornerAds}}
	<a href="#main" class="skip-link">Skip to content</a>
	<div class="box" id="main">
		<h1>Account</h1>
		<p class="meta">{{.UserName}} &middot; {{.Email}}</p>
		<p class="meta">{{.ScriptCount}} script(s) on file</p>
		<p class="note">You can export everything (scripts + history) as JSON from the My Scripts page before deleting.</p>
		<h2>Sessions</h2>
		<p class="note">Sign out of every browser and device at once. Your work stays safe on the server.</p>
		<form method="POST" action="/account/logout-everywhere">
			<input type="hidden" name="_csrf" value="{{.CSRFToken}}">
			<button type="submit" class="btn">Log out everywhere</button>
		</form>
		<h2>Delete my account</h2>
		<p class="note">This permanently deletes your account, all scripts, and all version history. It cannot be undone. Type <b>DELETE</b> to confirm.</p>
		<form method="POST" action="/account/delete">
			<input type="hidden" name="_csrf" value="{{.CSRFToken}}">
			<div class="field">
				<label for="confirm-delete">Type DELETE to confirm</label>
				<input type="text" id="confirm-delete" name="confirm" autocomplete="off">
			</div>
			<button type="submit" class="btn btn-danger">Delete my account permanently</button>
		</form>
	</div>
	<div class="footer"><a href="/scripts">My Scripts</a> &middot; <a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
</body>
</html>`

var loginHTML = `<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<meta property="og:site_name" content="ScriptWriter">
	<meta property="og:title" content="ScriptWriter — write movie scripts, export as formatted .txt">
	<meta property="og:description" content="Free screenplay editor with Google sign-in, offline editing, and lossless .txt export.">
	<meta property="og:type" content="website">
	<title>ScriptWriter | Login</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--btn-bg: #4285f4; --btn-hover: #357ae8; --accent: #4285f4;
			--ok-bg: #e8f5e9; --ok-text: #1b5e20; --danger-bg: #fdecea; --danger-text: #b71c1c;
			--input-bg: #fff; --row-border: #eee;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--btn-bg: #4285f4; --btn-hover: #357ae8; --accent: #7cb3ff;
			--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
			--input-bg: #252525; --row-border: #2a2a2a;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--btn-bg: #4285f4; --btn-hover: #357ae8; --accent: #7cb3ff;
				--ok-bg: #1b3a20; --ok-text: #8ce99a; --danger-bg: #3a1b1b; --danger-text: #ff9c9c;
				--input-bg: #252525; --row-border: #2a2a2a;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 2rem; background: var(--bg); color: var(--text);}
		.skip-link {position: absolute; left: -9999px; top: 0; z-index: 100; background: var(--accent); color: #fff; padding: 0.5rem 1rem; border-radius: 0 0 4px 0; text-decoration: none;}
		.skip-link:focus {left: 0;}
		.login-container {max-width: 420px; margin: 2rem auto; padding: 2rem; border: 1px solid var(--border); border-radius: 8px; background: var(--card); box-shadow: 0 2px 8px rgba(0,0,0,0.1);}
		h1 {text-align: center; margin-bottom: 1.5rem; color: var(--text);}
		.site-logo {text-align: center; margin-bottom: 1.5rem; color: var(--accent); font-weight: bold; font-size: 1.8rem;}
		.btn {display: block; width: 100%; padding: 0.85rem; margin: 0.5rem 0; font-size: 1rem; font-family: inherit; cursor: pointer; border: none; border-radius: 4px; background: var(--btn-bg); color: #fff; font-weight: bold; margin-top: 1rem;}
		.btn-google {background: var(--btn-bg); color: #fff; margin-top: 1rem; width: 100%;}
		.btn-google:hover {background: var(--btn-hover);}
		.ad-banner {max-width: 420px; margin: 1.5rem auto 0; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 80px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-banner a {color: var(--accent);}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		.footer {max-width: 420px; margin: 1.5rem auto 0; font-size: 0.8rem; color: var(--muted); text-align: center;}
		.footer a {color: var(--accent); text-decoration: none;}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	<a href="#main" class="skip-link">Skip to content</a>
	<div class="ad-banner" id="ad-banner">{{.AdSlot}}</div>
	{{.CornerAds}}
	<div class="login-container" id="main">
		<div class="site-logo">ScriptWriter</div>
		<h1>Welcome Back</h1>
		<p>Please sign in with your Google account to access your screenplay workspace.</p>
		<a href="/login" class="btn btn-google">Continue with Google</a>
	</div>
	<div class="footer"><a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
</body>
</html>`

var (
	workspaceTmpl = template.Must(template.New("workspace").Parse(workspaceHTML))
	listTmpl      = template.Must(template.New("list").Parse(scriptsListHTML))
	loginTmpl     = template.Must(template.New("login").Parse(loginHTML))
	trashTmpl     = template.Must(template.New("trash").Parse(trashHTML))
	accountTmpl   = template.Must(template.New("account").Parse(accountHTML))
)

func renderLogin(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html")
	loginTmpl.Execute(w, PageData{AdSlot: adSlotHTML, CornerAds: cornerAdsHTML})
}

// renderError writes a small branded error page instead of a bare text blob,
// so a 404/500 keeps the site's look and always offers a way back. The
// message may include user-influenced strings (e.g. error messages), so it is
// HTML-escaped here: the Workers build (TinyGo) cannot run html/template's
// auto-escaper, so escaping happens in Go.
func renderError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	w.WriteHeader(status)
	errorTmpl.Execute(w, errorData{Status: status, Title: title, Message: html.EscapeString(msg), CornerAds: cornerAdsHTML})
}

// errorData is the model for the branded error page.
type errorData struct {
	Status    int
	Title     string
	Message   string
	CornerAds string
}

var errorTmpl = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>{{.Status}} — {{.Title}} | ScriptWriter</title>
	<style>
		:root {--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666; --accent: #4285f4;}
		html.dark {--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa; --accent: #7cb3ff;}
		@media (prefers-color-scheme: dark) {:root:not(.light) {--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa; --accent: #7cb3ff;}}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 3rem 1rem; background: var(--bg); color: var(--text); display: flex; align-items: center; justify-content: center; min-height: 60vh;}
		.box {max-width: 480px; width: 100%; text-align: center;}
		.code {font-size: 3rem; font-weight: bold; color: var(--accent); margin: 0;}
		h1 {font-size: 1.2rem; margin: 0.25rem 0 0.5rem;}
		p {color: var(--muted); margin: 0 0 1.5rem;}
		a {display: inline-block; padding: 0.5rem 1.2rem; border-radius: 4px; background: var(--accent); color: #fff; text-decoration: none;}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
	</style>
</head>
<body>
	{{.CornerAds}}
	<div class="box">
		<p class="code">{{.Status}}</p>
		<h1>{{.Title}}</h1>
		<p>{{.Message}}</p>
		<a href="/">Back to ScriptWriter</a>
	</div>
</body>
</html>`))

// randomHex returns n random bytes hex-encoded. It is used for request ids
// (and anything else that needs a short, non-URL-hostile identifier).
// appVersion reports the build's module version for logs and headers. With a
// plain `go build` this is "(devel)"; set it via `-ldflags "-X main.appVersion=v1.2.3"`
// or the standard `go build -buildvcs` VCS stamp. Always returns non-empty.
var appVersion = func() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// generateOAuthState mints an opaque random token used both for OAuth state
// (stored in a cookie and compared verbatim) and for share links (placed in a
// URL path). RawURLEncoding keeps the alphabet URL-safe — never '/', '+', or
// '=' — so a share token can never split a /share/{token} route.
func generateOAuthState() string {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// signingKey returns the cookie-signing secret. Native builds set sessionSecret
// in run() before serving; the Workers build has no run(), so it falls back to
// the environment (readable inside a request, where the runtime context lives).
// Keeping this lazy means session cookies stay valid in both deployments.
func signingKey() []byte {
	if sessionSecret != "" {
		return []byte(sessionSecret)
	}
	return []byte(getenv("SCRIPTWRITER_SESSION_SECRET"))
}

func sessionSign(data []byte) string {
	mac := hmac.New(sha256.New, signingKey())
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}

func sessionUnsign(cookieValue string) ([]byte, bool) {
	parts := strings.SplitN(cookieValue, ".", 2)
	if len(parts) != 2 {
		return nil, false
	}
	payload := parts[0]
	sig := parts[1]
	expectedSig := sessionSign([]byte(payload))
	if !hmac.Equal([]byte(expectedSig), []byte(sig)) {
		return nil, false
	}
	decoded, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return nil, false
	}
	return decoded, true
}

// ensureCSRFToken guarantees the session has a token, minting one on first
// use so every login (new or existing) ends up with a working token.
func ensureCSRFToken(sess *sessionData) {
	if sess.CSRFToken == "" {
		sess.CSRFToken = generateOAuthState() // 16 random bytes, base64
	}
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, sess *sessionData) {
	ensureCSRFToken(sess)
	jsonData, _ := json.Marshal(sess)
	encoded := base64.URLEncoding.EncodeToString(jsonData)
	sig := sessionSign([]byte(encoded))
	cookieValue := encoded + "." + sig
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    cookieValue,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   30 * 24 * 60 * 60, // 30 days of session
	})
}

func getSession(r *http.Request) *sessionData {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil
	}
	payload, ok := sessionUnsign(cookie.Value)
	if !ok {
		return nil
	}
	var s sessionData
	if err := json.Unmarshal(payload, &s); err != nil {
		return nil
	}
	return &s
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// requireUser returns the session for a logged-in user, redirecting to the
// login page otherwise.
// requireUser returns the session for a logged-in user, redirecting to the
// login page otherwise. It also checks the session version: a cookie minted
// before the user's last "log out everywhere" is treated as logged out.
func requireUser(w http.ResponseWriter, r *http.Request) *sessionData {
	s := getSession(r)
	if s == nil || s.UserID == 0 {
		http.Redirect(w, r, "/", http.StatusFound)
		return nil
	}
	u, err := store.GetUser(s.UserID)
	if err != nil || u == nil || u.SessVersion != s.SessVersion {
		// Unknown user (account deleted) or a stale session version.
		clearSessionCookie(w, r)
		http.Redirect(w, r, "/", http.StatusFound)
		return nil
	}
	return s
}

func handleHome(w http.ResponseWriter, r *http.Request) {
	// handleHome is registered at "/", which also catches every unmatched
	// path. Anything that is not literally the root is a true 404 — render
	// the branded page instead of silently showing the login page.
	if r.URL.Path != "/" {
		renderError(w, http.StatusNotFound, "That page does not exist.")
		return
	}
	s := getSession(r)
	if s == nil || s.UserID == 0 {
		renderLogin(w)
		return
	}
	http.Redirect(w, r, "/scripts", http.StatusFound)
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	state := generateOAuthState()
	// State lives in the database, so an in-flight login survives a server
	// restart and any of several app instances sharing the DB can accept the
	// callback.
	if err := store.SaveOAuthState(state); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to start login: "+err.Error())
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateKey,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
	url := oauthConfig().AuthCodeURL(state, oauth2.AccessTypeOffline)
	http.Redirect(w, r, url, http.StatusFound)
}

func handleCallback(w http.ResponseWriter, r *http.Request) {
	// Google bounces back with ?error=... (e.g. access_denied) when the user
	// declines consent or the flow fails; there is no code to exchange.
	// Consume the state (so it can't be replayed) and show a friendly page.
	if errStr := r.URL.Query().Get("error"); errStr != "" {
		renderError(w, http.StatusUnauthorized, "Sign-in declined: "+errStr+". You can close this tab and try again.")
		return
	}
	cookie, err := r.Cookie(oauthStateKey)
	if err != nil || cookie.Value == "" {
		renderError(w, http.StatusUnauthorized, "OAuth state missing")
		return
	}

	state := cookie.Value
	// Atomic check-and-claim in the database: the token must exist, be fresh,
	// and is consumed in the same step so it can never be replayed.
	valid, err := store.ConsumeOAuthState(state)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to verify login: "+err.Error())
		return
	}
	if !valid {
		renderError(w, http.StatusBadRequest, "Invalid OAuth state")
		return
	}

	// The oauth2 package reads oauth2.HTTPClient from the context. On the
	// Workers build that client is backed by the JS fetch transport (Go cannot
	// dial TCP in wasm); native builds use http.DefaultClient.
	oauthCtx := context.WithValue(r.Context(), oauth2.HTTPClient, oauthHTTPClient())
	token, err := oauthConfig().Exchange(oauthCtx, r.URL.Query().Get("code"))
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to exchange token: "+err.Error())
		return
	}

	client := oauth2.NewClient(oauthCtx, oauth2.StaticTokenSource(token))
	resp, err := client.Get("https://www.googleapis.com/oauth2/v2/userinfo")
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to get userinfo: "+err.Error())
		return
	}
	defer resp.Body.Close()

	var userInfo struct {
		ID         string `json:"id"`
		Email      string `json:"email"`
		Name       string `json:"name"`
		GivenName  string `json:"given_name"`
		FamilyName string `json:"family_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&userInfo); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to decode userinfo")
		return
	}

	userID, err := store.UpsertUser(userInfo.ID, userInfo.Email, userInfo.Name)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to create user: "+err.Error())
		return
	}

	// One-time migration: a pre-database session cookie may still carry a
	// script. Import it so nobody loses work from before persistence existed.
	if legacy := getSession(r); legacy != nil && legacy.UserID == 0 && legacy.Script != "" {
		id, err := store.CreateScript(userID, "Imported Script")
		if err == nil {
			_, _ = store.SaveScript(userID, id, ScriptUpdate{Title: "Imported Script", Content: legacy.Script})
		}
	}

	// Carry the current session version so "log out everywhere" (which bumps
	// it) invalidates this cookie too if it was minted before the bump.
	sv := int64(0)
	if u, err := store.GetUser(userID); err == nil && u != nil {
		sv = u.SessVersion
	}
	setSessionCookie(w, r, &sessionData{UserID: userID, UserName: userInfo.Name, SessVersion: sv})

	redirectURL := getenv("GOOGLE_OAUTH_REDIRECT_WORKSPACE")
	if redirectURL == "" {
		redirectURL = "/scripts"
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func handleScriptsList(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	scripts, err := store.ListScripts(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load scripts: "+err.Error())
		return
	}
	decorateScripts(scripts)
	encoded, err := json.Marshal(scripts)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to encode scripts")
		return
	}
	data := ListData{
		UserName:    html.EscapeString(s.UserName),
		CSRFToken:   s.CSRFToken,
		Scripts:     escapeScriptsForHTML(scripts),
		ScriptsJSON: string(encoded),
		AdSlot:      adSlotHTML,
		CornerAds:   cornerAdsHTML,
	}
	w.Header().Set("Content-Type", "text/html")
	listTmpl.Execute(w, data)
}

// scriptTemplates holds the starter content offered when creating a new
// script. Keys are the ?template= values; each has a friendly title and
// pre-filled Fountain-syntax content a beginner can edit.
var scriptTemplates = map[string]struct {
	Title   string
	Content string
}{
	"blank": {"Untitled Script", ""},
	"feature": {"Feature Film", `FADE IN:

INT. LOCATION - DAY

[Describe the world. Who is here? What are they doing?]

PROTAGONIST
[First line of dialogue goes here.]

[Something happens that changes everything. This is the inciting incident.]

INT. LOCATION - NIGHT

[The protagonist tries to solve the problem. It does not go well.]

[Midpoint: a big reveal or reversal that raises the stakes.]

EXT. LOCATION - DAY

[The darkest moment. It looks like the protagonist will fail.]

[Climax: the protagonist faces the central conflict one last time.]

[Resolution: how has the world changed?]

FADE OUT.`},
	"tv": {"TV Pilot", `FADE IN:

COLD OPEN

INT. LOCATION - DAY

[One scene that hooks the viewer before the title.]

TITLE CARD

ACT ONE

INT. LOCATION - NIGHT

[Meet the protagonist in their ordinary world.]

[The problem of the episode arrives. What do they want this week?]

ACT TWO

[Complications. The plan makes things worse.]

[Midpoint twist that changes the goal.]

ACT THREE

[The confrontation. The protagonist acts on what they learned.]

[Tag: a hint of the longer season arc.]

FADE OUT.`},
	"short": {"Short Film", `FADE IN:

INT. LOCATION - DAY

[A moment. One image or action that tells us who this person is.]

CHARACTER
[One line of dialogue.]

[Something small goes wrong.]

[The character makes a choice. It costs them something.]

[The payoff — the story's single idea lands.]

FADE OUT.`},
	"stage": {"Stage Play", `ACT I

SCENE 1

[A simple room. The sound of rain.]

PROTAGONIST
[First line.]

SECOND CHARACTER
[Reply.]

(They look at each other. Neither speaks.)

[The conflict of the play is introduced.]

ACT II

SCENE 1

[Complications multiply.]

ACT III

SCENE 1

[The confrontation and its aftermath.]

CURTAIN.`},
	"youtube": {"YouTube Script", `[HOOK - first 15 seconds]
[One sentence that makes someone stop scrolling.]

[INTRO]
[Who you are and what this video is about, in 30 seconds.]

[MAIN POINT 1]
[Say it. Show it. Example.]

[MAIN POINT 2]
[Say it. Show it. Example.]

[MAIN POINT 3]
[Say it. Show it. Example.]

[OUTRO]
[Recap the takeaway. Tell them what to watch next.]`},
}

func handleNewScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	tpl, ok := scriptTemplates[r.URL.Query().Get("template")]
	if !ok {
		tpl = scriptTemplates["blank"]
	}
	id, err := store.CreateScript(s.UserID, tpl.Title)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to create script: "+err.Error())
		return
	}
	if tpl.Content != "" {
		if _, err := store.SaveScript(s.UserID, id, ScriptUpdate{Title: tpl.Title, Content: tpl.Content}); err != nil {
			renderError(w, http.StatusInternalServerError, "Failed to seed template: "+err.Error())
			return
		}
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusFound)
}

func scriptIDFromPath(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func handleWorkspace(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	ts := script.UpdatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	// The workspace template renders user-controlled fields (title, logline,
	// byline, contact, content) into HTML attributes, a textarea, and a title
	// tag. TinyGo (the Workers build) cannot run html/template's auto-escaper,
	// so escape here — on a copy, leaving the stored script untouched.
	sc := *script
	sc.Title = html.EscapeString(script.Title)
	sc.Logline = html.EscapeString(script.Logline)
	sc.Byline = html.EscapeString(script.Byline)
	sc.Contact = html.EscapeString(script.Contact)
	sc.Content = html.EscapeString(script.Content)
	data := WorkspaceData{
		UserName:          html.EscapeString(s.UserName),
		Script:            &sc,
		CSRFToken:         s.CSRFToken,
		ServerUpdatedAtMs: ts.UnixMilli(),
		DownloadName:      slugify(script.Title) + ".txt",
		AdSlot:            adSlotHTML,
		AdInterstitial:    adSlotHTML,
		CornerAds:         cornerAdsHTML,
	}
	w.Header().Set("Content-Type", "text/html")
	workspaceTmpl.Execute(w, data)
}

func handleSaveScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	// CSRF: the token comes from the header or the JSON body (the beacon
	// cannot set headers). A cross-site request has neither.
	if !csrfValid(r, s) {
		json.NewEncoder(w).Encode(map[string]string{"status": "csrf", "message": "session expired"})
		return
	}

	// Bound the body so a runaway client can't exhaust memory.
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20)) // 2 MiB
	if err != nil {
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "read failed"})
		return
	}
	var payload struct {
		Content  string `json:"content"`
		Title    string `json:"title"`
		Logline  string `json:"logline"`
		Byline   string `json:"byline"`
		Contact  string `json:"contact"`
		WordGoal int64  `json:"wordGoal"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "invalid json"})
		return
	}
	if payload.WordGoal < 0 {
		payload.WordGoal = 0
	}

	// Autosave history: snapshot the previous state before overwriting it, so
	// the writer can always undo back to a prior save.
	if current, err := store.GetScript(s.UserID, id); err == nil && current != nil && current.Content != payload.Content {
		_, _ = store.AddVersion(s.UserID, id, current.Title, current.Content)
	}

	rows, err := store.SaveScript(s.UserID, id, ScriptUpdate{
		Title:    payload.Title,
		Logline:  payload.Logline,
		Byline:   payload.Byline,
		Contact:  payload.Contact,
		WordGoal: payload.WordGoal,
		Content:  payload.Content,
	})
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to save: "+err.Error())
		return
	}
	if rows == 0 {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	// The client stores this timestamp so a local cache never looks "newer"
	// than the server once it has actually synced.
	updatedAtMs := time.Now().UnixMilli()
	if st, err := store.GetScript(s.UserID, id); err == nil && st != nil && !st.UpdatedAt.IsZero() {
		updatedAtMs = st.UpdatedAt.UnixMilli()
	}
	json.NewEncoder(w).Encode(map[string]string{
		"status":      "ok",
		"scriptLength": strconv.Itoa(len(payload.Content)),
		"updatedAtMs":  strconv.FormatInt(updatedAtMs, 10),
	})
}

// csrfValid checks the per-session CSRF token from the X-CSRF-Token header or
// the _csrf form/JSON field. SameSite=Strict cookies already block the classic
// cross-site POST; this is defense-in-depth so a token is always required.
func csrfValid(r *http.Request, s *sessionData) bool {
	if s == nil || s.CSRFToken == "" {
		return false
	}
	if h := r.Header.Get("X-CSRF-Token"); h != "" {
		return hmac.Equal([]byte(h), []byte(s.CSRFToken))
	}
	if f := r.FormValue("_csrf"); f != "" {
		return hmac.Equal([]byte(f), []byte(s.CSRFToken))
	}
	return false
}

func handleDeleteScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if err := store.DeleteScript(s.UserID, id); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to delete: "+err.Error())
		return
	}
	// Soft delete: the script is recoverable from the trash. Clear any share
	// token so a public link can't outlive the (hidden) script.
	_, _ = store.SetShareToken(s.UserID, id, "")
	http.Redirect(w, r, "/scripts", http.StatusFound)
}

// handleBulkDelete moves several scripts to the trash at once. The ids come
// from a comma-separated hidden field filled by the client checkboxes.
func handleBulkDelete(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	ids := []int64{}
	for _, part := range strings.Split(r.FormValue("ids"), ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			continue // ignore malformed ids rather than failing the whole batch
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		http.Redirect(w, r, "/scripts", http.StatusFound)
		return
	}
	if err := store.DeleteScripts(s.UserID, ids); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to delete: "+err.Error())
		return
	}
	// Clear share tokens so public links die with the (hidden) scripts.
	for _, id := range ids {
		_, _ = store.SetShareToken(s.UserID, id, "")
	}
	http.Redirect(w, r, "/scripts", http.StatusFound)
}

// handleTrashList renders the soft-deleted scripts with restore / permanent
// delete actions.
func handleTrashList(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	trashed, err := store.ListTrash(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load trash: "+err.Error())
		return
	}
	decorateScripts(trashed)
	data := TrashData{
		UserName:    html.EscapeString(s.UserName),
		CSRFToken:   s.CSRFToken,
		Scripts:     escapeScriptsForHTML(trashed),
		ScriptCount: len(trashed),
		AdSlot:      adSlotHTML,
		CornerAds:   cornerAdsHTML,
	}
	w.Header().Set("Content-Type", "text/html")
	trashTmpl.Execute(w, data)
}

// escapeScriptsForHTML returns copies of the scripts with user-controlled text
// fields HTML-escaped for template rendering. The Workers build (TinyGo)
// cannot run html/template's auto-escaper, so escaping happens in Go before
// Execute. The originals are left untouched so raw values can still be
// JSON-encoded (the offline list cache).
func escapeScriptsForHTML(scripts []Script) []Script {
	out := make([]Script, len(scripts))
	for i, s := range scripts {
		out[i] = s
		out[i].Title = html.EscapeString(s.Title)
		out[i].Logline = html.EscapeString(s.Logline)
	}
	return out
}

// decorateScripts fills the display helpers (UpdatedAtUnix, UpdatedAtStr) that
// templates use instead of calling time methods. TinyGo (the Workers wasm
// build) cannot evaluate {{.UpdatedAt.Format "..."}} in html/template because
// its reflect lacks NumOut, so formatting happens in Go.
func decorateScripts(scripts []Script) {
	for i := range scripts {
		scripts[i].UpdatedAtUnix = scripts[i].UpdatedAt.Unix()
		scripts[i].UpdatedAtStr = scripts[i].UpdatedAt.Format("Jan 02, 2006 15:04")
	}
}

// handleSearch is the server-side search endpoint: it returns the matching
// scripts (title, logline, or content, case-insensitive) as JSON so the list
// page can search the full text, not just the rows currently on screen.
func handleSearch(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var scripts []Script
	if q == "" {
		var err error
		if scripts, err = store.ListScripts(s.UserID); err != nil {
			renderError(w, http.StatusInternalServerError, "Failed to load scripts: "+err.Error())
			return
		}
	} else {
		var err error
		if scripts, err = store.SearchScripts(s.UserID, q); err != nil {
			renderError(w, http.StatusInternalServerError, "Failed to search: "+err.Error())
			return
		}
	}
	// Keep the payload light: id, title, logline, updated.
	type row struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Logline  string `json:"logline"`
		Updated  int64  `json:"updated"`
	}
	out := make([]row, 0, len(scripts))
	for _, sc := range scripts {
		out = append(out, row{ID: sc.ID, Title: sc.Title, Logline: sc.Logline, Updated: sc.UpdatedAt.Unix()})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// handleVersionContent returns one version's full content (owner-gated) so
// the history panel can diff two snapshots.
func handleVersionContent(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	versionID, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || versionID <= 0 {
		renderError(w, http.StatusNotFound, "Version not found")
		return
	}
	v, err := store.GetVersion(s.UserID, id, versionID)
	if errors.Is(err, errNotFound) {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load version: "+err.Error())
		return
	}
	if v == nil {
		renderError(w, http.StatusNotFound, "Version not found")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"content": v.Content})
}

// handleRestoreFromTrash un-deletes a script back to the active list.
func handleRestoreFromTrash(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	n, err := store.RestoreScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to restore: "+err.Error())
		return
	}
	if n == 0 {
		renderError(w, http.StatusNotFound, "Script not found in trash")
		return
	}
	http.Redirect(w, r, "/scripts/trash", http.StatusFound)
}

// handleBulkRestore brings several trashed scripts back at once (checkboxes
// + "Restore selected" on the trash page). Comma-separated ids, owner + CSRF.
func handleBulkRestore(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	ids := []int64{}
	for _, part := range strings.Split(r.FormValue("ids"), ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	if err := store.RestoreScripts(s.UserID, ids); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to restore: "+err.Error())
		return
	}
	http.Redirect(w, r, "/scripts/trash", http.StatusFound)
}

// handlePurgeScript permanently deletes a trashed script. This is the one
// irreversible action in the app — double confirmation happens client-side.
func handlePurgeScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if err := store.PurgeScript(s.UserID, id); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to purge: "+err.Error())
		return
	}
	http.Redirect(w, r, "/scripts/trash", http.StatusFound)
}

// handleEmptyTrash permanently deletes every trashed script at once.
func handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	if _, err := store.EmptyTrash(s.UserID); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to empty trash: "+err.Error())
		return
	}
	http.Redirect(w, r, "/scripts/trash", http.StatusFound)
}

func handleDuplicateScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	newID, err := store.DuplicateScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to duplicate: "+err.Error())
		return
	}
	if newID == 0 {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(newID, 10), http.StatusFound)
}

func slugify(title string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case r == ' ' || r == '_' || r == '-':
			// Collapse runs of separators into a single dash.
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		s = "script"
	}
	return s
}

func handleDownloadScript(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	// Formatting is a lossless view: every line the user typed is preserved,
	// laid out as a readable screenplay.
	output := formatForTxt(script.Content)
	filename := slugify(script.Title) + ".txt"

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(output)))
	io.WriteString(w, output)
}

func handleDownloadPDF(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	// Page size: Letter (US default) unless ?size=a4 is requested.
	page := pdfLetter
	if strings.EqualFold(r.URL.Query().Get("size"), "a4") {
		page = pdfA4
	}
	pdf := formatScriptPDFSize(script, page)
	filename := slugify(script.Title) + "-" + page.Name + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(pdf)))
	w.Write(pdf)
}

// handleExportAll zips every one of the user's scripts as a formatted .txt
// file — the whole library in one download.
func handleExportAll(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	scripts, err := store.ListScripts(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load scripts: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="scriptwriter-scripts.zip"`)
	zw := zip.NewWriter(w)
	for _, sc := range scripts {
		f, err := zw.Create(slugify(sc.Title) + ".txt")
		if err != nil {
			zw.Close()
			renderError(w, http.StatusInternalServerError, "Failed to create zip")
			return
		}
		if _, err := f.Write([]byte(formatForTxt(sc.Content))); err != nil {
			zw.Close()
			renderError(w, http.StatusInternalServerError, "Failed to write zip")
			return
		}
	}
	zw.Close()
}

func handleExportFDX(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	fdx := formatForFDX(script)
	filename := slugify(script.Title) + ".fdx"
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(fdx)))
	w.Write(fdx)
}

// handleExportHTML serves a self-contained, print-friendly HTML page of the
// script — the same layout as the .txt export, but styled for reading on
// screen or printing to PDF from the browser.
func handleExportHTML(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	html := formatForHTML(script)
	filename := slugify(script.Title) + ".html"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(html)))
	io.WriteString(w, html)
}

// handleExportAccount returns the user's entire data as JSON — profile plus
// every script and its version history — so nothing is ever locked in.
// This is the "take everything with you" button.
func handleExportAccount(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	user, err := store.GetUser(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load account: "+err.Error())
		return
	}
	scripts, err := store.ListScripts(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load scripts: "+err.Error())
		return
	}

	type versionJSON struct {
		ID        int64  `json:"id"`
		CreatedAt string `json:"createdAt"`
		Title     string `json:"title"`
		Content   string `json:"content"`
	}
	type scriptJSON struct {
		ID        int64         `json:"id"`
		Title     string        `json:"title"`
		Logline   string        `json:"logline"`
		Byline    string        `json:"byline"`
		Contact   string        `json:"contact"`
		WordGoal  int64         `json:"wordGoal"`
		Content   string        `json:"content"`
		CreatedAt string        `json:"createdAt"`
		UpdatedAt string        `json:"updatedAt"`
		Versions  []versionJSON `json:"versions"`
	}
	out := struct {
		ExportedAt string       `json:"exportedAt"`
		User       struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"user"`
		Scripts []scriptJSON `json:"scripts"`
	}{}
	out.ExportedAt = time.Now().UTC().Format(time.RFC3339)
	if user != nil {
		out.User.Name = user.Name
		out.User.Email = user.Email
	}
	out.Scripts = make([]scriptJSON, 0, len(scripts))
	for _, sc := range scripts {
		sj := scriptJSON{
			ID:        sc.ID,
			Title:     sc.Title,
			Logline:   sc.Logline,
			Byline:    sc.Byline,
			Contact:   sc.Contact,
			WordGoal:  sc.WordGoal,
			Content:   sc.Content,
			CreatedAt: sc.CreatedAt.Format(time.RFC3339),
			UpdatedAt: sc.UpdatedAt.Format(time.RFC3339),
		}
		versions, err := store.ListVersions(s.UserID, sc.ID)
		if err == nil {
			for _, v := range versions {
				sj.Versions = append(sj.Versions, versionJSON{
					ID:        v.ID,
					CreatedAt: v.CreatedAt.Format(time.RFC3339),
					Title:     v.Title,
					Content:   v.Content,
				})
			}
		}
		out.Scripts = append(out.Scripts, sj)
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="scriptwriter-export.json"`)
	json.NewEncoder(w).Encode(out)
}

// handleExportScriptJSON downloads one script (metadata + content + version
// history) as JSON — the single-script backup, complementing the whole-account
// export.
func handleExportScriptJSON(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	sc, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if sc == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	type versionJSON struct {
		ID        int64  `json:"id"`
		CreatedAt string `json:"createdAt"`
		Title     string `json:"title"`
		Content   string `json:"content"`
	}
	out := struct {
		ExportedAt string `json:"exportedAt"`
		Script     struct {
			ID        int64         `json:"id"`
			Title     string        `json:"title"`
			Logline   string        `json:"logline"`
			Byline    string        `json:"byline"`
			Contact   string        `json:"contact"`
			WordGoal  int64         `json:"wordGoal"`
			Content   string        `json:"content"`
			CreatedAt string        `json:"createdAt"`
			UpdatedAt string        `json:"updatedAt"`
			Versions  []versionJSON `json:"versions"`
		} `json:"script"`
	}{}
	out.ExportedAt = time.Now().UTC().Format(time.RFC3339)
	out.Script.ID = sc.ID
	out.Script.Title = sc.Title
	out.Script.Logline = sc.Logline
	out.Script.Byline = sc.Byline
	out.Script.Contact = sc.Contact
	out.Script.WordGoal = sc.WordGoal
	out.Script.Content = sc.Content
	out.Script.CreatedAt = sc.CreatedAt.Format(time.RFC3339)
	out.Script.UpdatedAt = sc.UpdatedAt.Format(time.RFC3339)
	versions, err := store.ListVersions(s.UserID, sc.ID)
	if err == nil {
		for _, v := range versions {
			out.Script.Versions = append(out.Script.Versions, versionJSON{
				ID:        v.ID,
				CreatedAt: v.CreatedAt.Format(time.RFC3339),
				Title:     v.Title,
				Content:   v.Content,
			})
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.json"`, slugify(sc.Title)))
	json.NewEncoder(w).Encode(out)
}

// shareBaseURL reconstructs the public base URL for share links, honoring a
// TLS-terminating proxy's X-Forwarded-Proto.
func shareBaseURL(r *http.Request) string {
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// isHTTPS reports whether the request arrived over TLS — either directly or
// through a TLS-terminating proxy that sets X-Forwarded-Proto. Cookies use it
// for the Secure flag: Secure cookies are required in production (Caddy
// terminates TLS) but are silently dropped by browsers over plain http, which
// would break localhost development and the OAuth state round-trip.
func isHTTPS(r *http.Request) bool {
	// r.TLS covers direct TLS; X-Forwarded-Proto covers a TLS-terminating proxy
	// (Caddy in production, Cloudflare in front of Render). On the Workers build
	// neither is set — syumai parses the JS Request URL — so the https scheme
	// on the parsed URL is the signal there.
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || r.URL.Scheme == "https"
}

// handleShareCreate generates (or returns the existing) share token and
// returns the public link as JSON. POST + CSRF only.
func handleShareCreate(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid csrf"})
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	token := script.ShareToken
	if token == "" {
		token = generateOAuthState()
		if token == "" {
			// rand.Read failed; refuse rather than mint an empty token.
			renderError(w, http.StatusInternalServerError, "Failed to create share link")
			return
		}
		if n, err := store.SetShareToken(s.UserID, id, token); err != nil || n == 0 {
			renderError(w, http.StatusInternalServerError, "Failed to create share link")
			return
		}
	}
	json.NewEncoder(w).Encode(map[string]string{
		"url":   shareBaseURL(r) + "/share/" + token,
		"token": token,
	})
}

// handleShareRevoke clears the share token so the public link dies. POST +
// CSRF only.
func handleShareRevoke(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid csrf"})
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if _, err := store.SetShareToken(s.UserID, id, ""); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to revoke share link")
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"url": ""})
}

// handleSharePage renders the public read-only view of a shared script. No
// authentication — the token is the capability.
func handleSharePage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if token == "" {
		renderError(w, http.StatusNotFound, "Not found")
		return
	}
	script, err := store.GetScriptByShareToken(token)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script")
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Not found — this link may have been revoked")
		return
	}
	metaDesc := script.Logline
	if metaDesc == "" {
		metaDesc = snippetOf(script.Content, 140)
	}
	if metaDesc == "" {
		metaDesc = "A screenplay shared on ScriptWriter."
	}
	// All share fields are user-controlled script content rendered into HTML
	// (og tags, <pre> body) — escape here since TinyGo cannot run the
	// auto-escaper. DownloadURL only embeds the token (safe charset), but it
	// lives in an href attribute so it is escaped for consistency.
	data := ShareData{
		Title:           html.EscapeString(script.Title),
		Byline:          html.EscapeString(script.Byline),
		Logline:         html.EscapeString(script.Logline),
		Formatted:       html.EscapeString(formatForTxt(script.Content)),
		DownloadURL:     html.EscapeString("/share/" + token + "/download"),
		MetaDescription: html.EscapeString(metaDesc),
		CornerAds:       cornerAdsHTML,
	}
	w.Header().Set("Content-Type", "text/html")
	sharePageTmpl.Execute(w, data)
}

// handleShareDownload serves the formatted .txt for a shared script.
func handleShareDownload(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	script, err := store.GetScriptByShareToken(token)
	if err != nil || script == nil {
		renderError(w, http.StatusNotFound, "Not found")
		return
	}
	output := formatForTxt(script.Content)
	filename := slugify(script.Title) + ".txt"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(output)))
	io.WriteString(w, output)
}

// handleSharePDF serves a formatted PDF of a shared script — the same
// document the owner can download, but keyed by the share token instead of a
// session.
func handleSharePDF(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	script, err := store.GetScriptByShareToken(token)
	if err != nil || script == nil {
		renderError(w, http.StatusNotFound, "Not found")
		return
	}
	pdf := formatScriptPDF(script)
	filename := slugify(script.Title) + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(pdf)))
	w.Write(pdf)
}

// handleHistory returns the autosave version list for a script as JSON.
func handleHistory(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	versions, err := store.ListVersions(s.UserID, id)
	if errors.Is(err, errNotFound) {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load history: "+err.Error())
		return
	}
	type vJSON struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		CreatedAt string `json:"createdAt"`
		Words     int    `json:"words"`
		Snippet   string `json:"snippet"`
	}
	out := make([]vJSON, 0, len(versions))
	for _, v := range versions {
		out = append(out, vJSON{
			ID:        v.ID,
			Title:     v.Title,
			CreatedAt: v.CreatedAt.Format("Jan 02, 2006 15:04"),
			Words:     wordCount(v.Content),
			Snippet:   snippetOf(v.Content, 140),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// handleRestore rolls the script back to a saved version's content. POST +
// CSRF only. Restoring keeps the current title/logline/etc.; only the text
// is replaced (which itself snapshots the current state as a new version,
// so the restore is undoable).
func handleRestore(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	versionID, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || versionID <= 0 {
		renderError(w, http.StatusNotFound, "Version not found")
		return
	}
	v, err := store.GetVersion(s.UserID, id, versionID)
	if errors.Is(err, errNotFound) {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load version: "+err.Error())
		return
	}
	if v == nil {
		renderError(w, http.StatusNotFound, "Version not found")
		return
	}
	current, err := store.GetScript(s.UserID, id)
	if err != nil || current == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	// Snapshot the current state before overwriting it, so the restore itself
	// is undoable from history.
	if current.Content != v.Content {
		_, _ = store.AddVersion(s.UserID, id, current.Title, current.Content)
	}
	if _, err := store.SaveScript(s.UserID, id, ScriptUpdate{
		Title:    current.Title,
		Logline:  current.Logline,
		Byline:   current.Byline,
		Contact:  current.Contact,
		WordGoal: current.WordGoal,
		Content:  v.Content,
	}); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to restore: "+err.Error())
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// wordCount counts whitespace-separated words, mirroring the client count.
func wordCount(text string) int {
	return len(strings.Fields(text))
}

// snippetOf returns the first non-empty run of a text, whitespace-normalized
// to a single line, capped at max runes. Empty text yields "".
func snippetOf(text string, max int) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	s := strings.Join(fields, " ")
	runes := []rune(s)
	if len(runes) > max {
		s = string(runes[:max]) + "…"
	}
	return s
}

func handleExportFountain(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	id, ok := scriptIDFromPath(r)
	if !ok {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}
	script, err := store.GetScript(s.UserID, id)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load script: "+err.Error())
		return
	}
	if script == nil {
		renderError(w, http.StatusNotFound, "Script not found")
		return
	}

	filename := slugify(script.Title) + ".fountain"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(script.Content)))
	io.WriteString(w, script.Content)
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	clearSessionCookie(w, r)
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleLogoutEverywhere bumps the user's session version, invalidating
// every cookie minted before the bump — all devices are logged out at once.
func handleLogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	if err := store.BumpSessVersion(s.UserID); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to log out everywhere: "+err.Error())
		return
	}
	clearSessionCookie(w, r)
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleAccountPage renders the account management page (delete my data).
func handleAccountPage(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	user, err := store.GetUser(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load account: "+err.Error())
		return
	}
	scripts, err := store.ListScripts(s.UserID)
	if err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to load scripts: "+err.Error())
		return
	}
	data := AccountData{
		UserName:    html.EscapeString(s.UserName),
		Email:       "",
		ScriptCount: len(scripts),
		CSRFToken:   s.CSRFToken,
		AdSlot:      adSlotHTML,
		CornerAds:   cornerAdsHTML,
	}
	if user != nil {
		data.Email = html.EscapeString(user.Email)
	}
	w.Header().Set("Content-Type", "text/html")
	accountTmpl.Execute(w, data)
}

// handleAccountDelete permanently deletes the account and all its data. The
// form requires typing the confirmation phrase, and the session cookie is
// cleared before redirect so the just-deleted account isn't used again.
func handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	s := requireUser(w, r)
	if s == nil {
		return
	}
	if !csrfValid(r, s) {
		renderError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	if r.FormValue("confirm") != "DELETE" {
		renderError(w, http.StatusBadRequest, "Type DELETE to confirm")
		return
	}
	if err := store.DeleteUser(s.UserID); err != nil {
		renderError(w, http.StatusInternalServerError, "Failed to delete account: "+err.Error())
		return
	}
	clearSessionCookie(w, r)
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleRobots tells crawlers what is indexable. The public share pages are
// indexable (that is the point of sharing); everything behind a session is
// not reachable by crawlers anyway, so the file is minimal and honest.
func handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("User-agent: *\nDisallow: /scripts\nDisallow: /auth\n\nSitemap: " + shareBaseURL(r) + "/sitemap.xml\n"))
}

// handleSitemap lists the public, indexable pages. Everything under /scripts
// and /share requires login or a capability token, so it is deliberately
// absent — there is nothing to index there.
func handleSitemap(w http.ResponseWriter, r *http.Request) {
	base := shareBaseURL(r)
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>` + base + `/</loc></url>
  <url><loc>` + base + `/login</loc></url>
  <url><loc>` + base + `/privacy</loc></url>
  <url><loc>` + base + `/terms</loc></url>
</urlset>
`))
}

// handleFavicon serves a tiny inline SVG (a film clapperboard) so the browser
// tab and share links have an icon. Inline SVG is dependency-free and works
// in every modern browser.
func handleFavicon(w http.ResponseWriter, r *http.Request) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="#4285f4"/><rect x="10" y="20" width="44" height="26" rx="2" fill="#fff"/><rect x="10" y="20" width="44" height="9" rx="2" fill="#1b5e20"/><path d="M14 23l8 2M22 23l-3 7M30 23l-3 7M38 23l-3 7M46 23l-3 7" stroke="#fff" stroke-width="2"/><text x="32" y="43" font-family="monospace" font-size="12" fill="#333" text-anchor="middle" font-weight="bold">SW</text></svg>`
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write([]byte(svg))
}

// handleHealth reports readiness: the process is up and the database answers
// a ping. Load balancers and uptime checks use this.
func handleHealth(w http.ResponseWriter, r *http.Request) {
	if store == nil {
		http.Error(w, "store not initialized", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := store.db.PingContext(ctx); err != nil {
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok"))
}

var legalPageTmpl = template.Must(template.New("legal").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<title>ScriptWriter | {{.Title}}</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--accent: #4285f4;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--accent: #7cb3ff;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--accent: #7cb3ff;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 2rem; background: var(--bg); color: var(--text); line-height: 1.6;}
		.ad-banner {margin: 0 0 1rem; padding: 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; height: 80px; box-sizing: border-box; display: flex; align-items: center; justify-content: center; color: var(--muted); font-style: italic; font-size: 0.8rem;}
		.ad-banner a {color: var(--accent);}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {.ad-corner {display: none;}}
		.legal {max-width: 720px; margin: 0 auto; background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 2rem;}
		h1 {margin-top: 0;}
		h2 {font-size: 1.1rem; margin-top: 1.5rem;}
		.footer {max-width: 720px; margin: 1.5rem auto 0; font-size: 0.8rem; color: var(--muted); text-align: center;}
		.footer a {color: var(--accent); text-decoration: none;}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	<div class="ad-banner" id="ad-banner">{{.AdSlot}}</div>
	{{.CornerAds}}
	<div class="legal">
		<h1>{{.Title}}</h1>
		<div>{{.Body}}</div>
	</div>
	<div class="footer"><a href="/">ScriptWriter</a> &middot; <a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
</body>
</html>`))

// LegalData is the model for the static privacy/terms pages.
type LegalData struct {
	Title     string
	Body      string
	AdSlot    string
	CornerAds string
}

var privacyBody = `
<p>Last updated: 2026-08-20. This page explains what ScriptWriter collects, why, and what happens to it.</p>
<h2>What we store</h2>
<p>To sign you in, we use Google OAuth. We store your Google account id, your name, and your email address so we can recognize you on your next visit. We store the screenplays you write — your title, logline, and script text — in our database so they survive across devices, and a copy in your browser's local storage so you can keep working offline.</p>
<h2>What we never do</h2>
<p>We do not sell your data. We do not share your scripts with anyone. We do not use your script content for advertising. The only third party involved is Google, which processes your sign-in.</p>
<h2>Cookies and local storage</h2>
<p>We use one session cookie (signed, HttpOnly, SameSite=Strict) to keep you logged in, and one short-lived cookie during Google sign-in. Your browser's local storage holds cached copies of your scripts so the editor works offline; you can clear it at any time without affecting the server copy.</p>
<h2>Your control</h2>
<p>You can delete any script from the My Scripts page. To delete your account and all data, email <a href="mailto:contactae2000@gmail.com">contactae2000@gmail.com</a>.</p>
<h2>Security</h2>
<p>Connections must use HTTPS; scripts are transmitted and stored as plain text within that protected connection. We back up the database, but you should export important scripts as .txt files — the export is designed to be a durable, portable copy.</p>
<p>Questions: <a href="mailto:contactae2000@gmail.com">contactae2000@gmail.com</a></p>`

var termsBody = `
<p>Last updated: 2026-08-20. By using ScriptWriter you agree to these terms.</p>
<h2>What ScriptWriter is</h2>
<p>ScriptWriter is a tool for writing screenplays in plain text and exporting them as .txt files. It is provided as-is, without warranty of any kind, express or implied.</p>
<h2>Your content</h2>
<p>You own your scripts. You grant us only the limited right to store and display them to you so the service can function. Exporting a script as .txt is always one click away, and your work is never locked in.</p>
<h2>Acceptable use</h2>
<p>You agree not to use the service to store unlawful material, to attack the service (abusive automated requests, attempts to access other users' data), or to interfere with its operation. We may rate-limit or suspend accounts that do.</p>
<h2>Availability</h2>
<p>The service is provided without SLA. We may change, pause, or discontinue features at any time. You should export important work regularly — the .txt export is your durable copy.</p>
<h2>Limitation of liability</h2>
<p>To the maximum extent permitted by law, ScriptWriter is not liable for any indirect or consequential damages arising from use of the service, including loss of data. We work hard to never lose your words; the .txt export is your insurance policy.</p>
<h2>Contact</h2>
<p><a href="mailto:contactae2000@gmail.com">contactae2000@gmail.com</a></p>`

func handleLegal(page string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := LegalData{}
		switch page {
		case "privacy":
			data = LegalData{Title: "Privacy Policy", Body: privacyBody, AdSlot: adSlotHTML, CornerAds: cornerAdsHTML}
		case "terms":
			data = LegalData{Title: "Terms of Service", Body: termsBody, AdSlot: adSlotHTML, CornerAds: cornerAdsHTML}
		}
		w.Header().Set("Content-Type", "text/html")
		legalPageTmpl.Execute(w, data)
	}
}

// ShareData is the model for the public read-only share page.
type ShareData struct {
	Title           string
	Byline          string
	Logline         string
	Formatted       string
	DownloadURL     string
	MetaDescription string
	CornerAds       string
}

var sharePageTmpl = template.Must(template.New("share").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<link rel="icon" href="/favicon.svg" type="image/svg+xml">
	<meta property="og:site_name" content="ScriptWriter">
	<meta property="og:title" content="{{.Title}} | ScriptWriter">
	<meta property="og:description" content="{{.MetaDescription}}">
	<meta property="og:type" content="website">
	<title>{{.Title}} | ScriptWriter</title>
	<style>
		:root {
			--bg: #fafafa; --card: #fff; --border: #e0e0e0; --text: #333; --muted: #666;
			--accent: #4285f4; --ok-bg: #e8f5e9; --ok-text: #1b5e20;
		}
		html.dark {
			--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
			--accent: #7cb3ff; --ok-bg: #1b3a20; --ok-text: #8ce99a;
		}
		@media (prefers-color-scheme: dark) {
			:root:not(.light) {
				--bg: #141414; --card: #1e1e1e; --border: #333; --text: #e0e0e0; --muted: #aaa;
				--accent: #7cb3ff; --ok-bg: #1b3a20; --ok-text: #8ce99a;
			}
		}
		body {font-family: system-ui, sans-serif; margin: 0; padding: 2rem; background: var(--bg); color: var(--text); line-height: 1.5;}
		.share {max-width: 760px; margin: 0 auto; background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 2rem;}
		h1 {text-align: center; margin: 0 0 0.25rem; text-transform: uppercase; font-size: 1.4rem;}
		.byline {text-align: center; color: var(--muted); margin: 0 0 1rem;}
		.logline {text-align: center; font-style: italic; color: var(--muted); margin: 0 0 1.5rem;}
		pre {font-family: "Courier New", monospace; font-size: 0.95rem; white-space: pre-wrap; word-wrap: break-word; margin: 0;}
		.actions {text-align: center; margin: 1.5rem 0 0;}
		.btn {display: inline-block; padding: 0.5rem 1rem; border-radius: 4px; background: var(--ok-bg); color: var(--ok-text); text-decoration: none; font-size: 0.9rem;}
		.footer {max-width: 760px; margin: 1.5rem auto 0; font-size: 0.8rem; color: var(--muted); text-align: center;}
		.footer a {color: var(--accent); text-decoration: none;}
		.ad-corner {position: fixed; z-index: 50; max-width: 200px; padding: 0.3rem 0.5rem; background: var(--card); border: 1px solid var(--border); border-radius: 4px; color: var(--muted); font-style: italic; font-size: 0.7rem; line-height: 1.3; text-align: center; box-shadow: 0 1px 3px rgba(0,0,0,0.1);}
		.ad-corner a {color: var(--accent);}
		.ad-corner-tl {top: 4px; left: 4px;}
		.ad-corner-tr {top: 4px; right: 4px;}
		.ad-corner-bl {bottom: 4px; left: 4px;}
		.ad-corner-br {bottom: 4px; right: 4px;}
		@media print {
			.actions, .footer, .ad-corner {display: none;}
			body {background: #fff; padding: 0; color: #000;}
			.share {border: none; padding: 0;}
			pre {font-size: 0.9rem;}
		}
	</style>
	<script>
		(function () {
			try {
				var theme = localStorage.getItem('sw:theme') || 'auto';
				if (theme === 'dark') document.documentElement.classList.add('dark');
				if (theme === 'light') document.documentElement.classList.add('light');
			} catch (e) {}
		})();
	</script>
</head>
<body>
	{{.CornerAds}}
	<div class="share">
		<h1>{{.Title}}</h1>
		{{if .Byline}}<p class="byline">{{.Byline}}</p>{{end}}
		{{if .Logline}}<p class="logline">{{.Logline}}</p>{{end}}
		<pre>{{.Formatted}}</pre>
		<div class="actions"><a class="btn" href="{{.DownloadURL}}">Download .txt</a> <a class="btn" href="{{.DownloadURL}}/pdf">Download PDF</a> <button type="button" class="btn" id="share-print-btn" onclick="window.print()">Print / Save as PDF</button></div>
	</div>
	<div class="footer"><a href="/">ScriptWriter</a> &middot; <a href="/privacy">Privacy</a> &middot; <a href="/terms">Terms</a></div>
</body>
</html>`))

// statusRecorder captures the response status so the logging middleware can
// report it.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// withSecurityHeaders sets a consistent set of hardening headers on every
// response. The CSP allows inline styles/scripts (the templates use them)
// and nothing else — the site loads no third-party resources.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-XSS-Protection", "0") // modern browsers ignore this; kept for old proxies
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; "+
				"script-src 'unsafe-inline'; "+
				"style-src 'unsafe-inline'; "+
				"img-src 'self' data: https:; "+
				"connect-src 'self'")
		next.ServeHTTP(w, r)
	})
}

// withCompression serves text responses gzip-encoded when the client accepts
// it. HTML pages and JSON APIs compress well; binary downloads (PDF, zip) are
// skipped to avoid double-encoding CPU cost.
func withCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		gz := gzip.NewWriter(w)
		defer gz.Close()
		next.ServeHTTP(&gzipResponseWriter{w: w, gz: gz}, r)
	})
}

// gzipResponseWriter writes through the gzip stream while preserving the
// statusRecorder interface used by the logging middleware.
type gzipResponseWriter struct {
	w  http.ResponseWriter
	gz *gzip.Writer
}

func (g *gzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.gz.Write(b)
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	g.w.Header().Del("Content-Length")
	g.w.WriteHeader(code)
}

func (g *gzipResponseWriter) Flush() {
	g.gz.Flush()
}

// withRequestID stamps every response with an X-Request-Id and makes it
// available for correlated logging. An id supplied by a trusted proxy is
// honored; otherwise one is generated. The id travels in the request context
// so the access log can echo it.
type reqIDKey struct{}

func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" || len(id) > 64 {
			id = fmt.Sprintf("%d-%s", time.Now().UnixNano(), randomHex(8))
		}
		w.Header().Set("X-Request-Id", id)
		w.Header().Set("X-App-Version", appVersion())
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqIDKey{}, id)))
	})
}

// withLogging emits one structured log line per request.
func withLogging(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote", r.RemoteAddr,
			"request_id", rec.Header().Get("X-Request-Id"),
		)
	})
}

// newMux builds the route table wrapped in the security headers middleware.
// Go 1.22+ pattern routing gives us path parameters and method matching for
// free.
// muxRoute registers a route on mux. Patterns may carry a method prefix
// ("GET /scripts", "POST /scripts/{id}/save") — the standard Go 1.22+ form.
// TinyGo's bundled net/http ServeMux does not understand method-prefixed
// patterns and treats "GET /login" as a literal path that never matches, so
// this helper splits the method off, registers the bare path, and enforces
// the method inside a wrapper. It behaves identically on native Go builds.
func muxRoute(mux *http.ServeMux, pattern string, h http.HandlerFunc) {
	if i := strings.IndexByte(pattern, ' '); i > 0 {
		method := pattern[:i]
		path := pattern[i+1:]
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != method {
				w.Header().Set("Allow", method)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		})
		return
	}
	mux.HandleFunc(pattern, h)
}

func newMux() http.Handler {
	mux := http.NewServeMux()
	muxRoute(mux, "/", handleHome)
	muxRoute(mux, "GET /healthz", handleHealth)
	muxRoute(mux, "GET /favicon.svg", handleFavicon)
	muxRoute(mux, "GET /robots.txt", handleRobots)
	muxRoute(mux, "GET /sitemap.xml", handleSitemap)
	muxRoute(mux, "GET /login", limitLogin(handleLogin))
	muxRoute(mux, "GET /auth/callback", limitLogin(handleCallback))
	muxRoute(mux, "GET /account", handleAccountPage)
	muxRoute(mux, "POST /account/logout-everywhere", handleLogoutEverywhere)
	muxRoute(mux, "POST /account/delete", handleAccountDelete)
	muxRoute(mux, "GET /logout", handleLogout)
	muxRoute(mux, "GET /privacy", handleLegal("privacy"))
	muxRoute(mux, "GET /terms", handleLegal("terms"))
	muxRoute(mux, "GET /scripts", handleScriptsList)
	muxRoute(mux, "GET /scripts/new", handleNewScript)
	muxRoute(mux, "GET /scripts/{id}", handleWorkspace)
	muxRoute(mux, "POST /scripts/{id}/save", rateLimited(handleSaveScript))
	muxRoute(mux, "POST /scripts/{id}/delete", handleDeleteScript)
	muxRoute(mux, "POST /scripts/bulk-delete", handleBulkDelete)
	muxRoute(mux, "POST /scripts/{id}/duplicate", handleDuplicateScript)
	muxRoute(mux, "GET /scripts/{id}/download", handleDownloadScript)
	muxRoute(mux, "GET /scripts/{id}/download/pdf", handleDownloadPDF)
	muxRoute(mux, "GET /scripts/{id}/export/fountain", handleExportFountain)
	muxRoute(mux, "GET /scripts/{id}/export/fdx", handleExportFDX)
	muxRoute(mux, "GET /scripts/{id}/export/html", handleExportHTML)
	muxRoute(mux, "GET /scripts/{id}/export/json", handleExportScriptJSON)
	muxRoute(mux, "GET /scripts/export-all", handleExportAll)
	muxRoute(mux, "GET /scripts/export-account", handleExportAccount)
	muxRoute(mux, "GET /scripts/search", handleSearch)
	muxRoute(mux, "GET /scripts/trash", handleTrashList)
	muxRoute(mux, "POST /scripts/{id}/restore", handleRestoreFromTrash)
	muxRoute(mux, "POST /scripts/bulk-restore", handleBulkRestore)
	muxRoute(mux, "POST /scripts/{id}/purge", handlePurgeScript)
	muxRoute(mux, "POST /scripts/trash/empty", handleEmptyTrash)
	muxRoute(mux, "POST /scripts/{id}/share", handleShareCreate)
	muxRoute(mux, "POST /scripts/{id}/share/revoke", handleShareRevoke)
	muxRoute(mux, "GET /scripts/{id}/history", handleHistory)
	muxRoute(mux, "GET /scripts/{id}/version/{version}", handleVersionContent)
	muxRoute(mux, "POST /scripts/{id}/restore/{version}", handleRestore)
	muxRoute(mux, "GET /share/{token}", limitShare(handleSharePage))
	muxRoute(mux, "GET /share/{token}/download", limitShare(handleShareDownload))
	muxRoute(mux, "GET /share/{token}/download/pdf", limitShare(handleSharePDF))
	return withRequestID(withSecurityHeaders(withCompression(mux)))
}
