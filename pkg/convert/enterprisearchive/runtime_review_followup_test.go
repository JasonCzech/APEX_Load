package enterprisearchive

import (
	"archive/zip"
	"bytes"
	"testing"
)

func javaVuserArchiveForWebSurfaceTest(t *testing.T, actions string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	addJavaZipFile(t, writer, "DP/DP.usr", "[General]\nType=JavaHTTP\nScriptLanguage=JAVA\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.java\nActions=Actions.java\nvuser_end=vuser_end.java\n[CfgFiles]\nDefault Profile=default.cfg\n")
	addJavaZipFile(t, writer, "DP/default.cfg", "[General]\nContinueOnError=0\nUseThreads=1\n[WEB]\nKeepAlive=1\nConnectTimeout=120\nAnalogMode=0\nSnapshotOnErrorActive=1\n[ModemSpeed]\nEnableModemSpeed=0\n")
	addJavaZipFile(t, writer, "DP/vuser_init.java", "public class vuser_init { public int init() { return 0; } }")
	addJavaZipFile(t, writer, "DP/Actions.java", actions)
	addJavaZipFile(t, writer, "DP/vuser_end.java", "public class vuser_end { public int end() { return 0; } }")
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return archive.Bytes()
}

// A Java Vuser that calls lrapi.web used its [WEB] runtime settings in the
// source, so they are review evidence. One that calls only lrapi.lr carries
// them as VuGen boilerplate, and they stay out of the readiness score.
func TestJavaVuserWebRuntimeSettingsAreReviewEvidenceOnlyWhenSourcesCallLrapiWeb(t *testing.T) {
	const lrOnly = "import lrapi.lr;\npublic class Actions {\n  public int action() throws Throwable { lr.start_transaction(\"T1\"); lr.end_transaction(\"T1\", lr.AUTO); return 0; }\n}"
	const callsWeb = "import lrapi.lr;\nimport lrapi.web;\npublic class Actions {\n  public int action() throws Throwable { web.url(\"home\", \"URL=https://example.test/\", new String[]{\"Mode=HTML\", \"LAST\"}); return 0; }\n}"

	convert := func(actions string) ([]RuntimeSettingParityEntry, map[string]map[string]RuntimeSettingDisposition) {
		t.Helper()
		result, err := ConvertZip(javaVuserArchiveForWebSurfaceTest(t, actions), ConvertOptions{})
		if err != nil {
			t.Fatalf("ConvertZip failed: %v", err)
		}
		if result.Script.Protocol != "java_vuser" {
			t.Fatalf("protocol = %q, want java_vuser", result.Script.Protocol)
		}
		preserved := result.Script.Metadata.Import.Preserved
		return preserved["runtime_settings_parity"].([]RuntimeSettingParityEntry),
			preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)["default.cfg"]
	}

	parity, rows := convert(lrOnly)
	for _, key := range []string{"KeepAlive", "ConnectTimeout"} {
		if row := rows["WEB"][key]; row.Status != RuntimeSettingDispositionNonApplicable || row.Reason != "protocol_mismatch" {
			t.Fatalf("lrapi.lr only: [WEB] %s = %+v, want non_applicable/protocol_mismatch", key, row)
		}
	}
	for _, entry := range parity {
		if webHTTPOnlyParityID(entry.ID) && entry.Status != RuntimeSettingStatusNonApplicable {
			t.Fatalf("lrapi.lr only: web parity entry = %+v, want non_applicable", entry)
		}
	}
	lrOnlyReadiness := BuildRTSMigrationReadiness(parity, DefaultRuntimeSettingMigrationPolicy())

	parity, rows = convert(callsWeb)
	for _, key := range []string{"KeepAlive", "ConnectTimeout"} {
		row := rows["WEB"][key]
		if row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit || row.Note != javaVuserWebSurfaceNote {
			t.Fatalf("lrapi.web: [WEB] %s = %+v, want compatibility_only/explicit with the lrapi.web note", key, row)
		}
	}
	if row := rows["WEB"]["AnalogMode"]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused {
		t.Fatalf("lrapi.web: disabled [WEB] AnalogMode = %+v, want non_applicable/unset_or_unused", row)
	}
	if row := rows["ModemSpeed"]["EnableModemSpeed"]; row.Status == RuntimeSettingDispositionMapped {
		t.Fatalf("lrapi.web: [ModemSpeed] EnableModemSpeed = %+v, want no mapping claim on the JVM runner", row)
	}
	active := 0
	for _, entry := range parity {
		if !webHTTPOnlyParityID(entry.ID) {
			continue
		}
		switch entry.Status {
		case RuntimeSettingStatusNonApplicable:
		case RuntimeSettingStatusCompatibilityOnly:
			active++
			if entry.SourceState != RuntimeSettingSourceExplicit || entry.Notes != javaVuserWebSurfaceNote {
				t.Fatalf("lrapi.web: web parity entry = %+v, want explicit with the lrapi.web note", entry)
			}
		default:
			t.Fatalf("lrapi.web: web parity entry = %+v, want compatibility_only or non_applicable (the JVM runner applies no Web setting)", entry)
		}
	}
	if active == 0 {
		t.Fatalf("lrapi.web: no active web parity entry was kept for review: %+v", parity)
	}
	if entry := runtimeParityEntryByID(t, parity, "snapshot_on_error"); entry.Status != RuntimeSettingStatusCompatibilityOnly {
		t.Fatalf("lrapi.web: [WEB] SnapshotOnErrorActive=1 = %+v, want compatibility_only", entry)
	}
	readiness := BuildRTSMigrationReadiness(parity, DefaultRuntimeSettingMigrationPolicy())
	if readiness.UnsupportedExplicitCount <= lrOnlyReadiness.UnsupportedExplicitCount || readiness.ScorePct >= lrOnlyReadiness.ScorePct {
		t.Fatalf("lrapi.web readiness = %+v, want more explicit unsupported settings and a lower score than lrapi.lr only %+v", readiness, lrOnlyReadiness)
	}
}

