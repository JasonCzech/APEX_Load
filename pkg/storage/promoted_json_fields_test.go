package storage

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/dsl"
)

// Tests of the WP5.6 promoted fields: scripts.import_source and
// script_data_pool_links follow every scripts content writer, and the
// run_monitor_jobs flags follow every payload writer.

// storageSourceFunctions maps "file:function" to the function's source text
// and string literals, for every function of the package's non-test files.
type storageSourceFunction struct {
	file, name string
	body       string
	literals   []string
}

func storageSourceFunctions(t *testing.T) []storageSourceFunction {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []storageSourceFunction
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, path, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			var node ast.Node
			name := ""
			switch d := decl.(type) {
			case *ast.FuncDecl:
				node, name = d, d.Name.Name
			case *ast.GenDecl:
				// Package-level SQL (var and const blocks) counts as its own
				// "function" named after its first identifier.
				if d.Tok != token.VAR && d.Tok != token.CONST {
					continue
				}
				node = d
				for _, spec := range d.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok && len(value.Names) > 0 {
						name = "var " + value.Names[0].Name
						break
					}
				}
			default:
				continue
			}
			fn := storageSourceFunction{file: path, name: name,
				body: string(source[fset.Position(node.Pos()).Offset:fset.Position(node.End()).Offset])}
			ast.Inspect(node, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if value, err := strconv.Unquote(lit.Value); err == nil {
						fn.literals = append(fn.literals, value)
					}
				}
				return true
			})
			out = append(out, fn)
		}
	}
	return out
}

var (
	// Writes include SQLite's INSERT OR REPLACE / INSERT OR IGNORE and
	// REPLACE INTO.
	scriptsWriteStatement = regexp.MustCompile(`(?is)\b(INSERT(\s+OR\s+\w+)?\s+INTO|REPLACE\s+INTO|UPDATE)\s+scripts\b`)
	monitorJobsWrite      = regexp.MustCompile(`(?is)\b(INSERT(\s+OR\s+\w+)?\s+INTO|REPLACE\s+INTO|UPDATE)\s+run_monitor_jobs\b`)
	// monitorJobsPayloadSet is a SET clause that assigns payload in the same
	// literal (the helper's constant is the one place allowed to).
	monitorJobsPayloadSet = regexp.MustCompile(`(?is)\bUPDATE\s+run_monitor_jobs\s+SET\b(.*?)(\bWHERE\b|$)`)
	payloadAssignment     = regexp.MustCompile(`(?i)\bpayload\s*=`)
	monitorJobsInsertCols = regexp.MustCompile(`(?is)\b(?:INSERT(?:\s+OR\s+\w+)?\s+INTO|REPLACE\s+INTO)\s+run_monitor_jobs\s*\(([^)]*)`)
)

// scriptContentWriters are the functions that write a script's content and
// so call syncWrittenScriptDerivedRowsTx or syncScriptDerivedRowsTx (reference.md §9.6 plus
// activateImportSourceRevision, which rewrites metadata_json).
var scriptContentWriters = []string{
	"sqlite_bruno_imports.go:activateImportSourceRevision",
	"sqlite_bruno_imports.go:upsertBrunoImportScriptTx",
	"sqlite_github.go:CommitGitHubScriptImport",
	"sqlite_scripts.go:SaveScript",
	"sqlite_scripts.go:createScriptAuthoringIfAbsent",
	"sqlite_scripts.go:updateScriptConditional",
}

// scriptWritesWithoutContent are the other statements that write scripts:
// none changes data_sources or metadata_json, so none needs the sync.
var scriptWritesWithoutContent = map[string]string{
	"script_content_revision.go:MoveScriptAuthoringIfCurrent":                 "folder_id and updated_at only",
	"script_content_revision_tracking.go:sqliteScriptRevisionTriggers":        "trigger bodies: content_revision only",
	"script_content_revision_tracking.go:postgresScriptRevisionFunctions":     "trigger functions: content_revision only",
	"script_content_revision_tracking.go:ensureScriptContentRevisionTracking": "content_revision mint and a lock probe",
	"sqlite_import_source_retention.go:RetainImportSource":                    "lock-only UPDATE id=id",
	"script_derived_rows.go:applyScriptDerivedRowsTx":                         "the sync itself: import_source only",
}

// TestScriptDataPoolLinksFollowEveryScriptWriter: every function that writes
// a scripts row either calls syncScriptDerivedRowsTx or is a reviewed write
// that changes no content (source check, as the deletion-coverage tests do),
// and after each writer the promoted rows match the stored JSON.
func TestScriptDataPoolLinksFollowEveryScriptWriter(t *testing.T) {
	t.Run("source", func(t *testing.T) {
		var writers []string
		seenExempt := map[string]bool{}
		for _, fn := range storageSourceFunctions(t) {
			writes := false
			for _, literal := range fn.literals {
				if scriptsWriteStatement.MatchString(literal) {
					writes = true
				}
			}
			if !writes {
				continue
			}
			key := fn.file + ":" + fn.name
			if _, ok := scriptWritesWithoutContent[key]; ok {
				seenExempt[key] = true
				continue
			}
			if !strings.Contains(fn.body, "syncWrittenScriptDerivedRowsTx(") && !strings.Contains(fn.body, "syncScriptDerivedRowsTx(") {
				t.Errorf("%s writes scripts without syncWrittenScriptDerivedRowsTx or syncScriptDerivedRowsTx: call one after the write, or list the function in scriptWritesWithoutContent with the reason it changes no content", key)
				continue
			}
			writers = append(writers, key)
		}
		sort.Strings(writers)
		if !slices.Equal(writers, scriptContentWriters) {
			t.Errorf("scripts content writers = %v, want %v (update scriptContentWriters and reference.md §9.6)", writers, scriptContentWriters)
		}
		for key := range scriptWritesWithoutContent {
			if !seenExempt[key] {
				t.Errorf("scriptWritesWithoutContent names %s, which no longer writes scripts; remove it", key)
			}
		}
	})
	t.Run("behaviour", func(t *testing.T) {
		exerciseScriptDerivedRowWriters(t, newDataPoolLinkStore(t))
	})
}

