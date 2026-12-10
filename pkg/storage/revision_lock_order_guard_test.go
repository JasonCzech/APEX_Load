package storage

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Lock-order guards for the three PostgreSQL revision singletons
// (scheduler_content_revision, start_admission_revision, run_change_revision;
// postgresRunChangeFunctionSQL). Deferred triggers fire at commit in the
// order their events were queued, so a transaction that queues an
// admission-only event (a write of an admission-only table) before a
// scheduler-tracked one takes start_admission_revision before
// scheduler_content_revision: the forbidden ordering. The run change function
// keeps run_change_revision last even then, but the other two would be
// inverted against every run start.

// revisionAdmissionOnlyTables are tracked by start_admission_revision alone.
func revisionAdmissionOnlyTables() []string {
	scheduler := map[string]bool{}
	for _, table := range schedulerContentRevisionTables() {
		scheduler[table] = true
	}
	var only []string
	for _, table := range startAdmissionRevisionTables() {
		if !scheduler[table] {
			only = append(only, table)
		}
	}
	return only
}

// TestNoForeignKeyActionQueuesSchedulerEventsAfterAdmissionEvents: a delete
// of an admission-only parent must not cascade into a scheduler-tracked child
// (the cascaded event is queued after the parent's).
func TestNoForeignKeyActionQueuesSchedulerEventsAfterAdmissionEvents(t *testing.T) {
	s := openRunChangeLogSQLiteStore(t)
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	admissionOnly := map[string]bool{}
	for _, table := range revisionAdmissionOnlyTables() {
		admissionOnly[table] = true
	}
	for _, child := range schedulerContentRevisionTables() {
		for _, key := range catalog.Table(child).ForeignKeys {
			if admissionOnly[key.ParentTable] && key.OnDelete != "NO ACTION" && key.OnDelete != "RESTRICT" {
				t.Errorf("%s.%v -> %s ON DELETE %s queues a scheduler-content event after an admission-only one",
					child, key.Columns, key.ParentTable, key.OnDelete)
			}
		}
	}
}

var revisionWriteStatement = regexp.MustCompile(`(?is)\b(?:INSERT\s+(?:OR\s+\w+\s+)?INTO|UPDATE|DELETE\s+FROM)\s+([a-z_]+)\b`)

// TestNoStorageFunctionWritesSchedulerTablesAfterAdmissionOnlyTables scans
// each storage function's SQL literals in source order and fails when a
// write of an admission-only table precedes a write of a scheduler-tracked
// table. It sees one function at a time (a write issued by a callee is not
// followed); runRevisionLockOrderExceptions names reviewed exceptions.
func TestNoStorageFunctionWritesSchedulerTablesAfterAdmissionOnlyTables(t *testing.T) {
	admissionOnly := map[string]bool{}
	for _, table := range revisionAdmissionOnlyTables() {
		admissionOnly[table] = true
	}
	scheduler := map[string]bool{}
	for _, table := range schedulerContentRevisionTables() {
		scheduler[table] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var findings []string
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(fset, file, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// Source order is a conservative stand-in for event order: a
			// statement that matches no row queues no event, so a
			// scheduler-content write earlier in the source does not prove the
			// scheduler event comes first. A function that locks the two
			// singletons in order before its commit is safe whatever it writes.
			if revisionGuardCalls(fn.Body, "lockPostgresRevisionSingletonsBeforeCommit") {
				continue
			}
			firstAdmission := ""
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(literal.Value)
				if err != nil {
					return true
				}
				for _, match := range revisionWriteStatement.FindAllStringSubmatch(text, -1) {
					table := strings.ToLower(match[1])
					if table == "app_settings" && !strings.Contains(text, "system_settings") {
						continue // only the system_settings key is admission content
					}
					if admissionOnly[table] && firstAdmission == "" {
						firstAdmission = table
					}
					if scheduler[table] && firstAdmission != "" {
						findings = append(findings, file+": "+fn.Name.Name+" writes "+table+" after "+firstAdmission)
					}
				}
				return true
			})
		}
	}
	sort.Strings(findings)
	findings = slices.Compact(findings)
	var unexpected []string
	for _, finding := range findings {
		if _, ok := runRevisionLockOrderExceptions[finding]; !ok {
			unexpected = append(unexpected, finding)
		}
	}
	if len(unexpected) > 0 {
		t.Errorf("writes that queue a scheduler-content event after an admission-only event (forbidden lock order, see postgresRunChangeFunctionSQL):\n\t%s",
			strings.Join(unexpected, "\n\t"))
	}
	for exception := range runRevisionLockOrderExceptions {
		found := false
		for _, finding := range findings {
			found = found || finding == exception
		}
		if !found {
			t.Errorf("stale lock-order exception %q", exception)
		}
	}
}

// runRevisionLockOrderExceptions are reviewed findings of
// TestNoStorageFunctionWritesSchedulerTablesAfterAdmissionOnlyTables, each
// with the reason it cannot invert the order at commit. The run, project,
// scenario and schedule deletes are not here: they lock the two singletons in
// order before they commit (lockPostgresRevisionSingletonsBeforeCommit).
var runRevisionLockOrderExceptions = map[string]string{
	"sqlite_scenario_occurrence_lifecycle.go: reconcileQueuedScenarioScheduleOccurrenceForTest writes scenario_schedules after scenario_schedule_occurrences": "the run start (deployment_lease.go) locks scheduler_content_revision then start_admission_revision explicitly before commit (validateExpectedPostgresStartAdmissionRevision), so the deferred triggers find both held; its other callers, the prelaunch abort in SaveTest and the FAILED transitions of UpdateTestStatus*, need none: at run time they write the parent schedule before the occurrence and no admission-only table earlier, so the deferred triggers take scheduler then admission (TestPostgresFailedOccurrenceReconcileLocksRevisionSingletonsInOrder)",
}

// revisionGuardCalls reports whether body calls the named function.
func revisionGuardCalls(body *ast.BlockStmt, name string) bool {
	found := false
	ast.Inspect(body, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok {
			if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == name {
				found = true
			}
		}
		return !found
	})
	return found
}
