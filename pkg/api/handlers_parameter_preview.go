package api

import (
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
)

// This preview accepts only caller-supplied inline data. It never resolves host
// paths, storage references, secrets, environment variables, or network targets.
type parameterPreviewRequest struct {
	Parameters  []dsl.Parameter  `json:"parameters"`
	DataSources []dsl.DataSource `json:"data_sources"`
	Name        string           `json:"name"`
	VUser       int              `json:"vuser"`
	Iteration   int              `json:"iteration"`
	Occurrence  int              `json:"occurrence"`
}

type parameterPreviewResponse struct {
	Value    string `json:"value"`
	Resolved bool   `json:"resolved"`
	Masked   bool   `json:"masked"`
	Note     string `json:"note"`
}

func (s *Server) handlePreviewParameter(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var req parameterPreviewRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.VUser < 1 || req.VUser > 100000 || req.Iteration < 1 || req.Iteration > 1000 || req.Occurrence < 1 || req.Occurrence > 100 || len(req.Parameters) > 128 || len(req.DataSources) > 128 {
		writeError(w, http.StatusBadRequest, "Preview supports virtual users 1–100000, iterations 1–1000, occurrences 1–100, and up to 128 parameters and sources.")
		return
	}
	byName := make(map[string]dsl.Parameter)
	for _, parameter := range req.Parameters {
		parameter.Type = dsl.CanonicalParameterType(parameter.Type)
		name := strings.ToLower(strings.TrimSpace(parameter.Name))
		if _, exists := byName[name]; exists {
			writeError(w, http.StatusBadRequest, "Duplicate parameter names.")
			return
		}
		byName[name] = parameter
	}
	needed := make(map[string]bool)
	name := strings.ToLower(strings.TrimSpace(req.Name))
	for name != "" {
		if needed[name] {
			writeError(w, http.StatusBadRequest, "Circular same-row parameter reference.")
			return
		}
		parameter, exists := byName[name]
		if !exists {
			writeError(w, http.StatusBadRequest, "Parameter reference not found.")
			return
		}
		if parameter.Type == "host" {
			writeJSON(w, http.StatusOK, parameterPreviewResponse{Note: "Host values are supplied by the execution host and cannot be previewed here."})
			return
		}
		if dsl.AutoAllocatesUniqueRows(parameter) {
			writeJSON(w, http.StatusOK, parameterPreviewResponse{Note: "Unique rows are allocated to each virtual user when a run starts, from its virtual user count and iterations, so this preview cannot show which rows a virtual user receives. Set a block size to preview a fixed block."})
			return
		}
		needed[name] = true
		name = strings.ToLower(strings.TrimSpace(parameter.SameLineAs))
	}
	if len(needed) == 0 {
		writeError(w, http.StatusBadRequest, "Select a parameter.")
		return
	}
	parameters := make([]dsl.Parameter, 0, len(needed))
	sourceNames := make(map[string]bool)
	for _, parameter := range req.Parameters {
		if needed[strings.ToLower(strings.TrimSpace(parameter.Name))] {
			if parameter.Length > 4096 || parameter.PadWidth > 4096 || len(parameter.Format) > 4096 {
				writeError(w, http.StatusBadRequest, "Preview output length, padding, and date/time layouts are limited to 4096 bytes.")
				return
			}
			parameter.Type = dsl.CanonicalParameterType(parameter.Type)
			if parameter.Type == "" {
				if len(parameter.Values) == 0 && strings.TrimSpace(parameter.DataSource) != "" {
					parameter.Type = "file"
				} else {
					parameter.Type = "list"
				}
			}
			parameters = append(parameters, parameter)
			if len(parameter.Values) == 0 && (parameter.Type == "file" || parameter.Type == "list") && strings.TrimSpace(parameter.DataSource) != "" {
				sourceNames[strings.ToLower(strings.TrimSpace(parameter.DataSource))] = true
			}
		}
	}
	sources := make([]dsl.DataSource, 0, len(sourceNames))
	for _, source := range req.DataSources {
		if !sourceNames[strings.ToLower(strings.TrimSpace(source.Name))] {
			continue
		}
		if source.IsDataPoolLink() {
			// This route has no project, so it must not read data pool rows.
			writeJSON(w, http.StatusOK, parameterPreviewResponse{Note: "Data pool rows are not loaded in this preview. Replay the script to see the values a run reads."})
			return
		}
		if source.IsLiveTableLink() {
			writeJSON(w, http.StatusOK, parameterPreviewResponse{Note: "Live table rows are not loaded in this preview. Replay the script to see the values a run reads."})
			return
		}
		if source.InlineData == "" && (source.Path != "" || source.StorageRef != "" || source.StagedAsset != "") {
			writeJSON(w, http.StatusOK, parameterPreviewResponse{Note: "External dataset is not loaded. Attach an inline copy to preview; generator availability remains an execution preflight check."})
			return
		}
		switch strings.ToLower(strings.TrimSpace(source.Type)) {
		case "", "csv", "dat":
		default:
			writeError(w, http.StatusBadRequest, "Only inline CSV and DAT sources can be previewed.")
			return
		}
		source.Path, source.StorageRef, source.StagedAsset = "", "", ""
		sources = append(sources, source)
	}
	script := &dsl.Script{Name: "Parameter preview", Version: "1", Protocol: "http", Config: dsl.DefaultScriptConfig(), Parameters: parameters, DataSources: sources}
	// Reject every validation failure except the two intentional omissions in this actionless preview.
	for _, issue := range dsl.ValidateScriptIssues(script) {
		if issue != "script must have at least one action" && issue != "config.base_url is empty" {
			writeError(w, http.StatusBadRequest, "Parameter or dataset configuration is invalid. Validate the script to review the field errors.")
			return
		}
	}
	provider, err := engine.NewDataProvider(sources)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Dataset could not be parsed for preview.")
		return
	}
	runtime := engine.NewParameterRuntime(parameters, provider, req.VUser-1)
	runtime.Prime()
	for iteration := 1; iteration < req.Iteration; iteration++ {
		if r.Context().Err() != nil {
			return
		}
		runtime.RefreshIteration()
	}
	var value string
	var resolved bool
	for occurrence := 0; occurrence < req.Occurrence; occurrence++ {
		value, resolved = runtime.ResolveNamed(req.Name)
	}
	writeJSON(w, http.StatusOK, parameterPreviewResponse{Value: value, Resolved: resolved, Masked: false, Note: "Engine preview for one isolated virtual user in an unsharded dataset. Time and unseeded random values vary; concurrent row reservations and earlier each-occurrence references are not simulated."})
}

