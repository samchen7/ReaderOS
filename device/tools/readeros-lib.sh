# readeros-lib.sh - shared functions of the ReaderOS device scripts.
#
# POSIX sh (BusyBox ash compatible). Source it, do not run it.
#
# Every path can be prefixed with READEROS_ROOT, which is how the sandbox
# tests run the very same install / update / rollback code on a development
# machine without touching it.
#
# Rules these scripts follow:
#   - nothing under a system directory is ever removed with "rm -rf"; the only
#     recursive delete is safe_trash_empty, which refuses every path that is
#     not inside <base>/releases/.trash
#   - the active release is changed by an atomic rename of a symlink
#   - the SSH service is never stopped by an update or a rollback
#   - private keys are created on the device and never copied anywhere

ROOT="${READEROS_ROOT:-}"
ROOT="${ROOT%/}"
ETC_DIR="${READEROS_ETC_DIR:-$ROOT/etc/readeros}"
export READEROS_ROOT="$ROOT"
# An SSH session often has a minimal PATH (no sbin): mntroot, iptables and
# initctl live there on many devices.
PATH="${PATH:-/bin}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
export PATH

say()  { printf '%s\n' "$*"; }
step() { printf '==> %s\n' "$*"; }
ok()   { printf '    ok: %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# conf_get KEY DEFAULT: last definition wins (layout.conf < device.conf < readeros.conf).
conf_get() {
    cg_val=""
    cg_found=0
    for cg_file in "$ETC_DIR/layout.conf" "$ETC_DIR/device.conf" "$ETC_DIR/readeros.conf"; do
        [ -f "$cg_file" ] || continue
        cg_line=$(sed -n "s/^[[:space:]]*$1=//p" "$cg_file" | tail -n 1)
        if [ -n "$cg_line" ] || grep -q "^[[:space:]]*$1=" "$cg_file"; then
            cg_val=$cg_line
            cg_found=1
        fi
    done
    if [ "$cg_found" = 1 ] && [ -n "$cg_val" ]; then
        # strip one pair of surrounding quotes
        case $cg_val in
            \"*\") cg_val=${cg_val#\"}; cg_val=${cg_val%\"} ;;
            \'*\') cg_val=${cg_val#\'}; cg_val=${cg_val%\'} ;;
        esac
        printf '%s\n' "$cg_val"
    else
        printf '%s\n' "$2"
    fi
}

# conf_set FILE KEY VALUE: add or replace one line.
conf_set() {
    cs_file=$1
    mkdir -p "$(dirname "$cs_file")"
    touch "$cs_file"
    if grep -q "^$2=" "$cs_file"; then
        cs_tmp="$cs_file.tmp.$$"
        awk -v k="$2" -v v="$3" 'BEGIN{FS="="} $1==k {print k "=" v; next} {print}' "$cs_file" >"$cs_tmp" && mv "$cs_tmp" "$cs_file"
    else
        printf '%s=%s\n' "$2" "$3" >>"$cs_file"
    fi
}

# load_layout: directory layout, prefixed with ROOT.
load_layout() {
    BASE_DIR="${READEROS_BASE_DIR:-$ROOT$(conf_get BASE_DIR /opt/readeros)}"
    DATA_DIR="${READEROS_DATA_DIR:-$ROOT$(conf_get DATA_DIR /var/lib/readeros)}"
    LOG_DIR="${READEROS_LOG_DIR:-$ROOT$(conf_get LOG_DIR /var/log/readeros)}"
    RUN_DIR="${READEROS_RUN_DIR:-$ROOT$(conf_get RUN_DIR /var/run/readeros)}"
    BOOKS_DIR="${READEROS_BOOKS_DIR:-$ROOT$(conf_get BOOKS_DIR /mnt/user/Documents/Books)}"
    EXPORTS_DIR="${READEROS_EXPORTS_DIR:-$ROOT$(conf_get EXPORTS_DIR /mnt/user/Documents/Exports)}"
    ll_cache=$(conf_get CACHE_DIR "")
    if [ -n "${READEROS_CACHE_DIR:-}" ]; then CACHE_DIR=$READEROS_CACHE_DIR
    elif [ -n "$ll_cache" ]; then CACHE_DIR="$ROOT$ll_cache"
    else CACHE_DIR="$DATA_DIR/cache"; fi
    RELEASES_DIR="$BASE_DIR/releases"
    CURRENT="$BASE_DIR/current"
    PREVIOUS="$BASE_DIR/previous"
    TOOLS_DIR="$BASE_DIR/tools"
    STABLE_DIR="$BASE_DIR/recovery"
    STABLE_BIN="$STABLE_DIR/readeros"
    PLATFORM="${READEROS_PLATFORM:-$(conf_get PLATFORM "")}"
    INIT_SYSTEM="${READEROS_INIT_SYSTEM:-$(conf_get INIT_SYSTEM "")}"
}

# The binary to use for maintenance: the active release, else the stable copy.
ros_bin() {
    if [ -x "$CURRENT/bin/readeros" ]; then printf '%s\n' "$CURRENT/bin/readeros"
    elif [ -x "$STABLE_BIN" ]; then printf '%s\n' "$STABLE_BIN"
    else return 1; fi
}

link_target() { # basename of what a symlink points to, "" when it does not exist
    [ -L "$1" ] || { printf '\n'; return 0; }
    lt=$(readlink "$1")
    printf '%s\n' "${lt##*/}"
}

detect_platform() {
    if [ -n "$PLATFORM" ]; then printf '%s\n' "$PLATFORM"; return; fi
    if [ -n "$ROOT" ]; then printf 'sim\n'; return; fi
    if [ -x /usr/bin/lipc-get-prop ] || [ -f /etc/prettyversion.txt ]; then printf 'kindle\n'; return; fi
    printf 'generic\n'
}

detect_init() {
    if [ -n "$INIT_SYSTEM" ]; then printf '%s\n' "$INIT_SYSTEM"; return; fi
    if [ -n "$ROOT" ]; then printf 'none\n'; return; fi
    if [ -d /run/systemd/system ]; then printf 'systemd\n'; return; fi
    if [ -d /etc/upstart ] || { command -v initctl >/dev/null 2>&1 && initctl version 2>/dev/null | grep -q upstart; }; then printf 'upstart\n'; return; fi
    if [ -d /etc/init.d ]; then printf 'sysv\n'; return; fi
    printf 'none\n'
}

machine_arch() { # normalised: armv7 | aarch64 | x86_64 | ...
    ma=$(uname -m)
    case $ma in
        armv7*|armv8l) printf 'armv7\n' ;;
        armv6*|armv5*) printf '%s\n' "$ma" ;;
        aarch64|arm64) printf 'aarch64\n' ;;
        *) printf '%s\n' "$ma" ;;
    esac
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    elif command -v busybox >/dev/null 2>&1 && busybox sha256sum "$1" >/dev/null 2>&1; then busybox sha256sum "$1" | cut -d' ' -f1
    elif command -v openssl >/dev/null 2>&1; then openssl dgst -sha256 "$1" | sed 's/^.*= *//'
    elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
    else return 1; fi
}

