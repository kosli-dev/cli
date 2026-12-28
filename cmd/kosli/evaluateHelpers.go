package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/evaluate"
	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/kosli-dev/cli/internal/output"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

// policyFetchTimeout caps how long a remote --policy fetch can take.
var policyFetchTimeout = 10 * time.Second

// policyMaxBytes caps how much of a remote --policy response we read into
// memory. Real Rego policies are kilobytes; this guards against a malicious or
// misconfigured server streaming an unbounded body. 5 * 2^20 (5*1MiB)
const policyMaxBytes = 5 << 20 // 5 MiB

// maxServerSideTrails mirrors the ceiling the evaluations API publishes in its
// OpenAPI schema. Checked here so that a caller naming too many is told which
// limit they crossed, rather than reading it out of a rejected request. Drift
// makes this refuse what the API would accept, so the two are worth comparing
// whenever that schema changes.
const maxServerSideTrails = 100

// maxPolicyBundleFiles mirrors the ceiling the evaluations API publishes on
// the entries in a policy bundle.
const maxPolicyBundleFiles = 100

// serverPolicyMaxBytes mirrors the cap the evaluations API publishes on a
// policy bundle, which counts the names as well as the sources. It is a fifth
// of what a remote --policy read allows, so a policy can be fetched in full
// and still be too big to send; saying so here beats a rejected request.
const serverPolicyMaxBytes = 1 << 20 // 1 MiB

// serverSideWaitOptions is how long a verdict is waited for, and the seam a
// test shrinks it through. It lives here rather than being an override of the
// package default, so a test never reaches into another package's state to set
// it and can never leave a shortened budget behind for whatever runs next.
var serverSideWaitOptions = evaluations.WaitOptions{}

// localPolicyNetworkNote is the help paragraph for the commands that evaluate
// a policy on this machine.
const localPolicyNetworkNote = `

A policy evaluated on this machine cannot reach the network or inspect the machine:
` + "`http.send`" + `, ` + "`net.lookup_ip_addr`" + ` and ` + "`opa.runtime`" + ` are refused, and
` + "`json.match_schema`" + ` does not fetch a schema from another host.

A ` + "`--policy`" + ` file in a git repository, or else below the directory the
command runs in, is refused when a link along it leads outside that repository
or directory: give the path the link leads to instead.`

type commonEvaluateOptions struct {
	flowName     string
	policyRef    string
	output       string
	showInput    bool
	attestations []string
	params       string
	assert       bool
	noAssert     bool
	serverSide   bool
	outputRules  []string
}

func (o *commonEvaluateOptions) addFlags(cmd *cobra.Command, policyDesc string) {
	cmd.Flags().StringVarP(&o.flowName, "flow", "f", "", flowNameFlag)
	cmd.Flags().StringVarP(&o.policyRef, "policy", "p", "", policyDesc)
	cmd.Flags().StringVarP(&o.output, "output", "o", "table", outputFlag)
	cmd.Flags().BoolVar(&o.showInput, "show-input", false, "[optional] Include the policy input data in the output.")
	cmd.Flags().StringSliceVar(&o.attestations, "attestations", nil, "[optional] Limit which attestations are included. Plain name for trail-level, dot-qualified (artifact.name) for artifact-level.")
	cmd.Flags().StringVar(&o.params, "params", "", policyParamsFlag)
	cmd.Flags().BoolVar(&o.assert, "assert", false, "[optional] Exit with a non-zero status when the policy denies. This is the current default; pass --assert to lock it in across future releases.")
	cmd.Flags().BoolVar(&o.noAssert, "no-assert", false, "[optional] Print the result and always exit 0, even when the policy denies. Use when this command feeds another tool as a policy decision point.")
	cmd.Flags().StringSliceVar(&o.outputRules, "output-rule", nil, policyOutputRuleFlag)
	cmd.MarkFlagsMutuallyExclusive("assert", "no-assert")
}