// exerciseScriptDerivedRowWriters drives every scripts content writer on a
// store seeded by seedDataPoolLinkStore and checks the promoted rows after
// each one.
func exerciseScriptDerivedRowWriters(t *testing.T, store *SQLiteStore) {
	t.Helper()
	seedBrunoImportProject(t, store)
	if err := store.SaveDataPool(&SharedDataPool{ID: "pool-bruno", ProjectID: "project-bruno", Name: "Accounts"}); err != nil {
		t.Fatal(err)
	}
	requireProjectFixtures(t, store, "github-links")
	if err := store.SaveDataPool(&SharedDataPool{ID: "pool-github", ProjectID: "github-links", Name: "Accounts"}); err != nil {
		t.Fatal(err)
	}
	imported := func(source string) *dsl.ScriptMetadata {
		return &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{Source: source}}
	}

	// SaveScript: create, then an update that changes both.
	script := linkedScript("writer-save", "links-a", poolLink(" users ", "pool-a"), dsl.DataSource{Name: "rows", Type: "csv", InlineData: "a\n1\n"}, poolLink("admins", "pool-a"))
	script.Metadata = imported(" JMeter ")
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	requireScriptDerivedRows(t, store, "writer-save", "jmeter", []scriptDataPoolLinkRow{{0, "pool-a", "users"}, {2, "pool-a", "admins"}})
	corruptScriptDerivedRows(t, store, "writer-save", "pool-a")
	script.DataSources = []dsl.DataSource{poolLink("only", "pool-a")}
	script.Metadata = nil
	if err := store.SaveScript(script); err != nil {
		t.Fatal(err)
	}
	requireScriptDerivedRows(t, store, "writer-save", "", []scriptDataPoolLinkRow{{0, "pool-a", "only"}})

	// createScriptAuthoringIfAbsent.
	created := linkedScript("writer-create", "links-a", poolLink("users", "pool-a"))
	created.Metadata = imported("har")
	if ok, err := store.CreateScriptIfAbsent(created); err != nil || !ok {
		t.Fatal(ok, err)
	}
	requireScriptDerivedRows(t, store, "writer-create", "har", []scriptDataPoolLinkRow{{0, "pool-a", "users"}})

	// updateScriptConditional, both preconditions.
	corruptScriptDerivedRows(t, store, "writer-create", "pool-a")
	snapshot, err := store.GetScriptAuthoringSnapshot("writer-create")
	if err != nil {
		t.Fatal(err)
	}
	edited := linkedScript("writer-create", "links-a")
	edited.Metadata = imported("Postman")
	result, err := store.UpdateScriptAuthoringIfCurrent(edited, ScriptAuthoringPrecondition{ProjectID: snapshot.Script.ProjectID, ContentRevision: snapshot.ContentRevision, CreatedAt: snapshot.Script.CreatedAt})
	if err != nil || !result.Applied {
		t.Fatal(result, err)
	}
	requireScriptDerivedRows(t, store, "writer-create", "postman", nil)
	corruptScriptDerivedRows(t, store, "writer-create", "pool-a")
	current, err := store.GetScript("writer-create")
	if err != nil {
		t.Fatal(err)
	}
	current.DataSources = []dsl.DataSource{poolLink("users", "pool-a")}
	if ok, err := store.UpdateScriptIfUnchanged(current, current.UpdatedAt); err != nil || !ok {
		t.Fatal(ok, err)
	}
	requireScriptDerivedRows(t, store, "writer-create", "postman", []scriptDataPoolLinkRow{{0, "pool-a", "users"}})

	// upsertBrunoImportScriptTx: insert, then update.
	first := brunoImportCommitFixture("writer-bruno", "project-bruno", "links-revision-1", "links-raw-1", "links-sanitized-1", "sha-raw-links-1", "sha-sanitized-links-1")
	first.Script.Metadata = imported("Bruno")
	first.Script.DataSources = []dsl.DataSource{poolLink("users", "pool-bruno")}
	committed, err := store.CommitBrunoImport(first)
	if err != nil {
		t.Fatal(err)
	}
	requireScriptDerivedRows(t, store, "writer-bruno", "bruno", []scriptDataPoolLinkRow{{0, "pool-bruno", "users"}})
	corruptScriptDerivedRows(t, store, "writer-bruno", "pool-bruno")
	second := brunoImportCommitFixture("writer-bruno", "project-bruno", "links-revision-2", "links-raw-2", "links-sanitized-2", "sha-raw-links-2", "sha-sanitized-links-2")
	second.Script.Metadata = imported("bruno")
	second.Script.DataSources = []dsl.DataSource{poolLink("people", "pool-bruno")}
	second.ExpectedScriptUpdatedAt = &committed.Script.UpdatedAt
	second.ExpectedActiveRevisionID = "links-revision-1"
	second.Script.CreatedAt = committed.Script.CreatedAt
	if _, err := store.CommitBrunoImport(second); err != nil {
		t.Fatal(err)
	}
	requireScriptDerivedRows(t, store, "writer-bruno", "bruno", []scriptDataPoolLinkRow{{0, "pool-bruno", "people"}})

	// activateImportSourceRevision rewrites metadata_json and config.
	corruptScriptDerivedRows(t, store, "writer-bruno", "pool-bruno")
	if _, err := store.ActivateImportSourceRevision("writer-bruno", "project-bruno", "links-revision-1", "links-revision-2"); err != nil {
		t.Fatal(err)
	}
	requireScriptDerivedRows(t, store, "writer-bruno", "bruno", []scriptDataPoolLinkRow{{0, "pool-bruno", "people"}})

	// CommitGitHubScriptImport: create, then update.
	github := &dsl.Script{ID: "writer-github", RefKey: "S-GH-LINKS", Name: "GitHub", Protocol: "http", Version: "1", ProjectID: "github-links",
		Metadata: imported("GitHub"), DataSources: []dsl.DataSource{poolLink("users", "pool-github")}}
	link := &GitHubScriptLink{ScriptID: "writer-github", Owner: "octo", Repo: "scripts", Branch: "main", Path: "links.json",
		LastCommitSHA: "1", RemoteBlobSHA: "1", RemoteCommitSHA: "commit-1", ContentHash: "hash-1"}
	if outcome, err := store.CommitGitHubScriptImport(github, link, time.Time{}); err != nil || outcome != GitHubScriptImportCreated {
		t.Fatal(outcome, err)
	}
	requireScriptDerivedRows(t, store, "writer-github", "github", []scriptDataPoolLinkRow{{0, "pool-github", "users"}})
	corruptScriptDerivedRows(t, store, "writer-github", "pool-github")
	stored, err := store.GetScript("writer-github")
	if err != nil {
		t.Fatal(err)
	}
	update := *stored
	update.DataSources = []dsl.DataSource{poolLink("users", "pool-github"), poolLink("more", "pool-github")}
	update.UpdatedAt = stored.UpdatedAt.Add(time.Second)
	link.LastCommitSHA, link.RemoteBlobSHA, link.RemoteCommitSHA, link.ContentHash = "2", "2", "commit-2", "hash-2"
	if outcome, err := store.CommitGitHubScriptImport(&update, link, stored.UpdatedAt); err != nil || outcome != GitHubScriptImportUpdated {
		t.Fatal(outcome, err)
	}
	requireScriptDerivedRows(t, store, "writer-github", "github", []scriptDataPoolLinkRow{{0, "pool-github", "users"}, {1, "pool-github", "more"}})

	// The readers see the rows.
	links, err := store.ListProjectDataPoolScriptLinks("links-a")
	if err != nil {
		t.Fatal(err)
	}
	want := []DataPoolScriptLink{
		{PoolID: "pool-a", ScriptID: "writer-create", ScriptName: "Script writer-create", Dataset: "users"},
		{PoolID: "pool-a", ScriptID: "writer-save", ScriptName: "Script writer-save", Dataset: "only"},
	}
	if !reflect.DeepEqual(links, want) {
		t.Fatalf("links = %+v, want %+v", links, want)
	}
	identities, err := store.ListImportedScriptIdentities("project-bruno", " BRUNO ")
	if err != nil || len(identities) != 1 || identities[0].ID != "writer-bruno" {
		t.Fatalf("identities = %+v, %v", identities, err)
	}
	if err := store.DeleteDataPool("pool-github"); !errorsIsDataPoolInUse(err) {
		t.Fatalf("delete of a linked pool = %v, want in use", err)
	}
	// Deleting the script takes its rows with it (the cascading key).
	if err := store.DeleteScript("writer-github"); err != nil {
		t.Fatal(err)
	}
	requireNoScriptLinkRows(t, store, "writer-github")
	if err := store.DeleteDataPool("pool-github"); err != nil {
		t.Fatalf("delete of an unlinked pool: %v", err)
	}
	// Deleting the project takes the rest, before its pools.
	if err := store.DeleteProject("project-bruno"); err != nil {
		t.Fatal(err)
	}
	requireNoScriptLinkRows(t, store, "writer-bruno")
}

