#!/bin/bash
# Pre-deployment test suite of the ReaderOS device package.
#
#   tests/device/predeploy.sh [--quick] [--keep] [--skip-go] [--only NAME]
#
#   --quick     fewer cold boots and power cuts
#   --keep      keep the sandbox directories for inspection
#   --skip-go   do not re-run the Go test suites
#   --only NAME run one group: static | package | go | install | ssh | restart |
#               update | rollback | crash | boot | power | resources | recovery | init
#               (groups after "install" need the sandbox and run "install" first)
#
# What runs where:
#   - the ARM binaries and the ARM packages in out/ are checked statically
#     (architecture, static linking, manifest, checksums, no private keys)
#   - everything that needs a running system uses a build of the same code for
#     this computer, installed into a sandbox directory with the same
#     deploy.sh / readeros-install.sh that are used on a device, with the
#     simulated hardware layer (PLATFORM=sim)
#
# Nothing is installed on this computer outside build/ and nothing is sent to
# any device.
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
QUICK=0 KEEP=0 SKIP_GO=0 ONLY=""
while [ $# -gt 0 ]; do
  case $1 in
    --quick) QUICK=1; shift ;;
    --keep) KEEP=1; shift ;;
    --skip-go) SKIP_GO=1; shift ;;
    --only) ONLY=$2; shift 2 ;;
    -h|--help) sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
done
. "$ROOT/scripts/device/goenv.sh"
# The sandbox lives under build/: the SSH server refuses key files below a
# world-writable directory such as /tmp, and UNIX socket paths must stay short.
WORK="$ROOT/build/sandbox"
REPORT="$ROOT/build/predeploy-report.txt"
OUT="$ROOT/out"
V1=1.0.0 V2=1.0.1 V3=1.0.2
PKG1="$ROOT/build/pkg/host-$V1" PKG2="$ROOT/build/pkg/host-$V2" PKG3="$ROOT/build/pkg/host-$V3"
KEYS="$WORK/keys"
SSH_OPTS="-o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=8 -o IdentitiesOnly=yes"

