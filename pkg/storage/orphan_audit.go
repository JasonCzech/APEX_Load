package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage/schemacatalog"
)

// The orphan audit (data-model remediation WP4.4, with the WP4.12 checks for
// facts stored twice) counts child rows whose parent row is missing, for every
// reference the database does not enforce with a FOREIGN KEY. It must be clean
// for a reference before WP4.5 constrains it (ruling R12).
//
// The reference list is derived, never copied: schemacatalog.LogicalRefs plus
// every project_id/domain_id column (schemacatalog.HubColumns) that the live
// catalog shows without a foreign key, less the tables whose rows are retained
// on purpose after their project or run is deleted
// (retainedAfterProjectDeletionTables, retainedAfterTestDeletionTables).
// Polymorphic and non-reference *_id columns are not in either source, so they
// are never checked.
//
// Each check is a separate read (one READ ONLY transaction with a statement
// timeout on PostgreSQL), so on SQLite's single connection other work runs
// between checks. The count is an anti-join probed through the parent's
// primary key; where an index leads on the child column the count scans that
// index instead of the table. Samples are read only when the count is not 0.

// OrphanAuditor is the optional store extension behind the admin orphan-audit
// endpoints and the boot warning. Store fakes need not implement it.
type OrphanAuditor interface {
	AuditOrphans(ctx context.Context) (OrphanAuditReport, error)
	RepairOrphans(ctx context.Context, request OrphanRepairRequest) (OrphanRepairResult, error)
}

const (
	// OrphanAuditSampleSize caps the sample IDs reported per check.
	OrphanAuditSampleSize = 5
	// OrphanRepairDefaultBatch and OrphanRepairMaxBatch bound the rows one
	// repair call changes.
	OrphanRepairDefaultBatch = 200
	OrphanRepairMaxBatch     = 1000

	// orphanAuditDefaultBudget applies when the caller's context has no
	// deadline; orphanRepairDefaultBudget likewise for a repair.
	orphanAuditDefaultBudget  = 2 * time.Minute
	orphanRepairDefaultBudget = 30 * time.Second
	// orphanRepairCommitGrace is how long a commit may run past the
	// caller's deadline.
	orphanRepairCommitGrace = 5 * time.Second

	// orphanAuditStatementMarker starts every statement the audit and repair
	// issue, so statement observers (and the restart-budget test) can tell
	// them apart.
	orphanAuditStatementMarker = "/* apexload:orphan-audit */ "
)

// Check kinds.
const (
	OrphanCheckKindOrphan        = "orphan"
	OrphanCheckKindDuplicateFact = "duplicate_fact"
)

// Where an orphan check's reference comes from.
const (
	OrphanSourceLogicalRef = "logical_ref"
	OrphanSourceHubColumn  = "hub_column"
)

// How a check treats a blank reference value.
const (
	// OrphanBlanksEmptyOrNullIsNone: NULL and '' both mean "no reference" and
	// are never orphans. Applies to nullable text columns and to NOT NULL
	// columns whose declared default is '' (the column's sentinel).
	OrphanBlanksEmptyOrNullIsNone = "empty_or_null_is_no_reference"
	// OrphanBlanksNullIsNone: NULL means "no reference" (non-text columns).
	OrphanBlanksNullIsNone = "null_is_no_reference"
	// OrphanBlanksRequired: the column is NOT NULL with no '' default, so
	// every value must name a parent; '' names none and counts as an orphan
	// (a foreign key would reject it too).
	OrphanBlanksRequired = "required"
	// OrphanBlanksDefaultProject: a project_id hub column. NULL and '' are the
	// legacy spellings of the default project (as readers resolve them), so
	// they are checked as the default project and never count as orphans.
	OrphanBlanksDefaultProject = "empty_or_null_is_default_project"
)

var (
	// ErrOrphanReferenceUnknown means the name is not a reference the audit
	// checks (unknown, retained on purpose, or already a foreign key).
	ErrOrphanReferenceUnknown = errors.New("unknown orphan reference")
	// ErrOrphanRepairRefused means the reference's policy does not allow a
	// repair.
	ErrOrphanRepairRefused = errors.New("orphan repair refused")
	// ErrOrphanRepairInvalid wraps a malformed repair request.
	ErrOrphanRepairInvalid = errors.New("invalid orphan repair request")
	// ErrOrphanRepairTimeout means a statement ran past the repair's
	// deadline (or PostgreSQL's statement timeout) and the repair rolled back.
	ErrOrphanRepairTimeout = errors.New("orphan repair timed out")
	// ErrOrphanRepairOutcomeUnknown means the commit itself failed: the
	// changes (and their audit event) may or may not have been stored.
	ErrOrphanRepairOutcomeUnknown = errors.New("orphan repair outcome unknown")
)

