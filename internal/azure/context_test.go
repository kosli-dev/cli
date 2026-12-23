package azure

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/microsoft/azure-devops-go-api/azuredevops/git"
	"github.com/stretchr/testify/require"
)

// cancellingTransport cancels a context once Azure has answered: the at-th
// request, or the first request cancelOn picks. A request cancelBefore picks
// cancels it before the request is sent.
type cancellingTransport struct {
	inner        policy.Transporter
	cancel       context.CancelFunc
	at           int
	cancelOn     func(*http.Request) bool
	cancelBefore func(*http.Request) bool

	mu       sync.Mutex
	answered int
}

func (c *cancellingTransport) Do(req *http.Request) (*http.Response, error) {
	if c.cancelBefore != nil && c.cancelBefore(req) {
		c.cancel()
	}
	resp, err := c.inner.Do(req)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answered++
	if c.answered == c.at || (c.cancelOn != nil && c.cancelOn(req)) {
		c.cancel()
	}
	return resp, err
}

// standinWithZipApps is a stand-in resource group of running zip apps with
// these names, and the credentials that reach it.
func standinWithZipApps(t *testing.T, names ...string) (*azureStandin, AzureStaticCredentials) {
	t.Helper()
	standin := newAzureStandin(t)
	standin.zips[standin.host()] = zipOf(t, map[string]string{"index.js": "console.log('hi')"})
	for _, name := range names {
		standin.sites = append(standin.sites, map[string]any{
			"id":   "/subscriptions/" + standinSubscription + "/resourceGroups/" + standinGroup + "/providers/Microsoft.Web/sites/" + name,
			"name": name,
			"kind": "app",
			"properties": map[string]any{
				"state":             "Running",
				"siteConfig":        map[string]any{"linuxFxVersion": ""},
				"hostNameSslStates": []map[string]any{{"name": standin.host(), "hostType": "Repository"}},
			},
		})
	}
	creds := standinCredentials("public")
	creds.AuthorityHost = standin.srv.URL
	creds.ResourceManagerURL = standin.srv.URL
	return standin, creds
}

// One app, so its requests are made one after the other and their number is
// the same on every run.
func TestAzureAppsHarvestCancelledAfterAnyAnswerButTheLastReturnsAnError(t *testing.T) {
	harvest := func(ctx context.Context, transport *cancellingTransport) error {
		standin, creds := standinWithZipApps(t, "myapp")
		transport.inner = standin.srv.Client()
		_, err := creds.getAzureAppsData(ctx, nil, transport, logger.NewStandardLogger())
		return err
	}
	uncancelled := &cancellingTransport{}
	require.NoError(t, harvest(context.Background(), uncancelled))
	require.Greater(t, uncancelled.answered, 1)

	for at := 1; at < uncancelled.answered; at++ {
		ctx, cancel := context.WithCancel(context.Background())
		err := harvest(ctx, &cancellingTransport{at: at, cancel: cancel})
		require.ErrorIsf(t, err, context.Canceled, "cancelled after %d of %d answers", at, uncancelled.answered)
	}
}

// Cancelled once the apps are listed, no app is fingerprinted. That must not
// be reported as a resource group with no running apps.
func TestAzureAppsHarvestCancelledAfterTheListingReturnsAnErrorNotAnEmptyResult(t *testing.T) {
	standin, creds := standinWithZipApps(t, "app-a", "app-b", "app-c")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := &cancellingTransport{
		inner:  standin.srv.Client(),
		cancel: cancel,
		cancelOn: func(req *http.Request) bool {
			return strings.HasSuffix(req.URL.Path, "/providers/Microsoft.Web/sites")
		},
	}

	appsData, err := creds.getAzureAppsData(ctx, nil, transport, logger.NewStandardLogger())

	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, appsData)
}

// The download is the last request for an app, so the harvest fails either
// way; what shows that it was cancelled is that it never reached Kudu.
func TestAzureAppPackageIsNotDownloadedOnceCancelled(t *testing.T) {
	standin, creds := standinWithZipApps(t, "myapp")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	isDownload := func(req *http.Request) bool { return strings.HasPrefix(req.URL.Path, "/api/zip/") }
	transport := &cancellingTransport{inner: standin.srv.Client(), cancel: cancel, cancelBefore: isDownload}

	_, err := creds.getAzureAppsData(ctx, nil, transport, logger.NewStandardLogger())

	require.ErrorIs(t, err, context.Canceled)
	for _, request := range standin.received() {
		require.NotContains(t, request.Path, "/api/zip/")
	}
}

func TestAzureDevOpsCallsWithACancelledContextSendNothing(t *testing.T) {
	var requests atomic.Int32
	devops := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(devops.Close)
	config := NewAzureConfig("token", devops.URL, "project", "repository")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	prID := 7

	for name, call := range map[string]func() error{
		"pull requests for a commit": func() error { _, err := config.PullRequestsForCommit(cancelled, "abc123"); return err },
		"pull request evidence":      func() error { _, err := config.PREvidenceForCommitV2(cancelled, "abc123"); return err },
		"pull request approvers":     func() error { _, err := config.GetPullRequestApprovers(cancelled, prID, 2); return err },
		"pull request reviews":       func() error { _, _, err := config.GetPullRequestReviews(cancelled, prID); return err },
		"pull request commits": func() error {
			_, err := config.GetPullRequestCommits(cancelled, git.GitPullRequest{PullRequestId: &prID})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			err := call()
			require.Error(t, err)
			require.Contains(t, fmt.Sprint(err), "context canceled")
			require.Zero(t, requests.Load())
		})
	}
}
