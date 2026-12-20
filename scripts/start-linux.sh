#!/bin/sh
# Start Splixo in the background without keeping the terminal open
cd "$(dirname "$0")"
chmod +x ./splixo-client 2>/dev/null || true
if command -v nohup >/dev/null 2>&1; then
    nohup ./splixo-client "$@" >/dev/null 2>&1 &
else
    ./splixo-client -daemon "$@"
fi
echo "Splixo started in the background."
