#!/bin/sh
# Builds this checkout and installs it for you as "Drizzle ERD (dev)", next to any
# released copy: its own command, launcher and window name.
#   pnpm erd:install             build and install, or update what is installed
#   pnpm erd:install --remove    take it away again
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
bin=${DRIZZLE_ERD_INSTALL_DIR:-"$HOME/.local/bin"}
share=${XDG_DATA_HOME:-"$HOME/.local/share"}
command=$bin/drizzle-erd-dev
# The name must equal the app's GTK ID (internal/buildinfo), or the dock shows a
# generic icon for the window.
launcher=$share/applications/com.tigawanna.drizzle-erd.dev.desktop
icon=$share/icons/hicolor/512x512/apps/drizzle-erd-dev.png

refresh() {
  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q "$share/applications" 2>/dev/null || true
}

if [ "${1:-}" = "--remove" ]; then
  rm -f "$command" "$launcher" "$icon"
  refresh
  echo "Removed Drizzle ERD (dev)."
  exit 0
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT INT TERM
echo "Building..."
(cd "$root/apps/erd" && go build -tags production -trimpath -ldflags "-s -w" -o "$work/drizzle-erd" .)
mkdir -p "$bin"
# install replaces the file instead of writing into it, so a running copy is unharmed.
install -m 755 "$work/drizzle-erd" "$command"
echo "Installed $command"

if [ "$(uname -s)" = Linux ]; then
  mkdir -p "$(dirname "$launcher")" "$(dirname "$icon")"
  install -m 644 "$root/apps/erd/build/appicon.png" "$icon"
  sed -e 's/^Name=.*/Name=Drizzle ERD (dev)/' -e "s|^Exec=.*|Exec=\"$command\" %f|" -e 's/^Icon=.*/Icon=drizzle-erd-dev/' \
    -e 's/^StartupWMClass=.*/&.dev/' "$root/apps/erd/build/linux/drizzle-erd.desktop" > "$launcher"
  refresh
  echo "It is in your app launcher as Drizzle ERD (dev)."
fi
case ":$PATH:" in
  *":$bin:"*) ;;
  *) echo "Add $bin to your PATH to start it by name." ;;
esac
