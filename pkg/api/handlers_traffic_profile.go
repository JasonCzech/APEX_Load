package api

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/trafficprofile"
)

const (
	trafficProfileUploadMaxBytes   = 25 << 20
	trafficProfileDeriveMaxBytes   = 8 << 20
	trafficProfileUpstreamMaxBytes = 16 << 20
	trafficProfileMaxSeries        = 100
)

type trafficProfileSourcesResponse struct {
	Sources []trafficProfileSourceCapability `json:"sources"`
	Limits  trafficProfileLimits             `json:"limits"`
}

type trafficProfileSourceCapability struct {
	Kind       string   `json:"kind"`
	Enabled    bool     `json:"enabled"`
	Configured bool     `json:"configured"`
	Formats    []string `json:"formats,omitempty"`
}

type trafficProfileLimits struct {
	UploadBytes      int64 `json:"upload_bytes"`
	DeriveBytes      int64 `json:"derive_bytes"`
	UpstreamBytes    int64 `json:"upstream_bytes"`
	PointsPerSeries  int   `json:"points_per_series"`
	PointsPerProfile int   `json:"points_per_profile"`
}

func currentTrafficProfileLimits() trafficProfileLimits {
	return trafficProfileLimits{
		UploadBytes: trafficProfileUploadMaxBytes, DeriveBytes: trafficProfileDeriveMaxBytes,
		UpstreamBytes: trafficProfileUpstreamMaxBytes, PointsPerSeries: trafficprofile.MaxPointsPerSeries,
		PointsPerProfile: trafficprofile.MaxPointsPerProfile,
	}
}

type trafficProfileAnalyzeRequest struct {
	ProjectID string               `json:"project_id,omitempty"`
	Source    TrafficProfileSource `json:"source"`
}

type trafficProfileAnalyzedSeries struct {
	Series trafficprofile.Series `json:"series"`
	Stats  trafficprofile.Stats  `json:"stats"`
}

type trafficProfileAnalyzeResponse struct {
	Source    TrafficProfileSource           `json:"source"`
	Sheets    []trafficprofile.Sheet         `json:"sheets,omitempty"`
	Series    []trafficProfileAnalyzedSeries `json:"series,omitempty"`
	ARTSeries []trafficProfileAnalyzedSeries `json:"art_series,omitempty"`
	Warnings  []string                       `json:"warnings,omitempty"`
	Limits    trafficProfileLimits           `json:"limits"`
}

type trafficProfileSeriesMappingRequest struct {
	SeriesKey string                     `json:"series_key"`
	GroupName string                     `json:"group_name"`
	Source    *TrafficProfileSourceEntry `json:"source,omitempty"`
	ART       *trafficProfileARTRequest  `json:"art,omitempty"`
}

type trafficProfileARTRequest struct {
	Basis     string  `json:"basis"`
	SeriesKey string  `json:"series_key,omitempty"`
	Value     float64 `json:"value,omitempty"`
	Unit      string  `json:"unit,omitempty"`
}

type trafficProfileDeriveRequest struct {
	ProjectID      string                               `json:"project_id,omitempty"`
	Source         TrafficProfileSource                 `json:"source"`
	Series         []trafficprofile.Series              `json:"series"`
	ARTSeries      []trafficprofile.Series              `json:"art_series,omitempty"`
	Mappings       []trafficProfileSeriesMappingRequest `json:"mappings"`
	ValueSemantics trafficprofile.ValueSemantics        `json:"value_semantics"`
	GapPolicy      trafficprofile.GapPolicy             `json:"gap_policy"`
	Window         TrafficProfileWindow                 `json:"window,omitempty"`
	TargetDuration string                               `json:"target_duration,omitempty"`
	Amplitude      TrafficProfileAmplitude              `json:"amplitude,omitempty"`
	ScenarioDraft  CreateScenarioRequest                `json:"scenario_draft"`
}

type trafficProfileDeriveResponse struct {
	TrafficProfile      *TrafficProfile            `json:"traffic_profile"`
	Preview             []TrafficProfileMapping    `json:"preview"`
	Warnings            []string                   `json:"warnings,omitempty"`
	ScenarioDraft       CreateScenarioRequest      `json:"scenario_draft"`
	LoadModelValidation *LoadModelValidationReport `json:"load_model_validation,omitempty"`
}