// TestPromotedFieldWriteDetectorsSeeInsertVariants: the writer source checks
// recognise SQLite's INSERT OR REPLACE / INSERT OR IGNORE and REPLACE INTO
// as writes of scripts and run_monitor_jobs.
func TestPromotedFieldWriteDetectorsSeeInsertVariants(t *testing.T) {
	for _, statement := range []string{
		`INSERT OR REPLACE INTO scripts (id, project_id, data_sources) VALUES (?, ?, ?)`,
		`INSERT OR IGNORE INTO scripts (id, project_id, metadata_json) VALUES (?, ?, ?)`,
		`REPLACE INTO scripts (id, project_id, data_sources) VALUES (?, ?, ?)`,
	} {
		if !scriptsWriteStatement.MatchString(statement) {
			t.Errorf("scriptsWriteStatement misses %s", statement)
		}
	}
	for _, statement := range []string{
		`INSERT OR REPLACE INTO run_monitor_jobs (id, project_id, payload) VALUES (?, ?, ?)`,
		`INSERT OR IGNORE INTO run_monitor_jobs (id, project_id, payload) VALUES (?, ?, ?)`,
		`REPLACE INTO run_monitor_jobs (id, project_id, payload) VALUES (?, ?, ?)`,
	} {
		if !monitorJobsWrite.MatchString(statement) {
			t.Errorf("monitorJobsWrite misses %s", statement)
		}
		if m := monitorJobsInsertCols.FindStringSubmatch(statement); m == nil || !strings.Contains(m[1], "payload") {
			t.Errorf("monitorJobsInsertCols misses the payload column of %s", statement)
		}
	}
}