// addServerSideFlag offers the evaluation to the Kosli server instead of
// running it here. Only the trail commands have it, because an evaluation is
// created from trail references and `evaluate input` has none to send.
func (o *commonEvaluateOptions) addServerSideFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&o.serverSide, "server-side", false, serverSideFlag)
}

// assertOnDeny resolves the --assert / --no-assert pair into a single bool.
// Today the default is true (assert); a future major release flips this by
// returning o.assert directly.
func (o *commonEvaluateOptions) assertOnDeny() bool {
	return !o.noAssert
}

func fetchAndEnrichTrail(ctx context.Context, flowName, trailName string, attestations []string) (any, error) {
	trailURL, err := url.JoinPath(global.Host, "api/v2/trails", global.Org, flowName, trailName)
	if err != nil {
		return nil, err
	}

	reqParams := &requests.RequestParams{
		Context: ctx,
		Method:  http.MethodGet,
		URL:     trailURL,
		Token:   global.ApiToken,
	}
	response, err := kosliClient.Do(reqParams)
	if err != nil {
		return nil, err
	}

	var trailData any
	err = json.Unmarshal([]byte(response.Body), &trailData)
	if err != nil {
		return nil, fmt.Errorf("failed to parse trail response: %v", err)
	}

	trailData = evaluate.TransformTrail(trailData)
	trailData = evaluate.FilterAttestations(trailData, attestations)

	ids := evaluate.CollectAttestationIDs(trailData)
	if len(ids) > 0 {
		details := make(map[string]any)
		for _, id := range ids {
			detailURL, err := url.JoinPath(global.Host, "api/v2/attestations", global.Org)
			if err != nil {
				return nil, err
			}
			q := url.Values{}
			q.Set("attestation_id", id)
			detailURL += "?" + q.Encode()
			detailResp, err := kosliClient.Do(&requests.RequestParams{
				Context: ctx,
				Method:  http.MethodGet,
				URL:     detailURL,
				Token:   global.ApiToken,
			})
			if err != nil {
				return nil, fmt.Errorf("failed to fetch attestation detail for %s: %w", id, err)
			}
			var wrapper map[string]any
			if err := json.Unmarshal([]byte(detailResp.Body), &wrapper); err != nil {
				return nil, fmt.Errorf("failed to parse attestation detail for %s: %w", id, err)
			}
			if data, ok := wrapper["data"].([]any); ok && len(data) > 0 {
				if entry, ok := data[0].(map[string]any); ok {
					details[id] = entry
				}
			}
		}
		trailData = evaluate.RehydrateTrail(trailData, details)
	}

	return trailData, nil
}

// loadPolicy reads a Rego policy from a local file path or, when ref starts
// with http:// or https://, fetches it over HTTP. Remote fetches are
// unauthenticated and uncached; callers are responsible for the integrity of
// the source.
func loadPolicy(ctx context.Context, ref string) ([]byte, error) {
	if isRemotePolicyRef(ref) {
		return fetchRemotePolicy(ctx, ref)
	}
	local, err := openPolicyPath(ref)
	if err != nil {
		return nil, err
	}
	defer local.Close()
	if local.isDir {
		return nil, fmt.Errorf("policy path %s is a directory, and --policy takes one file", ref)
	}
	return local.read(policyMaxBytes, fmt.Errorf("policy file %s exceeds %d-byte limit", ref, policyMaxBytes))
}

func isRemotePolicyRef(ref string) bool {
	return strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://")
}

func fetchRemotePolicy(ctx context.Context, remoteURL string) ([]byte, error) {
	if strings.HasPrefix(remoteURL, "http://") {
		logger.Warn("fetching policy over plain HTTP from %s; prefer https://", remoteURL)
	}

	client := &http.Client{
		Timeout:       policyFetchTimeout,
		CheckRedirect: sameHostRedirectPolicy,
	}

	if global != nil && global.HttpProxy != "" {
		proxyURL, err := url.Parse(global.HttpProxy)
		if err != nil {
			return nil, fmt.Errorf("failed to parse --http-proxy %q: %w", global.HttpProxy, err)
		}
		// This builds a fresh http.Transport with Go defaults. If the
		// codebase later adopts a shared transport with custom TLS/dial
		// settings, route policy fetches through it (or clone it) so they
		// inherit those settings.
		client.Transport = &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, remoteURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch policy from %s: %w", remoteURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch policy from %s: %w", remoteURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("failed to fetch policy from %s: %s", remoteURL, requests.HTTPStatus(resp.StatusCode))
	}

	return readRemotePolicy(ctx, remoteURL, resp.Body)
}

