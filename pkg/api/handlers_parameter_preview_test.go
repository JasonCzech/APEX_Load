package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

func TestParameterPreviewEngineSemantics(t *testing.T) {
	for _, test := range []struct {
		name                        string
		parameter                   dsl.Parameter
		user, iteration, occurrence int
		want                        string
		masked                      bool
	}{
		{"iteration", dsl.Parameter{Name: "iteration", Type: "current_iteration"}, 1, 3, 1, "3", false},
		{"user", dsl.Parameter{Name: "user", Type: "vuser_id"}, 4, 1, 1, "4", false},
		{"once", dsl.Parameter{Name: "counter", Type: "counter", Start: 7, Step: 2, Update: "once"}, 1, 5, 1, "7", false},
		{"occurrence", dsl.Parameter{Name: "counter", Type: "counter", Start: 7, Step: 2, Update: "each_occurrence"}, 1, 1, 3, "11", false},
		{"credential", dsl.Parameter{Name: "password", Type: "list", Values: []string{"literal-preview-password"}}, 1, 1, 1, "literal-preview-password", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, _ := json.Marshal(parameterPreviewRequest{Parameters: []dsl.Parameter{test.parameter}, Name: test.parameter.Name, VUser: test.user, Iteration: test.iteration, Occurrence: test.occurrence})
			response := httptest.NewRecorder()
			(&Server{}).handlePreviewParameter(response, httptest.NewRequest("POST", "/api/v1/dsl/parameter-preview", bytes.NewReader(body)))
			if response.Code != 200 {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			var result parameterPreviewResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if !result.Resolved || result.Value != test.want || result.Masked != test.masked {
				t.Fatalf("unexpected preview: %+v", result)
			}
		})
	}
}

func TestParameterPreviewInlineAllocationAndExternalBoundary(t *testing.T) {
	request := parameterPreviewRequest{Name: "user", VUser: 2, Iteration: 2, Occurrence: 1,
		Parameters:  []dsl.Parameter{{Name: "user", Type: "file", DataSource: "users", Column: "id", BlockSize: 2}},
		DataSources: []dsl.DataSource{{Name: "users", Type: "csv", FirstRowHeader: true, InlineData: "id\na\nb\nc\nd\n"}},
	}
	call := func() (int, parameterPreviewResponse) {
		body, _ := json.Marshal(request)
		response := httptest.NewRecorder()
		(&Server{}).handlePreviewParameter(response, httptest.NewRequest("POST", "/api/v1/dsl/parameter-preview", bytes.NewReader(body)))
		var result parameterPreviewResponse
		_ = json.Unmarshal(response.Body.Bytes(), &result)
		return response.Code, result
	}
	if status, result := call(); status != 200 || result.Value != "d" {
		t.Fatalf("allocation: %d %+v", status, result)
	}
	request.DataSources[0].InlineData = ""
	request.DataSources[0].Path = "/etc/passwd"
	if status, result := call(); status != 200 || result.Resolved || result.Value != "" {
		t.Fatalf("external source must not be opened: %d %+v", status, result)
	}
	request.VUser = 0
	if status, _ := call(); status != 400 {
		t.Fatalf("zero user accepted: %d", status)
	}
	request.VUser = 1
	request.Parameters[0].SameLineAs = "user"
	if status, _ := call(); status != 400 {
		t.Fatalf("cycle accepted: %d", status)
	}
}

func TestParameterPreviewRejectsInvalidAndOversizedGeneration(t *testing.T) {
	for _, parameter := range []dsl.Parameter{
		{Name: "value", Type: "random_string", Length: 4097},
		{Name: "value", Type: "counter", PadWidth: 4097},
		{Name: "value", Type: "random_string", Length: -1},
		{Name: "value", Type: "unsupported"},
		{Name: "value", Type: "date_time", Format: strings.Repeat("x", 4097)},
	} {
		body, _ := json.Marshal(parameterPreviewRequest{Parameters: []dsl.Parameter{parameter}, Name: "value", VUser: 1, Iteration: 1, Occurrence: 1})
		response := httptest.NewRecorder()
		(&Server{}).handlePreviewParameter(response, httptest.NewRequest("POST", "/api/v1/dsl/parameter-preview", bytes.NewReader(body)))
		if response.Code != 400 {
			t.Fatalf("accepted invalid parameter %+v: %s", parameter, response.Body.String())
		}
	}
}

