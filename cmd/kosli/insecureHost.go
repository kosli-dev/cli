package main

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/kosli-dev/cli/internal/requests"
)

// validateHost refuses a --host value, which may list several hosts separated
// by commas, unless every host is https or is http to this machine. The API
// token is sent to each host, and http carries it in clear text. With an
// --http-proxy, http to this machine is refused too: the request would go to
// the proxy instead.
func validateHost(hosts, httpProxy string) error {
	for _, host := range strings.Split(hosts, ",") {
		u, err := url.Parse(host)
		if err != nil || u.Hostname() == "" {
			return insecureHostError(host)
		}
		switch strings.ToLower(u.Scheme) {
		case "https":
		case "http":
			if !requests.IsLoopbackHost(u.Hostname()) {
				return insecureHostError(host)
			}
			if httpProxy != "" {
				return fmt.Errorf("host [%s] uses http://, which cannot be combined with --http-proxy: the proxy would receive the API token in clear text. Use an https:// host or unset the proxy", host)
			}
		default:
			return insecureHostError(host)
		}
	}
	return nil
}

func insecureHostError(host string) error {
	return fmt.Errorf("host [%s] must start with https://. Only localhost and loopback addresses may use http://. Set the host with --host, KOSLI_HOST or 'kosli config --host https://...'", host)
}
