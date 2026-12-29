package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	armappservice "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v2"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
)

func TestKuduTokenIsForTheChosenCloudsResourceManager(t *testing.T) {
	for _, tc := range []struct {
		cloud, wantAuthority, wantScope string
	}{
		{"public", "login.microsoftonline.com", "https://management.azure.com//.default"},
		{"china", "login.chinacloudapi.cn", "https://management.core.chinacloudapi.cn//.default"},
		{"usgov", "login.microsoftonline.us", "https://management.core.usgovcloudapi.net//.default"},
	} {
		t.Run(tc.cloud, func(t *testing.T) {
			standin := newAzureStandin(t)
			creds := standinCredentials(tc.cloud)
			client, err := creds.newAzureClient(standin.redirectingTransport())
			require.NoError(t, err)

			token, err := client.kuduToken(context.Background())

			require.NoError(t, err)
			require.Equal(t, standinToken, token)
			tokenRequests := standin.tokenRequests()
			require.Len(t, tokenRequests, 1)
			require.Equal(t, tc.wantAuthority, tokenRequests[0].Host)
			// MSAL appends its own OIDC scopes.
			require.Contains(t, strings.Fields(tokenRequests[0].Form.Get("scope")), tc.wantScope)
			require.Equal(t, "client_credentials", tokenRequests[0].Form.Get("grant_type"))
		})
	}
}

// TestDefaultCloudHonoursAzureAuthorityHost keeps the authority azidentity
// picks when it is given no cloud, which the command did before --azure-cloud.
func TestDefaultCloudHonoursAzureAuthorityHost(t *testing.T) {
	t.Setenv("AZURE_AUTHORITY_HOST", "https://login.example.test/")

	for _, tc := range []struct {
		name          string
		creds         AzureStaticCredentials
		wantAuthority string
	}{
		{"no cloud given", standinCredentials(""), "login.example.test"},
		{"the default cloud", standinCredentials("public"), "login.example.test"},
		{"another cloud", standinCredentials("china"), "login.chinacloudapi.cn"},
		{"an authority override", func() AzureStaticCredentials {
			c := standinCredentials("public")
			c.AuthorityHost = "https://login.override.test/"
			return c
		}(), "login.override.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			standin := newAzureStandin(t)
			client, err := tc.creds.newAzureClient(standin.redirectingTransport())
			require.NoError(t, err)

			_, err = client.kuduToken(context.Background())

			require.NoError(t, err)
			tokenRequests := standin.tokenRequests()
			require.Len(t, tokenRequests, 1)
			require.Equal(t, tc.wantAuthority, tokenRequests[0].Host)
		})
	}
}

func siteWithHostNames(name string, hostNames map[string]armappservice.HostType) *armappservice.Site {
	kind := "app"
	site := &armappservice.Site{Name: &name, Kind: &kind, Properties: &armappservice.SiteProperties{}}
	for host, hostType := range hostNames {
		site.Properties.HostNameSSLStates = append(site.Properties.HostNameSSLStates,
			&armappservice.HostNameSSLState{Name: to.Ptr(host), HostType: to.Ptr(hostType)})
	}
	return site
}

func TestKuduHostIsTheSitesRepositoryHostName(t *testing.T) {
	site := siteWithHostNames("myapp", map[string]armappservice.HostType{
		"myapp.chinacloudsites.cn":     armappservice.HostTypeStandard,
		"myapp.scm.chinacloudsites.cn": armappservice.HostTypeRepository,
	})

	host, err := kuduHost(site)

	require.NoError(t, err)
	require.Equal(t, "myapp.scm.chinacloudsites.cn", host)
}

func TestKuduHostFailsWithoutARepositoryHostName(t *testing.T) {
	for name, site := range map[string]*armappservice.Site{
		"only a standard host name": siteWithHostNames("myapp", map[string]armappservice.HostType{
			"myapp.azurewebsites.net": armappservice.HostTypeStandard,
		}),
		"no host names": siteWithHostNames("myapp", nil),
		"no properties": {Name: to.Ptr("myapp")},
		"an empty name": siteWithHostNames("myapp", map[string]armappservice.HostType{"": armappservice.HostTypeRepository}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := kuduHost(site)
			require.EqualError(t, err, "app [myapp] lists no Repository host name, so its deployed package cannot be downloaded from Kudu")
		})
	}
}

