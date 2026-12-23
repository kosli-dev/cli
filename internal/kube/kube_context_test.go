package kube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// podListOf is the Kubernetes API's answer to a listing that finds one
// running pod in namespace.
func podListOf(namespace string) string {
	return fmt.Sprintf(`{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"web","namespace":%q},"status":{"phase":"Running"}}]}`, namespace)
}

// connectionTo is a connection to a Kubernetes API served by handler.
func connectionTo(t *testing.T, handler http.HandlerFunc) *K8SConnection {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	require.NoError(t, err)
	return &K8SConnection{clientset}
}

func TestListingPodsWithACancelledContextReturnsAnError(t *testing.T) {
	answersEverything := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/namespaces") {
			_, _ = fmt.Fprint(w, `{"kind":"NamespaceList","apiVersion":"v1","items":[{"metadata":{"name":"a"}}]}`)
			return
		}
		_, _ = fmt.Fprint(w, podListOf("a"))
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for name, filter := range map[string]*filters.ResourceFilterOptions{
		"on cluster scope":       {},
		"in named namespaces":    {IncludeNames: []string{"a", "b"}},
		"in matching namespaces": {IncludeNamesRegex: []string{"^a$"}},
	} {
		t.Run(name, func(t *testing.T) {
			clientset := connectionTo(t, answersEverything)

			podsData, err := clientset.GetPodsData(cancelled, filter, logger.NewStandardLogger())
			require.ErrorContains(t, err, "context canceled")
			require.Empty(t, podsData)

			workloads, err := clientset.GetPodWorkloads(cancelled, filter, logger.NewStandardLogger())
			require.ErrorContains(t, err, "context canceled")
			require.Empty(t, workloads)
		})
	}
}

func TestListingNamespacesWithACancelledContextReturnsAnError(t *testing.T) {
	clientset := connectionTo(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"kind":"NamespaceList","apiVersion":"v1","items":[{"metadata":{"name":"a"}}]}`)
	})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	namespaces, err := clientset.GetClusterNamespaces(cancelled)

	require.ErrorContains(t, err, "context canceled")
	require.Empty(t, namespaces)
}

// Namespace a answers with its pod. The others are still being listed when the
// context is cancelled.
func TestListingPodsCancelledPartWayReturnsAnErrorNotThePodsFoundSoFar(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var answered sync.WaitGroup
	answered.Add(1)
	waiting := make(chan struct{}, 2)
	clientset := connectionTo(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/namespaces/a/") {
			defer answered.Done()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, podListOf("a"))
			return
		}
		waiting <- struct{}{}
		<-r.Context().Done()
	})
	go func() {
		defer cancel()
		answered.Wait()
		for range 2 {
			select {
			case <-waiting:
			case <-time.After(10 * time.Second):
				t.Error("namespaces b and c were not listed at the same time")
				return
			}
		}
	}()

	podsData, err := clientset.GetPodsData(ctx, &filters.ResourceFilterOptions{IncludeNames: []string{"a", "b", "c"}}, logger.NewStandardLogger())

	require.ErrorContains(t, err, "context canceled")
	require.Empty(t, podsData)
}
