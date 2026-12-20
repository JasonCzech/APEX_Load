package sample

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	nethtml "golang.org/x/net/html"

	"github.com/jasonczech/apexload/pkg/convert/convertresult"
	"github.com/jasonczech/apexload/pkg/convert/convertutil"
	"github.com/jasonczech/apexload/pkg/convert/correlate"
	"github.com/jasonczech/apexload/pkg/convert/credentialpolicy"
	"github.com/jasonczech/apexload/pkg/convert/diag"
	"github.com/jasonczech/apexload/pkg/convert/importreview"
	"github.com/jasonczech/apexload/pkg/convert/paramize"
	"github.com/jasonczech/apexload/pkg/convert/recordedshape"
	"github.com/jasonczech/apexload/pkg/convert/requestimport"
	"github.com/jasonczech/apexload/pkg/convert/sourceview"
	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/httpcontract"
	"github.com/jasonczech/apexload/pkg/recordingprofile"
)

type SecretBinding struct {
	RequirementID string `json:"requirement_id"`
	SecretName    string `json:"secret_name"`
}

type ImportRequest struct {
	Name                       string               `json:"name,omitempty"`
	ProjectID                  string               `json:"project_id,omitempty"`
	RecordingProfileID         string               `json:"recording_profile_id,omitempty"`
	ProfileID                  string               `json:"profile_id,omitempty"`
	ConversionPolicy           string               `json:"conversion_policy,omitempty"`
	CorrelationMode            string               `json:"correlation_mode,omitempty"`
	ResourceMode               string               `json:"resource_mode,omitempty"`
	HTTPVersionMode            string               `json:"http_version_mode,omitempty"`
	IncludeAssertions          *bool                `json:"include_assertions,omitempty"`
	InferExtractors            *bool                `json:"infer_extractors,omitempty"`
	SanitizeSensitive          *bool                `json:"sanitize_sensitive,omitempty"`
	IncludeStaticAssets        *bool                `json:"include_static_assets,omitempty"`
	PageTitleChecks            *bool                `json:"page_title_checks,omitempty"`
	AsyncScan                  *bool                `json:"async_scan,omitempty"`
	DisableSalesforce          *bool                `json:"disable_salesforce,omitempty"`
	SalesforceNative           *bool                `json:"salesforce_native,omitempty"`
	AgentforceTransform        *bool                `json:"agentforce_transform,omitempty"`
	Parameterize               bool                 `json:"parameterize,omitempty"`
	ParameterizationSelections []paramize.Selection `json:"parameterization_selections,omitempty"`
	SecretBindings             []SecretBinding      `json:"secret_bindings,omitempty"`
	Format                     string               `json:"format"`
	Content                    string               `json:"content"`
	ResponseContent            string               `json:"response_content,omitempty"`
	Options                    ConvertOptions       `json:"options,omitempty"`
}

type ConvertOptions struct {
	BaseURL             string `json:"base_url,omitempty"`
	RecordingProfileID  string `json:"recording_profile_id,omitempty"`
	ConversionPolicy    string `json:"conversion_policy,omitempty"`
	CorrelationMode     string `json:"correlation_mode,omitempty"`
	IncludeAssertions   *bool  `json:"include_assertions,omitempty"`
	InferExtractors     *bool  `json:"infer_extractors,omitempty"`
	SanitizeSensitive   *bool  `json:"sanitize_sensitive,omitempty"`
	IncludeStaticAssets *bool  `json:"include_static_assets,omitempty"`
	// PageTitleChecks adds a body_contains check on each recorded HTML page's
	// <title>, as VuGen does by default. Nil means on.
	PageTitleChecks *bool `json:"page_title_checks,omitempty"`
	// ResourceMode mirrors VuGen's resource recording choices for HAR input:
	// "runtime" (default) drops static resources for discovery at replay,
	// "in_step" attaches them to the page that requested them as explicit
	// resources, and "separate" keeps them as their own steps.
	ResourceMode string `json:"resource_mode,omitempty"`
	// HTMLSteps turns the requests of the given 1-based HAR entries into
	// HTML-mode steps (params.html_step) that resolve against the replayed
	// page. The browser recorder supplies them for an HTML-level HTTP script.
	HTMLSteps map[int]map[string]any `json:"-"`
	// Transactions (HAR input) tags each request with the transaction open
	// when it started (metadata.source_transaction). The browser recorder
	// supplies the transactions marked while recording.
	Transactions []TransactionWindow `json:"-"`
	// Notes (HAR input) attaches each note written while recording to the
	// first request that started at or after it (metadata.note), as the
	// browser script attaches a note to its next action.
	Notes []TimedNote `json:"-"`
	// AsyncScan (HAR input; default on) collapses requests a page repeated in
	// the background (poll, long-poll, push) into background conversations.
	// Off keeps them as recorded steps.
	AsyncScan *bool `json:"async_scan,omitempty"`
	// StepTransactions (HAR input) times each user step as a transaction when
	// the recording marked none (stepTransactionWindows). Nil defaults it on
	// for a HAR import (EntryPointImportHAR or EntryPointImportSalesforce) of
	// Salesforce traffic with advancing timestamps unless DisableSalesforce
	// is set, and off otherwise; a recording that marks its own transactions
	// keeps them instead.
	StepTransactions *bool `json:"step_transactions,omitempty"`
	// RecordedConcurrency (HAR input) replays the requests the browser had in
	// flight together as concurrent request groups (groupRecordedConcurrency).
	// Nil defaults it on under the same conditions as StepTransactions when
	// SalesforceNative is also on, and off otherwise.
	RecordedConcurrency *bool `json:"recorded_concurrency,omitempty"`
	// Profile is the project recording profile (HAR input): its host and
	// content-type filters, header drop list, think-time threshold and
	// correlation settings apply.
	Profile *recordingprofile.Profile `json:"-"`
	// OmitSourceReview skips the source review, which embeds a scrubbed copy
	// of the input. The proxy recorder sets it: it keeps the recording itself.
	OmitSourceReview bool `json:"-"`
	// HighConfidenceOnly rewrites only high-confidence correlations
	// (correlate.HighConfidence); the rest stay review candidates. The proxy
	// recorder sets it.
	HighConfidenceOnly bool `json:"-"`
	// ReviewOnlyCorrelations keeps every detected correlation in the review
	// list without automatically attaching extractors or rewriting consumers.
	ReviewOnlyCorrelations bool `json:"-"`
	// EntryPoint identifies the authoring entry point that invoked conversion.
	EntryPoint string `json:"-"`
	// HTTPVersionMode (HAR input) maps captured HTTP versions to leaf
	// policies: "upgrade" (default; captured h3 becomes auto+h3), "exact"
	// (captured h3 becomes 3) or "inherit" (no leaf policy). Captured HTTP/2
	// and HTTP/1.1 stay exact except under inherit.
	HTTPVersionMode            string               `json:"http_version_mode,omitempty"`
	DisableSalesforce          *bool                `json:"disable_salesforce,omitempty"`
	SalesforceNative           *bool                `json:"salesforce_native,omitempty"`
	AgentforceTransform        *bool                `json:"agentforce_transform,omitempty"`
	Parameterize               bool                 `json:"parameterize,omitempty"`
	ParameterizationSelections []paramize.Selection `json:"parameterization_selections,omitempty"`
	// SourceFileName overrides the default synthetic filename ("sample.har")
	// recorded in SourceReview when non-empty.
	SourceFileName string `json:"source_file_name,omitempty"`
	// RedactSourceReview scrubs sensitive literals from SourceReview without
	// redacting executable action headers or bodies; defaults to
	// SanitizeSensitive when nil.
	RedactSourceReview *bool `json:"redact_source_review,omitempty"`
	// FilterClientTelemetry omits pure client-telemetry Aura beacon POSTs
	// (InstrumentationBeacon / o11y) from executable actions when true and
	// static assets are not included. Unset, it defaults to true for the HAR
	// and Salesforce import entry points and false for every other caller.
	FilterClientTelemetry *bool `json:"filter_client_telemetry,omitempty"`
	// StampActionProvenance attaches har.entry_index and import_action_uid
	// metadata to converted HAR request actions for interactive API import
	// review and surgical action exclusion. Defaults to false so library
	// converter contracts stay invariant.
	StampActionProvenance bool `json:"stamp_action_provenance,omitempty"`
}

type ConvertStats struct {
	Format        string `json:"format"`
	TotalRequests int    `json:"total_requests"`
	// ConvertedActions counts the request actions in the generated script.
	ConvertedActions int `json:"converted_actions"`
	// FilteredAssets counts every request the import left out by filter:
	// static assets, client-telemetry beacons and recording-profile
	// exclusions. It therefore includes FilteredTelemetry.
	FilteredAssets int `json:"filtered_assets,omitempty"`
	// FilteredTelemetry is the subset of FilteredAssets that were
	// client-telemetry Aura beacons (InstrumentationBeacon / o11y).
	FilteredTelemetry    int `json:"filtered_telemetry,omitempty"`
	SkippedRequests      int `json:"skipped_requests,omitempty"`
	Assertions           int `json:"assertions"`
	Extractors           int `json:"extractors"`
	CorrelationsDetected int `json:"correlations_detected"`
}

