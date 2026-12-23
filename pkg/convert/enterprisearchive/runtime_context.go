package enterprisearchive

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// Zero in the destination means its default, not an unlimited source timeout.
// Reject unrepresentable source values before multiplying, including overflow.
func sourceKeepAliveTimeoutMS(raw string) (int, bool) {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds <= 0 || seconds > dsl.MaxConfiguredProtocolTimeoutMS/1000 {
		return 0, false
	}
	return seconds * 1000, true
}

// Missing, malformed, or contradictory selectors do not prove inactivity.
func runtimeHTTPFeatureExplicitlyDisabled(sections map[string]map[string]string, feature string) bool {
	found := false
	for sectionName, keys := range sections {
		if runtimeConfigCanonicalSection(sectionName) != "http" {
			continue
		}
		for key, value := range keys {
			if !strings.EqualFold(strings.TrimSpace(key), feature) {
				continue
			}
			enabled, valid := parseBoolExplicit(value)
			if !valid || enabled {
				return false
			}
			found = true
		}
	}
	return found
}

// Refinement uses the selected profile identity and source corpus, not just an
// individual INI row. Never erase source evidence; explain why it is dormant.
func refineRuntimeSettingDispositions(dispositions map[string]map[string]map[string]RuntimeSettingDisposition, rc *RuntimeConfig, files map[string]string, protocol string, projectConfig *ProjectConfig) {
	defer func() {
		for _, sections := range dispositions {
			for section, keys := range sections {
				for key, row := range keys {
					keys[key] = explainRuntimeDisposition(row, section, key)
				}
			}
		}
	}()
	usp := ""
	if rc != nil {
		usp = rc.selectedRunLogicFile
	}
	// The absence proof parses the archive's C sources, which dominates the
	// cost of importing a large archive. Run it once, and only when a saved
	// row depends on it.
	var operationsAbsent []bool
	operationAbsent := func(operation int) bool {
		if operationsAbsent == nil {
			operationsAbsent = runtimeSourceOperationsAbsentMatching(files, compiledSourceFiles(projectConfig, files), protocol, runtimeSourceOperationNames...)
		}
		return operationsAbsent[operation]
	}
	for file, sections := range dispositions {
		_, source, _ := findRuntimeArchiveFile(files, file)
		sourceSections := ParseConfigSections(source)
		authConflict, paceConflict, logConflict := false, false, false
		conflicts := runtimeConfigCaseFoldConflicts(source)
		for _, conflict := range conflicts {
			conflictSection := runtimeConfigCanonicalSection(conflict.section)
			authConflict = authConflict || (conflictSection == "http" && strings.EqualFold(conflict.key, "IntegratedAuthentication"))
			paceConflict = paceConflict || (conflictSection == "runlogicrunroot" && strings.EqualFold(conflict.key, "RunLogicPaceType"))
			logConflict = logConflict || (conflictSection == "logging" && runtimeConfigCanonicalKey(conflictSection, conflict.key) == "level")
		}
		for section, keys := range sections {
			for key, row := range keys {
				if rc != nil && (row.ParityID == "runtime_replay_snapshots" || row.ParityID == "runtime_snapshot_resources") {
					hasSnapshotIssue := false
					for _, issue := range rc.RuntimeIssues {
						if issue.ID == row.ParityID {
							row.Status = RuntimeSettingDispositionCompatibilityOnly
							row.Reason = "unverified_semantics"
							row.Note = issue.Notes
							keys[key] = row
							hasSnapshotIssue = true
							break
						}
					}
					if !hasSnapshotIssue && row.ParityID == "runtime_snapshot_resources" && !rcHasRuntimeIssue(rc, "runtime_replay_snapshots") {
						detail := rc.runtimePolicies.Results.MessageDetail
						if detail == nil || strings.TrimSpace(detail.Mode) == "" || strings.EqualFold(strings.TrimSpace(detail.Mode), "off") {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "disabled_feature",
								ParityID: "runtime_snapshot_resources",
								Fields:   cloneStrings(row.Fields),
								Note:     "Snapshot resource capture is dormant because EnableSnapshotsInReplay is absent or disabled.",
							}
							continue
						}
					}
				}
				if rc != nil && row.ParityID == "java_vm_xbootclasspath" && (rcHasRuntimeIssue(rc, "java_vm_xbootclasspath") || rc.JavaVMUseXBootParseError != "") {
					row.Status = RuntimeSettingDispositionCompatibilityOnly
					row.Reason = "unverified_semantics"
					row.Note = "Ambiguous or invalid Use_Xboot selector requires explicit review."
					keys[key] = row
					continue
				}
				if row.Status == RuntimeSettingDispositionNonApplicable && row.Reason != "protocol_mismatch" {
					canonicalSec := runtimeConfigCanonicalSection(section)
					compact := compactRuntimeEnum(key)
					hasOwnConflict := false
					switch {
					case canonicalSec == "javavm" && compact == "javaenvclasspathui":
						hasOwnConflict = hasRuntimeOccurrenceConflict(conflicts, section, key, "Java_Env_ClassPath")
					case row.ParityID == "" && strings.HasPrefix(row.Note, "Empty source value"):
						hasOwnConflict = hasRuntimeOccurrenceConflict(conflicts, section, key)
					case runtimeValueDependentInactiveKey(canonicalSec, key):
						hasOwnConflict = hasRuntimeOccurrenceConflict(conflicts, section, key)
					default:
						if base, ok := runtimeSpillRowBaseKey(key); ok && row.Reason == "source_tool_metadata" && row.ParityID == "" {
							hasOwnConflict = hasRuntimeOccurrenceConflict(conflicts, section, key, base)
						}
					}
					if hasOwnConflict {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: row.ParityID,
							Fields:   cloneStrings(row.Fields),
							Note:     "Conflicting case-insensitive " + key + " declarations prevent proving this saved value inactive; review the selected source profile.",
						}
						continue
					}
					conflictingParent := ""
					// A row switched off by its own unambiguous value stays inactive
					// whichever way a conflicting parent selector resolves.
					if !strings.HasPrefix(row.Note, runtimeExplicitlyDisabledNotePrefix) || hasRuntimeOccurrenceConflict(conflicts, section, key) {
						for _, parent := range runtimeInactiveParentRefs(section, key) {
							if hasRuntimeOccurrenceConflict(conflicts, parent.section, parent.key) {
								conflictingParent = parent.key
								break
							}
						}
					}
					if conflictingParent != "" {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: row.ParityID,
							Fields:   cloneStrings(row.Fields),
							Note:     "Conflicting " + conflictingParent + " selectors prevent proving this saved value inactive; review the selected source profile.",
						}
						continue
					}
				}
				if authConflict && strings.HasPrefix(row.Note, "Saved authentication option is inactive") {
					keys[key] = RuntimeSettingDisposition{Status: RuntimeSettingDispositionCompatibilityOnly, Note: "Conflicting IntegratedAuthentication selectors prevent determining whether this saved authentication option is active; review the source policy."}
					continue
				}
				if paceConflict && strings.HasPrefix(row.Note, "Saved pacing bound is inactive") {
					keys[key] = RuntimeSettingDisposition{Status: RuntimeSettingDispositionCompatibilityOnly, ParityID: "pacing", Fields: []string{"config.pacing"}, Note: "Conflicting RunLogicPaceType selectors prevent determining the active pacing bounds."}
					continue
				}
				if !strings.EqualFold(strings.TrimSpace(protocol), "java_vuser") && (rc == nil || !rc.skipWindows1252Decoding) && ((runtimeConfigCanonicalSection(section) == "general" && strings.EqualFold(key, "Encoding")) || (runtimeConfigCanonicalSection(section) == "http" && strings.EqualFold(key, "RecorderWinCodePage"))) {
					selected := rcSections(files, rc)
					if strings.EqualFold(runtimeSectionValue(findSection(selected, "General"), "Encoding"), "ANSI") && runtimeSectionValue(findMergedSection(selected, "WEB", "Web"), "RecorderWinCodePage") == "1252" {
						keys[key] = RuntimeSettingDisposition{Status: RuntimeSettingDispositionMapped, Note: "Consumed during strict Windows-1252 text decoding; request body bytes and binary assets are preserved."}
						continue
					}
				}
				note := ""
				if nativeHTTPCompatibilityProtocol(protocol) && runtimeConfigCanonicalSection(section) == "http" {
					switch strings.ToLower(key) {
					case "resetcontext":
						note = "Recording/code-generation context option; does not reset native replay iterations."
					case "startrecordinggmt", "startrecordingisdst":
						note = "Recording provenance; not used by ordinary native HTTP replay."
					case "navigatorsystemlanguage", "screenavailwidth", "screenavailheight":
						note = "DOM emulation property; native HTTP replay has no browser DOM."
					case "proxyautoconfigscripturl":
						if rc != nil && !hasRuntimeOccurrenceConflict(conflicts, "WEB", "ProxyUseAutoConfigScript", "ProxyAutoConfigScriptURL") && runtimeHTTPFeatureExplicitlyDisabled(rcSections(files, rc), "ProxyUseAutoConfigScript") {
							note = "Inactive saved PAC URL: automatic proxy configuration is explicitly disabled."
						}
					case "websocketcallbacktimerintervalms":
						if operationAbsent(runtimeSourceWebSocket) && operationAbsent(runtimeSourceSocket) {
							note = "Inactive: no WebSocket operation or indirect reference exists in the inspected C source."
						}
					}
				}
				if row.ParityID == "browser_device_emulation" && !strings.EqualFold(strings.TrimSpace(protocol), "browser") {
					row.Status = RuntimeSettingDispositionCompatibilityOnly
					row.Note = "This control executes only in the browser runtime; this protocol has no browser DOM."
					if nativeHTTPCompatibilityProtocol(protocol) && runtimeConfigCanonicalSection(section) == "http" && (strings.EqualFold(key, "ScreenWidth") || strings.EqualFold(key, "ScreenHeight")) {
						row.Status = RuntimeSettingDispositionNonApplicable
						row.Reason = "protocol_mismatch"
						row.Note = "Recorded screen dimensions; native HTTP replay has no browser viewport."
					}
					keys[key] = row
				}
				if row.ParityID == "browser_selection" {
					if rc.authoritativeCustomUserAgent() {
						row.Status = RuntimeSettingDispositionNonApplicable
						row.Reason = "superseded_setting"
						row.Note = "Saved browser identity is dormant because the selected custom User-Agent is authoritative."
						keys[key] = row
					} else if rc != nil && hasRuntimeOccurrenceConflict(conflicts, section, key) {
						row.Status = RuntimeSettingDispositionCompatibilityOnly
						row.Reason = "unverified_semantics"
						row.Note = "Conflicting browser-selection declarations require explicit review."
						keys[key] = row
					} else if rc != nil {
						if rc.BEBrowserTypeRaw != "" && rc.BEBrowserType == "" {
							row.Status = RuntimeSettingDispositionCompatibilityOnly
							row.Reason = "unverified_semantics"
							row.Note = fmt.Sprintf("Source browser type %q is not in the APEX browser catalog; select a supported browser or custom User-Agent before replay.", boundedRuntimeReviewEvidence(rc.BEBrowserTypeRaw))
							keys[key] = row
						} else if rc.BEBrowserType == "" {
							if rcHasRuntimeIssue(rc, "browser_selection") {
								row.Status = RuntimeSettingDispositionCompatibilityOnly
								row.Reason = "unverified_semantics"
								row.Note = "Ambiguous browser-selection declarations prevented applying specific browser emulation; review browser identity settings."
							} else {
								row.Status = RuntimeSettingDispositionNonApplicable
								row.Reason = "unused_mode_value"
								row.Note = "Saved browser identity setting is inactive because no BrowserType was selected."
							}
							keys[key] = row
						}
					}
				}
				if strings.EqualFold(strings.TrimSpace(protocol), "browser") && rc != nil {
					webShadowedByBrowserSection := strings.EqualFold(strings.TrimSpace(section), "web") &&
						len(findMergedSection(sourceSections, "Browser Emulation", "Browser")) > 0
					rawSourceVal, hasRawSourceVal := sectionValueCaseInsensitive(sourceSections[section], key)
					browserCacheDisabled := !rc.browserCacheEnabledConflict && rc.browserCacheEnabledParseError == "" && rc.cacheEnabledSet && !rc.CacheEnabled
					switch row.ParityID {
					case "browser_cache_enabled":
						if strings.EqualFold(key, "SimulateCache") {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "protocol_mismatch",
								ParityID: "browser_cache_enabled",
								Fields:   cloneStrings(row.Fields),
								Note:     "HTTP browser-emulation cache simulation does not execute on the browser protocol.",
							}
							continue
						}
						if strings.EqualFold(key, "CacheEnabled") {
							if webShadowedByBrowserSection {
								keys[key] = RuntimeSettingDisposition{
									Status:   RuntimeSettingDispositionNonApplicable,
									Reason:   "superseded_setting",
									ParityID: "browser_cache_enabled",
									Fields:   cloneStrings(row.Fields),
									Note:     "Shadowed by explicit [Browser Emulation]/[Browser] section; [WEB] fallback browser cache keys are not read.",
								}
								continue
							}
							if rc.browserCacheEnabledConflict {
								keys[key] = RuntimeSettingDisposition{
									Status:   RuntimeSettingDispositionCompatibilityOnly,
									Reason:   "unverified_semantics",
									ParityID: "browser_cache_enabled",
									Fields:   cloneStrings(row.Fields),
									Note:     "Conflicting browser cache declarations require explicit review.",
								}
								continue
							}
							if hasRawSourceVal && strings.TrimSpace(rawSourceVal) == "" {
								keys[key] = RuntimeSettingDisposition{
									Status:   RuntimeSettingDispositionNonApplicable,
									Reason:   "disabled_feature",
									ParityID: "browser_cache_enabled",
									Fields:   cloneStrings(row.Fields),
									Note:     "Empty source value; no browser cache override is configured.",
								}
								continue
							}
							if hasRawSourceVal {
								if _, ok := parseBoolExplicit(rawSourceVal); !ok {
									keys[key] = RuntimeSettingDisposition{
										Status:   RuntimeSettingDispositionCompatibilityOnly,
										Reason:   "unverified_semantics",
										ParityID: "browser_cache_enabled",
										Fields:   cloneStrings(row.Fields),
										Note:     "Invalid browser CacheEnabled boolean selector requires explicit review.",
									}
									continue
								}
							}
						}
					case "browser_cache_content_urls":
						if strings.EqualFold(key, "CacheHtmlPages") {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "protocol_mismatch",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "HTTP browser-emulation content-URL caching does not execute on the browser protocol.",
							}
							continue
						}
						if webShadowedByBrowserSection {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "superseded_setting",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "Shadowed by explicit [Browser Emulation]/[Browser] section; [WEB] fallback browser cache keys are not read.",
							}
							continue
						}
						if hasRawSourceVal && strings.TrimSpace(rawSourceVal) == "" && !rc.browserCacheContentURLsConflict {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "disabled_feature",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "Empty source value; no browser cache override is configured.",
							}
							continue
						}
						if browserCacheDisabled {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "disabled_feature",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "The source child setting is dormant because browser-cache simulation is disabled.",
							}
							continue
						}
						if rc.browserCacheContentURLsConflict {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionCompatibilityOnly,
								Reason:   "unverified_semantics",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "Conflicting browser cache declarations require explicit review.",
							}
							continue
						}
						if hasRawSourceVal {
							if _, ok := parseBoolExplicit(rawSourceVal); !ok {
								keys[key] = RuntimeSettingDisposition{
									Status:   RuntimeSettingDispositionCompatibilityOnly,
									Reason:   "unverified_semantics",
									ParityID: "browser_cache_content_urls",
									Fields:   cloneStrings(row.Fields),
									Note:     "Invalid browser CacheContentURLs boolean selector requires explicit review.",
								}
								continue
							}
						}
						if rc.browserCacheEnabledConflict || rc.browserCacheEnabledParseError != "" {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionCompatibilityOnly,
								Reason:   "unverified_semantics",
								ParityID: "browser_cache_content_urls",
								Fields:   cloneStrings(row.Fields),
								Note:     "Ambiguous or invalid CacheEnabled selector prevents proving content-URL caching active or inactive; review the browser cache policy.",
							}
							continue
						}
					case "browser_check_newer_versions":
						if strings.EqualFold(key, "CacheAlwaysCheckForNewerPages") || strings.EqualFold(key, "CheckNewerVersion") {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "protocol_mismatch",
								ParityID: "browser_check_newer_versions",
								Fields:   cloneStrings(row.Fields),
								Note:     "HTTP browser-emulation cache revalidation does not execute on the browser protocol.",
							}
							continue
						}
						if webShadowedByBrowserSection {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "superseded_setting",
								ParityID: "browser_check_newer_versions",
								Fields:   cloneStrings(row.Fields),
								Note:     "Shadowed by explicit [Browser Emulation]/[Browser] section; [WEB] fallback browser cache keys are not read.",
							}
							continue
						}
						if rc.browserCheckNewerVersionsConflict {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionCompatibilityOnly,
								Reason:   "unverified_semantics",
								ParityID: "browser_check_newer_versions",
								Fields:   cloneStrings(row.Fields),
								Note:     "Conflicting browser cache declarations require explicit review.",
							}
							continue
						}
						if hasRawSourceVal && strings.TrimSpace(rawSourceVal) == "" {
							keys[key] = RuntimeSettingDisposition{
								Status:   RuntimeSettingDispositionNonApplicable,
								Reason:   "disabled_feature",
								ParityID: "browser_check_newer_versions",
								Fields:   cloneStrings(row.Fields),
								Note:     "Empty source value; no browser cache override is configured.",
							}
							continue
						}
						if hasRawSourceVal {
							if _, ok := parseBoolExplicit(rawSourceVal); !ok {
								keys[key] = RuntimeSettingDisposition{
									Status:   RuntimeSettingDispositionCompatibilityOnly,
									Reason:   "unverified_semantics",
									ParityID: "browser_check_newer_versions",
									Fields:   cloneStrings(row.Fields),
									Note:     "Invalid browser CheckNewerVersions boolean selector requires explicit review.",
								}
								continue
							}
						}
					}
				}
				if row.ParityID == "request_headers" && rc != nil &&
					(rc.BEUseCustomUAParseError != "" || rcHasRuntimeIssueWithSourceKey(rc, "request_headers", "usecustomagent")) {
					switch compactRuntimeEnum(key) {
					case "usecustomagent", "usecustomuseragent", "customuseragent", "useragent", "browseruseragent":
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: "request_headers",
							Fields:   cloneStrings(row.Fields),
							Note:     "Invalid or conflicting UseCustomAgent toggle prevented applying custom or recorded User-Agent selection; review browser identity settings.",
						}
						continue
					}
				}
				if nativeHTTPCompatibilityProtocol(protocol) && runtimeConfigCanonicalSection(section) == "http" && strings.EqualFold(key, "UseBrowserAgent") && !hasRuntimeOccurrenceConflict(conflicts, section, "UseBrowserAgent") && runtimeHTTPFeatureExplicitlyDisabled(sourceSections, "UseBrowserAgent") {
					note = "Recorded-browser User-Agent inheritance is explicitly disabled; the selected custom User-Agent or browser identity is authoritative."
				}
				if !strings.EqualFold(strings.TrimSpace(protocol), "java_vuser") && strings.EqualFold(key, "ProxyPasswordIsEncrypted") && runtimeConfigCanonicalSection(section) == "http" {
					keys[key] = RuntimeSettingDisposition{Status: RuntimeSettingDispositionMapped, ParityID: "proxy", Fields: []string{"config.http.proxy.password"}, Note: "Credential encoding marker consumed by the importer; provision the protected proxy password through Credentials."}
					continue
				}
				if runtimeConfigCanonicalSection(section) == "logging" && strings.EqualFold(key, "AutoLogBufferSize") {
					logRC := rc
					if logRC == nil && source != "" {
						logRC = ParseRuntimeCfg(source)
					}
					if logRC == nil ||
						hasRuntimeOccurrenceConflict(conflicts, section, "AutoLog", "LogOptions") ||
						rcHasErrorLogSelectorIssue(logRC) {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: "runtime_error_log_buffer",
							Fields:   []string{"config.log.error_buffer_bytes"},
							Note:     "Ambiguous or invalid error-log selector prevents proving AutoLogBufferSize inactive; review the logging policy.",
						}
						continue
					}
					if strings.EqualFold(strings.TrimSpace(logRC.LogLevel), "disabled") && !logConflict {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionNonApplicable,
							Reason:   "disabled_feature",
							ParityID: "runtime_error_log_buffer",
							Fields:   []string{"config.log.error_buffer_bytes"},
							Note:     "Error history capacity is inactive because logging is disabled.",
						}
						continue
					}
					if !logRC.OnErrorOnly {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionNonApplicable,
							Reason:   "disabled_feature",
							ParityID: "runtime_error_log_buffer",
							Fields:   []string{"config.log.error_buffer_bytes"},
							Note:     "Error history capacity is inactive because AutoLog is absent or disabled.",
						}
						continue
					}
					if issueNote, hasBufferIssue := rcRuntimeIssueNote(logRC, "runtime_error_log_buffer"); hasBufferIssue {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: "runtime_error_log_buffer",
							Fields:   []string{"config.log.error_buffer_bytes"},
							Note:     issueNote,
						}
						continue
					}
					if hasRuntimeOccurrenceConflict(conflicts, section, "AutoLogBufferSize") {
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionCompatibilityOnly,
							Reason:   "unverified_semantics",
							ParityID: "runtime_error_log_buffer",
							Fields:   []string{"config.log.error_buffer_bytes"},
							Note:     "Conflicting case-insensitive AutoLogBufferSize declarations require explicit review.",
						}
						continue
					}
				}
				if row.ParityID == "http_cache_eviction" && !strings.EqualFold(strings.TrimSpace(protocol), "browser") && rc != nil && rc.BESimulateCache != nil && !*rc.BESimulateCache {
					note = "The source cache eviction policy is dormant because browser-cache simulation is disabled."
				}
				if usp != "" && !strings.EqualFold(file, usp) && (row.ParityID == "pacing" || row.ParityID == "run_logic_iterations") {
					note = fmt.Sprintf("Superseded by selected run-logic profile %s; cfg pacing and iteration values are not used, even when the selected profile requires repair.", boundedRuntimeReviewEvidence(usp))
				}
				canonicalSection, compactKey := runtimeConfigCanonicalSection(section), compactRuntimeEnum(key)
				if canonicalSection == "general" && (compactKey == "iterbeginsval" || compactKey == "iterendsval") {
					if usp != "" && !strings.EqualFold(file, usp) {
						keys[key] = RuntimeSettingDisposition{
							Status: RuntimeSettingDispositionNonApplicable,
							Reason: "superseded_setting",
							Note:   fmt.Sprintf("Superseded by selected run-logic profile %s; legacy cfg pacing sub-selectors are not used.", boundedRuntimeReviewEvidence(usp)),
						}
						continue
					}
					iterSection := findSection(sourceSections, "Iterations")
					if !hasRuntimeOccurrenceConflict(conflicts, section, key) &&
						!hasRuntimeOccurrenceConflict(conflicts, "Iterations", "IterationPace") &&
						strings.EqualFold(strings.TrimSpace(runtimeSectionValue(iterSection, "IterationPace")), "IterationASAP") {
						keys[key] = RuntimeSettingDisposition{
							Status: RuntimeSettingDispositionNonApplicable,
							Reason: "unused_mode_value",
							Note:   "Legacy cfg pacing sub-selector is inactive under IterationPace=IterationASAP.",
						}
						continue
					}
				}
				if row.Reason != "protocol_mismatch" && canonicalSection == "http" && compactKey == "sslversionkey" && !hasRuntimeOccurrenceConflict(conflicts, section, key) && rc != nil && strings.TrimSpace(rc.SSLVersion) != "" && !rcHasRuntimeIssue(rc, "tls") {
					if _, exact := mapSSLVersionExact(rc.SSLVersion); exact {
						keys[key] = RuntimeSettingDisposition{
							Status: RuntimeSettingDispositionNonApplicable,
							Reason: "superseded_setting",
							Note:   "Superseded by the explicit [SSL]/[Security] TLS version in the runtime profile.",
						}
						continue
					}
				}
				if strings.EqualFold(strings.TrimSpace(protocol), "soap") && canonicalSection == "http" {
					switch compactKey {
					case "ignorecontentcachingtypes":
						keys[key] = RuntimeSettingDisposition{
							Status: RuntimeSettingDispositionNonApplicable,
							Reason: "protocol_mismatch",
							Note:   "SOAP replay sends POST XML envelopes that bypass the GET/HTML simulated response cache.",
						}
						continue
					case "keepnontextmimetype":
						keys[key] = RuntimeSettingDisposition{
							Status: RuntimeSettingDispositionNonApplicable,
							Reason: "protocol_mismatch",
							Note:   "SOAP replay parses XML envelopes directly and does not run HTML non-text MIME resource filtering.",
						}
						continue
					}
				}
				if canonicalSection == "logging" && !logConflict && rc != nil && !rcHasLogLevelIssue(rc) &&
					(strings.EqualFold(rc.LogLevel, "standard") || strings.EqualFold(rc.LogLevel, "disabled")) {
					switch compactKey {
					case "msgclassdata", "msgclassparameters", "msgclassfull":
						keys[key] = RuntimeSettingDisposition{
							Status:   RuntimeSettingDispositionNonApplicable,
							Reason:   "unused_mode_value",
							ParityID: "logging",
							Fields:   []string{"config.log"},
							Note:     "Extended logging message class is dormant while log level is " + rc.LogLevel + ".",
						}
						continue
					}
				}
				if canonicalSection == "http" && compactKey == "prefetchprerendercallbacktimerintervalms" && !hasRuntimeOccurrenceConflict(conflicts, section, key) && !hasRuntimeOccurrenceConflict(conflicts, "Browser Emulation", "SimulatePrefetchPrerender") && rc != nil && rc.BESimulatePrefetch != nil && !*rc.BESimulatePrefetch {
					note = "Saved prefetch callback interval is inactive because prefetch/prerender simulation is disabled."
				}
				if canonicalSection == "streaming" && (compactKey == "streamtimeout" || compactKey == "streamretrytime" || compactKey == "streamseekmethod") && operationAbsent(runtimeSourceStream) {
					note = "Saved streaming option is inactive: no web_stream operation is present in the inspected C source."
				}
				if canonicalSection == "http" && (compactKey == "websyncretryintervalms" || compactKey == "websyncretrytimeoutms") && operationAbsent(runtimeSourceSync) {
					note = "Saved synchronization option is inactive: no web_sync operation is present in the inspected C source."
				}
				if note != "" {
					keys[key] = RuntimeSettingDisposition{Status: RuntimeSettingDispositionNonApplicable, Note: note}
				}
			}
		}
	}
}

