package storage

// reportDefinitionsMigration (113) adds report_definitions: a project's saved
// report templates (export track EX4.2). definition_json is the template as
// the API normalised it; name is kept beside it, and name_key (the name
// case-folded by the store, the same on both dialects) carries the
// per-project unique constraint, which also serves the project lookups (a
// separate project_id index would be a leading prefix of it). revision is the compare-and-swap
// token of an edit or delete. Rows go with their project.
func reportDefinitionsMigration() schemaMigration {
	return schemaMigration{
		version: 113,
		name:    "report-definitions",
		sqlite: []string{
			`CREATE TABLE report_definitions (
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				name TEXT NOT NULL,
				name_key TEXT NOT NULL,
				owner TEXT NOT NULL DEFAULT '',
				revision INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
				definition_json TEXT NOT NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL
			)`,
			`CREATE UNIQUE INDEX idx_report_definitions_project_id_name_key ON report_definitions(project_id, name_key)`,
		},
		postgres: []string{
			`CREATE TABLE report_definitions (
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				name TEXT NOT NULL,
				name_key TEXT NOT NULL,
				owner TEXT NOT NULL DEFAULT '',
				revision BIGINT NOT NULL DEFAULT 1 CONSTRAINT report_definitions_revision_positive CHECK (revision >= 1),
				definition_json TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				updated_at TIMESTAMPTZ NOT NULL,
				CONSTRAINT "apexload_fk_report_definitions_project_id" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE
			)`,
			`CREATE UNIQUE INDEX idx_report_definitions_project_id_name_key ON report_definitions(project_id, name_key)`,
		},
	}
}
