#!/usr/bin/env bash
set -euo pipefail
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOTELEMETRY=off
cd "$(dirname "$0")"
root="${ZTEPLUS_ROOT:-$PWD/../../../zteplus}"
tmp="$(mktemp -d /tmp/mcast-check.XXXXXX)"
trap 'rm -rf -- "$tmp"' EXIT
test -z "$(gofmt -l applet cmd)"
go vet ./...
CGO_ENABLED=1 go test -race -count=1 ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go vet ./...
node --check applet/web/app.js
sh -n scripts/run.sh
bash -n pack.sh
python3 -B "$root/tools/multicall_box/build_box.py" --plugins-dir "$PWD/.." --applets mcast-relay --arch host --out "$tmp/box"
"$tmp/box" --has mcast-relay
mkdir -p "$tmp/pkg/bin" "$tmp/run"
go build -o "$tmp/local" ./cmd/mcast-relay
xz -c "$tmp/local" > "$tmp/pkg/bin/mcast-relay.xz"
python3 -I - "$tmp" <<'PY'
import http.client,os,pathlib,socket,subprocess,sys,time
p=pathlib.Path(sys.argv[1])
class Client(http.client.HTTPConnection):
    def connect(self):
        self.sock=socket.socket(socket.AF_UNIX)
        self.sock.settimeout(2)
        self.sock.connect(str(p/"admin.sock"))
for variant in ("box","standalone"):
    env=dict(PATH=os.environ["PATH"],RPKG_DEP_BIN=str(p/variant),RPKG_RUNTIME_DIR=str(p/"run"),
             RPKG_DATA_DIR=str(p),RPKG_PKG_DIR=str(p/"pkg"),RPKG_LAN_IP="127.0.0.1",
             RPKG_ADMIN_SOCKET=str(p/"admin.sock"))
    proc=subprocess.Popen(["sh","scripts/run.sh"],env=env)
    try:
        for _ in range(120):
            if proc.poll() is not None: raise RuntimeError("plugin exited early")
            if (p/"admin.sock").exists():break
            time.sleep(.05)
        client=Client("unix")
        client.request("GET","/health")
        assert client.getresponse().status==204
        client.close()
        assert (p/"run"/"mcast-relay").exists()==(variant=="standalone")
    finally:
        proc.terminate()
        assert proc.wait(timeout=5)==0
    print(variant, "health + SIGTERM OK")
PY
