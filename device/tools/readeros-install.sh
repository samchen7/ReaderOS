#!/bin/sh
# readeros-install.sh - install or update ReaderOS on this device.
#
# Run as root ON THE DEVICE (deploy.sh uploads the packages and runs it):
#
#   readeros-install.sh --package readeros-device.tar.gz --runtime readeros-runtime.tar.gz \
#                       --authorized-keys id_ed25519.pub [options]
#
# Options
#   --package FILE          application release (required)
#   --runtime FILE          runtime bundle: PDF engine and SSH server (required for
#                           a first install; an update reuses the installed one
#                           when the release needs the same runtime version)
#   --package-sha256 HEX    expected SHA-256 of --package (checked before unpacking)
#   --runtime-sha256 HEX    expected SHA-256 of --runtime
#   --authorized-keys FILE  public key(s) allowed to log in as root over SSH
#   --platform NAME         kindle | generic | sim (default: detected)
#   --takeover MODE         gate (default): ReaderOS starts at boot and owns the
#                           screen; manual: install everything, start only SSH
#                           and leave the UI off until "readeros recovery
#                           enable" (for a first try on an untested device);
#                           none: like gate, but on a Kindle the stock
#                           interface is not held back
#   --books-dir DIR         where the user's PDFs live (default per platform)
#   --base-dir DIR          install the application here instead of /opt/readeros
#                           (first install only; needs a file system with
#                           symbolic links and about 60 MB)
#   --update                update mode: an installation must already exist
#   --no-start              install but do not start or check the services
#   --no-ui-walk            skip the "open a PDF through the UI" check
#   --wait SECONDS          how long to wait for the services (default 90)
#   --keep-failed           keep a failed release for inspection
#
# What it does, in order: checks the device, verifies the SHA-256 of the
# packages, unpacks into a new release directory, verifies every file against
# the manifest, backs up the reading data, switches the "current" link
# atomically, installs the boot services, starts them, checks them and rolls
# back automatically when a check fails. The SSH service is never stopped.
#
# Exit codes: 0 ok, 1 refused before anything changed, 3 failed and rolled
# back to the previous release, 4 a first install failed (UI stopped, SSH kept).

set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/readeros-lib.sh" # @@LIB@@

PKG="" RUNTIME_PKG="" PKG_SHA="" RUNTIME_SHA="" AUTH_KEYS="" PLATFORM_ARG="" TAKEOVER="" BOOKS_ARG="" BASE_ARG=""
MODE=install NO_START=0 UI_WALK=1 WAIT=90 KEEP_FAILED=0
while [ $# -gt 0 ]; do
    case $1 in
        --package) PKG=$2; shift 2 ;;
        --runtime) RUNTIME_PKG=$2; shift 2 ;;
        --package-sha256) PKG_SHA=$2; shift 2 ;;
        --runtime-sha256) RUNTIME_SHA=$2; shift 2 ;;
        --authorized-keys) AUTH_KEYS=$2; shift 2 ;;
        --platform) PLATFORM_ARG=$2; shift 2 ;;
        --takeover) TAKEOVER=$2; shift 2 ;;
        --books-dir) BOOKS_ARG=$2; shift 2 ;;
        --base-dir) BASE_ARG=$2; shift 2 ;;
        --update) MODE=update; shift ;;
        --no-start) NO_START=1; shift ;;
        --no-ui-walk) UI_WALK=0; shift ;;
        --wait) WAIT=$2; shift 2 ;;
        --keep-failed) KEEP_FAILED=1; shift ;;
        -h|--help) sed -n '2,44p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *) die "unknown option $1 (see --help)" ;;
    esac
done

[ -n "$PKG" ] || die "--package is required"
[ -f "$PKG" ] || die "package not found: $PKG"
[ -z "$RUNTIME_PKG" ] || [ -f "$RUNTIME_PKG" ] || die "runtime bundle not found: $RUNTIME_PKG"
[ -z "$AUTH_KEYS" ] || [ -f "$AUTH_KEYS" ] || die "key file not found: $AUTH_KEYS"
if [ -z "$ROOT" ] && [ "$(id -u)" != 0 ]; then die "this script must run as root"; fi

