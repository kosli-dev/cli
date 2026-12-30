#!/usr/bin/env bash
# Exercises list-tests.sh, test-shard-pattern.sh and check-every-test-ran.sh, which split the
# CLI's tests across CI jobs and check that the split lost none of them.
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
LIST="${HERE}/list-tests.sh"
PATTERN="${HERE}/test-shard-pattern.sh"
CHECK="${HERE}/check-every-test-ran.sh"
WORK=$(mktemp -d)
trap 'rm -rf "${WORK}"' EXIT

pass=0; fail=0
check() {
  if [ "$1" = "$2" ]; then pass=$((pass+1)); echo "  ok    $3"
  else fail=$((fail+1)); echo "  FAIL  $3"; echo "        wanted: $2"; echo "        got:    $1"; fi
}

mkdir -p "${WORK}/bin"
list() {
  printf '#!/usr/bin/env bash\n%s\n' "$1" > "${WORK}/bin/go"; chmod +x "${WORK}/bin/go"
  PATH="${WORK}/bin:${PATH}" "${LIST}" ./... 2>"${WORK}/stderr"
}

echo "each test is listed with its package"
out=$(list 'printf "TestAllow\nExampleStatus\nok  \tkosli/cmd\t0.3s\n\tkosli/docs\t\tcoverage: 0.0%% of statements\nTestAllow\nok  \tkosli/aws\t0.1s\n"')
check "$out" "$(printf 'kosli/cmd\tTestAllow\nkosli/cmd\tExampleStatus\nkosli/aws\tTestAllow')" "a name two packages share is listed for both"
out=$(list 'printf "TestAllow\nok  \tkosli/cmd\t0.3s\nFAIL\tkosli/aws [build failed]\n"; exit 1'); rc=$?
check "${rc}:${out}" "1:" "a package that does not compile means no list"
check "$(grep -c 'kosli/aws \[build failed\]' "${WORK}/stderr")" "1" "names that package"

NAMES='TestAllow
TestAllowArtifact
TestAttestJunit
TestBeginTrail
TestSnapshotS3
TestSnapshotS3Generic
TestStatus'

pattern() { printf '%s\n' "${NAMES}" | "${PATTERN}" "$1" 2>"${WORK}/stderr"; }

echo "the names are dealt out in turn"
check "$(pattern 1/3)" '^(TestAllow|TestBeginTrail|TestStatus)$' "shard 1 of 3"
check "$(pattern 2/3)" '^(TestAllowArtifact|TestSnapshotS3)$' "shard 2 of 3"
check "$(pattern 3/3)" '^(TestAttestJunit|TestSnapshotS3Generic)$' "shard 3 of 3"

echo "every name is in exactly one shard, for each number of shards"
for shards in 1 2 3 4 5 6 7; do
  for shard in $(seq "${shards}"); do
    printf '%s\n' "${NAMES}" | grep -E "$(pattern "${shard}/${shards}")"
  done | sort > "${WORK}/dealt"
  check "$(cat "${WORK}/dealt")" "$(printf '%s\n' "${NAMES}" | sort)" "${shards} shards"
done

echo "a shard that would run the wrong tests is refused"
for bad in 0/3 4/3 3 a/b 1/0 ''; do
  out=$(pattern "${bad}"); rc=$?
  check "${rc}:${out}" "1:" "shard '${bad}'"
done
out=$(pattern 8/8); rc=$?
check "${rc}:${out}" "1:" "a shard with no tests, as an empty pattern runs them all"
check "$(grep -c 'shard 8/8 has no tests' "${WORK}/stderr")" "1" "says so"

event() { printf '{"Action":"%s","Package":"kosli/%s","Test":"%s","Elapsed":0.1}\n' "$1" "$2" "$3"; }
results() {
  printf 'kosli/cmd\tTestAllow\nkosli/cmd\tTestStatus\nkosli/aws\tTestStatus\n' > "${WORK}/tests.tsv"
  { event pass cmd TestAllow; } > "${WORK}/1.json"
  { event pass cmd TestStatus/table; event skip cmd TestStatus/json; event pass cmd TestStatus; } > "${WORK}/2.json"
  { event skip aws TestStatus; printf '{"Action":"pass","Package":"kosli/aws","Elapsed":0.2}\n'; } > "${WORK}/3.json"
}
verify() { "${CHECK}" "${WORK}/tests.tsv" "$@" >"${WORK}/stdout" 2>"${WORK}/stderr"; }

echo "each test has one result"
results; verify "${WORK}"/[123].json; rc=$?
check "$rc" "0" "exits zero"
check "$(cat "${WORK}/stdout")" "All 3 tests have one result each" "counts the tests, not their subtests or packages"

echo "a failed test has a result"
results; event fail cmd TestAllow > "${WORK}/1.json"; verify "${WORK}"/[123].json; rc=$?
check "$rc" "0" "exits zero, as the shard that ran it reports the failure"

echo "a shard's results are missing"
results; verify "${WORK}/1.json" "${WORK}/3.json"; rc=$?
check "$rc" "1" "exits non-zero"
check "$(grep -c 'no result: kosli/cmd TestStatus$' "${WORK}/stderr")" "1" "names the test, though another package has one of that name"

echo "a test's subtests ran but it did not finish"
results; event pass cmd TestStatus/table > "${WORK}/2.json"; verify "${WORK}"/[123].json; rc=$?
check "$rc" "1" "exits non-zero"

echo "a test ran twice"
results; event pass cmd TestAllow >> "${WORK}/3.json"; verify "${WORK}"/[123].json; rc=$?
check "$rc" "1" "exits non-zero"
check "$(grep -c '2 results: kosli/cmd TestAllow$' "${WORK}/stderr")" "1" "names the test"

echo "a test ran that is not listed"
results; event pass cmd TestVersion >> "${WORK}/1.json"; verify "${WORK}"/[123].json; rc=$?
check "$rc" "1" "exits non-zero"
check "$(grep -c 'not listed: kosli/cmd TestVersion$' "${WORK}/stderr")" "1" "names the test"

package_event() { printf '{"Action":"%s","Package":"kosli/%s","Elapsed":0.2}\n' "$1" "$2"; }

echo "a package failed, and so did one of its tests"
results; { event fail cmd TestAllow; package_event fail cmd; } > "${WORK}/1.json"; verify "${WORK}"/[123].json; rc=$?
check "$rc" "0" "exits zero"

echo "a package failed though its tests passed, as when it crashes on exit"
results; package_event fail cmd >> "${WORK}/1.json"; package_event pass cmd >> "${WORK}/2.json"
verify "${WORK}"/[123].json; rc=$?
check "$rc" "1" "exits non-zero, as another shard's pass would hide it once combined"
check "$(grep -c 'failed with no failed test: kosli/cmd$' "${WORK}/stderr")" "1" "names the package"

echo "input that proves nothing is refused"
results; : > "${WORK}/tests.tsv"; verify "${WORK}"/[123].json; check "$?" "1" "an empty list of tests"
results; verify; check "$?" "1" "no results files"
refused() { if verify "$@"; then echo accepted; else echo refused; fi; }
results; check "$(refused "${WORK}"/[123].json "${WORK}/absent.json")" "refused" "a results file that does not exist"
results; echo 'not json' >> "${WORK}/3.json"; check "$(refused "${WORK}"/[123].json)" "refused" "a results file that is not json"

echo
echo "${pass} passed, ${fail} failed"
[ "${fail}" -eq 0 ]
