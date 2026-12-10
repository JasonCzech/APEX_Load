package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/jasonczech/apexload/pkg/storage"
)

func TestListReportDefinitionsReturnsBuiltins(t *testing.T) {
	server, _ := baselineTestServer(t)
	reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/reports/definitions?project_id="+storage.DefaultProjectID, nil)
	if reply.Code != http.StatusOK {
		t.Fatalf("status %d %s", reply.Code, reply.Body.String())
	}
	var body ReportDefinitionsResponse
	if err := json.Unmarshal(reply.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body.Definitions, builtinReportDefinitions()) {
		t.Fatalf("definitions = %+v", body.Definitions)
	}
	if body.CatalogVersion != reportBlockCatalogVersion() {
		t.Fatalf("catalog version %q, want %q", body.CatalogVersion, reportBlockCatalogVersion())
	}
	ids := []string{}
	for _, def := range body.Definitions {
		ids = append(ids, def.ID)
	}
	if !reflect.DeepEqual(ids, []string{"builtin:executive", "builtin:engineer", "builtin:audit"}) {
		t.Fatalf("ids = %v", ids)
	}
	if reply := timeslotRequest(t, server, http.MethodGet, "/api/v1/reports/definitions", nil); reply.Code != http.StatusBadRequest {
		t.Fatalf("without project_id: status %d", reply.Code)
	}
}

func TestListReportDefinitionsRequiresProjectViewer(t *testing.T) {
	const path = "/api/v1/reports/definitions"
	got, ok := accessRequirementFromRouteCatalog(http.MethodGet, path)
	if !ok {
		t.Fatal("route is absent from the authorization catalog")
	}
	if got.ProjectLookup == nil || !reflect.DeepEqual(got.ProjectRoles, []string{RoleViewer, RoleEditor, RoleProjectAdmin}) || !reflect.DeepEqual(got.GlobalRoles, []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin}) {
		t.Fatalf("access = %+v", got)
	}
	if _, ok := classifyRoute(http.MethodGet, path); !ok {
		t.Fatal("route is not classified")
	}

	server, _ := baselineTestServer(t)
	enableTrustedHeaderAuth(t, server)
	route := path + "?project_id=" + storage.DefaultProjectID
	if reply := harDownloadRequest(t, server, route, "defs-viewer", storage.DefaultProjectID+"="+RoleViewer); reply.Code != http.StatusOK {
		t.Fatalf("project viewer: status %d %s", reply.Code, reply.Body.String())
	}
	if reply := harDownloadRequest(t, server, route, "defs-other", "another-project="+RoleEditor); reply.Code != http.StatusForbidden {
		t.Fatalf("another project's editor: status %d", reply.Code)
	}
	if reply := harDownloadRequest(t, server, path, "defs-viewer", storage.DefaultProjectID+"="+RoleViewer); reply.Code != http.StatusBadRequest {
		t.Fatalf("without project_id: status %d", reply.Code)
	}
}
