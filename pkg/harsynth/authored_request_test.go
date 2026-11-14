package harsynth

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// An entry whose request side the engine marked AuthoredRequestRetained (the
// script left config.log.redact_run_evidence off) keeps its authored request in
// the synthetic HAR; the response side and unmarked entries are scrubbed as before.
func TestSyntheticHARKeepsEngineMarkedAuthoredRequest(t *testing.T) {
	const (
		literal  = "lit-har-secret-8201"
		response = "resp-har-secret-8202"
	)
	for _, marked := range []bool{true, false} {
		var out bytes.Buffer
		w := NewWriter(&out, Metadata{HAROptions: &protocol.ReplayHAROptions{Bodies: "both"}})
		h := protocol.NewReplayHARExchange()
		h.RequestBody = &protocol.ReplayHARBody{State: "retained", MimeType: "application/json", Text: `{"client_secret":"` + literal + `"}`}
		h.ResponseBody = &protocol.ReplayHARBody{State: "retained", MimeType: "application/json", Text: `{"client_secret":"` + response + `"}`}
		if err := w.Add(Entry{Network: protocol.NetworkEntry{
			AuthoredRequestRetained: marked,
			URL:                     "https://api.example.test/login?client_secret=" + literal,
			Method:                  "POST",
			RequestHeaders:          map[string]string{"Authorization": "Bearer " + literal},
			ResponseHeaders:         map[string]string{"Set-Cookie": "sid=" + response},
			HAR:                     h,
		}}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Close(); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if strings.Contains(text, response) {
			t.Fatalf("marked=%v: response value kept: %s", marked, text)
		}
		for _, want := range []string{`"url":"https://api.example.test/login?client_secret=` + literal, `"value":"Bearer ` + literal} {
			if strings.Contains(text, want) != marked {
				t.Fatalf("marked=%v: %q present=%v: %s", marked, want, !marked, text)
			}
		}
	}
}

// The _apexload block counts the entries whose request side kept the
// script-authored values, while the sensitivity label stays "scrubbed".
func TestSyntheticHARCountsAuthoredRequestRetainedEntries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marked []bool
		want   int64
	}{
		{name: "one retained of two", marked: []bool{true, false}, want: 1},
		{name: "none retained", marked: []bool{false}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			w := NewWriter(&out, Metadata{})
			for _, marked := range tc.marked {
				if err := w.Add(Entry{RecordTime: time.Unix(1700000000, 0), Network: protocol.NetworkEntry{
					AuthoredRequestRetained: marked,
					URL:                     "https://api.example.test/login",
					Method:                  "POST",
				}}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := w.Close(); err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Log struct {
					Sensitivity string         `json:"_apexloadSensitivity"`
					Meta        map[string]any `json:"_apexload"`
				} `json:"log"`
			}
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Log.Meta["entry_count"] != float64(len(tc.marked)) {
				t.Fatalf("entry_count = %v, want %d", doc.Log.Meta["entry_count"], len(tc.marked))
			}
			if doc.Log.Sensitivity != "scrubbed" {
				t.Fatalf("sensitivity = %q, want scrubbed", doc.Log.Sensitivity)
			}
			got, present := doc.Log.Meta["authored_request_retained_entries"]
			if tc.want == 0 {
				if present {
					t.Fatalf("authored_request_retained_entries = %v, want absent", got)
				}
				return
			}
			if got != float64(tc.want) {
				t.Fatalf("authored_request_retained_entries = %v, want %d", got, tc.want)
			}
		})
	}
}
