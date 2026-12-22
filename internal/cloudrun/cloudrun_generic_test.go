package cloudrun

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"cloud.google.com/go/run/apiv2/runpb"
	"github.com/stretchr/testify/require"
)

const (
	searchSha   = "5a4d5556264a1905a427162b023e586ad4f6a41e263cd8d5f0694b932039e6d2"
	exportSha   = "db3918ded2adbfeb299ca2bdcd163502b83d6ea3f4b2533bdca4d174ef7f2561"
	searchImage = "europe-west1-docker.pkg.dev/acme/svc/search"
	exportImage = "europe-west1-docker.pkg.dev/acme/jobs/export"
)

// clientResolvingNames is a client run with --resolve-names, which finds the tags of
// the search and export images from their digests.
func clientResolvingNames(fake *fakeAPI) *Client {
	return &Client{api: fake, tagResolver: &fakeTagResolver{tags: map[string]string{
		searchImage + "@sha256:" + searchSha: "5.2.0",
		exportImage + "@sha256:" + exportSha: "1.4.0",
	}}}
}

// Two containers can run one image, which Digests holds once, so each container is
// kept with the name its image has in Digests.
func TestListServices_KeepsTheResourceNameAndEachContainersImage(t *testing.T) {
	fake := &fakeAPI{
		services: []*runpb.Service{{
			Name:    svcResource("search"),
			Traffic: []*runpb.TrafficTarget{{Revision: "search-00012-kof", Percent: 100}},
		}},
		revisions: map[string]*runpb.Revision{
			revResource("search", "search-00012-kof"): {
				Name: revResource("search", "search-00012-kof"),
				Containers: []*runpb.Container{
					{Name: "search", Image: searchImage + "@sha256:" + searchSha},
					{Name: "indexer", Image: searchImage + "@sha256:" + searchSha},
				},
			},
		},
	}

	services, err := clientResolvingNames(fake).ListServices(context.Background(), testProject, testRegion)

	require.NoError(t, err)
	require.Len(t, services, 1)
	require.Equal(t, svcResource("search"), services[0].ResourceName)
	require.Len(t, services[0].Revisions, 1)
	require.Equal(t, []Container{
		{Name: "search", Image: searchImage + ":5.2.0"},
		{Name: "indexer", Image: searchImage + ":5.2.0"},
	}, services[0].Revisions[0].Containers)
	require.Equal(t, map[string]string{searchImage + ":5.2.0": searchSha}, services[0].Revisions[0].Digests)
}

