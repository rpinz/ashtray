#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

usage() {
  cat <<'EOF'
Usage (after stopping every writer and setting ASHTRAY_STOPPED=1):
  state-transfer.sh backup ROOT ARCHIVE.tar.gz
  state-transfer.sh restore ARCHIVE.tar.gz DESTINATION
  state-transfer.sh rehearse ROOT NEW_WORK_DIRECTORY

Each backup includes a SHA-256 sidecar. Restore verifies it, stages beside the
destination, and retains an existing destination as a rollback directory.
EOF
}

fail() {
  printf 'state-transfer: %s\n' "$*" >&2
  exit 1
}

cleanup_paths=()
cleanup() {
  local path
  for path in "${cleanup_paths[@]}"; do
    if [[ -n "$path" && -e "$path" ]]; then
      rm -rf -- "$path"
    fi
  done
}
trap cleanup EXIT

require_stopped_ack() {
  [[ "${ASHTRAY_STOPPED:-}" == 1 ]] ||
    fail 'set ASHTRAY_STOPPED=1 only after stopping all Ashtray writers'
}

canonical_dir() {
  local path=$1
  [[ -d "$path" ]] || fail "directory does not exist: $path"
  realpath -e -- "$path"
}

check_pidfiles() {
  local root=$1 name path pid
  for name in ashtray-go.pid ashtray.pid; do
    path="$root/$name"
    [[ ! -L "$path" ]] || fail "refusing symlink PID file: $path"
    [[ ! -e "$path" ]] && continue
    [[ -f "$path" ]] || fail "PID path is not a regular file: $path"
    read -r pid < "$path" || fail "cannot read PID file: $path"
    [[ "$pid" =~ ^[0-9]+$ ]] || fail "invalid PID in $path"
    if kill -0 "$pid" 2>/dev/null; then
      fail "PID $pid from $path is still running; stop it and verify the PID file"
    fi
  done
}

assert_plain_tree() {
  local root=$1 unusual
  unusual=$(find "$root" -mindepth 1 ! -type d ! -type f ! -type l -print -quit)
  [[ -z "$unusual" ]] || fail "unsupported special file in state tree: $unusual"
}

