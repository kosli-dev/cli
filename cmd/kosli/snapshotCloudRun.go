package main

import (
	"context"
	"fmt"
	"io"

	"github.com/kosli-dev/cli/internal/cloudrun"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/spf13/cobra"
)

const snapshotCloudRunShortDesc = `Report a snapshot of Cloud Run services and jobs in a Google Cloud project and region to Kosli.  `
const snapshotCloudRunLongDesc = snapshotCloudRunShortDesc + `
Coverage:

| Deploy method | Container? | Reported | Notes |
|---|---|---|---|
| Cloud Run service (image-deployed) | Yes | ✓ Full | |
| Cloud Run service (source / Buildpacks) | Yes (built for you) | ✓ Full | |
| Cloud Run Job | Yes | ✓ Full | |
| Cloud Run function (Cloud Functions 2nd gen) | Yes (Buildpacks) | ✓ Full | |
| Cloud Functions 1st gen | No (Google packages the source) | ✗ | |
| App Engine Standard | No (gVisor sandbox, not a container) | ✗ | Not currently supported in the CLI. |
| App Engine Flexible | Yes (containers on managed VMs) | ✗ | |
| GKE (Standard / Autopilot) | Yes | ✗ | Use ^kosli snapshot gke^ or ^kosli snapshot k8s^ instead. |
| Cloud Run for Anthos | Yes (knative on GKE) | ✗ | |
| Compute Engine + Container-Optimized OS | Yes (Docker on a VM) | ✗ | |

Each Cloud Run service contributes one artifact per revision in its traffic
configuration. Each Cloud Run Job contributes one artifact, identified by the
image bound to the Job (Jobs do not have a revision/traffic-split model).
Idle Jobs (no currently-running Execution) are included.

GCP authentication uses Application Default Credentials. On a developer
machine, run ^gcloud auth application-default login^; in GCE/GKE/Cloud Run
the metadata server / Workload Identity is used automatically.

The caller needs ^roles/run.viewer^ on the target project. To resolve the
digest of a tag-pinned image it also needs ^artifactregistry.tags.get^ on the
Artifact Registry repository (or the project), and ^--resolve-names^ needs
^artifactregistry.dockerimages.get^. Both are metadata reads: neither grants
permission to pull an image. ^roles/artifactregistry.reader^ also works.
Missing these permissions is non-fatal: tag-pinned artifacts then surface
with empty digests.

Digest resolution covers Artifact Registry (^*-docker.pkg.dev^) and ^gcr.io^
hosts, which Artifact Registry now serves. Images from other registries
(Docker Hub, Quay, ECR, etc.) are reported as-is.

Skip all filtering flags to report every service and every job in the given
project + region. Use ^--include^ and/or ^--include-regex^ to snapshot only a
subset, OR ^--exclude^ and/or ^--exclude-regex^ to omit a subset; include and
exclude are mutually exclusive. Filters apply uniformly to both service and
job names and are case-sensitive.

Pass ^--resolve-names^ to rewrite digest-pinned Service artifact names back
to their deploy-time tags (commit SHA / version) via an Artifact Registry
reverse-lookup. Supported for Artifact Registry (^*-docker.pkg.dev^) and
^gcr.io^ hosts.`

const snapshotCloudRunExample = `
# report every Cloud Run service and job in a project + region:
kosli snapshot cloud-run yourEnvironmentName \
	--project yourGCPProject \
	--region yourGCPRegion \
	--api-token yourAPIToken \
	--org yourOrgName

# report only the named services and jobs:
kosli snapshot cloud-run yourEnvironmentName \
	--project yourGCPProject \
	--region yourGCPRegion \
	--include hello-world,sandman-job \
	--api-token yourAPIToken \
	--org yourOrgName

# report everything except the kosli-reporter job (the Job that runs this command):
kosli snapshot cloud-run yourEnvironmentName \
	--project yourGCPProject \
	--region yourGCPRegion \
	--exclude kosli-reporter \
	--api-token yourAPIToken \
	--org yourOrgName
`

// cloudRunLister is the seam between the command and the GCP client. Tests
// override newCloudRunClient with a stub that returns canned services and
// jobs. Both lookups use the same project/region.
type cloudRunLister interface {
	ListServices(ctx context.Context, project, region string) ([]cloudrun.Service, error)
	ListJobs(ctx context.Context, project, region string) ([]cloudrun.Job, error)
}

var newCloudRunClient = func(ctx context.Context, resolveNames bool) (cloudRunLister, error) {
	return cloudrun.New(ctx, logger, resolveNames)
}

