package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/evaluate"
	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
)

func TestEvaluateResultKeysListsEveryKeyTheOutputCanHave(t *testing.T) {
	var out bytes.Buffer
	result := &evaluate.Result{Allow: true}
	err := printEvaluateResult(&out, result, map[string]any{}, "json", true, map[string]any{}, false, "decision-id")
	require.NoError(t, err)

	var printed map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &printed))
	for key := range printed {
		require.Contains(t, evaluateResultKeys, key)
	}
}

func TestFetchRemotePolicyNamesTheStatusItWasRefusedWith(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	_, err := fetchRemotePolicy(context.Background(), server.URL+"/policy.rego")

	require.EqualError(t, err, "failed to fetch policy from "+server.URL+"/policy.rego: HTTP 404 Not Found")
}

func TestServerSideRequestErrorNamesTheStatus(t *testing.T) {
	require.EqualError(t,
		serverSideRequestError(&requests.APIError{StatusCode: http.StatusForbidden, Message: "not entitled", HasServerMessage: true}),
		"the Kosli server answered HTTP 403 Forbidden: not entitled")
	require.EqualError(t,
		serverSideRequestError(&requests.APIError{StatusCode: http.StatusNotFound}),
		"the Kosli server answered HTTP 404 Not Found")
	require.EqualError(t,
		serverSideRequestError(&requests.APIError{StatusCode: http.StatusBadRequest, HasServerMessage: true}),
		"the Kosli server answered HTTP 400 Bad Request")
}

func TestPrintEvaluateResultPrintsNoViolationsAsAnEmptyList(t *testing.T) {
	for _, allow := range []bool{true, false} {
		var out bytes.Buffer
		err := printEvaluateResult(&out, &evaluate.Result{Allow: allow}, nil, "json", false, nil, false, "")
		require.NoError(t, err)
		require.Contains(t, out.String(), `"violations": []`)
	}
}

func TestServerVerdictPrintsANullViolationsOutputAsAnEmptyList(t *testing.T) {
	verdict := serverVerdict(&evaluations.Result{Allow: true, Outputs: map[string]any{"violations": nil}})

	var out bytes.Buffer
	require.NoError(t, printEvaluateResult(&out, verdict, nil, "json", false, nil, false, ""))
	require.Contains(t, out.String(), `"violations": []`)
}

const (
	overTheFileLimit = "policy bundle holds at least 101 files, over the limit of 100"
	overTheByteLimit = "policy bundle is at least 1048577 bytes, over the 1048576 byte limit"
)

// writePolicyFiles writes count one-line policies under dir, named so that
// they are walked in the order they are numbered.
func writePolicyFiles(t *testing.T, dir string, count int) {
	t.Helper()
	for i := range count {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("p%03d.rego", i)), "package p\n")
	}
}

// A path that cannot be read stands after the one that crosses the limit, so
// its error shows whether collection went on.
func TestPolicyBundleStopsAtTheRootThatCrossesALimit(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.rego")

	t.Run("the file limit", func(t *testing.T) {
		over := t.TempDir()
		writePolicyFiles(t, over, maxPolicyBundleFiles+1)

		_, err := policyBundle(context.Background(), []string{over, missing})

		require.EqualError(t, err, overTheFileLimit)
	})

	t.Run("the byte limit", func(t *testing.T) {
		over := t.TempDir()
		writeFile(t, filepath.Join(over, "a.rego"), strings.Repeat("x", serverPolicyMaxBytes-len("a.rego")))
		writeFile(t, filepath.Join(over, "b"), "")

		_, err := policyBundle(context.Background(), []string{over, missing})

		require.EqualError(t, err, overTheByteLimit)
	})
}

func TestPolicyBundleStopsAtTheFileThatCrossesALimit(t *testing.T) {
	t.Run("the file limit", func(t *testing.T) {
		over := t.TempDir()
		writePolicyFiles(t, over, maxPolicyBundleFiles+1)
		symlink(t, "missing", filepath.Join(over, "z-link"))

		_, err := policyBundle(context.Background(), []string{over})

		require.EqualError(t, err, overTheFileLimit)
	})

	t.Run("the byte limit", func(t *testing.T) {
		over := t.TempDir()
		writeFile(t, filepath.Join(over, "a.rego"), strings.Repeat("x", serverPolicyMaxBytes-len("a.rego")))
		writeFile(t, filepath.Join(over, "b"), "")
		symlink(t, "missing", filepath.Join(over, "z-link"))

		_, err := policyBundle(context.Background(), []string{over})

		require.EqualError(t, err, overTheByteLimit)
	})
}

func TestPolicyBundleAcceptsABundleAtEachLimit(t *testing.T) {
	t.Run("the file limit", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		writePolicyFiles(t, first, maxPolicyBundleFiles-1)
		writeFile(t, filepath.Join(second, "last.rego"), "package last\n")

		files, err := policyBundle(context.Background(), []string{first, second})

		require.NoError(t, err)
		require.Len(t, files, maxPolicyBundleFiles)
	})

	t.Run("the byte limit", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		half := serverPolicyMaxBytes / 2
		writeFile(t, filepath.Join(first, "a.rego"), strings.Repeat("x", half-len("a.rego")))
		writeFile(t, filepath.Join(second, "b.rego"), strings.Repeat("x", half-len("b.rego")))

		files, err := policyBundle(context.Background(), []string{first, second})

		require.NoError(t, err)
		require.Len(t, files, 2)
	})
}

// The copy in the later root is not sent, so it is not counted either.
func TestPolicyBundleCountsANameOnlyPeopleReadOnce(t *testing.T) {
	t.Run("the file limit", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		writePolicyFiles(t, first, maxPolicyBundleFiles-1)
		writeFile(t, filepath.Join(first, "README.md"), "first\n")
		writeFile(t, filepath.Join(second, "README.md"), "second\n")

		files, err := policyBundle(context.Background(), []string{first, second})

		require.NoError(t, err)
		require.Len(t, files, maxPolicyBundleFiles)
		require.Equal(t, "first\n", files["README.md"])
	})

	t.Run("the byte limit", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		writeFile(t, filepath.Join(first, "README.md"), strings.Repeat("x", serverPolicyMaxBytes-len("README.md")))
		writeFile(t, filepath.Join(second, "README.md"), "second\n")

		files, err := policyBundle(context.Background(), []string{first, second})

		require.NoError(t, err)
		require.Len(t, files, 1)
	})
}
