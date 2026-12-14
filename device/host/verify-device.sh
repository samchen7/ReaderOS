#!/bin/sh
# verify-device.sh - check a device that runs ReaderOS, over root SSH.
#
#   ./verify-device.sh [options] root@DEVICE
#
#   -p, --port N         SSH port (default 22; ReaderOS also listens on 2222)
#   -i, --identity FILE  private key for the ssh client
#   --ui-walk            open the first PDF through the UI and turn a page
#                        (changes what is on the screen)
#   --wifi-scan          run a Wi-Fi scan
#   --restart-test       kill the UI and the hardware service and check that
#                        they are restarted automatically (SSH is not touched)
#   --ssh-restart-test   kill the SSH listener and check that it comes back
#                        (the current session survives)
#   --reboot-test N      reboot the device N times and check every cold boot
#   --all                --ui-walk --wifi-scan --restart-test --ssh-restart-test
#
# Without options nothing on the device is changed. Exit code 0 = every check
# passed.

set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/host-lib.sh" # @@HOSTLIB@@

UI_WALK=0 WIFI=0 RESTART=0 SSH_RESTART=0 REBOOTS=0
while [ $# -gt 0 ]; do
    case $1 in
        -p|--port) PORT=$2; shift 2 ;;
        -i|--identity) IDENTITY=$2; shift 2 ;;
        --ui-walk) UI_WALK=1; shift ;;
        --wifi-scan) WIFI=1; shift ;;
        --restart-test) RESTART=1; shift ;;
        --ssh-restart-test) SSH_RESTART=1; shift ;;
        --reboot-test) REBOOTS=$2; shift 2 ;;
        --all) UI_WALK=1; WIFI=1; RESTART=1; SSH_RESTART=1; shift ;;
        --local-root) LOCAL_ROOT=$2; shift 2 ;;
        -h|--help) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*) die "unknown option $1 (see --help)" ;;
        *) TARGET=$1; shift ;;
    esac
done
[ -n "$TARGET" ] || [ -n "$LOCAL_ROOT" ] || die "usage: ./verify-device.sh [options] root@DEVICE"
PORT=${PORT:-22}
if [ -z "$LOCAL_ROOT" ]; then case $TARGET in *@*) ;; *) TARGET="root@$TARGET" ;; esac; fi

PASSED=0 FAILED=0
pass() { PASSED=$((PASSED + 1)); printf '  PASS  %s\n' "$*"; }
fail() { FAILED=$((FAILED + 1)); printf '  FAIL  %s\n' "$*"; }
check() { # DESCRIPTION COMMAND...
    c_desc=$1; shift
    if "$@" >/dev/null 2>&1; then pass "$c_desc"; else fail "$c_desc"; fi
}
json_num() { sed -n "s/^[[:space:]]*\"$1\":[[:space:]]*\([0-9][0-9]*\).*/\1/p" | head -n 1; }
wait_healthy() { # SECONDS
    wh_n=0
    until remote "'$RCMD' status >/dev/null 2>&1"; do
        wh_n=$((wh_n + 2))
        [ "$wh_n" -lt "$1" ] || return 1
        sleep 2
    done
}

say "ReaderOS device verification"
if [ -z "$LOCAL_ROOT" ]; then
    uid=$(remote 'id -u' 2>/dev/null) || die "cannot log in as $TARGET on port $PORT with a public key (try ./ssh-test.sh)"
    if [ "$uid" = 0 ]; then pass "root SSH login with a public key (port $PORT)"; else fail "SSH user is not root (uid $uid)"; fi
    check "root privileges (can read /etc/shadow)" remote '[ "$(id -u)" = 0 ] && { [ ! -e /etc/shadow ] || [ -r /etc/shadow ]; }'
fi
RCMD=$(readeros_cmd)
check "the readeros command is installed" remote "[ -x '$RCMD' ]"
say ""
remote "'$RCMD' status" | sed 's/^/    | /'
say ""
check "all services healthy (readeros status)" remote "'$RCMD' status"