# ---- 1. the device ------------------------------------------------------------------------
step "Checking the device"
[ -n "$PLATFORM_ARG" ] && READEROS_PLATFORM=$PLATFORM_ARG
if [ -n "$BASE_ARG" ]; then
    case $BASE_ARG in /*) ;; *) die "--base-dir needs an absolute path" ;; esac
    if [ -f "$ETC_DIR/layout.conf" ]; then
        [ "$(conf_get BASE_DIR /opt/readeros)" = "$BASE_ARG" ] || die "ReaderOS is already installed under $(conf_get BASE_DIR /opt/readeros); --base-dir only applies to a first install"
    else
        READEROS_BASE_DIR="$ROOT$BASE_ARG"
    fi
fi
load_layout
PLATFORM=$(detect_platform)
INIT=$(detect_init)
ARCH=$(machine_arch)
KERNEL=$(uname -sr)
MEM_KB=$(mem_total_kb)
SYSVER=""
for f in /etc/prettyversion.txt /etc/os-release /etc/version /etc/issue; do
    if [ -f "$f" ]; then SYSVER=$(head -n 1 "$f" | tr -d '\r'); break; fi
done
say "    platform: $PLATFORM   init: $INIT   CPU: $ARCH   kernel: $KERNEL"
say "    system:   ${SYSVER:-unknown}   memory: ${MEM_KB:-unknown} kB"
case $(uname -s)-$(uname -r) in
    Linux-[012].*|Linux-3.[01].*|Linux-3.[01])
        warn "kernel $(uname -r) is older than 3.2, the oldest kernel the Go runtime of the UI supports officially. The installer checks below that the binary really runs; watch 'readeros logs' after the first start." ;;
esac
if [ -n "${MEM_KB:-}" ] && [ "$MEM_KB" -lt 100000 ]; then
    die "this device has only $MEM_KB kB of memory; ReaderOS needs at least 100 MB"
fi

HAD_INSTALL=0
[ -L "$CURRENT" ] && [ -x "$CURRENT/bin/readeros" ] && HAD_INSTALL=1
if [ "$MODE" = update ] && [ "$HAD_INSTALL" = 0 ]; then
    die "no ReaderOS installation found under $BASE_DIR; run readeros-install.sh first"
fi
OLD_CURRENT=$(link_target "$CURRENT")
OLD_PREVIOUS=$(link_target "$PREVIOUS")

# ---- 2. the packages ----------------------------------------------------------------------
step "Verifying the packages (SHA-256)"
check_sha() { # FILE EXPECTED LABEL
    cs_sum=$(sha256_of "$1") || die "no SHA-256 tool on this device (sha256sum, busybox, openssl): cannot verify $3"
    if [ -n "$2" ]; then
        [ "$cs_sum" = "$2" ] || die "$3: SHA-256 mismatch (got $cs_sum, expected $2). The upload is damaged; nothing was changed."
        ok "$3 $cs_sum"
    else
        warn "$3: no expected SHA-256 given, computed $cs_sum"
    fi
}
check_sha "$PKG" "$PKG_SHA" "application package"
[ -n "$RUNTIME_PKG" ] && check_sha "$RUNTIME_PKG" "$RUNTIME_SHA" "runtime bundle"

# Space for the unpacked packages plus half as much again and 4 MB: the stable
# copies of the binaries are written next to the old ones before they replace
# them, and a replaced binary that a running service still executes (the SSH
# service is never stopped) keeps its blocks until that service restarts.
PKG_KB=$(( $(gzip -dc "$PKG" 2>/dev/null | wc -c) / 1024 ))
RT_KB=0
[ -n "$RUNTIME_PKG" ] && RT_KB=$(( $(gzip -dc "$RUNTIME_PKG" 2>/dev/null | wc -c) / 1024 ))
NEED_KB=$(( (PKG_KB + RT_KB) * 3 / 2 + 4096 ))
root_rw
mkdir -p "$BASE_DIR" || die "cannot create $BASE_DIR"
# Releases are switched by renaming a symbolic link: the file system must have them.
if ln -s releases "$BASE_DIR/.link-test.$$" 2>/dev/null; then
    rm -f "$BASE_DIR/.link-test.$$"
else
    root_ro
    die "$BASE_DIR is on a file system without symbolic links (FAT?). Choose another place with --base-dir."
fi
FREE_KB=$(free_kb "$BASE_DIR")
say "    disk: ${FREE_KB:-?} kB free for $BASE_DIR, about $NEED_KB kB needed"
# Too little room for an update on a small system partition: give up the
# releases that are not the active one, the rollback target included. The
# active release is not touched; it becomes the rollback target of the new one.
if [ -n "${FREE_KB:-}" ] && [ "$FREE_KB" -lt "$NEED_KB" ] && [ -x "$BASE_DIR/current/bin/readeros" ]; then
    mr_cur=$(link_target "$CURRENT")
    mr_list="" mr_kb=0
    for mr_dir in "$RELEASES_DIR"/* "$RELEASES_DIR"/.failed-* "$RELEASES_DIR"/.incoming-*; do
        [ -d "$mr_dir" ] || continue
        mr_name=${mr_dir##*/}
        [ -n "$mr_cur" ] && [ "$mr_name" != "$mr_cur" ] && [ "$mr_name" != ".trash" ] || continue
        mr_list="$mr_list $mr_name"
        mr_kb=$(( mr_kb + $(du -sk "$mr_dir" 2>/dev/null | awk '{print $1 + 0}') ))
    done
    # only when it is enough: an old release is not given up for nothing
    if [ -n "$mr_list" ] && [ $(( FREE_KB + mr_kb )) -ge "$NEED_KB" ]; then
        mkdir -p "$RELEASES_DIR/.trash"
        for mr_name in $mr_list; do mv "$RELEASES_DIR/$mr_name" "$RELEASES_DIR/.trash/$mr_name.$$" 2>/dev/null || true; done
        safe_trash_empty
        if [ -L "$PREVIOUS" ] && [ ! -e "$PREVIOUS/bin/readeros" ]; then rm -f "$PREVIOUS"; fi
        sync
        FREE_KB=$(free_kb "$BASE_DIR")
        warn "little room: removed the older release(s)$mr_list to make space; $mr_cur stays the release to fall back to ($FREE_KB kB free now)"
    fi
