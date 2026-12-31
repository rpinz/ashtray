#!/usr/bin/env bash
set -euo pipefail

soak=0
timeout=90s
if [[ "${1:-}" == "--soak" && "$#" -eq 1 ]]; then
    soak=1
    timeout=420s
elif [[ "$#" -ne 0 ]]; then
    echo "usage: $0 [--soak]" >&2
    exit 2
fi

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
image="${ASHTRAY_CAPACITY_IMAGE:-ashtray-go:latest}"
docker image inspect "$image" >/dev/null
tmp="$(mktemp -d)"
binary="$tmp/isolated-app.test"
trap 'rm -f -- "$binary"; rmdir -- "$tmp"' EXIT

cd -- "$root"
CGO_ENABLED=0 go test -c -o "$binary" ./internal/app
docker run --rm --pull=never --network none --cpus=0.5 --memory=256m --pids-limit=64 \
    --cap-drop=ALL --cap-add=NET_RAW --security-opt=no-new-privileges --user 0:0 --read-only \
    --tmpfs /tmp:rw,exec,nosuid,size=64m \
    --mount "type=bind,src=$binary,dst=/tmp/isolated-app.test,readonly" \
    -e ASHTRAY_ISOLATED_SOAK=1 -e "ASHTRAY_ISOLATED_LONG_SOAK=$soak" -e REAL_FPING=/usr/bin/fping -e REAL_RRDTOOL=/usr/bin/rrdtool \
    --entrypoint /tmp/isolated-app.test "$image" \
    -test.run '^TestIsolatedSmoke(Capacity|SenderCapacity)$' -test.v "-test.timeout=$timeout"
