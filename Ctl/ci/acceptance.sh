#!/usr/bin/env bash
set -Eeuo pipefail

usage() {
  cat <<'EOF'
Usage: Ctl/ci/acceptance.sh [suite/options]

With no suite options, run the native Perl/RRD oracle and
full Go test/vet suites. Suite options are additive:
  --perl                  Run Perl oracles and required stopped-state migration regression
  --native                Run tests/native-oracles.sh and go test/go vet
  --browser               Require Chrome and run browser-backed Go tests
  --container             Test the Go preview image (same as --go-container)
  --go-container          Run only the Go preview container lifecycle checks
  --state-transfer        Exercise backup, restore, rollback, and writer guards
  --require-mvp-tools     Require real fping/dig/curl/rrdtool integration
  --require-mtr-tools     Require real fping/traceroute integration
  --require-qstat         Require REAL_QSTAT (or qstat on PATH)
  --require-irtt          Require REAL_IRTT (or irtt on PATH)
  --require-echoping      Require REAL_ECHOPING and REAL_ECHOPING_RANDOM
  --require-sipsak        Require REAL_SIPSAK (or sipsak on PATH)
  --require-nfsping       Require REAL_NFSPING (or nfsping on PATH)
  --all                   Require every suite and optional integration above

Optional integrations not explicitly required are reported as NOT EXERCISED.
Any requested dependency or test that is missing/skipped is a failure.

Set ASHTRAY_ACCEPTANCE_GO_IMAGE and ASHTRAY_ACCEPTANCE_GO_VERSION together to
test a locally available Go image instead of building the default dev image.
EOF
}

fail() {
  printf 'acceptance: %s\n' "$*" >&2
  exit 1
}

