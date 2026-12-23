package har

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/convert/sample"
)

type mergeTestEntry struct {
	Started  string
	Method   string
	URL      string
	Body     string
	PageRef  string
	Response string
}

func mergeTestHAR(creator string, pages []string, entries ...mergeTestEntry) []byte {
	type nameValue struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	log := map[string]any{"version": "1.2", "creator": nameValue{Name: creator, Version: "1"}}
	var pageObjects []map[string]any
	for _, id := range pages {
		pageObjects = append(pageObjects, map[string]any{"id": id, "title": "Page " + id, "startedDateTime": "2026-12-19T10:00:00Z"})
	}
	if pageObjects != nil {
		log["pages"] = pageObjects
	}
	var items []map[string]any
	for _, e := range entries {
		request := map[string]any{"method": e.Method, "url": e.URL, "headers": []any{}}
		if e.Body != "" {
			request["postData"] = map[string]any{"mimeType": "application/json", "text": e.Body}
		}
		item := map[string]any{
			"startedDateTime": e.Started,
			"request":         request,
			"response": map[string]any{
				"status":  200,
				"headers": []any{map[string]string{"name": "Content-Type", "value": "application/json"}},
				"content": map[string]any{"mimeType": "application/json", "text": firstNonEmptyString(e.Response, `{"ok":true}`)},
			},
		}
		if e.PageRef != "" {
			item["pageref"] = e.PageRef
		}
		items = append(items, item)
	}
	log["entries"] = items
	data, err := json.Marshal(map[string]any{"log": log})
	if err != nil {
		panic(err)
	}
	return data
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type mergedTestLog struct {
	Log struct {
		Creator struct {
			Name string `json:"name"`
		} `json:"creator"`
		Pages []struct {
			ID string `json:"id"`
		} `json:"pages"`
		Entries []struct {
			Started string `json:"startedDateTime"`
			PageRef string `json:"pageref"`
			Request struct {
				URL string `json:"url"`
			} `json:"request"`
		} `json:"entries"`
	} `json:"log"`
}

func decodeMerged(t *testing.T, data []byte) mergedTestLog {
	t.Helper()
	var merged mergedTestLog
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatalf("merged HAR is not JSON: %v\n%s", err, data)
	}
	return merged
}

func mergedURLs(merged mergedTestLog) []string {
	var urls []string
	for _, entry := range merged.Log.Entries {
		urls = append(urls, strings.TrimPrefix(entry.Request.URL, "https://app.example.test"))
	}
	return urls
}

