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
