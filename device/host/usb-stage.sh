#!/bin/sh
# usb-stage.sh - put everything for an installation WITHOUT a network onto the
# device's USB storage.
#
#   ./usb-stage.sh [options] VOLUME
#
#   VOLUME                    where the device's USB storage is mounted on this
#                             computer (for example /Volumes/Kindle)
#   --authorized-keys FILE    public key(s) to authorize for root over SSH
#                             (default: ~/.ssh/id_ed25519.pub, id_ecdsa.pub,
#                             id_rsa.pub)
#   --takeover MODE           manual (default): install everything, start only
#                             the SSH service, keep the device's own interface
#                             at boot. gate | none: see deploy.sh
#   --dir DIR                 where the packages are (default: next to this script)
#   --kual                    also add a "ReaderOS setup" entry to the KUAL
#                             launcher (only when VOLUME/extensions exists)
#   --trial-enables-boot      what readeros-usb-trial.sh does after a person
#                             proved on the device that the ReaderOS screen
#                             and touch panel work: make ReaderOS the boot
#                             interface and reboot (the first boot is on
#                             probation). Without this option the trial only
#                             tries and stops again.
#   --trial-wait SECONDS      how long the trial waits for that proof (240)
#   --collect DIR             the other direction, after the setup has run:
#                             copy status, logs, report and backups from
#                             VOLUME/readeros-setup into DIR and verify the
#                             backup of the root partition
#
# Creates VOLUME/readeros-setup with the packages, the installer, the public
# key and readeros-usb-setup.sh, and verifies every copy by its SHA-256. Then:
# eject the volume, and on the device run readeros-usb-setup.sh as root (in
# KOReader: file browser > readeros-setup > long-press the file > "Execute
# script"). It backs up the root partition, verifies the backup and installs.
# Nothing on the device is changed by this script itself except the files in
# VOLUME/readeros-setup (and VOLUME/extensions/readeros-setup with --kual).

set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/host-lib.sh" # @@HOSTLIB@@

DIR=$HERE AUTH_KEYS="" TAKEOVER=manual KUAL=0 VOLUME="" COLLECT="" TRIAL_BOOT=0 TRIAL_WAIT=240
while [ $# -gt 0 ]; do
    case $1 in
        --authorized-keys) AUTH_KEYS=$2; shift 2 ;;
        --takeover) TAKEOVER=$2; shift 2 ;;
        --dir) DIR=$2; shift 2 ;;
        --kual) KUAL=1; shift ;;
        --trial-enables-boot) TRIAL_BOOT=1; shift ;;
        --trial-wait) TRIAL_WAIT=$2; shift 2 ;;
        --collect) COLLECT=$2; shift 2 ;;
        -h|--help) sed -n '2,36p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*) die "unknown option $1 (see --help)" ;;
        *) VOLUME=$1; shift ;;
    esac
done
[ -n "$VOLUME" ] || die "usage: ./usb-stage.sh [options] VOLUME   (see --help)"
VOLUME=${VOLUME%/}
[ -d "$VOLUME" ] || die "$VOLUME is not a directory (is the device connected and in USB drive mode?)"
DEST="$VOLUME/readeros-setup"

