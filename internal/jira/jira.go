package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	jira "github.com/andygrunwald/go-jira"
	"github.com/kosli-dev/cli/internal/logger"
)

// LookupStatus records what a lookup established, which IssueExists cannot: Jira answers
// 404 both for an issue that does not exist and for one the caller may not view, and a
// caller whose credentials Jira rejected may not view any issue. LookupUnverified is the
// zero value, so a path that never reached Jira cannot report an issue as found.
type LookupStatus int

const (
	LookupUnverified LookupStatus = iota
	IssueFound
	// IssueMissing means Jira answered 404 and nothing indicates the credentials were rejected.
	IssueMissing
)

type JiraConfig struct {
	Username string
	APIToken string // API tokens are used in Jira Cloud
	PAT      string // Personal access tokens are used in self-hosted Jira
	BaseURL  string
}

type JiraIssueInfo struct {
	IssueID     string            `json:"issue_id"`
	IssueURL    string            `json:"issue_url"`
	IssueExists bool              `json:"issue_exists"`
	IssueFields *jira.IssueFields `json:"issue_fields,omitempty"`

	// LookupReason always explains a LookupUnverified status, and is empty otherwise.
	// Both fields carry json:"-": the attestation payload stays what the API accepts today.
	LookupStatus LookupStatus `json:"-"`
	LookupReason string       `json:"-"`
}

// NewJiraConfig returns a new JiraConfig
func NewJiraConfig(baseURL, username, apiToken, PAT string) *JiraConfig {
	return &JiraConfig{
		Username: username,
		APIToken: apiToken,
		PAT:      PAT,
		BaseURL:  baseURL,
	}
}

func (jc *JiraConfig) NewJiraClient() (*jira.Client, error) {
	var httpClient *http.Client
	if jc.Username != "" && jc.APIToken != "" {
		// Jira docs: https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/
		// Create a new API token: https://id.atlassian.com/manage-profile/security/api-tokens
		tp := jira.BasicAuthTransport{
			Username: jc.Username,
			Password: jc.APIToken,
		}
		httpClient = tp.Client()
	} else if jc.PAT != "" {
		// See "Using Personal Access Tokens"
		// https://confluence.atlassian.com/enterprise/using-personal-access-tokens-1026032365.html
		tp := jira.BearerAuthTransport{
			Token: jc.PAT,
		}
		httpClient = tp.Client()

	} else {
		return nil, fmt.Errorf("either (username and API token) or personal access token must be provided to create a jira client")
	}

	jiraClient, err := jira.NewClient(httpClient, jc.BaseURL)
	if err != nil {
		return nil, err
	}
	return jiraClient, nil
}

// GetJiraIssueInfo retrieve Jira issue information
// if issue is not found, we still return a JiraIssueInfo object with IssueExists set to false
//
// Callers stop on an error, so a lookup returns one only when it was cancelled, or Jira
// answered with a status other than 404 or a 2xx whose body its client could not decode.
// Everything else is reported through LookupStatus and LookupReason. A cancelled lookup
// established nothing, so it returns no JiraIssueInfo with its error.
func (jc *JiraConfig) GetJiraIssueInfo(ctx context.Context, issueID string, issueFields string, log *logger.Logger) (*JiraIssueInfo, error) {
	issueUrl, err := url.Parse(jc.BaseURL)
	if err != nil {
		return nil, err
	}
	issueUrl = issueUrl.JoinPath("browse", issueID)

	result := &JiraIssueInfo{
		IssueID:     issueID,
		IssueExists: false,
		IssueURL:    issueUrl.String(),
	}

	jiraClient, err := jc.NewJiraClient()
	if err != nil {
		result.LookupReason = err.Error()
		return result, err
	}

	// API will return all fields if the Fields is empty so we default to a non-existing field.
	// The user can use '*all' if they want all
	if issueFields == "" {
		issueFields = "non-existing-key-in-jira-fields"
	}
	queryOptions := jira.GetQueryOptions{
		Fields: issueFields,
	}

	issue, response, err := jiraClient.Issue.GetWithContext(ctx, issueID, &queryOptions)
	// To the cases below, a cancelled request reads as a Jira that does not answer.
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	logLookup(log, issueID, jc.BaseURL, response)

	switch {
	case err == nil:
		result.LookupStatus = IssueFound
		result.IssueExists = true
		if issue != nil && issue.Fields != nil {
			result.IssueFields = issue.Fields
		}
	case response == nil:
		// go-jira returns no response both when it could not build the request - an unusable
		// base URL - and when the request never completed. The wrapped error says which.
		result.LookupReason = fmt.Sprintf("no response from Jira at %s: %s", jc.BaseURL, transportDetail(err))
	case response.StatusCode == http.StatusNotFound:
		if reason, rejected := credentialsRejected(response.Header); rejected {
			result.LookupReason = jc.rejectedReason(reason, "it answered 404 for every issue")
		} else {
			result.LookupStatus = IssueMissing
		}
	case response.StatusCode >= 200 && response.StatusCode <= 299:
		// a decode failure comes back alongside the 2xx it could not read, so Jira did answer,
		// and a redirect to a login page is one way it answers with something else entirely
		if reason, rejected := credentialsRejected(response.Header); rejected {
			result.LookupReason = jc.rejectedReason(reason, "its answer is a page rather than the issue")
		} else {
			result.LookupReason = withDetail(fmt.Sprintf("could not read Jira's answer for issue %s at %s (status %s)",
				issueID, jc.BaseURL, response.Status), errorDetail(err, response))
		}
		return result, &lookupError{message: result.LookupReason, cause: err}
	default:
		message := fmt.Sprintf("looking up Jira issue %s at %s using %s returned %s",
			issueID, jc.BaseURL, jc.authDescription(), response.Status)
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			message += "; the credentials may have expired or been revoked"
		}
		result.LookupReason = withDetail(message, errorDetail(err, response))
		return result, &lookupError{message: result.LookupReason, cause: err}
	}

	return result, nil
}