resolve_executable() {
  local value=$1 resolved
  if [[ -x "$value" && ! -d "$value" ]]; then
    case "$value" in
      /*) printf '%s\n' "$value" ;;
      *) printf '%s/%s\n' "$PWD" "$value" ;;
    esac
    return
  fi
  resolved=$(command -v -- "$value") || fail "required executable not found: $value"
  [[ -x "$resolved" && ! -d "$resolved" ]] || fail "not an executable: $resolved"
  case "$resolved" in
    /*) printf '%s\n' "$resolved" ;;
    *) printf '%s/%s\n' "$PWD" "$resolved" ;;
  esac
}

need_command() {
  command -v -- "$1" >/dev/null 2>&1 || fail "required command not found: $1"
}

need_file() {
  [[ -f "$1" ]] || fail "required retained-contract fixture is missing: $1"
}

need_perl_module_dir() {
  local module=$1 file=$2
  local module_file
  module_file=$("$PERL" "-M$module" -e "print \$INC{\$ARGV[0]}" "$file" 2>/dev/null) ||
    fail "required Perl module is unavailable: $module"
  [[ -n "$module_file" && -f "$module_file" ]] ||
    fail "required Perl module path is invalid: $module"
  dirname -- "$module_file"
}

check_fixtures() {
  local fixture
  for fixture in \
    examples/go_mvp/smokeping.conf \
    SmokePing/etc/config.dist.in \
    SmokePing/lib/Smokeping.pm \
    SmokePing/t/00-load-core.t \
    SmokePing/t/04-config-parse.t; do
    need_file "$ROOT/$fixture"
  done
}

print_not_exercised() {
  local name=$1 flag=$2
  printf 'NOT EXERCISED: %s (pass %s to require it)\n' "$name" "$flag"
}

cleanup() {
  if [[ -n "$GO_CONTAINER" ]]; then
    docker stop --signal SIGKILL --time 0 "$GO_CONTAINER" >/dev/null 2>&1 || true
    docker rm "$GO_CONTAINER" >/dev/null 2>&1 || true
  fi
  if [[ -n "$GO_IMAGE" ]] && command -v docker >/dev/null 2>&1; then
    docker image rm "$GO_IMAGE" >/dev/null 2>&1 || true
  fi
  if [[ -n "$GO_VOLUME" && -d "$GO_VOLUME" ]]; then
    rm -rf -- "$GO_VOLUME"
  fi
  if [[ "$WORKSPACE_CREATED" == 1 && -n "$WORKSPACE" && -d "$WORKSPACE" ]]; then
    rm -rf -- "$WORKSPACE"
  fi
}

run_native_oracles() {
  local logfile="$WORKSPACE/native-oracles.log"
  need_file "$ROOT/tests/native-oracles.sh"
  [[ -x "$ROOT/tests/native-oracles.sh" ]] ||
    fail 'native oracle runner is not executable'
  printf '\n== Required Perl/native oracles ==\n'
  if "$ROOT/tests/native-oracles.sh" > "$logfile" 2>&1; then
    grep -E '^(Perl=|RRDtool |/[^ ]*/fping:)' "$logfile" || true
    printf 'Native oracle selection passed with its strict skip checks.\n'
  else
    local failed_test
    local -a failed_tests=()
    mapfile -t failed_tests < <(
      sed -nE 's/.*"Action":"(fail|skip)".*"Test":"([^"]+)".*/\2/p' "$logfile" | sort -u
    )
    if ((${#failed_tests[@]})); then
      for failed_test in "${failed_tests[@]}"; do
        printf 'Native oracle failure details: %s\n' "$failed_test"
        grep -F "\"Test\":\"$failed_test\"" "$logfile" | tail -n 8
      done
    else
      tail -n 20 "$logfile"
    fi
    fail 'native Perl/RRD oracle runner failed'
  fi

  if ! grep -q '"Action":"pass".*"Test":"TestSmokePingStoppedStateMigration"' "$logfile"; then
    fail 'native oracle runner did not report the required stopped-state migration regression as passed'
  fi
  printf 'Stopped-state migration state-transfer regression passed.\n'
}

run_state_transfer_check() {
  local source="$WORKSPACE/state-fixture"
  local archive="$WORKSPACE/state-fixture.tar.gz"
  local destination="$WORKSPACE/restored-state"
  local rollback archive_mode checksum_mode state_mode journal_mode name checkpoint

  printf '\n== Backup/restore rehearsal tooling ==\n'
  need_file "$ROOT/Ctl/maintenance/state-transfer.sh"
  [[ -x "$ROOT/Ctl/maintenance/state-transfer.sh" ]] ||
    fail 'state transfer helper is not executable'
  mkdir -p "$source/data" "$source/ashtray-smokeping-alerts" \
    "$source/ashtray-local-maintenance/ashtray-smokeping-alerts" \
    "$source/ashtray-sender-maintenance" "$source/ashtray-receiver-maintenance"
  printf 'rrd fixture\n' > "$source/data/example.rrd"
  printf 'whisper fixture\n' > "$source/example.wsp"
  printf 'timestamp,raw\n' > "$source/rawlog.csv"
  printf 'journal fixture\n' > "$source/ashtray-smokeping-master-agent.journal"
  printf 'spool fixture\n' > "$source/ashtray-smokeping-slave.spool"
  chmod 0644 "$source/ashtray-smokeping-slave.spool"
  printf 'alert fixture\n' > "$source/ashtray-smokeping-alerts/state.json"
  chmod 0600 "$source/ashtray-smokeping-alerts/state.json"
  for checkpoint in \
    ashtray-local-maintenance/ashtray-smokeping-alerts/state.json \
    ashtray-sender-maintenance/sender.json \
    ashtray-receiver-maintenance/receiver.json; do
    printf 'maintenance fixture\n' > "$source/$checkpoint"
    printf 'lock fixture\n' > "$source/$checkpoint.lock"
    chmod 0644 "$source/$checkpoint" "$source/$checkpoint.lock"
  done
  chmod 0755 "$source/ashtray-local-maintenance" \
    "$source/ashtray-local-maintenance/ashtray-smokeping-alerts" \
    "$source/ashtray-sender-maintenance" "$source/ashtray-receiver-maintenance"
  ln -s data/example.rrd "$source/latest.rrd"
  mkdir "$destination"
  printf 'pre-existing state\n' > "$destination/old"

  ASHTRAY_STOPPED=1 "$ROOT/Ctl/maintenance/state-transfer.sh" \
    backup "$source" "$archive"
  archive_mode=$(stat -c '%a' "$archive")
  checksum_mode=$(stat -c '%a' "$archive.sha256")
  (( archive_mode % 100 == 0 )) || fail 'backup archive is accessible to group or other users'
  (( checksum_mode % 100 == 0 )) || fail 'backup checksum is accessible to group or other users'
  ASHTRAY_STOPPED=1 "$ROOT/Ctl/maintenance/state-transfer.sh" \
    restore "$archive" "$destination"
  [[ -f "$destination/data/example.rrd" && -f "$destination/example.wsp" &&
    -f "$destination/rawlog.csv" && -f "$destination/ashtray-smokeping-master-agent.journal" &&
    -f "$destination/ashtray-smokeping-slave.spool" &&
    -f "$destination/ashtray-smokeping-alerts/state.json" && -L "$destination/latest.rrd" ]] ||
    fail 'restored state is incomplete'
  state_mode=$(stat -c '%a' "$destination/ashtray-smokeping-alerts/state.json")
  journal_mode=$(stat -c '%a' "$destination/ashtray-smokeping-master-agent.journal")
  (( state_mode % 100 == 0 )) || fail 'restored alert state is accessible to group or other users'
  (( journal_mode % 100 == 0 )) || fail 'restored receiver journal is accessible to group or other users'
  cmp -s "$source/ashtray-smokeping-slave.spool" "$destination/ashtray-smokeping-slave.spool" ||
    fail 'restored sender spool differs'
  state_mode=$(stat -c '%a' "$destination/ashtray-smokeping-slave.spool")
  (( state_mode % 100 == 0 )) || fail 'restored sender spool is accessible to group or other users'
  for checkpoint in \
    ashtray-local-maintenance/ashtray-smokeping-alerts/state.json \
    ashtray-sender-maintenance/sender.json \
    ashtray-receiver-maintenance/receiver.json; do
    for name in "$checkpoint" "$checkpoint.lock"; do
      [[ -f "$destination/$name" ]] || fail "restored maintenance state is missing: $name"
      cmp -s "$source/$name" "$destination/$name" || fail "restored maintenance state differs: $name"
      state_mode=$(stat -c '%a' "$destination/$name")
      (( state_mode % 100 == 0 )) || fail "restored maintenance state is not owner-private: $name"
    done
  done
  for name in ashtray-local-maintenance ashtray-local-maintenance/ashtray-smokeping-alerts \
    ashtray-sender-maintenance ashtray-receiver-maintenance; do
    state_mode=$(stat -c '%a' "$destination/$name")
    (( state_mode % 100 == 0 )) || fail "restored maintenance directory is not owner-private: $name"
  done
  rollback=$(find "$WORKSPACE" -maxdepth 1 -type d -name 'restored-state.rollback.*' -print -quit)
  [[ -n "$rollback" && -f "$rollback/old" ]] ||
    fail 'restore did not retain the previous destination for rollback'

  ASHTRAY_STOPPED=1 "$ROOT/Ctl/maintenance/state-transfer.sh" \
    rehearse "$source" "$WORKSPACE/rehearsal"
  [[ -f "$WORKSPACE/rehearsal/restored/data/example.rrd" ]] ||
    fail 'state rehearsal did not create its isolated restored copy'

  printf '%s\n' "$BASHPID" > "$source/ashtray-go.pid"
  if ASHTRAY_STOPPED=1 "$ROOT/Ctl/maintenance/state-transfer.sh" \
    backup "$source" "$WORKSPACE/active-writer.tar.gz" \
    > "$WORKSPACE/pid-guard.log" 2>&1; then
    fail 'state backup did not reject a live writer PID'
  fi
  grep -q 'is still running' "$WORKSPACE/pid-guard.log" ||
    fail 'state backup failed without explaining the live writer guard'
  printf 'Backup, checksum, rollback, rehearsal, owner-only archive, and active-writer checks passed.\n'
}

reject_required_skips() {
  local logfile=$1 pattern=$2 label=$3
  if grep -E -- "--- SKIP: (${pattern})( |$)" "$logfile"; then
    fail "required $label acceptance test skipped"
  fi
}

run_go_tests() {
  local logfile="$WORKSPACE/go-test.log"
  printf '\n== Full Go test suite (race detector) ==\n'
  set +e
  GO_TEST_VERBOSE=1 "$ROOT/Ctl/ci/test-go.sh" 2>&1 | tee "$logfile"
  local status=${PIPESTATUS[0]}
  set -e
  if [[ "$status" -ne 0 ]]; then
    fail "Go tests failed with status $status"
  fi

  if [[ "$REQUIRE_BROWSER" == 1 ]]; then
    reject_required_skips "$logfile" \
      'TestBrowserSmokeRefresh|TestBrowserComparisonSharedScale|TestBrowserOverviewPreservesHistoryAcrossRefresh|TestBrowserHistoryNavigationAndKeyboardInspection|TestBrowserLayoutRefresh|TestBrowserSmokeAxesAndComparisonScale|TestBrowserGenericAxesAlign|TestBrowserTargetSearch' browser
  fi
  [[ "$REQUIRE_MVP" != 1 ]] || reject_required_skips "$logfile" 'TestMVPMixedProbesRealTools' 'MVP tools'
  [[ "$REQUIRE_MTR" != 1 ]] || reject_required_skips "$logfile" 'TestMTRRealTools' 'MTR tools'
  [[ "$REQUIRE_QSTAT" != 1 ]] || reject_required_skips "$logfile" 'TestRealQstatProbe' qstat
  [[ "$REQUIRE_IRTT" != 1 ]] || reject_required_skips "$logfile" 'TestRealIRTT' irtt
  [[ "$REQUIRE_ECHOPING" != 1 ]] || reject_required_skips "$logfile" 'TestRealEchoPingHTTP|TestRealEchoPingPlugin' echoping
  [[ "$REQUIRE_SIPSAK" != 1 ]] || reject_required_skips "$logfile" 'TestRealSipSak' sipsak
  [[ "$REQUIRE_NFSPING" != 1 ]] || reject_required_skips "$logfile" 'TestRealNFSping' nfsping
  printf '\n== Go vet ==\n'
  go vet ./...
}

run_go_container() {
  local volume="$ROOT/.acceptance-container-data-${UID}-${BASHPID}"
  local config="$WORKSPACE/container-smokeping.conf"
  local address ready container_uid rrd_host rrd_relative rrd_container_path image version
  local -a limits=()

  printf '\n== Go preview container ==\n'
  "$ROOT/Ctl/ci/verify-systemd-unit.sh"
  cat > "$config" <<'EOF'
*** General ***
datadir = /ashtray/data
*** Database ***
step = 10
pings = 5
AVERAGE 0.5 1 8640
*** Probes ***
+ FPing
binary = /usr/bin/fping
process_timeout = 30
*** Targets ***
+ loopback
probe = FPing
host = 127.0.0.1
EOF
  if [[ -n "${ASHTRAY_ACCEPTANCE_GO_IMAGE:-}" ]]; then
    [[ -n "${ASHTRAY_ACCEPTANCE_GO_VERSION:-}" ]] ||
      fail 'ASHTRAY_ACCEPTANCE_GO_VERSION is required with ASHTRAY_ACCEPTANCE_GO_IMAGE'
    image=$(docker image inspect --format '{{.Id}}' "$ASHTRAY_ACCEPTANCE_GO_IMAGE") ||
      fail 'supplied Go image is not available locally'
    version=$ASHTRAY_ACCEPTANCE_GO_VERSION
    limits=(--cpus=0.5 --memory=256m --pids-limit=64 --tmpfs '/tmp:rw,exec,nosuid,size=64m')
  else
    [[ -z "${ASHTRAY_ACCEPTANCE_GO_VERSION:-}" ]] ||
      fail 'ASHTRAY_ACCEPTANCE_GO_IMAGE is required with ASHTRAY_ACCEPTANCE_GO_VERSION'
    GO_IMAGE="ashtray-go-acceptance:local-${BASHPID}"
    docker build -f Dockerfile -t "$GO_IMAGE" .
    image=$GO_IMAGE
    version=dev
  fi
  printf 'Go preview image: %s\n' "$(docker image inspect --format '{{.Id}}' "$image")"
  test "$(docker run --rm --pull=never --network none "${limits[@]}" "$image" --version)" = "ashtray-go $version" ||
    fail 'preview image did not report its expected version'
  docker run --rm --pull=never --network none "${limits[@]}" "$image" --smokeping-config /opt/ashtray/smokeping.conf --check ||
    fail 'preview image rejected its bundled native configuration'
  container_uid=$(docker run --rm --pull=never --network none "${limits[@]}" --entrypoint /bin/sh "$image" -c 'id -u')
  [[ "$container_uid" == 1000 ]] || fail "preview container runs as UID $container_uid, expected 1000"

  [[ ! -e "$volume" && ! -L "$volume" ]] || fail "container volume already exists: $volume"
  GO_VOLUME="$volume"
  mkdir -m 0711 -- "$volume"
  chmod 0711 -- "$volume"
  if [[ "$(stat -c %u -- "$volume")" != 1000 ]]; then
    if [[ "$(id -u)" == 0 ]]; then
      chown 1000:1000 "$volume"
    elif command -v sudo >/dev/null 2>&1; then
      sudo chown 1000:1000 "$volume" || fail 'cannot assign the preview volume to UID/GID 1000'
    else
      fail 'container acceptance requires permission to chown its data volume to UID/GID 1000'
    fi
  fi
  docker run --rm --pull=never --network none "${limits[@]}" --mount "type=bind,src=$volume,dst=/ashtray/data" \
    --entrypoint /bin/sh "$image" \
    -c 'umask 077; test "$(id -u)" = 1000 && test -w /ashtray/data && touch /ashtray/data/.write-check'
  [[ -f "$volume/.write-check" ]] || fail 'container could not persist its volume write'

  GO_CONTAINER="ashtray-go-accept-${BASHPID}"
  docker run -d --pull=never "${limits[@]}" --name "$GO_CONTAINER" -p 127.0.0.1::7021 \
    --mount "type=bind,src=$volume,dst=/ashtray/data" \
    --mount "type=bind,src=$config,dst=/opt/ashtray/smokeping.conf,readonly" \
    --entrypoint /bin/sh "$image" -c \
    'umask 077; if [ ! -e /ashtray/ashtray-go.pid ]; then printf "1\n" > /ashtray/ashtray-go.pid; fi; exec ashtray --smokeping-config /opt/ashtray/smokeping.conf --filter "/loopback$" --dashboard-listen 0.0.0.0:7021 start --no-fork' >/dev/null
  address=$(docker port "$GO_CONTAINER" 7021/tcp | head -n 1)
  ready=0
  for _ in $(seq 1 30); do
    if curl -fsS -o /dev/null "http://$address/healthz" 2>/dev/null; then
      ready=1
      break
    fi
    sleep 1
  done
  if [[ "$ready" != 1 ]]; then
    docker logs "$GO_CONTAINER"
    fail 'Go preview dashboard did not become ready'
  fi
  healthy=0
  for _ in $(seq 1 45); do
    if [[ "$(docker inspect "$GO_CONTAINER" --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}')" == healthy ]]; then
      healthy=1
      break
    fi
    sleep 1
  done
  [[ "$healthy" == 1 ]] || fail 'Go preview Docker health check did not become healthy'
  local has_rrd=0
  for _ in $(seq 1 30); do
    if find "$volume" -type f -name '*.rrd' -print -quit | grep -q .; then
      has_rrd=1
      break
    fi
    sleep 1
  done
  [[ "$has_rrd" == 1 ]] || fail 'preview did not persist an RRD to the mounted volume'
  rrd_host=$(find "$volume" -type f -name '*.rrd' -print -quit)
  rrd_relative=${rrd_host#"$volume"/}
  rrd_container_path="/ashtray/data/$rrd_relative"
  docker exec "$GO_CONTAINER" rrdtool lastupdate "$rrd_container_path" >/dev/null ||
    fail 'preview wrote an unreadable RRD to the mounted volume'
  docker stop --signal SIGKILL --time 0 "$GO_CONTAINER" >/dev/null
  docker start "$GO_CONTAINER" >/dev/null
  address=$(docker port "$GO_CONTAINER" 7021/tcp | head -n 1)
  ready=0
  for _ in $(seq 1 30); do
    if curl -fsS -o /dev/null "http://$address/healthz" 2>/dev/null; then
      ready=1
      break
    fi
    sleep 1
  done
  if [[ "$ready" != 1 ]]; then
    docker logs "$GO_CONTAINER" >&2
    docker inspect "$GO_CONTAINER" --format 'status={{.State.Status}} exit={{.State.ExitCode}} error={{.State.Error}}' >&2
    docker port "$GO_CONTAINER" >&2
    fail 'Go preview did not recover after an unclean stop'
  fi
  find "$volume" -type f -name '*.rrd' -print -quit | grep -q . ||
    fail 'Go preview recovery lost its RRD data'
  docker exec "$GO_CONTAINER" rrdtool lastupdate "$rrd_container_path" >/dev/null ||
    fail 'Go preview recovery left its RRD unreadable'
  for _ in $(seq 1 5); do
    curl -fsS -o /dev/null "http://$address/healthz" ||
      fail 'Go preview failed its bounded post-recovery soak'
    sleep 1
  done
  docker stop --time 15 "$GO_CONTAINER" >/dev/null
  [[ "$(docker inspect "$GO_CONTAINER" --format '{{.State.ExitCode}}')" == 0 ]] ||
    fail 'Go preview did not exit cleanly on graceful stop'
  docker start "$GO_CONTAINER" >/dev/null
  address=$(docker port "$GO_CONTAINER" 7021/tcp | head -n 1)
  ready=0
  for _ in $(seq 1 30); do
    if curl -fsS -o /dev/null "http://$address/healthz" 2>/dev/null; then
      ready=1
      break
    fi
    sleep 1
  done
  if [[ "$ready" != 1 ]]; then
    docker logs "$GO_CONTAINER" >&2
    docker inspect "$GO_CONTAINER" --format 'status={{.State.Status}} exit={{.State.ExitCode}} error={{.State.Error}}' >&2
    docker port "$GO_CONTAINER" >&2
    fail 'Go preview did not recover from the same data volume'
  fi
  docker stop --time 15 "$GO_CONTAINER" >/dev/null
  [[ "$(docker inspect "$GO_CONTAINER" --format '{{.State.ExitCode}}')" == 0 ]] ||
    fail 'Go preview recovery process did not exit cleanly'
  docker rm "$GO_CONTAINER" >/dev/null
  GO_CONTAINER=""
}

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$ROOT"
WORKSPACE=""
WORKSPACE_CREATED=0
GO_CONTAINER=""
GO_IMAGE=""
GO_VOLUME=""
REQUIRE_BROWSER=0
REQUIRE_MVP=0
REQUIRE_MTR=0
REQUIRE_QSTAT=0
REQUIRE_IRTT=0
REQUIRE_ECHOPING=0
REQUIRE_SIPSAK=0
REQUIRE_NFSPING=0
RUN_ORACLES=0
RUN_GO=0
RUN_BROWSER=0
RUN_CONTAINER=0
RUN_GO_CONTAINER=0
RUN_STATE_TRANSFER=0
SELECTED_SUITE=0
parse_args() {
  local arg
  for arg in "$@"; do
    case "$arg" in
      --perl) RUN_ORACLES=1; SELECTED_SUITE=1 ;;
      --native) RUN_ORACLES=1; RUN_GO=1; SELECTED_SUITE=1 ;;
      --browser) RUN_GO=1; RUN_BROWSER=1; REQUIRE_BROWSER=1; SELECTED_SUITE=1 ;;
      --container) RUN_CONTAINER=1; SELECTED_SUITE=1 ;;
      --go-container) RUN_GO_CONTAINER=1; SELECTED_SUITE=1 ;;
      --state-transfer) RUN_STATE_TRANSFER=1; SELECTED_SUITE=1 ;;
      --require-mvp-tools) RUN_GO=1; RUN_ORACLES=1; REQUIRE_MVP=1; SELECTED_SUITE=1 ;;
      --require-mtr-tools) RUN_GO=1; RUN_ORACLES=1; REQUIRE_MTR=1; SELECTED_SUITE=1 ;;
      --require-qstat) RUN_GO=1; RUN_ORACLES=1; REQUIRE_QSTAT=1; SELECTED_SUITE=1 ;;
      --require-irtt) RUN_GO=1; RUN_ORACLES=1; REQUIRE_IRTT=1; SELECTED_SUITE=1 ;;
      --require-echoping) RUN_GO=1; RUN_ORACLES=1; REQUIRE_ECHOPING=1; SELECTED_SUITE=1 ;;
      --require-sipsak) RUN_GO=1; RUN_ORACLES=1; REQUIRE_SIPSAK=1; SELECTED_SUITE=1 ;;
      --require-nfsping) RUN_GO=1; RUN_ORACLES=1; REQUIRE_NFSPING=1; SELECTED_SUITE=1 ;;
      --all)
        RUN_ORACLES=1; RUN_GO=1; RUN_BROWSER=1; RUN_CONTAINER=1
        RUN_STATE_TRANSFER=1
        REQUIRE_BROWSER=1; REQUIRE_MVP=1; REQUIRE_MTR=1; REQUIRE_QSTAT=1
        REQUIRE_IRTT=1; REQUIRE_ECHOPING=1; REQUIRE_SIPSAK=1; REQUIRE_NFSPING=1
        SELECTED_SUITE=1
        ;;
      -h|--help) usage; exit 0 ;;
      *) usage >&2; fail "unknown option: $arg" ;;
    esac
  done
  if [[ "$SELECTED_SUITE" == 0 ]]; then
    RUN_ORACLES=1
    RUN_GO=1
    RUN_STATE_TRANSFER=1
  fi
  [[ "$RUN_BROWSER" != 1 ]] || RUN_GO=1
}

