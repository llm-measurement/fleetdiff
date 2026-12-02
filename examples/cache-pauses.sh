#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
set -eu
umask 077
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
usage='Usage: sh examples/cache-pauses.sh [--json] (source checkout)'
format=text
if [ "$#" -gt 1 ]; then printf '%s\n' "$usage" >&2; exit 2; fi
case "${1:-}" in
  '') ;;
  --json) format=json ;;
  --help|-h) printf '%s\n' "$usage"; exit 0 ;;
  *) printf '%s\n' "$usage" >&2; exit 2 ;;
esac
if ! command -v go >/dev/null 2>&1; then
  printf '%s\n' 'Install Go from https://go.dev/dl/ and rerun.' >&2
  exit 1
fi
export GOWORK=off
cache=${XDG_CACHE_HOME:-"$HOME/.cache"}/fleetdiff-examples
mkdir -p "$cache"
tmp=$(mktemp -d "$cache/cache-pauses.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
go build -mod=readonly -o "$tmp/fleetdiff" ./cmd/fleetdiff
printf '%s\n' 'Synthetic pause-write review: mixed recorded lifetimes, fallback, and missing-count coverage.' >&2
"$tmp/fleetdiff" investigate --litellm-spend examples/litellm-spend/cache-pauses.csv \
  --period 2026-10-03 --cache-pauses --format "$format"
