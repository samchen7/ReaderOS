#!/bin/sh
# readeros-shutdown.sh - Kindle only. Run by the upstart task
# readeros-shutdown, which starts "on starting shutdown": the stock shutdown
# job (power-off and reboot) begins when this script returns.
#
# While ReaderOS owns the screen, the stock shutdown job loses more than a
# minute: it waits 10 s for a shutdown picture that the paused window manager
# never lets appear, and then 60 s for the X job, which cannot stop because
# the stock interface behind it is still held at the boot gate. This script
# clears the way first:
#   1. the ReaderOS UI paints the power-off picture (also when the shutdown
#      was not started from its own screen),
#   2. the X job is told to stop, which also withdraws the start of the stock
#      interface that the gate is holding,
#   3. the gate is told to leave (it releases nothing: the stock interface
#      stays away),
#   4. the paused boot progress program, which upstart has just asked to
#      stop, is ended, as upstart itself would do five seconds later.
# The stock shutdown job then finds X stopped, shows nothing and goes on.
#
# When the gate is not running (ReaderOS disabled or not the boot interface)
# nothing is done. The script never fails; the job file adds a time limit.

set -u
SELF=$0
HERE=$(cd "$(dirname "$SELF")" && pwd)
. "$HERE/readeros-lib.sh"
load_layout

sd_log() { printf '%s shutdown: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)" "$*" >>"$LOG_DIR/boot.log" 2>/dev/null || true; }
nap() { usleep 100000 2>/dev/null || sleep 0.1 2>/dev/null || sleep 1; }

# The upstart side. A sandbox has no upstart: the requests succeed at once.
job_status() { if [ -n "$ROOT" ]; then echo "$1 stop/waiting"; else initctl status "$1" 2>/dev/null; fi; }
x_stop_request() { [ -n "$ROOT" ] || initctl stop -n x >/dev/null 2>&1; }

GATE_PID_FILE="$RUN_DIR/gate.pid"
gate_pid=$(cat "$GATE_PID_FILE" 2>/dev/null || true)
case $gate_pid in ''|*[!0-9]*) exit 0 ;; esac
kill -0 "$gate_pid" 2>/dev/null || exit 0
if [ -r "/proc/$gate_pid/cmdline" ] && ! tr '\000' ' ' <"/proc/$gate_pid/cmdline" | grep -q 'readeros-gate'; then exit 0; fi

# 1. the picture. It has to be on the panel before X goes: a stopping X server
#    clears the frame buffer, and a picture that is sent to the panel at that
#    moment would be torn. The UI answers within a second; 4 s are the limit.
BIN=$(ros_bin 2>/dev/null) || BIN=""
if [ -n "$BIN" ]; then
    "$BIN" ctl poweroff-picture >/dev/null 2>&1 &
    pic_pid=$!
    n=0
    while kill -0 "$pic_pid" 2>/dev/null && [ "$n" -lt 40 ]; do nap; n=$((n + 1)); done
    [ "$n" -lt 40 ] || sd_log "the UI did not confirm the power-off picture within 4 s"
fi

# 2. stop X; the stock interface must not be wanted any more before the gate leaves
x_stop_request
n=0
while [ "$n" -lt 30 ]; do
    case $(job_status lab126_gui) in *' stop/'*) break ;; esac
    nap
    n=$((n + 1))
done
if [ "$n" -ge 30 ]; then
    sd_log "the stock interface is still set to start; the gate stays (the shutdown takes the long way)"
    exit 0
fi

# 3. the gate leaves
kill -USR1 "$gate_pid" 2>/dev/null || true
n=0
while kill -0 "$gate_pid" 2>/dev/null && [ "$n" -lt 30 ]; do nap; n=$((n + 1)); done

# 4. wait for X, ending the paused boot progress program on the way
n=0
while [ "$n" -lt 80 ]; do
    case $(job_status x) in *'stop/waiting'*) break ;; esac
    ba=$(job_status bootactions)
    case $ba in
        *'stop/killed, process '*)
            ba_pid=${ba##*process }
            case $ba_pid in ''|*[!0-9]*) ;; *) kill -KILL "$ba_pid" 2>/dev/null || true ;; esac
            ;;
    esac
    nap
    n=$((n + 1))
done
sd_log "the way is clear for the system shutdown (X: $(job_status x); stock interface: $(job_status lab126_gui))"
exit 0