assert_outside() {
  local path=$1 root=$2
  case "$path" in
    "$root"|"$root"/*) fail "output must be outside the source tree: $path" ;;
  esac
}

backup_tree() {
  local root archive parent base temp checksum_temp digest
  root=$(canonical_dir "$1")
  [[ ! -L "$2" ]] || fail "refusing symlink archive path: $2"
  archive=$(realpath -m -- "$2")
  parent=$(dirname -- "$archive")
  base=$(basename -- "$archive")
  [[ -d "$parent" ]] || fail "archive parent directory does not exist: $parent"
  [[ "$archive" != / && "$base" != . && "$base" != .. ]] || fail 'invalid archive path'
  assert_outside "$archive" "$root"
  check_pidfiles "$root"
  assert_plain_tree "$root"
  [[ ! -e "$archive" && ! -L "$archive" && ! -e "$archive.sha256" && ! -L "$archive.sha256" ]] ||
    fail "backup or checksum already exists: $archive"
  temp="$parent/.${base}.tmp.$$"
  checksum_temp="$parent/.${base}.sha256.tmp.$$"
  [[ ! -e "$temp" && ! -e "$checksum_temp" ]] || fail 'temporary backup path already exists'
  cleanup_paths+=("$temp" "$checksum_temp")
  tar --sort=name --numeric-owner --warning=no-timestamp -czf "$temp" -C "$root" .
  chmod 0600 -- "$temp"
  digest=$(sha256sum "$temp" | awk '{print $1}')
  printf '%s  %s\n' "$digest" "$base" > "$checksum_temp"
  chmod 0600 -- "$checksum_temp"
  mv -- "$temp" "$archive"
  mv -- "$checksum_temp" "$archive.sha256"
  printf 'Backup created: %s\nChecksum: %s\n' "$archive" "$archive.sha256"
}

verify_backup() {
  local archive parent base
  [[ ! -L "$1" ]] || fail "refusing symlink backup: $1"
  archive=$(realpath -e -- "$1") || fail "backup does not exist: $1"
  [[ -f "$archive" && ! -L "$archive" ]] || fail "backup must be a regular file: $archive"
  parent=$(dirname -- "$archive")
  base=$(basename -- "$archive")
  [[ -f "$archive.sha256" && ! -L "$archive.sha256" ]] ||
    fail "missing regular checksum sidecar: $archive.sha256"
  (cd "$parent" && sha256sum --status -c "$base.sha256") ||
    fail "backup checksum verification failed: $archive"
  tar -tzf "$archive" >/dev/null || fail "backup archive is not readable: $archive"
  printf '%s\n' "$archive"
}

secure_runtime_modes() {
  local root=$1 path state_dir symlink
  for state_dir in "$root/ashtray-smokeping-alerts" \
    "$root/ashtray-local-maintenance" \
    "$root/ashtray-sender-maintenance" \
    "$root/ashtray-receiver-maintenance" \
    "$root/ashtray-public-status"; do
    [[ ! -L "$state_dir" ]] || fail "refusing symlink runtime-state directory: $state_dir"
    [[ ! -e "$state_dir" || -d "$state_dir" ]] ||
      fail "runtime-state path is not a directory: $state_dir"
    [[ -d "$state_dir" ]] || continue
    symlink=$(find "$state_dir" -type l -print -quit)
    [[ -z "$symlink" ]] || fail "refusing symlink in runtime-state directory: $symlink"
    while IFS= read -r -d '' path; do
      chmod 0700 -- "$path"
    done < <(find "$state_dir" -type d -print0)
    while IFS= read -r -d '' path; do
      chmod 0600 -- "$path"
    done < <(find "$state_dir" -type f -print0)
  done
  for path in "$root"/ashtray-smokeping-master-*.journal "$root"/ashtray-smokeping-slave.spool \
    "$root"/ashtray.pid "$root"/ashtray-go.pid; do
    [[ ! -L "$path" ]] || fail "refusing symlink runtime state: $path"
    [[ -e "$path" ]] || continue
    [[ -f "$path" ]] || fail "runtime-state path is not a regular file: $path"
    chmod 0600 -- "$path"
  done
}

restore_tree() {
  local archive destination requested_destination parent base stage rollback
  archive=$(verify_backup "$1")
  requested_destination=$2
  [[ ! -L "$requested_destination" ]] || fail "refusing symlink destination: $requested_destination"
  destination=$(realpath -m -- "$requested_destination")
  parent=$(dirname -- "$destination")
  base=$(basename -- "$destination")
  [[ -d "$parent" ]] || fail "destination parent directory does not exist: $parent"
  [[ "$destination" != / && "$base" != . && "$base" != .. ]] || fail 'invalid destination path'
  [[ ! -L "$destination" ]] || fail "refusing symlink destination: $destination"
  if [[ -e "$destination" ]]; then
    [[ -d "$destination" ]] || fail "destination is not a directory: $destination"
    check_pidfiles "$(canonical_dir "$destination")"
  fi
  stage="$parent/.${base}.restore.$$"
  [[ ! -e "$stage" && ! -L "$stage" ]] || fail "staging path already exists: $stage"
  cleanup_paths+=("$stage")
  mkdir -m 0700 -- "$stage"
  chmod 0700 -- "$stage"
  tar --extract --gzip --file "$archive" --directory "$stage" \
    --no-same-owner --same-permissions --no-overwrite-dir \
    --delay-directory-restore --warning=no-timestamp
  chmod 0700 -- "$stage"
  secure_runtime_modes "$stage"
  assert_plain_tree "$stage"

  if [[ -e "$destination" ]]; then
    rollback="${destination}.rollback.$(date -u +%Y%m%dT%H%M%SZ).$$"
    [[ ! -e "$rollback" && ! -L "$rollback" ]] || fail "rollback path already exists: $rollback"
    mv -- "$destination" "$rollback"
    if ! mv -- "$stage" "$destination"; then
      mv -- "$rollback" "$destination"
      fail "restore failed; original destination was returned to place"
    fi
    printf 'Previous destination retained for rollback: %s\n' "$rollback"
  else
    mv -- "$stage" "$destination"
  fi
  printf 'Restored to: %s\n' "$destination"
}

manifest_tree() {
  local root=$1 output=$2
  (
    cd "$root"
    find . -mindepth 1 -printf '%y %p\0' | LC_ALL=C sort -z
    find . -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum -z
    find . -type l -printf 'link %p -> %l\0' | LC_ALL=C sort -z
  ) > "$output"
}

rehearse_tree() {
  local root workdir archive restored source_manifest restored_manifest
  root=$(canonical_dir "$1")
  workdir=$(realpath -m -- "$2")
  [[ ! -e "$workdir" && ! -L "$workdir" ]] || fail "work directory must not already exist: $workdir"
  [[ -d "$(dirname -- "$workdir")" ]] || fail 'work directory parent must already exist'
  assert_outside "$workdir" "$root"
  check_pidfiles "$root"
  assert_plain_tree "$root"
  mkdir -m 0700 -- "$workdir"
  chmod 0700 -- "$workdir"
  archive="$workdir/state.tar.gz"
  restored="$workdir/restored"
  source_manifest="$workdir/source.manifest"
  restored_manifest="$workdir/restored.manifest"
  backup_tree "$root" "$archive"
  restore_tree "$archive" "$restored"
  manifest_tree "$root" "$source_manifest"
  manifest_tree "$restored" "$restored_manifest"
  cmp --silent "$source_manifest" "$restored_manifest" ||
    fail 'restored state differs from the source; keep the rehearsal artifacts for investigation'
  printf 'Rehearsal passed. Archive and restored copy retained under: %s\n' "$workdir"
}

main() {
  local action=${1:-}
  [[ $# -ge 1 ]] || { usage >&2; exit 2; }
  case "$action" in
    backup)
      [[ $# == 3 ]] || { usage >&2; exit 2; }
      require_stopped_ack
      backup_tree "$2" "$3"
      ;;
    restore)
      [[ $# == 3 ]] || { usage >&2; exit 2; }
      require_stopped_ack
      restore_tree "$2" "$3"
      ;;
    rehearse)
      [[ $# == 3 ]] || { usage >&2; exit 2; }
      require_stopped_ack
      rehearse_tree "$2" "$3"
      ;;
    -h|--help)
      usage
      ;;
    *)
      usage >&2
      exit 2
      ;;
  esac
}

main "$@"