func readRemotePolicy(ctx context.Context, remoteURL string, answer io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(answer, policyMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read policy response from %s: %w", remoteURL, err)
	}
	// A cancelled answer can end cleanly though cut short, when the server
	// finishes it while the connection closes.
	if ctx.Err() != nil {
		return nil, fmt.Errorf("failed to read policy response from %s: %w", remoteURL, ctx.Err())
	}
	if int64(len(body)) > policyMaxBytes {
		return nil, fmt.Errorf("policy at %s exceeds %d-byte limit", remoteURL, policyMaxBytes)
	}

	return body, nil
}

// sameHostRedirectPolicy allows redirects only when the target host matches
// the most recent request's host. This blocks an SSRF vector where a trusted
// remote redirects the CLI to an internal address.
func sameHostRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("stopped after %d redirects", len(via))
	}
	if req.URL.Host != via[len(via)-1].URL.Host {
		return fmt.Errorf("cross-host redirect to %s blocked", req.URL.Host)
	}
	return nil
}

func parseParams(raw string) (map[string]any, error) {
	if raw == "" {
		return nil, nil
	}

	var jsonBytes []byte
	if strings.HasPrefix(raw, "@") {
		var err error
		jsonBytes, err = os.ReadFile(raw[1:])
		if err != nil {
			return nil, fmt.Errorf("failed to read --params file: %w", err)
		}
	} else {
		jsonBytes = []byte(raw)
	}

	var params map[string]any
	if err := json.Unmarshal(jsonBytes, &params); err != nil {
		return nil, fmt.Errorf("failed to parse --params: %w", err)
	}
	return params, nil
}

func evaluateAndPrintResult(ctx context.Context, out io.Writer, policyRef string, input map[string]any, outputFormat string, showInput bool, params map[string]any, assertOnDeny bool, outputRules []string) error {
	if err := validateOutputRules(outputRules); err != nil {
		return err
	}

	policySource, err := loadPolicy(ctx, policyRef)
	if err != nil {
		return err
	}

	result, err := evaluate.Evaluate(ctx, string(policySource), input, params, outputRules...)
	if err != nil {
		return err
	}
	if len(outputRules) > 0 && outputFormat == "table" {
		logger.Warn("--output-rule values are only shown with --output json")
	}

	return printEvaluateResult(out, result, input, outputFormat, showInput, params, assertOnDeny, "")
}

// evaluateServerSide asks the Kosli server to evaluate the named trails and
// prints the verdict it answers with. Nothing about the trails is read here:
// the server assembles what the policy sees, which is the point of the flag.
func evaluateServerSide(ctx context.Context, out io.Writer, o *commonEvaluateOptions, trails []evaluations.TrailRef) error {
	if err := o.refuseWhatTheServerCannotDo(); err != nil {
		return err
	}

	return runServerEvaluation(ctx, out, serverEvaluation{
		policyRefs:   []string{o.policyRef},
		params:       o.params,
		trails:       trails,
		output:       o.output,
		assertOnDeny: o.assertOnDeny(),
	})
}

type serverEvaluation struct {
	identifier   string
	version      int64
	policyRefs   []string
	params       string
	trails       []evaluations.TrailRef
	decision     *evaluations.Decision
	output       string
	assertOnDeny bool
}