// OrphanAuditReport is one run of every check.
type OrphanAuditReport struct {
	Backend    string    `json:"backend"`
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	// Complete is false when a check failed or the time budget ran out
	// before every check ran; those checks carry an error.
	Complete bool `json:"complete"`
	// Findings counts the checks that found at least one row.
	Findings int           `json:"findings"`
	Checks   []OrphanCheck `json:"checks"`
	// Skipped lists the unconstrained references the audit does not check,
	// with the reason.
	Skipped []OrphanSkippedReference `json:"skipped"`
}

// OrphanCheck is the result of one check.
type OrphanCheck struct {
	// Name is "table.column" for an orphan check (the name a repair takes)
	// and "fact:..." for a duplicate-fact check.
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Table       string `json:"table"`
	Column      string `json:"column"`
	Description string `json:"description,omitempty"`
	// Parent and ParentColumn name the referenced key (orphan checks).
	Parent       string `json:"parent,omitempty"`
	ParentColumn string `json:"parent_column,omitempty"`
	Source       string `json:"source,omitempty"`
	Blanks       string `json:"blanks,omitempty"`
	// Scope, when set, limits the check to child rows matching it; the
	// other rows are expected to dangle (ScopeReason).
	Scope       string `json:"scope,omitempty"`
	ScopeReason string `json:"scope_reason,omitempty"`
	// Count is the number of offending rows; SampleIDs holds up to
	// OrphanAuditSampleSize of their primary keys (composite keys joined
	// with "/").
	Count     int64    `json:"count"`
	SampleIDs []string `json:"sample_ids"`
	// Repair is the policy the repair action applies; RepairReason says why.
	Repair       OrphanRepairAction `json:"repair"`
	RepairReason string             `json:"repair_reason"`
	Error        string             `json:"error,omitempty"`
}

// OrphanSkippedReference is an unconstrained reference the audit leaves out.
type OrphanSkippedReference struct {
	Reference string `json:"reference"`
	Parent    string `json:"parent"`
	Reason    string `json:"reason"`
}

// OrphanRepairRequest asks to repair one named reference.
type OrphanRepairRequest struct {
	// Reference is "table.column", as OrphanCheck.Name reports it.
	Reference string
	// DryRun reports what the repair would change and changes nothing.
	DryRun bool
	// BatchSize bounds the rows this call changes; 0 means
	// OrphanRepairDefaultBatch.
	BatchSize int
	// Audit, when set, is written in the repair's own transaction once rows
	// were changed (never on a dry run). Details are filled in here.
	Audit *AuditEvent
}

// OrphanRepairResult is the outcome of one repair call.
type OrphanRepairResult struct {
	Reference string             `json:"reference"`
	Action    OrphanRepairAction `json:"action"`
	Reason    string             `json:"reason"`
	DryRun    bool               `json:"dry_run"`
	BatchSize int                `json:"batch_size"`
	// Matched counts the orphaned rows before this call.
	Matched int64 `json:"matched"`
	// SelectedIDs are the rows this call changed, or would change on a dry
	// run (at most BatchSize).
	SelectedIDs []string `json:"selected_ids"`
	// Affected counts the rows changed (0 on a dry run).
	Affected int64 `json:"affected"`
	// CascadedRows counts the logical children deleted with them.
	CascadedRows int64 `json:"cascaded_rows,omitempty"`
	// Remaining counts the orphaned rows left after this call; repeat the
	// call while it is not 0.
	Remaining    int64  `json:"remaining"`
	AuditEventID string `json:"audit_event_id,omitempty"`
}

// orphanReference is one checked reference, resolved against the catalog.
type orphanReference struct {
	table, column     string
	parent, parentKey string
	source            string
	blanks            string
	// nullable and emptySentinel say how "clear" writes "no reference".
	nullable      bool
	emptySentinel bool
	// key is the child table's primary key, used for samples and repair.
	key []string
	// hasUpdatedAt marks a timestamp updated_at column a clear also sets;
	// hasRevision an integer revision column (compare-and-swap token) a clear
	// also advances, so an editor holding the old revision cannot write the
	// dangling pointer back.
	hasUpdatedAt bool
	hasRevision  bool
	policy       orphanRepairPolicy
}

func (r orphanReference) name() string { return r.table + "." + r.column }

var orphanIdentifierPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// orphanAuditReferences derives the checked references from schemacatalog and
// the live catalog. It is a pure function of its input.
func orphanAuditReferences(catalog *SchemaCatalog) ([]orphanReference, []OrphanSkippedReference) {
	type candidate struct {
		ref    schemacatalog.ColumnRef
		parent string
		source string
	}
	var candidates []candidate
	for ref, parent := range schemacatalog.LogicalRefs {
		candidates = append(candidates, candidate{ref, parent, OrphanSourceLogicalRef})
	}
	for _, name := range catalog.TableNames() {
		table := catalog.Table(name)
		for column, parent := range schemacatalog.HubColumns {
			ref := schemacatalog.ColumnRef{Table: name, Column: column}
			if name == parent || table.Column(column) == nil || catalogHasColumnForeignKey(table, column) {
				continue
			}
			if _, logical := schemacatalog.LogicalRefs[ref]; logical {
				continue
			}
			candidates = append(candidates, candidate{ref, parent, OrphanSourceHubColumn})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].ref.Table != candidates[j].ref.Table {
			return candidates[i].ref.Table < candidates[j].ref.Table
		}
		return candidates[i].ref.Column < candidates[j].ref.Column
	})

	var references []orphanReference
	var skipped []OrphanSkippedReference
	skip := func(c candidate, reason string) {
		skipped = append(skipped, OrphanSkippedReference{Reference: c.ref.Table + "." + c.ref.Column, Parent: c.parent, Reason: reason})
	}
	for _, c := range candidates {
		if reason := orphanReferenceRetainedReason(c.ref.Table, c.parent); reason != "" {
			skip(c, reason)
			continue
		}
		table := catalog.Table(c.ref.Table)
		column := table.Column(c.ref.Column)
		parent := catalog.Table(c.parent)
		switch {
		case table == nil || column == nil:
			skip(c, "the column is not in this database")
			continue
		case catalogHasColumnForeignKey(table, c.ref.Column):
			skip(c, "a foreign key enforces it")
			continue
		case parent == nil || len(parent.PrimaryKey) != 1:
			skip(c, "the parent table has no single-column primary key")
			continue
		}
		identifiers := append([]string{c.ref.Table, c.ref.Column, c.parent, parent.PrimaryKey[0]}, table.PrimaryKey...)
		valid := true
		for _, identifier := range identifiers {
			valid = valid && orphanIdentifierPattern.MatchString(identifier)
		}
		if !valid {
			skip(c, "an identifier is not a plain lower-case name")
			continue
		}
		reference := orphanReference{
			table: c.ref.Table, column: c.ref.Column,
			parent: c.parent, parentKey: parent.PrimaryKey[0],
			source: c.source,
			key:    append([]string(nil), table.PrimaryKey...),
		}
		textual := catalogColumnIsText(column.Type)
		// SQLite reports a TEXT PRIMARY KEY column as nullable; PostgreSQL
		// never does. Treat key columns as NOT NULL on both.
		reference.nullable = column.Nullable && column.PrimaryKeyPosition == 0
		reference.emptySentinel = textual && column.HasDefault && strings.HasPrefix(strings.TrimSpace(column.Default), "''")
		switch {
		case c.source == OrphanSourceHubColumn && c.parent == "projects":
			reference.blanks = OrphanBlanksDefaultProject
		case textual && (reference.nullable || reference.emptySentinel):
			reference.blanks = OrphanBlanksEmptyOrNullIsNone
		case reference.nullable:
			reference.blanks = OrphanBlanksNullIsNone
		default:
			reference.blanks = OrphanBlanksRequired
		}
		if updatedAt := table.Column("updated_at"); updatedAt != nil && catalogColumnIsTimestamp(updatedAt.Type) {
			reference.hasUpdatedAt = true
		}
		if revision := table.Column("revision"); revision != nil && revision.PrimaryKeyPosition == 0 && strings.Contains(strings.ToUpper(revision.Type), "INT") {
			reference.hasRevision = true
		}
		if policy, ok := orphanRepairPolicies[c.ref]; ok {
			reference.policy = policy
		} else {
			reference.policy = orphanReportOnly("no repair policy is recorded for this reference")
		}
		references = append(references, reference)
	}
	return references, skipped
}

func catalogHasColumnForeignKey(table *CatalogTable, column string) bool {
	for _, foreignKey := range table.ForeignKeys {
		if len(foreignKey.Columns) == 1 && foreignKey.Columns[0] == column {
			return true
		}
	}
	return false
}

func catalogColumnIsText(columnType string) bool {
	upper := strings.ToUpper(columnType)
	return strings.Contains(upper, "TEXT") || strings.Contains(upper, "CHAR") || strings.Contains(upper, "CLOB")
}

func catalogColumnIsTimestamp(columnType string) bool {
	upper := strings.ToUpper(columnType)
	return strings.Contains(upper, "DATE") || strings.Contains(upper, "TIME")
}