fi
if [ -n "${FREE_KB:-}" ] && [ "$FREE_KB" -lt "$NEED_KB" ]; then
    root_ro
    die "not enough free space under $BASE_DIR ($FREE_KB kB free, $NEED_KB kB needed)"
fi

# ---- 3. unpack into a new release directory ---------------------------------------------------
step "Unpacking"
mkdir -p "$RELEASES_DIR"
INCOMING="$RELEASES_DIR/.incoming-$$"
mkdir "$INCOMING" || die "cannot create $INCOMING"
abort_incoming() {
    mkdir -p "$RELEASES_DIR/.trash"
    mv "$INCOMING" "$RELEASES_DIR/.trash/incoming-$$" 2>/dev/null && safe_trash_empty
    root_ro
    die "$1"
}
# The archive holds one top-level directory; --strip-components is not in every BusyBox tar.
mkdir "$INCOMING/x"
gzip -dc "$PKG" | tar -xf - -C "$INCOMING/x" || abort_incoming "cannot unpack $PKG"
TOP=$(ls "$INCOMING/x" | head -n 1)
[ -f "$INCOMING/x/$TOP/manifest.json" ] || abort_incoming "the package has no manifest.json"
mv "$INCOMING/x/$TOP" "$INCOMING/release"
REL="$INCOMING/release"
if [ -n "$RUNTIME_PKG" ]; then
    mkdir "$INCOMING/r"
    gzip -dc "$RUNTIME_PKG" | tar -xf - -C "$INCOMING/r" || abort_incoming "cannot unpack $RUNTIME_PKG"
    RTOP=$(ls "$INCOMING/r" | head -n 1)
    [ -f "$INCOMING/r/$RTOP/runtime/manifest.json" ] || abort_incoming "the runtime bundle has no runtime/manifest.json"
    mv "$INCOMING/r/$RTOP/runtime" "$REL/runtime"
    [ -d "$INCOMING/r/$RTOP/licenses" ] && mv "$INCOMING/r/$RTOP/licenses" "$REL/licenses-runtime"
elif [ -d "$CURRENT/runtime" ]; then
    say "    no runtime bundle given: reusing the installed runtime"
    mkdir "$REL/runtime"
    cp -p "$CURRENT/runtime/"* "$REL/runtime/" || abort_incoming "cannot copy the installed runtime"
else
    abort_incoming "a first install needs --runtime"
fi

json_field() { sed -n "s/^[[:space:]]*\"$2\":[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$1" | head -n 1; }
NEW_VERSION=$(json_field "$REL/manifest.json" version)
PKG_ARCH=$(json_field "$REL/manifest.json" arch)
[ -n "$NEW_VERSION" ] || abort_incoming "manifest.json has no version"
case $NEW_VERSION in *[!A-Za-z0-9._+-]*) abort_incoming "unsafe version string in the manifest" ;; esac
say "    release $NEW_VERSION for $PKG_ARCH"
if [ "$PKG_ARCH" != "$ARCH" ]; then
    abort_incoming "this package is built for $PKG_ARCH but the device CPU is $ARCH"
fi
# The binary must actually run here (wrong ABI, missing kernel features, noexec mount).
NEW_BIN="$REL/bin/readeros"
"$NEW_BIN" version >/dev/null 2>&1 || abort_incoming "the ReaderOS binary does not run on this device ($NEW_BIN version failed)"
"$NEW_BIN" verify-release "$REL" || abort_incoming "the unpacked release does not match its manifest"
"$REL/runtime/readeros-pdf" --version >/dev/null 2>&1 || abort_incoming "the PDF engine does not run on this device"
"$REL/runtime/dropbearmulti" dropbear -V >/dev/null 2>&1 || abort_incoming "the SSH server binary does not run on this device"
ok "every file matches the manifest; the binaries run on this CPU"

