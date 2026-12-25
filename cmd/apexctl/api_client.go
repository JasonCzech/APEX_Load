package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/archivecontract"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/runcontract"
)

type ApiClient struct {
	BaseURL     string
	Client      *http.Client
	APIKey      string
	BearerToken string
	PollTimeout time.Duration
	nowFunc     func() time.Time
	// TelemetryPolicy chooses the created run's telemetry acceptance policy;
	// the controller must echo it before the run starts.
	TelemetryPolicy string
	// TelemetryBudgetPolicy chooses the telemetry budget policy that sets the
	// created run's live budgets; the controller must echo it too.
	TelemetryBudgetPolicy string
	// BrowserPolicy and JourneyPolicy pin immutable analysis policy revisions
	// for the created run; the controller must echo them before the run starts.
	BrowserPolicy *runcontract.AnalysisPolicySelection
	JourneyPolicy *runcontract.AnalysisPolicySelection
	// RuntimeSettings is the --runtime-overrides JSON object, sent as the
	// created run's runtime_settings; the controller must report it back
	// before the run starts (runtimeOverridesEchoProblem).
	RuntimeSettings json.RawMessage
	// pollWait is a test seam for entering a terminal polling condition without
	// spending the command-wide timeout budget on preparation requests.
	pollWait func(context.Context, time.Duration) error
}

type controllerHTTPStatusError struct {
	operation  string
	status     string
	statusCode int
	detail     string
}

func (e *controllerHTTPStatusError) Error() string {
	if e == nil {
		return "controller request failed"
	}
	message := strings.TrimSpace(e.operation)
	if message == "" {
		message = "controller request"
	}
	message += " failed: " + strings.TrimSpace(e.status)
	if detail := strings.TrimSpace(e.detail); detail != "" {
		message += ": " + detail
	}
	return message
}

func isPermanentControllerHTTPError(err error) bool {
	var statusErr *controllerHTTPStatusError
	return errors.As(err, &statusErr) && !retryableHTTPStatus(statusErr.statusCode)
}

func NewApiClient(baseURL string) *ApiClient {
	return NewApiClientWithAuth(baseURL, os.Getenv("APEXLOAD_API_KEY"), os.Getenv("APEXLOAD_BEARER_TOKEN"))
}

func NewApiClientWithAuth(baseURL string, apiKey string, bearerToken string) *ApiClient {
	return &ApiClient{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		Client:      &http.Client{Timeout: 30 * time.Second},
		APIKey:      strings.TrimSpace(apiKey),
		BearerToken: strings.TrimSpace(bearerToken),
	}
}

func (c *ApiClient) newRequest(method string, path string, body io.Reader, contentType string) (*http.Request, error) {
	req, err := http.NewRequest(method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if strings.TrimSpace(c.APIKey) != "" {
		req.Header.Set("X-APEXLoad-API-Key", strings.TrimSpace(c.APIKey))
	}
	if strings.TrimSpace(c.BearerToken) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.BearerToken))
	}
	return req, nil
}

func (c *ApiClient) do(method string, path string, body io.Reader, contentType string) (*http.Response, error) {
	return c.doContext(context.Background(), method, path, body, contentType)
}

func (c *ApiClient) doContext(ctx context.Context, method string, path string, body io.Reader, contentType string) (*http.Response, error) {
	return c.doContextWithHeaders(ctx, method, path, body, contentType, nil)
}

const longSyncRequestTimeout = 6 * time.Minute

func (c *ApiClient) doContextWithHeaders(ctx context.Context, method string, path string, body io.Reader, contentType string, headers http.Header) (*http.Response, error) {
	return c.doContextWithHeadersAndTimeout(ctx, method, path, body, contentType, headers, 0)
}

func (c *ApiClient) doLongSyncContextWithHeaders(ctx context.Context, method string, path string, body io.Reader, contentType string, headers http.Header) (*http.Response, error) {
	return c.doContextWithHeadersAndTimeout(ctx, method, path, body, contentType, headers, longSyncRequestTimeout)
}

func (c *ApiClient) doContextWithHeadersAndTimeout(ctx context.Context, method string, path string, body io.Reader, contentType string, headers http.Header, minTimeout time.Duration) (*http.Response, error) {
	req, err := c.newRequest(method, path, body, contentType)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	clientCopy := *client
	if minTimeout > 0 && clientCopy.Timeout > 0 && clientCopy.Timeout < minTimeout {
		clientCopy.Timeout = minTimeout
	}
	baseRedirectPolicy := client.CheckRedirect
	clientCopy.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 && baseRedirectPolicy == nil {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if len(via) > 0 {
			origin := via[0].URL
			if strings.EqualFold(origin.Scheme, "https") && strings.EqualFold(next.URL.Scheme, "http") {
				return fmt.Errorf("refusing HTTPS-to-HTTP redirect to %s", next.URL.Redacted())
			}
			if !sameHTTPOrigin(origin, next.URL) {
				// A 307/308 redirect replays the original method and body. Merely
				// stripping authentication headers would still disclose credential
				// bodies such as the GitHub OIDC ID-token exchange payload, along
				// with inline CI scripts and variables. Controller API redirects
				// therefore remain confined to the configured origin.
				return fmt.Errorf("refusing cross-origin redirect from %s to %s", origin.Redacted(), next.URL.Redacted())
			}
		}
		if baseRedirectPolicy != nil {
			return baseRedirectPolicy(next, via)
		}
		return nil
	}
	return clientCopy.Do(req)
}

func (c *ApiClient) doStatusRead(path string) (*http.Response, error) {
	return c.doStatusReadContext(context.Background(), path)
}

func (c *ApiClient) doStatusReadContext(ctx context.Context, path string) (*http.Response, error) {
	const maxAttempts = 4
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		response, err := c.doContext(ctx, http.MethodGet, path, nil, "")
		if err == nil && !retryableHTTPStatus(response.StatusCode) {
			return response, nil
		}
		if ctx.Err() != nil {
			if response != nil {
				_ = response.Body.Close()
			}
			return nil, ctx.Err()
		}
		if err == nil && attempt == maxAttempts-1 {
			return response, nil
		}
		if err != nil {
			lastErr = err
			if attempt == maxAttempts-1 {
				return nil, err
			}
		} else {
			lastErr = fmt.Errorf("retryable controller response: %s", response.Status)
		}
		delay := retryDelay(attempt, response)
		if response != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
			_ = response.Body.Close()
		}
		if err := waitForContext(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func waitForContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryableHTTPStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func retryDelay(attempt int, response *http.Response) time.Duration {
	if response != nil {
		raw := strings.TrimSpace(response.Header.Get("Retry-After"))
		if seconds, err := strconv.Atoi(raw); err == nil && seconds >= 0 {
			return min(time.Duration(seconds)*time.Second, 5*time.Second)
		}
		if at, err := http.ParseTime(raw); err == nil {
			return min(max(time.Until(at), 0), 5*time.Second)
		}
	}
	return min(250*time.Millisecond*time.Duration(1<<attempt), 2*time.Second)
}

func sameHTTPOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || !strings.EqualFold(a.Scheme, b.Scheme) || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectiveURLPort(a) == effectiveURLPort(b)
}

func effectiveURLPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		_, port, _ := net.SplitHostPort(u.Host)
		return port
	}
}

// Result mimics engine.TestResult for formatting
type ApiTestResult struct {
	TestID            string
	Status            string
	Duration          time.Duration
	TotalTransactions int64
	TotalErrors       int64
	FinalSnapshot     engine.MetricsSnapshot
	SLASummary        *SLASummary
}

func (c *ApiClient) RunTest(scriptPath string, vusers int, duration string, rampUp string, format string, goalConfig *runcontract.GoalConfig) (*ApiTestResult, error) {
	file, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, fmt.Errorf("read script: %w", err)
	}
	return c.RunPreparedTest(scriptPath, file, vusers, duration, rampUp, format, goalConfig)
}

func (c *ApiClient) RunPreparedTest(scriptName string, scriptBody []byte, vusers int, duration string, rampUp string, format string, goalConfig *runcontract.GoalConfig) (*ApiTestResult, error) {
	ctx := context.Background()
	cancel := func() {}
	if c.PollTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.PollTimeout)
	}
	defer cancel()
	return c.runPreparedTestContext(ctx, scriptName, scriptBody, vusers, duration, rampUp, format, goalConfig)
}

func (c *ApiClient) runPreparedTestContext(ctx context.Context, scriptName string, scriptBody []byte, vusers int, duration string, rampUp string, format string, goalConfig *runcontract.GoalConfig) (*ApiTestResult, error) {
	commandStarted := time.Now()
	// Overrides that need the partial contract are checked against the
	// controller's advertised capabilities before anything is uploaded.
	if err := c.requireRuntimeOverrideCapabilityContext(ctx); err != nil {
		return nil, c.preparedRunStageError(ctx, "check runtime overrides", err)
	}
	// 1. Upload script
	scriptID, err := c.uploadScriptContext(ctx, scriptName, scriptBody)
	if err != nil {
		return nil, c.preparedRunStageError(ctx, "upload script", err)
	}

	// 2. Create Test
	testID, err := c.createTestContext(ctx, scriptID, vusers, duration, rampUp, goalConfig)
	if err != nil {
		var refused *runtimeOverridesRefusedError
		if errors.As(err, &refused) {
			// Nothing references the script uploaded for this refused run.
			if deleteErr := c.deleteUploadedScriptContext(context.WithoutCancel(ctx), scriptID); deleteErr != nil {
				err = fmt.Errorf("%w (the script uploaded for it, %s, could not be deleted: %v)", err, scriptID, deleteErr)
			}
		}
		return nil, c.preparedRunStageError(ctx, "create test", err)
	}
	partial := &ApiTestResult{TestID: testID, Duration: time.Since(commandStarted)}

	if format != "json" {
		fmt.Printf("Created test %s from script %s. Starting...\n", testID, scriptID)
	}

	// 3. Start Test
	err = c.startTestContext(ctx, testID)
	if err != nil {
		partial.Duration = time.Since(commandStarted)
		return partial, c.preparedRunStageError(ctx, "start test", err)
	}

	// 4. Poll Test Status. Preserve the durable test identity even when the
	// controller becomes unavailable while polling, so JSON/JUnit evidence can
	// point operators at the still-running server-side run.
	pollStarted := time.Now()
	// The SLA outcome is always read: system default metric SLAs can judge
	// a run that carries no goals of its own.
	expectSLA := true
	result, err := c.pollTestContext(ctx, testID, format, expectSLA, pollStarted)
	if result == nil {
		result = partial
		result.Duration = time.Since(pollStarted)
	} else {
		result.TestID = testID
	}
	return result, err
}

func (c *ApiClient) preparedRunStageError(ctx context.Context, stage string, err error) error {
	// The stage's own error is kept beside the deadline: it can name a run
	// left queued, or a refused input (exit 2), that the deadline must not hide.
	if c.PollTimeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if err != nil && !errors.Is(err, ctx.Err()) {
			return fmt.Errorf("timed out after %s during %s: %w (%w)", c.PollTimeout, stage, ctx.Err(), err)
		}
		return fmt.Errorf("timed out after %s during %s: %w", c.PollTimeout, stage, ctx.Err())
	}
	if ctx.Err() != nil {
		if err != nil && !errors.Is(err, ctx.Err()) {
			return fmt.Errorf("%s: %w (%w)", stage, ctx.Err(), err)
		}
		return fmt.Errorf("%s: %w", stage, ctx.Err())
	}
	return fmt.Errorf("%s: %w", stage, err)
}

func (c *ApiClient) uploadScript(scriptName string, scriptBody []byte) (string, error) {
	return c.uploadScriptContext(context.Background(), scriptName, scriptBody)
}

func (c *ApiClient) uploadScriptContext(ctx context.Context, scriptName string, scriptBody []byte) (string, error) {
	return c.UploadScriptWithProjectContext(ctx, scriptName, scriptBody, "")
}

// UploadScriptWithProject uploads a script JSON document via the controller's
// JSON wrapper contract ({project_id, script}), optionally scoping it to a
// project. Returns the created script ID.
func (c *ApiClient) UploadScriptWithProject(scriptName string, scriptBody []byte, projectID string) (string, error) {
	return c.UploadScriptWithProjectContext(context.Background(), scriptName, scriptBody, projectID)
}

func (c *ApiClient) UploadScriptWithProjectContext(ctx context.Context, scriptName string, scriptBody []byte, projectID string) (string, error) {
	var script map[string]any
	if err := json.Unmarshal(scriptBody, &script); err != nil {
		return "", fmt.Errorf("script %s is not valid JSON: %w", scriptName, err)
	}
	wrapper := map[string]any{"script": script}
	if projectID != "" {
		wrapper["project_id"] = projectID
	}
	b, err := json.Marshal(wrapper)
	if err != nil {
		return "", err
	}

	resp, err := c.doContext(ctx, http.MethodPost, "/api/v1/scripts", bytes.NewReader(b), "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("bad status: %s: %s", resp.Status, strings.TrimSpace(string(detail)))
	}

	var m map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return "", fmt.Errorf("decode upload response: %w", err)
	}
	id, _ := m["id"].(string)
	if id == "" {
		return "", fmt.Errorf("upload response missing script id")
	}
	return id, nil
}

func (c *ApiClient) createTest(scriptID string, vusers int, duration, rampUp string, goalConfig *runcontract.GoalConfig) (string, error) {
	return c.createTestContext(context.Background(), scriptID, vusers, duration, rampUp, goalConfig)
}

