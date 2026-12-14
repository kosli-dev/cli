package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAuthHoldsTheLoginCommands(t *testing.T) {
	root, err := newRootCmd(nil, nil, nil)
	require.NoError(t, err)

	for _, name := range []string{"login", "logout", "whoami"} {
		found, _, err := root.Find([]string{"auth", name})
		require.NoError(t, err)
		require.Equal(t, "kosli auth "+name, found.CommandPath())
	}
}

func TestTheLoginCommandsAreOnlyUnderAuth(t *testing.T) {
	root, err := newRootCmd(nil, nil, nil)
	require.NoError(t, err)

	for _, top := range root.Commands() {
		require.NotContains(t, []string{"login", "logout", "whoami"}, top.Name())
	}
}