// encryptedProxyPasswordCallout reports whether the import calls out the
// VuGen-encrypted proxy password: the draft's HTTP proxy credentials are active
// (dsl.HTTPProxyCredentialsActive: Proxy mode Custom, or a legacy proxy URL
// with no mode) and its password is still the unrecoverable encrypted
// placeholder reference. The callout (encrypted_proxy_password, with its
// guided repairs) never blocks by itself: an unbound proxy secret blocks only
// through the live required-secret check, and only while the proxy is Custom.
// A System or PAC proxy keeps the reference, never sends it, and gets no
// callout. It drives both the callout and the ProxyPasswordIsEncrypted
// disposition so they agree.
func encryptedProxyPasswordCallout(rc *RuntimeConfig, script *dsl.Script) bool {
	if rc == nil || script == nil || !rc.ProxyPasswordEncrypted {
		return false
	}
	return dsl.HTTPProxyCredentialsActive(script.Config.HTTP) &&
		strings.TrimSpace(script.Config.HTTP.Proxy.Password) == encryptedRuntimeProxyPasswordPlaceholder
}

// refineEncryptedProxyPasswordDisposition stops the ProxyPasswordIsEncrypted
// row from asking to provision a proxy secret the draft does not use. Only the
// called-out case (an active custom proxy whose password is the encrypted
// placeholder) keeps the classifier's provision row. A draft that keeps a
// non-encrypted proxy password as a secret reference (a disclosure
// placeholder the importer could not import, or a source that already names
// a secret) gets a mapped row naming that secret:
// under Custom it is sent, so it must be bound; under System or PAC it is
// needed only if Proxy mode becomes Custom. Otherwise the row says why no
// proxy secret is needed: proxying ended disabled, a System or PAC selection
// dropped the encrypted password, or the source carried only the encoding
// marker. Every non_applicable row carries an explicit Reason: this runs
// after the explain pass, and its notes mention Proxy mode, which keyword
// matching would misread as an unused mode value.
func refineEncryptedProxyPasswordDisposition(dispositions map[string]map[string]map[string]RuntimeSettingDisposition, rc *RuntimeConfig, script *dsl.Script) {
	if rc == nil || script == nil || strings.EqualFold(strings.TrimSpace(script.Protocol), "java_vuser") || !rc.proxyPasswordMarkerPresent || encryptedProxyPasswordCallout(rc, script) {
		return
	}
	httpConfig := script.Config.HTTP
	proxyDisabled := !dsl.HTTPProxyCredentialsActive(httpConfig) &&
		(strings.TrimSpace(httpConfig.ProxyMode) == "" || strings.TrimSpace(httpConfig.ProxyMode) == "none") &&
		strings.TrimSpace(httpConfig.Proxy.URL) == "" && strings.TrimSpace(httpConfig.Proxy.PACURL) == ""
	passwordSecret, passwordIsSecret := credential.ParseReference(httpConfig.Proxy.Password)
	row := RuntimeSettingDisposition{Status: RuntimeSettingDispositionNonApplicable, ParityID: "proxy"}
	switch {
	case !rc.ProxyPasswordEncrypted && passwordIsSecret:
		row.Status = RuntimeSettingDispositionMapped
		row.Fields = []string{"config.http.proxy.password"}
		switch {
		case !dsl.HTTPProxyCredentialsActive(httpConfig):
			row.Note = fmt.Sprintf(
				"Credential encoding marker consumed by the importer. The source proxy password is kept as the secret %s, which Proxy mode %s does not send; it is needed only if you switch Proxy mode to Custom.",
				passwordSecret,
				dsl.HTTPProxyModeLabel(httpConfig),
			)
		case rc.proxyPasswordSourceUnavailable:
			row.Note = fmt.Sprintf(
				"Credential encoding marker consumed by the importer. The source proxy password could not be imported; bind the secret %s, or change Proxy mode to No proxy, System or PAC.",
				passwordSecret,
			)
		default:
			// A source that already names a secret keeps that reference.
			row.Note = fmt.Sprintf(
				"Credential encoding marker consumed by the importer. The proxy password uses the secret %s, which Proxy mode Custom sends; bind a project secret to it, or change Proxy mode to No proxy, System or PAC.",
				passwordSecret,
			)
		}
	case !rc.ProxyPasswordEncrypted:
		// A false marker can sit beside a plaintext ProxyPassword, so it
		// must not claim the source has no proxy password.
		row.Reason = "source_tool_metadata"
		row.Note = "Credential encoding marker only: the source proxy password is not encrypted, so no protected proxy secret is needed."
	case proxyDisabled:
		row.Reason = "disabled_feature"
		row.Note = "Credential encoding marker only: the source has no proxy password and this draft does not use a proxy."
		if rc.proxyPasswordEncryptedValue {
			row.Note = "Encrypted proxy password not imported: this draft does not use a proxy, so no proxy secret is needed. If you switch Proxy mode to Custom, add its password as a project secret."
		}
	case strings.TrimSpace(httpConfig.Proxy.Password) == encryptedRuntimeProxyPasswordPlaceholder:
		row.Status = RuntimeSettingDispositionMapped
		row.Fields = []string{"config.http.proxy.password"}
		row.Note = fmt.Sprintf(
			"Credential encoding marker consumed by the importer. The encrypted proxy password is kept as the secret %s, which Proxy mode %s does not send; it is needed only if you switch Proxy mode to Custom.",
			enterpriseProxyPasswordSecretName,
			dsl.HTTPProxyModeLabel(httpConfig),
		)
	case rc.proxyPasswordEncryptedValue:
		// An explicit System selection ([Proxy] Mode=system) drops the
		// source credentials rather than keeping the reference.
		row.Reason = "disabled_feature"
		row.Note = fmt.Sprintf(
			"Encrypted proxy password not imported: Proxy mode %s does not send proxy credentials, so no proxy secret is needed. If you switch Proxy mode to Custom, add its password as a project secret.",
			dsl.HTTPProxyModeLabel(httpConfig),
		)
	default:
		row.Reason = "source_tool_metadata"
		row.Note = "Credential encoding marker only: the source has no proxy password, so no proxy secret is needed."
	}
	if row.Status == RuntimeSettingDispositionNonApplicable {
		row.SourceState = RuntimeSettingSourceUnsetOrUnused
	} else {
		row.SourceState = RuntimeSettingSourceExplicit
	}
	for _, sections := range dispositions {
		for section, keys := range sections {
			// Proxy settings are read from [Proxy] as well as the HTTP sections.
			if canonical := runtimeConfigCanonicalSection(section); canonical != "http" && !strings.EqualFold(strings.TrimSpace(section), "proxy") {
				continue
			}
			for key := range keys {
				if strings.EqualFold(key, "ProxyPasswordIsEncrypted") {
					keys[key] = row
				}
			}
		}
	}
}

