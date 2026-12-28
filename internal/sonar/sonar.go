package sonar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/poll"
)

type SonarConfig struct {
	APIToken    string
	WorkingDir  string
	CETaskUrl   string
	revision    string
	projectKey  string
	serverURL   string
	pullRequest string
	branch      string
	maxWait     int
}

// Structs to build the JSON for our attestation payload
type SonarResults struct {
	ServerUrl   string       `json:"serverUrl"`
	TaskID      string       `json:"taskId"`
	Status      string       `json:"status"`
	AnalysedAt  string       `json:"analysedAt"`
	Revision    string       `json:"revision"`
	Project     Project      `json:"project"`
	Branch      *Branch      `json:"branch,omitempty"`
	PullRequest string       `json:"pullRequest,omitempty"`
	QualityGate *QualityGate `json:"qualityGate,omitempty"`
}

type Project struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
	Url  string `json:"url"`
}

type Branch struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
}

type QualityGate struct {
	Status     string      `json:"status"`
	Conditions []Condition `json:"conditions"`
}

type Condition struct {
	Metric         string `json:"metric"`
	ErrorThreshold string `json:"errorThreshold"`
	Operator       string `json:"operator"`
	Value          string `json:"value,omitempty"`
	Status         string `json:"status"`
}

// These are the structs for the response from the qualitygates/project_status API
type QualityGateResponse struct {
	ProjectStatus ProjectStatus `json:"projectStatus"`
	Errors        []Error       `json:"errors,omitempty"`
}

type ProjectStatus struct {
	Status     string       `json:"status"`
	Conditions []Conditions `json:"conditions"`
}

type Conditions struct {
	Status         string `json:"status"`
	MetricKey      string `json:"metricKey"`
	Comparator     string `json:"comparator"`
	ErrorThreshold string `json:"errorThreshold"`
	ActualValue    string `json:"actualValue"`
}

// These are the structs for the response from the ceTaskURL
type TaskResponse struct {
	Task   Task    `json:"task"`
	Errors []Error `json:"errors,omitempty"`
}
type Task struct {
	TaskID        string `json:"id"`
	ComponentName string `json:"componentName"`
	ComponentKey  string `json:"componentKey"`
	AnalysisID    string `json:"analysisId"`
	Status        string `json:"status"`
	Branch        string `json:"branch"`
	BranchType    string `json:"branchType"`
	PullRequest   string `json:"pullRequest"`
}

type ActivityResponse struct {
	Tasks []Task `json:"tasks"`
}

// ComponentTasksResponse is the response from the ce/component API
type ComponentTasksResponse struct {
	Queue   []Task  `json:"queue"`
	Current Task    `json:"current"`
	Errors  []Error `json:"errors,omitempty"`
}

// These are the structs for the response from the project_analyses/search API
type ProjectAnalyses struct {
	Analyses []Analysis `json:"analyses"`
	Errors   []Error    `json:"errors,omitempty"`
}

type Analysis struct {
	Key      string `json:"key"`
	Date     string `json:"date"`
	Revision string `json:"revision"`
}

// These are the structs for the response from the project_pull_requests/list API
type PullRequestsResponse struct {
	PullRequests []PullRequestInfo `json:"pullRequests"`
	Errors       []Error           `json:"errors,omitempty"`
}

type PullRequestInfo struct {
	Key          string   `json:"key"`
	Branch       string   `json:"branch"`
	AnalysisDate string   `json:"analysisDate"`
	Commit       PRCommit `json:"commit"`
}

type PRCommit struct {
	SHA string `json:"sha"`
}

// These are the structs for the response from the project_branches/list API
type BranchesResponse struct {
	Branches []BranchInfo `json:"branches"`
}

type BranchInfo struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	AnalysisDate string   `json:"analysisDate"`
	Commit       PRCommit `json:"commit"`
}

// Struct for error messages from sonar APIs
type Error struct {
	Msg string `json:"msg"`
}