// TestCrossProjectDataPoolLinkDoesNotBlockPoolOwnerDeletes: a link row whose
// script is in another project than its pool (the script writers refuse one)
// makes DeleteDataPool refuse with DataPoolInUseError, not the pool key's
// error, and does not block the pool owner's DeleteProject.
func TestCrossProjectDataPoolLinkDoesNotBlockPoolOwnerDeletes(t *testing.T) {
	store := newDataPoolLinkStore(t)
	if err := store.SaveScript(linkedScript("cross", "links-a", poolLink("users", "pool-a"))); err != nil {
		t.Fatal(err)
	}
	// A row as a pre-validation writer or a future pool move would leave it.
	if _, err := store.db.Exec(`INSERT INTO script_data_pool_links (script_id, ordinal, project_id, pool_id, alias) VALUES ('cross', 7, 'links-a', 'pool-b', 'users')`); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDataPool("pool-b"); !errorsIsDataPoolInUse(err) {
		t.Errorf("DeleteDataPool(pool-b) = %v, want DataPoolInUseError", err)
	}
	if err := store.DeleteProject("links-b"); err != nil {
		t.Errorf("DeleteProject(links-b) = %v: a cross-project link row blocks the pool owner's delete", err)
	}
	requireScriptDerivedRows(t, store, "cross", "", []scriptDataPoolLinkRow{{0, "pool-a", "users"}})
}

func errorsIsDataPoolInUse(err error) bool {
	_, ok := err.(*DataPoolInUseError)
	return ok
}

// requireScriptDerivedRows checks the promoted rows against the stored JSON
// (they must be what syncScriptDerivedRowsTx derives from it) and against
// the values the caller expects.
func requireScriptDerivedRows(t *testing.T, store *SQLiteStore, scriptID, wantSource string, wantLinks []scriptDataPoolLinkRow) {
	t.Helper()
	var project, dataSources, metadata string
	var importSource *string
	if err := store.db.QueryRow(`SELECT project_id, COALESCE(data_sources, ''), COALESCE(metadata_json, ''), import_source FROM scripts WHERE id = ?`, scriptID).
		Scan(&project, &dataSources, &metadata, &importSource); err != nil {
		t.Fatal(err)
	}
	derivedLinks, err := scriptDataPoolLinkRows(dataSources)
	if err != nil {
		t.Fatal(err)
	}
	if got := derefString(importSource); got != scriptImportSource(metadata) || got != wantSource || (importSource != nil && *importSource == "") {
		t.Errorf("%s import_source = %v, derived %q, want %q", scriptID, importSource, scriptImportSource(metadata), wantSource)
	}
	rows, err := store.db.Query(`SELECT ordinal, pool_id, alias, project_id FROM script_data_pool_links WHERE script_id = ? ORDER BY ordinal`, scriptID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []scriptDataPoolLinkRow
	for rows.Next() {
		var link scriptDataPoolLinkRow
		var linkProject string
		if err := rows.Scan(&link.ordinal, &link.poolID, &link.alias, &linkProject); err != nil {
			t.Fatal(err)
		}
		if linkProject != project {
			t.Errorf("%s link %d filed under project %s, want %s", scriptID, link.ordinal, linkProject, project)
		}
		got = append(got, link)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, derivedLinks) || !slices.Equal(got, wantLinks) {
		t.Errorf("%s links = %+v, derived %+v, want %+v", scriptID, got, derivedLinks, wantLinks)
	}
}

// corruptScriptDerivedRows makes the promoted rows wrong, so the next
// writer must rewrite them.
func corruptScriptDerivedRows(t *testing.T, store *SQLiteStore, scriptID, poolID string) {
	t.Helper()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE scripts SET import_source = 'stale' WHERE id = ?`, []any{scriptID}},
		{`DELETE FROM script_data_pool_links WHERE script_id = ?`, []any{scriptID}},
		{`INSERT INTO script_data_pool_links (script_id, ordinal, project_id, pool_id, alias) SELECT id, 99, project_id, ?, 'stale' FROM scripts WHERE id = ?`, []any{poolID, scriptID}},
	} {
		if _, err := store.db.Exec(statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
}

func requireNoScriptLinkRows(t *testing.T, store *SQLiteStore, scriptID string) {
	t.Helper()
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM script_data_pool_links WHERE script_id = ?`, scriptID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%s keeps %d link rows (%v)", scriptID, n, err)
	}
}

