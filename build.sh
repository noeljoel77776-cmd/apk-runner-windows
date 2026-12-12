#!/bin/bash
# Builds APK Runner for Windows (x64) and a Mac test build.
#   ./build.sh          -> dist/APKRunner.exe + dist/APKRunner-Windows.zip
#   ./build.sh --mac    -> also build/apkrunner-mac (for testing the same code on macOS)
#   ./build.sh --test   -> run the unit tests first
set -euo pipefail
cd "$(dirname "$0")"

if [[ " $* " == *" --test "* ]]; then
  go test ./...
fi

go vet . && GOOS=windows GOARCH=amd64 go vet .
mkdir -p dist build
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o dist/APKRunner.exe .
echo "built dist/APKRunner.exe"

rm -f dist/APKRunner-Windows.zip
(cd dist && cp ../README-Windows.txt "Read me.txt" && zip -q APKRunner-Windows.zip APKRunner.exe "Read me.txt" && rm "Read me.txt")
echo "built dist/APKRunner-Windows.zip"

if [[ " $* " == *" --mac "* ]]; then
  go build -o build/apkrunner-mac .
  echo "built build/apkrunner-mac (run with APKRUNNER_HOME=<test dir>)"
fi
