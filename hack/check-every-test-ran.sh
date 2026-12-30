#!/usr/bin/env bash
# Checks that each listed test has exactly one result, whether pass, fail or skip, across the
# results files of every shard. A failed test is for the shard that ran it to report, but a
# package that failed with no failed test, as when it crashes on exit, is refused.
#
# Usage:   check-every-test-ran.sh <tests.tsv> <results.json>...
#          tests.tsv     a package and a top-level test name on each line, with a tab between
#          results.json  from gotestsum --jsonfile-timing-events
# Example: check-every-test-ran.sh tests.tsv shard-1.json shard-2.json
set -euo pipefail

if [ $# -lt 2 ]; then
  echo "Expected a list of tests and at least one results file" >&2
  exit 1
fi
TESTS=$1; shift

if ! [ -s "${TESTS}" ]; then
  echo "${TESTS} lists no tests" >&2
  exit 1
fi

# A subtest's name has a slash, and a package's own result has no test name.
RESULTS=$(jq -r 'select((.Action | IN("pass", "fail", "skip")) and .Test and (.Test | contains("/") | not))
  | [.Package, .Test] | @tsv' "$@")

# Looked for in each file on its own: once the files are combined, another
# shard's pass of the same package would hide the failure.
CRASHED=$(for file in "$@"; do
  jq -rs 'map(select(.Action == "fail")) | group_by(.Package)[] | select(all(.Test == null)) | .[0].Package' "${file}"
done)
if [ -n "${CRASHED}" ]; then
  while read -r package; do echo "failed with no failed test: ${package}" >&2; done <<<"${CRASHED}"
  exit 1
fi

PROBLEMS=$(awk -F '\t' '
  NR == FNR { listed[$0] = $1 " " $2; next }
  NF        { results[$0]++; ran[$0] = $1 " " $2 }
  END {
    for (test in listed)  if (!(test in results)) print "no result: " listed[test]
    for (test in results) if (results[test] > 1)  print results[test] " results: " ran[test]
    for (test in results) if (!(test in listed))  print "not listed: " ran[test]
  }' "${TESTS}" - <<<"${RESULTS}" | sort)

if [ -n "${PROBLEMS}" ]; then
  echo "The shards did not run each test once:" >&2
  echo "${PROBLEMS}" >&2
  exit 1
fi
echo "All $(sort -u "${TESTS}" | wc -l | tr -d ' ') tests have one result each"
