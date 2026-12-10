package storage

func entraSchemaStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS entra_auth_runtime (
			id TEXT PRIMARY KEY CHECK (id = 'current'),
			generation BIGINT NOT NULL DEFAULT 0,
			security_config TEXT NOT NULL DEFAULT '',
			auth_json TEXT NOT NULL DEFAULT '',
			seeded_at DATETIME,
			observation_sequence BIGINT NOT NULL DEFAULT 0,
			last_admin_state TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS entra_login_attempts (
			state_hash TEXT PRIMARY KEY,
			browser_hash TEXT NOT NULL,
			nonce TEXT NOT NULL,
			verifier TEXT NOT NULL,
			return_to TEXT NOT NULL,
			generation BIGINT NOT NULL,
			observation_sequence BIGINT NOT NULL,
			expires_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS entra_sessions (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			session_epoch BIGINT NOT NULL,
			generation BIGINT NOT NULL,
			issued_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS directory_role_mappings (
			id TEXT PRIMARY KEY,
			cloud TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			source_type TEXT NOT NULL CHECK (source_type IN ('group', 'app_role')),
			client_id TEXT NOT NULL,
			external_id TEXT NOT NULL,
			display_name TEXT NOT NULL,
			description TEXT NOT NULL,
			revision BIGINT NOT NULL DEFAULT 1,
			UNIQUE(cloud, tenant_id, source_type, client_id, external_id),
			CHECK ((source_type = 'group' AND client_id = '') OR (source_type = 'app_role' AND client_id <> ''))
		)`,
		`CREATE TABLE IF NOT EXISTS directory_role_mapping_grants (
			id TEXT PRIMARY KEY,
			mapping_id TEXT NOT NULL,
			scope_type TEXT NOT NULL CHECK (scope_type IN ('global', 'domain', 'application_repository', 'project')),
			scope_id TEXT NOT NULL,
			role TEXT NOT NULL CHECK (role IN ('viewer', 'editor', 'project_admin', 'system_admin')),
			UNIQUE(mapping_id, scope_type, scope_id, role),
			CHECK ((scope_type = 'global' AND scope_id = '') OR (scope_type <> 'global' AND scope_id <> '' AND role <> 'system_admin')),
			FOREIGN KEY(mapping_id) REFERENCES directory_role_mappings(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS user_directory_observations (
			user_id TEXT NOT NULL,
			kind TEXT NOT NULL CHECK (kind IN ('token_group', 'token_app_role', 'graph_group')),
			generation BIGINT NOT NULL,
			observation_sequence BIGINT NOT NULL,
			issued_at DATETIME NOT NULL,
			observed_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			availability TEXT NOT NULL CHECK (availability IN ('complete', 'unavailable')),
			PRIMARY KEY(user_id, kind),
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS user_directory_memberships (
			user_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			external_id TEXT NOT NULL,
			PRIMARY KEY(user_id, kind, external_id),
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS entra_graph_refreshes (
			generation BIGINT NOT NULL,
			user_id TEXT NOT NULL,
			observation_sequence BIGINT NOT NULL,
			attempted_at DATETIME NOT NULL,
			next_attempt_at DATETIME NOT NULL,
			error_code TEXT NOT NULL,
			PRIMARY KEY(generation, user_id),
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS entra_graph_sync_requests (
			generation BIGINT PRIMARY KEY,
			request_id TEXT NOT NULL,
			requested_at DATETIME NOT NULL,
			completed_at DATETIME
		)`,

		`CREATE TABLE IF NOT EXISTS entra_offboarded_identities (
			cloud TEXT NOT NULL,
			tenant_id TEXT NOT NULL,
			object_id TEXT NOT NULL,
			offboarded_at DATETIME NOT NULL,
			PRIMARY KEY(cloud, tenant_id, object_id)
		)`,
	}
}