// runServerEvaluation prints the outcome as the local evaluate trail path does,
// so the two paths print the same bytes for the same verdict.
func runServerEvaluation(ctx context.Context, out io.Writer, spec serverEvaluation) error {
	evaluation, err := awaitServerEvaluation(ctx, spec)
	if err != nil || evaluation == nil {
		return err
	}
	return printEvaluateResult(out, serverVerdict(evaluation.Result), nil,
		spec.output, false, nil, spec.assertOnDeny, evaluation.DecisionAttestationID)
}

// awaitServerEvaluation is shared by every command that evaluates away from
// this machine, so they cannot drift on what they send or on which outcome is
// a verdict. It returns nil after a dry run, which sends nothing.
func awaitServerEvaluation(ctx context.Context, spec serverEvaluation) (*evaluations.Evaluation, error) {
	if len(spec.trails) > maxServerSideTrails {
		return nil, fmt.Errorf("a server-side evaluation takes at most %d trails, got %d",
			maxServerSideTrails, len(spec.trails))
	}

	// Parsed before the policy is read: --params is local and cheap to check,
	// and a remote policy fetched first would be thrown away by a typo in it.
	params, err := parseParams(spec.params)
	if err != nil {
		return nil, err
	}

	var files map[string]string
	if spec.identifier == "" {
		files, err = policyBundle(ctx, spec.policyRefs)
		if err != nil {
			return nil, err
		}
	}

	client := evaluations.NewClient(kosliClient, global.Host, global.ApiToken, global.DryRun)
	created, err := client.Create(ctx, global.Org, evaluations.CreateRequest{
		Trails:     spec.trails,
		Files:      files,
		Identifier: spec.identifier,
		Version:    spec.version,
		Params:     params,
		Decision:   spec.decision,
	})
	if err != nil {
		return nil, serverSideRequestError(err)
	}
	if created == nil {
		// A dry run sent nothing, so there is no evaluation to wait for.
		return nil, nil
	}
	if created.ID == "" {
		// Without an id there is nothing to read the verdict back from, and
		// asking anyway would fetch a different resource and blame the answer.
		return nil, errors.New("the Kosli server accepted the evaluation but named no id, " +
			"so its verdict cannot be read back")
	}

	evaluation, err := client.WaitForTerminal(ctx, global.Org, created.ID,
		serverSideWaitOptions)
	if err != nil {
		return nil, serverSideReadError(created.ID, err)
	}
	// Status decides, not the presence of a result: an evaluation that reports
	// a failure has decided nothing, whatever else it carries. Reading it the
	// other way round would let a stray result print as a verdict, which is the
	// one outcome none of this may produce.
	if evaluation.Status != evaluations.StatusCompleted || evaluation.Result == nil {
		return nil, serverSideFailure(evaluation)
	}
	return evaluation, nil
}

// refuseWhatTheServerCannotDo rejects the options that have no server-side
// answer, rather than accepting them and quietly doing something else.
// Honouring either one only halfway would be worse than refusing it: a filter
// that was ignored would evaluate more than the caller asked about, and an
// input printed from here would not be the input the server judged.
//
// Stated as errors rather than as a cobra exclusion group so that each one can
// say why, which is what an insider reaching for an undocumented flag needs.
func (o *commonEvaluateOptions) refuseWhatTheServerCannotDo() error {
	if len(o.attestations) > 0 {
		return fmt.Errorf(
			"--attestations is not supported with --server-side; " +
				"filtering is done here and the server has no equivalent")
	}
	if o.showInput {
		return fmt.Errorf(
			"--show-input is not supported with --server-side; " +
				"the server does not return the input it evaluated")
	}
	if len(o.outputRules) > 0 {
		return fmt.Errorf(
			"--output-rule is not supported with --server-side; " +
				"the server returns what the policy annotates as an entrypoint")
	}
	return nil
}