// logLookup records a lookup at debug level, with the headers that say what the status
// code cannot: whether Jira accepted the credentials.
func logLookup(log *logger.Logger, issueID, baseURL string, response *jira.Response) {
	if log == nil {
		return
	}
	if response == nil {
		log.Debug("looking up Jira issue %s at %s got no response", issueID, baseURL)
		return
	}
	log.Debug("looking up Jira issue %s at %s returned status %d (X-AUSERNAME: %q, X-Seraph-LoginReason: %q)",
		issueID, baseURL, response.StatusCode, response.Header.Get("X-AUSERNAME"), response.Header.Get("X-Seraph-LoginReason"))
}

// credentialsRejected reports whether a response carries positive evidence that Jira did
// not accept the credentials, and a reason to quote in a message.
//
// These headers are Seraph-era: Jira Server and Data Center set them, Jira Cloud has
// historically set them but does not document them as API contract. Their presence is
// trustworthy and their absence proves nothing, so a missing one changes no classification.
func credentialsRejected(header http.Header) (string, bool) {
	if reason := header.Get("X-Seraph-LoginReason"); reason != "" && !strings.EqualFold(reason, "OK") {
		return "X-Seraph-LoginReason: " + reason, true
	}
	if strings.EqualFold(header.Get("X-AUSERNAME"), "anonymous") {
		return "the request was handled as anonymous", true
	}
	return "", false
}

// rejectedReason names credentials Jira did not accept; answered says what it sent instead.
func (jc *JiraConfig) rejectedReason(reason, answered string) string {
	return fmt.Sprintf("Jira did not accept the %s for %s (%s), so %s; the credentials may have expired or been revoked",
		jc.authDescription(), jc.BaseURL, reason, answered)
}

// authDescription names the credentials to renew. The username is included deliberately -
// it is the account the reader has to go and fix - the token and the PAT never are.
func (jc *JiraConfig) authDescription() string {
	if jc.Username != "" && jc.APIToken != "" {
		return fmt.Sprintf("username %s and API token", jc.Username)
	}
	return "personal access token"
}

// lookupError keeps the error Jira's client returned reachable through errors.Is and As
// while presenting a message built for the reader. %w cannot do both: it appends the
// wrapped text, undoing the flattening errorDetail and oneLine apply.
type lookupError struct {
	message string
	cause   error
}

func (e *lookupError) Error() string { return e.message }

func (e *lookupError) Unwrap() error { return e.cause }

// transportDetail reports the cause inside the *url.Error the HTTP client returns, rather
// than its text, which embeds the per-issue request URL. That URL would give every issue in
// a run a different reason for one run-level cause, defeating a caller deduplicating them.
func transportDetail(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return oneLine(urlErr.Err.Error())
	}
	return oneLine(err.Error())
}

