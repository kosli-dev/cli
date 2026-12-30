package requests

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	retryablehttp "github.com/hashicorp/go-retryablehttp"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/version"
)

type FormItem struct {
	Type      string
	FieldName string
	Content   any
}

// FileBytes is a file the caller has already read. Uploading these bytes,
// rather than a path that would be opened again, is what lets a caller promise
// that a checksum it recorded describes the bytes the bucket received.
type FileBytes struct {
	Name string
	Data []byte
}

// HTTPResponse is a wrapper of http.Response with ready-extracted string body
type HTTPResponse struct {
	Body string
	Resp *http.Response
}

// APIError is returned by Do for a non-2xx HTTP response. It carries the HTTP
// status code so callers can distinguish, for example, a 404 from an auth or
// server failure. Its Error() preserves the cleaned server error message, so
// callers that only print the error keep the same behaviour as before.
type APIError struct {
	StatusCode int
	Message    string
	// HasServerMessage records whether the body carried a message the API
	// wrote. False means Message was salvaged from something else, such as a
	// body that was not JSON at all, so it is a rendering rather than a
	// sentence anyone wrote. Only knowable where the body is decoded.
	HasServerMessage bool
	// sentToken is the bearer token of the attempt that got this answer. A
	// retry can carry a newer token from the source than the request
	// started with.
	sentToken string
}

func (e *APIError) Error() string {
	return e.Message
}

type Client struct {
	MaxAPIRetries int
	Debug         bool
	Logger        *logger.Logger
	HttpClient    *http.Client
	usageHost     *url.URL
	usageHeaders  map[string]string
	sourcedToken  string
	tokenSource   func(context.Context) (string, error)
	renewToken    func(ctx context.Context, rejected string) (string, error)
	closeIdle     func()
}

// CloseIdleConnections closes the connections kept open for a next request, so
// that the next request opens a new one. A long-lived process calls it when
// its next request can be a long time away: a kept connection can die meanwhile
// without the client knowing, and a request sent on it waits instead of failing.
func (c *Client) CloseIdleConnections() {
	if c.closeIdle != nil {
		c.closeIdle()
	}
}

// RenewSourcedToken has a request whose sourced token is rejected with a 401
// sent once more, with the token renew gives in place of the one rejected.
// Only a sourced token is renewed: any other may not even be Kosli's.
func (c *Client) RenewSourcedToken(renew func(ctx context.Context, rejected string) (string, error)) {
	c.renewToken = renew
}

// UseTokenSource has every request whose token is token carry instead the
// token source gives as the request is sent. A login's access token runs out
// within minutes, sooner than a long command, which would otherwise go on
// sending the one it started with.
func (c *Client) UseTokenSource(token string, source func(context.Context) (string, error)) {
	c.sourcedToken, c.tokenSource = token, source
}

// withSourcedToken is p with the token the source gives now, when p carries
// the sourced token, and whether it does.
func (c *Client) withSourcedToken(p *RequestParams) (*RequestParams, bool, error) {
	if c.tokenSource == nil || p.DryRun || p.Token == "" || p.Token != c.sourcedToken {
		return p, false, nil
	}
	// Without cancellation: a refresh spends a single-use token, so one cut
	// short loses the stored login.
	token, err := c.tokenSource(context.WithoutCancel(p.Context))
	if err != nil {
		return nil, false, err
	}
	sourced := *p
	sourced.Token = token
	return &sourced, true, nil
}

// sourcedTokenKey marks the context of a request that carries a token from
// the token source.
type sourcedTokenKey struct{}