func NewSonarConfig(apiToken, workingDir, ceTaskUrl, projectKey, serverURL, revision, pullRequest, branch string, maxWait int) *SonarConfig {
	return &SonarConfig{
		APIToken:    apiToken,
		WorkingDir:  workingDir,
		CETaskUrl:   ceTaskUrl,
		revision:    revision,
		projectKey:  projectKey,
		serverURL:   serverURL,
		pullRequest: pullRequest,
		branch:      branch,
		maxWait:     maxWait,
	}
}

func sonarURL(serverURL, apiPath string, params url.Values) (string, error) {
	u, err := url.Parse(serverURL)
	if err != nil {
		return "", err
	}
	u = u.JoinPath(apiPath)
	u.RawQuery = params.Encode()
	return u.String(), nil
}

// analysesSearchURL scopes the search to the branch when we know it; SonarQube
// otherwise searches only the project's main branch (#861, #1116). ps is SonarQube's
// maximum: the endpoint returns the 100 newest analyses by default, which can leave
// an older revision unmatched, and we search these results by revision.
func analysesSearchURL(sonarResults *SonarResults, project *Project) (string, error) {
	params := url.Values{"project": {project.Key}, "ps": {"500"}}
	if sonarResults.Branch != nil && sonarResults.Branch.Name != "" {
		params.Set("branch", sonarResults.Branch.Name)
	}
	return sonarURL(sonarResults.ServerUrl, "api/project_analyses/search", params)
}

// GetSonarResults finds the scan to attest and its quality gate. When ctx is cancelled it
// returns the context's error.
func (sc *SonarConfig) GetSonarResults(ctx context.Context, logger *log.Logger) (*SonarResults, error) {
	results, err := sc.lookUpResults(ctx, logger)
	// Checked here for every request at once: one cancelled partway through its answer
	// fails as an answer that cannot be decoded, and shortLivedBranchAnalysis replaces
	// the error of a failed listing with the one it was the fallback for.
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return results, err
}

