#!/bin/bash
# Build the ReaderOS deployment packages.
#
#   scripts/device/build-packages.sh [--target arm|arm64|host] [--version V] [--out DIR]
#
#   --target arm     ARMv7 hard-float Linux (default; Kindle and most e-readers)
#   --target arm64   64-bit ARM Linux
#   --target host    this computer; only for the sandbox tests
#   --version V      release version (default: device/VERSION)
#   --out DIR        output directory (default: out/ for arm, build/pkg/<target>-<V> otherwise)
#
# Output: readeros-device.tar.gz, readeros-runtime.tar.gz, the install /
# update / rollback / recovery scripts, deploy.sh, verify-device.sh,
# ssh-test.sh, the two READMEs, manifest.json and SHA256SUMS.
#
# Nothing is downloaded: the Go dependencies are vendored and the runtime
# binaries come from build/bin/<target> (scripts/device/build-mupdf.sh,
# build-pdfhelper.sh and build-dropbear.sh).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET=arm VERSION="" OUT=""
while [ $# -gt 0 ]; do
  case $1 in
    --target) TARGET=$2; shift 2 ;;
    --version) VERSION=$2; shift 2 ;;
    --out) OUT=$2; shift 2 ;;
    -h|--help) sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
done
VERSION="${VERSION:-$(tr -d ' \n' <"$ROOT/device/VERSION")}"
RTV="$(tr -d ' \n' <"$ROOT/device/RUNTIME_VERSION")"
case "$VERSION" in *[!A-Za-z0-9._+-]*|"") echo "invalid version '$VERSION'" >&2; exit 2 ;; esac
. "$ROOT/scripts/device/goenv.sh"
case "$TARGET" in
  arm)   export GOOS=linux GOARCH=arm GOARM=7; ARCH=armv7 ;;
  arm64) export GOOS=linux GOARCH=arm64; ARCH=aarch64 ;;
  host)  ARCH="$(cd "$ROOT/native" && go run ./cmd/readeros arch)" ;;
  *) echo "unknown target $TARGET" >&2; exit 2 ;;
esac
if [ -z "$OUT" ]; then
  if [ "$TARGET" = arm ]; then OUT="$ROOT/out"; else OUT="$ROOT/build/pkg/$TARGET-$VERSION"; fi
fi
BIN="$ROOT/build/bin/$TARGET"
for f in readeros-pdf dropbearmulti; do
  [ -x "$BIN/$f" ] || { echo "missing $BIN/$f: build the runtime first (scripts/device/build-mupdf.sh, build-pdfhelper.sh, build-dropbear.sh $TARGET)" >&2; exit 1; }
