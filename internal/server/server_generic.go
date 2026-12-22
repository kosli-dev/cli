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
			pathSpec := spec.Artifacts[name]
			if !filepath.IsAbs(pathSpec.Path) {
				pathSpec.Path = filepath.Join(cwd, pathSpec.Path)
			}
			workloads = append(workloads, pathWorkload(name, sha, pathSpec, fingerprinted.CreationTimestamp, hostname))
		}
	}
	return workloads
}

// ServerWorkloads re-shapes the typed server report into workloads, one per path
// found, so the --generic path sends what the same fingerprinting found. The typed
// report names each path by its absolute path, and excludePaths applies to them all.
func ServerWorkloads(data []*ServerData, excludePaths []string, hostname string) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, fingerprinted := range data {
		for path, sha := range fingerprinted.Digests {
			pathSpec := ArtifactPathSpec{Path: path, Exclude: excludePaths}
			workloads = append(workloads, pathWorkload(path, sha, pathSpec, fingerprinted.CreationTimestamp, hostname))
		}
	}
	return workloads
}

// pathWorkload is one named absolute path on its host, running its fingerprint. Its id
// is the name, not the path: a spec can name one path twice with different excludes.
func pathWorkload(name, sha string, pathSpec ArtifactPathSpec, modified int64, hostname string) envreport.Workload {
	return envreport.Workload{
		ID:   hostname + ":" + name,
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
