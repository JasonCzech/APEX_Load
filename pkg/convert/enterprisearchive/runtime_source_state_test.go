package enterprisearchive

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestBuildRTSMigrationReadinessExcludesUnusedAndHonorsBlockPolicies(t *testing.T) {
	tests := []struct {
		name               string
		entries            []RuntimeSettingParityEntry
		policy             RuntimeSettingMigrationPolicy
		wantScore          int
		wantBlocked        bool
		wantApplicable     int
		wantExcluded       int
		wantUnsupported    int
		wantSummarySubstrs []string
	}{
		{
			name: "non_applicable rows do not penalize active readiness score",
			entries: []RuntimeSettingParityEntry{
				{ID: "http_transport", Area: "HTTP", Concept: "Transport", Status: RuntimeSettingStatusExecuted},
				{ID: "think_time", Area: "Think Time", Concept: "Delays", Status: RuntimeSettingStatusExecuted},
				{ID: "runtime_unmapped", Area: "Runtime Settings", Concept: "Unmapped", Status: RuntimeSettingStatusCompatibilityOnly},
				{ID: "browser_selection", Area: "Browser Emulation", Concept: "Browser", Status: RuntimeSettingStatusNonApplicable},
				{ID: "runtime_non_applicable", Area: "Runtime Settings", Concept: "Inert", Status: RuntimeSettingStatusNonApplicable},
				{ID: "http_idle_timeout", Area: "HTTP", Concept: "Idle timeout", Status: RuntimeSettingStatusNonApplicable},
			},
			policy:          DefaultRuntimeSettingMigrationPolicy(),
			wantScore:       75, // (100 + 100 + 25) / 3 = 75
			wantBlocked:     false,
			wantApplicable:  3,
			wantExcluded:    3,
			wantUnsupported: 1,
			wantSummarySubstrs: []string{
				"Migration readiness score 75% across 3 active settings (3 unused/not-set source entries excluded).",
				"No imported runtime settings matched the selected block statuses: blocked.",
			},
		},
		{
			name: "all non_applicable entries yield 100 percent readiness",
			entries: []RuntimeSettingParityEntry{
				{ID: "runtime_non_applicable", Area: "Runtime Settings", Concept: "Inert", Status: RuntimeSettingStatusNonApplicable},
				{ID: "java_vm_parameter_history", Area: "Java VM", Concept: "History", Status: RuntimeSettingStatusNonApplicable},
			},
			policy:          DefaultRuntimeSettingMigrationPolicy(),
			wantScore:       100,
			wantBlocked:     false,
			wantApplicable:  0,
			wantExcluded:    2,
			wantUnsupported: 0,
			wantSummarySubstrs: []string{
				"Migration readiness score 100% across 0 active settings (2 unused/not-set source entries excluded).",
			},
		},
		{
			name: "opt-in block_non_applicable policy still blocks when configured",
			entries: []RuntimeSettingParityEntry{
				{ID: "http_transport", Area: "HTTP", Concept: "Transport", Status: RuntimeSettingStatusExecuted},
				{ID: "runtime_non_applicable", Area: "Runtime Settings", Concept: "Inert", Status: RuntimeSettingStatusNonApplicable},
			},
			policy: RuntimeSettingMigrationPolicy{
				BlockStatuses: []RuntimeSettingStatus{RuntimeSettingStatusNonApplicable},
			},
			wantScore:       100,
			wantBlocked:     true,
			wantApplicable:  1,
			wantExcluded:    1,
			wantUnsupported: 0,
			wantSummarySubstrs: []string{
				"Blocking runtime settings matched the selected block statuses: non_applicable.",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildRTSMigrationReadiness(tc.entries, tc.policy)
			if got == nil {
				t.Fatal("expected non-nil readiness")
			}
			if got.ScorePct != tc.wantScore || got.Blocked != tc.wantBlocked ||
				got.ApplicableCount != tc.wantApplicable || got.ExcludedUnusedCount != tc.wantExcluded ||
				got.UnsupportedExplicitCount != tc.wantUnsupported {
				t.Fatalf("readiness = %+v, want score=%d blocked=%v applicable=%d excluded=%d unsupported=%d",
					got, tc.wantScore, tc.wantBlocked, tc.wantApplicable, tc.wantExcluded, tc.wantUnsupported)
			}
			for _, substr := range tc.wantSummarySubstrs {
				if !strings.Contains(got.Summary, substr) {
					t.Fatalf("summary = %q, missing %q", got.Summary, substr)
				}
			}
		})
	}
}

func TestWebHTTPHTMLRuntimeClassificationDistinguishesActiveFromUnset(t *testing.T) {
	files := map[string]string{
		"Demo.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n[RunLogicFiles]\nDefault Profile=default.usp\n[CfgFiles]\nDefault Profile=default.cfg\n",
		"default.cfg": `[General]
AutomaticTransactions=1
automatic_nested_transactions=1
DefaultRunLogic=default.usp
[WEB]
KeepAlive=1
AnalogMode=0
SaveSnapshotResources=1
`,
		"default.usp": `[Profile Actions]
Profile Actions name=vuser_init,Action,vuser_end
[RunLogicRunRoot]
MercIniTreeFather=""
MercIniTreeSectionName="Run"
MercIniTreeSons="Action"
Name="Run"
RunLogicActionOrder="Action"
RunLogicActionType="VuserRunLogic"
RunLogicNumOfIterations="1"
RunLogicObjectKind="Group"
RunLogicRunMode="Sequential"
[RunLogicRunRoot:Action]
MercIniTreeFather="RunLogicRunRoot"
MercIniTreeSectionName="Action"
Name="Action"
RunLogicActionType="VuserRunLogic"
RunLogicObjectKind="Action"
[RunLogicInitRoot]
MercIniTreeFather=""
MercIniTreeSectionName="Init"
MercIniTreeSons="vuser_init"
Name="Init"
RunLogicActionOrder="vuser_init"
RunLogicActionType="VuserRunLogic"
RunLogicNumOfIterations="1"
RunLogicObjectKind="Group"
RunLogicRunMode="Sequential"
[RunLogicInitRoot:vuser_init]
MercIniTreeFather="RunLogicInitRoot"
MercIniTreeSectionName="vuser_init"
Name="vuser_init"
RunLogicActionType="VuserRunLogic"
RunLogicObjectKind="Action"
[RunLogicEndRoot]
MercIniTreeFather=""
MercIniTreeSectionName="End"
MercIniTreeSons="vuser_end"
Name="End"
RunLogicActionOrder="vuser_end"
RunLogicActionType="VuserRunLogic"
RunLogicNumOfIterations="1"
RunLogicObjectKind="Group"
RunLogicRunMode="Sequential"
[RunLogicEndRoot:vuser_end]
MercIniTreeFather="RunLogicEndRoot"
MercIniTreeSectionName="vuser_end"
Name="vuser_end"
RunLogicActionType="VuserRunLogic"
RunLogicObjectKind="Action"
`,
		"vuser_init.c": "vuser_init() { return 0; }",
		"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
		"vuser_end.c":  "vuser_end() { return 0; }",
	}

	result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	preserved := result.Script.Metadata.Import.Preserved
	parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	for _, entry := range parity {
		if entry.ID == "pacing" {
			t.Fatalf("absent RunLogicPaceType should not emit pacing parity finding: %+v", entry)
		}
		if entry.ID == "runtime_snapshot_resources" && (entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused) {
			t.Fatalf("SaveSnapshotResources without EnableSnapshotsInReplay = %+v, want non_applicable/unset_or_unused", entry)
		}
	}
	if row := dispositions["default.cfg"]["WEB"]["AnalogMode"]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
		t.Fatalf("AnalogMode=0 disposition = %+v, want non_applicable/unset_or_unused", row)
	}
	if row := dispositions["default.cfg"]["WEB"]["SaveSnapshotResources"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("SaveSnapshotResources without EnableSnapshotsInReplay disposition = %+v, want non_applicable", row)
	}
	if row := dispositions["default.cfg"]["General"]["automatic_nested_transactions"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("automatic_nested_transactions=1 disposition = %+v, want compatibility_only/explicit", row)
	}
	unmapped := runtimeParityEntryByID(t, parity, "runtime_unmapped")
	if unmapped.SourceState != RuntimeSettingSourceExplicit || !strings.Contains(unmapped.Notes, "automatic_nested_transactions") || strings.Contains(unmapped.Notes, "AnalogMode") {
		t.Fatalf("runtime_unmapped = %+v", unmapped)
	}
}

func TestSOAPRuntimeClassificationExcludesDisabledSupersededAndProtocolMismatchedEntries(t *testing.T) {
	files := map[string]string{
		"Soap.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
		"default.cfg": `[General]
AutomaticTransactions=1
automatic_nested_transactions=1
AutomaticTransactionsPerFunc=0
[Log]
LogOptions=LogDisabled
AutoLog=0
AutoLogBufferSize=1
MsgClassData=1
MsgClassParameters=1
MsgClassFull=1
[WEB]
EnableSnapshotsInReplay=1
SaveSnapshotResources=0
SSLVersionKey=2
IgnoreContentCachingTypes=1
KeepNonTextMimeType=text/xml;text/plain
ZlibHeadersInCompressedRequestBody=0
DisableAED=0
`,
		"vuser_init.c": "vuser_init() { return 0; }",
		"Action.c": `Action() {
			web_set_sockets_option("SSL_VERSION", "TLS1.2");
			web_custom_request("SoapCall",
				"URL=https://soap.example.test/service",
				"Method=POST",
				"EncType=text/xml; charset=utf-8",
				"Body=<soapenv:Envelope xmlns:soapenv=\"http://schemas.xmlsoap.org/soap/envelope/\"><soapenv:Body><Ping/></soapenv:Body></soapenv:Envelope>",
				LAST);
			return 0;
		}`,
		"vuser_end.c": "vuser_end() { return 0; }",
	}

	result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	if result.Script.Protocol != "soap" {
		t.Fatalf("protocol = %q, want soap", result.Script.Protocol)
	}
	preserved := result.Script.Metadata.Import.Preserved
	parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	if row := dispositions["default.cfg"]["General"]["AutomaticTransactionsPerFunc"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("AutomaticTransactionsPerFunc=0 = %+v, want non_applicable", row)
	}
	for _, key := range []string{"SSLVersionKey", "IgnoreContentCachingTypes", "KeepNonTextMimeType", "ZlibHeadersInCompressedRequestBody"} {
		if row := dispositions["default.cfg"]["WEB"][key]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("[WEB] %s = %+v, want non_applicable/unset_or_unused", key, row)
		}
	}
	if row := dispositions["default.cfg"]["WEB"]["DisableAED"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("[WEB] DisableAED=0 must stay conservative compatibility_only: %+v", row)
	}
	for _, key := range []string{"AutoLogBufferSize", "MsgClassData", "MsgClassParameters", "MsgClassFull"} {
		if row := dispositions["default.cfg"]["Log"][key]; row.Status != RuntimeSettingDispositionNonApplicable {
			t.Fatalf("[Log] %s = %+v, want non_applicable", key, row)
		}
	}
	if entry := runtimeParityEntryByID(t, parity, "runtime_snapshot_resources"); entry.Status != RuntimeSettingStatusExecuted || entry.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("SaveSnapshotResources=0 parity = %+v, want executed/explicit", entry)
	}
	if entry := runtimeParityEntryByID(t, parity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
		t.Fatalf("dormant AutoLogBufferSize parity = %+v, want non_applicable/unset_or_unused", entry)
	}
	// Script-derived validation parity must agree on SaveSnapshotResources=0 and dormant error buffer.
	fromScript := BuildRTSParityReportFromScript(result.Script)
	if entry := runtimeParityEntryByID(t, fromScript, "runtime_snapshot_resources"); entry.Status != RuntimeSettingStatusExecuted {
		t.Fatalf("fromScript runtime_snapshot_resources = %+v, want executed", entry)
	}
	for _, entry := range fromScript {
		if entry.ID == "runtime_error_log_buffer" {
			t.Fatalf("fromScript emitted dormant runtime_error_log_buffer: %+v", entry)
		}
	}
}

