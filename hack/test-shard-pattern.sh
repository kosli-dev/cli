#!/usr/bin/env bash
# Prints the go test -run pattern for one shard of the test names on stdin, one name a line.
# The names are dealt out in turn, so every name is in exactly one shard.
#
# Usage:   test-shard-pattern.sh <shard>/<number of shards>
# Example: printf 'TestA\nTestB\nTestC\n' | test-shard-pattern.sh 1/2    prints ^(TestA|TestC)$
set -euo pipefail

SHARD=${1:-}
if ! [[ "${SHARD}" =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] || (( BASH_REMATCH[1] > BASH_REMATCH[2] )); then
  echo "Expected a shard such as 1/4, got '${SHARD}'" >&2
  exit 1
fi
INDEX=${BASH_REMATCH[1]}
SHARDS=${BASH_REMATCH[2]}

NAMES=$(awk -v shard="${INDEX}" -v shards="${SHARDS}" 'NF && ++count % shards == shard % shards' | paste -sd '|' -)
if [ -z "${NAMES}" ]; then
  # go test takes an empty pattern to mean every test.
  echo "shard ${SHARD} has no tests" >&2
  exit 1
fi
printf '^(%s)$\n' "${NAMES}"
