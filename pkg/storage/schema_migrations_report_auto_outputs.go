package storage

// reportAutoOutputsMigration (116) adds report_auto_outputs: the queue of
// reports a project template generates when a run's archive is first
// committed (export track EX6.4). One row per run, template and output
// format ("html", "pdf", "docx", "pptx", or "confluence" for the page the
// template publishes). The archive-save transaction inserts the rows; the
// execution leader at slot 0 drains them. status is queued, generating,
// complete, failed or abandoned; attempts stops at three; artifact names the
// archive file (or the Confluence page links) a complete row produced.
// definition_id carries no key: a template deleted before its row runs
// abandons the row, which stays visible on the run. Rows go with their run.
// The (status, updated_at) index serves the sweep's pending scan; the primary
// key serves a run's list.
func reportAutoOutputsMigration() schemaMigration {
	return schemaMigration{
		version: 116,
		name:    "report-auto-outputs",
		sqlite: []string{
			`CREATE TABLE report_auto_outputs (
				test_id TEXT NOT NULL REFERENCES tests(id) ON DELETE CASCADE,
				definition_id TEXT NOT NULL,
				format TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'generating', 'complete', 'failed', 'abandoned')),
				attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
				error TEXT NOT NULL DEFAULT '',
				artifact TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				PRIMARY KEY (test_id, definition_id, format)
			)`,
			`CREATE INDEX idx_report_auto_outputs_status_updated_at ON report_auto_outputs(status, updated_at)`,
		},
		postgres: []string{
			`CREATE TABLE report_auto_outputs (
				test_id TEXT NOT NULL,
				definition_id TEXT NOT NULL,
				format TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'queued' CONSTRAINT report_auto_outputs_status_known CHECK (status IN ('queued', 'generating', 'complete', 'failed', 'abandoned')),
				attempts BIGINT NOT NULL DEFAULT 0 CONSTRAINT report_auto_outputs_attempts_nonnegative CHECK (attempts >= 0),
				error TEXT NOT NULL DEFAULT '',
				artifact TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL,
				updated_at TIMESTAMPTZ NOT NULL,
				CONSTRAINT report_auto_outputs_pkey PRIMARY KEY (test_id, definition_id, format),
				CONSTRAINT "apexload_fk_report_auto_outputs_test_id" FOREIGN KEY ("test_id") REFERENCES "tests" ("id") ON DELETE CASCADE
			)`,
			`CREATE INDEX idx_report_auto_outputs_status_updated_at ON report_auto_outputs(status, updated_at)`,
		},
	}
}