type Correlation struct {
	Name        string `json:"name"`
	Source      string `json:"source"`
	Expression  string `json:"expression"`
	ExtractType string `json:"extract_type,omitempty"`
	Convert     string `json:"convert,omitempty"`
	Value       string `json:"-"`
	SampleValue string `json:"sample_value"`
	FoundInStep int    `json:"found_in_step"`
	UsedInSteps []int  `json:"used_in_steps"`
	// PreApplied is true only when conversion attached an executable extractor
	// and rewrote at least one supported consumer. Correlations whose only reuse
	// has an encoding the DSL cannot reproduce remain review candidates instead
	// of being mislabeled as already applied.
	PreApplied   bool   `json:"pre_applied,omitempty"`
	ReviewAction string `json:"review_action,omitempty"`

	// FoundInEntry and UsedInEntries are the 1-based HAR entries of
	// FoundInStep and UsedInSteps, and RuleID, Confidence and Reasons the
	// detector's ranking. They are for adapters (the proxy recorder maps
	// entries back to its request sequence) and are not serialized.
	FoundInEntry  int      `json:"-"`
	UsedInEntries []int    `json:"-"`
	RuleID        string   `json:"-"`
	Confidence    float64  `json:"-"`
	Reasons       []string `json:"-"`

	// reviewOnly keeps a correlation out of the automatic rewrite (see
	// ConvertOptions.HighConfidenceOnly) while it still takes part in
	// collision checks.
	reviewOnly bool
	// missDefault is the recorded value the extractor's variable replaced
	// (see correlationMissPolicy).
	missDefault string
}

type ConvertResult struct {
	Document          *HARDocument       `json:"-"`
	Script            *dsl.Script        `json:"script"`
	Warnings          []string           `json:"warnings,omitempty"`
	Unsupported       diag.Diagnostics   `json:"unsupported,omitempty"`
	Stats             ConvertStats       `json:"stats"`
	Correlations      []Correlation      `json:"correlations,omitempty"`
	SourceReview      *sourceview.Review `json:"source_review,omitempty"`
	EffectiveSettings *EffectiveSettings `json:"effective_settings,omitempty"`

	// ProtectedRequirements is a one-shot adapter-to-API handoff for source
	// values needed to bind the generated {{secret.*}} references. It is never
	// serialized with the conversion result.
	ProtectedRequirements credentialpolicy.ProtectedRequirements `json:"-"`

	// Baseline holds the raw recorded observation of each converted request
	// (HAR input), with ID the index of its action in the final script.
	// Requests folded into a background conversation are left out. It holds
	// source values and is never serialized.
	Baseline []correlate.Observation `json:"-"`
}

type exchange struct {
	SourceEntryID int
	Method        string
	URL           string
	HTTPVersion   string
	Headers       map[string]string
	HeaderList    dsl.HeaderList
	Body          string
	BodyEncoding  string
	FileAssets    []dsl.DataSource
	Metadata      map[string]any
	Response      *response
	StartedAt     time.Time
	HasStartedAt  bool
	DurationMs    float64
	TimeoutMs     int
	// ReviewFindings attach to the action generated from this exchange (for
	// example the integrated-auth gate from normalizeRecordedExchanges).
	ReviewFindings []importreview.Finding
	// SourceSecrets retains source-only values that do not survive in a
	// projected request surface (for example cURL -u input or arguments of an
	// unsupported option). It is consumed only by source-review redaction.
	SourceSecrets []string
	// ProtectedInputs names form/query controls discovered from protected HTML
	// inputs (<input type="password">, one-time-code, or Salesforce identity
	// verification) so source-review redaction scrubs their values when enabled.
	ProtectedInputs []string
	// StepName names the generated action (the recorder's step name), and
	// RecordedThinkTimeMs is the pause the recorder measured, or the tester
	// edited, before this request (HasRecordedThinkTime).
	StepName             string
	RecordedThinkTimeMs  int64
	HasRecordedThinkTime bool
	// Note is the HAR entry's comment: a note the tester wrote on this
	// request in the recorder (or another tool's annotation).
	Note string
	// CacheValidatorsDropped marks a captured request whose browser cache
	// validators were removed (see dropHARCacheValidators): replay asks for
	// the full response.
	CacheValidatorsDropped bool
	// TelemetryBeaconOmitted marks an Aura instrumentation beacon whose body
	// the HAR export dropped; the import leaves it out instead of gating it.
	TelemetryBeaconOmitted bool
	// ContentEncoding compresses the readable Body on the wire at replay
	// (params.content_encoding): the request was a gzip or deflate upload.
	ContentEncoding string
}

type response struct {
	ContentCapture requestimport.ResponseContentCapture
	Status         int
	Headers        map[string]string
	HeaderList     dsl.HeaderList
	Body           string
}

// Evidence redaction of sensitive headers is shared with the paramize package
// (paramize.SensitiveHeaderKey); credential review uses the narrower
// credential.ImportCredentialHeader, as every importer does.

const (
	rawHTTPRequestDelimiter  = "\n\n### APEXLOAD REQUEST ###\n\n"
	rawHTTPResponseDelimiter = "\n\n### APEXLOAD RESPONSE ###\n\n"
)