# ---- 4. configuration (never overwrites what the user changed) ------------------------------------
step "Configuration"
mkdir -p "$ETC_DIR" "$ETC_DIR/ssh"
chmod 755 "$ETC_DIR"; chmod 700 "$ETC_DIR/ssh"
if [ ! -f "$ETC_DIR/layout.conf" ]; then
    if [ -f "$REL/config/layout.conf.$PLATFORM" ]; then cp "$REL/config/layout.conf.$PLATFORM" "$ETC_DIR/layout.conf"
    else cp "$REL/config/layout.conf.generic" "$ETC_DIR/layout.conf"; fi
    [ -n "$BOOKS_ARG" ] && { conf_set "$ETC_DIR/layout.conf" BOOKS_DIR "$BOOKS_ARG"; conf_set "$ETC_DIR/layout.conf" EXPORTS_DIR "$(dirname "$BOOKS_ARG")/Exports"; }
    [ -n "$BASE_ARG" ] && conf_set "$ETC_DIR/layout.conf" BASE_DIR "$BASE_ARG"
    ok "layout.conf written for $PLATFORM"
else
    ok "layout.conf kept"
fi
if [ ! -f "$ETC_DIR/device.conf" ]; then
    if [ -f "$REL/config/device.conf.$PLATFORM" ]; then cp "$REL/config/device.conf.$PLATFORM" "$ETC_DIR/device.conf"
    else cp "$REL/config/device.conf.generic" "$ETC_DIR/device.conf"; fi
    ok "device.conf written for $PLATFORM"
else
    ok "device.conf kept"
fi
[ -f "$ETC_DIR/readeros.conf" ] || { cp "$REL/config/readeros.conf" "$ETC_DIR/readeros.conf"; ok "readeros.conf written"; }
MANUAL=0
case $TAKEOVER in
    "") ;;
    gate|none) conf_set "$ETC_DIR/device.conf" BOOT_TAKEOVER "$TAKEOVER" ;;
    manual|after-gui) MANUAL=1 ;;
    *) abort_incoming "unknown --takeover mode '$TAKEOVER' (gate, manual, none)" ;;
esac
READEROS_BASE_DIR=""
load_layout
PLATFORM=$(detect_platform)
prepare_runtime_dirs
for d in "$DATA_DIR" "$LOG_DIR" "$RUN_DIR"; do
    [ -d "$d" ] && [ -w "$d" ] || { root_ro; die "directory $d is missing or not writable"; }
done
[ -d "$BOOKS_DIR" ] || warn "the books directory $BOOKS_DIR is not available right now (is the user storage mounted?)"
say "    application $BASE_DIR"
say "    reading data $DATA_DIR   cache $CACHE_DIR"
say "    books $BOOKS_DIR   exports $EXPORTS_DIR   logs $LOG_DIR"

# ---- 5. root account and SSH access ---------------------------------------------------------
step "Root account and SSH"
ensure_line() { # FILE PATTERN LINE MODE: add LINE when no line matches PATTERN
    if [ ! -f "$1" ]; then printf '%s\n' "$3" >"$1"; chmod "$4" "$1"; return 0; fi
    if ! grep -q "$2" "$1"; then
        cp -p "$1" "$1.readeros-backup" 2>/dev/null || true
        printf '%s\n' "$3" >>"$1"
    fi
}
SHELL_PATH=/bin/sh
[ -x "$ROOT/bin/sh" ] || [ -n "$ROOT" ] || die "/bin/sh is missing"
ensure_line "$ROOT/etc/passwd" '^root:' "root:x:0:0:root:/root:$SHELL_PATH" 644
ensure_line "$ROOT/etc/group" '^root:' 'root:x:0:' 644
if [ -f "$ROOT/etc/shadow" ] || grep -q '^root:x:' "$ROOT/etc/passwd"; then
    # '*' = no password login at all; SSH uses public keys. An existing entry is left alone.
    ensure_line "$ROOT/etc/shadow" '^root:' 'root:*:19000:0:99999:7:::' 600
