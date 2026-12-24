package schemacatalog

import "strings"

// ColumnClass says how much of a column's stored value the admin database
// browser may return. Redaction is decided here, before a query is built, so a
// redacted value is never selected from the database at all: the browser asks
// only whether a value is set and how large it is.
type ColumnClass string

const (
	// ColumnVisible values are returned; long values are cut short in lists.
	ColumnVisible ColumnClass = "visible"
	// ColumnRedacted values never leave the controller, for system
	// administrators too. Ciphertext, wrapped data keys, password and token
	// hashes, lease and fence tokens and plaintext credentials are redacted.
	ColumnRedacted ColumnClass = "redacted"
	// ColumnBinary values are binary data; only their size is returned.
	ColumnBinary ColumnClass = "binary"
	// ColumnConditional values are returned only on rows that a
	// ConditionalColumns rule allows, and are redacted on every other row.
	ColumnConditional ColumnClass = "conditional"
)

// ConditionalRule makes a column visible only on rows whose KeyColumn holds
// one of VisibleKeys or starts with one of VisiblePrefixes. It serves
// key-value tables, where one column holds harmless values on some rows and
// credentials on others.
type ConditionalRule struct {
	KeyColumn       string
	VisibleKeys     []string
	VisiblePrefixes []string
}

// ConditionalColumns lists the columns that are visible row by row.
var ConditionalColumns = map[ColumnRef]ConditionalRule{
	// app_settings mixes markers and state with secrets: system_settings
	// stores webhook API tokens in plain text, the security.* and
	// *digest_key* rows are raw HMAC keys, and ai_agent_credentials is sealed.
	// A new key can be added by any release, so only keys known to hold no
	// secret material are shown and every other key is redacted.
	{"app_settings", "value"}: {KeyColumn: "key", VisibleKeys: appSettingsVisibleKeys, VisiblePrefixes: appSettingsVisiblePrefixes},
}

// appSettingsVisibleKeys are app_settings keys whose value holds IDs, counters
// and state but no secret material. Add a key only after reading the code that
// writes it.
var appSettingsVisibleKeys = []string{
	"library.remotes.v1", // LibraryRemote.APIKey is json:"-"; only its credential_ref is stored
	"remote.run_cleanup.v1", "remote.run_links.v1", "library.sync_links.v1", "library.import_claims.v1",
	"generator_drain_states", "fleet_alert_notification_state", "controller.capacity_owner_id",
	"analysis_volume_identity_v1", "internal:monitor-management:retention-cursor:v1",
}

// appSettingsVisiblePrefixes are key families of counters and recorder state.
var appSettingsVisiblePrefixes = []string{
	"refseq:",
}

// redactedColumns are redacted although their names look harmless: the value
// holds ciphertext, sealed payloads or embedded credentials.
var redactedColumns = map[ColumnRef]bool{
	{"entra_login_attempts", "state_hash"}:        true,
	{"entra_login_attempts", "browser_hash"}:      true,
	{"entra_login_attempts", "nonce"}:             true,
	{"entra_login_attempts", "verifier"}:          true,
	{"entra_sessions", "token_hash"}:              true,
	{"user_directory_memberships", "external_id"}: true,
	// A run's continuity checkpoint carries the run's pinned secret
	// ciphertext and its wrapped supervision token.
	{"tests", "continuity_checkpoint_json"}: true,
	// A finished run's summary holds its last metrics point unscrubbed
	// (telemetry text, ELK and Dynatrace counters), as interval rows do.
	{"tests", "terminal_summary_json"}: true,
	// Live table checkpoints, journals and seeds are sealed; the seed
	// metadata also carries the table's wrapped data key.
	{"live_tables", "checkpoint_payload"}:                  true,
	{"live_tables", "seed_metadata"}:                       true,
	{"live_table_journal", "payload"}:                      true,
	{"project_live_table_instances", "checkpoint_payload"}: true,
	{"project_live_table_instances", "seed_metadata"}:      true,
	{"project_live_table_journal", "payload"}:              true,
	{"project_live_table_operator_receipts", "outcome"}:    true,
	// The encrypted sidecar of a recording that captured secrets.
	{"script_recordings", "correlation_observations_json"}: true,
	// Saved single-user debug evidence holds runtime values; editors access it through the API.
	{"script_debug_runs", "evidence_json"}:       true,
	{"script_debug_runs", "client_context_json"}: true,
	// A completed analysis holds lines of the devices' logs, which may hold
	// personal data and outlive the logs; editors read them through the API.
	{"rca_analyses", "payload"}: true,
	// A report template's titles and analyst notes are project content; the
	// report definition routes, which check the project role, read them.
	{"report_definitions", "definition_json"}: true,
	// The scheduler fence a preparation is guarded by; the API never shows it.
	{"preparations", "owner_fence"}: true,
	// Keyed HMAC of the raw support-request payload used only for internal idempotency matching.
	{"admin_support_requests", "idempotency_request_hash"}: true,
}

// RedactedColumns lists the columns redacted by name in redactedColumns, for
// tests that pin them.
func RedactedColumns() []ColumnRef {
	out := make([]ColumnRef, 0, len(redactedColumns))
	for ref := range redactedColumns {
		out = append(out, ref)
	}
	return out
}

// visibleSuffixes name columns that describe a secret without holding it:
// when it expires, what kind it is, or the name it is stored under.
var visibleSuffixes = []string{"_at", "_until", "_type", "_name", "_env_var", "_mode"}

// sensitiveFragments mark a column as secret material wherever they appear in
// its name, unless a visible suffix applies.
var sensitiveFragments = []string{
	"ciphertext", "wrapped_key", "password", "secret", "token", "credential",
	"private_key", "api_key", "nonce",
}

// sensitiveSuffixes mark hashes of credentials and encrypted columns. Content
// digests (content_hash, payload_hash, sha256 and the like) stay visible: they
// identify data, they do not unlock anything.
var sensitiveSuffixes = []string{"_enc", "key_hash", "token_hash", "password_hash"}

// ClassifyColumn returns the browser class of table.column. declaredType is the
// column's declared SQLite type or its PostgreSQL type name.
func ClassifyColumn(table, column, declaredType string) ColumnClass {
	ref := ColumnRef{Table: table, Column: column}
	if redactedColumns[ref] {
		return ColumnRedacted
	}
	if _, ok := ConditionalColumns[ref]; ok {
		return ColumnConditional
	}
	if SensitiveColumnName(column) {
		return ColumnRedacted
	}
	switch strings.ToUpper(strings.TrimSpace(declaredType)) {
	case "BLOB", "BYTEA":
		return ColumnBinary
	}
	return ColumnVisible
}

// SensitiveColumnName reports whether a column's name alone marks it as secret
// material.
func SensitiveColumnName(column string) bool {
	name := strings.ToLower(strings.TrimSpace(column))
	for _, suffix := range sensitiveSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	for _, suffix := range visibleSuffixes {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	for _, fragment := range sensitiveFragments {
		if strings.Contains(name, fragment) {
			return true
		}
	}
	return false
}

// DomainOf returns the title of the domain that lists table.
func DomainOf(table string) (string, bool) {
	for _, domain := range Domains {
		for _, name := range domain.Tables {
			if name == table {
				return domain.Title, true
			}
		}
	}
	return "", false
}
