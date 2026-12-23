package enterprisearchive

import "strings"

func validThinkTimeMode(mode string) bool {
	switch mode {
	case "NOTHINK", "RECORDED", "MULTIPLY", "RANDOM":
		return true
	}
	return false
}

// runtimeExplicitlyDisabledNotePrefix opens the note of a row whose own value
// switches it off, as opposed to one that is inactive through a parent.
const runtimeExplicitlyDisabledNotePrefix = "Explicitly disabled in the source ("

// Only documented, valid selectors prove inactivity. In particular an arbitrary
// zero, "default", or a missing parent is not evidence that a setting is unused.
func runtimeCompatibilityInactive(section, key, value string, sections map[string]map[string]string) (bool, string) {
	switch key {
	case "automaticnestedtransactions", "automatictransactionsperfunc", "autotransfileline", "clearcacheforsimulatenewuser":
		if enabled, valid := parseBoolExplicit(value); valid && !enabled {
			return true, runtimeExplicitlyDisabledNotePrefix + key + "=" + strings.TrimSpace(value) + ")."
		}
	}
	parent := ""
	switch key {
	case "automaticnestedtransactions", "automatictransactionsperfunc":
		parent = "AutomaticTransactions"
	case "clearcacheforsimulatenewuser":
		parent = "SimulateNewUser"
	case "jsfortransportruntimesize", "jsfortransportstacksize":
		parent = "EnableJsForTransport"
	case "logmaxresponsesize":
		parent = "LogEnableResponseLimit"
	case "autologbuffersize":
		parent = "AutoLog"
	case "prefetchprerendercallbacktimerintervalms":
		parent = "SimulatePrefetchPrerender"
	}
	if parent != "" {
		found := false
		for name, rows := range sections {
			if runtimeConfigCanonicalSection(name) != section {
				continue
			}
			for k, v := range rows {
				if compactRuntimeEnum(k) != compactRuntimeEnum(parent) {
					continue
				}
				enabled, valid := parseBoolExplicit(v)
				if !valid || enabled {
					return false, ""
				}
				found = true
			}
		}
		return found, "Inactive because " + parent + " is explicitly disabled."
	}
	// These positive enable switches have known off semantics. Do not extend
	// this list by interpreting a key's spelling or a numeric enum.
	switch key {
	case "accessvtsportbyquerystring", "loadchilengine", "integratedauthentication", "utf8inputoutput", "enabledynatrace", "usedataformatextensions", "enablejsfortransport", "wininetreplay", "logfilewrite", "logfilewritetracetofile", "zlibheadersincompressedrequestbody", "logenableresponselimit", "usebrowseragent", "usexboot", "usexbootclasspath":
		enabled, valid := parseBoolExplicit(value)
		return valid && !enabled, runtimeExplicitlyDisabledNotePrefix + key + "=" + value + ")."
	case "supportcharset":
		if strings.EqualFold(strings.TrimSpace(value), "None") {
			return true, "SupportCharset=None requests no charset conversion."
		}
	case "filtertype":
		rows := findMergedSection(sections, "FILTERS", "Download Filters", "DownloadFilters")
		if runtimeSectionValue(rows, "IncludeFiltersInList") == "" && runtimeSectionValue(rows, "ExcludeFiltersInList") == "" {
			return true, "Both source download-filter lists are empty."
		}
	}
	return false, ""
}

