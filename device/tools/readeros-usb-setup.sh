#!/bin/sh
# readeros-usb-setup.sh - back up the device and install ReaderOS from the
# device's own USB storage. No network is needed.
#
# usb-stage.sh (on the computer) copies this script, the packages, the
# installer and the public SSH key into the folder "readeros-setup" on the
# USB storage. On the device it is started by hand, as root:
#
#   KOReader   file browser > readeros-setup > long-press this file >
#              "Execute script"
#   KUAL       "ReaderOS setup" (when usb-stage.sh was run with --kual)
#   a shell    sh /mnt/us/readeros-setup/readeros-usb-setup.sh
#
#   readeros-usb-setup.sh [all|probe|backup|install|trial]      (default: all)
#
# "trial" (started by readeros-usb-trial.sh, which usb-stage.sh writes next to
# this file) is for a device that already has ReaderOS in manual mode:
#
#   1. when the package on the storage is another version than the installed
#      one, it is installed as an update;
#   2. another reading program (KOReader) is ended, not paused: it keeps the
#      touch screen and the page keys to itself for as long as its process
#      exists. The device's own interface is held the way that program holds
#      it (status bar off, window manager paused), and the ReaderOS screen is
#      started for this session only;
#   3. it waits TRIAL_WAIT_SEC for a person to prove that the screen can be
#      read and the touch panel hits: a touch or page key press that reaches
#      ReaderOS AND changes what is shown (open any book). The power key is
#      no proof;
#   4. without that proof ReaderOS is stopped and the device's own interface
#      comes back: nothing was changed. What the input devices delivered is
#      in report/trial-input.json;
#   5. with the proof, and TRIAL_ENABLE_BOOT=1 in setup.conf, ReaderOS is made
#      the boot interface ("readeros recovery enable --probation") and the
#      device reboots. The first boot is on probation: without a touch or a
#      key press within GATE_PROBATION_SEC ReaderOS disables itself again.
#
# Steps; each one is written to status.txt and shown at the top of the screen:
#
#   probe    read-only facts about the device                     -> report/
#   check    the SHA-256 of the packages, free space
#   backup   image of the root partition, archive of /var/local   -> backup/
#            Both are read back and verified. Nothing is installed without
#            a verified backup of the root partition.
#   install  readeros-install.sh with the takeover mode of setup.conf
#            (default "manual": files and the SSH service only, the device
#            keeps booting into its own interface)
#   result   state of the services                                -> report/
#
# The work runs detached from the program that started it, so that program
# returns at once and may even be closed. A second start while one is running
# is refused. When it is done, connect the USB cable again and read
# status.txt, setup.log, install.log and report/.
#
# Environment (tests): READEROS_ROOT (sandbox prefix, as in the installer),
# READEROS_SETUP_FOREGROUND=1 (do not detach), READEROS_SETUP_ROOTDEV (what to
# image instead of the root partition), READEROS_SETUP_INSTALL_ARGS (extra
# installer options), READEROS_SETUP_REBOOT_CMD (instead of "reboot"),
# READEROS_SETUP_HOLD_CMD / READEROS_SETUP_RELEASE_CMD (what holds and
# releases the device's own interface around the trial; setup.conf:
# TRIAL_HOLD_CMD, TRIAL_RELEASE_CMD).

set -u
MODE=${1:-all}
case $MODE in all|probe|backup|install|trial) ;; *) echo "usage: $0 [all|probe|backup|install|trial]" >&2; exit 2 ;; esac

DIR=$(cd "$(dirname "$0")" && pwd)
SELF="$DIR/$(basename "$0")"
ROOT=${READEROS_ROOT:-}
# The program that starts this script may have its own library path.
unset LD_LIBRARY_PATH LD_PRELOAD 2>/dev/null || true
PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PATH:-}"
export PATH

STATUS="$DIR/status.txt"
LOG="$DIR/setup.log"
REPORT="$DIR/report"
BACKUP="$DIR/backup"
LOCK="${TMPDIR:-/tmp}/readeros-usb-setup.lock"

have() { command -v "$1" >/dev/null 2>&1; }
now() { date '+%Y-%m-%d %H:%M:%S'; }
log() { printf '%s %s\n' "$(now)" "$*" >>"$LOG"; }

