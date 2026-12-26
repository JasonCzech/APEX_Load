package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The formats that present the generated root cause.
var rcaExportFormats = []string{"html", "pdf", "docx", "pptx", "csv", "zip", "light"}

// rcaExportOmission is a field some formats leave out on purpose, and why.
type rcaExportOmission struct {
	formats []string
	reason  string
}

var (
	rcaDocuments = []string{"html", "pdf", "docx", "light"}
	rcaTables    = []string{"pptx", "csv", "zip"}
)

// rcaExportFields decides every field of ReportRootCause: nil when all formats
// carry it. A field that is not listed fails the test, so a new one needs a
// decision here.
var rcaExportFields = map[string]*rcaExportOmission{
	"source":                            nil,
	"schema_version":                    {append([]string{"pptx"}, rcaDocuments...), "the source line names the analysis by revision and engine"},
	"analysis_id":                       {rcaDocuments, "an identifier for joins, which the tables carry"},
	"revision":                          nil,
	"completed_at":                      nil,
	"engine":                            nil,
	"outcome":                           nil,
	"summary":                           nil,
	"decision":                          nil,
	"attention_hypothesis_id":           {rcaExportFormats, "an identifier for a list that shows one cause; each format shows all, with what is accepted"},
	"narrative.version":                 {rcaExportFormats, "how the narrative is told; the source names the analysis"},
	"narrative.template":                {rcaExportFormats, "the outcome says it"},
	"narrative.headline":                {rcaExportFormats, "the summary, which is the same sentence"},
	"narrative.claims.kind":             nil,
	"narrative.claims.text":             nil,
	"narrative.claims.references":       {rcaExportFormats, "identifiers; the API has them"},
	"narrative.claims.values.reference": {rcaExportFormats, "as narrative.claims.references"},
	"narrative.claims.values.field":     {rcaExportFormats, "the claim's text states the value"},
	"narrative.claims.values.value":     {rcaExportFormats, "the claim's text states it"},
	"narrative.claims.values.unit":      {rcaExportFormats, "the claim's text states it"},
	"narrative.claims.values.at":        {rcaExportFormats, "the claim's text states it"},
	"narrative.claims.values.text":      {rcaExportFormats, "part of the claim's text"},
	"narrative.claims.hypothesis_id":    {rcaExportFormats, "as narrative.claims.references"},
	"confidence":                        nil,
	"validity":                          nil,
	"validity_reasons":                  nil,
	"acceptance":                        nil,
	"confidence_model":                  nil,
	"change_tests":                      nil,

	"hypotheses.id":                               {[]string{"html", "pdf", "docx", "light", "pptx", "csv"}, "an identifier; these name a hypothesis by its rank"},
	"hypotheses.cause_key":                        {rcaExportFormats, "an identifier other runs of the scenario know the cause by; the history compares them"},
	"hypotheses.accepted.reason":                  {rcaExportFormats, "the text says it"},
	"hypotheses.accepted.accepted_by":             {rcaExportFormats, "the text says it"},
	"hypotheses.accepted.expires_at":              {rcaExportFormats, "the text says it"},
	"hypotheses.accepted.text":                    nil,
	"hypotheses.rank":                             nil,
	"hypotheses.title":                            nil,
	"hypotheses.confidence":                       nil,
	"hypotheses.probability":                      {rcaDocuments, "a share for tables; the text says it"},
	"hypotheses.probability_text":                 nil,
	"hypotheses.severity":                         nil,
	"hypotheses.impact":                           nil,
	"hypotheses.detail":                           nil,
	"hypotheses.explains":                         nil,
	"hypotheses.relation":                         nil,
	"hypotheses.consequence":                      {rcaExportFormats, "the relation says what it follows from"},
	"hypotheses.added_time":                       nil,
	"hypotheses.reasons":                          nil,
	"hypotheses.confidence_limit.reason":          {rcaExportFormats, "which of the reasons it is; they are all given"},
	"hypotheses.confidence_limit.times.reference": {rcaExportFormats, "the reason's text states the moment"},
	"hypotheses.confidence_limit.times.field":     {rcaExportFormats, "the reason's text states the moment"},
	"hypotheses.confidence_limit.times.value":     {rcaExportFormats, "the reason's text states the moment"},
	"hypotheses.confidence_limit.times.unit":      {rcaExportFormats, "the reason's text states the moment"},
	"hypotheses.confidence_limit.times.at":        {rcaExportFormats, "the reason's text states the moment"},
	"hypotheses.confidence_limit.times.text":      {rcaExportFormats, "part of the reason's text"},
	"hypotheses.path":                             nil,
	"hypotheses.chain":                            nil,
	"hypotheses.contradicting":                    nil,
	"hypotheses.competing":                        nil,
	"hypotheses.falsification":                    nil,
	"hypotheses.disproof_status":                  {append([]string{"pptx"}, rcaDocuments...), "a code for joins; the disproof check says it"},
	"hypotheses.disproof":                         nil,
	"hypotheses.next_steps.kind":                  {rcaExportFormats, "a code for the page; the text says a likely fix is one"},
	"hypotheses.next_steps.text":                  nil,
	"hypotheses.next_steps.provider":              {rcaExportFormats, "of a link: links are made for a response and in no export"},
	"hypotheses.next_steps.connection_id":         {rcaExportFormats, "as hypotheses.next_steps.provider"},
	"hypotheses.next_steps.url":                   {rcaExportFormats, "as hypotheses.next_steps.provider"},
	"hypotheses.owner":                            nil,
	"hypotheses.limitations":                      nil,
	"hypotheses.evidence":                         nil,
	"hypotheses.onset":                            nil,
	"hypotheses.onset_uncertainty_ms":             nil,
	"hypotheses.onset_symptom":                    nil,
	"hypotheses.episodes":                         nil,
	"hypotheses.recovery":                         nil,
	"hypotheses.ended_at":                         nil,
	"hypotheses.duration_note":                    nil,
	"hypotheses.place_only":                       {rcaExportFormats, "a limitation of the hypothesis says it"},
	"hypotheses.changed_throughout":               nil,
	"hypotheses.window_end":                       {append([]string{"pptx"}, rcaDocuments...), "the recovery says when the symptom ended; this is the window its evidence is read in, for joins"},

	"observations.category": nil,
	"observations.severity": nil,
	"observations.title":    nil,
	"observations.text":     nil,
	"observations.evidence": nil,

	"faults":                    nil,
	"unexplained":               nil,
	"coverage.evidence":         nil,
	"coverage.status":           nil,
	"coverage.detail":           nil,
	"coverage.sources.id":       {rcaExportFormats, "the detail counts the sources; the page lists and links each"},
	"coverage.sources.pack":     {rcaExportFormats, "as coverage.sources.id"},
	"coverage.sources.state":    {rcaExportFormats, "as coverage.sources.id"},
	"coverage.sources.reason":   {rcaExportFormats, "as coverage.sources.id"},
	"coverage.sources.required": {rcaExportFormats, "as coverage.sources.id"},

	"coverage_guidance.title":         {rcaExportFormats, "the causes list each that was not measured, with what would measure it"},
	"coverage_guidance.text":          {rcaExportFormats, "as coverage_guidance.title"},
	"coverage_guidance.suggestions":   {rcaExportFormats, "as coverage_guidance.title"},
	"causes_summary":                  nil,
	"causes.signature":                {append([]string{"pptx"}, rcaDocuments...), "a code for joins; the title names it"},
	"causes.title":                    nil,
	"causes.status":                   nil,
	"causes.reason":                   nil,
	"causes.symptom_count":            {rcaDocuments, "the reason says it when it is not all of them"},
	"causes.applicable_symptom_count": {rcaDocuments, "as causes.symptom_count"},
	"causes.references":               {[]string{"html", "pdf", "docx", "light", "pptx", "csv"}, "identifiers; the ZIP's table has them for joins"},
	"causes.measure_with":             nil,
	"contributions.change":            nil,
	"contributions.steps":             nil,
	"contributions.hypotheses":        {rcaExportFormats, "only chooses what a hand-off of one hypothesis holds"},
	"attributions.change":             nil,
	"attributions.lines":              nil,
	"attributions.hypotheses":         {rcaExportFormats, "only chooses what a hand-off of one hypothesis holds"},
	"errors.change":                   nil,
	"errors.details":                  nil,
	"errors.hypotheses":               {rcaExportFormats, "only chooses what a hand-off of one hypothesis holds"},
	"targets.target":                  nil,
	"targets.status":                  nil,
	"targets.findings":                nil,
	"load_response":                   nil,
	"baseline_selection":              nil,
	"changes":                         nil,
	"changes_with_build":              {rcaExportFormats, "no report prints a commit; changes says that the build did change"},
	"considered.symptom":              {rcaExportFormats, "every signature for every symptom runs to hundreds of lines; the page lists them"},
	"considered.causes.title":         {rcaExportFormats, "as considered.symptom"},
	"considered.causes.verdict":       {rcaExportFormats, "as considered.symptom"},
	"considered.causes.status":        {rcaExportFormats, "as considered.symptom"},
	"considered.not_applicable":       {rcaExportFormats, "as considered.symptom"},
	"considered.causes.reasons":       {rcaExportFormats, "as considered.symptom"},
	"limitations":                     nil,
	"next_actions":                    {[]string{"html", "pdf", "docx"}, "the leading hypothesis's next steps, which are printed with it"},
	"notes":                           nil,

	"browser_baseline.version":       {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.status":        {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.baseline":      {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.compared":      {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.anomalies":     {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.unscored":      {rcaExportFormats, "in the summary the server writes"},
	"browser_baseline.summary":       nil,
	"browser_baseline.findings":      nil,
	"browser_baseline.limitations":   nil,
	"browser_baseline.qualification": nil,

	"browser_selection.version":          {rcaExportFormats, "in the summary the server writes"},
	"browser_selection.policy":           {rcaDocuments, "in the summary the server writes"},
	"browser_selection.status":           {rcaDocuments, "in the summary the server writes"},
	"browser_selection.inventory_count":  {rcaExportFormats, "in the summary the server writes"},
	"browser_selection.selected_test_id": {rcaDocuments, "in the summary the server writes"},
	"browser_selection.selected_digest":  {rcaDocuments, "in the summary the server writes"},
	"browser_selection.receipt_digest":   {rcaDocuments, "in the summary the server writes"},
	"browser_selection.reasons":          nil,
	"browser_selection.rejected.test_id": nil,
	"browser_selection.rejected.digest":  nil,
	"browser_selection.rejected.reasons": nil,
	"browser_selection.summary":          nil,

	"Charts.hypothesis_id":               {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.start":                       {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.step_ms":                     {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.role":                 {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.series":               {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.title":                {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.role_title":           {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.unit":                 {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.flat":                 {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.values":               {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.onset":                {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.series.episodes":             {rcaExportFormats, "drawn, not said: TestRCAEpisodesReadTheSameEverywhere"},
	"Charts.series.duration_note":        {rcaExportFormats, "it makes the drawn count the fewest there were; the hypothesis says it"},
	"Charts.series.changed_throughout":   {rcaExportFormats, "drawn, not said: TestRootCauseOfARunSlowThroughoutHasNoOnset"},
	"Charts.series.extreme":              {rcaExportFormats, "drawn, not said: TestRCAChartShowsBursts"},
	"Charts.series.onset_uncertainty_ms": {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.load_steps":                  {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
	"Charts.sampled":                     {rcaExportFormats, "drawn, not said: TestRootCauseChartsInDocuments"},
}

// rcaMarkedView is a root cause whose every field holds a value found nowhere
// else, with the texts each may read as. It is filled by reflection, so a new
// field is in it unasked.
func rcaMarkedView(t *testing.T) (*ReportRootCause, map[string][]string) {
	t.Helper()
	marks := map[string][]string{}
	next := 100
	var fill func(value reflect.Value, path string)
	fill = func(value reflect.Value, path string) {
		if at, ok := value.Addr().Interface().(*time.Time); ok {
			next++
			*at = time.Date(2026, 3, 1, 0, next, 0, 0, time.UTC)
			marks[path] = []string{at.Format(time.RFC3339), formatReportDateTimeIn(*at, time.UTC)}
			return
		}
		switch value.Kind() {
		case reflect.Pointer:
			value.Set(reflect.New(value.Type().Elem()))
			fill(value.Elem(), path)
		case reflect.Slice:
			value.Set(reflect.MakeSlice(value.Type(), 1, 1))
			fill(value.Index(0), path)
		case reflect.Struct:
			for i := range value.NumField() {
				field := value.Type().Field(i)
				if !field.IsExported() {
					continue // Nothing a format could show.
				}
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				if name == "" || name == "-" {
					name = field.Name
				}
				fill(value.Field(i), strings.TrimPrefix(path+"."+name, "."))
			}
		case reflect.String:
			next++
			value.SetString(fmt.Sprintf("Mark%dx", next))
			marks[path] = []string{value.String()}
		case reflect.Int, reflect.Int64:
			next++
			value.SetInt(int64(next))
			marks[path] = []string{fmt.Sprint(next)}
		case reflect.Float64:
			next++
			value.SetFloat(float64(next))
			marks[path] = []string{fmt.Sprint(next)}
		case reflect.Bool:
			value.SetBool(true)
			marks[path] = nil
		default:
			t.Fatalf("%s: no mark for a %s; add one", path, value.Kind())
		}
	}
	var view ReportRootCause
	fill(reflect.ValueOf(&view).Elem(), "")
	// These choose what is shown, so they hold a real value.
	view.Source = reportRootCauseV2
	marks["source"] = []string{"Root-cause v2", "v2"}
	view.Hypotheses[0].OnsetUncertaintyMs = 77_000
	marks["hypotheses.onset_uncertainty_ms"] = []string{"± 77 s", "+/- 77 s", "77000", "77,000"}
	marks["hypotheses.rank"] = []string{fmt.Sprintf("#%d", view.Hypotheses[0].Rank), fmt.Sprintf("hypothesis_%d", view.Hypotheses[0].Rank), fmt.Sprintf("Hypothesis %d", view.Hypotheses[0].Rank)}
	// The light HTML's script adds the number sign.
	marks["hypotheses.rank"] = append(marks["hypotheses.rank"], fmt.Sprintf(`"rank": %d`, view.Hypotheses[0].Rank))
	marks["hypotheses.severity"] = append(marks["hypotheses.severity"], strings.ToUpper(marks["hypotheses.severity"][0]), strings.ToLower(marks["hypotheses.severity"][0]))
	marks["observations.severity"] = append(marks["observations.severity"], strings.ToUpper(marks["observations.severity"][0]))
	marks["coverage.status"] = append(marks["coverage.status"], strings.ToLower(marks["coverage.status"][0]))
	// Inside a sentence a reason begins without a capital.
	for _, mark := range slices.Clone(marks["validity_reasons"]) {
		marks["validity_reasons"] = append(marks["validity_reasons"], rcaLowerFirst(mark))
	}
	return &view, marks
}

// rcaExportTexts is what each format says of a report's root cause.
func rcaExportTexts(t *testing.T, report *RunArchiveReport, profileID string) map[string]string {
	t.Helper()
	profile, _ := lookupRunArchiveReportProfile(profileID)
	manifest := consistencyMatrixManifest()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	parts := func(body []byte, match func(string) bool) string {
		t.Helper()
		archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		must(err)
		var text strings.Builder
		for _, file := range archive.File {
			if match(file.Name) {
				text.Write(readDOCXTestPart(t, archive, file.Name))
				text.WriteByte('\n')
			}
		}
		return text.String()
	}
	out := map[string]string{}
	page, err := renderRunArchiveHTMLReportWithAnnotations(report, profileID, nil, manifest)
	must(err)
	out["html"] = html.UnescapeString(rcaSectionHTML(t, string(page), "rca"))
	out["pdf"] = pdfASCIIText(strings.Join(buildRunArchiveReportPDFLines(report, profile, nil, manifest), "\n"))
	var docx, pptx, flat, bundle bytes.Buffer
	must(writeRunArchiveReportDOCXForProfile(report, &docx, profile, nil, manifest))
	// A run of text may be split where the document changes format.
	out["docx"] = html.UnescapeString(regexp.MustCompile(`</w:t></w:r><w:r>(<w:rPr>.*?</w:rPr>)?<w:t[^>]*>`).ReplaceAllString(parts(docx.Bytes(), func(name string) bool { return name == "word/document.xml" }), ""))
	must(writeReportPPTX(report, &pptx, profile, nil, manifest))
	out["pptx"] = html.UnescapeString(parts(pptx.Bytes(), func(name string) bool {
		return strings.HasSuffix(name, ".xml") && (strings.HasPrefix(name, "ppt/slides/") || strings.HasPrefix(name, "ppt/notesSlides/"))
	}))
	must(writeRunArchiveReportCSVWithProfileAndAnnotations(report, &flat, profileID, nil, manifest))
	var section []string
	for line := range strings.Lines(flat.String()) {
		if strings.HasPrefix(line, "rca,") {
			section = append(section, line)
		}
	}
	out["csv"] = strings.Join(section, "")
	must(writeRunArchiveAnalysisBundle(report, &bundle, profileID, nil, manifest))
	out["zip"] = parts(bundle.Bytes(), func(name string) bool { return strings.HasPrefix(name, "root_cause_") })
	light, _, err := renderLightDashboardHTML(report, profile, nil, manifest, lightDashboardRenderOptions{})
	must(err)
	payload, err := json.MarshalIndent(extractLightDashboardJSON(t, light).RootCause, "", " ")
	must(err)
	out["light"] = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(payload))
	return out
}

// TestRootCauseExportParity: every field of the root-cause model is in every
// format, or left out of it on purpose.
func TestRootCauseExportParity(t *testing.T) {
	view, marks := rcaMarkedView(t)
	for path := range marks {
		if _, decided := rcaExportFields[path]; !decided {
			t.Errorf("%s has no export decision: render it in every format, or say in rcaExportFields which leave it out and why", path)
		}
	}
	for path, omission := range rcaExportFields {
		if _, exists := marks[path]; !exists {
			t.Errorf("%s is decided but no field", path)
		}
		if omission != nil && (omission.reason == "" || len(omission.formats) == 0) {
			t.Errorf("%s is left out of nothing, or for no reason", path)
		}
	}
	report := consistencyMatrixReport()
	report.RootCauseView = view
	texts := rcaExportTexts(t, report, "engineer")
	for _, path := range slices.Sorted(maps.Keys(marks)) {
		omission := rcaExportFields[path]
		for _, format := range rcaExportFormats {
			omitted := omission != nil && slices.Contains(omission.formats, format)
			if len(marks[path]) == 0 {
				continue // A flag has no text of its own.
			}
			said := slices.ContainsFunc(marks[path], func(mark string) bool {
				return regexp.MustCompile(`(^|[^0-9A-Za-z])` + regexp.QuoteMeta(mark) + `($|[^0-9A-Za-z])`).MatchString(texts[format])
			})
			// A bare number may stand in a document for something else.
			bare := regexp.MustCompile(`^[0-9]+$`).MatchString(marks[path][0])
			if omitted == said && !(omitted && bare) {
				t.Errorf("%s: in %s = %t, decided %t", path, format, said, !omitted)
			}
		}
	}
}

// rcaExecutiveFields are what the decision detail keeps of the model, beside the
// charts it draws.
var rcaExecutiveFields = []string{"summary", "decision", "confidence", "validity", "validity_reasons", "acceptance", "causes_summary", "notes",
	"hypotheses.rank", "hypotheses.title", "hypotheses.confidence", "hypotheses.severity", "hypotheses.impact", "hypotheses.accepted.text",
	"hypotheses.onset", "hypotheses.onset_symptom", "hypotheses.recovery", "hypotheses.ended_at", "hypotheses.duration_note", "hypotheses.next_steps.text", "hypotheses.owner", "hypotheses.disproof_status"}

// TestRootCauseExecutiveDetailInEveryFormat: an executive report shows one
// hypothesis, how many more there are and what has to be decided, and no
// locator, identifier or evidence.
func TestRootCauseExecutiveDetailInEveryFormat(t *testing.T) {
	view, marks := rcaMarkedView(t)
	second := view.Hypotheses[0]
	second.Rank, second.Title = 2, "Second cause"
	view.Hypotheses = append(view.Hypotheses, second)
	report := consistencyMatrixReport()
	report.RootCauseView = view
	for format, text := range rcaExportTexts(t, report, "executive") {
		if strings.Contains(text, "Second cause") || !strings.Contains(text, "1 more ranked in the Engineer report") {
			t.Errorf("%s does not keep to one hypothesis", format)
		}
		for path, texts := range marks {
			// A number or a flag may stand for something else.
			if len(texts) == 0 || !strings.HasPrefix(texts[0], "Mark") && path != "hypotheses.onset" && path != "completed_at" {
				continue
			}
			omission := rcaExportFields[path]
			said := slices.ContainsFunc(texts, func(mark string) bool { return strings.Contains(text, mark) })
			kept := slices.Contains(rcaExecutiveFields, path) && (omission == nil || !slices.Contains(omission.formats, format))
			if said != kept && !strings.HasPrefix(path, "Charts.") {
				t.Errorf("%s: in the executive %s = %t, want %t", path, format, said, kept)
			}
		}
	}
}
