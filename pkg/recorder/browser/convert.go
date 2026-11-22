package browser

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/convert/convertutil"
	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	browserprotocol "github.com/jasonczech/apexload/pkg/protocol/browsercontract"
	"github.com/jasonczech/apexload/pkg/recordingprofile"
	"github.com/jasonczech/apexload/pkg/selector"
)

// minRecordedThinkTimeMs filters out sub-perceptual gaps, mirroring the proxy
// recorder converter's threshold.
const minRecordedThinkTimeMs = 500

type ConvertOptions struct {
	ScriptName string
	// MaxThinkTimeMs caps recorded think time per action (0 = no cap).
	MaxThinkTimeMs int
	// StepRange trims conversion to an inclusive 1-based step-sequence window;
	// zero bounds mean "from the start" / "to the end".
	StepRange StepRange
	// SplitAtTransactions emits one script per top-level transaction instead of
	// a single combined script.
	SplitAtTransactions bool
	// Profile, when set, supplies saved recording options such as ScrubSensitive.
	Profile *recordingprofile.Profile `json:"profile,omitempty"`
	// ScrubSensitive opts into rewriting password and one-time-code fills to
	// {{env.*}} placeholders during conversion. Off by default.
	ScrubSensitive bool `json:"scrub_sensitive,omitempty"`
}

// StepRange is an inclusive 1-based step-sequence window. Zero bounds are open.
type StepRange struct {
	StartSeq int `json:"start_seq,omitempty"`
	EndSeq   int `json:"end_seq,omitempty"`
}

func (r StepRange) contains(seq int) bool {
	if r.StartSeq > 0 && seq < r.StartSeq {
		return false
	}
	if r.EndSeq > 0 && seq > r.EndSeq {
		return false
	}
	return true
}

func (r StepRange) empty() bool { return r.StartSeq == 0 && r.EndSeq == 0 }

type ConvertStats struct {
	TotalSteps       int `json:"total_steps"`
	ConvertedActions int `json:"converted_actions"`
	Navigations      int `json:"navigations"`
	Assertions       int `json:"assertions"`
	SyncPolicies     int `json:"sync_policies"`
	SkippedSteps     int `json:"skipped_steps"`
	Transactions     int `json:"transactions"`
	Notes            int `json:"notes"`
	Dialogs          int `json:"dialogs"`
	Scripts          int `json:"scripts"`
}

type ConvertResult struct {
	Script   *dsl.Script  `json:"script"`
	Warnings []string     `json:"warnings,omitempty"`
	Stats    ConvertStats `json:"stats"`
	// Scripts holds every generated script. For the single-script path it has
	// exactly one element equal to Script; for SplitAtTransactions it has one
	// per transaction.
	Scripts []*dsl.Script `json:"scripts,omitempty"`
}

// TransactionSuggestion proposes a transaction boundary at a page navigation.
type TransactionSuggestion struct {
	Name      string `json:"name"`
	AtStepSeq int    `json:"at_step_seq"`
	URL       string `json:"url"`
}

// sectionedAction pairs a generated action with its DSL section.
type sectionedAction struct {
	action    dsl.Action
	section   string
	timestamp time.Time
	// width and height are the page size the action's step was recorded at;
	// zero for an action no step with a reported size produced.
	width, height int
}

// timelineEntry interleaves recorded interaction steps with explicit
// navigations and user-inserted markers so the generated actions preserve
// real-world order.
type timelineEntry struct {
	timestamp time.Time
	step      *Step
	navURL    string
	marker    *Marker
	wsURL     string
	wsFrame   *WebSocketFrame
	wsOpen    bool
	section   string
}

// Convert turns a recorded session into a browser-protocol DSL script with
// ranked selector metadata, inferred sync policies, recorded think times,
// assertion actions, transaction markers, and section routing. The session's
// side-car HAR is not consumed here — it stays available for network-level
// script generation through pkg/convert/har. With opts.SplitAtTransactions the
// result carries one script per top-level transaction in result.Scripts.
func Convert(session *Session, opts ConvertOptions) *ConvertResult {
	if opts.Profile != nil && opts.Profile.ScrubSensitive {
		opts.ScrubSensitive = true
	}
	if session != nil && session.ScrubSensitive {
		opts.ScrubSensitive = true
	}
	result := &ConvertResult{Stats: ConvertStats{TotalSteps: len(session.Steps)}}
	name := strings.TrimSpace(opts.ScriptName)
	if name == "" {
		name = "Recorded Browser Script"
	}
	baseURL, startTarget := splitStartURL(session.StartURL)

	assembled, promotedSignInToInit := assembleActionsWithSignIn(session, opts, baseURL, result)

	if opts.SplitAtTransactions {
		// Each split script replays at the size its own steps were recorded
		// at (splitByTransaction), and warns for itself.
		scripts := splitByTransaction(assembled, name, session, baseURL, startTarget, result)
		if len(scripts) > 0 {
			result.Scripts = scripts
			result.Script = scripts[0]
			result.Stats.Scripts = len(scripts)
			result.Stats.ConvertedActions = countScriptActions(scripts)
			finalizeConvertWarnings(session, result)
			for _, s := range result.Scripts {
				convertutil.SanitizeScriptDSLTemplates(s, nil)
			}
			return result
		}
		result.Warnings = append(result.Warnings,
			"split at transactions requested, but no transactions were found — produced a single script instead")
	}

	script := newBrowserScript(name, session, baseURL)
	viewports := recordedViewports(assembled)
	applyReplayViewport(script, session, viewports)
	if session.StartURL != "" {
		nav := sectionedAction{
			action:  navigateAction(session.StartURL, startTarget),
			section: initialNavigationSection(session, opts, assembled, promotedSignInToInit),
		}
		assembled = append([]sectionedAction{nav}, assembled...)
		result.Stats.Navigations++
	}
	partitionInto(script, assembled)
	result.Script = script
	result.Scripts = []*dsl.Script{script}
	result.Stats.Scripts = 1
	result.Stats.ConvertedActions = len(assembled)
	if warning := resizedWhileRecordingWarning(session, viewports, ""); warning != "" {
		result.Warnings = append(result.Warnings, warning)
	}
	finalizeConvertWarnings(session, result)
	convertutil.SanitizeScriptDSLTemplates(result.Script, nil)
	return result
}

// assembleActions walks the trimmed timeline and produces section-tagged
// actions, threading transaction tags and notes onto the actions they enclose.
func assembleActions(session *Session, opts ConvertOptions, baseURL string, result *ConvertResult) []sectionedAction {
	out, _ := assembleActionsWithSignIn(session, opts, baseURL, result)
	return out
}

