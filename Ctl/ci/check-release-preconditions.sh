#!/usr/bin/env bash
set -euo pipefail

: "${GITHUB_REF:?GITHUB_REF is required}"
: "${GITHUB_REF_NAME:?GITHUB_REF_NAME is required}"
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
if [[ "$GITHUB_REF" != "refs/tags/$GITHUB_REF_NAME" ||
      ! "$GITHUB_REF_NAME" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo 'Release requires a vX.Y.Z tag without leading zeroes.' >&2
  exit 1
fi

commit=$(git rev-parse "$GITHUB_REF^{commit}")
git fetch --no-tags origin main:refs/remotes/origin/main
if ! git merge-base --is-ancestor "$commit" refs/remotes/origin/main; then
  echo 'Release tag must point to a commit on main.' >&2
  exit 1
fi

conclusion=$(gh api \
  "repos/$GITHUB_REPOSITORY/actions/workflows/tests.yml/runs?branch=main&event=push&head_sha=$commit&per_page=1" \
  --jq 'if (.workflow_runs | length) == 0 then "missing" elif .workflow_runs[0].status != "completed" then "pending" else .workflow_runs[0].conclusion end')
if [[ "$conclusion" != success ]]; then
  echo "The latest main CI run for $commit is $conclusion, not successful; rerun the release after CI succeeds." >&2
  exit 1
fi
echo "Release preconditions passed for $GITHUB_REF_NAME ($commit)."
