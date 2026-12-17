package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

func sendCommitDataPoolRequest(t *testing.T, server *Server, poolID, role, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/data-pools/"+poolID+"/commit", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("X-Auth-Request-User", "pool-editor")
		req.Header.Set("X-APEXLoad-Project-Roles", role)
	}
	w := httptest.NewRecorder()
	server.mux.ServeHTTP(w, req)
	return w
}

func TestDataPoolCommitDryRunImpactGuardReplaceAndCopy(t *testing.T) {
	s, store := newAuditTestServer(t)
	defer store.Close()
	enableTrustedHeaderAuth(t, s)

	now := time.Now().UTC().Truncate(time.Microsecond)
	projectID := storage.DefaultProjectID
	pool := &storage.SharedDataPool{
		ID:        "pool-commit-1",
		Name:      "Accounts",
		Columns:   []string{"username", "tier", "region"},
		ProjectID: projectID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SaveDataPool(pool); err != nil {
		t.Fatal(err)
	}
	seed := []*storage.SharedDataPoolRow{
		{ID: "row-1", PoolID: pool.ID, Data: map[string]string{"username": "alice", "tier": "gold", "region": "us-east"}, Status: "active"},
		{ID: "row-2", PoolID: pool.ID, Data: map[string]string{"username": "bob", "tier": "silver", "region": "eu-west"}, Status: "active"},
		{ID: "row-3", PoolID: pool.ID, Data: map[string]string{"username": "carol", "tier": "bronze", "region": "us-east"}, Status: "active"},
	}
	if err := store.BulkReplaceDataPoolRows(pool.ID, seed, true); err != nil {
		t.Fatal(err)
	}
	script := &dsl.Script{
		ID:        "script-commit-impact",
		Name:      "Login flow",
		ProjectID: projectID,
		Protocol:  "http",
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{
			{Name: "accounts", Type: dsl.DataSourceTypeDataPool, PoolID: pool.ID, PoolName: pool.Name},
		},
		Parameters: []dsl.Parameter{
			{Name: "Tier", Type: "file", DataSource: "accounts", Column: "tier"},
		},
		Actions: []dsl.Action{
			{Name: "login", Type: "request", Method: "POST", Target: "/login?user={{data.accounts.username}}"},
		},
	}
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}

	loadedPool, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := store.DataPoolRowsPageState(pool.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Viewer role cannot commit edits.
	viewerResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleViewer, `{"mode":"replace","dry_run":true}`)
	if viewerResp.Code != http.StatusForbidden {
		t.Fatalf("viewer commit status = %d %s, want 403", viewerResp.Code, viewerResp.Body.String())
	}

	// Dry-run replace dropping "tier" reports breaking script impact without mutating rows.
	breakingBody, _ := json.Marshal(DataPoolCommitRequest{
		Mode:           "replace",
		DryRun:         true,
		IfUpdatedAt:    loadedPool.UpdatedAt.Format(time.RFC3339Nano),
		IfRowsRevision: rev,
		Columns:        []string{"username", "region"},
		HasColumns:     true,
		RemovedColumns: []string{"tier"},
		UpdatedRows: map[string]map[string]string{
			"row-1": {"username": "alice", "region": "us-west"},
		},
		DeletedRowIDs: []string{"row-3"},
		AddedRows:     []map[string]string{{"username": "dave", "region": "us-east"}},
	})
	dryResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(breakingBody))
	if dryResp.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d %s, want 200", dryResp.Code, dryResp.Body.String())
	}
	var dryPayload DataPoolCommitResponse
	if err := json.Unmarshal(dryResp.Body.Bytes(), &dryPayload); err != nil {
		t.Fatal(err)
	}
	if !dryPayload.DryRun || !dryPayload.ScriptImpact.Breaking || dryPayload.ScriptImpact.LinkedScriptCount != 1 || len(dryPayload.ScriptImpact.AffectedScripts) != 1 {
		t.Fatalf("dry-run payload = %+v, want breaking impact on 1 script", dryPayload)
	}
	if got := strings.Join(dryPayload.ScriptImpact.AffectedScripts[0].MissingColumns, ","); got != "tier" {
		t.Fatalf("missing columns = %q, want tier", got)
	}

	// Breaking replace without acknowledgment is refused with 409 data_pool_script_impact.
	commitBlockedBody, _ := json.Marshal(DataPoolCommitRequest{
		Mode:           "replace",
		IfUpdatedAt:    loadedPool.UpdatedAt.Format(time.RFC3339Nano),
		IfRowsRevision: rev,
		Columns:        []string{"username", "region"},
		HasColumns:     true,
		RemovedColumns: []string{"tier"},
	})
	blockedResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(commitBlockedBody))
	if blockedResp.Code != http.StatusConflict {
		t.Fatalf("blocked replace status = %d %s, want 409", blockedResp.Code, blockedResp.Body.String())
	}
	var blockedBody struct {
		Code         string               `json:"code"`
		ScriptImpact DataPoolScriptImpact `json:"script_impact"`
	}
	if err := json.Unmarshal(blockedResp.Body.Bytes(), &blockedBody); err != nil {
		t.Fatal(err)
	}
	if blockedBody.Code != "data_pool_script_impact" || !blockedBody.ScriptImpact.Breaking {
		t.Fatalf("blocked response = %+v", blockedBody)
	}

	// Filtered copy succeeds without mutating the source pool, and replays idempotently.
	copyKey := uuid.NewString()
	copyReq, _ := json.Marshal(DataPoolCommitRequest{
		Mode:           "filtered_copy",
		IdempotencyKey: copyKey,
		IfRowsRevision: rev,
		TargetName:     "US East Accounts",
		UpdatedRows: map[string]map[string]string{
			"row-1": {"username": "alice-2", "tier": "platinum", "region": "us-east"},
		},
		AddedRows: []map[string]string{{"username": "erin", "tier": "silver", "region": "us-east"}},
		FilterQuery: &DataPoolFilterQueryInput{
			ColumnFilters: map[string][]string{"region": {"us-east"}},
			Sort:          "username",
			Order:         "asc",
		},
	})
	copyResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(copyReq))
	if copyResp.Code != http.StatusCreated {
		t.Fatalf("filtered_copy status = %d %s, want 201", copyResp.Code, copyResp.Body.String())
	}
	var copyPayload DataPoolCommitResponse
	if err := json.Unmarshal(copyResp.Body.Bytes(), &copyPayload); err != nil {
		t.Fatal(err)
	}
	if copyPayload.Replayed || copyPayload.RowCount != 3 || copyPayload.DataPool == nil || copyPayload.DataPool.Name != "US East Accounts" {
		t.Fatalf("filtered_copy payload = %+v", copyPayload)
	}
	copiedRows, err := store.ListDataPoolRows(copyPayload.DataPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(copiedRows) != 3 || copiedRows[0].Data["username"] != "alice-2" || copiedRows[1].Data["username"] != "carol" || copiedRows[2].Data["username"] != "erin" {
		t.Fatalf("copied rows = %+v, want sorted [alice-2, carol, erin]", copiedRows)
	}

	replayResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(copyReq))
	if replayResp.Code != http.StatusOK {
		t.Fatalf("replay status = %d %s, want 200", replayResp.Code, replayResp.Body.String())
	}
	var replayPayload DataPoolCommitResponse
	if err := json.Unmarshal(replayResp.Body.Bytes(), &replayPayload); err != nil || !replayPayload.Replayed || replayPayload.DataPool.ID != copyPayload.DataPool.ID {
		t.Fatalf("replay payload = %+v err=%v", replayPayload, err)
	}
	mismatchReq := strings.Replace(string(copyReq), "US East Accounts", "Different Name", 1)
	if mismatchResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, mismatchReq); mismatchResp.Code != http.StatusConflict {
		t.Fatalf("conflicting replay = %d %s, want 409", mismatchResp.Code, mismatchResp.Body.String())
	}

	// Replace succeeds when breaking script impact is explicitly acknowledged.
	ackBody, _ := json.Marshal(DataPoolCommitRequest{
		Mode:                      "replace",
		IfUpdatedAt:               loadedPool.UpdatedAt.Format(time.RFC3339Nano),
		IfRowsRevision:            rev,
		Columns:                   []string{"username", "region"},
		HasColumns:                true,
		RemovedColumns:            []string{"tier"},
		UpdatedRows:               map[string]map[string]string{"row-1": {"username": "alice", "region": "us-west"}},
		DeletedRowIDs:             []string{"row-3"},
		AddedRows:                 []map[string]string{{"username": "dave", "region": "us-east"}},
		AllowBreakingScriptImpact: true,
	})
	replaceResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(ackBody))
	if replaceResp.Code != http.StatusOK {
		t.Fatalf("acknowledged replace status = %d %s, want 200", replaceResp.Code, replaceResp.Body.String())
	}
	var replacePayload DataPoolCommitResponse
	if err := json.Unmarshal(replaceResp.Body.Bytes(), &replacePayload); err != nil {
		t.Fatal(err)
	}
	if replacePayload.RowCount != 3 || replacePayload.Revision == rev {
		t.Fatalf("replace payload = %+v, want RowCount=3 and advanced revision (was %s)", replacePayload, rev)
	}
	rowsAfter, err := store.ListDataPoolRows(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasTier := rowsAfter[1].Data["tier"]; hasTier {
		t.Fatalf("row-2 still contains stripped column tier: %+v", rowsAfter[1].Data)
	}

	// Stale revision after replace answers 409.
	staleResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, string(ackBody))
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("stale replace = %d %s, want 409", staleResp.Code, staleResp.Body.String())
	}

	// Archived pool refuses replace with 409.
	latestPool, err := store.GetDataPool(pool.ID)
	if err != nil {
		t.Fatal(err)
	}
	archAt := time.Now().UTC().Truncate(time.Microsecond)
	latestPool.ArchivedAt = &archAt
	if ok, err := store.UpdateDataPoolIfUnchanged(latestPool, latestPool.UpdatedAt); err != nil || !ok {
		t.Fatalf("archive pool failed: ok=%v err=%v", ok, err)
	}
	archResp := sendCommitDataPoolRequest(t, s, pool.ID, projectID+"="+RoleEditor, `{"mode":"replace"}`)
	if archResp.Code != http.StatusConflict {
		t.Fatalf("archived replace = %d %s, want 409", archResp.Code, archResp.Body.String())
	}

	events, err := store.ListAuditEvents(storage.AuditEventFilter{Action: "data_pool.commit", ResourceID: pool.ID, Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("commit audit events = %+v err=%v, want 1", events, err)
	}

	// Copy idempotency replay preserves active_row_count and script_impact, while mismatched options return 409.
	copyPool := &storage.SharedDataPool{
		ID:        "pool-copy-replay",
		Name:      "Replay Source",
		Columns:   []string{"username", "tier"},
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(copyPool); err != nil {
		t.Fatal(err)
	}
	if err := store.BulkReplaceDataPoolRows(copyPool.ID, []*storage.SharedDataPoolRow{
		{ID: "cr-1", Data: map[string]string{"username": "u1", "tier": "gold"}, Status: "active"},
		{ID: "cr-2", Data: map[string]string{"username": "u2", "tier": "silver"}, Status: "active"},
	}, true); err != nil {
		t.Fatal(err)
	}
	idempBody := `{"mode":"copy","idempotency_key":"33333333-3333-4333-8333-333333333333","target_name":"Copied pool","target_description":"first desc"}`
	firstCopyResp := sendCommitDataPoolRequest(t, s, copyPool.ID, projectID+"="+RoleEditor, idempBody)
	if firstCopyResp.Code != http.StatusCreated {
		t.Fatalf("first copy = %d %s, want 201", firstCopyResp.Code, firstCopyResp.Body.String())
	}
	replayCopyResp := sendCommitDataPoolRequest(t, s, copyPool.ID, projectID+"="+RoleEditor, idempBody)
	if replayCopyResp.Code != http.StatusOK {
		t.Fatalf("replay copy = %d %s", replayCopyResp.Code, replayCopyResp.Body.String())
	}
	var copyReplayPayload DataPoolCommitResponse
	if err := json.Unmarshal(replayCopyResp.Body.Bytes(), &copyReplayPayload); err != nil {
		t.Fatal(err)
	}
	if !copyReplayPayload.Replayed || copyReplayPayload.ActiveRowCount != 2 || copyReplayPayload.ScriptImpact.HasNoActiveRows {
		t.Fatalf("copyReplayPayload = %+v, want Replayed=true ActiveRowCount=2 HasNoActiveRows=false", copyReplayPayload)
	}
	mismatchResp := sendCommitDataPoolRequest(t, s, copyPool.ID, projectID+"="+RoleEditor, `{"mode":"copy","idempotency_key":"33333333-3333-4333-8333-333333333333","target_name":"Copied pool","target_description":"other desc"}`)
	if mismatchResp.Code != http.StatusConflict {
		t.Fatalf("mismatched copy idempotency = %d %s, want 409", mismatchResp.Code, mismatchResp.Body.String())
	}

	// Clearing all values of a script-read column triggers 409 EmptyColumns,
	// while an archived script allows replace without allow_breaking_script_impact.
	impactPool := &storage.SharedDataPool{
		ID:        "pool-empty-col-guard",
		Name:      "Guarded Pool",
		Columns:   []string{"username", "tier"},
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(impactPool); err != nil {
		t.Fatal(err)
	}
	if err := store.BulkReplaceDataPoolRows(impactPool.ID, []*storage.SharedDataPoolRow{
		{ID: "ig-1", PoolID: impactPool.ID, Data: map[string]string{"username": "a", "tier": "gold"}, Status: "active"},
	}, true); err != nil {
		t.Fatal(err)
	}
	linkedScript := &dsl.Script{
		ID:        "script-empty-col-guard",
		Name:      "Uses tier",
		Protocol:  "http",
		ProjectID: projectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:   "accts",
			Type:   dsl.DataSourceTypeDataPool,
			PoolID: impactPool.ID,
		}},
		Actions: []dsl.Action{{Name: "fetch", Type: "request", Method: "GET", Target: "/items/{{data.accts.tier}}"}},
	}
	if err := store.SaveScript(linkedScript); err != nil {
		t.Fatal(err)
	}
	blankTierResp := sendCommitDataPoolRequest(t, s, impactPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","updated_rows":{"ig-1":{"username":"a"}}}`)
	if blankTierResp.Code != http.StatusConflict {
		t.Fatalf("blank read col status = %d %s, want 409", blankTierResp.Code, blankTierResp.Body.String())
	}
	savedScript, err := store.GetScript(linkedScript.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.SetObjectArchived("script", savedScript.ID, savedScript.UpdatedAt, true); err != nil || !ok {
		t.Fatalf("archive script ok=%v err=%v", ok, err)
	}
	archivedAllowedResp := sendCommitDataPoolRequest(t, s, impactPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","updated_rows":{"ig-1":{"username":"a"}}}`)
	if archivedAllowedResp.Code != http.StatusOK {
		t.Fatalf("archived script replace status = %d %s, want 200", archivedAllowedResp.Code, archivedAllowedResp.Body.String())
	}

	// Copy retry with idempotency_key + expect headers (if_rows_revision / if_updated_at) must still replay 200 after the source pool mutates,
	// and explicit empty if_columns: [] precondition must still be enforced (409).
	ifColumnsEmptyResp := sendCommitDataPoolRequest(t, s, copyPool.ID, projectID+"="+RoleEditor, `{
		"mode":"replace",
		"if_columns":[],
		"updated_rows":{"cr-1":{"username":"u1","tier":"platinum"}}
	}`)
	if ifColumnsEmptyResp.Code != http.StatusConflict {
		t.Fatalf("empty if_columns precondition status = %d %s, want 409", ifColumnsEmptyResp.Code, ifColumnsEmptyResp.Body.String())
	}

	srcPool := &storage.SharedDataPool{
		ID:        "pool-copy-retry-src",
		Name:      "copy-retry-source",
		Columns:   []string{"username", "tier"},
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(srcPool); err != nil {
		t.Fatal(err)
	}
	if err := store.BulkReplaceDataPoolRows(srcPool.ID, []*storage.SharedDataPoolRow{
		{ID: "retry-row-1", PoolID: srcPool.ID, Data: map[string]string{"username": "u1", "tier": "gold"}, Status: "active"},
	}, true); err != nil {
		t.Fatal(err)
	}
	loadedSrc, err := store.GetDataPool(srcPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	srcRev, _, err := store.DataPoolRowsPageState(srcPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	copyBodyBytes, err := json.Marshal(DataPoolCommitRequest{
		Mode:           "copy",
		TargetName:     "copy-retry-dest",
		IdempotencyKey: "44444444-4444-4444-8444-444444444444",
		IfRowsRevision: srcRev,
		IfUpdatedAt:    loadedSrc.UpdatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedRows:    map[string]map[string]string{"retry-row-1": {"username": "u1", "tier": "silver"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	copyBody := string(copyBodyBytes)
	copyFirst := sendCommitDataPoolRequest(t, s, srcPool.ID, projectID+"="+RoleEditor, copyBody)
	if copyFirst.Code != http.StatusCreated {
		t.Fatalf("copy first status = %d %s, want 201", copyFirst.Code, copyFirst.Body.String())
	}
	mutatedSrcResp := sendCommitDataPoolRequest(t, s, srcPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","updated_rows":{"retry-row-1":{"username":"u1","tier":"bronze"}}}`)
	if mutatedSrcResp.Code != http.StatusOK {
		t.Fatalf("mutate source status = %d %s, want 200", mutatedSrcResp.Code, mutatedSrcResp.Body.String())
	}
	copyReplay := sendCommitDataPoolRequest(t, s, srcPool.ID, projectID+"="+RoleEditor, copyBody)
	if copyReplay.Code != http.StatusOK {
		t.Fatalf("copy replay after source mutation status = %d %s, want 200", copyReplay.Code, copyReplay.Body.String())
	}
	var copyReplayOut DataPoolCommitResponse
	if err := json.Unmarshal(copyReplay.Body.Bytes(), &copyReplayOut); err != nil {
		t.Fatal(err)
	}
	if !copyReplayOut.Replayed {
		t.Fatalf("expected replayed=true on copy retry after source mutation, got %+v", copyReplayOut)
	}

	// Blank added rows and clearing all cells succeed when declared Columns defines the schema,
	// while blank rows on a pool with no declared Columns still return 400.
	blankPool := &storage.SharedDataPool{
		ID:        "pool-blank-col-rows",
		Name:      "Blank Row Schema",
		Columns:   []string{"username", "tier"},
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(blankPool); err != nil {
		t.Fatal(err)
	}
	addBlankResp := sendCommitDataPoolRequest(t, s, blankPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","added_rows":[{}]}`)
	if addBlankResp.Code != http.StatusOK {
		t.Fatalf("add blank row to columned empty pool = %d %s, want 200", addBlankResp.Code, addBlankResp.Body.String())
	}
	blankRows, err := store.ListDataPoolRows(blankPool.ID)
	if err != nil || len(blankRows) != 1 {
		t.Fatalf("blankRows len=%d err=%v, want 1", len(blankRows), err)
	}
	clearAllCellsResp := sendCommitDataPoolRequest(t, s, blankPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","updated_rows":{"`+blankRows[0].ID+`":{}}}`)
	if clearAllCellsResp.Code != http.StatusOK {
		t.Fatalf("clear all cells on columned pool = %d %s, want 200", clearAllCellsResp.Code, clearAllCellsResp.Body.String())
	}

	// Exporting blankPool with declared Columns and all-empty row data preserves its declared CSV schema
	// and can be re-imported cleanly without failing 400.
	exportReq := httptest.NewRequest(http.MethodGet, "/api/v1/data-pools/"+blankPool.ID+"/rows/export", nil)
	exportReq.Header.Set("X-Auth-Request-User", "pool-editor")
	exportReq.Header.Set("X-APEXLoad-Project-Roles", projectID+"="+RoleEditor)
	exportW := httptest.NewRecorder()
	s.mux.ServeHTTP(exportW, exportReq)
	if exportW.Code != http.StatusOK {
		t.Fatalf("export blank schema status = %d %s, want 200", exportW.Code, exportW.Body.String())
	}
	exportedCSV := exportW.Body.String()
	exportRecords := readDataPoolExportCSV(t, strings.NewReader(exportedCSV))
	if len(exportRecords) != 3 || strings.Join(exportRecords[1], ",") != "username,tier,"+dataPoolExportStatusColumnBase {
		t.Fatalf("export records = %#v, want preamble + username,tier,%s + 1 blank row", exportRecords, dataPoolExportStatusColumnBase)
	}
	restorePool := &storage.SharedDataPool{
		ID:        "pool-blank-col-restore",
		Name:      "Blank Restore Target",
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(restorePool); err != nil {
		t.Fatal(err)
	}
	restoreReq := newDataPoolImportRequest(t, restorePool.ID, map[string]string{"mode": "replace"}, exportedCSV)
	restoreReq.Header.Set("X-Auth-Request-User", "pool-editor")
	restoreReq.Header.Set("X-APEXLoad-Project-Roles", projectID+"="+RoleEditor)
	restoreW := httptest.NewRecorder()
	s.mux.ServeHTTP(restoreW, restoreReq)
	if restoreW.Code != http.StatusOK {
		t.Fatalf("re-import blank schema backup = %d %s, want 200", restoreW.Code, restoreW.Body.String())
	}

	// A script linking a pool without column-specific read refs must still block replace (409) when active rows carry no column values.
	noReadScript := &dsl.Script{
		ID:        "script-bare-pool-link",
		Name:      "Bare Pool Link",
		Protocol:  "http",
		ProjectID: projectID,
		Config:    dsl.ScriptConfig{BaseURL: "https://example.test"},
		DataSources: []dsl.DataSource{{
			Name:   "accts",
			Type:   dsl.DataSourceTypeDataPool,
			PoolID: blankPool.ID,
		}},
		Actions: []dsl.Action{{Name: "ping", Type: "request", Method: "GET", Target: "/ping"}},
	}
	if err := store.SaveScript(noReadScript); err != nil {
		t.Fatal(err)
	}
	bareImpactResp := sendCommitDataPoolRequest(t, s, blankPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","updated_rows":{"`+blankRows[0].ID+`":{}}}`)
	if bareImpactResp.Code != http.StatusConflict {
		t.Fatalf("bare script replace with columnless active row = %d %s, want 409", bareImpactResp.Code, bareImpactResp.Body.String())
	}

	noColPool := &storage.SharedDataPool{
		ID:        "pool-no-col-rows",
		Name:      "No Columns",
		ProjectID: projectID,
	}
	if err := store.SaveDataPool(noColPool); err != nil {
		t.Fatal(err)
	}
	noColBlankResp := sendCommitDataPoolRequest(t, s, noColPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","added_rows":[{}]}`)
	if noColBlankResp.Code != http.StatusBadRequest {
		t.Fatalf("add blank row to columnless pool = %d %s, want 400", noColBlankResp.Code, noColBlankResp.Body.String())
	}

	// Archived pool permits dry_run=true replace preview (200) while actual replace commit is rejected (409).
	archPool := &storage.SharedDataPool{
		ID:         "pool-archived-dryrun",
		Name:       "Archived DryRun",
		Columns:    []string{"username"},
		ProjectID:  projectID,
		ArchivedAt: &now,
	}
	if err := store.SaveDataPool(archPool); err != nil {
		t.Fatal(err)
	}
	archDryResp := sendCommitDataPoolRequest(t, s, archPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","dry_run":true,"added_rows":[{"username":"x"}]}`)
	if archDryResp.Code != http.StatusOK {
		t.Fatalf("archived pool dry_run status = %d %s, want 200", archDryResp.Code, archDryResp.Body.String())
	}
	archCommitResp := sendCommitDataPoolRequest(t, s, archPool.ID, projectID+"="+RoleEditor, `{"mode":"replace","dry_run":false,"added_rows":[{"username":"x"}]}`)
	if archCommitResp.Code != http.StatusConflict {
		t.Fatalf("archived pool non-dry-run replace status = %d %s, want 409", archCommitResp.Code, archCommitResp.Body.String())
	}
}
