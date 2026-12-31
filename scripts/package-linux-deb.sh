#!/bin/sh
set -eu

if [ "$#" -ne 4 ]; then
    echo "Usage: $0 <client-binary> <native-ui-binary> <version> <output-directory>" >&2
    exit 2
fi

CLIENT_BIN=$1
NATIVE_UI_BIN=$2
VERSION=$3
OUTPUT_DIR=$4

case "$VERSION" in
    *[!0-9A-Za-z.+~-]* | "")
        echo "Invalid Debian package version: $VERSION" >&2
        exit 2
        ;;
esac
if [ ! -f "$CLIENT_BIN" ]; then
    echo "Client binary not found: $CLIENT_BIN" >&2
    exit 1
fi
if [ ! -f "$NATIVE_UI_BIN" ]; then
    echo "GTK native UI binary not found: $NATIVE_UI_BIN" >&2
    exit 1
fi
command -v dpkg-deb >/dev/null 2>&1 || {
    echo "dpkg-deb is required to build the Linux installer." >&2
    exit 1
}

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT HUP INT TERM

PACKAGE_DIR="$STAGE/splixo"
install -d "$PACKAGE_DIR/DEBIAN" "$PACKAGE_DIR/usr/bin" \
    "$PACKAGE_DIR/usr/share/applications" "$PACKAGE_DIR/usr/share/doc/splixo" \
    "$PACKAGE_DIR/usr/share/splixo/browser-extension" \
    "$PACKAGE_DIR/usr/share/mime/packages" \
    "$PACKAGE_DIR/etc/chromium/native-messaging-hosts"
install -m 0755 "$CLIENT_BIN" "$PACKAGE_DIR/usr/bin/splixo-client"
install -m 0755 "$NATIVE_UI_BIN" "$PACKAGE_DIR/usr/bin/SplixoNative"
install -m 0644 "$REPO_ROOT/scripts/splixo.desktop" \
    "$PACKAGE_DIR/usr/share/applications/splixo.desktop"
install -m 0644 "$REPO_ROOT/browser-extension/native-host.json" \
    "$PACKAGE_DIR/etc/chromium/native-messaging-hosts/com.splixo.native_host.json"
cat > "$PACKAGE_DIR/usr/share/applications/splixo-torrent.desktop" <<'EOF'
[Desktop Entry]
Version=1.0
Type=Application
Name=Splixo Torrent
Exec=/usr/bin/splixo-client %U
Icon=network-wireless
Terminal=false
MimeType=application/x-bittorrent;x-scheme-handler/magnet;
NoDisplay=false
EOF
install -d "$PACKAGE_DIR/usr/share/mime/packages"
cat > "$PACKAGE_DIR/usr/share/mime/packages/splixo-torrent.xml" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<mime-info xmlns="http://www.freedesktop.org/standards/shared-mime-info">
  <mime-type type="application/x-bittorrent">
    <comment>BitTorrent metainfo file</comment>
    <glob pattern="*.torrent"/>
  </mime-type>
</mime-info>
EOF
install -m 0644 "$REPO_ROOT/README.md" "$PACKAGE_DIR/usr/share/doc/splixo/README.md"
install -m 0644 "$REPO_ROOT/LICENSE" "$PACKAGE_DIR/usr/share/doc/splixo/copyright"
install -m 0644 "$REPO_ROOT"/browser-extension/* "$PACKAGE_DIR/usr/share/splixo/browser-extension/"

cat > "$PACKAGE_DIR/DEBIAN/control" <<EOF
Package: splixo
Version: $VERSION
Section: net
Priority: optional
Architecture: amd64
Depends: libgtk-3-0, xdg-utils
Maintainer: A2L <DoctorSaab-001@users.noreply.github.com>
Description: Multi-adapter download and network manager
 Splixo can bind separate download connections to selected physical network
 adapters. The system-wide Wintun router is available on Windows only.
EOF

mkdir -p "$OUTPUT_DIR"
dpkg-deb --build --root-owner-group "$PACKAGE_DIR" "$OUTPUT_DIR/splixo_${VERSION}_amd64.deb"
echo "Built $OUTPUT_DIR/splixo_${VERSION}_amd64.deb"