func (sc *SonarConfig) lookUpResults(ctx context.Context, logger *log.Logger) (*SonarResults, error) {
	var analysisID string
	var err error
	project := &Project{}
	qualityGate := &QualityGate{}
	sonarResults := &SonarResults{}

	//Check if the API token is given
	if sc.APIToken == "" {
		return nil, fmt.Errorf("API token must be given to retrieve data from SonarQube")
	}

	// Authenticate via Bearer (SonarQube Cloud and Server >= 10.0), transparently
	// falling back to Basic for a self-hosted Server < 10.0 that rejects Bearer tokens.
	httpClient := newAuthedClient(sc.APIToken, schemeAuto)

	// If explicit pull-request flag was given, set it on the results
	if sc.pullRequest != "" {
		sonarResults.PullRequest = sc.pullRequest
	}

	// Read the report-task.txt file (if it exists) to get the server URL, dashboard URL and ceTaskURL
	err = sc.readFile(project, sonarResults, logger)
	if err != nil {
		if sc.CETaskUrl != "" {
			// If the CE task URL is provided directly (e.g. via --sonar-ce-task-url), we can skip the report-task.txt
			// and use the CE task URL to get the data. Extract the server URL from the CE task URL.
			parsedURL, parseErr := url.Parse(sc.CETaskUrl)
			if parseErr != nil {
				return nil, fmt.Errorf("failed to parse CE task URL: %s", parseErr)
			}
			sonarResults.ServerUrl = fmt.Sprintf("%s://%s", parsedURL.Scheme, parsedURL.Host)
		} else if sc.projectKey == "" || (sc.revision == "" && sc.pullRequest == "") {
			return nil, fmt.Errorf("%s. Alternatively provide the project key and either revision or pull-request ID for the scan to attest", err)
		} else {
			// If the report-task.txt does not exist, but we've been given the project key and revision (or PR ID), we can still get the data
			project.Key = sc.projectKey
			sonarResults.ServerUrl = sc.serverURL
			sonarResults.Revision = sc.revision
			// No CE task on this path, so the branch can only come from the user.
			// A pull request scan is not a branch scan (#1116).
			if sc.branch != "" && sc.pullRequest == "" {
				sonarResults.Branch = &Branch{Name: sc.branch}
			}
			project.Url, err = sonarURL(sonarResults.ServerUrl, "dashboard", url.Values{"id": {project.Key}})
			if err != nil {
				return nil, err
			}
			if sonarResults.PullRequest == "" {
				analysisID, err = GetProjectAnalysisFromRevision(ctx, httpClient, sonarResults, project, sc.revision, logger)
				if err != nil {
					return nil, err
				}
			}

			err = GetTaskID(ctx, httpClient, sonarResults, project, analysisID, logger)
			if err != nil {
				return nil, err
			}
		}
	}

	if analysisID == "" && sc.CETaskUrl != "" {
		//Get the analysis ID, status, project name and branch data from the ceTaskURL (ce API)
		analysisID, err = GetCETaskData(ctx, httpClient, project, sonarResults, sc.CETaskUrl, sc.maxWait, logger)
		if err != nil {
			return nil, err
		}

		if sonarResults.PullRequest == "" {
			//Get project revision and scan date/time from the projectAnalyses API
			err = GetProjectAnalysisFromAnalysisID(ctx, httpClient, sonarResults, project, analysisID)
			if err != nil {
				return nil, err
			}
		}
		// PR case falls through to the block below
	}

	// If we have a PR get PR analysis data
	if sonarResults.PullRequest != "" {
		err = GetPRAnalysisData(ctx, httpClient, sonarResults, project, sonarResults.PullRequest)
		if err != nil {
			return nil, err
		}
		// SonarQube keeps only a pull request's latest analysis, which is the
		// previous push's until the current scan is processed (#1192). Only a
		// revision the user passed alongside --pull-request is checked; on the
		// other paths sc.revision is the defaulted commit, not an expectation.
		if sc.pullRequest != "" && sc.revision != "" && sonarResults.Revision != sc.revision {
			return nil, fmt.Errorf("analysis for pull request %s of project %s is of revision %s, not %s.\nThe scan for that revision may still be being processed by SonarQube, try again later.\nOtherwise check the revision is correct", sc.pullRequest, project.Key, sonarResults.Revision, sc.revision)
		}
	}

	//Get the quality gate status from the qualitygates/project_status API
	qualityGate, err = GetQualityGate(ctx, httpClient, sonarResults, qualityGate, analysisID, project.Key, sonarResults.PullRequest)
	if err != nil {
		return nil, err
	}
	// A short-lived branch's gate is its latest, so a push processed since the
	// revision was matched would have replaced it with the newer commit's.
	if gateIsBranchLatest(sonarResults, analysisID) {
		branch, err := listedShortLivedBranch(ctx, httpClient, sonarResults, project)
		if err == nil && branch == nil {
			err = fmt.Errorf("the branch is no longer listed")
		}
		if err != nil {
			return nil, fmt.Errorf("could not confirm that the latest analysis of short-lived branch %s of project %s is still of revision %s, so its quality gate may be of another commit: %w", sonarResults.Branch.Name, project.Key, sonarResults.Revision, err)
		}
		if branch.Commit.SHA != sonarResults.Revision {
			return nil, fmt.Errorf("a newer analysis, of revision %s, replaced the analysis of revision %s on short-lived branch %s of project %s while it was being attested.\nSonarQube Cloud keeps only the latest analysis of a short-lived branch, so revision %s can no longer be attested", branch.Commit.SHA, sonarResults.Revision, branch.Name, project.Key, sonarResults.Revision)
		}
	}

	sonarResults.Project = *project
	sonarResults.QualityGate = qualityGate

	return sonarResults, nil
}