// runMonitorJobPayloadWriters are the functions that write
// run_monitor_jobs.payload, each through runMonitorJobPayloadValues
// (reference.md §9.6).
var runMonitorJobPayloadWriters = []string{
	"dynatrace_cancellation.go:ClearDynatraceCancellationCursorFenced",
	"dynatrace_run_traces.go:RecordDynatraceRunTraceIDsFencedContext",
	"dynatrace_scan_budgets.go:ReserveDynatraceScanFenced",
	"elastic_continuation_cleanup.go:ClearElasticContinuation",
	"monitor_retirement.go:RetireAppDynamicsMonitoring",
	"prometheus_scrape_coverage.go:CompleteLegacyPrometheusFlush",
	"provider_run_monitors.go:AcceptProviderMonitorBatch",
	"provider_run_monitors.go:CloseExpiredProviderMonitors",
	"provider_run_monitors.go:finishRunMonitorLoadTx",
	"run_monitors.go:startRunMonitorsTx",
}

// TestRunMonitorJobPayloadWritersUseTheHelper: no statement assigns or
// inserts run_monitor_jobs.payload except through runMonitorJobPayloadSet or
// runMonitorJobPayloadColumns, and the functions that use them also derive
// the values with runMonitorJobPayloadValues (source check).
func TestRunMonitorJobPayloadWritersUseTheHelper(t *testing.T) {
	var writers []string
	for _, fn := range storageSourceFunctions(t) {
		key := fn.file + ":" + fn.name
		if fn.file == "run_monitor_job_payload.go" {
			continue
		}
		for _, literal := range fn.literals {
			if !monitorJobsWrite.MatchString(literal) {
				continue
			}
			for _, set := range monitorJobsPayloadSet.FindAllStringSubmatch(literal, -1) {
				if payloadAssignment.MatchString(set[1]) {
					t.Errorf("%s assigns run_monitor_jobs.payload directly: use runMonitorJobPayloadSet and runMonitorJobPayloadValues", key)
				}
			}
			for _, columns := range monitorJobsInsertCols.FindAllStringSubmatch(literal, -1) {
				if regexp.MustCompile(`(?i)\bpayload\b`).MatchString(columns[1]) {
					t.Errorf("%s inserts run_monitor_jobs.payload directly: use runMonitorJobPayloadColumns and runMonitorJobPayloadValues", key)
				}
			}
		}
		usesSet := strings.Contains(fn.body, "runMonitorJobPayloadSet") || strings.Contains(fn.body, "runMonitorJobPayloadColumns")
		if !usesSet {
			continue
		}
		if !strings.Contains(fn.body, "runMonitorJobPayloadValues(") {
			t.Errorf("%s writes payload without runMonitorJobPayloadValues", key)
		}
		writers = append(writers, key)
	}
	sort.Strings(writers)
	if !slices.Equal(writers, runMonitorJobPayloadWriters) {
		t.Errorf("payload writers = %v, want %v (update runMonitorJobPayloadWriters and reference.md §9.6)", writers, runMonitorJobPayloadWriters)
	}
}

// monitorJobColumnsBefore scrambles every job's derived columns and returns
// each job's payload, so a step's writer must rewrite the columns of each
// payload it writes.
func monitorJobColumnsBefore(t *testing.T, s *SQLiteStore) map[string]string {
	t.Helper()
	payloads := readMonitorJobPayloads(t, s)
	if _, err := s.db.Exec(`UPDATE run_monitor_jobs SET pack='~stale', has_provider_cursor=NOT has_provider_cursor, retired_continuations_pending=NOT retired_continuations_pending`); err != nil {
		t.Fatal(err)
	}
	return payloads
}

func readMonitorJobPayloads(t *testing.T, s *SQLiteStore) map[string]string {
	t.Helper()
	rows, err := s.db.Query(`SELECT id, payload FROM run_monitor_jobs`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	payloads := map[string]string{}
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			t.Fatal(err)
		}
		payloads[id] = payload
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return payloads
}

// requireMonitorJobColumnsAfter checks that every job whose payload the step
// wrote (at least one) has the columns derived from it, then repairs the
// columns of the jobs it did not write.
func requireMonitorJobColumnsAfter(t *testing.T, s *SQLiteStore, step string, before map[string]string) {
	t.Helper()
	written := 0
	for id, payload := range readMonitorJobPayloads(t, s) {
		if previous, ok := before[id]; ok && previous == payload {
			continue
		}
		written++
		requireMonitorJobColumnsMatch(t, s, step, id)
	}
	if written == 0 {
		t.Errorf("%s wrote no payload", step)
	}
	repairMonitorJobColumns(t, s)
}