func Convert(req ImportRequest) (*ConvertResult, error) {
	format := normalizeFormat(req.Format)
	if format == "" {
		return nil, errors.New("format is required")
	}
	if strings.TrimSpace(req.Content) == "" {
		return nil, errors.New("content is required")
	}
	if req.Options.RecordingProfileID == "" {
		req.Options.RecordingProfileID = convertutil.FirstNonEmpty(req.RecordingProfileID, req.ProfileID)
	}
	if req.Options.ConversionPolicy == "" {
		req.Options.ConversionPolicy = req.ConversionPolicy
	}
	if req.Options.CorrelationMode == "" {
		req.Options.CorrelationMode = req.CorrelationMode
	}
	if req.Options.ResourceMode == "" {
		req.Options.ResourceMode = req.ResourceMode
	}
	if req.Options.HTTPVersionMode == "" {
		req.Options.HTTPVersionMode = req.HTTPVersionMode
	}
	if req.Options.IncludeAssertions == nil {
		req.Options.IncludeAssertions = req.IncludeAssertions
	}
	if req.Options.InferExtractors == nil {
		req.Options.InferExtractors = req.InferExtractors
	}
	if req.Options.SanitizeSensitive == nil {
		req.Options.SanitizeSensitive = req.SanitizeSensitive
	}
	if req.Options.IncludeStaticAssets == nil {
		req.Options.IncludeStaticAssets = req.IncludeStaticAssets
	}
	if req.Options.PageTitleChecks == nil {
		req.Options.PageTitleChecks = req.PageTitleChecks
	}
	if req.Options.AsyncScan == nil {
		req.Options.AsyncScan = req.AsyncScan
	}
	if req.Options.DisableSalesforce == nil {
		req.Options.DisableSalesforce = req.DisableSalesforce
	}
	if req.Options.SalesforceNative == nil {
		req.Options.SalesforceNative = req.SalesforceNative
	}
	if req.Options.AgentforceTransform == nil {
		req.Options.AgentforceTransform = req.AgentforceTransform
	}
	if !req.Options.Parameterize {
		req.Options.Parameterize = req.Parameterize
	}
	if len(paramize.SelectedIDsForScript(req.Options.ParameterizationSelections, 0)) == 0 &&
		(len(paramize.SelectedIDsForScript(req.ParameterizationSelections, 0)) > 0 || len(req.Options.ParameterizationSelections) == 0) {
		req.Options.ParameterizationSelections = req.ParameterizationSelections
	}

	var highConfidencePtr *bool
	if req.Options.HighConfidenceOnly {
		hc := true
		highConfidencePtr = &hc
	}
	entryPoint := req.Options.EntryPoint
	if entryPoint == "" {
		entryPoint = EntryPointImportSample
	}
	effectiveSettings, err := ResolveConversionPolicy(PolicyResolutionInput{
		EntryPoint:             entryPoint,
		Format:                 format,
		ConversionPolicy:       req.Options.ConversionPolicy,
		CorrelationMode:        req.Options.CorrelationMode,
		IncludeAssertions:      req.Options.IncludeAssertions,
		InferExtractors:        req.Options.InferExtractors,
		IncludeStaticAssets:    req.Options.IncludeStaticAssets,
		PageTitleChecks:        req.Options.PageTitleChecks,
		ResourceMode:           req.Options.ResourceMode,
		AsyncScan:              req.Options.AsyncScan,
		HTTPVersionMode:        req.Options.HTTPVersionMode,
		HighConfidenceOnly:     highConfidencePtr,
		ReviewOnlyCorrelations: req.Options.ReviewOnlyCorrelations,
		DisableSalesforce:      req.Options.DisableSalesforce,
		SalesforceNative:       req.Options.SalesforceNative,
		AgentforceTransform:    req.Options.AgentforceTransform,
		Parameterize:           req.Options.Parameterize || len(paramize.SelectedIDsForScript(req.Options.ParameterizationSelections, 0)) > 0,
		RecordingProfileID:     req.Options.RecordingProfileID,
		Profile:                req.Options.Profile,
	})
	if err != nil {
		return nil, err
	}

	var (
		exchanges         []exchange
		warnings          []string
		diagnostics       diag.Collector
		filtered          int
		telemetryFiltered int
		skipped           int
	)

	httpVersionMode := effectiveSettings.HTTPVersionMode
	var document *HARDocument
	var pageResources map[int][]any
	switch format {
	case "raw_http":
		exchanges, warnings, err = parseRawHTTP(req.Content, req.ResponseContent, req.Options.BaseURL)
	case "curl":
		exchanges, warnings, err = parseCurl(req.Content, req.ResponseContent, &diagnostics)
	case "rest_json":
		exchanges, warnings, err = parseRESTJSON(req.Content)
	case "har":
		includeStatic := convertutil.BoolOption(req.Options.IncludeStaticAssets, false) || strings.EqualFold(effectiveSettings.ResourceMode, "separate")
		document, err = ParseHARDocument(req.Content)
		if err != nil {
			break
		}
		exchanges, warnings, filtered, skipped, err = document.parse(includeStatic, httpVersionMode, &diagnostics)
		// The HAR and Salesforce importers leave client-telemetry beacons out
		// by default; recorder, browser-HTTP and sample conversions keep the
		// traffic the browser sent unless a caller asks for the filter.
		filterTelemetryDefault := entryPoint == EntryPointImportHAR || entryPoint == EntryPointImportSalesforce
		if err == nil && !includeStatic && convertutil.BoolOption(req.Options.FilterClientTelemetry, filterTelemetryDefault) {
			exchanges, telemetryFiltered = filterClientTelemetryExchanges(exchanges)
			filtered += telemetryFiltered
			if telemetryFiltered > 0 {
				diagnostics.Add(diag.Info, "HAR telemetry beacon", "HAR import", fmt.Sprintf("%d client-telemetry Aura beacon request(s) were omitted from the executable script", telemetryFiltered))
			}
		}
		if err == nil && !includeStatic && strings.EqualFold(effectiveSettings.ResourceMode, "in_step") {
			pageResources = document.inStepResources()
		}
	default:
		return nil, fmt.Errorf("unsupported format %q", req.Format)
	}
	if err != nil {
		return nil, err
	}
	if len(exchanges) == 0 {
		return nil, errors.New("no requests found in sample input")
	}
	if format == "har" && req.Options.Profile != nil {
		var drops recordingProfileDrops
		exchanges, drops = applyRecordingProfileFilters(exchanges, req.Options.Profile)
		filtered += drops.total()
		warnings = append(warnings, drops.warnings(req.Options.Profile.Name)...)
		if len(exchanges) == 0 {
			return nil, errors.New("the recording profile filtered out every request")
		}
	}
	exchanges, normalizationWarnings := normalizeRecordedExchanges(exchanges, format)
	defaultRedactSourceReview := convertutil.BoolOption(req.Options.SanitizeSensitive, req.Options.Profile != nil && req.Options.Profile.ScrubSensitive)
	redactSourceReview := convertutil.BoolOption(req.Options.SanitizeSensitive, false) || convertutil.BoolOption(req.Options.RedactSourceReview, defaultRedactSourceReview)
	htmlSteps := req.Options.HTMLSteps
	if format == "har" {
		if redactSourceReview {
			var htmlStepWarnings []string
			htmlSteps, htmlStepWarnings = retainHTMLStepsForConversion(exchanges, htmlSteps)
			warnings = append(warnings, htmlStepWarnings...)
		}
		if len(htmlSteps) > 0 {
			forgetHTMLStepRequestValues(exchanges, htmlSteps)
		}
	}
	warnings = append(warnings, normalizationWarnings...)
	if len(exchanges) == 0 {
		return nil, errors.New("no requests found in sample input")
	}
	// Step transactions are placed once the requests are built (below), so
	// they can leave out the background requests the recorded shape folds.
	isHARImportFlow := format == "har" && (entryPoint == EntryPointImportHAR || entryPoint == EntryPointImportSalesforce)
	// Generic HAR mode is a HAR import (or browser capture) whose Salesforce
	// native authoring, on by default for those entry points, was turned off.
	// The recorder and sample importers never default it on and offer no such
	// option, so their output keeps no generic Aura guard or warning.
	genericAuraMode := format == "har" && (isHARImportFlow || entryPoint == EntryPointBrowserHTTP) && !effectiveSettings.SalesforceNative && !effectiveSettings.DisableSalesforce
	defaultSalesforceShaping := isHARImportFlow && !effectiveSettings.DisableSalesforce && isSalesforceImportTraffic(exchanges) && exchangesHaveTimestampProgression(exchanges)
	stepTransactions := format == "har" && len(req.Options.Transactions) == 0 && convertutil.BoolOption(req.Options.StepTransactions, defaultSalesforceShaping)
	recordedConcurrency := format == "har" && convertutil.BoolOption(req.Options.RecordedConcurrency, defaultSalesforceShaping && effectiveSettings.SalesforceNative)
	if stepTransactions && exchangesCarryRecordedTransactions(exchanges) {
		stepTransactions = false
		warnings = append(warnings, "Step transactions were not added: the recording already marks its transactions, which the script keeps.")
	}
	// A recorded Salesforce Mobile SDK or desktop sign-in reads its
	// credentials from a users file and is reviewed before correlation
	// (salesforce_signin.go). disable_salesforce asks for a generic script,
	// so the recorded sign-in and sign-out stay where they were recorded, but
	// the steps that act on the org at load (a password reset, an identity
	// verification) are still gated.
	var signIn *salesforceSignIn
	if format == "har" {
		if found := findSalesforceSignIn(exchanges); found != nil {
			if effectiveSettings.DisableSalesforce {
				gateSalesforceSignInSideEffects(exchanges)
			} else {
				signIn = found
				signIn.prepareExchanges(exchanges)
			}
		}
	}

	includeAssertions := effectiveSettings.IncludeAssertions
	inferExtractors := effectiveSettings.InferExtractors
	pageTitleChecks := effectiveSettings.PageTitleChecks
	baseURL := strings.TrimSpace(req.Options.BaseURL)
	if baseURL == "" {
		baseURL = detectBaseURL(exchanges)
	}
	if baseURL == "" {
		warnings = append(warnings, "base URL could not be derived automatically; absolute URLs will be preserved in actions")
	}

	correlations := []Correlation{}
	correlationVars := map[string]string{}
	correlationVarSources := map[string]int{}
	extraCorrelationExtractors := map[int][]dsl.Extractor{}
	if inferExtractors {
		var analysisWarnings []string
		var settings *recordingprofile.CorrelationSettings
		if req.Options.Profile != nil {
			settings = &req.Options.Profile.Correlation
		}
		if format == "har" {
			var omission correlate.StaticEvidenceOmission
			correlations, analysisWarnings, omission, err = detectHARCorrelationsWithSettings(exchanges, settings)
			if note := omission.Note(); note != "" {
				warnings = append(warnings, note)
				diagnostics.Add(diag.Info, "HAR correlation evidence", "HAR import", note)
			}
		} else if settings != nil {
			correlations, analysisWarnings, _, err = detectHARCorrelationsWithSettings(exchanges, settings)
		} else {
			correlations, err = detectCorrelationsChecked(exchanges)
		}
		if err != nil {
			if !errors.Is(err, correlate.ErrCorrelationWorkLimit) {
				return nil, fmt.Errorf("detect correlations: %w", err)
			}
			// A deterministic work limit must not fail the import: the script still
			// converts, just without automatic correlation rewrites.
			correlations = nil
			warnings = append(warnings, fmt.Sprintf("correlation analysis was not completed and no automatic correlation rewrites were applied: %v", err))
		}
		correlations = collapseSameSourceDuplicateCorrelations(exchanges, correlations)
		if effectiveSettings.ReviewOnlyCorrelations {
			for index := range correlations {
				correlations[index].reviewOnly = true
			}
		} else if effectiveSettings.HighConfidenceOnly {
			for index := range correlations {
				correlations[index].reviewOnly = !correlate.HighConfidence(correlate.Correlation{Confidence: correlations[index].Confidence})
			}
		}
		if len(analysisWarnings) > 0 {
			// Incomplete analysis misses correlations; it does not invalidate the
			// ones found. Each detected correlation finished its reuse and
			// client-origin checks (a budget stop discards the candidate in
			// flight), so they are applied while the unanalyzed gap stays
			// visible. A value seen inside a longer identifier is held for review
			// because the skipped part may hold that longer value.
			detail := "correlation coverage is incomplete; detected correlations were fully checked and applied (except values that also occur inside a longer identifier, which are held for review), but values in the unanalyzed part keep their recorded literals and need review: " + strings.Join(analysisWarnings, "; ")
			warnings = append(warnings, detail)
			diagnostics.Add(diag.Warning, "HAR correlation analysis incomplete", "HAR import", detail)
			correlationVars, correlationVarSources, extraCorrelationExtractors = prepareIncompleteCorrelationApplication(exchanges, correlations)
		} else {
			correlationVars, correlationVarSources, extraCorrelationExtractors = prepareCorrelationApplication(exchanges, correlations)
		}
		if len(correlations) == 0 {
			warnings = append(warnings, "no reusable correlation values were detected across the provided samples")
		}
	}

	scriptName := strings.TrimSpace(req.Name)
	if scriptName == "" {
		scriptName = defaultScriptName(exchanges)
	}

	result := &ConvertResult{
		Document: document,
		Script: &dsl.Script{
			Name:          scriptName,
			Version:       "1.0.0",
			Protocol:      "http",
			GeneratedBy:   "sample-import",
			GeneratedFrom: format,
			CreatedAt:     time.Now(),
			Config: dsl.ScriptConfig{
				BaseURL: baseURL,
				ThinkTime: dsl.ThinkTimeConfig{
					Type:   "fixed",
					MeanMs: 1000,
				},
				Pacing: dsl.PacingConfig{Type: "none"},
				RunLogic: dsl.RunLogicConfig{
					Iterations:       0,
					AutoTransactions: "none",
				},
				// continue_on_error is left unset for the scenario policy to decide.
				ErrorHandling: dsl.ErrorHandlingConfig{
					MaxRetries: 0,
				},
				Log: dsl.LogConfig{Level: "standard"},
			},
		},
		Warnings:     warnings,
		Correlations: correlations,
		Stats: ConvertStats{
			Format:            format,
			TotalRequests:     len(exchanges) + filtered + skipped,
			FilteredAssets:    filtered,
			FilteredTelemetry: telemetryFiltered,
			SkippedRequests:   skipped,
		},
	}
	if warning := requestimport.ApplyIntegratedAuth(result.Script, integratedAuthHosts(exchanges)); warning != "" {
		result.Warnings = append(result.Warnings, warning)
	}
	if format == "raw_http" && rawHTTP11Only(exchanges) {
		// Raw HTTP/1.1 connection-specific headers are executable only when the
		// script requires HTTP/1.1. Leaving the config in automatic negotiation
		// mode would make import-time validation and runtime replay disagree.
		result.Script.Config.HTTP.Version = "1.1"
	}
	if javaHTTPConfig, ok := detectJavaHTTPConfig(exchanges); ok {
		result.Script.Protocol = "java_http"
		result.Script.Config.JavaHTTP = javaHTTPConfig
		result.Warnings = append(result.Warnings, "Java-over-HTTP serialized-object traffic was imported in byte-preserving embedded mode; request/object mappings are not applied without a governed java_vuser sidecar flow")
	}
	var sourceFiles map[string]string
	var sourceLocations []sampleSourceLocation
	if !req.Options.OmitSourceReview {
		sourceFiles = sampleSourceFiles(format, req.Content, req.ResponseContent, req.Options.SourceFileName)
		sourceLocations = sampleSourceLocations(format, req.Content, req.ResponseContent, exchanges, req.Options.SourceFileName)
	}
	sourceMappings := make([]sourceview.Mapping, 0, len(exchanges))
	finalizationReports := make([]requestimport.Report, 0, len(exchanges))
	defer func() {
		clearSampleReportRequirementValues(finalizationReports)
	}()
	credentialNames := credentialpolicy.NewNameRegistry()

	notesAt, unplacedNotes := placeNotes(req.Options.Notes, exchanges)
	if unplacedNotes > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%d note(s) written while recording are not in the script: the recording's requests have no start times to place them by", unplacedNotes))
	}
	// Requests tagged with another transaction than the one marked around
	// them, by pair of names.
	var retagged []transactionConflict

	for idx, ex := range exchanges {
		stepVars := correlationVarsAvailableAtStep(correlationVars, correlationVarSources, idx+1)
		mergeFileAssets(result.Script, ex.FileAssets)
		target := relativeTarget(ex.URL, baseURL)
		headers := cloneHeaders(ex.Headers)
		headerList := cloneHeaderList(ex.HeaderList)

		body := ex.Body
		if ex.BodyEncoding == "" {
			body = applyCorrelationVars(body, stepVars)
		}
		target = applyCorrelationVars(target, stepVars)
		headers = applyCorrelationVarsToHeaders(headers, stepVars)
		headerList = applyCorrelationVarsToHeaderList(headerList, stepVars)

		var actionParams map[string]any
		if resources := pageResources[ex.SourceEntryID]; len(resources) > 0 {
			actionParams = map[string]any{"resources": resources}
		}
		action := dsl.Action{
			Params:       actionParams,
			Name:         exchangeActionName(idx, ex),
			Type:         "request",
			Method:       strings.ToUpper(ex.Method),
			Target:       target,
			Headers:      headers,
			HeaderList:   headerList,
			Body:         body,
			BodyEncoding: ex.BodyEncoding,
			Metadata:     cloneMetadata(ex.Metadata),
		}
		if format == "har" && req.Options.StampActionProvenance && ex.SourceEntryID > 0 {
			if action.Metadata == nil {
				action.Metadata = map[string]any{}
			}
			action.Metadata["har.entry_index"] = ex.SourceEntryID
			if existingUID, _ := action.Metadata[dsl.ImportActionUIDMetadataKey].(string); !dsl.IsValidImportActionUID(existingUID) {
				action.Metadata[dsl.ImportActionUIDMetadataKey] = fmt.Sprintf("har-entry-%d", ex.SourceEntryID)
			}
		}
		requestimport.CorrelateHARQueryStringValues(action.Metadata, stepVars, applyCorrelationVars)
		if ex.ContentEncoding != "" {
			if action.Params == nil {
				action.Params = map[string]any{}
			}
			action.Params[httpprotocol.RequestContentEncodingParam] = ex.ContentEncoding
		}
		if name := transactionAt(req.Options.Transactions, ex); name != "" {
			tagged, _ := action.Metadata[harSourceTransactionMeta].(string)
			switch {
			case tagged == "":
				if action.Metadata == nil {
					action.Metadata = map[string]any{}
				}
				action.Metadata[harSourceTransactionMeta] = name
			case tagged != name:
				retagged = noteTransactionConflict(retagged, tagged, name)
			}
		}
		// The request's own note, then those marked before it while recording.
		if note := joinNotes(ex.Note, notesAt[idx]); note != "" {
			if action.Metadata == nil {
				action.Metadata = map[string]any{}
			}
			action.Metadata["note"] = note
		}
		if htmlStep := htmlSteps[ex.SourceEntryID]; htmlStep != nil && format == "har" {
			// The page decides the URL, body and encoding at replay.
			if action.Params == nil {
				action.Params = map[string]any{}
			}
			action.Params[httpprotocol.HTMLStepParam] = htmlStep
			action.Target = "#html-step"
			action.Body, action.BodyEncoding = "", ""
			// The live page is the Referer, as for any HTML-mode step; the
			// recorded one may carry the recorded page's values.
			for name := range action.Headers {
				if strings.EqualFold(name, "Content-Type") || strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "Referer") {
					delete(action.Headers, name)
				}
			}
			action.HeaderList = withoutHeaders(action.HeaderList, "Content-Type", "Content-Length", "Referer")
		}
		if ex.TimeoutMs > 0 {
			action.TimeoutMs = ex.TimeoutMs
		}
		if isExplicitRedirectStep(ex) {
			zero := 0
			action.MaxRedirects = &zero
		}
		applyExchangeReviewFindings(&action, ex)
		if thinkTimeMs, ok := thinkTimeAfterThreshold(exchanges, idx, thinkThreshold(req.Options.Profile)); ok {
			action.ThinkTimeAfter = true
			action.ThinkTime = dsl.ThinkTimeConfig{
				Type:   "fixed",
				MeanMs: thinkTimeMs,
			}
		}

		if len(action.Headers) == 0 {
			action.Headers = nil
		}
		convertutil.ApplySOAPActionHints(&action)

		if ex.Response != nil {
			if includeAssertions && ex.Response.Status > 0 {
				action.Assertions = append(action.Assertions, dsl.Assertion{Type: "status_code", Expected: replayedStatus(ex)})
				if location := responseSourceLocation(sourceLocations, idx); location.SourceFile != "" {
					sourceMappings = append(sourceMappings, sourceview.Mapping{
						SourceFile: location.SourceFile,
						StartLine:  location.StartLine,
						EndLine:    location.EndLine,
						Function:   "response_status",
						TargetPath: fmt.Sprintf("actions[%d].assertions[%d]", idx, len(action.Assertions)-1),
						TargetName: "status_code",
						TargetKind: "assertion",
						Status:     "contributor",
						Notes:      "Sample response status was converted into a generated assertion.",
					})
				}
				result.Stats.Assertions++
			}
			if pageTitleChecks {
				if title := requestimport.RecordedPageTitle(responseHeaderValue(ex.Response, "Content-Type"), ex.Response.Status, ex.Response.Body, correlationValues(correlations)); title != "" {
					action.Assertions = append(action.Assertions, dsl.Assertion{Type: "body_contains", Value: title})
					result.Stats.Assertions++
				}
			}
			// In generic HAR mode, guard /aura POSTs against HTTP-200 Aura
			// envelope errors.
			if includeAssertions && genericAuraMode && isGenericAuraPostExchange(ex) {
				if !strings.Contains(ex.Response.Body, "/*ERROR*/") {
					action.Assertions = append(action.Assertions, dsl.Assertion{Type: "body_not_contains", Value: "/*ERROR*/"})
					result.Stats.Assertions++
				}
			}
			if inferExtractors {
				for _, corr := range correlations {
					if corr.PreApplied && corr.FoundInStep == idx+1 {
						onMiss, defaultValue := correlationMissPolicy(corr, corr.missDefault)
						action.Extractors = append(action.Extractors, dsl.Extractor{
							Name:         corr.Name,
							Source:       corr.Source,
							Type:         extractorTypeForCorrelation(corr),
							Expression:   corr.Expression,
							Convert:      corr.Convert,
							OnMiss:       onMiss,
							DefaultValue: defaultValue,
						})
						if location := responseSourceLocation(sourceLocations, idx); location.SourceFile != "" {
							sourceMappings = append(sourceMappings, sourceview.Mapping{
								SourceFile: location.SourceFile,
								StartLine:  location.StartLine,
								EndLine:    location.EndLine,
								Function:   "response_correlation",
								TargetPath: fmt.Sprintf("actions[%d].extractors[%d]", idx, len(action.Extractors)-1),
								TargetName: corr.Name,
								TargetKind: "extractor",
								Status:     "contributor",
								Notes:      "Sample response value was converted into a generated extractor.",
							})
						}
						result.Stats.Extractors++
					}
				}
				for _, extractor := range extraCorrelationExtractors[idx+1] {
					action.Extractors = append(action.Extractors, extractor)
					if location := responseSourceLocation(sourceLocations, idx); location.SourceFile != "" {
						sourceMappings = append(sourceMappings, sourceview.Mapping{
							SourceFile: location.SourceFile,
							StartLine:  location.StartLine,
							EndLine:    location.EndLine,
							Function:   "response_correlation",
							TargetPath: fmt.Sprintf("actions[%d].extractors[%d]", idx, len(action.Extractors)-1),
							TargetName: extractor.Name,
							TargetKind: "extractor",
							Status:     "contributor",
							Notes:      "Encoded sample response value was converted into a generated extractor.",
						})
					}
					result.Stats.Extractors++
				}
			}
		}

		location := requestSourceLocation(sourceLocations, idx)
		actionPath := fmt.Sprintf("actions[%d]", idx)
		action, report, err := finalizeSampleRequestAction(
			action,
			ex,
			actionPath,
			location,
			format,
			credentialNames,
			sampleProvenVariables(stepVars),
		)
		if err != nil {
			return nil, fmt.Errorf("finalize sample request %d: %w", idx+1, err)
		}
		finalizationReports = append(finalizationReports, report)
		sourceMappings = append(sourceMappings, sourceview.Mapping{
			SourceFile: location.SourceFile,
			StartLine:  location.StartLine,
			EndLine:    location.EndLine,
			Function:   sampleSourceFunction(format),
			TargetPath: actionPath,
			TargetName: action.Name,
			TargetKind: "action",
			Status:     "converted",
			Notes:      "Source request was converted into a generated APEX Load action.",
		})
		result.Script.Actions = append(result.Script.Actions, action)
		result.Stats.ConvertedActions++
	}

	applySOAPSampleProtocol(result.Script, &result.Warnings)
	if len(pageResources) > 0 && simulateBrowserCacheForPageResources(result.Script) {
		diagnostics.Add(diag.Info, "HAR page resources", "HAR import", "Recorded static resources are attached to the pages that requested them, and browser cache simulation is on: each resource is fetched once per new user and then served from the virtual user's cache as its response headers allow, as a browser does. The cache applies to the script's own GET steps too, so a step whose response the server marks cacheable is also served from the cache while it is fresh. Turn off Simulate browser cache in Runtime Settings to fetch every resource and step every time.")
	}
	if signIn != nil {
		if note := signIn.addUsersDataSource(result.Script); note != "" {
			result.Warnings = append(result.Warnings, note)
		}
	}
	cappedPauses := capRecordedPauses(result.Script)
	finalized, err := requestimport.FinalizeScript(result.Script, finalizationReports, requestimport.FinalizeOptions{})
	if err != nil {
		return nil, err
	}
	result.ProtectedRequirements.Store(finalized.Requirements)
	clearSampleRequirements(finalized.Requirements)
	result.Script = finalized.Script
	if format == "har" {
		structureMultipartBodies(result.Script)
	}

	if gap := result.Stats.TotalRequests - result.Stats.FilteredAssets - result.Stats.SkippedRequests - result.Stats.ConvertedActions; gap > 0 {
		diagnostics.Add(diag.Warning, "Sample completeness guard", format, fmt.Sprintf("%d request(s) were parsed but not converted into actions", gap))
	}
	for _, conflict := range retagged {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%d recorded request(s) tagged with transaction %q started while transaction %q was marked; the script tags them %q but times them inside %q", conflict.count, conflict.tagged, conflict.marked, conflict.tagged, conflict.marked))
	}
	var timestampsNote string
	if format == "har" {
		if timestampsNote = applyRecordedClientTimestamps(result.Script, document, req.Content); timestampsNote != "" {
			result.Warnings = append(result.Warnings, timestampsNote)
		}
		var shapeWarnings []string
		var newIndex []int
		var startedAt []time.Time
		// stepStarts places late-listed requests inside the step they join,
		// for the transaction markers only.
		var stepStarts map[int]time.Time
		if stepTransactions {
			windows, member, reason := stepTransactionWindows(exchanges, thinkThreshold(req.Options.Profile), shapingFoldedExchanges(result.Script, exchanges, document, effectiveSettings.AsyncScan, req.Options.Profile.BackgroundRequestPatterns()), signIn.stepBoundary(exchanges))
			if len(windows) == 0 {
				if reason != "" {
					result.Warnings = append(result.Warnings, "Step transactions were not added: "+reason+".")
				}
			} else if req.Options.StepTransactions != nil || len(windows) >= 2 || signIn != nil {
				tagStepTransactions(result.Script.Actions, windows, member)
				req.Options.Transactions = windows
				stepStarts = stepMarkerStarts(exchanges, windows, member)
			}
		}
		sourceMappings, newIndex, startedAt, shapeWarnings = shapeRecordedHAR(result.Script, exchanges, document, effectiveSettings.AsyncScan, req.Options.Profile.BackgroundRequestPatterns(), sourceMappings)
		result.Warnings = append(result.Warnings, shapeWarnings...)
		if len(req.Options.Transactions) > 0 {
			if newIndex == nil {
				startedAt = exchangeStartTimes(exchanges, len(result.Script.Actions))
			}
			for exchangeIndex, at := range stepStarts {
				position := exchangeIndex
				if newIndex != nil {
					position = -1
					if exchangeIndex < len(newIndex) {
						position = newIndex[exchangeIndex]
					}
				}
				if position >= 0 && position < len(startedAt) {
					startedAt[position] = at
				}
			}
			positions, note := insertTransactionMarkers(result.Script, startedAt, req.Options.Transactions)
			if note != "" {
				result.Warnings = append(result.Warnings, note)
			}
			if positions != nil {
				// The baseline and source mappings name actions by index.
				newIndex = composeActionIndex(newIndex, positions)
				moved := recordedshape.Result{NewIndex: positions}
				for index := range sourceMappings {
					sourceMappings[index].TargetPath, _ = moved.RemapPath(sourceMappings[index].TargetPath)
				}
			}
		}
		if signIn != nil {
			var moved int
			var notMoved string
			newIndex, sourceMappings, moved, notMoved = signIn.moveToInit(result.Script, exchanges, newIndex, sourceMappings)
			result.Warnings = append(result.Warnings, signIn.warnings(moved, notMoved)...)
			if moved > 0 {
				var teardownMoved int
				var carried []string
				var stays string
				newIndex, sourceMappings, teardownMoved, carried, stays = signIn.moveLogoutToTeardown(result.Script, exchanges, newIndex, sourceMappings)
				result.Warnings = append(result.Warnings, logoutWarnings(teardownMoved, carried, stays)...)
			}
			signIn.restoreRecordedBodies(exchanges)
		}
		if recordedConcurrency {
			var groups, refused int
			sourceMappings, newIndex, groups, refused = groupRecordedConcurrency(result.Script, exchanges, newIndex, sourceMappings, thinkThreshold(req.Options.Profile))
			if groups > 0 {
				diagnostics.Add(diag.Info, "HAR concurrent requests", "HAR import", fmt.Sprintf("%d group(s) of requests the browser had in flight together replay concurrently, as the recording sent them; their requests are left out of the replay comparison baseline", groups))
			}
			if refused > 0 {
				diagnostics.Add(diag.Info, "HAR concurrent requests", "HAR import", fmt.Sprintf("%d run(s) of requests the browser had in flight together replay one after another: they cannot form a valid concurrent group (a request uses another's extracted value, or the group exceeds the runtime's preparation limit)", refused))
			}
		}
		result.Baseline = recordedBaseline(exchanges, newIndex)
	}
	if genericAuraMode && scriptHasUncorrelatedAuraToken(result.Script) {
		result.Warnings = append(result.Warnings, "Generic HAR mode left one or more aura.token values literal in /aura requests; enable Salesforce native authoring or extract __Host-ERIC_* Set-Cookie from /one/one.app before replay.")
	}
	for index := range result.Correlations {
		corr := &result.Correlations[index]
		corr.FoundInEntry = exchangeEntry(exchanges, corr.FoundInStep)
		corr.UsedInEntries = make([]int, 0, len(corr.UsedInSteps))
		for _, step := range corr.UsedInSteps {
			corr.UsedInEntries = append(corr.UsedInEntries, exchangeEntry(exchanges, step))
		}
	}
	result.Unsupported = append(diagnostics.Items(), finalized.Diagnostics...)
	if timestampsNote != "" {
		result.Unsupported = append(result.Unsupported, diag.Diagnostic{Code: ClientTimestampsDiagnosticCode, Element: "Client-generated timestamps", Location: "HAR requests", Detail: timestampsNote, Severity: diag.Warning})
	}
	result.Stats.CorrelationsDetected = len(correlations)
	if !req.Options.OmitSourceReview {
		var redactedFiles map[string]bool
		var originalLengths map[string]int
		if redactSourceReview {
			redactedFiles, originalLengths = redactSourceReviewSecrets(sourceFiles, exchanges)
		}
		result.SourceReview = sourceview.Build(sourceFiles, sourceMappings)
		if result.SourceReview != nil && len(originalLengths) > 0 {
			for i := range result.SourceReview.SourceFiles {
				sf := &result.SourceReview.SourceFiles[i]
				if origLen, ok := originalLengths[sf.Path]; ok {
					sf.OriginalBytes = origLen
					// A file over the retention limit keeps only its redacted
					// preview, even when redaction shrank that preview under
					// the display limit. A smaller file redaction shrank to
					// the display limit is whole, so its Truncated flag stays
					// as Build set it.
					if origLen > sourceview.MaxFullTextBytes {
						sf.FullText = ""
						sf.Truncated = true
					}
				}
				if redactedFiles[sf.Path] {
					sf.Redacted = true
				}
			}
		}
	}
	result.EffectiveSettings = effectiveSettings
	convertutil.SanitizeScriptDSLTemplates(result.Script, nil)
	// Shaping can fold a capped pause into another step and push that one
	// over again, so the two passes can count one pause twice: report the
	// larger count.
	if warning := cappedPausesWarning(max(cappedPauses, capRecordedPauses(result.Script))); warning != "" {
		result.Warnings = append(result.Warnings, warning)
	}
	return result, nil
}

