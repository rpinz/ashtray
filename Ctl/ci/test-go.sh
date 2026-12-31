#!/usr/bin/env bash
set -euo pipefail

args=(-p=1 -race -coverprofile=coverage-go.out)
if [[ "${GO_TEST_VERBOSE:-0}" == 1 ]]; then
  args+=(-v)
fi
go test "${args[@]}" ./...