func rcHasRuntimeIssueWithSourceKey(rc *RuntimeConfig, id, sourceKey string) bool {
	if rc == nil {
		return false
	}
	for _, issue := range rc.RuntimeIssues {
		if issue.ID == id && strings.EqualFold(issue.sourceKey, sourceKey) {
			return true
		}
	}
	return false
}

func rcHasLogLevelIssue(rc *RuntimeConfig) bool {
	if rc == nil {
		return false
	}
	for _, issue := range rc.RuntimeIssues {
		if issue.ID == "logging" {
			switch issue.sourceKey {
			case "level", "logoptions", "loglevel", "":
				return true
			}
		}
	}
	return false
}

func hasRuntimeOccurrenceConflict(conflicts []runtimeConfigCaseFoldConflict, section string, keys ...string) bool {
	canonicalSec := runtimeConfigCanonicalSection(section)
	for _, key := range keys {
		wantIdentity := runtimeConfigOccurrenceIdentity(section, key)
		wantCompact := compactRuntimeEnum(key)
		for _, conflict := range conflicts {
			if runtimeConfigOccurrenceIdentity(conflict.section, conflict.key) == wantIdentity {
				return true
			}
			if runtimeConfigCanonicalSection(conflict.section) == canonicalSec && compactRuntimeEnum(conflict.key) == wantCompact {
				return true
			}
		}
	}
	return false
}