// ClientTimestampsDiagnosticCode marks the note that recorded client
// timestamps get a fresh value at replay.
const ClientTimestampsDiagnosticCode = "client_generated_timestamps"

// exchangeStartTimes is when each action started in the recording, for a
// script that holds one action per exchange (zero when unknown); nil when it
// does not.
func exchangeStartTimes(exchanges []exchange, actions int) []time.Time {
	if len(exchanges) != actions {
		return nil
	}
	times := make([]time.Time, len(exchanges))
	for index, ex := range exchanges {
		if ex.HasStartedAt {
			times[index] = ex.StartedAt
		}
	}
	return times
}

// composeActionIndex follows each original action through a reshape
// (newIndex, nil when there was none) and then positions.
func composeActionIndex(newIndex, positions []int) []int {
	if newIndex == nil {
		return positions
	}
	composed := make([]int, len(newIndex))
	for index, shaped := range newIndex {
		composed[index] = -1
		if shaped >= 0 && shaped < len(positions) {
			composed[index] = positions[shaped]
		}
	}
	return composed
}

// exchangeEntry is the source entry of a 1-based step.
func exchangeEntry(exchanges []exchange, step int) int {
	if step < 1 || step > len(exchanges) {
		return 0
	}
	return exchanges[step-1].SourceEntryID
}

