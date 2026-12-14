#!/bin/sh
# readeros-recovery.sh - recovery tools for ReaderOS. Run as root on the device.
#
#   readeros-recovery.sh status             what is installed, what runs, what failed
#   readeros-recovery.sh enter [REASON]     switch the screen to the minimal recovery UI
#   readeros-recovery.sh exit               back to the reader UI
#   readeros-recovery.sh disable            stop ReaderOS and keep it from starting at
#                                           boot (SSH stays; on a Kindle the stock
#                                           interface comes back)
#   readeros-recovery.sh enable             undo "disable"
#   readeros-recovery.sh repair-ssh [--restart]   re-create missing SSH files, fix
#                                           permissions, start the SSH service
#   readeros-recovery.sh add-key FILE.pub   authorize one more public key
#   readeros-recovery.sh repair-stable      re-create the stable copies (supervisor
#                                           binary, SSH server, tools) from the
#                                           active release
#   readeros-recovery.sh collect-logs [DIR] pack logs and status into one archive
#   readeros-recovery.sh list-backups       data backups made before updates
#   readeros-recovery.sh restore-data FILE  put a data backup back (today's data
#                                           is moved aside, not deleted)
#   readeros-recovery.sh uninstall-boot [--all]   remove the boot integration (the
#                                           device boots as before ReaderOS);
#                                           --all also removes the SSH service
#
# The recovery UI is a separate, minimal mode of the known-good binary in
# <base>/recovery: it needs no library, no PDF engine and no hardware service.
# It is also entered automatically when the reader UI keeps failing.

