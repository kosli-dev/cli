package main

import (
	"context"
	"io"
	"testing"

	"github.com/kosli-dev/cli/internal/azure"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

type azureContextKey struct{}

func TestSnapshotAzureAppsHarvestsWithTheCommandsContext(t *testing.T) {
	for name, extra := range map[string][]string{"typed": nil, "generic": {"--generic"}} {
		t.Run(name, func(t *testing.T) {
			var harvestedWith context.Context
			original := getAzureAppsData
			t.Cleanup(func() { getAzureAppsData = original })
			getAzureAppsData = func(_ *azure.AzureStaticCredentials, ctx context.Context, _ *filters.CompiledResourceFilter, _ *log.Logger) ([]*azure.AppData, error) {
				harvestedWith = ctx
				return nil, nil
			}
			args := append([]string{
				"snapshot", "azure", "prod", "--dry-run", "--host", "http://localhost:1", "--org", "acme", "--api-token", "secret",
				"--azure-client-id", "id", "--azure-client-secret", "secret", "--azure-tenant-id", "tenant",
				"--azure-subscription-id", "subscription", "--azure-resource-group-name", "group",
			}, extra...)
			cmd, err := newRootCmd(io.Discard, io.Discard, args)
			require.NoError(t, err)
			cmd.SetArgs(args)

			err = cmd.ExecuteContext(context.WithValue(context.Background(), azureContextKey{}, "the command's"))

			require.NoError(t, err)
			require.NotNil(t, harvestedWith)
			require.Equal(t, "the command's", harvestedWith.Value(azureContextKey{}))
		})
	}
}
