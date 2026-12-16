package storage

// confluenceDataCenterMigration (122) extends confluence_connections and
// confluence_publications to support self-managed Confluence Data Center
// (e.g. 8.5.26 in Azure) alongside Confluence Cloud: deployment type,
// authentication mode (Bearer PAT vs Basic), username, space key, optional
// custom Root CA PEM, system-approved private network CIDRs, and destination
// fingerprints for clean Data Center -> Cloud cutovers.
func confluenceDataCenterMigration() schemaMigration {
	return schemaMigration{
		version: 122,
		name:    "confluence-data-center",
		sqlite: []string{
			`ALTER TABLE confluence_connections ADD COLUMN deployment_type TEXT NOT NULL DEFAULT 'cloud'`,
			`ALTER TABLE confluence_connections ADD COLUMN auth_mode TEXT NOT NULL DEFAULT 'basic'`,
			`ALTER TABLE confluence_connections ADD COLUMN username TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN space_key TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN ca_pem TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN approved_cidrs_json TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE confluence_connections ADD COLUMN target_fingerprint TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_publications ADD COLUMN target_fingerprint TEXT NOT NULL DEFAULT ''`,
		},
		postgres: []string{
			`ALTER TABLE confluence_connections ADD COLUMN deployment_type TEXT NOT NULL DEFAULT 'cloud'`,
			`ALTER TABLE confluence_connections ADD COLUMN auth_mode TEXT NOT NULL DEFAULT 'basic'`,
			`ALTER TABLE confluence_connections ADD COLUMN username TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN space_key TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN ca_pem TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_connections ADD COLUMN approved_cidrs_json TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE confluence_connections ADD COLUMN target_fingerprint TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE confluence_publications ADD COLUMN target_fingerprint TEXT NOT NULL DEFAULT ''`,
		},
	}
}