// recordedBaseline is the raw observation of each converted exchange, with
// ID its action index after shaping (newIndex, when the script was shaped);
// exchanges folded into a conversation are left out.
func recordedBaseline(exchanges []exchange, newIndex []int) []correlate.Observation {
	baseline := make([]correlate.Observation, 0, len(exchanges))
	for index, ex := range exchanges {
		id := index
		if newIndex != nil {
			if index >= len(newIndex) || newIndex[index] < 0 {
				continue
			}
			id = newIndex[index]
		}
		observation := correlate.Observation{
			ID:                     id,
			RequestURL:             ex.URL,
			RequestBody:            ex.Body,
			RequestBodyTransformed: ex.BodyEncoding != "",
			RequestHeaders:         correlationObservationHeaders(ex.Headers, ex.HeaderList),
		}
		if ex.Response != nil {
			observation.ResponseBody = ex.Response.Body
			observation.ResponseHeaders = requestimport.ResponseContentBaselineHeaders(correlationObservationHeaders(ex.Response.Headers, ex.Response.HeaderList), ex.Response.ContentCapture)
			observation.ResponseStatus = ex.Response.Status
		}
		baseline = append(baseline, observation)
	}
	return baseline
}

// exchangeActionName names an exchange's action: its recorded step name, or
// its method and path.
func exchangeActionName(index int, ex exchange) string {
	if name := strings.TrimSpace(ex.StepName); name != "" {
		return fmt.Sprintf("%02d - %s", index+1, name)
	}
	return actionName(index, ex.Method, ex.URL)
}

