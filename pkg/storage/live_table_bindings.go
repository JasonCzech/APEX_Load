package storage

import "fmt"

func liveBindingHasNoSeedPool(binding ScenarioDataPoolBinding) bool {
	if binding.PoolID != "" || binding.AccessMode != "live" {
		return false
	}
	if binding.Scope == "project" {
		return binding.ProjectTableID != ""
	}
	if binding.LiveOptions == nil {
		return false
	}
	return (binding.LiveOptions.SeedPolicy == "empty" && len(binding.LiveOptions.Columns) > 0) || (binding.LiveOptions.SeedPolicy == "original_seed" && binding.LiveOptions.SeedRunID != "")
}

func nullableLiveBindingPoolID(binding ScenarioDataPoolBinding) any {
	if liveBindingHasNoSeedPool(binding) {
		return nil
	}
	return binding.PoolID
}

// Existing installations made pool_id NOT NULL. Only explicit producer-first
// live bindings may omit it; all old rows and parent constraints are retained.
//
// Both dialects read pool_id's nullability from the boot catalog: a column
// that already allows NULL needs neither the PostgreSQL ALTER (and its ACCESS
// EXCLUSIVE lock) nor the SQLite rebuild.
func (s *SQLiteStore) ensureLiveTableOptionalSeedBindings() error {
	column, err := s.bootColumn("scenario_data_pool_bindings", "pool_id")
	if err != nil {
		return err
	}
	if column != nil && column.Nullable {
		return nil
	}
	if s.db.dialect == storeDialectPostgres {
		if err := s.execSchemaDDL("scenario_data_pool_bindings", `ALTER TABLE scenario_data_pool_bindings ALTER COLUMN pool_id DROP NOT NULL`); err != nil {
			return err
		}
		s.schemaChanged()
		return nil
	}
	if column == nil {
		// Matches the PRAGMA scan this replaced: no pool_id column, no rebuild.
		return nil
	}
	// The rebuild drops the table's indexes and triggers; init recreates them.
	defer s.schemaChanged()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		`CREATE TABLE scenario_data_pool_bindings_live_migration(id TEXT PRIMARY KEY,scenario_id TEXT NOT NULL,pool_id TEXT,alias TEXT NOT NULL,access_mode TEXT NOT NULL,selection_strategy TEXT NOT NULL,created_at DATETIME NOT NULL,updated_at DATETIME NOT NULL,live_options_json TEXT,scope TEXT,project_table_id TEXT,UNIQUE(scenario_id,alias),FOREIGN KEY(scenario_id) REFERENCES scenarios(id),FOREIGN KEY(pool_id) REFERENCES shared_data_pools(id))`,
		`INSERT INTO scenario_data_pool_bindings_live_migration(id,scenario_id,pool_id,alias,access_mode,selection_strategy,created_at,updated_at,live_options_json,scope,project_table_id) SELECT id,scenario_id,pool_id,alias,access_mode,selection_strategy,created_at,updated_at,live_options_json,scope,project_table_id FROM scenario_data_pool_bindings`,
		`DROP TABLE scenario_data_pool_bindings`,
		`ALTER TABLE scenario_data_pool_bindings_live_migration RENAME TO scenario_data_pool_bindings`,
	} {
		if _, err := tx.Exec(query); err != nil {
			return fmt.Errorf("migrate live table optional seed bindings: %w", err)
		}
	}
	return tx.Commit()
}
