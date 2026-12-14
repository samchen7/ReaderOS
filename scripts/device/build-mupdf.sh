#!/bin/bash
# Build the MuPDF static libraries used by the readeros-pdf helper.
#   scripts/device/build-mupdf.sh arm|arm64|host
# Output: build/mupdf-<target>/libmupdf.a and libmupdf-third.a
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="${1:?usage: build-mupdf.sh arm|arm64|host}"
SRC="$ROOT/third_party/src/mupdf-1.28.7-source"
OUT="$ROOT/build/mupdf-$TARGET"
# PDF only: no HTML/EPUB/XPS/SVG engines, no JavaScript, no OCR, no network.
# The base-14 fonts and one CJK fallback font stay embedded.
COMMON=(build=small HAVE_X11=no HAVE_GLUT=no HAVE_LIBCRYPTO=no HAVE_CURL=no HAVE_OBJCOPY=no
  html=no xps=no svg=no mujs=no extract=no brotli=no barcode=no tesseract=no
  tofu=yes tofu_cjk_ext=yes USE_SYSTEM_LIBS=no verbose=no)
JOBS="${JOBS:-8}"
case "$TARGET" in
  arm|arm64)
    B="$ROOT/.toolchain/bin"
    make -C "$SRC" -j"$JOBS" libs OS=Linux OUT="$OUT" \
      CC="$B/$TARGET-cc" CXX="$B/$TARGET-c++" AR="$B/$TARGET-ar" RANLIB="$B/$TARGET-ranlib" "${COMMON[@]}"
    ;;
  host)
    make -C "$SRC" -j"$JOBS" libs OUT="$OUT" "${COMMON[@]}"
    ;;
  *) echo "unknown target $TARGET" >&2; exit 2 ;;
esac
ls -la "$OUT"/libmupdf.a "$OUT"/libmupdf-third.a
