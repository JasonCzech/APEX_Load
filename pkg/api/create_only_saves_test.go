package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

// takenIDCreateStore answers every create as if its freshly minted id were
// already taken, which the handlers cannot otherwise provoke.
type takenIDCreateStore struct {
	SQLiteStore *storage.SQLiteStore
}

func (*takenIDCreateStore) CreateReusableBlock(*storage.ReusableBlock) error {
	return storage.ErrReusableBlockExists
}

func (*takenIDCreateStore) CreateMonitoringCollector(*storage.MonitoringCollector) error {
	return storage.ErrMonitoringCollectorExists
}

func TestCreateHandlersAnswerTakenIDWithConflict(t *testing.T) {
	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "apexload.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SaveProject(&storage.Project{ID: "proj-taken", Name: "Taken", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{Store: sqliteOverlay(&takenIDCreateStore{SQLiteStore: store})})

	for _, tc := range []struct {
		path string
		body map[string]any
		want string
	}{
		{"/api/v1/scripts/authoring/components", map[string]any{"project_id": "proj-taken", "name": "Group"}, storage.ErrReusableBlockExists.Error()},
		{"/api/v1/monitoring/collectors", map[string]any{"project_id": "proj-taken", "name": "edge"}, storage.ErrMonitoringCollectorExists.Error()},
	} {
		body, _ := json.Marshal(tc.body)
		req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		server.mux.ServeHTTP(resp, req)
		if resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), tc.want) {
			t.Fatalf("POST %s with a taken id = %d %s, want 409 %q", tc.path, resp.Code, resp.Body.String(), tc.want)
		}
		if strings.Contains(resp.Body.String(), "token") {
			t.Fatalf("POST %s conflict leaked a token: %s", tc.path, resp.Body.String())
		}
	}
}