func TestCloudRunWorkloads(t *testing.T) {
	const (
		acme       = "projects/acme/locations/europe-west1"
		olderSha   = "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"
		searchTag  = searchImage + ":5.2.0"
		olderTag   = searchImage + ":5.1.0"
		exportTag  = exportImage + ":1.4.0"
		searchComp = `{"name": "search", "artifact": {"name": "` + searchTag + `", "fingerprint": "` + searchSha + `"}}`
	)
	started := time.Date(2025, 11, 24, 16, 0, 0, 0, time.UTC)
	revision := func(name, image, sha string) Revision {
		return Revision{
			Name:       name,
			Containers: []Container{{Name: "search", Image: image}},
			Digests:    map[string]string{image: sha},
			CreatedAt:  started,
		}
	}
	search := func(revisions ...Revision) []Service {
		return []Service{{Name: "search", ResourceName: acme + "/services/search", Revisions: revisions}}
	}

	for _, tc := range []struct {
		name     string
		services []Service
		jobs     []Job
		want     string
	}{
		{
			name:     "a service's instances are its revisions, and a job is one instance with no id",
			services: search(revision("search-00012-kof", searchTag, searchSha)),
			jobs: []Job{{
				Name:         "nightly-export",
				ResourceName: acme + "/jobs/nightly-export",
				Containers:   []Container{{Name: "export", Image: exportTag}},
				Digests:      map[string]string{exportTag: exportSha},
				CreatedAt:    time.Date(2025, 11, 23, 2, 0, 0, 0, time.UTC),
			}},
			want: `[{
				"id": "` + acme + `/services/search",
				"name": "search",
				"kind": "service",
				"components": [` + searchComp + `],
				"instances": [{"id": "search-00012-kof", "started_at": "2025-11-24T16:00:00Z"}]
			}, {
				"id": "` + acme + `/jobs/nightly-export",
				"name": "nightly-export",
				"kind": "job",
				"components": [{"name": "export", "artifact": {"name": "` + exportTag + `", "fingerprint": "` + exportSha + `"}}],
				"instances": [{"started_at": "2025-11-23T02:00:00Z"}]
			}]`,
		},
		{
			name: "only a revision running other images than the first has components of its own",
			services: search(
				revision("search-00012-kof", searchTag, searchSha),
				revision("search-00011-bar", searchTag, searchSha),
				revision("search-00010-dex", olderTag, olderSha),
			),
			want: `[{
				"id": "` + acme + `/services/search",
				"name": "search",
				"kind": "service",
				"components": [` + searchComp + `],
				"instances": [
					{"id": "search-00012-kof", "started_at": "2025-11-24T16:00:00Z"},
					{"id": "search-00011-bar", "started_at": "2025-11-24T16:00:00Z"},
					{"id": "search-00010-dex", "started_at": "2025-11-24T16:00:00Z", "components": [
						{"name": "search", "artifact": {"name": "` + olderTag + `", "fingerprint": "` + olderSha + `"}}
					]}
				]
			}]`,
		},
		{
			name:     "an image whose digest was not resolved is sent unidentified, not left out",
			services: search(revision("search-00012-kof", searchTag, "")),
			want: `[{
				"id": "` + acme + `/services/search",
				"name": "search",
				"kind": "service",
				"components": [{"name": "search", "artifact": {
					"name": "` + searchTag + `",
					"fingerprint": null,
					"unidentified": "image deployed by tag; its registry gave no digest"
				}}],
				"instances": [{"id": "search-00012-kof", "started_at": "2025-11-24T16:00:00Z"}]
			}]`,
		},
		{
			name: "an unnamed container's component has the service's or job's name, as the server refuses an empty one",
			services: []Service{{
				Name:         "search",
				ResourceName: acme + "/services/search",
				Revisions: []Revision{{
					Name:       "search-00012-kof",
					Containers: []Container{{Name: "", Image: searchTag}},
					Digests:    map[string]string{searchTag: searchSha},
					CreatedAt:  started,
				}},
			}},
			jobs: []Job{{
				Name:         "nightly-export",
				ResourceName: acme + "/jobs/nightly-export",
				Containers:   []Container{{Name: "", Image: exportTag}},
				Digests:      map[string]string{exportTag: exportSha},
				CreatedAt:    started,
			}},
			want: `[{
				"id": "` + acme + `/services/search",
				"name": "search",
				"kind": "service",
				"components": [` + searchComp + `],
				"instances": [{"id": "search-00012-kof", "started_at": "2025-11-24T16:00:00Z"}]
			}, {
				"id": "` + acme + `/jobs/nightly-export",
				"name": "nightly-export",
				"kind": "job",
				"components": [{"name": "nightly-export", "artifact": {"name": "` + exportTag + `", "fingerprint": "` + exportSha + `"}}],
				"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
			}]`,
		},
		{
			name:     "a service with no revision has no components and no instances",
			services: search(),
			want: `[{
				"id": "` + acme + `/services/search",
				"name": "search",
				"kind": "service",
				"components": [],
				"instances": []
			}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := json.Marshal(CloudRunWorkloads(tc.services, tc.jobs))

			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(actual))
		})
	}
}

func TestListJobs_KeepsTheResourceNameAndEachContainersImage(t *testing.T) {
	job := jobWithContainers("nightly-export", nil, exportImage+"@sha256:"+exportSha)
	job.Template.Template.Containers[0].Name = "export"

	jobs, err := clientResolvingNames(&fakeAPI{jobs: []*runpb.Job{job}}).ListJobs(context.Background(), testProject, testRegion)

	require.NoError(t, err)
	require.Len(t, jobs, 1)
	require.Equal(t, jobResource("nightly-export"), jobs[0].ResourceName)
	require.Equal(t, []Container{{Name: "export", Image: exportImage + ":1.4.0"}}, jobs[0].Containers)
	require.Equal(t, map[string]string{exportImage + ":1.4.0": exportSha}, jobs[0].Digests)
}
