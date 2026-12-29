package server

import (
	"path/filepath"
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
)

// PathsWorkloads re-shapes the typed paths report into workloads, one per named
// path, so the generic route is sent what the same fingerprinting found. The typed
// report needs neither lookup, so one that fails only leaves out what it is for: the
// workloads' ids for getHostname, and a relative path's absolute one for getwd.
func PathsWorkloads(spec *PathsSpec, data []*ServerData, getHostname, getwd func() (string, error)) []envreport.Workload {
	hostname, hostnameErr := getHostname()
	workloads := []envreport.Workload{}
	for _, fingerprinted := range data {
		for name, sha := range fingerprinted.Digests {
			pathSpec := spec.Artifacts[name]
			workload := pathWorkload(name, sha, pathSpec.Exclude, fingerprinted.CreationTimestamp)
			if hostnameErr == nil {
				workload.ID = pathWorkloadID(hostname, name)
			}
			if absolute, err := absolutePath(pathSpec.Path, getwd); err == nil {
				workload.Metadata["file.path"] = absolute
			}
			workloads = append(workloads, workload)
		}
	}
	return workloads
}

// absolutePath is path from the directory getwd gives, which an absolute path does
// not need.
func absolutePath(path string, getwd func() (string, error)) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	cwd, err := getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, path), nil
}

// ServerWorkloads re-shapes the typed server report into workloads, one per path
// found, so the --generic path sends what the same fingerprinting found. The typed
// report names each path by its absolute path, and excludePaths applies to them all.
func ServerWorkloads(data []*ServerData, excludePaths []string, hostname string) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, fingerprinted := range data {
		for path, sha := range fingerprinted.Digests {
			workload := pathWorkload(path, sha, excludePaths, fingerprinted.CreationTimestamp)
			workload.ID = pathWorkloadID(hostname, path)
			workload.Metadata["file.path"] = path
			workloads = append(workloads, workload)
		}
	}
	return workloads
}

// pathWorkloadID tells a name apart from the same one on another host. It has the name,
// not the path: a spec can name one path twice with different excludes.
func pathWorkloadID(hostname, name string) string {
	return hostname + ":" + name
}

// pathWorkload is one named path running its fingerprint; the caller adds the id and
// the path.
func pathWorkload(name, sha string, exclude []string, modified int64) envreport.Workload {
	return envreport.Workload{
		Name: name,
		Kind: "path",
		Metadata: map[string]any{
			"kosli.path.exclude": append([]string{}, exclude...),
		},
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: name, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{{StartedAt: envreport.UTCTime(time.Unix(modified, 0))}},
	}
}
