package requests

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost":             true,
		"LOCALHOST":             true,
		"127.0.0.1":             true,
		"127.0.0.2":             true,
		"::1":                   true,
		"::ffff:127.0.0.1":      true,
		"localho\u017ft":        false,
		"localhost.example.com": false,
		"10.0.0.5":              false,
		"app.kosli.com":         false,
		"":                      false,
	} {
		t.Run(host, func(t *testing.T) {
			require.Equal(t, want, IsLoopbackHost(host))
		})
	}
}

func TestRefuseNonLoopbackDial(t *testing.T) {
	loopbackOnly := context.WithValue(context.Background(), loopbackOnlyKey{}, "localhost")
	for _, tt := range []struct {
		name    string
		ctx     context.Context
		address string
		refused bool
	}{
		{name: "loopback IPv4", ctx: loopbackOnly, address: "127.0.0.1:8001"},
		{name: "loopback IPv6", ctx: loopbackOnly, address: "[::1]:8001"},
		{name: "another address", ctx: loopbackOnly, address: "192.0.2.1:8001", refused: true},
		{name: "another IPv6 address", ctx: loopbackOnly, address: "[2001:db8::1]:8001", refused: true},
		{name: "a request that is not loopback-only", ctx: context.Background(), address: "192.0.2.1:8001"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := refuseNonLoopbackDial(tt.ctx, "tcp", tt.address, nil)
			if tt.refused {
				require.EqualError(t, err, "refusing to send an http:// request for [localhost] to "+tt.address+", which is not on this machine")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// A proxy stands in for a localhost that resolves elsewhere: either way the
// connection for an http://localhost request ends on another machine.
func TestHTTPRequestToLocalhostNeverLeavesTheMachine(t *testing.T) {
	client, err := NewKosliClient("http://192.0.2.1:3128", 3, false, logger.NewStandardLogger())
	require.NoError(t, err)

	start := time.Now()
	_, err = client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: "http://localhost:8001/api/v2/flows/acme", Token: "secret"})

	require.ErrorContains(t, err, "which is not on this machine")
	require.Contains(t, err.Error(), "giving up after 1 attempt(s)")
	require.Less(t, time.Since(start), 2*time.Second, "the refusal must not be retried")
}