func assembleActionsWithSignIn(session *Session, opts ConvertOptions, baseURL string, result *ConvertResult) ([]sectionedAction, bool) {
	out := make([]sectionedAction, 0, len(session.Steps)+len(session.Markers))
	var txnStack []string
	var pendingNotes []string

	setMeta := func(action *dsl.Action, key string, value any) {
		if action.Metadata == nil {
			action.Metadata = map[string]any{}
		}
		action.Metadata[key] = value
	}
	decorate := func(action *dsl.Action, tagTransaction bool) {
		if tagTransaction && len(txnStack) > 0 {
			setMeta(action, "source_transaction", txnStack[len(txnStack)-1])
		}
		if len(pendingNotes) > 0 {
			setMeta(action, "note", strings.Join(pendingNotes, "; "))
			pendingNotes = nil
		}
	}

	timeline, routeChanges := buildTimeline(session, opts.StepRange)
	if routeChanges > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d route change(s) the app made in the page without a recorded step (a single-page app such as Salesforce Lightning) were not turned into navigations: loading the URL would reload the app, and the replayed steps make the app change it again.", routeChanges))
	}
	signIn := salesforceSignInSteps(session.Steps, opts.StepRange)
	promotedSignInToInit := false
	// A split script is one transaction and leaves out what was recorded
	// outside one, so its sign-in stays where it was recorded.
	if !opts.SplitAtTransactions {
		if moved, refusal := moveSalesforceSignInToInit(timeline, signIn); refusal != "" {
			result.Warnings = append(result.Warnings, refusal)
		} else if moved > 0 {
			promotedSignInToInit = true
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"The recorded Salesforce sign-in (%d step(s)) runs in init, once per virtual user. Before running more than one observer, give each its own user or session: every one would sign in as the recorded user, and a verification code does not replay. A storage_state_pool or salesforce_jwt session skips the recorded sign-in.", moved))
		}
	}
	internalSkipped := 0
	mergedFills, mergedInto := 0, 0
	for index := 0; index < len(timeline); index++ {
		entry := timeline[index]
		entrySection := normalizeSection(entry.section)
		switch {
		case entry.wsOpen || entry.wsFrame != nil:
			action, ok := websocketWaitAction(entry)
			if !ok {
				continue
			}
			decorate(&action, true)
			out = append(out, sectionedAction{action: action, section: entrySection, timestamp: entry.timestamp})
			result.Stats.SyncPolicies++
		case entry.marker != nil:
			marker := entry.marker
			switch marker.Kind {
			case MarkerTransactionStart:
				action := dsl.TransactionMarker(marker.Name, true)
				decorate(&action, false)
				out = append(out, sectionedAction{action: action, section: entrySection, timestamp: entry.timestamp})
				txnStack = append(txnStack, marker.Name)
				result.Stats.Transactions++
			case MarkerTransactionEnd:
				open := -1
				for i, n := range txnStack {
					if n == marker.Name {
						open = i
					}
				}
				if open < 0 {
					result.Warnings = append(result.Warnings, fmt.Sprintf(
						"transaction end %q has no matching start and was skipped", marker.Name))
					continue
				}
				txnStack = append(txnStack[:open], txnStack[open+1:]...)
				action := dsl.TransactionMarker(marker.Name, false)
				decorate(&action, false)
				out = append(out, sectionedAction{action: action, section: entrySection, timestamp: entry.timestamp})
			case MarkerNote:
				pendingNotes = append(pendingNotes, marker.Text)
				result.Stats.Notes++
			}
		case entry.navURL != "" && browserprotocol.IsBrowserInternalURL(entry.navURL):
			// A load that failed shows the browser's own error page; it is not
			// a page a replay can go to.
			internalSkipped++
		case entry.navURL != "":
			action := dsl.Action{Name: "Navigate to " + entry.navURL, Type: "browser_navigate", Target: relativeTarget(baseURL, entry.navURL)}
			decorate(&action, true)
			out = append(out, sectionedAction{action: action, section: entrySection, timestamp: entry.timestamp})
			result.Stats.Navigations++
		default:
			step := *entry.step
			if browserprotocol.IsBrowserInternalURL(step.URL) {
				internalSkipped++
				result.Stats.SkippedSteps++
				continue
			}
			burst := fillBurst(timeline, index)
			signedIn := signIn[step.Seq]
			if len(burst) > 1 {
				// One field typed in several bursts: fill its final value
				// once (see fillBurst).
				step = mergedFillStep(timeline, burst)
				for _, at := range burst {
					signedIn = signedIn || signIn[timeline[at].step.Seq]
				}
				index = burst[len(burst)-1]
			}
			action, ok := convertStep(step, session, opts, result)
			if !ok {
				result.Stats.SkippedSteps++
				continue
			}
			if len(burst) > 1 {
				first := timeline[burst[0]].step.Seq - 1
				action.ThinkTimeAfter, action.ThinkTime = false, dsl.ThinkTimeConfig{}
				applyRecordedThinkTimeFrom(&action, session, first, step.Seq-1, opts.MaxThinkTimeMs)
				seqs := make([]int, 0, len(burst))
				for _, at := range burst {
					seqs = append(seqs, timeline[at].step.Seq)
				}
				setMeta(&action, "recorder_merged_step_seqs", seqs)
				mergedFills += len(burst)
				mergedInto++
			}
			decorate(&action, true)
			if signedIn {
				setMeta(&action, "salesforce_auth", true)
			}
			sa := sectionedAction{action: action, section: entrySection, timestamp: entry.timestamp, width: step.ViewportWidth, height: step.ViewportHeight}
			// A dialog fires from the action just before it, but replay arms the
			// handler one-shot — so place handle_dialog before its trigger. Only
			// reorder past an actual interaction; a preceding marker or
			// navigation is not the trigger, so leave the handler after it.
			if step.Kind == StepHandleDialog && len(out) > 0 && out[len(out)-1].section == sa.section && isDialogTrigger(out[len(out)-1].action) {
				out = append(out[:len(out)-1], sa, out[len(out)-1])
			} else {
				out = append(out, sa)
			}
		}
	}

	if internalSkipped > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d step(s) or navigation(s) on the browser's own error page (shown when a page or frame failed to load) were left out: they cannot be replayed. Check the step before them, or the network, if the page should have loaded.", internalSkipped))
	}
	if mergedFills > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d fill step(s) typed into the same field in bursts were merged into %d fill(s) of the field's final value; the recorded typing time is kept as think time.", mergedFills, mergedInto))
	}
	if len(pendingNotes) > 0 {
		if len(out) > 0 {
			last := &out[len(out)-1].action
			note := strings.Join(pendingNotes, "; ")
			if existing, ok := last.Metadata["note"].(string); ok && existing != "" {
				note = existing + "; " + note
			}
			setMeta(last, "note", note)
		} else {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"%d note(s) were recorded but no actions were generated to attach them to", len(pendingNotes)))
		}
	}
	return out, promotedSignInToInit
}

