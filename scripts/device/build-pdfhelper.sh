#!/bin/bash
# Build the PDF helper (readeros-pdf: C + static MuPDF).
#   scripts/device/build-pdfhelper.sh arm|arm64|host
# Needs the MuPDF libraries from scripts/device/build-mupdf.sh <target>.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="${1:?usage: build-pdfhelper.sh arm|arm64|host}"
M="$ROOT/third_party/src/mupdf-1.28.7-source"
LIBS="$ROOT/build/mupdf-$TARGET"
[ -f "$LIBS/libmupdf.a" ] || { echo "run scripts/device/build-mupdf.sh $TARGET first" >&2; exit 1; }
mkdir -p "$ROOT/build/bin/$TARGET"
OUT="$ROOT/build/bin/$TARGET/readeros-pdf"
case "$TARGET" in
  arm|arm64)
    "$ROOT/.toolchain/bin/$TARGET-cc" -O2 -static -I"$M/include" -o "$OUT" "$ROOT/native/pdfhelper/readeros-pdf.c" \
      "$LIBS/libmupdf.a" "$LIBS/libmupdf-third.a" -lm -Wl,--gc-sections -s ;;
  host)
    cc -O2 -I"$M/include" -o "$OUT" "$ROOT/native/pdfhelper/readeros-pdf.c" "$LIBS/libmupdf.a" "$LIBS/libmupdf-third.a" -lm ;;
  *) echo "unknown target $TARGET" >&2; exit 2 ;;
esac
ls -la "$OUT"
