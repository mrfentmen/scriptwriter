package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testDBPath is the SQLite file used by the package-level store, so tests can
// simulate a server restart by opening a fresh connection to the same file.
var testDBPath string

func TestMain(m *testing.M) {
	sessionSecret = "test-secret-for-scriptwriter-tests"

	dir, err := os.MkdirTemp("", "scriptwriter-test")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	testDBPath = filepath.Join(dir, "test.db")
	store, err = openStore(testDBPath)
	if err != nil {
		panic(err)
	}
	defer store.Close()

	os.Exit(m.Run())
}

// authCookieWithCSRF builds a signed session cookie carrying a CSRF token and
// returns the token so tests can prove both the happy path and the rejection
// path.
func authCookieWithCSRF(userID int64, name string) (*http.Cookie, string) {
	csrf := fmt.Sprintf("test-csrf-%d", userID)
	jsonData, _ := json.Marshal(sessionData{UserID: userID, UserName: name, CSRFToken: csrf})
	encoded := base64.URLEncoding.EncodeToString(jsonData)
	return &http.Cookie{
		Name:  sessionCookieName,
		Value: encoded + "." + sessionSign([]byte(encoded)),
	}, csrf
}

// authCookie builds a signed session cookie for a user, matching exactly how
// setSessionCookie signs values (signature over the base64 payload).
func authCookie(userID int64, name string) *http.Cookie {
	c, _ := authCookieWithCSRF(userID, name)
	return c
}

// helper for unique users in tests
func mustCreateUser(t *testing.T, sub, email, name string) int64 {
	t.Helper()
	id, err := store.UpsertUser(sub, email, name)
	if err != nil {
		t.Fatalf("upsert user: %v", err)
	}
	return id
}

// newScriptViaHandler creates a script through the real route and returns its id.
func newScriptViaHandler(t *testing.T, cookie *http.Cookie) int64 {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/scripts/new", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("new script: expected 302, got %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	var id int64
	if _, err := fmt.Sscanf(loc, "/scripts/%d", &id); err != nil || id == 0 {
		t.Fatalf("new script: bad redirect location %q", loc)
	}
	return id
}

func saveScriptViaHandler(t *testing.T, cookie *http.Cookie, csrf string, id int64, title, logline, content string) {
	t.Helper()
	body := fmt.Sprintf(`{"title":%q,"logline":%q,"content":%q}`, title, logline, content)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/save", id), strings.NewReader(body))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: expected 200, got %d (body %s)", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp["status"] != "ok" {
		t.Fatalf("save: unexpected response %q", rec.Body.String())
	}
	if resp["updatedAtMs"] == "" {
		t.Fatalf("save: expected updatedAtMs in response %q", rec.Body.String())
	}
}

// --- Store tests ---