// isDialogTrigger reports whether an action is the kind of interaction that can
// raise a native dialog (so a handle_dialog handler should be armed before it).
// Markers, navigations, and the handler itself are not triggers.
func isDialogTrigger(action dsl.Action) bool {
	switch action.Type {
	case "source_transaction", "browser_navigate", "browser_handle_dialog", "browser_switch_window":
		return false
	default:
		return strings.HasPrefix(action.Type, "browser_")
	}
}

func newBrowserScript(name string, session *Session, baseURL string) *dsl.Script {
	headless := true
	clientMetrics := true
	browser := dsl.BrowserConfig{Engine: browserEngineForRecordingSession(session), Headless: &headless, ClientMetrics: &clientMetrics}
	if session.DeviceProfile != "" {
		browser.DeviceProfile = session.DeviceProfile
	}
	script := &dsl.Script{
		Name:        name,
		Version:     "1.0",
		Protocol:    "browser",
		GeneratedBy: "browser-recorder",
		Config:      dsl.ScriptConfig{BaseURL: baseURL, Browser: browser},
		CreatedAt:   time.Now(),
	}
	AttachRecordingEnvironment(script, session.RecordingEnvironment)
	return script
}

func browserEngineForRecordingSession(session *Session) string {
	if session == nil {
		return "chromium"
	}
	profileName := strings.TrimSpace(session.DeviceProfile)
	if profileName == "" {
		return "chromium"
	}
	if profile, ok := browserprotocol.LookupDevice(profileName); ok && strings.TrimSpace(profile.BrowserFamily) != "" {
		return strings.TrimSpace(profile.BrowserFamily)
	}
	normalized := strings.ToLower(strings.ReplaceAll(profileName, "-", "_"))
	if strings.Contains(normalized, "iphone") || strings.Contains(normalized, "ipad") ||
		strings.Contains(normalized, "ios") || strings.Contains(normalized, "webkit") {
		return "webkit"
	}
	return "chromium"
}

// partitionInto routes section-tagged actions into the script's init/actions/
// teardown blocks, preserving order within each block.
func partitionInto(script *dsl.Script, assembled []sectionedAction) {
	for _, sa := range assembled {
		switch sa.section {
		case SectionInit:
			script.Init = append(script.Init, sa.action)
		case SectionTeardown:
			script.Teardown = append(script.Teardown, sa.action)
		default:
			script.Actions = append(script.Actions, sa.action)
		}
	}
}

// firstSection returns the section of the first assembled action (for placing
// the initial navigate), defaulting to actions.
func firstSection(assembled []sectionedAction) string {
	if len(assembled) > 0 {
		return assembled[0].section
	}
	return SectionActions
}

func sessionHasSectionTimeline(session *Session) bool {
	return session.hasSectionTimeline()
}

func initialStartSection(session *Session) string {
	if session == nil {
		return SectionActions
	}
	if !session.StartedAt.IsZero() {
		return session.sectionAt(session.StartedAt)
	}
	return normalizeSection(session.InitialSection)
}

func initialNavigationSection(session *Session, opts ConvertOptions, assembled []sectionedAction, promotedSignInToInit bool) string {
	if promotedSignInToInit {
		return SectionInit
	}
	if !sessionHasSectionTimeline(session) {
		return firstSection(assembled)
	}
	if opts.StepRange.StartSeq > 1 && len(assembled) > 0 {
		return firstSection(assembled)
	}
	return initialStartSection(session)
}

// splitByTransaction produces one script per top-level transaction. The
// source_transaction wrapper actions are dropped (each script IS that
// transaction); every script inherits the initial navigate.
func splitByTransaction(assembled []sectionedAction, baseName string, session *Session, baseURL, startTarget string, result *ConvertResult) []*dsl.Script {
	var scripts []*dsl.Script
	depth := 0
	var current *dsl.Script
	var currentActions []sectionedAction
	var currentStartNav sectionedAction
	var currentTxnSection string
	droppedOutside := 0
	lastNav := sectionedAction{}
	if session.StartURL != "" {
		startSection := SectionActions
		if sessionHasSectionTimeline(session) {
			startSection = initialStartSection(session)
		}
		lastNav = sectionedAction{
			action:  navigateAction(session.StartURL, startTarget),
			section: startSection,
		}
	}

	defaultTxnSection := func() string {
		if len(currentActions) > 0 {
			return firstSection(currentActions)
		}
		if sessionHasSectionTimeline(session) && currentTxnSection != "" {
			return normalizeSection(currentTxnSection)
		}
		return SectionActions
	}

	flush := func() {
		if current == nil {
			return
		}
		// Prepend the page the browser was on when the transaction started, so
		// split scripts start from the transaction context rather than always
		// rewinding to the original recorder StartURL.
		if currentStartNav.action.Type != "browser_navigate" {
			if stepURL := firstActionSourceURL(currentActions); stepURL != "" {
				currentStartNav = sectionedAction{
					action:  navigateAction(stepURL, relativeTarget(baseURL, stepURL)),
					section: defaultTxnSection(),
				}
				if session.StartURL != "" && stepURL != session.StartURL {
					result.Warnings = append(result.Warnings, fmt.Sprintf(
						"transaction %q starts from first captured step URL %s because no explicit pre-transaction navigation was recorded", current.Name, stepURL))
				}
			}
		}
		if currentStartNav.action.Type == "browser_navigate" {
			nav := currentStartNav
			nav.section = defaultTxnSection()
			currentActions = append([]sectionedAction{nav}, currentActions...)
		}
		viewports := recordedViewports(currentActions)
		applyReplayViewport(current, session, viewports)
		if warning := resizedWhileRecordingWarning(session, viewports, current.Name); warning != "" {
			result.Warnings = append(result.Warnings, warning)
		}
		partitionInto(current, currentActions)
		scripts = append(scripts, current)
		current = nil
		currentActions = nil
		currentStartNav = sectionedAction{}
		currentTxnSection = ""
	}

	for _, sa := range assembled {
		if sa.action.Type == "browser_navigate" {
			lastNav = sa
		}
		isTxn := sa.action.Type == "source_transaction"
		fn, _ := sa.action.Params["function"].(string)
		switch {
		case isTxn && fn == "lr_start_transaction":
			if depth == 0 {
				current = newBrowserScript(fmt.Sprintf("%s — %s", baseName, dsl.TransactionMarkerName(sa.action)), session, baseURL)
				currentActions = nil
				currentStartNav = lastNav
				currentTxnSection = sa.section
			} else {
				currentActions = append(currentActions, sa)
			}
			depth++
		case isTxn && fn == "lr_end_transaction":
			if depth > 0 {
				if depth > 1 {
					currentActions = append(currentActions, sa)
				}
				depth--
				if depth == 0 {
					flush()
				}
			}
		default:
			if depth > 0 {
				currentActions = append(currentActions, sa)
			} else {
				// Any action recorded outside a transaction (including
				// navigations between transactions) is omitted from split output.
				droppedOutside++
			}
		}
	}
	flush()
	if droppedOutside > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d action(s) recorded outside any transaction were omitted from the split scripts", droppedOutside))
	}
	return scripts
}

