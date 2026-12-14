#!/bin/sh
# ssh-test.sh - test the root SSH access of a ReaderOS device.
#
#   ./ssh-test.sh [-i IDENTITY] [-p PORT] root@DEVICE
#
# Tries the given port (default: 22 and 2222) and reports, for each one,
# whether a TCP connection opens, which SSH server answers, whether the root
# login with your public key works and whether password logins are refused.
# Nothing on the device is changed.

set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/host-lib.sh" # @@HOSTLIB@@

PORTS=""
while [ $# -gt 0 ]; do
    case $1 in
        -p|--port) PORTS="$PORTS $2"; shift 2 ;;
        -i|--identity) IDENTITY=$2; shift 2 ;;
        -h|--help) sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*) die "unknown option $1" ;;
        *) TARGET=$1; shift ;;
    esac
done
[ -n "$TARGET" ] || die "usage: ./ssh-test.sh [-i IDENTITY] [-p PORT] root@DEVICE"
case $TARGET in *@*) ;; *) TARGET="root@$TARGET" ;; esac
HOST=$(device_host)
PORTS=${PORTS:- 22 2222}
[ -z "$IDENTITY" ] || [ -f "$IDENTITY" ] || die "identity file not found: $IDENTITY"

good=0
for p in $PORTS; do
    say "Port $p on $HOST"
    banner=""
    if command -v nc >/dev/null 2>&1; then
        banner=$( (sleep 2; echo) | nc -w 5 "$HOST" "$p" 2>/dev/null | head -n 1 | tr -d '\r')
    fi
    if [ -n "$banner" ]; then say "  server:      $banner"; else say "  server:      (no banner read; continuing with the login test)"; fi
    out=$(remote_on "$p" 'echo "uid=$(id -u) groups=$(id -G 2>/dev/null | tr " " ",") shell=$0 home=$HOME"; command -v readeros >/dev/null 2>&1 && readeros version 2>/dev/null | head -n 1' 2>&1)
    rc=$?
    if [ "$rc" = 0 ]; then
        say "  key login:   OK   ($(printf '%s\n' "$out" | head -n 1))"
        printf '%s\n' "$out" | sed -n '2p' | sed 's/^/  running:     /'
        case $out in *uid=0*) good=$((good + 1)) ;; *) say "  WARNING: logged in, but not as root" ;; esac
    else
        say "  key login:   FAILED"
        printf '%s\n' "$out" | tail -n 3 | sed 's/^/      /'
        continue
    fi
    # Password logins should be refused (ReaderOS default: public keys only).
    pw=$(ssh -o BatchMode=yes -o ConnectTimeout=10 -o StrictHostKeyChecking=accept-new -o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive -p "$p" "$TARGET" true 2>&1)
    case $pw in
        *"Permission denied (publickey)"*) say "  passwords:   refused (public keys only)" ;;
        *password*) say "  passwords:   the server offers password logins (SSH_PASSWORD_AUTH=1, or another SSH server owns this port)" ;;
        *) say "  passwords:   not offered" ;;
    esac
done
say ""
if [ "$good" -gt 0 ]; then
    say "Root SSH access works on $good port(s)."
    exit 0
fi
say "No working root SSH access. Things to check:"
say "  - the address: with the USB cable the device is 192.168.15.244 (set this computer's"
say "    USB network interface to 192.168.15.201, netmask 255.255.255.0); on Wi-Fi the"
say "    address is shown in ReaderOS under Settings"
say "  - that your PUBLIC key was installed (deploy.sh --authorized-keys FILE.pub)"
say "  - on the device (recovery screen or serial console): readeros recovery repair-ssh"
exit 1