preflight_oracles() {
  local command_name
  for command_name in go gcc perl prove fping rrdtool; do
    need_command "$command_name"
  done
  REAL_FPING=$(resolve_executable "${REAL_FPING:-fping}")
  REAL_RRDTOOL=$(resolve_executable "${REAL_RRDTOOL:-rrdtool}")
  TRACEROUTE=$(resolve_executable "${TRACEROUTE:-traceroute}")
  PERL=${PERL:-perl}
  PERL=$(resolve_executable "$PERL")
  PERLRRD_PERL=$(resolve_executable "${PERLRRD_PERL:-$PERL}")
  PATH="$(dirname -- "$PERL"):$PATH"
  export PATH
  if [[ -n "${RRDS_PERL_LIB:-}" ]]; then
    [[ -d "$RRDS_PERL_LIB" ]] || fail "invalid RRDS_PERL_LIB: $RRDS_PERL_LIB"
    export PERL5LIB="$RRDS_PERL_LIB${PERL5LIB:+:$PERL5LIB}"
  fi
  if [[ -n "${RRDTOOL_LIB_DIR:-}" ]]; then
    [[ -d "$RRDTOOL_LIB_DIR" ]] || fail "invalid RRDTOOL_LIB_DIR: $RRDTOOL_LIB_DIR"
    export LD_LIBRARY_PATH="$RRDTOOL_LIB_DIR${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
  fi
  export REAL_FPING REAL_RRDTOOL TRACEROUTE PERL PERLRRD_PERL
  if [[ -z "${PERL_GRAMMAR_LIB:-}" ]]; then
    PERL_GRAMMAR_LIB=$(need_perl_module_dir Config::Grammar Config/Grammar.pm) ||
      fail 'Config::Grammar is required by native acceptance'
  fi
  if [[ -z "${PERL_HMAC_LIB:-}" ]]; then
    PERL_HMAC_LIB=$(need_perl_module_dir Digest::HMAC_MD5 Digest/HMAC_MD5.pm) ||
      fail 'Digest::HMAC_MD5 is required by native acceptance'
  fi
  if [[ -z "${PERL_DNS_LIB:-}" ]]; then
    PERL_DNS_LIB=$(need_perl_module_dir Net::DNS Net/DNS.pm) ||
      fail 'Net::DNS is required by native acceptance'
  fi
  if [[ -z "${PERL_IRTT_LIB:-}" ]]; then
    PERL_IRTT_LIB=$(need_perl_module_dir Path::Tiny Path/Tiny.pm) ||
      fail 'Path::Tiny is required by native acceptance'
  fi
  if [[ -z "${PERL_CGI_LIB:-}" ]]; then
    PERL_CGI_LIB=$(need_perl_module_dir CGI CGI.pm) ||
      fail 'CGI.pm is required by native acceptance'
  fi
  if [[ -z "${RRDS_PERL_LIB:-}" ]]; then
    RRDS_PERL_LIB=$(need_perl_module_dir RRDs RRDs.pm) ||
      fail 'RRDs is required by native acceptance'
  fi
  if [[ -z "${RRDTOOL_LIB_DIR:-}" ]]; then
    local rrd_library
    command -v ldconfig >/dev/null 2>&1 ||
      fail 'set RRDTOOL_LIB_DIR to the RRDtool library directory'
    rrd_library=$(ldconfig -p | awk '$1 ~ /^librrd[.]so/ && !found {print $NF; found=1}')
    [[ -n "$rrd_library" ]] || fail 'set RRDTOOL_LIB_DIR to the RRDtool library directory'
    RRDTOOL_LIB_DIR=$(dirname -- "$rrd_library")
  fi
  [[ -d "$PERL_GRAMMAR_LIB" ]] || fail "invalid PERL_GRAMMAR_LIB: $PERL_GRAMMAR_LIB"
  [[ -d "$PERL_HMAC_LIB" ]] || fail "invalid PERL_HMAC_LIB: $PERL_HMAC_LIB"
  [[ -d "$PERL_DNS_LIB" ]] || fail "invalid PERL_DNS_LIB: $PERL_DNS_LIB"
  [[ -d "$PERL_IRTT_LIB" ]] || fail "invalid PERL_IRTT_LIB: $PERL_IRTT_LIB"
  [[ -d "$PERL_CGI_LIB" ]] || fail "invalid PERL_CGI_LIB: $PERL_CGI_LIB"
  export PERL_GRAMMAR_LIB PERL_HMAC_LIB PERL_DNS_LIB PERL_IRTT_LIB PERL_CGI_LIB RRDS_PERL_LIB RRDTOOL_LIB_DIR
  export PERL5LIB="$PERL_GRAMMAR_LIB:$PERL_HMAC_LIB:$PERL_DNS_LIB:$PERL_IRTT_LIB:$PERL_CGI_LIB${RRDS_PERL_LIB:+:$RRDS_PERL_LIB}${PERL5LIB:+:$PERL5LIB}"
  "$PERL" -MConfig::Grammar -MDigest::HMAC_MD5 -MNet::DNS -MPath::Tiny -MCGI -MRRDs -e 1 \
    >/dev/null 2>&1 || fail 'required Config::Grammar, Digest::HMAC_MD5, Net::DNS, Path::Tiny, CGI, or RRDs Perl module is unavailable'
}