// serverSideRequestError reports a refusal from the API as the status it
// answered with and whatever it said about why.
func serverSideRequestError(err error) error {
	// An expired wait is not a failed request: it already says what happened
	// and names the evaluation, so it travels untouched.
	var stillPending *evaluations.StillPendingError
	if errors.As(err, &stillPending) {
		return err
	}

	var apiError *requests.APIError
	if !errors.As(err, &apiError) {
		// Retried and given up on inside the shared HTTP client, which throws
		// the body away as it goes, so there is no status or message to report.
		return fmt.Errorf("could not get a server-side evaluation from Kosli: %w", err)
	}
	// Without a message the API wrote there is only the status to report.
	// Quoting what arrived instead would dress a proxy's page, or the decoder's
	// complaint about one, as the server's own reason.
	if !apiError.HasServerMessage || apiError.Message == "" {
		return fmt.Errorf("the Kosli server answered %s", requests.HTTPStatus(apiError.StatusCode))
	}
	return fmt.Errorf("the Kosli server answered %s: %s", requests.HTTPStatus(apiError.StatusCode), apiError.Message)
}

// serverSideReadError reports a failure to read a verdict back. By this point
// the evaluation exists and the server holds its answer, so the id travels: it
// is the one thing that makes the outcome recoverable.
//
// Separate from the create's own mapping because every sentence there is
// written for a request that has not happened yet. Reused here, a refusal would
// blame a feature flag that has already let a create through, and a 404 would
// deny support for a route the create just used.
func serverSideReadError(id string, err error) error {
	// An expired wait already names the evaluation and says where to read it.
	var stillPending *evaluations.StillPendingError
	if errors.As(err, &stillPending) {
		return err
	}
	return fmt.Errorf("could not read server-side evaluation %s back: %w", id, err)
}

// serverSideFailure reports an evaluation that answered no verdict. It is
// never a denial: a policy that could not run has decided nothing.
func serverSideFailure(evaluation *evaluations.Evaluation) error {
	if evaluation.Failure == nil {
		return fmt.Errorf("server-side evaluation %s answered no verdict and no reason", evaluation.ID)
	}
	return fmt.Errorf("server-side evaluation failed (%s): %s",
		evaluation.Failure.Kind, evaluation.Failure.Message)
}

// serverVerdict maps a server verdict onto the shared one, carrying every
// output the policy returned. An empty or null violations output is left out so
// it cannot replace the verdict's own list. Any other output named like a key the
// page already gives a meaning is left out, as --output-rule refuses it on the
// local path, so an output cannot change the verdict the exit code is read from.
func serverVerdict(result *evaluations.Result) *evaluate.Result {
	verdict := &evaluate.Result{Allow: result.Allow, Violations: result.Violations}
	for rule, value := range result.Outputs {
		if rule != "violations" && slices.Contains(evaluateResultKeys, rule) {
			continue
		}
		if rule == "violations" {
			if list, ok := value.([]any); value == nil || (ok && len(list) == 0) {
				continue
			}
		}
		if verdict.Outputs == nil {
			verdict.Outputs = map[string]any{}
		}
		verdict.Outputs[rule] = value
	}
	return verdict
}

// violationsOrEmpty keeps an absent list of violations printing as [] rather
// than null, so a caller can read the field as a list unconditionally.
func violationsOrEmpty(violations []string) []string {
	if violations == nil {
		return []string{}
	}
	return violations
}

// policyBundle reads every --path given to evaluate policy, or the one --policy
// of evaluate trail, as the one bundle the API takes, each keyed relative to
// its own root. The caps are checked here so an oversized bundle is named as
// such rather than rejected as an opaque 422.
func policyBundle(ctx context.Context, refs []string) (map[string]string, error) {
	roots, err := policyRoots(refs)
	if err != nil {
		return nil, err
	}

	bundle := policyBundleCollector{files: map[string]string{}, sentFrom: map[string]string{}}
	for _, ref := range roots {
		if err := collectPolicyRoot(ctx, ref, bundle.add); err != nil {
			return nil, err
		}
	}
	return bundle.files, nil
}

// policyBundleCollector checks the limits as each file is added, so that
// nothing is read past the file that crosses one.
type policyBundleCollector struct {
	files    map[string]string
	sentFrom map[string]string
	size     int
}