func isExplicitRedirectStep(ex exchange) bool {
	if ex.Response == nil || ex.Response.Status < 300 || ex.Response.Status > 399 {
		return false
	}
	return headerLookup(ex.Response.Headers, "Location") != ""
}

func exchangesHaveTimestampProgression(exchanges []exchange) bool {
	if len(exchanges) < 2 {
		return false
	}
	var first time.Time
	hasProgression := false
	for i, ex := range exchanges {
		if !ex.HasStartedAt {
			return false
		}
		if i == 0 {
			first = ex.StartedAt
		} else if !ex.StartedAt.Equal(first) {
			hasProgression = true
		}
	}
	return hasProgression
}

// isSalesforceImportTraffic reports a capture of a Salesforce application:
// Lightning (Aura, one.app) or sign-in (frontdoor.jsp) traffic, or a capture
// that is mostly Salesforce hosts (Classic). A single request to a Salesforce
// host from another site, such as a Web-to-Lead form post or an Embedded
// Service config load, does not make it one.
func isSalesforceImportTraffic(exchanges []exchange) bool {
	salesforceHosts := 0
	for _, ex := range exchanges {
		parsed, err := url.Parse(ex.URL)
		if err != nil {
			continue
		}
		p := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
		if p == "/aura" || strings.HasSuffix(p, "/aura") || p == "/one/one.app" || strings.HasSuffix(p, "/secur/frontdoor.jsp") {
			return true
		}
		host := strings.ToLower(parsed.Hostname())
		if strings.HasSuffix(host, ".salesforce.com") ||
			strings.HasSuffix(host, ".force.com") ||
			strings.HasSuffix(host, ".salesforce-setup.com") {
			salesforceHosts++
		}
	}
	return salesforceHosts > 0 && salesforceHosts*2 > len(exchanges)
}

func isGenericAuraPostExchange(ex exchange) bool {
	if !strings.EqualFold(ex.Method, "POST") {
		return false
	}
	p := strings.ToLower(strings.TrimRight(urlPath(ex.URL), "/"))
	return p == "/aura" || strings.HasSuffix(p, "/aura")
}

func scriptHasUncorrelatedAuraToken(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	check := func(actions []dsl.Action) bool {
		for _, a := range actions {
			if !strings.EqualFold(a.Method, "POST") || !strings.Contains(a.Body, "aura.token=") {
				continue
			}
			for _, field := range strings.Split(a.Body, "&") {
				k, v, ok := strings.Cut(field, "=")
				if !ok || k != "aura.token" {
					continue
				}
				v = strings.TrimSpace(v)
				if v != "" && v != "null" && v != "undefined" && !strings.Contains(v, "{{") && !strings.Contains(v, "%7B%7B") && !strings.Contains(v, "%7b%7b") {
					return true
				}
			}
		}
		return false
	}
	return check(script.Init) || check(script.Actions) || check(script.Teardown)
}

func mergeFileAssets(script *dsl.Script, assets []dsl.DataSource) {
	if script == nil || len(assets) == 0 {
		return
	}
	byName := make(map[string]int, len(script.DataSources))
	for i, source := range script.DataSources {
		byName[strings.TrimSpace(source.Name)] = i
	}
	for _, asset := range assets {
		asset.Name = strings.TrimSpace(asset.Name)
		if asset.Name == "" {
			continue
		}
		asset.Type = "file"
		if existingIndex, ok := byName[asset.Name]; ok {
			existing := script.DataSources[existingIndex]
			if existing.FileName == "" {
				existing.FileName = asset.FileName
			}
			if existing.ContentType == "" {
				existing.ContentType = asset.ContentType
			}
			if existing.Path == "" {
				existing.Path = asset.Path
			}
			if existing.StorageRef == "" {
				existing.StorageRef = asset.StorageRef
			}
			if existing.InlineData == "" {
				existing.InlineData = asset.InlineData
			}
			if existing.Encoding == "" {
				existing.Encoding = asset.Encoding
			}
			existing.Type = "file"
			script.DataSources[existingIndex] = existing
			continue
		}
		byName[asset.Name] = len(script.DataSources)
		script.DataSources = append(script.DataSources, asset)
	}
}

func thinkTimeAfter(exchanges []exchange, index int) (float64, bool) {
	return thinkTimeAfterThreshold(exchanges, index, 500*time.Millisecond)
}

// maxRecordedPauseMs is the longest think time a script may hold. A longer
// recorded pause is capped to it rather than failing the import.
const maxRecordedPauseMs = float64(dsl.MaxConfiguredProtocolTimeoutMS)