func TestHandlePreviewParameterAllocation(t *testing.T) {
	srv := NewServer(ServerConfig{})
	usersSource := dsl.DataSource{
		Name:           "users",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "id\n1\n2\n3\n4\n5\n",
	}
	uniqueFileParam := dsl.Parameter{
		Name:       "user",
		Type:       "file",
		DataSource: "users",
		Column:     "id",
		Selection:  "unique",
		BlockSize:  2,
	}

	for _, test := range []struct {
		name         string
		body         parameterAllocationPreviewRequest
		wantStatus   int
		wantAlloc    []engine.ParameterAllocationPreview
		wantErrMatch string
	}{
		{
			name: "no unique parameters returns empty array",
			body: parameterAllocationPreviewRequest{
				Parameters: []dsl.Parameter{{Name: "seq", Type: "file", DataSource: "users", Column: "id", Selection: "sequential"}},
				DataSources: []dsl.DataSource{
					usersSource,
				},
				VUsers: 2,
			},
			wantStatus: http.StatusOK,
			wantAlloc:  []engine.ParameterAllocationPreview{},
		},
		{
			name: "unique file parameter within row capacity",
			body: parameterAllocationPreviewRequest{
				Parameters:  []dsl.Parameter{uniqueFileParam},
				DataSources: []dsl.DataSource{usersSource},
				VUsers:      2,
			},
			wantStatus: http.StatusOK,
			wantAlloc: []engine.ParameterAllocationPreview{
				{Name: "user", Rows: 5, BlockSize: 2, Population: 2},
			},
		},
		{
			name: "unique file parameter insufficient rows returns 400",
			body: parameterAllocationPreviewRequest{
				Parameters:  []dsl.Parameter{uniqueFileParam},
				DataSources: []dsl.DataSource{usersSource},
				VUsers:      4,
			},
			wantStatus:   http.StatusBadRequest,
			wantErrMatch: "insufficient unique rows",
		},
		{
			name: "unique counter reports block size",
			body: parameterAllocationPreviewRequest{
				Parameters: []dsl.Parameter{{
					Name:      "seq_id",
					Type:      "counter",
					Start:     1,
					Step:      1,
					Selection: "unique",
					BlockSize: 100,
				}},
				VUsers: 2,
			},
			wantStatus: http.StatusOK,
			wantAlloc: []engine.ParameterAllocationPreview{
				{Name: "seq_id", BlockSize: 100, Population: 2},
			},
		},
		{
			name: "unreferenced malformed data source is ignored",
			body: parameterAllocationPreviewRequest{
				Parameters: []dsl.Parameter{uniqueFileParam},
				DataSources: []dsl.DataSource{
					usersSource,
					{Name: "unused_broken", Type: "xml", Path: "/does/not/exist"},
				},
				VUsers: 2,
			},
			wantStatus: http.StatusOK,
			wantAlloc: []engine.ParameterAllocationPreview{
				{Name: "user", Rows: 5, BlockSize: 2, Population: 2},
			},
		},
		{
			name: "referenced path-only source requires embedded data rows",
			body: parameterAllocationPreviewRequest{
				Parameters: []dsl.Parameter{uniqueFileParam},
				DataSources: []dsl.DataSource{
					{Name: "users", Type: "csv", Path: "/etc/passwd", InlineData: "  \n\t"},
				},
				VUsers: 2,
			},
			wantStatus:   http.StatusBadRequest,
			wantErrMatch: "requires embedded data rows",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := json.Marshal(test.body)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-allocation-preview", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.mux.ServeHTTP(rec, req)
			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, test.wantStatus, rec.Body.String())
			}
			if test.wantStatus == http.StatusOK {
				var got parameterAllocationPreviewResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("unmarshal response: %v; body=%s", err, rec.Body.String())
				}
				if got.Allocation == nil || !reflect.DeepEqual(got.Allocation, test.wantAlloc) {
					t.Fatalf("allocation = %#v, want %#v", got.Allocation, test.wantAlloc)
				}
				return
			}
			if test.wantErrMatch != "" && !strings.Contains(rec.Body.String(), test.wantErrMatch) {
				t.Fatalf("error body %q missing %q", rec.Body.String(), test.wantErrMatch)
			}
		})
	}
}

