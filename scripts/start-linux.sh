#!/bin/sh
# Start Splixo in the background without keeping the terminal open
cd "$(dirname "$0")"
chmod +x ./ethify-client 2>/dev/null || true
if command -v nohup >/dev/null 2>&1; then
    nohup ./ethify-client "$@" >/dev/null 2>&1 &
else
    ./ethify-client -daemon "$@"
fi
echo "Splixo started in the background."
