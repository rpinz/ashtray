#!/usr/bin/env bash
set -euo pipefail

: "${VERSION:?VERSION is required}"
arch=$(go env GOARCH)
if [[ "$(go env GOOS)" != linux || ( "$arch" != amd64 && "$arch" != arm64 ) ]]; then
  echo 'Release builds require native Linux amd64 or arm64.' >&2
  exit 1
fi
if [[ ! -s LICENSE ]]; then
  echo 'An authoritative LICENSE file is required for release archives.' >&2
  exit 1
fi

out=${RELEASE_OUTPUT:-dist}
mkdir -p "$out"
out=$(cd "$out" && pwd)
stage=$(mktemp -d)
pid=''
cleanup() {
  if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  rm -rf -- "$stage"
}
trap cleanup EXIT
mkdir -p "$stage/archive/plugins" "$stage/home"
CGO_ENABLED=1 go build -trimpath -buildvcs=false \
  -ldflags "-s -w -X main.version=$VERSION" -o "$stage/archive/ashtray" ./cmd/ashtray
CGO_ENABLED=1 go build -trimpath -buildvcs=false \
  -ldflags '-s -w' -buildmode=plugin -o "$stage/archive/plugins/sample.so" ./examples/go_plugin
test "$("$stage/archive/ashtray" --version)" = "ashtray-go $VERSION"
file "$stage/archive/ashtray" "$stage/archive/plugins/sample.so"
go version > "$stage/archive/GO-VERSION"
printf 'version=%s\nplatform=linux/%s\nCGO_ENABLED=1\n' "$VERSION" "$arch" > "$stage/archive/BUILDINFO"
cp LICENSE "$stage/archive/LICENSE"

cat > "$stage/home/config.yml" <<EOF
ashtray:
  plugin_path: ["$stage/archive/plugins"]
probes:
  - name: external_probe
    type: sample_defaults
    host: example.com
    output: [external_output]
plugins:
  - name: sample_defaults
    type: sample
  - name: external_output
    type: sample
    path: "$stage/home/output.jsonl"
EOF
"$stage/archive/ashtray" --home "$stage/home" start --no-fork >"$stage/log" 2>&1 &
pid=$!
for _ in $(seq 1 100); do
  [[ -s "$stage/home/output.jsonl" ]] && break
  if ! kill -0 "$pid" 2>/dev/null; then cat "$stage/log" >&2; exit 1; fi
  sleep 0.1
done
if [[ ! -s "$stage/home/output.jsonl" ]]; then cat "$stage/log" >&2; exit 1; fi
kill -TERM "$pid"
wait "$pid"
pid=''

epoch=$(git log -1 --format=%ct)
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" \
  --pax-option=delete=atime,delete=ctime \
  -czf "$out/ashtray-$VERSION-linux-$arch.tar.gz" -C "$stage/archive" .
tar -tzf "$out/ashtray-$VERSION-linux-$arch.tar.gz"
