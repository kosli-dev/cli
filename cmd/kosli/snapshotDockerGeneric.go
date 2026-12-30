package main

import (
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/moby/moby/api/types/container"
)

// fingerprintedContainer is a running container and its artifact in the typed
// report, which holds the repo digest of its image.
type fingerprintedContainer struct {
	summary  container.Summary
	artifact *server.ServerData
}

// fingerprintContainers pairs each container with its typed artifact. It makes the
// artifact of one container at a time, so both reports ignore the same containers,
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
			result = append(result, fingerprintedContainer{summary: c, artifact: artifact})
		}
	}
	return result, nil
}

// dockerArtifacts is the typed report's artifacts, an empty list for a host
// running nothing.
func dockerArtifacts(containers []fingerprintedContainer) []*server.ServerData {
	artifacts := []*server.ServerData{}
	for _, c := range containers {
		artifacts = append(artifacts, c.artifact)
	}
	return artifacts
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
	sha := c.artifact.Digests[c.summary.Image]
	return envreport.Workload{
		ID:   c.summary.ID,
		Name: name,
		Kind: "container",
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: c.summary.Image, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{{
			ID:        c.summary.ID,
			StartedAt: envreport.UTCTime(time.Unix(c.artifact.CreationTimestamp, 0)),
		}},
	}
}