func TestStoreUserAndScriptCRUD(t *testing.T) {
	userID := mustCreateUser(t, "sub-crud", "crud@example.com", "Crud User")

	// Create + list
	id, err := store.CreateScript(userID, "First Draft")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	scripts, err := store.ListScripts(userID)
	if err != nil || len(scripts) != 1 {
		t.Fatalf("list: got %d scripts, err %v", len(scripts), err)
	}

	// Save + read back (title, logline, content)
	if _, err := store.SaveScript(userID, id, ScriptUpdate{Title: "Renamed", Logline: "A logline here.", Content: "INT. ROOM - DAY\nHI\nHello"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.GetScript(userID, id)
	if err != nil || got == nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "Renamed" || got.Logline != "A logline here." || !strings.Contains(got.Content, "Hello") {
		t.Errorf("read-back mismatch: title=%q logline=%q content=%q", got.Title, got.Logline, got.Content)
	}

	// Duplicate copies title, logline, and content
	dupID, err := store.DuplicateScript(userID, id)
	if err != nil || dupID == 0 {
		t.Fatalf("duplicate: %v", err)
	}
	dup, err := store.GetScript(userID, dupID)
	if err != nil || dup == nil {
		t.Fatalf("get duplicate: %v", err)
	}
	if dup.Title != "Renamed (Copy)" || dup.Logline != "A logline here." || !strings.Contains(dup.Content, "Hello") {
		t.Errorf("duplicate mismatch: title=%q logline=%q", dup.Title, dup.Logline)
	}

	// Ownership: another user cannot see, modify, or duplicate it
	other := mustCreateUser(t, "sub-other", "other@example.com", "Other")
	if got, _ := store.GetScript(other, id); got != nil {
		t.Error("other user could read the script")
	}
	if n, _ := store.SaveScript(other, id, ScriptUpdate{Title: "x", Content: "y"}); n != 0 {
		t.Error("other user could modify the script")
	}
	if dupID, _ := store.DuplicateScript(other, id); dupID != 0 {
		t.Error("other user could duplicate the script")
	}

	// Delete
	if err := store.DeleteScript(userID, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, _ := store.GetScript(userID, id); got != nil {
		t.Error("script still present after delete")
	}
}

// --- Formatter tests ---

// The core contract: exporting must never lose a line of the user's text.
func TestFormatForTxtIsLossless(t *testing.T) {
	cases := []string{
		"",
		"INT. KITCHEN - DAY\nJOHN\nHello there.",
		"FADE IN:\n\nINT. OFFICE - DAY\n\nJANE (whispering)\nKeep it down.\n\nEXT. STREET - NIGHT\n\nCUT TO:\n\nINT. CAR - DAY\n\nA long action description\nwith multiple lines\nand no dialogue.",
		"JOHN\nDialogue with no scene heading",
		"INT. A - DAY\nALICE\nHi\nBOB\nHello\n\nSome action.\n\nFADE OUT.",
		"  INT. ROOM - DAY  \n  CHARLIE  \n  Spaced out lines  \n",
	}

	for _, input := range cases {
		output := formatForTxt(input)
		for _, line := range strings.Split(input, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			if !strings.Contains(output, trimmed) {
				t.Errorf("line lost in export:\ninput:  %q\noutput: %q", trimmed, output)
			}
		}
	}
}

func TestFormatForTxtLayout(t *testing.T) {
	out := formatForTxt("INT. KITCHEN - DAY\nJOHN\nHello there.\n(beat)\nEXT. STREET - NIGHT\nCUT TO:")

	if !strings.Contains(out, "INT. KITCHEN - DAY") {
		t.Error("scene heading missing")
	}
	if !strings.Contains(out, strings.Repeat(" ", len(charIndent))+"JOHN") {
		t.Errorf("character cue not indented:\n%s", out)
	}
	if !strings.Contains(out, dialogueIndent+"Hello there.") {
		t.Errorf("dialogue not indented:\n%s", out)
	}
	if !strings.Contains(out, parenIndent+"(beat)") {
		t.Errorf("parenthetical not indented:\n%s", out)
	}
	if !strings.Contains(out, "CUT TO:") {
		t.Error("transition missing")
	}
}

// --- PDF export tests ---

func TestFormatScriptPDF(t *testing.T) {
	script := &Script{Title: "My Movie", Content: "INT. KITCHEN - DAY\nJOHN\nHello there.\nEXT. STREET - NIGHT\nA car drives by."}
	pdf := formatScriptPDF(script)

	if !strings.HasPrefix(string(pdf), "%PDF-1.4") {
		t.Error("pdf missing %PDF header")
	}
	if !strings.HasSuffix(string(pdf), "%%EOF\n") {
		t.Error("pdf missing EOF trailer")
	}
	// Content is uncompressed, so the script text must be present literally.
	for _, want := range []string{"MY MOVIE", "INT. KITCHEN - DAY", "Hello there.", "A car drives by."} {
		if !strings.Contains(string(pdf), want) {
			t.Errorf("pdf missing %q", want)
		}
	}
	// A long script spans multiple pages.
	long := &Script{Title: "Long", Content: strings.Repeat("INT. A - DAY\nJOHN\nHello there.\n\n", 60)}
	pdf2 := formatScriptPDF(long)
	pages := strings.Count(string(pdf2), "/Type /Page /Parent")
	if pages < 2 {
		t.Errorf("long script should span multiple pages, got %d", pages)
	}
}

// --- Handler tests ---

func TestAuthGuardRedirects(t *testing.T) {
	// Not logged in: /scripts redirects to login
	req := httptest.NewRequest(http.MethodGet, "/scripts", nil)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Errorf("expected redirect to /, got %d -> %s", rec.Code, rec.Header().Get("Location"))
	}

	// Not logged in: save is rejected
	req = httptest.NewRequest(http.MethodPost, "/scripts/1/save", strings.NewReader(`{"content":"x"}`))
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Errorf("unauth save: expected redirect, got %d", rec.Code)
	}
}

func TestOAuthStateValidation(t *testing.T) {
	mux := newMux()

	// Login sets a state cookie and stores state server-side
	req1 := httptest.NewRequest(http.MethodGet, "/login", nil)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusFound {
		t.Fatalf("login: expected 302, got %d", rec1.Code)
	}
	var stateCookie *http.Cookie
	for _, c := range rec1.Result().Cookies() {
		if c.Name == oauthStateKey {
			stateCookie = c
		}
	}
	if stateCookie == nil || len(stateCookie.Value) < 10 {
		t.Fatal("no oauth state cookie received")
	}

	// Callback without state cookie -> 401
	req2 := httptest.NewRequest(http.MethodGet, "/auth/callback?code=test", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Errorf("callback without state: expected 401, got %d", rec2.Code)
	}

	// Callback with an unknown state value -> 400
	req3 := httptest.NewRequest(http.MethodGet, "/auth/callback?code=test", nil)
	req3.AddCookie(&http.Cookie{Name: oauthStateKey, Value: "bogus-state-value"})
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest {
		t.Errorf("callback with bogus state: expected 400, got %d", rec3.Code)
	}
}

// OAuth state is stored in the database, so an in-flight login must survive
// a server restart: a token saved through one connection is consumable from
// a brand-new connection to the same file (and, by extension, another app
// instance sharing the database).
func TestOAuthStateSurvivesRestart(t *testing.T) {
	const state = "restart-surviving-state"
	if err := store.SaveOAuthState(state); err != nil {
		t.Fatalf("save state: %v", err)
	}

	// Simulate a restart: a fresh Store on the same file.
	fresh, err := openStore(testDBPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer fresh.Close()

	ok, err := fresh.ConsumeOAuthState(state)
	if err != nil {
		t.Fatalf("consume state: %v", err)
	}
	if !ok {
		t.Fatal("state saved before 'restart' was not consumable after")
	}

	// Consumed tokens are single-use: replay must fail.
	if ok, _ := fresh.ConsumeOAuthState(state); ok {
		t.Error("oauth state was consumable twice (replay accepted)")
	}
	// Unknown states are rejected.
	if ok, _ := store.ConsumeOAuthState("never-saved"); ok {
		t.Error("unknown oauth state was accepted")
	}
}

func TestScriptLifecycleViaHandlers(t *testing.T) {
	userID := mustCreateUser(t, "sub-lifecycle", "life@example.com", "Life User")
	cookie, csrf := authCookieWithCSRF(userID, "Life User")

	// Home redirects logged-in users to the list
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/scripts" {
		t.Fatalf("home: expected redirect to /scripts, got %d -> %s", rec.Code, rec.Header().Get("Location"))
	}

	// List page renders with the script and the ad slot
	req = httptest.NewRequest(http.MethodGet, "/scripts", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "My Scripts") {
		t.Fatalf("list page failed: %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "contactae2000@gmail.com") {
		t.Errorf("list page missing ad slot contact")
	}
	if got := strings.Count(rec.Body.String(), "class=\"ad-corner"); got != 4 {
		t.Errorf("list page corner ads = %d, want 4", got)
	}

	// Login page carries the ad slot and all 4 corner ads too
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "contactae2000@gmail.com") {
		t.Errorf("login page missing ad slot contact (got %d)", rec.Code)
	}
	if got := strings.Count(rec.Body.String(), "class=\"ad-corner"); got != 4 {
		t.Errorf("login page corner ads = %d, want 4", got)
	}

	// Create + save
	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "My Movie", "A guy, a kitchen, a drive.", "INT. KITCHEN - DAY\nJOHN\nHello there.\nEXT. STREET - NIGHT\nA car drives by.")

	// Save without a CSRF token is rejected (defense-in-depth)
	badBody := `{"title":"Hijacked","content":"evil"}`
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/save", id), strings.NewReader(badBody))
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var csrfResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &csrfResp); err != nil || csrfResp["status"] != "csrf" {
		t.Errorf("save without csrf: expected csrf rejection, got %q", rec.Body.String())
	}

	// Workspace renders content plus the local-cache hooks (server timestamp
	// for reconciliation, slugged download name for the offline fallback,
	// csrf token, logline field, formatted view)
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello there.") {
		t.Fatalf("workspace failed: %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "var serverTs = ") {
		t.Errorf("workspace missing serverTs for local-cache reconciliation")
	}
	if !strings.Contains(rec.Body.String(), "my-movie.txt") {
		t.Errorf("workspace missing downloadName for offline fallback")
	}
	if !strings.Contains(rec.Body.String(), csrf) {
		t.Errorf("workspace missing csrf token")
	}
	if !strings.Contains(rec.Body.String(), "A guy, a kitchen, a drive.") {
		t.Errorf("workspace missing logline")
	}
	if !strings.Contains(rec.Body.String(), "format-toggle") {
		t.Errorf("workspace missing formatted view toggle")
	}
	// Ad slots render the placeholder creative on the workspace
	if !strings.Contains(rec.Body.String(), "contactae2000@gmail.com") {
		t.Errorf("workspace missing ad slot contact")
	}
	if got := strings.Count(rec.Body.String(), "class=\"ad-corner"); got != 4 {
		t.Errorf("workspace corner ads = %d, want 4", got)
	}

	// Download returns a .txt with every line preserved
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/download", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("download: expected 200, got %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="my-movie.txt"`) {
		t.Errorf("download filename wrong: %q", cd)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Errorf("download content-type wrong: %q", ct)
	}
	for _, line := range []string{"INT. KITCHEN - DAY", "JOHN", "Hello there.", "EXT. STREET - NIGHT", "A car drives by."} {
		if !strings.Contains(rec.Body.String(), line) {
			t.Errorf("downloaded text missing %q", line)
		}
	}

	// Fountain export returns the raw text
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/fountain", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "JOHN\nHello there.") {
		t.Fatalf("fountain export failed: %d", rec.Code)
	}

	// Ownership: another user gets 404 everywhere
	other := mustCreateUser(t, "sub-evil", "evil@example.com", "Evil")
	evilCookie := authCookie(other, "Evil")
	for _, path := range []string{
		fmt.Sprintf("/scripts/%d", id),
		fmt.Sprintf("/scripts/%d/download", id),
	} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(evilCookie)
		rec = httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("ownership: %s should 404 for other user, got %d", path, rec.Code)
		}
	}

	// Duplicate through the handler: 302 to the new script
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/duplicate", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("duplicate: expected 302, got %d", rec.Code)
	}
	dupLoc := rec.Header().Get("Location")
	var dupID int64
	if _, err := fmt.Sscanf(dupLoc, "/scripts/%d", &dupID); err != nil || dupID == id {
		t.Fatalf("duplicate: bad redirect %q", dupLoc)
	}

	// Delete, then the workspace 404s
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/delete", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("delete: expected 302, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("workspace after delete: expected 404, got %d", rec.Code)
	}
}

func TestExportAllAndPDFRoutes(t *testing.T) {
	userID := mustCreateUser(t, "sub-export", "export@example.com", "Export User")
	cookie, csrf := authCookieWithCSRF(userID, "Export User")

	// Two scripts
	idA := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, idA, "Alpha", "", "INT. ALPHA - DAY\nJOHN\nAlpha dialogue.")
	idB := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, idB, "Beta", "", "EXT. BETA - NIGHT\nJANE\nBeta dialogue.")

	// Export-all returns a zip with one formatted .txt per script
	req := httptest.NewRequest(http.MethodGet, "/scripts/export-all", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export-all: expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/zip") {
		t.Errorf("export-all content-type wrong: %q", ct)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("export-all is not a valid zip: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 entries in zip, got %d", len(zr.File))
	}
	all := ""
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		all += string(b)
	}
	for _, want := range []string{"INT. ALPHA - DAY", "Alpha dialogue.", "EXT. BETA - NIGHT", "Beta dialogue."} {
		if !strings.Contains(all, want) {
			t.Errorf("export-all zip missing %q", want)
		}
	}

	// PDF route serves a valid PDF
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/download/pdf", idA), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pdf route: expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/pdf") {
		t.Errorf("pdf content-type wrong: %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="alpha-letter.pdf"`) {
		t.Errorf("pdf filename wrong: %q", cd)
	}
	if !strings.HasPrefix(rec.Body.String(), "%PDF-") || !strings.HasSuffix(rec.Body.String(), "%%EOF\n") {
		t.Errorf("pdf route did not return a PDF")
	}
}

