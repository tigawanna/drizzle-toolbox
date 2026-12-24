#!/bin/sh
# Signs the programs in a folder for the app's updater and lists every file's checksum:
#   UPDATER_SIGNING_KEY=... scripts/sign-release.sh dist
set -eu

[ $# -eq 1 ] || { echo "usage: $0 <folder>" >&2; exit 1; }
dist=$(CDPATH= cd -- "$1" && pwd)
erd=$(CDPATH= cd -- "$(dirname -- "$0")/../apps/erd" && pwd)

# Copies built with a public key refuse unsigned releases, so once there is a key, a
# missing secret has to stop the release.
if [ ! -s "$erd/internal/updater/updater-public-key.txt" ]; then
  echo "::warning::There is no updater key, so this release is only checked by checksum."
elif [ -z "${UPDATER_SIGNING_KEY:-}" ]; then
  echo "::error::Set the UPDATER_SIGNING_KEY repository secret."
  exit 1
else
  (cd "$erd" && go run ./cmd/release-sign sign "$dist"/drizzle-erd-*)
fi
cd "$dist"
rm -f SHA256SUMS
sums=$(sha256sum -- *) # held back, so that the file does not list itself
echo "$sums" | tee SHA256SUMS