// add takes one file read from ref. The byte cap counts the names as well as
// the sources, exactly as the API counts. A limit error says "at least", as
// the rest of the bundle is not read.
func (b *policyBundleCollector) add(ref, name, source string) error {
	if first, clash := b.sentFrom[name]; clash {
		// Keeping either copy of a file the evaluator loads would decide
		// for the author which policy runs.
		if evaluatorLoads(name) {
			return fmt.Errorf("%s is in both --path %s and --path %s; "+
				"the evaluator would load only one of them", name, first, ref)
		}
		logger.Warn("%s from --path %s is not sent, as --path %s already sends one", name, ref, first)
		return nil
	}

	b.files[name] = source
	b.sentFrom[name] = ref
	if len(b.files) > maxPolicyBundleFiles {
		return fmt.Errorf("policy bundle holds at least %d files, over the limit of %d",
			len(b.files), maxPolicyBundleFiles)
	}
	b.size += len(name) + len(source)
	if b.size > serverPolicyMaxBytes {
		return fmt.Errorf("policy bundle is at least %d bytes, over the %d byte limit",
			b.size, serverPolicyMaxBytes)
	}
	return nil
}

// policyRoots drops a --path that names a root already given, however it is
// spelled, and refuses one inside another: each file below the inner root would
// travel under two names, and the evaluator would read both as modules.
func policyRoots(refs []string) ([]string, error) {
	type local struct{ ref, absolute string }
	var roots []string
	var locals []local
	for _, ref := range refs {
		if isRemotePolicyRef(ref) {
			roots = append(roots, ref)
			continue
		}
		absolute, err := filepath.Abs(ref)
		if err != nil {
			return nil, err
		}
		repeated := false
		for _, other := range locals {
			if absolute == other.absolute {
				repeated = true
				break
			}
			if isWithin(absolute, other.absolute) {
				return nil, fmt.Errorf("--path %s is inside --path %s, so its files would be sent twice", ref, other.ref)
			}
			if isWithin(other.absolute, absolute) {
				return nil, fmt.Errorf("--path %s is inside --path %s, so its files would be sent twice", other.ref, ref)
			}
		}
		if !repeated {
			roots = append(roots, ref)
			locals = append(locals, local{ref, absolute})
		}
	}
	return roots, nil
}

func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// evaluatorLoads mirrors the rule the evaluator reads a bundle by: modules
// other than tests, and data files. Every other entry travels unread.
func evaluatorLoads(name string) bool {
	switch path.Base(name) {
	case "data.json", "data.yaml", "data.yml":
		return true
	}
	if strings.HasSuffix(name, ".ergo.yaml") || strings.HasSuffix(name, ".ergo.yml") {
		return true
	}
	return strings.HasSuffix(name, ".rego") && !strings.HasSuffix(name, "_test.rego")
}

// collectPolicyRoot hands add each file of ref as it is read, and stops at the
// first one add refuses.
func collectPolicyRoot(ctx context.Context, ref string, add func(ref, name, source string) error) error {
	if isRemotePolicyRef(ref) {
		source, err := fetchRemotePolicy(ctx, ref)
		if err != nil {
			return err
		}
		return add(ref, policyBundleKey(ref), string(source))
	}

	local, err := openPolicyPath(ref)
	if err != nil {
		return err
	}
	defer local.Close()

	if local.isDir {
		directory, err := local.directory()
		if err != nil {
			return err
		}
		defer func() { _ = directory.Close() }()
		return policyDirectory(directory, ref, add)
	}

	source, err := local.read(serverPolicyMaxBytes,
		fmt.Errorf("policy file %s is over the %d byte limit of a policy bundle", ref, serverPolicyMaxBytes))
	if err != nil {
		return err
	}
	return add(ref, policyBundleKey(ref), string(source))
}

