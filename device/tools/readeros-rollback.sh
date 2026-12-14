#!/bin/sh
# readeros-rollback.sh - return to the previous ReaderOS release.
#
#   readeros-rollback.sh [--yes] [--to VERSION] [--restore-data [FILE]] [--no-restart]
#
#   --yes               do not ask for confirmation
#   --to VERSION        activate this installed release instead of "previous"
#                       (see "readeros releases")
#   --restore-data [FILE]  also put back the reading data saved before the
#                       update (default: the newest backup taken before the
#                       release that is being left). Without this option the
#                       reading data is not touched at all.
#   --no-restart        switch only; the services keep running the old code
#   --auto              (used by the supervisor) the active release keeps
#                       crashing: it is set aside and cannot be returned to
#   --from-supervisor   (used by the supervisor) do not signal the UI
#                       supervisor, it restarts the UI itself
#
# The switch is one atomic rename of the "current" link. SSH is not touched.
# Exit codes: 0 ok, 1 nothing to roll back to / refused, 2 switched but the
# services did not become healthy.

set -u
SELF=$0
if [ -L "$SELF" ]; then
    self_target=$(readlink "$SELF")
    case $self_target in /*) SELF=$self_target ;; *) SELF="$(dirname "$SELF")/$self_target" ;; esac
fi
HERE=$(cd "$(dirname "$SELF")" && pwd)
. "$HERE/readeros-lib.sh" # @@LIB@@

YES=0 TO="" AUTO=0 FROM_SUP=0 RESTART=1 RESTORE=0 RESTORE_FILE=""
while [ $# -gt 0 ]; do
    case $1 in
        --yes|-y) YES=1; shift ;;
        --to) TO=$2; shift 2 ;;
        --auto) AUTO=1; YES=1; shift ;;
        --from-supervisor) FROM_SUP=1; shift ;;
        --no-restart) RESTART=0; shift ;;
        --restore-data)
            RESTORE=1; shift
            case ${1:-} in ''|--*) ;; *) RESTORE_FILE=$1; shift ;; esac
            ;;
        -h|--help) sed -n '2,22p' "$SELF" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *) die "unknown option $1 (see --help)" ;;
    esac
done
if [ -z "$ROOT" ] && [ "$(id -u)" != 0 ]; then die "this script must run as root"; fi
load_layout

CUR=$(link_target "$CURRENT")
TARGET=${TO:-$(link_target "$PREVIOUS")}
[ -n "$TARGET" ] || die "there is no previous release to roll back to (see 'readeros releases')"
case $TARGET in */*|.*) die "invalid release name '$TARGET'" ;; esac
[ "$TARGET" != "$CUR" ] || die "release $TARGET is already active"
TDIR="$RELEASES_DIR/$TARGET"
[ -x "$TDIR/bin/readeros" ] || die "release $TARGET is not installed in $RELEASES_DIR"
"$TDIR/bin/readeros" version >/dev/null 2>&1 || die "the binary of release $TARGET does not run; not switching"
if ! "$TDIR/bin/readeros" verify-release "$TDIR" >/dev/null 2>&1; then
    die "release $TARGET is damaged (it does not match its manifest); not switching"
fi

if [ "$YES" = 0 ]; then
    printf 'Roll back from %s to %s? The reading data stays as it is. [y/N] ' "${CUR:-nothing}" "$TARGET"
    read -r answer || answer=""
    case $answer in y|Y|yes|YES) ;; *) die "cancelled" ;; esac
fi

step "Rolling back from ${CUR:-nothing} to $TARGET"
root_rw
prepare_runtime_dirs
switch_link "releases/$TARGET" "$CURRENT" "$TDIR/bin/readeros" || { root_ro; die "cannot switch the current link"; }
if [ "$AUTO" = 1 ] && [ -n "$CUR" ]; then
    # The release that keeps crashing is set aside: there is nothing to
    # "roll forward" to, and it must not be picked by a later rollback.
    rm -f "$PREVIOUS"
    mv "$RELEASES_DIR/$CUR" "$RELEASES_DIR/.failed-$CUR" 2>/dev/null || true
    ok "current -> releases/$TARGET; the failing release is kept as releases/.failed-$CUR"
elif [ -n "$CUR" ] && [ -d "$RELEASES_DIR/$CUR" ]; then
    # "previous" now names the release we left, so the rollback can be undone.
    switch_link "releases/$CUR" "$PREVIOUS" "$TDIR/bin/readeros" || warn "cannot update the previous link"
    ok "current -> releases/$TARGET   previous -> releases/$CUR"
else
    rm -f "$PREVIOUS"
    ok "current -> releases/$TARGET"
fi
printf '%s rollback from %s to %s%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${CUR:-none}" "$TARGET" "$( [ "$AUTO" = 1 ] && echo ' (automatic: the UI kept failing)' )" >>"$LOG_DIR/install.log" 2>/dev/null || true
sync

if [ "$RESTORE" = 1 ]; then
    step "Restoring the reading data"
    if [ -z "$RESTORE_FILE" ]; then
        RESTORE_FILE=$(ls -1t "$DATA_DIR/backups"/data-*-before-"$CUR".tar.gz 2>/dev/null | head -n 1)
        [ -n "$RESTORE_FILE" ] || RESTORE_FILE=$(ls -1t "$DATA_DIR/backups"/data-*.tar.gz 2>/dev/null | head -n 1)
    fi
    if [ -z "$RESTORE_FILE" ] || [ ! -f "$RESTORE_FILE" ]; then
        warn "no data backup found in $DATA_DIR/backups; the reading data was left as it is"
    elif ! gzip -dc "$RESTORE_FILE" | tar -tf - >/dev/null 2>&1; then
        warn "the backup $RESTORE_FILE is not readable; the reading data was left as it is"
    else
        [ "$FROM_SUP" = 1 ] || svc_stop app
        # The data of today is moved aside, not deleted.
        ASIDE="$DATA_DIR/backups/replaced-$(date +%Y%m%d-%H%M%S)"
        mkdir -p "$ASIDE"
        for item in "$DATA_DIR"/*; do
            [ -e "$item" ] || continue
            case ${item##*/} in cache|backups|logs|ssh|sim) continue ;; esac
            mv "$item" "$ASIDE/"
        done
        if gzip -dc "$RESTORE_FILE" | tar -xf - -C "$DATA_DIR"; then
            ok "restored $RESTORE_FILE (the data of today was moved to $ASIDE)"
        else
            warn "restore failed; putting the data of today back"
            for item in "$ASIDE"/*; do [ -e "$item" ] && mv "$item" "$DATA_DIR/"; done
        fi
    fi
fi

rc=0
if [ "$RESTART" = 1 ]; then
    step "Restarting the services"
    rm -f "$RUN_DIR/force-recovery"
    svc_restart hardware
    if [ "$FROM_SUP" = 1 ]; then
        ok "the supervisor restarts the UI itself"
    else
        svc_restart app
        if wait_release "$(release_version "$TDIR")" 90; then
            ok "ReaderOS $TARGET is running"
        else
            warn "the services are not healthy yet: see 'readeros status' and 'readeros logs'"
            rc=2
        fi
    fi
fi
root_ro
say ""
say "Active release: $TARGET. SSH was not touched. Logs: $LOG_DIR"
exit $rc
