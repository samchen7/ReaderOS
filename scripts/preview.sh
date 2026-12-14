#!/bin/bash
# The ReaderOS interface in a browser (see native/cmd/preview).
#   scripts/preview.sh [--fresh] [--addr 127.0.0.1:8138] [--once]
# Rebuilds and restarts by itself when a Go source file, the font or the
# power-off picture changes; the browser page reconnects. --once: no watching.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "$ROOT/scripts/device/goenv.sh"
ONCE=0 ARGS=()
for a in "$@"; do
  case "$a" in --once) ONCE=1 ;; *) ARGS+=("$a") ;; esac
done
BIN="$ROOT/build/preview/bin/readeros-preview"
mkdir -p "$(dirname "$BIN")"
PID=""

fingerprint() { # changes when a source file is added, removed or saved
  find "$ROOT/native/cmd" "$ROOT/native/internal" "$ROOT/device/assets" -type f \
    \( -name '*.go' -o -name '*.html' -o -name '*.ttf' -o -name '*.otf' -o -name '*.png' \) \
    -exec stat -f '%m %N' {} + 2>/dev/null | cksum
}
build() { (cd "$ROOT/native" && go build -o "$BIN.new" ./cmd/preview) && mv "$BIN.new" "$BIN"; }
start() { "$BIN" -root "$ROOT" ${ARGS[@]+"${ARGS[@]}"} & PID=$!; }
stop() { if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; PID=""; fi; }
trap 'stop; exit 0' INT TERM
trap 'stop' EXIT

build
if [ "$ONCE" = 1 ]; then exec "$BIN" -root "$ROOT" ${ARGS[@]+"${ARGS[@]}"}; fi
start
LAST="$(fingerprint)"
while :; do
  sleep 1
  NOW="$(fingerprint)"
  if [ "$NOW" != "$LAST" ]; then
    LAST="$NOW"
    echo "==> source changed, rebuilding"
    if build; then stop; start; else echo "==> build failed: the running preview is the last one that built"; fi
  elif ! kill -0 "$PID" 2>/dev/null; then
    echo "==> the preview ended; waiting for a source change"
    PID=""
    while [ "$(fingerprint)" = "$LAST" ]; do sleep 1; done
  fi
done
