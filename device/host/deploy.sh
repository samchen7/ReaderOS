#!/bin/sh
# deploy.sh - install or update ReaderOS on a device over root SSH.
#
#   ./deploy.sh [options] root@DEVICE
#
#   -p, --port N              SSH port of the device (default 22)
#   -i, --identity FILE       private key for the ssh client. It stays on this
#                             computer; only the matching PUBLIC key is copied.
#   --authorized-keys FILE    public key(s) to authorize for root on the device
#                             (default: IDENTITY.pub, else ~/.ssh/id_ed25519.pub,
#                             id_ecdsa.pub, id_rsa.pub)
#   --dir DIR                 where the packages are (default: next to this script)
#   --platform NAME           kindle | generic (default: detected on the device)
#   --takeover MODE           gate (default): boot into ReaderOS. manual: install
#                             everything but start only SSH; try the UI with
#                             "readeros start", make it permanent with
#                             "readeros recovery enable" (recommended for the
#                             first deployment on a device model that was
#                             never tested)
#   --books-dir DIR           where the PDFs live on the device
#   --base-dir DIR            install under DIR instead of /opt/readeros
#   --reboot                  reboot the device afterwards and check that it
#                             comes back with SSH and the library UI
#   --no-ui-walk              skip the "open a PDF through the UI" check
#   --keep-failed             keep a failed release on the device for inspection
#   --dry-run                 run all checks, upload nothing, change nothing
#
# Steps: check the packages (SHA-256) -> check SSH -> check CPU, memory, disk
# and system version -> upload -> verify SHA-256 on the device -> back up the
# reading data -> unpack into a new release directory -> switch the "current"
# link atomically -> install the boot services -> start and check them ->
# roll back automatically when a check fails -> print SSH address, service
# status and log location.
#
# Exit codes: 0 ok, 1 refused before anything changed, 3 update failed and was
# rolled back, 4 first install failed (UI stopped, SSH kept), 5 the device did
# not come back after --reboot.

set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/host-lib.sh" # @@HOSTLIB@@

DIR=$HERE AUTH_KEYS="" REBOOT=0 DRY=0 PASS=""
while [ $# -gt 0 ]; do
    case $1 in
        -p|--port) PORT=$2; shift 2 ;;
        -i|--identity) IDENTITY=$2; shift 2 ;;
        --authorized-keys) AUTH_KEYS=$2; shift 2 ;;
        --dir) DIR=$2; shift 2 ;;
        --platform|--takeover|--books-dir|--base-dir) PASS="$PASS $1 '$2'"; shift 2 ;;
        --no-ui-walk|--keep-failed) PASS="$PASS $1"; shift ;;
        --reboot) REBOOT=1; shift ;;
        --dry-run) DRY=1; shift ;;
        --local-root) LOCAL_ROOT=$2; shift 2 ;;   # test mode: a sandbox directory instead of SSH
        -h|--help) sed -n '2,38p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*) die "unknown option $1 (see --help)" ;;
        *) TARGET=$1; shift ;;
    esac
done
[ -n "$TARGET" ] || [ -n "$LOCAL_ROOT" ] || die "usage: ./deploy.sh [options] root@DEVICE   (see --help)"
PORT=${PORT:-22}
if [ -z "$LOCAL_ROOT" ]; then
    case $TARGET in *@*) ;; *) TARGET="root@$TARGET" ;; esac
    [ "${TARGET%%@*}" = root ] || die "ReaderOS is installed as root: use root@${TARGET#*@}"
fi

# ---- 1. packages ---------------------------------------------------------------------------
step 1/9 "Checking the packages"
for f in readeros-device.tar.gz readeros-runtime.tar.gz readeros-install.sh SHA256SUMS manifest.json; do
    [ -f "$DIR/$f" ] || die "$DIR/$f is missing (build the packages first: scripts/device/build-packages.sh)"
done
sum_of() { sed -n "s/^\([0-9a-f]\{64\}\)  $1\$/\1/p" "$DIR/SHA256SUMS" | head -n 1; }
for f in readeros-device.tar.gz readeros-runtime.tar.gz readeros-install.sh; do
    want=$(sum_of "$f")
    [ -n "$want" ] || die "SHA256SUMS has no entry for $f"
    got=$(host_sha256 "$DIR/$f")
    [ "$got" = "$want" ] || die "$f does not match SHA256SUMS (the file is damaged or was changed)"
    ok "$f  $got"