// policyDirectory collects every file below root outside a dot-directory,
// keyed by its path relative to it. Files the evaluator does not load still
// travel, so a policy's notes stay with it. Reads go through an os.Root, so a
// link is followed only to a file inside root: the directory may come from a
// checkout its sender did not write, and what leaves this machine must be what
// they pointed at.
func policyDirectory(confined *os.Root, root string, add func(ref, name, source string) error) error {
	found := false
	err := fs.WalkDir(confined.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// .git and .github belong to the repository a policy is kept in,
			// not to the policy.
			if name != "." && strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		// A link to a dot-directory is left out too: a mounted Kubernetes
		// ConfigMap holds one, ..data.
		if strings.HasPrefix(entry.Name(), ".") && entry.Type()&fs.ModeSymlink != 0 {
			if target, err := confined.Stat(name); err == nil && target.IsDir() {
				return nil
			}
		}
		source, err := policyDirectoryFile(confined, root, name, entry)
		if err != nil {
			return err
		}
		found = true
		// fs.WalkDir names are slash-separated on every platform, which is how
		// relative paths reach the API.
		return add(root, name, source)
	})
	if err != nil {
		return err
	}
	if !found {
		// The API takes at least one file, so an empty directory is named here
		// rather than sent to be refused.
		return fmt.Errorf("no file found under %s", root)
	}
	return nil
}

func policyDirectoryFile(confined *os.Root, root, name string, entry fs.DirEntry) (string, error) {
	file, err := confined.OpenFile(name, policyFileOpenFlags, 0)
	if err != nil {
		switch {
		case entry.Type().IsRegular():
			return "", fmt.Errorf("failed to read policy file: %w", err)
		case errors.Is(err, fs.ErrNotExist):
			return "", fmt.Errorf("policy file %s is a link to a file that does not exist", name)
		default:
			return "", fmt.Errorf("policy file %s cannot be followed to a file inside --path %s: %w", name, root, err)
		}
	}
	defer func() { _ = file.Close() }()

	// Asked of the open file, not of its name, so it describes what is read
	// even if the name is pointed elsewhere in the meantime.
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("failed to read policy file: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("policy file %s is a link to a directory, which is not followed: "+
			"the directory's files are sent under their own paths", name)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("policy file %s is not a regular file, so it cannot be sent", name)
	}
	if info.Size() > serverPolicyMaxBytes {
		return "", fmt.Errorf("policy file %s is %d bytes, over the %d byte limit of a policy bundle",
			name, info.Size(), serverPolicyMaxBytes)
	}

	// A file can grow after its size is read.
	source, err := io.ReadAll(io.LimitReader(file, serverPolicyMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read policy file: %w", err)
	}
	if len(source) > serverPolicyMaxBytes {
		return "", fmt.Errorf("policy file %s is over the %d byte limit of a policy bundle",
			name, serverPolicyMaxBytes)
	}
	return string(source), nil
}

// policyBundleKey names the policy inside the uploaded bundle. Only the base
// name travels: the server refuses a path that is absolute or that climbs out
// of the bundle, and where the file sits on this machine is not its business.
// The name is kept as given rather than forced to .rego: the evaluator loads a
// file by its name, as evaluatorLoads does, so a file it would not load, such as
// a README, still travels as one.
func policyBundleKey(ref string) string {
	base := filepath.Base(ref)
	if isRemotePolicyRef(ref) {
		if parsed, err := url.Parse(ref); err == nil {
			base = path.Base(parsed.Path)
		}
	}
	switch base {
	case ".", "..", "/", "":
		return "policy.rego"
	}
	return base
}

var evaluateResultKeys = []string{"allow", "violations", "input", "params", "decision_attestation_id"}

func validateOutputRules(rules []string) error {
	for _, rule := range rules {
		if slices.Contains(evaluateResultKeys, rule) {
			return fmt.Errorf("--output-rule cannot be '%s', it is already part of the output", rule)
		}
	}
	return nil
}

