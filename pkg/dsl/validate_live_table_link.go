package dsl

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// liveTableSourceNamePattern matches the controller's live table alias rule,
// so every declared name can become a run binding.
var liveTableSourceNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)

const (
	maxLiveTableLinkIDBytes      = 128
	maxLiveTableLinkColumns      = 128
	maxLiveTableLinkColumnBytes  = 128
	liveTableSeedPolicyEmpty     = "empty"
	liveTableSeedPolicyOriginal  = "original_seed"
	liveTableDefaultSeedPolicy   = "current_at_start"
	liveTableProjectOptionFields = "selection, empty_policy, wait_ms and operation_timeout_ms"
)

var (
	liveTableScopeOptions       = []string{"run", LiveTableScopeProject}
	liveTableSelectionOptions   = []string{"manual", "next", "pop", "lease"}
	liveTableProfileOptions     = []string{"native_queue", "vts_columns"}
	liveTableSeedPolicyOptions  = []string{liveTableDefaultSeedPolicy, liveTableSeedPolicyEmpty}
	liveTableDurabilityOptions  = []string{"memory", "durable"}
	liveTableEndModeOptions     = []string{"discard", "save_as_new", "write_back"}
	liveTableEmptyPolicyOptions = []string{"error", "skip", "wait"}
)

// validateLiveTableLinkIssues checks the shape of a live_table declaration.
// A declaration holds no data: the controller provisions the table when a run
// starts, so every content and parsing field is refused. Numeric ranges and
// cross-field option rules belong to the controller's binding validation,
// which converts the declaration into a run binding. An empty pool_id with a
// pool_name (or an empty project_table_id with a project_table_name) is a
// link waiting to be chosen again; it saves but cannot run.
func validateLiveTableLinkIssues(label, name string, source DataSource) []string {
	prefix := fmt.Sprintf("%s %q: ", label, name)
	issues := make([]string, 0)
	add := func(format string, args ...any) {
		issues = append(issues, prefix+fmt.Sprintf(format, args...))
	}
	if source.Type != DataSourceTypeLiveTable {
		add("type must be written %q", DataSourceTypeLiveTable)
	}
	if name != "" && !liveTableSourceNamePattern.MatchString(name) {
		add("a live_table source name must start with a letter or underscore, then letters, digits, underscores or hyphens, at most 64 characters")
	}
	if source.Strategy != "" {
		add("a live_table source cannot set strategy; use live_table.selection")
	}
	if held := liveTableHeldFields(source); len(held) > 0 {
		add("a live_table source holds no data of its own and cannot set %s", strings.Join(held, ", "))
	}
	link := source.LiveTable
	if link == nil {
		add("a live_table source needs a live_table object")
		return issues
	}
	enum := func(field, value string, allowed []string) {
		if value = strings.TrimSpace(value); value != "" && !isAllowedValue(value, allowed...) {
			add("live_table.%s must be one of %s", field, strings.Join(allowed, ", "))
		}
	}
	scope := strings.TrimSpace(link.Scope)
	if scope != "" && !isAllowedValue(scope, liveTableScopeOptions...) {
		add("live_table.scope must be run or project")
	}
	if selection := strings.TrimSpace(link.Selection); selection != "" && !isAllowedValue(selection, liveTableSelectionOptions...) {
		add("live_table.selection must be manual, next, pop, or lease")
	}
	seedPolicy := strings.TrimSpace(link.SeedPolicy)
	if seedPolicy == liveTableSeedPolicyOriginal {
		add("live_table.seed_policy original_seed names a run and cannot be declared in a script; override the data name for the run instead")
	} else {
		enum("seed_policy", seedPolicy, liveTableSeedPolicyOptions)
	}
	enum("profile", link.Profile, liveTableProfileOptions)
	enum("durability", link.Durability, liveTableDurabilityOptions)
	enum("end_mode", link.EndMode, liveTableEndModeOptions)
	enum("empty_policy", link.EmptyPolicy, liveTableEmptyPolicyOptions)

	tableID := strings.TrimSpace(link.ProjectTableID)
	tableName := strings.TrimSpace(link.ProjectTableName)
	poolID := strings.TrimSpace(source.PoolID)
	poolName := strings.TrimSpace(source.PoolName)
	if scope == LiveTableScopeProject {
		if extra := liveTableRunOnlyFields(*link); len(extra) > 0 {
			add("a project live table link only accepts %s", liveTableProjectOptionFields)
		}
		if poolID != "" || poolName != "" || len(source.Columns) > 0 {
			add("a project live table link cannot set pool_id, pool_name or columns")
		}
		if tableID == "" && tableName == "" {
			add("a project live table link needs project_table_id or project_table_name")
		}
		if link.ProjectTableID != tableID || len(tableID) > maxLiveTableLinkIDBytes || strings.IndexFunc(tableID, unicode.IsControl) >= 0 {
			add("project_table_id must be an unpadded id of at most %d bytes", maxLiveTableLinkIDBytes)
		}
		return issues
	}
	if tableID != "" || tableName != "" {
		add("project_table_id and project_table_name require live_table.scope project")
	}
	if seedPolicy == liveTableSeedPolicyEmpty {
		if poolID != "" || poolName != "" {
			add("an empty live table cannot set pool_id or pool_name")
		}
		if len(source.Columns) == 0 {
			add("an empty live table requires columns")
		}
	} else if seedPolicy != liveTableSeedPolicyOriginal && poolID == "" && poolName == "" {
		add("a live_table source seeded from a data pool needs pool_id or pool_name")
	}
	if poolID != source.PoolID || len(poolID) > maxDataPoolLinkIDBytes || strings.IndexFunc(poolID, unicode.IsControl) >= 0 {
		add("pool_id must be an unpadded id of at most %d bytes", maxDataPoolLinkIDBytes)
	}
	if !validLiveTableLinkColumns(source.Columns) {
		add("columns must be unique, nonempty names of at most %d bytes, at most %d of them", maxLiveTableLinkColumnBytes, maxLiveTableLinkColumns)
	}
	return issues
}