done
PKG_SHA=$(sum_of readeros-device.tar.gz)
RT_SHA=$(sum_of readeros-runtime.tar.gz)
mf() { sed -n "s/^[[:space:]]*\"$1\":[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$DIR/manifest.json" | head -n 1; }
VERSION=$(mf version)
PKG_ARCH=$(mf arch)
say "    ReaderOS $VERSION for $PKG_ARCH"
# A package must never carry a private key.
for f in readeros-device.tar.gz readeros-runtime.tar.gz; do
    if gzip -dc "$DIR/$f" | tar -tf - | grep -E '(host_key|id_rsa|id_ed25519|id_ecdsa|\.pem)$' >/dev/null; then
        die "$f contains what looks like a private key; refusing to deploy it"
    fi
done
ok "no private key in the packages"

if [ -z "$AUTH_KEYS" ]; then
    for c in ${IDENTITY:+"$IDENTITY.pub"} "$HOME/.ssh/id_ed25519.pub" "$HOME/.ssh/id_ecdsa.pub" "$HOME/.ssh/id_rsa.pub"; do
        if [ -f "$c" ]; then AUTH_KEYS=$c; break; fi
    done
fi
if [ -n "$AUTH_KEYS" ]; then
    [ -f "$AUTH_KEYS" ] || die "public key file not found: $AUTH_KEYS"
    grep -q 'PRIVATE KEY' "$AUTH_KEYS" && die "$AUTH_KEYS is a PRIVATE key. Pass the public key (.pub); the private key never leaves this computer."
    ok "public key to authorize: $AUTH_KEYS"
else
    warn "no public key found on this computer; the install only succeeds when the device already has one authorized"
fi

# ---- 2. SSH --------------------------------------------------------------------------------
step 2/9 "Checking SSH"
if [ -n "$LOCAL_ROOT" ]; then
    mkdir -p "$LOCAL_ROOT" || die "cannot create $LOCAL_ROOT"
    ok "test mode: sandbox root $LOCAL_ROOT"
else
    out=$(remote 'echo readeros-ssh-ok; id -u' 2>&1) || die "cannot log in as $TARGET on port $PORT with a public key:
$out
Check the address, that the SSH server of the device is running and that your key is authorized (./ssh-test.sh helps)."
    printf '%s\n' "$out" | grep -q '^readeros-ssh-ok$' || die "unexpected answer from the device: $out"
    [ "$(printf '%s\n' "$out" | tail -n 1)" = 0 ] || die "$TARGET is not root on the device (uid $(printf '%s\n' "$out" | tail -n 1))"
    ok "logged in as root on $(device_host) port $PORT (public key)"
fi

# ---- 3. device -----------------------------------------------------------------------------
step 3/9 "Checking the device (CPU, memory, disk, system version)"
info=$(remote '
m=$(uname -m); case $m in armv7*|armv8l) m=armv7 ;; aarch64|arm64) m=aarch64 ;; esac
echo "arch=$m"
echo "kernel=$(uname -sr)"
for f in /etc/prettyversion.txt /etc/os-release /etc/version /etc/issue; do [ -f "$f" ] && { echo "system=$(head -n 1 "$f" | tr -d "\r")"; break; }; done
echo "mem_kb=$(awk "/^MemTotal:/ {print \$2}" /proc/meminfo 2>/dev/null)"
echo "installed=$(readlink "'"$(rprefix)"'/opt/readeros/current" 2>/dev/null | sed "s|.*/||")"
for d in /opt /var/tmp /tmp /mnt/us /var/local; do [ -d "'"$(rprefix)"'$d" ] && echo "free:$d=$(df -Pk "'"$(rprefix)"'$d" 2>/dev/null | awk "NR==2 {print \$4}")"; done
true') || die "cannot query the device"
get() { printf '%s\n' "$info" | sed -n "s/^$1=//p" | head -n 1; }
DEV_ARCH=$(get arch)
say "    CPU: $DEV_ARCH   kernel: $(get kernel)   system: $(get system)"
say "    memory: $(get mem_kb) kB   installed ReaderOS: $(get installed)"
printf '%s\n' "$info" | sed -n 's/^free:\(.*\)=\(.*\)$/    free space \1: \2 kB/p'
[ "$DEV_ARCH" = "$PKG_ARCH" ] || die "this package is built for $PKG_ARCH but the device CPU is $DEV_ARCH. Nothing was changed."
mem=$(get mem_kb)
if [ -n "$mem" ] && [ "$mem" -lt 100000 ]; then die "the device has only $mem kB of memory; ReaderOS needs at least 100 MB"; fi
ok "the package matches the device"

need_kb=$(( ( $(wc -c <"$DIR/readeros-device.tar.gz") + $(wc -c <"$DIR/readeros-runtime.tar.gz") ) / 1024 + 2048 ))
STAGE=""
for d in /var/tmp /tmp /mnt/us /var/local /opt; do
    free=$(printf '%s\n' "$info" | sed -n "s|^free:$d=||p")
    if [ -n "$free" ] && [ "$free" -gt "$need_kb" ]; then STAGE="$(rprefix)$d/readeros-staging-$$"; break; fi
