//go:build unix

package main

import (
	"path/filepath"
	"syscall"
	"time"

	"github.com/stretchr/testify/require"
)

// Opening a pipe that has no writer never returns.
func (suite *EvaluatePolicyCommandTestSuite) TestANamedPipeIsRefusedWithoutBeingRead() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	require.NoError(suite.T(), syscall.Mkfifo(filepath.Join(directory, "pipe"), 0644))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	refused := make(chan error, 1)
	go func() {
		_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))
		refused <- err
	}()

	select {
	case err := <-refused:
		require.Error(suite.T(), err)
		require.Contains(suite.T(), err.Error(), "pipe is not a regular file")
		require.Empty(suite.T(), fake.created)
	case <-time.After(5 * time.Second):
		suite.T().Fatal("the command is still reading the pipe")
	}
}
