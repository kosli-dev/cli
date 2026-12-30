// Package envreport holds the version 1 environment report a snapshot command
// sends to the generic route: workloads, their components and instances.
package envreport

import "time"

// UTCTime is t as the schema's utc_time: UTC, whole seconds, ending Z.
func UTCTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// Report is one version 1 report: claims about workloads, complete for its scope.
type Report struct {
	SchemaVersion string  `json:"schema_version"`
	Scope         Scope   `json:"scope"`
	Claims        []Claim `json:"claims"`
}

// Scope is what a report is complete for; a workload inside it that the
// report does not claim is gone.
type Scope struct {
	All bool `json:"all"`
}

// Claim is one thing a report tells Kosli: that a workload was observed.
type Claim struct {
	Type     string   `json:"type"`
	Workload Workload `json:"workload"`
}

// FullReport is the report that workloads are everything the snapshot
// command looked at, as each run of a snapshot command reports.
func FullReport(workloads []Workload) Report {
	claims := []Claim{}
	for _, workload := range workloads {
		claims = append(claims, Claim{Type: "workload.observed", Workload: workload})
	}
	return Report{SchemaVersion: "1", Scope: Scope{All: true}, Claims: claims}
}

// Workload is what a person deploys and recognises, never a pod or a task.
type Workload struct {
	ID         string         `json:"id,omitempty"`
	Name       string         `json:"name,omitempty"`
	Kind       string         `json:"kind,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	Components []Component    `json:"components"`
	Instances  []Instance     `json:"instances"`
}

// Component is a named slot in a workload, running one artifact.
type Component struct {
	Name     string   `json:"name"`
	Artifact Artifact `json:"artifact"`
}

// Artifact is what a component runs, identified by its fingerprint, or
// unidentified, with a nil fingerprint and the reason why.
type Artifact struct {
	Name         string  `json:"name"`
	Fingerprint  *string `json:"fingerprint"`
	Unidentified string  `json:"unidentified,omitempty"`
}

// Instance is one copy of a whole workload. Components is set only when the
// copy runs other artifacts than its workload, as during a rollout.
type Instance struct {
	ID         string       `json:"id,omitempty"`
	StartedAt  string       `json:"started_at,omitempty"`
	Components *[]Component `json:"components,omitempty"`
}
