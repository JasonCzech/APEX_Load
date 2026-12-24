package storage

// rcaHypothesisIndexMigration (124) adds rca_hypothesis_index: what each
// completed root-cause analysis concluded, small enough to compare the runs of
// a scenario without reading their stored assessments. Rank 0 is the analysis
// itself, with its outcome, its run's validity and acceptance, what it could
// judge (measured) and the load its run offered (workload); ranks 1 and up are
// its hypotheses, whose cause_key names one cause in every run. The transaction
// that completes an analysis writes its rows, and the first read of a scenario's
// history adds those of analyses from before the table. scenario_id is NULL for
// a run without a scenario, which has no history. Rows go with their analysis.
func rcaHypothesisIndexMigration() schemaMigration {
	indexes := []string{
		`CREATE INDEX idx_rca_hypothesis_index_project_id_scenario_id_run_started_at ON rca_hypothesis_index(project_id, scenario_id, run_started_at)`,
		`CREATE INDEX idx_rca_hypothesis_index_scenario_id ON rca_hypothesis_index(scenario_id)`,
		`CREATE INDEX idx_rca_hypothesis_index_test_id ON rca_hypothesis_index(test_id)`,
	}
	return schemaMigration{
		version: 124,
		name:    "rca-hypothesis-index",
		sqlite: append([]string{
			`CREATE TABLE rca_hypothesis_index (
				analysis_id TEXT NOT NULL REFERENCES rca_analyses(id) ON DELETE CASCADE,
				rank INTEGER NOT NULL CHECK (rank >= 0),
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				scenario_id TEXT REFERENCES scenarios(id) ON DELETE CASCADE,
				test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
				revision INTEGER NOT NULL,
				run_started_at DATETIME NOT NULL,
				completed_at DATETIME NOT NULL,
				outcome TEXT NOT NULL DEFAULT '',
				engine TEXT NOT NULL DEFAULT '',
				validity TEXT NOT NULL DEFAULT '',
				acceptance TEXT NOT NULL DEFAULT '',
				measured TEXT NOT NULL DEFAULT '',
				workload TEXT NOT NULL DEFAULT '',
				cause_key TEXT NOT NULL DEFAULT '',
				cause_locus TEXT NOT NULL DEFAULT '',
				hypothesis TEXT NOT NULL DEFAULT '',
				signature TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				confidence TEXT NOT NULL DEFAULT '',
				severity TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (analysis_id, rank)
			)`,
		}, indexes...),
		postgres: append([]string{
			`CREATE TABLE rca_hypothesis_index (
				analysis_id TEXT NOT NULL,
				rank BIGINT NOT NULL CONSTRAINT rca_hypothesis_index_rank_nonnegative CHECK (rank >= 0),
				project_id TEXT NOT NULL,
				scenario_id TEXT,
				test_id TEXT NOT NULL,
				revision BIGINT NOT NULL,
				run_started_at TIMESTAMPTZ NOT NULL,
				completed_at TIMESTAMPTZ NOT NULL,
				outcome TEXT NOT NULL DEFAULT '',
				engine TEXT NOT NULL DEFAULT '',
				validity TEXT NOT NULL DEFAULT '',
				acceptance TEXT NOT NULL DEFAULT '',
				measured TEXT NOT NULL DEFAULT '',
				workload TEXT NOT NULL DEFAULT '',
				cause_key TEXT NOT NULL DEFAULT '',
				cause_locus TEXT NOT NULL DEFAULT '',
				hypothesis TEXT NOT NULL DEFAULT '',
				signature TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				confidence TEXT NOT NULL DEFAULT '',
				severity TEXT NOT NULL DEFAULT '',
				CONSTRAINT rca_hypothesis_index_pkey PRIMARY KEY (analysis_id, rank),
				CONSTRAINT "apexload_fk_rca_hypothesis_index_analysis_id" FOREIGN KEY ("analysis_id") REFERENCES "rca_analyses" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_rca_hypothesis_index_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_rca_hypothesis_index_scenario_id" FOREIGN KEY ("scenario_id") REFERENCES "scenarios" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_rca_hypothesis_index_test_id" FOREIGN KEY ("test_id") REFERENCES "tests" ("id") ON DELETE CASCADE
			)`,
		}, indexes...),
	}
}
