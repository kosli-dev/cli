package cloudrun

import (
	"reflect"

	"github.com/kosli-dev/cli/internal/envreport"
)

// CloudRunWorkloads re-shapes the services and jobs the typed report is made from
// into workloads: one per service, then one per job.
func CloudRunWorkloads(services []Service, jobs []Job) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, service := range services {
		workloads = append(workloads, serviceWorkload(service))
	}
	for _, job := range jobs {
		workloads = append(workloads, jobWorkload(job))
	}
	return workloads
}

// serviceWorkload has the components of the service's first revision, and an instance
// per revision; a service with no revision has neither.
func serviceWorkload(service Service) envreport.Workload {
	components := []envreport.Component{}
	if len(service.Revisions) > 0 {
		components = revisionComponents(service.Name, service.Revisions[0])
	}
	instances := []envreport.Instance{}
	for _, revision := range service.Revisions {
		instances = append(instances, revisionInstance(service.Name, revision, components))
	}
	return envreport.Workload{
		ID:         service.ResourceName,
		Name:       service.Name,
		Kind:       KindService,
		Components: components,
		Instances:  instances,
	}
}

// revisionInstance has components of its own only when the revision runs other
// artifacts than its workload's components, as when traffic is split in a rollout.
func revisionInstance(serviceName string, revision Revision, workloadComponents []envreport.Component) envreport.Instance {
	instance := envreport.Instance{ID: revision.Name, StartedAt: envreport.UTCTime(revision.CreatedAt)}
	components := revisionComponents(serviceName, revision)
	if !reflect.DeepEqual(components, workloadComponents) {
		instance.Components = &components
	}
	return instance
}

// revisionComponents is a component per container the revision runs.
func revisionComponents(serviceName string, revision Revision) []envreport.Component {
	return containerComponents(serviceName, revision.Containers, revision.Digests)
}

// jobWorkload is the job as its one instance, which has no id as a job has no revisions.
func jobWorkload(job Job) envreport.Workload {
	return envreport.Workload{
		ID:         job.ResourceName,
		Name:       job.Name,
		Kind:       KindJob,
		Components: containerComponents(job.Name, job.Containers, job.Digests),
		Instances:  []envreport.Instance{{StartedAt: envreport.UTCTime(job.CreatedAt)}},
	}
}

// containerComponents is a component per container, with its image's entry in digests.
// Cloud Run lets a container have no name and the server refuses a component without
// one, so an unnamed container's component is named after its workload.
func containerComponents(workloadName string, containers []Container, digests map[string]string) []envreport.Component {
	components := []envreport.Component{}
	for _, container := range containers {
		name := container.Name
		if name == "" {
			name = workloadName
		}
		components = append(components, envreport.Component{
			Name:     name,
			Artifact: imageArtifact(container.Image, digests[container.Image]),
		})
	}
	return components
}

// imageArtifact is the artifact with this sha, or an unidentified one for the empty
// sha of a tag-pinned image that was not resolved.
func imageArtifact(image, sha string) envreport.Artifact {
	if sha == "" {
		return envreport.Artifact{Name: image, Unidentified: "image deployed by tag; its registry gave no digest"}
	}
	return envreport.Artifact{Name: image, Fingerprint: &sha}
}
