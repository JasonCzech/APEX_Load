package api

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// Two codes beside each other are both said in words, and a user's own name that is
// one of the engine's codes stays as it is.
func TestRCACodesInWordsLeaveNamesAlone(t *testing.T) {
	code := ""
	for _, kind := range []string{signatures.KindProviderEvent, signatures.KindValidityAnomaly} {
		if strings.Contains(kind, "_") {
			code = kind
			break
		}
	}
	if code == "" {
		t.Fatal("no code of two words")
	}
	word := guidanceKindLabel(code)
	if got, want := rcaKindsInWords(code+" "+code+" "+code), word+" "+word+" "+word; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	series := "transaction/" + code + "/p95_ms"
	words := seriesWordsOf([]string{series})
	title := rcaSeriesTitle(series)
	for text, want := range map[string]string{
		series + " rose with " + code:      title + " rose with " + word,
		"nothing came before " + series:    "Nothing came before " + title,
		series + " and " + series + " too": title + " and " + title + " too",
	} {
		if got := words.say(text, rcaSentence); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// A span of doubt has its dates, so that a report can write it in its own zone.
func TestRootCauseDoubtSpanIsInTheReportsZone(t *testing.T) {
	zone, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	from := time.Date(2026, 10, 5, 23, 58, 0, 0, time.UTC)
	reason := "the run was suspect from 23:58:00 to 00:04:00 (dropped_results), during the symptom, so it may come from the load generators rather than the system"
	a.Hypotheses[0].ConfidenceReasons = []string{reason}
	a.Hypotheses[0].ConfidenceCap = &rca.ConfidenceCap{Window: &rca.TimeRange{Start: from, End: from.Add(6 * time.Minute)}, Reason: reason}
	view := reportRootCauseFromV2(a, nil)
	const want = "from 2026-10-05 23:58:00 UTC to 2026-10-06 00:04:00 UTC"
	for where, text := range map[string]string{"reasons": strings.Join(view.Hypotheses[0].Reasons, "\n"), "narrative": strings.Join(narrativeLines(view.Narrative), "\n")} {
		if !strings.Contains(text, want) {
			t.Errorf("%s: %s", where, text)
		}
		if got := rcaTimesIn(text, zone); !strings.Contains(got, "from Oct 5, 2026, 6:58:00 PM CDT to Oct 5, 2026, 7:04:00 PM CDT") {
			t.Errorf("%s: %s", where, got)
		}
	}
}

// A cause that stands in for symptoms the assessment no longer has says whether it
// was there throughout, as a symptom does.
func TestRootCauseOnsetOfACauseSaysThroughout(t *testing.T) {
	a := narrativeTestAssessment(rca.ConfidenceHigh)
	cause := a.Hypotheses[0].Chain[0].From
	kept := a.Anomalies[:0]
	for _, x := range a.Anomalies {
		if x.ID == cause {
			x.Scope = rca.ScopeLoad
			a.Detection.Params.LevelSettle = 30 * time.Second
			a.Detection.Levels = []rca.LoadLevel{{Start: x.Onset, End: x.Onset.Add(5 * time.Minute)}}
			kept = append(kept, x)
		}
	}
	a.Anomalies = kept
	if len(kept) != 1 || !rcaChangedThroughout(a, kept[0]) {
		t.Fatal("the cause was not there throughout")
	}
	if h := reportRootCauseFromV2(a, nil).Hypotheses[0]; h.Onset == nil || !h.ChangedThroughout {
		t.Errorf("%v %t", h.Onset, h.ChangedThroughout)
	}
}

// Each link setting that does not fit is told, and none that does.
func TestConnectionLinkFaultsNameEachSetting(t *testing.T) {
	target := &connectionLinkTarget{hosts: []string{"dt.example.test"}, defaultTrace: func(ConnectionLinkSettings) string { return "" }}
	settings := ConnectionLinkSettings{TraceTemplate: "https://old.example.test/{trace_id}", WindowTemplate: "https://dt.example.test/?from={from_utc}&to={to_utc}", EntityTemplate: "https://dt.example.test/entity"}
	faults := connectionLinkFaults(target, settings)
	if len(faults) != 2 || faults[0].setting != linkSettingTraceTemplate || faults[1] != (connectionLinkFault{linkSettingEntityTemplate, "it must use {entity_id}"}) {
		t.Errorf("%+v", faults)
	}
	if err := validateConnectionLinkSettings(target, settings); err == nil || !strings.HasPrefix(err.Error(), "trace_template: ") {
		t.Error(err)
	}
}

// Names come from the system under test: whatever they hold, each part of the Word
// and PowerPoint files is well-formed and holds the name as text.
func TestRootCauseNamesAreTextInWordAndPowerPoint(t *testing.T) {
	const evil = `Shop "A" & 'B' </w:t></a:t><script a="1">]]>` + "\x01\x0b\ufffe"
	a, series, levels := rcaChartFixture()
	view := reportRootCauseFromV2(a, nil)
	view.Charts = rcaChartsOf(rcaAnalysisPayload{Assessment: a, Charts: rcaHypothesisCharts(a, series, levels, nil)})
	for i := range view.Charts {
		for j := range view.Charts[i].Series {
			view.Charts[i].Series[j].Title = evil
		}
	}
	h := &view.Hypotheses[0]
	h.Title, h.OnsetSymptom, h.Owner, h.Disproof = evil, evil, evil, evil
	h.Reasons, h.Impact, h.Path, h.Evidence = []string{evil}, []string{evil}, []string{evil, evil}, []string{evil}
	h.NextSteps = append(h.NextSteps, ReportNextStep{Kind: rcaStepCheck, Text: evil})
	view.Narrative.Headline, view.Decision, view.Notes = evil, evil, []string{evil}
	report := consistencyMatrixReport()
	report.RootCauseView = &view
	for _, id := range []string{"engineer", "executive"} {
		profile, _ := lookupRunArchiveReportProfile(id)
		var docx, pptx bytes.Buffer
		if err := errors.Join(writeRunArchiveReportDOCXForProfile(report, &docx, profile, nil, consistencyMatrixManifest()), writeReportPPTX(report, &pptx, profile, nil, consistencyMatrixManifest())); err != nil {
			t.Fatal(err)
		}
		for format, body := range map[string][]byte{"docx": docx.Bytes(), "pptx": pptx.Bytes()} {
			archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
			if err != nil {
				t.Fatal(err)
			}
			named := false
			for _, file := range archive.File {
				if !strings.HasSuffix(file.Name, ".xml") && !strings.HasSuffix(file.Name, ".rels") {
					continue
				}
				decoder := xml.NewDecoder(bytes.NewReader(readDOCXTestPart(t, archive, file.Name)))
				for {
					token, err := decoder.Token()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						t.Fatalf("%s %s %s: %v", id, format, file.Name, err)
					}
					switch token := token.(type) {
					case xml.CharData:
						named = named || strings.Contains(string(token), "<script")
					case xml.StartElement:
						if token.Name.Local == "script" {
							t.Errorf("%s %s %s: a name is markup", id, format, file.Name)
						}
						named = named || slices.ContainsFunc(token.Attr, func(a xml.Attr) bool { return strings.Contains(a.Value, "<script") })
					}
				}
			}
			if !named {
				t.Errorf("%s %s does not hold the name", id, format)
			}
		}
	}
}

// The chart of what no hypothesis explains is asked for by the ID the list gives it,
// where the analysis leaves anything unexplained.
func TestRCAChartsRouteKnowsTheUnexplained(t *testing.T) {
	for _, left := range []bool{true, false} {
		a := rcaHandoffAssessment()
		a.UnexplainedSymptoms = nil
		want := http.StatusNotFound
		if left {
			a.UnexplainedSymptoms, want = []string{a.Anomalies[1].ID}, http.StatusOK
		}
		server, _, path := rcaHandoffServer(t, a, false, false)
		path = strings.TrimSuffix(path, "/handoff") + "/charts?hypothesis="
		if reply := timeslotRequest(t, server, http.MethodGet, path+rcaUnexplainedChartID, nil); reply.Code != want {
			t.Errorf("unexplained %t: %d %s", left, reply.Code, reply.Body)
		}
		if reply := timeslotRequest(t, server, http.MethodGet, path+"unknown", nil); reply.Code != http.StatusNotFound {
			t.Errorf("unknown: %d", reply.Code)
		}
	}
}
