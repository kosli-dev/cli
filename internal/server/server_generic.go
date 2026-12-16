package server

import (
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
)

// PathsWorkloads re-shapes the typed paths report into workloads, one per named
// path, so the --generic path sends what the same fingerprinting found.
func PathsWorkloads(spec *PathsSpec, data []*ServerData, hostname string) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, fingerprinted := range data {
		for name, sha := range fingerprinted.Digests {
			workloads = append(workloads, pathWorkload(name, sha, spec.Artifacts[name], fingerprinted.CreationTimestamp, hostname))
		}
	}
	return workloads
}

// pathWorkload is one named path on its host, running its fingerprint.
func pathWorkload(name, sha string, pathSpec ArtifactPathSpec, modified int64, hostname string) envreport.Workload {
	return envreport.Workload{
		ID:   hostname + ":" + pathSpec.Path,
		Name: name,
		Kind: "path",
		Metadata: map[string]any{
			"file.path":          pathSpec.Path,
			"kosli.path.exclude": append([]string{}, pathSpec.Exclude...),
		},
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: name, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{{StartedAt: envreport.UTCTime(time.Unix(modified, 0))}},
	}
}
