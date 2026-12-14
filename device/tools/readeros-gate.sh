#!/bin/sh
# readeros-gate.sh - Kindle only. Run by the upstart task readeros-gate, which
# starts "on starting lab126_gui": upstart does not start the stock interface
# until this script returns.
#
# The script returns (= lets the stock interface start) when
#   - ReaderOS is disabled (/etc/readeros/disabled, or a file named
#     READEROS_DISABLE in the root of the USB-visible storage), or
#   - ReaderOS failed to come up on three boots in a row, or
#   - ReaderOS does not become healthy within GATE_TIMEOUT_SEC, or
#   - the ReaderOS UI supervisor is stopped later on ("readeros stop"), or
#   - the boot is on probation ("readeros recovery enable --probation") and
#     nobody answers the question ReaderOS shows on the screen within
#     GATE_PROBATION_SEC (or the answer is "back to the device's own system"):
#     ReaderOS then disables itself, so that a screen or a touch panel that
#     does not work cannot lock anybody out. Touches alone are no answer: they
#     also arrive when the screen shows something else.
# Otherwise it keeps waiting, and the stock interface is never shown.
#
# Whenever the stock interface is let through, the ReaderOS UI is stopped
# first: it holds the touch screen and the keys for itself, and the stock
# interface could be seen but not operated next to it.
#
# When ReaderOS keeps the screen, the programs that painted the boot screen
# are paused and the ReaderOS UI is started afresh: it started long before the
# X server, whose boot progress screen was painted over it since.
#
# When the system goes down (power-off, reboot), readeros-shutdown.sh sends
# SIGUSR1: the script then returns at once and releases nothing. By then the
# start of the stock interface has been withdrawn, and the stock shutdown job
# does not have to wait for this script.
#
# Whatever happens here, the SSH job is independent and keeps running.

set -u
SELF=$0
HERE=$(cd "$(dirname "$SELF")" && pwd)
. "$HERE/readeros-lib.sh"
load_layout