preflight_native() {
  local command_name
  preflight_oracles
  for command_name in python3 dig curl ssh-keyscan; do
    need_command "$command_name"
  done
  PYTHON=$(resolve_executable "${PYTHON:-python3}")
  export PYTHON
  PYZMQ_PYTHON=$(resolve_executable "${PYZMQ_PYTHON:-$PYTHON}")
  PYWHISPER_PYTHON=$(resolve_executable "${PYWHISPER_PYTHON:-$PYTHON}")
  PYPID_PYTHON=$(resolve_executable "${PYPID_PYTHON:-$PYTHON}")
  PYRRD_PYTHON=$(resolve_executable "${PYRRD_PYTHON:-$PYTHON}")
  export PYZMQ_PYTHON PYWHISPER_PYTHON PYPID_PYTHON PYRRD_PYTHON
  "$PYZMQ_PYTHON" -c 'import zmq' >/dev/null 2>&1 || fail 'pyzmq is missing from PYZMQ_PYTHON'
  "$PYWHISPER_PYTHON" -c 'import whisper' >/dev/null 2>&1 || fail 'whisper is missing from PYWHISPER_PYTHON'
  "$PYPID_PYTHON" -c 'import pid' >/dev/null 2>&1 || fail 'pid is missing from PYPID_PYTHON'
  "$PYRRD_PYTHON" -c 'import rrdtool' >/dev/null 2>&1 || fail 'rrdtool is missing from PYRRD_PYTHON'
  if [[ -n "${RRDTOOL_LIB_DIR:-}" ]]; then
    export RRDTOOL_LIB_DIR
  fi
}