// capRecordedPauses caps every think time the import derived from recorded
// timing at maxRecordedPauseMs, wherever shaping put it (steps, folded
// background requests, socket steps, transaction markers, init, teardown and
// nested steps), and returns how many it capped. It runs before the script
// is finalized and again once its shape is final, so no later step can grow
// a pause past the cap.
func capRecordedPauses(script *dsl.Script) int {
	if script == nil {
		return 0
	}
	capped := 0
	var walk func(actions []dsl.Action)
	walk = func(actions []dsl.Action) {
		for i := range actions {
			if actions[i].ThinkTime.MeanMs > maxRecordedPauseMs {
				actions[i].ThinkTime.MeanMs = maxRecordedPauseMs
				capped++
			}
			for _, branch := range actions[i].Control.ActionBranches() {
				walk(branch.Actions)
			}
		}
	}
	walk(script.Init)
	walk(script.Actions)
	walk(script.Teardown)
	return capped
}

// cappedPausesWarning reports the recorded pauses capRecordedPauses capped.
func cappedPausesWarning(capped int) string {
	if capped == 0 {
		return ""
	}
	noun := "pauses"
	if capped == 1 {
		noun = "pause"
	}
	return fmt.Sprintf("%d recorded %s longer than an hour (a capture left idle, or captures recorded at different times) became one-hour think times, the longest a script allows; shorten them if the journey does not pause that long.", capped, noun)
}

func thinkThreshold(profile *recordingprofile.Profile) time.Duration {
	if profile == nil {
		return recordingprofile.DefaultThinkTimeMs * time.Millisecond
	}
	return time.Duration(profile.ThinkTimeThreshold()) * time.Millisecond
}

// thinkTimeAfterThreshold is the recorded pause after an exchange, when it
// exceeds threshold.
func thinkTimeAfterThreshold(exchanges []exchange, index int, threshold time.Duration) (float64, bool) {
	if index < 0 || index >= len(exchanges)-1 {
		return 0, false
	}
	current := exchanges[index]
	next := exchanges[index+1]
	if next.HasRecordedThinkTime {
		// The recorder measured the pause before the next request, or the
		// tester edited it.
		if time.Duration(next.RecordedThinkTimeMs)*time.Millisecond > threshold {
			return float64(next.RecordedThinkTimeMs), true
		}
		return 0, false
	}
	if current.HasStartedAt && next.HasStartedAt {
		gap := next.StartedAt.Sub(current.StartedAt) - time.Duration(current.DurationMs*float64(time.Millisecond))
		if gap > threshold {
			return float64(gap / time.Millisecond), true
		}
	}
	return 0, false
}

func detectBaseURL(exchanges []exchange) string {
	for _, ex := range exchanges {
		parsed, err := url.Parse(ex.URL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		return parsed.Scheme + "://" + parsed.Host
	}
	return ""
}

func actionName(index int, method, rawURL string) string {
	parsed, err := url.Parse(rawURL)
	path := rawURL
	if err == nil && parsed.Path != "" {
		path = parsed.Path
	}
	path = strings.Trim(path, "/")
	if path == "" {
		path = "root"
	}
	path = strings.ReplaceAll(path, "/", " ")
	return fmt.Sprintf("%02d - %s %s", index+1, strings.ToUpper(method), path)
}

func relativeTarget(rawURL, baseURL string) string {
	if baseURL == "" {
		return rawURL
	}
	parsedRaw, rawErr := url.Parse(rawURL)
	parsedBase, baseErr := url.Parse(baseURL)
	if rawErr == nil && parsedRaw.User != nil {
		// Userinfo is a credential-bearing request surface. Relativizing would
		// silently discard it before the shared projector can externalize and
		// review-gate the value.
		return rawURL
	}
	if rawErr == nil && baseErr == nil && parsedRaw.Scheme != "" && parsedBase.Scheme != "" &&
		strings.EqualFold(parsedRaw.Scheme, parsedBase.Scheme) &&
		strings.EqualFold(parsedRaw.Hostname(), parsedBase.Hostname()) &&
		effectivePort(parsedRaw) == effectivePort(parsedBase) {
		target := parsedRaw.RequestURI()
		if target == "" {
			return "/"
		}
		return target
	}
	return rawURL
}

func effectivePort(parsed *url.URL) string {
	if port := parsed.Port(); port != "" {
		return port
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func defaultScriptName(exchanges []exchange) string {
	if len(exchanges) == 0 {
		return "Sample_Import"
	}
	parsed, err := url.Parse(exchanges[0].URL)
	if err == nil && parsed.Path != "" {
		name := strings.Trim(parsed.Path, "/")
		name = strings.ReplaceAll(name, "/", "_")
		if name != "" {
			return strings.ToUpper(exchanges[0].Method) + "_" + sanitizeIdentifier(name)
		}
	}
	return "Sample_Import"
}

// Accounting reports this conversion's completeness in the terms every importer
// shares. See convertresult.Accounting.
func (result *ConvertResult) Accounting() convertresult.Accounting {
	if result == nil {
		return convertresult.Accounting{}
	}
	return convertresult.New(
		result.Stats.TotalRequests,
		result.Stats.ConvertedActions,
		result.Stats.FilteredAssets+result.Stats.SkippedRequests,
		result.SourceReview.ReviewOnlyActionCount(),
	)
}

// responseHeaderValue returns a recorded response header, ignoring case.
func responseHeaderValue(resp *response, name string) string {
	if resp == nil {
		return ""
	}
	for key, value := range resp.Headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	for _, header := range resp.HeaderList {
		if strings.EqualFold(header.Name, name) {
			return header.Value
		}
	}
	return ""
}

// correlationValues lists the recorded values the correlation pass found.
func correlationValues(correlations []Correlation) []string {
	values := make([]string, 0, len(correlations))
	for _, corr := range correlations {
		values = append(values, corr.Value)
	}
	return values
}

// replayedStatus is the status a converted request should get. A 304 the
// browser's cache revalidation earned becomes the full response once the
// validators are gone: 206 for a range request, 200 otherwise.
func replayedStatus(ex exchange) int {
	if !ex.CacheValidatorsDropped || ex.Response.Status != http.StatusNotModified {
		return ex.Response.Status
	}
	if headerLookup(ex.Headers, "Range") != "" {
		return http.StatusPartialContent
	}
	return http.StatusOK
}

func withoutHeaders(list dsl.HeaderList, names ...string) dsl.HeaderList {
	if len(list) == 0 {
		return list
	}
	kept := list[:0:0]
	for _, header := range list {
		drop := false
		for _, name := range names {
			drop = drop || strings.EqualFold(header.Name, name)
		}
		if !drop {
			kept = append(kept, header)
		}
	}
	return kept
}

// forgetHTMLStepRequestValues drops the recorded body and query of requests
// that become HTML-mode steps. The page supplies them at replay, so they must
// not make the correlation pass extract hidden fields or link parameters that
// nothing sends any more.
func forgetHTMLStepRequestValues(exchanges []exchange, steps map[int]map[string]any) {
	for i := range exchanges {
		if steps[exchanges[i].SourceEntryID] == nil {
			continue
		}
		exchanges[i].Body, exchanges[i].BodyEncoding = "", ""
		if parsed, err := url.Parse(exchanges[i].URL); err == nil {
			parsed.RawQuery = ""
			exchanges[i].URL = parsed.String()
		}
	}
}

func isSalesforceVerificationExchangeURL(rawURL string) bool {
	return strings.Contains(strings.ToLower(urlPath(rawURL)), "/_ui/identity/verification/")
}

func appendProtectedInputName(fields []string, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" || slices.Contains(fields, name) {
		return fields
	}
	return append(fields, name)
}

func appendSalesforceVerificationInputs(fields []string, ex exchange) []string {
	for _, vField := range []string{"smc", "emc"} {
		fields = appendProtectedInputName(fields, vField)
	}
	for _, rawSurface := range []string{ex.Body, urlQuery(ex.URL)} {
		if rawSurface == "" || strings.HasPrefix(strings.TrimSpace(rawSurface), "{") {
			continue
		}
		for _, part := range strings.Split(rawSurface, "&") {
			key, val, ok := strings.Cut(part, "=")
			if !ok || val == "" {
				continue
			}
			if decoded, err := url.QueryUnescape(key); err == nil {
				key = decoded
			}
			key = strings.TrimSpace(key)
			switch strings.ToLower(key) {
			case "", "save", "cancel", "returl", "starturl", "_confirmationtoken":
				continue
			}
			fields = appendProtectedInputName(fields, key)
		}
	}
	return fields
}

func urlQuery(rawURL string) string {
	_, q, ok := strings.Cut(rawURL, "?")
	if !ok {
		return ""
	}
	q, _, _ = strings.Cut(q, "#")
	return q
}

func exchangeMentionsInputControl(ex exchange, control string) bool {
	lowerControl := strings.ToLower(strings.TrimSpace(control))
	if lowerControl == "" {
		return false
	}
	if strings.Contains(strings.ToLower(ex.Body), lowerControl) ||
		strings.Contains(strings.ToLower(ex.URL), lowerControl) {
		return true
	}
	return encodedPairsMentionControl(urlQuery(ex.URL), lowerControl) ||
		encodedPairsMentionControl(ex.Body, lowerControl)
}

func encodedPairsMentionControl(text, lowerControl string) bool {
	if strings.TrimSpace(text) == "" || lowerControl == "" {
		return false
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		for _, part := range strings.FieldsFunc(line, func(r rune) bool { return r == '&' || r == ';' }) {
			key, _, hasEq := strings.Cut(strings.TrimSpace(part), "=")
			if !hasEq {
				continue
			}
			key = strings.Trim(strings.TrimSpace(key), `"'`)
			if decoded, err := url.QueryUnescape(key); err == nil {
				key = decoded
			} else if decoded, err := url.PathUnescape(key); err == nil {
				key = decoded
			}
			if strings.ToLower(strings.TrimSpace(key)) == lowerControl {
				return true
			}
		}
	}
	return false
}

func retainHTMLStepsForConversion(exchanges []exchange, steps map[int]map[string]any) (map[int]map[string]any, []string) {
	kept := make(map[int]map[string]any, len(steps))
	for entryID, step := range steps {
		kept[entryID] = step
	}
	var notes []string
	visited := make(map[int]bool, len(steps))
	protectedControls := make(map[string]bool)
	var sortedControls []string
	type htmlPageKey struct {
		body         string
		verification bool
	}
	seenHTMLPages := make(map[htmlPageKey]bool)
	for i := range exchanges {
		ex := &exchanges[i]
		isVerification := isSalesforceVerificationExchangeURL(ex.URL)
		if isVerification {
			ex.ProtectedInputs = appendSalesforceVerificationInputs(ex.ProtectedInputs, *ex)
		}
		for _, control := range sortedControls {
			if exchangeMentionsInputControl(*ex, control) {
				ex.ProtectedInputs = appendProtectedInputName(ex.ProtectedInputs, control)
			}
		}
		if step := kept[ex.SourceEntryID]; step != nil {
			visited[ex.SourceEntryID] = true
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(step["kind"])), "form") {
				fieldNames := stepFieldNames(step["fields"])
				downgraded := false
				for _, fieldName := range fieldNames {
					if fieldRequiresPlainRequest(fieldName, protectedControls) {
						if !downgraded {
							delete(kept, ex.SourceEntryID)
							notes = append(notes, fmt.Sprintf("HTML form step for HAR entry %d stays a URL request because field %q is sensitive", ex.SourceEntryID, fieldName))
							downgraded = true
						}
						ex.ProtectedInputs = appendProtectedInputName(ex.ProtectedInputs, fieldName)
					}
				}
				if !downgraded && isVerification && len(fieldNames) > 0 {
					delete(kept, ex.SourceEntryID)
					notes = append(notes, fmt.Sprintf("HTML form step for HAR entry %d stays a URL request because field %q is sensitive", ex.SourceEntryID, fieldNames[0]))
					for _, fieldName := range fieldNames {
						if !strings.EqualFold(fieldName, "save") && !strings.EqualFold(fieldName, "cancel") {
							ex.ProtectedInputs = appendProtectedInputName(ex.ProtectedInputs, fieldName)
						}
					}
				}
			}
		}
		if ex.Response != nil && ex.Response.Body != "" {
			ct := strings.ToLower(headerLookup(ex.Response.Headers, "Content-Type"))
			if strings.Contains(ct, "html") || strings.Contains(strings.ToLower(ex.Response.Body), "<input") || strings.Contains(strings.ToLower(ex.Response.Body), "<form") {
				key := htmlPageKey{body: ex.Response.Body, verification: isVerification}
				if !seenHTMLPages[key] {
					seenHTMLPages[key] = true
					added := false
					for name := range htmlInputProtectedControlsForPage(ex.Response.Body, isVerification) {
						if !protectedControls[name] {
							protectedControls[name] = true
							sortedControls = append(sortedControls, name)
							added = true
						}
					}
					if added {
						sort.Strings(sortedControls)
					}
				}
			}
		}
	}
	if len(visited) < len(steps) {
		remaining := make([]int, 0, len(steps)-len(visited))
		for entryID := range kept {
			if !visited[entryID] {
				remaining = append(remaining, entryID)
			}
		}
		sort.Ints(remaining)
		for _, entryID := range remaining {
			step := kept[entryID]
			if step == nil || !strings.EqualFold(strings.TrimSpace(fmt.Sprint(step["kind"])), "form") {
				continue
			}
			for _, fieldName := range stepFieldNames(step["fields"]) {
				if fieldRequiresPlainRequest(fieldName, protectedControls) {
					delete(kept, entryID)
					notes = append(notes, fmt.Sprintf("HTML form step for HAR entry %d stays a URL request because field %q is sensitive", entryID, fieldName))
					break
				}
			}
		}
	}
	return kept, notes
}