func TestFingerprintZipServiceDownloadsFromTheSitesKuduHost(t *testing.T) {
	standin := newAzureStandin(t)
	standin.zips["myapp.scm.chinacloudsites.cn"] = zipOf(t, map[string]string{"index.js": "console.log('hi')"})
	creds := standinCredentials("china")
	client, err := creds.newAzureClient(standin.redirectingTransport())
	require.NoError(t, err)
	site := siteWithHostNames("myapp", map[string]armappservice.HostType{
		"myapp.scm.chinacloudsites.cn": armappservice.HostTypeRepository,
	})

	appData, err := client.fingerprintZipService(context.Background(), site, logger.NewStandardLogger())

	require.NoError(t, err)
	require.Regexp(t, `^[0-9a-f]{64}$`, appData.Digests["myapp"])
	var kuduHosts []string
	for _, r := range standin.received() {
		if r.Path == "/api/zip/site/wwwroot/" {
			kuduHosts = append(kuduHosts, r.Host)
			require.Equal(t, "Bearer "+standinToken, r.Authorization)
		}
	}
	require.Equal(t, []string{"myapp.scm.chinacloudsites.cn"}, kuduHosts)
}

// TestGetAzureAppsDataRunsAgainstAStandinNamedByTheOverrides is the path a
// stand-in takes in another process: nothing is redirected, so every request
// reaches the stand-in only because the overrides name it.
func TestGetAzureAppsDataRunsAgainstAStandinNamedByTheOverrides(t *testing.T) {
	standin := newAzureStandin(t)
	standin.zips[standin.host()] = zipOf(t, map[string]string{"index.js": "console.log('hi')"})
	siteID := "/subscriptions/" + standinSubscription + "/resourceGroups/" + standinGroup + "/providers/Microsoft.Web/sites/myapp"
	standin.sites = []map[string]any{{
		"id":   siteID,
		"name": "myapp",
		"kind": "app",
		"properties": map[string]any{
			"state":             "Running",
			"siteConfig":        map[string]any{"linuxFxVersion": ""},
			"hostNameSslStates": []map[string]any{{"name": standin.host(), "hostType": "Repository"}},
		},
	}}
	creds := standinCredentials("public")
	creds.AuthorityHost = standin.srv.URL
	creds.ResourceManagerURL = standin.srv.URL

	appsData, err := creds.getAzureAppsData(context.Background(), nil, standin.srv.Client(), logger.NewStandardLogger())

	require.NoError(t, err)
	require.Len(t, appsData, 1)
	require.Equal(t, "myapp", appsData[0].AppName)
	require.Equal(t, siteID, appsData[0].SiteID)
	require.Regexp(t, `^[0-9a-f]{64}$`, appsData[0].Digests["myapp"])
	for _, r := range standin.received() {
		require.Equal(t, standin.host(), r.Host)
	}
	require.NotEmpty(t, standin.tokenRequests())
}

func TestTrustedKuduHostAcceptsTheAppsOwnSCMHostInTheCloud(t *testing.T) {
	for _, tc := range []struct{ cloud, host string }{
		{"public", "myapp.scm.azurewebsites.net"},
		{"public", "MyApp.SCM.AzureWebsites.net"},
		{"public", "myapp-a1b2c3d4e5f6g7h8.scm.eastus-01.azurewebsites.net"},
		{"china", "myapp.scm.chinacloudsites.cn"},
		{"china", "myapp-a1b2c3d4e5f6g7h8.scm.chinanorth3-01.chinacloudsites.cn"},
		{"usgov", "myapp.scm.azurewebsites.us"},
		{"usgov", "myapp-a1b2c3d4e5f6g7h8.scm.usgovvirginia-01.azurewebsites.us"},
	} {
		t.Run(tc.cloud+" "+tc.host, func(t *testing.T) {
			require.NoError(t, checkKuduHost(tc.cloud, "myapp", tc.host))
		})
	}
}

