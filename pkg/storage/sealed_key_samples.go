package storage

import (
	"context"
	"errors"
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
	// Wrapped is the stored wrapped key (JSON); for a live table, the seed
	// metadata that holds it.
	Wrapped string
}

// SampleSealedKeys returns, for each store that keeps a data key wrapped by
// the installation's wrapping key, at most perSource of its newest wrapped
// keys: encrypted project and application secrets, unexpired protected-source
// sessions, business keys, run and project live tables holding a key, and
// cluster and cloud connection credentials. It only reads; each store is one
// bounded query.
func (s *SQLiteStore) SampleSealedKeys(ctx context.Context, perSource int) ([]SealedKeySample, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("sealed key sampling needs a store")
	}
	if perSource <= 0 {
		return nil, nil
	}
	var samples []SealedKeySample
	query := func(source SealedKeySource, sql string, scan func(row capacityRowScanner) ([]SealedKeySample, error), args ...any) error {
		rows, err := s.db.QueryContext(ctx, sql, append(args, perSource)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		added := 0
		for rows.Next() && added < perSource {
			found, err := scan(rows)
			if err != nil {
				return err
			}
			for _, sample := range found {
				if added >= perSource || sample.Wrapped == "" {
					continue
				}
				sample.Source = source
				samples = append(samples, sample)
				added++
			}
		}
		return rows.Err()
	}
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
	connection := func(row capacityRowScanner, columns ...string) ([]SealedKeySample, error) {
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
	// The encrypted database provider is the only one whose rows hold a key.
	const encryptedSecretProvider = "encrypted_database"
	// A live table's seed metadata holds its key only when it was sealed.
	const liveTableKeyPattern = `%"key":%`
	steps := []func() error{
		func() error {
			return query(SealedKeyProjectSecret, `SELECT project_id, secret_name, wrapped_key_json FROM project_secrets
				WHERE provider = ? AND wrapped_key_json <> '' ORDER BY updated_at DESC, project_id, secret_name LIMIT ?`, named, encryptedSecretProvider)
		},
		func() error {
			return query(SealedKeyApplicationSecret, `SELECT application_id, secret_name, wrapped_key_json FROM application_secrets
				WHERE provider = ? AND wrapped_key_json <> '' ORDER BY updated_at DESC, application_id, secret_name LIMIT ?`, named, encryptedSecretProvider)
		},
		func() error {
			return query(SealedKeyProtectedSourceSession, `SELECT id, project_id, actor_subject, wrapped_key_json, expires_at FROM protected_source_secret_sessions
				WHERE expires_at > ? AND wrapped_key_json <> '' ORDER BY created_at DESC, id LIMIT ?`, func(row capacityRowScanner) ([]SealedKeySample, error) {
				var sample SealedKeySample
				err := row.Scan(&sample.ID, &sample.ProjectID, &sample.Actor, &sample.Wrapped, &sample.ExpiresAt)
				return []SealedKeySample{sample}, err
			}, time.Now().UTC())
		},
		func() error {
			return query(SealedKeyBusinessKey, `SELECT project_id, wrapped_key FROM business_key_project_keys
				WHERE wrapped_key <> '' ORDER BY created_at DESC, project_id LIMIT ?`, keyed)
		},
		func() error {
			return query(SealedKeyRunLiveTable, `SELECT id, seed_metadata FROM live_tables
				WHERE seed_metadata LIKE ? ORDER BY updated_at DESC, id LIMIT ?`, keyed, liveTableKeyPattern)
		},
		func() error {
			return query(SealedKeyProjectLiveTable, `SELECT id, seed_metadata FROM project_live_table_instances
				WHERE seed_metadata LIKE ? ORDER BY updated_at DESC, id LIMIT ?`, keyed, liveTableKeyPattern)
		},
		func() error {
			return query(SealedKeyClusterConnection, `SELECT id, COALESCE(client_secret_wrapped_key, ''), COALESCE(static_token_wrapped_key, ''),
				COALESCE(aws_secret_key_wrapped_key, ''), COALESCE(aws_external_id_wrapped_key, '') FROM cluster_connections
				WHERE COALESCE(client_secret_wrapped_key, '') <> '' OR COALESCE(static_token_wrapped_key, '') <> ''
				   OR COALESCE(aws_secret_key_wrapped_key, '') <> '' OR COALESCE(aws_external_id_wrapped_key, '') <> ''
				ORDER BY updated_at DESC, id LIMIT ?`, func(row capacityRowScanner) ([]SealedKeySample, error) {
				return connection(row, SealedKeyClientSecret, SealedKeyStaticToken, SealedKeyAWSSecretKey, SealedKeyAWSExternalID)
			})
		},
		func() error {
			return query(SealedKeyCloudConnection, `SELECT id, COALESCE(client_secret_wrapped_key, ''),
				COALESCE(aws_secret_key_wrapped_key, ''), COALESCE(aws_external_id_wrapped_key, '') FROM cloud_connections
				WHERE COALESCE(client_secret_wrapped_key, '') <> '' OR COALESCE(aws_secret_key_wrapped_key, '') <> ''
				   OR COALESCE(aws_external_id_wrapped_key, '') <> ''
				ORDER BY updated_at DESC, id LIMIT ?`, func(row capacityRowScanner) ([]SealedKeySample, error) {
				return connection(row, SealedKeyClientSecret, SealedKeyAWSSecretKey, SealedKeyAWSExternalID)
			})
		},
	}
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := step(); err != nil {
			return nil, err
		}
	}
	return samples, nil
}