func firstActionSourceURL(actions []sectionedAction) string {
	for _, sa := range actions {
		if sa.action.Metadata == nil {
			continue
		}
		if url, ok := sa.action.Metadata["source_url"].(string); ok && strings.TrimSpace(url) != "" {
			return strings.TrimSpace(url)
		}
	}
	return ""
}

func countScriptActions(scripts []*dsl.Script) int {
	total := 0
	for _, s := range scripts {
		total += len(s.Init) + len(s.Actions) + len(s.Teardown)
	}
	return total
}

// recordedViewport is a page size and how many converted steps were
// recorded at it.
type recordedViewport struct {
	Width, Height, Steps int
}

// recordedViewports counts a script's actions per page size their steps were
// recorded at, in the order the sizes were first seen. Only converted steps
// make actions (not excluded, deleted, outside the step range or refused by
// conversion), each one action.
func recordedViewports(actions []sectionedAction) []recordedViewport {
	var viewports []recordedViewport
	for _, sa := range actions {
		if sa.width <= 0 || sa.height <= 0 {
			continue
		}
		counted := false
		for index := range viewports {
			if viewports[index].Width == sa.width && viewports[index].Height == sa.height {
				viewports[index].Steps++
				counted = true
				break
			}
		}
		if !counted {
			viewports = append(viewports, recordedViewport{Width: sa.width, Height: sa.height, Steps: 1})
		}
	}
	return viewports
}

// replayViewport is the page size most converted steps were recorded at (the
// first seen on a tie); false when none reported one.
func replayViewport(viewports []recordedViewport) (recordedViewport, bool) {
	var best recordedViewport
	for _, viewport := range viewports {
		if viewport.Steps > best.Steps {
			best = viewport
		}
	}
	return best, best.Steps > 0
}

// applyReplayViewport has a desktop recording replay at the size its page was
// recorded at: a responsive site lays out, and so offers, different elements
// at another width. A device recording replays at its preset's viewport.
func applyReplayViewport(script *dsl.Script, session *Session, viewports []recordedViewport) {
	if script == nil || session.DeviceProfile != "" {
		return
	}
	if viewport, ok := replayViewport(viewports); ok {
		script.Config.Browser.Viewport = dsl.BrowserViewport{Width: viewport.Width, Height: viewport.Height}
	}
}

func finalizeConvertWarnings(session *Session, result *ConvertResult) {
	if len(session.NetworkEvents) > 0 || len(session.NavEvents) > 0 {
		result.Warnings = append(result.Warnings, "Recorded element readiness is a hint; add business-result assertions for asynchronous updates and the final action. Background traffic is not used as a network-idle gate.")
	}
	if len(session.StorageState) > 0 {
		result.Warnings = append(result.Warnings, "Recorded browser state is not embedded in the script. Replay a login in init, or explicitly configure config.browser.storage_state with a project secret containing a pre-transaction session snapshot. End-of-recording state may already contain completed transaction state.")
	}

	if len(session.WebSockets) > 0 {
		framesCaptured := 0
		for _, ws := range session.WebSockets {
			framesCaptured += len(ws.Frames)
		}
		detail := "connection-level browser_ws_wait actions were generated"
		if framesCaptured > 0 {
			detail = fmt.Sprintf("%d captured frame payload(s) were converted into browser_ws_wait synchronization where possible", framesCaptured)
		}
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d WebSocket connection(s) observed during recording; the replayed page opens its own connections, and %s", len(session.WebSockets), detail))
	}
	if n := len(session.Annotations); n > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d console error(s)/failed request(s) were observed during recording — review them before relying on the script", n))
	}
	result.Warnings = append(result.Warnings, session.Warnings...)
}

// resizedWidthTolerance is how far a recorded page width may differ from the
// replay width before the steps recorded at it may not replay: responsive
// layouts change at widths, so a small resize rarely matters.
const resizedWidthTolerance = 0.1

// resizedWhileRecordingWarning names the page widths a script's steps were
// recorded at that differ materially from the one it replays at, naming the
// script when it is one of several split from the recording; empty when none
// do or the script emulates a device.
func resizedWhileRecordingWarning(session *Session, viewports []recordedViewport, splitScript string) string {
	replay, ok := replayViewport(viewports)
	if !ok || session.DeviceProfile != "" {
		return ""
	}
	var others []string
	steps := 0
	for _, viewport := range viewports {
		if math.Abs(float64(viewport.Width-replay.Width)) <= resizedWidthTolerance*float64(replay.Width) {
			continue
		}
		others = append(others, fmt.Sprintf("%dx%d", viewport.Width, viewport.Height))
		steps += viewport.Steps
	}
	if len(others) == 0 {
		return ""
	}
	script := "The script"
	if splitScript != "" {
		script = fmt.Sprintf("Script %q", splitScript)
	}
	return fmt.Sprintf("The browser window was resized while recording: %d step(s) were recorded at %s. %s replays at %dx%d, the size most of its steps were recorded at; a site that lays out differently at other widths may not show those steps' elements there. Re-record them at that size, or change the viewport in the script's Runtime Settings.",
		steps, strings.Join(others, ", "), script, replay.Width, replay.Height)
}

// SuggestTransactionsFromSession proposes a transaction boundary at each page
// navigation, naming it from the destination path. Suggestions are anchored to
// the first non-skipped step after the navigation.
func SuggestTransactionsFromSession(session *Session) []TransactionSuggestion {
	if session == nil {
		return nil
	}
	var suggestions []TransactionSuggestion
	seen := map[string]bool{}
	for _, nav := range session.NavEvents {
		name := transactionNameFromURL(nav.URL)
		if name == "" || seen[name] {
			continue
		}
		seq := firstStepAfter(session.Steps, nav.Timestamp)
		if seq == 0 {
			continue
		}
		seen[name] = true
		suggestions = append(suggestions, TransactionSuggestion{Name: name, AtStepSeq: seq, URL: nav.URL})
	}
	return suggestions
}