func TestJavaVuserRuntimeClassificationExcludesWebBoilerplateAndDisabledXboot(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	addJavaZipFile(t, writer, "DP/DP.usr", `[General]
Type=JavaHTTP
ScriptLanguage=JAVA
DefaultCfg=default.cfg
[Actions]
vuser_init=vuser_init.java
Actions=Actions.java
vuser_end=vuser_end.java
[CfgFiles]
Default Profile=default.cfg
[RunLogicFiles]
Default Profile=default.usp
`)
	addJavaZipFile(t, writer, "DP/default.cfg", `[General]
AutomaticTransactions=0
AutomaticTransactionsPerFunc=0
ContinueOnError=0
DefaultRunLogic=default.usp
FailTransOnErrorMsg=0
iter_begins_val=fixed
iter_ends_val=fixed
UseThreads=1
[JavaVM:Options]
use_jdk=search_jdk
jdk_home=
jdk_home_extra_arg_1=
Use_Xboot=0
enable_CL_per_vuser=0
Java_VM_Params=-Dsun.lang.ClassLoader.allowArraySyntax=true
Java_Env_ClassPath=C:\jars\client.jar
Java_Env_ClassPath_UI=C:\jars\client.jar
[WEB]
KeepAlive=1
ConnectTimeout=120
IPVersionPolicy=2
EnableChecks=0
SnapshotOnErrorActive=0
[FILTERS]
ExcludeFiltersInList=
FilterType=0
IncludeFiltersInList=
[ModemSpeed]
EnableModemSpeed=0
EnableCustomModemSpeed=0
`)
	addJavaZipFile(t, writer, "DP/default.usp", `[Profile Actions]
Profile Actions name=vuser_init,Actions,vuser_end
[RunLogicRunRoot]
RunLogicActionOrder="Actions"
RunLogicNumOfIterations="1"
RunLogicObjectKind="Group"
RunLogicPaceType="ASAP"
RunLogicRunMode="Sequential"
[RunLogicRunRoot:Actions]
MercIniTreeFather="RunLogicRunRoot"
Name="Actions"
RunLogicInterpreterType="Java-Interpreter"
RunLogicObjectKind="Action"
`)
	addJavaZipFile(t, writer, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
	addJavaZipFile(t, writer, "DP/Actions.java", "import lrapi.lr;\npublic class Actions {\n  public int action() throws Throwable { lr.start_transaction(\"T1\"); lr.end_transaction(\"T1\", lr.AUTO); return 0; }\n}")
	addJavaZipFile(t, writer, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	result, err := ConvertZip(archive.Bytes(), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	if result.Script.Protocol != "java_vuser" {
		t.Fatalf("protocol = %q, want java_vuser", result.Script.Protocol)
	}
	if !isEmptyHTTPConfig(result.Script.Config.HTTP) || result.Script.Config.BrowserEmulation != nil || !isEmptyWebRuntimeConfig(result.Script.Config.WebRuntime) {
		t.Fatalf("java_vuser script config was polluted with Web HTTP boilerplate: http=%+v browser_emulation=%+v web_runtime=%+v",
			result.Script.Config.HTTP, result.Script.Config.BrowserEmulation, result.Script.Config.WebRuntime)
	}

	preserved := result.Script.Metadata.Import.Preserved
	parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	for _, entry := range parity {
		if entry.Status == RuntimeSettingStatusPartial || entry.Status == RuntimeSettingStatusBlocked {
			t.Fatalf("unexpected %s parity entry on clean java_vuser archive: %+v", entry.Status, entry)
		}
		if entry.Status == RuntimeSettingStatusCompatibilityOnly &&
			entry.ID != "run_logic_block_scheduling" && entry.ID != "run_logic_action_sequence" {
			t.Fatalf("unexpected compatibility_only entry on java_vuser archive: %+v", entry)
		}
	}
	if row := dispositions["default.cfg"]["JavaVM:Options"]["Use_Xboot"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("Use_Xboot=0 = %+v, want non_applicable", row)
	}
	if row := dispositions["default.cfg"]["JavaVM:Options"]["jdk_home_extra_arg_1"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("empty jdk_home_extra_arg_1 = %+v, want non_applicable", row)
	}
	if row := dispositions["default.cfg"]["JavaVM:Options"]["Java_Env_ClassPath_UI"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("Java_Env_ClassPath_UI = %+v, want non_applicable", row)
	}
	if row := dispositions["default.usp"]["RunLogicRunRoot:Actions"]["RunLogicInterpreterType"]; row.Status != RuntimeSettingDispositionNonApplicable {
		t.Fatalf("RunLogicInterpreterType = %+v, want non_applicable", row)
	}
	readiness := BuildRTSMigrationReadiness(parity, DefaultRuntimeSettingMigrationPolicy())
	if readiness.ScorePct < 85 || readiness.ExcludedUnusedCount == 0 {
		t.Fatalf("readiness = %+v, want >= 85%% with excluded unused rows", readiness)
	}

	// Script-derived validation parity on java_vuser must not surface any HTTP compatibility noise.
	fromScript := BuildRTSParityReportFromScript(result.Script)
	for _, entry := range fromScript {
		if webHTTPOnlyParityID(entry.ID) || entry.ID == "java_vm_xbootclasspath" || entry.ID == "runtime_fail_error_message" {
			t.Fatalf("BuildRTSParityReportFromScript(java_vuser) emitted unused entry: %+v", entry)
		}
	}
}

func TestRuntimeClassificationPreservesActiveExtendedLogAndLegacySSLFindings(t *testing.T) {
	files := map[string]string{
		"Web.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
		"default.cfg": `[Log]
LogOptions=LogBrief
AutoLog=1
ParameterSubstitution=1
AdvancedTrace=1
MsgClassData=1
MsgClassParameters=1
[SSL]
SSLVersion=SSL3
[WEB]
SSLVersionKey=2
`,
		"vuser_init.c": "vuser_init() { return 0; }",
		"Action.c": `Action() {
			web_set_sockets_option("SSL_VERSION", "SSL3");
			web_url("home", "URL=https://example.test/", LAST);
			return 0;
		}`,
		"vuser_end.c": "vuser_end() { return 0; }",
	}

	result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	dispositions := result.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	// ParameterSubstitution and AdvancedTrace still feed OnErrorOnly extended options under LogBrief+AutoLog=1.
	for _, activeLogKey := range []string{"ParameterSubstitution", "AdvancedTrace"} {
		if row := dispositions["default.cfg"]["Log"][activeLogKey]; row.Status != RuntimeSettingDispositionMapped || row.SourceState != RuntimeSettingSourceExplicit {
			t.Fatalf("[Log] %s = %+v, want mapped/explicit under LogBrief+AutoLog=1", activeLogKey, row)
		}
	}
	// Legacy VuGen MsgClass* toggles are only consulted under LogExtended.
	for _, dormantKey := range []string{"MsgClassData", "MsgClassParameters"} {
		if row := dispositions["default.cfg"]["Log"][dormantKey]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("[Log] %s = %+v, want non_applicable/unset_or_unused under LogBrief", dormantKey, row)
		}
	}
	// Legacy SSL3 migration fallback is not an exact TLS mapping, so SSLVersionKey must remain reviewable.
	if row := dispositions["default.cfg"]["WEB"]["SSLVersionKey"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("[WEB] SSLVersionKey with legacy SSL3 = %+v, want compatibility_only/explicit", row)
	}
}

func TestRuntimeClassificationRejectsInactivityWhenCaseFoldConflictsOrInvalidSelectorsExist(t *testing.T) {
	files := map[string]string{
		"Conflict.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
		"default.cfg": `[General]
iter_begins_val=fixed
[Iterations]
IterationPace=IterationRandom
iterationpace=IterationASAP
[Log]
LogOptions=LogBrief
AutoLog=bogus
AutoLogBufferSize=64
[WEB]
AnalogMode=1
analogmode=0
`,
		"vuser_init.c": "vuser_init() { return 0; }",
		"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
		"vuser_end.c":  "vuser_end() { return 0; }",
	}

	result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	preserved := result.Script.Metadata.Import.Preserved
	parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	for _, key := range []string{"AnalogMode", "analogmode"} {
		if row, ok := dispositions["default.cfg"]["WEB"][key]; ok && row.Status == RuntimeSettingDispositionNonApplicable {
			t.Fatalf("conflicting [WEB] %s must not be marked non_applicable: %+v", key, row)
		}
	}
	if row := dispositions["default.cfg"]["General"]["iter_begins_val"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
		t.Fatalf("iter_begins_val under conflicting IterationPace = %+v, want compatibility_only", row)
	}
	if row := dispositions["default.cfg"]["Log"]["AutoLogBufferSize"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
		t.Fatalf("AutoLogBufferSize under invalid AutoLog=bogus = %+v, want compatibility_only", row)
	}
	if entry := runtimeParityEntryByID(t, parity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusCompatibilityOnly || entry.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("runtime_error_log_buffer under invalid AutoLog=bogus = %+v, want compatibility_only/explicit", entry)
	}
}

func TestRuntimeClassificationGuardsParentAndFilterConflictsOmittedAutoLogAndConflictingSSLAttributes(t *testing.T) {
	t.Run("exact-case KeepAlive conflict, FILTERS conflict, ThinkTime Options conflict, and cross-section AutoTransactions conflict stay compatibility_only", func(t *testing.T) {
		files := map[string]string{
			"ParentConflict.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg": `[General]
AutomaticTransactions=1
AutomaticTransactions=0
[ThinkTime]
Options=RECORDED
Options=NOTHINK
LimitFlag=1
Limit=30
[FILTERS]
IncludeFiltersInList=https://example.test/*
IncludeFiltersInList=
ExcludeFiltersInList=
FilterType=1
[WEB]
KeepAlive=1
KeepAlive=0
KeepAliveTimeout=60
AutoTransFileLine=1
`,
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}

		result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip failed: %v", err)
		}
		dispositions := result.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

		if row := dispositions["default.cfg"]["WEB"]["KeepAliveTimeout"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.ParityID != "http_idle_timeout" {
			t.Fatalf("[WEB] KeepAliveTimeout under duplicate KeepAlive conflict = %+v, want compatibility_only with parity_id=http_idle_timeout", row)
		}
		if row := dispositions["default.cfg"]["WEB"]["AutoTransFileLine"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("[WEB] AutoTransFileLine under duplicate [General] AutomaticTransactions conflict = %+v, want compatibility_only", row)
		}
		if row := dispositions["default.cfg"]["ThinkTime"]["Limit"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("[ThinkTime] Limit under duplicate Options conflict = %+v, want compatibility_only", row)
		}
		for _, filterKey := range []string{"IncludeFiltersInList", "FilterType"} {
			if row := dispositions["default.cfg"]["FILTERS"][filterKey]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
				t.Fatalf("[FILTERS] %s under IncludeFiltersInList conflict = %+v, want compatibility_only", filterKey, row)
			}
		}
	})

	t.Run("omitted AutoLog keeps AutoLogBufferSize disposition and parity aligned as non_applicable", func(t *testing.T) {
		files := map[string]string{
			"OmittedAutoLog.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg": `[Log]
LogOptions=LogBrief
AutoLogBufferSize=64
`,
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}

		result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip failed: %v", err)
		}
		preserved := result.Script.Metadata.Import.Preserved
		parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

		if row := dispositions["default.cfg"]["Log"]["AutoLogBufferSize"]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("AutoLogBufferSize disposition with omitted AutoLog = %+v, want non_applicable/unset_or_unused", row)
		}
		if entry := runtimeParityEntryByID(t, parity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("runtime_error_log_buffer parity with omitted AutoLog = %+v, want non_applicable/unset_or_unused", entry)
		}
	})

	t.Run("conflicting ssl_version and tls_version attributes do not supersede SSLVersionKey", func(t *testing.T) {
		cfg := dsl.ScriptConfig{
			HTTP: dsl.HTTPConfig{
				TLS: dsl.TLSConfig{MinVersion: "1.2", MaxVersion: "1.2"},
			},
			WebRuntime: dsl.WebRuntimeConfig{
				AdditionalAttributes: map[string]string{
					"web_set_sockets_option.ssl_version": "TLS1.2",
					"web_set_sockets_option.tls_version": "SSL3",
				},
			},
		}
		if scriptHasExactSocketsSSLVersionAttribute(cfg) {
			t.Fatal("expected scriptHasExactSocketsSSLVersionAttribute to reject mixed exact/unmapped SSL/TLS attributes")
		}
		dispositions := map[string]map[string]map[string]RuntimeSettingDisposition{
			"default.cfg": {
				"WEB": {
					"SSLVersionKey": {
						Status:      RuntimeSettingDispositionCompatibilityOnly,
						SourceState: RuntimeSettingSourceExplicit,
						Reason:      "unverified_semantics",
					},
				},
			},
		}
		refineScriptSupersededRuntimeDispositions(dispositions, &dsl.Script{Protocol: "http", Config: cfg}, map[string]string{"default.cfg": "[WEB]\nSSLVersionKey=2\n"})
		if got := dispositions["default.cfg"]["WEB"]["SSLVersionKey"]; got.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("SSLVersionKey superseded despite unmapped tls_version attribute: %+v", got)
		}
	})
}