// The allocation preview accepts only caller-supplied inline data, like the
// value preview: it never opens host paths, storage references or secrets.
type parameterAllocationPreviewRequest struct {
	Parameters  []dsl.Parameter  `json:"parameters"`
	DataSources []dsl.DataSource `json:"data_sources"`
	VUsers      int              `json:"vusers"`
	Iterations  int              `json:"iterations"` // 0 = duration run
}

type parameterAllocationPreviewResponse struct {
	Allocation []engine.ParameterAllocationPreview `json:"allocation"`
}

func (s *Server) handlePreviewParameterAllocation(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var req parameterAllocationPreviewRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.VUsers < 1 || req.VUsers > 100000 || req.Iterations < 0 || req.Iterations > 1000000 || len(req.Parameters) > 4096 || len(req.DataSources) > 1024 {
		writeError(w, http.StatusBadRequest, "Allocation preview supports 1–100000 virtual users, 0–1000000 iterations, and up to 4096 parameters and 1024 sources.")
		return
	}
	sourceNames := make(map[string]bool)
	for i := range req.Parameters {
		typ := dsl.CanonicalParameterType(req.Parameters[i].Type)
		req.Parameters[i].Type = typ
		if dsl.AllocatesUniqueRows(req.Parameters[i]) && len(req.Parameters[i].Values) == 0 && (typ == "" || typ == "file" || typ == "list") {
			if name := strings.ToLower(strings.TrimSpace(req.Parameters[i].DataSource)); name != "" {
				sourceNames[name] = true
			}
		}
	}
	sources := make([]dsl.DataSource, 0, len(sourceNames))
	for _, source := range req.DataSources {
		if !sourceNames[strings.ToLower(strings.TrimSpace(source.Name))] {
			continue
		}
		if source.IsDataPoolLink() {
			writeError(w, http.StatusBadRequest, "Allocation preview cannot read data pool rows; it needs rows stored in the script.")
			return
		}
		if source.IsLiveTableLink() {
			writeError(w, http.StatusBadRequest, "Allocation preview cannot read live table rows; it needs rows stored in the script.")
			return
		}
		if strings.TrimSpace(source.InlineData) == "" {
			writeError(w, http.StatusBadRequest, "Allocation preview requires embedded data rows.")
			return
		}
		switch strings.ToLower(strings.TrimSpace(source.Type)) {
		case "", "csv", "dat", "jsonl":
		default:
			writeError(w, http.StatusBadRequest, "Only inline CSV, DAT and JSONL sources can be previewed.")
			return
		}
		source.Path, source.StorageRef, source.StagedAsset = "", "", ""
		sources = append(sources, source)
	}
	provider, err := engine.NewDataProvider(sources)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Dataset could not be parsed for allocation preview.")
		return
	}
	_, preview, err := engine.CompileParameterAllocation(req.Parameters, provider, engine.ParameterAllocation{Population: req.VUsers, Iterations: req.Iterations})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if preview == nil {
		preview = []engine.ParameterAllocationPreview{}
	}
	writeJSON(w, http.StatusOK, parameterAllocationPreviewResponse{Allocation: preview})
}