func firstStepAfter(steps []Step, ts time.Time) int {
	for i := range steps {
		if steps[i].skipForConvert() {
			continue
		}
		if !steps[i].Timestamp.Before(ts) {
			return steps[i].Seq
		}
	}
	return 0
}

func transactionNameFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	path := strings.Trim(parsed.Path, "/")
	if path == "" {
		if parsed.Host != "" {
			return titleCaseWords(strings.SplitN(parsed.Host, ".", 2)[0])
		}
		return ""
	}
	parts := strings.Split(path, "/")
	last := parts[len(parts)-1]
	last = strings.ReplaceAll(strings.ReplaceAll(last, "-", " "), "_", " ")
	last = strings.TrimSpace(last)
	if last == "" {
		return ""
	}
	return titleCaseWords(last)
}

// titleCaseWords upper-cases the first letter of each whitespace-separated word
// (a small, dependency-free replacement for the deprecated strings.Title).
func titleCaseWords(s string) string {
	fields := strings.Fields(s)
	for i, w := range fields {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		fields[i] = string(r)
	}
	return strings.Join(fields, " ")
}

// buildTimeline orders the converted steps with the navigations, markers and
// WebSocket traffic in their window. It also counts the app route changes in
// that window that no recorded step made, which it leaves out.
func buildTimeline(session *Session, stepRange StepRange) ([]timelineEntry, int) {
	entries := make([]timelineEntry, 0, len(session.Steps)+len(session.Markers))
	var lower, upper time.Time
	haveLower, haveUpper := false, false
	for i := range session.Steps {
		if session.Steps[i].skipForConvert() {
			continue
		}
		if !stepRange.empty() && !stepRange.contains(session.Steps[i].Seq) {
			continue
		}
		entries = append(entries, timelineEntry{timestamp: session.Steps[i].Timestamp, step: &session.Steps[i]})
		if !haveLower {
			lower, haveLower = session.Steps[i].Timestamp, true
		}
		upper, haveUpper = session.Steps[i].Timestamp, true
	}
	// When trimming, only keep navs/markers within the surviving step window so
	// dangling transaction ends and orphan navigations don't leak in.
	within := func(ts time.Time) bool {
		if stepRange.empty() {
			return true
		}
		if haveLower && ts.Before(lower) {
			return false
		}
		if haveUpper && ts.After(upper) {
			return false
		}
		return true
	}
	explicit, routeChanges := explicitNavigationsForSession(session)
	for _, navIndex := range explicit {
		nav := session.NavEvents[navIndex]
		if within(nav.Timestamp) {
			entries = append(entries, timelineEntry{timestamp: nav.Timestamp, navURL: nav.URL})
		}
	}
	leftOut := 0
	for _, navIndex := range routeChanges {
		if within(session.NavEvents[navIndex].Timestamp) {
			leftOut++
		}
	}
	markerIndexes := markerIndexesForTimeline(session.Markers, stepRange, lower, upper, haveLower, haveUpper)
	for i := range session.Markers {
		if markerIndexes[i] {
			entries = append(entries, timelineEntry{timestamp: session.Markers[i].Timestamp, marker: &session.Markers[i]})
		}
	}
	for _, ws := range session.WebSockets {
		payloadFrames := 0
		for i := range ws.Frames {
			frame := ws.Frames[i]
			if frame.Direction != "received" || strings.TrimSpace(frame.Payload) == "" {
				continue
			}
			ts := frame.Timestamp
			if ts.IsZero() {
				ts = ws.OpenedAt
			}
			if within(ts) {
				entries = append(entries, timelineEntry{timestamp: ts, wsURL: ws.URL, wsFrame: &ws.Frames[i]})
				payloadFrames++
			}
		}
		if payloadFrames == 0 && !ws.OpenedAt.IsZero() && within(ws.OpenedAt) {
			entries = append(entries, timelineEntry{timestamp: ws.OpenedAt, wsURL: ws.URL, wsOpen: true})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].timestamp, entries[j].timestamp
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		// A marker anchored to a step shares that step's exact timestamp. Break
		// the tie by intent so the anchor step falls inside the transaction: a
		// transaction-start marker must open before its anchor step, and a
		// transaction-end marker must close after it. Without this, sort
		// stability keeps steps (appended first) ahead of markers, so an
		// anchored start lands after its step and excludes it from the
		// transaction (and, with split-at-transactions, drops it entirely).
		return timelineTieRank(entries[i]) < timelineTieRank(entries[j])
	})
	assignTimelineSections(session, entries)
	return entries, leftOut
}

// timelineTieRank orders entries that share an identical timestamp: a
// transaction-start marker sorts before steps (rank 0), a transaction-end
// marker sorts after steps (rank 2), and everything else (steps, navigations,
// websocket frames, notes) keeps its relative order in the middle (rank 1).
func timelineTieRank(entry timelineEntry) int {
	if entry.marker != nil {
		switch entry.marker.Kind {
		case MarkerTransactionStart:
			return 0
		case MarkerTransactionEnd:
			return 2
		}
	}
	return 1
}

func markerIndexesForTimeline(markers []Marker, stepRange StepRange, lower, upper time.Time, haveLower, haveUpper bool) map[int]bool {
	include := make(map[int]bool, len(markers))
	if stepRange.empty() {
		for i := range markers {
			include[i] = true
		}
		return include
	}
	if !haveLower || !haveUpper {
		return include
	}

	for i := range markers {
		if !markers[i].Timestamp.Before(lower) && !markers[i].Timestamp.After(upper) {
			include[i] = true
		}
	}

	order := make([]int, len(markers))
	for i := range markers {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return markers[order[i]].Timestamp.Before(markers[order[j]].Timestamp)
	})

	activeBeforeLower := openTransactionsBefore(markers, order, lower)
	for _, startIdx := range activeBeforeLower {
		include[startIdx] = true
	}

	neededEnds := map[string]int{}
	for _, startIdx := range openTransactionsThrough(markers, order, upper) {
		name := markers[startIdx].Name
		if name != "" {
			neededEnds[name]++
		}
	}
	for _, idx := range order {
		marker := markers[idx]
		if !marker.Timestamp.After(upper) || marker.Kind != MarkerTransactionEnd || neededEnds[marker.Name] == 0 {
			continue
		}
		include[idx] = true
		neededEnds[marker.Name]--
	}
	return include
}