// errorDetail extracts what Jira itself said, or "" when it said nothing beyond the status
// the caller already names.
//
// When it cannot quote Jira - an HTML login page, an empty body, JSON that carries nothing
// or does not parse - go-jira reports a generic "request failed ... Status code: N"
// sentence, and for a decode failure the closed-body error too. These land in the message
// text rather than the error chain, out of reach of errors.As, so they are trimmed off it.
// Each trim is a no-op when it misses, so an unrecognised shape costs only a noisier message.
func errorDetail(err error, response *jira.Response) string {
	var jiraErr *jira.Error
	if errors.As(err, &jiraErr) {
		if len(jiraErr.ErrorMessages) > 0 {
			return oneLine(strings.Join(jiraErr.ErrorMessages, "; "))
		}
		if len(jiraErr.Errors) > 0 {
			// sorted and joined: (*jira.Error).Error() returns from inside a range over the
			// map, reporting one arbitrary field and dropping the rest
			fields := make([]string, 0, len(jiraErr.Errors))
			for field, message := range jiraErr.Errors {
				fields = append(fields, field+" - "+message)
			}
			sort.Strings(fields)
			return oneLine(strings.Join(fields, "; "))
		}
	}
	// go-jira puts the sentence behind "<status>: <body>: ", in front of a JSON parse
	// failure, or bare - so it comes off either end, and without the separator
	generic := fmt.Sprintf("request failed. Please analyze the request body for more details. Status code: %d",
		response.StatusCode)
	detail := strings.TrimPrefix(strings.TrimSuffix(err.Error(), generic), generic)
	// the bottom of the chain is the closed-body error for a 2xx go-jira could not decode,
	// and the unmarshal reason for a JSON body it could not parse; both only restate that
	// the body was unreadable, which "could not parse JSON" already says
	cause := err
	for next := errors.Unwrap(cause); next != nil; next = errors.Unwrap(cause) {
		cause = next
	}
	detail = strings.TrimSuffix(detail, ": "+cause.Error())
	detail = strings.TrimRight(detail, ": ")
	return oneLine(strings.TrimLeft(strings.TrimPrefix(detail, response.Status), ": "))
}

func withDetail(message, detail string) string {
	if detail == "" {
		return message
	}
	return message + ": " + detail
}

// oneLine flattens and truncates text taken from a Jira error. go-jira embeds the whole
// response body in the errors it builds, and Jira can answer with an HTML login page.
func oneLine(text string) string {
	flattened := strings.Join(strings.Fields(text), " ")
	const maxRunes = 200
	runes := []rune(flattened)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return flattened
}

const defaultJiraIssueKeyPattern = `\b[A-Z][A-Z0-9_]{1,9}-[0-9]+`

// Compiled once because the default pattern is constant.
var defaultJiraIssueKeyRegexp = regexp.MustCompile(defaultJiraIssueKeyPattern)

// makeJiraIssueKeyPattern builds the regex matching Jira issue keys of the given projects.
// Jira issue keys consist of [project-key]-[sequential-number]; see
// https://support.atlassian.com/jira-software-cloud/docs/what-is-an-issue/#Workingwithissues-Projectandissuekeys
//
// The return value carries three distinct meanings:
//
//   - no project keys at all: the default pattern, matching keys of every project.
//   - at least one usable key: a pattern matching keys of those projects only.
//   - keys given, none of them usable: "", meaning no issue key can match.
//
// The "" case must NOT be compiled directly - the empty pattern matches at every position,
// so compiling it yields the exact opposite of what it means. Use jiraIssueKeyRegexp, which
// maps it to a nil regexp; this function is unexported so that nothing else can get it
// wrong. It is separate from the no-keys case on purpose: answering "these projects all
// turned out to be unusable" with the default pattern would widen a caller who named
// projects to every project, and on an attestation path the keys that widening invents are
// then looked up and attested.
//
// FindJiraIssueKeys uppercases the text before applying the pattern, so the pattern only
// needs to handle uppercase, and the project keys are uppercased here for the same reason.
// Each key is also quoted, so the pattern always compiles whatever the caller passes; a key
// a Jira project could actually have carries no regex metacharacters, so quoting leaves it
// unchanged. Keys are trimmed, and blank ones dropped rather than interpolated: an empty
// alternative reduces the group to nothing and leaves a pattern matching any -[0-9]+, which
// reports a phantom key such as -41284 out of CVE-2026-41284, and a whitespace-only key does
// the same thing one column over, since a space is not a metacharacter for QuoteMeta to
// escape. Trimming also stops " PROJ" from reporting " PROJ-123", which is not a key any
// Jira project has.
func makeJiraIssueKeyPattern(projectKeys []string) string {
	if len(projectKeys) == 0 {
		return defaultJiraIssueKeyPattern
	}
	upper := make([]string, 0, len(projectKeys))
	for _, k := range projectKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		upper = append(upper, regexp.QuoteMeta(strings.ToUpper(k)))
	}
	if len(upper) == 0 {
		return ""
	}
	return `\b(` + strings.Join(upper, "|") + `)-[0-9]+`
}