func validateCSVDrivenDeriveRequest(request trafficProfileDeriveRequest) error {
	if !strings.EqualFold(strings.TrimSpace(request.Source.Kind), "file") || request.Source.File == nil {
		return errors.New("CSV Driven scenarios require source.kind file")
	}
	if strings.ToLower(filepath.Ext(strings.TrimSpace(request.Source.File.Filename))) != ".csv" {
		return errors.New("CSV Driven scenarios require a .csv source")
	}
	windowMode := strings.ToLower(strings.TrimSpace(request.Window.Mode))
	if windowMode != "" && windowMode != "full" {
		return errors.New("CSV Driven scenarios replay the full CSV and do not support window selection")
	}
	if !request.Window.Start.IsZero() || !request.Window.End.IsZero() || strings.TrimSpace(request.Window.StartOffset) != "" || strings.TrimSpace(request.Window.EndOffset) != "" || strings.TrimSpace(request.Window.Duration) != "" || strings.TrimSpace(request.Window.PeakScope) != "" {
		return errors.New("CSV Driven scenarios do not support window transformations")
	}
	if strings.TrimSpace(request.TargetDuration) != "" {
		return errors.New("CSV Driven scenarios derive duration from the CSV")
	}
	if strings.TrimSpace(request.Amplitude.Mode) != "" || (request.Amplitude.Value != 0 && request.Amplitude.Value != 1) {
		return errors.New("CSV Driven scenarios do not support amplitude transformations")
	}
	if request.ValueSemantics != trafficprofile.SemanticsVUsers && request.ValueSemantics != trafficprofile.SemanticsTPS {
		return errors.New("CSV Driven values must represent vusers or tps")
	}
	if request.GapPolicy != trafficprofile.GapDrop {
		return errors.New("CSV Driven scenarios require gap_policy drop so authored boundaries remain unchanged")
	}
	if len(request.ScenarioDraft.Groups) == 0 || len(request.Mappings) != len(request.ScenarioDraft.Groups) {
		return errors.New("CSV Driven scenarios require exactly one series mapping for every scenario group")
	}
	availableGroups := make(map[string]struct{}, len(request.ScenarioDraft.Groups))
	for _, group := range request.ScenarioDraft.Groups {
		key := normalizeEffectiveGroupName(group.Name)
		if key == "" {
			return errors.New("CSV Driven scenario groups require non-empty names")
		}
		if _, exists := availableGroups[key]; exists {
			return fmt.Errorf("CSV Driven scenario group %q is duplicated", group.Name)
		}
		availableGroups[key] = struct{}{}
	}
	mappedGroups := make(map[string]struct{}, len(request.Mappings))
	mappedSeries := make(map[string]struct{}, len(request.Mappings))
	for _, mapping := range request.Mappings {
		seriesKey := strings.TrimSpace(mapping.SeriesKey)
		if seriesKey == "" {
			return errors.New("CSV Driven mappings require non-empty series_key values")
		}
		if _, exists := mappedSeries[seriesKey]; exists {
			return fmt.Errorf("CSV Driven series %q is mapped more than once", mapping.SeriesKey)
		}
		mappedSeries[seriesKey] = struct{}{}
		groupKey := normalizeEffectiveGroupName(mapping.GroupName)
		if _, exists := availableGroups[groupKey]; !exists {
			return fmt.Errorf("CSV Driven mapping group %q was not found in the scenario", mapping.GroupName)
		}
		if _, exists := mappedGroups[groupKey]; exists {
			return fmt.Errorf("CSV Driven scenario group %q is mapped more than once", mapping.GroupName)
		}
		mappedGroups[groupKey] = struct{}{}
	}
	wantMode := "vuser_driven"
	if request.ValueSemantics == trafficprofile.SemanticsTPS {
		wantMode = "goal_oriented"
		if request.ScenarioDraft.GoalConfig == nil || request.ScenarioDraft.GoalConfig.MinVUsers == nil || request.ScenarioDraft.GoalConfig.MaxVUsers == nil {
			return errors.New("CSV Driven TPS schedules require minimum and maximum VUser guardrails")
		}
		if *request.ScenarioDraft.GoalConfig.MinVUsers < 1 || *request.ScenarioDraft.GoalConfig.MaxVUsers < *request.ScenarioDraft.GoalConfig.MinVUsers {
			return errors.New("CSV Driven TPS guardrails require max_vusers to be at least min_vusers")
		}
		for _, mapping := range request.Mappings {
			if mapping.ART == nil {
				return fmt.Errorf("CSV Driven TPS mapping %q requires ART sizing", mapping.GroupName)
			}
		}
	}
	if mode := strings.TrimSpace(request.ScenarioDraft.ScenarioMode); mode != "" && mode != wantMode {
		return fmt.Errorf("CSV Driven %s values require scenario_mode %s", request.ValueSemantics, wantMode)
	}

	var reference *trafficprofile.Stats
	for _, series := range request.Series {
		if _, ok := mappedSeries[strings.TrimSpace(series.Key)]; !ok {
			continue
		}
		stats, err := trafficprofile.SeriesStats(series)
		if err != nil {
			return fmt.Errorf("series %q: %w", series.Name, err)
		}
		if request.ValueSemantics == trafficprofile.SemanticsVUsers {
			for pointIndex, point := range series.Points {
				if point.Value != math.Trunc(point.Value) {
					return fmt.Errorf("series %q point %d VUser target must be a whole number", series.Name, pointIndex+1)
				}
			}
		}
		if reference == nil {
			copy := stats
			reference = &copy
			continue
		}
		if !stats.Start.Equal(reference.Start) || !stats.End.Equal(reference.End) || stats.DetectedBucket != reference.DetectedBucket {
			return errors.New("all mapped CSV series must share the same start, end, and inferred final interval")
		}
	}
	if reference == nil {
		return errors.New("mapped CSV series were not found in analyzed series")
	}
	return nil
}

func (s *Server) handleTrafficProfileSources(w http.ResponseWriter, r *http.Request) {
	settings := s.runner.GetSystemSettingsDurable()
	prom := newPromGraphDataSource(normalizePrometheusSettings(settings.Prometheus))
	promEnabled, promConfigured := prom.Available()
	openSearch := newOpenSearchTrafficProfileSource(settings.OpenSearch)
	openEnabled, openConfigured := openSearch.available()
	writeJSON(w, http.StatusOK, trafficProfileSourcesResponse{
		Sources: []trafficProfileSourceCapability{
			{Kind: "file", Enabled: true, Configured: true, Formats: []string{"csv", "xlsx"}},
			{Kind: "prometheus", Enabled: promEnabled, Configured: promConfigured},
			{Kind: "opensearch", Enabled: openEnabled, Configured: openConfigured},
		},
		Limits: currentTrafficProfileLimits(),
	})
}