# show TEXT: one line for the person holding the device.
show() {
    log "$*"
    printf '%s %s\n' "$(now)" "$*" >>"$STATUS"
    [ -n "$ROOT" ] && return 0
    [ "${QUIET_SCREEN:-0}" = 1 ] && return 0   # ReaderOS owns the screen
    sh_text=$(printf '%-58.58s' "ReaderOS setup: $*")
    if have eips; then eips 1 1 "$sh_text" >/dev/null 2>&1 || true
    elif [ -x /mnt/us/libkh/bin/fbink ]; then /mnt/us/libkh/bin/fbink -q -y 1 "$sh_text" >/dev/null 2>&1 || true
    fi
}

sha256_of() {
    if have sha256sum; then sha256sum "$1" | cut -d' ' -f1
    elif have shasum; then shasum -a 256 "$1" | cut -d' ' -f1
    elif have openssl; then openssl dgst -sha256 "$1" | sed 's/^.*= *//'
    else return 1; fi
}
expected_sha() { sed -n "s/^\([0-9a-f]\{64\}\)  $1\$/\1/p" "$DIR/SHA256SUMS" 2>/dev/null | head -n 1; }
free_kb() { df -Pk "$1" 2>/dev/null | awk 'NR==2 {print $4}'; }
conf() { sed -n "s/^$1=//p" "$DIR/setup.conf" 2>/dev/null | tail -n 1 | tr -d '\r'; }

# ---- start: root, one instance, detached ------------------------------------------------
if [ -z "$ROOT" ] && [ "$(id -u)" != 0 ]; then
    echo "$(now) refused: not started as root ($(id))" >>"$STATUS"
    echo "ReaderOS setup must run as root (this is $(id -un 2>/dev/null))." >&2
    exit 1
fi
if [ "${READEROS_SETUP_DETACHED:-}" != 1 ]; then
    if [ -f "$LOCK/pid" ] && kill -0 "$(cat "$LOCK/pid" 2>/dev/null)" 2>/dev/null; then
        echo "ReaderOS setup is already running (see $STATUS)."
        exit 0
    fi
    rm -f "$LOCK/pid" 2>/dev/null; rmdir "$LOCK" 2>/dev/null
    READEROS_SETUP_DETACHED=1
    export READEROS_SETUP_DETACHED
    if [ "${READEROS_SETUP_FOREGROUND:-}" = 1 ]; then
        exec sh "$SELF" "$MODE"
    fi
    if have setsid; then setsid sh "$SELF" "$MODE" </dev/null >/dev/null 2>&1 &
    else nohup sh "$SELF" "$MODE" </dev/null >/dev/null 2>&1 &
    fi
    echo "ReaderOS setup started. Progress: top of the screen and $STATUS"
    exit 0
fi
mkdir "$LOCK" 2>/dev/null || { [ -f "$LOCK/pid" ] && kill -0 "$(cat "$LOCK/pid")" 2>/dev/null && exit 0; mkdir -p "$LOCK"; }
echo $$ >"$LOCK/pid"

AWAKE_BEFORE=""
SCREEN_HELD=0
TRIAL_CMD=""
finish() {
    # a trial that ended half way: stop the session, give the screen back
    if [ -n "$TRIAL_CMD" ]; then "$TRIAL_CMD" stop >>"$LOG" 2>&1 || true; TRIAL_CMD=""; fi
    [ "$SCREEN_HELD" = 1 ] && give_screen_back
    if [ -n "$AWAKE_BEFORE" ]; then lipc-set-prop com.lab126.powerd preventScreenSaver "$AWAKE_BEFORE" >/dev/null 2>&1 || true; fi
    sync
    rm -f "$LOCK/pid"; rmdir "$LOCK" 2>/dev/null
}
trap finish EXIT
trap 'exit 130' INT TERM HUP

mkdir -p "$REPORT" "$BACKUP"
: >"$STATUS"
log "==== readeros-usb-setup $MODE (pid $$, $(id 2>&1)) ===="
# The device must not go to sleep half way through an image of its storage.
if [ -z "$ROOT" ] && have lipc-get-prop && have lipc-set-prop; then
    AWAKE_BEFORE=$(lipc-get-prop com.lab126.powerd preventScreenSaver 2>/dev/null || echo 0)
    lipc-set-prop com.lab126.powerd preventScreenSaver 1 >/dev/null 2>&1 || AWAKE_BEFORE=""
