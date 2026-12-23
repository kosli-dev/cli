package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/kube"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestSnapshotK8SCancelledDuringTheListingSendsNoReport(t *testing.T) {
	for name, generic := range map[string]bool{"typed": false, "generic": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cluster := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				cancel()
				<-r.Context().Done()
			}))
			t.Cleanup(cluster.Close)
			clientset, err := kubernetes.NewForConfig(&rest.Config{Host: cluster.URL})
			require.NoError(t, err)
			srv, fake := newFakeSnapshotServer(t)
			reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
			o := &snapshotK8SOptions{generic: generic}

			err = o.reportEnvironment(ctx, reporter, &kube.K8SConnection{Clientset: clientset}, "prod", &filters.ResourceFilterOptions{})

			require.ErrorContains(t, err, "context canceled")
			require.Zero(t, recordedCount(fake))
		})
	}
}
