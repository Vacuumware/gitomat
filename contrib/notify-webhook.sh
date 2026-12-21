#!/bin/sh
# Posts the gm notify event on stdin to WEBHOOK_URL, signed with WEBHOOK_SECRET.
set -eu

: "${WEBHOOK_URL:?must be set}"
: "${WEBHOOK_SECRET:?must be set}"

# Command substitution strips the trailing newline, so the signature covers
# exactly the bytes that are posted.
body=$(cat)
signature=$(printf '%s' "$body" | openssl dgst -sha256 -hmac "$WEBHOOK_SECRET")

# openssl prints "<label>= <hex>"; the label differs between versions.
printf '%s' "$body" | curl -fsS -o /dev/null \
	-H 'Content-Type: application/json' \
	-H "X-Signature-256: sha256=${signature##* }" \
	--data-binary @- \
	"$WEBHOOK_URL"