// prepareRetry gives a retry of a request that carries a token from the
// source what the source gives then: the wait before a retry, a Retry-After
// above all, can outlast the token the request was first sent with.
func (c *Client) prepareRetry(req *http.Request) error {
	if sourced, _ := req.Context().Value(sourcedTokenKey{}).(bool); !sourced || c.tokenSource == nil {
		return nil
	}
	// Without cancellation: a refresh spends a single-use token, so one cut
	// short loses the stored login.
	token, err := c.tokenSource(context.WithoutCancel(req.Context()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// SetUsageHeaders adds headers to every request this client sends to
// kosliHost. The same client also calls registries, VCS providers and storage
// buckets, and those requests never carry them. An unparseable kosliHost
// disables the headers rather than failing the command.
func (c *Client) SetUsageHeaders(kosliHost string, headers map[string]string) {
	host, err := url.Parse(kosliHost)
	if err != nil || host.Hostname() == "" {
		if c.Logger != nil {
			c.Logger.Debug("usage headers disabled: [%s] is not a URL with a host", kosliHost)
		}
		c.usageHost, c.usageHeaders = nil, nil
		return
	}
	c.usageHost, c.usageHeaders = host, headers
}

// usageHeaderTransport applies the usage headers on every hop, because
// http.Client copies a request's headers onto a redirect to another host.
type usageHeaderTransport struct {
	next   http.RoundTripper
	client *Client
}

func (t *usageHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c := t.client
	if len(c.usageHeaders) == 0 {
		return t.next.RoundTrip(req)
	}
	req = req.Clone(req.Context())
	toKosli := sameHost(req.URL, c.usageHost)
	for k, v := range c.usageHeaders {
		if toKosli {
			req.Header.Set(k, v)
		} else {
			req.Header.Del(k)
		}
	}
	return t.next.RoundTrip(req)
}

func sameHost(a, b *url.URL) bool {
	return LowerHost(a.Hostname()) == LowerHost(b.Hostname()) && effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

// CustomLogger wraps log.Logger and implements the Printf method
// It is used as a custom logger for retryableClient
type CustomLogger struct {
	*log.Logger
}

// Printf intercepts the log message and removes the hardcoded [DEBUG] part
func (cl *CustomLogger) Printf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)

	// Remove the hardcoded [DEBUG] prefix if it exists
	msg = strings.TrimPrefix(msg, "[DEBUG]")
	msg = RedactSecurityToken(msg)

	// Call the underlying log.Logger's Printf method with the cleaned message
	cl.Print(msg)
}

func NewKosliClient(httpProxyURL string, maxAPIRetries int, debug bool, logger *logger.Logger) (*Client, error) {
	retryClient := retryablehttp.NewClient()
	retryClient.RetryMax = maxAPIRetries
	retryClient.CheckRetry = customCheckRetry
	retryClient.ErrorHandler = giveUpErrorHandler
	retryClient.Backoff = jitteredBackoff
	if debug {
		retryClient.Logger = &CustomLogger{
			Logger: log.New(os.Stderr, "[debug]", log.Lmsgprefix),
		}
	} else {
		retryClient.Logger = nil // this silences logging each individual attempt
	}

	transport := retryClient.HTTPClient.Transport.(*http.Transport)
	transport.DialContext = loopbackGuardDialer().DialContext
	retryClient.HTTPClient.CheckRedirect = checkMarkedRedirect

	client := retryClient.StandardClient() // return a standard *http.Client from the retryable client
	if httpProxyURL != "" {
		proxyURL, err := url.Parse(httpProxyURL)
		if err != nil {
			return nil, fmt.Errorf("failed to parse proxy URL when creating a Kosli http client: %s", err)
		}
		// client.Transport is already set by retryClient.StandardClient() and we add
		// the proxy to it
		client.Transport.(*retryablehttp.RoundTripper).Client.HTTPClient.Transport.(*http.Transport).Proxy = http.ProxyURL(proxyURL)
	}

	c := &Client{
		MaxAPIRetries: maxAPIRetries,
		Debug:         debug,
		Logger:        logger,
		HttpClient:    client,
		closeIdle:     transport.CloseIdleConnections,
	}
	// Wrapped below the retry client, since its inner http.Client is the one
	// that follows redirects.
	retryClient.PrepareRetry = c.prepareRetry
	retryClient.HTTPClient.Transport = &loopbackOnlyTransport{
		next: &usageHeaderTransport{next: retryClient.HTTPClient.Transport, client: c},
	}
	return c, nil
}

type RequestParams struct {
	// Context is the command's context. Cancelling it aborts the request, and
	// a cancelled request is not retried.
	Context           context.Context
	Method            string
	URL               string
	Payload           any
	Form              []FormItem
	AdditionalHeaders map[string]string
	Username          string
	Password          string
	Token             string
	DryRun            bool
	// DisableConflictRetry stops the client retrying on HTTP 409 for this
	// request. By default 409 is retried (it signals a transient lock
	// conflict), but some endpoints use 409 for a permanent client error
	// (e.g. a duplicate identifier) that should be surfaced immediately.
	DisableConflictRetry bool
}

type contextKey string

const disableConflictRetryKey contextKey = "disableConflictRetry"

func (p *RequestParams) newHTTPRequest() (*http.Request, map[string]any, error) {
	if len(p.AdditionalHeaders) == 0 {
		p.AdditionalHeaders = make(map[string]string)
	}

	var body io.Reader
	var jsonFields map[string]any

	if len(p.Form) > 0 {
		// Multipart form handling (with possible file attachments)
		var contentType string
		var err error
		contentType, body, jsonFields, err = createMultipartRequestBody(p.Form)
		if err != nil {
			return nil, nil, err
		}
		p.AdditionalHeaders["Content-Type"] = contentType
	} else {
		// JSON payload handling
		if p.Method != http.MethodGet {
			jsonBytes, err := json.Marshal(p.Payload)
			if err != nil {
				return nil, nil, err
			}
			body = bytes.NewBuffer(jsonBytes)
		}
	}

	req, err := http.NewRequestWithContext(p.Context, p.Method, p.URL, body)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create %s request to %s : %v", p.Method, p.URL, err)
	}

	if p.DisableConflictRetry {
		req = req.WithContext(context.WithValue(req.Context(), disableConflictRetryKey, true))
	}

	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "Kosli/"+version.GetVersion())

	// Token-based or Basic authentication handling
	if p.Token != "" {
		p.AdditionalHeaders["Authorization"] = fmt.Sprintf("Bearer %s", p.Token)
	} else if p.Username != "" || p.Password != "" {
		req.SetBasicAuth(p.Username, p.Password)
	}

	for k, v := range p.AdditionalHeaders {
		req.Header.Set(k, v)
	}

	return req, jsonFields, nil
}

