package requests

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// IsLoopbackHost reports whether hostname names this machine: localhost or a
// loopback IP address.
func IsLoopbackHost(hostname string) bool {
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(hostname)
	return ip != nil && ip.IsLoopback()
}

type loopbackOnlyKey struct{}

// nonLoopbackDialError is a connection refused by refuseNonLoopbackDial.
// Retrying it would reach the same address.
type nonLoopbackDialError struct {
	hostname string
	address  string
}

func (e *nonLoopbackDialError) Error() string {
	return fmt.Sprintf("refusing to send an http:// request for [%s] to %s, which is not on this machine", e.hostname, e.address)
}

// loopbackOnlyTransport marks each http:// request to a loopback hostname, so
// refuseNonLoopbackDial can hold its connection to this machine. http:// is
// only safe for a credential there, and neither the name localhost nor a proxy
// guarantees that is where the connection ends.
type loopbackOnlyTransport struct {
	next http.RoundTripper
}

func (t *loopbackOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.EqualFold(req.URL.Scheme, "http") && IsLoopbackHost(req.URL.Hostname()) {
		req = req.WithContext(context.WithValue(req.Context(), loopbackOnlyKey{}, req.URL.Hostname()))
	}
	return t.next.RoundTrip(req)
}

// refuseNonLoopbackDial is a net.Dialer ControlContext: it sees the address a
// connection is about to be made to, after DNS and any proxy were applied.
func refuseNonLoopbackDial(ctx context.Context, _, address string, _ syscall.RawConn) error {
	hostname, loopbackOnly := ctx.Value(loopbackOnlyKey{}).(string)
	if !loopbackOnly {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return &nonLoopbackDialError{hostname: hostname, address: address}
}

// loopbackGuardDialer keeps the timeouts of the transport it replaces the
// dialer of (go-cleanhttp's pooled transport).
func loopbackGuardDialer() *net.Dialer {
	return &net.Dialer{
		Timeout:        30 * time.Second,
		KeepAlive:      30 * time.Second,
		ControlContext: refuseNonLoopbackDial,
	}
}

func isNonLoopbackDialError(err error) bool {
	var refused *nonLoopbackDialError
	return errors.As(err, &refused)
}