opts="--services"
[ "$UI_WALK" = 1 ] && opts="$opts --ui-walk"
[ "$WIFI" = 1 ] && opts="$opts --wifi-scan"
selftest=$(remote "'$RCMD' selftest $opts" 2>&1)
printf '%s\n' "$selftest" | sed 's/^/    | /'
if printf '%s\n' "$selftest" | grep -q '^selftest: .* 0 failed$'; then pass "self test ($opts)"; else fail "self test ($opts)"; fi

if [ -z "$LOCAL_ROOT" ]; then
    ports=$(remote "cat \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/ssh.ports\" 2>/dev/null" 2>/dev/null || true)
    reach=0
    for p in ${ports:-22 2222}; do
        if [ "$(remote_on "$p" 'id -u' 2>/dev/null)" = 0 ]; then pass "ReaderOS SSH port $p: root login with public key"; reach=1
        else say "  note  port $p: no login from this computer"; fi
    done
    [ "$reach" = 1 ] || fail "no ReaderOS SSH port is reachable"
fi

state=$(remote "'$RCMD' status --json" 2>/dev/null)
rss_app=$(printf '%s\n' "$state" | json_num rssKB)
[ -n "$rss_app" ] && say "  info  UI memory (RSS): $rss_app kB"
remote 'awk "/^MemAvailable:|^MemFree:/ {print \"  info  \" \$1 \" \" \$2 \" kB\"}" /proc/meminfo 2>/dev/null; cat /proc/loadavg 2>/dev/null | sed "s/^/  info  load average: /"' 2>/dev/null

if [ "$RESTART" = 1 ]; then
    say ""
    say "Automatic restart"
    for svc in app hardware; do
        old=$(remote "sed -n 's/^[[:space:]]*\"childPid\":[[:space:]]*\([0-9]*\).*/\1/p' \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/$svc.state.json\"")
        if [ -z "$old" ] || [ "$old" = 0 ]; then fail "$svc: no running process to kill"; continue; fi
        remote "kill -9 $old"
        sleep 3
        if wait_healthy 90; then
            new=$(remote "sed -n 's/^[[:space:]]*\"childPid\":[[:space:]]*\([0-9]*\).*/\1/p' \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/$svc.state.json\"")
            if [ -n "$new" ] && [ "$new" != "$old" ]; then pass "$svc was killed (pid $old) and restarted automatically (pid $new)"; else fail "$svc: no new process after the kill"; fi
        else
            fail "$svc did not come back within 90 s after it was killed"
        fi
    done
fi

if [ "$SSH_RESTART" = 1 ]; then
    say ""
    say "SSH restart"
    old=$(remote "sed -n 's/^[[:space:]]*\"childPid\":[[:space:]]*\([0-9]*\).*/\1/p' \"\$('$RCMD' paths | sed -n 's/^RUN_DIR=//p')/ssh.state.json\"")
    if [ -n "$old" ] && [ "$old" != 0 ]; then
        remote "kill -9 $old" || true
        sleep 4
        if wait_healthy 60; then pass "the SSH listener was killed (pid $old) and restarted automatically"; else fail "the SSH listener did not come back"; fi
    else
        fail "ssh: no listener process found"
    fi
fi

i=0
while [ "$i" -lt "$REBOOTS" ] && [ -z "$LOCAL_ROOT" ]; do
    i=$((i + 1))
    say ""
    say "Cold boot $i of $REBOOTS"
    remote "(sleep 1; reboot) >/dev/null 2>&1 &" || true
    sleep 15
    n=0
    until [ "$(remote 'id -u' 2>/dev/null)" = 0 ]; do
        n=$((n + 5)); [ "$n" -lt 300 ] || break; sleep 5
    done
    if [ "$n" -ge 300 ]; then fail "boot $i: no SSH within 5 minutes"; break; fi
    pass "boot $i: SSH is back after about $((n + 15)) s"
    if wait_healthy 180; then
        view=$(remote "'$RCMD' ctl state" 2>/dev/null | sed -n 's/^[[:space:]]*"View":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
        if [ "$view" = library ]; then pass "boot $i: ReaderOS started by itself and shows the library"
        else fail "boot $i: ReaderOS runs but shows '${view:-unknown}' instead of the library"; fi
    else
        fail "boot $i: ReaderOS did not become healthy within 3 minutes"
    fi
done

say ""
say "$PASSED passed, $FAILED failed"
[ "$FAILED" = 0 ]
