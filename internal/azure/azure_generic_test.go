package azure

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

const acmeSites = "/subscriptions/0f6e2c1a-7b3d-4e5f-9a8c-1d2e3f4a5b6c/resourceGroups/acme-prod/providers/Microsoft.Web/sites/"

func TestAzureWorkloads(t *testing.T) {
	for _, tc := range []struct {
		name string
		app  AppData
		want string
	}{
		{
			name: "an app is a workload running its image, started when its docker log says",
			app: AppData{
				SiteID:        acmeSites + "acme-portal",
				AppName:       "acme-portal",
				AppKind:       "app,linux,container",
				DigestsSource: "logs",
				Digests:       map[string]string{"acmeregistry.azurecr.io/portal:1.9.0": "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"},
				StartedAt:     1764000000,
			},
			want: `[{
				"id": "` + acmeSites + `acme-portal",
				"name": "acme-portal",
				"kind": "app,linux,container",
				"metadata": {"digests_source": "logs"},
				"components": [{
					"name": "acme-portal",
					"artifact": {
						"name": "acmeregistry.azurecr.io/portal:1.9.0",
						"fingerprint": "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"
					}
				}],
				"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
			}]`,
		},
		{
			name: "an app whose digest is the registry's is one instance with no start time, as the typed report sends 0",
			app: AppData{
				SiteID:        acmeSites + "acme-admin",
				AppName:       "acme-admin",
				AppKind:       "app,linux,container",
				DigestsSource: "acr",
				Digests:       map[string]string{"acmeregistry.azurecr.io/admin:0.4.1": "454af071d9d46a4e952f573a409985bb066840dbc5bbf538fd577360a06a7a33"},
				StartedAt:     0,
			},
			want: `[{
				"id": "` + acmeSites + `acme-admin",
				"name": "acme-admin",
				"kind": "app,linux,container",
				"metadata": {"digests_source": "acr"},
				"components": [{
					"name": "acme-admin",
					"artifact": {
						"name": "acmeregistry.azurecr.io/admin:0.4.1",
						"fingerprint": "454af071d9d46a4e952f573a409985bb066840dbc5bbf538fd577360a06a7a33"
					}
				}],
				"instances": [{}]
			}]`,
		},
		{
			name: "an app whose docker log gave no digest is sent unidentified, not left out",
			app: AppData{
				SiteID:        acmeSites + "acme-portal",
				AppName:       "acme-portal",
				AppKind:       "app,linux,container",
				DigestsSource: "logs",
				Digests:       map[string]string{"acmeregistry.azurecr.io/portal:1.9.0": ""},
				StartedAt:     0,
			},
			want: `[{
				"id": "` + acmeSites + `acme-portal",
				"name": "acme-portal",
				"kind": "app,linux,container",
				"metadata": {"digests_source": "logs"},
				"components": [{
					"name": "acme-portal",
					"artifact": {
						"name": "acmeregistry.azurecr.io/portal:1.9.0",
						"fingerprint": null,
						"unidentified": "no image digest found in the docker log"
					}
				}],
				"instances": [{}]
			}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := json.Marshal(AzureWorkloads([]*AppData{&tc.app}))

			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(actual))
		})
	}
}