func TestErrorLogBufferAndProtocolMismatchInvariantsAcrossEdgeCases(t *testing.T) {
	t.Run("AutoLogBufferSize respects OnErrorOnly precedence, LogDisabled, AutoLog conflict reset, and unrelated MsgClassData issue", func(t *testing.T) {
		cases := []struct {
			name            string
			logSection      string
			wantBufferBytes int
			wantDispStatus  RuntimeSettingDispositionStatus
			wantParity      RuntimeSettingStatus
		}{
			{
				name:            "AutoLog duplicate conflict ending in 1 resets ErrorBufferBytes and marks compatibility_only",
				logSection:      "LogOptions=LogExtended\nAutoLog=0\nAutoLog=1\nAutoLogBufferSize=64\n",
				wantBufferBytes: 0,
				wantDispStatus:  RuntimeSettingDispositionCompatibilityOnly,
				wantParity:      RuntimeSettingStatusCompatibilityOnly,
			},
			{
				name:            "LogOptions duplicate conflict resets ErrorBufferBytes and marks compatibility_only",
				logSection:      "LogOptions=LogExtended\nLogOptions=LogDisabled\nAutoLog=1\nAutoLogBufferSize=64\n",
				wantBufferBytes: 0,
				wantDispStatus:  RuntimeSettingDispositionCompatibilityOnly,
				wantParity:      RuntimeSettingStatusCompatibilityOnly,
			},
			{
				name:            "MsgClassData=bogus under LogExtended+AutoLog=1 keeps valid AutoLogBufferSize executed and mapped",
				logSection:      "LogOptions=LogExtended\nAutoLog=1\nAutoLogBufferSize=64\nMsgClassData=bogus\n",
				wantBufferBytes: 65536,
				wantDispStatus:  RuntimeSettingDispositionMapped,
				wantParity:      RuntimeSettingStatusExecuted,
			},
			{
				name:            "OnErrorOnly=1 without AutoLog maps ErrorBufferBytes and keeps executed/mapped",
				logSection:      "LogOptions=LogBrief\nOnErrorOnly=1\nAutoLogBufferSize=64\n",
				wantBufferBytes: 65536,
				wantDispStatus:  RuntimeSettingDispositionMapped,
				wantParity:      RuntimeSettingStatusExecuted,
			},
			{
				name:            "OnErrorOnly=0 without AutoLog keeps ErrorBufferBytes=0 and non_applicable",
				logSection:      "LogOptions=LogBrief\nOnErrorOnly=0\nAutoLogBufferSize=64\n",
				wantBufferBytes: 0,
				wantDispStatus:  RuntimeSettingDispositionNonApplicable,
				wantParity:      RuntimeSettingStatusNonApplicable,
			},
			{
				name:            "contradictory OnErrorOnly=0 and AutoLog=1 is a synonymous conflict keeping ErrorBufferBytes=0 and compatibility_only",
				logSection:      "LogOptions=LogBrief\nOnErrorOnly=0\nAutoLog=1\nAutoLogBufferSize=64\n",
				wantBufferBytes: 0,
				wantDispStatus:  RuntimeSettingDispositionCompatibilityOnly,
				wantParity:      RuntimeSettingStatusCompatibilityOnly,
			},
			{
				name:            "LogOptions=LogDisabled overrides AutoLog=1 and keeps ErrorBufferBytes=0 and non_applicable",
				logSection:      "LogOptions=LogDisabled\nAutoLog=1\nAutoLogBufferSize=64\n",
				wantBufferBytes: 0,
				wantDispStatus:  RuntimeSettingDispositionNonApplicable,
				wantParity:      RuntimeSettingStatusNonApplicable,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				files := map[string]string{
					"LogEdge.usr":  "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
					"default.cfg":  "[Log]\n" + tc.logSection + "[Additional Attributes]\nAutoLogBufferSize=custom\n",
					"vuser_init.c": "vuser_init() { return 0; }",
					"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
					"vuser_end.c":  "vuser_end() { return 0; }",
				}
				result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
				if err != nil {
					t.Fatalf("ConvertZip failed: %v", err)
				}
				if got := result.Script.Config.Log.ErrorBufferBytes; got != tc.wantBufferBytes {
					t.Fatalf("ErrorBufferBytes = %d, want %d", got, tc.wantBufferBytes)
				}
				preserved := result.Script.Metadata.Import.Preserved
				dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
				parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)

				if row := dispositions["default.cfg"]["Log"]["AutoLogBufferSize"]; row.Status != tc.wantDispStatus {
					t.Fatalf("[Log] AutoLogBufferSize disposition = %+v, want %s", row, tc.wantDispStatus)
				}
				// AutoLogBufferSize under [Additional Attributes] must never be hijacked into runtime_error_log_buffer.
				if attrRow := dispositions["default.cfg"]["Additional Attributes"]["AutoLogBufferSize"]; attrRow.ParityID == "runtime_error_log_buffer" {
					t.Fatalf("[Additional Attributes] AutoLogBufferSize hijacked into runtime_error_log_buffer: %+v", attrRow)
				}
				if entry := runtimeParityEntryByID(t, parity, "runtime_error_log_buffer"); entry.Status != tc.wantParity {
					t.Fatalf("runtime_error_log_buffer parity = %+v, want %s", entry, tc.wantParity)
				}
			})
		}
	})

	t.Run("protocol_mismatch sections stay non_applicable even when conflicting keys exist", func(t *testing.T) {
		// HTTP archive with conflicting JavaVM:Options rows.
		httpFiles := map[string]string{
			"HttpWithJavaVM.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg": `[JavaVM:Options]
Use_Xboot=0
UseXbootClasspath=1
Java_Env_ClassPath=/opt/one.jar
Java_Env_ClassPath=/opt/two.jar
Java_Env_ClassPath_UI=/opt/two.jar
[Browser Emulation]
CustomUserAgent=CustomUA/1.0
BrowserType=Chrome
BrowserType=Firefox
AcceptLanguage=en-US
AcceptLanguage=fr-FR
`,
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		httpRes, err := ConvertZip(buildSourceZip(t, httpFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(http) failed: %v", err)
		}
		httpDisp := httpRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		httpParity := httpRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		for k, row := range httpDisp["default.cfg"]["JavaVM:Options"] {
			if row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
				t.Fatalf("http [JavaVM:Options] %s = %+v, want non_applicable/protocol_mismatch", k, row)
			}
		}
		// CustomUserAgent keeps BrowserType dormant on both disposition and parity despite AcceptLanguage conflict.
		if row := httpDisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "superseded_setting" {
			t.Fatalf("[Browser Emulation] BrowserType under CustomUserAgent = %+v, want non_applicable/superseded_setting", row)
		}
		if entry := runtimeParityEntryByID(t, httpParity, "browser_selection"); entry.Status != RuntimeSettingStatusNonApplicable {
			t.Fatalf("browser_selection parity under CustomUserAgent = %+v, want non_applicable", entry)
		}

		// Java Vuser archive with conflicting [WEB] and [FILTERS] boilerplate.
		var archive bytes.Buffer
		writer := zip.NewWriter(&archive)
		addJavaZipFile(t, writer, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n[CfgFiles]\nDefault Profile=default.cfg\n")
		addJavaZipFile(t, writer, "DP/default.cfg", `[WEB]
AnalogMode=1
analogmode=0
KeepAlive=1
KeepAlive=0
KeepAliveTimeout=60
[FILTERS]
IncludeFiltersInList=https://example.test/*
IncludeFiltersInList=
FilterType=1
`)
		addJavaZipFile(t, writer, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
		addJavaZipFile(t, writer, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
		addJavaZipFile(t, writer, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
		if err := writer.Close(); err != nil {
			t.Fatalf("close zip: %v", err)
		}
		javaRes, err := ConvertZip(archive.Bytes(), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(java_vuser) failed: %v", err)
		}
		javaDisp := javaRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, sec := range []string{"WEB", "FILTERS"} {
			for k, row := range javaDisp["default.cfg"][sec] {
				if row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
					t.Fatalf("java_vuser [%s] %s = %+v, want non_applicable/protocol_mismatch", sec, k, row)
				}
			}
		}
	})

	t.Run("mergeJavaVuserApplicableScriptConfig clones slice and nested block/pointer fields independently", func(t *testing.T) {
		redact := true
		src := &dsl.ScriptConfig{
			RunLogic: dsl.RunLogicConfig{
				ActionSequence: []string{"vuser_init", "Actions", "vuser_end"},
				Blocks: []dsl.RunLogicBlock{
					{
						Name: "Run",
						Mode: "sequential",
						Children: []dsl.RunLogicChild{
							{Action: "Actions"},
							{Block: &dsl.RunLogicBlock{Name: "Nested", Mode: "random", Children: []dsl.RunLogicChild{{Action: "Sub"}}}},
						},
					},
				},
			},
			Log: dsl.LogConfig{
				Level:             "extended",
				ExtendedOptions:   []string{"parameter_substitution"},
				RedactRunEvidence: &redact,
			},
		}
		dst := &dsl.ScriptConfig{}
		mergeJavaVuserApplicableScriptConfig(dst, src)
		dst.Log.ExtendedOptions[0] = "mutated"
		*dst.Log.RedactRunEvidence = false
		dst.RunLogic.ActionSequence[0] = "mutated"
		dst.RunLogic.Blocks[0].Name = "mutated"
		dst.RunLogic.Blocks[0].Children[0].Action = "mutated"
		dst.RunLogic.Blocks[0].Children[1].Block.Name = "mutated"
		dst.RunLogic.Blocks[0].Children[1].Block.Children[0].Action = "mutated"
		if src.Log.ExtendedOptions[0] != "parameter_substitution" ||
			!*src.Log.RedactRunEvidence ||
			src.RunLogic.ActionSequence[0] != "vuser_init" ||
			src.RunLogic.Blocks[0].Name != "Run" ||
			src.RunLogic.Blocks[0].Children[0].Action != "Actions" ||
			src.RunLogic.Blocks[0].Children[1].Block.Name != "Nested" ||
			src.RunLogic.Blocks[0].Children[1].Block.Children[0].Action != "Sub" {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig aliased src fields: src=%+v", src)
		}
	})

	t.Run("split [Log]/[Logging] sections, out-of-range or dormant-conflicting AutoLogBufferSize, UseCustomAgent=0+BrowserUserAgent, and UseCustomAgent=bogus stay aligned", func(t *testing.T) {
		// 1. Split [Log] and [Logging] (and reverse split).
		for _, cfg := range []string{
			"[Logging]\nLogOptions=LogBrief\nAutoLog=1\nAutoLogBufferSize=64\n",
			"[Log]\nAutoLogBufferSize=64\n[Logging]\nLogOptions=LogBrief\nAutoLog=1\n",
			"[Log]\nLogOptions=LogBrief\nAutoLog=1\n[Logging]\nAutoLogBufferSize=64\n",
		} {
			files := map[string]string{
				"SplitLog.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
				"default.cfg":  cfg,
				"vuser_init.c": "vuser_init() { return 0; }",
				"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
				"vuser_end.c":  "vuser_end() { return 0; }",
			}
			res, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
			if err != nil {
				t.Fatalf("ConvertZip(split log) failed: %v", err)
			}
			if res.Script.Config.Log.ErrorBufferBytes != 65536 {
				t.Fatalf("cfg=%q ErrorBufferBytes=%d, want 65536", cfg, res.Script.Config.Log.ErrorBufferBytes)
			}
			parity := res.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			if entry := runtimeParityEntryByID(t, parity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusExecuted {
				t.Fatalf("cfg=%q runtime_error_log_buffer parity=%+v, want executed", cfg, entry)
			}
			disp := res.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			foundMapped := false
			for _, sec := range []string{"Log", "Logging"} {
				if row, ok := disp["default.cfg"][sec]["AutoLogBufferSize"]; ok {
					if row.Status != RuntimeSettingDispositionMapped || row.ParityID != "runtime_error_log_buffer" {
						t.Fatalf("cfg=%q [%s] AutoLogBufferSize=%+v, want mapped/runtime_error_log_buffer", cfg, sec, row)
					}
					foundMapped = true
				}
			}
			if !foundMapped {
				t.Fatalf("cfg=%q missing AutoLogBufferSize disposition: %+v", cfg, disp)
			}
		}

		// 2. Out-of-range AutoLogBufferSize=99999 under active AutoLog=1 keeps exact range note on disposition and partial parity.
		outOfRangeFiles := map[string]string{
			"OutRange.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Log]\nLogOptions=LogBrief\nAutoLog=1\nAutoLogBufferSize=99999\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		outRes, err := ConvertZip(buildSourceZip(t, outOfRangeFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(out-of-range) failed: %v", err)
		}
		outDisp := outRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		outParity := outRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if row := outDisp["default.cfg"]["Log"]["AutoLogBufferSize"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || !strings.Contains(row.Note, "1..1024 KiB") {
			t.Fatalf("out-of-range AutoLogBufferSize disposition = %+v, want compatibility_only with 1..1024 KiB note", row)
		}
		if entry := runtimeParityEntryByID(t, outParity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusPartial {
			t.Fatalf("out-of-range runtime_error_log_buffer parity = %+v, want partial", entry)
		}

		// 3. Dormant duplicate AutoLogBufferSize under LogDisabled stays non_applicable on both disposition and parity.
		dormantDupFiles := map[string]string{
			"DormantDup.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":    "[Log]\nLogOptions=LogDisabled\nAutoLog=1\nAutoLogBufferSize=64\nAutoLogBufferSize=128\n",
			"vuser_init.c":   "vuser_init() { return 0; }",
			"Action.c":       `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":    "vuser_end() { return 0; }",
		}
		dormantRes, err := ConvertZip(buildSourceZip(t, dormantDupFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(dormant dup) failed: %v", err)
		}
		dormantDisp := dormantRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		dormantParity := dormantRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if row := dormantDisp["default.cfg"]["Log"]["AutoLogBufferSize"]; row.Status != RuntimeSettingDispositionNonApplicable {
			t.Fatalf("dormant duplicate AutoLogBufferSize disposition = %+v, want non_applicable", row)
		}
		if entry := runtimeParityEntryByID(t, dormantParity, "runtime_error_log_buffer"); entry.Status != RuntimeSettingStatusNonApplicable {
			t.Fatalf("dormant duplicate runtime_error_log_buffer parity = %+v, want non_applicable", entry)
		}

		// 4. UseCustomAgent=0 + BrowserUserAgent + conflicting BrowserType marks both disposition and parity non_applicable.
		recUAFiles := map[string]string{
			"RecUA.usr":    "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Browser Emulation]\nUseCustomAgent=0\nBrowserUserAgent=RecordedUA/1.0\nBrowserType=Chrome\nBrowserType=Firefox\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		recUARes, err := ConvertZip(buildSourceZip(t, recUAFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(recorded UA) failed: %v", err)
		}
		recUADisp := recUARes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		recUAParity := recUARes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if row := recUADisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "superseded_setting" {
			t.Fatalf("BrowserType under UseCustomAgent=0+BrowserUserAgent = %+v, want non_applicable/superseded_setting", row)
		}
		if entry := runtimeParityEntryByID(t, recUAParity, "browser_selection"); entry.Status != RuntimeSettingStatusNonApplicable {
			t.Fatalf("browser_selection parity under UseCustomAgent=0+BrowserUserAgent = %+v, want non_applicable", entry)
		}

		// 5. Invalid UseCustomAgent=bogus suppresses custom UA in ScriptConfig, keeps BrowserType=Chrome mapped/executed, and marks UseCustomAgent/CustomUserAgent reviewable.
		bogusUAFiles := map[string]string{
			"BogusUA.usr":  "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Browser Emulation]\nUseCustomAgent=bogus\nCustomUserAgent=CustomUA/1.0\nBrowserType=Chrome\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		bogusUARes, err := ConvertZip(buildSourceZip(t, bogusUAFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(bogus UseCustomAgent) failed: %v", err)
		}
		if emu := bogusUARes.Script.Config.BrowserEmulation; emu == nil || emu.Mode != "specific" || emu.BrowserType != "chrome" || emu.CustomUserAgent != "" {
			t.Fatalf("BrowserEmulation under UseCustomAgent=bogus = %#v, want specific chrome without CustomUserAgent", emu)
		}
		if bogusUARes.Script.Config.HTTP.UserAgent != "" {
			t.Fatalf("HTTP.UserAgent under UseCustomAgent=bogus = %q, want empty", bogusUARes.Script.Config.HTTP.UserAgent)
		}
		bogusUADisp := bogusUARes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		bogusUAParity := bogusUARes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if row := bogusUADisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionMapped {
			t.Fatalf("BrowserType under UseCustomAgent=bogus = %+v, want mapped", row)
		}
		for _, uaKey := range []string{"UseCustomAgent", "CustomUserAgent"} {
			if row := bogusUADisp["default.cfg"]["Browser Emulation"][uaKey]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
				t.Fatalf("%s under UseCustomAgent=bogus = %+v, want compatibility_only", uaKey, row)
			}
		}
		if entry := runtimeParityEntryByID(t, bogusUAParity, "browser_selection"); entry.Status != RuntimeSettingStatusExecuted {
			t.Fatalf("browser_selection parity under UseCustomAgent=bogus = %+v, want executed", entry)
		}
		if entry := runtimeParityEntryByID(t, bogusUAParity, "request_headers"); entry.Status != RuntimeSettingStatusPartial {
			t.Fatalf("request_headers parity under UseCustomAgent=bogus = %+v, want partial", entry)
		}

		// 6. UseCustomAgent=bogus without BrowserType leaves HTTP.UserAgent and BrowserEmulation mode empty, and preserves BrowserUserAgent conflicts.
		bogusNoBrowserRC := ParseRuntimeCfg("[Browser Emulation]\nUseCustomAgent=bogus\nCustomUserAgent=CustomUA/1.0\nBrowserUserAgent=Rec1\nBrowserUserAgent=Rec2\n")
		if emu := bogusNoBrowserRC.ToBrowserEmulationConfig(); emu != nil && emu.Mode != "" {
			t.Fatalf("ToBrowserEmulationConfig under UseCustomAgent=bogus without BrowserType = %#v, want empty mode", emu)
		}
		if httpCfg := bogusNoBrowserRC.ToHTTPConfig(); httpCfg.UserAgent != "" {
			t.Fatalf("ToHTTPConfig.UserAgent under UseCustomAgent=bogus = %q, want empty", httpCfg.UserAgent)
		}
		sawUserAgentConflict := false
		for _, issue := range bogusNoBrowserRC.RuntimeIssues {
			if issue.ID == "request_headers" && strings.Contains(issue.Notes, "Rec1") && strings.Contains(issue.Notes, "Rec2") {
				sawUserAgentConflict = true
			}
		}
		if !sawUserAgentConflict {
			t.Fatalf("expected BrowserUserAgent conflict preserved under UseCustomAgent=bogus, got issues=%+v", bogusNoBrowserRC.RuntimeIssues)
		}

		// 7. Combined UA/UseCustomAgent conflict + BrowserType conflict in either line order never suppresses browser_selection conflict.
		for _, combinedCfg := range []string{
			"[Browser Emulation]\nUseCustomAgent=0\nBrowserUserAgent=Rec1\nUserAgent=Rec2\nBrowserType=Chrome\nBrowserType=Firefox\n",
			"[Browser Emulation]\nBrowserType=Chrome\nBrowserType=Firefox\nUseCustomAgent=0\nBrowserUserAgent=Rec1\nUserAgent=Rec2\n",
			"[Browser Emulation]\nUseCustomAgent=0\nUseCustomAgent=1\nCustomUserAgent=CustomUA/1.0\nBrowserType=Chrome\nBrowserType=Firefox\n",
			"[Browser Emulation]\nBrowserType=Chrome\nBrowserType=Firefox\nUseCustomAgent=0\nUseCustomAgent=1\nCustomUserAgent=CustomUA/1.0\n",
		} {
			combFiles := map[string]string{
				"Comb.usr":     "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
				"default.cfg":  combinedCfg,
				"vuser_init.c": "vuser_init() { return 0; }",
				"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
				"vuser_end.c":  "vuser_end() { return 0; }",
			}
			combRes, err := ConvertZip(buildSourceZip(t, combFiles), ConvertOptions{})
			if err != nil {
				t.Fatalf("ConvertZip(combined UA+BrowserType conflict) failed: %v", err)
			}
			if emu := combRes.Script.Config.BrowserEmulation; emu != nil && emu.Mode != "" {
				t.Fatalf("cfg=%q BrowserEmulation=%#v, want unset mode on combined conflict", combinedCfg, emu)
			}
			combParity := combRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			if entry := runtimeParityEntryByID(t, combParity, "browser_selection"); entry.Status != RuntimeSettingStatusPartial {
				t.Fatalf("cfg=%q browser_selection parity=%+v, want partial", combinedCfg, entry)
			}
			if entry := runtimeParityEntryByID(t, combParity, "request_headers"); entry.Status != RuntimeSettingStatusPartial {
				t.Fatalf("cfg=%q request_headers parity=%+v, want partial", combinedCfg, entry)
			}
		}

		// 8. Direct refineRuntimeSettingDispositions(..., nil, ...) honors LogDisabled and invalid LogOptions/Level.
		for _, tc := range []struct {
			cfg      string
			wantStat RuntimeSettingDispositionStatus
		}{
			{"[Log]\nLogOptions=bogus\nAutoLogBufferSize=64\n", RuntimeSettingDispositionCompatibilityOnly},
			{"[Log]\nLevel=bogus\nAutoLog=1\nAutoLogBufferSize=64\n", RuntimeSettingDispositionCompatibilityOnly},
			{"[Log]\nLogOptions=LogDisabled\nAutoLog=1\nAutoLogBufferSize=64\n", RuntimeSettingDispositionNonApplicable},
			{"[Log]\nLevel=disabled\nAutoLog=1\nAutoLogBufferSize=64\n", RuntimeSettingDispositionNonApplicable},
		} {
			nilRCFiles := map[string]string{"default.cfg": tc.cfg}
			rows := classifyRuntimeSelectedSections(collectRuntimeSections(nilRCFiles), "http")
			refineRuntimeSettingDispositions(rows, nil, nilRCFiles, "http", nil)
			if got := rows["default.cfg"]["Log"]["AutoLogBufferSize"]; got.Status != tc.wantStat {
				t.Fatalf("rc==nil cfg=%q AutoLogBufferSize=%+v, want %s", tc.cfg, got, tc.wantStat)
			}
		}

		// 9. Unrelated-section UserAgent conflicts ([Additional Attributes] or [HTTP]) do not un-suppress dormant BrowserType conflicts under authoritative CustomUserAgent.
		for _, unrelatedSection := range []string{"Additional Attributes", "HTTP"} {
			unrelatedFiles := map[string]string{
				"UnrelUA.usr":  "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
				"default.cfg":  "[Browser Emulation]\nUseCustomAgent=1\nCustomUserAgent=MyCustomUA\nBrowserType=Chrome\nBrowserType=Firefox\n[" + unrelatedSection + "]\nUserAgent=Foo\nUserAgent=Bar\n",
				"vuser_init.c": "vuser_init() { return 0; }",
				"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
				"vuser_end.c":  "vuser_end() { return 0; }",
			}
			unrelatedRes, err := ConvertZip(buildSourceZip(t, unrelatedFiles), ConvertOptions{})
			if err != nil {
				t.Fatalf("ConvertZip(unrelated %s UserAgent conflict) failed: %v", unrelatedSection, err)
			}
			if emu := unrelatedRes.Script.Config.BrowserEmulation; emu == nil || emu.Mode != "custom" || emu.CustomUserAgent != "MyCustomUA" {
				t.Fatalf("section=%s BrowserEmulation=%#v, want custom MyCustomUA", unrelatedSection, emu)
			}
			unrelDisp := unrelatedRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			unrelParity := unrelatedRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			if row := unrelDisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "superseded_setting" {
				t.Fatalf("section=%s BrowserType disposition=%+v, want non_applicable/superseded_setting", unrelatedSection, row)
			}
			if entry := runtimeParityEntryByID(t, unrelParity, "browser_selection"); entry.Status != RuntimeSettingStatusNonApplicable {
				t.Fatalf("section=%s browser_selection parity=%+v, want non_applicable", unrelatedSection, entry)
			}
		}

		// 10. Unrecognized Level=bogus does not mark MsgClass* dormant.
		bogusLevelFiles := map[string]string{
			"BogusLog.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Log]\nLevel=bogus\nMsgClassData=1\nMsgClassParameters=1\nMsgClassFull=1\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		bogusLevelRes, err := ConvertZip(buildSourceZip(t, bogusLevelFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(Level=bogus MsgClass*) failed: %v", err)
		}
		bogusLevelDisp := bogusLevelRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, msgKey := range []string{"MsgClassData", "MsgClassParameters", "MsgClassFull"} {
			if row := bogusLevelDisp["default.cfg"]["Log"][msgKey]; row.Status == RuntimeSettingDispositionNonApplicable {
				t.Fatalf("[Log] %s under Level=bogus marked non_applicable: %+v", msgKey, row)
			}
		}

		// 11. Blank CustomUserAgent= neither masks conflicting BrowserUserAgent rows nor creates a false conflict against a single BrowserUserAgent, while non-blank + blank CustomUserAgent still conflicts.
		blankCustomConflictFiles := map[string]string{
			"BlankCustomConflict.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":             "[Browser Emulation]\nUseCustomAgent=1\nCustomUserAgent=\nBrowserUserAgent=Rec1\nBrowserUserAgent=Rec2\nBrowserType=Chrome\nBrowserType=Firefox\n",
			"vuser_init.c":            "vuser_init() { return 0; }",
			"Action.c":                `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":             "vuser_end() { return 0; }",
		}
		blankCustomConflictRes, err := ConvertZip(buildSourceZip(t, blankCustomConflictFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(blank CustomUserAgent + BrowserUserAgent conflict) failed: %v", err)
		}
		if emu := blankCustomConflictRes.Script.Config.BrowserEmulation; emu != nil && emu.Mode != "" {
			t.Fatalf("BrowserEmulation under blank CustomUserAgent + conflicting BrowserUserAgent/BrowserType = %#v, want empty mode", emu)
		}
		blankConflictParity := blankCustomConflictRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if entry := runtimeParityEntryByID(t, blankConflictParity, "request_headers"); entry.Status != RuntimeSettingStatusPartial {
			t.Fatalf("request_headers under blank CustomUserAgent + BrowserUserAgent conflict = %+v, want partial", entry)
		}
		if entry := runtimeParityEntryByID(t, blankConflictParity, "browser_selection"); entry.Status != RuntimeSettingStatusPartial {
			t.Fatalf("browser_selection under blank CustomUserAgent + BrowserUserAgent conflict = %+v, want partial", entry)
		}

		blankCustomSingleFiles := map[string]string{
			"BlankCustomSingle.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":           "[Browser Emulation]\nUseCustomAgent=1\nCustomUserAgent=\nBrowserUserAgent=Rec1\n",
			"vuser_init.c":          "vuser_init() { return 0; }",
			"Action.c":              `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":           "vuser_end() { return 0; }",
		}
		blankCustomSingleRes, err := ConvertZip(buildSourceZip(t, blankCustomSingleFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(blank CustomUserAgent + single BrowserUserAgent) failed: %v", err)
		}
		if emu := blankCustomSingleRes.Script.Config.BrowserEmulation; emu == nil || emu.Mode != "custom" || emu.CustomUserAgent != "Rec1" {
			t.Fatalf("BrowserEmulation under blank CustomUserAgent + single BrowserUserAgent = %#v, want custom Rec1", emu)
		}
		blankSingleParity := blankCustomSingleRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if entry := runtimeParityEntryByID(t, blankSingleParity, "request_headers"); entry.Status != RuntimeSettingStatusExecuted {
			t.Fatalf("request_headers under blank CustomUserAgent + single BrowserUserAgent = %+v, want executed", entry)
		}

		mixedCustomRC := ParseRuntimeCfg("[Browser Emulation]\nUseCustomAgent=1\nCustomUserAgent=MyCustom\nCustomUserAgent=\nBrowserUserAgent=Rec1\n")
		if mixedCustomRC.UserAgent != "" {
			t.Fatalf("UserAgent under conflicting CustomUserAgent=MyCustom vs blank = %q, want empty", mixedCustomRC.UserAgent)
		}

		// 12. Blank BrowserUserAgent= does not wipe non-blank UserAgent under UseCustomAgent=0 or UseCustomAgent=1, while BrowserUserAgent=Rec1 vs blank BrowserUserAgent= still conflicts.
		for _, blankBrowserUACfg := range []string{
			"[Browser Emulation]\nUseCustomAgent=0\nUserAgent=Rec1\nBrowserUserAgent=\n",
			"[Browser Emulation]\nUseCustomAgent=1\nCustomUserAgent=\nUserAgent=Rec1\nBrowserUserAgent=\nBrowserType=Chrome\nBrowserType=Firefox\n",
		} {
			rc := ParseRuntimeCfg(blankBrowserUACfg)
			if rc.UserAgent != "Rec1" {
				t.Fatalf("cfg=%q UserAgent=%q, want Rec1", blankBrowserUACfg, rc.UserAgent)
			}
			for _, issue := range rc.RuntimeIssues {
				if issue.ID == "request_headers" || issue.ID == "browser_selection" {
					t.Fatalf("cfg=%q unexpected conflict issue: %+v", blankBrowserUACfg, issue)
				}
			}
		}
		mixedBrowserUARC := ParseRuntimeCfg("[Browser Emulation]\nUseCustomAgent=0\nBrowserUserAgent=Rec1\nBrowserUserAgent=\n")
		if mixedBrowserUARC.UserAgent != "" {
			t.Fatalf("UserAgent under conflicting BrowserUserAgent=Rec1 vs blank = %q, want empty", mixedBrowserUARC.UserAgent)
		}
		foundMixedBrowserUAIssue := false
		for _, issue := range mixedBrowserUARC.RuntimeIssues {
			if issue.ID == "request_headers" && strings.Contains(issue.Notes, "Rec1") {
				foundMixedBrowserUAIssue = true
				break
			}
		}
		if !foundMixedBrowserUAIssue {
			t.Fatalf("expected request_headers conflict issue naming Rec1, got %+v", mixedBrowserUARC.RuntimeIssues)
		}
		ambiguousToggleBlankCustomRC := ParseRuntimeCfg("[Browser Emulation]\nUseCustomAgent=0\nUseCustomAgent=1\nCustomUserAgent=\nBrowserUserAgent=Rec1\n")
		if ambiguousToggleBlankCustomRC.UserAgent != "" {
			t.Fatalf("UserAgent under ambiguous UseCustomAgent toggle with blank CustomUserAgent = %q, want empty", ambiguousToggleBlankCustomRC.UserAgent)
		}

		// 13. Non-canonical first-occurrence log_level conflict (log_level before logoptions) prevents MsgClass* dormancy even without pre-populated logging issues.
		nonCanonicalLogFiles := map[string]string{
			"default.cfg": "[Log]\nlog_level=extended\nlogoptions=LogDisabled\nMsgClassData=1\n",
		}
		nonCanonicalRows := classifyRuntimeSelectedSections(collectRuntimeSections(nonCanonicalLogFiles), "http")
		refineRuntimeSettingDispositions(nonCanonicalRows, &RuntimeConfig{LogLevel: "standard"}, nonCanonicalLogFiles, "http", nil)
		if got := nonCanonicalRows["default.cfg"]["Log"]["MsgClassData"]; got.Status == RuntimeSettingDispositionNonApplicable {
			t.Fatalf("MsgClassData marked non_applicable despite log_level vs logoptions conflict: %+v", got)
		}

		// 14. Conflicting dormant MsgClass* rows under unambiguous LogBrief or LogDisabled stay non_applicable (unused_mode_value), never mapped.
		for _, nonExtendedOpt := range []string{"LogBrief", "LogDisabled"} {
			dormantMsgFiles := map[string]string{
				"DormantMsg.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
				"default.cfg":    "[Log]\nLogOptions=" + nonExtendedOpt + "\nMsgClassData=1\nmsgclassdata=0\n",
				"vuser_init.c":   "vuser_init() { return 0; }",
				"Action.c":       `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
				"vuser_end.c":    "vuser_end() { return 0; }",
			}
			dormantMsgRes, err := ConvertZip(buildSourceZip(t, dormantMsgFiles), ConvertOptions{})
			if err != nil {
				t.Fatalf("ConvertZip(%s conflicting dormant MsgClassData) failed: %v", nonExtendedOpt, err)
			}
			dormantMsgDisp := dormantMsgRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			for k, row := range dormantMsgDisp["default.cfg"]["Log"] {
				if strings.EqualFold(k, "MsgClassData") && (row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "unused_mode_value") {
					t.Fatalf("opt=%s [Log] %s = %+v, want non_applicable/unused_mode_value", nonExtendedOpt, k, row)
				}
			}
		}

		// 15. Recorded-only [WEB] ScreenWidth/ScreenHeight on HTTP leaves Config.Browser clean with nil unset pointers, and singular readiness summary inflects nouns.
		screenOnlyFiles := map[string]string{
			"ScreenOnly.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":    "[WEB]\nScreenWidth=1920\nScreenHeight=1080\n",
			"vuser_init.c":   "vuser_init() { return 0; }",
			"Action.c":       `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":    "vuser_end() { return 0; }",
		}
		screenOnlyRes, err := ConvertZip(buildSourceZip(t, screenOnlyFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(HTTP ScreenWidth/ScreenHeight) failed: %v", err)
		}
		if b := screenOnlyRes.Script.Config.Browser; b.Viewport.Width != 0 || b.Viewport.Height != 0 ||
			b.TouchMode != nil || b.ClientMetrics != nil || b.CacheEnabled != nil ||
			b.CacheContentURLs != nil || b.CheckNewerVersions != nil || b.NewUserPerIter != nil {
			t.Fatalf("HTTP ScreenWidth/ScreenHeight leaked Browser config fields: %+v", b)
		}
		singularReadiness := BuildRTSMigrationReadiness([]RuntimeSettingParityEntry{
			{ID: "http_transport", Area: "HTTP", Concept: "Transport", Status: RuntimeSettingStatusExecuted},
			{ID: "browser_device_emulation", Area: "Browser Emulation", Concept: "Viewport", Status: RuntimeSettingStatusNonApplicable},
		}, DefaultRuntimeSettingMigrationPolicy())
		if singularReadiness == nil || !strings.Contains(singularReadiness.Summary, "1 active setting (1 unused/not-set source entry excluded).") {
			t.Fatalf("singular readiness summary = %+v", singularReadiness)
		}

		// 16. Caller-supplied opts.RuntimeSettings.Browser.Viewport is never erased by recorded [WEB] ScreenWidth/ScreenHeight on HTTP archives.
		callerViewportRes, err := ConvertZip(buildSourceZip(t, screenOnlyFiles), ConvertOptions{
			RuntimeSettings: &dsl.ScriptConfig{
				Browser: dsl.BrowserConfig{
					Viewport: dsl.BrowserViewport{Width: 1440, Height: 900},
				},
			},
		})
		if err != nil {
			t.Fatalf("ConvertZip(caller Viewport override) failed: %v", err)
		}
		if got := callerViewportRes.Script.Config.Browser.Viewport; got.Width != 1440 || got.Height != 900 {
			t.Fatalf("caller opts.RuntimeSettings.Browser.Viewport = %+v, want {1440 900}", got)
		}

		// 17. Unrelated logging issue (AutoLog=bogus) does not block MsgClass* dormancy under unambiguous LogBrief.
		unrelatedLogIssueFiles := map[string]string{
			"UnrelLog.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"default.cfg":  "[Log]\nLogOptions=LogBrief\nAutoLog=bogus\nMsgClassData=1\nmsgclassdata=0\n",
			"vuser_init.c": "vuser_init() { return 0; }",
			"Action.c":     `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
			"vuser_end.c":  "vuser_end() { return 0; }",
		}
		unrelatedLogRes, err := ConvertZip(buildSourceZip(t, unrelatedLogIssueFiles), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(LogBrief + AutoLog=bogus + MsgClassData) failed: %v", err)
		}
		unrelatedLogDisp := unrelatedLogRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for k, row := range unrelatedLogDisp["default.cfg"]["Log"] {
			if strings.EqualFold(k, "MsgClassData") && (row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "unused_mode_value") {
				t.Fatalf("[Log] %s under LogBrief+AutoLog=bogus = %+v, want non_applicable/unused_mode_value", k, row)
			}
		}

		// 18. cloneBrowserConfig deep-copies all BrowserConfig pointers, geolocation, certificates, and session structs.
		capDoc := true
		capInt := false
		trace := true
		ept := true
		lat := 37.77
		lon := -122.41
		acc := 10.0
		srcBrowser := &dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{
				CaptureDocumentMetrics: &capDoc,
				CaptureInteractions:    &capInt,
				Traceparent:            &trace,
				EPTCalibration:         &ept,
				Geolocation:            dsl.BrowserGeolocation{Latitude: &lat, Longitude: &lon, Accuracy: &acc},
				ClientCertificates:     []dsl.BrowserClientCertificate{{Origin: "https://example.test"}},
				Session: &dsl.BrowserSessionConfig{
					Strategy:   dsl.BrowserSessionStorageStatePool,
					Identities: []dsl.BrowserIdentity{{Username: "user1"}},
					JWT:        &dsl.BrowserSessionJWT{LoginURL: "https://login.salesforce.com", ClientID: "cid", PrivateKey: "{{secret.pk}}"},
				},
			},
		}
		dstBrowser := &dsl.ScriptConfig{}
		mergeScriptConfig(dstBrowser, srcBrowser)
		*dstBrowser.Browser.CaptureDocumentMetrics = false
		*dstBrowser.Browser.CaptureInteractions = true
		*dstBrowser.Browser.Traceparent = false
		*dstBrowser.Browser.EPTCalibration = false
		*dstBrowser.Browser.Geolocation.Latitude = 0
		dstBrowser.Browser.ClientCertificates[0].Origin = "https://mutated.test"
		dstBrowser.Browser.Session.Identities[0].Username = "mutated"
		dstBrowser.Browser.Session.JWT.ClientID = "mutated-cid"
		if !*srcBrowser.Browser.CaptureDocumentMetrics ||
			*srcBrowser.Browser.CaptureInteractions ||
			!*srcBrowser.Browser.Traceparent ||
			!*srcBrowser.Browser.EPTCalibration ||
			*srcBrowser.Browser.Geolocation.Latitude != 37.77 ||
			srcBrowser.Browser.ClientCertificates[0].Origin != "https://example.test" ||
			srcBrowser.Browser.Session.Identities[0].Username != "user1" ||
			srcBrowser.Browser.Session.JWT.ClientID != "cid" {
			t.Fatalf("mergeScriptConfig aliased BrowserConfig pointers/slices: %+v", srcBrowser.Browser)
		}
		spareCerts := make([]dsl.BrowserClientCertificate, 0, 2)
		spareIdents := make([]dsl.BrowserIdentity, 0, 2)
		spareBrowserSrc := &dsl.ScriptConfig{
			Browser: dsl.BrowserConfig{
				Engine:             "chromium",
				ClientCertificates: spareCerts,
				Session:            &dsl.BrowserSessionConfig{Strategy: dsl.BrowserSessionStorageStatePool, Identities: spareIdents},
			},
		}
		spareBrowserDst := &dsl.ScriptConfig{}
		mergeScriptConfig(spareBrowserDst, spareBrowserSrc)
		_ = append(spareBrowserDst.Browser.ClientCertificates, dsl.BrowserClientCertificate{Origin: "https://mutated.test"})
		_ = append(spareBrowserDst.Browser.Session.Identities, dsl.BrowserIdentity{Username: "mutated"})
		if spareCerts[:1][0].Origin != "" || spareIdents[:1][0].Username != "" {
			t.Fatalf("mergeScriptConfig aliased spare-capacity empty BrowserConfig slices")
		}

		// 19. Conflicting UseCustomAgent declarations (0/1 or bogus/1) mark UseCustomAgent and CustomUserAgent dispositions compatibility_only.
		for _, conflictToggleCfg := range []string{
			"[Browser Emulation]\nUseCustomAgent=0\nUseCustomAgent=1\nCustomUserAgent=CustomUA/1.0\n",
			"[Browser Emulation]\nUseCustomAgent=bogus\nUseCustomAgent=1\nCustomUserAgent=CustomUA/1.0\n",
		} {
			toggleFiles := map[string]string{
				"ToggleConflict.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
				"default.cfg":        conflictToggleCfg,
				"vuser_init.c":       "vuser_init() { return 0; }",
				"Action.c":           `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
				"vuser_end.c":        "vuser_end() { return 0; }",
			}
			toggleRes, err := ConvertZip(buildSourceZip(t, toggleFiles), ConvertOptions{})
			if err != nil {
				t.Fatalf("ConvertZip(%q) failed: %v", conflictToggleCfg, err)
			}
			toggleDisp := toggleRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			for _, uaKey := range []string{"UseCustomAgent", "CustomUserAgent"} {
				if row := toggleDisp["default.cfg"]["Browser Emulation"][uaKey]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
					t.Fatalf("cfg=%q [Browser Emulation] %s = %+v, want compatibility_only", conflictToggleCfg, uaKey, row)
				}
			}
		}

		// 20. Browser protocol import-time attachSourceMetadata / applyRuntimeSemanticStatusesForProtocol matches BuildRTSParityReportFromScript for SimulateCache=0 and CacheEnabled=0.
		browserSimCacheOffFiles := map[string]string{
			"default.cfg": "[Browser Emulation]\nSimulateCache=0\nCacheContentURLs=0\nCheckNewerVersions=1\n[WEB]\nDeleteCacheUnreferencedIterations=5\n",
		}
		browserSimCacheRC := ParseRuntimeCfg(browserSimCacheOffFiles["default.cfg"])
		browserSimCacheRC.RuntimeFiles = []string{"default.cfg"}
		browserSimCacheScript := &dsl.Script{Protocol: "browser", Config: *browserSimCacheRC.ToScriptConfig()}
		attachSourceMetadata(browserSimCacheScript, nil, "", nil, nil, browserSimCacheOffFiles, "default.cfg", browserSimCacheRC, nil, nil, nil)
		browserSimCacheParity := browserSimCacheScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		browserSimCacheDisp := browserSimCacheScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, activeID := range []string{"browser_cache_content_urls", "browser_check_newer_versions"} {
			if entry := runtimeParityEntryByID(t, browserSimCacheParity, activeID); entry.Status != RuntimeSettingStatusExecuted {
				t.Fatalf("browser import SimulateCache=0 %s = %+v, want executed", activeID, entry)
			}
		}
		if entry := runtimeParityEntryByID(t, browserSimCacheParity, "http_cache_eviction"); entry.Status != RuntimeSettingStatusCompatibilityOnly {
			t.Fatalf("browser import SimulateCache=0 http_cache_eviction = %+v, want compatibility_only", entry)
		}
		if row := browserSimCacheDisp["default.cfg"]["WEB"]["DeleteCacheUnreferencedIterations"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || strings.Contains(row.Note, "dormant") {
			t.Fatalf("browser import DeleteCacheUnreferencedIterations disposition = %+v, want compatibility_only without HTTP dormancy note", row)
		}

		browserCacheOffFiles := map[string]string{
			"default.cfg": "[Browser Emulation]\nCacheEnabled=0\nCacheContentURLs=0\nCheckNewerVersions=1\n",
		}
		browserCacheOffRC := ParseRuntimeCfg(browserCacheOffFiles["default.cfg"])
		browserCacheOffRC.RuntimeFiles = []string{"default.cfg"}
		browserCacheOffScript := &dsl.Script{Protocol: "browser", Config: *browserCacheOffRC.ToScriptConfig()}
		attachSourceMetadata(browserCacheOffScript, nil, "", nil, nil, browserCacheOffFiles, "default.cfg", browserCacheOffRC, nil, nil, nil)
		browserCacheOffParity := browserCacheOffScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if entry := runtimeParityEntryByID(t, browserCacheOffParity, "browser_cache_content_urls"); entry.Status != RuntimeSettingStatusNonApplicable {
			t.Fatalf("browser import CacheEnabled=0 browser_cache_content_urls = %+v, want non_applicable", entry)
		}
		if entry := runtimeParityEntryByID(t, browserCacheOffParity, "browser_check_newer_versions"); entry.Status != RuntimeSettingStatusExecuted {
			t.Fatalf("browser import CacheEnabled=0 browser_check_newer_versions = %+v, want executed", entry)
		}

		// 21. Caller-supplied opts.RuntimeSettings on java_vuser preserves MaxRetries, RetryDelayMs, RetryBackoff, FailTransactionOnErrorMessage=false, and Log.MaxResponseBytes, and mergeJavaVuserApplicableScriptConfig merges Log field-by-field.
		var javaOverrideZip bytes.Buffer
		jzw := zip.NewWriter(&javaOverrideZip)
		addJavaZipFile(t, jzw, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n")
		addJavaZipFile(t, jzw, "DP/default.cfg", "[Log]\nLogOptions=LogBrief\n")
		addJavaZipFile(t, jzw, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
		addJavaZipFile(t, jzw, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
		addJavaZipFile(t, jzw, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
		if err := jzw.Close(); err != nil {
			t.Fatalf("close java zip: %v", err)
		}
		failOnErrFalse := false
		javaOverrideRes, err := ConvertZip(javaOverrideZip.Bytes(), ConvertOptions{
			RuntimeSettings: &dsl.ScriptConfig{
				Log: dsl.LogConfig{MaxResponseBytes: 4096},
				ErrorHandling: dsl.ErrorHandlingConfig{
					FailTransactionOnErrorMessage: &failOnErrFalse,
					MaxRetries:                    3,
					RetryDelayMs:                  250,
					RetryBackoff:                  "exponential",
				},
			},
		})
		if err != nil {
			t.Fatalf("ConvertZip(java_vuser caller RuntimeSettings) failed: %v", err)
		}
		if javaOverrideRes.Script.Config.Log.MaxResponseBytes != 4096 ||
			javaOverrideRes.Script.Config.ErrorHandling.FailTransactionOnErrorMessage == nil ||
			*javaOverrideRes.Script.Config.ErrorHandling.FailTransactionOnErrorMessage ||
			javaOverrideRes.Script.Config.ErrorHandling.MaxRetries != 3 ||
			javaOverrideRes.Script.Config.ErrorHandling.RetryDelayMs != 250 ||
			javaOverrideRes.Script.Config.ErrorHandling.RetryBackoff != "exponential" {
			t.Fatalf("java_vuser caller RuntimeSettings dropped fields: log=%+v err=%+v", javaOverrideRes.Script.Config.Log, javaOverrideRes.Script.Config.ErrorHandling)
		}
		redactTrue := true
		failTrue, failFalse := true, false
		partialJavaDst := &dsl.ScriptConfig{
			Log:           dsl.LogConfig{Level: "extended", MaxResponseBytes: 2048},
			ErrorHandling: dsl.ErrorHandlingConfig{FailTransactionOnErrorMessage: &failTrue},
		}
		mergeJavaVuserApplicableScriptConfig(partialJavaDst, &dsl.ScriptConfig{
			Log:           dsl.LogConfig{RedactRunEvidence: &redactTrue},
			ErrorHandling: dsl.ErrorHandlingConfig{FailTransactionOnErrorMessage: &failFalse},
		})
		if partialJavaDst.Log.Level != "extended" || partialJavaDst.Log.MaxResponseBytes != 2048 || partialJavaDst.Log.RedactRunEvidence == nil || !*partialJavaDst.Log.RedactRunEvidence {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig clobbered existing dst.Log fields: %+v", partialJavaDst.Log)
		}
		if partialJavaDst.ErrorHandling.FailTransactionOnErrorMessage == nil || *partialJavaDst.ErrorHandling.FailTransactionOnErrorMessage {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig failed to apply explicit false override over dst=true: %+v", partialJavaDst.ErrorHandling)
		}
		nilFailJavaDst := &dsl.ScriptConfig{}
		mergeJavaVuserApplicableScriptConfig(nilFailJavaDst, &dsl.ScriptConfig{
			ErrorHandling: dsl.ErrorHandlingConfig{FailTransactionOnErrorMessage: &failFalse},
		})
		if nilFailJavaDst.ErrorHandling.FailTransactionOnErrorMessage != nil {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig copied boilerplate false onto nil dst: %+v", nilFailJavaDst.ErrorHandling)
		}
		mergeJavaVuserApplicableScriptConfig(nilFailJavaDst, &dsl.ScriptConfig{
			ErrorHandling: dsl.ErrorHandlingConfig{FailTransactionOnErrorMessage: &failTrue},
		})
		if nilFailJavaDst.ErrorHandling.FailTransactionOnErrorMessage == nil || !*nilFailJavaDst.ErrorHandling.FailTransactionOnErrorMessage {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig failed to apply true over nil dst: %+v", nilFailJavaDst.ErrorHandling)
		}
		mergeJavaVuserApplicableScriptConfig(partialJavaDst, &dsl.ScriptConfig{
			ErrorHandling: dsl.ErrorHandlingConfig{FailTransactionOnErrorMessage: &failTrue},
		})
		if partialJavaDst.ErrorHandling.FailTransactionOnErrorMessage == nil || !*partialJavaDst.ErrorHandling.FailTransactionOnErrorMessage {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig failed to apply true over dst=false: %+v", partialJavaDst.ErrorHandling)
		}
		var javaBoilerplateFailZip bytes.Buffer
		jbfzw := zip.NewWriter(&javaBoilerplateFailZip)
		addJavaZipFile(t, jbfzw, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n")
		addJavaZipFile(t, jbfzw, "DP/default.cfg", "[General]\nFailTransOnErrorMsg=0\n")
		addJavaZipFile(t, jbfzw, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
		addJavaZipFile(t, jbfzw, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
		addJavaZipFile(t, jbfzw, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
		if err := jbfzw.Close(); err != nil {
			t.Fatalf("close javaBoilerplateFailZip: %v", err)
		}
		javaBoilerplateFailRes, err := ConvertZip(javaBoilerplateFailZip.Bytes(), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(java_vuser FailTransOnErrorMsg=0) failed: %v", err)
		}
		if javaBoilerplateFailRes.Script.Config.ErrorHandling.FailTransactionOnErrorMessage != nil {
			t.Fatalf("ConvertZip(java_vuser FailTransOnErrorMsg=0) populated FailTransactionOnErrorMessage: %+v", javaBoilerplateFailRes.Script.Config.ErrorHandling)
		}

		// 22. mergeScriptConfig and mergeJavaVuserApplicableScriptConfig preserve lone RetryOn/HonorRetryAfter/RetryAfterMaxMs fields and clone RetryOn without aliasing.
		for _, loneCase := range []struct {
			name  string
			input dsl.ErrorHandlingConfig
			check func(dsl.ErrorHandlingConfig) bool
		}{
			{
				name:  "RetryOn alone",
				input: dsl.ErrorHandlingConfig{RetryOn: []string{"429"}},
				check: func(c dsl.ErrorHandlingConfig) bool { return len(c.RetryOn) == 1 && c.RetryOn[0] == "429" },
			},
			{
				name:  "HonorRetryAfter alone",
				input: dsl.ErrorHandlingConfig{HonorRetryAfter: true},
				check: func(c dsl.ErrorHandlingConfig) bool { return c.HonorRetryAfter },
			},
			{
				name:  "RetryAfterMaxMs alone",
				input: dsl.ErrorHandlingConfig{RetryAfterMaxMs: 5000},
				check: func(c dsl.ErrorHandlingConfig) bool { return c.RetryAfterMaxMs == 5000 },
			},
		} {
			dst := &dsl.ScriptConfig{}
			mergeScriptConfig(dst, &dsl.ScriptConfig{ErrorHandling: loneCase.input})
			if !loneCase.check(dst.ErrorHandling) {
				t.Fatalf("mergeScriptConfig(%s) dropped field: %+v", loneCase.name, dst.ErrorHandling)
			}
		}
		emptyRetryDst := &dsl.ScriptConfig{}
		mergeScriptConfig(emptyRetryDst, &dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{RetryOn: []string{}}})
		if emptyRetryDst.ErrorHandling.RetryOn == nil || len(emptyRetryDst.ErrorHandling.RetryOn) != 0 {
			t.Fatalf("mergeScriptConfig lost lone non-nil empty RetryOn: %#v", emptyRetryDst.ErrorHandling.RetryOn)
		}
		emptyJavaRetryDst := &dsl.ScriptConfig{}
		mergeJavaVuserApplicableScriptConfig(emptyJavaRetryDst, &dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{RetryOn: []string{}}})
		if emptyJavaRetryDst.ErrorHandling.RetryOn == nil || len(emptyJavaRetryDst.ErrorHandling.RetryOn) != 0 {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig lost non-nil empty RetryOn: %#v", emptyJavaRetryDst.ErrorHandling.RetryOn)
		}
		retrySrcSlice := []string{"429", "5xx"}
		retryDst := &dsl.ScriptConfig{}
		mergeScriptConfig(retryDst, &dsl.ScriptConfig{ErrorHandling: dsl.ErrorHandlingConfig{RetryOn: retrySrcSlice}})
		retryDst.ErrorHandling.RetryOn[0] = "mutated"
		if retrySrcSlice[0] != "429" {
			t.Fatalf("mergeScriptConfig aliased ErrorHandling.RetryOn: %v", retrySrcSlice)
		}
		javaRetrySrcSlice := []string{"timeout"}
		javaRetryDst := &dsl.ScriptConfig{}
		mergeJavaVuserApplicableScriptConfig(javaRetryDst, &dsl.ScriptConfig{
			ErrorHandling: dsl.ErrorHandlingConfig{
				RetryOn:         javaRetrySrcSlice,
				HonorRetryAfter: true,
				RetryAfterMaxMs: 7500,
			},
		})
		if len(javaRetryDst.ErrorHandling.RetryOn) != 1 || !javaRetryDst.ErrorHandling.HonorRetryAfter || javaRetryDst.ErrorHandling.RetryAfterMaxMs != 7500 {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig dropped retry fields: %+v", javaRetryDst.ErrorHandling)
		}
		javaRetryDst.ErrorHandling.RetryOn[0] = "mutated"
		if javaRetrySrcSlice[0] != "timeout" {
			t.Fatalf("mergeJavaVuserApplicableScriptConfig aliased ErrorHandling.RetryOn: %v", javaRetrySrcSlice)
		}

		// 23. BuildRTSParityReportFromScript and applyRuntimeSemanticStatusesForProtocol handle all MessageDetail.Mode values with IncludeResources=false.
		includeResFalse := false
		for _, modeCase := range []struct {
			mode       string
			sampleRate float64
			want       RuntimeSettingStatus
		}{
			{mode: "", want: RuntimeSettingStatusNonApplicable},
			{mode: "   ", want: RuntimeSettingStatusNonApplicable},
			{mode: "bogus", want: RuntimeSettingStatusPartial},
			{mode: "off", want: RuntimeSettingStatusNonApplicable},
			{mode: "errors", want: RuntimeSettingStatusExecuted},
			{mode: "sampled", sampleRate: 0.5, want: RuntimeSettingStatusExecuted},
			{mode: "adaptive", want: RuntimeSettingStatusExecuted},
		} {
			scriptParity := BuildRTSParityReportFromScript(&dsl.Script{
				Protocol: "http",
				Config: dsl.ScriptConfig{
					Results: dsl.ResultsConfig{
						MessageDetail: &dsl.MessageDetailConfig{Mode: modeCase.mode, SampleRate: modeCase.sampleRate, IncludeResources: &includeResFalse},
					},
				},
			})
			if entry := runtimeParityEntryByID(t, scriptParity, "runtime_snapshot_resources"); entry.Status != modeCase.want {
				t.Fatalf("BuildRTSParityReportFromScript(mode=%q) = %+v, want %s", modeCase.mode, entry, modeCase.want)
			}
			rcForMode := &RuntimeConfig{}
			rcForMode.runtimePolicies.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: modeCase.mode, SampleRate: modeCase.sampleRate, IncludeResources: &includeResFalse}
			semParity := applyRuntimeSemanticStatusesForProtocol([]RuntimeSettingParityEntry{
				{ID: "runtime_snapshot_resources", Area: "Diagnostics", Concept: "Snapshot resources", Status: RuntimeSettingStatusPartial},
			}, rcForMode, "http")
			if semParity[0].Status != modeCase.want {
				t.Fatalf("applyRuntimeSemanticStatusesForProtocol(mode=%q) = %+v, want %s", modeCase.mode, semParity[0], modeCase.want)
			}
			if modeCase.mode == "" || modeCase.mode == "   " || modeCase.mode == "off" {
				dispForMode := map[string]map[string]map[string]RuntimeSettingDisposition{
					"default.cfg": {
						"WEB": {
							"SaveSnapshotResources": {
								Status:   RuntimeSettingDispositionMapped,
								ParityID: "runtime_snapshot_resources",
								Fields:   []string{"config.results.message_detail.include_resources"},
							},
						},
					},
				}
				refineRuntimeSettingDispositions(dispForMode, rcForMode, map[string]string{"default.cfg": "[WEB]\nSaveSnapshotResources=1\n"}, "http", nil)
				if gotRow := dispForMode["default.cfg"]["WEB"]["SaveSnapshotResources"]; gotRow.Status != RuntimeSettingDispositionNonApplicable {
					t.Fatalf("refineRuntimeSettingDispositions(mode=%q) = %+v, want non_applicable", modeCase.mode, gotRow)
				}
			}
		}

		// 23b. Browser protocol import with only HTTP-only [Browser Emulation] SimulateCache/CacheHtmlPages/CacheAlwaysCheckForNewerPages/CheckNewerVersion, shadowed [WEB] browser-cache keys, and invalid browser-capable cache keys masked by HTTP-only aliases.
		browserHttpOnlyCacheFiles := map[string]string{
			"default.cfg": "[Browser Emulation]\nSimulateCache=1\nCacheHtmlPages=1\nCacheAlwaysCheckForNewerPages=1\nCheckNewerVersion=1\n[WEB]\nCacheEnabled=1\nCacheContentURLs=1\nCheckNewerVersions=1\n",
		}
		browserHttpOnlyCacheRC := ParseRuntimeCfg(browserHttpOnlyCacheFiles["default.cfg"])
		browserHttpOnlyCacheRC.RuntimeFiles = []string{"default.cfg"}
		browserHttpOnlyCacheScript := &dsl.Script{Protocol: "browser", Config: *browserHttpOnlyCacheRC.ToScriptConfig()}
		attachSourceMetadata(browserHttpOnlyCacheScript, nil, "", nil, nil, browserHttpOnlyCacheFiles, "default.cfg", browserHttpOnlyCacheRC, nil, nil, nil)
		browserHttpOnlyParity := browserHttpOnlyCacheScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		browserHttpOnlyDisp := browserHttpOnlyCacheScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls", "browser_check_newer_versions"} {
			if entry := runtimeParityEntryByID(t, browserHttpOnlyParity, id); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
				t.Fatalf("browser import HTTP-only + shadowed [WEB] %s parity = %+v, want non_applicable/unset_or_unused", id, entry)
			}
		}
		for _, key := range []string{"SimulateCache", "CacheHtmlPages", "CacheAlwaysCheckForNewerPages", "CheckNewerVersion"} {
			if row := browserHttpOnlyDisp["default.cfg"]["Browser Emulation"][key]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
				t.Fatalf("browser import HTTP-only %s disposition = %+v, want non_applicable/protocol_mismatch", key, row)
			}
		}
		for _, webKey := range []string{"CacheEnabled", "CacheContentURLs", "CheckNewerVersions"} {
			if row := browserHttpOnlyDisp["default.cfg"]["WEB"][webKey]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "superseded_setting" {
				t.Fatalf("browser import shadowed [WEB] %s disposition = %+v, want non_applicable/superseded_setting", webKey, row)
			}
		}

		for _, shadowedInvalidCfg := range []string{
			"[Browser Emulation]\nSimulateCache=1\n[WEB]\nCacheEnabled=bogus\nCacheContentURLs=bogus\nCheckNewerVersions=\n",
			"[Browser Emulation]\nEngine=chromium\n[WEB]\nCacheEnabled=bogus\nCacheContentURLs=bogus\nCheckNewerVersions=bogus\n",
		} {
			shadowedFiles := map[string]string{"default.cfg": shadowedInvalidCfg}
			shadowedRC := ParseRuntimeCfg(shadowedInvalidCfg)
			shadowedRC.RuntimeFiles = []string{"default.cfg"}
			shadowedScript := &dsl.Script{Protocol: "browser", Config: *shadowedRC.ToScriptConfig()}
			attachSourceMetadata(shadowedScript, nil, "", nil, nil, shadowedFiles, "default.cfg", shadowedRC, nil, nil, nil)
			shadowedParity := shadowedScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			shadowedDisp := shadowedScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls", "browser_check_newer_versions"} {
				if entry := runtimeParityEntryByID(t, shadowedParity, id); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
					t.Fatalf("cfg=%q shadowed invalid/blank [WEB] %s parity = %+v, want non_applicable/unset_or_unused", shadowedInvalidCfg, id, entry)
				}
			}
			for _, webKey := range []string{"CacheEnabled", "CacheContentURLs", "CheckNewerVersions"} {
				if row := shadowedDisp["default.cfg"]["WEB"][webKey]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "superseded_setting" {
					t.Fatalf("cfg=%q shadowed invalid/blank [WEB] %s disposition = %+v, want non_applicable/superseded_setting", shadowedInvalidCfg, webKey, row)
				}
			}
		}

		browserMaskedInvalidCacheFiles := map[string]string{
			"default.cfg": "[Browser Emulation]\nSimulateCache=1\nCacheEnabled=bogus\nCacheHtmlPages=1\nCacheContentURLs=bogus\nCacheAlwaysCheckForNewerPages=1\nCheckNewerVersions=bogus\n",
		}
		browserMaskedInvalidRC := ParseRuntimeCfg(browserMaskedInvalidCacheFiles["default.cfg"])
		browserMaskedInvalidRC.RuntimeFiles = []string{"default.cfg"}
		browserMaskedInvalidScript := &dsl.Script{Protocol: "browser", Config: *browserMaskedInvalidRC.ToScriptConfig()}
		attachSourceMetadata(browserMaskedInvalidScript, nil, "", nil, nil, browserMaskedInvalidCacheFiles, "default.cfg", browserMaskedInvalidRC, nil, nil, nil)
		browserMaskedInvalidParity := browserMaskedInvalidScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		browserMaskedInvalidDisp := browserMaskedInvalidScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls", "browser_check_newer_versions"} {
			if entry := runtimeParityEntryByID(t, browserMaskedInvalidParity, id); entry.Status != RuntimeSettingStatusPartial || entry.SourceState != RuntimeSettingSourceExplicit {
				t.Fatalf("browser import masked invalid %s parity = %+v, want partial/explicit", id, entry)
			}
		}
		for _, invalidKey := range []string{"CacheEnabled", "CacheContentURLs", "CheckNewerVersions"} {
			if row := browserMaskedInvalidDisp["default.cfg"]["Browser Emulation"][invalidKey]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit {
				t.Fatalf("browser import masked invalid %s disposition = %+v, want compatibility_only/explicit", invalidKey, row)
			}
		}

		// HTTP-only cache conflicts on browser protocol never wipe valid browser-capable cache settings, while browser-capable CacheEnabled conflicts leave HTTP-only SimulateCache protocol_mismatch and mark CacheContentURLs=1 compatibility_only / partial.
		httpOnlyConflictOnBrowserCfg := "[Browser Emulation]\nCacheEnabled=1\nCacheContentURLs=1\nCheckNewerVersions=1\n[WEB]\nSimulateCache=1\nsimulatecache=0\nCacheHtmlPages=1\ncachehtmlpages=0\nCacheAlwaysCheckForNewerPages=1\ncachealwayscheckfornewerpages=0\n"
		httpOnlyConflictRC := ParseRuntimeCfg(httpOnlyConflictOnBrowserCfg)
		httpOnlyConflictRC.RuntimeFiles = []string{"default.cfg"}
		httpOnlyConflictScript := &dsl.Script{Protocol: "browser", Config: *httpOnlyConflictRC.ToScriptConfig()}
		if httpOnlyConflictScript.Config.Browser.CacheEnabled == nil || !*httpOnlyConflictScript.Config.Browser.CacheEnabled ||
			httpOnlyConflictScript.Config.Browser.CacheContentURLs == nil || !*httpOnlyConflictScript.Config.Browser.CacheContentURLs ||
			httpOnlyConflictScript.Config.Browser.CheckNewerVersions == nil || !*httpOnlyConflictScript.Config.Browser.CheckNewerVersions {
			t.Fatalf("HTTP-only cache conflicts wiped browser cache config: %+v", httpOnlyConflictScript.Config.Browser)
		}
		attachSourceMetadata(httpOnlyConflictScript, nil, "", nil, nil, map[string]string{"default.cfg": httpOnlyConflictOnBrowserCfg}, "default.cfg", httpOnlyConflictRC, nil, nil, nil)
		httpOnlyConflictParity := httpOnlyConflictScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		httpOnlyConflictDisp := httpOnlyConflictScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls", "browser_check_newer_versions"} {
			if entry := runtimeParityEntryByID(t, httpOnlyConflictParity, id); entry.Status != RuntimeSettingStatusExecuted || entry.SourceState != RuntimeSettingSourceExplicit {
				t.Fatalf("browser import HTTP-only conflict %s parity = %+v, want executed/explicit", id, entry)
			}
		}
		for _, browserKey := range []string{"CacheEnabled", "CacheContentURLs", "CheckNewerVersions"} {
			if row := httpOnlyConflictDisp["default.cfg"]["Browser Emulation"][browserKey]; row.Status != RuntimeSettingDispositionMapped {
				t.Fatalf("browser import HTTP-only conflict %s disposition = %+v, want mapped", browserKey, row)
			}
		}
		for _, webHttpKey := range httpOnlyConflictDisp["default.cfg"]["WEB"] {
			if webHttpKey.Status != RuntimeSettingDispositionNonApplicable || webHttpKey.Reason != "protocol_mismatch" {
				t.Fatalf("browser import HTTP-only [WEB] cache key disposition = %+v, want non_applicable/protocol_mismatch", webHttpKey)
			}
		}

		parentConflictOnBrowserCfg := "[Browser Emulation]\nSimulateCache=1\nCacheEnabled=0\nCacheContentURLs=1\n[Browser]\ncacheenabled=1\n"
		parentConflictRC := ParseRuntimeCfg(parentConflictOnBrowserCfg)
		parentConflictRC.RuntimeFiles = []string{"default.cfg"}
		parentConflictScript := &dsl.Script{Protocol: "browser", Config: *parentConflictRC.ToScriptConfig()}
		if parentConflictScript.Config.Browser.CacheEnabled != nil {
			t.Fatalf("conflicting browser CacheEnabled was not cleared: %+v", parentConflictScript.Config.Browser)
		}
		attachSourceMetadata(parentConflictScript, nil, "", nil, nil, map[string]string{"default.cfg": parentConflictOnBrowserCfg}, "default.cfg", parentConflictRC, nil, nil, nil)
		parentConflictParity := parentConflictScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		parentConflictDisp := parentConflictScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls"} {
			if entry := runtimeParityEntryByID(t, parentConflictParity, id); entry.Status != RuntimeSettingStatusPartial || entry.SourceState != RuntimeSettingSourceExplicit {
				t.Fatalf("browser parent CacheEnabled conflict %s parity = %+v, want partial/explicit", id, entry)
			}
		}
		if row := parentConflictDisp["default.cfg"]["Browser Emulation"]["SimulateCache"]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
			t.Fatalf("browser parent CacheEnabled conflict SimulateCache disposition = %+v, want non_applicable/protocol_mismatch", row)
		}
		if row := parentConflictDisp["default.cfg"]["Browser Emulation"]["CacheEnabled"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("browser parent CacheEnabled conflict CacheEnabled disposition = %+v, want compatibility_only", row)
		}
		if row := parentConflictDisp["default.cfg"]["Browser"]["cacheenabled"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("browser parent CacheEnabled conflict [Browser] cacheenabled disposition = %+v, want compatibility_only", row)
		}
		if row := parentConflictDisp["default.cfg"]["Browser Emulation"]["CacheContentURLs"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("browser parent CacheEnabled conflict CacheContentURLs disposition = %+v, want compatibility_only", row)
		}

		// Filtered-out HTTP-only aliases (CacheHtmlPages, CheckNewerVersion) and shadowed [WEB] entries never leak into browser-protocol conflict notes, while in-section HTTP-only conflicts, [WEB]-only fallback conflicts, CacheEnabled=bogus+CacheContentURLs=1, CacheEnabled conflict+blank CacheContentURLs=, and CacheEnabled=0+conflicting CacheContentURLs behave consistently.
		filteredNotesBrowserCfg := "[Browser Emulation]\nCacheEnabled=1\ncacheenabled=0\nCacheContentURLs=1\ncachecontenturls=0\nCacheHtmlPages=1\nCheckNewerVersions=1\nchecknewerversions=0\nCheckNewerVersion=1\n[WEB]\nCacheEnabled=0\n"
		filteredNotesRC := ParseRuntimeCfg(filteredNotesBrowserCfg)
		filteredNotesRC.RuntimeFiles = []string{"default.cfg"}
		filteredNotesScript := &dsl.Script{Protocol: "browser", Config: *filteredNotesRC.ToScriptConfig()}
		attachSourceMetadata(filteredNotesScript, nil, "", nil, nil, map[string]string{"default.cfg": filteredNotesBrowserCfg}, "default.cfg", filteredNotesRC, nil, nil, nil)
		filteredNotesParity := filteredNotesScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if entry := runtimeParityEntryByID(t, filteredNotesParity, "browser_cache_enabled"); entry.Status != RuntimeSettingStatusPartial || strings.Contains(entry.Notes, "[WEB]") {
			t.Fatalf("browser_cache_enabled conflict notes leaked shadowed [WEB] row: %+v", entry)
		}
		if entry := runtimeParityEntryByID(t, filteredNotesParity, "browser_cache_content_urls"); entry.Status != RuntimeSettingStatusPartial || strings.Contains(entry.Notes, "CacheHtmlPages") {
			t.Fatalf("browser_cache_content_urls conflict notes leaked HTTP-only CacheHtmlPages: %+v", entry)
		}
		if entry := runtimeParityEntryByID(t, filteredNotesParity, "browser_check_newer_versions"); entry.Status != RuntimeSettingStatusPartial || strings.Contains(entry.Notes, "CheckNewerVersion=") {
			t.Fatalf("browser_check_newer_versions conflict notes leaked HTTP-only CheckNewerVersion: %+v", entry)
		}

		inSectionAndShadowedConflictsCfg := "[Browser Emulation]\nCacheEnabled=1\nSimulateCache=1\nsimulatecache=0\n[WEB]\nCacheEnabled=1\ncacheenabled=0\n"
		inSectionRC := ParseRuntimeCfg(inSectionAndShadowedConflictsCfg)
		inSectionRC.RuntimeFiles = []string{"default.cfg"}
		inSectionScript := &dsl.Script{Protocol: "browser", Config: *inSectionRC.ToScriptConfig()}
		attachSourceMetadata(inSectionScript, nil, "", nil, nil, map[string]string{"default.cfg": inSectionAndShadowedConflictsCfg}, "default.cfg", inSectionRC, nil, nil, nil)
		inSectionParity := inSectionScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		if entry := runtimeParityEntryByID(t, inSectionParity, "browser_cache_enabled"); entry.Status != RuntimeSettingStatusExecuted {
			t.Fatalf("in-section SimulateCache conflict + shadowed [WEB] CacheEnabled conflict changed browser_cache_enabled parity: %+v", entry)
		}

		webFallbackConflictCfg := "[WEB]\nCacheEnabled=1\ncacheenabled=0\nCacheContentURLs=1\n"
		webFallbackRC := ParseRuntimeCfg(webFallbackConflictCfg)
		webFallbackRC.RuntimeFiles = []string{"default.cfg"}
		webFallbackScript := &dsl.Script{Protocol: "browser", Config: *webFallbackRC.ToScriptConfig()}
		attachSourceMetadata(webFallbackScript, nil, "", nil, nil, map[string]string{"default.cfg": webFallbackConflictCfg}, "default.cfg", webFallbackRC, nil, nil, nil)
		webFallbackParity := webFallbackScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		for _, id := range []string{"browser_cache_enabled", "browser_cache_content_urls"} {
			if entry := runtimeParityEntryByID(t, webFallbackParity, id); entry.Status != RuntimeSettingStatusPartial {
				t.Fatalf("[WEB]-only fallback conflict %s parity = %+v, want partial", id, entry)
			}
		}

		for _, boundaryCase := range []struct {
			cfg             string
			wantContentURLs RuntimeSettingStatus
			wantDisp        RuntimeSettingDispositionStatus
		}{
			{cfg: "[Browser Emulation]\nCacheEnabled=bogus\nCacheContentURLs=1\n", wantContentURLs: RuntimeSettingStatusPartial, wantDisp: RuntimeSettingDispositionCompatibilityOnly},
			{cfg: "[Browser Emulation]\nCacheEnabled=0\n[Browser]\ncacheenabled=1\nCacheContentURLs=\n", wantContentURLs: RuntimeSettingStatusNonApplicable, wantDisp: RuntimeSettingDispositionNonApplicable},
			{cfg: "[Browser Emulation]\nCacheEnabled=0\nCacheContentURLs=1\ncachecontenturls=0\n", wantContentURLs: RuntimeSettingStatusNonApplicable, wantDisp: RuntimeSettingDispositionNonApplicable},
		} {
			brc := ParseRuntimeCfg(boundaryCase.cfg)
			brc.RuntimeFiles = []string{"default.cfg"}
			bscript := &dsl.Script{Protocol: "browser", Config: *brc.ToScriptConfig()}
			attachSourceMetadata(bscript, nil, "", nil, nil, map[string]string{"default.cfg": boundaryCase.cfg}, "default.cfg", brc, nil, nil, nil)
			bparity := bscript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			bdisp := bscript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			if entry := runtimeParityEntryByID(t, bparity, "browser_cache_content_urls"); entry.Status != boundaryCase.wantContentURLs {
				t.Fatalf("cfg=%q browser_cache_content_urls parity = %+v, want %s", boundaryCase.cfg, entry, boundaryCase.wantContentURLs)
			}
			sec := "Browser Emulation"
			if _, ok := bdisp["default.cfg"][sec]["CacheContentURLs"]; !ok {
				sec = "Browser"
			}
			if row := bdisp["default.cfg"][sec]["CacheContentURLs"]; row.Status != boundaryCase.wantDisp {
				t.Fatalf("cfg=%q CacheContentURLs disposition = %+v, want %s", boundaryCase.cfg, row, boundaryCase.wantDisp)
			}
		}

		// 23c. HTTP archive with unrecognized BrowserType=Netscape (both standalone and alongside conflicting sibling BrowserVersion) classifies browser_selection as partial/explicit and BrowserType as compatibility_only, while blank BrowserType= classifies as non_applicable/unset_or_unused.
		for _, netscapeCfg := range []string{
			"[Browser Emulation]\nBrowserType=Netscape\n",
			"[Browser Emulation]\nBrowserType=Netscape\nBrowserVersion=9.0\nBrowserVersion=10.0\n",
		} {
			unmappedBrowserFiles := map[string]string{"default.cfg": netscapeCfg}
			unmappedBrowserRC := ParseRuntimeCfg(netscapeCfg)
			unmappedBrowserRC.RuntimeFiles = []string{"default.cfg"}
			unmappedBrowserScript := &dsl.Script{Protocol: "http", Config: *unmappedBrowserRC.ToScriptConfig()}
			attachSourceMetadata(unmappedBrowserScript, nil, "", nil, nil, unmappedBrowserFiles, "default.cfg", unmappedBrowserRC, nil, nil, nil)
			unmappedBrowserParity := unmappedBrowserScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
			unmappedBrowserDisp := unmappedBrowserScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
			if entry := runtimeParityEntryByID(t, unmappedBrowserParity, "browser_selection"); entry.Status != RuntimeSettingStatusPartial || entry.SourceState != RuntimeSettingSourceExplicit {
				t.Fatalf("cfg=%q unrecognized BrowserType=Netscape parity = %+v, want partial/explicit", netscapeCfg, entry)
			}
			if row := unmappedBrowserDisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
				t.Fatalf("cfg=%q unrecognized BrowserType=Netscape disposition = %+v, want compatibility_only", netscapeCfg, row)
			}
			if strings.Contains(netscapeCfg, "BrowserVersion") {
				if verRow := unmappedBrowserDisp["default.cfg"]["Browser Emulation"]["BrowserVersion"]; verRow.Status != RuntimeSettingDispositionCompatibilityOnly {
					t.Fatalf("cfg=%q conflicting BrowserVersion disposition = %+v, want compatibility_only", netscapeCfg, verRow)
				}
			}
		}

		conflictBrowserTypeCfg := "[Browser Emulation]\nBrowserType=Chrome\nBrowserType=Firefox\n"
		conflictBrowserFiles := map[string]string{"default.cfg": conflictBrowserTypeCfg}
		conflictBrowserRC := ParseRuntimeCfg(conflictBrowserTypeCfg)
		conflictBrowserRC.RuntimeFiles = []string{"default.cfg"}
		conflictBrowserScript := &dsl.Script{Protocol: "http", Config: *conflictBrowserRC.ToScriptConfig()}
		attachSourceMetadata(conflictBrowserScript, nil, "", nil, nil, conflictBrowserFiles, "default.cfg", conflictBrowserRC, nil, nil, nil)
		conflictBrowserParity := conflictBrowserScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		conflictBrowserDisp := conflictBrowserScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		if entry := runtimeParityEntryByID(t, conflictBrowserParity, "browser_selection"); entry.Status != RuntimeSettingStatusPartial || entry.SourceState != RuntimeSettingSourceExplicit {
			t.Fatalf("conflicting BrowserType parity = %+v, want partial/explicit", entry)
		}
		if row := conflictBrowserDisp["default.cfg"]["Browser Emulation"]["BrowserType"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
			t.Fatalf("conflicting BrowserType disposition = %+v, want compatibility_only", row)
		}

		blankBrowserFiles := map[string]string{
			"default.cfg": "[Browser Emulation]\nBrowserType=\nBrowserPlatform=Windows\n",
		}
		blankBrowserRC := ParseRuntimeCfg(blankBrowserFiles["default.cfg"])
		blankBrowserRC.RuntimeFiles = []string{"default.cfg"}
		blankBrowserScript := &dsl.Script{Protocol: "http", Config: *blankBrowserRC.ToScriptConfig()}
		attachSourceMetadata(blankBrowserScript, nil, "", nil, nil, blankBrowserFiles, "default.cfg", blankBrowserRC, nil, nil, nil)
		blankBrowserParity := blankBrowserScript.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		blankBrowserDisp := blankBrowserScript.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		if entry := runtimeParityEntryByID(t, blankBrowserParity, "browser_selection"); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("blank BrowserType= parity = %+v, want non_applicable/unset_or_unused", entry)
		}
		if row := blankBrowserDisp["default.cfg"]["Browser Emulation"]["BrowserPlatform"]; row.Status != RuntimeSettingDispositionNonApplicable {
			t.Fatalf("BrowserPlatform without BrowserType disposition = %+v, want non_applicable", row)
		}

		// 24. java_vuser archive with [General] Encoding=ANSI and [WEB] RecorderWinCodePage=1252 keeps RecorderWinCodePage non_applicable/protocol_mismatch (never mapped).
		var javaEncodingZip bytes.Buffer
		jezw := zip.NewWriter(&javaEncodingZip)
		addJavaZipFile(t, jezw, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n")
		addJavaZipFile(t, jezw, "DP/default.cfg", "[General]\nEncoding=ANSI\n[WEB]\nRecorderWinCodePage=1252\n")
		addJavaZipFile(t, jezw, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
		addJavaZipFile(t, jezw, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
		addJavaZipFile(t, jezw, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
		if err := jezw.Close(); err != nil {
			t.Fatalf("close java encoding zip: %v", err)
		}
		javaEncodingRes, err := ConvertZip(javaEncodingZip.Bytes(), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(java_vuser Encoding+RecorderWinCodePage) failed: %v", err)
		}
		javaEncodingDisp := javaEncodingRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		if row := javaEncodingDisp["default.cfg"]["WEB"]["RecorderWinCodePage"]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
			t.Fatalf("java_vuser [WEB] RecorderWinCodePage = %+v, want non_applicable/protocol_mismatch", row)
		}
		if row := javaEncodingDisp["default.cfg"]["General"]["Encoding"]; row.Status == RuntimeSettingDispositionMapped {
			t.Fatalf("java_vuser [General] Encoding falsely marked mapped: %+v", row)
		}

		// 25. TruClient archive (trueClientScope != nil) skips decodeArchiveText and never marks Encoding=ANSI or RecorderWinCodePage=1252 as mapped.
		var tcEncodingZip bytes.Buffer
		tczw := zip.NewWriter(&tcEncodingZip)
		for name, content := range map[string]string{
			"Review/Review.usr":  "[General]\nType=TruClientWeb\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
			"Review/default.cfg": "[General]\nEncoding=ANSI\n[WEB]\nRecorderWinCodePage=1252\n",
			"Review/default.xml": `<truScript><step action="action" actionName="Action"><step action="Navigate" stepId="nav" arguments='{&quot;Location&quot;:{&quot;value&quot;:&quot;https://example.test&quot;}}'/></step></truScript>`,
		} {
			w, err := tczw.Create(name)
			if err != nil {
				t.Fatalf("tczw.Create(%s): %v", name, err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatalf("tczw.Write(%s): %v", name, err)
			}
		}
		if err := tczw.Close(); err != nil {
			t.Fatalf("tczw.Close: %v", err)
		}
		tcEncodingRes, err := ConvertZip(tcEncodingZip.Bytes(), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(TruClient Encoding+RecorderWinCodePage) failed: %v", err)
		}
		tcEncodingDisp := tcEncodingRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		if row := tcEncodingDisp["default.cfg"]["WEB"]["RecorderWinCodePage"]; row.Status == RuntimeSettingDispositionMapped {
			t.Fatalf("TruClient [WEB] RecorderWinCodePage falsely marked mapped: %+v", row)
		}
		if row := tcEncodingDisp["default.cfg"]["General"]["Encoding"]; row.Status == RuntimeSettingDispositionMapped {
			t.Fatalf("TruClient [General] Encoding falsely marked mapped: %+v", row)
		}
	})
}

func TestJavaVuserRuntimeClassificationHandlesMiscSnapshotCaseSensitiveClasspathAndWebProxyMarkers(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	addJavaZipFile(t, writer, "DP/DP.usr", `[General]
Type=JavaHTTP
ScriptLanguage=JAVA
DefaultCfg=default.cfg
[Actions]
vuser_init=vuser_init.java
Actions=Actions.java
vuser_end=vuser_end.java
[CfgFiles]
Default Profile=default.cfg
`)
	addJavaZipFile(t, writer, "DP/default.cfg", `[Misc]
SnapshotOnError=1
[JavaVM:Options]
Use_Xboot=1
UseXbootClasspath=0
Java_Env_ClassPath=/opt/App.jar
Java_Env_ClassPath_UI=/opt/app.jar
[WEB]
SnapshotOnErrorActive=1
ProxyPasswordIsEncrypted=1
`)
	addJavaZipFile(t, writer, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
	addJavaZipFile(t, writer, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
	addJavaZipFile(t, writer, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	result, err := ConvertZip(archive.Bytes(), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	preserved := result.Script.Metadata.Import.Preserved
	parity := preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	dispositions := preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)

	if entry := runtimeParityEntryByID(t, parity, "snapshot_on_error"); entry.Status != RuntimeSettingStatusCompatibilityOnly || entry.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("[Misc] SnapshotOnError=1 on java_vuser parity = %+v, want compatibility_only/explicit", entry)
	}
	if row := dispositions["default.cfg"]["Misc"]["SnapshotOnError"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit {
		t.Fatalf("[Misc] SnapshotOnError=1 disposition = %+v, want compatibility_only/explicit", row)
	}
	if row := dispositions["default.cfg"]["JavaVM:Options"]["Java_Env_ClassPath_UI"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
		t.Fatalf("case-distinct Java_Env_ClassPath_UI = %+v, want compatibility_only", row)
	}
	if row := dispositions["default.cfg"]["JavaVM:Options"]["UseXbootClasspath"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
		t.Fatalf("conflicting UseXbootClasspath=0 vs Use_Xboot=1 = %+v, want compatibility_only", row)
	}
	for _, webKey := range []string{"SnapshotOnErrorActive", "ProxyPasswordIsEncrypted"} {
		if row := dispositions["default.cfg"]["WEB"][webKey]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
			t.Fatalf("[WEB] %s on java_vuser = %+v, want non_applicable/protocol_mismatch", webKey, row)
		}
	}

	scriptWithSnapshot := *result.Script
	scriptWithSnapshot.Config.ErrorHandling.SnapshotOnError = true
	fromScript := BuildRTSParityReportFromScript(&scriptWithSnapshot)
	if entry := runtimeParityEntryByID(t, fromScript, "snapshot_on_error"); entry.Status != RuntimeSettingStatusCompatibilityOnly {
		t.Fatalf("BuildRTSParityReportFromScript(java_vuser, SnapshotOnError=true) = %+v, want compatibility_only", entry)
	}

	// Blank and disabled [Misc] SnapshotOnError= / GenerateSnapshotOnError=0 on java_vuser classify as non_applicable/unset_or_unused without penalizing readiness.
	var blankMiscZip bytes.Buffer
	bmzw := zip.NewWriter(&blankMiscZip)
	addJavaZipFile(t, bmzw, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n")
	addJavaZipFile(t, bmzw, "DP/default.cfg", "[Misc]\nSnapshotOnError=\nGenerateSnapshotOnError=0\n")
	addJavaZipFile(t, bmzw, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
	addJavaZipFile(t, bmzw, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
	addJavaZipFile(t, bmzw, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
	if err := bmzw.Close(); err != nil {
		t.Fatalf("close blankMiscZip: %v", err)
	}
	blankMiscRes, err := ConvertZip(blankMiscZip.Bytes(), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip(blank Misc SnapshotOnError) failed: %v", err)
	}
	blankMiscParity := blankMiscRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
	blankMiscDisp := blankMiscRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
	if entry := runtimeParityEntryByID(t, blankMiscParity, "snapshot_on_error"); entry.Status != RuntimeSettingStatusNonApplicable || entry.SourceState != RuntimeSettingSourceUnsetOrUnused {
		t.Fatalf("blank/0 [Misc] SnapshotOnError on java_vuser parity = %+v, want non_applicable/unset_or_unused", entry)
	}
	for _, k := range []string{"SnapshotOnError", "GenerateSnapshotOnError"} {
		if row := blankMiscDisp["default.cfg"]["Misc"][k]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
			t.Fatalf("blank/0 [Misc] %s on java_vuser disposition = %+v, want non_applicable/unset_or_unused", k, row)
		}
	}

	// Paired [Misc] SnapshotOnError / GenerateSnapshotOnError combinations on java_vuser: reversed 0+blank stays non_applicable, while blank+1 and blank+bogus stay compatibility_only/explicit.
	for _, miscCase := range []struct {
		cfg        string
		wantParity RuntimeSettingStatus
		wantDisp   RuntimeSettingDispositionStatus
		wantSource RuntimeSettingSourceState
	}{
		{cfg: "[Misc]\nGenerateSnapshotOnError=0\nSnapshotOnError=\n", wantParity: RuntimeSettingStatusNonApplicable, wantDisp: RuntimeSettingDispositionNonApplicable, wantSource: RuntimeSettingSourceUnsetOrUnused},
		{cfg: "[Misc]\nSnapshotOnError=\nGenerateSnapshotOnError=1\n", wantParity: RuntimeSettingStatusCompatibilityOnly, wantDisp: RuntimeSettingDispositionCompatibilityOnly, wantSource: RuntimeSettingSourceExplicit},
		{cfg: "[Misc]\nSnapshotOnError=\nGenerateSnapshotOnError=bogus\n", wantParity: RuntimeSettingStatusCompatibilityOnly, wantDisp: RuntimeSettingDispositionCompatibilityOnly, wantSource: RuntimeSettingSourceExplicit},
	} {
		var miscZip bytes.Buffer
		mzw := zip.NewWriter(&miscZip)
		addJavaZipFile(t, mzw, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n")
		addJavaZipFile(t, mzw, "DP/default.cfg", miscCase.cfg)
		addJavaZipFile(t, mzw, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
		addJavaZipFile(t, mzw, "DP/Actions.java", "public class Actions { public int action() { return 0; } }")
		addJavaZipFile(t, mzw, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
		if err := mzw.Close(); err != nil {
			t.Fatalf("close miscZip: %v", err)
		}
		miscRes, err := ConvertZip(miscZip.Bytes(), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip(%q) failed: %v", miscCase.cfg, err)
		}
		miscParity := miscRes.Script.Metadata.Import.Preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry)
		miscDisp := miscRes.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
		if entry := runtimeParityEntryByID(t, miscParity, "snapshot_on_error"); entry.Status != miscCase.wantParity || entry.SourceState != miscCase.wantSource {
			t.Fatalf("cfg=%q snapshot_on_error parity = %+v, want %s/%s", miscCase.cfg, entry, miscCase.wantParity, miscCase.wantSource)
		}
		for _, k := range []string{"SnapshotOnError", "GenerateSnapshotOnError"} {
			if row := miscDisp["default.cfg"]["Misc"][k]; row.Status != miscCase.wantDisp || row.SourceState != miscCase.wantSource {
				t.Fatalf("cfg=%q [Misc] %s disposition = %+v, want %s/%s", miscCase.cfg, k, row, miscCase.wantDisp, miscCase.wantSource)
			}
		}
	}
}
