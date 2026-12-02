package main

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotK8SHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotK8SCmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}