done
BUILT_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
STAGE="$ROOT/build/stage/$TARGET-$VERSION"
# The stage is a build directory of this project, re-created on every run.
case "$STAGE" in "$ROOT"/build/stage/*) rm -rf "$STAGE" ;; esac
REL="$STAGE/readeros-$VERSION"
RT="$STAGE/readeros-runtime-$RTV"
mkdir -p "$REL/bin" "$REL/tools" "$REL/config" "$REL/services" "$REL/assets/licenses" "$RT/runtime" "$RT/licenses" "$OUT"

echo "==> ReaderOS $VERSION for $ARCH ($TARGET), runtime $RTV"
echo "==> Compiling"
( cd "$ROOT/native" && go build -trimpath -ldflags "-s -w -X readeros/internal/svc.Version=$VERSION" -o "$REL/bin/readeros" ./cmd/readeros )
MKRELEASE="$ROOT/build/stage/mkrelease"
( cd "$ROOT/native" && GOOS= GOARCH= GOARM= go build -o "$MKRELEASE" ./cmd/mkrelease )

echo "==> Staging the release"
cp "$ROOT"/device/tools/readeros "$ROOT"/device/tools/*.sh "$REL/tools/"
chmod 755 "$REL"/tools/* "$REL/bin/readeros"
cp -R "$ROOT/device/services/systemd" "$ROOT/device/services/upstart" "$ROOT/device/services/sysv" "$REL/services/"
chmod 644 "$REL"/services/systemd/* "$REL"/services/upstart/*
chmod 755 "$REL/services/sysv/readeros"
cp "$ROOT"/device/config/* "$REL/config/"
chmod 644 "$REL"/config/*
printf '%s\n' "$VERSION" >"$REL/assets/VERSION"
# pictures (device/assets/source/ holds what they were made from and stays out)
cp "$ROOT"/device/assets/*.png "$REL/assets/"
SRC="$ROOT/third_party/src"
cp "$SRC/mupdf-1.28.7-source/COPYING" "$REL/assets/licenses/MuPDF-AGPL-3.0.txt"
cp "$SRC/dropbear-2026.94/LICENSE" "$REL/assets/licenses/Dropbear-LICENSE.txt"
cp "$SRC/mupdf-1.28.7-source/resources/fonts/droid/NOTICE" "$REL/assets/licenses/DroidSansFallback-NOTICE.txt"
cp "$SRC/rime-pinyin-simp-koreader/LICENSE" "$REL/assets/licenses/Apache-2.0.txt"
cp "$SRC/rime-pinyin-simp-koreader/NOTICE" "$REL/assets/licenses/NOTICE-pinyin.txt"
for m in golang.org/x/image golang.org/x/sys golang.org/x/text; do
  [ -f "$ROOT/native/vendor/$m/LICENSE" ] && cp "$ROOT/native/vendor/$m/LICENSE" "$REL/assets/licenses/$(echo "$m" | tr '/' '-')-LICENSE.txt"
done
[ -f "$(go env GOROOT)/LICENSE" ] && cp "$(go env GOROOT)/LICENSE" "$REL/assets/licenses/Go-LICENSE.txt"
cat >"$REL/assets/THIRD-PARTY.txt" <<TXT
ReaderOS $VERSION contains or is distributed with:

  MuPDF 1.28.7 (PDF rendering, runtime/readeros-pdf)   GNU AGPL v3  - licenses/MuPDF-AGPL-3.0.txt
  Dropbear 2026.94 (SSH server, runtime/dropbearmulti)  MIT-style    - licenses/Dropbear-LICENSE.txt
  Droid Sans Fallback (embedded UI font)               Apache 2.0   - licenses/DroidSansFallback-NOTICE.txt
  rime-pinyin-simp (pinyin table of the keyboard)      Apache 2.0   - licenses/NOTICE-pinyin.txt, Apache-2.0.txt
  Go runtime and golang.org/x/{image,sys,text}         BSD 3-clause - licenses/Go-LICENSE.txt

MuPDF is licensed under the GNU Affero General Public License. Whoever
passes this package on has to offer the corresponding source code: the
unmodified MuPDF and Dropbear sources and the ReaderOS build scripts are in
third_party/ and scripts/device/ of the ReaderOS source tree.
TXT
cp "$REL"/assets/licenses/MuPDF-AGPL-3.0.txt "$REL"/assets/licenses/Dropbear-LICENSE.txt "$RT/licenses/"
find "$STAGE" -name '.DS_Store' -delete
find "$REL" "$RT" -type d -exec chmod 755 {} +
find "$REL/assets" "$RT/licenses" -type f -exec chmod 644 {} +

cp "$BIN/readeros-pdf" "$BIN/dropbearmulti" "$RT/runtime/"
chmod 755 "$RT"/runtime/*
"$MKRELEASE" -dir "$RT/runtime" -kind runtime -version "$RTV" -arch "$ARCH" -prefix runtime/ -built-at "$BUILT_AT" -out "$RT/runtime/manifest.json"
"$MKRELEASE" -dir "$REL" -kind device -version "$VERSION" -arch "$ARCH" -runtime "$RTV" -built-at "$BUILT_AT"

echo "==> Packing"
# ustar, owned by root, no macOS metadata: unpacks with BusyBox tar.
pack() { # TOP_DIR OUTPUT
  COPYFILE_DISABLE=1 tar --format ustar --uid 0 --gid 0 --uname root --gname root -cf - -C "$STAGE" "$1" | gzip -n -9 >"$2"
}
if ! COPYFILE_DISABLE=1 tar --format ustar --uid 0 --gid 0 --uname root --gname root -cf /dev/null -C "$STAGE" "readeros-$VERSION" 2>/dev/null; then
  # GNU tar spells the options differently
  pack() { tar --format=ustar --owner=root:0 --group=root:0 -cf - -C "$STAGE" "$1" | gzip -n -9 >"$2"; }
fi
pack "readeros-$VERSION" "$OUT/readeros-device.tar.gz"
pack "readeros-runtime-$RTV" "$OUT/readeros-runtime.tar.gz"

echo "==> Scripts"
# The stand-alone copies carry their function library inline, so that one
# file is enough to bootstrap an installation.
inline() { # SOURCE LIBRARY MARKER OUTPUT
  awk -v lib="$2" -v marker="$3" '
    index($0, marker) { print "# ---- " marker ": inlined function library ----"
                        while ((getline line < lib) > 0) print line
                        close(lib); print "# ---- end of the inlined library ----"; next }
    { print }' "$1" >"$4"
  chmod 755 "$4"
}
for s in readeros-install.sh readeros-rollback.sh readeros-recovery.sh; do
  inline "$ROOT/device/tools/$s" "$ROOT/device/tools/readeros-lib.sh" "@@LIB@@" "$OUT/$s"
done
cp "$ROOT/device/tools/readeros-update.sh" "$OUT/readeros-update.sh"
# Stand-alone by design: it runs from the device's USB storage.
cp "$ROOT/device/tools/readeros-usb-setup.sh" "$OUT/readeros-usb-setup.sh"
for s in deploy.sh verify-device.sh ssh-test.sh usb-stage.sh; do
  inline "$ROOT/device/host/$s" "$ROOT/device/host/host-lib.sh" "@@HOSTLIB@@" "$OUT/$s"
done
chmod 755 "$OUT"/*.sh
for s in "$OUT"/*.sh; do sh -n "$s"; done
for d in README-DEPLOYMENT.md README-RECOVERY.md; do
  [ -f "$ROOT/docs/device/$d" ] && cp "$ROOT/docs/device/$d" "$OUT/$d"
done

echo "==> manifest.json and SHA256SUMS"
sha() { shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1 || sha256sum "$1" | cut -d' ' -f1; }
size() { wc -c <"$1" | tr -d ' '; }
{
  printf '{\n  "name": "readeros",\n  "version": "%s",\n  "arch": "%s",\n  "runtime": "%s",\n  "builtAt": "%s",\n' "$VERSION" "$ARCH" "$RTV" "$BUILT_AT"
  printf '  "target": "%s",\n' "$( [ "$TARGET" = host ] && echo 'build machine (sandbox tests only)' || echo 'ARM Linux e-ink device (static binaries, no shared libraries)')"
  printf '  "components": {\n    "ui": "readeros (Go %s, static, embedded font)",\n    "pdf": "readeros-pdf (MuPDF 1.28.7, static)",\n    "ssh": "dropbearmulti (Dropbear 2026.94, static)"\n  },\n' "$(go env GOVERSION | sed 's/^go//')"
  printf '  "containsPrivateKeys": false,\n  "files": [\n'
  first=1
  for f in "$OUT"/*; do
    n=$(basename "$f")
    case $n in manifest.json|SHA256SUMS) continue ;; esac
    [ -f "$f" ] || continue
    [ "$first" = 1 ] || printf ',\n'
    first=0
    printf '    {"file": "%s", "bytes": %s, "sha256": "%s"}' "$n" "$(size "$f")" "$(sha "$f")"
  done
  printf '\n  ],\n  "release": '
  sed 's/^/  /' "$REL/manifest.json" | sed '1s/^  //'
  printf '  ,"runtimeBundle": '
  sed 's/^/  /' "$RT/runtime/manifest.json" | sed '1s/^  //'
  printf '}\n'
} >"$OUT/manifest.json"
( cd "$OUT" && for f in *; do [ -f "$f" ] && [ "$f" != SHA256SUMS ] && printf '%s  %s\n' "$(sha "$f")" "$f"; done >SHA256SUMS )

echo "==> Result: $OUT"
ls -la "$OUT"