fi
if [ -f "$ROOT/etc/shells" ] && ! grep -q "^$SHELL_PATH\$" "$ROOT/etc/shells"; then printf '%s\n' "$SHELL_PATH" >>"$ROOT/etc/shells"; fi
ROOT_HOME=$(awk -F: '$1=="root" {print $6}' "$ROOT/etc/passwd" | head -n 1)
[ -n "$ROOT_HOME" ] && mkdir -p "$ROOT$ROOT_HOME" 2>/dev/null || true
ok "root account present (uid 0, shell $(awk -F: '$1=="root" {print $7}' "$ROOT/etc/passwd" | head -n 1))"

AUTH_FILE="$ETC_DIR/ssh/authorized_keys"
if [ -n "$AUTH_KEYS" ]; then
    if grep -q 'PRIVATE KEY' "$AUTH_KEYS"; then
        root_ro
        die "$AUTH_KEYS is a PRIVATE key. Give the public key (.pub); a private key never belongs on the device."
    fi
    touch "$AUTH_FILE"
    while IFS= read -r key_line || [ -n "$key_line" ]; do
        case $key_line in ''|'#'*) continue ;; esac
        case $key_line in
            ssh-*|ecdsa-*|sk-*) grep -qxF "$key_line" "$AUTH_FILE" || printf '%s\n' "$key_line" >>"$AUTH_FILE" ;;
            *) warn "ignoring a line of $AUTH_KEYS that is not a public key" ;;
        esac
    done <"$AUTH_KEYS"
fi
[ -f "$AUTH_FILE" ] && chmod 600 "$AUTH_FILE"
KEY_COUNT=0
[ -f "$AUTH_FILE" ] && KEY_COUNT=$(grep -c -E '^(ssh-|ecdsa-|sk-)' "$AUTH_FILE" || true)
if [ "$KEY_COUNT" = 0 ]; then
    root_ro
    abort_incoming "no SSH public key is installed. Pass --authorized-keys YOUR_KEY.pub: without a key nobody could log in (password login is off by default)."
fi
ok "$KEY_COUNT authorized public key(s) in $AUTH_FILE (mode 600); password login is $( [ "$(conf_get SSH_PASSWORD_AUTH 0)" = 1 ] && echo ON || echo off )"

# ---- 6. back up the reading data ----------------------------------------------------------------
step "Backing up the reading data"
BACKUP=""
if [ -d "$DATA_DIR" ] && [ -n "$(ls "$DATA_DIR" 2>/dev/null | grep -v -e '^cache$' -e '^backups$' -e '^logs$' -e '^ssh$' -e '^sim$' | head -n 1)" ]; then
    mkdir -p "$DATA_DIR/backups"
    STAMP=$(date +%Y%m%d-%H%M%S)
    BACKUP="$DATA_DIR/backups/data-$STAMP-before-$NEW_VERSION.tar.gz"
    LIST="$DATA_DIR/backups/.list.$$"
    ( cd "$DATA_DIR" && ls | grep -v -e '^cache$' -e '^backups$' -e '^logs$' -e '^ssh$' -e '^sim$' ) >"$LIST"
    if ( cd "$DATA_DIR" && tar -cf - -T "$LIST" | gzip >"$BACKUP.tmp" ) 2>/dev/null && mv "$BACKUP.tmp" "$BACKUP"; then
        ok "$BACKUP ($(( $(wc -c <"$BACKUP") / 1024 )) kB)"
    else
        rm -f "$BACKUP.tmp" "$LIST"
        abort_incoming "could not back up $DATA_DIR; nothing was changed"
    fi
    rm -f "$LIST"
    # keep the five newest backups
    ls -1t "$DATA_DIR/backups"/data-*.tar.gz 2>/dev/null | tail -n +6 | while read -r old; do rm -f "$old"; done
else
    ok "no reading data yet"
fi

# ---- 7. new release directory and atomic switch ----------------------------------------------------
step "Activating release $NEW_VERSION"
NAME=$NEW_VERSION
n=2
while [ -e "$RELEASES_DIR/$NAME" ]; do NAME="$NEW_VERSION.r$n"; n=$((n + 1)); done
mv "$REL" "$RELEASES_DIR/$NAME" || abort_incoming "cannot move the release into place"
mkdir -p "$RELEASES_DIR/.trash"
mv "$INCOMING" "$RELEASES_DIR/.trash/incoming-$$" && safe_trash_empty

