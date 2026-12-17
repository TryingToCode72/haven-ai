#!/usr/bin/env bash
# Builds Haven.exe (Windows) or haven (Linux) with the engine inside.
#   build/build.sh windows | linux
set -euo pipefail
TARGET="${1:-windows}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
if [ ! -f engine/engine.zip ] || [ "$(cat engine/TARGET 2>/dev/null)" != "$TARGET" ]; then build/build-engine.sh "$TARGET"; fi
mkdir -p dist
if [ "$TARGET" = windows ]; then
  (cd build && go run github.com/tc-hib/go-winres@v0.3.3 make --in winres.json --out ../rsrc --arch amd64)
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o dist/Haven.exe .
  ls -la dist/Haven.exe
else
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/haven .
  ls -la dist/haven
fi
