// Package regopolicies publishes versioned Rego bundles to Kosli and reads their
// validation back.
package regopolicies

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/kosli-dev/cli/internal/requests"
)

// The statuses a version reports. A version leaves pending exactly once:
// rejected means the policy is at fault, failed means the server is.
const (
	StatusPending  = "pending"
	StatusValid    = "valid"
	StatusRejected = "rejected"
	StatusFailed   = "failed"
)

// PublishRequest leaves an empty Name or Description out, so the server keeps its value.
type PublishRequest struct {
	Identifier  string
	Name        string
	Description string
	InputSchema string
	Comment     string
	Files       map[string]string
}

// Version is one published version of a policy, as the server reports it.
type Version struct {
	Identifier  string  `json:"identifier"`
	Version     int     `json:"version"`
	Status      string  `json:"status"`
	Digest      string  `json:"digest"`
	InputSchema string  `json:"input_schema"`
	Comment     string  `json:"comment"`
	CreatedAt   float64 `json:"created_at"`
	CreatedBy   string  `json:"created_by"`
	// Nil while the version is pending.
	ValidatedAt *float64 `json:"validated_at,omitempty"`
	OPAVersion  string   `json:"opa_version,omitempty"`
	// Set only on a valid version; ParamsSchema only when the policy declares one.
	Entrypoint   string         `json:"entrypoint,omitempty"`
	ParamsSchema map[string]any `json:"params_schema,omitempty"`
	// Set only on a rejected or failed version.
	Error *ValidationError `json:"error,omitempty"`
}

// IsTerminal reports whether the version has left pending, which it does once.
func (v *Version) IsTerminal() bool {
	return v.Status == StatusValid || v.Status == StatusRejected || v.Status == StatusFailed
}

// ValidationError says why a version is not valid. Kind is a plain string because
// the evaluator owns the set, and an unknown kind must still reach the user.
type ValidationError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Client is a Kosli API client scoped to the rego policy endpoints.
type Client struct {
	http   *requests.Client
	host   string
	token  string
	dryRun bool
}

func NewClient(httpClient *requests.Client, host, token string, dryRun bool) *Client {
	return &Client{http: httpClient, host: host, token: token, dryRun: dryRun}
}

// Publish stores the next version of a policy and returns it pending. A dry run
// sends nothing and returns no version.
func (c *Client) Publish(ctx context.Context, org string, request PublishRequest) (*Version, error) {
	endpoint, err := PolicyURL(c.host, org, request.Identifier)
	if err != nil {
		return nil, err
	}

	response, err := c.http.Do(&requests.RequestParams{
		Context: ctx,
		Method:  http.MethodPut,
		URL:     endpoint,
		Token:   c.token,
		DryRun:  c.dryRun,
		// The server re-runs a publish that loses a race, so a 409 here is a
		// refusal to report, not a lock to wait out.
		DisableConflictRetry: true,
		Payload: publishPayload{
			Name:        request.Name,
			Description: request.Description,
			InputSchema: request.InputSchema,
			Comment:     request.Comment,
			Files:       request.Files,
		},
	})
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, nil
	}
	return decodeVersion(response.Body)
}

// GetVersion reads one version of a policy. A pending one is a normal answer,
// not an error.
func (c *Client) GetVersion(ctx context.Context, org, identifier string, version int) (*Version, error) {
	endpoint, err := VersionURL(c.host, org, identifier, version)
	if err != nil {
		return nil, err
	}

	// Not a dry run: a read writes nothing.
	response, err := c.http.Do(&requests.RequestParams{
		Context: ctx,
		Method:  http.MethodGet,
		URL:     endpoint,
		Token:   c.token,
	})
	if err != nil {
		return nil, err
	}
	if response == nil {
		// Do returns no response for a dry-run request.
		return nil, errors.New("no rego policy version was read back")
	}
	return decodeVersion(response.Body)
}

// ListURL is the endpoint that lists the rego policies of an org.
func ListURL(host, org string) (string, error) {
	return url.JoinPath(host, "/api/v2/rego-policies/"+url.PathEscape(org))
}

// PolicyURL escapes the identifier into one path segment. It refuses "." and
// "..", which a URL path resolves however they are escaped.
func PolicyURL(host, org, identifier string) (string, error) {
	switch identifier {
	case "", ".", "..":
		return "", fmt.Errorf("%q is not a valid rego policy identifier", identifier)
	}
	return url.JoinPath(host, "/api/v2/rego-policies/"+url.PathEscape(org)+"/"+url.PathEscape(identifier))
}

// VersionURL is the endpoint of one version of a policy.
func VersionURL(host, org, identifier string, version int) (string, error) {
	endpoint, err := PolicyURL(host, org, identifier)
	if err != nil {
		return "", err
	}
	return url.JoinPath(endpoint, "versions", strconv.Itoa(version))
}

// BundleURL is the endpoint of the gzipped tar of one version's files.
func BundleURL(host, org, identifier string, version int) (string, error) {
	endpoint, err := VersionURL(host, org, identifier, version)
	if err != nil {
		return "", err
	}
	return url.JoinPath(endpoint, "bundle")
}

// The server refuses unknown fields, so the wire shape is stated here exactly.
type publishPayload struct {
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	InputSchema string            `json:"input_schema"`
	Comment     string            `json:"comment"`
	Files       map[string]string `json:"files"`
}

func decodeVersion(body string) (*Version, error) {
	var version Version
	if err := json.Unmarshal([]byte(body), &version); err != nil {
		return nil, fmt.Errorf("failed to parse the rego policy version: %w", err)
	}
	return &version, nil
}