func (c *ApiClient) createTestContext(ctx context.Context, scriptID string, vusers int, duration, rampUp string, goalConfig *runcontract.GoalConfig) (string, error) {
	reqBody := runcontract.CreateTestRequest{
		Name:                        "CLI Run " + time.Now().Format("2006-01-02 15:04:05"),
		Duration:                    duration,
		ScriptID:                    scriptID,
		RampUp:                      rampUp,
		VUsers:                      vusers,
		TelemetryAcceptancePolicyID: c.TelemetryPolicy,
		TelemetryBudgetPolicyID:     c.TelemetryBudgetPolicy,
	}
	if goalConfig != nil {
		reqBody.ScenarioMode = "goal_oriented"
		reqBody.GoalConfig = goalConfig
	}
	if c.BrowserPolicy != nil || c.JourneyPolicy != nil {
		reqBody.AnalysisPolicySelections = &runcontract.AnalysisPolicySelections{
			Browser: cloneAnalysisPolicySelection(c.BrowserPolicy),
			Journey: cloneAnalysisPolicySelection(c.JourneyPolicy),
		}
	}

	b, _ := json.Marshal(cliCreateTestRequest{CreateTestRequest: reqBody, RuntimeSettings: c.RuntimeSettings})
	resp, err := c.doContext(ctx, http.MethodPost, "/api/v1/tests", bytes.NewReader(b), "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if c.RuntimeSettings != nil && runtimeOverrideCreateRefusal(resp.StatusCode, string(b)) {
			return "", &cliConfigurationError{cause: &runtimeOverridesRefusedError{message: fmt.Sprintf("bad status: %s, %s", resp.Status, string(b))}}
		}
		// A controller refusing the chosen policy (missing: 400, invalid:
		// 409) refuses the command's input, as apexctl ci run reports it.
		// Other refusals keep their usual classification.
		if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusConflict) && ((c.TelemetryPolicy != "" && telemetryPolicyRefusal(string(b))) || (c.TelemetryBudgetPolicy != "" && telemetryBudgetPolicyRefusal(string(b))) || ((c.BrowserPolicy != nil || c.JourneyPolicy != nil) && analysisPolicyRefusal(string(b)))) {
			return "", cliConfigurationErrorf("bad status: %s, %s", resp.Status, string(b))
		}
		return "", fmt.Errorf("bad status: %s, %s", resp.Status, string(b))
	}

	created, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read create-test response: %w", err)
	}
	var test runcontract.TestStatus
	if err := json.Unmarshal(created, &test); err != nil {
		return "", fmt.Errorf("decode create-test response: %w", err)
	}
	if strings.TrimSpace(test.ID) == "" {
		return "", fmt.Errorf("create-test response missing test id")
	}
	// A controller that predates policy selection ignores the choice and
	// would judge the run by the project's default: the queued run is
	// deleted before it starts, never reported as judged by the choice.
	// Likewise for the budget choice, which such a controller would replace
	// with its system threshold settings.
	var unconfirmed error
	if chosen := c.TelemetryPolicy; chosen != "" && test.TelemetryAcceptancePolicyID != chosen {
		if test.TelemetryAcceptancePolicyID == "" {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --telemetry-policy %q, so the run would be judged by the project's default telemetry policy; upgrade the controller", chosen)
		} else {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --telemetry-policy %q: it reported the run's policy as %q", chosen, test.TelemetryAcceptancePolicyID)
		}
	} else if chosen := c.TelemetryBudgetPolicy; chosen != "" && test.TelemetryBudgetPolicyID != chosen {
		if test.TelemetryBudgetPolicyID == "" {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --telemetry-budget-policy %q, so the run would be classified by the system threshold settings; upgrade the controller", chosen)
		} else {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --telemetry-budget-policy %q: it reported the run's budget policy as %q", chosen, test.TelemetryBudgetPolicyID)
		}
	} else if chosen := c.BrowserPolicy; chosen != nil && !sameAnalysisPolicySelection(chosen, testBrowserPolicySelection(test)) {
		if got := testBrowserPolicySelection(test); got == nil {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --browser-policy %q, so the run would be judged by the project's default browser policy; upgrade the controller", formatAnalysisPolicySelection(chosen))
		} else {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --browser-policy %q: it reported the run's browser policy as %q", formatAnalysisPolicySelection(chosen), formatAnalysisPolicySelection(got))
		}
	} else if chosen := c.JourneyPolicy; chosen != nil && !sameAnalysisPolicySelection(chosen, testJourneyPolicySelection(test)) {
		if got := testJourneyPolicySelection(test); got == nil {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --journey-policy %q, so the run would be judged by the project's default journey policy; upgrade the controller", formatAnalysisPolicySelection(chosen))
		} else {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --journey-policy %q: it reported the run's journey policy as %q", formatAnalysisPolicySelection(chosen), formatAnalysisPolicySelection(got))
		}
	} else if c.RuntimeSettings != nil {
		var echoed struct {
			RuntimeSettings map[string]json.RawMessage `json:"runtime_settings"`
		}
		_ = json.Unmarshal(created, &echoed)
		if problem := runtimeOverridesEchoProblem(c.RuntimeSettings, echoed.RuntimeSettings); problem != "" {
			unconfirmed = cliConfigurationErrorf("the controller did not confirm --runtime-overrides: %s; upgrade the controller", problem)
		}
	}
	if unconfirmed != nil {
		if deleteErr := c.deleteQueuedTestContext(context.WithoutCancel(ctx), test.ID); deleteErr != nil {
			// The queued run is still on the controller: a controller
			// failure (exit 3), naming the run to delete.
			return "", fmt.Errorf("%s; the unconfirmed queued run %s could not be deleted, delete it before it is started: %w", unconfirmed.Error(), test.ID, deleteErr)
		}
		return "", unconfirmed
	}
	if c.RuntimeSettings != nil {
		// A partial row's value at a path its override_fields do not list is
		// dropped when the run is stored; the controller names those paths so
		// the operator learns the value does not apply.
		var reported struct {
			IgnoredRuntimeFields []string `json:"ignored_runtime_fields"`
		}
		_ = json.Unmarshal(created, &reported)
		for _, line := range ignoredRuntimeFieldWarnings(reported.IgnoredRuntimeFields) {
			fmt.Fprintln(os.Stderr, line)
		}
	}
	return test.ID, nil
}

// ignoredRuntimeFieldWarnings words one warning per path a create response
// lists in ignored_runtime_fields, each path once.
func ignoredRuntimeFieldWarnings(paths []string) []string {
	var lines []string
	seen := map[string]bool{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		lines = append(lines, fmt.Sprintf("warning: the controller ignored the --runtime-overrides value at %s because override_fields does not list it; the run does not use it (add the path to override_fields to apply it)", path))
	}
	return lines
}

// cliCreateTestRequest is the create-test request with the run's runtime
// settings, which only apexctl run sends.
type cliCreateTestRequest struct {
	runcontract.CreateTestRequest
	RuntimeSettings json.RawMessage `json:"runtime_settings,omitempty"`
}

