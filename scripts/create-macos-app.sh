#!/bin/sh
set -e

SRC_BIN="$1"
DEST_DIR="$2"
VER="${3:-1.3.0}"
NATIVE_UI_BIN="${4:-}"

if [ -z "$SRC_BIN" ] || [ -z "$DEST_DIR" ] || [ -z "$NATIVE_UI_BIN" ]; then
    echo "Usage: $0 <client_binary> <dest_dir> <version> <native_ui_binary>"
    exit 1
fi
if [ ! -f "$SRC_BIN" ] || [ ! -f "$NATIVE_UI_BIN" ]; then
    echo "Both the client and native UI binaries must exist." >&2
    exit 1
fi

APP_DIR="${DEST_DIR}/Splixo.app"
mkdir -p "${APP_DIR}/Contents/MacOS"
mkdir -p "${APP_DIR}/Contents/Resources"

cp "$SRC_BIN" "${APP_DIR}/Contents/MacOS/ethify-client"
chmod +x "${APP_DIR}/Contents/MacOS/ethify-client"
cp "$NATIVE_UI_BIN" "${APP_DIR}/Contents/MacOS/SplixoNative"
chmod +x "${APP_DIR}/Contents/MacOS/SplixoNative"

cat << EOF > "${APP_DIR}/Contents/Info.plist"
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleExecutable</key>
    <string>ethify-client</string>
    <key>CFBundleIdentifier</key>
    <string>org.thanhnguyen.ethify</string>
    <key>CFBundleName</key>
    <string>Splixo</string>
    <key>CFBundleDisplayName</key>
    <string>Splixo</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>${VER}</string>
    <key>CFBundleVersion</key>
    <string>${VER}</string>
    <key>LSMinimumSystemVersion</key>
    <string>12.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>LSUIElement</key>
    <false/>
</dict>
</plist>
EOF

echo "Created ${APP_DIR} successfully."