free_kb() { # free space of the file system that holds (or will hold) a path
    fk=$1
    # tests: a system partition of READEROS_TEST_DISK_KB that holds nothing but the installation
    if [ -n "$ROOT" ] && [ -n "${READEROS_TEST_DISK_KB:-}" ] && [ "$fk" = "$BASE_DIR" ]; then
        echo $(( READEROS_TEST_DISK_KB - $(du -sk "$BASE_DIR" 2>/dev/null | awk '{print $1 + 0}') ))
        return 0
    fi
    while [ ! -d "$fk" ] && [ "$fk" != "/" ] && [ -n "$fk" ]; do fk=$(dirname "$fk"); done
    df -Pk "$fk" 2>/dev/null | awk 'NR==2 {print $4}'
}

mem_total_kb() { awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null; }

# ---- read-only root file systems --------------------------------------------------------

ROOT_REMOUNTED=0
root_writable() {
    rw_probe="$ROOT/etc/.readeros-rw-test.$$"
    if ( : >"$rw_probe" ) 2>/dev/null; then rm -f "$rw_probe"; return 0; fi
    return 1
}
root_rw() {
    root_writable && return 0
    [ -n "$ROOT" ] && die "sandbox root $ROOT is not writable"
    if command -v mntroot >/dev/null 2>&1; then mntroot rw >/dev/null 2>&1 || true
    else mount -o remount,rw / 2>/dev/null || true; fi
    root_writable || die "the root file system is read-only and could not be remounted read-write"
    ROOT_REMOUNTED=1
}
root_ro() {
    [ "$ROOT_REMOUNTED" = 1 ] || return 0
    sync
    if command -v mntroot >/dev/null 2>&1; then mntroot ro >/dev/null 2>&1 || true
    else mount -o remount,ro / 2>/dev/null || true; fi
    ROOT_REMOUNTED=0
}

# ---- releases ---------------------------------------------------------------------------

# switch_link TARGET LINK: atomic (rename over the old link).
switch_link() {
    sl_bin=$(ros_bin 2>/dev/null || true)
    [ -n "${3:-}" ] && sl_bin=$3
    if [ -n "$sl_bin" ] && "$sl_bin" switch-link "$1" "$2" 2>/dev/null; then return 0; fi
    sl_tmp="$2.new.$$"
    rm -f "$sl_tmp"
    ln -s "$1" "$sl_tmp" || return 1
    if mv -T "$sl_tmp" "$2" 2>/dev/null; then return 0; fi
    # last resort (not atomic): only reached without a working binary and without mv -T
    rm -f "$sl_tmp"
    ln -sfn "$1" "$2"
}