func (s *Server) handleAnalyzeTrafficProfile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, trafficProfileUploadMaxBytes)
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		s.handleAnalyzeTrafficProfileFile(w, r, false)
		return
	}
	var request trafficProfileAnalyzeRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	start, end, err := resolveTrafficProfileRange(request.Source)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var series []trafficprofile.Series
	switch strings.ToLower(strings.TrimSpace(request.Source.Kind)) {
	case "prometheus":
		if request.Source.Prometheus == nil {
			writeError(w, http.StatusBadRequest, "source.prometheus is required")
			return
		}
		dataSource := newPromGraphDataSource(normalizePrometheusSettings(s.runner.GetSystemSettingsDurable().Prometheus))
		enabled, configured := dataSource.Available()
		if !enabled || !configured {
			writeError(w, http.StatusServiceUnavailable, "Prometheus is not enabled and configured")
			return
		}
		query := request.Source.Prometheus
		values, queryErr := dataSource.QueryRange(r.Context(), graphRangeQuery{Expr: query.Query, Start: start, End: end, StepSeconds: query.Range.StepSeconds, MaxSeries: trafficProfileMaxSeries, MaxBytes: trafficProfileUpstreamMaxBytes, LabelFields: query.LabelFields, SeriesKeyPrefix: "traffic-profile"})
		if queryErr != nil {
			writeError(w, http.StatusBadGateway, queryErr.Error())
			return
		}
		for _, value := range values {
			points := make([]trafficprofile.Point, 0, len(value.Values))
			for _, point := range value.Values {
				points = append(points, trafficprofile.Point{Timestamp: point.Timestamp, Value: point.Value})
			}
			series = append(series, trafficprofile.Series{Key: value.Key, Name: value.Label, Labels: value.Labels, Points: points})
		}
	case "opensearch":
		if request.Source.OpenSearch == nil {
			writeError(w, http.StatusBadRequest, "source.opensearch is required")
			return
		}
		dataSource := newOpenSearchTrafficProfileSource(s.runner.GetSystemSettingsDurable().OpenSearch)
		enabled, configured := dataSource.available()
		if !enabled || !configured {
			writeError(w, http.StatusServiceUnavailable, "OpenSearch is not enabled and configured")
			return
		}
		series, err = dataSource.query(r.Context(), *request.Source.OpenSearch, start, end, trafficProfileUpstreamMaxBytes)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "source.kind must be prometheus or opensearch for JSON analysis")
		return
	}
	s.writeTrafficProfileAnalysis(w, request.Source, nil, series, nil)
}

func (s *Server) handleAnalyzeCSVDriven(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		writeError(w, http.StatusUnsupportedMediaType, "CSV Driven analysis requires a multipart CSV upload")
		return
	}
	s.handleAnalyzeTrafficProfileFile(w, r, true)
}

func (s *Server) handleAnalyzeTrafficProfileFile(w http.ResponseWriter, r *http.Request, csvOnly bool) {
	r.Body = http.MaxBytesReader(w, r.Body, trafficProfileUploadMaxBytes)
	if err := r.ParseMultipartForm(trafficProfileUploadMaxBytes); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "invalid or oversized traffic-profile upload")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "multipart file is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, trafficProfileUploadMaxBytes+1))
	if err != nil || len(data) > trafficProfileUploadMaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "traffic-profile upload exceeds 25 MiB")
		return
	}
	extension := strings.ToLower(filepath.Ext(header.Filename))
	var sheets []trafficprofile.Sheet
	if csvOnly && extension != ".csv" {
		writeError(w, http.StatusUnsupportedMediaType, "CSV Driven scenarios require a .csv file")
		return
	} else if extension == ".xlsx" {
		sheets, err = trafficprofile.ParseXLSX(data)
	} else if extension == ".csv" || extension == ".txt" || extension == ".tsv" {
		var sheet *trafficprofile.Sheet
		sheet, err = trafficprofile.ParseCSV(data)
		if sheet != nil {
			sheets = []trafficprofile.Sheet{*sheet}
		}
	} else {
		writeError(w, http.StatusUnsupportedMediaType, "only CSV, TSV, and XLSX uploads are supported")
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	selected := strings.TrimSpace(r.FormValue("sheet"))
	if selected == "" && len(sheets) == 1 {
		selected = sheets[0].Name
	}
	timestampMode := strings.ToLower(strings.TrimSpace(r.FormValue("timestamp_mode")))
	if timestampMode == "" {
		timestampMode = "absolute"
	}
	source := TrafficProfileSource{Kind: "file", Name: header.Filename, File: &TrafficProfileFileSource{Filename: header.Filename, Sheet: selected, TimestampColumn: r.FormValue("timestamp_column"), TimestampMode: timestampMode, RelativeStartTime: strings.TrimSpace(r.FormValue("relative_start_time")), SeriesColumn: r.FormValue("series_column"), Timezone: r.FormValue("timezone")}}
	valueColumns := append([]string(nil), r.MultipartForm.Value["value_column"]...)
	if len(valueColumns) == 0 {
		for _, value := range strings.Split(r.FormValue("value_columns"), ",") {
			if value = strings.TrimSpace(value); value != "" {
				valueColumns = append(valueColumns, value)
			}
		}
	}
	source.File.ValueColumns = valueColumns
	artColumns := append([]string(nil), r.MultipartForm.Value["art_column"]...)
	if len(artColumns) == 0 {
		for _, value := range strings.Split(r.FormValue("art_columns"), ",") {
			if value = strings.TrimSpace(value); value != "" {
				artColumns = append(artColumns, value)
			}
		}
	}
	source.File.ARTColumns = artColumns
	workloadColumns := make(map[string]struct{}, len(valueColumns))
	for _, column := range valueColumns {
		workloadColumns[strings.ToLower(strings.TrimSpace(column))] = struct{}{}
	}
	for _, column := range artColumns {
		if _, exists := workloadColumns[strings.ToLower(strings.TrimSpace(column))]; exists {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("column %q cannot be both a workload value and ART", column))
			return
		}
	}
	if source.File.TimestampColumn == "" || len(valueColumns) == 0 || selected == "" {
		writeJSON(w, http.StatusOK, trafficProfileAnalyzeResponse{Source: source, Sheets: sheets, Limits: currentTrafficProfileLimits()})
		return
	}
	var sheet *trafficprofile.Sheet
	for index := range sheets {
		if sheets[index].Name == selected {
			sheet = &sheets[index]
			break
		}
	}
	if sheet == nil {
		writeError(w, http.StatusBadRequest, "selected worksheet was not found")
		return
	}
	if csvOnly {
		if err := validateCSVDrivenSheetRows(sheet, source.File.TimestampColumn, source.File.SeriesColumn, valueColumns, artColumns); err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	var location *time.Location
	if source.File.Timezone != "" {
		location, err = time.LoadLocation(source.File.Timezone)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid timezone")
			return
		}
	}
	var relativeStart time.Time
	if timestampMode == "relative" {
		if location == nil {
			writeError(w, http.StatusBadRequest, "relative timestamps require a timezone")
			return
		}
		relativeStart, err = parseTrafficProfileRelativeStartTime(source.File.RelativeStartTime, location)
		if err != nil {
			writeError(w, http.StatusBadRequest, "relative start time "+err.Error())
			return
		}
	} else if timestampMode != "absolute" {
		writeError(w, http.StatusBadRequest, "timestamp mode must be absolute or relative")
		return
	}
	series, err := trafficprofile.SeriesFromSheet(sheet, trafficprofile.TableOptions{TimestampColumn: source.File.TimestampColumn, TimestampMode: timestampMode, RelativeStart: relativeStart, ValueColumns: valueColumns, SeriesColumn: source.File.SeriesColumn, Timezone: location})
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var artSeries []trafficprofile.Series
	if len(artColumns) > 0 {
		artSeries, err = trafficprofile.SeriesFromSheet(sheet, trafficprofile.TableOptions{TimestampColumn: source.File.TimestampColumn, TimestampMode: timestampMode, RelativeStart: relativeStart, ValueColumns: artColumns, SeriesColumn: source.File.SeriesColumn, Timezone: location})
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "ART columns: "+err.Error())
			return
		}
	}
	s.writeTrafficProfileAnalysis(w, source, sheets, series, artSeries)
}