// createMultipartRequestBody processes a list of FormItem and returns:
// - the multipart form content type
// - request body for the multipart form in the form of bytes.Buffer
// - a map of the JSON fields to log during dry-run
// - error, if any occurred
func createMultipartRequestBody(items []FormItem) (string, *bytes.Buffer, map[string]any, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	defer func() {
		if err := writer.Close(); err != nil {
			// Log warning for cleanup error
			fmt.Printf("warning: failed to close multipart writer: %v\n", err)
		}
	}()

	// Map to store the JSON fields for logging during dry-run
	jsonFields := make(map[string]any)

	for _, item := range items {
		switch item.Type {
		case "field":
			part, err := writer.CreateFormField(item.FieldName)
			if err != nil {
				return "", body, nil, err
			}

			// Marshal the JSON field and add it to the multipart writer
			jsonBytes, err := json.Marshal(item.Content)
			if err != nil {
				return "", body, nil, err
			}
			_, err = part.Write(jsonBytes)
			if err != nil {
				return "", body, nil, err
			}

			// Add the JSON field to jsonFields map for dry-run logging
			jsonFields[item.FieldName] = jsonBytes

		case "file":
			filename, ok := item.Content.(string)
			if !ok {
				return "", body, nil, fmt.Errorf("form item %s: file content must be a path", item.FieldName)
			}
			file, err := os.Open(filename)
			if err != nil {
				return "", body, nil, err
			}
			defer func() {
				if err := file.Close(); err != nil {
					// Log warning for cleanup error
					fmt.Printf("warning: failed to close file %s: %v\n", filename, err)
				}
			}()

			part, err := writer.CreateFormFile(item.FieldName, filepath.Base(filename))
			if err != nil {
				return "", body, nil, err
			}

			_, err = io.Copy(part, file)
			if err != nil {
				return "", body, nil, err
			}

		default:
			// Skipping silently would post a body with a part missing, and a
			// caller that recorded a checksum for that part would never know.
			return "", body, nil, fmt.Errorf("form item %s: unknown type %q", item.FieldName, item.Type)
		}
	}
	contentType := writer.FormDataContentType()

	// Return the content type, the body, and the JSON fields
	return contentType, body, jsonFields, nil
}