# The stable set (supervisor binary, SSH server, tools) exists from the first
# install on; an update replaces it only after the new release passed its checks.
install_stable() { # copy binary, SSH server and tools from the active release
    mkdir -p "$STABLE_DIR" "$TOOLS_DIR"
    for is_f in bin/readeros runtime/dropbearmulti; do
        is_name=${is_f##*/}
        cp "$CURRENT/$is_f" "$STABLE_DIR/$is_name.new.$$" && chmod 755 "$STABLE_DIR/$is_name.new.$$" && mv "$STABLE_DIR/$is_name.new.$$" "$STABLE_DIR/$is_name"
    done
    for is_f in "$CURRENT/tools"/*; do
        is_name=${is_f##*/}
        cp "$is_f" "$TOOLS_DIR/$is_name.new.$$" && chmod 755 "$TOOLS_DIR/$is_name.new.$$" && mv "$TOOLS_DIR/$is_name.new.$$" "$TOOLS_DIR/$is_name"
    done
    for is_l in scp dbclient dropbearkey; do
        [ -L "$TOOLS_DIR/$is_l" ] || ln -s ../recovery/dropbearmulti "$TOOLS_DIR/$is_l" 2>/dev/null || true
    done
    # convenience links matching the documented layout
    for is_pair in app:current/bin runtime:current/runtime assets:current/assets; do
        is_link="$BASE_DIR/${is_pair%%:*}"
        [ -e "$is_link" ] || ln -s "${is_pair#*:}" "$is_link" 2>/dev/null || true
    done
    [ -e "$BASE_DIR/config" ] || ln -s "$ETC_DIR" "$BASE_DIR/config" 2>/dev/null || true
    [ -e "$BASE_DIR/logs" ] || ln -s "$LOG_DIR" "$BASE_DIR/logs" 2>/dev/null || true
    for is_dir in /usr/local/bin /usr/bin; do
        if [ -d "$ROOT$is_dir" ] && [ -w "$ROOT$is_dir" ]; then
            [ -e "$ROOT$is_dir/readeros" ] || ln -s "${TOOLS_DIR#"$ROOT"}/readeros" "$ROOT$is_dir/readeros" 2>/dev/null || true
            break
        fi
    done
}

switch_link "releases/$NAME" "$CURRENT" "$RELEASES_DIR/$NAME/bin/readeros" || die "cannot switch the current link"
if [ -n "$OLD_CURRENT" ] && [ "$OLD_CURRENT" != "$NAME" ]; then
    switch_link "releases/$OLD_CURRENT" "$PREVIOUS" "$RELEASES_DIR/$NAME/bin/readeros" || warn "cannot record the previous release"
fi
ok "current -> releases/$NAME$( [ -n "$OLD_CURRENT" ] && echo "   previous -> releases/$OLD_CURRENT" )"
[ "$HAD_INSTALL" = 1 ] || install_stable

# ---- failure path ----------------------------------------------------------------------------
roll_back() { # REASON
    say ""
    say "!!! $1"
    if [ "$HAD_INSTALL" = 1 ] && [ -n "$OLD_CURRENT" ] && [ -x "$RELEASES_DIR/$OLD_CURRENT/bin/readeros" ]; then
        step "Rolling back to $OLD_CURRENT"
        switch_link "releases/$OLD_CURRENT" "$CURRENT" "$RELEASES_DIR/$OLD_CURRENT/bin/readeros"
        if [ -n "$OLD_PREVIOUS" ] && [ -d "$RELEASES_DIR/$OLD_PREVIOUS" ]; then
            switch_link "releases/$OLD_PREVIOUS" "$PREVIOUS" "$RELEASES_DIR/$OLD_CURRENT/bin/readeros"
        else
            rm -f "$PREVIOUS"
        fi
        if [ "$KEEP_FAILED" = 1 ]; then
            mv "$RELEASES_DIR/$NAME" "$RELEASES_DIR/.failed-$NAME" 2>/dev/null || true
            say "    the failed release is kept in $RELEASES_DIR/.failed-$NAME"
        else
            mv "$RELEASES_DIR/$NAME" "$RELEASES_DIR/.trash/failed-$NAME.$$" 2>/dev/null && safe_trash_empty
        fi
        if [ "$NO_START" = 0 ]; then
            rm -f "$RUN_DIR/update-in-progress"
            svc_restart hardware
            svc_restart app
            if wait_release "$(release_version "$RELEASES_DIR/$OLD_CURRENT")" "$WAIT"; then ok "release $OLD_CURRENT is running again"
            else warn "the previous release did not come back cleanly: run 'readeros status' (SSH is unaffected)"; fi
        fi
        printf '%s update to %s failed: %s; rolled back to %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$NAME" "$1" "$OLD_CURRENT" >>"$LOG_DIR/install.log"
        root_ro
        say ""
        say "UPDATE FAILED and was rolled back. Release $OLD_CURRENT is active; the reading data was not touched."
        say "Logs: $LOG_DIR"
        exit 3
    fi
    # first install: there is nothing to return to. Stop the UI so that the
    # device's own interface can come back; keep SSH for diagnosis.
    rm -f "$RUN_DIR/update-in-progress"
    svc_stop app
    svc_stop hardware
    rm -f "$CURRENT"
    if [ "$KEEP_FAILED" = 1 ]; then
        mv "$RELEASES_DIR/$NAME" "$RELEASES_DIR/.failed-$NAME" 2>/dev/null || true
    else
        mv "$RELEASES_DIR/$NAME" "$RELEASES_DIR/.trash/failed-$NAME.$$" 2>/dev/null && safe_trash_empty
    fi
    printf '%s first install of %s failed: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$NAME" "$1" >>"$LOG_DIR/install.log"
    root_ro
    say ""
    say "INSTALL FAILED. The ReaderOS UI was stopped and deactivated; SSH is left running."
    say "Logs: $LOG_DIR"
    exit 4
}