func validateCSVDrivenSheetRows(sheet *trafficprofile.Sheet, timestampColumn, seriesColumn string, valueColumns, artColumns []string) error {
	columnIndexes := make(map[string]int, len(sheet.Columns))
	for index, column := range sheet.Columns {
		columnIndexes[strings.ToLower(strings.TrimSpace(column))] = index
	}
	required := []string{timestampColumn}
	roles := map[string]string{strings.ToLower(strings.TrimSpace(timestampColumn)): "time"}
	addRole := func(column, role string) error {
		key := strings.ToLower(strings.TrimSpace(column))
		if previous, exists := roles[key]; exists {
			return fmt.Errorf("column %q cannot be used as both %s and %s", column, previous, role)
		}
		roles[key] = role
		required = append(required, column)
		return nil
	}
	if strings.TrimSpace(seriesColumn) != "" {
		if err := addRole(seriesColumn, "group / series"); err != nil {
			return err
		}
	}
	for _, column := range valueColumns {
		if err := addRole(column, "target"); err != nil {
			return err
		}
	}
	for _, column := range artColumns {
		if err := addRole(column, "ART"); err != nil {
			return err
		}
	}
	for _, column := range required {
		if _, exists := columnIndexes[strings.ToLower(strings.TrimSpace(column))]; !exists {
			return fmt.Errorf("column %q was not found", column)
		}
	}
	for rowIndex, row := range sheet.Rows {
		for _, column := range required {
			index := columnIndexes[strings.ToLower(strings.TrimSpace(column))]
			if index >= len(row) || strings.TrimSpace(row[index]) == "" {
				return fmt.Errorf("row %d column %q is required for an exact CSV schedule", rowIndex+2, column)
			}
		}
	}
	return nil
}

func (s *Server) writeTrafficProfileAnalysis(w http.ResponseWriter, source TrafficProfileSource, sheets []trafficprofile.Sheet, series, artSeries []trafficprofile.Series) {
	if len(series) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "analysis did not discover any series with at least two points")
		return
	}
	if len(series) > trafficProfileMaxSeries {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("analysis discovered %d series; limit is %d", len(series), trafficProfileMaxSeries))
		return
	}
	total := 0
	response := trafficProfileAnalyzeResponse{Source: source, Sheets: sheets, Limits: currentTrafficProfileLimits()}
	for _, item := range series {
		total += len(item.Points)
		if len(item.Points) > trafficprofile.MaxPointsPerSeries || total > trafficprofile.MaxPointsPerProfile {
			writeError(w, http.StatusUnprocessableEntity, "traffic profile exceeds point limits")
			return
		}
		stats, err := trafficprofile.SeriesStats(item)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		response.Series = append(response.Series, trafficProfileAnalyzedSeries{Series: item, Stats: stats})
	}
	artTotal := 0
	for _, item := range artSeries {
		artTotal += len(item.Points)
		if len(item.Points) > trafficprofile.MaxPointsPerSeries || artTotal > trafficprofile.MaxPointsPerProfile {
			writeError(w, http.StatusUnprocessableEntity, "ART evidence exceeds point limits")
			return
		}
		stats, err := trafficProfileARTSeriesStats(item)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "ART series: "+err.Error())
			return
		}
		response.ARTSeries = append(response.ARTSeries, trafficProfileAnalyzedSeries{Series: item, Stats: stats})
	}
	writeJSON(w, http.StatusOK, response)
}

// File-backed ART may contain only one valid observation. It is still useful
// as a conservative constant estimate even though workload series require at
// least two points to define an executable time range.
func trafficProfileARTSeriesStats(series trafficprofile.Series) (trafficprofile.Stats, error) {
	if len(series.Points) != 1 {
		return trafficprofile.SeriesStats(series)
	}
	point := series.Points[0]
	if point.Timestamp.IsZero() {
		return trafficprofile.Stats{}, errors.New("point timestamp is required")
	}
	if point.Value < 0 || math.IsNaN(point.Value) || math.IsInf(point.Value, 0) {
		return trafficprofile.Stats{}, errors.New("point value must be finite and zero or greater")
	}
	return trafficprofile.Stats{Count: 1, Start: point.Timestamp, End: point.Timestamp, Min: point.Value, Max: point.Value, Mean: point.Value}, nil
}

