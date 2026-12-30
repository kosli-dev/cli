package main

import (
	"context"
	"fmt"
	"time"

	"github.com/kosli-dev/cli/internal/cloudrun"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
)

// The excluded service would be a fourth artifact.
func (suite *SnapshotCloudRunTestSuite) TestSnapshotCloudRunGenericReport() {
	envName := "snapshot-cloud-run-generic-only-env"
	CreateEnv(global.Org, envName, "cloud-run", suite.T())
	useAcmeCloudRun()
	services, jobs := suite.selected("kosli-reporter")
	sendGenericReport(suite.T(), envName, "cloud-run", envreport.FullReport(cloudrun.CloudRunWorkloads(services, jobs)))
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:       "the snapshot holds one artifact per revision and job",
			cmd:        fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:3"}},
		},
	})
}

// The generic report of the services and jobs a typed report has just recorded has the
// same revisions, images and digests, so the server records no second snapshot.
// sendGenericReport never falls back, so its success shows that the server takes the
// generic route.
func (suite *SnapshotCloudRunTestSuite) TestSnapshotCloudRunCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-cloud-run-after-typed-env"
	CreateEnv(global.Org, envName, "cloud-run", suite.T())
	unresolved := "docker.io/acme/cleanup:0.3.1"
	useAcmeCloudRun(cloudrun.Job{
		Name: "weekly-cleanup", ResourceName: "projects/acme/locations/europe-west1/jobs/weekly-cleanup",
		Containers: []cloudrun.Container{{Name: "cleanup", Image: unresolved}},
		Digests:    map[string]string{unresolved: ""},
		CreatedAt:  time.Date(2025, 11, 22, 3, 0, 0, 0, time.UTC),
	})
	services, jobs := suite.selected()
	sendTypedReport(suite.T(), envName, "cloud-run", cloudrun.ToEnvRequest(services, jobs))
	sendGenericReport(suite.T(), envName, "cloud-run", envreport.FullReport(cloudrun.CloudRunWorkloads(services, jobs)))
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot cloud-run reports the same services and jobs",
			cmd:    fmt.Sprintf(`snapshot cloud-run %s --project acme --region europe-west1 %s`, envName, suite.defaultKosliArguments),
			golden: "[5] artifacts were reported to environment " + envName + "\n",
		},
		{
			name:       "the typed report's snapshot holds all five artifacts",
			cmd:        fmt.Sprintf(`get snapshot %s#1 --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:5"}},
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	})
}

// selected is the services and jobs the command reports when it excludes these names.
func (suite *SnapshotCloudRunTestSuite) selected(exclude ...string) ([]cloudrun.Service, []cloudrun.Job) {
	o := &snapshotCloudRunOptions{
		project: "acme", region: "europe-west1",
		resourceFilter: &filters.ResourceFilterOptions{ExcludeNames: exclude},
	}
	services, jobs, err := o.selected(context.Background())
	suite.Require().NoError(err)
	return services, jobs
}

// useAcmeCloudRun supplies a service with its traffic split over two revisions that
// run different images, the kosli-reporter service, a job, and then moreJobs.
func useAcmeCloudRun(moreJobs ...cloudrun.Job) {
	const (
		acme     = "projects/acme/locations/europe-west1"
		registry = "europe-west1-docker.pkg.dev/acme/"
	)
	revision := func(name, container, image, sha string) cloudrun.Revision {
		return cloudrun.Revision{
			Name:       name,
			Containers: []cloudrun.Container{{Name: container, Image: registry + image}},
			Digests:    map[string]string{registry + image: sha},
			CreatedAt:  time.Date(2025, 11, 24, 16, 0, 0, 0, time.UTC),
		}
	}
	services := []cloudrun.Service{
		{
			Name: "search", ResourceName: acme + "/services/search",
			Revisions: []cloudrun.Revision{
				revision("search-00012-kof", "search", "svc/search:5.2.0", "5a4d5556264a1905a427162b023e586ad4f6a41e263cd8d5f0694b932039e6d2"),
				revision("search-00011-bar", "search", "svc/search:5.1.0", "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"),
			},
		},
		{
			Name: "kosli-reporter", ResourceName: acme + "/services/kosli-reporter",
			Revisions: []cloudrun.Revision{
				revision("kosli-reporter-00003-lim", "reporter", "ops/reporter:2.66.0", "454af071d9d46a4e952f573a409985bb066840dbc5bbf538fd577360a06a7a33"),
			},
		},
	}
	export := registry + "jobs/export:1.4.0"
	jobs := append([]cloudrun.Job{{
		Name: "nightly-export", ResourceName: acme + "/jobs/nightly-export",
		Containers: []cloudrun.Container{{Name: "export", Image: export}},
		Digests:    map[string]string{export: "db3918ded2adbfeb299ca2bdcd163502b83d6ea3f4b2533bdca4d174ef7f2561"},
		CreatedAt:  time.Date(2025, 11, 23, 2, 0, 0, 0, time.UTC),
	}}, moreJobs...)
	newCloudRunClient = func(context.Context, bool) (cloudRunLister, error) {
		return stubCloudRunLister{services: services, jobs: jobs}, nil
	}
}
