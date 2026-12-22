#!/bin/sh
# Posts the gm notify event on stdin to WEBHOOK_URL, signed with WEBHOOK_SECRET.
set -eu

: "${WEBHOOK_URL:?must be set}"
: "${WEBHOOK_SECRET:?must be set}"

# Stdin is buffered in a private (0600) file rather than a shell variable
# because command substitution strips trailing newlines; the signature must
# cover exactly the bytes that are posted.
body=$(mktemp)
trap 'rm -f "$body"' EXIT
cat >"$body"

# The key is read from the environment because command-line arguments are
# visible to every local user through ps and /proc/<pid>/cmdline.
signature=$(python3 -I -c '
import hashlib, hmac, os, sys
key = os.environb[b"WEBHOOK_SECRET"]
print(hmac.new(key, sys.stdin.buffer.read(), hashlib.sha256).hexdigest())
' <"$body")

curl -fsS -o /dev/null \
	-H 'Content-Type: application/json' \
	-H "X-Signature-256: sha256=${signature}" \
	--data-binary @- \
	"$WEBHOOK_URL" <"$body"