func (s *Server) handleDeriveTrafficProfile(w http.ResponseWriter, r *http.Request) {
	s.handleDeriveTrafficProfileForShape(w, r, productionReplayShapeID, false)
}

func (s *Server) handleDeriveCSVDriven(w http.ResponseWriter, r *http.Request) {
	s.handleDeriveTrafficProfileForShape(w, r, csvDrivenShapeID, true)
}

func (s *Server) handleDeriveTrafficProfileForShape(w http.ResponseWriter, r *http.Request, shapeID string, exactCSV bool) {
	r.Body = http.MaxBytesReader(w, r.Body, trafficProfileDeriveMaxBytes)
	var request trafficProfileDeriveRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	if exactCSV {
		if err := validateCSVDrivenDeriveRequest(request); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// The route authorizes against the declared project_id, but the draft it
	// compiles carries caller-supplied script IDs. Pin the draft to the
	// authorized project so derivation cannot become a cross-project read of
	// another tenant's scripts, data pools, and capacity advisory.
	if draftProjectID := trafficProfileAuthorizedProjectID(r, request.ProjectID); draftProjectID != "" {
		request.ScenarioDraft.ProjectID = draftProjectID
		if _, err := s.scenarioRequestProjectID(request.ScenarioDraft); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if len(request.Mappings) == 0 {
		writeError(w, http.StatusBadRequest, "at least one series mapping is required")
		return
	}
	if len(request.Series) == 0 || len(request.Series) > trafficProfileMaxSeries {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("series must contain 1..%d entries", trafficProfileMaxSeries))
		return
	}
	seriesByKey := make(map[string]trafficprofile.Series, len(request.Series))
	total := 0
	for _, series := range request.Series {
		series.Key = strings.TrimSpace(series.Key)
		if series.Key == "" {
			writeError(w, http.StatusBadRequest, "every analyzed series requires a non-empty key")
			return
		}
		if _, exists := seriesByKey[series.Key]; exists {
			writeError(w, http.StatusBadRequest, "analyzed series keys must be unique")
			return
		}
		if len(series.Points) > trafficprofile.MaxPointsPerSeries {
			writeError(w, http.StatusRequestEntityTooLarge, "analyzed series exceeds the per-series point limit")
			return
		}
		total += len(series.Points)
		seriesByKey[series.Key] = series
	}
	if total > trafficprofile.MaxPointsPerProfile {
		writeError(w, http.StatusRequestEntityTooLarge, "traffic profile exceeds total point limit")
		return
	}
	if len(request.ARTSeries) > trafficProfileMaxSeries {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("art_series must contain at most %d entries", trafficProfileMaxSeries))
		return
	}
	artSeriesByKey := make(map[string]trafficprofile.Series, len(request.ARTSeries))
	artTotal := 0
	for _, series := range request.ARTSeries {
		series.Key = strings.TrimSpace(series.Key)
		if series.Key == "" {
			writeError(w, http.StatusBadRequest, "every ART series requires a non-empty key")
			return
		}
		if _, exists := artSeriesByKey[series.Key]; exists {
			writeError(w, http.StatusBadRequest, "ART series keys must be unique")
			return
		}
		if len(series.Points) > trafficprofile.MaxPointsPerSeries {
			writeError(w, http.StatusRequestEntityTooLarge, "ART series exceeds the per-series point limit")
			return
		}
		artTotal += len(series.Points)
		artSeriesByKey[series.Key] = series
	}
	if artTotal > trafficprofile.MaxPointsPerProfile {
		writeError(w, http.StatusRequestEntityTooLarge, "ART evidence exceeds total point limit")
		return
	}
	window, err := trafficProfileWindowSpec(request.Window)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	request.Window.Mode = window.Mode
	if window.Mode == "peak" {
		request.Window.PeakScope = trafficProfilePeakScope(request.Window)
	}
	var targetDuration time.Duration
	if strings.TrimSpace(request.TargetDuration) != "" {
		targetDuration, err = time.ParseDuration(request.TargetDuration)
		if err != nil || targetDuration <= 0 {
			writeError(w, http.StatusBadRequest, "target_duration must be a positive duration")
			return
		}
	}
	if err := validateTrafficProfileSource(request.Source); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	type normalizationCandidate struct {
		mapping    trafficProfileSeriesMappingRequest
		series     trafficprofile.Series
		source     TrafficProfileSource
		sourceEnd  time.Time
		normalized trafficprofile.NormalizedSeries
		artRequest *trafficProfileARTRequest
		artSeries  *trafficprofile.Series
		art        *TrafficProfileART
	}
	candidates := make([]normalizationCandidate, 0, len(request.Mappings))
	for _, mapping := range request.Mappings {
		series, ok := seriesByKey[mapping.SeriesKey]
		if !ok {
			writeError(w, http.StatusBadRequest, "mapped series "+mapping.SeriesKey+" was not analyzed")
			return
		}
		mappingSource := request.Source
		if strings.EqualFold(strings.TrimSpace(request.Source.Kind), "multiple") && mapping.Source == nil {
			writeError(w, http.StatusBadRequest, "every mapped series requires source provenance when source.kind is multiple")
			return
		}
		if mapping.Source != nil {
			mappingSource = mapping.Source.asSource()
		}
		if err := validateTrafficProfileSource(mappingSource); err != nil {
			writeError(w, http.StatusBadRequest, "mapped series "+mapping.SeriesKey+" source: "+err.Error())
			return
		}
		var sourceEnd time.Time
		kind := strings.ToLower(strings.TrimSpace(mappingSource.Kind))
		if kind == "prometheus" || kind == "opensearch" {
			_, sourceEnd, err = resolveTrafficProfileRange(mappingSource)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		var artSeries *trafficprofile.Series
		if mapping.ART != nil {
			switch mapping.ART.Basis {
			case "source_series":
				item, exists := artSeriesByKey[strings.TrimSpace(mapping.ART.SeriesKey)]
				if !exists {
					writeError(w, http.StatusBadRequest, "mapped ART series "+mapping.ART.SeriesKey+" was not analyzed")
					return
				}
				artSeries = &item
			case "operator_peak":
				if _, peakErr := trafficprofile.NormalizeARTPeak(mapping.ART.Value, mapping.ART.Unit); peakErr != nil {
					writeError(w, http.StatusUnprocessableEntity, peakErr.Error())
					return
				}
			default:
				writeError(w, http.StatusBadRequest, "ART basis must be source_series or operator_peak")
				return
			}
		}
		candidates = append(candidates, normalizationCandidate{mapping: mapping, series: series, source: mappingSource, sourceEnd: sourceEnd, artRequest: mapping.ART, artSeries: artSeries})
	}
	warnings := make([]string, 0)
	normalizationWindow := window
	if strings.EqualFold(strings.TrimSpace(request.Window.Mode), "peak") && trafficProfilePeakScope(request.Window) == "overall" {
		fullSeries := make([]trafficprofile.NormalizedSeries, 0, len(candidates))
		for _, candidate := range candidates {
			normalized, normalizeErr := trafficprofile.NormalizeForPeakSelection(candidate.series, trafficprofile.NormalizeOptions{Semantics: request.ValueSemantics, GapPolicy: request.GapPolicy, SourceEnd: candidate.sourceEnd})
			if normalizeErr != nil {
				writeError(w, http.StatusUnprocessableEntity, normalizeErr.Error())
				return
			}
			fullSeries = append(fullSeries, normalized)
		}
		offset, peakErr := trafficprofile.SelectOverallPeakWindow(fullSeries, window.Duration)
		if peakErr != nil {
			writeError(w, http.StatusUnprocessableEntity, peakErr.Error())
			return
		}
		normalizationWindow = trafficprofile.WindowSpec{Mode: "explicit", RelativeOffsets: true, StartOffset: offset, EndOffset: offset + window.Duration}
		warnings = append(warnings, fmt.Sprintf("selected one overall peak window at %s-%s across %d mapped groups", offset, offset+window.Duration, len(candidates)))
	}
	resolvedTargetDuration := targetDuration
	maximumSourceDuration := time.Duration(0)
	for index := range candidates {
		candidate := &candidates[index]
		normalized, normalizeErr := trafficprofile.Normalize(candidate.series, trafficprofile.NormalizeOptions{Semantics: request.ValueSemantics, GapPolicy: request.GapPolicy, Window: normalizationWindow, SourceEnd: candidate.sourceEnd, TargetDuration: targetDuration, AmplitudeMode: request.Amplitude.Mode, Amplitude: request.Amplitude.Value})
		if normalizeErr != nil {
			writeError(w, http.StatusUnprocessableEntity, normalizeErr.Error())
			return
		}
		candidate.normalized = normalized
		if normalized.SourceDuration > maximumSourceDuration {
			maximumSourceDuration = normalized.SourceDuration
		}
		if targetDuration == 0 && normalized.TargetDuration > resolvedTargetDuration {
			resolvedTargetDuration = normalized.TargetDuration
		}
	}
	profile := &TrafficProfile{Version: trafficProfileVersion, Source: request.Source, ValueSemantics: string(request.ValueSemantics), Interpolation: "step", GapPolicy: string(request.GapPolicy), Window: request.Window, Amplitude: request.Amplitude, SourceDuration: maximumSourceDuration.String(), TargetDuration: resolvedTargetDuration.String(), RefreshedAt: time.Now().UTC()}
	for index := range candidates {
		candidate := &candidates[index]
		if candidate.normalized.TargetDuration != resolvedTargetDuration {
			normalized, normalizeErr := trafficprofile.Normalize(candidate.series, trafficprofile.NormalizeOptions{Semantics: request.ValueSemantics, GapPolicy: request.GapPolicy, Window: normalizationWindow, SourceEnd: candidate.sourceEnd, TargetDuration: resolvedTargetDuration, AmplitudeMode: request.Amplitude.Mode, Amplitude: request.Amplitude.Value})
			if normalizeErr != nil {
				writeError(w, http.StatusUnprocessableEntity, normalizeErr.Error())
				return
			}
			candidate.normalized = normalized
			warnings = append(warnings, fmt.Sprintf("%s was proportionally aligned from %s to the shared test duration %s", candidate.series.Name, normalized.SourceDuration, resolvedTargetDuration))
		}
		normalized := candidate.normalized
		if candidate.artRequest != nil {
			art := &TrafficProfileART{Basis: candidate.artRequest.Basis, SourceUnit: normalizedARTUnit(candidate.artRequest.Unit)}
			if candidate.artRequest.Basis == "source_series" {
				normalizedART, artErr := trafficprofile.NormalizeART(*candidate.artSeries, normalized, candidate.artRequest.Unit)
				if artErr != nil {
					writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s ART: %v", candidate.series.Name, artErr))
					return
				}
				art.SeriesKey = candidate.artSeries.Key
				art.SeriesName = candidate.artSeries.Name
				art.Points = normalizedART.Points
				art.PeakARTMS = normalizedART.PeakARTMS
				art.FallbackToPeak = normalizedART.FallbackToPeak
				warnings = append(warnings, normalizedART.Warnings...)
			} else {
				peakARTMS, peakErr := trafficprofile.NormalizeARTPeak(candidate.artRequest.Value, candidate.artRequest.Unit)
				if peakErr != nil {
					writeError(w, http.StatusUnprocessableEntity, peakErr.Error())
					return
				}
				art.Points = []trafficprofile.ARTPoint{{OffsetMS: 0, ARTMS: peakARTMS}}
				art.PeakARTMS = peakARTMS
			}
			candidate.art = art
		}
		if profile.RuntimeTarget == "" {
			profile.RuntimeTarget = normalized.RuntimeTarget
		}
		peak := 0.0
		for _, point := range normalized.Points {
			peak = math.Max(peak, point.Target)
		}
		resultMapping := TrafficProfileMapping{SeriesKey: candidate.series.Key, SeriesName: candidate.series.Name, GroupName: candidate.mapping.GroupName, SourceStart: normalized.SourceStart.Format(time.RFC3339Nano), SourceEnd: normalized.SourceEnd.Format(time.RFC3339Nano), SourceDuration: normalized.SourceDuration.String(), Points: normalized.Points, PeakTarget: peak, ART: candidate.art}
		if resultMapping.ART != nil {
			resultMapping.ART.MinARTMS, resultMapping.ART.AverageARTMS = trafficProfileARTStatistics(resultMapping.ART, normalized.TargetDuration)
			resultMapping.ART.EstimatedPeakVUsers = trafficProfileMappingEstimatedPeak(resultMapping)
		}
		if strings.EqualFold(strings.TrimSpace(request.Source.Kind), "multiple") {
			source := trafficProfileSourceEntry(candidate.source)
			resultMapping.Source = &source
		}
		profile.Mappings = append(profile.Mappings, resultMapping)
		warnings = append(warnings, normalized.Warnings...)
	}
	draft := request.ScenarioDraft
	draft.TrafficProfile = profile
	draft.Duration = profile.TargetDuration
	shape := shapeID
	draft.WorkloadShapeID = &shape
	if profile.RuntimeTarget == "vusers" {
		draft.ScenarioMode = "vuser_driven"
	} else {
		draft.ScenarioMode = "goal_oriented"
		completeART := len(profile.Mappings) > 0
		for _, mapping := range profile.Mappings {
			if mapping.ART == nil {
				completeART = false
				break
			}
		}
		if completeART {
			profilePeak := trafficProfileEstimatedAggregatePeak(profile.Mappings)
			staticPeak := trafficProfileDraftStaticPeak(draft.Groups, profile.Mappings)
			totalPeak := saturatingAddNonNegative(staticPeak, profilePeak)
			suggestedMaximum := staticPeak
			if profilePeak > (maxManagedTestVUsers-staticPeak)/2 {
				suggestedMaximum = maxManagedTestVUsers
			} else {
				suggestedMaximum += 2 * profilePeak
			}
			suggestedMaximum = min(maxManagedTestVUsers, max(1, suggestedMaximum))
			suggestedMinimum := 1
			profile.Sizing = &TrafficProfileSizing{Complete: true, ProfilePeakVUsers: profilePeak, StaticPeakVUsers: staticPeak, EstimatedPeakVUsers: totalPeak, SuggestedMinVUsers: suggestedMinimum, SuggestedMaxVUsers: suggestedMaximum}
			if draft.GoalConfig == nil {
				draft.GoalConfig = &GoalConfig{}
			}
			if !exactCSV || draft.GoalConfig.MinVUsers == nil || draft.GoalConfig.MaxVUsers == nil {
				draft.GoalConfig.MinVUsers = &suggestedMinimum
				draft.GoalConfig.MaxVUsers = &suggestedMaximum
			}
			warnings = append(warnings, fmt.Sprintf("ART sizing estimates a simultaneous peak of %d VUsers; suggested adaptive guardrails are %d-%d VUsers", totalPeak, suggestedMinimum, suggestedMaximum))
		} else if draft.GoalConfig == nil || draft.GoalConfig.MinVUsers == nil || draft.GoalConfig.MaxVUsers == nil {
			// Without complete ART evidence, retain the legacy editable envelope
			// derived from the draft's current VUser allocation.
			maximum := 0
			for _, group := range draft.Groups {
				vusers := max(0, group.VUsers)
				if vusers > maxManagedTestVUsers-maximum {
					maximum = maxManagedTestVUsers
					break
				}
				maximum += vusers
			}
			maximum = max(1, maximum)
			minimum := 1
			if draft.GoalConfig == nil {
				draft.GoalConfig = &GoalConfig{}
			}
			if draft.GoalConfig.MinVUsers == nil {
				draft.GoalConfig.MinVUsers = &minimum
			}
			if draft.GoalConfig.MaxVUsers == nil {
				draft.GoalConfig.MaxVUsers = &maximum
			}
			warnings = append(warnings, "ART sizing is incomplete; adaptive TPS guardrails were initialized from the scenario VUser allocation. Add file-backed or estimated peak ART for every mapped group to derive sizing.")
		}
	}
	for index := range draft.Groups {
		for mappingIndex := range profile.Mappings {
			mapping := &profile.Mappings[mappingIndex]
			if normalizeEffectiveGroupName(draft.Groups[index].Name) != normalizeEffectiveGroupName(mapping.GroupName) {
				continue
			}
			if len(draft.Groups[index].Stages) > 0 || strings.TrimSpace(draft.Groups[index].StartOffset) != "" || strings.TrimSpace(draft.Groups[index].RampUp) != "" || strings.TrimSpace(draft.Groups[index].RampDown) != "" {
				writeError(w, http.StatusConflict, "mapped groups must clear manual stages, ramps, and start_offset before derivation")
				return
			}
			if profile.RuntimeTarget == "vusers" {
				peak := 0
				for _, point := range mapping.Points {
					if int(point.Target) > peak {
						peak = int(point.Target)
					}
				}
				draft.Groups[index].VUsers = peak
			}
		}
	}
	profile.Warnings = dedupeTrafficProfileWarnings(warnings)
	if err := validateTrafficProfile(profile, draft.Groups, draft.Duration, draft.ScenarioMode, draft.GoalConfig); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	var validation *LoadModelValidationReport
	if trafficProfileDraftHasScripts(draft) {
		validation, err = s.runner.ValidateScenarioLoadModel(draft)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if profile.Sizing != nil && validation.CapacityAdvisory != nil {
			profile.Sizing.RecommendedGenerators = validation.CapacityAdvisory.RecommendedGenerators
		}
	} else {
		profile.Warnings = dedupeTrafficProfileWarnings(append(profile.Warnings, "Select a script for every group to generate the load-model validation report."))
	}
	writeJSON(w, http.StatusOK, trafficProfileDeriveResponse{TrafficProfile: profile, Preview: profile.Mappings, Warnings: profile.Warnings, ScenarioDraft: draft, LoadModelValidation: validation})
}

func normalizedARTUnit(unit string) string {
	if strings.EqualFold(strings.TrimSpace(unit), "s") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(unit)), "second") {
		return "seconds"
	}
	return "milliseconds"
}

