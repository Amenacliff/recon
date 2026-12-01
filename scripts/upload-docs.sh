#!/usr/bin/env bash
# Log in and upload every PDF/JPG/PNG/HEIC in a folder through the API,
# 10 files per request. Nothing is deleted afterwards.
#
#   TEST_EMAIL=you@example.com TEST_PASSWORD='...' ./scripts/upload-docs.sh <folder>
#
# API_URL defaults to http://localhost:8080 (start it with `make api`).
set -uo pipefail

DIR="${1:?usage: upload-docs.sh <folder>}"
: "${TEST_EMAIL:?set TEST_EMAIL}"
: "${TEST_PASSWORD:?set TEST_PASSWORD}"
API="${API_URL:-http://localhost:8080}"

curl -sf "$API/healthz" >/dev/null || { echo "API not reachable at $API (run: make api)"; exit 1; }

LOGIN=$(curl -s -X POST "$API/v1/auth/login" -H 'Content-Type: application/json' \
  -d "$(printf '{"email":"%s","password":"%s"}' "$TEST_EMAIL" "$TEST_PASSWORD")")
TOKEN=$(printf '%s' "$LOGIN" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("token",""))')
[ -n "$TOKEN" ] || { echo "login failed: $LOGIN"; exit 1; }

FILES=()
while IFS= read -r f; do FILES+=("$f"); done < <(
  find "$DIR" -maxdepth 1 -type f \( -iname '*.pdf' -o -iname '*.jpg' -o -iname '*.jpeg' \
       -o -iname '*.png' -o -iname '*.heic' \) | sort)
echo "uploading ${#FILES[@]} files from $DIR"

for ((i = 0; i < ${#FILES[@]}; i += 10)); do
  ARGS=()
  for f in "${FILES[@]:i:10}"; do ARGS+=(-F "files=@$f"); done
  curl -s -X POST "$API/v1/documents" -H "Authorization: Bearer $TOKEN" "${ARGS[@]}" |
    python3 -c '
import json, sys
d = json.load(sys.stdin)
if "error" in d:
    print("  ERROR:", d["error"]); sys.exit(1)
for doc in d["documents"]:
    name = doc["filename"]
    flag = "duplicate (already uploaded)" if doc["duplicate"] else doc["status"]
    print(f"  {name:<52} {flag}")'
done
echo "done. The worker extracts them in the background; check with: make eval"