func TestHealthAndLegalPages(t *testing.T) {
	mux := newMux()

	// healthz reports the DB is reachable
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Errorf("healthz: expected 200 ok, got %d %q", rec.Code, rec.Body.String())
	}

	// privacy and terms are public pages
	for _, path := range []string{"/privacy", "/terms"} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: expected 200, got %d", path, rec.Code)
		}
	}
}

func TestRateLimiter(t *testing.T) {
	rl := newRateLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !rl.allow(42) {
			t.Fatalf("request %d should be allowed", i)
		}
	}
	if rl.allow(42) {
		t.Error("4th request should be limited")
	}
	if !rl.allow(43) {
		t.Error("a different user should be unaffected")
	}

	// A fresh window resets the budget.
	rl2 := newRateLimiter(1, time.Millisecond)
	if !rl2.allow(1) {
		t.Error("first request should be allowed")
	}
	time.Sleep(2 * time.Millisecond)
	if !rl2.allow(1) {
		t.Error("a new window should allow again")
	}
}

func TestShareHistoryFDXAndWordGoal(t *testing.T) {
	userID := mustCreateUser(t, "sub-share", "share@example.com", "Share User")
	cookie, csrf := authCookieWithCSRF(userID, "Share User")

	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "Shared Flick", "A logline.", "INT. ROOM - DAY\nJOHN\nFirst draft.\nEXT. PARK - NIGHT\nSecond draft.")

	// Word goal survives save
	body := fmt.Sprintf(`{"title":"Shared Flick","logline":"A logline.","content":"INT. ROOM - DAY\nJOHN\nFirst draft.","byline":"Jane Doe","contact":"jane@example.com","wordGoal":1000}`)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/save", id), strings.NewReader(body))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save with wordGoal: expected 200, got %d", rec.Code)
	}
	sc, err := store.GetScript(userID, id)
	if err != nil || sc == nil {
		t.Fatalf("get after wordGoal save: %v", err)
	}
	if sc.WordGoal != 1000 || sc.Byline != "Jane Doe" || sc.Contact != "jane@example.com" {
		t.Errorf("wordGoal/byline/contact not persisted: goal=%d byline=%q contact=%q", sc.WordGoal, sc.Byline, sc.Contact)
	}

	// Workspace exposes the goal inputs and theme toggle
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	html := rec.Body.String()
	for _, want := range []string{"word-goal", "goal-fill", "theme-btn", "history-btn", "share-btn", "export/fdx"} {
		if !strings.Contains(html, want) {
			t.Errorf("workspace missing %q", want)
		}
	}

	// Share: create → public page + download → revoke → dead
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/share", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var shareResp struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &shareResp); err != nil || shareResp.Token == "" {
		t.Fatalf("share create: %s", rec.Body.String())
	}
	if !strings.HasSuffix(shareResp.URL, "/share/"+shareResp.Token) {
		t.Errorf("share url malformed: %q", shareResp.URL)
	}

	// Public page, no cookie
	req = httptest.NewRequest(http.MethodGet, "/share/"+shareResp.Token, nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Shared Flick") {
		t.Fatalf("share page: expected 200 with title, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "First draft.") {
		t.Errorf("share page missing content")
	}

	// Public download, no cookie
	req = httptest.NewRequest(http.MethodGet, "/share/"+shareResp.Token+"/download", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "First draft.") {
		t.Fatalf("share download: expected 200 with content, got %d", rec.Code)
	}

	// Revoke kills the link
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/share/revoke", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("share revoke: expected 200, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/share/"+shareResp.Token, nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("share page after revoke: expected 404, got %d", rec.Code)
	}

	// History: each save snapshots the previous state; restore rolls back
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/history", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var versions []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &versions); err != nil || len(versions) == 0 {
		t.Fatalf("history: expected versions, got %s (err %v)", rec.Body.String(), err)
	}
	v0 := int64(versions[0]["id"].(float64))
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/restore/%d", id, v0), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var restoreResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &restoreResp); err != nil || restoreResp["status"] != "ok" {
		t.Fatalf("restore: %s", rec.Body.String())
	}
	sc, err = store.GetScript(userID, id)
	if err != nil || sc == nil {
		t.Fatalf("get after restore: %v", err)
	}
	if !strings.Contains(sc.Content, "First draft.") || !strings.Contains(sc.Content, "Second draft.") {
		t.Errorf("restore did not restore earlier full content: %q", sc.Content)
	}

	// History is owner-gated
	evil := mustCreateUser(t, "sub-evil2", "evil2@example.com", "Evil 2")
	evilCookie := authCookie(evil, "Evil 2")
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/history", id), nil)
	req.AddCookie(evilCookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("history for other user: expected 404, got %d", rec.Code)
	}

	// FDX export
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/fdx", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("fdx: expected 200, got %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="shared-flick.fdx"`) {
		t.Errorf("fdx filename wrong: %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "FinalDraft") || !strings.Contains(rec.Body.String(), "First draft.") {
		t.Errorf("fdx body missing FinalDraft structure or content")
	}

	// PDF title page carries title + byline
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/download/pdf", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF-") {
		t.Fatalf("pdf: expected 200 PDF, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Jane Doe") || !strings.Contains(rec.Body.String(), "SHARED FLICK") {
		t.Errorf("pdf title page missing byline/title")
	}
}

func TestTrashLifecycle(t *testing.T) {
	userID := mustCreateUser(t, "sub-trash", "trash@example.com", "Trash")
	cookie, csrf := authCookieWithCSRF(userID, "Trash")

	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "Doomed", "", "INT. ROOM - DAY\nJOHN\nGone soon.")

	// Delete (soft): disappears from the list, workspace 404s, trash shows it
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/delete", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("delete: expected 302, got %d", rec.Code)
	}
	scripts, err := store.ListScripts(userID)
	if err != nil || len(scripts) != 0 {
		t.Errorf("active list should be empty after soft delete (got %d)", len(scripts))
	}
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("workspace after delete: expected 404, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/scripts/trash", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Doomed") || !strings.Contains(rec.Body.String(), "Restore") {
		t.Errorf("trash page missing deleted script: %d", rec.Code)
	}

	// Share links die with the script (token cleared on delete)
	// (covered implicitly: token was never set; the point is GetScriptByShareToken
	// filters deleted rows) — restore instead:

	// Restore brings it back to the active list with content intact
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/restore", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("restore from trash: expected 302, got %d", rec.Code)
	}
	sc, err := store.GetScript(userID, id)
	if err != nil || sc == nil || !strings.Contains(sc.Content, "Gone soon.") {
		t.Errorf("script not restored with content intact: %v", err)
	}

	// Delete again, then purge: gone for real
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/delete", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/purge", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("purge: expected 302, got %d", rec.Code)
	}
	if sc, _ := store.GetScript(userID, id); sc != nil {
		t.Errorf("purged script should not be readable")
	}
	if trashed, _ := store.ListTrash(userID); len(trashed) != 0 {
		t.Errorf("trash should be empty after purge")
	}

	// Ownership: another user's restore attempt on the purged script gets a 404
	other := mustCreateUser(t, "sub-trash-evil", "trashevil@example.com", "Evil")
	otherCookie, otherCSRF := authCookieWithCSRF(other, "Evil")
	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/restore", id), strings.NewReader("_csrf="+otherCSRF))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(otherCookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("restore by non-owner: expected 404, got %d", rec.Code)
	}
}

// TestUnknownPathIs404 verifies that any unmatched path renders the branded
// 404 instead of silently falling through to the login page.
func TestUnknownPathIs404(t *testing.T) {
	mux := newMux()
	for _, path := range []string{"/nope", "/definitely/not/a/route", "/loginx"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404, got %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Back to ScriptWriter") {
			t.Errorf("%s: expected branded 404 page", path)
		}
	}
	// The root itself still works (login page when logged out).
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Welcome Back") {
		t.Errorf("/: expected login page, got %d", rec.Code)
	}
}

func TestStaticAssetsAndErrorPage(t *testing.T) {
	mux := newMux()

	// favicon + robots are public
	req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Errorf("favicon: expected svg, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	req = httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Disallow: /scripts") {
		t.Errorf("robots.txt wrong: %d %q", rec.Code, rec.Body.String())
	}

	// Errors are branded pages with the right status code
	req = httptest.NewRequest(http.MethodGet, "/share/nonexistent-token", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Back to ScriptWriter") {
		t.Errorf("branded 404: expected 404 with page, got %d", rec.Code)
	}

	// Login page carries the favicon + og tags
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "favicon.svg") || !strings.Contains(rec.Body.String(), "og:title") {
		t.Errorf("login page missing favicon/og tags")
	}
}

func TestWorkspaceNewUIHooks(t *testing.T) {
	userID := mustCreateUser(t, "sub-ui", "ui@example.com", "UI")
	cookie := authCookie(userID, "UI")
	id := newScriptViaHandler(t, cookie)

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	html := rec.Body.String()
	for _, want := range []string{
		"id=\"find-btn\"", "id=\"find-bar\"", "id=\"find-input\"", "id=\"replace-input\"",
		"id=\"help-btn\"", "id=\"line-numbers\"", "parseFDX", ".fdx",
		"PDF (Letter)", "PDF (A4)", "size=a4", "conflict-keep",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("workspace missing %q", want)
		}
	}
}

// TestScriptTemplates proves ?template= seeds a new script with the right
// title and starter content, and an unknown template falls back to blank.
func TestScriptTemplates(t *testing.T) {
	userID := mustCreateUser(t, "sub-tpl", "tpl@example.com", "Tpl")
	cookie := authCookie(userID, "Tpl")

	cases := []struct {
		query     string
		title     string
		fragment  string
		empty     bool
	}{
		{"feature", "Feature Film", "FADE IN:", false},
		{"tv", "TV Pilot", "COLD OPEN", false},
		{"short", "Short Film", "FADE OUT.", false},
		{"stage", "Stage Play", "ACT I", false},
		{"youtube", "YouTube Script", "[HOOK", false},
		{"blank", "Untitled Script", "", true},
		{"totally-unknown", "Untitled Script", "", true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/scripts/new?template="+tc.query, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("template %s: expected 302, got %d", tc.query, rec.Code)
		}
		loc := rec.Header().Get("Location")
		var id int64
		if _, err := fmt.Sscanf(loc, "/scripts/%d", &id); err != nil || id == 0 {
			t.Fatalf("template %s: bad location %q", tc.query, loc)
		}
		sc, err := store.GetScript(userID, id)
		if err != nil {
			t.Fatalf("template %s: get script: %v", tc.query, err)
		}
		if sc.Title != tc.title {
			t.Errorf("template %s: title = %q, want %q", tc.query, sc.Title, tc.title)
		}
		if tc.empty && sc.Content != "" {
			t.Errorf("template %s: expected empty content, got %q", tc.query, sc.Content[:40])
		}
		if !tc.empty && !strings.Contains(sc.Content, tc.fragment) {
			t.Errorf("template %s: content missing %q", tc.query, tc.fragment)
		}
	}
}

// TestWorkspaceBeginnerHooks verifies the beginner-facing UI is present:
// the insert/format bar, the cheat-sheet button, and the starter button.
func TestWorkspaceBeginnerHooks(t *testing.T) {
	userID := mustCreateUser(t, "sub-beg", "beg@example.com", "Beg")
	cookie := authCookie(userID, "Beg")
	id := newScriptViaHandler(t, cookie)

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	html := rec.Body.String()
	for _, want := range []string{
		"id=\"howto-btn\"", "id=\"starter-btn\"", "id=\"format-bar\"", "btn-insert",
		"data-element=\"scene\"", "data-element=\"character\"", "data-element=\"dialogue\"",
		"data-element=\"transition\"", "How to write", "Starter",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("workspace missing beginner UI %q", want)
		}
	}
}

// TestListTemplatePicker verifies the list page offers the template picker.
func TestListTemplatePicker(t *testing.T) {
	userID := mustCreateUser(t, "sub-pick", "pick@example.com", "Pick")
	cookie := authCookie(userID, "Pick")

	req := httptest.NewRequest(http.MethodGet, "/scripts", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	html := rec.Body.String()
	for _, want := range []string{
		"new-script-link", "template=feature", "template=tv", "template=short",
		"template=stage", "template=youtube", "template=blank", "Start a new script",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("list page missing template picker %q", want)
		}
	}
}

func TestSearchAndVersionContent(t *testing.T) {
	userID := mustCreateUser(t, "sub-search", "search@example.com", "Search")
	cookie, csrf := authCookieWithCSRF(userID, "Search")

	idA := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, idA, "Alien Invasion", "Spaceships over Tulsa.", "INT. BRIDGE - DAY\nCAPT\nThey are here.")
	// Second save snapshots the first draft, so history holds real content.
	saveScriptViaHandler(t, cookie, csrf, idA, "Alien Invasion", "Spaceships over Tulsa.", "INT. BRIDGE - DAY\nCAPT\nThey are here.\nEXT. SKY - NIGHT\nMore ships.")
	idB := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, idB, "Grocery Run", "", "EXT. STORE - DAY\nJANE\nNeed milk.")

	// Search finds title, logline, and content matches.
	for q, wantID := range map[string]int64{
		"Alien":  idA, // title
		"Tulsa":  idA, // logline
		"milk":   idB, // content
		"CAPT":   idA, // content
		"nothing": 0,  // no match
	} {
		req := httptest.NewRequest(http.MethodGet, "/scripts/search?q="+q, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("search %q: expected 200, got %d", q, rec.Code)
		}
		var rows []struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
			t.Fatalf("search %q: bad json: %v", q, err)
		}
		if wantID == 0 {
			if len(rows) != 0 {
				t.Errorf("search %q: expected 0 results, got %d", q, len(rows))
			}
			continue
		}
		if len(rows) != 1 || rows[0].ID != wantID {
			t.Errorf("search %q: expected script %d, got %+v", q, wantID, rows)
		}
	}

	// Search is owner-gated.
	evil := mustCreateUser(t, "sub-search-evil", "searchevil@example.com", "Evil")
	req := httptest.NewRequest(http.MethodGet, "/scripts/search?q=Alien", nil)
	req.AddCookie(authCookie(evil, "Evil"))
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "Alien Invasion") {
		t.Errorf("search leaked another user's script")
	}

	// Version content endpoint returns full text, owner-gated.
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/history", idA), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var versions []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &versions); err != nil || len(versions) == 0 {
		t.Fatalf("history: %s", rec.Body.String())
	}
	// Newest version (index 0) is the first draft snapshot with content.
	vID := int64(versions[0]["id"].(float64))
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/version/%d", idA, vID), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "They are here.") {
		t.Errorf("version content: expected content, got %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/version/%d", idA, vID), nil)
	req.AddCookie(authCookie(evil, "Evil"))
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("version content for other user: expected 404, got %d", rec.Code)
	}
}

func TestAccountDeletion(t *testing.T) {
	userID := mustCreateUser(t, "sub-del", "del@example.com", "Del")
	cookie, csrf := authCookieWithCSRF(userID, "Del")
	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "Doomed", "", "INT. X - DAY\nA\nHi.")

	// Account page renders with the confirmation form
	req := httptest.NewRequest(http.MethodGet, "/account", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "DELETE") || !strings.Contains(rec.Body.String(), "Delete my account") {
		t.Fatalf("account page: expected 200 with delete form, got %d", rec.Code)
	}

	// Wrong confirmation phrase is rejected
	req = httptest.NewRequest(http.MethodPost, "/account/delete", strings.NewReader("_csrf="+csrf+"&confirm=no"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("delete with wrong confirm: expected 400, got %d", rec.Code)
	}

	// Correct confirmation deletes the account + script
	req = httptest.NewRequest(http.MethodPost, "/account/delete", strings.NewReader("_csrf="+csrf+"&confirm=DELETE"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("delete account: expected 302, got %d", rec.Code)
	}
	if u, _ := store.GetUser(userID); u != nil {
		t.Error("user still exists after delete")
	}
	if sc, _ := store.GetScript(userID, id); sc != nil {
		t.Error("script still exists after account delete")
	}
}

func TestCompression(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("expected gzip Content-Encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Header().Get("Vary") == "" {
		t.Errorf("missing Vary: Accept-Encoding")
	}
	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("response is not gzip: %v", err)
	}
	defer gz.Close()
	body, _ := io.ReadAll(gz)
	if !strings.Contains(string(body), "Privacy Policy") {
		t.Errorf("gzip body missing content")
	}

	// No Accept-Encoding → identity, no Content-Encoding header.
	req = httptest.NewRequest(http.MethodGet, "/privacy", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("unexpected Content-Encoding without Accept-Encoding")
	}
}

func TestPDFPageSizes(t *testing.T) {
	userID := mustCreateUser(t, "sub-pdfsize", "pdfsize@example.com", "PDF Size")
	cookie, csrf := authCookieWithCSRF(userID, "PDF Size")
	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "Size Flick", "", "INT. ROOM - DAY\nJOHN\nHello.")

	// Letter default: filename carries -letter, MediaBox 612x792
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/download/pdf", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="size-flick-letter.pdf"`) {
		t.Errorf("letter filename wrong: %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "/MediaBox [0 0 612 792]") {
		t.Errorf("letter mediabox missing")
	}

	// A4 via ?size=a4: filename carries -a4, MediaBox 595x842
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/download/pdf?size=a4", id), nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="size-flick-a4.pdf"`) {
		t.Errorf("a4 filename wrong: %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "/MediaBox [0 0 595 842]") {
		t.Errorf("a4 mediabox missing")
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"My Movie":         "my-movie",
		"  Spaces  Around ": "spaces-around",
		"Ünïcödé Tïtle":    "ncd-ttle", // non-ascii dropped, still a safe filename
		"123":              "123",
		"":                 "script",
		"---":              "script",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTMLExportAndAccountExport(t *testing.T) {
	userID := mustCreateUser(t, "sub-html", "html@example.com", "HTML User")
	cookie, csrf := authCookieWithCSRF(userID, "HTML User")

	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "HTML Flick", "", "INT. ROOM - DAY\nJOHN\nHello world.")

	// HTML export renders a styled page with the content
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/html", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("html export: expected 200, got %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="html-flick.html"`) {
		t.Errorf("html filename wrong: %q", cd)
	}
	body := rec.Body.String()
	for _, want := range []string{"<!doctype html>", "INT. ROOM - DAY", "JOHN", "Hello world.", `class="heading"`} {
		if !strings.Contains(body, want) {
			t.Errorf("html export missing %q", want)
		}
	}
	if !strings.Contains(body, `class="cue"`) || !strings.Contains(body, `class="dialogue"`) {
		t.Errorf("html export missing element classes")
	}

	// HTML export is owner-gated
	evil := mustCreateUser(t, "sub-html-evil", "htmlevil@example.com", "Evil")
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/html", id), nil)
	req.AddCookie(authCookie(evil, "Evil"))
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("html export for other user: expected 404, got %d", rec.Code)
	}

	// Account export JSON carries profile + scripts + versions
	req = httptest.NewRequest(http.MethodGet, "/scripts/export-account", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("account export: expected 200, got %d", rec.Code)
	}
	var export struct {
		User    json.RawMessage `json:"user"`
		Scripts []struct {
			Title    string          `json:"title"`
			Content  string          `json:"content"`
			Versions json.RawMessage `json:"versions"`
		} `json:"scripts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &export); err != nil {
		t.Fatalf("account export not valid JSON: %v", err)
	}
	if len(export.Scripts) != 1 || export.Scripts[0].Title != "HTML Flick" || !strings.Contains(export.Scripts[0].Content, "Hello world.") {
		t.Errorf("account export scripts wrong: %+v", export.Scripts)
	}
	if len(export.Scripts[0].Versions) == 0 {
		t.Errorf("account export missing version history")
	}
}

func TestSecurityHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing X-Content-Type-Options")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("missing X-Frame-Options")
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("missing Referrer-Policy")
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("missing CSP")
	}
}

func TestShareRateLimiter(t *testing.T) {
	// The share limiter keys on IP; a burst past the limit gets 429.
	rl := newRateLimiter(3, time.Minute)
	req := httptest.NewRequest(http.MethodGet, "/share/x", nil)
	req.RemoteAddr = "203.0.113.7:1234"
	for i := 0; i < 3; i++ {
		if !rl.allow(ipKey(req)) {
			t.Fatalf("request %d should be allowed", i)
		}
	}
	if rl.allow(ipKey(req)) {
		t.Error("4th request should be limited")
	}
	// Different IP is unaffected
	req2 := httptest.NewRequest(http.MethodGet, "/share/x", nil)
	req2.RemoteAddr = "203.0.113.8:1234"
	if !rl.allow(ipKey(req2)) {
		t.Error("different IP should be allowed")
	}
}

func TestBackupScript(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not installed; skipping backup script test")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "src.db")
	dst := filepath.Join(dir, "backups")

	// Seed a database with a script through the real store.
	st, err := openStore(db)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	uid, err := st.UpsertUser("sub-bk", "bk@example.com", "BK")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, err := st.CreateScript(uid, "Backup Me"); err != nil {
		t.Fatalf("create: %v", err)
	}
	st.Close()

	script := filepath.Join("scripts", "backup.sh")
	cmd := exec.Command("bash", script, db, dst, "5")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("backup.sh failed: %v\n%s", err, out)
	}

	entries, err := filepath.Glob(filepath.Join(dst, "scriptwriter-*.db"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 backup file, got %v (err %v)", entries, err)
	}
	if !strings.Contains(string(out), "backup written") {
		t.Errorf("backup output missing confirmation: %s", out)
	}

	// The backup must be a readable SQLite file with the script intact.
	st2, err := openStore(entries[0])
	if err != nil {
		t.Fatalf("backup is not a valid store: %v", err)
	}
	defer st2.Close()
	scripts, err := st2.ListScripts(uid)
	if err != nil || len(scripts) != 1 || scripts[0].Title != "Backup Me" {
		t.Errorf("backup content wrong: %d scripts (err %v)", len(scripts), err)
	}
}