// trafficProfileAuthorizedProjectID reports the project this request was
// actually authorized against: the binding recorded by the project-scoped RBAC
// path, otherwise the declared project_id the route's ProjectLookup consumed.
// A globally granted caller may omit it, in which case the draft's own scripts
// remain the only scope, exactly as they were before the feature-policy work.
func trafficProfileAuthorizedProjectID(r *http.Request, declared string) string {
	if authorized, scoped := authorizedProjectFromRequest(r); scoped {
		return normalizeProjectID(authorized)
	}
	if projectID := normalizeExplicitImportProjectID(declared); projectID != "" {
		return projectID
	}
	return normalizeExplicitImportProjectID(r.URL.Query().Get("project_id"))
}

func trafficProfileDraftHasScripts(draft CreateScenarioRequest) bool {
	if len(draft.Groups) == 0 {
		return false
	}
	for _, group := range draft.Groups {
		if strings.TrimSpace(group.ScriptID) == "" {
			return false
		}
	}
	return true
}

func resolveTrafficProfileRange(source TrafficProfileSource) (time.Time, time.Time, error) {
	var value TrafficProfileQueryRange
	switch strings.ToLower(strings.TrimSpace(source.Kind)) {
	case "prometheus":
		if source.Prometheus == nil {
			return time.Time{}, time.Time{}, errors.New("source.prometheus is required")
		}
		value = source.Prometheus.Range
	case "opensearch":
		if source.OpenSearch == nil {
			return time.Time{}, time.Time{}, errors.New("source.opensearch is required")
		}
		value = source.OpenSearch.Range
	default:
		return time.Time{}, time.Time{}, errors.New("unsupported query source")
	}
	mode := strings.ToLower(strings.TrimSpace(value.Mode))
	if mode != "absolute" && mode != "relative" {
		return time.Time{}, time.Time{}, errors.New("range.mode must be absolute or relative")
	}
	if value.StepSeconds <= 0 {
		return time.Time{}, time.Time{}, errors.New("range.step_seconds must be positive")
	}
	end := value.End.UTC()
	if end.IsZero() {
		end = time.Now().UTC()
	}
	start := value.Start.UTC()
	if mode == "relative" {
		lookback, err := time.ParseDuration(value.Lookback)
		if err != nil || lookback <= 0 {
			return time.Time{}, time.Time{}, errors.New("relative range requires a positive lookback")
		}
		start = end.Add(-lookback)
	}
	if !end.After(start) {
		return time.Time{}, time.Time{}, errors.New("query range end must be after start")
	}
	if int(end.Sub(start)/time.Duration(value.StepSeconds)/time.Second)+1 > trafficprofile.MaxPointsPerSeries {
		return time.Time{}, time.Time{}, fmt.Errorf("query range can return more than %d points per series", trafficprofile.MaxPointsPerSeries)
	}
	return start, end, nil
}

