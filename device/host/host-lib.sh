# host-lib.sh - shared by deploy.sh, verify-device.sh and ssh-test.sh (the
# build inlines it into each of them). Runs on the computer, not the device.

say()  { printf '%s\n' "$*"; }
step() { printf '\n[%s] %s\n' "$1" "$2"; }
ok()   { printf '    ok: %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

TARGET="" PORT="" IDENTITY="" LOCAL_ROOT=""

host_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
    elif command -v openssl >/dev/null 2>&1; then openssl dgst -sha256 "$1" | sed 's/^.*= *//'
    else die "no SHA-256 tool on this computer (sha256sum, shasum or openssl)"; fi
}

# ssh_base PORT: the ssh command line. Public key authentication only: a
# password prompt would hang an unattended deployment, and ReaderOS turns
# password logins off anyway.
#
# READEROS_SSH_OPTS (environment) is put first, so its options win over the
# defaults below. It is meant for slow or lossy links: open one connection
# first (ssh -o ControlMaster=yes -o ControlPath=... -Nf) and pass
#   READEROS_SSH_OPTS="-o ControlPath=$HOME/.ssh/ro-%C -o ConnectTimeout=120"
# so that every step reuses it (see README-DEPLOYMENT.md). The value is split
# on spaces: paths in it must not contain any.
ssh_base() {
    printf 'ssh'
    [ -n "${READEROS_SSH_OPTS:-}" ] && printf ' %s' "$READEROS_SSH_OPTS"
    printf ' -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=10 -o ServerAliveCountMax=6 -o StrictHostKeyChecking=accept-new -o PreferredAuthentications=publickey'
    [ -n "$IDENTITY" ] && printf ' -o IdentitiesOnly=yes -i %s' "$IDENTITY"
    printf ' -p %s' "$1"
}

# remote COMMAND: run a shell command line on the device (as root).
remote() {
    if [ -n "$LOCAL_ROOT" ]; then
        READEROS_ROOT="$LOCAL_ROOT" sh -c "$1"
    else
        # shellcheck disable=SC2046
        $(ssh_base "${PORT:-22}") "$TARGET" "$1"
    fi
}

# remote_on PORT COMMAND: the same through another port.
remote_on() {
    # shellcheck disable=SC2046
    $(ssh_base "$1") "$TARGET" "$2"
}

# upload LOCAL_FILE REMOTE_FILE: needs nothing but a shell on the device.
upload() {
    if [ -n "$LOCAL_ROOT" ]; then
        cp "$1" "$2"
    else
        # shellcheck disable=SC2046
        $(ssh_base "${PORT:-22}") "$TARGET" "cat > '$2'" <"$1"
    fi
}

# Path prefix of the device as seen from where commands run.
rprefix() { printf '%s' "$LOCAL_ROOT"; }

# readeros_cmd: path of the management command on the device.
readeros_cmd() {
    rc_base=$(remote "sed -n 's/^BASE_DIR=//p' '$(rprefix)/etc/readeros/layout.conf' 2>/dev/null | tail -n 1")
    printf '%s%s/tools/readeros' "$(rprefix)" "${rc_base:-/opt/readeros}"
}

device_host() { printf '%s' "${TARGET#*@}"; }