// requireRuntimeOverrideCapabilityContext refuses, before the script upload,
// overrides with override_fields for a controller that does not advertise the
// runtime_overrides_partial capability (GET /api/v1/dsl/config-catalog), or
// that has no catalog at all: such a controller would replace each section
// given whole. A catalog apexctl cannot read (no permission, a transient
// error) decides nothing; the create-test response is checked either way.
func (c *ApiClient) requireRuntimeOverrideCapabilityContext(ctx context.Context) error {
	if c.RuntimeSettings == nil || !runtimeOverridesNeedPartialContract(c.RuntimeSettings) {
		return nil
	}
	resp, err := c.doContext(ctx, http.MethodGet, "/api/v1/dsl/config-catalog?scope=scenario&protocol=http", nil, "")
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return cliConfigurationErrorf("the controller has no runtime settings catalog, so it predates override_fields and would replace each section given whole; upgrade the controller or send whole sections without override_fields")
	}
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var catalog struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&catalog); err != nil {
		return nil
	}
	for _, capability := range catalog.Capabilities {
		if capability == "runtime_overrides_partial" {
			return nil
		}
	}
	return cliConfigurationErrorf("the controller does not advertise the runtime_overrides_partial capability, so it would replace each section given whole instead of only the override_fields listed; upgrade the controller or send whole sections without override_fields")
}

// deleteUploadedScriptContext deletes a script this command uploaded.
func (c *ApiClient) deleteUploadedScriptContext(ctx context.Context, scriptID string) error {
	resp, err := c.doContext(ctx, http.MethodDelete, "/api/v1/scripts/"+url.PathEscape(scriptID), nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("delete answered %s: %s", resp.Status, strings.TrimSpace(string(detail)))
}

// telemetryPolicyRefusal reports a create refusal that names the chosen
// telemetry acceptance policy: a missing one ("telemetry acceptance policy
// ... was not found"), an over-long ID ("telemetry_acceptance_policy_id ...")
// or an invalid one ("... telemetry_acceptance_policy policy ... is invalid").
func telemetryPolicyRefusal(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "telemetry acceptance policy") || strings.Contains(body, "telemetry_acceptance_policy")
}

// telemetryBudgetPolicyRefusal reports a create refusal that names the
// chosen telemetry budget policy: a missing one ("telemetry budget policy ...
// was not found"), an over-long ID ("telemetry_budget_policy_id ..."), an
// invalid one ("... telemetry_policy policy ... is invalid", "telemetry
// budget policy ... is invalid") or one with another sustained window.
func telemetryBudgetPolicyRefusal(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "telemetry budget policy") || strings.Contains(body, "telemetry_budget_policy") || strings.Contains(body, "telemetry_policy policy")
}

func analysisPolicyRefusal(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "policy selection") || strings.Contains(body, "selected policy revision") || strings.Contains(body, "browser_policy") || strings.Contains(body, "journey_policy") || strings.Contains(body, "analysis_policy_selections")
}

func testBrowserPolicySelection(test runcontract.TestStatus) *runcontract.AnalysisPolicySelection {
	if test.AnalysisPolicySelections == nil {
		return nil
	}
	return test.AnalysisPolicySelections.Browser
}

func testJourneyPolicySelection(test runcontract.TestStatus) *runcontract.AnalysisPolicySelection {
	if test.AnalysisPolicySelections == nil {
		return nil
	}
	return test.AnalysisPolicySelections.Journey
}

// deleteQueuedTestContext deletes a run that was created but never started.
func (c *ApiClient) deleteQueuedTestContext(ctx context.Context, testID string) error {
	resp, err := c.doContext(ctx, http.MethodDelete, "/api/v1/tests/"+url.PathEscape(testID), nil, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	// Any other answer is checked by a read: 404 is also the answer for a run
	// the controller will not delete now (active or in a passive operation),
	// and a 500 can follow a delete that removed the run but not all of its
	// files. Only a run that can no longer be read was deleted.
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	check, err := c.doContext(ctx, http.MethodGet, "/api/v1/tests/"+url.PathEscape(testID), nil, "application/json")
	if err != nil {
		return err
	}
	defer check.Body.Close()
	if check.StatusCode == http.StatusNotFound {
		return nil
	}
	if check.StatusCode >= 200 && check.StatusCode < 300 {
		return fmt.Errorf("delete answered %s (%s) and the run is still readable", resp.Status, strings.TrimSpace(string(detail)))
	}
	return fmt.Errorf("delete answered %s (%s) and the run could not be confirmed deleted (read answered %s)", resp.Status, strings.TrimSpace(string(detail)), check.Status)
}

func (c *ApiClient) startTest(testID string) error {
	return c.startTestContext(context.Background(), testID)
}

func (c *ApiClient) startTestContext(ctx context.Context, testID string) error {
	resp, err := c.doLongSyncContextWithHeaders(ctx, http.MethodPost, "/api/v1/tests/"+url.PathEscape(testID)+"/start", nil, "application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("bad status: %s: %s", resp.Status, strings.TrimSpace(string(detail)))
	}
	return nil
}

// maxPollErrors bounds consecutive transient status-poll failures before the
// run and wait commands give up, so brief ingress/controller outages do not
// false-fail CI while persistent failures remain bounded.
const maxPollErrors = 5

func (c *ApiClient) pollTest(testID string, format string, expectSLA bool) (*ApiTestResult, error) {
	start := time.Now()
	ctx := context.Background()
	cancel := func() {}
	if c.PollTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, c.PollTimeout)
	}
	defer cancel()
	return c.pollTestContext(ctx, testID, format, expectSLA, start)
}

func (c *ApiClient) pollTestContext(ctx context.Context, testID string, format string, expectSLA bool, start time.Time) (*ApiTestResult, error) {
	timeoutError := func() error {
		return fmt.Errorf("timed out after %s waiting for test %s", c.PollTimeout, testID)
	}
	consecutiveErrors := 0
	for {
		if err := c.waitForTestPoll(ctx, 2*time.Second); err != nil {
			if c.PollTimeout > 0 && (ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded)) {
				return nil, timeoutError()
			}
			return nil, err
		}

		// GetTestStatus validates the status code (404 -> "not found", other
		// non-2xx -> error) and surfaces decode errors, so a deleted test or an
		// auth/posture flip no longer leaves Status empty and loops forever.
		test, err := c.GetTestStatusContext(ctx, testID)
		if err != nil {
			if ctx.Err() != nil && c.PollTimeout > 0 {
				return nil, timeoutError()
			}
			if isPermanentControllerHTTPError(err) {
				return nil, err
			}
			consecutiveErrors++
			if consecutiveErrors >= maxPollErrors {
				return nil, fmt.Errorf("polling test %s failed after %d consecutive errors: %w", testID, consecutiveErrors, err)
			}
			if format != "json" {
				fmt.Printf("... status check failed (%d/%d): %v\n", consecutiveErrors, maxPollErrors, err)
			}
			continue
		}
		consecutiveErrors = 0

		if format != "json" {
			fmt.Printf("... Status: %s\n", test.Status)
		}

		if isTerminalStatus(test.Status) {
			res := &ApiTestResult{
				Status:   test.Status,
				Duration: time.Since(start),
			}
			if test.LiveMetrics != nil {
				res.TotalTransactions = test.LiveMetrics.TotalTx
				res.TotalErrors = test.LiveMetrics.TotalErrors
				res.FinalSnapshot = engine.MetricsSnapshot{
					Transactions: test.LiveMetrics.TotalTx,
					TPS:          test.LiveMetrics.TPS,
					HTTPVersions: httpVersionsFromLive(test.LiveMetrics),
				}
			}
			if expectSLA {
				sla, err := c.terminalSLAStatus(ctx, testID, test.Status)
				if err != nil {
					if ctx.Err() != nil && c.PollTimeout > 0 {
						return res, timeoutError()
					}
					return res, fmt.Errorf("fetch SLA status: %w", err)
				}
				if sla != nil {
					res.SLASummary = &SLASummary{
						Evaluated:                         sla.SLAEvaluated,
						Breached:                          sla.SLABreached,
						Incomplete:                        sla.SLAIncomplete,
						Details:                           append([]string(nil), sla.Details...),
						TransactionRuleResults:            append([]runcontract.TransactionSLARuleResult(nil), sla.TransactionRuleResults...),
						TransactionResponseTimeSLAResults: append([]runcontract.TransactionResponseTimeSLAResult(nil), sla.TransactionResponseTimeSLAResults...),
						MetricSLAResults:                  analysis.CloneMetricSLAResults(finalMetricSLAResults(sla)),
						DeviceNotes:                       append([]string(nil), sla.DeviceNotes...),
					}
					if sla.SLABreached {
						return res, fmt.Errorf("SLA breached: %s", strings.Join(sla.Details, "; "))
					}
					// A failed run is reported by its status (as apexctl
					// wait does), not as an incomplete SLA outcome.
					if sla.SLAIncomplete && !isFailedTestStatus(test.Status) {
						return res, &slaIncompleteError{}
					}
				}
			}
			if isFailedTestStatus(test.Status) {
				return res, fmt.Errorf("test completed with status %s", strings.ToLower(test.Status))
			}
			return res, nil
		}
	}
}