func (sc *SonarConfig) readFile(project *Project, results *SonarResults, logger *log.Logger) error {
	metadata, err := os.Open(filepath.Join(sc.WorkingDir, "report-task.txt"))
	if err != nil {
		return fmt.Errorf("%s. Check your working directory is set correctly", err)
	}
	defer func() {
		if err := metadata.Close(); err != nil {
			// Log warning for cleanup error
			logger.Warn("failed to close metadata file: %v", err)
		}
	}()

	scanner := bufio.NewScanner(metadata)
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "serverUrl=") {
			results.ServerUrl = strings.TrimPrefix(line, "serverUrl=")
			continue
		}
		if strings.HasPrefix(line, "dashboardUrl=") {
			project.Url = strings.TrimPrefix(line, "dashboardUrl=")
			continue
		}
		if strings.HasPrefix(line, "ceTaskUrl=") {
			sc.CETaskUrl = strings.TrimPrefix(line, "ceTaskUrl=")
			continue
		}
	}
	return nil
}

func GetCETaskData(ctx context.Context, httpClient *http.Client, project *Project, sonarResults *SonarResults, ceTaskURL string, maxWait int, logger *log.Logger) (string, error) {
	taskRequest, err := http.NewRequestWithContext(ctx, "GET", ceTaskURL, nil)
	if err != nil {
		return "", err
	}

	// The last answer is kept, as a scan still being processed when the wait
	// ends is reported from it.
	taskResponseData := &TaskResponse{}
	started := time.Now()
	checks := 0
	_, err = poll.Until(ctx, ceTaskWait(maxWait), func() (*TaskResponse, bool, error) {
		checks++
		taskResponse, err := httpClient.Do(taskRequest)
		if err != nil {
			return nil, false, err
		}
		read := &TaskResponse{}
		err = json.NewDecoder(taskResponse.Body).Decode(read)
		if err != nil {
			_ = taskResponse.Body.Close()
			return nil, false, sonarResponseError(taskResponse.StatusCode)
		}
		// If the CETaskURL from the report-task.txt file gives a 404, the CE task does not exist, or SonarQube is down.
		if read.Errors != nil {
			_ = taskResponse.Body.Close()
			return nil, false, fmt.Errorf("%s on %s. \nSonarQube may be experiencing problems, please check https://status.sonarqube.com/ and try again later. \nOtherwise if you are attesting an older scan, the snapshot may have been deleted by SonarQube", read.Errors[0].Msg, sonarResults.ServerUrl)
		}
		if err := taskResponse.Body.Close(); err != nil {
			logger.Warn("failed to close task response body: %v", err)
		}

		taskResponseData = read
		processing := read.Task.Status == "PENDING" || read.Task.Status == "IN_PROGRESS"
		if processing {
			logger.Info("check %d: the SonarQube scan is still being processed, waiting...", checks)
		}
		return read, !processing, nil
	})
	var expired *poll.ExpiredError
	if err != nil && !errors.As(err, &expired) {
		return "", err
	}

	if checks > 1 {
		logger.Info("Waited for %s for SonarQube scan to be processed. %d checks.\n", time.Since(started).Round(time.Second), checks)
	}

	task := taskResponseData.Task

	project.Name = task.ComponentName
	project.Key = task.ComponentKey
	sonarResults.TaskID = task.TaskID
	analysisId := task.AnalysisID
	sonarResults.Status = task.Status

	// This should only happen if the task is pending - either because the project is large and the scan takes a long time
	// to process, or because SonarQube is experiencing delays for some reason.
	if analysisId == "" {
		return "", fmt.Errorf("analysis ID not found on %s. The scan results are not yet available, likely due to: \n1. Your project being particularly large and the scan taking time to process, or \n2. SonarQube experiencing delays in processing scans. \nTry rerunning the command with the --max-wait flag", sonarResults.ServerUrl)
	}

	if project.Url == "" {
		project.Url, err = sonarURL(sonarResults.ServerUrl, "dashboard", url.Values{"id": {project.Key}})
		if err != nil {
			return "", err
		}
	}

	if taskResponseData.Task.PullRequest != "" {
		sonarResults.PullRequest = taskResponseData.Task.PullRequest
		sonarResults.Branch = nil
	} else if taskResponseData.Task.Branch != "" {
		sonarResults.Branch = &Branch{}
		sonarResults.Branch.Name = taskResponseData.Task.Branch
		sonarResults.Branch.Type = taskResponseData.Task.BranchType
	} else {
		sonarResults.Branch = nil
	}

	return analysisId, nil
}