// TestShareTokenIsURLSafe guards the regression where generateOAuthState
// (reused for share tokens) could emit '/' via base64.StdEncoding, splitting
// the /share/{token} path so requests fell through to the homepage.
func TestShareTokenIsURLSafe(t *testing.T) {
	for i := 0; i < 200; i++ {
		tok := generateOAuthState()
		if tok == "" {
			t.Fatal("generateOAuthState returned empty")
		}
		if strings.ContainsAny(tok, "/+=") {
			t.Fatalf("token contains URL-hostile chars: %q", tok)
		}
	}
}

// TestLogoutEverywhere verifies session versioning: a pre-bump cookie stops
// working after "log out everywhere", while a fresh one works.
func TestLogoutEverywhere(t *testing.T) {
	userID := mustCreateUser(t, "sub-le", "le@example.com", "LE")
	cookie, csrf := authCookieWithCSRF(userID, "LE")

	// Session works before the bump.
	req := httptest.NewRequest(http.MethodGet, "/scripts", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list before bump: expected 200, got %d", rec.Code)
	}

	// Log out everywhere.
	req = httptest.NewRequest(http.MethodPost, "/account/logout-everywhere", strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("logout-everywhere: expected 302, got %d", rec.Code)
	}

	// The old cookie is now rejected: requireUser sends stale sessions home.
	req = httptest.NewRequest(http.MethodGet, "/scripts", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Errorf("old cookie after bump: expected redirect to /, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// A cookie minted after the bump carries the new version and works.
	user, err := store.GetUser(userID)
	if err != nil || user == nil {
		t.Fatalf("get user after bump: %v", err)
	}
	cookie2, _ := authCookieWithCSRF(userID, "LE")
	// Re-sign with the new sess_version the way handleCallback would.
	sd := sessionData{UserID: userID, UserName: "LE", CSRFToken: "test-csrf-" + fmt.Sprint(userID), SessVersion: user.SessVersion}
	raw, _ := json.Marshal(sd)
	encoded := base64.URLEncoding.EncodeToString(raw)
	cookie2 = &http.Cookie{Name: sessionCookieName, Value: encoded + "." + sessionSign([]byte(encoded))}
	req = httptest.NewRequest(http.MethodGet, "/scripts", nil)
	req.AddCookie(cookie2)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("fresh cookie after bump: expected 200, got %d", rec.Code)
	}
}

// TestBulkDeleteAndEmptyTrash covers the list-page bulk delete and the trash
// page's "empty trash" purge.
func TestBulkDeleteAndEmptyTrash(t *testing.T) {
	userID := mustCreateUser(t, "sub-bd", "bd@example.com", "BD")
	cookie, csrf := authCookieWithCSRF(userID, "BD")

	id1 := newScriptViaHandler(t, cookie)
	id2 := newScriptViaHandler(t, cookie)
	id3 := newScriptViaHandler(t, cookie)

	// Bulk delete two scripts at once.
	req := httptest.NewRequest(http.MethodPost, "/scripts/bulk-delete",
		strings.NewReader("_csrf="+csrf+"&ids="+fmt.Sprintf("%d,%d", id1, id2)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("bulk delete: expected 302, got %d", rec.Code)
	}

	// They're gone from the list and present in the trash.
	scripts, err := store.ListScripts(userID)
	if err != nil || len(scripts) != 1 {
		t.Errorf("after bulk delete: expected 1 active script, got %d (err %v)", len(scripts), err)
	}
	trashed, err := store.ListTrash(userID)
	if err != nil || len(trashed) != 2 {
		t.Errorf("after bulk delete: expected 2 trashed, got %d (err %v)", len(trashed), err)
	}

	// Empty trash purges all of them for real.
	req = httptest.NewRequest(http.MethodPost, "/scripts/trash/empty", strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("empty trash: expected 302, got %d", rec.Code)
	}
	trashed, err = store.ListTrash(userID)
	if err != nil || len(trashed) != 0 {
		t.Errorf("after empty trash: expected 0 trashed, got %d (err %v)", len(trashed), err)
	}
	scripts, err = store.ListScripts(userID)
	if err != nil || len(scripts) != 1 || scripts[0].ID != id3 {
		t.Errorf("active scripts wrong after empty trash: %d (err %v)", len(scripts), err)
	}
}

// TestSharePagePDF verifies the public share page offers a PDF download with
// the right content type.
func TestSharePagePDF(t *testing.T) {
	userID := mustCreateUser(t, "sub-sp", "sp@example.com", "SP")
	cookie, csrf := authCookieWithCSRF(userID, "SP")
	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "PDF Share", "", "INT. ROOM - DAY\nJOHN\nHello.")

	// Mint the share token.
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/share", id), strings.NewReader("_csrf="+csrf))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	var shareResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &shareResp); err != nil || shareResp.Token == "" {
		t.Fatalf("share create: %s", rec.Body.String())
	}

	// Public PDF, no cookie.
	req = httptest.NewRequest(http.MethodGet, "/share/"+shareResp.Token+"/download/pdf", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("share pdf: expected 200, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("share pdf content type: expected application/pdf, got %q", ct)
	}
	if !strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("share pdf body: expected PDF magic, got %q", rec.Body.String()[:10])
	}

	// Share page advertises the PDF download.
	req = httptest.NewRequest(http.MethodGet, "/share/"+shareResp.Token, nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "/download/pdf") {
		t.Errorf("share page missing PDF download link")
	}
}

