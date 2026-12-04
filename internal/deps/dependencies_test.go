package deps

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// These module paths stopped receiving releases, so every later CVE is reported
// against them with no fix. Scanners read the modules recorded in the binary's
// build info, so linking even one package from them puts the whole module there.
var frozenModules = []string{
	"github.com/docker/docker",
	"github.com/moby/moby",
	"github.com/docker/distribution",
}

func TestBinaryLinksNoFrozenModule(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps",
		"-f", "{{with .Module}}{{.Path}}{{with .Replace}} => {{.Path}}{{end}}{{end}}",
		"../../cmd/kosli").Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		t.Fatalf("go list failed: %v\n%s", err, exitErr.Stderr)
	}
	require.NoError(t, err)

	linked := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		for _, path := range strings.Split(line, " => ") {
			linked[path] = true
		}
	}
	for _, frozen := range frozenModules {
		require.False(t, linked[frozen],
			"the kosli binary links %s, a module path with no further releases", frozen)
	}
}