func TestJavaVuserCallsLoadRunnerWebIgnoresOtherProtocolsAndComments(t *testing.T) {
	javaWeb := map[string]string{"Actions.java": "import lrapi.web;\nclass Actions { int action() throws Throwable { web.add_header(\"A\", \"b\"); return 0; } }"}
	if !javaVuserCallsLoadRunnerWeb("java_vuser", javaWeb) {
		t.Fatal("web.add_header call was not detected")
	}
	if javaVuserCallsLoadRunnerWeb("http", javaWeb) {
		t.Fatal("non-Java protocol reported an lrapi.web surface")
	}
	for name, source := range map[string]string{
		"comment only": "import lrapi.lr;\nclass Actions { int action() { // web.url(\"x\");\n return 0; } }",
		"lr only":      "import lrapi.lr;\nclass Actions { int action() { lr.think_time(1); return 0; } }",
		"not java":     "web.url(\"x\");",
	} {
		fileName := "Actions.java"
		if name == "not java" {
			fileName = "Action.c"
		}
		if javaVuserCallsLoadRunnerWeb("java_vuser", map[string]string{fileName: source}) {
			t.Fatalf("%s: reported an lrapi.web surface", name)
		}
	}
}

// A child row that its own value switches off is unused whichever way a
// conflicting parent selector resolves. A child that is only inactive through
// that parent still needs review.
func TestRuntimeClassificationKeepsOwnValueDisabledChildUnusedUnderParentConflict(t *testing.T) {
	files := map[string]string{
		"ParentConflict.usr": "[General]\nType=Multi\nDefaultCfg=default.cfg\n[Actions]\nvuser_init=vuser_init.c\nAction=Action.c\nvuser_end=vuser_end.c\n",
		"default.cfg":        "[General]\nAutomaticTransactions=1\nAutomaticTransactions=0\nautomatic_nested_transactions=0\nAutomaticTransactionsPerFunc=1\n[WEB]\nAutoTransFileLine=0\n",
		"vuser_init.c":       "vuser_init() { return 0; }",
		"Action.c":           `Action() { web_url("home", "URL=https://example.test/", LAST); return 0; }`,
		"vuser_end.c":        "vuser_end() { return 0; }",
	}
	result, err := ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	rows := result.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)["default.cfg"]
	for section, key := range map[string]string{"General": "automatic_nested_transactions", "WEB": "AutoTransFileLine"} {
		if row := rows[section][key]; row.Status != RuntimeSettingDispositionNonApplicable || row.SourceState != RuntimeSettingSourceUnsetOrUnused || row.Reason != "disabled_feature" {
			t.Fatalf("[%s] %s=0 under conflicting AutomaticTransactions = %+v, want non_applicable/unset_or_unused/disabled_feature", section, key, row)
		}
	}
	if row := rows["General"]["AutomaticTransactionsPerFunc"]; row.Status != RuntimeSettingDispositionCompatibilityOnly {
		t.Fatalf("[General] AutomaticTransactionsPerFunc=1 under conflicting AutomaticTransactions = %+v, want compatibility_only", row)
	}

	// The child's own key conflicting is still unresolvable.
	files["default.cfg"] = "[General]\nAutomaticTransactions=1\nAutomaticTransactions=0\nautomatic_nested_transactions=0\nautomatic_nested_transactions=1\n"
	result, err = ConvertZip(buildSourceZip(t, files), ConvertOptions{})
	if err != nil {
		t.Fatalf("ConvertZip failed: %v", err)
	}
	rows = result.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)["default.cfg"]
	if row := rows["General"]["automatic_nested_transactions"]; row.Status == RuntimeSettingDispositionNonApplicable {
		t.Fatalf("conflicting automatic_nested_transactions = %+v, want a reviewed status", row)
	}
}

func TestTruClientRuntimeDispositionsCarrySourceState(t *testing.T) {
	result, err := ConvertZip(zipFilesForTest(t, map[string]string{
		"Review/Review.usr":               "[General]\nType=TruClientWeb\n",
		"Review/default.cfg":              "[TruClient]\nStepTimeout=180\n",
		"Review/default.xml":              `<truScript><step action="Navigate" stepId="first" arguments='{&quot;Location&quot;:{&quot;value&quot;:&quot;https://example.invalid/&quot;}}'/></truScript>`,
		"Review/user.js":                  `user_pref("browser.choice", "retained-only");`,
		"Review/user_modified_perfs.json": `{"browser.choice":{"default":"other","locked":false,"type":"string","value":"override-only"}}`,
	}), ConvertOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dispositions := result.Script.Metadata.Import.Preserved["runtime_setting_dispositions"].(map[string]map[string]map[string]RuntimeSettingDisposition)
	if row := dispositions["user.js"]["Source browser preferences"]["browser.choice"]; row.Status != RuntimeSettingDispositionCompatibilityOnly || row.SourceState != RuntimeSettingSourceExplicit || row.Reason == "" {
		t.Fatalf("browser preference row = %+v, want compatibility_only/explicit with a reason", row)
	}
	for file, sections := range dispositions {
		for section, keys := range sections {
			for key, row := range keys {
				want := RuntimeSettingSourceExplicit
				if row.Status == RuntimeSettingDispositionNonApplicable {
					want = RuntimeSettingSourceUnsetOrUnused
				}
				if row.SourceState != want {
					t.Fatalf("%s [%s] %s = %+v, want source_state %q", file, section, key, row, want)
				}
			}
		}
	}
}
