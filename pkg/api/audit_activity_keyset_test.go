package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// TestAuditAndActivityEndpointsPageByAfterCursor: the audit list and the
// project activity list accept after=<id of the last event seen>, and walking
// by it returns the same pages as walking by offset, rows that tie on
// created_at included (data-model remediation WP5.8).
func TestAuditAndActivityEndpointsPageByAfterCursor(t *testing.T) {
	server, store := newAuditTestServer(t)
	defer store.Close()
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for i, id := range []string{"cursor-c", "cursor-a", "cursor-e", "cursor-b", "cursor-d"} {
		created := at.Add(time.Duration(i/2) * time.Second)
		if err := store.SaveAuditEvent(&storage.AuditEvent{ID: id, Action: "script.update", ActorType: "user", ActorSubject: "user:a", ProjectID: "default", ResourceType: "script", ResourceID: "s", Status: "success", CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveObjectActivity(&storage.ObjectActivityEvent{ID: id, ProjectID: "default", ResourceType: "script", ResourceID: "s", ResourceName: "S", Action: "modify", ActorType: "user", ActorSubject: "user:a", Status: "success", CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, into any) {
		t.Helper()
		w := httptest.NewRecorder()
		server.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	auditPage := func(query string) []string {
		var response AuthAuditEventListResponse
		get("/api/v1/auth/audit-events?action=script.update&limit=2"+query, &response)
		ids := []string{}
		for _, event := range response.Events {
			ids = append(ids, event.ID)
		}
		return ids
	}
	activityPage := func(query string) ([]string, bool) {
		var response ObjectActivityListResponse
		get("/api/v1/projects/default/activity?resource_type=script&limit=2"+query, &response)
		ids := []string{}
		for _, event := range response.Events {
			ids = append(ids, event.ID)
		}
		return ids, response.HasMore
	}
	want := []string{"cursor-d", "cursor-b", "cursor-e", "cursor-a", "cursor-c"}

	if got := append(append(auditPage(""), auditPage("&offset=2")...), auditPage("&offset=4")...); !slices.Equal(got, want) {
		t.Fatalf("audit by offset = %v, want %v", got, want)
	}
	if got := append(append(auditPage(""), auditPage("&after=cursor-b")...), auditPage("&after=cursor-a")...); !slices.Equal(got, want) {
		t.Fatalf("audit by cursor = %v, want %v", got, want)
	}
	if got := auditPage("&after=cursor-c"); len(got) != 0 {
		t.Fatalf("audit after the last event = %v, want none", got)
	}

	first, more := activityPage("")
	second, moreAfterSecond := activityPage("&after=" + first[len(first)-1])
	third, moreAfterThird := activityPage("&after=" + second[len(second)-1])
	if got := append(append(first, second...), third...); !slices.Equal(got, want) || !more || !moreAfterSecond || moreAfterThird {
		t.Fatalf("activity by cursor = %v (has_more %t, %t, %t), want %v with has_more true, true, false", got, more, moreAfterSecond, moreAfterThird, want)
	}
}