require_optional_tools() {
  if [[ "$REQUIRE_BROWSER" == 1 ]]; then
    CHROME_BIN=$(resolve_executable "${CHROME_BIN:-google-chrome}")
    export CHROME_BIN
  fi
  if [[ "$REQUIRE_MVP" == 1 ]]; then export REAL_MVP_TOOLS=1; fi
  if [[ "$REQUIRE_MTR" == 1 ]]; then export REAL_MTR_TOOLS=1; fi
  if [[ "$REQUIRE_QSTAT" == 1 ]]; then REAL_QSTAT=$(resolve_executable "${REAL_QSTAT:-qstat}"); export REAL_QSTAT; fi
  if [[ "$REQUIRE_IRTT" == 1 ]]; then REAL_IRTT=$(resolve_executable "${REAL_IRTT:-irtt}"); export REAL_IRTT; fi
  if [[ "$REQUIRE_ECHOPING" == 1 ]]; then
    [[ -n "${REAL_ECHOPING:-}" && -x "$REAL_ECHOPING" ]] ||
      fail '--require-echoping needs executable REAL_ECHOPING and REAL_ECHOPING_RANDOM paths'
    [[ -n "${REAL_ECHOPING_RANDOM:-}" && -f "$REAL_ECHOPING_RANDOM.so" && -r "$REAL_ECHOPING_RANDOM.so" ]] ||
      fail '--require-echoping needs REAL_ECHOPING_RANDOM as a readable module basename (without .so)'
    export REAL_ECHOPING REAL_ECHOPING_RANDOM
  fi
  if [[ "$REQUIRE_SIPSAK" == 1 ]]; then REAL_SIPSAK=$(resolve_executable "${REAL_SIPSAK:-sipsak}"); export REAL_SIPSAK; fi
  if [[ "$REQUIRE_NFSPING" == 1 ]]; then REAL_NFSPING=$(resolve_executable "${REAL_NFSPING:-nfsping}"); export REAL_NFSPING; fi
}

