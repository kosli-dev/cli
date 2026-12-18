//go:build unix

package main

import (
	"fmt"
	"os"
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

func (suite *EvaluatePolicyCommandTestSuite) TestAPathThatIsANamedPipeIsRefusedWithoutBeingRead() {
	pipe := filepath.Join(suite.T().TempDir(), "policy.rego")
	require.NoError(suite.T(), syscall.Mkfifo(pipe, 0644))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	refused := make(chan error, 1)
	go func() {
		_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, pipe))
		refused <- err
	}()

	select {
	case err := <-refused:
		require.EqualError(suite.T(), err, "policy path "+pipe+" is not a regular file or a directory, so it is not read")
		require.Empty(suite.T(), fake.created)
	case <-time.After(5 * time.Second):
		suite.T().Fatal("the command is still reading the pipe")
	}
}

// Inside a repository the pipe is reached through the boundary, where only
// the open file can say what it is.
func (suite *EvaluatePolicyCommandTestSuite) TestAPathInARepositoryThatIsANamedPipeIsRefusedWithoutBeingRead() {
	checkout := suite.gitCheckout()
	pipe := filepath.Join(checkout, "pipe.rego")
	require.NoError(suite.T(), syscall.Mkfifo(pipe, 0644))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	refused := make(chan error, 1)
	go func() {
		_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, pipe))
		refused <- err
	}()

	select {
	case err := <-refused:
		require.EqualError(suite.T(), err, "policy path "+pipe+" is not a regular file or a directory, so it is not read")
		require.Empty(suite.T(), fake.created)
	case <-time.After(5 * time.Second):
		suite.T().Fatal("the command is still reading the pipe")
	}
}

// A policy can be handed over as a stream: --policy /dev/stdin, or the
// /dev/fd/N a shell's process substitution passes.
func (suite *EvaluatePolicyCommandTestSuite) TestLocalEvaluationReadsAPolicyHandedAsAStream() {
	reader, writer, err := os.Pipe()
	require.NoError(suite.T(), err)
	defer func() { _ = reader.Close() }()
	_, err = writer.WriteString("package policy\n\nallow := true\n")
	require.NoError(suite.T(), err)
	require.NoError(suite.T(), writer.Close())
	input := filepath.Join(suite.T().TempDir(), "input.json")
	writeFile(suite.T(), input, "{}")

	_, output, _, _, err := executeCommandC(fmt.Sprintf("evaluate input --input-file %s --policy /dev/fd/%d", input, reader.Fd()))

	require.NoError(suite.T(), err, output)
	require.Contains(suite.T(), output, "ALLOWED")
}
