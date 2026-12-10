package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage/schemacatalog"
)

func newOrphanAuditSQLiteStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "orphan-audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func orphanAuditCatalogReferences(t *testing.T, store *SQLiteStore) ([]orphanReference, []OrphanSkippedReference, *SchemaCatalog) {
	t.Helper()
	catalog, err := store.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	references, skipped := orphanAuditReferences(catalog)
	return references, skipped, catalog
}

func orphanExec(t *testing.T, store *SQLiteStore, query string, args ...any) {
	t.Helper()
	if _, err := store.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func orphanCount(t *testing.T, store *SQLiteStore, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := store.db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return count
}

func runOrphanAudit(t *testing.T, store *SQLiteStore) (OrphanAuditReport, map[string]OrphanCheck) {
	t.Helper()
	report, err := store.AuditOrphans(context.Background())
	if err != nil {
		t.Fatalf("AuditOrphans: %v", err)
	}
	checks := map[string]OrphanCheck{}
	for _, check := range report.Checks {
		if _, duplicate := checks[check.Name]; duplicate {
			t.Fatalf("check %s reported twice", check.Name)
		}
		checks[check.Name] = check
	}
	return report, checks
}

// TestOrphanAuditReferencesComeFromSchemacatalog pins the derived reference
// list to the spec (reference.md §9.3): it is schemacatalog.LogicalRefs plus
// the unconstrained project_id columns, less the retained tables, and nothing
// is skipped for any other reason on a fresh schema.
func TestOrphanAuditReferencesComeFromSchemacatalog(t *testing.T) {
	store := newOrphanAuditSQLiteStore(t)
	references, skipped, _ := orphanAuditCatalogReferences(t, store)
	checked := map[string]orphanReference{}
	var hubs, runRefs []string
	for _, reference := range references {
		checked[reference.name()] = reference
		if reference.source == OrphanSourceHubColumn {
			if reference.column != "project_id" || reference.parent != "projects" {
				t.Errorf("unexpected hub reference %s -> %s", reference.name(), reference.parent)
			}
			hubs = append(hubs, reference.table)
		}
		if reference.parent == "tests" {
			runRefs = append(runRefs, reference.name())
		}
	}
	for _, skip := range skipped {
		if !strings.Contains(skip.Reason, "retained") {
			t.Errorf("%s skipped on a fresh schema: %s", skip.Reference, skip.Reason)
		}
	}
	skippedNames := map[string]bool{}
	for _, skip := range skipped {
		skippedNames[skip.Reference] = true
	}
	for logical, parent := range schemacatalog.LogicalRefs {
		name := logical.Table + "." + logical.Column
		if _, ok := checked[name]; !ok && !skippedNames[name] {
			t.Errorf("logical reference %s -> %s is neither checked nor skipped", name, parent)
		}
		if reference, ok := checked[name]; ok && reference.parent != parent {
			t.Errorf("%s parent = %s, want %s", name, reference.parent, parent)
		}
	}
	// WP4.5 declared a foreign key on every project_id outside the
	// retained tables, so no hub column is left to audit.
	var wantHubs []string
	sort.Strings(hubs)
	sort.Strings(wantHubs)
	if !slices.Equal(hubs, wantHubs) {
		t.Errorf("unconstrained project_id tables:\n got %v\nwant %v", hubs, wantHubs)
	}
	// Run references with no constraint, not retained: the GitHub check rows
	// (WP4.5 stop condition). The others have foreign keys since WP4.5.
	wantRunRefs := []string{"github_check_intents.test_id", "github_check_links.test_id"}
	sort.Strings(runRefs)
	if !slices.Equal(runRefs, wantRunRefs) {
		t.Errorf("unconstrained run references:\n got %v\nwant %v", runRefs, wantRunRefs)
	}
	// Every skipped reference is held by a retained table, and every
	// reference a retained table holds is skipped.
	for _, skip := range skipped {
		table, _, _ := strings.Cut(skip.Reference, ".")
		if orphanReferenceRetainedReason(table, skip.Parent) == "" {
			t.Errorf("%s skipped although its table is not retained", skip.Reference)
		}
	}
	for name, reference := range checked {
		if orphanReferenceRetainedReason(reference.table, reference.parent) != "" {
			t.Errorf("%s is checked although its table is retained", name)
		}
	}
	t.Logf("%d references checked, %d skipped", len(references), len(skipped))
}

// TestOrphanRepairPoliciesCoverTheAudit keeps the policy table and the
// checked references identical and every policy executable.
func TestOrphanRepairPoliciesCoverTheAudit(t *testing.T) {
	store := newOrphanAuditSQLiteStore(t)
	references, _, catalog := orphanAuditCatalogReferences(t, store)
	checked := map[schemacatalog.ColumnRef]orphanReference{}
	for _, reference := range references {
		key := schemacatalog.ColumnRef{Table: reference.table, Column: reference.column}
		checked[key] = reference
		if _, ok := orphanRepairPolicies[key]; !ok {
			t.Errorf("%s has no entry in orphanRepairPolicies", reference.name())
		}
	}
	var deletes, clears []string
	for key, policy := range orphanRepairPolicies {
		reference, ok := checked[key]
		if !ok {
			t.Errorf("orphanRepairPolicies names %s.%s, which the audit does not check", key.Table, key.Column)
			continue
		}
		if strings.TrimSpace(policy.reason) == "" {
			t.Errorf("%s policy has no reason", reference.name())
		}
		if policy.action != OrphanRepairReportOnly {
			if owner := orphanDenormalisedOwner(catalog, reference); owner != "" && strings.TrimSpace(policy.notACopy) == "" {
				t.Errorf("%s: %s policy on a denormalised copy: %s", reference.name(), policy.action, owner)
			}
		}
		switch policy.action {
		case OrphanRepairReportOnly:
		case OrphanRepairDelete:
			deletes = append(deletes, reference.name())
			if len(reference.key) == 0 {
				t.Errorf("%s: delete policy on a table without a primary key", reference.name())
			}
			if strings.TrimSpace(policy.parentlessImpossible) == "" {
				t.Errorf("%s: delete policy without a parentlessImpossible (writer-order) reason", reference.name())
			}
			// Every logical child of the deleted table must go with it.
			cascaded := map[schemacatalog.ColumnRef]bool{}
			for _, child := range policy.cascade {
				cascaded[child] = true
				if parent, ok := schemacatalog.LogicalRefs[child]; !ok || parent != reference.table {
					t.Errorf("%s: cascade names %s.%s, which is not a logical reference to %s", reference.name(), child.Table, child.Column, reference.table)
				}
				if len(reference.key) != 1 {
					t.Errorf("%s: cascade needs a single-column key", reference.name())
				}
				for logical, parent := range schemacatalog.LogicalRefs {
					if parent == child.Table {
						t.Errorf("%s: cascaded child %s has logical children of its own (%s.%s)", reference.name(), child.Table, logical.Table, logical.Column)
					}
				}
				for _, name := range catalog.TableNames() {
					for _, foreignKey := range catalog.Table(name).ForeignKeys {
						if foreignKey.ParentTable == child.Table && foreignKey.OnDelete != "CASCADE" {
							t.Errorf("%s: cascaded child %s is referenced by %s.%v ON DELETE %s", reference.name(), child.Table, name, foreignKey.Columns, foreignKey.OnDelete)
						}
					}
				}
			}
			for logical, parent := range schemacatalog.LogicalRefs {
				if parent == reference.table && !cascaded[logical] {
					t.Errorf("%s: delete policy leaves the logical child %s.%s dangling; list it in cascade", reference.name(), logical.Table, logical.Column)
				}
			}
			// A delete must not be blocked by, or silently cascade into, a
			// non-cascading child.
			for _, name := range catalog.TableNames() {
				for _, foreignKey := range catalog.Table(name).ForeignKeys {
					if foreignKey.ParentTable == reference.table && foreignKey.OnDelete != "CASCADE" {
						t.Errorf("%s: delete policy, but %s.%v references it ON DELETE %s", reference.name(), name, foreignKey.Columns, foreignKey.OnDelete)
					}
				}
			}
		case OrphanRepairClear:
			clears = append(clears, reference.name())
			if !reference.nullable && !reference.emptySentinel {
				t.Errorf("%s: clear policy on a NOT NULL column without a '' default", reference.name())
			}
		default:
			t.Errorf("%s: unknown action %q", reference.name(), policy.action)
		}
	}
	// Reviewed: repairing these loses state the rows still carry (collection
	// fences, publish receipts, companion columns, the capacity pair, pool
	// scope, GitHub guards), so they stay report only.
	for _, name := range []string{
		"monitor_collection_leases.source_id", "monitor_collection_leases.collector_id", "monitor_collection_leases.poll_id",
		"fleet_pools.domain_id", "github_check_intents.test_id", "github_check_links.test_id",
		"fleet_pool_members.generator_id", "capacity_reservations.scenario_id", "scenario_schedules.pending_approval_id",
	} {
		table, column, _ := strings.Cut(name, ".")
		if policy := orphanRepairPolicies[schemacatalog.ColumnRef{Table: table, Column: column}]; policy.action != OrphanRepairReportOnly {
			t.Errorf("%s must be report only, policy is %q", name, policy.action)
		}
	}
	sort.Strings(deletes)
	sort.Strings(clears)
	t.Logf("delete: %v", deletes)
	t.Logf("clear: %v", clears)
}

// orphanDenormalisedOwner reports how a reference's value may be a copy of
// one its row's owner holds: the child table points at an owner table through
// another column (a foreign key, or a logical reference from
// schemacatalog.LogicalRefs), and that owner has the same column or itself
// references the same parent (by foreign key, logical reference or project_id
// hub). A dangling copy then belongs to a live row, so it must never be
// deleted or cleared by the repair. "" when no such owner exists.
func orphanDenormalisedOwner(catalog *SchemaCatalog, reference orphanReference) string {
	child := catalog.Table(reference.table)
	type hop struct{ column, owner, kind string }
	var hops []hop
	for _, foreignKey := range child.ForeignKeys {
		if len(foreignKey.Columns) == 1 && foreignKey.Columns[0] != reference.column {
			hops = append(hops, hop{foreignKey.Columns[0], foreignKey.ParentTable, "foreign key"})
		}
	}
	for logical, parent := range schemacatalog.LogicalRefs {
		if logical.Table == reference.table && logical.Column != reference.column {
			hops = append(hops, hop{logical.Column, parent, "logical reference"})
		}
	}
	sort.Slice(hops, func(i, j int) bool { return hops[i].column < hops[j].column })
	for _, h := range hops {
		owner := catalog.Table(h.owner)
		if owner == nil || owner.Name == reference.table {
			continue
		}
		via := fmt.Sprintf("%s.%s -> %s (%s)", reference.table, h.column, owner.Name, h.kind)
		if owner.Column(reference.column) != nil {
			return via + " also has " + reference.column
		}
		for _, ownerKey := range owner.ForeignKeys {
			if ownerKey.ParentTable == reference.parent {
				return fmt.Sprintf("%s references %s through %v", via, reference.parent, ownerKey.Columns)
			}
		}
		for logical, parent := range schemacatalog.LogicalRefs {
			if logical.Table == owner.Name && parent == reference.parent {
				return fmt.Sprintf("%s references %s through %s", via, reference.parent, logical.Column)
			}
		}
		if reference.parent == "projects" && owner.Column("project_id") != nil {
			return via + " has project_id"
		}
	}
	return ""
}

// TestOrphanAuditQueriesUseIndexes checks every orphan count on SQLite: the
// parent probe is a primary-key search, never a scan, and where an index
// leads on the child column the count reads that index.
func TestOrphanAuditQueriesUseIndexes(t *testing.T) {
	store := newOrphanAuditSQLiteStore(t)
	references, _, catalog := orphanAuditCatalogReferences(t, store)
	parentSearch := regexp.MustCompile(`^SEARCH parent_row USING (COVERING INDEX \S+|INDEX \S+|INTEGER PRIMARY KEY|PRIMARY KEY) \(`)
	var unindexed []string
	for _, reference := range references {
		query, args := reference.countQuery()
		plan, err := explainStorageQuery(store, query, args)
		if err != nil {
			t.Fatalf("explain %s: %v", reference.name(), err)
		}
		probed := false
		for _, detail := range plan.sqliteDetails {
			probed = probed || parentSearch.MatchString(detail)
		}
		if !probed {
			t.Errorf("%s: parent probe is not a key search:\n%s", reference.name(), plan.text)
		}
		var leading []string
		for _, index := range catalog.Table(reference.table).Indexes {
			if len(index.Columns) > 0 && index.Columns[0] == reference.column && !index.Partial {
				leading = append(leading, index.Name)
			}
		}
		if len(leading) == 0 {
			unindexed = append(unindexed, reference.name())
			continue
		}
		used := false
		for _, index := range leading {
			used = used || plan.usesIndex(index)
		}
		if !used {
			t.Errorf("%s: count does not read the leading index %v:\n%s", reference.name(), leading, plan.text)
		}
	}
	t.Logf("%d of %d references have no index leading on the child column (full scan): %v", len(unindexed), len(references), unindexed)
}

// seedOrphanAuditCategories writes one orphan per checked-reference category
// plus rows that must not count. It returns the checks expected to find rows.
func seedOrphanAuditCategories(t *testing.T, store *SQLiteStore) map[string]struct {
	count   int64
	samples []string
} {
	t.Helper()
	now := time.Now().UTC()
	// Logical reference, '' sentinel (NOT NULL DEFAULT ''): only the named
	// domain counts.
	orphanExec(t, store, `INSERT INTO fleet_pools (id, name, cloud_provider, domain_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"pool-orphan-domain", "orphan", "local", "missing-domain", now, now)
	orphanExec(t, store, `INSERT INTO fleet_pools (id, name, cloud_provider, domain_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"pool-no-domain", "global", "local", "", now, now)
	// Logical reference, required (NOT NULL, no default): '' names no row. A
	// member may name a generator before it registers, so this reference is
	// report only; withOrphanTestDeletePolicy gives it a delete policy.
	orphanExec(t, store, `INSERT INTO generator_metadata (generator_id, fleet_pool_id, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		"gen-ok", "pool-no-domain", now, now)
	for _, row := range []struct{ id, generator string }{{"member-orphan", "missing-generator"}, {"member-blank", ""}, {"member-ok", "gen-ok"}} {
		orphanExec(t, store, `INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, joined_at) VALUES (?, ?, ?, ?, ?)`,
			row.id, "pool-no-domain", row.generator, row.id+":8080", now)
	}
	// Logical reference, nullable: NULL and '' are no reference.
	orphanExec(t, store, `INSERT INTO execution_plans (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"plan-orphans", DefaultProjectID, "plan", now, now)
	orphanExec(t, store, `INSERT INTO execution_plan_runs (id, plan_id, project_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"run-ok", "plan-orphans", DefaultProjectID, now, now)
	for _, row := range []struct {
		id  string
		run any
	}{{"sched-orphan", "missing-run"}, {"sched-null", nil}, {"sched-blank", ""}, {"sched-ok", "run-ok"}} {
		orphanExec(t, store, `INSERT INTO execution_plan_schedules (id, plan_id, project_id, name, cron_expr, revision, last_run_run_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, row.id, "plan-orphans", DefaultProjectID, row.id, "0 0 * * *", 1, row.run, now, now)
	}
	// Integer reference (no '' comparison is possible).
	orphanExec(t, store, `INSERT INTO github_check_intents (test_id, project_id, installation_id, owner, repo, commit_sha, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, "intent-run", DefaultProjectID, 4242, "owner", "repo", "abc", now, now)
	// Retained table: its dangling run reference is expected and skipped.
	orphanExec(t, store, `INSERT INTO archive_cleanup_jobs (test_id, project_id, archive_record_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"missing-run", "missing-project", "{}", now, now)
	return map[string]struct {
		count   int64
		samples []string
	}{
		"fleet_pools.domain_id":                    {1, []string{"pool-orphan-domain"}},
		"fleet_pool_members.generator_id":          {2, []string{"member-blank", "member-orphan"}},
		"execution_plan_schedules.last_run_run_id": {1, []string{"sched-orphan"}},
		"github_check_intents.installation_id":     {1, []string{"intent-run"}},
		"github_check_intents.test_id":             {1, []string{"intent-run"}},
	}
}

// withOrphanTestDeletePolicy gives fleet_pool_members.generator_id a delete
// policy for one test. Since WP4.5 every reference whose policy deleted rows
// has a cascading foreign key, so no audited reference deletes; the repair's
// delete path is exercised through this override. Tests using it must not
// run in parallel.
func withOrphanTestDeletePolicy(t *testing.T) string {
	t.Helper()
	ref := orphanRef("fleet_pool_members", "generator_id")
	previous, had := orphanRepairPolicies[ref]
	orphanRepairPolicies[ref] = orphanDelete("test-only delete policy", "test fixture: the test seeds the member rows")
	t.Cleanup(func() {
		if had {
			orphanRepairPolicies[ref] = previous
		} else {
			delete(orphanRepairPolicies, ref)
		}
	})
	return ref.Table + "." + ref.Column
}

func TestOrphanAuditFindsSeededOrphans(t *testing.T) {
	testOrphanAuditFindsSeededOrphans(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanAuditFindsSeededOrphans(t *testing.T, store *SQLiteStore) {
	report, clean := runOrphanAudit(t, store)
	if !report.Complete || report.Findings != 0 {
		t.Fatalf("fresh database: complete=%v findings=%d", report.Complete, report.Findings)
	}
	for name, check := range clean {
		if check.Error != "" {
			t.Errorf("%s failed on a fresh database: %s", name, check.Error)
		}
	}
	want := seedOrphanAuditCategories(t, store)
	report, checks := runOrphanAudit(t, store)
	if !report.Complete {
		t.Errorf("audit incomplete")
	}
	if report.Findings != len(want) {
		t.Errorf("findings = %d, want %d", report.Findings, len(want))
	}
	for name, check := range checks {
		if check.Error != "" {
			t.Errorf("%s: %s", name, check.Error)
		}
		expected, seeded := want[name]
		if !seeded {
			if check.Count != 0 {
				t.Errorf("%s count = %d (samples %v), want 0", name, check.Count, check.SampleIDs)
			}
			continue
		}
		if check.Count != expected.count || !slices.Equal(check.SampleIDs, expected.samples) {
			t.Errorf("%s = %d %v, want %d %v", name, check.Count, check.SampleIDs, expected.count, expected.samples)
		}
	}
	for name := range want {
		if _, ok := checks[name]; !ok {
			t.Errorf("no check named %s", name)
		}
	}
	if _, ok := checks["archive_cleanup_jobs.test_id"]; ok {
		t.Errorf("retained archive_cleanup_jobs.test_id was checked")
	}
	blanks := map[string]string{
		"fleet_pools.domain_id":                    OrphanBlanksEmptyOrNullIsNone,
		"fleet_pool_members.generator_id":          OrphanBlanksRequired,
		"execution_plan_schedules.last_run_run_id": OrphanBlanksEmptyOrNullIsNone,
		"github_check_intents.installation_id":     OrphanBlanksRequired,
	}
	for name, want := range blanks {
		if got := checks[name].Blanks; got != want {
			t.Errorf("%s blanks = %s, want %s", name, got, want)
		}
	}
	skipped := false
	for _, skip := range report.Skipped {
		skipped = skipped || skip.Reference == "archive_cleanup_jobs.test_id"
	}
	if !skipped {
		t.Errorf("archive_cleanup_jobs.test_id is not listed as skipped")
	}
}

// orphanTableSnapshot renders every row of the named tables, so a test can
// prove nothing changed.
func orphanTableSnapshot(t *testing.T, store *SQLiteStore, tables ...string) string {
	t.Helper()
	var out []string
	for _, table := range tables {
		rows, err := store.db.Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			out = append(out, table+":"+orphanKeyString(values))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func TestOrphanRepairDryRunChangesNothing(t *testing.T) {
	testOrphanRepairDryRunChangesNothing(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanRepairDryRunChangesNothing(t *testing.T, store *SQLiteStore) {
	members := withOrphanTestDeletePolicy(t)
	seedOrphanAuditCategories(t, store)
	tables := []string{"fleet_pool_members", "execution_plan_schedules", "audit_events"}
	before := orphanTableSnapshot(t, store, tables...)
	for _, tc := range []struct {
		reference string
		action    OrphanRepairAction
		matched   int64
		selected  []string
	}{
		{members, OrphanRepairDelete, 2, []string{"member-blank", "member-orphan"}},
		{"execution_plan_schedules.last_run_run_id", OrphanRepairClear, 1, []string{"sched-orphan"}},
	} {
		result, err := store.RepairOrphans(context.Background(), OrphanRepairRequest{
			Reference: tc.reference, DryRun: true,
			Audit: &AuditEvent{ID: "dry-run-must-not-write-" + tc.reference, Action: "test.dry_run"},
		})
		if err != nil {
			t.Fatalf("dry run %s: %v", tc.reference, err)
		}
		if !result.DryRun || result.Action != tc.action || result.Matched != tc.matched || result.Affected != 0 ||
			result.Remaining != tc.matched || !slices.Equal(result.SelectedIDs, tc.selected) || result.AuditEventID != "" {
			t.Errorf("dry run %s = %+v", tc.reference, result)
		}
	}
	if after := orphanTableSnapshot(t, store, tables...); after != before {
		t.Errorf("dry run changed rows:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestOrphanRepairAppliesThePolicy(t *testing.T) {
	testOrphanRepairAppliesThePolicy(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanRepairAppliesThePolicy(t *testing.T, store *SQLiteStore) {
	ctx := context.Background()
	members := withOrphanTestDeletePolicy(t)
	seedOrphanAuditCategories(t, store)

	// Refused: report-only, unknown, a duplicate-fact check, a retained
	// reference, a reference a foreign key enforces and a batch over the cap.
	// Nothing changes.
	before := orphanTableSnapshot(t, store, "fleet_pools", "fleet_pool_members", "archive_cleanup_jobs")
	for _, tc := range []struct {
		request OrphanRepairRequest
		want    error
	}{
		{OrphanRepairRequest{Reference: "fleet_pools.domain_id"}, ErrOrphanRepairRefused},
		{OrphanRepairRequest{Reference: "github_check_intents.installation_id"}, ErrOrphanRepairRefused},
		// Since WP4.5 a foreign key enforces these (timeslots NO ACTION), so
		// the audit no longer checks them and the repair does not know them.
		{OrphanRepairRequest{Reference: "scenario_schedules.timeslot_id"}, ErrOrphanReferenceUnknown},
		{OrphanRepairRequest{Reference: "execution_plans.timeslot_id"}, ErrOrphanReferenceUnknown},
		{OrphanRepairRequest{Reference: "no_such_table.id"}, ErrOrphanReferenceUnknown},
		{OrphanRepairRequest{Reference: "fact:releases.project_id"}, ErrOrphanReferenceUnknown},
		{OrphanRepairRequest{Reference: "archive_cleanup_jobs.test_id"}, ErrOrphanReferenceUnknown},
		{OrphanRepairRequest{Reference: members, BatchSize: OrphanRepairMaxBatch + 1}, ErrOrphanRepairInvalid},
		{OrphanRepairRequest{Reference: members, BatchSize: -1}, ErrOrphanRepairInvalid},
	} {
		if _, err := store.RepairOrphans(ctx, tc.request); !errors.Is(err, tc.want) {
			t.Errorf("RepairOrphans(%+v) error = %v, want %v", tc.request, err, tc.want)
		}
	}
	if after := orphanTableSnapshot(t, store, "fleet_pools", "fleet_pool_members", "archive_cleanup_jobs"); after != before {
		t.Errorf("a refused repair changed rows")
	}

	// The audit event is part of the repair's transaction: when it cannot be
	// written, the repair rolls back.
	orphanExec(t, store, `INSERT INTO audit_events (id, action, actor_type, actor_subject, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"taken-id", "seed", "system", "test", "success", time.Now().UTC())
	if _, err := store.RepairOrphans(ctx, OrphanRepairRequest{
		Reference: members, Audit: &AuditEvent{ID: "taken-id", Action: "system.database.orphan_repair"},
	}); err == nil {
		t.Fatalf("repair with a conflicting audit event succeeded")
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM fleet_pool_members`); got != 3 {
		t.Fatalf("rolled-back repair left %d pool members, want 3", got)
	}

	// Delete, bounded by the batch.
	first, err := store.RepairOrphans(ctx, OrphanRepairRequest{
		Reference: members, BatchSize: 1,
		Audit: &AuditEvent{ID: "repair-1", Action: "system.database.orphan_repair", ActorType: "user", ActorSubject: "admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != OrphanRepairDelete || first.Matched != 2 || first.Affected != 1 || first.Remaining != 1 ||
		!slices.Equal(first.SelectedIDs, []string{"member-blank"}) || first.AuditEventID != "repair-1" {
		t.Errorf("first batch = %+v", first)
	}
	second, err := store.RepairOrphans(ctx, OrphanRepairRequest{Reference: members, BatchSize: 1,
		Audit: &AuditEvent{ID: "repair-2", Action: "system.database.orphan_repair"}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Affected != 1 || second.Remaining != 0 || !slices.Equal(second.SelectedIDs, []string{"member-orphan"}) {
		t.Errorf("second batch = %+v", second)
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM fleet_pool_members`); got != 1 {
		t.Errorf("%d pool members left, want the valid one", got)
	}
	var details string
	if err := store.db.QueryRow(`SELECT details_json FROM audit_events WHERE id = ?`, "repair-1").Scan(&details); err != nil {
		t.Fatalf("repair audit event: %v", err)
	}
	for _, want := range []string{`"reference":"` + members + `"`, `"action":"delete"`, `"affected":1`, `"remaining":1`, `"row_ids":["member-blank"]`} {
		if !strings.Contains(details, want) {
			t.Errorf("audit details %s lack %s", details, want)
		}
	}
	// Nothing left: the call succeeds, changes nothing and writes no event.
	empty, err := store.RepairOrphans(ctx, OrphanRepairRequest{Reference: members,
		Audit: &AuditEvent{ID: "repair-empty", Action: "system.database.orphan_repair"}})
	if err != nil || empty.Affected != 0 || empty.AuditEventID != "" {
		t.Errorf("empty repair = %+v, %v", empty, err)
	}

	// Clear: the orphan pointer becomes NULL and the revision moves; valid,
	// NULL and '' pointers are untouched.
	cleared, err := store.RepairOrphans(ctx, OrphanRepairRequest{Reference: "execution_plan_schedules.last_run_run_id",
		Audit: &AuditEvent{ID: "repair-clear", Action: "system.database.orphan_repair"}})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Action != OrphanRepairClear || cleared.Affected != 1 || cleared.Remaining != 0 {
		t.Errorf("clear = %+v", cleared)
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM execution_plan_schedules WHERE id = ? AND last_run_run_id IS NULL AND revision = 2`, "sched-orphan"); got != 1 {
		t.Errorf("sched-orphan was not cleared with a new revision")
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM execution_plan_schedules WHERE id = ? AND last_run_run_id = ?`, "sched-ok", "run-ok"); got != 1 {
		t.Errorf("a valid pointer was cleared")
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM execution_plan_schedules WHERE id = ? AND last_run_run_id = ?`, "sched-blank", ""); got != 1 {
		t.Errorf("a blank pointer was rewritten")
	}
	_, checks := runOrphanAudit(t, store)
	for _, name := range []string{members, "execution_plan_schedules.last_run_run_id"} {
		if checks[name].Count != 0 {
			t.Errorf("%s still reports %d after repair", name, checks[name].Count)
		}
	}
	if checks["fleet_pools.domain_id"].Count != 1 {
		t.Errorf("report-only fleet_pools.domain_id changed")
	}
}

func TestDuplicateFactReleaseProjectMatchesApplication(t *testing.T) {
	testDuplicateFactReleaseProjectMatchesApplication(t, newOrphanAuditSQLiteStore(t))
}

func testDuplicateFactReleaseProjectMatchesApplication(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	orphanExec(t, store, `INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`, "project-b", "B", now, now)
	orphanExec(t, store, `INSERT INTO applications (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"app-default", DefaultProjectID, "default app", now, now)
	orphanExec(t, store, `INSERT INTO applications (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"app-b", "project-b", "project b app", now, now)
	// project_id is NOT NULL and never blank on both tables (WP4.1).
	for _, row := range []struct {
		id, app string
		project any
	}{
		{"release-same", "app-default", DefaultProjectID},
		{"release-b-same", "app-b", "project-b"},
		{"release-moved", "app-default", "project-b"}, // disagrees
		{"release-b-moved", "app-b", DefaultProjectID},
	} {
		orphanExec(t, store, `INSERT INTO releases (id, application_id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			row.id, row.app, row.project, row.id, now, now)
	}
	_, checks := runOrphanAudit(t, store)
	check := checks["fact:releases.project_id"]
	if check.Kind != OrphanCheckKindDuplicateFact || check.Repair != OrphanRepairReportOnly || check.Error != "" {
		t.Errorf("check = %+v", check)
	}
	if check.Count != 2 || !slices.Equal(check.SampleIDs, []string{"release-b-moved", "release-moved"}) {
		t.Errorf("releases.project_id mismatches = %d %v, want 2 [release-b-moved release-moved]", check.Count, check.SampleIDs)
	}
}

func TestDuplicateFactTimeslotBindingAgreesBothWays(t *testing.T) {
	testDuplicateFactTimeslotBindingAgreesBothWays(t, newOrphanAuditSQLiteStore(t))
}

func testDuplicateFactTimeslotBindingAgreesBothWays(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"slot-paired", "slot-unbound", "slot-one-sided", "slot-other"} {
		seedAtomicBindingReservation(t, store, id, now)
	}
	for _, id := range []string{"run-paired", "run-points", "run-pointed-at", "run-other"} {
		if err := store.SaveTest(atomicBindingTestRecord(id, now)); err != nil {
			t.Fatal(err)
		}
	}
	// Paired both ways: no finding.
	orphanExec(t, store, `UPDATE tests SET timeslot_id = ? WHERE id = ?`, "slot-paired", "run-paired")
	orphanExec(t, store, `UPDATE capacity_reservations SET bound_test_id = ? WHERE id = ?`, "run-paired", "slot-paired")
	// The run points at a reservation that is not bound to it.
	orphanExec(t, store, `UPDATE tests SET timeslot_id = ? WHERE id = ?`, "slot-unbound", "run-points")
	// The reservation is bound to a run that does not point back.
	orphanExec(t, store, `UPDATE capacity_reservations SET bound_test_id = ? WHERE id = ?`, "run-pointed-at", "slot-one-sided")
	// Crossed: run-other points at slot-other, which is bound to run-paired.
	orphanExec(t, store, `UPDATE tests SET timeslot_id = ? WHERE id = ?`, "slot-other", "run-other")
	orphanExec(t, store, `UPDATE capacity_reservations SET bound_test_id = ? WHERE id = ?`, "run-paired", "slot-other")
	// Dangling pointers are the orphan checks' business, not these.
	orphanExec(t, store, `UPDATE tests SET timeslot_id = ? WHERE id = ?`, nil, "run-pointed-at")

	_, checks := runOrphanAudit(t, store)
	runSide := checks["fact:tests.timeslot_id"]
	if runSide.Count != 2 || !slices.Equal(runSide.SampleIDs, []string{"run-other", "run-points"}) {
		t.Errorf("tests.timeslot_id disagreements = %d %v, want 2 [run-other run-points]", runSide.Count, runSide.SampleIDs)
	}
	reservationSide := checks["fact:capacity_reservations.bound_test_id"]
	if reservationSide.Count != 2 || !slices.Equal(reservationSide.SampleIDs, []string{"slot-one-sided", "slot-other"}) {
		t.Errorf("bound_test_id disagreements = %d %v, want 2 [slot-one-sided slot-other]", reservationSide.Count, reservationSide.SampleIDs)
	}
	if checks["tests.timeslot_id"].Count != 0 || checks["capacity_reservations.bound_test_id"].Count != 0 {
		t.Errorf("orphan checks fired for existing rows: %+v %+v", checks["tests.timeslot_id"], checks["capacity_reservations.bound_test_id"])
	}
}

func TestDuplicateFactDataPoolRowCount(t *testing.T) {
	testDuplicateFactDataPoolRowCount(t, newOrphanAuditSQLiteStore(t))
}

func testDuplicateFactDataPoolRowCount(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	for _, pool := range []struct {
		id    string
		count int
		rows  int
	}{{"pool-right", 2, 2}, {"pool-empty", 0, 0}, {"pool-high", 3, 1}, {"pool-low", 0, 1}} {
		orphanExec(t, store, `INSERT INTO shared_data_pools (id, name, project_id, row_count, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			pool.id, pool.id, DefaultProjectID, pool.count, now, now)
		for i := 0; i < pool.rows; i++ {
			orphanExec(t, store, `INSERT INTO shared_data_pool_rows (id, pool_id, data_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
				pool.id+"-row-"+string(rune('a'+i)), pool.id, "{}", now, now)
		}
	}
	_, checks := runOrphanAudit(t, store)
	check := checks["fact:shared_data_pools.row_count"]
	if check.Count != 2 || !slices.Equal(check.SampleIDs, []string{"pool-high", "pool-low"}) {
		t.Errorf("row_count disagreements = %d %v, want 2 [pool-high pool-low]", check.Count, check.SampleIDs)
	}
}

// TestOrphanAuditIsNotPartOfTheRestart: the audit runs from the controller
// after startup, so reopening an up-to-date database issues none of its
// statements and keeps the quiet-boot budget. The second half proves the
// marker check would see audit statements.
func TestOrphanAuditIsNotPartOfTheRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orphan-restart.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	events := reopenSQLiteStoreObserved(t, path)
	assertQuietRestart(t, "SQLite", events)
	for _, event := range events {
		if strings.Contains(event.Statement, orphanAuditStatementMarker) {
			t.Errorf("restart issued an orphan-audit statement: %s", slowQueryStatementPreview(event.Statement))
		}
	}

	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	marked := 0
	for _, event := range captureBootStatements(t, func() {
		if _, err := store.AuditOrphans(context.Background()); err != nil {
			t.Fatal(err)
		}
	}) {
		if strings.Contains(event.Statement, orphanAuditStatementMarker) {
			marked++
		}
	}
	references, _, _ := orphanAuditCatalogReferences(t, store)
	if want := len(references) + len(orphanDuplicateFactChecks()); marked < want {
		t.Errorf("audit issued %d marked statements, want at least %d", marked, want)
	}
}

// TestOrphanAuditSkipsRuntimeSecretJournals: the attempt journal's test_id is
// polymorphic (a run, a scenario, or a retirement token) and is written before
// the run exists, so the audit never reports or repairs it.
func TestOrphanAuditSkipsRuntimeSecretJournals(t *testing.T) {
	testOrphanAuditSkipsRuntimeSecretJournals(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanAuditSkipsRuntimeSecretJournals(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	for _, row := range []struct{ id, kind, target string }{
		{"attempt-run", "test", "run-not-created-yet"},
		{"attempt-scenario", "scenario", "scenario-id"},
		{"attempt-retirement", "scenario_retirement", "retire:3f2a"},
	} {
		orphanExec(t, store, `INSERT INTO runtime_secret_provisioning_attempts (id, project_id, resource_type, test_id, commit_fingerprint, actor_subject, secret_names_json, lease_expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, row.id, DefaultProjectID, row.kind, row.target, "fp", "actor-"+row.id, `["TOKEN"]`, now.Add(time.Hour), now)
	}
	report, checks := runOrphanAudit(t, store)
	if report.Findings != 0 {
		for name, check := range checks {
			if check.Count != 0 {
				t.Errorf("%s reports %d %v", name, check.Count, check.SampleIDs)
			}
		}
	}
	if _, ok := checks["runtime_secret_provisioning_attempts.test_id"]; ok {
		t.Errorf("runtime_secret_provisioning_attempts.test_id is checked")
	}
	if _, err := store.RepairOrphans(context.Background(), OrphanRepairRequest{Reference: "runtime_secret_provisioning_attempts.test_id"}); !errors.Is(err, ErrOrphanReferenceUnknown) {
		t.Errorf("repair of the attempt journal: %v, want ErrOrphanReferenceUnknown", err)
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM runtime_secret_provisioning_attempts`); got != 3 {
		t.Errorf("%d attempt journals left, want 3", got)
	}
}

// TestOrphanAuditCollectionLeases: a released lease's poll is pruned by
// design and not reported; an active lease's missing poll is; neither is
// repairable, because the lease is the durable collection fence.
func TestOrphanAuditCollectionLeases(t *testing.T) {
	testOrphanAuditCollectionLeases(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanAuditCollectionLeases(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	for _, row := range []struct{ source, state string }{{"source-released", "released"}, {"source-collecting", "collecting"}} {
		orphanExec(t, store, `INSERT INTO monitor_collection_leases (project_id, source_id, collector_id, instance_id, generation, poll_sequence, source_revision, scope_hash, identity_hash, state, poll_id, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, DefaultProjectID, row.source, "collector", "instance", 4, 9, 1, "scope", "identity", row.state, "pruned-poll-"+row.source, now)
	}
	_, checks := runOrphanAudit(t, store)
	poll := checks["monitor_collection_leases.poll_id"]
	if poll.Count != 1 || !slices.Equal(poll.SampleIDs, []string{DefaultProjectID + "/source-collecting"}) || poll.Scope == "" {
		t.Errorf("poll_id check = %+v, want only the collecting lease", poll)
	}
	if checks["monitor_collection_leases.source_id"].Count != 2 {
		t.Errorf("source_id check = %+v, want both leases", checks["monitor_collection_leases.source_id"])
	}
	for _, name := range []string{"monitor_collection_leases.poll_id", "monitor_collection_leases.source_id", "monitor_collection_leases.collector_id"} {
		if _, err := store.RepairOrphans(context.Background(), OrphanRepairRequest{Reference: name}); !errors.Is(err, ErrOrphanRepairRefused) {
			t.Errorf("repair %s: %v, want refused", name, err)
		}
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM monitor_collection_leases`); got != 2 {
		t.Errorf("%d leases left, want 2", got)
	}
}

// TestOrphanRepairClearAdvancesRevision: clearing a pointer on a
// compare-and-swap table moves its revision, so an editor holding the old one
// cannot write the dangling pointer back.
func TestOrphanRepairClearAdvancesRevision(t *testing.T) {
	testOrphanRepairClearAdvancesRevision(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanRepairClearAdvancesRevision(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC()
	orphanExec(t, store, `INSERT INTO execution_plans (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		"plan-a", DefaultProjectID, "plan", now, now)
	orphanExec(t, store, `INSERT INTO execution_plan_schedules (id, plan_id, project_id, name, cron_expr, revision, last_run_run_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, "schedule-dangling", "plan-a", DefaultProjectID, "nightly", "0 0 * * *", 7, "missing-run", now, now)
	result, err := store.RepairOrphans(context.Background(), OrphanRepairRequest{Reference: "execution_plan_schedules.last_run_run_id"})
	if err != nil || result.Affected != 1 {
		t.Fatalf("clear = %+v, %v", result, err)
	}
	if got := orphanCount(t, store, `SELECT COUNT(*) FROM execution_plan_schedules WHERE id = ? AND last_run_run_id IS NULL AND revision = 8`, "schedule-dangling"); got != 1 {
		t.Errorf("execution_plan_schedules row was not cleared with revision 8")
	}
}

// TestOrphanAuditDenormalisedCopies: occurrence and snapshot copies of a
// value their owner holds through a foreign key are reported as disagreeing
// facts and the live rows are never deleted. Since WP4.5 each copy is itself
// a foreign key, so a disagreeing copy names another existing row and the
// repair does not know the reference.
func TestOrphanAuditDenormalisedCopies(t *testing.T) {
	testOrphanAuditDenormalisedCopies(t, newOrphanAuditSQLiteStore(t))
}

func testOrphanAuditDenormalisedCopies(t *testing.T, store *SQLiteStore) {
	now := time.Now().UTC().Truncate(time.Second)
	seedReferenceProjects(t, store, "legacy-project")
	orphanExec(t, store, `INSERT INTO scenarios (id, project_id, name, duration, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, "scn-live", DefaultProjectID, "live", "1m", now, now)
	orphanExec(t, store, `INSERT INTO scenarios (id, project_id, name, duration, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, "scn-legacy-id", "legacy-project", "legacy", "1m", now, now)
	orphanExec(t, store, `INSERT INTO execution_plans (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, "plan-legacy-id", "legacy-project", "legacy", now, now)
	orphanExec(t, store, `INSERT INTO scenario_schedules (id, scenario_id, project_id, name, cron_expr, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"sched-live", "scn-live", DefaultProjectID, "nightly", "0 0 * * *", now, now)
	orphanExec(t, store, `INSERT INTO execution_plans (id, project_id, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, "plan-live", DefaultProjectID, "plan", now, now)
	orphanExec(t, store, `INSERT INTO execution_plan_schedules (id, plan_id, project_id, name, cron_expr, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"plan-sched-live", "plan-live", DefaultProjectID, "nightly", "0 0 * * *", now, now)
	for i, row := range []struct {
		id, scenario string
		project      any
	}{{"occ-legacy", "scn-legacy-id", "legacy-project"}, {"occ-ok", "scn-live", DefaultProjectID}} {
		orphanExec(t, store, `INSERT INTO scenario_schedule_occurrences (id, schedule_id, scenario_id, project_id, planned_at, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, "sched-live", row.scenario, row.project, now.Add(time.Duration(i)*time.Hour), "approval_required", now, now)
	}
	for i, row := range []struct {
		id, plan string
		project  any
	}{{"plan-occ-legacy", "plan-legacy-id", "legacy-project"}, {"plan-occ-ok", "plan-live", DefaultProjectID}} {
		orphanExec(t, store, `INSERT INTO execution_plan_schedule_occurrences (id, schedule_id, plan_id, project_id, planned_at, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, "plan-sched-live", row.plan, row.project, now.Add(time.Duration(i)*time.Hour), "planned", now, now)
	}
	for _, id := range []string{"run-live", "run-blank"} {
		if err := store.SaveTest(atomicBindingTestRecord(id, now)); err != nil {
			t.Fatal(err)
		}
	}
	orphanExec(t, store, `INSERT INTO grafana_dashboard_snapshots (test_id, project_id, payload_json, captured_at) VALUES (?, ?, ?, ?)`, "run-live", "legacy-project", "{}", now)
	orphanExec(t, store, `INSERT INTO grafana_dashboard_snapshots (test_id, project_id, payload_json, captured_at) VALUES (?, ?, ?, ?)`, "run-blank", DefaultProjectID, "{}", now)
	for _, row := range []struct{ id, run, project string }{{"live-moved", "run-live", "legacy-project"}, {"live-agrees", "run-blank", DefaultProjectID}} {
		orphanExec(t, store, `INSERT INTO live_tables (id, test_id, project_id, run_incarnation, alias, profile, durability, state, seed_digest, seed_metadata,
			owner_lease_name, owner_id, owner_generation, revision, checkpoint_revision, created_at, updated_at, initial_checkpoint_hash, checkpoint_payload, checkpoint_hash, journal_bytes, journal_count)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			row.id, row.run, row.project, "1", row.id, "native", "memory", "active", "seed", "{}", "", "", 0, 1, 0, now, now, "h", "{}", "h", 0, 0)
	}

	_, checks := runOrphanAudit(t, store)
	for name, want := range map[string][]string{
		"fact:scenario_schedule_occurrences.scenario_id":      {"occ-legacy"},
		"fact:scenario_schedule_occurrences.project_id":       {"occ-legacy"},
		"fact:execution_plan_schedule_occurrences.plan_id":    {"plan-occ-legacy"},
		"fact:execution_plan_schedule_occurrences.project_id": {"plan-occ-legacy"},
		"fact:grafana_dashboard_snapshots.project_id":         {"run-live"},
		"fact:live_tables.project_id":                         {"live-moved"},
	} {
		check := checks[name]
		if check.Error != "" || check.Repair != OrphanRepairReportOnly || check.Count != int64(len(want)) || !slices.Equal(check.SampleIDs, want) {
			t.Errorf("%s = %+v, want %v", name, check, want)
		}
	}
	for _, name := range []string{
		"scenario_schedule_occurrences.scenario_id", "scenario_schedule_occurrences.project_id",
		"execution_plan_schedule_occurrences.plan_id", "execution_plan_schedule_occurrences.project_id",
		"grafana_dashboard_snapshots.project_id",
	} {
		if _, err := store.RepairOrphans(context.Background(), OrphanRepairRequest{Reference: name}); !errors.Is(err, ErrOrphanReferenceUnknown) {
			t.Errorf("repair %s: %v, want unknown (a foreign key enforces it)", name, err)
		}
	}
	for table, want := range map[string]int64{"scenario_schedule_occurrences": 2, "execution_plan_schedule_occurrences": 2, "grafana_dashboard_snapshots": 2} {
		if got := orphanCount(t, store, `SELECT COUNT(*) FROM `+table); got != want {
			t.Errorf("%s holds %d rows, want %d", table, got, want)
		}
	}
}

// TestOrphanRepairCommitFailureIsOutcomeUnknown: a failed commit keeps its
// unknown outcome even when the context has run out, while a stopped
// statement (the transaction rolled back) is the timeout.
func TestOrphanRepairCommitFailureIsOutcomeUnknown(t *testing.T) {
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	commit := fmt.Errorf("%w: orphan repair: commit: %w", ErrOrphanRepairOutcomeUnknown, context.Canceled)
	if err := classifyOrphanRepairError(expired, commit); !errors.Is(err, ErrOrphanRepairOutcomeUnknown) || errors.Is(err, ErrOrphanRepairTimeout) {
		t.Errorf("commit failure classified as %v", err)
	}
	statement := fmt.Errorf("orphan repair: select rows: %w", context.DeadlineExceeded)
	if err := classifyOrphanRepairError(expired, statement); !errors.Is(err, ErrOrphanRepairTimeout) || errors.Is(err, ErrOrphanRepairOutcomeUnknown) {
		t.Errorf("stopped statement classified as %v", err)
	}
	if err := classifyOrphanRepairError(context.Background(), ErrOrphanRepairRefused); !errors.Is(err, ErrOrphanRepairRefused) || errors.Is(err, ErrOrphanRepairTimeout) {
		t.Errorf("refusal classified as %v", err)
	}
}
