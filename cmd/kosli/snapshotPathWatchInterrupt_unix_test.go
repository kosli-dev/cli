//go:build !windows

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// startWatchChild runs kosli snapshot path --watch as a child process that
// reports to server.
func startWatchChild(t *testing.T, server *httptest.Server) *interruptedChild {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("v1"), 0o600))
	args, err := json.Marshal([]string{
		"kosli", "snapshot", "path", "prod", "--path", dir, "--name", "app", "--watch",
		"--host", server.URL, "--org", "acme", "--api-token", "secret-token",
	})
	require.NoError(t, err)
	return startInterruptChild(t, "main", interruptArgsEnv+"="+string(args))
}

func TestWatchModeStoppedBySIGTERMExitsZero(t *testing.T) {
	t.Run("between reports", func(t *testing.T) {
		var reports atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reports.Add(1)
			w.WriteHeader(http.StatusCreated)
		}))
		t.Cleanup(server.Close)
		child := startWatchChild(t, server)
		require.Eventually(t, func() bool { return reports.Load() >= 1 }, 30*time.Second, 20*time.Millisecond)

		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 0, child.exitCode(t), child.stderr.String())
		require.Contains(t, child.output.String(), "stopping file watcher")
		require.NotContains(t, child.stderr.String(), "Error")
	})

	t.Run("while a report is on its way", func(t *testing.T) {
		received := make(chan struct{}, 1)
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case received <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(server.Close)
		t.Cleanup(func() { close(release) })
		child := startWatchChild(t, server)
		select {
		case <-received:
		case <-time.After(30 * time.Second):
			t.Fatal("the watch sent no report")
		}

		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 0, child.exitCode(t), child.stderr.String())
		require.NotContains(t, child.stderr.String(), "Error")
		require.NotContains(t, child.stderr.String(), "failed to report")
	})
}