func runtimeValueDependentInactiveKey(canonicalSection, key string) bool {
	compact := compactRuntimeEnum(key)
	switch canonicalSection {
	case "general":
		switch compact {
		case "automaticnestedtransactions", "automatictransactionsperfunc", "accessvtsportbyquerystring", "failtransonerrormsg":
			return true
		}
	case "misc":
		switch compact {
		case "snapshotonerror", "generatesnapshotonerror":
			return true
		}
	case "http":
		switch compact {
		case "analogmode", "autotransfileline", "clearcacheforsimulatenewuser", "loadchilengine", "integratedauthentication",
			"utf8inputoutput", "enabledynatrace", "usedataformatextensions", "enablejsfortransport", "jsfortransportruntimesize",
			"jsfortransportstacksize", "wininetreplay", "logfilewrite", "logfilewritetracetofile", "zlibheadersincompressedrequestbody",
			"logenableresponselimit", "logmaxresponsesize", "usebrowseragent", "supportcharset":
			return true
		}
	case "downloadfilters":
		switch compact {
		case "filtertype", "includefiltersinlist", "excludefiltersinlist":
			return true
		}
	case "networksimulation":
		switch compact {
		case "modemspeed", "custommodemspeed":
			return true
		}
	case "javavm":
		switch compact {
		case "usexboot", "usexbootclasspath":
			return true
		}
	}
	return false
}

