#!/bin/bash
# Build a static Dropbear multi-call binary (sshd, key generator, scp, client).
#   scripts/device/build-dropbear.sh arm|arm64|host
# "host" builds a native binary for this computer; it is only used by the
# sandbox tests (SSH service, key login) and never packaged for a device.
# Output: build/bin/<target>/dropbearmulti
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="${1:?usage: build-dropbear.sh arm|arm64|host}"
SRC="$ROOT/third_party/src/dropbear-2026.94"
OUT="$ROOT/build/dropbear-$TARGET"
B="$ROOT/.toolchain/bin"
case "$TARGET" in
  arm) HOST=arm-linux-musleabihf ;;
  arm64) HOST=aarch64-linux-musl ;;
  host) HOST="" ;;
  *) echo "unknown target $TARGET" >&2; exit 2 ;;
esac
mkdir -p "$OUT" "$ROOT/build/bin/$TARGET"
# Compile-time policy. Password login stays compiled in but is switched off at
# run time (-s) unless the owner enables it in /etc/readeros/readeros.conf.
cat > "$OUT/localoptions.h" <<'OPTS'
#define DROPBEAR_X11FWD 0
#define DROPBEAR_SVR_AGENTFWD 0
#define DROPBEAR_CLI_AGENTFWD 0
#define DROPBEAR_DSS 0
#define DROPBEAR_SFTPSERVER 0
#define DROPBEAR_SVR_PASSWORD_AUTH 1
#define DROPBEAR_SVR_PAM_AUTH 0
#define DO_MOTD 0
#define DEFAULT_PATH "/opt/readeros/tools:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
#define DEFAULT_ROOT_PATH "/opt/readeros/tools:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
#define DROPBEAR_PATH_SSH_PROGRAM "/opt/readeros/tools/dbclient"
#define RSA_PRIV_FILENAME "/etc/readeros/ssh/dropbear_rsa_host_key"
#define ECDSA_PRIV_FILENAME "/etc/readeros/ssh/dropbear_ecdsa_host_key"
#define ED25519_PRIV_FILENAME "/etc/readeros/ssh/dropbear_ed25519_host_key"
#define DROPBEAR_PIDFILE "/var/run/readeros-dropbear.pid"
OPTS
if [ "$TARGET" = host ]; then
  # macOS has no setresgid(); the sandbox server runs unprivileged anyway.
  printf '%s\n' '#define DROPBEAR_SVR_DROP_PRIVS 0' '#define DROPBEAR_SVR_LOCALSTREAMFWD 0' '#define DROPBEAR_SVR_REMOTESTREAMFWD 0' >> "$OUT/localoptions.h"
fi
cd "$OUT"
# localoptions.h is compiled in: reconfigure and rebuild when it changed.
if [ ! -f Makefile ] || ! cmp -s localoptions.h .localoptions.built 2>/dev/null; then
  if [ "$TARGET" = host ]; then
    "$SRC/configure" --disable-zlib --disable-pam --disable-lastlog \
      --disable-utmp --disable-utmpx --disable-wtmp --disable-wtmpx --disable-loginfunc \
      --disable-pututline --disable-pututxline --disable-harden CFLAGS="-Os" >configure.log 2>&1
  else
    "$SRC/configure" --host="$HOST" --disable-zlib --disable-pam --disable-lastlog \
      --disable-utmp --disable-utmpx --disable-wtmp --disable-wtmpx --disable-loginfunc \
      --disable-pututline --disable-pututxline --enable-static --disable-harden \
      CC="$B/$TARGET-cc" AR="$B/$TARGET-ar" RANLIB="$B/$TARGET-ranlib" CFLAGS="-Os" LDFLAGS="-s" >configure.log 2>&1
  fi
  make clean >/dev/null 2>&1 || true
fi
if [ "$TARGET" = host ]; then
  make -j"${JOBS:-8}" PROGRAMS="dropbear dropbearkey scp dbclient" MULTI=1 >make.log 2>&1 || { tail -30 make.log; exit 1; }
else
  make -j"${JOBS:-8}" PROGRAMS="dropbear dropbearkey scp dbclient" MULTI=1 STATIC=1 >make.log 2>&1 || { tail -30 make.log; exit 1; }
fi
cp localoptions.h .localoptions.built
cp dropbearmulti "$ROOT/build/bin/$TARGET/dropbearmulti"
chmod 755 "$ROOT/build/bin/$TARGET/dropbearmulti"
ls -la "$ROOT/build/bin/$TARGET/dropbearmulti"