// printEvaluateResult renders a verdict, whatever produced it, so that every
// evaluation path prints the same bytes for the same verdict.
func printEvaluateResult(out io.Writer, result *evaluate.Result, input map[string]any, outputFormat string, showInput bool, params map[string]any, assertOnDeny bool, decisionID string) error {
	auditResult := map[string]any{
		"allow":      result.Allow,
		"violations": violationsOrEmpty(result.Violations),
	}
	for rule, value := range result.Outputs {
		auditResult[rule] = value
	}
	// Absent everywhere else, so a caller reading a verdict alone parses the
	// same page as before.
	if decisionID != "" {
		auditResult["decision_attestation_id"] = decisionID
	}
	if showInput {
		auditResult["input"] = input
	}
	if showInput && params != nil {
		auditResult["params"] = params
	}

	raw, err := json.Marshal(auditResult)
	if err != nil {
		return fmt.Errorf("failed to marshal output: %v", err)
	}

	return output.FormattedPrint(string(raw), outputFormat, out, 0,
		map[string]output.FormatOutputFunc{
			"json":  printEvaluateResultAsJsonFn(assertOnDeny),
			"table": printEvaluateResultAsTableFn(assertOnDeny),
		})
}

func printEvaluateResultAsJsonFn(assertOnDeny bool) output.FormatOutputFunc {
	return func(raw string, out io.Writer, _ int) error {
		if err := output.PrintJson(raw, out, 0); err != nil {
			return err
		}

		var result map[string]any
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return err
		}
		if allow, ok := result["allow"].(bool); ok && !allow && assertOnDeny {
			return fmt.Errorf("policy denied")
		}
		return nil
	}
}

func printEvaluateResultAsTableFn(assertOnDeny bool) output.FormatOutputFunc {
	return func(raw string, out io.Writer, _ int) error {
		var result map[string]any
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return err
		}

		allow, _ := result["allow"].(bool)
		decisionRow := []string{}
		if policy, ok := result["policy"].(map[string]any); ok {
			decisionRow = append(decisionRow, fmt.Sprintf("POLICY:\t%s", citedPolicyText(policy)))
		}
		if id, ok := result["decision_attestation_id"].(string); ok && id != "" {
			decisionRow = append(decisionRow, fmt.Sprintf("DECISION:\t%s", id))
		}

		var rows []string
		if allow {
			rows = append(rows, "RESULT:\tALLOWED")
			tabFormattedPrint(out, []string{}, append(rows, decisionRow...))
			return nil
		}

		rows = append(rows, "RESULT:\tDENIED")

		if violations := violationList(result["violations"]); len(violations) > 0 {
			messages := make([]string, len(violations))
			for i, v := range violations {
				messages[i] = violationText(v)
				if i == 0 {
					rows = append(rows, fmt.Sprintf("VIOLATIONS:\t%s", messages[i]))
				} else {
					rows = append(rows, fmt.Sprintf("\t%s", messages[i]))
				}
			}
			tabFormattedPrint(out, []string{}, append(rows, decisionRow...))
			if assertOnDeny {
				return fmt.Errorf("policy denied: %v", messages)
			}
			return nil
		}
		tabFormattedPrint(out, []string{}, append(rows, decisionRow...))
		if assertOnDeny {
			return fmt.Errorf("policy denied")
		}
		return nil
	}
}

// citedPolicyText names a published policy by its identifier and version, and
// an inline one by its digest alone.
func citedPolicyText(policy map[string]any) string {
	identifier, _ := policy["identifier"].(string)
	if identifier == "" {
		return fmt.Sprintf("%s", policy["digest"])
	}
	return fmt.Sprintf("%s, version %.0f (%s)", identifier, policy["version"], policy["digest"])
}

// violationText is a violation as a line of text. A message is printed as it
// is; a structured violation is printed as its JSON.
func violationText(violation any) string {
	if message, ok := violation.(string); ok {
		return message
	}
	// Decoded from JSON, so it always encodes back.
	encoded, _ := json.Marshal(violation)
	return string(encoded)
}

// violationList is the violations to print one per row. A server-side policy
// shapes its own violations, so a value that is not a list is one violation
// rather than none.
func violationList(violations any) []any {
	switch value := violations.(type) {
	case nil:
		return nil
	case []any:
		return value
	default:
		return []any{value}
	}
}