// jiraIssueKeyRegexp returns the compiled issue key pattern for the given project keys, or
// nil if no issue key can match, which makeJiraIssueKeyPattern reports as "".
//
// A project-key pattern is compiled per call, and cannot panic because
// makeJiraIssueKeyPattern quotes the keys it interpolates. When the pattern is the default
// one, the copy compiled at package level is returned instead.
func jiraIssueKeyRegexp(projectKeys []string) *regexp.Regexp {
	switch pattern := makeJiraIssueKeyPattern(projectKeys); pattern {
	case "":
		return nil
	case defaultJiraIssueKeyPattern:
		return defaultJiraIssueKeyRegexp
	default:
		return regexp.MustCompile(pattern)
	}
}

// FindJiraIssueKeys finds all complete Jira issue keys in text, filtering out
// partial matches from identifiers like dependency versions and CVE-2026-41284.
// Matching is case-insensitive: the text is uppercased before the regex
// is applied, so all returned keys are in canonical uppercase form.
// ambiguousSuffix reports whether a matched key is followed by a hyphenated word,
// which may be either a branch slug or part of an unrelated identifier.
func FindJiraIssueKeys(text string, projectKeys []string) (keys []string, ambiguousSuffix bool) {
	re := jiraIssueKeyRegexp(projectKeys)
	if re == nil {
		return nil, false
	}
	upperText := strings.ToUpper(text)
	seen := make(map[string]struct{})
	var result []string
	for _, location := range re.FindAllStringIndex(upperText, -1) {
		if !hasJiraIssueKeyStartBoundary(upperText, location[0]) {
			continue
		}
		if hasHyphenatedWordSuffix(upperText, location[1]) {
			ambiguousSuffix = true
		}
		if !hasJiraIssueKeyEndBoundary(upperText, location[1]) {
			continue
		}
		key := upperText[location[0]:location[1]]
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}

	sort.Strings(result)
	if len(result) == 0 {
		return nil, ambiguousSuffix
	}
	return result, ambiguousSuffix
}

// hasJiraIssueKeyStartBoundary rejects a key that continues a longer word or dotted name.
// A hyphen is allowed so that branch names like bugfix-PROJ-42 keep matching; dependency
// names like jackson-module-kotlin-3.2.3 are rejected by the end boundary instead.
func hasJiraIssueKeyStartBoundary(text string, start int) bool {
	if start > 0 {
		previous, _ := utf8.DecodeLastRuneInString(text[:start])
		if unicode.IsLetter(previous) || unicode.IsDigit(previous) || strings.ContainsRune("_.", previous) {
			return false
		}
	}
	return true
}

// hasJiraIssueKeyEndBoundary rejects a key whose number continues into a version or a
// multi-segment ID, such as CVE-2026 in CVE-2026-41284 or LIB-1 in LIB-1.2. A hyphen or
// period followed by anything other than a digit is allowed, so branch slugs like
// PROJ-42-add-login and references ending a sentence still match.
func hasJiraIssueKeyEndBoundary(text string, end int) bool {
	if end == len(text) {
		return true
	}
	next, size := utf8.DecodeRuneInString(text[end:])
	if unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' {
		return false
	}
	if (next == '-' || next == '.') && hasDigitAfter(text[end+size:]) {
		return false
	}
	return true
}

func hasHyphenatedWordSuffix(text string, end int) bool {
	if end >= len(text) || text[end] != '-' {
		return false
	}
	next, _ := utf8.DecodeRuneInString(text[end+1:])
	return unicode.IsLetter(next)
}

func hasDigitAfter(text string) bool {
	if text == "" {
		return false
	}
	next, _ := utf8.DecodeRuneInString(text)
	return unicode.IsDigit(next)
}
