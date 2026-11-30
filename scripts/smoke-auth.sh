#!/usr/bin/env bash
# Smoke-test the auth endpoints against the database in .env (e.g. Supabase).
# Starts the API on a spare port, runs signup/login/me/logout/forgot-password,
# then stops it. Does NOT call reset-password, so the password is unchanged.
#
#   TEST_EMAIL=you@example.com TEST_PASSWORD='...' ./scripts/smoke-auth.sh
set -uo pipefail

: "${TEST_EMAIL:?set TEST_EMAIL}"
: "${TEST_PASSWORD:?set TEST_PASSWORD}"

cd "$(dirname "$0")/.."
set -a; . ./.env; set +a

PORT=18081
B="http://localhost:$PORT"
J='Content-Type: application/json'
TMP="$(mktemp -d)"
trap 'kill "$PID" 2>/dev/null; rm -rf "$TMP"' EXIT

(cd platform && go build -o "$TMP/api" ./cmd/api) || exit 1
API_ADDR=":$PORT" "$TMP/api" >"$TMP/api.log" 2>&1 &
PID=$!
for _ in $(seq 30); do curl -s "$B/healthz" >/dev/null && break; sleep 0.5; done

# Hide tokens in the output.
redact() { sed -E 's/"token":"([A-Za-z0-9_-]{6})[A-Za-z0-9_-]*"/"token":"\1…"/; s/token=[A-Za-z0-9_-]+/token=…/'; }
call() { curl -s -w "  [%{http_code}]\n" "$@" | redact; }
body() { printf '{"email":"%s","password":"%s"%s}' "$TEST_EMAIL" "$TEST_PASSWORD" "${1:-}"; }

echo "## signup";                  call -X POST "$B/v1/auth/signup" -H "$J" -d "$(body ',"name":"Test user"')"
echo "## login (wrong password)";  call -X POST "$B/v1/auth/login" -H "$J" \
                                     -d "$(printf '{"email":"%s","password":"definitely-wrong"}' "$TEST_EMAIL")"
echo "## login"
curl -s -X POST "$B/v1/auth/login" -H "$J" -d "$(body)" >"$TMP/login.json"
redact <"$TMP/login.json"; echo
TOKEN="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("token",""))' "$TMP/login.json")"

echo "## me";                      call "$B/v1/me" -H "Authorization: Bearer $TOKEN"
echo "## me (no token)";           call "$B/v1/me"
echo "## logout";                  call -X POST "$B/v1/auth/logout" -H "Authorization: Bearer $TOKEN"
echo "## me (after logout)";       call "$B/v1/me" -H "Authorization: Bearer $TOKEN"
echo "## forgot-password";         call -X POST "$B/v1/auth/forgot-password" -H "$J" \
                                     -d "$(printf '{"email":"%s"}' "$TEST_EMAIL")"

echo "## api log"
redact <"$TMP/api.log" | cut -c1-160