// ceTaskWait is how a scan that is still being processed is waited for: checked
// again after a second, then after twice as long each time up to 5 seconds, so
// that one that finishes is seen within seconds, until maxWait seconds have
// passed. With no maxWait it is checked once.
func ceTaskWait(maxWait int) poll.Options {
	return poll.Options{
		Timeout: time.Duration(maxWait) * time.Second,
		Initial: time.Second,
		Max:     5 * time.Second,
	}
}

func GetProjectAnalysisFromRevision(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project, revision string, logger *log.Logger) (string, error) {
	var analysisID string

	projectAnalysesURL, err := analysesSearchURL(sonarResults, project)
	if err != nil {
		return "", err
	}
	projectAnalysesRequest, err := http.NewRequestWithContext(ctx, "GET", projectAnalysesURL, nil)
	if err != nil {
		return "", err
	}

	projectAnalysesResponse, err := httpClient.Do(projectAnalysesRequest)
	if err != nil {
		return "", err
	}
	defer func() {
		if err := projectAnalysesResponse.Body.Close(); err != nil {
			logger.Warn("failed to close project analyses response body: %v", err)
		}
	}()

	projectAnalysesData := &ProjectAnalyses{}
	err = json.NewDecoder(projectAnalysesResponse.Body).Decode(projectAnalysesData)
	if err != nil {
		return "", sonarResponseError(projectAnalysesResponse.StatusCode)
	}

	if projectAnalysesData.Errors != nil {
		sonarErr := fmt.Errorf("SonarQube error: %s", projectAnalysesData.Errors[0].Msg)
		return "", shortLivedBranchAnalysis(ctx, httpClient, sonarResults, project, sonarErr, isOfRevision(project, revision))
	}

	for analysis := range projectAnalysesData.Analyses {
		if projectAnalysesData.Analyses[analysis].Revision == revision {
			sonarResults.AnalysedAt = projectAnalysesData.Analyses[analysis].Date
			analysisID = projectAnalysesData.Analyses[analysis].Key
			break
		}
	}

	if sonarResults.AnalysedAt == "" {
		scope := "only the project's main branch was searched, because no --sonar-branch was given"
		advice := "Check the revision is correct, and pass --sonar-branch if the scan ran on another branch."
		if sonarResults.Branch != nil && sonarResults.Branch.Name != "" {
			scope = fmt.Sprintf("branch %s was searched", sonarResults.Branch.Name)
			advice = "Check the revision and the branch are correct. Only the most recent analyses are searched, so an older scan may not be listed."
		}
		return "", fmt.Errorf("analysis for revision %s of project %s not found: %s. %s \nThe scan may still be being processed by SonarQube, try again later.\n Otherwise if you are attesting an older scan, the snapshot may also have been deleted by SonarQube", revision, project.Key, scope, advice)
	}

	return analysisID, nil
}

// gateIsBranchLatest reports whether the quality gate can only be read as the
// branch's latest. Only a short-lived branch is found without an analysis ID.
func gateIsBranchLatest(sonarResults *SonarResults, analysisID string) bool {
	return analysisID == "" && sonarResults.Branch != nil
}

// shortLivedBranchAnalysis takes the revision and date of the analysis being attested
// from a SonarCloud short-lived branch, whose analyses api/project_analyses/search
// refuses. api/project_branches/list gives only the branch's latest analysis, so
// isAttested decides whether that is the one being attested. It returns fallbackErr,
// SonarQube's own error, when the branch cannot be looked up or is not a listed
// short-lived branch.
func shortLivedBranchAnalysis(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project, fallbackErr error, isAttested func(branch BranchInfo) error) error {
	if sonarResults.Branch == nil {
		return fallbackErr
	}
	branch, err := listedShortLivedBranch(ctx, httpClient, sonarResults, project)
	if err != nil || branch == nil {
		return fallbackErr
	}
	if branch.Commit.SHA == "" {
		return fmt.Errorf("branch %s of project %s is short-lived on SonarQube Cloud and has no analysis yet.\nThe scan may still be being processed by SonarQube, try again later", branch.Name, project.Key)
	}
	if err := isAttested(*branch); err != nil {
		return err
	}
	sonarResults.Revision = branch.Commit.SHA
	sonarResults.AnalysedAt = branch.AnalysisDate
	sonarResults.Branch.Type = branch.Type
	return nil
}

