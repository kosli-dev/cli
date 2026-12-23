package docker

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// The Docker client refuses a cancelled context before it reaches the daemon,
// so these need none running.
func TestDockerCallsWithACancelledContextReturnItsError(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for name, call := range map[string]func() error{
		"pull an image":      func() error { return PullDockerImage(cancelled, "alpine") },
		"push an image":      func() error { return PushDockerImage(cancelled, "localhost:5001/alpine") },
		"tag an image":       func() error { return TagDockerImage(cancelled, "alpine", "alpine:copy") },
		"remove an image":    func() error { return RemoveDockerImage(cancelled, "alpine") },
		"run a container":    func() error { _, err := RunDockerContainer(cancelled, "alpine"); return err },
		"remove a container": func() error { return RemoveDockerContainer(cancelled, "0123456789ab") },
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, call(), context.Canceled)
		})
	}
}