func (c *ApiClient) waitForTestPoll(ctx context.Context, delay time.Duration) error {
	if c.pollWait != nil {
		return c.pollWait(ctx, delay)
	}
	return waitForContext(ctx, delay)
}

// GetTestStatus fetches the current managed-test record (status + live metrics).
func (c *ApiClient) GetTestStatus(testID string) (*runcontract.TestStatus, error) {
	return c.GetTestStatusContext(context.Background(), testID)
}

func (c *ApiClient) GetTestStatusContext(ctx context.Context, testID string) (*runcontract.TestStatus, error) {
	resp, err := c.doStatusReadContext(ctx, "/api/v1/tests/"+url.PathEscape(testID))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, &controllerHTTPStatusError{operation: fmt.Sprintf("test %s status", testID), status: resp.Status, statusCode: resp.StatusCode, detail: "test not found"}
	}
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &controllerHTTPStatusError{operation: fmt.Sprintf("test %s status", testID), status: resp.Status, statusCode: resp.StatusCode, detail: string(detail)}
	}
	var test runcontract.TestStatus
	if err := json.NewDecoder(resp.Body).Decode(&test); err != nil {
		return nil, err
	}
	return &test, nil
}

// WaitForTest blocks until the given test reaches a terminal state (or timeout),
// then resolves its final metrics and SLA verdict. Used by `apexctl wait` to gate
// CI pipelines on an already-started run.
func (c *ApiClient) WaitForTest(testID, format string, timeout time.Duration) (*ApiTestResult, error) {
	start := time.Now()
	if timeout > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return c.waitForTestContext(ctx, testID, format, timeout, start, nil)
	}

	// The default wait budget depends on the stored test duration, so one
	// bounded-by-HTTP-client status read is required before deriving it. The
	// resulting deadline is still anchored to start, including that first read.
	test, err := c.getTestStatusWithTolerance(context.Background(), testID, format)
	if err != nil {
		return nil, err
	}
	// The default also covers a finished run's SLA outcome that is still
	// pending while its archive finalizes.
	timeout = test.Duration + 30*time.Minute + slaStatusPendingWait
	if timeout <= 0 {
		timeout = 30*time.Minute + slaStatusPendingWait
	}
	ctx, cancel := context.WithDeadline(context.Background(), start.Add(timeout))
	defer cancel()
	return c.waitForTestContext(ctx, testID, format, timeout, start, test)
}

func (c *ApiClient) waitForTestContext(ctx context.Context, testID, format string, timeout time.Duration, start time.Time, initial *runcontract.TestStatus) (*ApiTestResult, error) {
	lastStatus := ""
	timeoutError := func() error {
		if lastStatus == "" {
			return fmt.Errorf("timed out after %s waiting for test %s", timeout, testID)
		}
		return fmt.Errorf("timed out after %s waiting for test %s (last status %s)", timeout, testID, lastStatus)
	}
	test := initial
	for {
		if test == nil {
			var err error
			test, err = c.getTestStatusWithTolerance(ctx, testID, format)
			if err != nil {
				if ctx.Err() != nil {
					return nil, timeoutError()
				}
				return nil, err
			}
		}
		lastStatus = test.Status
		if format != "json" {
			fmt.Printf("... Status: %s\n", test.Status)
		}
		if ctx.Err() != nil {
			return nil, timeoutError()
		}
		if isTerminalStatus(test.Status) {
			result, err := c.resolveTestResultContext(ctx, testID, test, time.Since(start))
			if ctx.Err() != nil {
				return result, timeoutError()
			}
			return result, err
		}
		if err := waitForContext(ctx, 2*time.Second); err != nil {
			if ctx.Err() != nil {
				return nil, timeoutError()
			}
			return nil, err
		}
		test = nil
	}
}