func openTransactionsBefore(markers []Marker, order []int, before time.Time) []int {
	var stack []int
	for _, idx := range order {
		if !markers[idx].Timestamp.Before(before) {
			break
		}
		stack = updateOpenTransactionStack(stack, markers, idx)
	}
	return stack
}

func openTransactionsThrough(markers []Marker, order []int, through time.Time) []int {
	var stack []int
	for _, idx := range order {
		if markers[idx].Timestamp.After(through) {
			break
		}
		stack = updateOpenTransactionStack(stack, markers, idx)
	}
	return stack
}

func updateOpenTransactionStack(stack []int, markers []Marker, idx int) []int {
	switch markers[idx].Kind {
	case MarkerTransactionStart:
		return append(stack, idx)
	case MarkerTransactionEnd:
		for i := len(stack) - 1; i >= 0; i-- {
			if markers[stack[i]].Name == markers[idx].Name {
				return append(stack[:i], stack[i+1:]...)
			}
		}
	}
	return stack
}

func assignTimelineSections(session *Session, entries []timelineEntry) {
	if sessionHasSectionTimeline(session) {
		for i := range entries {
			if entries[i].step != nil {
				entries[i].section = normalizeSection(entries[i].step.Section)
				continue
			}
			if entries[i].marker != nil {
				if anchored, ok := anchoredMarkerSection(entries, i); ok {
					entries[i].section = anchored
					continue
				}
			}
			entries[i].section = session.sectionAt(entries[i].timestamp)
		}
		return
	}
	current := SectionActions
	for i := range entries {
		if entries[i].step != nil {
			current = normalizeSection(entries[i].step.Section)
			break
		}
	}
	for i := range entries {
		if entries[i].step != nil {
			current = normalizeSection(entries[i].step.Section)
		}
		entries[i].section = current
	}
}

// anchoredMarkerSection keeps a marker that shares a converted step's exact
// timestamp (for example, AddMarker anchored to atStepSeq) in that anchor
// step's section so transaction boundaries never split from their step.
func anchoredMarkerSection(entries []timelineEntry, markerIdx int) (string, bool) {
	ts := entries[markerIdx].timestamp
	if ts.IsZero() || entries[markerIdx].marker == nil {
		return "", false
	}
	start := markerIdx
	for start > 0 && entries[start-1].timestamp.Equal(ts) {
		start--
	}
	end := markerIdx
	for end+1 < len(entries) && entries[end+1].timestamp.Equal(ts) {
		end++
	}
	firstStep, lastStep := "", ""
	for i := start; i <= end; i++ {
		if entries[i].step == nil {
			continue
		}
		sec := normalizeSection(entries[i].step.Section)
		if firstStep == "" {
			firstStep = sec
		}
		lastStep = sec
	}
	if firstStep == "" {
		return "", false
	}
	if entries[markerIdx].marker.Kind == MarkerTransactionEnd {
		return lastStep, true
	}
	return firstStep, true
}

func websocketWaitAction(entry timelineEntry) (dsl.Action, bool) {
	socketURL := websocketURLMatch(entry.wsURL)
	params := map[string]any{
		"url_contains": socketURL,
		"count":        1,
		"timeout_ms":   10000,
	}
	name := "Wait for WebSocket"
	if entry.wsOpen {
		params["direction"] = "open"
		if socketURL != "" {
			name = "Wait for WebSocket open " + socketURL
		}
		return dsl.Action{Name: name, Type: "browser_ws_wait", Params: params}, true
	}
	if entry.wsFrame == nil {
		return dsl.Action{}, false
	}
	params["direction"] = "received"
	payload := strings.TrimSpace(entry.wsFrame.Payload)
	if payload != "" && !containsRedactedWebSocketValue(payload) {
		params["match"] = truncateString(webSocketPayloadMatchHint(payload), 160)
		params["match_mode"] = "contains"
	}
	if socketURL != "" {
		name = "Wait for WebSocket frame " + socketURL
	}
	return dsl.Action{Name: name, Type: "browser_ws_wait", Params: params}, true
}

// websocketURLMatch is the part of a recorded WebSocket URL a replay can
// match: scheme, host and path. The query carries per-session values (a
// token, a visit id, a timestamp) that differ on every run, so matching it
// never succeeds, and it must not name the step either.
func websocketURLMatch(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		if end := strings.IndexAny(raw, "?#"); end >= 0 {
			return raw[:end]
		}
		return raw
	}
	parsed.User = nil
	parsed.RawQuery, parsed.ForceQuery = "", false
	parsed.Fragment, parsed.RawFragment = "", ""
	return parsed.String()
}

func containsRedactedWebSocketValue(payload string) bool {
	return strings.Contains(strings.ToUpper(payload), "[REDACTED")
}

func truncateString(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	truncated := value[:limit]
	// Back off to a valid UTF-8 boundary so we never split a multi-byte rune
	// (which would emit invalid UTF-8 into the browser_ws_wait match hint). A
	// rune is at most 4 bytes, so this trims at most 3 trailing bytes.
	for len(truncated) > 0 && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated
}

func webSocketPayloadMatchHint(payload string) string {
	payload = strings.TrimSpace(payload)
	for i, r := range payload {
		if r != '{' && r != '[' {
			continue
		}
		candidate := strings.TrimSpace(payload[i:])
		if json.Valid([]byte(candidate)) {
			return candidate
		}
	}
	return payload
}

