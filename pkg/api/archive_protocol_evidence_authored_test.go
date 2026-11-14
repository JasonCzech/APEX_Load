package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/engine"
)

// protocol_evidence the engine marked (engine.ProtocolEvidenceAuthoredRequestMarker)
// keeps its authored request-describing entries in the archive; every other
// entry, and unmarked evidence entirely, keeps the full name/shape scrub.
func TestArchiveSanitizerHonoursProtocolEvidenceAuthoredMarker(t *testing.T) {
	const (
		literal  = "lit-archive-evidence-8201"
		response = "resp-archive-evidence-8202"
	)
	for _, marked := range []bool{true, false} {
		evidence := map[string]any{
			"protocol":  "network",
			"operation": "ldap_bind",
			"target":    "ldap://svc:" + literal + "@directory.example.test/?password=" + literal,
			"metadata": map[string]any{
				"headers":     map[string]any{"Authorization": "Bearer " + literal},
				"params":      map[string]any{"password": literal, "nested": map[string]any{"client_secret": literal}},
				"soap":        map[string]any{"action": "urn:Login"},
				"extractions": map[string]any{"session_token": response},
				"error":       "server said password=" + response,
			},
			"records": map[string]any{"password": response},
		}
		if marked {
			evidence[archivedEvidenceAuthoredMarker] = true
		}
		event := TransactionEvent{ActionName: "ldap", ProtocolEvidence: evidence}
		sanitizeArchivedTransaction(&event)
		encoded, err := json.Marshal(event.ProtocolEvidence)
		if err != nil {
			t.Fatal(err)
		}
		text := string(encoded)
		if strings.Contains(text, response) {
			t.Fatalf("marked=%v: response-derived value kept: %s", marked, text)
		}
		visible := strings.Count(text, literal)
		if marked && visible != 5 {
			t.Fatalf("marked evidence lost authored values (%d visible): %s", visible, text)
		}
		if !marked && visible != 0 {
			t.Fatalf("unmarked evidence kept authored values: %s", text)
		}
		if got, _ := event.ProtocolEvidence[archivedEvidenceAuthoredMarker].(bool); got != marked {
			t.Fatalf("marker = %v, want %v", got, marked)
		}
	}
}

// Every entry the engine treats as authored request content (its exported key
// sets) keeps a sensitively named authored literal in the archive when the
// evidence is marked, and loses it when unmarked, so the archive cannot drift
// from the live view.
func TestArchiveSanitizerKeepsEveryEngineAuthoredEvidenceKey(t *testing.T) {
	const literal = "lit-archive-authored-key-8301"
	topLevel := engine.ProtocolEvidenceAuthoredKeys()
	metadataKeys := engine.ProtocolEvidenceAuthoredMetadataKeys()
	if len(topLevel) == 0 || len(metadataKeys) == 0 {
		t.Fatalf("engine authored key sets are empty: %v %v", topLevel, metadataKeys)
	}
	for _, marked := range []bool{true, false} {
		evidence := map[string]any{"protocol": "network"}
		metadata := map[string]any{}
		for _, key := range topLevel {
			evidence[key] = map[string]any{"password": literal}
		}
		for _, key := range metadataKeys {
			metadata[key] = map[string]any{"password": literal}
		}
		evidence["metadata"] = metadata
		if marked {
			evidence[engine.ProtocolEvidenceAuthoredRequestMarker] = true
		}
		event := TransactionEvent{ActionName: "authored", ProtocolEvidence: evidence}
		sanitizeArchivedTransaction(&event)
		gotMetadata, _ := event.ProtocolEvidence["metadata"].(map[string]any)
		check := func(where string, value any) {
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if kept := strings.Contains(string(encoded), literal); kept != marked {
				t.Fatalf("marked=%v: %s kept literal = %v: %s", marked, where, kept, encoded)
			}
		}
		for _, key := range topLevel {
			check(key, event.ProtocolEvidence[key])
		}
		for _, key := range metadataKeys {
			check("metadata."+key, gotMetadata[key])
		}
	}
}
