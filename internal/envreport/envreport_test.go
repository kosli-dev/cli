package envreport

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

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
