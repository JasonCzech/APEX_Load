package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SealedKeySource names a store whose rows hold a data key wrapped by the
// installation's wrapping key.
type SealedKeySource string

const (
	SealedKeyProjectSecret          SealedKeySource = "project_secret"
	SealedKeyApplicationSecret      SealedKeySource = "application_secret"
	SealedKeyProtectedSourceSession SealedKeySource = "protected_source_session"
	SealedKeyBusinessKey            SealedKeySource = "business_key"
	SealedKeyRunLiveTable           SealedKeySource = "run_live_table"
	SealedKeyProjectLiveTable       SealedKeySource = "project_live_table"
	SealedKeyClusterConnection      SealedKeySource = "cluster_connection"
	SealedKeyCloudConnection        SealedKeySource = "cloud_connection"
)

// Credential columns of a cluster or cloud connection, as SealedKeySample.Name.
const (
	SealedKeyClientSecret  = "client_secret"
	SealedKeyStaticToken   = "static_token"
	SealedKeyAWSSecretKey  = "aws_secret_key"
	SealedKeyAWSExternalID = "aws_external_id"
)

// SealedKeySample is one stored wrapped data key and what its sealing bound
// it to. It holds no plaintext and no ciphertext of the value itself.
type SealedKeySample struct {
	Source SealedKeySource
	// ID is the row's project (a project secret, a business key), application,
	// session, live table (instance) or connection ID.
	ID string
	// Name is a secret's name, or a connection's credential column (one of
	// the SealedKey* column names).
	Name string
	// ProjectID, Actor and ExpiresAt bind a protected-source session.
	ProjectID string
	Actor     string
	ExpiresAt time.Time
	// Wrapped is the stored wrapped key (JSON); for a live table, the "key"
	// member of its seed metadata.
	Wrapped string
}

// The bounds of SampleSealedKeys. Each store's query reads a window of at
// most sealedKeySampleWindow rows (sealedKeySampleSeedWindow for run live
// tables, whose seed metadata holds the encrypted seed, up to 1 MiB) through
// an index, with a LIMIT, and keeps the newest of them that hold a key. No
// query filters or orders the whole table, so its cost does not grow with the
// store: a store whose window holds no key contributes nothing, even when
// rows outside the window do. Each query ends after
// sealedKeySampleQueryTimeout, an error.
const (
	sealedKeySampleWindow       = 64
	sealedKeySampleSeedWindow   = 8
	sealedKeySampleQueryTimeout = 5 * time.Second
	// liveTableKeyPrefixChars is how much of a live table's seed metadata is
	// read: its members "version" and "key" precede the encrypted "seed"
	// (liveTablePrivateMetadata in pkg/api), and a wrapped key is far smaller.
	// PostgreSQL fetches only that prefix of a TOASTed value.
	liveTableKeyPrefixChars = 4096
)

// sealedKeySampleQuery is one store's sampling query: its arguments, in
// order, are the extra arguments (now, for sessions), then the window.
type sealedKeySampleQuery struct {
	source SealedKeySource
	sql    string
	window int
	// table and index name the window's scan, for the plan tests.
	table, index string
	// now marks a query whose first argument is the current time.
	now  bool
	scan func(row capacityRowScanner) ([]SealedKeySample, error)
}

func (q sealedKeySampleQuery) args(now time.Time, perSource int) []any {
	window := max(q.window, perSource)
	if q.now {
		return []any{now, window}
	}
	return []any{window}
}

// encryptedSecretProvider is the only secret provider whose rows hold a key.
const encryptedSecretProvider = "encrypted_database"

