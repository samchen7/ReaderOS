#!/bin/sh
# readeros-update.sh - update an installed ReaderOS to a new release.
#
#   readeros-update.sh --package readeros-device.tar.gz [--runtime readeros-runtime.tar.gz]
#                      [--package-sha256 HEX] [--runtime-sha256 HEX] [options]
#
# Run as root ON THE DEVICE (deploy.sh does this for you). It is the update
# mode of readeros-install.sh and takes the same options:
#
#   - the SHA-256 of the package is verified before anything is unpacked
#   - the reading data (positions, notes, bookmarks, handwriting, settings)
#     is backed up first and is never part of a release
#   - the new release is unpacked next to the old one and activated by one
#     atomic rename of the "current" link
#   - the services are restarted and checked; when a check fails the
#     previous release is activated again automatically (exit code 3)
#   - the SSH service is not restarted, so the session running the update
#     survives it
#
# The runtime bundle (PDF engine, SSH server) only has to be given when the
# new release needs a different runtime version; otherwise the installed one
# is reused.

set -u
SELF=$0
if [ -L "$SELF" ]; then
    self_target=$(readlink "$SELF")
    case $self_target in /*) SELF=$self_target ;; *) SELF="$(dirname "$SELF")/$self_target" ;; esac
fi
HERE=$(cd "$(dirname "$SELF")" && pwd)
case ${1:-} in -h|--help|'') sed -n '2,23p' "$SELF" | sed 's/^# \{0,1\}//'; exit 0 ;; esac
[ -f "$HERE/readeros-install.sh" ] || { echo "ERROR: readeros-install.sh must be in the same directory as $SELF" >&2; exit 1; }
exec sh "$HERE/readeros-install.sh" --update "$@"
