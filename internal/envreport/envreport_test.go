package envreport

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUTCTime(t *testing.T) {
	t.Run("a start time is sent in UTC, in whole seconds, ending Z", func(t *testing.T) {
		oslo := time.FixedZone("CET", 60*60)
		startedAt := time.Date(2025, 11, 24, 17, 0, 0, 750_000_000, oslo)

		require.Equal(t, "2025-11-24T16:00:00Z", UTCTime(startedAt))
	})
}

func TestFullReport(t *testing.T) {
	t.Run("a full report claims each workload observed, complete for the whole source", func(t *testing.T) {
		billing := Workload{Name: "billing", Components: []Component{}, Instances: []Instance{}}

		actual, err := json.Marshal(FullReport([]Workload{billing}))

		require.NoError(t, err)
		require.JSONEq(t, `{
			"schema_version": "1",
			"scope": {"all": true},
			"claims": [{
				"type": "workload.observed",
				"workload": {"name": "billing", "components": [], "instances": []}
			}]
		}`, string(actual))
	})
}
