package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/kosli-dev/cli/internal/azure"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/suite"
)

// SnapshotAzureAppsGenericTestSuite reports a supplied set of apps to the local
// server, so it needs no Azure credentials.
type SnapshotAzureAppsGenericTestSuite struct {
	suite.Suite
	args                 string
	origGetAzureAppsData func(*azure.AzureStaticCredentials, context.Context, *filters.CompiledResourceFilter, *log.Logger) ([]*azure.AppData, error)
}

func (suite *SnapshotAzureAppsGenericTestSuite) SetupTest() {
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.args = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)
	suite.origGetAzureAppsData = getAzureAppsData
}

func (suite *SnapshotAzureAppsGenericTestSuite) TearDownTest() {
	getAzureAppsData = suite.origGetAzureAppsData
}

// The server stores the apps a generic report sends as one artifact each.
func (suite *SnapshotAzureAppsGenericTestSuite) TestSnapshotAzureAppsGenericReport() {
	envName := "snapshot-azure-generic-only-env"
	CreateEnv(global.Org, envName, "azure-apps", suite.T())
	sendGenericReport(suite.T(), envName, "azure-apps", envreport.FullReport(azure.AzureWorkloads(acmeAzureApps())))
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:       "the snapshot holds one artifact per app",
			cmd:        fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.args),
			goldenJson: []jsonCheck{{"artifacts", "length:3"}},
		},
	})
}

// The generic report of the apps a typed report has just recorded has the same
// fingerprints, and the same app without one, so the server records no second snapshot.
// sendGenericReport never falls back, so its success shows that the server takes the
// generic route.
func (suite *SnapshotAzureAppsGenericTestSuite) TestSnapshotAzureAppsCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-azure-after-typed-env"
	CreateEnv(global.Org, envName, "azure-apps", suite.T())
	apps := append(acmeAzureApps(), &azure.AppData{
		AppName: "acme-search", AppKind: "app,linux,container", DigestsSource: "logs",
		Digests: map[string]string{"acmeregistry.azurecr.io/search:2.2.0": ""},
	})
	getAzureAppsData = func(*azure.AzureStaticCredentials, context.Context, *filters.CompiledResourceFilter, *log.Logger) ([]*azure.AppData, error) {
		return apps, nil
	}
	sendTypedReport(suite.T(), envName, "azure-apps", &azure.AzureAppsRequest{Artifacts: apps})
	sendGenericReport(suite.T(), envName, "azure-apps", envreport.FullReport(azure.AzureWorkloads(apps)))
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot azure reports the same apps",
			cmd:    fmt.Sprintf(`snapshot azure %s %s %s`, envName, unusedAzureCredentials, suite.args),
			golden: "4 azure apps were reported to environment " + envName + "\n",
		},
		{
			name:       "the typed report's snapshot holds all four apps",
			cmd:        fmt.Sprintf(`get snapshot %s#1 --output json %s`, envName, suite.args),
			goldenJson: []jsonCheck{{"artifacts", "length:4"}},
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.args),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	})
}

const unusedAzureCredentials = "--azure-client-id xxx --azure-client-secret xxx --azure-tenant-id xxx --azure-subscription-id xxx --azure-resource-group-name acme-prod"

// acmeAzureApps is one app of each digests source: a docker log, which also gives a
// start time, a registry, and the package of an app that is not a docker image.
func acmeAzureApps() []*azure.AppData {
	sites := "/subscriptions/0f6e2c1a-7b3d-4e5f-9a8c-1d2e3f4a5b6c/resourceGroups/acme-prod/providers/Microsoft.Web/sites/"
	return []*azure.AppData{
		{
			SiteID: sites + "acme-portal", AppName: "acme-portal", AppKind: "app,linux,container", DigestsSource: "logs",
			Digests:   map[string]string{"acmeregistry.azurecr.io/portal:1.9.0": "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"},
			StartedAt: 1764000000,
		},
		{
			SiteID: sites + "acme-admin", AppName: "acme-admin", AppKind: "app,linux,container", DigestsSource: "acr",
			Digests: map[string]string{"acmeregistry.azurecr.io/admin:0.4.1": "454af071d9d46a4e952f573a409985bb066840dbc5bbf538fd577360a06a7a33"},
		},
		{
			SiteID: sites + "acme-mailer", AppName: "acme-mailer", AppKind: "functionapp,linux", DigestsSource: "kosli-cli",
			Digests: map[string]string{"acme-mailer": "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d"},
		},
	}
}

func TestSnapshotAzureAppsGenericTestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotAzureAppsGenericTestSuite))
}