fi

# fail STEP TEXT: stop here; nothing after this point runs.
fail() {
    printf 'RESULT=failed\nSTEP=%s\nREASON=%s\n' "$1" "$2" >>"$STATUS"
    show "FAILED at '$1': $2"
    exit 1
}

# ---- probe ------------------------------------------------------------------------------
# Read-only. Everything the hardware adaptation layer and the installer rely
# on, as this very device reports it.
probe() {
    show "step 1/5: reading device facts"
    {
        echo "== date"; date
        echo "== id"; id
        echo "== uname"; uname -a
        for f in /etc/prettyversion.txt /etc/version.txt /etc/os-release /etc/issue; do [ -f "$f" ] && { echo "== $f"; cat "$f"; }; done
        echo "== cmdline"; cat /proc/cmdline
        echo "== cpuinfo"; cat /proc/cpuinfo
        echo "== meminfo"; cat /proc/meminfo
        echo "== mounts"; cat /proc/mounts
        echo "== partitions"; cat /proc/partitions
        echo "== df"; df -k
        echo "== tools"
        for t in sha256sum openssl eips fbink lipc-set-prop lipc-get-prop mntroot dd gzip tar awk sed setsid nohup iptables iptables-save initctl dropbear sshd usbnetd modprobe ifconfig wpa_cli iwconfig; do
            printf '%s: %s\n' "$t" "$(command -v "$t" 2>/dev/null || echo -)"
        done
        echo "== passwd (no password hashes are copied)"; cut -d: -f1,3,4,6,7 /etc/passwd
        echo "== root in shadow"; awk -F: '$1 == "root" { print (($2 == "" ) ? "empty" : (($2 ~ /^[!*]/) ? "locked" : "password set")) }' /etc/shadow 2>/dev/null
        echo "== env"; env | grep -v -i 'key\|token\|pass' | sort
    } >"$REPORT/system.txt" 2>&1
    {
        echo "== /proc/bus/input/devices"; cat /proc/bus/input/devices
        echo "== /dev/input"; ls -l /dev/input /dev/input/by-path 2>&1
        for d in /sys/class/input/event*; do
            [ -d "$d" ] || continue
            echo "== $d: $(cat "$d/device/name" 2>/dev/null)"
            for c in abs ev key rel sw; do printf '  %s=%s\n' "$c" "$(cat "$d/device/capabilities/$c" 2>/dev/null)"; done
        done
    } >"$REPORT/input.txt" 2>&1
    {
        for d in /sys/class/graphics/fb*; do
            [ -d "$d" ] || continue
            echo "== $d"
            for f in name virtual_size bits_per_pixel stride rotate modes mode state; do printf '  %s=%s\n' "$f" "$(cat "$d/$f" 2>/dev/null | tr '\n' ' ')"; done
        done
        echo "== /dev/fb*"; ls -l /dev/fb* 2>&1
        echo "== backlight"
        for d in /sys/class/backlight/* /sys/class/leds/*; do
            [ -d "$d" ] || continue
            printf '%s brightness=%s max=%s actual=%s\n' "$d" "$(cat "$d/brightness" 2>/dev/null)" "$(cat "$d/max_brightness" 2>/dev/null)" "$(cat "$d/actual_brightness" 2>/dev/null)"
        done
        echo "== power supply"
        for d in /sys/class/power_supply/*; do [ -d "$d" ] && { echo "-- $d"; cat "$d/uevent" 2>/dev/null; }; done
        echo "== lipc"
        for p in "com.lab126.powerd status" "com.lab126.powerd battLevel" "com.lab126.powerd isCharging" "com.lab126.powerd flIntensity" "com.lab126.powerd preventScreenSaver" "com.lab126.cmd wirelessEnable" "com.lab126.wifid cmState" "com.lab126.winmgr orientation"; do
            # shellcheck disable=SC2086
            printf '%s = %s\n' "$p" "$(lipc-get-prop $p 2>&1 | head -n 12 | tr '\n' ' ')"
        done
    } >"$REPORT/display-power.txt" 2>&1
    {
        echo "== /etc/upstart"; ls -la /etc/upstart/ 2>&1
        echo "== /etc/init"; ls -la /etc/init 2>&1 | head -n 5
        echo "== initctl list"; initctl list 2>&1
        echo "== /usr/local"; ls -la /usr/local /usr/local/bin /usr/local/sbin 2>&1
        echo "== /opt"; ls -la /opt 2>&1
        echo "== /var/local"; ls -la /var/local 2>&1
        echo "== ps"; ps 2>&1
        echo "== lsmod"; lsmod 2>&1
    } >"$REPORT/boot-services.txt" 2>&1
    {
        echo "== ifconfig"; ifconfig -a 2>&1
        echo "== route"; route -n 2>&1
        echo "== wireless"; cat /proc/net/wireless 2>&1; iwconfig 2>&1
        echo "== wpa_cli status"; wpa_cli status 2>&1 | grep -v -i 'psk\|pass'
        echo "== listening"; netstat -ltnp 2>&1
        echo "== iptables -S"; iptables -S 2>&1
        echo "== iptables -L -v -n"; iptables -L -v -n 2>&1
        echo "== /etc/sysconfig/iptables"; cat /etc/sysconfig/iptables 2>&1
    } >"$REPORT/network.txt" 2>&1
    dmesg 2>/dev/null | tail -n 300 >"$REPORT/dmesg-tail.txt" 2>&1
    sync
    log "probe written to $REPORT"
}

# ---- check ------------------------------------------------------------------------------
PKG="$DIR/readeros-device.tar.gz"
RT="$DIR/readeros-runtime.tar.gz"
PKG_SHA="" RT_SHA=""
check() {
    show "step 2/5: checking the packages"
    for f in readeros-install.sh readeros-device.tar.gz readeros-runtime.tar.gz SHA256SUMS; do
        [ -s "$DIR/$f" ] || fail check "$f is missing in $DIR"
    done
    sha256_of "$SELF" >/dev/null 2>&1 || fail check "no SHA-256 tool on this device (sha256sum or openssl)"
    PKG_SHA=$(expected_sha readeros-device.tar.gz); RT_SHA=$(expected_sha readeros-runtime.tar.gz)
    [ -n "$PKG_SHA" ] && [ -n "$RT_SHA" ] || fail check "SHA256SUMS does not list the packages"
    [ "$(sha256_of "$PKG")" = "$PKG_SHA" ] || fail check "readeros-device.tar.gz does not match SHA256SUMS (copy it again)"
    [ "$(sha256_of "$RT")" = "$RT_SHA" ] || fail check "readeros-runtime.tar.gz does not match SHA256SUMS (copy it again)"
    inst_sha=$(expected_sha readeros-install.sh)
    [ -z "$inst_sha" ] || [ "$(sha256_of "$DIR/readeros-install.sh")" = "$inst_sha" ] || fail check "readeros-install.sh does not match SHA256SUMS (copy it again)"
    if grep -l '^-----BEGIN [A-Z ]*PRIVATE KEY-----' "$DIR"/* >/dev/null 2>&1; then fail check "a private key is stored in $DIR; remove it"; fi
    log "packages match SHA256SUMS; machine $(uname -m)"
}

# ---- backup -----------------------------------------------------------------------------
root_device() {
    if [ -n "${READEROS_SETUP_ROOTDEV:-}" ]; then printf '%s' "$READEROS_SETUP_ROOTDEV"; return; fi
    rd=$(awk '$2 == "/" && $1 != "rootfs" { d = $1 } END { print d }' /proc/mounts 2>/dev/null)
    if [ "$rd" = /dev/root ] || [ -z "$rd" ]; then
        rd=$(tr ' ' '\n' </proc/cmdline | sed -n 's/^root=//p' | tail -n 1)
    fi
    printf '%s' "$rd"
}
device_bytes() {
    db_sys="/sys/class/block/$(basename "$1")/size"
    if [ -r "$db_sys" ]; then echo $(( $(cat "$db_sys") * 512 )); else wc -c <"$1" | tr -d ' '; fi
}
backup() {
    dev=$(root_device)
    [ -n "$dev" ] && [ -r "$dev" ] || fail backup "cannot find or read the root partition ('$dev')"
    bytes=$(device_bytes "$dev")
    [ -n "$bytes" ] && [ "$bytes" -gt 0 ] || fail backup "cannot tell the size of $dev"
    img="$BACKUP/rootfs.img.gz"
    if [ -f "$BACKUP/rootfs.ok" ] && [ -f "$img" ] && [ "$(sed -n 's/^sha256=//p' "$BACKUP/rootfs.ok")" = "$(sha256_of "$img")" ] \
        && [ "$(sed -n 's/^bytes=//p' "$BACKUP/rootfs.ok")" = "$bytes" ]; then
        show "step 3/5: the verified backup of $dev is already here"
    else
        rm -f "$BACKUP/rootfs.ok"
        # An image of a partition with old data in its free blocks compresses
        # badly: ask for 70 % of its size.
        need=$(( bytes / 1024 * 7 / 10 ))
        free=$(free_kb "$BACKUP")
        if [ -n "$free" ] && [ "$free" -lt "$need" ]; then
            fail backup "the USB storage has $(( free / 1024 )) MB free; the backup needs $(( need / 1024 )) MB"
        fi
        show "step 3/5: backing up $dev ($(( bytes / 1048576 )) MB), a few minutes"
        sync
        if ! dd if="$dev" bs=1048576 2>"$BACKUP/dd.err" | gzip -1 >"$img.part"; then
            fail backup "writing the image failed: $(tail -n 1 "$BACKUP/dd.err")"
        fi
        sync
        show "step 3/5: verifying the backup"
        got=$(gzip -dc "$img.part" 2>>"$LOG" | wc -c | tr -d ' ')
        [ "$got" = "$bytes" ] || fail backup "the image holds $got of $bytes bytes: $(tail -n 1 "$BACKUP/dd.err")"
        mv "$img.part" "$img" || fail backup "cannot rename the image"
        printf 'device=%s\nbytes=%s\nsha256=%s\ndate=%s\nmount=%s\n' "$dev" "$bytes" "$(sha256_of "$img")" "$(now)" \
            "$(awk '$2 == "/" && $1 != "rootfs" { print $4 }' /proc/mounts 2>/dev/null | tail -n 1)" >"$BACKUP/rootfs.ok"
        rm -f "$BACKUP/dd.err"
        sync
        log "root image: $img ($(wc -c <"$img" | tr -d ' ') bytes compressed, $bytes bytes verified)"
    fi
    if [ -d "$ROOT/var/local" ]; then
        if tar -cf - -C "$ROOT/var/local" . 2>>"$LOG" | gzip -1 >"$BACKUP/var-local.tar.gz.part" && gzip -t "$BACKUP/var-local.tar.gz.part" 2>>"$LOG"; then
            mv "$BACKUP/var-local.tar.gz.part" "$BACKUP/var-local.tar.gz"
            log "archive of /var/local: $(wc -c <"$BACKUP/var-local.tar.gz" | tr -d ' ') bytes"
        else
            rm -f "$BACKUP/var-local.tar.gz.part"
            log "WARNING: the archive of /var/local could not be written (the root image is what matters)"
        fi
    fi
    sync
}

# ---- install ----------------------------------------------------------------------------
installed_version() {
    iv_base=$(sed -n 's/^BASE_DIR=//p' "$ROOT/etc/readeros/layout.conf" 2>/dev/null | tail -n 1)
    readlink "$ROOT${iv_base:-/opt/readeros}/current" 2>/dev/null | sed 's|.*/||'
}
readeros_cmd() {
    rc_base=$(sed -n 's/^BASE_DIR=//p' "$ROOT/etc/readeros/layout.conf" 2>/dev/null | tail -n 1)
    printf '%s' "$ROOT${rc_base:-/opt/readeros}/tools/readeros"
}
install() {
    if [ -n "$(installed_version)" ]; then
        # The image of the root partition was taken before the first install;
        # an update only adds a release directory next to the installed one.
        log "updating the installed ReaderOS $(installed_version)"
    else
        [ -f "$BACKUP/rootfs.ok" ] || fail install "there is no verified backup of the root partition"
    fi
    takeover=$(conf TAKEOVER); takeover=${takeover:-manual}
    case $takeover in manual|gate|none) ;; *) fail install "setup.conf: unknown TAKEOVER '$takeover'" ;; esac
    show "step 4/5: installing ReaderOS (takeover: $takeover)"
    set -- --package "$PKG" --package-sha256 "$PKG_SHA" --runtime "$RT" --runtime-sha256 "$RT_SHA" --takeover "$takeover"
    if [ -s "$DIR/authorized_keys" ]; then set -- "$@" --authorized-keys "$DIR/authorized_keys"
    else log "WARNING: no authorized_keys in $DIR: nobody will be able to log in over SSH"; fi
    # shellcheck disable=SC2086
    sh "$DIR/readeros-install.sh" "$@" ${READEROS_SETUP_INSTALL_ARGS:-} >"$DIR/install.log" 2>&1
    rc=$?
    echo "$rc" >"$DIR/install.rc"
    sync
    log "installer exit code $rc"
    return $rc
}