// listedShortLivedBranch returns the branch from api/project_branches/list when
// SonarCloud lists it as short-lived, and nil when it does not.
func listedShortLivedBranch(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project) (*BranchInfo, error) {
	branchesURL, err := sonarURL(sonarResults.ServerUrl, "api/project_branches/list", url.Values{"project": {project.Key}})
	if err != nil {
		return nil, err
	}
	branchesRequest, err := http.NewRequestWithContext(ctx, "GET", branchesURL, nil)
	if err != nil {
		return nil, err
	}
	branchesResponse, err := httpClient.Do(branchesRequest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = branchesResponse.Body.Close() }()

	branchesData := &BranchesResponse{}
	if branchesResponse.StatusCode/100 != 2 || json.NewDecoder(branchesResponse.Body).Decode(branchesData) != nil {
		return nil, sonarResponseError(branchesResponse.StatusCode)
	}
	for _, branch := range branchesData.Branches {
		if branch.Name == sonarResults.Branch.Name && branch.Type == "SHORT" {
			return &branch, nil
		}
	}
	return nil, nil
}

// isOfRevision accepts the branch's latest analysis when it is of revision. SonarCloud
// keeps only that analysis, so any other revision's is gone or not processed yet.
func isOfRevision(project *Project, revision string) func(BranchInfo) error {
	return func(branch BranchInfo) error {
		if branch.Commit.SHA == revision {
			return nil
		}
		return fmt.Errorf("analysis for revision %s of project %s not found: branch %s is short-lived on SonarQube Cloud, which keeps only its latest analysis, and that is of revision %s.\nThe scan for your revision may still be being processed by SonarQube, try again later.\nOtherwise check the revision is correct, or analyse the branch as long-lived: SonarQube Cloud decides this from the branch name when the branch is first analysed", revision, project.Key, branch.Name, branch.Commit.SHA)
	}
}

// isOfLatestTask accepts the branch's latest analysis when it is the CE task's, that
// is when no later task of the project has started. It is checked after the branch
// listing, so that a task finishing in between is caught.
func isOfLatestTask(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project) func(BranchInfo) error {
	return func(branch BranchInfo) error {
		isLatest, err := isLatestTaskOfProject(ctx, httpClient, sonarResults, project)
		if err != nil || isLatest {
			return err
		}
		return fmt.Errorf("could not find the revision of the scan in task %s: branch %s of project %s is short-lived on SonarQube Cloud, which gives only the revision of its latest analysis, and another task of the project finished after this one, or another scan of the branch is still being processed.\nAttest the scan with --sonar-project-key and --sonar-revision instead, without report-task.txt or --sonar-ce-task-url", sonarResults.TaskID, branch.Name, project.Key)
	}
}

// isLatestTaskOfProject reports whether the CE task is the project's last finished
// task, on any branch or pull request, with none of its branch in progress. SonarQube
// saves a scan's analysis before it records the task as finished, so a task in
// progress may already have replaced the branch's latest analysis. Unlike
// api/ce/activity, api/ce/component needs only Browse permission.
func isLatestTaskOfProject(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project) (bool, error) {
	componentURL, err := sonarURL(sonarResults.ServerUrl, "api/ce/component", url.Values{"component": {project.Key}})
	if err != nil {
		return false, err
	}
	componentRequest, err := http.NewRequestWithContext(ctx, "GET", componentURL, nil)
	if err != nil {
		return false, err
	}
	componentResponse, err := httpClient.Do(componentRequest)
	if err != nil {
		return false, err
	}
	defer func() { _ = componentResponse.Body.Close() }()

	componentData := &ComponentTasksResponse{}
	if err := json.NewDecoder(componentResponse.Body).Decode(componentData); err != nil {
		return false, sonarResponseError(componentResponse.StatusCode)
	}
	if componentData.Errors != nil {
		return false, fmt.Errorf("SonarQube error: %s", componentData.Errors[0].Msg)
	}
	for _, task := range componentData.Queue {
		onOtherWork := task.PullRequest != "" || (task.Branch != "" && task.Branch != sonarResults.Branch.Name)
		if task.Status != "PENDING" && !onOtherWork {
			return false, nil
		}
	}
	return componentData.Current.TaskID == sonarResults.TaskID, nil
}