func (c *ApiClient) getTestStatusWithTolerance(ctx context.Context, testID, format string) (*runcontract.TestStatus, error) {
	for consecutiveErrors := 0; ; {
		test, err := c.GetTestStatusContext(ctx, testID)
		if err == nil {
			return test, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isPermanentControllerHTTPError(err) {
			return nil, err
		}
		consecutiveErrors++
		if consecutiveErrors >= maxPollErrors {
			return nil, fmt.Errorf("waiting for test %s failed after %d consecutive status errors: %w", testID, consecutiveErrors, err)
		}
		if format != "json" {
			fmt.Printf("... status check failed (%d/%d): %v\n", consecutiveErrors, maxPollErrors, err)
		}
		if err := waitForContext(ctx, 2*time.Second); err != nil {
			return nil, err
		}
	}
}

// resolveTestResult builds an ApiTestResult (with SLA verdict) from a terminal test.
func (c *ApiClient) resolveTestResult(testID string, test *runcontract.TestStatus, elapsed time.Duration) (*ApiTestResult, error) {
	return c.resolveTestResultContext(context.Background(), testID, test, elapsed)
}

func (c *ApiClient) resolveTestResultContext(ctx context.Context, testID string, test *runcontract.TestStatus, elapsed time.Duration) (*ApiTestResult, error) {
	res := &ApiTestResult{Status: test.Status, Duration: elapsed}
	if test.LiveMetrics != nil {
		res.TotalTransactions = test.LiveMetrics.TotalTx
		res.TotalErrors = test.LiveMetrics.TotalErrors
		res.FinalSnapshot = engine.MetricsSnapshot{
			Transactions: test.LiveMetrics.TotalTx,
			TPS:          test.LiveMetrics.TPS,
			HTTPVersions: httpVersionsFromLive(test.LiveMetrics),
		}
	}
	sla, err := c.terminalSLAStatus(ctx, testID, test.Status)
	if err != nil {
		return res, fmt.Errorf("fetch SLA status: %w", err)
	}
	if sla != nil {
		res.SLASummary = &SLASummary{
			Evaluated:                         sla.SLAEvaluated,
			Breached:                          sla.SLABreached,
			Incomplete:                        sla.SLAIncomplete,
			Details:                           append([]string(nil), sla.Details...),
			TransactionRuleResults:            append([]runcontract.TransactionSLARuleResult(nil), sla.TransactionRuleResults...),
			TransactionResponseTimeSLAResults: append([]runcontract.TransactionResponseTimeSLAResult(nil), sla.TransactionResponseTimeSLAResults...),
			MetricSLAResults:                  analysis.CloneMetricSLAResults(finalMetricSLAResults(sla)),
			DeviceNotes:                       append([]string(nil), sla.DeviceNotes...),
		}
	}
	if isFailedTestStatus(test.Status) {
		return res, fmt.Errorf("test completed with status %s", strings.ToLower(test.Status))
	}
	if sla != nil && sla.SLAIncomplete && !sla.SLABreached {
		return res, &slaIncompleteError{}
	}
	return res, nil
}

func isTerminalStatus(status string) bool {
	return runcontract.IsTerminalTestStatus(status)
}

// VerifyArchive re-verifies an archived run against the SHA-256 hashes recorded in
// its manifest, returning the per-artifact match/mismatch/missing verdict. A
// tampered or corrupt archive comes back as a populated report (not an error); a
// transport failure or a missing archive returns an error.
func (c *ApiClient) VerifyArchive(testID string) (*archivecontract.RunArchiveIntegrityReport, error) {
	resp, err := c.doStatusRead("/api/v1/tests/" + url.PathEscape(testID) + "/archive/verify")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("archive not found for test %s: %s", testID, strings.TrimSpace(string(detail)))
	}
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("bad status: %s: %s", resp.Status, strings.TrimSpace(string(detail)))
	}

	var report archivecontract.RunArchiveIntegrityReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		return nil, fmt.Errorf("decode integrity report: %w", err)
	}
	return &report, nil
}

// GetSLAStatus is a point-in-time read: a finished run whose archive is still
// being finalized returns errSLAStatusPending instead of waiting for it.
func (c *ApiClient) GetSLAStatus(testID string) (*runcontract.SLABreachReport, error) {
	return c.getSLAStatus(context.Background(), testID, false)
}

// slaStatusPendingBody reports the controller's machine-readable pending
// answer (5xx error text is scrubbed, so the code field is what identifies it).
func slaStatusPendingBody(body []byte) bool {
	var payload struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(body, &payload) == nil && payload.Code == "sla_status_pending"
}

// errSLAStatusPending is a finished run whose SLA outcome is still being
// judged (its archive is finalizing).
var errSLAStatusPending = errors.New("the SLA outcome is still pending: the run's archive is being finalized")

// slaStatusPendingWait bounds how long a finished run's SLA status may stay
// pending (archive finalization still judging it) when the caller set no
// deadline of its own.
const slaStatusPendingWait = 35 * time.Minute // above the controller's 30-minute finalization attempt

// terminalSLAStatus reads a finished run's SLA status. A run whose terminal
// status already fails it does not wait for a pending outcome (the verdict is
// failed either way); its SLA details are shown when already available.
func (c *ApiClient) terminalSLAStatus(ctx context.Context, testID, status string) (*runcontract.SLABreachReport, error) {
	if !isFailedTestStatus(status) {
		return c.GetSLAStatusContext(ctx, testID)
	}
	report, err := c.getSLAStatus(ctx, testID, false)
	if err != nil && ctx.Err() == nil {
		// The failed status is the verdict; SLA details are a best effort
		// (pending, or the archive failed or is unreadable).
		return nil, nil
	}
	return report, err
}

// GetSLAStatusContext waits while a finished run's SLA outcome is pending.
func (c *ApiClient) GetSLAStatusContext(ctx context.Context, testID string) (*runcontract.SLABreachReport, error) {
	return c.getSLAStatus(ctx, testID, true)
}

func (c *ApiClient) getSLAStatus(ctx context.Context, testID string, waitPending bool) (*runcontract.SLABreachReport, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, slaStatusPendingWait)
		defer cancel()
	}
	path := "/api/v1/tests/" + url.PathEscape(testID) + "/sla-status"
	const maxTransientRetries = 3
	transient := 0
	// The pending wait is bounded on its own, from the first pending
	// answer, whatever longer deadline the caller set.
	var pendingDeadline time.Time
	for {
		resp, err := c.doContext(ctx, http.MethodGet, path, nil, "")
		if err == nil && resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			var report runcontract.SLABreachReport
			if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
				return nil, err
			}
			return &report, nil
		}
		if ctx.Err() != nil {
			if resp != nil {
				_ = resp.Body.Close()
			}
			return nil, fmt.Errorf("SLA status was not available when the wait ended: %w", ctx.Err())
		}
		var detail []byte
		if err == nil {
			detail, _ = io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			// A finished run whose archive is still being finalized answers
			// 503 "... evidence is not yet available": its SLA outcome is
			// pending, not failed. Wait for it at the poll cadence (a
			// distributed run's finalization can take minutes).
			if resp.StatusCode == http.StatusServiceUnavailable && slaStatusPendingBody(detail) {
				if !waitPending {
					return nil, errSLAStatusPending
				}
				if pendingDeadline.IsZero() {
					pendingDeadline = c.now().Add(slaStatusPendingWait)
				} else if !c.now().Before(pendingDeadline) {
					return nil, fmt.Errorf("SLA status was still pending after %s: %w", slaStatusPendingWait, errSLAStatusPending)
				}
				delay := 5 * time.Second
				if seconds, parseErr := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); parseErr == nil && seconds > 0 && seconds <= 60 {
					delay = time.Duration(seconds) * time.Second
				}
				if err := c.waitForTestPoll(ctx, delay); err != nil {
					return nil, fmt.Errorf("SLA status was still pending when the wait ended: %w", err)
				}
				transient = 0 // a healthy pending answer: earlier blips are over
				continue
			}
		}
		// Transport failures and other retryable statuses keep the usual
		// bounded retries.
		if (err != nil || retryableHTTPStatus(resp.StatusCode)) && transient < maxTransientRetries {
			delay := retryDelay(transient, resp)
			transient++
			if err := waitForContext(ctx, delay); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		return nil, &controllerHTTPStatusError{operation: "SLA status request", status: resp.Status, statusCode: resp.StatusCode, detail: string(detail)}
	}
}