PASS=0 FAIL=0 GROUP=""
RESULTS=()
group() { GROUP=$1; printf '\n=== %s: %s\n' "$1" "$2"; }
pass() { PASS=$((PASS + 1)); printf '  PASS  %s\n' "$1"; RESULTS+=("PASS  [$GROUP] $1"); }
fail() { FAIL=$((FAIL + 1)); printf '  FAIL  %s%s\n' "$1" "${2:+  -- $2}"; RESULTS+=("FAIL  [$GROUP] $1${2:+  -- $2}"); }
info() { printf '  info  %s\n' "$1"; RESULTS+=("info  [$GROUP] $1"); }
expect() { local d=$1; shift; if "$@" >/dev/null 2>&1; then pass "$d"; else fail "$d"; fi; }
refute() { local d=$1; shift; if "$@" >/dev/null 2>&1; then fail "$d"; else pass "$d"; fi; }
want() { [ -z "$ONLY" ] || [ "$ONLY" = "$1" ]; }
jget() { python3 -c 'import json,sys
d=json.load(sys.stdin)
for k in sys.argv[1].split("."):
    d=d[int(k)] if isinstance(d,list) else d[k]
print(d)' "$1" 2>/dev/null; }
sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
free_port() { python3 -c 'import socket
s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
now_ms() { python3 -c 'import time; print(int(time.time()*1000))'; }

# ---- sandbox helpers ---------------------------------------------------------------------
SB="" PORT=""
SANDBOXES=()
new_sandbox() { # NAME [platform conf tweaks are done by the caller]
  SB="$WORK/$1"
  PORT=$(free_port)
  mkdir -p "$SB/etc/readeros" "$SB/mnt/user/Documents/Books"
  cp "$ROOT"/fixtures/books/*.pdf "$SB/mnt/user/Documents/Books/"
  # short timings so that failure paths are reached in seconds, not minutes
  sed -e "s/^SSH_PORTS=.*/SSH_PORTS=$PORT/" -e 's/^START_TIMEOUT_SEC=.*/START_TIMEOUT_SEC=8/' \
      -e 's/^HEALTH_INTERVAL_SEC=.*/HEALTH_INTERVAL_SEC=2/' -e 's/^RESTART_MIN_MS=.*/RESTART_MIN_MS=200/' \
      -e 's/^RESTART_MAX_MS=.*/RESTART_MAX_MS=1500/' -e 's/^CRASH_LIMIT=.*/CRASH_LIMIT=3/' \
      "$ROOT/device/config/readeros.conf" >"$SB/etc/readeros/readeros.conf"
  SANDBOXES+=("$SB")
}
ros() { READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros" "$@"; }
tool() { local t=$1; shift; READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/$t" "$@"; }
ui() { ros ctl state | jget "state.$1"; }
appinfo() { ros ctl state | jget "$1"; }
child() { jget childPid <"$SB/var/run/readeros/$1.state.json"; }
suppid() { cat "$SB/var/run/readeros/$1.pid" 2>/dev/null; }
wait_ok() { local n=0; until ros status >/dev/null 2>&1; do n=$((n + 1)); [ "$n" -lt "$1" ] || return 1; sleep 1; done; }
wait_for() { # SECONDS COMMAND...
  local limit=$1 n=0; shift
  until "$@" >/dev/null 2>&1; do n=$((n + 1)); [ "$n" -lt $((limit * 4)) ] || return 1; sleep 0.25; done
}
healthy() { ros status >/dev/null 2>&1; }
view_is() { [ "$(ui View)" = "$1" ]; }
books_is() { [ "$(appinfo books)" = "$1" ]; }
current_is() { [ "$(readlink "$SB/opt/readeros/current")" = "releases/$1" ]; }
role_is() { [ "$(READEROS_ROOT="$SB" "$SB/opt/readeros/recovery/readeros" ctl ping 2>/dev/null | jget role)" = "$1" ]; }
replaced() { local c; c=$(child "$1"); [ -n "$c" ] && [ "$c" != 0 ] && [ "$c" != "$2" ]; }   # SERVICE OLD_PID
restarted() { replaced "$1" "$2" && healthy; }
ssh_sb() { ssh $SSH_OPTS -i "$KEYS/id_ed25519" -p "$PORT" "$USER@127.0.0.1" "$@"; }
deploy() { # PKG_DIR [options] -> exit code; output in $WORK/deploy.log
  local pkg=$1; shift
  "$pkg/deploy.sh" --local-root "$SB" --authorized-keys "$KEYS/id_ed25519.pub" "$@" >"$WORK/deploy.log" 2>&1
}
stop_sandbox() { # everything, like pulling the plug but orderly
  [ -x "$1/opt/readeros/tools/readeros-boot.sh" ] && READEROS_ROOT="$1" sh "$1/opt/readeros/tools/readeros-boot.sh" stop --all >/dev/null 2>&1
  pkill -9 -f "$1/opt/readeros" 2>/dev/null
  return 0
}
power_cut() { pkill -9 -f "$SB/opt/readeros" 2>/dev/null; sleep 0.3; }
wipe_run() { # /var/run is volatile: gone after a power cycle
  local f; for f in "$SB"/var/run/readeros/* "$SB"/var/run/readeros/.[!.]*; do [ -e "$f" ] && rm -f "$f"; done; return 0
}
boot() { READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-boot.sh" start >/dev/null 2>&1; }
data_ok() { # every JSON file of the reading data parses
  python3 - "$SB/var/lib/readeros" <<'PY'
import json, os, sys
bad = []
for base, dirs, files in os.walk(sys.argv[1]):
    if '/cache' in base or '/backups' in base: continue
    for f in files:
        if f.endswith('.json'):
            try: json.load(open(os.path.join(base, f), encoding='utf-8'))
            except Exception as e: bad.append(os.path.join(base, f) + ': ' + str(e))
print('\n'.join(bad))
sys.exit(1 if bad else 0)
PY
}
open_first_book() { # leaves the reader open on page 1; prints the book id
  local id
  ros ctl key home >/dev/null 2>&1; ros ctl key home >/dev/null 2>&1
  ros ctl tap-id tab:library >/dev/null 2>&1
  ros ctl tap-id category:book >/dev/null 2>&1
  id=$(ros ctl hits | python3 -c 'import json,sys; print(sorted(k for k in json.load(sys.stdin) if k.startswith("book:"))[0])')
  ros ctl tap-id "$id" >/dev/null
  wait_for 5 view_is detail
  ros ctl tap-id detail:restart >/dev/null
  local n=0; until [ "$(ui View)" = reader ] && [ "$(ui Loading)" = False ]; do n=$((n + 1)); [ "$n" -lt 40 ] || break; sleep 0.25; done
  printf '%s\n' "${id#book:}"
}

cleanup() {
  for s in "${SANDBOXES[@]:-}"; do [ -n "$s" ] && stop_sandbox "$s"; done
  if [ "$KEEP" = 0 ]; then case "$WORK" in "$ROOT"/build/sandbox) rm -rf "$WORK" ;; esac; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

case "$WORK" in "$ROOT"/build/sandbox) pkill -9 -f "$WORK/" 2>/dev/null; rm -rf "$WORK" ;; esac
mkdir -p "$WORK" "$KEYS"
# A throw-away key pair for the sandbox SSH tests. It is created here, used
# here and deleted with the sandbox; it is never part of a package.
ssh-keygen -q -t ed25519 -N "" -C readeros-sandbox-test -f "$KEYS/id_ed25519"
ssh-keygen -q -t ed25519 -N "" -C not-authorized -f "$KEYS/other"

echo "ReaderOS pre-deployment tests ($(date -u +%Y-%m-%dT%H:%M:%SZ))"
echo "==> Building: ARM packages (out/) and three host releases for the sandbox"
bash "$ROOT/scripts/device/build-packages.sh" --target arm >"$WORK/build-arm.log" 2>&1 || { tail -20 "$WORK/build-arm.log"; echo "ARM build failed"; exit 1; }
for v in $V1 $V2 $V3; do
  bash "$ROOT/scripts/device/build-packages.sh" --target host --version "$v" >"$WORK/build-host-$v.log" 2>&1 || { tail -20 "$WORK/build-host-$v.log"; echo "host build $v failed"; exit 1; }
done
HOSTBIN="$ROOT/build/stage/host-$V1/readeros-$V1/bin/readeros"
( cd "$ROOT/native" && go build -o "$WORK/elfcheck" ./cmd/elfcheck ) || exit 1

# ============================================================================================
if want static; then
group static "ARM architecture compatibility and shared library dependencies"
X="$WORK/arm"; mkdir -p "$X"
gzip -dc "$OUT/readeros-device.tar.gz" | tar -xf - -C "$X"
gzip -dc "$OUT/readeros-runtime.tar.gz" | tar -xf - -C "$X"
ARM_REL=$(ls -d "$X"/readeros-[0-9]*)
ARM_RT=$(ls -d "$X"/readeros-runtime-*)
for f in "$ARM_REL/bin/readeros" "$ARM_RT/runtime/readeros-pdf" "$ARM_RT/runtime/dropbearmulti"; do
  n=$(basename "$f")
  line=$("$WORK/elfcheck" "$f")
  case $line in *"class=32 endian=little machine=ARM type=EXEC"*) pass "$n is a 32-bit little-endian ARM executable" ;; *) fail "$n: wrong architecture" "$line" ;; esac
  case $line in *"interp=none needed=none dynamic_segment=false static=yes"*) pass "$n is statically linked: no interpreter, no shared library needed" ;; *) fail "$n is not static" "$line" ;; esac
  case $line in
    *"cpu_arch=v7 "*"float_abi=hard"*) pass "$n targets ARMv7 with hardware floating point ($(echo "$line" | sed 's/.*fpu=\([^ ]*\).*/\1/'))" ;;
    *"cpu_arch=unrecorded"*) info "$n carries no ARM build attributes (Go binary, built with GOARCH=arm GOARM=7)" ;;
    *) fail "$n: unexpected CPU attributes" "$line" ;;
  esac
done
if grep -q 'GOARM=7' "$ROOT/scripts/device/build-packages.sh"; then pass "the UI binary is built for GOOS=linux GOARCH=arm GOARM=7 (ARMv7, VFPv3)"; else fail "GOARM setting not found in the build script"; fi
refute "the release contains no Node.js, browser or desktop runtime" sh -c "find '$ARM_REL' '$ARM_RT' -type f | grep -E -i '(node|chrom|electron|webkit|\\.js\$|\\.html\$|\\.so(\\.|\$))'"
expect "the binaries of this computer's build are not in the ARM package" sh -c "! '$ARM_REL/bin/readeros' version"
size_kb=$(( ( $(wc -c <"$ARM_REL/bin/readeros") + $(wc -c <"$ARM_RT/runtime/readeros-pdf") + $(wc -c <"$ARM_RT/runtime/dropbearmulti") ) / 1024 ))
info "unpacked size of the three executables: $size_kb kB (UI $(( $(wc -c <"$ARM_REL/bin/readeros") / 1024 )) kB, PDF engine $(( $(wc -c <"$ARM_RT/runtime/readeros-pdf") / 1024 )) kB, SSH $(( $(wc -c <"$ARM_RT/runtime/dropbearmulti") / 1024 )) kB)"
fi

# ============================================================================================
if want package; then
group package "Package and root file system layout integrity"
X="$WORK/arm-pkg"; mkdir -p "$X"
for f in readeros-device.tar.gz readeros-runtime.tar.gz readeros-install.sh readeros-update.sh readeros-rollback.sh readeros-recovery.sh readeros-usb-setup.sh deploy.sh verify-device.sh usb-stage.sh README-DEPLOYMENT.md README-RECOVERY.md manifest.json SHA256SUMS; do
  expect "deliverable present: $f" test -s "$OUT/$f"
done
expect "SHA256SUMS matches every file in out/" sh -c "cd '$OUT' && shasum -a 256 -c SHA256SUMS"
expect "manifest.json is valid JSON and lists the package checksums" python3 - "$OUT" <<'PY'
import json, hashlib, sys, os
out = sys.argv[1]
m = json.load(open(os.path.join(out, 'manifest.json')))
assert m['version'] and m['arch'] == 'armv7' and m['containsPrivateKeys'] is False
for f in m['files']:
    data = open(os.path.join(out, f['file']), 'rb').read()
    assert len(data) == f['bytes'] and hashlib.sha256(data).hexdigest() == f['sha256'], f['file']
names = {f['file'] for f in m['files']}
assert {'readeros-device.tar.gz', 'readeros-runtime.tar.gz', 'deploy.sh', 'readeros-install.sh'} <= names
PY
for t in readeros-device.tar.gz readeros-runtime.tar.gz; do
  listing=$(gzip -dc "$OUT/$t" | tar -tvf - 2>/dev/null)
  if printf '%s\n' "$listing" | awk '{print substr($1,1,1)}' | grep -qv '^[-d]$'; then fail "$t contains links or device nodes"; else pass "$t contains only regular files and directories"; fi
  if gzip -dc "$OUT/$t" | tar -tf - | grep -E '^/|(^|/)\.\.(/|$)' >/dev/null; then fail "$t has absolute or parent paths"; else pass "$t has no absolute or parent-directory paths"; fi
  if printf '%s\n' "$listing" | awk '{print $3 "/" $4}' | sort -u | grep -qv '^root/'; then fail "$t: files not owned by root" "$(printf '%s\n' "$listing" | awk '{print $3 "/" $4}' | sort -u | tr '\n' ' ')"; else pass "$t: every entry is owned by root"; fi
  if gzip -dc "$OUT/$t" | tar -tf - | grep -E '(\._|\.DS_Store|PaxHeader)' >/dev/null; then fail "$t carries macOS metadata"; else pass "$t carries no macOS metadata (unpacks cleanly with BusyBox tar)"; fi
  gzip -dc "$OUT/$t" | tar -xf - -C "$X"
done
REL=$(ls -d "$X"/readeros-[0-9]*); RT=$(ls -d "$X"/readeros-runtime-*)
mkdir -p "$X/merged"; cp -R "$REL/." "$X/merged/"; cp -R "$RT/runtime" "$X/merged/runtime"
if out=$("$HOSTBIN" verify-release "$X/merged" 2>&1); then pass "every file of the unpacked release matches its manifest ($out)"; else fail "verify-release" "$out"; fi
printf 'x' >>"$X/merged/tools/readeros-boot.sh"
refute "a modified file is detected by verify-release" "$HOSTBIN" verify-release "$X/merged"
for f in bin/readeros tools/readeros tools/readeros-lib.sh tools/readeros-boot.sh tools/readeros-gate.sh tools/readeros-install.sh tools/readeros-update.sh \
         tools/readeros-rollback.sh tools/readeros-recovery.sh services/systemd/readeros.service services/systemd/readeros-hardware.service \
         services/systemd/readeros-ssh.service services/upstart/readeros.conf services/upstart/readeros-hardware.conf services/upstart/readeros-ssh.conf \
         services/upstart/readeros-gate.conf services/upstart/readeros-shutdown.conf tools/readeros-shutdown.sh services/sysv/readeros config/readeros.conf config/layout.conf.kindle config/layout.conf.generic \
         config/device.conf.kindle config/device.conf.generic assets/licenses/MuPDF-AGPL-3.0.txt assets/THIRD-PARTY.txt assets/poweroff.png; do
  [ -f "$REL/$f" ] || fail "release file missing: $f"
done
pass "the release has its binary, tools, service files for systemd / upstart / SysV, configuration templates and licences"
bad=""
for f in "$REL"/bin/readeros "$REL"/tools/* "$RT"/runtime/readeros-pdf "$RT"/runtime/dropbearmulti "$REL"/services/sysv/readeros; do [ -x "$f" ] || bad="$bad $(basename "$f")"; done
[ -z "$bad" ] && pass "programs and scripts are executable (mode 755)" || fail "not executable:$bad"
# private keys: by file name and by content of every text file
if find "$X" "$OUT" -type f \( -name '*host_key*' -o -name 'id_rsa' -o -name 'id_ed25519' -o -name 'id_ecdsa' -o -name '*.pem' -o -name 'authorized_keys' \) | grep -q .; then fail "a key file is in the package"; else pass "no host key, user key or authorized_keys file is shipped"; fi
if grep -rIl -- '-----BEGIN [A-Z ]*PRIVATE KEY-----' "$X" "$OUT" 2>/dev/null | grep -v -e 'readeros-install.sh' -e 'readeros-recovery.sh' -e 'deploy.sh' | grep -q .; then fail "private key material found in a text file"; else pass "no private key material in any packaged text file"; fi
hashpat='\$[0-9a-z]+\$[./A-Za-z0-9]{8,}\$'
if find "$X" -name shadow | grep -q . || grep -rIEq "$hashpat" "$X" "$OUT"/*.sh; then fail "a password hash or shadow file is shipped"; else pass "no password hash is shipped (no shadow file, no hash in a script)"; fi
bad=""
for f in "$REL"/tools/* "$REL"/services/sysv/readeros "$OUT"/*.sh; do
  sh -n "$f" 2>/dev/null || bad="$bad $(basename "$f")(sh)"
  dash -n "$f" 2>/dev/null || bad="$bad $(basename "$f")(dash)"
done
[ -z "$bad" ] && pass "every shell script parses with sh and dash (POSIX, BusyBox ash compatible syntax)" || fail "shell syntax:$bad"
uses=$(grep -n 'rm -rf' "$REL"/tools/* "$OUT"/*.sh | grep -v '^[^:]*:[0-9]*:[[:space:]]*#')
n=$(printf '%s\n' "$uses" | grep -c 'readeros-lib.sh:')
other=$(printf '%s\n' "$uses" | grep -v -e 'readeros-lib.sh:' -e 'case \$st_item' | grep -vc '"$RELEASES_DIR/.trash/"\*) rm -rf "$st_item"')
where="lib:$n other:$other "
if [ "$n" = 1 ] && [ "$other" = 0 ] && grep -q '"$RELEASES_DIR/.trash/"\*) rm -rf "$st_item"' "$REL/tools/readeros-lib.sh"; then
  pass "the only recursive delete is safe_trash_empty, guarded to <base>/releases/.trash"
else fail "unexpected rm -rf in the device or host scripts" "$n in: $where"; fi
bad=""
for f in "$REL"/services/systemd/*.service "$REL"/services/upstart/*.conf "$REL"/services/sysv/readeros; do
  s=$(sed -e 's|@BASE@|/opt/readeros|g' -e 's|@START_EVENT@|started filesystems|g' -e 's|@STOP_EVENT@|stopping filesystems|g' "$f")
  printf '%s' "$s" | grep -q '@[A-Z_]*@' && bad="$bad $(basename "$f")(placeholder)"
  printf '%s' "$s" | grep -q '/opt/readeros/tools/readeros' || bad="$bad $(basename "$f")(no tool path)"
done
[ -z "$bad" ] && pass "service files resolve to /opt/readeros/tools/... with no placeholder left" || fail "service files:$bad"
for u in readeros readeros-hardware readeros-ssh; do
  grep -q '^Restart=always' "$REL/services/systemd/$u.service" && grep -q '^respawn' "$REL/services/upstart/$u.conf" || fail "$u is not restarted automatically by the init system"
done
pass "all three services are restarted by systemd (Restart=always) and upstart (respawn)"
refute "readeros-ssh.service does not depend on the UI or hardware service" grep -E '^(After|Requires|Wants|BindsTo|PartOf)=.*readeros' "$REL/services/systemd/readeros-ssh.service"
expect "the SSH server binary answers its version (host build of the same source)" "$ROOT/build/bin/host/dropbearmulti" dropbear -V
expect "the Dropbear in the package looks for tools in /opt/readeros/tools" sh -c "strings '$RT/runtime/dropbearmulti' | grep -q '^/opt/readeros/tools:'"
fi

# ============================================================================================
if want go && [ "$SKIP_GO" = 0 ]; then
group go "Unit and functional tests of the device code (PDF, touch, keys, e-ink refresh, Wi-Fi, sleep)"
mkdir -p "$WORK/gotmp"
( cd "$ROOT/native" && READEROS_TEST_TMP="$WORK/gotmp" go test -count=1 -v ./... ) >"$WORK/go-test.log" 2>&1
rc=$?
npass=$(grep -c '^ *--- PASS' "$WORK/go-test.log"); nfail=$(grep -c '^ *--- FAIL' "$WORK/go-test.log")
[ "$rc" = 0 ] && pass "go test ./...: $npass tests passed, $nfail failed" || fail "go test ./..." "$npass passed, $nfail failed (see build/sandbox/go-test.log with --keep)"
grep '^\(ok\|FAIL\|---\ FAIL\)' "$WORK/go-test.log" | sed 's/^/        /'
named() { if grep -q -- "--- PASS: $2" "$WORK/go-test.log"; then pass "$1 ($2)"; else fail "$1 ($2)"; fi; }
named "PDF opens and pages turn by touch and by the hardware keys" TestOpenPDFAndTurnPages
named "piano scores are shown as three overlapping parts" TestScoreThreeOverlappingParts
named "touch: bounce and stale taps are filtered" TestTouchBounceAndStaleTaps
named "e-ink: full, partial and fast refreshes are chosen as designed" TestEinkRefreshBehaviour
named "brightness, Wi-Fi scan / connect / disconnect, battery and USB mode" TestBrightnessWifiBatteryUSB
named "sleep and wake" TestSleepWake
named "rotation and landscape layout" TestRotationAndLandscapeLayout
named "search" TestSearch
named "text selection, highlight and note" TestSelectHighlightAndNote
named "handwriting on scanned pages" TestScannedPageHandwriting
named "notes list and TXT / Markdown / JSON export" TestNotesListAndExport
named "restart keeps positions, notes, bookmarks and handwriting" TestRestartKeepsEverything
named "a crash of the PDF engine is recovered" TestPDFHelperCrashIsRecovered
named "reading works while the hardware service is down" TestReadingWorksWithoutHardwareService
named "the recovery screen works without library and hardware service" TestRecoveryOnlyWithoutLibraryOrHardware
named "supervisor: crash restart" TestSupervisorRestartsACrashedProcess
named "supervisor: start timeout" TestSupervisorBacksOffAndStartTimeout
named "supervisor: hung process is restarted" TestSupervisorRestartsWhenHealthChecksFail
named "supervisor: crash loop falls back to recovery" TestSupervisorCrashLoopFallsBackToRecovery
named "log rotation bounds the disk usage" TestLogRotationKeepsTheDiskUsageBounded
named "the release switch is atomic" TestSwitchLinkIsAtomic
fi

# ============================================================================================
NEED_SANDBOX=0
for g in install ssh restart update rollback crash boot power resources recovery; do want "$g" && NEED_SANDBOX=1; done
if [ "$NEED_SANDBOX" = 1 ]; then
group install "Fresh install with deploy.sh, boot to the library"
new_sandbox main
"$PKG1/deploy.sh" --local-root "$SB" --authorized-keys "$KEYS/id_ed25519.pub" --dry-run >"$WORK/dry.log" 2>&1
if [ $? = 0 ] && [ ! -e "$SB/opt" ] && [ ! -e "$SB/var" ]; then pass "deploy.sh --dry-run checks everything and changes nothing"; else fail "dry run" "$(tail -3 "$WORK/dry.log")"; fi
"$PKG1/deploy.sh" --local-root "$SB" --authorized-keys "$KEYS/id_ed25519" >"$WORK/priv.log" 2>&1
if [ $? = 1 ] && grep -q 'PRIVATE key' "$WORK/priv.log" && [ ! -e "$SB/opt" ]; then pass "deploy.sh refuses a private key as --authorized-keys before touching the device"; else fail "private key not refused" "$(tail -2 "$WORK/priv.log")"; fi
# a damaged upload
mkdir -p "$WORK/damaged"; cp "$PKG1"/* "$WORK/damaged/"
python3 - "$WORK/damaged/readeros-device.tar.gz" <<'PY'
import sys
p = sys.argv[1]; d = bytearray(open(p, 'rb').read()); d[len(d)//2] ^= 0xFF; open(p, 'wb').write(d)
PY
"$WORK/damaged/deploy.sh" --local-root "$SB" --authorized-keys "$KEYS/id_ed25519.pub" >"$WORK/damaged.log" 2>&1
if [ $? = 1 ] && grep -q 'does not match SHA256SUMS' "$WORK/damaged.log" && [ ! -e "$SB/opt" ]; then pass "a damaged package is refused by its SHA-256 before the upload"; else fail "damaged package not refused" "$(tail -2 "$WORK/damaged.log")"; fi
# the installer itself checks again on the device
mkdir -p "$SB/var/tmp/s"; cp "$WORK/damaged/readeros-device.tar.gz" "$PKG1/readeros-runtime.tar.gz" "$SB/var/tmp/s/"
READEROS_ROOT="$SB" sh "$PKG1/readeros-install.sh" --package "$SB/var/tmp/s/readeros-device.tar.gz" --package-sha256 "$(sha "$PKG1/readeros-device.tar.gz")" \
  --runtime "$SB/var/tmp/s/readeros-runtime.tar.gz" --authorized-keys "$KEYS/id_ed25519.pub" >"$WORK/damaged2.log" 2>&1
if [ $? = 1 ] && grep -q 'SHA-256 mismatch' "$WORK/damaged2.log" && [ ! -e "$SB/opt/readeros/current" ]; then pass "the installer on the device refuses an upload whose SHA-256 is wrong; nothing is activated"; else fail "installer accepted a damaged upload" "$(tail -2 "$WORK/damaged2.log")"; fi
rm -f "$SB"/var/tmp/s/*; rmdir "$SB/var/tmp/s"
# the ARM package on this (non-ARM) sandbox machine
"$OUT/deploy.sh" --local-root "$SB" --authorized-keys "$KEYS/id_ed25519.pub" >"$WORK/arch.log" 2>&1
if [ $? = 1 ] && grep -q 'built for armv7 but the device CPU is' "$WORK/arch.log" && [ ! -e "$SB/opt/readeros/current" ]; then pass "a package for another CPU architecture is refused before the upload"; else fail "architecture mismatch not refused" "$(tail -2 "$WORK/arch.log")"; fi
# no key at all
READEROS_ROOT="$SB" sh "$PKG1/readeros-install.sh" --package "$PKG1/readeros-device.tar.gz" --runtime "$PKG1/readeros-runtime.tar.gz" >"$WORK/nokey.log" 2>&1
if [ $? = 1 ] && grep -q 'no SSH public key is installed' "$WORK/nokey.log" && [ ! -e "$SB/opt/readeros/current" ]; then pass "a first install without any public key is refused (nobody could log in)"; else fail "install without key not refused" "$(tail -2 "$WORK/nokey.log")"; fi

t0=$(now_ms)
deploy "$PKG1"; rc=$?
t1=$(now_ms)
[ "$rc" = 0 ] && pass "deploy.sh installs release $V1 (exit 0, $(( (t1 - t0) / 1000 )) s including all checks)" || { fail "deploy.sh exit code $rc" "$(tail -5 "$WORK/deploy.log")"; cat "$WORK/deploy.log"; }
for stepname in "Checking the packages" "Checking SSH" "Checking the device" "Uploading" "Verifying the packages (SHA-256)" "Backing up the reading data" "Activating release" "Boot services" "Starting the services" "Checking the services" "Checking UI, library, PDF, touch, keys, brightness and Wi-Fi" "Removing the upload" "Verifying over a new connection"; do
  grep -q "$stepname" "$WORK/deploy.log" || fail "deploy step missing in the output: $stepname"
done
pass "deploy.sh ran every step: package check, SSH, device check, upload, SHA-256, backup, switch, services, health checks, cleanup"
expect "current -> releases/$V1 (symbolic link)" test "$(readlink "$SB/opt/readeros/current")" = "releases/$V1"
for d in opt/readeros/releases/$V1/bin opt/readeros/recovery opt/readeros/tools etc/readeros var/lib/readeros var/log/readeros mnt/user/Documents/Books mnt/user/Documents/Exports; do
  [ -d "$SB/$d" ] || fail "directory missing: /$d"
done
pass "layout: /opt/readeros/{releases,current,recovery,tools}, /etc/readeros, /var/lib/readeros, /var/log/readeros, Books and Exports"
expect "convenience links app, runtime, assets, config and logs exist under /opt/readeros" sh -c "test -x '$SB/opt/readeros/app/readeros' && test -x '$SB/opt/readeros/runtime/readeros-pdf' && test -d '$SB/opt/readeros/assets/licenses' && test -f '$SB/opt/readeros/config/readeros.conf' && test -d '$SB/opt/readeros/logs/'"
expect "the upload directory was removed from the device" sh -c "! ls -d '$SB'/var/tmp/readeros-staging-* 2>/dev/null | grep -q ."
expect "root has an entry in passwd and group, shadow entry without a password" sh -c "grep -q '^root:x:0:0:' '$SB/etc/passwd' && grep -q '^root:x:0:' '$SB/etc/group' && grep -q '^root:\\*:' '$SB/etc/shadow'"
expect "authorized_keys holds the public key, mode 600, in a mode 700 directory" sh -c "grep -q readeros-sandbox-test '$SB/etc/readeros/ssh/authorized_keys' && [ \"\$(stat -f %Lp '$SB/etc/readeros/ssh/authorized_keys')\" = 600 ] && [ \"\$(stat -f %Lp '$SB/etc/readeros/ssh')\" = 700 ]"
expect "the SSH host key was generated on the device (mode 600) and is not in the package" sh -c "[ \"\$(stat -f %Lp '$SB/etc/readeros/ssh/dropbear_ed25519_host_key')\" = 600 ] && ! gzip -dc '$PKG1/readeros-device.tar.gz' | tar -tf - | grep -q host_key"
expect "readeros status reports all three services healthy" ros status
[ "$(ui View)" = library ] && pass "the UI starts by itself and shows the library (no welcome or intermediate screen)" || fail "first screen is '$(ui View)'"
[ "$(appinfo books)" = 5 ] && pass "the five PDFs in Books were found without any import step" || fail "books found: $(appinfo books)"
[ "$(appinfo version)" = "$V1" ] && pass "the running UI reports version $V1" || fail "running version $(appinfo version)"
st=$(ros selftest --services --ui-walk --wifi-scan 2>&1)
if printf '%s\n' "$st" | grep -q 'selftest: .* 0 failed'; then pass "self test on the installed system: $(printf '%s\n' "$st" | tail -1)"; else fail "self test" "$(printf '%s\n' "$st" | grep FAIL | head -3)"; fi
printf '%s\n' "$st" | grep -E '^(PASS|WARN|FAIL) +(pdf-engine|ui-walk|display|input|brightness|wifi|battery|usb) ' | sed 's/^/        /'
fi

# ============================================================================================
if want ssh; then
group ssh "SSH login, permissions, automatic start and restart"
out=$(ssh_sb 'echo login-ok; id -u' 2>&1)
if printf '%s\n' "$out" | grep -q '^login-ok$'; then pass "login with the authorized public key works (port $PORT, uid $(printf '%s\n' "$out" | tail -1) in the sandbox; uid 0 on a device)"; else fail "key login" "$out"; fi
out=$(ssh $SSH_OPTS -i "$KEYS/other" -p "$PORT" "$USER@127.0.0.1" true 2>&1)
[ $? != 0 ] && pass "a key that is not authorized is refused" || fail "an unauthorized key was accepted"
out=$(ssh $SSH_OPTS -o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive -p "$PORT" "$USER@127.0.0.1" true 2>&1)
case $out in *"Permission denied (publickey)"*) pass "password logins are switched off: the server offers public key authentication only" ;; *) fail "password authentication is offered" "$out" ;; esac
out=$(ssh_sb "READEROS_ROOT='$SB' sh '$SB/opt/readeros/tools/readeros' version" 2>&1)
case $out in *"readeros $V1"*) pass "the readeros command works over SSH" ;; *) fail "readeros over SSH" "$out" ;; esac
# copy a PDF over SSH (works without scp/sftp on the device): it must appear in the library
ssh_sb "cat > '$SB/mnt/user/Documents/Books/Copied over SSH.pdf'" <"$ROOT/fixtures/import-samples/Field Notes on Tides - R. Marsh.pdf"
ros ctl rescan >/dev/null 2>&1
if wait_for 20 books_is 6; then pass "a PDF copied into Books over SSH is listed in the library (6 books)"; else fail "copied PDF not listed" "books: $(appinfo books)"; fi
# a computer that sends many files asks the folder check to wait; a rescan ends the hold
out=$(ros ctl scan-hold 120 2>&1)
ros ctl rescan >/dev/null 2>&1
out2=$(ros ctl scan-hold 0 2>&1)
case "$out|$out2" in *'"heldSec": 1'[12][0-9]*'|'*'"heldSec": 0'*) pass "the folder check can be asked to wait while files are sent (readeros ctl scan-hold), and to go on" ;; *) fail "readeros ctl scan-hold" "$out / $out2" ;; esac
old=$(child ssh)
kill -9 "$old"
ssh_back() { replaced ssh "$1" && ssh_sb true; }
if wait_for 20 ssh_back "$old"; then
  pass "the SSH listener was killed (pid $old) and restarted automatically (pid $(child ssh)); login works again"
else fail "the SSH listener did not come back"; fi
( ssh_sb 'sleep 6; echo session-survived' >"$WORK/session.out" 2>&1 ) &
sshbg=$!
sleep 1.5
before=$(child ssh)
ros restart ssh >/dev/null 2>&1
wait $sshbg
if grep -q session-survived "$WORK/session.out" && [ "$(child ssh)" != "$before" ]; then pass "restarting the SSH service keeps an open session alive"; else fail "open session lost on SSH restart" "$(cat "$WORK/session.out")"; fi
ros stop >/dev/null 2>&1
sleep 1
if ssh_sb true 2>/dev/null && [ -z "$(suppid app)" ]; then pass "'readeros stop' stops the UI and hardware service but leaves SSH running"; else fail "SSH did not survive 'readeros stop'"; fi
ros start >/dev/null 2>&1
wait_ok 40 && pass "'readeros start' brings the services back" || fail "services did not start again"
fi

# ============================================================================================
if want restart; then
group restart "Automatic restart of crashed services"
book=$(open_first_book)
ros ctl key next >/dev/null; ros ctl key next >/dev/null
page=$(ui Page)
ros ctl key home >/dev/null; sleep 0.5
for svc in app hardware; do
  old=$(child $svc)
  t0=$(now_ms)
  kill -9 "$old"
  if wait_for 30 restarted $svc "$old"; then
    pass "$svc was killed (pid $old) and restarted automatically after $(( ($(now_ms) - t0) )) ms (pid $(child $svc))"
  else fail "$svc did not come back after a crash" "$(ros status | tail -3)"; fi
done
[ "$(ui View)" = library ] && pass "after the crash the UI is back on the library" || fail "view after crash: $(ui View)"
saved=$(jget page <"$SB/var/lib/readeros/books/$book/state.json")
[ "$saved" = "$page" ] && pass "the reading position (page $page) survived the crash" || fail "reading position lost" "saved $saved, was $page"
old=$(child app)
ssh_before=$(child ssh)
kill -STOP "$old"   # a hung UI: alive but not answering
t0=$(now_ms)
if wait_for 40 restarted app "$old"; then
  pass "a hung UI (stopped process) is detected by the health check and replaced after $(( ($(now_ms) - t0) / 1000 )) s"
else kill -CONT "$old" 2>/dev/null; fail "a hung UI was not replaced"; fi
kill -9 "$old" 2>/dev/null
[ "$(child ssh)" = "$ssh_before" ] && ssh_sb true && pass "SSH was not affected by the UI failures" || fail "SSH was disturbed by a UI failure"
# the supervisor itself is killed: the init system starts a new one (here: the boot script), which must not leave two UIs
oldsup=$(suppid app); oldchild=$(child app)
kill -9 "$oldsup"
boot
if wait_ok 40 && ! kill -0 "$oldchild" 2>/dev/null && [ "$(pgrep -f "$SB/opt/readeros/current/bin/readeros app" | wc -l | tr -d ' ')" = 1 ]; then
  pass "after the supervisor itself was killed a new one took over and exactly one UI process runs"
else fail "supervisor replacement" "UI processes: $(pgrep -f "$SB/opt/readeros/current/bin/readeros app" | tr '\n' ' ')"; fi
fi

# ============================================================================================
if want update; then
group update "Update with deploy.sh: data kept, atomic switch, SSH untouched"
book=$(open_first_book)
ros ctl tap 632 800 >/dev/null; sleep 0.3
ros ctl tap-id reader:bookmark >/dev/null; sleep 0.3
ros ctl key next >/dev/null; sleep 0.3
page=$(ui Page)
ros ctl key home >/dev/null; ros ctl key home >/dev/null; sleep 0.8
ann_before=$(sha "$SB/var/lib/readeros/books/$book/annotations.json")
conf_before=$(sha "$SB/etc/readeros/readeros.conf")
echo "# owner comment" >>"$SB/etc/readeros/device.conf"; dev_before=$(sha "$SB/etc/readeros/device.conf")
ssh_sup=$(suppid ssh); ssh_child=$(child ssh); app_sup=$(suppid app)
hostkey_before=$(sha "$SB/etc/readeros/ssh/dropbear_ed25519_host_key")
( ssh_sb 'sleep 25; echo session-survived' >"$WORK/session2.out" 2>&1 ) &
sshbg=$!
deploy "$PKG2"; rc=$?
[ "$rc" = 0 ] && pass "deploy.sh updates $V1 -> $V2 (exit 0)" || { fail "update exit code $rc"; tail -30 "$WORK/deploy.log"; }
expect "current -> releases/$V2, previous -> releases/$V1" sh -c "[ \"\$(readlink '$SB/opt/readeros/current')\" = releases/$V2 ] && [ \"\$(readlink '$SB/opt/readeros/previous')\" = releases/$V1 ]"
[ "$(appinfo version)" = "$V2" ] && pass "the running UI is version $V2" || fail "running version $(appinfo version)"
[ "$(sha "$SB/var/lib/readeros/books/$book/annotations.json")" = "$ann_before" ] && pass "bookmarks and notes are byte-identical after the update" || fail "annotations changed by the update"
saved=$(jget page <"$SB/var/lib/readeros/books/$book/state.json")
[ "$saved" = "$page" ] && pass "the reading position (page $page) is kept" || fail "reading position changed" "saved $saved, was $page"
[ "$(sha "$SB/etc/readeros/readeros.conf")" = "$conf_before" ] && [ "$(sha "$SB/etc/readeros/device.conf")" = "$dev_before" ] && pass "the owner's configuration files were not overwritten" || fail "configuration overwritten by the update"
backup=$(ls "$SB"/var/lib/readeros/backups/data-*-before-$V2.tar.gz 2>/dev/null | head -1)
if [ -n "$backup" ] && gzip -dc "$backup" | tar -tf - | grep -q "books/$book/annotations.json"; then pass "the reading data was backed up before the switch ($(basename "$backup"))"; else fail "no data backup of the update"; fi
[ "$(suppid ssh)" = "$ssh_sup" ] && [ "$(child ssh)" = "$ssh_child" ] && pass "the SSH service was not restarted by the update (same supervisor and listener)" || fail "SSH was restarted by the update"
[ "$(sha "$SB/etc/readeros/ssh/dropbear_ed25519_host_key")" = "$hostkey_before" ] && pass "the SSH host key is unchanged (no host key warning after updates)" || fail "host key changed"
[ "$(suppid app)" = "$app_sup" ] && pass "the UI supervisor kept running across the update; only the UI process was replaced" || info "the UI supervisor was replaced during the update"
wait $sshbg
grep -q session-survived "$WORK/session2.out" && pass "an SSH session that was open during the update survived it" || fail "SSH session lost during the update" "$(cat "$WORK/session2.out")"
expect "the stable recovery copy was refreshed after the successful update" sh -c "[ \"\$('$SB/opt/readeros/recovery/readeros' version)\" = 'readeros $V2' ]"
grep -q "installed $V2 (previous: $V1)" "$SB/var/log/readeros/install.log" && pass "the update is recorded in install.log" || fail "install.log has no entry"

group update "Failed update: automatic rollback"
echo "crash $V3" >"$SB/etc/readeros/test-fault"     # release 1.0.2 will crash at start
ann_before=$(sha "$SB/var/lib/readeros/books/$book/annotations.json")
ssh_child=$(child ssh)
deploy "$PKG3"; rc=$?
[ "$rc" = 3 ] && pass "deploy.sh reports the failed update with exit code 3" || { fail "failed update: exit code $rc, want 3"; tail -30 "$WORK/deploy.log"; }
grep -q 'ROLLED BACK' "$WORK/deploy.log" && pass "the operator is told that the update was rolled back" || fail "no rollback message"
expect "current is back on releases/$V2, previous still releases/$V1" sh -c "[ \"\$(readlink '$SB/opt/readeros/current')\" = releases/$V2 ] && [ \"\$(readlink '$SB/opt/readeros/previous')\" = releases/$V1 ]"
wait_ok 30 && [ "$(appinfo version)" = "$V2" ] && pass "release $V2 is running and healthy again" || fail "not healthy after the rollback" "$(ros status | tail -4)"
refute "the failed release was removed from the releases directory" test -e "$SB/opt/readeros/releases/$V3"
[ "$(sha "$SB/var/lib/readeros/books/$book/annotations.json")" = "$ann_before" ] && pass "the reading data is untouched by the failed update" || fail "reading data changed"
[ "$(child ssh)" = "$ssh_child" ] && ssh_sb true && pass "SSH stayed up through the failed update" || fail "SSH was disturbed by the failed update"
expect "the stable recovery copy still is the last good release" sh -c "[ \"\$('$SB/opt/readeros/recovery/readeros' version)\" = 'readeros $V2' ]"
grep -q "update to $V3 failed" "$SB/var/log/readeros/install.log" && pass "the failure is recorded in install.log" || fail "install.log has no failure entry"
echo "hang $V3" >"$SB/etc/readeros/test-fault"      # release 1.0.2 starts but never answers
mkdir -p "$SB/var/tmp/s"; cp "$PKG3/readeros-device.tar.gz" "$SB/var/tmp/s/"
READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-update.sh" --package "$SB/var/tmp/s/readeros-device.tar.gz" --package-sha256 "$(sha "$PKG3/readeros-device.tar.gz")" --wait 25 >"$WORK/hang.log" 2>&1
rc=$?
rm -f "$SB"/var/tmp/s/*; rmdir "$SB/var/tmp/s"
if [ "$rc" = 3 ] && [ "$(readlink "$SB/opt/readeros/current")" = "releases/$V2" ] && wait_ok 30; then pass "a release that starts but never answers (start timeout) is rolled back too; the runtime bundle was reused"; else fail "hanging release: exit $rc" "$(tail -4 "$WORK/hang.log")"; fi
rm -f "$SB/etc/readeros/test-fault"
fi

# ============================================================================================
if want rollback; then
group rollback "Manual rollback"
book=$(ls "$SB/var/lib/readeros/books" | head -1)
ann_before=$(sha "$SB/var/lib/readeros/books/$book/annotations.json")
ssh_child=$(child ssh)
out=$(ros rollback --yes 2>&1); rc=$?
if [ "$rc" = 0 ] && [ "$(readlink "$SB/opt/readeros/current")" = "releases/$V1" ] && [ "$(appinfo version)" = "$V1" ]; then pass "'readeros rollback' returns to $V1 and the UI runs it"; else fail "rollback" "$(printf '%s\n' "$out" | tail -3)"; fi
expect "previous now names $V2, so the rollback can be undone" test "$(readlink "$SB/opt/readeros/previous")" = "releases/$V2"
[ "$(sha "$SB/var/lib/readeros/books/$book/annotations.json")" = "$ann_before" ] && pass "the reading data is untouched by the rollback" || fail "reading data changed by the rollback"
[ "$(child ssh)" = "$ssh_child" ] && pass "SSH was not touched by the rollback" || fail "SSH restarted by the rollback"
out=$(ros rollback --yes 2>&1)
[ "$(readlink "$SB/opt/readeros/current")" = "releases/$V2" ] && wait_ok 30 && [ "$(appinfo version)" = "$V2" ] && pass "a second rollback returns to $V2" || fail "second rollback" "$(printf '%s\n' "$out" | tail -3)"
out=$(ros rollback --yes --to 9.9.9 2>&1)
[ $? != 0 ] && [ "$(readlink "$SB/opt/readeros/current")" = "releases/$V2" ] && pass "a rollback to a release that is not installed is refused" || fail "rollback to a missing release"
# a damaged previous release must not be activated
printf 'x' >>"$SB/opt/readeros/releases/$V1/tools/readeros-boot.sh"
out=$(ros rollback --yes 2>&1)
if [ $? != 0 ] && [ "$(readlink "$SB/opt/readeros/current")" = "releases/$V2" ] && printf '%s' "$out" | grep -q 'damaged'; then pass "a rollback to a damaged release is refused"; else fail "damaged release was activated"; fi
python3 - "$SB/opt/readeros/releases/$V1/tools/readeros-boot.sh" <<'PY'
import sys
p = sys.argv[1]; d = open(p, 'rb').read(); open(p, 'wb').write(d[:-1])
PY
out=$(ros rollback --yes --restore-data 2>&1)
if [ "$(readlink "$SB/opt/readeros/current")" = "releases/$V1" ] && wait_ok 30 && data_ok && ls -d "$SB"/var/lib/readeros/backups/replaced-* >/dev/null 2>&1; then
  pass "rollback --restore-data puts the pre-update data back and keeps today's data in backups/replaced-*"
else fail "rollback --restore-data" "$(printf '%s\n' "$out" | tail -3)"; fi
ros rollback --yes >/dev/null 2>&1; wait_ok 30
fi

# ============================================================================================
if want crash; then
group crash "Crash loop: automatic rollback, recovery mode, SSH stays"
# state: current V2, previous V1
[ "$(readlink "$SB/opt/readeros/current")" = "releases/$V2" ] || { ros rollback --yes --to $V2 >/dev/null 2>&1; wait_ok 30; }
echo "crash $V2" >"$SB/etc/readeros/test-fault"
kill -9 "$(child app)"
rolled_back() { current_is "$V1" && healthy; }
if wait_for 60 rolled_back; then
  pass "a release that keeps crashing after boot is rolled back automatically by the supervisor ($V2 -> $V1)"
else fail "no automatic rollback" "$(ros status | tail -4)"; fi
[ "$(appinfo version)" = "$V1" ] && [ "$(ui View)" = library ] && pass "the previous release runs and shows the library" || fail "after auto rollback: version $(appinfo version), view $(ui View)"
expect "the failing release is set aside as releases/.failed-$V2 and recorded" sh -c "test -d '$SB/opt/readeros/releases/.failed-$V2' && grep -q '^.* $V2 failures=3' '$SB/var/lib/readeros/system/failed-releases.log'"
refute "previous no longer points at the failing release" test -e "$SB/opt/readeros/previous"
ssh_sb true && pass "SSH works after the crash loop" || fail "SSH lost in the crash loop"
# now the only release left crashes too: recovery screen
echo "crash $V1" >"$SB/etc/readeros/test-fault"
kill -9 "$(child app)"
if wait_for 60 role_is recovery-ui; then
  pass "with nothing left to roll back to, the supervisor starts the minimal recovery UI from the stable binary"
else fail "recovery UI did not start" "$(ros status | tail -5)"; fi
[ "$(jget mode <"$SB/var/run/readeros/app.state.json")" = recovery ] && pass "the service state reports mode 'recovery'" || fail "state mode: $(jget mode <"$SB/var/run/readeros/app.state.json")"
ssh_sb "READEROS_ROOT='$SB' sh '$SB/opt/readeros/tools/readeros-recovery.sh' status" >"$WORK/recstatus.out" 2>&1
grep -q "releases that kept failing" "$WORK/recstatus.out" && pass "SSH works in recovery mode and 'readeros recovery status' explains what failed" || fail "recovery status over SSH" "$(tail -3 "$WORK/recstatus.out")"
rm -f "$SB/etc/readeros/test-fault"
ros recovery exit >/dev/null 2>&1
wait_ok 30 && [ "$(appinfo role)" = app ] && pass "after the cause is fixed 'readeros recovery exit' returns to the reader UI" || fail "recovery exit" "$(ros status | tail -4)"
ros recovery enter "test" >/dev/null 2>&1
if wait_for 20 role_is recovery-ui; then pass "'readeros recovery enter' switches to the recovery UI on request"; else fail "recovery enter"; fi
ros recovery exit >/dev/null 2>&1; wait_ok 30
# back to two releases for the following groups
deploy "$PKG2" || fail "re-install of $V2 after the crash tests" "$(tail -3 "$WORK/deploy.log")"
fi

# ============================================================================================
if want boot; then
N=8; [ "$QUICK" = 1 ] && N=3
group boot "$N consecutive cold boots"
book=$(open_first_book); ros ctl key next >/dev/null; sleep 0.3; page=$(ui Page); ros ctl key home >/dev/null; ros ctl key home >/dev/null; sleep 0.8
okc=0; tmin=999999; tmax=0
for i in $(seq 1 $N); do
  stop_sandbox "$SB"; wipe_run
  t0=$(now_ms)
  boot
  if wait_for 60 healthy; then
    dt=$(( $(now_ms) - t0 )); [ "$dt" -lt "$tmin" ] && tmin=$dt; [ "$dt" -gt "$tmax" ] && tmax=$dt
    if [ "$(ui View)" = library ] && [ "$(appinfo books)" -ge 5 ] && [ "$(jget page <"$SB/var/lib/readeros/books/$book/state.json")" = "$page" ] && ssh_sb true 2>/dev/null; then okc=$((okc + 1)); else fail "boot $i: view $(ui View), books $(appinfo books)"; fi
  else fail "boot $i: services not healthy within 60 s" "$(ros status | tail -4)"; fi
done
[ "$okc" = "$N" ] && pass "$N of $N cold boots end on the library with SSH up, all books listed and the reading position kept" || fail "only $okc of $N cold boots were clean"
info "time from start of the boot script to all services healthy: ${tmin}-${tmax} ms on this computer"
expect "boot.log records every start" test "$(grep -c 'supervisors started' "$SB/var/log/readeros/boot.log")" -ge "$N"
fi

# ============================================================================================
if want power; then
N=12; [ "$QUICK" = 1 ] && N=4
group power "Data integrity after $N power cuts during use"
okc=0
for i in $(seq 1 $N); do
  book=$(open_first_book)
  ( while :; do
      ros ctl key next; ros ctl tap 632 800; ros ctl tap-id reader:bookmark; ros ctl key next; ros ctl key prev
    done >/dev/null 2>&1 ) &
  act=$!
  sleep "$(python3 -c "import random; print(round(random.uniform(0.4, 2.5), 2))")"
  power_cut; kill "$act" 2>/dev/null; wait "$act" 2>/dev/null
  wipe_run; boot
  if ! wait_for 60 healthy; then fail "power cut $i: not healthy after the restart" "$(ros status | tail -4)"; continue; fi
  bad=$(data_ok) || { fail "power cut $i: damaged data file" "$bad"; continue; }
  left=$(find "$SB/var/lib/readeros" -name '*.tmp*' -not -path '*/cache/*' | wc -l | tr -d ' ')
  [ "$left" = 0 ] || { fail "power cut $i: $left unfinished temporary files left"; continue; }
  [ "$(ui View)" = library ] && [ "$(appinfo books)" -ge 5 ] || { fail "power cut $i: view $(ui View), books $(appinfo books)"; continue; }
  okc=$((okc + 1))
done
[ "$okc" = "$N" ] && pass "$N of $N power cuts while turning pages and writing bookmarks: every data file valid, no half-written file, clean start" || fail "only $okc of $N power cuts were survived cleanly"
book=$(ls "$SB/var/lib/readeros/books" | head -1)
n=$(jget items <"$SB/var/lib/readeros/books/$book/annotations.json" | python3 -c 'import ast,sys; print(len(ast.literal_eval(sys.stdin.read())))' 2>/dev/null)
info "bookmarks on disk after the power cuts: ${n:-?} (every stored write is complete or absent, never partial)"
# a cut in the middle of an update: the old release must still be the active one
mkdir -p "$SB/var/tmp/s"; cp "$PKG3/readeros-device.tar.gz" "$SB/var/tmp/s/"
cur=$(readlink "$SB/opt/readeros/current")
( READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-update.sh" --package "$SB/var/tmp/s/readeros-device.tar.gz" >"$WORK/cut-update.log" 2>&1 ) &
upd=$!
incoming() { ls -d "$SB"/opt/readeros/releases/.incoming-* >/dev/null 2>&1; }
wait_for 20 incoming
pkill -9 -P "$upd" 2>/dev/null; kill -9 "$upd" 2>/dev/null; power_cut; wait "$upd" 2>/dev/null
rm -f "$SB"/var/tmp/s/*; rmdir "$SB/var/tmp/s" 2>/dev/null
wipe_run; boot
if wait_ok 60 && [ "$(readlink "$SB/opt/readeros/current")" = "$cur" ] && "$SB/opt/readeros/current/bin/readeros" verify-release "$SB/opt/readeros/current" >/dev/null 2>&1; then
  pass "a power cut in the middle of an update leaves the old release active and intact; the device boots normally"
else fail "power cut during update" "current: $(readlink "$SB/opt/readeros/current")"; fi
deploy "$PKG2" >/dev/null 2>&1
refute "the half-unpacked release is cleaned up by the next install" sh -c "ls -d '$SB'/opt/readeros/releases/.incoming-* 2>/dev/null | grep -q ."
fi

# ============================================================================================
if want resources; then
group resources "Memory and CPU use (this computer; an ARM device differs)"
open_first_book >/dev/null; ros ctl key next >/dev/null; sleep 1
rss() { ps -o rss= -p "$1" 2>/dev/null | tr -d ' '; }
app=$(child app); hw=$(child hardware); sshd=$(child ssh)
pdf=$(pgrep -f "$SB/opt/readeros/current/runtime/readeros-pdf" | head -1)
total=0
for p in "$app:UI" "$hw:hardware service" "$sshd:SSH listener" "${pdf:-0}:PDF engine" "$(suppid app):UI supervisor" "$(suppid hardware):hardware supervisor" "$(suppid ssh):SSH supervisor"; do
  kb=$(rss "${p%%:*}"); [ -n "$kb" ] || continue
  total=$((total + kb)); info "resident memory, ${p#*:}: $kb kB"
done
info "resident memory, all ReaderOS processes with a PDF open: $total kB"
[ "$total" -lt 262144 ] && pass "all ReaderOS processes together stay below 256 MB with a PDF open ($((total / 1024)) MB)" || fail "memory use $((total / 1024)) MB"
ros ctl key home >/dev/null; ros ctl key home >/dev/null; sleep 2
cpu() { ps -o time= -p "$1" | awk -F: '{ if (NF==3) print ($1*3600+$2*60+$3)*100; else print ($1*60+$2)*100 }' | cut -d. -f1; }
# The status bar clock is redrawn once a minute: measure inside one minute.
sec=$(date +%S); sec=${sec#0}; [ "$sec" -lt 45 ] || sleep $((63 - sec))
f0=$(appinfo state.Metrics.Frames); c0=$(( $(cpu "$app") + $(cpu "$hw") )); sleep 10; c1=$(( $(cpu "$app") + $(cpu "$hw") )); f1=$(appinfo state.Metrics.Frames)
pct=$(( (c1 - c0) / 10 ))
[ "$pct" -le 5 ] && pass "idle on the library: UI and hardware service use ${pct}% CPU over 10 s" || fail "idle CPU use ${pct}%"
[ "$f1" = "$f0" ] && pass "idle on the library: no screen refresh at all in 10 s between two clock minutes (no flicker, no battery drain)" || fail "the idle UI redrew $((f1 - f0)) frames in 10 s"
logkb=$(du -sk "$SB/var/log/readeros" | cut -f1)
info "log directory after the whole test run: $logkb kB (each file is rotated at 512 kB, 3 old files kept)"
fi

# ============================================================================================
if want recovery; then
group recovery "Recovery tools"
ros recovery disable >/dev/null 2>&1; sleep 1
if [ -z "$(suppid app)" ] && [ -z "$(suppid hardware)" ] && ssh_sb true 2>/dev/null; then pass "'readeros recovery disable' stops the UI and the hardware service; SSH stays"; else fail "recovery disable"; fi
stop_sandbox "$SB"; wipe_run; boot; sleep 3
if [ -n "$(suppid ssh)" ] && [ -z "$(suppid app)" ] && wait_for 20 ssh_sb true; then pass "a disabled ReaderOS boots with SSH only"; else fail "boot while disabled"; fi
ros recovery enable >/dev/null 2>&1
wait_ok 40 && [ "$(ui View)" = library ] && pass "'readeros recovery enable' starts ReaderOS again" || fail "recovery enable" "$(ros status | tail -4)"
# break SSH on purpose and repair it
kill -9 "$(suppid ssh)" "$(child ssh)" 2>/dev/null
rm -f "$SB/etc/readeros/ssh/dropbear_ed25519_host_key"; chmod 666 "$SB/etc/readeros/ssh/authorized_keys"; chmod 777 "$SB/etc/readeros/ssh"
out=$(ros recovery repair-ssh 2>&1)
if ssh_sb true 2>/dev/null && [ "$(stat -f %Lp "$SB/etc/readeros/ssh/authorized_keys")" = 600 ] && [ -s "$SB/etc/readeros/ssh/dropbear_ed25519_host_key" ]; then pass "'readeros recovery repair-ssh' re-creates the host key, fixes permissions and restarts SSH"; else fail "repair-ssh" "$(printf '%s\n' "$out" | tail -3)"; fi
out=$(ros recovery add-key "$KEYS/other" 2>&1)
[ $? != 0 ] && ! grep -q 'PRIVATE' "$SB/etc/readeros/ssh/authorized_keys" && pass "'recovery add-key' refuses a private key" || fail "add-key accepted a private key"
ros recovery add-key "$KEYS/other.pub" >/dev/null 2>&1
ssh $SSH_OPTS -i "$KEYS/other" -p "$PORT" "$USER@127.0.0.1" true 2>/dev/null && pass "'recovery add-key' authorizes a second public key" || fail "second key not accepted"
out=$(ros recovery collect-logs 2>&1)
arch=$(ls "$SB"/mnt/user/Documents/Exports/readeros-logs-*.tar.gz 2>/dev/null | head -1)
if [ -n "$arch" ] && gzip -dc "$arch" | tar -tf - | grep -q 'status.txt' && ! gzip -dc "$arch" | tar -tf - | grep -q -e host_key -e authorized_keys; then pass "'recovery collect-logs' packs logs and status without any key"; else fail "collect-logs" "$out"; fi
# the stable copies are damaged: the tools keep working and can repair them
printf 'garbage' >"$SB/opt/readeros/recovery/readeros.bad" && mv "$SB/opt/readeros/recovery/readeros.bad" "$SB/opt/readeros/recovery/readeros"
ros recovery repair-stable >/dev/null 2>&1
expect "'recovery repair-stable' re-creates a damaged stable binary from the active release" "$SB/opt/readeros/recovery/readeros" version
n=$(ls "$SB"/var/lib/readeros/backups/data-*.tar.gz 2>/dev/null | wc -l | tr -d ' ')
[ "$n" -ge 1 ] && [ "$n" -le 5 ] && pass "data backups are kept and pruned ($n kept, at most 5)" || fail "backups kept: $n"
# screen lock: set over SSH, asked for after a start, removed over SSH (the way back in for a forgotten passcode)
refute "'readeros lock set' refuses a passcode that is too short" ros lock set 12
out=$(ros lock set 4821 2>&1; ros lock status 2>&1)
ros restart >/dev/null 2>&1; wait_ok 40
if echo "$out" | grep -q 'screen lock: on (4 digits' && [ "$(ui Locked)" = True ] && ! grep -q 4821 "$SB/var/lib/readeros/system/lock.json" && [ "$(stat -f %Lp "$SB/var/lib/readeros/system/lock.json" 2>/dev/null || stat -c %a "$SB/var/lib/readeros/system/lock.json")" = 600 ]; then
  pass "screen lock: 'readeros lock set' stores a hashed passcode; the UI asks for it after a start"
else fail "screen lock set" "$out; Locked $(ui Locked)"; fi
ros ctl tap-id tab:settings >/dev/null 2>&1
out=$(ros selftest --services --ui-walk 2>&1); rc=$?
if [ "$rc" = 0 ] && echo "$out" | grep -q 'ui-walk.*skipped: the screen is locked' && [ "$(ui Locked)" = True ] && view_is library; then
  pass "screen lock: nothing gets past the lock screen through the control socket; the self-test skips its UI walk"
else fail "screen lock and the control socket" "rc $rc; $(echo "$out" | grep ui-walk)"; fi
echo 4821 | ros lock set >/dev/null 2>&1 && pass "screen lock: the passcode can be given on the input instead of the command line" || fail "lock set from the input"
out=$(ros lock clear 2>&1)
[ "$(ui Locked)" = False ] && [ ! -e "$SB/var/lib/readeros/system/lock.json" ] && ros lock status | grep -q 'screen lock: off' && pass "screen lock: 'readeros lock clear' removes a forgotten passcode and unlocks the running UI" || fail "lock clear" "$out; Locked $(ui Locked)"
# rescue mode: Wi-Fi and SSH over Wi-Fi as the second way in
printf 'SSH_RESCUE_OPEN_CMD=echo open %%p >>%s\nSSH_RESCUE_CLOSE_CMD=echo close %%p >>%s\n' "$WORK/rescue-cmds" "$WORK/rescue-cmds" >>"$SB/etc/readeros/readeros.conf"
rm -f "$WORK/rescue-cmds"
out=$(ros rescue status; ros rescue on 2>&1; ros rescue status)
if [ "$(echo "$out" | tr '\n' ' ')" = "rescue mode: off rescue mode: on rescue mode: on " ] && [ -f "$SB/var/run/readeros/rescue" ] && [ "$(tr '\n' ' ' <"$WORK/rescue-cmds")" = "open $PORT " ]; then
  pass "rescue mode: 'readeros rescue on' opens the SSH port on the second interface and leaves a mark until the next boot"
else fail "rescue on" "$out; $(tr '\n' ' ' <"$WORK/rescue-cmds" 2>/dev/null)"; fi
ros rescue off >/dev/null 2>&1
[ ! -e "$SB/var/run/readeros/rescue" ] && [ "$(tr '\n' ' ' <"$WORK/rescue-cmds")" = "open $PORT close $PORT " ] && pass "rescue mode: 'readeros rescue off' closes them again" || fail "rescue off" "$(tr '\n' ' ' <"$WORK/rescue-cmds" 2>/dev/null)"
n=$(ls "$SB/opt/readeros/releases" | wc -l | tr -d ' ')
[ "$n" -le 2 ] && pass "old releases are pruned: $n release directories on disk (current and previous)" || fail "releases on disk: $(ls -A "$SB/opt/readeros/releases" | tr '\n' ' ')"
# the gate used on a Kindle: holds while the UI runs, releases when it is stopped or disabled
cp "$SB/etc/readeros/readeros.conf" "$WORK/conf.bak"; echo "GATE_TIMEOUT_SEC=5" >>"$SB/etc/readeros/readeros.conf"
( READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; echo "gate-exit=$?" >"$WORK/gate.out" ) &
gate=$!
sleep 8
if kill -0 "$gate" 2>/dev/null && [ ! -f "$WORK/gate.out" ]; then pass "boot gate: holds the stock interface back while the ReaderOS UI is healthy"; else fail "the gate released although ReaderOS is healthy"; fi
grep -q 'ReaderOS owns the screen (UI restarted' "$SB/var/log/readeros/boot.log" && healthy && pass "boot gate: the UI is started afresh when it takes the screen (what was painted over it during the boot is gone)" || fail "gate: UI restart" "$(tail -2 "$SB/var/log/readeros/boot.log")"
ros stop app >/dev/null 2>&1
if wait_for 50 test -f "$WORK/gate.out" && grep -q 'gate-exit=0' "$WORK/gate.out"; then pass "boot gate: releases the stock interface once the ReaderOS UI is stopped"; else kill "$gate" 2>/dev/null; fail "the gate did not release after the UI was stopped"; fi
t0=$(now_ms); READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; rc=$?; dt=$(( $(now_ms) - t0 ))
[ "$rc" = 0 ] && [ "$dt" -lt 12000 ] && pass "boot gate: gives up after GATE_TIMEOUT_SEC when the UI does not come up (${dt} ms)" || fail "gate timeout: rc $rc after $dt ms"
echo 3 >"$SB/var/lib/readeros/system/boot-attempts"
t0=$(now_ms); READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; dt=$(( $(now_ms) - t0 ))
[ "$dt" -lt 3000 ] && grep -q 'did not come up on the last 3 boots' "$SB/var/log/readeros/boot.log" && pass "boot gate: after three boots without a healthy UI the stock interface is released at once" || fail "gate boot counter"
cp "$WORK/conf.bak" "$SB/etc/readeros/readeros.conf"
ros start >/dev/null 2>&1; wait_ok 40
# the switch on the USB-visible storage: the stock interface starts and the ReaderOS UI is stopped (it would keep the touch screen)
: >"$SB/mnt/user/READEROS_DISABLE"
t0=$(now_ms); READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; rc=$?; dt=$(( $(now_ms) - t0 ))
if [ "$rc" = 0 ] && [ "$dt" -lt 8000 ] && [ -z "$(suppid app)" ] && [ -z "$(suppid hardware)" ] && [ ! -f "$SB/etc/readeros/disabled" ]; then
  pass "boot gate: READEROS_DISABLE on the storage releases the stock interface and stops the ReaderOS UI"
else fail "gate: storage switch" "rc $rc after $dt ms; app $(suppid app)"; fi
stop_sandbox "$SB"; wipe_run; boot; sleep 3
[ -n "$(suppid ssh)" ] && [ -z "$(suppid app)" ] && pass "READEROS_DISABLE on the storage: the next boot starts SSH only" || fail "boot with the storage switch"
ros recovery enable >/dev/null 2>&1
wait_ok 40 && [ ! -e "$SB/mnt/user/READEROS_DISABLE" ] && pass "'readeros recovery enable' removes the storage switch and starts ReaderOS" || fail "enable with the storage switch"
# probation: the first boot into ReaderOS has to be confirmed on the screen, by somebody who can read it
printf 'GATE_TIMEOUT_SEC=20\nGATE_PROBATION_SEC=16\nSIM_COUNT_INJECTED_INPUT=1\nGATE_HOLD_CMD=echo hold >>%s\nGATE_RELEASE_CMD=echo release >>%s\n' "$WORK/gate-cmds" "$WORK/gate-cmds" >>"$SB/etc/readeros/readeros.conf"
rm -f "$WORK/gate-cmds"
ros restart >/dev/null 2>&1; wait_ok 40
[ "$(appinfo realInputs)" = 0 ] && pass "the UI reports how many touches and key presses came from the input devices (0 after a start)" || fail "realInputs after a start: $(appinfo realInputs)"
: >"$SB/var/lib/readeros/system/probation"; rm -f "$WORK/gate.out"
( READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; echo "gate-exit=$?" >"$WORK/gate.out" ) &
gate=$!
confirm_is() { [ "$(ui BootConfirm)" = "$1" ]; }
wait_for 20 confirm_is pending
# touches and keys that would also arrive on a screen showing something else
ros ctl key next >/dev/null 2>&1; ros ctl tap 632 840 >/dev/null 2>&1; sleep 1; ros ctl tap 632 840 >/dev/null 2>&1; ros ctl tap 160 1620 >/dev/null 2>&1; sleep 3
if confirm_is pending && [ -e "$SB/var/lib/readeros/system/probation" ] && [ "$(appinfo realInputs)" -ge 3 ]; then
  pass "boot gate, probation: touches and key presses alone do not confirm the boot (the question stays on the screen)"
else fail "gate probation: blind input" "confirm $(ui BootConfirm), inputs $(appinfo realInputs)"; fi
ros ctl tap-id boot-confirm:keep >/dev/null 2>&1; sleep 1; ros ctl tap-id boot-confirm:keep2 >/dev/null 2>&1
if wait_for 10 test ! -e "$SB/var/lib/readeros/system/probation" && sleep 17 && kill -0 "$gate" 2>/dev/null && [ ! -f "$SB/etc/readeros/disabled" ] && grep -q 'probation passed' "$SB/var/log/readeros/boot.log" && view_is library; then
  pass "boot gate, probation: the two buttons on the screen confirm the boot, ReaderOS stays the interface"
else fail "gate probation with the confirmation" "$(tail -2 "$SB/var/log/readeros/boot.log")"; fi
# the system goes down (power-off or reboot) while ReaderOS owns the screen
t0=$(now_ms); tool readeros-shutdown.sh >/dev/null 2>&1; rc=$?; dt=$(( $(now_ms) - t0 ))
if [ "$rc" = 0 ] && [ "$dt" -lt 6000 ] && wait_for 20 test -f "$WORK/gate.out" && grep -q 'gate-exit=0' "$WORK/gate.out" && [ "$(ui PoweringOff)" = True ] && [ -n "$(suppid app)" ] \
   && grep -q 'the system is going down: leaving' "$SB/var/log/readeros/boot.log" && [ "$(tr '\n' ' ' <"$WORK/gate-cmds" 2>/dev/null)" = "hold " ] && [ ! -e "$SB/var/run/readeros/gate.pid" ]; then
  pass "system shutdown: the UI paints the power-off picture and the gate leaves at once, without releasing the stock interface (${dt} ms)"
else kill "$gate" 2>/dev/null; fail "shutdown hook" "rc $rc after $dt ms; PoweringOff $(ui PoweringOff); cmds $(tr '\n' ' ' <"$WORK/gate-cmds" 2>/dev/null); $(tail -2 "$SB/var/log/readeros/boot.log")"; fi
t0=$(now_ms); tool readeros-shutdown.sh >/dev/null 2>&1; rc=$?; dt=$(( $(now_ms) - t0 ))
[ "$rc" = 0 ] && [ "$dt" -lt 2000 ] && pass "system shutdown: without a running gate the hook does nothing (${dt} ms)" || fail "shutdown hook without a gate: rc $rc after $dt ms"
# the sandbox "device" stays on: start the UI afresh
ros stop app >/dev/null 2>&1; ros start >/dev/null 2>&1; wait_ok 40
: >"$SB/var/lib/readeros/system/probation"
t0=$(now_ms); READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; rc=$?; dt=$(( $(now_ms) - t0 ))
if [ "$rc" = 0 ] && [ "$dt" -gt 15000 ] && [ "$dt" -lt 40000 ] && [ -f "$SB/etc/readeros/disabled" ] && [ ! -e "$SB/var/lib/readeros/system/probation" ] && [ -z "$(suppid app)" ]; then
  pass "boot gate, probation: without any input ReaderOS disables itself and the stock interface is released (${dt} ms)"
else fail "gate probation without input" "rc $rc after $dt ms; $(tail -2 "$SB/var/log/readeros/boot.log")"; fi
ros recovery enable >/dev/null 2>&1; wait_ok 40
: >"$SB/var/lib/readeros/system/probation"; rm -f "$WORK/gate.out"
( READEROS_ROOT="$SB" sh "$SB/opt/readeros/tools/readeros-gate.sh"; echo "gate-exit=$?" >"$WORK/gate.out" ) &
gate=$!
wait_for 20 confirm_is pending; ros ctl tap-id boot-confirm:stock >/dev/null 2>&1
if wait_for 30 test -f "$WORK/gate.out" && grep -q 'gate-exit=0' "$WORK/gate.out" && [ -f "$SB/etc/readeros/disabled" ] && [ -z "$(suppid app)" ] && [ ! -e "$SB/var/lib/readeros/system/probation" ]; then
  pass "boot gate, probation: 'back to the device's own system' on the screen disables ReaderOS and releases the stock interface"
else kill "$gate" 2>/dev/null; fail "gate probation: declined on the screen" "$(tail -2 "$SB/var/log/readeros/boot.log")"; fi
[ "$(tr '\n' ' ' <"$WORK/gate-cmds" 2>/dev/null)" = "hold hold release hold release " ] && pass "boot gate: the stock painting is paused while ReaderOS owns the screen and continued on every release (not when the system goes down)" || fail "gate hold/release commands" "$(tr '\n' ' ' <"$WORK/gate-cmds" 2>/dev/null)"
cp "$WORK/conf.bak" "$SB/etc/readeros/readeros.conf"
ros recovery enable >/dev/null 2>&1; wait_ok 40
[ ! -f "$SB/etc/readeros/disabled" ] && pass "after a failed probation 'readeros recovery enable' brings ReaderOS back" || fail "enable after a failed probation"
fi

# ============================================================================================
if want init; then
group init "Init integration (files written by the installer for systemd, upstart/Kindle and SysV)"
mainSB=$SB; mainPORT=$PORT
for init in systemd upstart sysv; do
  new_sandbox "init-$init"
  plat=generic; [ "$init" = upstart ] && plat=kindle
  mkdir -p "$SB/etc/upstart" "$SB/etc/rc5.d"
  if [ "$init" = upstart ]; then : >"$SB/etc/upstart/lab126_gui.conf"; : >"$SB/etc/upstart/filesystems.conf"; fi
  READEROS_ROOT="$SB" READEROS_INIT_SYSTEM=$init sh "$PKG1/readeros-install.sh" --package "$PKG1/readeros-device.tar.gz" --runtime "$PKG1/readeros-runtime.tar.gz" \
    --authorized-keys "$KEYS/id_ed25519.pub" --platform $plat --no-start >"$WORK/init-$init.log" 2>&1
  rc=$?
  [ "$rc" = 0 ] || { fail "$init: installer exit code $rc" "$(tail -3 "$WORK/init-$init.log")"; continue; }
  case $init in
    systemd)
      ok=1
      for u in readeros readeros-hardware readeros-ssh; do
        f="$SB/etc/systemd/system/$u.service"
        grep -q "^ExecStart=/opt/readeros/tools/readeros-boot.sh run " "$f" 2>/dev/null && grep -q '^Restart=always' "$f" && grep -q '^WantedBy=multi-user.target' "$f" || ok=0
      done
      [ "$ok" = 1 ] && pass "systemd: readeros.service, readeros-hardware.service and readeros-ssh.service installed with real paths, Restart=always, enabled at boot" || fail "systemd unit files" ;;
    upstart)
      ok=1
      for u in readeros readeros-hardware readeros-ssh; do
        f="$SB/etc/upstart/$u.conf"
        grep -q '^start on started filesystems$' "$f" 2>/dev/null && grep -q '^stop on stopping filesystems$' "$f" && grep -q '^respawn$' "$f" && grep -q "^exec /bin/sh /opt/readeros/tools/readeros-boot.sh run " "$f" || ok=0
      done
      [ "$ok" = 1 ] && pass "upstart (Kindle): three jobs installed, started with the file systems, respawned" || fail "upstart job files"
      grep -q '^start on starting shutdown$' "$SB/etc/upstart/readeros-shutdown.conf" 2>/dev/null && grep -q '^task$' "$SB/etc/upstart/readeros-shutdown.conf" && grep -q '^    exit 0$' "$SB/etc/upstart/readeros-shutdown.conf" && grep -q 'T=/opt/readeros/tools/readeros-shutdown.sh$' "$SB/etc/upstart/readeros-shutdown.conf" && pass "upstart (Kindle): the shutdown job runs before the stock shutdown, with a time limit, and cannot fail" || fail "shutdown job"
      grep -q '^start on starting lab126_gui$' "$SB/etc/upstart/readeros-gate.conf" 2>/dev/null && grep -q '^task$' "$SB/etc/upstart/readeros-gate.conf" && pass "upstart (Kindle): the gate job runs before the stock interface (start on starting lab126_gui)" || fail "gate job"
      expect "Kindle layout: data in /var/local/readeros, books in /mnt/us/documents/Books, logs linked from /var/log/readeros" sh -c "grep -q '^DATA_DIR=/var/local/readeros' '$SB/etc/readeros/layout.conf' && test -d '$SB/var/local/readeros' && test -d '$SB/mnt/us/documents/Books' && test -L '$SB/var/log/readeros'"
      expect "Kindle device.conf: USB network at boot, Wi-Fi off, SSH let in on the USB network only, over Wi-Fi in rescue mode" sh -c "grep -q '^USB_DEFAULT_MODE=network' '$SB/etc/readeros/device.conf' && grep -q '^WIFI_AT_BOOT=off' '$SB/etc/readeros/device.conf' && grep -q '^SSH_FIREWALL_CMD=.*iptables -I INPUT -i usb0 -p tcp --dport %p -j ACCEPT' '$SB/etc/readeros/device.conf' && ! grep -q '^SSH_FIREWALL_CMD=.*iptables -I INPUT -p tcp' '$SB/etc/readeros/device.conf' && grep -q '^SSH_RESCUE_OPEN_CMD=.*-i wlan0 -p tcp --dport %p -j ACCEPT' '$SB/etc/readeros/device.conf' && ! grep -q '^USB_DEFAULT_MODE=' '$SB/etc/readeros/readeros.conf'"
      # /var is a tmpfs on a Kindle: nothing may be created under /var/local before the partition is mounted
      printf 'tmpfs /var tmpfs rw 0 0\n' >"$WORK/mounts.early"
      printf 'tmpfs /var tmpfs rw 0 0\n/dev/mmcblk2p6 /var/local ext3 rw 0 0\nfsp /mnt/us fuse.fsp rw 0 0\n' >"$WORK/mounts.late"
      mv "$SB/var/local/readeros" "$SB/var/local/readeros.aside"
      READEROS_ROOT="$SB" READEROS_PROC_MOUNTS="$WORK/mounts.early" sh -c ". '$SB/opt/readeros/tools/readeros-lib.sh'; load_layout; prepare_runtime_dirs; storage_mounted data" ; early=$?
      [ "$early" != 0 ] && [ ! -e "$SB/var/local/readeros" ] && pass "Kindle boot: the data directory is not created (on the tmpfs) before /var/local is mounted" || fail "data directory created before the partition was mounted"
      mv "$SB/var/local/readeros.aside" "$SB/var/local/readeros"
      expect "Kindle boot: once /var/local and /mnt/us are mounted the storage counts as ready" env READEROS_ROOT="$SB" READEROS_PROC_MOUNTS="$WORK/mounts.late" sh -c ". '$SB/opt/readeros/tools/readeros-lib.sh'; load_layout; storage_mounted data && storage_mounted books"
      READEROS_ROOT="$SB" READEROS_INIT_SYSTEM=upstart sh "$SB/opt/readeros/tools/readeros-recovery.sh" uninstall-boot >/dev/null 2>&1
      if [ ! -e "$SB/etc/upstart/readeros.conf" ] && [ ! -e "$SB/etc/upstart/readeros-gate.conf" ] && [ ! -e "$SB/etc/upstart/readeros-shutdown.conf" ] && [ -e "$SB/etc/upstart/readeros-ssh.conf" ] && [ -x "$SB/opt/readeros/current/bin/readeros" ]; then
        pass "'recovery uninstall-boot' removes the UI jobs and the gate, keeps SSH, programs and data"
      else fail "uninstall-boot"; fi ;;
    sysv)
      grep -q 'BOOT=/opt/readeros/tools/readeros-boot.sh' "$SB/etc/init.d/readeros" 2>/dev/null && [ -x "$SB/etc/init.d/readeros" ] && [ -L "$SB/etc/rc5.d/S99readeros" ] \
        && pass "SysV: /etc/init.d/readeros installed, executable and linked into the runlevel" || fail "SysV init script" ;;
  esac
  expect "$init: installed but not started with --no-start; release verified" sh -c "'$SB/opt/readeros/current/bin/readeros' verify-release '$SB/opt/readeros/current' && [ -z \"\$(cat '$SB/var/run/readeros/app.pid' 2>/dev/null)\" ]"
done
# manual mode on a Kindle: the job in front of the stock interface is not installed until "enable"
new_sandbox manual-kindle
mkdir -p "$SB/etc/upstart"; : >"$SB/etc/upstart/lab126_gui.conf"; : >"$SB/etc/upstart/filesystems.conf"
READEROS_ROOT="$SB" READEROS_INIT_SYSTEM=upstart sh "$PKG1/readeros-install.sh" --package "$PKG1/readeros-device.tar.gz" --runtime "$PKG1/readeros-runtime.tar.gz" \
  --authorized-keys "$KEYS/id_ed25519.pub" --platform kindle --takeover manual --no-start >"$WORK/init-manual-kindle.log" 2>&1; rc=$?
if [ "$rc" = 0 ] && [ -f "$SB/etc/upstart/readeros-ssh.conf" ] && [ ! -e "$SB/etc/upstart/readeros-gate.conf" ] && [ ! -e "$SB/etc/upstart/readeros-shutdown.conf" ] && [ -f "$SB/etc/readeros/disabled" ]; then
  pass "--takeover manual (Kindle): SSH job installed, UI disabled, nothing placed in front of the stock interface"
else fail "--takeover manual (Kindle)" "rc $rc; $(tail -3 "$WORK/init-manual-kindle.log")"; fi
READEROS_ROOT="$SB" READEROS_INIT_SYSTEM=upstart sh -c ". '$SB/opt/readeros/tools/readeros-lib.sh'; load_layout; install_gate_job"
grep -q '^exec /bin/sh /opt/readeros/tools/readeros-gate.sh$' "$SB/etc/upstart/readeros-gate.conf" 2>/dev/null && [ -f "$SB/etc/upstart/readeros-shutdown.conf" ] && pass "the gate job is installed by 'readeros recovery enable' (install_gate_job), with real paths" || fail "install_gate_job"
# installation from the device's USB storage, without a network
new_sandbox usb-kindle
mkdir -p "$SB/etc/upstart" "$SB/var/local/somedir"; : >"$SB/etc/upstart/lab126_gui.conf"; : >"$SB/etc/upstart/filesystems.conf"
echo keep >"$SB/var/local/somedir/file"
VOL="$WORK/vol/READER'S DISK"; rm -rf "$WORK/vol" "$WORK/usb-collect"; mkdir -p "$VOL/extensions"
SETUP="$VOL/readeros-setup"
head -c 3000000 /dev/urandom >"$WORK/usb-rootdev.img"
usb_setup() { # SANDBOX ROOTDEV [MODE]
  READEROS_ROOT="$1" READEROS_INIT_SYSTEM=upstart READEROS_SETUP_FOREGROUND=1 READEROS_SETUP_ROOTDEV="$2" TMPDIR="$WORK" \
    READEROS_SETUP_INSTALL_ARGS="--platform kindle --no-start" sh "$SETUP/readeros-usb-setup.sh" ${3:-} >"$WORK/usb-setup.log" 2>&1
}
if sh "$PKG1/usb-stage.sh" --authorized-keys "$KEYS/id_ed25519" "$VOL" >"$WORK/usb-stage.log" 2>&1 || [ -e "$SETUP/authorized_keys" ]; then
  fail "usb-stage.sh refuses a private key"
else pass "usb-stage.sh refuses a private key and copies nothing"; fi
if sh "$PKG1/usb-stage.sh" --authorized-keys "$KEYS/id_ed25519.pub" --kual "$VOL" >"$WORK/usb-stage.log" 2>&1 \
  && cmp -s "$PKG1/readeros-device.tar.gz" "$SETUP/readeros-device.tar.gz" && cmp -s "$KEYS/id_ed25519.pub" "$SETUP/authorized_keys" \
  && grep -q '^TAKEOVER=manual$' "$SETUP/setup.conf" && [ -f "$VOL/extensions/readeros-setup/menu.json" ] \
  && ! grep -rlE '^-----BEGIN [A-Z ]*PRIVATE KEY-----' "$VOL" >/dev/null; then
  pass "usb-stage.sh: packages, installer, public key and setup script on the volume (path with a space and a quote), no private key"
else fail "usb-stage.sh" "$(tail -3 "$WORK/usb-stage.log")"; fi
# a damaged copy stops the setup before the backup and before any change
# (the byte written must differ from the one that is there: 'x' over an 'x' damages nothing)
[ "$(dd if="$SETUP/readeros-device.tar.gz" bs=1 skip=1000 count=1 2>/dev/null)" = x ] && damage=y || damage=x
printf '%s' "$damage" | dd of="$SETUP/readeros-device.tar.gz" bs=1 seek=1000 conv=notrunc 2>/dev/null
usb_setup "$SB" "$WORK/usb-rootdev.img"; rc=$?
if [ "$rc" != 0 ] && grep -q '^STEP=check$' "$SETUP/status.txt" && [ ! -e "$SB/opt/readeros" ] && [ ! -e "$SETUP/backup/rootfs.ok" ]; then
  pass "USB setup: a damaged package is refused, nothing is installed"
else fail "USB setup: damaged package" "rc $rc; $(tail -3 "$SETUP/status.txt")"; fi
sh "$PKG1/usb-stage.sh" --authorized-keys "$KEYS/id_ed25519.pub" "$VOL" >"$WORK/usb-stage.log" 2>&1
# no verified backup, no installation
usb_setup "$SB" "$WORK/no-such-device"; rc=$?
if [ "$rc" != 0 ] && grep -q '^STEP=backup$' "$SETUP/status.txt" && [ ! -e "$SB/opt/readeros" ]; then
  pass "USB setup: without a readable root partition there is no backup and no installation"
else fail "USB setup: unreadable root partition" "rc $rc; $(tail -3 "$SETUP/status.txt")"; fi
usb_setup "$SB" "$WORK/usb-rootdev.img"; rc=$?
if [ "$rc" = 0 ] && grep -q '^RESULT=ok$' "$SETUP/status.txt" && gzip -dc "$SETUP/backup/rootfs.img.gz" | cmp -s - "$WORK/usb-rootdev.img" \
  && grep -q '^bytes=3000000$' "$SETUP/backup/rootfs.ok" && gzip -dc "$SETUP/backup/var-local.tar.gz" | tar -tf - | grep -q 'somedir/file'; then
  pass "USB setup: the root partition image is complete and verified, /var/local is archived"
else fail "USB setup: backup" "rc $rc; $(tail -3 "$SETUP/status.txt")"; fi
if "$SB/opt/readeros/current/bin/readeros" verify-release "$SB/opt/readeros/current" >/dev/null 2>&1 && [ -f "$SB/etc/readeros/disabled" ] \
  && [ -f "$SB/etc/upstart/readeros-ssh.conf" ] && [ ! -e "$SB/etc/upstart/readeros-gate.conf" ] && [ ! -e "$SB/etc/upstart/readeros-shutdown.conf" ] && [ "$(cat "$SETUP/install.rc")" = 0 ] \
  && [ -s "$SETUP/report/system.txt" ] && [ -s "$SETUP/report/after-install.txt" ] && [ ! -e "$WORK/readeros-usb-setup.lock" ]; then
  pass "USB setup: ReaderOS installed in manual mode (SSH job, UI disabled, stock interface not held back), report written"
else fail "USB setup: install" "$(tail -3 "$SETUP/install.log" 2>/dev/null)"; fi
usb_setup "$SB" "$WORK/usb-rootdev.img" backup; rc=$?
[ "$rc" = 0 ] && grep -q 'already here' "$SETUP/status.txt" && pass "USB setup: a second run reuses the verified backup" || fail "USB setup: second run" "rc $rc"
if sh "$PKG1/usb-stage.sh" --collect "$WORK/usb-collect" "$VOL" >"$WORK/usb-collect.log" 2>&1 && cmp -s "$SETUP/backup/rootfs.img.gz" "$WORK/usb-collect/backup/rootfs.img.gz" \
  && [ -s "$WORK/usb-collect/report/system.txt" ] && grep -q 'rootfs.img.gz: 3000000 bytes' "$WORK/usb-collect.log"; then
  pass "usb-stage.sh --collect copies the results back and verifies the backup"
else fail "usb-stage.sh --collect" "$(tail -3 "$WORK/usb-collect.log")"; fi
# manual mode: everything installed, only SSH runs, the UI stays off until it is enabled
new_sandbox manual
deploy "$PKG1" --takeover manual; rc=$?
if [ "$rc" = 0 ] && [ -f "$SB/etc/readeros/disabled" ] && [ -z "$(suppid app)" ] && [ -n "$(suppid ssh)" ] && ssh_sb true 2>/dev/null; then
  pass "--takeover manual: the release is installed and verified, SSH runs, the UI is not started"
else fail "--takeover manual" "rc $rc; $(tail -3 "$WORK/deploy.log")"; fi
ros start >/dev/null 2>&1
wait_ok 40 && view_is library && pass "manual mode: 'readeros start' brings the UI up for a try" || fail "manual mode: readeros start"
ros stop >/dev/null 2>&1
# the trial from the USB storage: a person has to prove that the screen works before ReaderOS becomes the boot interface
echo "SIM_COUNT_INJECTED_INPUT=1" >>"$SB/etc/readeros/readeros.conf"
usb_trial() {
  READEROS_ROOT="$SB" READEROS_SETUP_FOREGROUND=1 TMPDIR="$WORK" READEROS_SETUP_REBOOT_CMD="touch $WORK/usb-rebooted" \
    READEROS_SETUP_HOLD_CMD="echo hold >>$WORK/trial-cmds" READEROS_SETUP_RELEASE_CMD="echo release >>$WORK/trial-cmds" \
    sh "$SETUP/readeros-usb-trial.sh" >"$WORK/usb-trial.log" 2>&1
}
rm -f "$WORK/trial-cmds"
rm -f "$WORK/usb-rebooted"
sh "$PKG2/usb-stage.sh" --authorized-keys "$KEYS/id_ed25519.pub" --trial-enables-boot --trial-wait 8 "$VOL" >"$WORK/usb-stage.log" 2>&1
usb_trial; rc=$?
if current_is "$V2" && [ "$(readlink "$SB/opt/readeros/previous")" = "releases/$V1" ] && [ -f "$SB/etc/readeros/disabled" ] && grep -q "updating the installed ReaderOS $V1" "$SETUP/setup.log"; then
  pass "USB trial: a newer package on the storage is installed as an update first (manual mode kept, $V1 kept for a rollback)"
else fail "USB trial: update in manual mode" "$(tail -3 "$SETUP/install.log" 2>/dev/null)"; fi
if [ "$rc" != 0 ] && grep -q '^STEP=trial$' "$SETUP/status.txt" && grep -q 'no touch or page key' "$SETUP/status.txt" && [ -f "$SB/etc/readeros/disabled" ] \
  && [ -z "$(suppid app)" ] && [ ! -e "$WORK/usb-rebooted" ] && [ -s "$SETUP/report/trial-screen-start.png" ]; then
  pass "USB trial: nobody touches the screen -> ReaderOS stops again, stays disabled at boot, no reboot (screenshot saved)"
else fail "USB trial without input" "rc $rc; $(tail -2 "$SETUP/status.txt")"; fi
if [ "$(tr '\n' ' ' <"$WORK/trial-cmds" 2>/dev/null)" = "hold release " ] && grep -q '"realInputs": 0' "$SETUP/report/trial-input.json" \
  && grep -q 'input devices: ' "$SETUP/setup.log"; then
  pass "USB trial: the device's own interface is held during the trial and released after it; what the input devices delivered is in the report"
else fail "USB trial hold/release and input report" "$(tr '\n' ' ' <"$WORK/trial-cmds" 2>/dev/null); $(head -c 200 "$SETUP/report/trial-input.json" 2>/dev/null)"; fi
rm -f "$WORK/trial-cmds"
sh "$PKG2/usb-stage.sh" --authorized-keys "$KEYS/id_ed25519.pub" --trial-enables-boot --trial-wait 40 "$VOL" >"$WORK/usb-stage.log" 2>&1
rm -f "$WORK/usb-trial.rc" "$SETUP/report/trial-state-start.json"
( usb_trial; echo "$?" >"$WORK/usb-trial.rc" ) &
wait_for 60 test -s "$SETUP/report/trial-state-start.json"
ros ctl tap-id tab:library >/dev/null 2>&1; ros ctl tap-id category:book >/dev/null 2>&1
ros ctl tap-id "$(ros ctl hits | python3 -c 'import json,sys; print(next(k for k in json.load(sys.stdin) if k.startswith("book:")))')" >/dev/null 2>&1
wait_for 40 test -f "$WORK/usb-trial.rc"
if [ "$(cat "$WORK/usb-trial.rc" 2>/dev/null)" = 0 ] && grep -q '^BOOT=enabled$' "$SETUP/status.txt" && [ ! -f "$SB/etc/readeros/disabled" ] \
  && [ -f "$SB/var/lib/readeros/system/probation" ] && [ -e "$WORK/usb-rebooted" ] && wait_ok 40; then
  pass "USB trial: a book opened by touch proves the screen -> ReaderOS becomes the boot interface on probation, reboot requested"
else fail "USB trial with input" "rc $(cat "$WORK/usb-trial.rc" 2>/dev/null); $(tail -3 "$SETUP/setup.log")"; fi
ros stop >/dev/null 2>&1; ros recovery disable >/dev/null 2>&1
[ ! -e "$SB/var/lib/readeros/system/probation" ] && [ -f "$SB/etc/readeros/disabled" ] && pass "'readeros recovery disable' also ends a probation" || fail "disable during probation"
ros recovery enable >/dev/null 2>&1
wait_ok 40 && [ ! -f "$SB/etc/readeros/disabled" ] && pass "manual mode: 'readeros recovery enable' makes ReaderOS start at boot" || fail "manual mode: enable"
# a small system partition (the Kindle's has 512 MB): an update that does not fit gives up the older release, never the active one
kb() { gzip -dc "$1" | wc -c | awk '{print int($1 / 1024)}'; }
used=$(du -sk "$SB/opt/readeros" | awk '{print $1}'); rel=$(du -sk "$SB/opt/readeros/releases/$V1" | awk '{print $1}')
need=$(( ( $(kb "$PKG3/readeros-device.tar.gz") + $(kb "$PKG3/readeros-runtime.tar.gz") ) * 3 / 2 + 4096 ))
small_install() { READEROS_ROOT="$SB" READEROS_TEST_DISK_KB="$1" sh "$PKG3/readeros-install.sh" --package "$PKG3/readeros-device.tar.gz" --runtime "$PKG3/readeros-runtime.tar.gz" >"$WORK/small.log" 2>&1; }
small_install $(( used + 2000 )); rc=$?
if [ "$rc" != 0 ] && grep -q 'not enough free space' "$WORK/small.log" && [ -d "$SB/opt/readeros/releases/$V1" ] && current_is "$V2"; then
  pass "small partition: an update that cannot fit is refused and no release is given up for nothing"
else fail "small partition: refusal" "rc $rc; $(tail -2 "$WORK/small.log")"; fi
small_install $(( used + need - rel / 2 )); rc=$?
if [ "$rc" = 0 ] && grep -q 'little room: removed the older release' "$WORK/small.log" && [ ! -e "$SB/opt/readeros/releases/$V1" ] && current_is "$V3" \
  && [ "$(readlink "$SB/opt/readeros/previous")" = "releases/$V2" ] && wait_ok 40; then
  pass "small partition: the update makes room by removing the older release; the active one becomes the rollback target"
else fail "small partition: make room" "rc $rc; $(tail -3 "$WORK/small.log")"; fi
SB=$mainSB; PORT=$mainPORT
fi

# ============================================================================================
{
  echo "ReaderOS pre-deployment test report"
  echo "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)   build machine: $(uname -sm)   quick: $QUICK   only: ${ONLY:-all}"
  echo "ARM package: $(sed -n 's/^  "version": "\(.*\)",/\1/p' "$OUT/manifest.json") ($(sed -n 's/^  "arch": "\(.*\)",/\1/p' "$OUT/manifest.json"))"
  echo
  printf '%s\n' "${RESULTS[@]}"
  echo
  echo "$PASS passed, $FAIL failed"
} >"$REPORT"
printf '\n%s passed, %s failed   (report: %s)\n' "$PASS" "$FAIL" "$REPORT"
[ "$FAIL" = 0 ]