// sealedKeySampleQueries are the stores SampleSealedKeys reads, each a window
// of rows in the order of an existing index (the primary key; for sessions,
// their expiry), of which the outer query keeps the rows holding a key,
// newest first. Only the window is filtered and sorted.
func sealedKeySampleQueries() []sealedKeySampleQuery {
	named := func(row capacityRowScanner) ([]SealedKeySample, error) {
		var sample SealedKeySample
		err := row.Scan(&sample.ID, &sample.Name, &sample.Wrapped)
		return []SealedKeySample{sample}, err
	}
	keyed := func(row capacityRowScanner) ([]SealedKeySample, error) {
		var sample SealedKeySample
		err := row.Scan(&sample.ID, &sample.Wrapped)
		return []SealedKeySample{sample}, err
	}
	seeded := func(row capacityRowScanner) ([]SealedKeySample, error) {
		var sample SealedKeySample
		var prefix string
		if err := row.Scan(&sample.ID, &prefix); err != nil {
			return nil, err
		}
		sample.Wrapped = sealedKeyOfSeedMetadata(prefix)
		return []SealedKeySample{sample}, nil
	}
	connection := func(columns ...string) func(row capacityRowScanner) ([]SealedKeySample, error) {
		return func(row capacityRowScanner) ([]SealedKeySample, error) {
			var id string
			values := make([]string, len(columns))
			targets := []any{&id}
			for i := range values {
				targets = append(targets, &values[i])
			}
			if err := row.Scan(targets...); err != nil {
				return nil, err
			}
			found := make([]SealedKeySample, 0, len(columns))
			for i, column := range columns {
				found = append(found, SealedKeySample{ID: id, Name: column, Wrapped: values[i]})
			}
			return found, nil
		}
	}
	secretProvider := "'" + encryptedSecretProvider + "'"
	return []sealedKeySampleQuery{
		{
			source: SealedKeyProjectSecret, window: sealedKeySampleWindow, scan: named,
			table: "project_secrets", index: "pk",
			sql: `SELECT project_id, secret_name, wrapped_key_json FROM (
				SELECT project_id, secret_name, provider, wrapped_key_json, updated_at FROM project_secrets
				ORDER BY project_id, secret_name LIMIT ?) w
				WHERE provider = ` + secretProvider + ` AND wrapped_key_json <> '' ORDER BY updated_at DESC, project_id, secret_name`,
		},
		{
			source: SealedKeyApplicationSecret, window: sealedKeySampleWindow, scan: named,
			table: "application_secrets", index: "pk",
			sql: `SELECT application_id, secret_name, wrapped_key_json FROM (
				SELECT application_id, secret_name, provider, wrapped_key_json, updated_at FROM application_secrets
				ORDER BY application_id, secret_name LIMIT ?) w
				WHERE provider = ` + secretProvider + ` AND wrapped_key_json <> '' ORDER BY updated_at DESC, application_id, secret_name`,
		},
		{
			// The newest-expiring unexpired sessions; the table holds at most
			// 128 rows (capacity_slot).
			source: SealedKeyProtectedSourceSession, window: sealedKeySampleWindow, now: true,
			table: "protected_source_secret_sessions", index: "idx_protected_source_secret_sessions_expiry",
			sql: `SELECT id, project_id, actor_subject, wrapped_key_json, expires_at FROM (
				SELECT id, project_id, actor_subject, wrapped_key_json, expires_at FROM protected_source_secret_sessions
				WHERE expires_at > ? ORDER BY expires_at DESC LIMIT ?) w
				WHERE wrapped_key_json <> '' ORDER BY expires_at DESC, id`,
			scan: func(row capacityRowScanner) ([]SealedKeySample, error) {
				var sample SealedKeySample
				err := row.Scan(&sample.ID, &sample.ProjectID, &sample.Actor, &sample.Wrapped, &sample.ExpiresAt)
				return []SealedKeySample{sample}, err
			},
		},
		{
			source: SealedKeyBusinessKey, window: sealedKeySampleWindow, scan: keyed,
			table: "business_key_project_keys", index: "pk",
			sql: `SELECT project_id, wrapped_key FROM (
				SELECT project_id, wrapped_key, created_at FROM business_key_project_keys ORDER BY project_id LIMIT ?) w
				WHERE wrapped_key <> '' ORDER BY created_at DESC, project_id`,
		},
		{
			// Only a prefix of the seed metadata; rows without a key are
			// dropped in Go (sealedKeyOfSeedMetadata).
			source: SealedKeyRunLiveTable, window: sealedKeySampleSeedWindow, scan: seeded,
			table: "live_tables", index: "pk",
			sql: `SELECT id, seed_prefix FROM (
				SELECT id, substr(seed_metadata, 1, ` + fmt.Sprint(liveTableKeyPrefixChars) + `) AS seed_prefix, updated_at FROM live_tables
				ORDER BY id LIMIT ?) w ORDER BY updated_at DESC, id`,
		},
		{
			source: SealedKeyProjectLiveTable, window: sealedKeySampleWindow, scan: seeded,
			table: "project_live_table_instances", index: "pk",
			sql: `SELECT id, seed_prefix FROM (
				SELECT id, substr(seed_metadata, 1, ` + fmt.Sprint(liveTableKeyPrefixChars) + `) AS seed_prefix, updated_at FROM project_live_table_instances
				ORDER BY id LIMIT ?) w ORDER BY updated_at DESC, id`,
		},
		{
			source: SealedKeyClusterConnection, window: sealedKeySampleWindow,
			scan:  connection(SealedKeyClientSecret, SealedKeyStaticToken, SealedKeyAWSSecretKey, SealedKeyAWSExternalID),
			table: "cluster_connections", index: "pk",
			sql: `SELECT id, client_secret, static_token, aws_secret_key, aws_external_id FROM (
				SELECT id, COALESCE(client_secret_wrapped_key, '') AS client_secret, COALESCE(static_token_wrapped_key, '') AS static_token,
					COALESCE(aws_secret_key_wrapped_key, '') AS aws_secret_key, COALESCE(aws_external_id_wrapped_key, '') AS aws_external_id, updated_at
				FROM cluster_connections ORDER BY id LIMIT ?) w
				WHERE client_secret <> '' OR static_token <> '' OR aws_secret_key <> '' OR aws_external_id <> ''
				ORDER BY updated_at DESC, id`,
		},
		{
			source: SealedKeyCloudConnection, window: sealedKeySampleWindow,
			scan:  connection(SealedKeyClientSecret, SealedKeyAWSSecretKey, SealedKeyAWSExternalID),
			table: "cloud_connections", index: "pk",
			sql: `SELECT id, client_secret, aws_secret_key, aws_external_id FROM (
				SELECT id, COALESCE(client_secret_wrapped_key, '') AS client_secret, COALESCE(aws_secret_key_wrapped_key, '') AS aws_secret_key,
					COALESCE(aws_external_id_wrapped_key, '') AS aws_external_id, updated_at
				FROM cloud_connections ORDER BY id LIMIT ?) w
				WHERE client_secret <> '' OR aws_secret_key <> '' OR aws_external_id <> ''
				ORDER BY updated_at DESC, id`,
		},
	}
}