// errNoContext reports a request built without the command's context, which
// nothing could cancel.
func errNoContext(url string) error {
	return fmt.Errorf("request to %s has no context", RedactSecurityToken(url))
}

// cancelledError is the error of a request that failed because its context
// ended, or nil when the context is still live. It wraps the context's error,
// so that a caller can match it.
func cancelledError(req *http.Request) error {
	if err := req.Context().Err(); err != nil {
		return fmt.Errorf("%s request to %s: %w", req.Method, RedactSecurityToken(req.URL.String()), err)
	}
	return nil
}

func (c *Client) Do(p *RequestParams) (*HTTPResponse, error) {
	if p.Context == nil {
		return nil, errNoContext(p.URL)
	}
	sent, sourced, err := c.withSourcedToken(p)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(sent, sourced)
	var apiErr *APIError
	if !sourced || c.renewToken == nil || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	// Without cancellation: a refresh spends a single-use token, so one cut
	// short loses the stored login.
	token, err := c.renewToken(context.WithoutCancel(p.Context), apiErr.sentToken)
	if err != nil {
		return nil, err
	}
	renewed := *sent
	renewed.Token = token
	// The headers hold the rejected token, and are the caller's.
	renewed.AdditionalHeaders = maps.Clone(sent.AdditionalHeaders)
	return c.do(&renewed, sourced)
}

// bearerSent is the bearer token of the attempt resp answered, or p's when
// that attempt is not known.
func bearerSent(resp *http.Response, p *RequestParams) string {
	if resp.Request != nil {
		if token, ok := strings.CutPrefix(resp.Request.Header.Get("Authorization"), "Bearer "); ok {
			return token
		}
	}
	return p.Token
}