// RunDatasetImportProvenance describes the origin recorded when importing a
// portable run dataset archive.
type RunDatasetImportProvenance struct {
	ImportedAt            time.Time  `json:"imported_at"`
	ImportedBy            string     `json:"imported_by,omitempty"`
	SourceTestID          string     `json:"source_test_id,omitempty"`
	SourceRefKey          string     `json:"source_ref_key,omitempty"`
	SourceProjectID       string     `json:"source_project_id,omitempty"`
	SourceProjectName     string     `json:"source_project_name,omitempty"`
	SourceDomainID        string     `json:"source_domain_id,omitempty"`
	SourceDomainName      string     `json:"source_domain_name,omitempty"`
	SourceApplicationName string     `json:"source_application_name,omitempty"`
	SourceReleaseName     string     `json:"source_release_name,omitempty"`
	SourceInstanceVersion string     `json:"source_instance_version,omitempty"`
	ExportedAt            *time.Time `json:"exported_at,omitempty"`
	Format                string     `json:"format,omitempty"`
}

// RunDatasetImportTest holds the summary of a test materialized from an
// imported run dataset archive.
type RunDatasetImportTest struct {
	ID           string                      `json:"id"`
	RefKey       string                      `json:"ref_key,omitempty"`
	Name         string                      `json:"name"`
	Status       string                      `json:"status"`
	ProjectID    string                      `json:"project_id,omitempty"`
	ImportedFrom *RunDatasetImportProvenance `json:"imported_from,omitempty"`
}

// RunDatasetImportResult is returned by ImportArchiveDataset.
type RunDatasetImportResult struct {
	Test         *RunDatasetImportTest       `json:"test"`
	ImportedFrom *RunDatasetImportProvenance `json:"imported_from,omitempty"`
	Warnings     []string                    `json:"warnings,omitempty"`
}

func (c *ApiClient) doStreamContext(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := c.newRequest(method, path, body, contentType)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	client := c.Client
	if client == nil {
		client = &http.Client{}
	}
	clientCopy := *client
	// Large archive transfers rely on ctx deadlines rather than the 30s control-plane HTTP timeout.
	clientCopy.Timeout = 0
	baseRedirectPolicy := client.CheckRedirect
	clientCopy.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 && baseRedirectPolicy == nil {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if len(via) > 0 {
			origin := via[0].URL
			if strings.EqualFold(origin.Scheme, "https") && strings.EqualFold(next.URL.Scheme, "http") {
				return fmt.Errorf("refusing HTTPS-to-HTTP redirect to %s", next.URL.Redacted())
			}
			if !sameHTTPOrigin(origin, next.URL) {
				return fmt.Errorf("refusing cross-origin redirect from %s to %s", origin.Redacted(), next.URL.Redacted())
			}
		}
		if baseRedirectPolicy != nil {
			return baseRedirectPolicy(next, via)
		}
		return nil
	}
	return clientCopy.Do(req)
}

// ExportArchiveDataset downloads a portable run dataset ZIP from
// GET /api/v1/tests/{id}/dataset and writes it atomically to outputPath (or to
// the server-supplied filename in the working directory when outputPath is empty).
func (c *ApiClient) ExportArchiveDataset(ctx context.Context, testID, outputPath string, includeHAR bool) (string, int64, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return "", 0, fmt.Errorf("test id is required")
	}
	reqPath := "/api/v1/tests/" + url.PathEscape(testID) + "/dataset"
	if includeHAR {
		reqPath += "?include=har"
	}
	resp, err := c.doStreamContext(ctx, http.MethodGet, reqPath, nil, "")
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", 0, &controllerHTTPStatusError{
			operation:  "export run dataset",
			status:     resp.Status,
			statusCode: resp.StatusCode,
			detail:     string(detail),
		}
	}

	destPath := strings.TrimSpace(outputPath)
	if destPath == "" {
		destPath = parseAttachmentFilename(resp.Header.Get("Content-Disposition"))
		if destPath == "" {
			destPath = fmt.Sprintf("apexload-dataset-%s.zip", sanitizeDatasetCLIFileSegment(testID))
		}
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create output directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".apexload-dataset-*.zip.tmp")
	if err != nil {
		return "", 0, fmt.Errorf("create staging output file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	written, copyErr := io.Copy(tmp, resp.Body)
	closeErr := tmp.Close()
	if copyErr != nil {
		return "", 0, fmt.Errorf("download dataset archive: %w", copyErr)
	}
	if closeErr != nil {
		return "", 0, fmt.Errorf("close dataset archive: %w", closeErr)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", 0, fmt.Errorf("finalize dataset archive %q: %w", destPath, err)
	}
	cleanupTmp = false
	return destPath, written, nil
}

// ImportArchiveDataset uploads a portable run dataset (or legacy run archive)
// ZIP via POST /api/v1/tests/import and returns the newly materialized test.
func (c *ApiClient) ImportArchiveDataset(ctx context.Context, zipPath, projectID, applicationID, releaseID, name string) (*RunDatasetImportResult, error) {
	zipPath = strings.TrimSpace(zipPath)
	if zipPath == "" {
		return nil, fmt.Errorf("dataset archive path is required")
	}
	file, err := os.Open(zipPath)
	if err != nil {
		return nil, fmt.Errorf("open dataset archive: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat dataset archive: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%q is a directory; expected a .zip archive file", zipPath)
	}

	reader, writer := io.Pipe()
	mw := multipart.NewWriter(writer)
	writeErr := make(chan error, 1)
	go func() {
		var wErr error
		writeField := func(k, v string) {
			if wErr == nil && strings.TrimSpace(v) != "" {
				wErr = mw.WriteField(k, strings.TrimSpace(v))
			}
		}
		writeField("application_id", applicationID)
		writeField("release_id", releaseID)
		writeField("name", name)
		if wErr == nil {
			var part io.Writer
			part, wErr = mw.CreateFormFile("file", filepath.Base(zipPath))
			if wErr == nil {
				_, wErr = io.Copy(part, file)
			}
		}
		if closeErr := mw.Close(); wErr == nil {
			wErr = closeErr
		}
		if wErr != nil {
			_ = writer.CloseWithError(wErr)
		} else {
			_ = writer.Close()
		}
		writeErr <- wErr
		close(writeErr)
	}()

	reqPath := "/api/v1/tests/import"
	if pid := strings.TrimSpace(projectID); pid != "" {
		q := url.Values{}
		q.Set("project_id", pid)
		reqPath += "?" + q.Encode()
	}

	resp, err := c.doStreamContext(ctx, http.MethodPost, reqPath, reader, mw.FormDataContentType())
	if err != nil {
		_ = reader.CloseWithError(err)
		<-writeErr
		return nil, err
	}
	defer resp.Body.Close()

	// Check the HTTP status before closing the upload pipe: an early 4xx/5xx
	// response leaves the streaming writer goroutine blocked in io.Copy, and
	// closing the pipe first would turn writeErr into io.ErrClosedPipe and mask
	// the controller's error payload.
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = reader.CloseWithError(errors.New("controller rejected upload"))
		<-writeErr
		return nil, &controllerHTTPStatusError{
			operation:  "import run dataset",
			status:     resp.Status,
			statusCode: resp.StatusCode,
			detail:     string(detail),
		}
	}

	_ = reader.Close()
	if wErr := <-writeErr; wErr != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("stream dataset upload: %w", wErr)
	}

	var result RunDatasetImportResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode import response: %w", err)
	}
	return &result, nil
}