done
if [ -z "$STAGE" ] && [ -n "$LOCAL_ROOT" ]; then STAGE="$LOCAL_ROOT/var/tmp/readeros-staging-$$"; fi
[ -n "$STAGE" ] || die "no directory on the device has $need_kb kB free for the upload"
ok "upload directory: $STAGE"

if [ "$DRY" = 1 ]; then
    say ""
    say "Dry run: all checks passed. Nothing was uploaded or changed."
    exit 0
fi

# ---- 4. upload -----------------------------------------------------------------------------
step 4/9 "Uploading"
remote "mkdir -p '$STAGE' && chmod 700 '$STAGE'" || die "cannot create $STAGE on the device"
cleanup_stage() {
    remote "for f in readeros-install.sh readeros-device.tar.gz readeros-runtime.tar.gz authorized_keys run-install.sh install.out install.rc; do rm -f '$STAGE'/\$f; done; rmdir '$STAGE' 2>/dev/null; true" >/dev/null 2>&1 || true
}
for f in readeros-install.sh readeros-device.tar.gz readeros-runtime.tar.gz; do
    upload "$DIR/$f" "$STAGE/$f" || { cleanup_stage; die "upload of $f failed"; }
    ok "$f ($(( $(wc -c <"$DIR/$f") / 1024 )) kB)"
done
KEY_OPT=""
if [ -n "$AUTH_KEYS" ]; then
    upload "$AUTH_KEYS" "$STAGE/authorized_keys" || { cleanup_stage; die "upload of the public key failed"; }
    KEY_OPT="--authorized-keys '$STAGE/authorized_keys'"
fi

# ---- 5. install on the device ------------------------------------------------------------------
step 5/9 "Installing on the device (SHA-256 check, backup, atomic switch, services, checks)"
# The installer runs detached from this SSH session: a connection that drops
# half way (USB network re-plugged, Wi-Fi roaming) cannot interrupt it.
RUNNER=$(mktemp "${TMPDIR:-/tmp}/readeros-run.XXXXXX") || die "cannot create a temporary file"
cat >"$RUNNER" <<RUN
#!/bin/sh
cd '$STAGE' || exit 1
sh ./readeros-install.sh --package '$STAGE/readeros-device.tar.gz' --package-sha256 $PKG_SHA --runtime '$STAGE/readeros-runtime.tar.gz' --runtime-sha256 $RT_SHA $KEY_OPT $PASS >install.out 2>&1
echo \$? >install.rc
RUN
upload "$RUNNER" "$STAGE/run-install.sh" || { rm -f "$RUNNER"; cleanup_stage; die "upload of the install runner failed"; }
rm -f "$RUNNER"
remote "nohup sh '$STAGE/run-install.sh' </dev/null >/dev/null 2>&1 &" || { cleanup_stage; die "cannot start the installer on the device"; }
shown=0 fails=0 rc=""
while :; do
    if out=$(remote "sed -n '$((shown + 1)),\$p' '$STAGE/install.out' 2>/dev/null; if [ -f '$STAGE/install.rc' ]; then printf '@@READEROS-RC=%s\\n' \"\$(cat '$STAGE/install.rc')\"; fi" 2>/dev/null); then
        fails=0
    else
        fails=$((fails + 1))
        [ "$fails" -lt 60 ] || die "lost the connection to the device for 5 minutes while it was installing. The installer keeps running there; check later with: readeros status"
        sleep 5
        continue
    fi
    body=$(printf '%s\n' "$out" | grep -v '^@@READEROS-RC=')
    if [ -n "$body" ]; then
        printf '%s\n' "$body" | sed 's/^/    | /'
        shown=$((shown + $(printf '%s\n' "$body" | wc -l)))
    fi
    [ -z "$rc" ] || break     # one more pass after the result appeared: show the last lines
    rc=$(printf '%s\n' "$out" | sed -n 's/^@@READEROS-RC=//p' | tail -n 1)
    [ -n "$rc" ] || sleep 2
done

step 6/9 "Removing the upload"
cleanup_stage
ok "$STAGE removed"

case ${rc:-} in
    0) ;;
    3) say ""; say "DEPLOYMENT FAILED: the new release did not pass its checks and was ROLLED BACK."
       say "The device runs the previous release again; the reading data was not touched."
       say "Details: ssh -p $PORT $TARGET $(readeros_cmd | sed "s|^$(rprefix)||") logs install"; exit 3 ;;
    4) say ""; say "DEPLOYMENT FAILED: the first install did not pass its checks."
       say "The ReaderOS UI was stopped and deactivated; SSH still works."; exit 4 ;;
    *) say ""; say "DEPLOYMENT REFUSED OR INTERRUPTED (installer result: ${rc:-unknown}). See the messages above; nothing was activated."; exit 1 ;;
