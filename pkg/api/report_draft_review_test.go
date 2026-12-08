package api

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

// TestReportDraftUnreadableStoredDraftIsReplaceable: a stored draft this build
// cannot decode reads as no draft (flagged), and a save at revision 0
// replaces it.
func TestReportDraftUnreadableStoredDraftIsReplaceable(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	if err := store.SaveRunReportAnnotations(storage.RunReportRecord{TestID: "native", Profile: reportDraftProfileKey, PayloadJSON: `{"definition":`}); err != nil {
		t.Fatal(err)
	}
	got := timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil)
	if body := decodeReportDraftReply(t, got); got.Code != http.StatusOK || !body.Unreadable || body.Revision != 0 || body.Definition != nil {
		t.Fatalf("GET: %d %s", got.Code, got.Body.String())
	}
	saved := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: sampleReportDraft()})
	if body := decodeReportDraftReply(t, saved); saved.Code != http.StatusOK || body.Revision != 1 || body.Unreadable {
		t.Fatalf("PUT: %d %s", saved.Code, saved.Body.String())
	}
	if body := decodeReportDraftReply(t, timeslotRequest(t, server, http.MethodGet, reportDraftRoute, nil)); body.Unreadable || body.Definition == nil {
		t.Fatalf("after the save: %+v", body)
	}
}

// TestReportDraftStoresMarkupCharactersUnescaped: '<', '>' and '&' take one
// stored byte each, so a draft accepted under the request cap fits the
// stored cap.
func TestReportDraftStoresMarkupCharactersUnescaped(t *testing.T) {
	server, store := baselineTestServer(t)
	comparisonArchiveFixture(t, server, store, "native", 100, 100)
	draft := sampleReportDraft()
	draft.Blocks[0].Note = strings.Repeat("<&>", 1000)
	if reply := timeslotRequest(t, server, http.MethodPut, reportDraftRoute, ReportDraftRequest{Definition: draft}); reply.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", reply.Code, reply.Body.String())
	}
	raw, stored, err := loadReportDraft(store, "native")
	if err != nil || stored == nil || !strings.Contains(raw, strings.Repeat("<&>", 1000)) || strings.Contains(raw, "\\u003c") {
		t.Fatalf("stored %d bytes, %v: %.300s", len(raw), err, raw)
	}
	if stored.Definition.Blocks[0].Note != draft.Blocks[0].Note {
		t.Fatal("the note did not round-trip")
	}
}

// raceDeletedTemplateStore deletes a template for real when the handler
// deletes it at a stale revision, as another editor's delete landing between
// the handler's read and its own delete would leave it.
type raceDeletedTemplateStore struct {
	*storage.SQLiteStore
}

func (s *raceDeletedTemplateStore) DeleteReportDefinitionIfRevision(id, projectID string, _ int64) (bool, error) {
	row, err := s.GetReportDefinition(id)
	if err != nil {
		return false, err
	}
	if _, err := s.SQLiteStore.DeleteReportDefinitionIfRevision(id, projectID, row.Revision); err != nil {
		return false, err
	}
	return false, nil
}

// TestReportDefinitionDeleteOfAGoneTemplateIsNotFound: a template deleted by
// someone else since it was loaded is 404, not a revision conflict; a name
// that differs only in case is the same name (409).
func TestReportDefinitionDeleteOfAGoneTemplateIsNotFound(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { base.Close() })
	server := NewServer(ServerConfig{Store: sqliteOverlay(&raceDeletedTemplateStore{SQLiteStore: base})})
	created := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, sampleReportTemplate("Weekly"))
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	template := decodeReportTemplate(t, created)
	if reply := timeslotRequest(t, server, http.MethodPost, reportTemplatesRoute, sampleReportTemplate(" WEEKLY ")); reply.Code != http.StatusConflict {
		t.Fatalf("the same name in another case: %d %s", reply.Code, reply.Body.String())
	}
	if reply := timeslotRequest(t, server, http.MethodDelete, templateRoute(template.Definition.ID, "&revision=1"), nil); reply.Code != http.StatusNotFound {
		t.Fatalf("delete of a template deleted meanwhile: %d %s", reply.Code, reply.Body.String())
	}
}
