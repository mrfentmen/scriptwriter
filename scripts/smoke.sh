#!/usr/bin/env bash
#
# smoke.sh — automated smoke test against a running ScriptWriter server.
#
# Covers the public surface that needs no session: health, login page, legal
# pages, security headers, gzip, favicon/robots, branded 404, and share-link
# 404s. Authenticated flows are covered exhaustively by `go test ./...`; this
# script exists to prove a *deployed* instance is actually serving correctly.
#
# Usage:
#   scripts/smoke.sh [BASE_URL]     # default http://localhost:8080
#
# Exit code 0 = all checks passed; non-zero = first failing check name printed.

set -uo pipefail

BASE="${1:-http://localhost:8080}"
FAILED=0

check() {
  local name="$1" expected="$2" got="$3"
  if [ "$expected" != "$got" ]; then
    echo "FAIL $name (expected '$expected', got '$got')"
    FAILED=1
  else
    echo "ok   $name"
  fi
}

# 1. health
got=$(curl -s -o /dev/null -w '%{http_code}' "$BASE/healthz")
check "healthz 200" "200" "$got"

# 2. login page renders with ad slots (1 banner + 4 corners) + favicon
html=$(curl -s "$BASE/")
# 5 slots (1 banner + 4 corners) x 2 occurrences each (mailto href + link text)
check "login ad email" "10" "$(printf '%s' "$html" | grep -o 'contactae2000@gmail.com' | wc -l | tr -d ' ')"
check "login favicon" "1" "$(printf '%s' "$html" | grep -c 'favicon.svg')"

# 3. legal pages
check "privacy 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/privacy")"
check "terms 200" "200" "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/terms")"

# 4. security headers
headers=$(curl -s -D - -o /dev/null "$BASE/healthz")
check "nosniff" "1" "$(printf '%s' "$headers" | grep -ci 'x-content-type-options: nosniff')"
check "frame DENY" "1" "$(printf '%s' "$headers" | grep -ci 'x-frame-options: deny')"
check "referrer-policy" "1" "$(printf '%s' "$headers" | grep -ci 'referrer-policy: no-referrer')"
check "CSP" "1" "$(printf '%s' "$headers" | grep -ci 'content-security-policy')"

# 5. gzip
enc=$(curl -s -H 'Accept-Encoding: gzip' -D - -o /dev/null "$BASE/privacy" | tr -d '\r' | grep -i '^content-encoding' | awk '{print $2}')
check "gzip encoding" "gzip" "$enc"

# 6. static assets
check "favicon svg" "image/svg+xml" "$(curl -s -o /dev/null -w '%{content_type}' "$BASE/favicon.svg")"
check "robots disallow" "1" "$(curl -s "$BASE/robots.txt" | grep -c 'Disallow: /scripts')"

# 7. branded 404 on a bogus share link
check "share 404" "404" "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/share/does-not-exist")"
check "branded 404 page" "1" "$(curl -s "$BASE/share/does-not-exist" | grep -c 'Back to ScriptWriter')"

if [ "$FAILED" = "1" ]; then
  echo "SMOKE FAILED"
  exit 1
fi
echo "SMOKE PASSED"
