#!/bin/sh
# Installs Drizzle ERD from GitHub Releases, for you only. Nothing needs root.
#   curl -fsSL https://raw.githubusercontent.com/tigawanna/drizzle-toolbox/main/scripts/install.sh | sh
# To pick a version, end the line with: sh -s -- erd-v0.1.0
set -eu

repo=tigawanna/drizzle-toolbox
releases=${DRIZZLE_ERD_RELEASES:-"https://github.com/$repo/releases/download"}
api=${DRIZZLE_ERD_API:-"https://api.github.com/repos/$repo/releases?per_page=50"}
tag=${1:-}

fail() { echo "$1" >&2; exit 1; }

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64 | Linux-amd64) asset=drizzle-erd-linux-amd64 ;;
  Darwin-*) asset=drizzle-erd-darwin-universal.zip ;;
  Linux-*) fail "Only 64-bit Intel and AMD builds are published for Linux." ;;
  *) fail "This script is for Linux and macOS. On Windows use install.ps1." ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

# Leaves the release's checksum for this platform in $expected, if it has one. The
# macOS build joins a release some minutes after the others, and its checksum last.
checksum_in() {
  curl -fsSL "$releases/$1/SHA256SUMS" -o "$tmp/SHA256SUMS" 2>/dev/null || return 1
  expected=$(awk -v name="$asset" '$2 == name { print $1 }' "$tmp/SHA256SUMS")
  [ -n "$expected" ]
}

if [ -n "$tag" ]; then
  checksum_in "$tag" || fail "$tag has no $asset. See https://github.com/$repo/releases"
else
  curl -fsSL "$api" -o "$tmp/releases.json" || fail "Could not reach GitHub."
  # The repository can hold other tools, so only this one's tags count. Digits and dots
  # alone leave out test releases such as erd-v0.2.0-rc.1.
  for candidate in $(grep -o '"tag_name": *"erd-v[0-9.]*"' "$tmp/releases.json" | cut -d'"' -f4); do
    if checksum_in "$candidate"; then tag=$candidate; break; fi
  done
  [ -n "$tag" ] || fail "No release has $asset yet. See https://github.com/$repo/releases"
fi

echo "Downloading Drizzle ERD ${tag#erd-v}..."
curl -fsSL "$releases/$tag/$asset" -o "$tmp/$asset" || fail "The download failed."
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$asset" | cut -d' ' -f1)
else
  actual=$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)
fi
[ "$actual" = "$expected" ] || fail "The download does not match its checksum, so nothing was installed."

if [ "$asset" = drizzle-erd-darwin-universal.zip ]; then
  apps=${DRIZZLE_ERD_APPS_DIR:-"$HOME/Applications"}
  mkdir -p "$apps"
  ditto -x -k "$tmp/$asset" "$tmp/app"
  rm -rf "$apps/Drizzle ERD.app"
  mv "$tmp/app/Drizzle ERD.app" "$apps/"
  echo "Installed $apps/Drizzle ERD.app"
  echo "For agents, the program is $apps/Drizzle ERD.app/Contents/MacOS/drizzle-erd"
  exit 0
fi

bin=${DRIZZLE_ERD_INSTALL_DIR:-"$HOME/.local/bin"}
share=${XDG_DATA_HOME:-"$HOME/.local/share"}
mkdir -p "$bin" "$share/applications" "$share/icons/hicolor/512x512/apps"
install -m 755 "$tmp/$asset" "$bin/drizzle-erd"

# The icon is only for looks, so doing without it is fine.
icon=applications-development
if curl -fsSL "https://raw.githubusercontent.com/$repo/$tag/apps/erd/build/appicon.png" -o "$tmp/icon.png" 2>/dev/null; then
  install -m 644 "$tmp/icon.png" "$share/icons/hicolor/512x512/apps/drizzle-erd.png"
  icon=drizzle-erd
fi
# Named after the app's GTK ID, so the dock can match the window to it.
cat > "$share/applications/com.tigawanna.drizzle-erd.desktop" <<ENTRY
[Desktop Entry]
Type=Application
Name=Drizzle ERD
Comment=See and edit a Drizzle schema as a diagram
Exec="$bin/drizzle-erd" %f
Icon=$icon
Terminal=false
Categories=Development;Database;
StartupWMClass=com.tigawanna.drizzle-erd
StartupNotify=true
ENTRY
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q "$share/applications" 2>/dev/null || true
echo "Installed $bin/drizzle-erd"

if ldd "$bin/drizzle-erd" 2>/dev/null | grep -q 'not found'; then
  echo "It still needs GTK 4 and WebKitGTK 6. On Ubuntu 24.04, Debian 13 or later:"
  echo "  sudo apt install libgtk-4-1 libwebkitgtk-6.0-4"
fi
case ":$PATH:" in
  *":$bin:"*) ;;
  *) echo "Add $bin to your PATH to start it by name." ;;
esac