// orphanPredicate selects the child rows whose reference names no parent row,
// with its arguments. The child table is referenced by name (no alias), so
// the same text works in SELECT, UPDATE and DELETE.
func (r orphanReference) orphanPredicate() (string, []any) {
	column := r.table + "." + r.column
	var parts []string
	var args []any
	if r.policy.scope != "" {
		parts = append(parts, "("+r.policy.scope+")")
	}
	probe := column
	switch r.blanks {
	case OrphanBlanksDefaultProject:
		probe = "COALESCE(NULLIF(" + column + ", ''), ?)"
		args = append(args, DefaultProjectID)
	case OrphanBlanksEmptyOrNullIsNone:
		parts = append(parts, column+" IS NOT NULL", column+" <> ''")
	default:
		parts = append(parts, column+" IS NOT NULL")
	}
	parts = append(parts, "NOT EXISTS (SELECT 1 FROM "+r.parent+" parent_row WHERE parent_row."+r.parentKey+" = "+probe+")")
	return strings.Join(parts, " AND "), args
}

func (r orphanReference) countQuery() (string, []any) {
	predicate, args := r.orphanPredicate()
	return orphanAuditStatementMarker + "SELECT COUNT(*) FROM " + r.table + " WHERE " + predicate, args
}

// orphanKeyText renders a primary key as one text value, joining composite
// keys with "/".
func orphanKeyText(table string, key []string) string {
	parts := make([]string, len(key))
	for i, column := range key {
		parts[i] = "COALESCE(CAST(" + table + "." + column + " AS TEXT), '')"
	}
	return strings.Join(parts, " || '/' || ")
}

func orphanQualified(table string, columns []string) []string {
	qualified := make([]string, len(columns))
	for i, column := range columns {
		qualified[i] = table + "." + column
	}
	return qualified
}

// orphanAuditCheck is one check ready to run: count statement, sample
// statement and the result skeleton.
type orphanAuditCheck struct {
	result OrphanCheck
	count  string
	sample string
	args   []any
}

func (r orphanReference) auditCheck() orphanAuditCheck {
	count, args := r.countQuery()
	predicate, _ := r.orphanPredicate()
	check := orphanAuditCheck{
		result: OrphanCheck{
			Name: r.name(), Kind: OrphanCheckKindOrphan, Table: r.table, Column: r.column,
			Parent: r.parent, ParentColumn: r.parentKey, Source: r.source, Blanks: r.blanks,
			Scope: r.policy.scope, ScopeReason: r.policy.scopeReason,
			Repair: r.policy.action, RepairReason: r.policy.reason,
		},
		count: count,
		args:  args,
	}
	sampleText, order := r.table+"."+r.column, r.table+"."+r.column
	if len(r.key) > 0 {
		sampleText = orphanKeyText(r.table, r.key)
		order = strings.Join(orphanQualified(r.table, r.key), ", ")
	}
	check.sample = fmt.Sprintf("%sSELECT %s FROM %s WHERE %s ORDER BY %s LIMIT %d",
		orphanAuditStatementMarker, sampleText, r.table, predicate, order, OrphanAuditSampleSize)
	return check
}

