package server

import (
	"path/filepath"
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
)

// PathsWorkloads re-shapes the typed paths report into workloads, one per named
// path, so the --generic path sends what the same fingerprinting found. A relative
// path is reported from cwd; cwd is passed in, as hostname is, so that is testable.
func PathsWorkloads(spec *PathsSpec, data []*ServerData, hostname, cwd string) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, fingerprinted := range data {
		for name, sha := range fingerprinted.Digests {
			workloads = append(workloads, pathWorkload(name, sha, spec.Artifacts[name], fingerprinted.CreationTimestamp, hostname, cwd))
		}
	}
	return workloads
}

// pathWorkload is one named path on its host, running its fingerprint. Its id is
// the name, not the path: a spec can name one path twice with different excludes.
func pathWorkload(name, sha string, pathSpec ArtifactPathSpec, modified int64, hostname, cwd string) envreport.Workload {
	path := pathSpec.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	return envreport.Workload{
		ID:   hostname + ":" + name,
		Name: name,
		Kind: "path",
		Metadata: map[string]any{
			"file.path":          path,
			"kosli.path.exclude": append([]string{}, pathSpec.Exclude...),
		},
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: name, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{{StartedAt: envreport.UTCTime(time.Unix(modified, 0))}},
	}
}