func TestParameterPreviewsAndClonesHonorJaggedColumnRowCounts(t *testing.T) {
	srv := NewServer(ServerConfig{MaxConcurrent: 1, Addr: ":0"})
	mergedSource := dsl.DataSource{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "username,region\nu1,US\nu2,CA\nu3,\nu4,\n",
		ColumnRowCounts: map[string]int{
			"username": 4,
			"region":   2,
		},
	}

	// Iteration 3 wraps region back to row 1 ("US") while username advances to row 3 ("u3").
	for _, tc := range []struct {
		param string
		iter  int
		want  string
	}{
		{param: "username", iter: 3, want: "u3"},
		{param: "region", iter: 3, want: "US"},
	} {
		raw, err := json.Marshal(parameterPreviewRequest{
			Parameters: []dsl.Parameter{
				{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "sequential"},
				{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", OnExhaustion: "wrap"},
			},
			DataSources: []dsl.DataSource{mergedSource},
			Name:        tc.param,
			VUser:       1,
			Iteration:   tc.iter,
			Occurrence:  1,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-preview", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", tc.param, rec.Code, rec.Body.String())
		}
		var got parameterPreviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.Resolved || got.Value != tc.want {
			t.Fatalf("%s iter %d = %+v, want %q", tc.param, tc.iter, got, tc.want)
		}
	}

	// Empty default ("") and mixed-case ("CSV", " DAT ") inline delimited types resolve cleanly in parameter-preview.
	for _, rawType := range []string{"", "CSV", " DAT "} {
		variantSource := mergedSource
		variantSource.Type = rawType
		raw, err := json.Marshal(parameterPreviewRequest{
			Parameters: []dsl.Parameter{
				{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", OnExhaustion: "wrap"},
			},
			DataSources: []dsl.DataSource{variantSource},
			Name:        "region",
			VUser:       1,
			Iteration:   3,
			Occurrence:  1,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-preview", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("source.Type=%q status = %d body=%s", rawType, rec.Code, rec.Body.String())
		}
		var got parameterPreviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.Resolved || got.Value != "US" {
			t.Fatalf("source.Type=%q = %+v, want Resolved=true Value=\"US\"", rawType, got)
		}
	}

	// Values-overridden file/list parameters preview their inline Values even if residual DataSource
	// points to a deleted source, external file, or linked data_pool.
	for _, tc := range []struct {
		name  string
		param dsl.Parameter
		want  string
	}{
		{
			name:  "file override with deleted residual source",
			param: dsl.Parameter{Name: "alt_user", Type: "file", Values: []string{"ov_u1", "ov_u2"}, DataSource: "deleted_users", Column: ""},
			want:  "ov_u2",
		},
		{
			name:  "list override with linked data_pool residual source",
			param: dsl.Parameter{Name: "alt_pool", Type: "list", Values: []string{"ov_p1", "ov_p2"}, DataSource: "linked_pool", Column: ""},
			want:  "ov_p2",
		},
		{
			name:  "omitted type dataset-backed parameter",
			param: dsl.Parameter{Name: "omitted_region", Type: "", DataSource: "merged_parameters", Column: "region", Selection: "sequential", OnExhaustion: "wrap"},
			want:  "CA",
		},
	} {
		raw, err := json.Marshal(parameterPreviewRequest{
			Parameters: []dsl.Parameter{tc.param},
			DataSources: []dsl.DataSource{
				mergedSource,
				{Name: "linked_pool", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1"},
				{Name: "external_only", Type: "csv", Path: "external.csv"},
			},
			Name:       tc.param.Name,
			VUser:      1,
			Iteration:  2,
			Occurrence: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		srv.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-preview", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", tc.name, rec.Code, rec.Body.String())
		}
		var got parameterPreviewResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.Resolved || got.Value != tc.want {
			t.Fatalf("%s = %+v, want Resolved=true Value=%q", tc.name, got, tc.want)
		}
	}

	// Allocation preview reports 4 rows for username and 2 rows for region (including omitted Type=""),
	// while ignoring residual DataSource / Selection / BlockSize on non-row parameters.
	allocRaw, err := json.Marshal(parameterAllocationPreviewRequest{
		Parameters: []dsl.Parameter{
			{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "unique", AutoAllocate: true, Update: "once"},
			{Name: "region", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "unique", AutoAllocate: true, Update: "once"},
			{Name: "omitted_region", Type: "", DataSource: "merged_parameters", Column: "region", Selection: "unique", Update: "once"},
			{Name: "seq_counter", Type: "counter", DataSource: "linked_pool", Selection: "unique", BlockSize: 10, Step: 1, Update: "each_iteration"},
			{Name: "req_uuid", Type: "uuid", DataSource: "linked_pool", Selection: "unique", BlockSize: 2},
			{Name: "lg_host", Type: "host", Values: []string{"edge.example.test"}, DataSource: "linked_pool", Selection: "unique", BlockSize: 2},
		},
		DataSources: []dsl.DataSource{
			mergedSource,
			{Name: "linked_pool", Type: "data_pool", PoolID: "pool-1"},
		},
		VUsers:     2,
		Iterations: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	allocRec := httptest.NewRecorder()
	srv.mux.ServeHTTP(allocRec, httptest.NewRequest(http.MethodPost, "/api/v1/dsl/parameter-allocation-preview", bytes.NewReader(allocRaw)))
	if allocRec.Code != http.StatusOK {
		t.Fatalf("allocation status = %d body=%s", allocRec.Code, allocRec.Body.String())
	}
	var allocGot parameterAllocationPreviewResponse
	if err := json.Unmarshal(allocRec.Body.Bytes(), &allocGot); err != nil {
		t.Fatal(err)
	}
	wantAlloc := []engine.ParameterAllocationPreview{
		{Name: "username", Rows: 4, BlockSize: 1, Population: 2},
		{Name: "region", Rows: 2, BlockSize: 1, Population: 2},
		{Name: "omitted_region", Rows: 2, BlockSize: 1, Population: 2},
		{Name: "seq_counter", BlockSize: 10, Population: 2},
	}
	if !reflect.DeepEqual(allocGot.Allocation, wantAlloc) {
		t.Fatalf("allocation = %#v, want %#v", allocGot.Allocation, wantAlloc)
	}

	// Clone helpers deep-copy ColumnRowCounts so mutating clones cannot mutate source state.
	cloned := cloneDataSources([]dsl.DataSource{mergedSource})
	cloned[0].ColumnRowCounts["region"] = 99
	if mergedSource.ColumnRowCounts["region"] != 2 {
		t.Fatalf("cloneDataSources aliased ColumnRowCounts: %#v", mergedSource.ColumnRowCounts)
	}
	jsonlFieldsSource := dsl.DataSource{
		Name:       "jsonl_fields",
		Type:       "jsonl",
		Fields:     map[string]string{"email": "$.user.email", "role": "$.meta.role"},
		InlineData: "{\"user\":{\"email\":\"a@example.test\"},\"meta\":{\"role\":\"admin\"}}\n",
	}
	summaryCloned := cloneParameterSummaryDataSources([]dsl.DataSource{mergedSource, jsonlFieldsSource})
	summaryCloned[0].ColumnRowCounts["username"] = 99
	summaryCloned[1].Fields["email"] = "$.mutated"
	if mergedSource.ColumnRowCounts["username"] != 4 {
		t.Fatalf("cloneParameterSummaryDataSources aliased ColumnRowCounts: %#v", mergedSource.ColumnRowCounts)
	}
	if jsonlFieldsSource.Fields["email"] != "$.user.email" {
		t.Fatalf("cloneParameterSummaryDataSources aliased Fields: %#v", jsonlFieldsSource.Fields)
	}
	summarized := summarizeParameterDataSources(cloneParameterSummaryDataSources([]dsl.DataSource{
		mergedSource,
		{Name: "events", Type: "jsonl", Columns: []string{" token ", "token", ""}, ColumnRowCounts: map[string]int{"token": 1}, InlineData: "{\"token\":\"t1\",\"env\":\"prod\"}\n{\"token\":\"t2\",\"env\":\"stage\"}\n"},
		{Name: "linked_pool", Type: dsl.DataSourceTypeDataPool, PoolID: "p1", ColumnRowCounts: map[string]int{"ignored": 1}, InlineData: "ignored\n1\n2\n"},
		{Name: "blank_header", Type: "csv", FirstRowHeader: true, Columns: []string{"stale_a", "stale_b"}, InlineData: ",,\n1,2,3\n"},
		{Name: "jsonl_fields", Type: "jsonl", Fields: map[string]string{" email ": "$.user.email", "email": "$.alt.email", "role": "$.meta.role"}, ColumnRowCounts: map[string]int{"email": 1}, InlineData: "{\"user\":{\"email\":\"a@example.test\"},\"meta\":{\"role\":\"admin\"}}\n"},
	}))
	if len(summarized) != 5 ||
		summarized[0].RowCount != 4 ||
		!reflect.DeepEqual(summarized[0].Columns, []string{"username", "region"}) ||
		!reflect.DeepEqual(summarized[0].ColumnRowCounts, map[string]int{"username": 4, "region": 2}) {
		t.Fatalf("summarizeParameterDataSources[0] = %#v, want Columns=[username region], RowCount=4, ColumnRowCounts={username:4,region:2}", summarized[0])
	}
	if summarized[1].RowCount != 2 || !reflect.DeepEqual(summarized[1].Columns, []string{"token"}) || summarized[1].ColumnRowCounts != nil {
		t.Fatalf("summarizeParameterDataSources[1] jsonl = %#v, want deduplicated Columns=[token] RowCount=2 ColumnRowCounts=nil", summarized[1])
	}
	if summarized[2].RowCount != 0 || summarized[2].ColumnRowCounts != nil {
		t.Fatalf("summarizeParameterDataSources[2] data_pool = %#v, want RowCount=0 ColumnRowCounts=nil", summarized[2])
	}
	if len(summarized[3].Columns) != 0 {
		t.Fatalf("summarizeParameterDataSources[3] blank_header = %#v, want empty Columns without stale fallback", summarized[3])
	}
	if summarized[4].RowCount != 1 || !reflect.DeepEqual(summarized[4].Columns, []string{"email", "role"}) || summarized[4].ColumnRowCounts != nil {
		t.Fatalf("summarizeParameterDataSources[4] jsonl_fields = %#v, want deduplicated Columns=[email role] RowCount=1 ColumnRowCounts=nil", summarized[4])
	}
	summarized[0].ColumnRowCounts["region"] = 77
	if mergedSource.ColumnRowCounts["region"] != 2 {
		t.Fatalf("summarizeParameterDataSources aliased ColumnRowCounts: %#v", mergedSource.ColumnRowCounts)
	}

	// End-to-end GET /api/v1/tests/{id}/groups/{group}/parameters preserves Fields-derived JSONL columns and jagged ColumnRowCounts.
	storedGroupScript := httpScript("jagged-group-script", "Jagged Group Script")
	storedGroupScript.DataSources = []dsl.DataSource{
		mergedSource,
		jsonlFieldsSource,
	}
	storedGroupScript.Parameters = []dsl.Parameter{
		{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "sequential"},
		{Name: "email", Type: "file", DataSource: "jsonl_fields", Column: "email", Selection: "sequential"},
	}
	srv.runner.StoreScript(storedGroupScript)
	createdTest, err := srv.runner.CreateTest(CreateTestRequest{
		Name:     "jagged-group-params",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: "jagged-group-script",
			VUsers:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}
	groupRec := httptest.NewRecorder()
	srv.mux.ServeHTTP(groupRec, httptest.NewRequest(http.MethodGet, "/api/v1/tests/"+createdTest.ID+"/groups/Buyers/parameters", nil))
	if groupRec.Code != http.StatusOK {
		t.Fatalf("GET group parameters = %d body=%s", groupRec.Code, groupRec.Body.String())
	}
	var groupView TestGroupParametersView
	if err := json.Unmarshal(groupRec.Body.Bytes(), &groupView); err != nil {
		t.Fatal(err)
	}
	if len(groupView.DataSources) != 2 ||
		!reflect.DeepEqual(groupView.DataSources[0].Columns, []string{"username", "region"}) ||
		!reflect.DeepEqual(groupView.DataSources[0].ColumnRowCounts, map[string]int{"username": 4, "region": 2}) ||
		!reflect.DeepEqual(groupView.DataSources[1].Columns, []string{"email", "role"}) {
		t.Fatalf("GET group parameters data_sources = %#v, want merged_parameters and jsonl_fields columns preserved", groupView.DataSources)
	}
}

func TestUpdateTestGroupParametersReorderingAlignsCredentialTargetLocators(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	const (
		badgeCred = "opaque-cred-98765"
		dsCred    = "opaque-ds-cred-54321"
	)

	script := httpScript("group-cred-locator-script", "Group Cred Locator Script")
	script.DataSources = []dsl.DataSource{
		{Name: "users", Type: "csv", FirstRowHeader: true, InlineData: "username\nalice\nbob\n"},
		{Name: "creds", Type: "csv", FirstRowHeader: true, InlineData: "val\n" + dsCred + "\n"},
	}
	script.Parameters = []dsl.Parameter{
		{Name: "username", Type: "list", Selection: "sequential", Values: []string{"alice"}},
		{Name: "badge_code", Type: "list", Selection: "sequential", DataSource: "users", Column: "username", Values: []string{badgeCred}},
		{Name: "p_val", Type: "file", Selection: "sequential", DataSource: "creds", Column: "val"},
	}
	script.Metadata = &dsl.ScriptMetadata{
		Import: &dsl.ImportMetadata{
			Source: "har",
			Preserved: map[string]any{
				dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve,
				dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
					map[string]any{"field": "parameters[1].values", "index": 1},
					map[string]any{"field": "data_sources[1].inline_data", "index": 1, "pointer": "val"},
				},
			},
		},
	}
	server.runner.StoreScript(script)

	created, err := server.runner.CreateTest(CreateTestRequest{
		Name:     "group-cred-locator-test",
		Duration: "1m",
		Groups: []CreateGroupEntry{{
			Name:     "Buyers",
			ScriptID: script.ID,
			VUsers:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateTest: %v", err)
	}

	initialView, err := server.runner.GetTestGroupParametersView(created.ID, "Buyers")
	if err != nil {
		t.Fatalf("GetTestGroupParametersView: %v", err)
	}
	if len(initialView.Parameters) != 3 ||
		!reflect.DeepEqual(initialView.Parameters[0].Values, []string{"alice"}) ||
		!reflect.DeepEqual(initialView.Parameters[1].Values, []string{maskedScriptSecret}) {
		t.Fatalf("initial projected parameters = %#v, want alice unmasked and badge_code masked", initialView.Parameters)
	}

	// Swap [badge_code, username], edit username.Selection, and rebind p_val onto users.username:
	// badge_code.Values stays masked at index 0, creds.val stays masked at data_sources[1], and users.username ("alice","bob") must NOT be tainted.
	reordered := []dsl.Parameter{
		initialView.Parameters[1],
		{Name: "username", Type: "list", Selection: "random", Values: []string{"alice"}},
		{Name: "p_val", Type: "file", Selection: "sequential", DataSource: "users", Column: "username"},
	}
	putBody, err := json.Marshal(map[string]any{
		"expected_revision": initialView.Revision,
		"parameters":        reordered,
	})
	if err != nil {
		t.Fatal(err)
	}
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/tests/"+created.ID+"/groups/Buyers/parameters", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	server.mux.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT group parameters = %d body=%s", putRec.Code, putRec.Body.String())
	}
	if strings.Contains(putRec.Body.String(), badgeCred) {
		t.Fatalf("PUT response leaked %q: %s", badgeCred, putRec.Body.String())
	}

	afterView, err := server.runner.GetTestGroupParametersView(created.ID, "Buyers")
	if err != nil {
		t.Fatalf("GetTestGroupParametersView after reorder: %v", err)
	}
	if len(afterView.Parameters) != 3 ||
		afterView.Parameters[0].Name != "badge_code" ||
		!reflect.DeepEqual(afterView.Parameters[0].Values, []string{maskedScriptSecret}) ||
		afterView.Parameters[1].Name != "username" ||
		!reflect.DeepEqual(afterView.Parameters[1].Values, []string{"alice"}) {
		t.Fatalf("projected parameters after reorder = %#v, want badge_code masked and username=alice", afterView.Parameters)
	}

	updatedTest, ok := server.runner.GetTest(created.ID)
	if !ok {
		t.Fatal("GetTest returned false")
	}
	vals, err := engine.ImportedCredentialValues(updatedTest.Groups[0].script)
	if err != nil {
		t.Fatalf("ImportedCredentialValues(updated group script): %v", err)
	}
	if !reflect.DeepEqual(vals, []string{badgeCred, dsCred}) && !reflect.DeepEqual(vals, []string{dsCred, badgeCred}) {
		t.Fatalf("ImportedCredentialValues = %#v, want {%q, %q} without tainting users.username", vals, badgeCred, dsCred)
	}
	maskedUpdated := maskScriptSecrets(updatedTest.Groups[0].script)
	if !strings.Contains(maskedUpdated.DataSources[0].InlineData, "alice") || !strings.Contains(maskedUpdated.DataSources[0].InlineData, "bob") {
		t.Fatalf("users.username was falsely tainted and masked: %q", maskedUpdated.DataSources[0].InlineData)
	}
	if strings.Contains(maskedUpdated.DataSources[1].InlineData, dsCred) {
		t.Fatalf("creds.val leaked %q: %q", dsCred, maskedUpdated.DataSources[1].InlineData)
	}
}
