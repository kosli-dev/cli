package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/envreport"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/spf13/cobra"
)

const snapshotDockerShortDesc = `Report a snapshot of running containers from docker host to Kosli.  `

const snapshotDockerLongDesc = snapshotDockerShortDesc + `
The reported data includes container image digests 
and creation timestamps. Containers running images which have not
been pushed to or pulled from a registry will be ignored.`

const snapshotDockerExample = `
# report what is running in a docker host:
kosli snapshot docker yourEnvironmentName \
	--api-token yourAPIToken \
	--org yourOrgName

# report a docker snapshot, creating the environment first if it does not exist:
kosli snapshot docker yourEnvironmentName \
	--auto-environment \
	--environment-description "Production docker host" \
	--api-token yourAPIToken \
	--org yourOrgName`

func newSnapshotDockerCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "docker ENVIRONMENT-NAME",
		Short:   snapshotDockerShortDesc,
		Long:    snapshotDockerLongDesc,
		Example: snapshotDockerExample,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return snapshotDocker(cmd.Context(), args[0])
		},
	}
	addDryRunFlag(cmd)
	return cmd
}

// snapshotDocker reports the host's running containers to envName, leaving out
// those whose image has no digest to report.
func snapshotDocker(ctx context.Context, envName string) error {
	return newSnapshotReporter().reportGenericOrTyped(ctx, envName, "docker", func() (snapshotReports, error) {
		containers, err := runningDockerContainers(ctx)
		if err != nil {
			return snapshotReports{}, err
		}
		return snapshotReports{
			generic:  envreport.FullReport(dockerWorkloads(containers)),
			typed:    &server.ServerEnvRequest{Artifacts: dockerArtifacts(containers)},
			reported: fmt.Sprintf("[%d] containers were reported to environment %s", len(containers), envName),
		}, nil
	})
}

// runningDockerContainers asks the docker host for its containers once, for both reports.
func runningDockerContainers(ctx context.Context) ([]fingerprintedContainer, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, err
	}

	running, err := cli.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}

	return fingerprintContainers(running.Items, dockerImageDigest(ctx), logger)
}

func dockerImageDigest(ctx context.Context) func(imageID string) (string, error) {
	return func(imageID string) (string, error) {
		return digest.DockerImageSha256(ctx, imageID)
	}
}

func dockerArtifactsFromContainers(
	containers []container.Summary,
	getDigest func(imageID string) (string, error),
	logger *log.Logger,
) ([]*server.ServerData, error) {
	result := []*server.ServerData{}
	for _, c := range containers {
		d, err := getDigest(c.Image)
		if err != nil {
			containerName := containerName(c)
			switch {
			case errors.Is(err, digest.ErrRepoDigestUnavailable):
				logger.Info("ignoring container '%s' as it uses an image with no repo digest", containerName)
				continue
			case cerrdefs.IsNotFound(err):
				logger.Warn("ignoring container '%s' as its image is no longer present locally: %v", containerName, err)
				continue
			default:
				return []*server.ServerData{}, err
			}
		}
		result = append(result, &server.ServerData{
			Digests:           map[string]string{c.Image: d},
			CreationTimestamp: c.Created,
		})
	}
	return result, nil
}

func containerName(c container.Summary) string {
	if len(c.Names) == 0 {
		return c.Image
	}
	return strings.TrimPrefix(c.Names[0], "/")
}
