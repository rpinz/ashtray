#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT

cat > "$tmp/git" <<'EOF'
#!/usr/bin/env bash
case "$1" in
  rev-parse) echo '0123456789abcdef0123456789abcdef01234567' ;;
  fetch) exit 0 ;;
  merge-base) test "${MOCK_ANCESTOR:-yes}" = yes ;;
  *) exit 1 ;;
esac
EOF
cat > "$tmp/gh" <<'EOF'
#!/usr/bin/env bash
[[ "$1" == api && "$2" == *'branch=main&event=push&head_sha=0123456789abcdef0123456789abcdef01234567&per_page=1' ]] || exit 1
echo "${MOCK_CONCLUSION:-success}"
EOF
chmod +x "$tmp/git" "$tmp/gh"
export PATH="$tmp:$PATH" GITHUB_REPOSITORY=example/ashtray
export GITHUB_REF=refs/tags/v1.2.3 GITHUB_REF_NAME=v1.2.3
check="$root/Ctl/ci/check-release-preconditions.sh"

"$check"
for conclusion in missing pending failure cancelled; do
  if MOCK_CONCLUSION="$conclusion" "$check" >/dev/null 2>&1; then
    echo "Expected $conclusion CI to fail" >&2
    exit 1
  fi
done
if MOCK_ANCESTOR=no "$check" >/dev/null 2>&1; then
  echo 'Expected non-main commit to fail' >&2
  exit 1
fi
if GITHUB_REF=refs/tags/v01.2.3 GITHUB_REF_NAME=v01.2.3 "$check" >/dev/null 2>&1; then
  echo 'Expected invalid tag to fail' >&2
  exit 1
fi
if GITHUB_REF=refs/heads/main "$check" >/dev/null 2>&1; then
  echo 'Expected branch ref to fail' >&2
  exit 1
fi
echo 'Release precondition tests passed.'
