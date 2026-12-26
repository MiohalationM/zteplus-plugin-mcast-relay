#!/usr/bin/env bash
# Deterministically builds, packs, and dual-verifies the official mcast-relay .rpkg plugin.
# Supports `dev` preview mode or packaging standalone + shared variants into an output directory.
set -euo pipefail
umask 077

export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOTELEMETRY=off
cd "$(dirname "$0")"

root="${ZTEPLUS_ROOT:-$PWD/../../../zteplus}"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

(cd "$root/src/zteplus" && go build -trimpath -buildvcs=false -o "$tmp/rpkg" ./cmd/rpkg)

if [[ ${1:-} == dev ]]; then
  mkdir -p "$tmp/plugin/bin"
  cp manifest.json "$tmp/plugin/"
  cp -R assets "$tmp/plugin/"
  go build -o "$tmp/plugin/bin/preview" ./cmd/mcast-relay
  # The simulated host has a synthetic LAN address. Keep previews loopback-only.
  cat >"$tmp/plugin/bin/run.sh" <<'SH'
#!/bin/sh
export RPKG_LAN_IP=127.0.0.1
exec "$RPKG_PKG_DIR/bin/preview"
SH
  chmod +x "$tmp/plugin/bin/run.sh"
  shift
  "$tmp/rpkg" dev -dir "$tmp/plugin" "$@"
  exit
fi

out="${1:-dist}"
mkdir -p "$out"

ver="$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["version"])' manifest.json)"

sign_key="${RPKG_SIGN_KEY:-${RPKG_KEY:-}}"
pub_key="${RPKG_PUB_KEY:-${RPKG_PUB:-}}"
sign=()
go_verify=()
py_verify=()
if [[ -n "$sign_key" ]]; then
  sign=(-key "$sign_key")
  pub="${pub_key:?provide matching RPKG_PUB_KEY / RPKG_PUB}"
  go_verify=(-pub "$pub")
  py_verify=(--pub "$pub")
fi

package() {
  local name="$1"
  shift
  "$tmp/rpkg" lint -format tar "$@" > "$tmp/lint.json"
  "$tmp/rpkg" pack -format tar "$@" ${sign[@]+"${sign[@]}"} -out "$tmp/packed.rpkg" > "$tmp/packed.json"
  "$tmp/rpkg" verify -in "$tmp/packed.rpkg" ${go_verify[@]+"${go_verify[@]}"} > "$tmp/verified.json"
  cmp "$tmp/packed.json" "$tmp/verified.json"
  python3 -I -B -S "$root/tools/verify_rpkg.py" --in "$tmp/packed.rpkg" ${py_verify[@]+"${py_verify[@]}"} > "$tmp/python.json"
  cp "$tmp/packed.rpkg" "$out/$name.rpkg"
  echo "Go + Python verified: $name.rpkg ($(wc -c < "$out/$name.rpkg" | tr -d ' ') bytes)"
  shasum -a 256 "$out/$name.rpkg"
}

compress() {
  xz -T1 -9e --lzma2=dict=2MiB --check=crc32 -c "$1" > "$1.xz"
}

CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$tmp/mcast-relay" ./cmd/mcast-relay
compress "$tmp/mcast-relay"

assets=(
  -asset "assets/icon.svg=assets/icon.svg"
  -asset "bin/run.sh=scripts/run.sh"
  -asset "README.md=README.md"
  -asset "LICENSE=LICENSE"
)
package "mcast-relay-${ver}-arm64" -manifest manifest.json "${assets[@]}" -asset "bin/mcast-relay.xz=$tmp/mcast-relay.xz"
package "mcast-relay-${ver}-arm64-shared" -manifest manifest.shared.json "${assets[@]}"