// Reasons are additive metadata; old saved dispositions remain untouched until
// a fresh import. The explanatory note retains the exact source context.
func explainRuntimeDisposition(row RuntimeSettingDisposition, section, key string) RuntimeSettingDisposition {
	if row.Status == RuntimeSettingDispositionNonApplicable {
		row.SourceState = RuntimeSettingSourceUnsetOrUnused
	} else {
		row.SourceState = RuntimeSettingSourceExplicit
	}
	if row.Reason != "" {
		return row
	}
	if row.Status == RuntimeSettingDispositionCompatibilityOnly {
		row.Reason = "unverified_semantics"
		return row
	}
	if row.Status != RuntimeSettingDispositionNonApplicable {
		return row
	}
	note := strings.ToLower(row.Note)
	switch {
	case strings.Contains(note, "superseded"):
		row.Reason = "superseded_setting"
	case strings.Contains(note, "protocol") || strings.Contains(note, "browser dom"):
		row.Reason = "protocol_mismatch"
	case strings.Contains(note, "no web_") || strings.Contains(note, "no websocket"):
		row.Reason = "operation_absent"
	case strings.Contains(note, "mode") || strings.Contains(note, "pacing bound"):
		row.Reason = "unused_mode_value"
	case strings.Contains(note, "disabled") || strings.Contains(note, " is off") || strings.Contains(note, "inactive") || strings.Contains(note, "empty"):
		row.Reason = "disabled_feature"
	default:
		row.Reason = "source_tool_metadata"
	}
	compact := compactRuntimeEnum(key)
	if runtimeConfigCanonicalSection(section) == "logging" || strings.HasPrefix(compact, "graph") || strings.HasPrefix(compact, "print") || compact == "streamlog" {
		row.Reason = "apex_managed_behavior"
		row.Note += " APEX uses its own logging and metrics policies; this does not disable native telemetry."
	}
	return row
}

type runtimeParentRef struct {
	section string
	key     string
}

func runtimeInactiveParentRefs(section, key string) []runtimeParentRef {
	switch compactRuntimeEnum(key) {
	case "jsfortransportruntimesize", "jsfortransportstacksize":
		return []runtimeParentRef{{section: section, key: "EnableJsForTransport"}}
	case "automaticnestedtransactions", "automatictransactionsperfunc", "autotransfileline":
		return []runtimeParentRef{{section: "General", key: "AutomaticTransactions"}}
	case "thinktimerandomlow", "thinktimerandomhigh", "factor":
		return []runtimeParentRef{{section: section, key: "Options"}}
	case "limit":
		return []runtimeParentRef{{section: section, key: "LimitFlag"}, {section: section, key: "Options"}}
	case "modemspeed":
		return []runtimeParentRef{{section: section, key: "EnableModemSpeed"}, {section: section, key: "EnableCustomModemSpeed"}}
	case "custommodemspeed":
		return []runtimeParentRef{{section: section, key: "EnableCustomModemSpeed"}, {section: section, key: "EnableModemSpeed"}}
	case "prefetchprerendercallbacktimerintervalms":
		return []runtimeParentRef{{section: "Browser Emulation", key: "SimulatePrefetchPrerender"}}
	case "logmaxresponsesize":
		return []runtimeParentRef{{section: section, key: "LogEnableResponseLimit"}}
	case "proxyautoconfigscripturl":
		return []runtimeParentRef{{section: "WEB", key: "ProxyUseAutoConfigScript"}}
	case "autologbuffersize":
		return []runtimeParentRef{{section: section, key: "AutoLog"}, {section: section, key: "LogOptions"}}
	case "clearcacheforsimulatenewuser":
		return []runtimeParentRef{{section: "Browser Emulation", key: "SimulateNewUser"}}
	case "keepalivetimeout":
		return []runtimeParentRef{{section: section, key: "KeepAlive"}}
	case "usenativentlm", "disablentlm2ss", "overridentlmcreds", "heavykdcload", "spnaddnonedefport", "spncnamelookup":
		return []runtimeParentRef{{section: section, key: "IntegratedAuthentication"}}
	case "filtertype", "includefiltersinlist", "excludefiltersinlist":
		return []runtimeParentRef{{section: section, key: "IncludeFiltersInList"}, {section: section, key: "ExcludeFiltersInList"}}
	case "runlogicpaceconsttime", "runlogicrandompacemin", "runlogicrandompacemax", "runlogicpaceconstaftertime", "runlogicafterpacemin", "runlogicafterpacemax":
		return []runtimeParentRef{{section: section, key: "RunLogicPaceType"}}
	}
	return nil
}