func requireMonitorJobColumnsMatch(t *testing.T, s *SQLiteStore, step, id string) {
	t.Helper()
	var payload, pack string
	var cursor, pending bool
	if err := s.db.QueryRow(`SELECT payload, pack, has_provider_cursor, retired_continuations_pending FROM run_monitor_jobs WHERE id=?`, id).Scan(&payload, &pack, &cursor, &pending); err != nil {
		t.Fatal(err)
	}
	want, err := deriveRunMonitorJobColumns(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got := (runMonitorJobDerivedColumns{pack, cursor, pending}); got != want {
		t.Errorf("%s: job %s columns = %+v, derived from its payload %+v", step, id, got, want)
	}
	// The derivation reads the payload the way RunMonitorJob decodes it.
	var job RunMonitorJob
	if err := json.Unmarshal([]byte(payload), &job); err != nil {
		t.Fatal(err)
	}
	if decoded := (runMonitorJobDerivedColumns{job.Source.Pack, job.ProviderCursor != "", len(job.ElasticRetiredContinuations) > 0}); decoded != want {
		t.Errorf("%s: job %s derivation %+v disagrees with the decoded job %+v", step, id, want, decoded)
	}
}

func repairMonitorJobColumns(t *testing.T, s *SQLiteStore) {
	t.Helper()
	for id, payload := range readMonitorJobPayloads(t, s) {
		values, err := runMonitorJobPayloadValues(payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE run_monitor_jobs SET `+runMonitorJobPayloadSet+` WHERE id=?`, joinArgs(values, []any{id})...); err != nil {
			t.Fatal(err)
		}
	}
}

// requireAllMonitorJobColumnsMatch checks every job (monitorFixture runs it
// when each monitor test ends).
func requireAllMonitorJobColumnsMatch(t *testing.T, s *SQLiteStore, step string) {
	t.Helper()
	for id := range readMonitorJobPayloads(t, s) {
		requireMonitorJobColumnsMatch(t, s, step, id)
	}
}

// newDerivedColumnsStore is an empty SQLite store that checks every job's
// columns when the test ends.
func newDerivedColumnsStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "derived-columns.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	t.Cleanup(func() { requireAllMonitorJobColumnsMatch(t, s, t.Name()+" at its end") })
	return s
}

// monitorStep runs one writer between the scramble and the check.
func monitorStep(t *testing.T, s *SQLiteStore, step string, write func() error) {
	t.Helper()
	before := monitorJobColumnsBefore(t, s)
	if err := write(); err != nil {
		t.Fatalf("%s: %v", step, err)
	}
	requireMonitorJobColumnsAfter(t, s, step, before)
}

// TestRunMonitorJobDerivedColumnsMatchPayload drives the payload writers and
// checks after each one that the promoted columns of every payload it wrote
// match the payload, then that the readers find the rows by them.
func TestRunMonitorJobDerivedColumnsMatchPayload(t *testing.T) {
	t.Run("dynatrace", func(t *testing.T) {
		s := newDerivedColumnsStore(t)
		exerciseDynatraceDerivedColumns(t, s)
	})
	t.Run("elastic", func(t *testing.T) {
		s := newDerivedColumnsStore(t)
		exerciseElasticDerivedColumns(t, s)
	})
	t.Run("prometheus", func(t *testing.T) {
		s, source, now := monitorFixture(t)
		source.Pack = "prometheus"
		source.Destination = "https://exporter.example.com/metrics"
		if err := s.SaveCollectorRunReadiness(source.ProjectID, source.CollectorID, []string{"prometheus", "prometheus-scrape.v2"}, []string{source.Destination}, now); err != nil {
			t.Fatal(err)
		}
		saved, err := s.SaveMonitorSource(source, 0)
		if err != nil {
			t.Fatal(err)
		}
		source = *saved
		if _, err = s.SaveMonitorBindings(MonitorBindings{ProjectID: source.ProjectID, ScenarioID: "monitor-scenario", Sources: []MonitorBinding{{SourceID: source.ID}}}, 0); err != nil {
			t.Fatal(err)
		}
		jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		end := now.Add(30 * time.Second)
		record, _ := s.GetTest("monitor-run")
		record.Status, record.EndTime = "COMPLETE", &end
		if _, err = s.SaveTestWithRunMonitors(record, "", "", true); err != nil {
			t.Fatal(err)
		}
		if poll, err := s.PollRunMonitorJobs(source.ProjectID, source.CollectorID, end.Add(time.Second)); err != nil || len(poll) != 1 {
			t.Fatalf("flush grant not polled %v %v", poll, err)
		}
		monitorStep(t, s, "CompleteLegacyPrometheusFlush", func() error {
			return s.CompleteLegacyPrometheusFlush(source.ProjectID, source.CollectorID, jobs[0].ID, end.Add(time.Second))
		})
	})
	t.Run("prometheus expiry", func(t *testing.T) {
		s, source, now := monitorFixture(t)
		source.Pack = "prometheus"
		source.Destination = "https://exporter.example.com/metrics"
		if err := s.SaveCollectorRunReadiness(source.ProjectID, source.CollectorID, []string{"prometheus", "prometheus-scrape.v2"}, []string{source.Destination}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SaveMonitorSource(source, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SaveMonitorBindings(MonitorBindings{ProjectID: source.ProjectID, ScenarioID: "monitor-scenario", Sources: []MonitorBinding{{SourceID: source.ID}}}, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		end := now.Add(time.Minute)
		record, _ := s.GetTest("monitor-run")
		record.Status, record.EndTime = "COMPLETE", &end
		if _, err := s.SaveTestWithRunMonitors(record, "", "", true); err != nil {
			t.Fatal(err)
		}
		monitorStep(t, s, "CloseExpiredProviderMonitors", func() error {
			return s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", end.Add(30*time.Second))
		})
	})
	t.Run("appdynamics", func(t *testing.T) {
		s, _, _ := monitorFixture(t)
		now := time.Now().UTC()
		seedRetiredMonitorJobs(t, s, now)
		monitorStep(t, s, "RetireAppDynamicsMonitoring", func() error {
			ok, err := s.RetireAppDynamicsMonitoring("", "", 0)
			if err == nil && !ok {
				err = fmt.Errorf("not retired")
			}
			return err
		})
	})
}

// exerciseDynatraceDerivedColumns runs the Dynatrace payload writers on a
// store seeded by seedMonitorFixture, checking the columns after each, and
// that PollDynatraceCancellationJobs finds the job by them.
func exerciseDynatraceDerivedColumns(t *testing.T, s *SQLiteStore) {
	t.Helper()
	_, source, start := seedDynatraceMonitorFixture(t, s)
	var jobs []RunMonitorJob
	monitorStep(t, s, "startRunMonitorsTx", func() (err error) {
		jobs, err = s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
		return err
	})
	now := time.Now().UTC()
	const lease = "derived-columns-owner"
	ok, term, err := s.TryAcquireSchedulerLeaseTerm(lease, "owner", now, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	monitorStep(t, s, "ReserveDynatraceScanFenced", func() error {
		ok, err := s.ReserveDynatraceScanFenced(source.ProjectID, jobs[0].ID, "execute", 1_000, now, lease, "owner", term.Generation)
		if err == nil && !ok {
			err = fmt.Errorf("not reserved")
		}
		return err
	})
	monitorStep(t, s, "RecordDynatraceRunTraceIDsFencedContext", func() error {
		ok, err := s.RecordDynatraceRunTraceIDsFencedContext(t.Context(), source.ProjectID, "monitor-run", start, []string{fmt.Sprintf("%032x", 7)}, "", "", 0)
		if err == nil && !ok {
			err = fmt.Errorf("not recorded")
		}
		return err
	})
	until := start.Add(2 * time.Minute)
	const providerCursor = "private-pending-cursor"
	batch := ProviderMonitorBatch{Points: []analysis.MetricPoint{dynatracePoint(source, start, 1)}, QueryFromUTC: start, QueryUntilUTC: until,
		Progress: &analysis.ProviderQueryProgress{NextQuery: 0, TotalQueries: 1, Cursor: providerCursor}}
	monitorStep(t, s, "AcceptProviderMonitorBatch", func() error {
		acceptDynatraceFixture(t, s, source, 0, batch, until)
		return nil
	})
	run, err := s.GetTest("monitor-run")
	if err != nil {
		t.Fatal(err)
	}
	end := until.Add(time.Minute)
	run.Status, run.EndTime = "COMPLETE", &end
	monitorStep(t, s, "finishRunMonitorLoadTx", func() error {
		_, err := s.SaveTestWithRunMonitors(run, "", "", true)
		return err
	})
	if pending, err := s.PollDynatraceCancellationJobs(end, 2); err != nil || len(pending) != 0 {
		t.Fatal("active reconciliation was cancelled", pending, err)
	}
	// For a Dynatrace job this is the state-only expiry; the payload path
	// is the Prometheus flush expiry (subtest below).
	expired := pastDrain(t, s, source.ProjectID, jobs[0].ID)
	if err := s.CloseExpiredProviderMonitors(source.ProjectID, "monitor-run", expired); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PollDynatraceCancellationJobs(expired, 2)
	if err != nil || len(pending) != 1 || pending[0].ProviderCursor != providerCursor {
		t.Fatal(pending, err)
	}
	monitorStep(t, s, "ClearDynatraceCancellationCursorFenced", func() error {
		ok, err := s.ClearDynatraceCancellationCursorFenced(source.ProjectID, jobs[0].ID, providerCursor, "", "", 0)
		if err == nil && !ok {
			err = fmt.Errorf("not cleared")
		}
		return err
	})
	if pending, err := s.PollDynatraceCancellationJobs(expired, 2); err != nil || len(pending) != 0 {
		t.Fatal("a cleared cursor is still polled", pending, err)
	}
}

// exerciseElasticDerivedColumns runs the Elastic cleanup writers on a store
// seeded by seedMonitorFixture, checking the columns after each, and that the
// cleanup backpressure filter reads them.
func exerciseElasticDerivedColumns(t *testing.T, s *SQLiteStore) {
	t.Helper()
	_, _, now := seedMonitorFixture(t, s)
	_, source, start := seedElasticMonitorConnection(t, s, now)
	jobs, err := s.StartRunMonitors(source.ProjectID, "monitor-run", "monitor-scenario", start, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	end := start.Add(time.Minute)
	cursor := &analysis.ProviderContinuation{QueryID: "logs", PITID: "private-failed-close", WindowFrom: start, WindowUntil: end, KeepAliveUntil: time.Now().UTC().Add(time.Hour)}
	batch := ProviderMonitorBatch{CleanupContinuations: []*analysis.ProviderContinuation{cursor}, QueryFromUTC: start, QueryUntilUTC: end, QueryWindowEnd: &end,
		Progress: &analysis.ProviderProgress{TotalQueries: 1, NextQuery: 1, Complete: true},
		Coverage: map[string]analysis.ProviderCoverage{"logs": {QueryID: "logs", Status: "empty", From: start, To: end}}}
	monitorStep(t, s, "AcceptProviderMonitorBatch (cleanup continuation)", func() error {
		return s.AcceptProviderMonitorBatch(source.ProjectID, "", providerReceipt(t, jobs[0].ID, 0, batch, end), batch, "", "", 0)
	})
	var pendingFlag bool
	if err := s.db.QueryRow(`SELECT retired_continuations_pending FROM run_monitor_jobs WHERE id=?`, jobs[0].ID).Scan(&pendingFlag); err != nil || !pendingFlag {
		t.Fatalf("retired continuation not promoted: %v %v", pendingFlag, err)
	}
	if direct, err := s.PollDirectRunMonitorJobs(time.Now().UTC()); err != nil || len(direct) != 0 {
		t.Fatalf("direct work continued while cleanup was pending: %+v %v", direct, err)
	}
	monitorStep(t, s, "ClearElasticContinuation", func() error {
		ok, err := s.ClearElasticContinuation(source.ProjectID, jobs[0].ID, cursor, "", "", 0)
		if err == nil && !ok {
			err = fmt.Errorf("not cleared")
		}
		return err
	})
	if direct, err := s.PollDirectRunMonitorJobs(time.Now().UTC()); err != nil || len(direct) != 1 {
		t.Fatalf("direct work did not resume: %+v %v", direct, err)
	}
}

// jsonTextScanAllowList are the reviewed text scans of JSON columns that stay
// (data-model remediation WP5.6): each searches for text a user typed, which
// no promoted column can answer.
var jsonTextScanAllowList = map[string]string{
	"sqlite_tests.go:ListTestsMentioningRuntimeText":                 `runtime "mentions": runs whose runtime settings or groups mention a value`,
	"scenario_runtime_mentions.go:ListScenarioRuntimeRowsMentioning": `runtime "mentions": scenarios whose runtime settings mention a value`,
	"threshold_incidents.go:ListThresholdIncidents":                  "incident search: free text over the incident payload",
	"shared_asset_usage.go:ListProjectLiveTableScriptLinks":          "project live table usage: a cheap prefilter for scripts whose data sources may declare a live table; matching rows are decoded in Go",
}

var (
	// jsonLikeScan is a LIKE whose pattern is a bind parameter or starts with
	// a wildcard (a contains-scan, not a prefix test), with the column it
	// tests.
	jsonLikeScan = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)\s*(?:,\s*''\s*)?\)*\s+(?:NOT\s+)?LIKE\s+(?:\?|'%)`)
	// jsonFunctionFilter is a JSON function in SQL text.
	jsonFunctionFilter = regexp.MustCompile(`(?i)\bjson_extract\s*\(|\bjsonb?_array_length\s*\(|::jsonb\b|[a-z0-9_)]\s*->>?\s*'[a-z_$]`)
)

// jsonColumnNames are the JSON text columns without a _json suffix.
var jsonColumnNames = stringSetOf("payload", "data_sources", "config", "parameters", "init", "actions", "teardown")

func isJSONColumn(column string) bool {
	if _, name, ok := strings.Cut(column, "."); ok {
		column = name
	}
	column = strings.ToLower(column)
	return strings.HasSuffix(column, "_json") || jsonColumnNames[column]
}

// TestNoJSONLikePrefiltersOutsideAllowList: outside the reviewed text scans,
// no statement filters by a contains-LIKE over a JSON column or by a JSON
// function; a filtered JSON field is promoted to a column or table instead
// (source check).
func TestNoJSONLikePrefiltersOutsideAllowList(t *testing.T) {
	seen := map[string]bool{}
	for _, fn := range storageSourceFunctions(t) {
		key := fn.file + ":" + fn.name
		for _, literal := range fn.literals {
			var found []string
			for _, match := range jsonLikeScan.FindAllStringSubmatch(literal, -1) {
				if isJSONColumn(match[1]) {
					found = append(found, "LIKE over "+match[1])
				}
			}
			if match := jsonFunctionFilter.FindString(literal); match != "" {
				found = append(found, "JSON function "+strings.TrimSpace(match))
			}
			if len(found) == 0 {
				continue
			}
			if _, ok := jsonTextScanAllowList[key]; ok {
				seen[key] = true
				continue
			}
			t.Errorf("%s filters JSON text (%s): promote the field to a column or table, or add a reviewed jsonTextScanAllowList entry", key, strings.Join(found, ", "))
		}
	}
	for key := range jsonTextScanAllowList {
		if !seen[key] {
			t.Errorf("jsonTextScanAllowList names %s, which no longer scans JSON text; remove it", key)
		}
	}
	// The detector sees the shapes WP5.6 removed.
	for _, removed := range []string{
		`SELECT id FROM scripts WHERE project_id = ? AND COALESCE(data_sources, '') LIKE '%"type":"data_pool"%'`,
		`SELECT id FROM scripts WHERE project_id = ? AND metadata_json LIKE ? ESCAPE '!'`,
		`SELECT payload FROM run_monitor_jobs WHERE payload LIKE '%"pack":"dynatrace"%'`,
	} {
		if match := jsonLikeScan.FindStringSubmatch(removed); match == nil || !isJSONColumn(match[1]) {
			t.Errorf("detector misses %s", removed)
		}
	}
	for _, removed := range []string{
		` AND COALESCE(json_array_length(json_extract(payload,'$.retired_continuations')),0)=0`,
		` AND COALESCE(jsonb_array_length(NULLIF(payload::jsonb->'retired_continuations','null'::jsonb)),0)=0`,
		` AND payload->>'pack' = 'dynatrace'`,
	} {
		if !jsonFunctionFilter.MatchString(removed) {
			t.Errorf("detector misses %s", removed)
		}
	}
}
