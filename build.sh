#!/bin/sh
# Cross-build the Windows program from Linux or macOS.
set -e
cd "$(dirname "$0")"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-H windowsgui" -o RecRe.exe .