func scriptHasExactSocketsSSLVersionAttribute(config dsl.ScriptConfig) bool {
	matchedExact := false
	for key, value := range config.WebRuntime.AdditionalAttributes {
		switch normalizeRuntimeAttributeKey(key) {
		case "web_set_sockets_option.ssl_version", "web_set_sockets_option.tls_version":
			if !runtimeAdditionalAttributeIsNativelyMapped(config, key, value) {
				return false
			}
			matchedExact = true
		}
	}
	return matchedExact
}

func refineScriptSupersededRuntimeDispositions(dispositions map[string]map[string]map[string]RuntimeSettingDisposition, script *dsl.Script, files map[string]string) {
	if script == nil || len(dispositions) == 0 || !scriptHasExactSocketsSSLVersionAttribute(script.Config) {
		return
	}
	for file, sections := range dispositions {
		_, source, _ := findRuntimeArchiveFile(files, file)
		conflicts := runtimeConfigCaseFoldConflicts(source)
		for section, keys := range sections {
			if runtimeConfigCanonicalSection(section) != "http" {
				continue
			}
			for key, row := range keys {
				if compactRuntimeEnum(key) == "sslversionkey" &&
					row.Status == RuntimeSettingDispositionCompatibilityOnly &&
					!hasRuntimeOccurrenceConflict(conflicts, section, key) {
					keys[key] = RuntimeSettingDisposition{
						Status:      RuntimeSettingDispositionNonApplicable,
						SourceState: RuntimeSettingSourceUnsetOrUnused,
						Reason:      "superseded_setting",
						Note:        "Superseded by the script's explicit web_set_sockets_option TLS version selection.",
					}
				}
			}
		}
	}
}

