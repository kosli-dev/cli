package version

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCheckForUpdate_NewVersionAvailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v9.99.0"}`)
	}))
	defer srv.Close()

	notice, err := checkForUpdateWithURL(context.Background(), "v0.1.0", srv.URL)
	assert.NoError(t, err)
	assert.Contains(t, notice, "v9.99.0")
}

func TestCheckForUpdate_AlreadyLatest(t *testing.T) {
	current := "v9.99.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"%s"}`, current)
	}))
	defer srv.Close()

	notice, err := checkForUpdateWithURL(context.Background(), current, srv.URL)
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_NewerThanLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v1.0.0"}`)
	}))
	defer srv.Close()

	// User has a newer version — should NOT show an update notice
	notice, err := checkForUpdateWithURL(context.Background(), "v2.0.0", srv.URL)
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_OptOut(t *testing.T) {
	t.Setenv("KOSLI_NO_UPDATE_CHECK", "1")
	notice, _ := CheckForUpdate(context.Background(), "v0.1.0")
	assert.Empty(t, notice)
}

func TestCheckForUpdate_EmptyVersion(t *testing.T) {
	notice, err := checkForUpdateWithURL(context.Background(), "", "http://should-not-be-called")
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_DevBuild(t *testing.T) {
	// dev builds should be skipped without any HTTP call
	notice, err := checkForUpdateWithURL(context.Background(), "dev", "http://should-not-be-called")
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_DevBuildWithMetadata(t *testing.T) {
	notice, err := checkForUpdateWithURL(context.Background(), "dev+unreleased", "http://should-not-be-called")
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_NetworkError(t *testing.T) {
	notice, err := checkForUpdateWithURL(context.Background(), "v0.1.0", "http://localhost:1") // nothing listening
	assert.NoError(t, err)                                                                     // must be silent
	assert.Empty(t, notice)
}

func TestCheckForUpdate_BadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `not json`)
	}))
	defer srv.Close()

	notice, err := checkForUpdateWithURL(context.Background(), "v0.1.0", srv.URL)
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestCheckForUpdate_Non200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	notice, err := checkForUpdateWithURL(context.Background(), "v0.1.0", srv.URL)
	assert.NoError(t, err)
	assert.Empty(t, notice)
}

func TestSetCheckForUpdateOverride_Race(t *testing.T) {
	t.Setenv("KOSLI_NO_UPDATE_CHECK", "1") // prevent real HTTP calls when override is momentarily nil
	fake := func(string) (string, error) { return "notice", nil }
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = CheckForUpdate(context.Background(), "v1.2.3")
		}()
	}
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			restore := SetCheckForUpdateOverride(fake)
			restore()
		}()
	}
	wg.Wait()
}

func TestCheckForUpdate_EndsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		// Half the limit the check has of its own.
		case <-time.After(updateCheckTimeout / 2):
			t.Error("the check was not ended by the cancellation")
		}
	}))
	defer server.Close()

	notice, err := checkForUpdateWithURL(ctx, "v0.1.0", server.URL)

	assert.NoError(t, err)
	assert.Empty(t, notice)
}