# ---- 8. boot services --------------------------------------------------------------------------
step "Boot services ($INIT)"
SVC_SRC="$CURRENT/services"
subst() { # install a service file with the real paths
    mkdir -p "$(dirname "$2")"
    sed -e "s|@BASE@|${BASE_DIR#"$ROOT"}|g" -e "s|@START_EVENT@|$START_EVENT|g" -e "s|@STOP_EVENT@|$STOP_EVENT|g" "$1" >"$2.tmp.$$" && mv "$2.tmp.$$" "$2"
}
on_device() { [ -z "$ROOT" ]; }   # a sandbox root gets the files but runs no init commands
START_EVENT=startup
STOP_EVENT="runlevel [06]"
case $INIT in
    systemd)
        for u in readeros readeros-hardware readeros-ssh; do subst "$SVC_SRC/systemd/$u.service" "$ROOT/etc/systemd/system/$u.service"; done
        if on_device; then
            systemctl daemon-reload
            systemctl enable readeros-ssh.service readeros-hardware.service readeros.service >/dev/null 2>&1 || warn "systemctl enable failed"
        fi
        ok "systemd units installed and enabled: readeros.service readeros-hardware.service readeros-ssh.service"
        ;;
    upstart)
        # Start as soon as the file systems are there. The job names differ
        # between firmware versions; readeros-boot.sh waits for the storage
        # anyway, so a too early event only costs a few seconds.
        for e in filesystems system; do
            if [ -f "$ROOT/etc/upstart/$e.conf" ]; then START_EVENT="started $e"; STOP_EVENT="stopping $e"; break; fi
        done
        for u in readeros readeros-hardware readeros-ssh; do subst "$SVC_SRC/upstart/$u.conf" "$ROOT/etc/upstart/$u.conf"; done
        TAKE=$(conf_get BOOT_TAKEOVER gate)
        if [ "$MANUAL" = 1 ]; then
            # Nothing is put in the way of the stock interface until the
            # operator runs "readeros recovery enable".
            rm -f "$ROOT/etc/upstart/readeros-gate.conf" "$ROOT/etc/upstart/readeros-shutdown.conf"
            ok "upstart jobs installed (start on: $START_EVENT); manual mode: the stock interface is not held back"
        elif [ "$TAKE" != none ] && [ -f "$ROOT/etc/upstart/lab126_gui.conf" ]; then
            # readeros-shutdown lets the gate step aside when the system goes down
            subst "$SVC_SRC/upstart/readeros-shutdown.conf" "$ROOT/etc/upstart/readeros-shutdown.conf"
            subst "$SVC_SRC/upstart/readeros-gate.conf" "$ROOT/etc/upstart/readeros-gate.conf"
            ok "upstart jobs installed (start on: $START_EVENT); the stock interface is held back by readeros-gate"
        else
            rm -f "$ROOT/etc/upstart/readeros-gate.conf" "$ROOT/etc/upstart/readeros-shutdown.conf"
            ok "upstart jobs installed (start on: $START_EVENT); takeover mode: $TAKE"
        fi
        ;;
    sysv)
        subst "$SVC_SRC/sysv/readeros" "$ROOT/etc/init.d/readeros"
        chmod 755 "$ROOT/etc/init.d/readeros"
        linked=0
        for rc in /etc/rc2.d /etc/rc3.d /etc/rc5.d /etc/rcS.d; do
            if [ -d "$ROOT$rc" ]; then ln -sf ../init.d/readeros "$ROOT$rc/S99readeros"; linked=1; fi
        done
        if [ "$linked" = 0 ] && [ -f "$ROOT/etc/inittab" ] && ! grep -q 'readeros' "$ROOT/etc/inittab"; then
            cp -p "$ROOT/etc/inittab" "$ROOT/etc/inittab.readeros-backup"
            printf '%s\n' '# readeros begin' '::sysinit:/etc/init.d/readeros start' '# readeros end' >>"$ROOT/etc/inittab"
        fi
        ok "init script /etc/init.d/readeros installed"
        ;;
    *)
        ok "no init system integration in this environment (services are started directly)"
        ;;