func convertStep(step Step, session *Session, opts ConvertOptions, result *ConvertResult) (dsl.Action, bool) {
	stepIndex := step.Seq - 1
	best := step.bestSelector()
	action := dsl.Action{Selector: best, Target: best}

	switch step.Kind {
	case StepClick:
		action.Name = "Click " + stepLabel(step)
		action.Type = "browser_click"
		attachPointerParams(&action, step)
	case StepDblClick:
		action.Name = "Double-click " + stepLabel(step)
		action.Type = "browser_dblclick"
		attachPointerParams(&action, step)
	case StepDragAndDrop:
		action.Name = "Drag " + stepLabel(step)
		action.Type = "browser_drag_and_drop"
		if strings.TrimSpace(step.TargetSelector) == "" {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"step %d drag-and-drop has no replayable drop target selector and was skipped", step.Seq))
			return dsl.Action{}, false
		}
		action.Params = map[string]any{"target": step.TargetSelector}
	case StepHover:
		action.Name = "Hover " + stepLabel(step)
		action.Type = "browser_hover"
	case StepFill:
		action.Name = "Fill " + stepLabel(step)
		action.Type = "browser_fill"
		action.Value = step.Value
		if shouldMaskFillStep(step, opts) {
			key := secretEnvKey(step)
			action.Value = "{{env." + key + "}}"
			if salesforceOneTimeCode(step) {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"step %d entered a one-time verification code, which was masked at capture and cannot replay: exempt the perf users from identity verification, or give each observer a signed-in session", step.Seq))
			} else {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"step %d filled a password input; the value was masked at capture. Provide it at runtime as {{env.%s}}: set %s where the script runs (this controller for replay and debugging, every load generator for a test) and add it to APEXLOAD_SCRIPT_ENV_ALLOWLIST. Or replace it with a project secret, {{secret.NAME}}; a run that uses a project secret keeps no screenshots", step.Seq, key, key))
			}
		} else if step.MarkSecret {
			// Marking a captured value as sensitive is a disclosure/review
			// instruction, not permission to destroy the executable value. The
			// durable imported script retains it while ordinary API projections
			// mask it.
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"step %d was marked as a secret; the captured value was preserved for replay and should be reviewed", step.Seq))
		} else if step.MarkParam {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"step %d was marked as a data parameter; review it in the parameterization step", step.Seq))
		}
	case StepHandleDialog:
		params := map[string]any{"action": "accept", "match_mode": "contains"}
		if step.DialogType != "" {
			params["dialog_type"] = step.DialogType
			action.Name = "Handle " + step.DialogType + " dialog"
		} else {
			action.Name = "Handle dialog"
		}
		if msg := strings.TrimSpace(step.DialogMessage); msg != "" {
			params["expected_message"] = msg
		}
		action.Type = "browser_handle_dialog"
		action.Selector = ""
		action.Target = ""
		action.Params = params
		result.Stats.Dialogs++
		return action, true
	case StepSelect:
		action.Name = "Select " + stepLabel(step)
		action.Type = "browser_select"
		action.Value = step.Value
		if len(step.Values) > 1 {
			action.Params = map[string]any{"values": append([]string(nil), step.Values...)}
		}
	case StepScroll:
		action.Name = "Scroll " + stepLabel(step)
		action.Type = "browser_scroll"
		action.Params = map[string]any{
			"delta_x":  step.DeltaX,
			"delta_y":  step.DeltaY,
			"scroll_x": step.ScrollX,
			"scroll_y": step.ScrollY,
		}
	case StepPressKey:
		action.Name = "Press " + step.Value
		action.Type = "browser_press_key"
		action.Value = step.Value
	case StepSetFiles:
		action.Name = "Upload files to " + stepLabel(step)
		action.Type = "browser_set_files"
		action.Value = step.Value
		if action.Metadata == nil {
			action.Metadata = map[string]any{}
		}
		action.Metadata["source_upload_fixture"] = true
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"step %d uploads file(s) %q; bind the recorded names to fixture paths readable by the replay engine during parameterization", step.Seq, step.Value))
	case StepAssert:
		return assertAction(step, best, opts, result)
	case StepSwitchWindow:
		action.Name = "Switch window"
		action.Type = "browser_switch_window"
		action.Selector = ""
		// The full URL: replay matches it exactly first, then falls back to
		// the window showing the same page (browsercontract.WindowPageKey),
		// so a sign-in popup's per-run query does not break the switch.
		action.Target = step.Value
		return action, true
	default:
		return dsl.Action{}, false
	}

	if best == "" {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"step %d (%s) has no replayable selector; review the captured element before replay", step.Seq, step.Kind))
		if step.Kind != StepPressKey && step.Kind != StepScroll {
			return dsl.Action{}, false
		}
	}
	if sync := inferSync(session.Steps, stepIndex, session.NavEvents, session.NetworkEvents); sync != nil {
		action.Sync = sync
		result.Stats.SyncPolicies++
	}
	applyRecordedThinkTime(&action, session, stepIndex, opts.MaxThinkTimeMs)
	attachStepMetadata(&action, step, opts)
	return action, true
}

func attachPointerParams(action *dsl.Action, step Step) {
	if step.Button == "" && len(step.Modifiers) == 0 {
		return
	}
	if action.Params == nil {
		action.Params = map[string]any{}
	}
	if step.Button != "" && step.Button != "left" {
		action.Params["button"] = step.Button
	}
	if len(step.Modifiers) > 0 {
		action.Params["modifiers"] = append([]string(nil), step.Modifiers...)
	}
	if len(action.Params) == 0 {
		action.Params = nil
	}
}

// applyRecordedThinkTime encodes the recorded pause after this step onto the
// action (the engine plays per-action think time after the action when
// ThinkTimeAfter is set), skipping sub-perceptual gaps. Server-side pause
// windows are subtracted so pausing a recording never inflates think time.
func applyRecordedThinkTime(action *dsl.Action, session *Session, stepIndex int, maxThinkTimeMs int) {
	applyRecordedThinkTimeFrom(action, session, stepIndex, stepIndex, maxThinkTimeMs)
}

// applyRecordedThinkTimeFrom encodes the time from the step at fromIndex to
// the next step that survives conversion after the step at stepIndex. A fill
// merged from several bursts spans from its first burst, so the typing time
// stays in the replay.
func applyRecordedThinkTimeFrom(action *dsl.Action, session *Session, fromIndex, stepIndex int, maxThinkTimeMs int) {
	if stepIndex < 0 || stepIndex >= len(session.Steps) || fromIndex < 0 || fromIndex > stepIndex {
		return
	}
	// The think time is the gap to the next step that survives conversion, so
	// excluding or deleting a step folds its dwell into the kept neighbours.
	nextIndex := -1
	for i := stepIndex + 1; i < len(session.Steps); i++ {
		if !session.Steps[i].skipForConvert() {
			nextIndex = i
			break
		}
	}
	if nextIndex < 0 {
		return
	}
	cur := session.Steps[fromIndex].Timestamp
	next := session.Steps[nextIndex].Timestamp
	gap := (next.Sub(cur) - pausedDurationBetween(session.PauseIntervals, cur, next)).Milliseconds()
	if gap < minRecordedThinkTimeMs {
		return
	}
	if maxThinkTimeMs > 0 && gap > int64(maxThinkTimeMs) {
		gap = int64(maxThinkTimeMs)
	}
	action.ThinkTimeAfter = true
	action.ThinkTime = dsl.ThinkTimeConfig{Type: "fixed", MeanMs: float64(gap)}
}

// pausedDurationBetween sums the overlap of pause intervals with [from, to].
// An interval still open (zero To) is clamped to the window end.
func pausedDurationBetween(intervals []PauseInterval, from, to time.Time) time.Duration {
	var total time.Duration
	for _, interval := range intervals {
		start := interval.From
		end := interval.To
		if end.IsZero() {
			end = to
		}
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			total += end.Sub(start)
		}
	}
	return total
}

