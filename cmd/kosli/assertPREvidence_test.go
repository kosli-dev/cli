package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
)

const (
	assertedCommit = "b60280bc6e62e2f880f1b63c1e24987664d3bda3"
	assertPRFlags  = " --commit " + assertedCommit + " --org acme --api-token test-token"
)

// azureLocations answers the SDK's discovery call with the routes a pull
// request lookup uses. Ids and templates are the SDK's own.
const azureLocations = `{"count": 4, "value": [
  {"id": "e81700f7-3be2-46de-8624-2eb35882fcaa", "area": "Location", "resourceName": "ResourceAreas", "routeTemplate": "_apis/{resource}/{areaId}", "resourceVersion": 1, "minVersion": "1.0", "maxVersion": "7.1", "releasedVersion": "7.1"},
  {"id": "b3a6eebe-9cf0-49ea-b6cb-1a4c5f5007b0", "area": "git", "resourceName": "pullRequestQuery", "routeTemplate": "{project}/_apis/{area}/repositories/{repositoryId}/{resource}", "resourceVersion": 1, "minVersion": "1.0", "maxVersion": "7.1", "releasedVersion": "7.1"},
  {"id": "52823034-34a8-4576-922c-8d8b77e9e4c4", "area": "git", "resourceName": "commits", "routeTemplate": "{project}/_apis/{area}/repositories/{repositoryId}/pullRequests/{pullRequestId}/{resource}", "resourceVersion": 1, "minVersion": "1.0", "maxVersion": "7.1", "releasedVersion": "7.1"},
  {"id": "4b6702c7-aa35-4b89-9c96-b9abf6d3e540", "area": "git", "resourceName": "reviewers", "routeTemplate": "{project}/_apis/{area}/repositories/{repositoryId}/pullRequests/{pullRequestId}/{resource}/{reviewerId}", "resourceVersion": 1, "minVersion": "1.0", "maxVersion": "7.1", "releasedVersion": "7.1"}
]}`

// newPRProvider serves each reply at the paths that end with its key. A path
// that ends with refused gets a 403, and one with no reply a 404.
func newPRProvider(t *testing.T, replies map[string]string, refused string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if refused != "" && strings.HasSuffix(r.URL.Path, refused) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message": "commits are not readable"}`)
			return
		}
		for suffix, reply := range replies {
			if strings.HasSuffix(r.URL.Path, suffix) {
				_, _ = io.WriteString(w, reply)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAssertPRAzureReadsTheFullEvidence(t *testing.T) {
	replies := map[string]string{
		"/_apis":                   azureLocations,
		"/ResourceAreas":           `{"count": 0, "value": []}`,
		"/pullRequestQuery":        `{"results": [{"` + assertedCommit + `": [{"pullRequestId": 22, "status": "completed", "sourceRefName": "refs/heads/work"}]}]}`,
		"/reviewers":               `{"count": 0, "value": []}`,
		"/pullRequests/22/commits": `{"count": 1, "value": [{"commitId": "` + assertedCommit + `"}]}`,
	}
	command := func(server *httptest.Server) string {
		return "assert pullrequest azure --azure-token test-token --azure-org-url " + server.URL + "/acme --project widgets --repository widgets" + assertPRFlags
	}

	runTestCmd(t, []cmdTestCase{
		{
			name:   "passes when the pull request and its commits can be read",
			cmd:    command(newPRProvider(t, replies, "")),
			golden: "found [1] pull request(s) in Azure DevOps for commit: " + assertedCommit + "\n",
		},
		{
			wantError: true,
			name:      "fails when the pull request's commits can't be read",
			cmd:       command(newPRProvider(t, replies, "/pullRequests/22/commits")),
			golden:    "Error: draining commits for pull request 22: commits are not readable\n",
		},
		{
			wantError: true,
			name:      "fails when the commit has no pull request",
			cmd: command(newPRProvider(t, map[string]string{
				"/_apis":            azureLocations,
				"/ResourceAreas":    `{"count": 0, "value": []}`,
				"/pullRequestQuery": `{"results": [{}]}`,
			}, "")),
			golden: "Error: assert failed: found no pull request(s) in Azure DevOps for commit: " + assertedCommit + "\n",
		},
	})
}

// toServer sends every request to server, whatever host it names.
type toServer struct{ server *url.URL }

func (s toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host, req.Host = s.server.Scheme, s.server.Host, s.server.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestAssertPRBitbucketReadsTheFullEvidence(t *testing.T) {
	replies := map[string]string{
		"/commit/" + assertedCommit + "/pullrequests": `{"values": [{"links": {"self": {"href": "https://api.bitbucket.org/2.0/repositories/acme/widgets/pullrequests/7"}}}]}`,
		"/pullrequests/7":         `{"id": 7, "state": "MERGED"}`,
		"/pullrequests/7/commits": `{"values": [{"hash": "` + assertedCommit + `", "date": "2026-03-01T11:00:00+00:00"}]}`,
	}
	keepKosliClient(t)
	for _, tt := range []struct {
		replies map[string]string
		refused string
		test    cmdTestCase
	}{
		{
			replies: replies,
			test: cmdTestCase{
				name:   "passes when the pull request and its commits can be read",
				golden: "found [1] pull request(s) in Bitbucket for commit: " + assertedCommit + "\n",
			},
		},
		{
			replies: replies,
			refused: "/pullrequests/7/commits",
			test: cmdTestCase{
				wantError: true,
				name:      "fails when the pull request's commits can't be read",
				golden:    "Error: commits are not readable\n",
			},
		},
		{
			replies: map[string]string{"/commit/" + assertedCommit + "/pullrequests": `{"values": []}`},
			test: cmdTestCase{
				wantError: true,
				name:      "fails when the commit has no pull request",
				golden:    "Error: assert failed: found no pull request(s) in Bitbucket for commit: " + assertedCommit + "\n",
			},
		},
	} {
		server, err := url.Parse(newPRProvider(t, tt.replies, tt.refused).URL)
		require.NoError(t, err)
		kosliClient = &requests.Client{HttpClient: &http.Client{Transport: toServer{server}}, Logger: logger}
		tt.test.cmd = "assert pullrequest bitbucket --bitbucket-access-token test-token --bitbucket-workspace acme --repository widgets" + assertPRFlags
		runTestCmd(t, []cmdTestCase{tt.test})
	}
}