// Files interleave by start time, but each keeps its own order, as a
// single-file import does: b4 started first yet stays after b3 in its file.
func TestMergeHARsSortsByStartTimeStably(t *testing.T) {
	first := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a1"},
		mergeTestEntry{Started: "2026-12-19T10:00:03Z", Method: "GET", URL: "https://app.example.test/a3"},
		mergeTestEntry{Started: "2026-12-19T10:00:05Z", Method: "GET", URL: "https://app.example.test/a5"},
	)
	second := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:02Z", Method: "GET", URL: "https://app.example.test/b2"},
		mergeTestEntry{Started: "2026-12-19T10:00:03Z", Method: "GET", URL: "https://app.example.test/b3"},
		mergeTestEntry{Started: "2026-12-19T09:00:00.000-01:00", Method: "GET", URL: "https://app.example.test/b4"}, // 10:00:00Z, another zone
	)
	data, report, err := MergeHARs([]MergeInput{{Name: "first.har", Data: first}, {Name: "second.har", Data: second}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	got := strings.Join(mergedURLs(decodeMerged(t, data)), " ")
	if want := "/a1 /b2 /a3 /b3 /b4 /a5"; got != want {
		t.Fatalf("merged order = %q, want %q (equal times keep upload order; each file keeps its order)", got, want)
	}
	if len(report.Files) != 2 || report.Files[0].Entries != 3 || report.Files[1].Entries != 3 {
		t.Fatalf("report files = %#v, want both files with 3 entries", report.Files)
	}
	if summary := report.Summary(); !strings.Contains(summary, "first.har (3 entries)") || !strings.Contains(summary, "second.har (3 entries)") {
		t.Fatalf("summary = %q, want every file with its entry count", summary)
	}
}

func TestMergeHARsUntimedEntriesKeepTheirPlace(t *testing.T) {
	first := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a1"},
		mergeTestEntry{Started: "not a time", Method: "GET", URL: "https://app.example.test/a1-untimed"},
		mergeTestEntry{Started: "2026-12-19T10:00:05Z", Method: "GET", URL: "https://app.example.test/a5"},
	)
	untimed := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Method: "GET", URL: "https://app.example.test/u1"},
		mergeTestEntry{Method: "GET", URL: "https://app.example.test/u2"},
	)
	second := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:02Z", Method: "GET", URL: "https://app.example.test/b2"},
	)
	data, report, err := MergeHARs([]MergeInput{{Name: "a.har", Data: first}, {Name: "u.har", Data: untimed}, {Name: "b.har", Data: second}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	got := strings.Join(mergedURLs(decodeMerged(t, data)), " ")
	if want := "/a1 /a1-untimed /b2 /a5 /u1 /u2"; got != want {
		t.Fatalf("merged order = %q, want %q", got, want)
	}
	if !strings.Contains(strings.Join(report.Warnings, "\n"), `"u.har" has no readable request start times`) {
		t.Fatalf("warnings = %q, want the untimed file named", report.Warnings)
	}
}

func TestMergeHARsNamespacesPageRefs(t *testing.T) {
	first := mergeTestHAR("Recorder", []string{"page_1"},
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a", PageRef: "page_1"})
	second := mergeTestHAR("Recorder", []string{"page_1"},
		mergeTestEntry{Started: "2026-12-19T10:00:02Z", Method: "GET", URL: "https://app.example.test/b", PageRef: "page_1"})
	data, _, err := MergeHARs([]MergeInput{{Name: "a.har", Data: first}, {Name: "b.har", Data: second}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	merged := decodeMerged(t, data)
	if len(merged.Log.Pages) != 2 || merged.Log.Pages[0].ID != "1:page_1" || merged.Log.Pages[1].ID != "2:page_1" {
		t.Fatalf("pages = %#v, want ids prefixed by file position", merged.Log.Pages)
	}
	if merged.Log.Entries[0].PageRef != "1:page_1" || merged.Log.Entries[1].PageRef != "2:page_1" {
		t.Fatalf("entries = %#v, want pagerefs prefixed to match their pages", merged.Log.Entries)
	}
	if merged.Log.Creator.Name != "Recorder" {
		t.Fatalf("creator = %q, want the first file's", merged.Log.Creator.Name)
	}
}

func TestMergeHARsDropsExactDuplicates(t *testing.T) {
	shared := []mergeTestEntry{
		{Started: "2026-12-19T10:00:01Z", Method: "POST", URL: "https://app.example.test/save", Body: `{"n":1}`},
		{Started: "2026-12-19T10:00:01Z", Method: "POST", URL: "https://app.example.test/save", Body: `{"n":1}`}, // a real repeat within one capture
		{Started: "2026-12-19T10:00:02Z", Method: "GET", URL: "https://app.example.test/poll"},
	}
	first := mergeTestHAR("Recorder", nil, shared...)
	second := mergeTestHAR("Recorder", nil,
		shared[0], shared[1], shared[2],
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "POST", URL: "https://app.example.test/save", Body: `{"n":2}`}, // other body
		mergeTestEntry{Started: "2026-12-19T10:00:03Z", Method: "GET", URL: "https://app.example.test/next"},
	)
	data, report, err := MergeHARs([]MergeInput{{Name: "a.har", Data: first}, {Name: "b.har", Data: second}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	if got := len(decodeMerged(t, data).Log.Entries); got != 5 {
		t.Fatalf("merged entries = %d, want 5 (3 from a.har, the other-body save and /next from b.har)", got)
	}
	if report.DuplicatesDropped != 3 || report.Files[1].DuplicatesDropped != 3 || report.Files[0].DuplicatesDropped != 0 {
		t.Fatalf("report = %#v, want 3 duplicates dropped from b.har only", report)
	}
	if !strings.Contains(report.Summary(), "Dropped 3 duplicate entries") {
		t.Fatalf("summary = %q, want the dropped count", report.Summary())
	}
}

func TestMergeHARsSkipsEmptyFileAndNamesBadFile(t *testing.T) {
	good := mergeTestHAR("Recorder", nil, mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a"})
	empty := []byte(`{"log":{"version":"1.2","entries":[]}}`)
	data, report, err := MergeHARs([]MergeInput{{Name: "empty.har", Data: empty}, {Name: "good.har", Data: good}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	if got := len(decodeMerged(t, data).Log.Entries); got != 1 {
		t.Fatalf("merged entries = %d, want 1", got)
	}
	if report.Files[0].Skipped != "no entries" || !strings.Contains(report.Summary(), "empty.har (skipped: no entries)") {
		t.Fatalf("report = %#v, want the empty file reported as skipped", report)
	}
	if _, _, err := MergeHARs([]MergeInput{{Name: "a.har", Data: empty}, {Name: "b.har", Data: empty}}); err == nil {
		t.Fatal("merging only empty files succeeded")
	}
	_, _, err = MergeHARs([]MergeInput{{Name: "good.har", Data: good}, {Name: "broken.har", Data: []byte(`{"log":{"entries":[`)}})
	if err == nil || !strings.Contains(err.Error(), `"broken.har"`) {
		t.Fatalf("err = %v, want the damaged file named", err)
	}
	inputs := make([]MergeInput, MaxMergeFiles+1)
	for i := range inputs {
		inputs[i] = MergeInput{Name: fmt.Sprintf("%d.har", i), Data: good}
	}
	if _, _, err := MergeHARs(inputs); err == nil {
		t.Fatalf("merging %d files succeeded, want the %d-file limit", len(inputs), MaxMergeFiles)
	}
}

func TestMergeHARsWarnsWhenOverlappingFilesComeFromDifferentDevices(t *testing.T) {
	phone := mergeTestHAR("Phone Proxy", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a"},
		mergeTestEntry{Started: "2026-12-19T10:00:09Z", Method: "GET", URL: "https://app.example.test/b"})
	tablet := mergeTestHAR("Tablet Proxy", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:05Z", Method: "GET", URL: "https://app.example.test/c"})
	later := mergeTestHAR("Tablet Proxy", nil,
		mergeTestEntry{Started: "2026-12-19T11:00:00Z", Method: "GET", URL: "https://app.example.test/d"})
	_, report, err := MergeHARs([]MergeInput{{Name: "phone.har", Data: phone}, {Name: "tablet.har", Data: tablet}, {Name: "later.har", Data: later}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	warnings := strings.Join(report.Warnings, "\n")
	if !strings.Contains(warnings, `"phone.har" and "tablet.har" overlap in time`) {
		t.Fatalf("warnings = %q, want the overlapping files from different recorders named", report.Warnings)
	}
	if strings.Contains(warnings, "later.har") {
		t.Fatalf("warnings = %q, want no warning for a file that does not overlap", report.Warnings)
	}
	// Two halves of one journey from the same recorder never warn.
	half := mergeTestHAR("Phone Proxy", nil, mergeTestEntry{Started: "2026-12-19T10:00:05Z", Method: "GET", URL: "https://app.example.test/c"})
	_, report, err = MergeHARs([]MergeInput{{Name: "phone.har", Data: phone}, {Name: "half.har", Data: half}})
	if err != nil || len(report.Warnings) != 0 {
		t.Fatalf("same-recorder merge: err=%v warnings=%q, want none", err, report.Warnings)
	}
}

func TestMergeHARsKeepsEntryBytesAndAcceptsOtherShapes(t *testing.T) {
	entry := `{"startedDateTime":"2026-12-19T10:00:02Z","_resourceType":"xhr","request":{"method":"GET","url":"https://app.example.test/x","headers":[]},"response":{"status":200,"content":{"text":"{}"}}}`
	bare := []byte("\uFEFF" + `{"entries":[` + entry + `]}`)
	single := []byte(`{"startedDateTime":"2026-12-19T10:00:01Z","request":{"method":"GET","url":"https://app.example.test/single","headers":[]},"response":{"status":200}}`)
	data, _, err := MergeHARs([]MergeInput{{Name: "bare.har", Data: bare}, {Name: "single.har", Data: single}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	if !strings.Contains(string(data), entry) {
		t.Fatalf("merged HAR = %s, want the entry's bytes (custom fields included) kept", data)
	}
	if got := strings.Join(mergedURLs(decodeMerged(t, data)), " "); got != "/single /x" {
		t.Fatalf("merged order = %q, want /single /x", got)
	}
}

// Done-when for MP5.3: two captures of consecutive halves of one journey
// convert into one script whose correlation spans both halves.
func TestMergeHARsCorrelatesAcrossFiles(t *testing.T) {
	token := "tok-merge-abcdef123456"
	signIn := mergeTestHAR("Recorder", nil, mergeTestEntry{
		Started: "2026-12-19T10:00:01Z", Method: "POST", URL: "https://app.example.test/login",
		Body: `{"user":"demo"}`, Response: `{"access_token":"` + token + `"}`,
	})
	orders := mergeTestHAR("Recorder", nil, mergeTestEntry{
		Started: "2026-12-19T10:05:00Z", Method: "GET", URL: "https://app.example.test/orders?access_token=" + token,
	})
	// Upload order is the reverse of the journey: start times put it right.
	data, _, err := MergeHARs([]MergeInput{{Name: "orders.har", Data: orders}, {Name: "signin.har", Data: signIn}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	result, err := Convert(data, ConvertOptions{ScriptName: "Merged Journey", SourceFileName: MergeSourceName([]string{"orders.har", "signin.har"})})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if len(result.Correlations) != 1 || result.Correlations[0].Value != token {
		t.Fatalf("correlations = %#v, want the sign-in token correlated into the second file's request", result.Correlations)
	}
	if len(result.Script.Actions) != 2 || !strings.Contains(result.Script.Actions[1].Target, "{{var.corr_access_token}}") {
		t.Fatalf("actions = %#v, want the orders request parameterized", result.Script.Actions)
	}
}

// Captures recorded far apart (or one left idle for hours) used to fail the
// import: the gap became a think time over the one-hour maximum.
func TestConvertCapsRecordedPausesOverAnHour(t *testing.T) {
	morning := mergeTestHAR("Recorder", nil, mergeTestEntry{Started: "2026-12-18T09:00:00Z", Method: "GET", URL: "https://app.example.test/a"})
	evening := mergeTestHAR("Recorder", nil, mergeTestEntry{Started: "2026-12-19T18:00:00Z", Method: "GET", URL: "https://app.example.test/b"})
	data, _, err := MergeHARs([]MergeInput{{Name: "morning.har", Data: morning}, {Name: "evening.har", Data: evening}})
	if err != nil {
		t.Fatalf("MergeHARs: %v", err)
	}
	for _, concurrency := range []bool{false, true} {
		result, err := Convert(data, ConvertOptions{ScriptName: "Distant", RecordedConcurrency: &concurrency})
		if err != nil {
			t.Fatalf("recorded concurrency %v: Convert: %v", concurrency, err)
		}
		if got := result.Script.Actions[0].ThinkTime.MeanMs; got != 3_600_000 {
			t.Fatalf("recorded concurrency %v: think time = %v ms, want capped at one hour", concurrency, got)
		}
		if !strings.Contains(strings.Join(result.Warnings, "\n"), "1 recorded pause longer than an hour") {
			t.Fatalf("recorded concurrency %v: warnings = %q, want the cap reported", concurrency, result.Warnings)
		}
	}
}

func TestMergeHARsRefusesMixingTheOlderAPEXRecorder(t *testing.T) {
	entry := mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a"}
	legacy := mergeTestHAR(legacyRecorderName, nil, entry)
	browser := mergeTestHAR("WebInspector", nil, entry)
	_, _, err := MergeHARs([]MergeInput{{Name: "browser.har", Data: browser}, {Name: "old.har", Data: legacy}})
	if err == nil || !strings.Contains(err.Error(), `"old.har"`) {
		t.Fatalf("err = %v, want the older-recorder file named", err)
	}
	if _, _, err := MergeHARs([]MergeInput{{Name: "a.har", Data: legacy}, {Name: "b.har", Data: mergeTestHAR(legacyRecorderName, nil, entry)}}); err != nil {
		t.Fatalf("two older-recorder files: %v", err)
	}
}

func TestMergeHARsToleratesMalformedPagesAndBorrowedTimes(t *testing.T) {
	badPages := []byte(`{"log":{"version":"1.2","pages":[null,"x"],"entries":[{"startedDateTime":"2026-12-19T10:00:01Z","request":{"method":"GET","url":"https://app.example.test/a"},"response":{"status":200}}]}}`)
	notArray := []byte(`{"log":{"version":"1.2","pages":{"id":"p"},"entries":[{"startedDateTime":"2026-12-19T10:00:02Z","request":{"method":"GET","url":"https://app.example.test/b"},"response":{"status":200}}]}}`)
	if _, _, err := MergeHARs([]MergeInput{{Name: "a.har", Data: badPages}, {Name: "b.har", Data: notArray}}); err != nil {
		t.Fatalf("malformed pages refused: %v", err)
	}
	// /poll in b.har has no time of its own; it borrows /a's and must not be
	// taken for a.har's /poll at that time.
	first := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a"},
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/poll"})
	second := mergeTestHAR("Recorder", nil,
		mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a2"},
		mergeTestEntry{Started: "unknown", Method: "GET", URL: "https://app.example.test/poll"})
	_, report, err := MergeHARs([]MergeInput{{Name: "a.har", Data: first}, {Name: "b.har", Data: second}})
	if err != nil || report.DuplicatesDropped != 0 {
		t.Fatalf("err=%v dropped=%d, want no duplicate from a borrowed time", err, report.DuplicatesDropped)
	}
}

func TestMergeSourceNameKeepsAnExtension(t *testing.T) {
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{"orders.har"}, "orders.har"},
		{[]string{"orders.har", "b.har"}, "orders and 1 more.har"},
		{[]string{"capture.HAR.zip", "b.har", "c.har"}, "capture and 2 more.har"},
		{[]string{".har", "b.har"}, "capture and 1 more.har"},
	} {
		if got := MergeSourceName(tc.names); got != tc.want {
			t.Fatalf("MergeSourceName(%q) = %q, want %q", tc.names, got, tc.want)
		}
	}
}

func TestMergeHARsUntimedRequestsAreNeverDuplicatesAndBareRootsKeepTheirCreator(t *testing.T) {
	status := `{"request":{"method":"GET","url":"https://app.example.test/status"},"response":{"status":200}}`
	a := []byte(`{"log":{"version":"1.2","entries":[` + status + `]}}`)
	b := []byte(`{"log":{"version":"1.2","entries":[` + status + `]}}`)
	data, report, err := MergeHARs([]MergeInput{{Name: "a.har", Data: a}, {Name: "b.har", Data: b}})
	if err != nil || report.DuplicatesDropped != 0 || len(decodeMerged(t, data).Log.Entries) != 2 {
		t.Fatalf("err=%v dropped=%d, want both untimed requests kept", err, report.DuplicatesDropped)
	}
	bareLegacy := []byte(`{"creator":{"name":"` + legacyRecorderName + `"},"entries":[` + status + `]}`)
	browser := mergeTestHAR("WebInspector", nil, mergeTestEntry{Started: "2026-12-19T10:00:01Z", Method: "GET", URL: "https://app.example.test/a"})
	if _, _, err := MergeHARs([]MergeInput{{Name: "browser.har", Data: browser}, {Name: "bare.har", Data: bareLegacy}}); err == nil || !strings.Contains(err.Error(), `"bare.har"`) {
		t.Fatalf("err = %v, want the bare-root recorder capture refused by name", err)
	}
}

// Two bare-root APEX Load Recorder captures merge into a log that still names
// the recorder, so the converter reads their bodies the recorder's way (here,
// a recorder's synthesized HTTP version is not taken as observed).
func TestMergeHARsBareRootRecorderCapturesStayRecorderCaptures(t *testing.T) {
	entry := func(started, path string) string {
		return `{"startedDateTime":"` + started + `","request":{"method":"GET","url":"https://app.example.test` + path + `","httpVersion":"HTTP/1.1","headers":[]},` +
			`"response":{"status":200,"httpVersion":"HTTP/1.1","headers":[],"content":{"mimeType":"application/json","text":"{}"}}}`
	}
	creator := `{"name":"` + legacyRecorderName + `","version":"2.0"}`
	bare := []byte(`{"creator":` + creator + `,"entries":[` + entry("2026-12-19T10:00:00Z", "/a") + `]}`)
	single := []byte(`{"creator":` + creator + `,` + strings.TrimPrefix(entry("2026-12-19T10:00:01Z", "/b"), "{"))
	data, _, err := MergeHARs([]MergeInput{{Name: "a.har", Data: bare}, {Name: "b.har", Data: single}})
	if err != nil {
		t.Fatal(err)
	}
	var merged struct {
		Log struct {
			Version string `json:"version"`
			Creator struct {
				Name string `json:"name"`
			} `json:"creator"`
			Entries []json.RawMessage `json:"entries"`
		} `json:"log"`
	}
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	if merged.Log.Creator.Name != legacyRecorderName || merged.Log.Version != "1.2" || len(merged.Log.Entries) != 2 {
		t.Fatalf("merged log = %s, want the recorder creator, version 1.2 and both entries", data)
	}
	versions := func(content []byte) []string {
		t.Helper()
		result, err := sample.Convert(sample.ImportRequest{Format: "har", Content: string(content)})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, action := range result.Script.Actions {
			got = append(got, action.HTTPVersion.Value())
		}
		return got
	}
	if got := versions(data); len(got) != 2 || got[0] != "" || got[1] != "" {
		t.Fatalf("merged recorder capture versions = %q, want none taken as observed", got)
	}
	// Control: the same requests from another tool keep their version.
	other := []byte(strings.Replace(string(data), legacyRecorderName, "WebInspector", 1))
	if got := versions(other); len(got) != 2 || got[0] != "1.1" || got[1] != "1.1" {
		t.Fatalf("non-recorder capture versions = %q, want 1.1 for both", got)
	}
}