func (c *Client) do(p *RequestParams, sourced bool) (*HTTPResponse, error) {
	req, jsonFields, err := p.newHTTPRequest()
	if err != nil {
		return nil, fmt.Errorf("failed to create a %s request to %s : %v", p.Method, p.URL, err)
	}
	if sourced {
		req = req.WithContext(context.WithValue(req.Context(), sourcedTokenKey{}, true))
	}

	if p.DryRun {
		c.Logger.Info("############### THIS IS A DRY-RUN  ###############")
		c.Logger.Info("the request would have been sent to: %s", req.URL)

		// log the payload
		err := c.PayloadOutput(req, jsonFields, "this is the payload that would be sent in a real run:")
		if err != nil {
			return nil, err
		}
		return nil, nil
	} else {
		if c.Debug && req.Body != nil {
			// log the payload
			c.Logger.Info("############### PAYLOAD ###############")
			c.Logger.Info("payload sent to: %s %s", req.Method, req.URL)
			err := c.PayloadOutput(req, jsonFields, "this is the payload being sent:")
			if err != nil {
				// Logger.Error is fatal (it exits), which would contradict the
				// message and abort a request only because debug logging of its
				// payload failed. Warn instead, as with the response body below.
				c.Logger.Warn("failed to log payload: %v \nContinuing with the request...", err)
			}
		}
		resp, err := c.HttpClient.Do(req)
		if err != nil {
			if cancelled := cancelledError(req); cancelled != nil {
				return nil, cancelled
			}
			// err from retryable client is detailed enough
			return nil, fmt.Errorf("%w", err)
		}

		defer func() {
			if err := resp.Body.Close(); err != nil {
				c.Logger.Warn("failed to close response body: %v", err)
			}
		}()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			if cancelled := cancelledError(req); cancelled != nil {
				return nil, cancelled
			}
			return nil, fmt.Errorf("failed to read response from %s request to %s : %v", req.Method, req.URL, err)
		}

		c.Logger.Debug("request made to %s and got status %d", req.URL, resp.StatusCode)

		if !isSuccess(resp.StatusCode) {
			if err := refusedElsewhere(req, resp); err != nil {
				return nil, err
			}
			var respBody any
			err := json.Unmarshal([]byte(body), &respBody)
			if err != nil {
				c.Logger.Debug("response body from %s (status %d):\n%s", req.URL, resp.StatusCode, string(body))
				return nil, &APIError{StatusCode: resp.StatusCode, Message: nonJSONErrorMessage(resp.StatusCode, body, c.Debug), sentToken: bearerSent(resp, p)}
			}
			cleanedErrorMessage := ""
			hasServerMessage := false
			if reflect.ValueOf(respBody).Kind() == reflect.String {
				cleanedErrorMessage = respBody.(string)
			} else if reflect.ValueOf(respBody).Kind() == reflect.Map {
				// Error response from kosli application SW contains a "message"
				// Error response from the API schema validation contains a "message" and a list of "errors"
				respBodyMap := respBody.(map[string]any)
				// Only a message that is text counts. A body carrying the key
				// with a null, a number or an object under it has no sentence
				// to pass on, and asserting it into a string would panic the
				// whole CLI rather than report the error it arrived with.
				messageText, isText := respBodyMap["message"].(string)
				if isText {
					hasServerMessage = true
					errors, ok := respBodyMap["errors"]
					if ok {
						cleanedErrorMessage = strings.Split(messageText, "You have requested")[0] +
							": " + fmt.Sprintf("%v", errors)
					} else {
						cleanedErrorMessage = strings.Split(messageText, "You have requested")[0]
					}
				} else {
					cleanedErrorMessage = fmt.Sprintf("%s", respBodyMap)
				}
			}
			return nil, &APIError{
				sentToken:        bearerSent(resp, p),
				StatusCode:       resp.StatusCode,
				Message:          cleanedErrorMessage,
				HasServerMessage: hasServerMessage,
			}
		}
		return &HTTPResponse{string(body), resp}, nil
	}
}

var securityTokenInURL = regexp.MustCompile(`X-Amz-Security-Token=[^&\s]*`)

// RedactSecurityToken blanks the session token in any pre-signed URL in text,
// so a debug log can show where a request went without reproducing the
// credential it carried. The rest of the query stays for debugging.
func RedactSecurityToken(text string) string {
	return securityTokenInURL.ReplaceAllString(text, "X-Amz-Security-Token=<redacted>")
}

// UploadParams is a file sent to a pre-signed URL. The URL carries the
// credentials, so no Kosli token goes with it, and Headers are the signed ones
// the server handed back, sent exactly as given.
type UploadParams struct {
	// Context is the command's context. Cancelling it aborts the upload.
	Context context.Context
	Method  string
	URL     string
	Headers map[string]string
	Body    io.ReadSeeker
	Size    int64
}

// seekCloser keeps Seek visible on a request body. http.NewRequestWithContext wraps a
// plain ReadSeeker in io.NopCloser, which hides it, and the retry client then
// copies the whole body into memory to be able to resend it; with Seek in
// view it rewinds instead.
type seekCloser struct{ io.ReadSeeker }

func (seekCloser) Close() error { return nil }