func GetProjectAnalysisFromAnalysisID(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project, analysisID string) error {
	projectAnalysesURL, err := analysesSearchURL(sonarResults, project)
	if err != nil {
		return err
	}
	projectAnalysesRequest, err := http.NewRequestWithContext(ctx, "GET", projectAnalysesURL, nil)
	if err != nil {
		return err
	}

	projectAnalysesResponse, err := httpClient.Do(projectAnalysesRequest)
	if err != nil {
		return err
	}
	defer func() { _ = projectAnalysesResponse.Body.Close() }()

	projectAnalysesData := &ProjectAnalyses{}
	err = json.NewDecoder(projectAnalysesResponse.Body).Decode(projectAnalysesData)
	if err != nil {
		return sonarResponseError(projectAnalysesResponse.StatusCode)
	}

	if projectAnalysesData.Errors != nil {
		sonarErr := fmt.Errorf("SonarQube error: %s", projectAnalysesData.Errors[0].Msg)
		return shortLivedBranchAnalysis(ctx, httpClient, sonarResults, project, sonarErr, isOfLatestTask(ctx, httpClient, sonarResults, project))
	}

	for analysis := range projectAnalysesData.Analyses {
		if projectAnalysesData.Analyses[analysis].Key == analysisID {
			sonarResults.AnalysedAt = projectAnalysesData.Analyses[analysis].Date
			sonarResults.Revision = projectAnalysesData.Analyses[analysis].Revision
			break
		}
	}

	if sonarResults.AnalysedAt == "" {
		return fmt.Errorf("analysis with ID %s not found on %s. Snapshot may have been deleted by SonarQube", analysisID, sonarResults.ServerUrl)
	}

	return nil
}

// GetPRAnalysisData retrieves the revision and analysis date for a pull request scan
// from the project_pull_requests/list API. This is needed because the project_analyses/search
// API does not return PR analyses on SonarCloud.
func GetPRAnalysisData(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project, prKey string) error {
	prURL, err := sonarURL(sonarResults.ServerUrl, "api/project_pull_requests/list", url.Values{"project": {project.Key}})
	if err != nil {
		return err
	}
	prRequest, err := http.NewRequestWithContext(ctx, "GET", prURL, nil)
	if err != nil {
		return err
	}

	prResponse, err := httpClient.Do(prRequest)
	if err != nil {
		return err
	}
	defer func() { _ = prResponse.Body.Close() }()

	prData := &PullRequestsResponse{}
	err = json.NewDecoder(prResponse.Body).Decode(prData)
	if err != nil {
		return sonarResponseError(prResponse.StatusCode)
	}

	if prData.Errors != nil {
		return fmt.Errorf("SonarQube error: %s", prData.Errors[0].Msg)
	}

	for _, pr := range prData.PullRequests {
		if pr.Key == prKey {
			sonarResults.AnalysedAt = pr.AnalysisDate
			sonarResults.Revision = pr.Commit.SHA
			return nil
		}
	}

	return fmt.Errorf("pull request %s not found for project %s on %s", prKey, project.Key, sonarResults.ServerUrl)
}