func trafficProfileWindowSpec(window TrafficProfileWindow) (trafficprofile.WindowSpec, error) {
	mode := strings.ToLower(strings.TrimSpace(window.Mode))
	peakScope := strings.ToLower(strings.TrimSpace(window.PeakScope))
	if peakScope != "" && mode != "peak" {
		return trafficprofile.WindowSpec{}, errors.New("window.peak_scope requires mode peak")
	}
	if mode == "peak" && peakScope != "" && peakScope != "per_group" && peakScope != "overall" {
		return trafficprofile.WindowSpec{}, errors.New("window.peak_scope must be per_group or overall")
	}
	result := trafficprofile.WindowSpec{Mode: mode, Start: window.Start, End: window.End}
	startOffset := strings.TrimSpace(window.StartOffset)
	endOffset := strings.TrimSpace(window.EndOffset)
	if startOffset != "" || endOffset != "" {
		if strings.TrimSpace(window.Mode) != "explicit" {
			return result, errors.New("window offsets require mode explicit")
		}
		if startOffset == "" || endOffset == "" {
			return result, errors.New("explicit offset window requires start_offset and end_offset")
		}
		if !window.Start.IsZero() || !window.End.IsZero() {
			return result, errors.New("explicit window cannot mix timestamps and offsets")
		}
		var err error
		result.StartOffset, err = time.ParseDuration(startOffset)
		if err != nil || result.StartOffset < 0 {
			return result, errors.New("explicit window start_offset must be a nonnegative duration")
		}
		result.EndOffset, err = time.ParseDuration(endOffset)
		if err != nil || result.EndOffset <= result.StartOffset {
			return result, errors.New("explicit window end_offset must be after start_offset")
		}
		result.RelativeOffsets = true
	}
	if strings.TrimSpace(window.Duration) != "" {
		duration, err := time.ParseDuration(window.Duration)
		if err != nil {
			return result, fmt.Errorf("invalid window duration: %w", err)
		}
		result.Duration = duration
	}
	return result, nil
}

func trafficProfilePeakScope(window TrafficProfileWindow) string {
	scope := strings.ToLower(strings.TrimSpace(window.PeakScope))
	if scope == "" {
		return "per_group"
	}
	return scope
}

func dedupeTrafficProfileWarnings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			if _, exists := seen[value]; !exists {
				seen[value] = struct{}{}
				result = append(result, value)
			}
		}
	}
	return result
}