func parseAttachmentFilename(headerValue string) string {
	if strings.TrimSpace(headerValue) == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(headerValue)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(params["filename"])
	if name == "" {
		return ""
	}
	base := filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if base == "" || base == "." || base == ".." {
		return ""
	}
	return base
}

func sanitizeDatasetCLIFileSegment(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "run"
	}
	return out
}

// ReportDefinitionSummary is the part of a report definition the CLI reads
// from GET /api/v1/reports/definitions.
type ReportDefinitionSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	BaseProfile string `json:"base_profile"`
	Blocks      []struct {
		Block  string `json:"block"`
		Hidden bool   `json:"hidden,omitempty"`
	} `json:"blocks"`
	// Kind is set by the CLI: built-in, or template for a project's saved
	// template (with its Revision).
	Kind     string `json:"kind"`
	Revision int64  `json:"revision,omitempty"`
}

// Report definition kinds.
const (
	reportDefinitionKindBuiltin  = "built-in"
	reportDefinitionKindTemplate = "template"
)

// reportDefinitionList is the definitions a project can export with: the
// built-ins, then the project's templates, merged into one list.
type reportDefinitionList struct {
	Definitions    []ReportDefinitionSummary `json:"definitions"`
	CatalogVersion string                    `json:"catalog_version"`
}

// reportDefinitionsResponse is the definitions route's response: the
// built-ins under definitions, each project template under templates
// wrapping its definition.
type reportDefinitionsResponse struct {
	Definitions []ReportDefinitionSummary `json:"definitions"`
	Templates   []struct {
		Definition ReportDefinitionSummary `json:"definition"`
		Revision   int64                   `json:"revision"`
	} `json:"templates"`
	CatalogVersion string `json:"catalog_version"`
}

// ListReportDefinitions lists a project's report definitions: the built-ins
// and the project's templates.
func (c *ApiClient) ListReportDefinitions(ctx context.Context, projectID string) (*reportDefinitionList, error) {
	path := "/api/v1/reports/definitions?" + url.Values{"project_id": {projectID}}.Encode()
	resp, err := c.doContext(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &controllerHTTPStatusError{operation: "list report definitions", status: resp.Status, statusCode: resp.StatusCode, detail: string(detail)}
	}
	var response reportDefinitionsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&response); err != nil {
		return nil, fmt.Errorf("controller returned unreadable report definitions: %w", err)
	}
	list := reportDefinitionList{CatalogVersion: response.CatalogVersion, Definitions: make([]ReportDefinitionSummary, 0, len(response.Definitions)+len(response.Templates))}
	for _, definition := range response.Definitions {
		definition.Kind, definition.Revision = reportDefinitionKindBuiltin, 0
		list.Definitions = append(list.Definitions, definition)
	}
	for _, template := range response.Templates {
		definition := template.Definition
		definition.Kind, definition.Revision = reportDefinitionKindTemplate, template.Revision
		list.Definitions = append(list.Definitions, definition)
	}
	return &list, nil
}

// reportExportMaxBytes bounds a downloaded report (the controller's own
// response cap).
const reportExportMaxBytes = 64 << 20

// reportExportResult is a downloaded report.
type reportExportResult struct {
	Body []byte
	// Filename is the controller's attachment name, if it sent one.
	Filename string
	// NotCaptured names the blocks the document lists as not captured;
	// NotCapturedKnown is false when the controller sent no
	// X-Report-Not-Captured header (a render without a definition, or an
	// older controller).
	NotCaptured      []string
	NotCapturedKnown bool
}

// reportExportMaxAttempts bounds the requests one export makes while the
// controller answers 429 (its compose slots are busy). The caller's
// deadline bounds the time: a retry is sent only while the deadline leaves
// the wait plus reportExportRenderMargin, so the controller is not asked to
// render a report the client will abandon.
const reportExportMaxAttempts = 100

// reportExportRenderMargin is the time a retry must still have for the
// render once its wait is over.
const reportExportRenderMargin = 30 * time.Second

// reportExportBusyDelay bounds one wait between them: the Retry-After the
// controller sent (reportExportDefaultBusyDelay when it sent none), at most
// this.
const (
	reportExportBusyDelay        = 30 * time.Second
	reportExportDefaultBusyDelay = 2 * time.Second
)

// reportExportWait waits between export attempts; tests replace it.
var reportExportWait = waitForContext

// reportExportRetryDelay is the wait before retrying a 429: the controller's
// Retry-After (seconds or an HTTP date), bounded by reportExportBusyDelay. A
// missing, unreadable, zero, negative or past value waits
// reportExportDefaultBusyDelay, so retries never run back to back.
func reportExportRetryDelay(header string, now time.Time) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return reportExportDefaultBusyDelay
	}
	delay := parseCIRetryAfter(header, now)
	if delay <= 0 {
		return reportExportDefaultBusyDelay
	}
	return min(delay, reportExportBusyDelay)
}

// ExportReport downloads a rendered report from path (a GET report route
// with its query). A 429 (the controller is composing other reports, or
// this caller's other export) is retried after its Retry-After, up to
// reportExportMaxAttempts and while ctx's deadline leaves room for the wait
// and the render (reportExportRenderMargin).
func (c *ApiClient) ExportReport(ctx context.Context, path string) (*reportExportResult, error) {
	var resp *http.Response
	for attempt := 1; ; attempt++ {
		var err error
		resp, err = c.doStreamContext(ctx, http.MethodGet, path, nil, "")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusTooManyRequests || attempt >= reportExportMaxAttempts {
			break
		}
		delay := reportExportRetryDelay(resp.Header.Get("Retry-After"), c.now())
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < delay+reportExportRenderMargin {
			break
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if err := reportExportWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &controllerHTTPStatusError{operation: "export report", status: resp.Status, statusCode: resp.StatusCode, detail: string(detail)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, reportExportMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download report: %w", err)
	}
	if len(body) > reportExportMaxBytes {
		return nil, errors.New("the report exceeds 64 MiB")
	}
	result := &reportExportResult{Body: body, Filename: parseAttachmentFilename(resp.Header.Get("Content-Disposition"))}
	if values, ok := resp.Header[http.CanonicalHeaderKey("X-Report-Not-Captured")]; ok {
		result.NotCapturedKnown = true
		result.NotCaptured = decodeReportNotCaptured(strings.Join(values, ","))
	}
	return result, nil
}

// decodeReportNotCaptured reads the X-Report-Not-Captured header: a
// comma-separated list of percent-encoded labels.
func decodeReportNotCaptured(value string) []string {
	var labels []string
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// Each label is percent-encoded as a URI component (a space is
		// %20, a literal "+" stays "+"), so it is path-unescaped.
		label, err := url.PathUnescape(part)
		if err != nil {
			label = part
		}
		labels = append(labels, label)
	}
	return labels
}

// now is the client's clock; tests replace it through nowFunc.
func (c *ApiClient) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}