// orphanDuplicateFactChecks are the WP4.12 checks: facts stored on two rows
// that must agree. They are report-only.
func orphanDuplicateFactChecks() []orphanAuditCheck {
	reason := "report only: decide which copy is right before changing either"
	fact := func(name, table, column, description, from, sampleKey string, args ...any) orphanAuditCheck {
		return orphanAuditCheck{
			result: OrphanCheck{
				Name: "fact:" + name, Kind: OrphanCheckKindDuplicateFact, Table: table, Column: column,
				Description: description, Repair: OrphanRepairReportOnly, RepairReason: reason,
			},
			count: orphanAuditStatementMarker + "SELECT COUNT(*) FROM " + from,
			sample: fmt.Sprintf("%sSELECT %s FROM %s ORDER BY %s LIMIT %d",
				orphanAuditStatementMarker, sampleKey, from, sampleKey, OrphanAuditSampleSize),
			args: args,
		}
	}
	return []orphanAuditCheck{
		// A blank project_id is the legacy spelling of the default project, so
		// both sides are compared as readers resolve them; a difference only in
		// how the default project is spelled is WP4.1's normalisation, not a
		// disagreement.
		fact("releases.project_id", "releases", "project_id",
			"releases.project_id differs from the project of the release's application",
			`releases JOIN applications application_row ON application_row.id = releases.application_id
				WHERE COALESCE(NULLIF(releases.project_id, ''), ?) <> COALESCE(NULLIF(application_row.project_id, ''), ?)`,
			"releases.id", DefaultProjectID, DefaultProjectID),
		// Missing reservations and missing runs are the orphan checks of
		// tests.timeslot_id and capacity_reservations.bound_test_id; these two
		// see only pairs whose rows both exist.
		fact("tests.timeslot_id", "tests", "timeslot_id",
			"tests.timeslot_id names a reservation whose bound_test_id is not this run",
			`tests JOIN capacity_reservations reservation_row ON reservation_row.id = tests.timeslot_id
				WHERE tests.timeslot_id <> '' AND (reservation_row.bound_test_id IS NULL OR reservation_row.bound_test_id <> tests.id)`,
			"tests.id"),
		fact("capacity_reservations.bound_test_id", "capacity_reservations", "bound_test_id",
			"capacity_reservations.bound_test_id names a run whose timeslot_id is not this reservation",
			`capacity_reservations JOIN tests test_row ON test_row.id = capacity_reservations.bound_test_id
				WHERE capacity_reservations.bound_test_id <> '' AND (test_row.timeslot_id IS NULL OR test_row.timeslot_id <> capacity_reservations.id)`,
			"capacity_reservations.id"),
		fact("shared_data_pools.row_count", "shared_data_pools", "row_count",
			"shared_data_pools.row_count differs from the number of rows in the pool",
			`shared_data_pools WHERE shared_data_pools.row_count <> (
				SELECT COUNT(*) FROM shared_data_pool_rows pool_row WHERE pool_row.pool_id = shared_data_pools.id)`,
			"shared_data_pools.id"),
		// Copies of a value the row's owner holds through a foreign key on
		// another column (WP4.4 round 2): the owner is authoritative, so these
		// rows are live and only the copy disagrees. A blank project_id is the
		// default project on both sides, as readers resolve it.
		fact("scenario_schedule_occurrences.scenario_id", "scenario_schedule_occurrences", "scenario_id",
			"scenario_schedule_occurrences.scenario_id differs from its schedule's scenario",
			`scenario_schedule_occurrences JOIN scenario_schedules schedule_row ON schedule_row.id = scenario_schedule_occurrences.schedule_id
				WHERE scenario_schedule_occurrences.scenario_id <> schedule_row.scenario_id`,
			"scenario_schedule_occurrences.id"),
		fact("scenario_schedule_occurrences.project_id", "scenario_schedule_occurrences", "project_id",
			"scenario_schedule_occurrences.project_id differs from its schedule's project",
			`scenario_schedule_occurrences JOIN scenario_schedules schedule_row ON schedule_row.id = scenario_schedule_occurrences.schedule_id
				WHERE COALESCE(NULLIF(scenario_schedule_occurrences.project_id, ''), ?) <> COALESCE(NULLIF(schedule_row.project_id, ''), ?)`,
			"scenario_schedule_occurrences.id", DefaultProjectID, DefaultProjectID),
		// Every script of a scenario is in the scenario's project
		// (scenarios.project_id, WP4.2); supported writes refuse a group
		// row that breaks it, so one here was written by hand.
		fact("scenario_scripts.script_id", "scenario_scripts", "script_id",
			"scenario_scripts.script_id names a script of another project than its scenario's",
			`scenario_scripts JOIN scenarios scenario_row ON scenario_row.id = scenario_scripts.scenario_id
				JOIN scripts script_row ON script_row.id = scenario_scripts.script_id
				WHERE COALESCE(NULLIF(script_row.project_id, ''), ?) <> scenario_row.project_id`,
			"scenario_scripts.scenario_id", DefaultProjectID),
		fact("execution_plan_schedule_occurrences.plan_id", "execution_plan_schedule_occurrences", "plan_id",
			"execution_plan_schedule_occurrences.plan_id differs from its schedule's plan",
			`execution_plan_schedule_occurrences JOIN execution_plan_schedules schedule_row ON schedule_row.id = execution_plan_schedule_occurrences.schedule_id
				WHERE execution_plan_schedule_occurrences.plan_id <> schedule_row.plan_id`,
			"execution_plan_schedule_occurrences.id"),
		fact("execution_plan_schedule_occurrences.project_id", "execution_plan_schedule_occurrences", "project_id",
			"execution_plan_schedule_occurrences.project_id differs from its schedule's project",
			`execution_plan_schedule_occurrences JOIN execution_plan_schedules schedule_row ON schedule_row.id = execution_plan_schedule_occurrences.schedule_id
				WHERE COALESCE(NULLIF(execution_plan_schedule_occurrences.project_id, ''), ?) <> COALESCE(NULLIF(schedule_row.project_id, ''), ?)`,
			"execution_plan_schedule_occurrences.id", DefaultProjectID, DefaultProjectID),
		// Project delete removes live tables by their own project_id but runs
		// by the run's, so a disagreement outlives one or the other.
		fact("live_tables.project_id", "live_tables", "project_id",
			"live_tables.project_id differs from its run's project",
			`live_tables JOIN tests test_row ON test_row.id = live_tables.test_id
				WHERE COALESCE(NULLIF(live_tables.project_id, ''), ?) <> COALESCE(NULLIF(test_row.project_id, ''), ?)`,
			"live_tables.id", DefaultProjectID, DefaultProjectID),
		fact("grafana_dashboard_snapshots.project_id", "grafana_dashboard_snapshots", "project_id",
			"grafana_dashboard_snapshots.project_id differs from its run's project",
			`grafana_dashboard_snapshots JOIN tests test_row ON test_row.id = grafana_dashboard_snapshots.test_id
				WHERE COALESCE(NULLIF(grafana_dashboard_snapshots.project_id, ''), ?) <> COALESCE(NULLIF(test_row.project_id, ''), ?)`,
			"grafana_dashboard_snapshots.test_id", DefaultProjectID, DefaultProjectID),
	}
}

