#!/usr/bin/env bash
# Signs a release's SHA256SUMS for the app's updates (internal/update):
#
#   UPDATE_SIGNING_KEY="$(cat key.pem)" scripts/sign-sums.sh files/SHA256SUMS
#
# The key is made once, on the maintainer's computer, and costs nothing:
#
#   openssl genpkey -algorithm ed25519 -out key.pem
#   openssl pkey -in key.pem -pubout | sed '1d;$d'
#
# key.pem is the repository's UPDATE_SIGNING_KEY secret, and a copy of it
# stays off GitHub: without it, no version already installed can update
# itself again. What the second line prints is the UPDATE_PUBLIC_KEY variable.
set -euo pipefail
sums="${1:?usage: sign-sums.sh <SHA256SUMS>}"
key="$(mktemp)"
trap 'rm -f "$key"' EXIT
printf '%s\n' "${UPDATE_SIGNING_KEY:?set UPDATE_SIGNING_KEY}" > "$key"
openssl pkeyutl -sign -rawin -inkey "$key" -in "$sums" -out "$sums.sig"
echo "signed $sums"