set -u
SELF=$0
if [ -L "$SELF" ]; then
    self_target=$(readlink "$SELF")
    case $self_target in /*) SELF=$self_target ;; *) SELF="$(dirname "$SELF")/$self_target" ;; esac
fi
HERE=$(cd "$(dirname "$SELF")" && pwd)
. "$HERE/readeros-lib.sh" # @@LIB@@
load_layout

cmd=${1:-status}
[ $# -gt 0 ] && shift
need_root() { if [ -z "$ROOT" ] && [ "$(id -u)" != 0 ]; then die "this command must run as root"; fi; }
stable_or_current() {
    if [ -x "$STABLE_BIN" ] && "$STABLE_BIN" version >/dev/null 2>&1; then printf '%s\n' "$STABLE_BIN"
    elif [ -x "$CURRENT/bin/readeros" ] && "$CURRENT/bin/readeros" version >/dev/null 2>&1; then printf '%s\n' "$CURRENT/bin/readeros"
    else return 1; fi
}

case $cmd in
    status)
        say "ReaderOS recovery status"
        say "  active release:    $(link_target "$CURRENT")"
        say "  previous release:  $(link_target "$PREVIOUS")"
        for b in "$CURRENT/bin/readeros" "$STABLE_BIN" "$STABLE_DIR/dropbearmulti"; do
            if [ -x "$b" ]; then
                case $b in
                    */dropbearmulti) "$b" dropbear -V >/dev/null 2>&1 && r=runs || r="DOES NOT RUN" ;;
                    *) "$b" version >/dev/null 2>&1 && r=runs || r="DOES NOT RUN" ;;
                esac
            else r=MISSING; fi
            say "  $b: $r"
        done
        say "  disabled at boot:  $( [ -f "$ETC_DIR/disabled" ] && echo yes || echo no )"
        say "  recovery requested: $( [ -f "$RUN_DIR/force-recovery" ] && echo yes || echo no )"
        for s in ssh hardware app; do
            pid=$(svc_pid "$s")
            mode=""
            [ -f "$RUN_DIR/$s.state.json" ] && mode=$(sed -n 's/^[[:space:]]*"mode":[[:space:]]*"\([^"]*\)".*/\1/p' "$RUN_DIR/$s.state.json" | head -n 1)
            say "  $(unit_of "$s").service: supervisor ${pid:-not running}${mode:+ (mode: $mode)}"
        done
        [ -f "$DATA_DIR/system/boot-attempts" ] && say "  boot attempts without a healthy UI: $(cat "$DATA_DIR/system/boot-attempts")"
        if [ -f "$DATA_DIR/system/failed-releases.log" ]; then
            say "  releases that kept failing:"
            tail -n 5 "$DATA_DIR/system/failed-releases.log" | sed 's/^/    /'
        fi
        say "  data backups: $(ls -1 "$DATA_DIR/backups"/data-*.tar.gz 2>/dev/null | wc -l | tr -d ' ') in $DATA_DIR/backups"
        say "  logs: $LOG_DIR"
        if bin=$(stable_or_current); then say ""; "$bin" status; fi
        ;;
    enter)
        need_root
        prepare_runtime_dirs
        printf '%s\n' "${*:-Recovery mode was requested with the readeros recovery command.}" >"$RUN_DIR/force-recovery"
        svc_restart app
        say "Recovery UI requested. 'readeros recovery exit' returns to the reader."
        ;;
    exit)
        need_root
        rm -f "$RUN_DIR/force-recovery"
        svc_restart app
        if wait_status 60; then say "The reader UI is running."; else warn "the reader UI is not healthy: see 'readeros status'"; exit 1; fi
        ;;
    disable)
        need_root
        root_rw
        printf 'disabled %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$ETC_DIR/disabled"
        root_ro
        rm -f "$DATA_DIR/system/probation" "$RUN_DIR/session-start" 2>/dev/null || true
        svc_stop app
        svc_stop hardware
        say "ReaderOS is stopped and will not start at boot. SSH keeps running."
        say "'readeros recovery enable' turns it back on."
        ;;
    enable)
        need_root
        root_rw
        rm -f "$ETC_DIR/disabled"
        # the switch on the USB-visible storage says the same as the flag
        en_marker="$(dirname "$(dirname "$BOOKS_DIR")")/READEROS_DISABLE"
        if [ -f "$en_marker" ]; then rm -f "$en_marker" && say "Removed $en_marker."; fi
        if [ "$(detect_init)" = upstart ] && [ "$(conf_get BOOT_TAKEOVER gate)" = gate ]; then
            install_gate_job && say "The stock interface is held back at boot from now on (readeros-gate)."
        fi
        root_ro
        mkdir -p "$DATA_DIR/system" 2>/dev/null || true
        printf '0\n' >"$DATA_DIR/system/boot-attempts" 2>/dev/null || true
        rm -f "$RUN_DIR/session-start" 2>/dev/null || true
        if [ "${1:-}" = --probation ]; then
            # The next boot must be confirmed on the screen, or ReaderOS
            # disables itself again (see readeros-gate.sh).
            printf 'since %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$DATA_DIR/system/probation"
            say "Probation: the next boot into ReaderOS has to be confirmed on its screen."
        else
            rm -f "$DATA_DIR/system/probation"
        fi
        # A disabled job may be idling in the init system: restart it properly.
        svc_stop app
        svc_stop hardware
        svc_start hardware
        svc_start app
        if wait_status 90; then say "ReaderOS is enabled and running."; else warn "ReaderOS is enabled but not healthy yet: see 'readeros status'"; exit 1; fi
        ;;
    repair-ssh)
        need_root
        bin=$(stable_or_current) || die "no working ReaderOS binary: reinstall with readeros-install.sh"
        root_rw
        mkdir -p "$ETC_DIR/ssh"
        chmod 700 "$ETC_DIR/ssh"
        [ -f "$ETC_DIR/ssh/authorized_keys" ] && chmod 600 "$ETC_DIR/ssh/authorized_keys"
        if [ ! -x "$STABLE_DIR/dropbearmulti" ] && [ -x "$CURRENT/runtime/dropbearmulti" ]; then
            mkdir -p "$STABLE_DIR"
            cp "$CURRENT/runtime/dropbearmulti" "$STABLE_DIR/dropbearmulti" && chmod 755 "$STABLE_DIR/dropbearmulti"
            say "restored the stable copy of the SSH server"
        fi
        grep -q '^root:' "$ROOT/etc/passwd" 2>/dev/null || { printf 'root:x:0:0:root:/root:/bin/sh\n' >>"$ROOT/etc/passwd"; say "added the missing root entry to /etc/passwd"; }
        "$bin" ssh-setup || warn "ssh-setup reported a problem"
        root_ro
        keys=$(grep -c -E '^(ssh-|ecdsa-|sk-)' "$ETC_DIR/ssh/authorized_keys" 2>/dev/null || true)
        [ "${keys:-0}" -gt 0 ] || warn "no authorized public key: add one with 'readeros recovery add-key FILE.pub'"
        if [ "${1:-}" = --restart ]; then svc_restart ssh; else svc_start ssh; fi
        if wait_service ssh 30; then say "The SSH service is running (${keys:-0} authorized key(s))."; else warn "the SSH service does not answer: see 'readeros logs ssh'"; exit 1; fi
        ;;
    add-key)
        need_root
        key_file=${1:?usage: readeros-recovery.sh add-key FILE.pub}
        [ -f "$key_file" ] || die "file not found: $key_file"
        grep -q 'PRIVATE KEY' "$key_file" && die "$key_file is a PRIVATE key; give the public key (.pub)"
        root_rw
        mkdir -p "$ETC_DIR/ssh"; chmod 700 "$ETC_DIR/ssh"
        touch "$ETC_DIR/ssh/authorized_keys"
        added=0
        while IFS= read -r line || [ -n "$line" ]; do
            case $line in
                ssh-*|ecdsa-*|sk-*)
                    grep -qxF "$line" "$ETC_DIR/ssh/authorized_keys" || { printf '%s\n' "$line" >>"$ETC_DIR/ssh/authorized_keys"; added=$((added + 1)); } ;;
            esac
        done <"$key_file"
        chmod 600 "$ETC_DIR/ssh/authorized_keys"
        root_ro
        say "$added key(s) added to $ETC_DIR/ssh/authorized_keys"
        ;;
    repair-stable)
        need_root
        [ -x "$CURRENT/bin/readeros" ] && "$CURRENT/bin/readeros" version >/dev/null 2>&1 || die "the active release has no working binary; use 'readeros rollback' or reinstall"
        root_rw
        mkdir -p "$STABLE_DIR" "$TOOLS_DIR"
        for f in bin/readeros runtime/dropbearmulti; do
            n=${f##*/}
            cp "$CURRENT/$f" "$STABLE_DIR/$n.new.$$" && chmod 755 "$STABLE_DIR/$n.new.$$" && mv "$STABLE_DIR/$n.new.$$" "$STABLE_DIR/$n"
        done
        for f in "$CURRENT/tools"/*; do
            n=${f##*/}
            cp "$f" "$TOOLS_DIR/$n.new.$$" && chmod 755 "$TOOLS_DIR/$n.new.$$" && mv "$TOOLS_DIR/$n.new.$$" "$TOOLS_DIR/$n"
        done
        root_ro
        say "Stable copies re-created from release $(link_target "$CURRENT")."
        ;;
    collect-logs)
        out_dir=${1:-$EXPORTS_DIR}
        mkdir -p "$out_dir" || die "cannot create $out_dir"
        stamp=$(date +%Y%m%d-%H%M%S)
        work="$RUN_DIR/collect-$$"
        mkdir -p "$work/readeros-logs-$stamp"
        w="$work/readeros-logs-$stamp"
        cp "$LOG_DIR"/*.log "$LOG_DIR"/*.log.1 "$w/" 2>/dev/null || true
        cp "$RUN_DIR"/*.state.json "$w/" 2>/dev/null || true
        cp "$DATA_DIR/system/failed-releases.log" "$w/" 2>/dev/null || true
        for f in layout.conf device.conf readeros.conf; do cp "$ETC_DIR/$f" "$w/" 2>/dev/null || true; done
        {
            echo "collected: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
            echo "kernel: $(uname -a)"
            echo "active: $(link_target "$CURRENT")  previous: $(link_target "$PREVIOUS")"
            df -Pk "$BASE_DIR" "$DATA_DIR" 2>/dev/null
            if bin=$(stable_or_current); then "$bin" status 2>&1; "$bin" selftest --services 2>&1; fi
        } >"$w/status.txt"
        archive="$out_dir/readeros-logs-$stamp.tar.gz"
        ( cd "$work" && tar -cf - "readeros-logs-$stamp" | gzip >"$archive" ) || die "cannot write $archive"
        # remove the work files one by one (no recursive delete)
        for f in "$w"/*; do rm -f "$f"; done
        rmdir "$w" "$work" 2>/dev/null || true
        say "Logs written to $archive (no keys or reading data inside)."
        ;;
    list-backups)
        ls -1t "$DATA_DIR/backups"/data-*.tar.gz 2>/dev/null || say "(no backups in $DATA_DIR/backups)"
        ;;
    restore-data)
        need_root
        file=${1:?usage: readeros-recovery.sh restore-data FILE (see list-backups)}
        [ -f "$file" ] || die "file not found: $file"
        gzip -dc "$file" | tar -tf - >/dev/null 2>&1 || die "$file is not a readable backup"
        svc_stop app
        aside="$DATA_DIR/backups/replaced-$(date +%Y%m%d-%H%M%S)"
        mkdir -p "$aside"
        for item in "$DATA_DIR"/*; do
            [ -e "$item" ] || continue
            case ${item##*/} in cache|backups|logs|ssh|sim) continue ;; esac
            mv "$item" "$aside/"
        done
        if gzip -dc "$file" | tar -xf - -C "$DATA_DIR"; then
            say "Restored $file. The data it replaced is in $aside."
        else
            warn "restore failed; putting the previous data back"
            for item in "$aside"/*; do [ -e "$item" ] && mv "$item" "$DATA_DIR/"; done
        fi
        svc_start app
        ;;
    uninstall-boot)
        need_root
        all=0; [ "${1:-}" = --all ] && all=1
        svc_stop app
        svc_stop hardware
        [ "$all" = 1 ] && svc_stop ssh
        root_rw
        units="readeros readeros-hardware"
        [ "$all" = 1 ] && units="$units readeros-ssh"
        case $(detect_init) in
            systemd)
                for u in $units; do
                    [ -n "$ROOT" ] || systemctl disable "$u.service" >/dev/null 2>&1 || true
                    rm -f "$ROOT/etc/systemd/system/$u.service"
                done
                [ -n "$ROOT" ] || systemctl daemon-reload 2>/dev/null || true
                ;;
            upstart)
                for u in $units readeros-gate readeros-shutdown; do rm -f "$ROOT/etc/upstart/$u.conf"; done
                ;;
            sysv)
                if [ "$all" = 1 ]; then
                    for rc in /etc/rc2.d /etc/rc3.d /etc/rc5.d /etc/rcS.d; do rm -f "$ROOT$rc/S99readeros"; done
                    rm -f "$ROOT/etc/init.d/readeros"
                    if [ -f "$ROOT/etc/inittab" ] && grep -q '^# readeros begin' "$ROOT/etc/inittab"; then
                        sed '/^# readeros begin/,/^# readeros end/d' "$ROOT/etc/inittab" >"$ROOT/etc/inittab.readeros-new" && mv "$ROOT/etc/inittab.readeros-new" "$ROOT/etc/inittab"
                    fi
                else
                    # one init script starts all three: keep it for SSH and mark the UI disabled
                    printf 'disabled %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$ETC_DIR/disabled"
                fi
                ;;
        esac
        root_ro
        say "The ReaderOS boot integration was removed$( [ "$all" = 1 ] && echo ' (SSH service included)' ). Programs and reading data were left in place:"
        say "  $BASE_DIR   $DATA_DIR   $BOOKS_DIR"
        say "Re-run readeros-install.sh to install it again."
        ;;
    help|-h|--help)
        sed -n '2,27p' "$SELF" | sed 's/^# \{0,1\}//'
        ;;
    *)
        die "unknown command '$cmd' (see readeros-recovery.sh help)"
        ;;
esac
exit 0