// runtimeSourceOperationNames indexes the operations refinement can prove
// absent, so one pass over the source answers every saved row.
var runtimeSourceOperationNames = []string{"web_stream", "web_sync", "web_websocket", "web_socket"}

const (
	runtimeSourceStream = iota
	runtimeSourceSync
	runtimeSourceWebSocket
	runtimeSourceSocket
)

// compiledSourceFiles returns the archive paths of the C sources LoadRunner
// compiles for the project, and every archive file they #include,
// transitively. VuGen compiles combined_<script>.c, which includes globals.h
// and each declared action file; the project's extra C/header files are kept
// too. Nothing else can run, so VuGen's generated pre_cci.c and stray copies
// such as Action_old.c are left out. It returns nil, meaning every C source
// must be inspected, when that set is unknown: no project, a declared action
// file that is missing or ambiguous, or an #include whose target a macro
// computes.
func compiledSourceFiles(projectConfig *ProjectConfig, files map[string]string) []string {
	if projectConfig == nil {
		return nil
	}
	keyByPath := make(map[string]string, len(files))
	keysByBase := make(map[string][]string)
	for key := range files {
		normalized := strings.ToLower(normalizeRuntimeArchivePath(key))
		keyByPath[normalized] = key
		keysByBase[path.Base(normalized)] = append(keysByBase[path.Base(normalized)], key)
	}
	var compiled []string
	seen := map[string]bool{}
	add := func(key string) {
		if !seen[key] {
			seen[key] = true
			compiled = append(compiled, key)
		}
	}
	// Inspecting too much is safe, so a file named without a resolvable path
	// reaches every archive file with its basename. A name no archive file has
	// is absent from the archive, such as the SDK header lrun.h.
	addByBase := func(name string) {
		for _, key := range keysByBase[strings.ToLower(path.Base(normalizeRuntimeArchivePath(name)))] {
			add(key)
		}
	}
	declarations := orderedSourceActionFileDeclarations(projectConfig, files)
	if len(declarations) == 0 {
		return nil
	}
	for _, declaration := range declarations {
		resolved, _, ambiguous := findSourceArchiveFile(files, declaration.Name)
		key, ok := keyByPath[strings.ToLower(resolved)]
		if resolved == "" || len(ambiguous) > 0 || !ok {
			return nil
		}
		add(key)
	}
	addByBase("globals.h")
	for _, extra := range projectConfig.ExtraFiles {
		if extension := strings.ToLower(path.Ext(extra)); extension == ".c" || extension == ".h" {
			addByBase(extra)
		}
	}
	for base, keys := range keysByBase {
		if strings.HasPrefix(base, "combined_") && strings.HasSuffix(base, ".c") {
			for _, key := range keys {
				add(key)
			}
		}
	}
	for next := 0; next < len(compiled); next++ {
		includes, ok := cSourceIncludes(files[compiled[next]])
		if !ok {
			return nil
		}
		for _, include := range includes {
			addByBase(include)
		}
	}
	sort.Strings(compiled)
	return compiled
}

