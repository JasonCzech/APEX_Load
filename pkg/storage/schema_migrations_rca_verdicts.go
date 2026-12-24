package storage

// rcaVerdictsMigration (125) adds what analysts say of root-cause analyses.
// rca_verdicts has each verdict on a hypothesis, or on the analysis as a whole
// where hypothesis is empty, with what was judged (cause_key to engine) as it was
// then; the author's next one on the same subject sets superseded_at, and at most
// one of an author stands for a subject. Rows go with their analysis.
// rca_accepted_causes has the causes a project has accepted until expires_at,
// one row for each cause; no analysis reads it.
func rcaVerdictsMigration() schemaMigration {
	indexes := []string{
		`CREATE UNIQUE INDEX idx_rca_verdicts_analysis_id_created_by_hypothesis ON rca_verdicts(analysis_id, created_by, hypothesis) WHERE superseded_at IS NULL`,
		`CREATE INDEX idx_rca_verdicts_analysis_id_created_at ON rca_verdicts(analysis_id, created_at)`,
		`CREATE INDEX idx_rca_verdicts_project_id_created_at ON rca_verdicts(project_id, created_at)`,
		`CREATE INDEX idx_rca_verdicts_test_id ON rca_verdicts(test_id)`,
	}
	return schemaMigration{
		version: 125,
		name:    "rca-verdicts",
		sqlite: append([]string{
			`CREATE TABLE rca_verdicts (
				id TEXT NOT NULL PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
				analysis_id TEXT NOT NULL REFERENCES rca_analyses(id) ON DELETE CASCADE,
				hypothesis TEXT NOT NULL DEFAULT '',
				cause_key TEXT NOT NULL DEFAULT '',
				cause_locus TEXT NOT NULL DEFAULT '',
				signature TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				evidence_digest TEXT NOT NULL DEFAULT '',
				engine TEXT NOT NULL DEFAULT '',
				verdict TEXT NOT NULL CHECK (verdict IN ('confirmed', 'rejected', 'actual_cause')),
				actual_signature TEXT NOT NULL DEFAULT '',
				actual_cause TEXT NOT NULL DEFAULT '',
				fault_start DATETIME,
				fault_end DATETIME,
				note TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL,
				created_by TEXT NOT NULL,
				author_kind TEXT NOT NULL DEFAULT '',
				author_name TEXT NOT NULL DEFAULT '',
				superseded_at DATETIME
			)`,
			`CREATE TABLE rca_accepted_causes (
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				cause_key TEXT NOT NULL,
				signature TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				reason TEXT NOT NULL,
				created_at DATETIME NOT NULL,
				created_by TEXT NOT NULL,
				author_name TEXT NOT NULL DEFAULT '',
				expires_at DATETIME NOT NULL,
				PRIMARY KEY (project_id, cause_key)
			)`,
		}, indexes...),
		postgres: append([]string{
			`CREATE TABLE rca_verdicts (
				id TEXT NOT NULL,
				project_id TEXT NOT NULL,
				test_id TEXT NOT NULL,
				analysis_id TEXT NOT NULL,
				hypothesis TEXT NOT NULL DEFAULT '',
				cause_key TEXT NOT NULL DEFAULT '',
				cause_locus TEXT NOT NULL DEFAULT '',
				signature TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				evidence_digest TEXT NOT NULL DEFAULT '',
				engine TEXT NOT NULL DEFAULT '',
				verdict TEXT NOT NULL CONSTRAINT rca_verdicts_verdict_known CHECK (verdict IN ('confirmed', 'rejected', 'actual_cause')),
				actual_signature TEXT NOT NULL DEFAULT '',
				actual_cause TEXT NOT NULL DEFAULT '',
				fault_start TIMESTAMPTZ,
				fault_end TIMESTAMPTZ,
				note TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL,
				created_by TEXT NOT NULL,
				author_kind TEXT NOT NULL DEFAULT '',
				author_name TEXT NOT NULL DEFAULT '',
				superseded_at TIMESTAMPTZ,
				CONSTRAINT rca_verdicts_pkey PRIMARY KEY (id),
				CONSTRAINT "apexload_fk_rca_verdicts_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_rca_verdicts_test_id" FOREIGN KEY ("test_id") REFERENCES "tests" ("id") ON DELETE CASCADE,
				CONSTRAINT "apexload_fk_rca_verdicts_analysis_id" FOREIGN KEY ("analysis_id") REFERENCES "rca_analyses" ("id") ON DELETE CASCADE
			)`,
			`CREATE TABLE rca_accepted_causes (
				project_id TEXT NOT NULL,
				cause_key TEXT NOT NULL,
				signature TEXT NOT NULL DEFAULT '',
				place TEXT NOT NULL DEFAULT '',
				reason TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				created_by TEXT NOT NULL,
				author_name TEXT NOT NULL DEFAULT '',
				expires_at TIMESTAMPTZ NOT NULL,
				CONSTRAINT rca_accepted_causes_pkey PRIMARY KEY (project_id, cause_key),
				CONSTRAINT "apexload_fk_rca_accepted_causes_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE
			)`,
		}, indexes...),
	}
}
