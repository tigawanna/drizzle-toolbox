#!/bin/sh
# Packages the Linux release binary for Debian and Ubuntu:
#   scripts/package-linux-deb.sh <binary> <version>
# Writes <binary's folder>/drizzle-erd_<version>_amd64.deb.
#
# The program lands in /usr/bin, which root owns, so the app cannot update itself
# there. It links to the release page instead.
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <binary> <version>" >&2; exit 1; }
binary=$1
# dpkg sorts 1.0~rc.1 before 1.0, and 1.0-rc.1 after it.
version=$(echo "$2" | tr - '~')
build=$(CDPATH= cd -- "$(dirname -- "$0")/../apps/erd/build" && pwd)
output=$(dirname -- "$binary")/drizzle-erd_$2_amd64.deb

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT INT TERM
pkg=$work/drizzle-erd
chmod 755 "$work"

install -D -m 755 "$binary" "$pkg/usr/bin/drizzle-erd"
install -D -m 644 "$build/appicon.png" "$pkg/usr/share/icons/hicolor/512x512/apps/drizzle-erd.png"
# Named after the app's GTK ID, so the dock can match the window to it.
install -D -m 644 "$build/linux/drizzle-erd.desktop" "$pkg/usr/share/applications/com.tigawanna.drizzle-erd.desktop"
mkdir -p "$pkg/DEBIAN"
cat > "$pkg/DEBIAN/control" <<CONTROL
Package: drizzle-erd
Version: $version
Architecture: amd64
Maintainer: tigawanna <tigawanna@users.noreply.github.com>
Section: devel
Priority: optional
Installed-Size: $(du -sk "$pkg" | cut -f1)
Homepage: https://github.com/tigawanna/drizzle-toolbox
Depends: libc6 (>= 2.34), libgtk-4-1, libwebkitgtk-6.0-4, libsoup-3.0-0, libx11-6
Description: See and edit a Drizzle schema as a diagram
 Opens a Drizzle ORM project, draws its tables, writes edits back to the
 TypeScript, and browses the rows in its database.
CONTROL
dpkg-deb --build --root-owner-group "$pkg" "$output"
