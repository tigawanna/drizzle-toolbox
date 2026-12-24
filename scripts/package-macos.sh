#!/bin/sh
# Builds "Drizzle ERD.app" for Apple Silicon and Intel, and zips it. Run on macOS:
#   scripts/package-macos.sh <version> <output.zip>
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <version> <output.zip>" >&2; exit 1; }
version=$1
output=$2
erd=$(CDPATH= cd -- "$(dirname -- "$0")/../apps/erd" && pwd)

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT INT TERM
app="$work/Drizzle ERD.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"

for arch in amd64 arm64; do
  (cd "$erd" && CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -tags production -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/tigawanna/drizzle-toolbox/apps/erd/internal/buildinfo.Version=$version" -o "$work/$arch" .)
done
lipo -create "$work/amd64" "$work/arm64" -output "$app/Contents/MacOS/drizzle-erd"
sed "s/__VERSION__/$version/" "$erd/build/darwin/Info.plist" > "$app/Contents/Info.plist"
cp "$erd/build/darwin/icons.icns" "$app/Contents/Resources/icons.icns"

# "-" is an ad-hoc signature. Apple Silicon refuses to run a program with none.
codesign --force --deep --sign - "$app"
rm -f "$output"
ditto -c -k --keepParent "$app" "$output"
echo "Packaged $output ($version)"
