package sonar

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// scanDoneAfter answers the task URL as SonarQube does for a scan that takes
// processing to be processed, and keeps how long after its start each check came.
type scanDoneAfter struct {
	start      time.Time
	processing time.Duration
	checkedAt  []time.Duration
}

func (s *scanDoneAfter) RoundTrip(*http.Request) (*http.Response, error) {
	waited := time.Since(s.start)
	s.checkedAt = append(s.checkedAt, waited)
	body := `{"task":{"id":"task-1","componentKey":"app","status":"IN_PROGRESS"}}`
	if waited >= s.processing {
		body = `{"task":{"id":"task-1","componentKey":"app","status":"SUCCESS","analysisId":"analysis-1"}}`
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

// waitForScan runs GetCETaskData with maxWait seconds on a scan that takes
// processing, in a synctest bubble, so the waits take no time. It returns the
// analysis ID, when the scan was checked, and the error.
func waitForScan(t *testing.T, processing time.Duration, maxWait int) (analysisID string, checkedAt []time.Duration, err error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		scan := &scanDoneAfter{start: time.Now(), processing: processing}
		results := &SonarResults{ServerUrl: "https://sonar.example.com"}
		logger := log.NewLogger(io.Discard, io.Discard, false)

		analysisID, err = GetCETaskData(context.Background(), &http.Client{Transport: scan}, &Project{}, results,
			"https://sonar.example.com/api/ce/task?id=task-1", maxWait, logger)
		checkedAt = scan.checkedAt
	})
	return analysisID, checkedAt, err
}

func TestGetCETaskData_ScanThatFinishesWithinMaxWait_IsPickedUp(t *testing.T) {
	analysisID, checkedAt, err := waitForScan(t, 20*time.Second, 30)

	if err != nil {
		t.Fatalf("expected the scan to be picked up, checked at %v, got: %v", checkedAt, err)
	}
	if analysisID != "analysis-1" {
		t.Errorf("expected analysis-1, got %q", analysisID)
	}
}

func TestGetCETaskData_ScanStillPendingAtMaxWait_WasLastCheckedAtMaxWait(t *testing.T) {
	_, checkedAt, err := waitForScan(t, time.Hour, 30)

	if err == nil || !strings.Contains(err.Error(), "not yet available") {
		t.Fatalf("expected the not-yet-available error, got: %v", err)
	}
	if want := "[0s 1s 3s 7s 12s 17s 22s 27s 30s]"; fmt.Sprint(checkedAt) != want {
		t.Errorf("expected checks at %s, checked at %v", want, checkedAt)
	}
}

// A scan that finishes during the last wait is not reported as still pending.
func TestGetCETaskData_ScanThatFinishesInTheLastSeconds_IsPickedUp(t *testing.T) {
	analysisID, checkedAt, err := waitForScan(t, 29*time.Second, 30)

	if err != nil || analysisID != "analysis-1" {
		t.Fatalf("expected analysis-1, checked at %v, got %q and: %v", checkedAt, analysisID, err)
	}
}

func TestGetCETaskData_ScanThatIsDone_IsReadOnceWithoutWaiting(t *testing.T) {
	_, checkedAt, err := waitForScan(t, 0, 30)

	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(checkedAt) != "[0s]" {
		t.Errorf("expected one check at the start, checked at %v", checkedAt)
	}
}

func TestGetCETaskData_MaxWaitZero_ChecksTheScanOnce(t *testing.T) {
	analysisID, checkedAt, err := waitForScan(t, 0, 0)

	if err != nil {
		t.Fatalf("expected a finished scan to be read, checked at %v, got: %v", checkedAt, err)
	}
	if analysisID != "analysis-1" || len(checkedAt) != 1 {
		t.Errorf("expected one check giving analysis-1, got %q after checks at %v", analysisID, checkedAt)
	}
}

func TestGetCETaskData_CancelledDuringTheWait_ChecksTheScanNoMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scan := &scanDoneAfter{start: time.Now(), processing: time.Hour}
		results := &SonarResults{ServerUrl: "https://sonar.example.com"}
		logger := log.NewLogger(io.Discard, io.Discard, false)
		ctx, cancel := context.WithCancel(context.Background())

		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, err = GetCETaskData(ctx, &http.Client{Transport: scan}, &Project{}, results,
				"https://sonar.example.com/api/ce/task?id=task-1", 600, logger)
		}()
		synctest.Wait()
		require.Len(t, scan.checkedAt, 1)

		cancel()
		<-done

		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, scan.checkedAt, 1, "a cancelled wait checks the scan no more")
	})
}