gate_log() { printf '%s gate: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)" "$*" >>"$LOG_DIR/boot.log" 2>/dev/null || true; }
# What paints on the panel before the stock interface starts: the X server's
# window manager (and, with the newer home screen, the status bar behind it,
# whose clock would be painted over ReaderOS every minute) and the program
# that shows the boot progress screen. They are paused while ReaderOS owns
# the screen (KOReader pauses the window manager in the same way) and
# continued on release. Nothing of the stock system is ended or changed.
# In a sandbox the commands only run when they are configured.
sig_cmdline() {     # SIGNAL PATTERN: signal every process whose command line matches
    for sc_d in /proc/[0-9]*; do
        [ "${sc_d#/proc/}" = "$$" ] && continue
        [ -r "$sc_d/cmdline" ] || continue
        if tr '\000' ' ' <"$sc_d/cmdline" 2>/dev/null | grep -q "$2"; then kill "-$1" "${sc_d#/proc/}" 2>/dev/null || true; fi
    done
}
HELD=0
hold_stock_painting() {
    HELD=1
    hs_cmd=$(conf_get GATE_HOLD_CMD "")
    if [ -n "$hs_cmd" ]; then sh -c "$hs_cmd" >/dev/null 2>&1 || true; return 0; fi
    [ -z "$ROOT" ] || return 0
    killall -STOP awesome >/dev/null 2>&1 || true
    # ReaderOS takes the touch screen and the keys, so the stock power daemon
    # sees no activity and would suspend the device after its idle timeout.
    # ReaderOS has its own idle sleep (IDLE_SLEEP_MIN).
    lipc-set-prop com.lab126.powerd preventScreenSaver 1 >/dev/null 2>&1 || true
    sig_cmdline STOP '/BootActionsApplication'
}
stop_ui() {
    svc_stop app
    svc_stop hardware
}
release() {
    rm -f "$GATE_PID_FILE" 2>/dev/null || true
    if [ "$HELD" = 1 ]; then
        rs_cmd=$(conf_get GATE_RELEASE_CMD "")
        if [ -n "$rs_cmd" ]; then sh -c "$rs_cmd" >/dev/null 2>&1 || true
        elif [ -z "$ROOT" ]; then
            sig_cmdline CONT '/BootActionsApplication'
            killall -CONT awesome >/dev/null 2>&1 || true
            lipc-set-prop com.lab126.powerd preventScreenSaver 0 >/dev/null 2>&1 || true
        fi
    fi
    gate_log "releasing the stock interface: $*"
    exit 0
}
# release_stock: the stock interface takes over although ReaderOS is not
# disabled. Its UI must not keep the input devices.
release_stock() {
    stop_ui
    release "$* (the ReaderOS UI was stopped)"
}
# rescue_on: ReaderOS did not come up. Open the second way in (Wi-Fi, and
# SSH over Wi-Fi) so that the device can be repaired without the cable.
rescue_on() {
    ro_bin=$(ros_bin 2>/dev/null) || return 0
    "$ro_bin" rescue on >/dev/null 2>&1 || true
    gate_log "rescue mode switched on: $*"
}
# The UI answers on its control socket; prints its process id.
ui_pid() { "$BIN" ctl ping 2>/dev/null | sed -n 's/.*"pid":[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n 1; }

prepare_runtime_dirs
# See readeros-shutdown.sh. The signal only sets a mark; the loops below look at it.
LEAVE=0
trap 'LEAVE=1' USR1
GATE_PID_FILE="$RUN_DIR/gate.pid"
printf '%s\n' "$$" >"$GATE_PID_FILE" 2>/dev/null || true
leaving() {
    [ "$LEAVE" = 1 ] || return 0
    rm -f "$GATE_PID_FILE" 2>/dev/null || true
    gate_log "the system is going down: leaving, the stock interface stays held"
    exit 0
}
USER_STORE=$(dirname "$(dirname "$BOOKS_DIR")")
[ -f "$ETC_DIR/disabled" ] && release "ReaderOS is disabled ($ETC_DIR/disabled)"
[ -f "$USER_STORE/READEROS_DISABLE" ] && release_stock "found $USER_STORE/READEROS_DISABLE (remove the file to let ReaderOS boot again)"
[ -x "$CURRENT/bin/readeros" ] || [ -x "$STABLE_BIN" ] || release "no ReaderOS release is installed"

# Count boot attempts; the counter is cleared once the UI answers.
COUNTER="$DATA_DIR/system/boot-attempts"
mkdir -p "$DATA_DIR/system" 2>/dev/null || true
attempts=$(cat "$COUNTER" 2>/dev/null || echo 0)
case $attempts in ''|*[!0-9]*) attempts=0 ;; esac
if [ "$attempts" -ge 3 ]; then
    : >"$COUNTER.tripped" 2>/dev/null || true
    printf '0\n' >"$COUNTER" 2>/dev/null || true
    rescue_on "ReaderOS did not come up on the last $attempts boots"
    release_stock "ReaderOS did not come up on the last $attempts boots (run 'readeros status' over SSH)"
fi
printf '%s\n' "$((attempts + 1))" >"$COUNTER" 2>/dev/null || true
sync

BIN=$(ros_bin) || release "no ReaderOS binary"
TIMEOUT=$(conf_get GATE_TIMEOUT_SEC 90)
n=0
while [ "$n" -lt "$TIMEOUT" ]; do
    # "ctl ping" answers for the reader UI and for the recovery screen alike:
    # both own the display, so both hold the gate.
    if "$BIN" ctl ping >/dev/null 2>&1; then break; fi
    leaving
    sleep 1
    n=$((n + 1))
done
[ "$n" -lt "$TIMEOUT" ] || { rescue_on "the ReaderOS UI did not answer within ${TIMEOUT}s"; release_stock "the ReaderOS UI did not answer within ${TIMEOUT}s"; }
hold_stock_painting
gate_log "ReaderOS answers after ${n}s; the stock boot screen is held"

# The UI has been running since early boot; the X server and the boot progress
# screen came later and painted over it. Start the UI afresh now that nothing
# else paints: it opens the display as it is now and draws everything.
old_pid=$(ui_pid)
svc_restart app
n=0
while [ "$n" -lt "$TIMEOUT" ]; do
    new_pid=$(ui_pid)
    [ -n "$new_pid" ] && [ "$new_pid" != "$old_pid" ] && break
    leaving
    sleep 1
    n=$((n + 1))
done
[ "$n" -lt "$TIMEOUT" ] || { rescue_on "the ReaderOS UI did not come back within ${TIMEOUT}s"; release_stock "the ReaderOS UI did not come back within ${TIMEOUT}s after it was restarted to take the screen"; }
printf '0\n' >"$COUNTER" 2>/dev/null || true
gate_log "ReaderOS owns the screen (UI restarted in ${n}s); holding the stock interface back"

# Probation: this boot has to be confirmed by a person who can read the
# screen. The UI shows the question (it finds the probation mark when it
# starts) and reports the answer in its state.
PROBATION="$DATA_DIR/system/probation"
if [ -f "$PROBATION" ]; then
    limit=$(conf_get GATE_PROBATION_SEC 300)
    gate_log "probation: waiting up to ${limit}s for the confirmation on the screen"
    waited=0 answer=""
    while [ "$waited" -lt "$limit" ]; do
        answer=$("$BIN" ctl state 2>/dev/null | sed -n 's/.*"BootConfirm":[[:space:]]*"\([a-z]*\)".*/\1/p' | head -n 1)
        [ "$answer" = kept ] && break
        [ "$answer" = declined ] && break
        [ -f "$ETC_DIR/disabled" ] && break
        leaving
        sleep 2
        waited=$((waited + 2))
    done
    if [ "$answer" = kept ]; then
        rm -f "$PROBATION"
        gate_log "probation passed: confirmed on the screen after ${waited}s"
    else
        gate_log "probation failed (answer: ${answer:-none} after ${waited}s), disabling ReaderOS"
        # This script must never fail: upstart would hold the stock interface
        # back for good. A root file system that cannot be made writable
        # leaves the probation in place for the next boot instead.
        if [ -f "$ETC_DIR/disabled" ]; then
            rm -f "$PROBATION"
        elif ( root_rw ) >/dev/null 2>&1; then
            root_rw
            printf 'disabled %s (probation: not confirmed on the screen)\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$ETC_DIR/disabled"
            root_ro
            rm -f "$PROBATION"
        else
            gate_log "cannot write $ETC_DIR/disabled (read-only root): the next boot is on probation again"
        fi
        release_stock "probation failed; 'readeros recovery enable' turns ReaderOS back on"
    fi
fi

# Hold the gate while the UI supervisor lives.
missing=0
while :; do
    # The sleep runs in the background so that the signal ends the wait at once.
    sleep 5 &
    wait $! 2>/dev/null || true
    leaving
    if [ -n "$(svc_pid app)" ]; then missing=0; else missing=$((missing + 1)); fi
    # 30 s without a supervisor: it was stopped on purpose or cannot be respawned.
    [ "$missing" -ge 6 ] && release "the ReaderOS UI supervisor is not running any more"
    [ -f "$ETC_DIR/disabled" ] && release "ReaderOS was disabled"
done
