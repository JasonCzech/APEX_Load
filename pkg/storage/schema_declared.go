package storage

import (
	"regexp"
	"strings"
)

// The baseline's declared indexes, triggers and PostgreSQL trigger
// functions, with the statements that create them: what repair mode
// re-creates, what the online index builder rebuilds, and what the drift
// report marks repairable (data-model remediation WP3.3). The baseline is
// sealed (WP3.7); until the first migration the declared schema is the
// baseline, and a declared schema as of each migration is added with that
// migration.

// sqlCodeOnly is the statement without its quoted literals, comments and
// dollar-quoted bodies.
func sqlCodeOnly(statement string) string {
	var code strings.Builder
	rewriteSQLCodeSegments(statement, func(segment string) string {
		code.WriteString(segment)
		code.WriteString(" ")
		return segment
	})
	return code.String()
}

var (
	declaredUniqueIndex         = regexp.MustCompile(`(?is)^\s*CREATE\s+UNIQUE\s+INDEX\b`)
	createIndexStatementPattern = regexp.MustCompile(`(?is)^(\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+)(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*)\s+ON\s+([a-z_][a-z0-9_]*)(.*)$`)
)

// declaredIndex is a baseline or migration index, with the statement the dialect builds
// before rewriteSQL: SQLite spelling, rewritten for PostgreSQL where it runs
// there, or the index's PostgreSQL statement (schemaIndex.postgres).
type declaredIndex struct {
	name, table string
	query       string
	unique      bool
}

// declaredSchemaIndexes are the schema's declared indexes up to head: the index wave's
// (schemaIndexes), every CREATE INDEX among the baseline's table statements, and every
// CREATE INDEX declared by a registered migration.
func declaredSchemaIndexes(dialect storeDialect) []declaredIndex {
	return declaredSchemaIndexesUpTo(dialect, currentSchemaRelease(dialect).Version)
}

func declaredSchemaIndexesUpTo(dialect storeDialect, maxVersion int) []declaredIndex {
	var indexes []declaredIndex
	seen := map[string]bool{}
	add := func(query string) {
		match := createIndexIfNotExistsPattern.FindStringSubmatch(query)
		if match == nil || seen[strings.ToLower(match[1])] {
			return
		}
		seen[strings.ToLower(match[1])] = true
		indexes = append(indexes, declaredIndex{name: match[1], table: strings.ToLower(match[2]), query: query,
			unique: declaredUniqueIndex.MatchString(query)})
	}
	for _, index := range append([]schemaIndex{dataPoolRowsPageIndex}, schemaIndexes...) {
		add(index.statement(dialect))
	}
	for _, statement := range schemaCreateTableStatementsFor(storeDialectSQLite) {
		add(statement)
	}
	for _, migration := range schemaMigrations {
		if migration.version > maxVersion {
			continue
		}
		for _, statement := range migration.statements(dialect) {
			match := createIndexStatementPattern.FindStringSubmatch(statement)
			if match == nil {
				continue
			}
			normalized := match[1] + "IF NOT EXISTS " + match[2] + " ON " + match[3] + match[4]
			add(normalized)
		}
	}
	return indexes
}

// declaredRoutine is a baseline trigger or PostgreSQL function, with the
// statement that creates it on the dialect.
type declaredRoutine struct {
	kind        string // "trigger" or "function"
	name, table string
	statement   string
}

// declaredSchemaRoutines are the schema's declared functions (PostgreSQL) and
// triggers on the dialect up to head.
func declaredSchemaRoutines(dialect storeDialect) []declaredRoutine {
	return declaredSchemaRoutinesUpTo(dialect, currentSchemaRelease(dialect).Version)
}

func declaredSchemaRoutinesUpTo(dialect storeDialect, maxVersion int) []declaredRoutine {
	routines := baselineDeclaredRoutines(dialect)
	routines = append(routines, migrationDeclaredRoutinesUpTo(dialect, maxVersion)...)
	return routines
}

func hasRegisteredSchemaMigration(name string, maxVersion int) bool {
	for _, migration := range schemaMigrations {
		if migration.version <= maxVersion && migration.name == name {
			return true
		}
	}
	return false
}

