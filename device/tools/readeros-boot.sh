#!/bin/sh
# readeros-boot.sh - start ReaderOS at boot.
#
#   readeros-boot.sh run SERVICE    wait for the file systems, then run the
#                                   supervisor of app | hardware | ssh in the
#                                   foreground (used by systemd and upstart,
#                                   which restart it should it ever exit)
#   readeros-boot.sh start          start all three supervisors in the
#                                   background (SysV init, inittab, by hand)
#   readeros-boot.sh stop [--all]   stop the UI and the hardware service
#                                   (--all: SSH too)
#   readeros-boot.sh prepare        create the runtime directories only
#
# Boot order: kernel -> drivers -> root file system -> init -> readeros-ssh
# and readeros-hardware -> readeros (library UI). SSH is started first and
# does not depend on the other two, so that a broken UI can always be
# repaired over the network.

set -u
SELF=$0
if [ -L "$SELF" ]; then
    self_target=$(readlink "$SELF")
    case $self_target in /*) SELF=$self_target ;; *) SELF="$(dirname "$SELF")/$self_target" ;; esac
fi
HERE=$(cd "$(dirname "$SELF")" && pwd)
. "$HERE/readeros-lib.sh"
load_layout

boot_log() { printf '%s boot: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)" "$*" >>"$LOG_DIR/boot.log" 2>/dev/null || true; }

# wait_for_storage SECONDS: the start event of an init job is not always late
# enough for every partition to be there. Waiting here makes the exact event
# uncritical.
wait_for_storage() {
    wf_n=0
    while [ "$wf_n" -lt "$1" ]; do
        prepare_runtime_dirs
        if storage_mounted data && [ -d "$RUN_DIR" ] && [ -w "$RUN_DIR" ] && [ -d "$DATA_DIR" ] && [ -w "$DATA_DIR" ] && [ -d "$LOG_DIR" ] && [ -w "$LOG_DIR" ]; then
            return 0
        fi
        sleep 1
        wf_n=$((wf_n + 1))
    done
    return 1
}

supervisor_bin() {
    if [ -x "$STABLE_BIN" ]; then printf '%s\n' "$STABLE_BIN"
    elif [ -x "$CURRENT/bin/readeros" ]; then printf '%s\n' "$CURRENT/bin/readeros"
    else return 1; fi
}

case ${1:-} in
    prepare)
        prepare_runtime_dirs
        ;;
    run)
        svc=${2:?usage: readeros-boot.sh run app|hardware|ssh}
        if [ "$svc" != ssh ] && [ -f "$ETC_DIR/disabled" ] && [ ! -f "$RUN_DIR/session-start" ]; then
            # Disabled by "readeros recovery disable": stay down without
            # making the init system respawn us in a tight loop.
            # "readeros start" lifts this until the next boot (session-start).
            exec sleep 86400
        fi
        if [ "$svc" = ssh ]; then
            # SSH only needs /etc/readeros and a place for its pid file.
            wait_for_storage 20 || mkdir -p "$RUN_DIR" 2>/dev/null
        else
            wait_for_storage 60 || boot_log "storage not ready after 60 s, starting $svc anyway"
        fi
        if [ "$svc" = app ]; then
            # The books live on the user storage, which is often mounted last.
            n=0
            while ! storage_mounted books && [ "$n" -lt 60 ]; do sleep 1; n=$((n + 1)); done
            storage_mounted books || boot_log "the book storage is not mounted after 60 s"
            n=0
            while [ ! -d "$BOOKS_DIR" ] && [ "$n" -lt 30 ]; do
                storage_mounted books && mkdir -p "$BOOKS_DIR" "$EXPORTS_DIR" 2>/dev/null || true
                [ -d "$BOOKS_DIR" ] || sleep 1
                n=$((n + 1))
            done
        fi
        # The switch on the USB-visible storage (see readeros-gate.sh): the UI
        # would hold the touch screen next to the stock interface.
        if [ "$svc" != ssh ] && [ -f "$(dirname "$(dirname "$BOOKS_DIR")")/READEROS_DISABLE" ] && [ ! -f "$RUN_DIR/session-start" ]; then
            boot_log "READEROS_DISABLE found on the storage: $svc is not started"
            exec sleep 86400
        fi
        bin=$(supervisor_bin) || { boot_log "no readeros binary under $BASE_DIR: cannot run $svc"; sleep 5; exit 1; }
        boot_log "running the $svc supervisor ($bin)"
        "$bin" supervise "$svc"
        rc=$?
        # 75: another supervisor of this service already runs (started by hand).
        if [ "$rc" = 75 ]; then
            while [ -n "$(svc_pid "$svc")" ]; do sleep 5; done
            exit 0
        fi
        # Never return quickly: init systems give up on jobs that respawn too fast.
        [ "$rc" = 0 ] || sleep 2
        exit "$rc"
        ;;
    start)
        wait_for_storage 60 || boot_log "storage not ready after 60 s"
        [ -n "$(svc_pid ssh)" ] || spawn_supervisor ssh
        if [ -f "$ETC_DIR/disabled" ]; then
            boot_log "ReaderOS is disabled ($ETC_DIR/disabled): only SSH was started"
            exit 0
        fi
        if [ -f "$(dirname "$(dirname "$BOOKS_DIR")")/READEROS_DISABLE" ]; then
            boot_log "READEROS_DISABLE found on the storage: only SSH was started"
            exit 0
        fi
        [ -n "$(svc_pid hardware)" ] || spawn_supervisor hardware
        [ -n "$(svc_pid app)" ] || spawn_supervisor app
        boot_log "supervisors started"
        ;;
    stop)
        svc_stop app
        svc_stop hardware
        [ "${2:-}" = --all ] && svc_stop ssh
        boot_log "stopped (${2:-ui and hardware})"
        ;;
    *)
        sed -n '2,13p' "$SELF" | sed 's/^# \{0,1\}//'
        exit 64
        ;;
esac
exit 0