// AuditOrphans runs every check. A check that fails is reported with its
// error and the others still run; when the time budget runs out, the checks
// not yet run are reported as not run. Only a failure to read the catalog
// fails the call.
func (s *sqlStore) AuditOrphans(ctx context.Context) (OrphanAuditReport, error) {
	if s == nil || s.db == nil {
		return OrphanAuditReport{}, fmt.Errorf("orphan audit: store is not open")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, orphanAuditDefaultBudget)
		defer cancel()
	}
	started := time.Now()
	report := OrphanAuditReport{Backend: string(s.db.dialect), StartedAt: started.UTC(), Complete: true}
	catalog, err := s.LoadSchemaCatalog(ctx)
	if err != nil {
		return report, fmt.Errorf("orphan audit: %w", err)
	}
	references, skipped := orphanAuditReferences(catalog)
	report.Skipped = skipped
	checks := make([]orphanAuditCheck, 0, len(references)+4)
	for _, reference := range references {
		checks = append(checks, reference.auditCheck())
	}
	checks = append(checks, orphanDuplicateFactChecks()...)
	for _, check := range checks {
		result := check.result
		result.SampleIDs = []string{}
		if ctx.Err() != nil {
			result.Error = "not run: the audit's time budget ran out"
			report.Complete = false
		} else if err := s.runOrphanAuditCheck(ctx, check, &result); err != nil {
			result.Error = browseError(ctx, err).Error()
			report.Complete = false
		}
		if result.Count > 0 {
			report.Findings++
		}
		report.Checks = append(report.Checks, result)
	}
	report.DurationMS = time.Since(started).Milliseconds()
	return report, nil
}

func (s *sqlStore) runOrphanAuditCheck(ctx context.Context, check orphanAuditCheck, result *OrphanCheck) error {
	if err := s.browseScan(ctx, check.count, check.args, func(rows *sql.Rows) error {
		return rows.Scan(&result.Count)
	}); err != nil {
		return err
	}
	if result.Count == 0 {
		return nil
	}
	return s.browseScan(ctx, check.sample, check.args, func(rows *sql.Rows) error {
		var id sql.NullString
		if err := rows.Scan(&id); err != nil {
			return err
		}
		result.SampleIDs = append(result.SampleIDs, id.String)
		return nil
	})
}

// RepairOrphans applies the recorded policy of one reference to at most one
// batch of its orphaned rows, in one transaction that also writes the audit
// event. A dry run reads the same rows and changes nothing. A reference with
// no delete or clear policy is refused.
func (s *sqlStore) RepairOrphans(ctx context.Context, request OrphanRepairRequest) (OrphanRepairResult, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, orphanRepairDefaultBudget)
		defer cancel()
	}
	result, err := s.repairOrphans(ctx, request)
	return result, classifyOrphanRepairError(ctx, err)
}

// classifyOrphanRepairError keeps a failed commit's unknown outcome as it is,
// and reports a stopped statement, whether the context ran out or
// PostgreSQL's statement_timeout fired first (57014), as the timeout: the
// transaction then never committed.
func classifyOrphanRepairError(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrOrphanRepairOutcomeUnknown):
		return err
	case errors.Is(browseError(ctx, err), ErrBrowseTimeout):
		return fmt.Errorf("%w: %w", ErrOrphanRepairTimeout, err)
	}
	return err
}