# ---- the way back: results ------------------------------------------------------------------
if [ -n "$COLLECT" ]; then
    [ -d "$DEST" ] || die "$DEST does not exist"
    mkdir -p "$COLLECT" || die "cannot create $COLLECT"
    step 1/2 "Copying the results from $DEST"
    for f in status.txt setup.log install.log install.rc setup.conf; do
        [ -f "$DEST/$f" ] && cp "$DEST/$f" "$COLLECT/$f" && ok "$f"
    done
    for d in report backup; do
        [ -d "$DEST/$d" ] || continue
        mkdir -p "$COLLECT/$d"
        for f in "$DEST/$d"/*; do
            [ -f "$f" ] || continue
            cp "$f" "$COLLECT/$d/" || die "cannot copy $f"
        done
        ok "$d/"
    done
    step 2/2 "Verifying the backup of the root partition"
    okf="$COLLECT/backup/rootfs.ok"; img="$COLLECT/backup/rootfs.img.gz"
    if [ -f "$okf" ] && [ -f "$img" ]; then
        want=$(sed -n 's/^sha256=//p' "$okf"); bytes=$(sed -n 's/^bytes=//p' "$okf")
        [ "$(host_sha256 "$img")" = "$want" ] || die "the copy of rootfs.img.gz does not match the SHA-256 recorded on the device"
        got=$(gzip -dc "$img" | wc -c | tr -d ' ')
        [ "$got" = "$bytes" ] || die "rootfs.img.gz unpacks to $got bytes, the partition has $bytes"
        ok "rootfs.img.gz: $bytes bytes of $(sed -n 's/^device=//p' "$okf"), SHA-256 $want"
    else
        warn "no verified backup of the root partition in $DEST/backup"
    fi
    say ""
    if [ -f "$COLLECT/status.txt" ]; then sed -n '/^RESULT=/,$p' "$COLLECT/status.txt" | sed 's/^/    /'; fi
    exit 0
fi

# ---- 1. packages ---------------------------------------------------------------------------
step 1/3 "Checking the packages"
for f in readeros-device.tar.gz readeros-runtime.tar.gz readeros-install.sh readeros-usb-setup.sh SHA256SUMS manifest.json; do
    [ -f "$DIR/$f" ] || die "$DIR/$f is missing (build the packages first: scripts/device/build-packages.sh)"
done
sum_of() { sed -n "s/^\([0-9a-f]\{64\}\)  $1\$/\1/p" "$DIR/SHA256SUMS" | head -n 1; }
FILES="readeros-device.tar.gz readeros-runtime.tar.gz readeros-install.sh readeros-usb-setup.sh"
for f in $FILES; do
    want=$(sum_of "$f")
    [ -n "$want" ] || die "SHA256SUMS has no entry for $f"
    [ "$(host_sha256 "$DIR/$f")" = "$want" ] || die "$f does not match SHA256SUMS (the file is damaged or was changed)"
    ok "$f"
done
for f in readeros-device.tar.gz readeros-runtime.tar.gz; do
    if gzip -dc "$DIR/$f" | tar -tf - | grep -E '(host_key|id_rsa|id_ed25519|id_ecdsa|\.pem)$' >/dev/null; then
        die "$f contains what looks like a private key; refusing to copy it"
    fi
done
case $TAKEOVER in manual|gate|none) ;; *) die "unknown --takeover $TAKEOVER (manual, gate or none)" ;; esac
if [ -z "$AUTH_KEYS" ]; then
    for c in "$HOME/.ssh/id_ed25519.pub" "$HOME/.ssh/id_ecdsa.pub" "$HOME/.ssh/id_rsa.pub"; do
        if [ -f "$c" ]; then AUTH_KEYS=$c; break; fi
    done
fi
[ -n "$AUTH_KEYS" ] && [ -f "$AUTH_KEYS" ] || die "no public key: pass --authorized-keys FILE.pub (without one nobody could log in over SSH)"
grep -q 'PRIVATE KEY' "$AUTH_KEYS" && die "$AUTH_KEYS is a PRIVATE key. Pass the public key (.pub); the private key never leaves this computer."
grep -Eq '^(ssh-|ecdsa-|sk-)' "$AUTH_KEYS" || die "$AUTH_KEYS does not look like an OpenSSH public key"
ok "public key to authorize: $AUTH_KEYS"

# ---- 2. copy -------------------------------------------------------------------------------
step 2/3 "Copying to $DEST"
need_kb=$(( ( $(wc -c <"$DIR/readeros-device.tar.gz") + $(wc -c <"$DIR/readeros-runtime.tar.gz") ) / 1024 + 1024 ))
free_kb=$(df -Pk "$VOLUME" | awk 'NR==2 {print $4}')
[ -z "$free_kb" ] || [ "$free_kb" -gt "$need_kb" ] || die "$VOLUME has only $free_kb kB free; the packages need $need_kb kB"
mkdir -p "$DEST" || die "cannot create $DEST (is the volume read-only?)"
# A run that is still going on the device must not have its files replaced.
for f in $FILES SHA256SUMS; do
    cp "$DIR/$f" "$DEST/$f.new" || die "cannot copy $f"
    [ "$(host_sha256 "$DEST/$f.new")" = "$(host_sha256 "$DIR/$f")" ] || { rm -f "$DEST/$f.new"; die "the copy of $f on the volume is damaged"; }
    mv -f "$DEST/$f.new" "$DEST/$f" || die "cannot put $f in place"
    ok "$f ($(( $(wc -c <"$DIR/$f") / 1024 )) kB, SHA-256 verified on the volume)"
done
cp "$AUTH_KEYS" "$DEST/authorized_keys" || die "cannot copy the public key"
ok "authorized_keys ($(grep -c . "$DEST/authorized_keys") key)"
case $TRIAL_WAIT in ''|*[!0-9]*) die "--trial-wait needs a number of seconds" ;; esac
VERSION=$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$DIR/manifest.json" | head -n 1)
printf '# Written by usb-stage.sh.\nTAKEOVER=%s\nPACKAGE_VERSION=%s\nTRIAL_ENABLE_BOOT=%s\nTRIAL_WAIT_SEC=%s\n' \
    "$TAKEOVER" "$VERSION" "$TRIAL_BOOT" "$TRIAL_WAIT" >"$DEST/setup.conf"
# KOReader starts a script without arguments: one file per action.
printf '#!/bin/sh\n# Try the ReaderOS screen on this device (see readeros-usb-setup.sh, "trial").\nexec sh "$(dirname "$0")/readeros-usb-setup.sh" trial\n' >"$DEST/readeros-usb-trial.sh"
chmod 755 "$DEST/readeros-usb-trial.sh" 2>/dev/null || true
cat >"$DEST/README.txt" <<'TXT'
ReaderOS setup from USB storage
===============================

1. Eject this volume on the computer and unplug or leave the cable (charging).
2. On the device, run readeros-usb-setup.sh as root:
     KOReader: file browser > readeros-setup > long-press
               readeros-usb-setup.sh > "Execute script"
3. Watch the top line of the screen. It ends with "done" or "FAILED".
   The backup of the root partition takes a few minutes.
4. Connect the cable again. Results: status.txt, setup.log, install.log,
   report/ and backup/ in this folder.

Later, on a device that has ReaderOS in manual mode: readeros-usb-trial.sh
(started the same way) shows the ReaderOS screen. Open any book within the
time given in setup.conf (TRIAL_WAIT_SEC). Without that, ReaderOS stops again
and nothing is changed. With TRIAL_ENABLE_BOOT=1 a passed trial makes
ReaderOS the boot interface and reboots; touch the screen after that first
boot, or ReaderOS disables itself again after a few minutes.

The setup backs up the root partition and /var/local into backup/, verifies
the backup, and only then installs ReaderOS. With TAKEOVER=manual (see
setup.conf) the device keeps starting its own interface; ReaderOS adds its
files and an SSH service. Nothing here contains a private key.
TXT
ok "setup.conf (TAKEOVER=$TAKEOVER, package $VERSION, trial enables boot: $TRIAL_BOOT), readeros-usb-trial.sh, README.txt"

if [ "$KUAL" = 1 ]; then
    if [ -d "$VOLUME/extensions" ]; then
        ext="$VOLUME/extensions/readeros-setup"
        mkdir -p "$ext" || die "cannot create $ext"
        cat >"$ext/config.xml" <<'XML'
<?xml version="1.0" encoding="utf-8"?>
<extension>
    <information>
        <name>ReaderOS setup</name>
        <version>1.0</version>
        <author>ReaderOS</author>
        <id>readeros-setup</id>
    </information>
    <menus>
        <menu type="json" dynamic="true">menu.json</menu>
    </menus>
</extension>
XML
        cat >"$ext/menu.json" <<'JSON'
{
    "items": [
        {
            "name": "ReaderOS setup",
            "priority": 0,
            "items": [
                {"name": "Back up and install", "priority": 1, "action": "/bin/sh", "params": "/mnt/us/readeros-setup/readeros-usb-setup.sh all", "exitmenu": true},
                {"name": "Back up only", "priority": 2, "action": "/bin/sh", "params": "/mnt/us/readeros-setup/readeros-usb-setup.sh backup", "exitmenu": true},
                {"name": "Read device facts only", "priority": 3, "action": "/bin/sh", "params": "/mnt/us/readeros-setup/readeros-usb-setup.sh probe", "exitmenu": true},
                {"name": "Try the ReaderOS screen", "priority": 4, "action": "/bin/sh", "params": "/mnt/us/readeros-setup/readeros-usb-setup.sh trial", "exitmenu": true}
            ]
        }
    ]
}
JSON
        ok "KUAL entry: extensions/readeros-setup"
    else
        warn "$VOLUME/extensions does not exist: KUAL is not installed, no menu entry was added"
    fi
fi
# macOS writes "._name" companions for extended attributes on FAT volumes;
# they are of no use on the device and clutter its file browser.
find "$DEST" -maxdepth 1 -name '._*' -type f -exec rm -f {} + 2>/dev/null || true
[ -d "$VOLUME/extensions/readeros-setup" ] && find "$VOLUME/extensions/readeros-setup" -maxdepth 1 -name '._*' -type f -exec rm -f {} + 2>/dev/null
sync

# ---- 3. what next ----------------------------------------------------------------------------
step 3/3 "Next"
say "    1. Eject $VOLUME."
say "    2. On the device, as root: sh /mnt/us/readeros-setup/readeros-usb-setup.sh"
say "       (KOReader: file browser > readeros-setup > long-press readeros-usb-setup.sh > Execute script)"
say "    3. Wait for 'done' or 'FAILED' in the top line of the screen."
say "    4. Connect the cable again, then:  ./usb-stage.sh --collect DIR '$VOLUME'"
