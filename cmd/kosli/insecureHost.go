package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// validateHost refuses a --host value, which may list several hosts separated
// by commas, unless every host is https or is http to this machine. The API
// token is sent to each host, and http carries it in clear text.
func validateHost(hosts string) error {
	for _, host := range strings.Split(hosts, ",") {
		if !isSecureHost(host) {
			return fmt.Errorf("host [%s] must start with https://. Only localhost and loopback addresses may use http://. Set the host with --host, KOSLI_HOST or 'kosli config --host https://...'", host)
		}
	}
	return nil
}

func isSecureHost(host string) bool {
	u, err := url.Parse(host)
	if err != nil || u.Hostname() == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		return isLoopback(u.Hostname())
	}
	return false
}

func isLoopback(hostname string) bool {
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(hostname)
	return ip != nil && ip.IsLoopback()
}