main() {
  parse_args "$@"
  if [[ "$RUN_ORACLES" == 1 ]]; then
    check_fixtures
  fi
  if [[ "$RUN_ORACLES" == 1 && "$RUN_GO" == 1 ]]; then
    preflight_native
  elif [[ "$RUN_ORACLES" == 1 ]]; then
    preflight_oracles
  elif [[ "$RUN_GO" == 1 ]]; then
    need_command go
    need_command gcc
  fi
  if [[ "$RUN_GO" == 1 ]]; then
    require_optional_tools
  fi
  if [[ "$RUN_CONTAINER" == 1 || "$RUN_GO_CONTAINER" == 1 ]]; then
    need_command docker
    need_command curl
    need_command find
    need_command grep
    need_command seq
    docker info >/dev/null 2>&1 || fail 'Docker daemon is unavailable'
  fi

  WORKSPACE=$(mktemp -d "${TMPDIR:-/tmp}/ashtray-acceptance-${UID}.XXXXXXXX") ||
    fail 'cannot create a private acceptance workspace'
  WORKSPACE_CREATED=1
  trap cleanup EXIT
  chmod 0700 -- "$WORKSPACE"
  export TMPDIR="$WORKSPACE"

  if [[ "$RUN_STATE_TRANSFER" == 1 ]]; then run_state_transfer_check; fi
  if [[ "$RUN_ORACLES" == 1 ]]; then run_native_oracles; fi
  if [[ "$RUN_GO" == 1 ]]; then run_go_tests; fi
  if [[ "$RUN_CONTAINER" == 1 ]]; then
    run_go_container
  elif [[ "$RUN_GO_CONTAINER" == 1 ]]; then
    run_go_container
  fi

  [[ "$RUN_BROWSER" == 1 ]] || print_not_exercised browser --browser
  [[ "$RUN_CONTAINER" == 1 || "$RUN_GO_CONTAINER" == 1 ]] ||
    print_not_exercised container --container
  [[ "$REQUIRE_MVP" == 1 ]] || print_not_exercised 'mixed real fping/dig/curl/RRD' --require-mvp-tools
  [[ "$REQUIRE_MTR" == 1 ]] || print_not_exercised 'real fping/traceroute MTR' --require-mtr-tools
  [[ "$REQUIRE_QSTAT" == 1 ]] || print_not_exercised qstat --require-qstat
  [[ "$REQUIRE_IRTT" == 1 ]] || print_not_exercised irtt --require-irtt
  [[ "$REQUIRE_ECHOPING" == 1 ]] || print_not_exercised echoping --require-echoping
  [[ "$REQUIRE_SIPSAK" == 1 ]] || print_not_exercised sipsak --require-sipsak
  [[ "$REQUIRE_NFSPING" == 1 ]] || print_not_exercised nfsping --require-nfsping
  printf '\nRequested acceptance checks passed. This does not establish full parity or cutover readiness.\n'
}

main "$@"
