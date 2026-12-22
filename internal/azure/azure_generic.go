package azure

import (
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
)

// AzureWorkloads re-shapes the typed azure-apps report into workloads, one per
// app, so the --generic path sends what the same fingerprinting found.
func AzureWorkloads(apps []*AppData) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, app := range apps {
		workloads = append(workloads, azureWorkload(app))
	}
	return workloads
}

// azureWorkload is one app running its image, or its package, as its one instance.
// Both kinds of app have exactly one digest, so the app's name can name its component.
// Only a docker log gives a start time; the server reads the 0 the typed report
// sends without one back from an instance with none.
func azureWorkload(app *AppData) envreport.Workload {
	components := []envreport.Component{}
	for name, sha := range app.Digests {
		components = append(components, envreport.Component{Name: app.AppName, Artifact: azureArtifact(name, sha)})
	}
	instance := envreport.Instance{}
	if app.StartedAt != 0 {
		instance.StartedAt = envreport.UTCTime(time.Unix(app.StartedAt, 0))
	}
	return envreport.Workload{
		ID:         app.SiteID,
		Name:       app.AppName,
		Kind:       app.AppKind,
		Metadata:   map[string]any{"digests_source": app.DigestsSource},
		Components: components,
		Instances:  []envreport.Instance{instance},
	}
}

// azureArtifact is the artifact with this sha, or an unidentified one for the empty
// sha of an app whose docker log gave no digest.
func azureArtifact(name, sha string) envreport.Artifact {
	if sha == "" {
		return envreport.Artifact{Name: name, Unidentified: "no image digest found in the docker log"}
	}
	return envreport.Artifact{Name: name, Fingerprint: &sha}
}