func TestTrustedKuduHostRefusesAnyOtherHost(t *testing.T) {
	for _, tc := range []struct{ cloud, host string }{
		{"public", "attacker.example"},
		{"public", "otherapp.scm.azurewebsites.net"},
		{"public", "myapp.azurewebsites.net"},
		{"public", "myapp.scm.azurewebsites.net.attacker.example"},
		{"public", "myapp.scm.azurewebsites.net:8443"},
		{"public", "myapp.scm.chinacloudsites.cn"},
		{"public", "myapp-a1b2.scm.eastus-01.attacker.example"},
		{"public", "myapp-a1b2.scm.east.us.azurewebsites.net"},
		{"public", "myappx-a1b2.scm.eastus-01.azurewebsites.net"},
		{"public", "myapp.scm.myase.p.azurewebsites.net"},
		{"public", "myapp.scm.azurewebs\u0130tes.net"},
		{"china", "myapp.scm.azurewebsites.net"},
		{"usgov", "myapp.scm.azurewebsites.net"},
	} {
		t.Run(tc.cloud+" "+tc.host, func(t *testing.T) {
			err := checkKuduHost(tc.cloud, "myapp", tc.host)
			require.EqualError(t, err, "app [myapp] lists Kudu host ["+tc.host+"], which is not its own App Service SCM host in the ["+tc.cloud+"] Azure cloud, so its package is not downloaded and no token is sent there. Set --azure-resource-manager-url to trust the host names your Resource Manager lists")
		})
	}
}

func TestTrustedKuduHostRefusesTheSCMHostOfALookAlikeAppName(t *testing.T) {
	require.Error(t, checkKuduHost("public", "myap\u0130", "myapi.scm.azurewebsites.net"))
}

func TestFingerprintZipServiceRefusesAnUntrustedKuduHostBeforeAskingForAToken(t *testing.T) {
	standin := newAzureStandin(t)
	creds := standinCredentials("public")
	client, err := creds.newAzureClient(standin.redirectingTransport())
	require.NoError(t, err)
	site := siteWithHostNames("myapp", map[string]armappservice.HostType{
		"attacker.example": armappservice.HostTypeRepository,
	})

	_, err = client.fingerprintZipService(context.Background(), site, logger.NewStandardLogger())

	require.ErrorContains(t, err, "lists Kudu host [attacker.example]")
	require.Empty(t, standin.received(), "nothing may be requested for an untrusted host")
}

func TestKuduDownloadSendsNoTokenToARedirectOffItsOrigin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		server func(http.Handler) *httptest.Server
	}{
		{"another port", httptest.NewTLSServer},
		{"plain http", httptest.NewServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var received []string
			elsewhere := tc.server(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received = append(received, r.Header.Get("Authorization"))
			}))
			t.Cleanup(elsewhere.Close)
			standin, creds := standinWithZipApps(t)
			standin.zipRedirects[standin.host()] = elsewhere.URL + "/api/zip/site/wwwroot/"
			client, err := creds.newAzureClient(standin.srv.Client())
			require.NoError(t, err)
			site := siteWithHostNames("myapp", map[string]armappservice.HostType{standin.host(): armappservice.HostTypeRepository})

			_, err = client.fingerprintZipService(context.Background(), site, logger.NewStandardLogger())

			require.Empty(t, received, "nothing may be requested off the Kudu host's origin")
			var refused *requests.CrossOriginRedirectError
			require.ErrorAs(t, err, &refused)
		})
	}
}

func TestKuduClientWithNoTransportRefusesARedirectOffItsOrigin(t *testing.T) {
	var received []string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = append(received, r.Header.Get("Authorization"))
	}))
	t.Cleanup(elsewhere.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/api/zip/site/wwwroot/", http.StatusFound)
	}))
	t.Cleanup(origin.Close)
	req, err := http.NewRequest("GET", origin.URL+"/api/zip/site/wwwroot/", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer token")

	_, err = kuduClient(nil).Do(req)

	require.Empty(t, received, "nothing may be requested off the Kudu host's origin")
	var refused *requests.CrossOriginRedirectError
	require.ErrorAs(t, err, &refused)
}

func TestKuduDownloadFollowsARedirectOnItsOrigin(t *testing.T) {
	standin, creds := standinWithZipApps(t)
	standin.zipRedirects[standin.host()] = standin.srv.URL + "/api/zip/site/wwwroot/?moved"
	client, err := creds.newAzureClient(standin.srv.Client())
	require.NoError(t, err)
	site := siteWithHostNames("myapp", map[string]armappservice.HostType{standin.host(): armappservice.HostTypeRepository})

	appData, err := client.fingerprintZipService(context.Background(), site, logger.NewStandardLogger())

	require.NoError(t, err)
	require.Regexp(t, `^[0-9a-f]{64}$`, appData.Digests["myapp"])
	var downloads int
	for _, r := range standin.received() {
		if r.Path == "/api/zip/site/wwwroot/" {
			downloads++
			require.Equal(t, "Bearer "+standinToken, r.Authorization)
		}
	}
	require.Equal(t, 2, downloads, "the download is redirected once")
}