func migrationDeclaredRoutinesUpTo(dialect storeDialect, maxVersion int) []declaredRoutine {
	var routines []declaredRoutine
	has105 := hasRegisteredSchemaMigration(slotAwareOwnershipGuardsMigrationName, maxVersion)
	has106 := hasRegisteredSchemaMigration(replaySessionLeasesExecutionSlotMigrationName, maxVersion)
	has108 := hasRegisteredSchemaMigration(testsPlacementAndGrantMigrationName, maxVersion)
	has109 := hasRegisteredSchemaMigration(testQuotaReservationsMigrationName, maxVersion)
	has110 := hasRegisteredSchemaMigration(fleetPoolsAndTargetsExecutionSlotMigrationName, maxVersion)
	has111 := hasRegisteredSchemaMigration(capacityIntentsExecutionSlotMigrationName, maxVersion)
	has112 := hasRegisteredSchemaMigration(controllerScaleStateMigrationName, maxVersion)
	has113 := hasRegisteredSchemaMigration(scaleoutPhase5HardeningMigrationName, maxVersion)
	has115 := hasRegisteredSchemaMigration(scaleoutSlotGuardAndScaleRevisionMigrationName, maxVersion)
	has120 := hasRegisteredSchemaMigration(scaleoutSlotGuardCostMigrationName, maxVersion)
	if !has105 && !has106 && !has108 && !has109 && !has110 && !has111 && !has112 && !has113 && !has115 {
		return nil
	}
	if dialect == storeDialectPostgres {
		if has105 {
			testsFnSQL := postgresTestsSlotGuardFunctionSQL
			switch {
			case has113:
				testsFnSQL = postgresTestsSlotGuardV113FunctionSQL
			case has108:
				testsFnSQL = postgresTestsSlotGuardV108FunctionSQL
			}
			leaseFnSQL := postgresLeaseSlotGuardFunctionSQL
			switch {
			case has120:
				leaseFnSQL = postgresLeaseSlotGuardV120FunctionSQL
			case has115:
				leaseFnSQL = postgresLeaseSlotGuardV115FunctionSQL
			case has113:
				leaseFnSQL = postgresLeaseSlotGuardV113FunctionSQL
			case has112:
				leaseFnSQL = postgresLeaseSlotGuardV112FunctionSQL
			case has111:
				leaseFnSQL = postgresLeaseSlotGuardV111FunctionSQL
			case has110:
				leaseFnSQL = postgresLeaseSlotGuardV110FunctionSQL
			case has108:
				leaseFnSQL = postgresLeaseSlotGuardV108FunctionSQL
			case has106:
				leaseFnSQL = postgresLeaseSlotGuardV106FunctionSQL
			}
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresTestsSlotGuardFunctionName, statement: testsFnSQL},
				declaredRoutine{kind: "trigger", name: postgresTestsSlotGuardTriggerName, table: "tests", statement: postgresTestsSlotGuardTriggerSQL},
				declaredRoutine{kind: "function", name: postgresLeaseSlotGuardFunctionName, statement: leaseFnSQL},
				declaredRoutine{kind: "trigger", name: postgresLeaseSlotGuardTriggerName, table: "scheduler_leases", statement: postgresLeaseSlotGuardTriggerSQL},
				declaredRoutine{kind: "trigger", name: postgresLeaseSlotAfterGuardTriggerName, table: "scheduler_leases", statement: postgresLeaseSlotAfterGuardTriggerSQL},
			)
		}
		if has106 {
			replayFnSQL := postgresReplaySessionSlotGuardFunctionSQL
			if has113 {
				replayFnSQL = postgresReplaySessionSlotGuardV113FunctionSQL
			}
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresReplaySessionSlotGuardFunctionName, statement: replayFnSQL},
				declaredRoutine{kind: "trigger", name: postgresReplaySessionSlotGuardTriggerName, table: "replay_session_leases", statement: postgresReplaySessionSlotGuardTriggerSQL},
			)
		}
		if has108 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresRunChangePlacementFunctionName, statement: postgresRunChangePlacementFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresRunChangePlacementTriggerName, table: "tests", statement: postgresRunChangePlacementTriggerSQL},
			)
		}
		if has109 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresTestQuotaReservationsSlotGuardFunctionName, statement: postgresTestQuotaReservationsSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresTestQuotaReservationsSlotGuardTriggerName, table: "test_quota_reservations", statement: postgresTestQuotaReservationsSlotGuardTriggerSQL},
			)
		}
		if has110 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresFleetPoolsSlotGuardFunctionName, statement: postgresFleetPoolsSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresFleetPoolsSlotGuardTriggerName, table: "fleet_pools", statement: postgresFleetPoolsSlotGuardTriggerSQL},
				declaredRoutine{kind: "function", name: postgresExecutionTargetsSlotGuardFunctionName, statement: postgresExecutionTargetsSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresExecutionTargetsSlotGuardTriggerName, table: "execution_targets", statement: postgresExecutionTargetsSlotGuardTriggerSQL},
			)
		}
		if has111 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresProvisioningRequestsSlotGuardFunctionName, statement: postgresProvisioningRequestsSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresProvisioningRequestsSlotGuardTriggerName, table: "provisioning_requests", statement: postgresProvisioningRequestsSlotGuardTriggerSQL},
				declaredRoutine{kind: "function", name: postgresCapacityInstanceIntentsSlotGuardFunctionName, statement: postgresCapacityInstanceIntentsSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresCapacityInstanceIntentsSlotGuardTriggerName, table: "capacity_instance_intents", statement: postgresCapacityInstanceIntentsSlotGuardTriggerSQL},
			)
		}
		if has112 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresControllerScaleStateSlotGuardFunctionName, statement: postgresControllerScaleStateSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresControllerScaleStateSlotGuardTriggerName, table: "controller_scale_state", statement: postgresControllerScaleStateSlotGuardTriggerSQL},
			)
		}
		if has113 {
			routines = append(routines,
				declaredRoutine{kind: "function", name: postgresLiveTablesSlotGuardFunctionName, statement: postgresLiveTablesSlotGuardFunctionSQL},
				declaredRoutine{kind: "trigger", name: postgresLiveTablesSlotGuardTriggerName, table: "live_tables", statement: postgresLiveTablesSlotGuardTriggerSQL},
			)
		}
		return routines
	}
	if has105 {
		testsInsertSQL := sqliteTestsSlotGuardInsertTriggerSQL
		testsUpdateSQL := sqliteTestsSlotGuardUpdateTriggerSQL
		testsDeleteSQL := sqliteTestsSlotGuardDeleteTriggerSQL
		if has108 {
			testsInsertSQL = sqliteTestsSlotGuardInsertV108TriggerSQL
			testsUpdateSQL = sqliteTestsSlotGuardUpdateV108TriggerSQL
			testsDeleteSQL = sqliteTestsSlotGuardDeleteV108TriggerSQL
		}
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteTestsSlotGuardInsertTriggerName, table: "tests", statement: testsInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteTestsSlotGuardUpdateTriggerName, table: "tests", statement: testsUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteTestsSlotGuardDeleteTriggerName, table: "tests", statement: testsDeleteSQL},
			declaredRoutine{kind: "trigger", name: sqliteLeaseSlotGuardInsertTriggerName, table: "scheduler_leases", statement: sqliteLeaseSlotGuardInsertTriggerSQL},
			declaredRoutine{kind: "trigger", name: sqliteLeaseSlotGuardUpdateTriggerName, table: "scheduler_leases", statement: sqliteLeaseSlotGuardUpdateTriggerSQL},
		)
	}
	if has106 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteReplaySessionSlotGuardInsertTriggerName, table: "replay_session_leases", statement: sqliteReplaySessionSlotGuardInsertTriggerSQL},
			declaredRoutine{kind: "trigger", name: sqliteReplaySessionSlotGuardUpdateTriggerName, table: "replay_session_leases", statement: sqliteReplaySessionSlotGuardUpdateTriggerSQL},
			declaredRoutine{kind: "trigger", name: sqliteReplaySessionSlotGuardDeleteTriggerName, table: "replay_session_leases", statement: sqliteReplaySessionSlotGuardDeleteTriggerSQL},
		)
	}
	if has108 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteRunChangePlacementUpdateTriggerName, table: "tests", statement: sqliteRunChangePlacementUpdateTriggerSQL},
		)
	}
	if has109 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteTestQuotaReservationsSlotGuardInsertName, table: "test_quota_reservations", statement: sqliteTestQuotaReservationsSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteTestQuotaReservationsSlotGuardUpdateName, table: "test_quota_reservations", statement: sqliteTestQuotaReservationsSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteTestQuotaReservationsSlotGuardDeleteName, table: "test_quota_reservations", statement: sqliteTestQuotaReservationsSlotGuardDeleteSQL},
		)
	}
	if has110 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteFleetPoolsSlotGuardInsertName, table: "fleet_pools", statement: sqliteFleetPoolsSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteFleetPoolsSlotGuardUpdateName, table: "fleet_pools", statement: sqliteFleetPoolsSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteFleetPoolsSlotGuardDeleteName, table: "fleet_pools", statement: sqliteFleetPoolsSlotGuardDeleteSQL},
			declaredRoutine{kind: "trigger", name: sqliteExecutionTargetsSlotGuardInsertName, table: "execution_targets", statement: sqliteExecutionTargetsSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteExecutionTargetsSlotGuardUpdateName, table: "execution_targets", statement: sqliteExecutionTargetsSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteExecutionTargetsSlotGuardDeleteName, table: "execution_targets", statement: sqliteExecutionTargetsSlotGuardDeleteSQL},
		)
	}
	if has111 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteProvisioningRequestsSlotGuardInsertName, table: "provisioning_requests", statement: sqliteProvisioningRequestsSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteProvisioningRequestsSlotGuardUpdateName, table: "provisioning_requests", statement: sqliteProvisioningRequestsSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteProvisioningRequestsSlotGuardDeleteName, table: "provisioning_requests", statement: sqliteProvisioningRequestsSlotGuardDeleteSQL},
			declaredRoutine{kind: "trigger", name: sqliteCapacityInstanceIntentsSlotGuardInsertName, table: "capacity_instance_intents", statement: sqliteCapacityInstanceIntentsSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteCapacityInstanceIntentsSlotGuardUpdateName, table: "capacity_instance_intents", statement: sqliteCapacityInstanceIntentsSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteCapacityInstanceIntentsSlotGuardDeleteName, table: "capacity_instance_intents", statement: sqliteCapacityInstanceIntentsSlotGuardDeleteSQL},
		)
	}
	if has112 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteControllerScaleStateSlotGuardInsertName, table: "controller_scale_state", statement: sqliteControllerScaleStateSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteControllerScaleStateSlotGuardUpdateName, table: "controller_scale_state", statement: sqliteControllerScaleStateSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteControllerScaleStateSlotGuardDeleteName, table: "controller_scale_state", statement: sqliteControllerScaleStateSlotGuardDeleteSQL},
		)
	}
	if has113 {
		routines = append(routines,
			declaredRoutine{kind: "trigger", name: sqliteLiveTablesSlotGuardInsertName, table: "live_tables", statement: sqliteLiveTablesSlotGuardInsertSQL},
			declaredRoutine{kind: "trigger", name: sqliteLiveTablesSlotGuardUpdateName, table: "live_tables", statement: sqliteLiveTablesSlotGuardUpdateSQL},
			declaredRoutine{kind: "trigger", name: sqliteLiveTablesSlotGuardDeleteName, table: "live_tables", statement: sqliteLiveTablesSlotGuardDeleteSQL},
		)
	}
	return routines
}