# safe_trash_empty: the only recursive delete in ReaderOS. It removes old
# releases that were first moved into <base>/releases/.trash.
safe_trash_empty() {
    st_dir="$RELEASES_DIR/.trash"
    [ -d "$st_dir" ] || return 0
    case $st_dir in
        */readeros/releases/.trash) ;;
        *) warn "refusing to clean unexpected path $st_dir"; return 1 ;;
    esac
    for st_item in "$st_dir"/*; do
        [ -e "$st_item" ] || continue
        case $st_item in
            "$RELEASES_DIR/.trash/"*) rm -rf "$st_item" ;;
        esac
    done
}

# prune_releases: keep the active and the previous release, move the others
# to the trash and empty it.
prune_releases() {
    pr_cur=$(link_target "$CURRENT")
    pr_prev=$(link_target "$PREVIOUS")
    mkdir -p "$RELEASES_DIR/.trash"
    for pr_dir in "$RELEASES_DIR"/* "$RELEASES_DIR"/.failed-* "$RELEASES_DIR"/.incoming-*; do
        [ -d "$pr_dir" ] || continue
        pr_name=${pr_dir##*/}
        [ "$pr_name" = "$pr_cur" ] && continue
        [ "$pr_name" = "$pr_prev" ] && continue
        mv "$pr_dir" "$RELEASES_DIR/.trash/$pr_name.$$" 2>/dev/null || true
    done
    safe_trash_empty
}

# ---- services ---------------------------------------------------------------------------

unit_of() {
    case $1 in
        app) printf 'readeros\n' ;;
        hardware) printf 'readeros-hardware\n' ;;
        ssh) printf 'readeros-ssh\n' ;;
        *) return 1 ;;
    esac
}

svc_pid() { # pid of the supervisor of a service, "" when it is not running
    sp_file="$RUN_DIR/$1.pid"
    [ -f "$sp_file" ] || { printf '\n'; return 0; }
    sp_pid=$(cat "$sp_file" 2>/dev/null)
    if [ -n "$sp_pid" ] && kill -0 "$sp_pid" 2>/dev/null; then printf '%s\n' "$sp_pid"; else printf '\n'; fi
}

# is_mounted DIR: DIR is a mount point (always true when there is no way to tell).
is_mounted() {
    im_file=${READEROS_PROC_MOUNTS:-/proc/mounts}
    [ -r "$im_file" ] || return 0
    awk -v d="$1" '$2 == d { found = 1 } END { exit found ? 0 : 1 }' "$im_file"
}
# storage_mounted data|books: the partition named by DATA_MOUNT / BOOKS_MOUNT
# in layout.conf is mounted. On a Kindle /var is a tmpfs and /var/local is
# mounted over it later: creating the data directory before that would put
# it on the tmpfs, hidden (and lost) once the real partition arrives.
storage_mounted() {
    case $1 in data) sm_dir=$(conf_get DATA_MOUNT "") ;; *) sm_dir=$(conf_get BOOKS_MOUNT "") ;; esac
    [ -z "$sm_dir" ] && return 0
    [ -n "$ROOT" ] && [ -z "${READEROS_PROC_MOUNTS:-}" ] && return 0
    is_mounted "$sm_dir"
}
# install_gate_job: (Kindle) put the job that holds back the stock interface
# in place. Only called once ReaderOS is meant to own the screen at boot.
# readeros-shutdown belongs to it: it lets the gate step aside when the
# system goes down.
install_gate_job() {
    [ -f "$CURRENT/services/upstart/readeros-gate.conf" ] && [ -f "$ROOT/etc/upstart/lab126_gui.conf" ] || return 1
    for ig_job in readeros-shutdown readeros-gate; do
        ig_src="$CURRENT/services/upstart/$ig_job.conf"
        ig_dst="$ROOT/etc/upstart/$ig_job.conf"
        [ -f "$ig_src" ] || continue
        sed -e "s|@BASE@|${BASE_DIR#"$ROOT"}|g" "$ig_src" >"$ig_dst.tmp.$$" && mv "$ig_dst.tmp.$$" "$ig_dst" || return 1
    done
}
prepare_runtime_dirs() {
    storage_mounted data || { mkdir -p "$RUN_DIR" 2>/dev/null || true; return 0; }
    mkdir -p "$RUN_DIR" "$DATA_DIR" "$CACHE_DIR" 2>/dev/null || true
    mkdir -p "$LOG_DIR" 2>/dev/null || true
    if storage_mounted books; then mkdir -p "$BOOKS_DIR" "$EXPORTS_DIR" 2>/dev/null || true; fi
    chmod 700 "$DATA_DIR" 2>/dev/null || true
    # On devices where /var/log is volatile the real log directory lives on
    # persistent storage and /var/log/readeros points to it.
    pd_link=$(conf_get LOG_LINK "")
    if [ -n "$pd_link" ] && [ ! -e "$ROOT$pd_link" ]; then
        mkdir -p "$(dirname "$ROOT$pd_link")" 2>/dev/null || true
        ln -s "$LOG_DIR" "$ROOT$pd_link" 2>/dev/null || true
    fi
}