func assertAction(step Step, best string, opts ConvertOptions, result *ConvertResult) (dsl.Action, bool) {
	if best == "" {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"assert step %d has no replayable selector and was skipped", step.Seq))
		return dsl.Action{}, false
	}
	action := dsl.Action{
		Name:     "Verify " + stepLabel(step),
		Type:     "browser_wait",
		Selector: best,
		Target:   best,
		WaitFor:  &dsl.WaitCondition{Type: "visible", Value: best},
		Assertions: []dsl.Assertion{
			{Type: "element_visible", Value: best},
		},
	}
	if text := strings.TrimSpace(step.Value); text != "" {
		action.WaitFor.Type = "element_text"
		action.Params = map[string]any{"text": text}
		action.Assertions = append(action.Assertions, dsl.Assertion{
			Type:     "element_text_contains",
			Value:    best,
			Expected: text,
		})
	}
	result.Stats.Assertions += len(action.Assertions)
	attachStepMetadata(&action, step, opts)
	return action, true
}

func isPasswordStep(step Step) bool {
	return step.Kind == StepFill && step.Element != nil &&
		strings.EqualFold(strings.TrimSpace(step.Element.Tag), "input") &&
		strings.EqualFold(strings.TrimSpace(step.Element.Type), "password")
}

func shouldMaskFillStep(step Step, opts ConvertOptions) bool {
	if step.Kind != StepFill {
		return false
	}
	if step.Masked && step.Value == "" {
		return true
	}
	if !opts.ScrubSensitive {
		return false
	}
	return step.Masked || isPasswordStep(step) || salesforceOneTimeCode(step)
}

// attachStepMetadata records the ranked selector candidates and frame context
// using the same metadata keys the TruClient importer emits and the replay
// engine reads (frame_selector, source_selector_*).
func attachStepMetadata(action *dsl.Action, step Step, opts ConvertOptions) {
	if action.Metadata == nil {
		action.Metadata = map[string]any{}
	}
	if step.Seq > 0 {
		action.Metadata["recorder_step_seq"] = step.Seq
		action.Metadata["source_step_index"] = step.Seq
	}
	if len(step.Candidates) > 0 {
		action.Metadata["source_selector_candidates"] = step.Candidates
		action.Metadata["source_selector_confidence"] = step.Candidates[0].Confidence
		if fallbacks := selector.FallbacksForPrimary(step.Candidates, action.Selector); len(fallbacks) > 0 {
			action.Metadata["source_selector_fallbacks"] = fallbacks
		}
	}
	if step.FrameSelector != "" {
		action.Metadata["frame_selector"] = step.FrameSelector
	}
	if len(step.FramePath) > 0 {
		action.Metadata["frame_path"] = append([]string(nil), step.FramePath...)
	}
	if step.URL != "" {
		action.Metadata["source_url"] = step.URL
	}
	if step.Element != nil && step.Element.InShadowDOM {
		action.Metadata["source_shadow_dom"] = true
	}
	if shouldMaskFillStep(step, opts) {
		action.Metadata["source_masked_secret"] = true
	}
	if salesforceOneTimeCode(step) {
		action.Metadata["source_one_time_code"] = true
	}
	if step.MarkSecret {
		action.Metadata["source_marked_secret"] = true
	}
	if len(step.TargetCandidates) > 0 {
		action.Metadata["source_target_selector_candidates"] = step.TargetCandidates
	}
}

// secretEnvKey derives a stable env-var name for a masked fill from the
// element's identity (name attr, id, placeholder), defaulting to PW. The name
// is always one a script may read (scriptReadableEnvKey).
func secretEnvKey(step Step) string {
	candidates := []string{}
	if step.Element != nil {
		candidates = append(candidates, step.Element.Name, step.Element.ID, step.Element.Placeholder, step.Element.AriaLabel)
	}
	for _, raw := range candidates {
		if key := scriptReadableEnvKey(sanitizeEnvKey(raw)); key != "" {
			// The fill is masked, so its name must read as a credential:
			// runtime settings then store the value as a secret reference
			// and mask it (loginPwd, 2fa-code would not).
			if !credential.SensitiveEnvName(key) {
				key += "_PW"
			}
			return key
		}
	}
	return "PW"
}

// scriptReadableEnvKey rewrites a derived name the script environment policy
// always refuses into one it can allow (credential.ReadableScriptEnvName): a
// password field named "password" used to become {{env.PASSWORD}}, which
// could never resolve.
func scriptReadableEnvKey(key string) string {
	return credential.ReadableScriptEnvName(key)
}

func sanitizeEnvKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range strings.ToUpper(raw) {
		switch {
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastUnderscore = false
		default:
			if !lastUnderscore && b.Len() > 0 {
				b.WriteByte('_')
				lastUnderscore = true
			}
		}
	}
	key := strings.Trim(b.String(), "_")
	if key == "" {
		return ""
	}
	if key[0] >= '0' && key[0] <= '9' {
		// An environment variable name cannot start with a digit.
		key = "REC_" + key
	}
	return key
}

func stepLabel(step Step) string {
	if step.Element != nil {
		for _, label := range []string{step.Element.AriaLabel, step.Element.Text, step.Element.Name, step.Element.ID, step.Element.Placeholder} {
			if trimmed := strings.TrimSpace(label); trimmed != "" {
				if len(trimmed) > 48 {
					trimmed = trimmed[:48] + "…"
				}
				return trimmed
			}
		}
		if step.Element.Tag != "" {
			return "<" + step.Element.Tag + ">"
		}
	}
	return "element"
}

func splitStartURL(raw string) (baseURL string, target string) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", raw
	}
	baseURL = parsed.Scheme + "://" + parsed.Host
	target = parsed.Path
	if target == "" {
		target = "/"
	}
	if parsed.RawQuery != "" {
		target += "?" + parsed.RawQuery
	}
	if parsed.Fragment != "" {
		target += "#" + parsed.Fragment
	}
	return baseURL, target
}

func navigateAction(rawURL, target string) dsl.Action {
	return dsl.Action{Name: "Navigate to " + rawURL, Type: "browser_navigate", Target: target}
}

func relativeTarget(baseURL string, raw string) string {
	if baseURL != "" && sameURLPrefix(baseURL, raw) {
		if trimmed := strings.TrimPrefix(raw, baseURL); trimmed != "" {
			return trimmed
		}
		return "/"
	}
	return raw
}

func sameURLPrefix(baseURL string, raw string) bool {
	if !strings.HasPrefix(raw, baseURL) {
		return false
	}
	if len(raw) == len(baseURL) {
		return true
	}
	next := raw[len(baseURL)]
	return next == '/' || next == '?' || next == '#'
}