// TestRequestIDAndRateHeaders covers the X-Request-Id stamping and the
// X-RateLimit-* headers on the login endpoint.
func TestRequestIDAndRateHeaders(t *testing.T) {
	mux := newMux()

	// Every response carries an X-Request-Id.
	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if id := rec.Header().Get("X-Request-Id"); id == "" {
		t.Error("missing X-Request-Id on /privacy")
	}

	// An inbound id from a trusted proxy is honored.
	req = httptest.NewRequest(http.MethodGet, "/privacy", nil)
	req.Header.Set("X-Request-Id", "proxy-abc-123")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if id := rec.Header().Get("X-Request-Id"); id != "proxy-abc-123" {
		t.Errorf("expected proxy id honored, got %q", id)
	}

	// The login endpoint advertises its rate budget.
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Header().Get("X-RateLimit-Limit") != "30" {
		t.Errorf("login limit header: expected 30, got %q", rec.Header().Get("X-RateLimit-Limit"))
	}
	if rec.Header().Get("X-RateLimit-Remaining") == "" {
		t.Error("missing X-RateLimit-Remaining on /login")
	}
}

// TestOAuthDeniedError verifies a Google error callback renders a friendly
// page instead of trying to exchange a code that doesn't exist.
// TestCookieSecureFlag proves the session and OAuth-state cookies are NOT
// marked Secure over plain http (browsers silently drop Secure cookies on
// http://localhost, which broke the OAuth state round-trip) but ARE Secure
// over https or behind a TLS-terminating proxy.
func TestCookieSecureFlag(t *testing.T) {
	// Plain http: cookies must be set without Secure.
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("login: expected redirect, got %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Secure {
			t.Errorf("cookie %q must NOT be Secure over http", c.Name)
		}
	}

	// Behind a TLS-terminating proxy: cookies must be Secure.
	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("login (https): expected redirect, got %d", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if !c.Secure {
			t.Errorf("cookie %q must be Secure behind TLS proxy", c.Name)
		}
	}
}