func (s *sqlStore) repairOrphans(ctx context.Context, request OrphanRepairRequest) (OrphanRepairResult, error) {
	if s == nil || s.db == nil {
		return OrphanRepairResult{}, fmt.Errorf("orphan repair: store is not open")
	}
	name := strings.TrimSpace(request.Reference)
	result := OrphanRepairResult{Reference: name, DryRun: request.DryRun, BatchSize: request.BatchSize, SelectedIDs: []string{}}
	if result.BatchSize == 0 {
		result.BatchSize = OrphanRepairDefaultBatch
	}
	if result.BatchSize < 1 || result.BatchSize > OrphanRepairMaxBatch {
		return result, fmt.Errorf("%w: batch_size must be between 1 and %d", ErrOrphanRepairInvalid, OrphanRepairMaxBatch)
	}
	// RepairOrphans has set the deadline.
	catalog, err := s.LoadSchemaCatalog(ctx)
	if err != nil {
		return result, fmt.Errorf("orphan repair: %w", err)
	}
	references, _ := orphanAuditReferences(catalog)
	var reference *orphanReference
	for i := range references {
		if references[i].name() == name {
			reference = &references[i]
			break
		}
	}
	if reference == nil {
		return result, fmt.Errorf("%w: %q is not a reference the orphan audit checks", ErrOrphanReferenceUnknown, name)
	}
	result.Action, result.Reason = reference.policy.action, reference.policy.reason
	switch {
	case reference.policy.action != OrphanRepairDelete && reference.policy.action != OrphanRepairClear:
		return result, fmt.Errorf("%w: %s is report only: %s", ErrOrphanRepairRefused, name, reference.policy.reason)
	case len(reference.key) == 0:
		return result, fmt.Errorf("%w: %s has no primary key to repair rows by", ErrOrphanRepairRefused, reference.table)
	case reference.policy.action == OrphanRepairDelete && strings.TrimSpace(reference.policy.parentlessImpossible) == "":
		return result, fmt.Errorf("%w: %s has no recorded reason why its rows cannot be legitimately parentless", ErrOrphanRepairRefused, name)
	case len(reference.policy.cascade) > 0 && len(reference.key) != 1:
		return result, fmt.Errorf("%w: %s cascades to logical children but has a composite key", ErrOrphanRepairRefused, name)
	case reference.policy.action == OrphanRepairClear && !reference.nullable && !reference.emptySentinel:
		return result, fmt.Errorf("%w: %s is NOT NULL without a '' default, so it cannot be cleared", ErrOrphanRepairRefused, name)
	}

	// Budget: PostgreSQL stops a statement at 90% of what is left and the
	// statements' own context at 95%, so a slow repair ends as a clean
	// statement timeout (a rollback) rather than a client cancel racing it.
	// The transaction is begun under a context that outlives the caller's
	// deadline by orphanRepairCommitGrace, so the deadline can never cut a
	// commit short; a commit that still fails has an unknown outcome.
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	serverTimeout := remaining * 9 / 10
	if serverTimeout < time.Millisecond {
		return result, context.DeadlineExceeded
	}
	txCtx, cancelTx := context.WithTimeout(context.WithoutCancel(ctx), remaining+orphanRepairCommitGrace)
	defer cancelTx()
	statementCtx, cancelStatements := context.WithTimeout(ctx, remaining*19/20)
	defer cancelStatements()
	tx, err := s.db.BeginTx(txCtx, nil)
	if err != nil {
		return result, fmt.Errorf("orphan repair: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx = statementCtx
	if s.db.dialect == storeDialectPostgres {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", serverTimeout.Milliseconds())); err != nil {
			return result, err
		}
	}
	countQuery, predicateArgs := reference.countQuery()
	predicate, _ := reference.orphanPredicate()
	if err := tx.QueryRowContext(ctx, countQuery, predicateArgs...).Scan(&result.Matched); err != nil {
		return result, fmt.Errorf("orphan repair: count: %w", err)
	}
	if prerequisite := reference.policy.prerequisite; prerequisite != nil {
		var blocked int64
		if err := tx.QueryRowContext(ctx, countQuery+" AND ("+prerequisite.condition+")", predicateArgs...).Scan(&blocked); err != nil {
			return result, fmt.Errorf("orphan repair: prerequisite: %w", err)
		}
		if blocked > 0 {
			return result, fmt.Errorf("%w: %d orphaned %s rows would be restored from %s.%s at the next start; repair %s.%s first",
				ErrOrphanRepairRefused, blocked, name, prerequisite.reference.Table, prerequisite.reference.Column,
				prerequisite.reference.Table, prerequisite.reference.Column)
		}
	}
	selectKeys := fmt.Sprintf("%sSELECT %s FROM %s WHERE %s ORDER BY %s LIMIT %d",
		orphanAuditStatementMarker, strings.Join(orphanQualified(reference.table, reference.key), ", "),
		reference.table, predicate, strings.Join(orphanQualified(reference.table, reference.key), ", "), result.BatchSize)
	if s.db.dialect == storeDialectPostgres {
		selectKeys += " FOR UPDATE"
	}
	keys, err := orphanRepairKeys(ctx, tx, selectKeys, predicateArgs, len(reference.key))
	if err != nil {
		return result, fmt.Errorf("orphan repair: select rows: %w", err)
	}
	for _, key := range keys {
		result.SelectedIDs = append(result.SelectedIDs, orphanKeyString(key))
	}
	if request.DryRun {
		result.Remaining = result.Matched
		return result, nil
	}

	keyMatch := strings.Join(orphanQualified(reference.table, reference.key), " = ? AND ") + " = ?"
	var statement string
	var leading []any
	if reference.policy.action == OrphanRepairDelete {
		statement = orphanAuditStatementMarker + "DELETE FROM " + reference.table + " WHERE " + keyMatch + " AND " + predicate
	} else {
		cleared := "NULL"
		if !reference.nullable {
			cleared = "''"
		}
		set := reference.column + " = " + cleared
		if reference.hasUpdatedAt {
			set += ", updated_at = ?"
			leading = append(leading, time.Now().UTC())
		}
		if reference.hasRevision {
			set += ", revision = COALESCE(revision, 1) + 1"
		}
		statement = orphanAuditStatementMarker + "UPDATE " + reference.table + " SET " + set + " WHERE " + keyMatch + " AND " + predicate
	}
	for _, key := range keys {
		args := append(append(append([]any(nil), leading...), key...), predicateArgs...)
		changed, err := tx.ExecContext(ctx, statement, args...)
		if err != nil {
			return result, fmt.Errorf("orphan repair: %s %s: %w", reference.policy.action, orphanKeyString(key), err)
		}
		affected, err := changed.RowsAffected()
		if err != nil {
			return result, err
		}
		result.Affected += affected
		// Logical children go with the deleted row, as the hand-written
		// delete of the parent removes them; only when the row was deleted.
		if affected == 0 || reference.policy.action != OrphanRepairDelete {
			continue
		}
		for _, child := range reference.policy.cascade {
			removed, err := tx.ExecContext(ctx, orphanAuditStatementMarker+"DELETE FROM "+child.Table+" WHERE "+child.Table+"."+child.Column+" = ?", key[0])
			if err != nil {
				return result, fmt.Errorf("orphan repair: delete %s.%s of %s: %w", child.Table, child.Column, orphanKeyString(key), err)
			}
			count, err := removed.RowsAffected()
			if err != nil {
				return result, err
			}
			result.CascadedRows += count
		}
	}
	if err := tx.QueryRowContext(ctx, countQuery, predicateArgs...).Scan(&result.Remaining); err != nil {
		return result, fmt.Errorf("orphan repair: recount: %w", err)
	}
	if request.Audit != nil && result.Affected > 0 {
		event := *request.Audit
		if event.CreatedAt.IsZero() {
			event.CreatedAt = time.Now().UTC()
		}
		if event.ResourceType == "" {
			event.ResourceType = "database_reference"
		}
		if event.ResourceID == "" {
			event.ResourceID = name
		}
		if event.Status == "" {
			event.Status = "success"
		}
		details := map[string]any{}
		for key, value := range event.Details {
			details[key] = value
		}
		details["reference"] = name
		details["parent"] = reference.parent + "." + reference.parentKey
		details["action"] = string(reference.policy.action)
		details["policy_reason"] = reference.policy.reason
		details["batch_size"] = result.BatchSize
		details["matched"] = result.Matched
		details["affected"] = result.Affected
		if len(reference.policy.cascade) > 0 {
			details["cascaded_rows"] = result.CascadedRows
		}
		details["remaining"] = result.Remaining
		details["row_ids"] = result.SelectedIDs
		event.Details = details
		query, args, err := auditEventInsert(&event)
		if err != nil {
			return result, err
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return result, fmt.Errorf("orphan repair: audit event: %w", err)
		}
		result.AuditEventID = event.ID
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("%w: orphan repair: commit: %w", ErrOrphanRepairOutcomeUnknown, err)
	}
	return result, nil
}

func orphanRepairKeys(ctx context.Context, tx *storeTx, query string, args []any, width int) ([][]any, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys [][]any
	for rows.Next() {
		values := make([]any, width)
		pointers := make([]any, width)
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		for i, value := range values {
			if raw, ok := value.([]byte); ok {
				values[i] = string(raw)
			}
		}
		keys = append(keys, values)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return keys, rows.Close()
}

func orphanKeyString(key []any) string {
	parts := make([]string, len(key))
	for i, value := range key {
		if value != nil {
			parts[i] = fmt.Sprint(value)
		}
	}
	return strings.Join(parts, "/")
}