// Upload sends p.Body to p.URL. The body is streamed, not read into memory,
// and rewound on each retry. A transport error names the URL, so it is
// returned with the session token blanked.
func (c *Client) Upload(p *UploadParams) error {
	if p.Context == nil {
		return errNoContext(p.URL)
	}
	req, err := http.NewRequestWithContext(p.Context, p.Method, p.URL, seekCloser{p.Body})
	if err != nil {
		return fmt.Errorf("failed to create %s request to %s : %v", p.Method, p.URL, err)
	}
	// The retry client rewinds a ReadSeeker on each attempt but leaves the
	// length unknown, and S3 refuses a PUT without Content-Length.
	req.ContentLength = p.Size
	req.Header.Set("User-Agent", "Kosli/"+version.GetVersion())
	for k, v := range p.Headers {
		req.Header.Set(k, v)
	}

	resp, err := c.HttpClient.Do(req)
	if err != nil {
		if cancelled := cancelledError(req); cancelled != nil {
			return cancelled
		}
		return errors.New(RedactSecurityToken(err.Error()))
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			c.Logger.Warn("failed to close response body: %v", err)
		}
	}()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if cancelled := cancelledError(req); cancelled != nil {
			return cancelled
		}
		return fmt.Errorf("failed to read response from %s request to %s : %v", req.Method, RedactSecurityToken(req.URL.String()), err)
	}
	c.Logger.Debug("request made to %s and got status %d", RedactSecurityToken(req.URL.String()), resp.StatusCode)
	if !isSuccess(resp.StatusCode) {
		return &APIError{StatusCode: resp.StatusCode, Message: s3ErrorMessage(resp.StatusCode, body)}
	}
	return nil
}

// s3ErrorMessage renders an S3 error response, which is XML rather than the
// JSON the Kosli API answers with.
func s3ErrorMessage(status int, body []byte) string {
	var s3Error struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if err := xml.Unmarshal(body, &s3Error); err != nil || s3Error.Code == "" {
		return "upload refused with " + HTTPStatus(status)
	}
	return fmt.Sprintf("upload refused with %s: %s: %s", HTTPStatus(status), s3Error.Code, s3Error.Message)
}

func (c *Client) PayloadOutput(req *http.Request, jsonFields map[string]any, message string) error {
	// Check the content type to determine what to log
	contentType := req.Header.Get("Content-Type")
	if strings.Contains(contentType, "multipart/form-data") {
		// Log only the JSON fields for multipart/form-data
		c.Logger.Info("%s", message)
		for key, value := range jsonFields {
			var prettyJSON bytes.Buffer
			if err := json.Indent(&prettyJSON, value.([]byte), "", "    "); err == nil {
				c.Logger.Info("Field: %s, Value: %+v", key, prettyJSON.String())
			} else {
				c.Logger.Info("Field: %s, Value: %+v", key, string(value.([]byte)))
			}
		}
	} else if req.Body != nil {
		// For non-multipart requests, log the full JSON body
		// Create a copy of the body to avoid consuming the original stream
		bodyBytes, err := io.ReadAll(req.Body)
		if err != nil {
			return fmt.Errorf("failed to read request body to %s : %v", req.URL, err)
		}
		// Restore the body for the actual request
		req.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
		// Pretty-print the JSON for human-readable output
		var prettyJSON bytes.Buffer
		if err := json.Indent(&prettyJSON, bodyBytes, "", "    "); err == nil {
			c.Logger.Info("%s \n %+v", message, prettyJSON.String())
		} else {
			c.Logger.Info("%s \n %+v", message, string(bodyBytes))
		}
	}
	return nil
}

// isSuccess accepts only statuses whose body is the whole answer, as every caller
// reads it: a 204 has no body, and a 206 or 207 only part of one.
func isSuccess(status int) bool {
	switch status {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted:
		return true
	}
	return false
}