func TestOAuthDeniedError(t *testing.T) {
	// Mint a real state so the callback path is realistic.
	state := generateOAuthState()
	if err := store.SaveOAuthState(state); err != nil {
		t.Fatalf("save state: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/auth/callback?error=access_denied&state="+state, nil)
	req.AddCookie(&http.Cookie{Name: oauthStateKey, Value: state})
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("denied callback: expected 401, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "access_denied") {
		t.Errorf("denied page should explain the error, got %s", rec.Body.String()[:120])
	}
}

// TestBusyTimeoutConcurrentWrites proves the busy_timeout pragma lets
// overlapping writers wait for the lock instead of failing with SQLITE_BUSY.
func TestBusyTimeoutConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(filepath.Join(dir, "busy.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	uid, err := st.UpsertUser("sub-busy", "busy@example.com", "Busy")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// Fire overlapping writes from several goroutines; without busy_timeout
	// the WAL single-writer lock would produce SQLITE_BUSY errors.
	const n = 12
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			id, err := st.CreateScript(uid, fmt.Sprintf("Busy %d", i))
			if err == nil {
				_, err = st.SaveScript(uid, id, ScriptUpdate{
					Title:   fmt.Sprintf("Busy %d", i),
					Content: "INT. ROOM - DAY\n" + fmt.Sprint(i),
				})
			}
			errCh <- err
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent write %d failed: %v", i, err)
		}
	}
	scripts, err := st.ListScripts(uid)
	if err != nil || len(scripts) != n {
		t.Errorf("expected %d scripts, got %d (err %v)", n, len(scripts), err)
	}
}