type snapshotCloudRunOptions struct {
	project        string
	region         string
	resolveNames   bool
	resourceFilter *filters.ResourceFilterOptions
	generic        bool
}

func newSnapshotCloudRunCmd(out io.Writer) *cobra.Command {
	o := new(snapshotCloudRunOptions)
	o.resourceFilter = new(filters.ResourceFilterOptions)
	cmd := &cobra.Command{
		Use:     "cloud-run ENVIRONMENT-NAME",
		Short:   snapshotCloudRunShortDesc,
		Long:    snapshotCloudRunLongDesc,
		Example: snapshotCloudRunExample,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if err := RequireGlobalFlags(global, []string{"Org", "ApiToken"}); err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}
			for _, pair := range [][]string{
				{"include", "exclude"},
				{"include", "exclude-regex"},
				{"include-regex", "exclude"},
				{"include-regex", "exclude-regex"},
			} {
				if err := MuXRequiredFlags(cmd, pair, false); err != nil {
					return err
				}
			}
			return o.resourceFilter.Validate()
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVar(&o.project, "project", "", "[required] GCP project ID.")
	cmd.Flags().StringVar(&o.region, "region", "", "[required] GCP region (e.g. europe-west1).")
	cmd.Flags().BoolVar(&o.resolveNames, "resolve-names", false, cloudRunResolveNamesFlag)
	cmd.Flags().StringSliceVar(&o.resourceFilter.IncludeNames, "include", []string{}, cloudRunIncludeFlag)
	cmd.Flags().StringSliceVar(&o.resourceFilter.IncludeNamesRegex, "include-regex", []string{}, cloudRunIncludeRegexFlag)
	cmd.Flags().StringSliceVar(&o.resourceFilter.ExcludeNames, "exclude", []string{}, cloudRunExcludeFlag)
	cmd.Flags().StringSliceVar(&o.resourceFilter.ExcludeNamesRegex, "exclude-regex", []string{}, cloudRunExcludeRegexFlag)
	addGenericFlag(cmd, &o.generic)
	addDryRunFlag(cmd)

	if err := RequireFlags(cmd, []string{"project", "region"}); err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotCloudRunOptions) run(ctx context.Context, args []string) error {
	if o.generic {
		return o.runGeneric(ctx, args)
	}
	envName := args[0]
	return newSnapshotReporter().report(ctx, envName, "cloud-run", func() (any, string, error) {
		services, jobs, err := o.selected()
		if err != nil {
			return nil, "", err
		}
		payload := cloudrun.ToEnvRequest(services, jobs)
		reported := fmt.Sprintf("[%d] artifacts were reported to environment %s", len(payload.Artifacts), envName)
		return payload, reported, nil
	})
}

// selected lists the services and jobs of the project and region that the filters
// keep, warning when they leave out all of them.
func (o *snapshotCloudRunOptions) selected() ([]cloudrun.Service, []cloudrun.Job, error) {
	// compile the filter patterns once, instead of once per service and job
	compiledFilter := o.resourceFilter.Compile()

	ctx := context.Background()
	client, err := newCloudRunClient(ctx, o.resolveNames)
	if err != nil {
		return nil, nil, err
	}
	if closer, ok := client.(io.Closer); ok {
		defer func() { _ = closer.Close() }()
	}
	services, err := client.ListServices(ctx, o.project, o.region)
	if err != nil {
		return nil, nil, cloudrun.Classify(err, o.project, o.region)
	}
	jobs, err := client.ListJobs(ctx, o.project, o.region)
	if err != nil {
		return nil, nil, cloudrun.Classify(err, o.project, o.region)
	}

	filteredServices := make([]cloudrun.Service, 0, len(services))
	for _, svc := range services {
		included, err := compiledFilter.ShouldInclude(svc.Name)
		if err != nil {
			return nil, nil, err
		}
		if included {
			filteredServices = append(filteredServices, svc)
		}
	}
	filteredJobs := make([]cloudrun.Job, 0, len(jobs))
	for _, job := range jobs {
		included, err := compiledFilter.ShouldInclude(job.Name)
		if err != nil {
			return nil, nil, err
		}
		if included {
			filteredJobs = append(filteredJobs, job)
		}
	}
	compiledFilter.WarnIfLeftOutAll(len(services)+len(jobs), len(filteredServices)+len(filteredJobs), "Cloud Run services and jobs", logger)
	return filteredServices, filteredJobs, nil
}