esac

# ---- 7. verify over a fresh connection --------------------------------------------------------
step 7/9 "Verifying over a new connection"
RCMD=$(readeros_cmd)
if remote "[ -f '$(rprefix)/etc/readeros/disabled' ]"; then
    say "    ReaderOS is installed in manual mode: SSH runs, the UI is switched off."
    if [ -z "$LOCAL_ROOT" ]; then
        for p in $(remote "cat \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/ssh.ports\" 2>/dev/null" 2>/dev/null || echo "22 2222"); do
            [ "$(remote_on "$p" 'id -u' 2>/dev/null)" = 0 ] && ok "root login with public key works on port $p"
        done
    fi
    say ""
    say "Next:  ssh -p $PORT ${TARGET:-root@device}"
    say "       readeros start             try the UI (readeros stop ends it)"
    say "       readeros recovery enable   boot into ReaderOS from now on"
    exit 0
fi
remote "'$RCMD' status" | sed 's/^/    | /'
remote "'$RCMD' status >/dev/null" || die "the services are not healthy after the install (this should have been rolled back; see '$RCMD logs')"
ok "services healthy"
SSH_PORTS=$(remote "cat \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/ssh.ports\" 2>/dev/null" 2>/dev/null || true)
GOOD_PORT=""
if [ -z "$LOCAL_ROOT" ]; then
    for p in ${SSH_PORTS:-22 2222}; do
        if [ "$(remote_on "$p" 'id -u' 2>/dev/null)" = 0 ]; then
            ok "root login with public key works on port $p"
            [ -n "$GOOD_PORT" ] || GOOD_PORT=$p
        else
            warn "no root login on port $p (another SSH server may own it, or a firewall blocks it)"
        fi
    done
    [ -n "$GOOD_PORT" ] || die "the ReaderOS SSH service is not reachable from this computer on ports ${SSH_PORTS:-22 2222}"
fi

# ---- 8. optional reboot ------------------------------------------------------------------------
step 8/9 "Cold boot check"
if [ "$REBOOT" = 1 ] && [ -z "$LOCAL_ROOT" ]; then
    say "    rebooting the device ..."
    remote "'$RCMD' ctl ping >/dev/null 2>&1; (sleep 1; reboot) >/dev/null 2>&1 &" || true
    sleep 10
    n=0
    PORT=$GOOD_PORT
    until [ "$(remote 'id -u' 2>/dev/null)" = 0 ]; do
        n=$((n + 1))
        [ "$n" -lt 60 ] || { say "The device did not answer on SSH port $PORT within 5 minutes after the reboot."; exit 5; }
        sleep 5
    done
    ok "SSH is back after the reboot"
    n=0
    until remote "'$RCMD' status >/dev/null 2>&1"; do
        n=$((n + 1))
        [ "$n" -lt 36 ] || { remote "'$RCMD' status" | sed 's/^/    | /'; say "ReaderOS did not become healthy within 3 minutes after the reboot."; exit 5; }
        sleep 5
    done
    remote "'$RCMD' ctl state" 2>/dev/null | sed -n 's/^[[:space:]]*"View":[[:space:]]*"\([^"]*\)".*/    screen after boot: \1/p'
    ok "ReaderOS started by itself after the reboot"
else
    say "    skipped (run again with --reboot to let this script reboot the device and check the cold boot)"
fi

# ---- 9. summary --------------------------------------------------------------------------------
step 9/9 "Done"
say "ReaderOS $VERSION is installed and running."
if [ -z "$LOCAL_ROOT" ]; then
    say "  SSH:      ssh -p ${GOOD_PORT:-$PORT} root@$(device_host)"
    say "  Books:    scp -P ${GOOD_PORT:-$PORT} book.pdf root@$(device_host):$(remote "'$RCMD' paths | sed -n 's/^BOOKS_DIR=//p'")/"
fi
remote "'$RCMD' status" | sed -n '/^readeros/p;/^SSH:/p;/^Logs:/p;/^Data:/p' | sed 's/^/  /'
say "  Manage:   readeros status | restart | logs | rollback | recovery   (on the device)"
if [ -n "$LOCAL_ROOT" ]; then
    say "  Verify:   ./verify-device.sh --local-root $LOCAL_ROOT"
else
    say "  Verify:   ./verify-device.sh -p ${GOOD_PORT:-$PORT} $TARGET"
fi
exit 0