spawn_supervisor() { # start a supervisor detached from the caller
    ss_bin=$STABLE_BIN
    [ -x "$ss_bin" ] || ss_bin="$CURRENT/bin/readeros"
    [ -x "$ss_bin" ] || { warn "no readeros binary to start $1"; return 1; }
    prepare_runtime_dirs
    if command -v setsid >/dev/null 2>&1; then
        setsid "$ss_bin" supervise "$1" </dev/null >>"$LOG_DIR/boot.log" 2>&1 &
    else
        nohup "$ss_bin" supervise "$1" </dev/null >>"$LOG_DIR/boot.log" 2>&1 &
    fi
}

# init_mode: the init system to talk to. A sandbox root never talks to one.
init_mode() { if [ -n "$ROOT" ]; then printf 'none\n'; else detect_init; fi; }

svc_start() {
    [ -n "$(svc_pid "$1")" ] && return 0
    case $(init_mode) in
        systemd) systemctl start "$(unit_of "$1").service" ;;
        upstart) initctl start "$(unit_of "$1")" >/dev/null 2>&1 || spawn_supervisor "$1" ;;
        *) spawn_supervisor "$1" ;;
    esac
}

svc_stop() {
    case $(init_mode) in
        systemd) systemctl stop "$(unit_of "$1").service" 2>/dev/null || true ;;
        upstart) initctl stop "$(unit_of "$1")" >/dev/null 2>&1 || true ;;
    esac
    so_pid=$(svc_pid "$1")
    [ -n "$so_pid" ] || return 0
    kill -TERM "$so_pid" 2>/dev/null || true
    so_n=0
    while kill -0 "$so_pid" 2>/dev/null && [ "$so_n" -lt 100 ]; do sleep 0.1 2>/dev/null || sleep 1; so_n=$((so_n + 1)); done
    kill -0 "$so_pid" 2>/dev/null && kill -KILL "$so_pid" 2>/dev/null
    return 0
}

# svc_restart: restart the supervised process (the supervisor stays), or
# start the supervisor when it is not running.
svc_restart() {
    sr_pid=$(svc_pid "$1")
    if [ -n "$sr_pid" ]; then kill -HUP "$sr_pid" 2>/dev/null || true; else svc_start "$1"; fi
}

# wait_status SECONDS: wait until `readeros status` reports OK.
wait_status() {
    ws_bin=$(ros_bin) || return 1
    ws_n=0
    while [ "$ws_n" -lt "$1" ]; do
        if "$ws_bin" status >/dev/null 2>&1; then return 0; fi
        sleep 1
        ws_n=$((ws_n + 1))
    done
    return 1
}

# release_version DIR: the version recorded in a release's manifest.
release_version() {
    sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$1/manifest.json" 2>/dev/null | head -n 1
}

# wait_release VERSION SECONDS: wait until the reader UI of exactly this
# version answers and every service is healthy. Returns 1 at once when the
# supervisor gave up on the release and shows the recovery screen instead.
# (A plain "status is OK" is not enough right after a restart request: the
# process of the old release may still be answering for a moment.)
wait_release() {
    wl_bin=$(ros_bin) || return 1
    wl_n=0
    while [ "$wl_n" -lt "$2" ]; do
        wl_ping=$("$wl_bin" ctl ping 2>/dev/null)
        wl_ver=$(printf '%s\n' "$wl_ping" | sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
        wl_role=$(printf '%s\n' "$wl_ping" | sed -n 's/^[[:space:]]*"role":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
        if [ "$wl_role" = app ] && [ "$wl_ver" = "$1" ] && "$wl_bin" status >/dev/null 2>&1; then return 0; fi
        if [ "$wl_role" = recovery-ui ] && [ ! -f "$RUN_DIR/force-recovery" ]; then return 1; fi
        sleep 1
        wl_n=$((wl_n + 1))
    done
    return 1
}

# wait_service NAME SECONDS: wait until one service answers.
wait_service() {
    wv_bin=$(ros_bin) || return 1
    wv_n=0
    while [ "$wv_n" -lt "$2" ]; do
        if "$wv_bin" status --json 2>/dev/null | tr -d ' \n' | grep -q "\"name\":\"$1\"[^}]*}[^}]*\"ok\":true"; then return 0; fi
        sleep 1
        wv_n=$((wv_n + 1))
    done
    return 1
}
