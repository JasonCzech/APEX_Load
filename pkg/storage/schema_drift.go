package storage

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// Revision-tracking checks of a database at the baseline. A start at the
// baseline issues no DDL, so revision tracking the baseline installed and
// something later removed or disabled stays broken; these checks find it on
// every start, alongside the golden-catalog comparison, and
// verifySchemaAgainstGolden reports both as SchemaStatus.drift
// (schema_repair.go). Repair mode re-creates what is missing.

// schemaTrackingDrift lists what is wrong with the revision tracking of a
// database at the baseline; empty when nothing is.
func (s *SQLiteStore) schemaTrackingDrift() ([]string, error) {
	var drift []string
	if s.db.dialect == storeDialectPostgres {
		found, err := s.postgresTrackingDrift()
		if err != nil {
			return nil, err
		}
		drift = append(drift, found...)
		// Both tables' insert_seq column, its default and its sequence, in
		// one statement (the start's statement budget is tested).
		tables := []insertSeqTable{auditEventsTable, objectActivityTable}
		var present, hasDefault, hasSequence [2]bool
		const column = `EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'insert_seq')`
		const columnDefault = `EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'insert_seq' AND column_default IS NOT NULL)`
		const sequence = `to_regclass(quote_ident(current_schema()) || '.' || ?) IS NOT NULL`
		if err := s.db.QueryRow(`SELECT `+column+`, `+columnDefault+`, `+sequence+`, `+column+`, `+columnDefault+`, `+sequence,
			string(tables[0]), string(tables[0]), tables[0].sequence(), string(tables[1]), string(tables[1]), tables[1].sequence()).
			Scan(&present[0], &hasDefault[0], &hasSequence[0], &present[1], &hasDefault[1], &hasSequence[1]); err != nil {
			return nil, err
		}
		for i, table := range tables {
			if !present[i] {
				drift = append(drift, fmt.Sprintf("column %s.insert_seq is missing: new rows have no insertion order", table))
				continue
			}
			if !hasDefault[i] {
				drift = append(drift, fmt.Sprintf("column %s.insert_seq has no default: new rows have no insertion order", table))
			}
			if !hasSequence[i] {
				drift = append(drift, fmt.Sprintf("sequence %s is missing: new %s rows have no insertion order", table.sequence(), table))
			}
		}
	} else {
		found, err := s.sqliteTrackingDrift()
		if err != nil {
			return nil, err
		}
		drift = append(drift, found...)
	}
	// Named indexes and triggers on another table than the baseline's (an
	// index of that name another application made, a trigger recreated on
	// the wrong table) or missing.
	placement, err := s.baselineObjectPlacement()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, entry := range drift {
		seen[entry] = true
	}
	for _, entry := range placement {
		// The trigger checks above already name a missing trigger.
		if strings.HasPrefix(entry, "trigger ") && strings.HasSuffix(entry, " is missing") {
			continue
		}
		if !seen[entry] {
			drift = append(drift, entry)
		}
	}
	for _, table := range []string{"scripts", "scenarios"} {
		var missing int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE content_revision IS NULL OR content_revision = ''`).Scan(&missing); err != nil {
			return nil, fmt.Errorf("count %s without a content revision: %w", table, err)
		}
		if missing > 0 {
			drift = append(drift, fmt.Sprintf("%d %s rows have no content revision", missing, table))
		}
	}
	return drift, nil
}

func (s *SQLiteStore) sqliteTrackingDrift() ([]string, error) {
	expected := map[string]string{} // name -> exact text, or "" when only presence matters
	for _, triggers := range sqliteRevisionTriggerSets() {
		for _, trigger := range triggers {
			expected[trigger.name] = ""
		}
	}
	for _, trigger := range sqliteScriptRevisionTriggers() {
		expected[trigger.name] = trigger.sql
	}
	for _, trigger := range sqliteScenarioRevisionTriggers() {
		expected[trigger.name] = trigger.sql
	}
	for _, routine := range migrationDeclaredRoutinesUpTo(storeDialectSQLite, currentSchemaRelease(storeDialectSQLite).Version) {
		if routine.kind == "trigger" {
			expected[routine.name] = routine.statement
		}
	}
	rows, err := s.db.Query(`SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'trigger'`)
	if err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	stored := map[string]string{}
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name, text string
		if err := rows.Scan(&name, &text); err != nil {
			return err
		}
		stored[name] = text
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	var drift []string
	for name, text := range expected {
		got, ok := stored[name]
		switch {
		case !ok:
			drift = append(drift, "trigger "+name+" is missing")
		case text != "" && got != text:
			drift = append(drift, "trigger "+name+" differs from the baseline")
		}
	}
	sort.Strings(drift)
	return drift, nil
}

// postgresExpectedTriggers maps each revision-tracking trigger the baseline
// installs to its table and function.
func postgresExpectedTriggers() map[string][2]string {
	expected := map[string][2]string{}
	for _, tracking := range postgresDeferredRevisionTrackings() {
		function := strings.TrimSuffix(tracking.function, "()")
		for _, table := range tracking.tables {
			expected[tracking.triggerName(table)] = [2]string{table, function}
		}
	}
	for _, trigger := range postgresScriptRevisionTriggers() {
		expected[trigger.name] = [2]string{trigger.table, trigger.function}
	}
	for _, trigger := range postgresScenarioRevisionTriggers() {
		expected[trigger.name] = [2]string{trigger.table, trigger.function}
	}
	return expected
}

// postgresExpectedTriggersUpTo maps baseline and migration-declared triggers
// up to maxVersion to their table and function.
func postgresExpectedTriggersUpTo(maxVersion int) map[string][2]string {
	expected := postgresExpectedTriggers()
	if hasRegisteredSchemaMigration(slotAwareOwnershipGuardsMigrationName, maxVersion) {
		expected[postgresTestsSlotGuardTriggerName] = [2]string{"tests", postgresTestsSlotGuardFunctionName}
		expected[postgresLeaseSlotGuardTriggerName] = [2]string{"scheduler_leases", postgresLeaseSlotGuardFunctionName}
		expected[postgresLeaseSlotAfterGuardTriggerName] = [2]string{"scheduler_leases", postgresLeaseSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(replaySessionLeasesExecutionSlotMigrationName, maxVersion) {
		expected[postgresReplaySessionSlotGuardTriggerName] = [2]string{"replay_session_leases", postgresReplaySessionSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(testsPlacementAndGrantMigrationName, maxVersion) {
		expected[postgresRunChangePlacementTriggerName] = [2]string{"tests", postgresRunChangePlacementFunctionName}
	}
	if hasRegisteredSchemaMigration(testQuotaReservationsMigrationName, maxVersion) {
		expected[postgresTestQuotaReservationsSlotGuardTriggerName] = [2]string{"test_quota_reservations", postgresTestQuotaReservationsSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(fleetPoolsAndTargetsExecutionSlotMigrationName, maxVersion) {
		expected[postgresFleetPoolsSlotGuardTriggerName] = [2]string{"fleet_pools", postgresFleetPoolsSlotGuardFunctionName}
		expected[postgresExecutionTargetsSlotGuardTriggerName] = [2]string{"execution_targets", postgresExecutionTargetsSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(capacityIntentsExecutionSlotMigrationName, maxVersion) {
		expected[postgresProvisioningRequestsSlotGuardTriggerName] = [2]string{"provisioning_requests", postgresProvisioningRequestsSlotGuardFunctionName}
		expected[postgresCapacityInstanceIntentsSlotGuardTriggerName] = [2]string{"capacity_instance_intents", postgresCapacityInstanceIntentsSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(controllerScaleStateMigrationName, maxVersion) {
		expected[postgresControllerScaleStateSlotGuardTriggerName] = [2]string{"controller_scale_state", postgresControllerScaleStateSlotGuardFunctionName}
	}
	if hasRegisteredSchemaMigration(scaleoutPhase5HardeningMigrationName, maxVersion) {
		expected[postgresLiveTablesSlotGuardTriggerName] = [2]string{"live_tables", postgresLiveTablesSlotGuardFunctionName}
	}
	return expected
}

func (s *SQLiteStore) postgresTrackingDrift() ([]string, error) {
	rows, err := s.db.Query(`SELECT c.relname, t.tgname, t.tgenabled::text, pn.nspname, p.proname
		FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace pn ON pn.oid = p.pronamespace
		WHERE n.nspname = current_schema() AND NOT t.tgisinternal`)
	if err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	type installed struct{ table, enabled, schema, function string }
	stored := map[string]installed{}
	var current string
	if err := collectRows(rows, func(rows *sql.Rows) error {
		var name string
		var entry installed
		if err := rows.Scan(&entry.table, &name, &entry.enabled, &entry.schema, &entry.function); err != nil {
			return err
		}
		stored[name] = entry
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list triggers: %w", err)
	}
	if err := s.db.QueryRow(`SELECT current_schema()`).Scan(&current); err != nil {
		return nil, err
	}
	var drift []string
	for name, want := range postgresExpectedTriggersUpTo(currentSchemaRelease(storeDialectPostgres).Version) {
		got, ok := stored[name]
		switch {
		case !ok:
			drift = append(drift, fmt.Sprintf("trigger %s on %s is missing", name, want[0]))
		case got.enabled != "O":
			drift = append(drift, fmt.Sprintf("trigger %s on %s %s", name, want[0], postgresTriggerEnabledDrift(got.enabled)))
		case got.schema != current:
			drift = append(drift, fmt.Sprintf("trigger %s on %s calls %s.%s, a function in another schema", name, want[0], got.schema, got.function))
		case got.function != want[1] || got.table != want[0]:
			drift = append(drift, fmt.Sprintf("trigger %s is on %s calling %s, want %s calling %s", name, got.table, got.function, want[0], want[1]))
		}
	}
	// Triggers of other applications (an audit framework's, TimescaleDB's
	// ts_insert_blocker) are not the baseline's: they are not drift.
	sort.Strings(drift)
	return drift, nil
}

// postgresTriggerEnabledDrift says what a pg_trigger.tgenabled other than
// 'O' (fires in origin and local sessions) means for a revision counter.
func postgresTriggerEnabledDrift(enabled string) string {
	switch enabled {
	case "D":
		return "is disabled"
	case "R":
		return "fires only in replica sessions (ENABLE REPLICA), so it does not fire on the primary"
	case "A":
		return "fires in every session (ENABLE ALWAYS), also when changes are replicated in"
	}
	return fmt.Sprintf("has firing mode %q", enabled)
}