result() {
    show "step 5/5: reading the result"
    base=$(sed -n 's/^BASE_DIR=//p' "$ROOT/etc/readeros/layout.conf" 2>/dev/null | tail -n 1)
    cmd="$ROOT${base:-/opt/readeros}/tools/readeros"
    {
        echo "== readeros status"; "$cmd" status 2>&1; echo "exit code $?"
        echo "== readeros paths"; "$cmd" paths 2>&1
        echo "== readeros releases"; "$cmd" releases 2>&1
        echo "== /etc/readeros"; ls -la "$ROOT/etc/readeros" 2>&1
        echo "== boot jobs"; ls -la "$ROOT"/etc/upstart/readeros* "$ROOT"/etc/init.d/readeros* 2>&1
        if [ -z "$ROOT" ]; then
            echo "== listening"; netstat -ltnp 2>&1
            echo "== iptables -S"; iptables -S 2>&1
            echo "== ifconfig"; ifconfig 2>&1 | grep -A1 '^[a-z]' | grep -v '^--'
            echo "== df"; df -k 2>&1
        fi
    } >"$REPORT/after-install.txt" 2>&1
    save_logs log
    sync
}
# save_logs PREFIX: the end of every ReaderOS log file -> report/PREFIX-NAME.txt
save_logs() {
    sl_cmd=$(readeros_cmd)
    [ -x "$sl_cmd" ] || return 0
    sl_dir=$("$sl_cmd" paths 2>/dev/null | sed -n 's/^LOG_DIR=//p')
    [ -n "$sl_dir" ] && [ -d "$sl_dir" ] || return 0
    for sl_f in "$sl_dir"/*.log; do [ -f "$sl_f" ] && tail -n 400 "$sl_f" >"$REPORT/$1-$(basename "$sl_f").txt" 2>/dev/null; done
    return 0
}

# ---- trial ------------------------------------------------------------------------------
# A reading program such as KOReader takes the touch screen and the page keys
# for itself (EVIOCGRAB) and keeps them for as long as its process exists.
# Pausing it is not enough: no event would reach ReaderOS. It is ended; its
# start script then hands the screen back to the device's own interface, which
# is held the way that program holds it: status bar off, window manager
# paused. ReaderOS takes the input devices for itself while it runs.
pids_matching() {   # PATTERN: processes whose command line matches
    for d in /proc/[0-9]*; do
        [ "${d#/proc/}" = "$$" ] && continue
        [ -r "$d/cmdline" ] || continue
        if tr '\000' ' ' <"$d/cmdline" 2>/dev/null | grep -q "$1"; then printf ' %s' "${d#/proc/}"; fi
    done
}
wait_gone() {       # PATTERN SECONDS
    wg=0
    while [ -n "$(pids_matching "$1")" ]; do
        [ "$wg" -ge "$2" ] && return 1
        sleep 1
        wg=$((wg + 1))
    done
    return 0
}
end_other_reader() {
    [ -n "$ROOT" ] && return 0
    # Let the program that started us show its "script finished" message.
    sleep 5
    pids=$(pids_matching 'reader\.lua')
    if [ -z "$pids" ]; then log "no other reading program is running"; return 0; fi
    log "ending the other reading program, it holds the touch screen:$pids"
    # shellcheck disable=SC2086
    kill -TERM $pids 2>/dev/null
    if ! wait_gone 'reader\.lua' 10; then
        # shellcheck disable=SC2046
        kill -KILL $(pids_matching 'reader\.lua') 2>/dev/null
        wait_gone 'reader\.lua' 5 || log "WARNING: the other reading program is still there; touches may not reach ReaderOS"
    fi
    # Its start script now gives the screen back to the device's own interface.
    wait_gone 'koreader\.sh' 20 || log "WARNING: the start script of the other reading program did not finish within 20 s"
    sleep 3
}
hold_stock_ui() {
    hold=${READEROS_SETUP_HOLD_CMD:-$(conf TRIAL_HOLD_CMD)}
    if [ -z "$hold" ] && [ -z "$ROOT" ]; then
        hold='lipc-set-prop com.lab126.pillow disableEnablePillow disable; killall -STOP awesome'
    fi
    SCREEN_HELD=1
    [ -n "$hold" ] || return 0
    log "holding the device's own interface: $hold"
    sh -c "$hold" >>"$LOG" 2>&1 || true
}
give_screen_back() {
    [ "$SCREEN_HELD" = 1 ] || return 0
    SCREEN_HELD=0
    rel=${READEROS_SETUP_RELEASE_CMD:-$(conf TRIAL_RELEASE_CMD)}
    if [ -z "$rel" ] && [ -z "$ROOT" ]; then
        rel='killall -CONT awesome; lipc-set-prop com.lab126.pillow disableEnablePillow enable; lipc-set-prop com.lab126.appmgrd start app://com.lab126.booklet.home'
    fi
    [ -n "$rel" ] || return 0
    log "the device's own interface gets the screen back: $rel"
    sh -c "$rel" >>"$LOG" 2>&1 || true
    # let it repaint before a message is drawn onto it
    [ -n "$ROOT" ] || sleep 4
}
# What the input devices delivered during the trial, in one line.
input_summary() {
    is_f="$REPORT/trial-input.json"
    if ! grep -q '"devices"' "$is_f" 2>/dev/null; then echo "no report from the input devices"; return 0; fi
    is_busy=$(grep -c '"grab": "busy"' "$is_f")
    is_raw=$(sed -n 's/.*"rawEvents":[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$is_f" | awk '{s += $1} END {print s + 0}')
    echo "$is_raw raw events from the input devices, $is_busy of them held by another program"
}
state_field() { sed -n "s/.*\"$1\":[[:space:]]*\"\{0,1\}\([^\",}]*\).*/\1/p" "$REPORT/trial-state.json" 2>/dev/null | head -n 1; }
trial() {
    cmd=$(readeros_cmd)
    [ -x "$cmd" ] && [ -n "$(installed_version)" ] || fail trial "ReaderOS is not installed on this device (run the setup first)"
    want=$(conf PACKAGE_VERSION)
    if [ -n "$want" ] && [ "$want" != "$(installed_version)" ]; then
        check
        show "trial: updating ReaderOS $(installed_version) to $want"
        install || fail trial "the update to $want failed with code $(cat "$DIR/install.rc" 2>/dev/null) (see install.log); $(tail -n 1 "$DIR/install.log" | cut -c1-80)"
        [ "$(installed_version)" = "$want" ] || fail trial "after the update the active release is $(installed_version), not $want"
    fi
    # what the last boot and the last session wrote, before this trial adds to it
    save_logs before
    wait_sec=$(conf TRIAL_WAIT_SEC); wait_sec=${wait_sec:-240}
    show "trial: starting the ReaderOS screen. Then open any book within ${wait_sec} s."
    end_other_reader
    hold_stock_ui
    QUIET_SCREEN=1
    TRIAL_CMD=$cmd
    "$cmd" start >>"$LOG" 2>&1
    n=0
    until "$cmd" ctl ping >/dev/null 2>&1; do
        n=$((n + 1))
        if [ "$n" -ge 45 ]; then
            result
            "$cmd" stop >>"$LOG" 2>&1
            TRIAL_CMD=""
            QUIET_SCREEN=0
            give_screen_back
            fail trial "the ReaderOS screen did not start within 90 s (see report/log-*.txt)"
        fi
        sleep 2
    done
    "$cmd" ctl state >"$REPORT/trial-state.json" 2>>"$LOG"
    cp "$REPORT/trial-state.json" "$REPORT/trial-state-start.json"
    "$cmd" ctl screenshot "$REPORT/trial-screen-start.png" >>"$LOG" 2>&1
    "$cmd" ctl input >"$REPORT/trial-input-start.json" 2>>"$LOG"
    first="$(state_field Mode)|$(state_field View)|$(state_field BookID)|$(state_field Page)|$(state_field Overlay)"
    log "ReaderOS answers; shown at the start: $first"
    waited=0 inputs=0 now_sig=$first last="" proof=0
    while [ "$waited" -lt "$wait_sec" ]; do
        "$cmd" ctl state >"$REPORT/trial-state.json" 2>/dev/null
        inputs=$(state_field realInputs); inputs=${inputs:-0}
        now_sig="$(state_field Mode)|$(state_field View)|$(state_field BookID)|$(state_field Page)|$(state_field Overlay)"
        if [ "$inputs|$now_sig" != "$last" ]; then last="$inputs|$now_sig"; log "after ${waited}s: $inputs touches/keys from the device, shown: $now_sig"; fi
        case $inputs in ''|*[!0-9]*) inputs=0 ;; esac
        if [ "$inputs" -gt 0 ] && [ "$now_sig" != "$first" ] && [ "$now_sig" != "||||" ]; then proof=1; break; fi
        sleep 2
        waited=$((waited + 2))
    done
    "$cmd" ctl screenshot "$REPORT/trial-screen-end.png" >>"$LOG" 2>&1
    "$cmd" ctl input >"$REPORT/trial-input.json" 2>>"$LOG"
    log "input devices: $(input_summary)"
    result
    if [ "$proof" != 1 ]; then
        "$cmd" stop >>"$LOG" 2>&1
        TRIAL_CMD=""
        QUIET_SCREEN=0
        give_screen_back
        if [ "$inputs" -gt 0 ]; then fail trial "$inputs touches/keys reached ReaderOS but the screen did not change (touch positions may be off). Nothing was changed."
        else fail trial "no touch or page key reached ReaderOS in ${wait_sec} s ($(input_summary)). Nothing was changed."; fi
    fi
    log "proof: a person operated the ReaderOS screen ($inputs touches/keys, now shown: $now_sig)"
    if [ "$(conf TRIAL_ENABLE_BOOT)" != 1 ]; then
        "$cmd" stop >>"$LOG" 2>&1
        TRIAL_CMD=""
        QUIET_SCREEN=0
        give_screen_back
        printf 'RESULT=ok\nSTEP=trial\nBOOT=unchanged\n' >>"$STATUS"
        show "trial passed. ReaderOS was stopped again; the boot interface is unchanged."
        exit 0
    fi
    if ! "$cmd" recovery enable --probation >>"$LOG" 2>&1; then
        "$cmd" recovery disable >>"$LOG" 2>&1
        TRIAL_CMD=""
        QUIET_SCREEN=0
        give_screen_back
        fail trial "the trial passed but 'readeros recovery enable' failed (see setup.log); ReaderOS is disabled again"
    fi
    printf 'RESULT=ok\nSTEP=trial\nBOOT=enabled\n' >>"$STATUS"
    show "trial passed. ReaderOS is the boot interface now (first boot on probation). Rebooting."
    sync
    # A clean start. ReaderOS keeps the screen until the device goes down.
    TRIAL_CMD=""
    SCREEN_HELD=0
    ${READEROS_SETUP_REBOOT_CMD:-reboot}
    exit 0
}

case $MODE in
    trial) trial ;;
    probe) probe; save_logs log; sync ;;
    backup) probe; check; backup ;;
    install|all)
        probe; check; backup
        if install; then
            result
            printf 'RESULT=ok\nSTEP=done\nINSTALLED=%s\n' "$(readlink "$ROOT$(sed -n 's/^BASE_DIR=//p' "$ROOT/etc/readeros/layout.conf" 2>/dev/null | tail -n 1)/current" 2>/dev/null | sed 's|.*/||')" >>"$STATUS"
            show "done. ReaderOS is installed. Connect the USB cable again."
            exit 0
        fi
        rc=$(cat "$DIR/install.rc" 2>/dev/null)
        result
        fail install "the installer stopped with code $rc (see install.log); $(tail -n 1 "$DIR/install.log" | cut -c1-80)"
        ;;
esac
[ "$MODE" = probe ] && { printf 'RESULT=ok\nSTEP=probe\n' >>"$STATUS"; show "device facts written. Connect the USB cable again."; exit 0; }
printf 'RESULT=ok\nSTEP=backup\n' >>"$STATUS"
show "backup done and verified. Connect the USB cable again."
exit 0
