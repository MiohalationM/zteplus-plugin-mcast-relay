#!/bin/sh
set -eu
export GOMEMLIMIT="${GOMEMLIMIT:-22MiB}" GOMAXPROCS="${GOMAXPROCS:-1}"
for box in "${RPKG_DEP_BIN:-}" "${RPKG_SHARED_BOX:-}"; do
  if [ -x "$box" ] && "$box" --has mcast-relay >/dev/null 2>&1; then
    exec "$box" mcast-relay "$@"
  fi
done
if [ -x "${RPKG_BUILTIN_BOX:-}" ] && "$RPKG_BUILTIN_BOX" --applet --has mcast-relay >/dev/null 2>&1; then
  exec "$RPKG_BUILTIN_BOX" --applet mcast-relay "$@"
fi
src="${RPKG_PKG_DIR:?}/bin/mcast-relay.xz"
if [ ! -f "$src" ]; then
  echo "需要含 mcast-relay 的 zteplus-box 2.4.0 或更高版本，或安装独立版" >&2
  exit 1
fi
umask 077
dst="${RPKG_RUNTIME_DIR:?}/mcast-relay"
tmp="$dst.tmp.$$"
trap 'rm -f "$tmp"' EXIT
for tool in xzcat 'xz -dc' 'unxz -c' 'busybox xzcat' '/lxc/lxclower/bin/busybox xzcat'; do
  if $tool "$src" > "$tmp" 2>/dev/null && [ -s "$tmp" ]; then
    chmod 700 "$tmp"
    mv -f "$tmp" "$dst"
    exec "$dst" "$@"
  fi
done
echo "解压失败，请检查临时空间与 xzcat" >&2
exit 1