func stepFieldNames(raw any) []string {
	var names []string
	switch items := raw.(type) {
	case []any:
		for _, item := range items {
			switch entry := item.(type) {
			case map[string]any:
				if name, _ := entry["name"].(string); strings.TrimSpace(name) != "" {
					names = append(names, strings.TrimSpace(name))
				}
			case map[string]string:
				if name := strings.TrimSpace(entry["name"]); name != "" {
					names = append(names, name)
				}
			}
		}
	case []map[string]any:
		for _, entry := range items {
			if name, _ := entry["name"].(string); strings.TrimSpace(name) != "" {
				names = append(names, strings.TrimSpace(name))
			}
		}
	case []map[string]string:
		for _, entry := range items {
			if name := strings.TrimSpace(entry["name"]); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

func fieldRequiresPlainRequest(fieldName string, protectedControls map[string]bool) bool {
	if credential.SensitiveName(fieldName) {
		return true
	}
	switch credential.NormalizeName(fieldName) {
	case "pw", "otp", "totp", "mfa", "passcode", "onetimecode", "verificationcode":
		return true
	}
	return protectedControls[fieldName]
}

func htmlInputProtectedControls(pageHTML string) map[string]bool {
	return htmlInputProtectedControlsForPage(pageHTML, false)
}

func htmlInputIsTextEntry(typeVal string) bool {
	switch strings.ToLower(strings.TrimSpace(typeVal)) {
	case "hidden", "submit", "button", "reset", "image", "checkbox", "radio", "file", "range", "color":
		return false
	default:
		return true
	}
}

func htmlInputProtectedControlsForPage(pageHTML string, isSalesforceVerificationPage bool) map[string]bool {
	if pageHTML == "" {
		return nil
	}
	var protected map[string]bool
	tok := nethtml.NewTokenizer(strings.NewReader(pageHTML))
	for {
		tt := tok.Next()
		if tt == nethtml.ErrorToken {
			return protected
		}
		if tt != nethtml.StartTagToken && tt != nethtml.SelfClosingTagToken {
			continue
		}
		token := tok.Token()
		if !strings.EqualFold(token.Data, "input") || len(token.Attr) == 0 {
			continue
		}
		var nameVal, typeVal, autoVal string
		var seenName, seenType, seenAuto bool
		for _, attr := range token.Attr {
			if attr.Namespace != "" {
				continue
			}
			switch strings.ToLower(attr.Key) {
			case "name":
				if !seenName {
					seenName = true
					nameVal = strings.TrimSpace(attr.Val)
				}
			case "type":
				if !seenType {
					seenType = true
					typeVal = attr.Val
				}
			case "autocomplete":
				if !seenAuto {
					seenAuto = true
					autoVal = attr.Val
				}
			}
		}
		if nameVal == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(typeVal), "password") {
			if protected == nil {
				protected = make(map[string]bool)
			}
			protected[nameVal] = true
			continue
		}
		autoTokens := strings.Fields(strings.ToLower(autoVal))
		if slices.Contains(autoTokens, "one-time-code") || slices.Contains(autoTokens, "current-password") || slices.Contains(autoTokens, "new-password") {
			if protected == nil {
				protected = make(map[string]bool)
			}
			protected[nameVal] = true
			continue
		}
		if isSalesforceVerificationPage && htmlInputIsTextEntry(typeVal) {
			if protected == nil {
				protected = make(map[string]bool)
			}
			protected[nameVal] = true
		}
	}
}

// simulateBrowserCacheForPageResources turns browser cache simulation on for a
// script whose pages carry their recorded resources (resource_mode in_step),
// unless it is already set: without it, every page would fetch every
// resource again on each visit, which no browser does. It reports whether it
// turned the simulation on.
func simulateBrowserCacheForPageResources(script *dsl.Script) bool {
	if script == nil {
		return false
	}
	attached := false
	for index := range script.Actions {
		if _, ok := script.Actions[index].Params["resources"]; ok {
			attached = true
			break
		}
	}
	if !attached {
		return false
	}
	if script.Config.BrowserEmulation == nil {
		script.Config.BrowserEmulation = &dsl.BrowserEmulationConfig{}
	}
	if script.Config.BrowserEmulation.Cache == nil {
		script.Config.BrowserEmulation.Cache = &dsl.BrowserCacheSimulationConfig{}
	}
	if script.Config.BrowserEmulation.Cache.SimulateCache != nil {
		return false
	}
	on := true
	script.Config.BrowserEmulation.Cache.SimulateCache = &on
	return true
}