// cSourceIncludes returns the targets of content's #include directives,
// including those in inactive #if blocks. It reports false for a directive
// whose target is not a quoted or bracketed name, since a macro computes it.
func cSourceIncludes(content string) ([]string, bool) {
	var includes []string
	inComment := false
	for line := range strings.SplitSeq(content, "\n") {
		code := strings.TrimSpace(stripCComments(line, &inComment))
		if !strings.HasPrefix(code, "#") {
			continue
		}
		directive, isInclude := strings.CutPrefix(strings.TrimSpace(code[1:]), "include")
		if !isInclude {
			continue
		}
		directive = strings.TrimSpace(directive)
		closing := byte(0)
		switch {
		case strings.HasPrefix(directive, `"`):
			closing = '"'
		case strings.HasPrefix(directive, "<"):
			closing = '>'
		default:
			return nil, false
		}
		end := strings.IndexByte(directive[1:], closing)
		if end < 0 {
			return nil, false
		}
		includes = append(includes, directive[1:1+end])
	}
	return includes, true
}

func rcSections(files map[string]string, rc *RuntimeConfig) map[string]map[string]string {
	// Resolve the selected cfg rather than whichever profile happens to appear first.
	if rc == nil {
		return nil
	}
	for name, content := range files {
		if strings.HasSuffix(strings.ToLower(name), ".cfg") {
			for _, selected := range rc.RuntimeFiles {
				if strings.EqualFold(name, selected) {
					return ParseConfigSections(content)
				}
			}
		}
	}
	return nil
}