// nonJSONErrorMessage reports an error response whose body is not JSON, such as
// a proxy's HTML page, by its status: the decoder's complaint about the body
// tells the user nothing.
func nonJSONErrorMessage(status int, body []byte, debug bool) string {
	switch {
	case len(bytes.TrimSpace(body)) == 0:
		return HTTPStatus(status)
	case debug:
		return HTTPStatus(status) + ": the response is not JSON, its body is logged above"
	default:
		return HTTPStatus(status) + ": the response is not JSON, rerun with --debug to log its body"
	}
}

// GaveUpError reports that retries ran out. Status is the last answer's HTTP
// status, or zero when no answer came back, so a caller can tell a server that
// kept refusing from one it could not reach.
type GaveUpError struct {
	Attempts int
	Status   int
	Err      error
}

func (e *GaveUpError) Error() string {
	msg := fmt.Sprintf("giving up after %d attempt(s)", e.Attempts)
	if e.Status != 0 {
		msg += ": " + HTTPStatus(e.Status)
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *GaveUpError) Unwrap() error { return e.Err }

// giveUpErrorHandler keeps the last response's status, which retryablehttp's
// default handler drops. The *url.Error that http.Client wraps it in names the
// method and URL.
func giveUpErrorHandler(resp *http.Response, err error, numTries int) (*http.Response, error) {
	gaveUp := &GaveUpError{Attempts: numTries, Err: err}
	if resp != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		gaveUp.Status = resp.StatusCode
	}
	return nil, gaveUp
}

// HTTPStatus renders a code as "HTTP 409 Conflict", or "HTTP 599" for a code
// with no standard text.
func HTTPStatus(code int) string {
	return strings.TrimSpace(fmt.Sprintf("HTTP %d %s", code, http.StatusText(code)))
}

// jitteredBackoff stretches each wait by a random 0-50%, so clients that failed
// together do not retry in lockstep, without shortening the time before giving up.
// A wait that differs from the plain exponential one came from Retry-After and
// is kept as is.
func jitteredBackoff(minWait, maxWait time.Duration, attempt int, resp *http.Response) time.Duration {
	if wait, ok := conflictRetryAfter(resp); ok {
		wait = min(wait, maxConflictRetryAfter)
		return wait + rand.N(wait/2+1)
	}
	exponential := retryablehttp.DefaultBackoff(minWait, maxWait, attempt, nil)
	if wait := retryablehttp.DefaultBackoff(minWait, maxWait, attempt, resp); wait != exponential {
		return wait
	}
	return min(exponential+rand.N(exponential/2+1), maxWait)
}

// maxConflictRetryAfter bounds the Retry-After of a 409, so a huge value from a
// proxy cannot stall a job, while any wait a server could reasonably ask for is
// honoured.
const maxConflictRetryAfter = time.Minute

// conflictRetryAfter reads the Retry-After the Kosli server sends, in whole
// seconds, with a 409 for a trail it could not lock. retryablehttp reads the
// header only on a 429 or 503. Zero is refused too, since retrying at once is
// what a contended lock can least use.
func conflictRetryAfter(resp *http.Response) (time.Duration, bool) {
	if resp == nil || resp.StatusCode != http.StatusConflict {
		return 0, false
	}
	seconds, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || seconds <= 0 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

func customCheckRetry(ctx context.Context, resp *http.Response, err error) (bool, error) {
	// Get the default retry policy for errors and certain status codes.
	// It will retry on 5xx, 429 (rate limit) and we add 409 (lock conflict) via a custom check.
	if isNonLoopbackDialError(err) || IsCrossOriginRedirectError(err) {
		return false, err
	}
	shouldRetry, retryErr := retryablehttp.DefaultRetryPolicy(ctx, resp, err)
	if retryErr != nil {
		return false, retryErr
	}
	if shouldRetry {
		return true, nil
	}
	// The server gives 409 if we have a lock conflict, so retry — unless the
	// request opted out (some endpoints use 409 for a permanent client error).
	if resp != nil && resp.StatusCode == 409 {
		if disable, ok := ctx.Value(disableConflictRetryKey).(bool); ok && disable {
			return false, nil
		}
		return true, nil
	}
	return false, nil
}
