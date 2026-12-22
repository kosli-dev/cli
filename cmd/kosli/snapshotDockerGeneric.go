package main

import (
	"context"
	"fmt"
	"time"

	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/envreport"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// runGeneric reports the host's running containers as a version 1 report: a
// workload per container, leaving out those the typed report ignores.
func (o *snapshotDockerOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "docker", func() (any, string, error) {
		cli, err := client.New(client.FromEnv)
		if err != nil {
			return nil, "", err
		}
		running, err := cli.ContainerList(context.Background(), client.ContainerListOptions{})
		if err != nil {
			return nil, "", err
		}
		containers, err := fingerprintContainers(running.Items, digest.DockerImageSha256, logger)
		if err != nil {
			return nil, "", err
		}
		workloads := dockerWorkloads(containers)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}

// fingerprintedContainer is a running container and the repo digest of its image.
type fingerprintedContainer struct {
	summary container.Summary
	sha     string
}

// fingerprintContainers pairs each container with its image's sha. It asks the typed
// path about one container at a time, so both reports ignore the same containers,
// and the container's id and name, which the typed report has no place for, are kept.
func fingerprintContainers(
	containers []container.Summary,
	getDigest func(imageID string) (string, error),
	logger *log.Logger,
) ([]fingerprintedContainer, error) {
	result := []fingerprintedContainer{}
	for _, c := range containers {
		artifacts, err := dockerArtifactsFromContainers([]container.Summary{c}, getDigest, logger)
		if err != nil {
			return nil, err
		}
		for _, artifact := range artifacts {
			result = append(result, fingerprintedContainer{summary: c, sha: artifact.Digests[c.Image]})
		}
	}
	return result, nil
}

// dockerWorkloads re-shapes the scanned containers into workloads, one per
// container, as docker has nothing above a container for it to be a copy of.
func dockerWorkloads(containers []fingerprintedContainer) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, c := range containers {
		workloads = append(workloads, dockerWorkload(c))
	}
	return workloads
}

// dockerWorkload is one container running its image, and its own only instance,
// so both have the container's id. Its start is when the container was created, not
// last restarted, as that is the time the typed report sends.
func dockerWorkload(c fingerprintedContainer) envreport.Workload {
	name := containerName(c.summary)
	return envreport.Workload{
		ID:   c.summary.ID,
		Name: name,
		Kind: "container",
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: c.summary.Image, Fingerprint: &c.sha},
		}},
		Instances: []envreport.Instance{{
			ID:        c.summary.ID,
			StartedAt: envreport.UTCTime(time.Unix(c.summary.Created, 0)),
		}},
	}
}