// runtimeSourceOperationsAbsentMatching reports, for each operation name
// prefix, whether the inspected source provably never references it. This is a
// conservative absence check, not a control-flow reachability proof. It
// inspects the archive paths in scope (see compiledSourceFiles), or every
// C/header file when scope is nil. Unparseable source, or any Java, JavaScript
// or native library in the archive, leaves every answer false. Macro and
// function-pointer references count as references, while generated SDK
// function declarations are not mistaken for operations.
//
// Every inspected file is lexed before any is parsed: an incomplete corpus or a
// reference to every name decides the answer without the C parse, which costs
// far more than the rest of the check combined.
func runtimeSourceOperationsAbsentMatching(files map[string]string, scope []string, protocol string, names ...string) []bool {
	absent := make([]bool, len(names))
	if protocol != "http" && protocol != "http/1.1" && protocol != "http/2" && protocol != "http/3" && protocol != "soap" {
		return absent
	}
	found := make([]bool, len(names))
	remaining := len(names)
	mark := func(text string, matches func(string, string) bool) {
		for i, name := range names {
			if !found[i] && matches(text, name) {
				found[i] = true
				remaining--
			}
		}
	}
	var sources []string
	for file := range files {
		switch strings.ToLower(path.Ext(file)) {
		case ".java", ".js", ".dll", ".so":
			return absent
		case ".c", ".h":
			if scope == nil {
				sources = append(sources, file)
			}
		}
	}
	if scope != nil {
		sources = scope
	}
	if len(sources) == 0 {
		return absent
	}
	for _, file := range sources {
		content := files[file]
		// A function can be passed or assigned without being called by name.
		// Keep those references reviewable without counting SDK prototypes:
		// their identifier is followed by an argument list. Direct calls are
		// covered by ParseActionFile below; literals/comments are not tokens.
		tokens := lexCTransactionTokens(content, true)
		for i, token := range tokens {
			if token.kind != cTransactionIdentifier || (i+1 < len(tokens) && tokens[i+1].text == "(") {
				continue
			}
			mark(strings.ToLower(token.text), strings.HasPrefix)
		}
		inComment := false
		for line := range strings.SplitSeq(content, "\n") {
			code := stripCComments(line, &inComment)
			if strings.HasPrefix(strings.TrimSpace(code), "#") {
				code = strings.ToLower(code)
				mark(code, strings.Contains)
				if strings.Contains(code, "##") || strings.HasSuffix(strings.TrimSpace(code), "\\") {
					return absent
				}
			}
		}
		if remaining == 0 {
			return absent
		}
	}
	for _, file := range sources {
		parsed, err := ParseActionFile(file, files[file])
		if err != nil || parsed == nil || len(parsed.ParseFailures) > 0 {
			return absent
		}
		for _, call := range parsed.Functions {
			mark(strings.ToLower(call.Name), strings.HasPrefix)
		}
		if remaining == 0 {
			return absent
		}
	}
	for i := range names {
		absent[i] = !found[i]
	}
	return absent
}
