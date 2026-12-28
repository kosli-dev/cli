package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/testHelpers"
	"github.com/stretchr/testify/require"
)

func TestAttestJiraCancelledDuringALookupLooksUpNoFurtherIssue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var lookups, attestations atomic.Int32
	jiraServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("the lookup was not ended by the cancellation")
		}
	}))
	t.Cleanup(jiraServer.Close)
	kosliServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		attestations.Add(1)
	}))
	t.Cleanup(kosliServer.Close)

	repo := t.TempDir()
	_, workTree, fs, err := testHelpers.InitializeGitRepo(repo)
	require.NoError(t, err)
	commit, err := testHelpers.CommitToRepo(workTree, fs, "EX-1 EX-2 fix the thing")
	require.NoError(t, err)

	saved := global
	t.Cleanup(func() { global = saved })
	args := []string{"attest", "jira", "--name", "foo", "--flow", "flow", "--trail", "trail",
		"--host", kosliServer.URL, "--org", "acme", "--api-token", "secret-token",
		"--repo-root", repo, "--commit", commit,
		"--jira-base-url", jiraServer.URL, "--jira-username", "user@example.com", "--jira-api-token", "secret"}
	var errOut bytes.Buffer
	cmd, err := newRootCmd(io.Discard, &errOut, args)
	require.NoError(t, err)

	err = innerMain(ctx, cmd, append([]string{"kosli"}, args...))

	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, lookups.Load())
	require.NotContains(t, errOut.String(), "could not confirm")
	require.Zero(t, attestations.Load())
}