esac
printf '%s\n' "$INIT" >"$BASE_DIR/.init-system" 2>/dev/null || true
if [ "$MANUAL" = 1 ]; then
    # Installed but switched off: nothing but SSH starts at boot, and on a
    # Kindle the gate lets the stock interface through.
    printf 'installed with --takeover manual %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$ETC_DIR/disabled"
    ok "manual mode: the UI will not start at boot until 'readeros recovery enable'"
fi

if [ "$NO_START" = 1 ]; then
    [ "$HAD_INSTALL" = 1 ] && install_stable
    root_ro
    say ""
    say "Release $NAME is installed but not started (--no-start)."
    exit 0
fi

# ---- 9. start ------------------------------------------------------------------------------------
step "Starting the services"
rm -f "$RUN_DIR/force-recovery"
# Tells the UI supervisor that this installer judges the new release: should
# it crash-loop, the supervisor shows the recovery screen instead of starting
# a rollback of its own, and the rollback below handles it.
: >"$RUN_DIR/update-in-progress"
# SSH first and on its own: it is only started when it is not running and it
# is never restarted by an update, so the session running this script survives.
if [ -n "$(svc_pid ssh)" ]; then ok "readeros-ssh.service already running (left untouched)"
else svc_start ssh; ok "readeros-ssh.service started"; fi
if [ "$MANUAL" = 1 ]; then
    svc_stop app
    svc_stop hardware
    rm -f "$RUN_DIR/update-in-progress"
    wait_service ssh 30 || roll_back "the SSH service did not start"
    BIN="$CURRENT/bin/readeros"
    step "Checking the installation (the UI is not started in manual mode)"
    "$BIN" selftest || roll_back "the self test failed"
    step "Finishing"
    [ "$HAD_INSTALL" = 1 ] && install_stable
    prune_releases
    printf '%s installed %s in manual mode (previous: %s)\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$NAME" "${OLD_CURRENT:-none}" >>"$LOG_DIR/install.log"
    sync
    root_ro
    say ""
    say "ReaderOS $NAME is installed. SSH is running; the UI is switched off (manual mode)."
    say "Try it:        readeros start        (stop the device's own interface first if it draws on the screen)"
    say "Stop it:       readeros stop"
    say "Make it boot:  readeros recovery enable"
    "$BIN" status | sed -n '/^SSH:/p;/^Logs:/p'
    exit 0
fi
svc_restart hardware
svc_restart app
ok "readeros-hardware.service and readeros.service (re)started"

# ---- 10. checks ------------------------------------------------------------------------------------
step "Checking the services (up to ${WAIT}s)"
wait_service ssh 30 || warn "the ReaderOS SSH service does not answer yet (your current SSH session is not affected)"
BIN="$CURRENT/bin/readeros"
if ! wait_release "$NEW_VERSION" "$WAIT"; then
    "$BIN" status || true
    RUNNING=$("$BIN" ctl ping 2>/dev/null | sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
    roll_back "release $NEW_VERSION did not become healthy within ${WAIT}s (the UI that answers: ${RUNNING:-none})"
fi
"$BIN" status

step "Checking UI, library, PDF, touch, keys, brightness and Wi-Fi"
WALK=""
if [ "$UI_WALK" = 1 ] && ls "$BOOKS_DIR"/*.pdf >/dev/null 2>&1; then WALK="--ui-walk"; fi
[ -n "$WALK" ] || say "    (no PDF in $BOOKS_DIR yet: the open-a-PDF-through-the-UI check is skipped)"
"$BIN" selftest --services $WALK || roll_back "the self test failed"

# ---- 11. commit ------------------------------------------------------------------------------------
step "Finishing"
rm -f "$RUN_DIR/update-in-progress"
[ "$HAD_INSTALL" = 1 ] && install_stable
mkdir -p "$DATA_DIR/system" && printf '0\n' >"$DATA_DIR/system/boot-attempts"
prune_releases
printf '%s installed %s (previous: %s)\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$NAME" "${OLD_CURRENT:-none}" >>"$LOG_DIR/install.log"
sync
root_ro
ok "stable recovery copy and tools updated; old releases pruned"

say ""
say "ReaderOS $NAME is installed and running."
"$BIN" status | sed -n '/^SSH:/p;/^Books:/p;/^Exports:/p;/^Data:/p;/^Logs:/p'
[ -n "$BACKUP" ] && say "Backup:  $BACKUP"
say "Manage:  readeros status | restart | logs | rollback | recovery"
exit 0