// baselineDeclaredRoutines are the baseline's functions (PostgreSQL) and
// triggers, with the statements the baseline build runs.
func baselineDeclaredRoutines(dialect storeDialect) []declaredRoutine {
	var routines []declaredRoutine
	if dialect == storeDialectPostgres {
		for _, tracking := range postgresDeferredRevisionTrackings() {
			routines = append(routines, declaredRoutine{kind: "function", name: strings.TrimSuffix(tracking.function, "()"), statement: rewriteSQL(tracking.functionSQL, dialect)})
			for _, table := range tracking.tables {
				name := tracking.triggerName(table)
				routines = append(routines, declaredRoutine{kind: "trigger", name: name, table: table, statement: rewriteSQL(tracking.triggerSQL(name, table), dialect)})
			}
		}
		for _, function := range postgresScriptRevisionFunctions() {
			routines = append(routines, declaredRoutine{kind: "function", name: function.name, statement: rewriteSQL(postgresScriptRevisionFunctionSQL(function), dialect)})
		}
		for _, trigger := range postgresScriptRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: rewriteSQL(postgresScriptRevisionTriggerSQL(trigger), dialect)})
		}
		for _, function := range postgresScenarioRevisionFunctions() {
			routines = append(routines, declaredRoutine{kind: "function", name: function.name, statement: rewriteSQL(postgresScenarioRevisionFunctionSQL(function), dialect)})
		}
		for _, trigger := range postgresScenarioRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: rewriteSQL(postgresScenarioRevisionTriggerSQL(trigger), dialect)})
		}
	} else {
		for _, triggers := range sqliteRevisionTriggerSets() {
			for _, trigger := range triggers {
				routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
			}
		}
		for _, trigger := range sqliteScriptRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
		}
		for _, trigger := range sqliteScenarioRevisionTriggers() {
			routines = append(routines, declaredRoutine{kind: "trigger", name: trigger.name, table: trigger.table, statement: trigger.sql})
		}
	}
	return routines
}