// liveTableHeldFields lists the content and parsing fields a declaration sets.
func liveTableHeldFields(source DataSource) []string {
	var held []string
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"inline_data", source.InlineData != ""},
		{"path", strings.TrimSpace(source.Path) != ""},
		{"storage_ref", strings.TrimSpace(source.StorageRef) != ""},
		{"staged_asset", strings.TrimSpace(source.StagedAsset) != ""},
		{"encoding", strings.TrimSpace(source.Encoding) != ""},
		{"file_name", strings.TrimSpace(source.FileName) != ""},
		{"content_type", strings.TrimSpace(source.ContentType) != ""},
		{"delimiter", strings.TrimSpace(source.Delimiter) != ""},
		{"first_row_header", source.FirstRowHeader},
		{"column_row_counts", len(source.ColumnRowCounts) > 0},
		{"fields", len(source.Fields) > 0},
	} {
		if field.set {
			held = append(held, field.name)
		}
	}
	return held
}

// liveTableRunOnlyFields lists the options a project live table link cannot
// set: its profile, schema and lifecycle come from the table definition.
func liveTableRunOnlyFields(link LiveTableLink) []string {
	var set []string
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"profile", strings.TrimSpace(link.Profile) != ""},
		{"seed_policy", strings.TrimSpace(link.SeedPolicy) != ""},
		{"durability", strings.TrimSpace(link.Durability) != ""},
		{"end_mode", strings.TrimSpace(link.EndMode) != ""},
		{"output_pool_name", strings.TrimSpace(link.OutputPoolName) != ""},
		{"lease_ttl_ms", link.LeaseTTLMS != 0},
		{"max_lease_lifetime_ms", link.MaxLeaseLifetimeMS != 0},
		{"max_delivery_attempts", link.MaxDeliveryAttempts != 0},
		{"max_rows", link.MaxRows != 0},
		{"max_bytes", link.MaxBytes != 0},
		{"max_result_bytes", link.MaxResultBytes != 0},
		{"retry_window_ms", link.RetryWindowMS != 0},
		{"max_receipts", link.MaxReceipts != 0},
	} {
		if field.set {
			set = append(set, field.name)
		}
	}
	return set
}

func validLiveTableLinkColumns(columns []string) bool {
	if len(columns) > maxLiveTableLinkColumns {
		return false
	}
	seen := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		trimmed := strings.TrimSpace(column)
		if trimmed == "" || trimmed != column || len(column) > maxLiveTableLinkColumnBytes || strings.ContainsAny(column, "\x00\r\n") {
			return false
		}
		if _, dup := seen[column]; dup {
			return false
		}
		seen[column] = struct{}{}
	}
	return true
}