func GetQualityGate(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, qualityGate *QualityGate, analysisID, projectKey, pullRequest string) (*QualityGate, error) {
	params := url.Values{"analysisId": {analysisID}}
	if pullRequest != "" {
		params = url.Values{"projectKey": {projectKey}, "pullRequest": {pullRequest}}
	} else if gateIsBranchLatest(sonarResults, analysisID) {
		params = url.Values{"projectKey": {projectKey}, "branch": {sonarResults.Branch.Name}}
	}
	qualityGateURL, err := sonarURL(sonarResults.ServerUrl, "api/qualitygates/project_status", params)
	if err != nil {
		return nil, err
	}
	qualityGateRequest, err := http.NewRequestWithContext(ctx, "GET", qualityGateURL, nil)
	if err != nil {
		return nil, err
	}

	qualityGateResponse, err := httpClient.Do(qualityGateRequest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = qualityGateResponse.Body.Close() }()

	qualityGateData := &QualityGateResponse{}
	err = json.NewDecoder(qualityGateResponse.Body).Decode(qualityGateData)
	if err != nil {
		return nil, sonarResponseError(qualityGateResponse.StatusCode)
	} else if qualityGateData.Errors != nil {
		return nil, fmt.Errorf("SonarQube error: %s", qualityGateData.Errors[0].Msg) //We should never reach this point, since incorrect/outdated task/analysis IDs etc. should already have raised errors
	} else {
		qualityGate.Status = qualityGateData.ProjectStatus.Status
		// The server expects an array of conditions if the Quality Gate exists, so if there are no conditions, we need to send an empty array
		if len(qualityGateData.ProjectStatus.Conditions) == 0 {
			qualityGate.Conditions = []Condition{}
		} else {
			for condition := range qualityGateData.ProjectStatus.Conditions {
				qualityGate.Conditions = append(qualityGate.Conditions, Condition{
					Metric:         qualityGateData.ProjectStatus.Conditions[condition].MetricKey,
					ErrorThreshold: qualityGateData.ProjectStatus.Conditions[condition].ErrorThreshold,
					Operator:       qualityGateData.ProjectStatus.Conditions[condition].Comparator,
					Value:          qualityGateData.ProjectStatus.Conditions[condition].ActualValue,
					Status:         qualityGateData.ProjectStatus.Conditions[condition].Status,
				})
			}
		}
	}

	return qualityGate, nil
}

func GetTaskID(ctx context.Context, httpClient *http.Client, sonarResults *SonarResults, project *Project, analysisID string, logger *log.Logger) error {
	CEActivityURL, err := sonarURL(sonarResults.ServerUrl, "api/ce/activity", url.Values{"component": {project.Key}})
	if err != nil {
		return err
	}
	CEActivityRequest, err := http.NewRequestWithContext(ctx, "GET", CEActivityURL, nil)
	if err != nil {
		return err
	}

	CEActivityResponse, err := httpClient.Do(CEActivityRequest)
	if err != nil {
		return err
	}
	defer func() {
		if err := CEActivityResponse.Body.Close(); err != nil {
			logger.Warn("failed to close CE activity response body: %v", err)
		}
	}()

	CEActivityData := &ActivityResponse{}
	err = json.NewDecoder(CEActivityResponse.Body).Decode(CEActivityData)
	if err != nil {
		return sonarResponseError(CEActivityResponse.StatusCode)
	}

	for t := range CEActivityData.Tasks {
		task := CEActivityData.Tasks[t]
		matched := (analysisID != "" && task.AnalysisID == analysisID) ||
			(analysisID == "" && sonarResults.PullRequest != "" && task.PullRequest == sonarResults.PullRequest)
		if matched {
			sonarResults.TaskID = task.TaskID
			sonarResults.Status = task.Status
			project.Name = task.ComponentName
			if task.PullRequest != "" {
				sonarResults.PullRequest = task.PullRequest
				sonarResults.Branch = nil
			} else if task.Branch != "" {
				sonarResults.Branch = &Branch{}
				sonarResults.Branch.Name = task.Branch
				sonarResults.Branch.Type = task.BranchType
			} else {
				sonarResults.Branch = nil
			}
			break
		}
	}

	return nil
}
