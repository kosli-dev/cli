#!/usr/bin/env bash
# Prints the package and name of each top-level test in the given packages, with a tab between.
# It compiles their tests as a run with coverage does, so such a run then starts sooner.
#
# Usage:   list-tests.sh <package>...
# Example: list-tests.sh ./cmd/kosli ./internal/...
set -euo pipefail

# go test prints a package's test names, and then its "ok" line. When a package
# does not compile, its "FAIL" line is among them, so all of it goes to stderr.
LISTED=$(go test -cover -list '^(Test|Example|Fuzz)' "$@") || { echo "${LISTED}" >&2; exit 1; }

awk -v OFS='\t' '
  /^(Test|Example|Fuzz)/ { names[++count] = $1 }
  $1 == "ok"             { for (i = 1; i <= count; i++) print $2, names[i]; count = 0 }
' <<<"${LISTED}"