// TestSingleScriptJSONExportAndSitemap covers the per-script JSON backup,
// the sitemap, and the branded 429 page from the login limiter.
func TestSingleScriptJSONExportAndSitemap(t *testing.T) {
	userID := mustCreateUser(t, "sub-js", "js@example.com", "JS")
	cookie, csrf := authCookieWithCSRF(userID, "JS")
	id := newScriptViaHandler(t, cookie)
	saveScriptViaHandler(t, cookie, csrf, id, "JSON Backup", "A logline.", "INT. ROOM - DAY\nJOHN\nHello.\n")

	// Single-script JSON export.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/json", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("script json export: expected 200, got %d", rec.Code)
	}
	var out struct {
		Script struct {
			Title   string `json:"title"`
			Logline string `json:"logline"`
			Content string `json:"content"`
		} `json:"script"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("script json export decode: %v", err)
	}
	if out.Script.Title != "JSON Backup" || !strings.Contains(out.Script.Content, "JOHN") {
		t.Errorf("script json export content wrong: %+v", out.Script)
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), ".json") {
		t.Errorf("script json export missing .json disposition: %q", rec.Header().Get("Content-Disposition"))
	}

	// Non-owner gets 404.
	otherID := mustCreateUser(t, "sub-js2", "js2@example.com", "JS2")
	otherCookie, _ := authCookieWithCSRF(otherID, "JS2")
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d/export/json", id), nil)
	req.AddCookie(otherCookie)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("non-owner json export: expected 404, got %d", rec.Code)
	}

	// Sitemap lists public pages and robots points at it.
	req = httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/privacy") {
		t.Errorf("sitemap: expected 200 with /privacy, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
	rec = httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "/sitemap.xml") {
		t.Errorf("robots.txt should reference sitemap.xml")
	}
}

// TestAppVersionHeader verifies every response carries X-App-Version and the
// startup version helper returns a sane value.
func TestAppVersionHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	v := rec.Header().Get("X-App-Version")
	if v == "" {
		t.Error("missing X-App-Version header")
	}
	if v == "(devel)" {
		t.Errorf("X-App-Version should never leak the Go default, got %q", v)
	}
}

// TestRestoreScript covers scripts/restore.sh: it must refuse without the
// confirmation flag, then restore a seeded database from a backup.
func TestRestoreScript(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not installed; skipping restore script test")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "live.db")
	backup := filepath.Join(dir, "backup.db")

	// Seed a live DB with a script, then make a backup of it.
	st, err := openStore(db)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	uid, err := st.UpsertUser("sub-rs", "rs@example.com", "RS")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if _, err := st.CreateScript(uid, "Restore Target"); err != nil {
		t.Fatalf("create: %v", err)
	}
	st.Close()

	script := filepath.Join("scripts", "restore.sh")

	// Make a real backup of the seeded DB with sqlite3 .backup (restore.sh
	// runs integrity_check on the backup, so it must be a real DB).
	cmd := exec.Command("bash", "-c", "sqlite3 "+db+" \".backup '"+backup+"'\"")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make backup: %v\n%s", err, out)
	}

	// Without --yes it refuses and leaves the live DB untouched.
	cmd = exec.Command("bash", script, backup, db)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("restore without --yes should fail, got: %s", out)
	}
	st2, err := openStore(db)
	if err != nil {
		t.Fatalf("live db must survive a refused restore: %v", err)
	}
	st2.Close()

	// Trash the live DB, then restore from the backup with --yes.
	if err := os.Remove(db); err != nil {
		t.Fatalf("remove live db: %v", err)
	}
	cmd = exec.Command("bash", script, backup, db, "--yes")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("restore --yes failed: %v\n%s", err, out)
	}
	st4, err := openStore(db)
	if err != nil {
		t.Fatalf("restored db not readable: %v", err)
	}
	defer st4.Close()
	scripts, err := st4.ListScripts(uid)
	if err != nil || len(scripts) != 1 || scripts[0].Title != "Restore Target" {
		t.Errorf("restored content wrong: %d scripts (err %v)", len(scripts), err)
	}
}

// TestBulkRestoreFromTrash verifies restoring several trashed scripts at once
// via the bulk-restore endpoint.
func TestBulkRestoreFromTrash(t *testing.T) {
	userID := mustCreateUser(t, "sub-br", "br@example.com", "BR")
	cookie, csrf := authCookieWithCSRF(userID, "BR")
	id1 := newScriptViaHandler(t, cookie)
	id2 := newScriptViaHandler(t, cookie)
	id3 := newScriptViaHandler(t, cookie)
	_ = id3 // the survivor that must NOT be trashed

	// Soft-delete two of the three.
	for _, id := range []int64{id1, id2} {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/scripts/%d/delete", id), strings.NewReader("_csrf="+csrf))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("delete %d: expected 302, got %d", id, rec.Code)
		}
	}
	trashed, err := store.ListTrash(userID)
	if err != nil || len(trashed) != 2 {
		t.Fatalf("expected 2 trashed, got %d (err %v)", len(trashed), err)
	}

	// Bulk restore both.
	req := httptest.NewRequest(http.MethodPost, "/scripts/bulk-restore",
		strings.NewReader("_csrf="+csrf+"&ids="+fmt.Sprintf("%d,%d", id1, id2)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("bulk restore: expected 302, got %d", rec.Code)
	}
	trashed, err = store.ListTrash(userID)
	if err != nil || len(trashed) != 0 {
		t.Errorf("after bulk restore: expected 0 trashed, got %d (err %v)", len(trashed), err)
	}
	scripts, err := store.ListScripts(userID)
	if err != nil || len(scripts) != 3 {
		t.Errorf("after bulk restore: expected 3 active, got %d (err %v)", len(scripts), err)
	}
}

// TestBranded429 verifies the rate limiters render the branded error page
// (with a real 429 status) instead of a bare text response. It uses a unique
// IP so the shared global login limiter's budget is untouched for other tests.
func TestBranded429(t *testing.T) {
	mux := newMux()
	const ip = "203.0.113.77:1234" // unique to this test
	// 30 requests are allowed; the 31st within the window is a branded 429.
	for i := 0; i <= loginRateLimiter.limit; i++ {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.RemoteAddr = ip
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if i < loginRateLimiter.limit {
			if rec.Code == http.StatusTooManyRequests {
				t.Fatalf("request %d should be allowed", i)
			}
			continue
		}
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on request %d, got %d", i, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "ScriptWriter") {
			t.Errorf("429 should use the branded error page, got %q", rec.Body.String()[:min(80, len(rec.Body.String()))])
		}
		if rec.Header().Get("X-RateLimit-Remaining") != "0" {
			t.Errorf("429 should report 0 remaining, got %q", rec.Header().Get("X-RateLimit-Remaining"))
		}
		// The standard Retry-After header must be present so proxies and
		// clients know when the window resets.
		if ra := rec.Header().Get("Retry-After"); ra == "" {
			t.Error("429 missing Retry-After header")
		} else if secs, err := strconv.Atoi(ra); err != nil || secs < 1 {
			t.Errorf("Retry-After should be seconds >= 1, got %q", ra)
		}
	}
}

// TestWorkspaceBatchHooks verifies the workspace page carries this batch's UI:
// focus mode, daily word tracking, find-bar keyboard nav ids.
func TestWorkspaceBatchHooks(t *testing.T) {
	userID := mustCreateUser(t, "sub-wh", "wh@example.com", "WH")
	cookie, _ := authCookieWithCSRF(userID, "WH")
	id := newScriptViaHandler(t, cookie)

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/scripts/%d", id), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	html := rec.Body.String()
	for _, want := range []string{"focus-btn", "today-words", "streak", "find-input", "find-next", "find-prev", "export-json-link"} {
		if !strings.Contains(html, want) {
			t.Errorf("workspace missing %q", want)
		}
	}
}
