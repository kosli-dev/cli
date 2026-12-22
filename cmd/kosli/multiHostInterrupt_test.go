package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunMultiHostDoesNotStartTheNextHostAfterAnInterrupt(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel(&interruptedError{sig: syscall.SIGTERM})
		_, _ = w.Write([]byte(`"OK"`))
	}))
	defer first.Close()
	var requestsToSecond atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestsToSecond.Add(1)
		_, _ = w.Write([]byte(`"OK"`))
	}))
	defer second.Close()

	args := []string{
		"kosli", "status",
		fmt.Sprintf("--host=%s,%s", first.URL, second.URL),
		"--api-token=one,two",
	}
	defer func(original []string) { os.Args = original }(os.Args)
	os.Args = args

	_, _, err := runMultiHost(ctx, args)

	require.Zero(t, requestsToSecond.Load())
	require.EqualError(t, err, fmt.Sprintf("\n[%s]\nnot run: interrupted by SIGTERM", second.URL))
}