// SampleSealedKeys returns, for each store that keeps a data key wrapped by
// the installation's wrapping key, at most perSource wrapped keys: encrypted
// project and application secrets, unexpired protected-source sessions,
// business keys, run and project live tables holding a key, and cluster and
// cloud connection credentials. It only reads. Each store is one query over
// a bounded window of its rows (see sealedKeySampleWindow), of which the
// newest holding a key are returned, each query bounded by
// sealedKeySampleQueryTimeout.
func (s *SQLiteStore) SampleSealedKeys(ctx context.Context, perSource int) ([]SealedKeySample, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("sealed key sampling needs a store")
	}
	if perSource <= 0 {
		return nil, nil
	}
	now := time.Now().UTC()
	var samples []SealedKeySample
	for _, query := range sealedKeySampleQueries() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		found, err := s.sampleSealedKeys(ctx, query, now, perSource)
		if err != nil {
			return nil, fmt.Errorf("sample the %s store: %w", strings.ReplaceAll(string(query.source), "_", " "), err)
		}
		samples = append(samples, found...)
	}
	return samples, nil
}

// sampleSealedKeys runs one store's query and keeps at most perSource of the
// keys it returns.
func (s *SQLiteStore) sampleSealedKeys(ctx context.Context, query sealedKeySampleQuery, now time.Time, perSource int) ([]SealedKeySample, error) {
	ctx, cancel := context.WithTimeout(ctx, sealedKeySampleQueryTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, query.sql, query.args(now, perSource)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var samples []SealedKeySample
	for rows.Next() && len(samples) < perSource {
		found, err := query.scan(rows)
		if err != nil {
			return nil, err
		}
		for _, sample := range found {
			if len(samples) >= perSource || sample.Wrapped == "" {
				continue
			}
			sample.Source = query.source
			samples = append(samples, sample)
		}
	}
	return samples, rows.Err()
}

// sealedKeyOfSeedMetadata returns the "key" member (a JSON object) of a live
// table's seed metadata, read from a prefix of it, or "" when the prefix
// holds none: the metadata of a table sealed without a key, or one whose key
// does not precede its seed.
func sealedKeyOfSeedMetadata(prefix string) string {
	decoder := json.NewDecoder(strings.NewReader(prefix))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return ""
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return ""
		}
		name, ok := token.(string)
		if !ok {
			return ""
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return ""
		}
		if name != "key" {
			continue
		}
		value = bytes.TrimSpace(value)
		if len(value) == 0 || value[0] != '{' {
			return ""
		}
		return string(value)
	}
	return ""
}
