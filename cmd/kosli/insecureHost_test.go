package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateHost(t *testing.T) {
	for _, tt := range []struct {
		name    string
		host    string
		refused string
	}{
		{name: "https", host: "https://app.kosli.com"},
		{name: "https in upper case", host: "HTTPS://app.kosli.com"},
		{name: "several https hosts", host: "https://app.kosli.com,https://second.example"},
		{name: "localhost", host: "http://localhost:8001"},
		{name: "localhost in upper case", host: "HTTP://LOCALHOST:8001"},
		{name: "IPv4 loopback", host: "http://127.0.0.1:18765"},
		{name: "IPv6 loopback", host: "http://[::1]:8001"},
		{name: "http to a remote host", host: "http://kosli.example", refused: "http://kosli.example"},
		{name: "http to a private address", host: "http://10.0.0.5:8001", refused: "http://10.0.0.5:8001"},
		{name: "a name that only starts with localhost", host: "http://localhost.kosli.example", refused: "http://localhost.kosli.example"},
		{name: "one http host among several", host: "https://app.kosli.com,http://other.example", refused: "http://other.example"},
		{name: "no scheme", host: "app.kosli.com", refused: "app.kosli.com"},
		{name: "no scheme with a port", host: "app.kosli.com:443", refused: "app.kosli.com:443"},
		{name: "another scheme", host: "ftp://app.kosli.com", refused: "ftp://app.kosli.com"},
		{name: "https without a host", host: "https://", refused: "https://"},
		{name: "unparseable", host: "http://[::1", refused: "http://[::1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHost(tt.host)
			if tt.refused == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, "host ["+tt.refused+"] must start with https://. Only localhost, 127.0.0.1 and [::1] may use http://")
		})
	}
}

func TestCommandsRefuseAnInsecureHost(t *testing.T) {
	for _, tt := range []struct {
		name    string
		cmd     string
		env     map[string]string
		refused bool
	}{
		{name: "flag", cmd: "list flows --host http://kosli.example --api-token secret --org o", refused: true},
		{name: "env var", cmd: "list flows --api-token secret --org o", env: map[string]string{"KOSLI_HOST": "http://kosli.example"}, refused: true},
		{name: "config file", cmd: "list flows --config-file testdata/config/http-host.yaml --api-token secret --org o", refused: true},
		{name: "dry run", cmd: "create flow f --dry-run --host http://kosli.example --api-token secret --org o", refused: true},
		{name: "no scheme", cmd: "list flows --host kosli.example --api-token secret --org o", refused: true},
		{name: "https", cmd: "version --host https://kosli.example"},
		{name: "local development", cmd: "version --host http://localhost:8001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			_, _, _, _, err := executeCommandC(tt.cmd)
			if tt.refused {
				require.ErrorContains(t, err, "must start with https://")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestMultiHostSendsNothingWhenOneHostIsInsecure(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("[]"))
	}))
	defer server.Close()

	args := []string{"kosli", "list", "flows", "--org", "o",
		"--host=" + server.URL + ",http://other.example", "--api-token=one,two"}
	defer func(original []string) { os.Args = original }(os.Args)
	os.Args = args

	_, _, err := runMultiHost(args)

	require.ErrorContains(t, err, "host [http://other.example] must start with https://")
	require.Zero(t, requests.Load())
}
