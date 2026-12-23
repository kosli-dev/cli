package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/kosli-dev/cli/internal/regopolicies"
	"github.com/stretchr/testify/require"
)

// runUntilCancelledAfterFirstRead runs the command line against server, whose
// answers never become final, and cancels the command's context once the
// first read of the wait has been answered. It returns the command's error.
func runUntilCancelledAfterFirstRead(t *testing.T, server *httptest.Server, commandLine string) error {
	t.Helper()
	answer := server.Config.Handler
	firstRead := make(chan struct{}, 100)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer.ServeHTTP(w, r)
		if r.Method == http.MethodGet {
			firstRead <- struct{}{}
		}
	})

	saved := global
	defer func() { global = saved }()
	args := strings.Fields(commandLine)
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	require.NoError(t, err)
	cmd.SetOut(io.Discard)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- innerMain(ctx, cmd, append([]string{"kosli"}, args...)) }()
	select {
	case <-firstRead:
	case err := <-done:
		t.Fatalf("the command returned before its first read: %v", err)
	}
	cancel()

	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not return after its context was cancelled")
		return nil
	}
}

// longWait waits a minute between reads, so a wait that ignores its context
// outlasts the test.
var longWait = struct{ timeout, interval time.Duration }{10 * time.Minute, time.Minute}

func TestEvaluateServerSideCancelledDuringItsWaitReadsNothingMore(t *testing.T) {
	original := serverSideWaitOptions
	serverSideWaitOptions = evaluations.WaitOptions{Timeout: longWait.timeout, Initial: longWait.interval, Max: longWait.interval}
	defer func() { serverSideWaitOptions = original }()
	server, fake := newFakeEvaluations(t, createdPending)

	err := runUntilCancelledAfterFirstRead(t, server,
		"evaluate trail my-trail --flow my-flow --policy testdata/policies/allow-all.rego "+
			"--server-side --host "+server.URL+" --org test-org --api-token test-token --max-api-retries 0")

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, fake.reads, "a cancelled wait reads nothing more")
}

func TestPublishRegoPolicyCancelledDuringItsWaitReadsNothingMore(t *testing.T) {
	original := regoPolicyWaitOptions
	regoPolicyWaitOptions = regopolicies.WaitOptions{Timeout: longWait.timeout, Initial: longWait.interval, Max: longWait.interval}
	defer func() { regoPolicyWaitOptions = original }()
	server, fake := newFakeRegoPolicies(t, regoPolicyPending)

	err := runUntilCancelledAfterFirstRead(t, server,
		"publish rego-policy pr-approved --path testdata/policies/allow-all.rego --input-schema trail "+
			"--host "+server.URL+" --org test-org --api-token test-token --max-api-retries 0")

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, fake.readCount, "a cancelled wait reads nothing more")
}
