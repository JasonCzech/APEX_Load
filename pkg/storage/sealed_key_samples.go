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

// The bounds of SampleSealedKeys. Each store is one query that reads at most
// two windows of its rows, each through an index with a LIMIT, and keeps the
// newest of them that hold a key (by when the key was sealed: a secret's or
// connection's last update, a business key's or live table's creation):
//
//   - the walking window: the next sealedKeySampleWalkWindow rows in
//     primary-key order after the cursor the previous call returned (from
//     the start of the index when there is none), wrapping to the start once
//     it reaches the end;
//   - the tail window: the last sealedKeySampleWindow rows in primary-key
//     order (for project secrets, the most recently updated secrets of the
//     last projects, through idx_project_secrets_project_updated).
//
// Run live tables, whose seed metadata holds the encrypted seed, read
// sealedKeySampleSeedWindow rows in each window (a first call, with no
// cursor, reads the first 4 and the last 4 rows by ID); protected-source sessions
// read only the sealedKeySampleWindow sessions expiring last. No query
// filters or orders the whole table, so its cost does not grow with the
// store. The sample is deterministic: the same rows and the same cursors give
// the same sample. A caller that passes back the cursors each call returns
// (the wrapping-key check does, at every recheck) walks every row of every
// store over successive calls; a store row that neither window of a call
// reaches is not seen by that call. Each query ends after
// sealedKeySampleQueryTimeout, an error.
const (
	sealedKeySampleWindow       = 64
	sealedKeySampleWalkWindow   = 256
	sealedKeySampleSeedWindow   = 4
	sealedKeySampleQueryTimeout = 5 * time.Second
	// liveTableKeyPrefixChars is how much of a live table's seed metadata is
	// kept: its members "version" and "key" precede the encrypted "seed"
	// (liveTablePrivateMetadata in pkg/api), and a wrapped key is far smaller.
	// What the database reads to produce that prefix differs: PostgreSQL
	// detoasts only a leading slice of a TOASTed value, but SQLite's substr
	// loads the whole TEXT value first, so on SQLite each run live table row
	// read costs its whole seed metadata (about 1 MiB at most) and a call reads
	// up to 2*sealedKeySampleSeedWindow of them (about 8 MiB). Project live
	// table instances hold no seed, only the key.
	liveTableKeyPrefixChars = 4096
	// sealedKeySampleMaxWalkWindow bounds a request's WalkWindow, and the
	// seed walk windows bound it for run live tables: on PostgreSQL a row read
	// costs its 4 KiB prefix, on SQLite its whole seed metadata (about 1 MiB at
	// most, one row at a time).
	sealedKeySampleMaxWalkWindow          = 4096
	sealedKeySampleSeedWalkWindowPostgres = 256
	sealedKeySampleSeedWalkWindowSQLite   = 16
)

// SealedKeySampleStores is how many stores SampleSealedKeys reads, one query
// each, and SealedKeySampleTimeout bounds a whole call: every query ends
// after its own timeout.
const (
	SealedKeySampleStores  = 8
	SealedKeySampleTimeout = SealedKeySampleStores * sealedKeySampleQueryTimeout
)

// SealedKeySampleCursors is, for each store with a walking window, where the
// next call's window starts: the primary key of the last row the previous
// window read. A store with no cursor starts at the beginning of its index.
type SealedKeySampleCursors map[SealedKeySource][]string

// SealedKeySampleRequest is what SampleSealedKeys reads.
type SealedKeySampleRequest struct {
	// PerSource is the most keys kept from each store.
	PerSource int
	// Cursors are the cursors a previous call returned; nil starts every
	// walking window at the beginning.
	Cursors SealedKeySampleCursors
	// First stops at the first store whose windows hold a key: enough to learn
	// that the installation holds sealed data.
	First bool
	// WalkWindow, when larger than a store's walking window, replaces it (at
	// most sealedKeySampleMaxWalkWindow rows), so a caller that walks every
	// store to its end takes fewer calls. Run live tables read at most
	// sealedKeySampleSeedWalkWindowPostgres rows on PostgreSQL and
	// sealedKeySampleSeedWalkWindowSQLite on SQLite. The tail windows are
	// unchanged.
	WalkWindow int
}

// SealedKeySampleSet is what SampleSealedKeys found, and where each walking
// window resumes at the next call.
type SealedKeySampleSet struct {
	Samples []SealedKeySample
	Cursors SealedKeySampleCursors
	// Ended lists the stores this call read whose walk ended: the walking
	// window reached the end of the store's index (it has no cursor in
	// Cursors, so the next call starts it over), or the store has no walking
	// window (protected-source sessions, whose one window is all it reads). A
	// caller that started every walk at the beginning (nil cursors) and passed
	// back the cursors of each call has read every row of a store once the
	// store is listed here. A store a First call did not reach is not listed.
	Ended []SealedKeySource
}

// sealedKeySampleQuery is one store's sampling query. Its arguments, in
// order, are: the current time (sessions), or the walking window's cursor
// (one value per key column); then the window sizes.
type sealedKeySampleQuery struct {
	source SealedKeySource
	sql    string
	// window is the tail window's size (the only window of sessions), and
	// walkWindow the walking window's (0: the store has none).
	window, walkWindow int
	// keyColumns is the number of primary-key columns of the cursor.
	keyColumns int
	// table names the table and indexes the index each window is read
	// through, walking window first ("pk": the primary key), for the plan
	// tests.
	table   string
	indexes []string
	// now marks a query whose first argument is the current time.
	now  bool
	scan func(row capacityRowScanner) (sealedKeySampleRow, error)
}

// sealedKeySampleRow is one row of a sampling query: the window it came from
// (0 walking, 1 tail), its position in the walking window's key order, its
// primary key, and the keys it holds.
type sealedKeySampleRow struct {
	walking bool
	pos     int64
	key     []string
	samples []SealedKeySample
}

func (q sealedKeySampleQuery) args(now time.Time, perSource int, cursor []string) []any {
	window := max(q.window, perSource)
	if q.now {
		return []any{now, window}
	}
	var args []any
	if q.walkWindow > 0 {
		for i := range q.keyColumns {
			value := ""
			if i < len(cursor) {
				value = cursor[i]
			}
			args = append(args, value)
		}
		args = append(args, max(q.walkWindow, perSource))
	}
	return append(args, window)
}

// encryptedSecretProvider is the only secret provider whose rows hold a key.
const encryptedSecretProvider = "encrypted_database"

// walkedSampleSQL is a store's sampling query: its walking window (key, in
// order, after the cursor) and its tail window (tailOrder), each a LIMIT
// read through an index, as one result, newest written first. columns are
// the selected expressions (with their aliases) and names their aliases;
// written is the column the newest are chosen by. Rows are filtered in Go:
// the walking window's last key is the next cursor, whether or not its row
// holds a key.
func walkedSampleSQL(table string, key []string, columns, names []string, written, tailOrder string) string {
	keyList := strings.Join(key, ", ")
	cursor := key[0] + " > ?"
	if len(key) > 1 {
		cursor = "(" + keyList + ") > (" + strings.TrimSuffix(strings.Repeat("?, ", len(key)), ", ") + ")"
	}
	inner := keyList + ", " + strings.Join(columns, ", ") + ", " + written + " AS written"
	outer := keyList + ", " + strings.Join(names, ", ") + ", written"
	return `SELECT part, pos, ` + keyList + `, ` + strings.Join(names, ", ") + ` FROM (
		SELECT 0 AS part, row_number() OVER (ORDER BY ` + keyList + `) AS pos, ` + outer + ` FROM (
			SELECT ` + inner + ` FROM ` + table + ` WHERE ` + cursor + ` ORDER BY ` + keyList + ` LIMIT ?) walk
		UNION ALL
		SELECT 1, 0, ` + outer + ` FROM (
			SELECT ` + inner + ` FROM ` + table + ` ORDER BY ` + tailOrder + ` LIMIT ?) tail
		) w ORDER BY written DESC, part, ` + keyList
}

// sealedKeySampleQueries are the stores SampleSealedKeys reads (see the
// bounds above).
func sealedKeySampleQueries() []sealedKeySampleQuery {
	head := func(row capacityRowScanner, key []string, rest ...any) (sealedKeySampleRow, error) {
		var part int
		var r sealedKeySampleRow
		targets := []any{&part, &r.pos}
		for i := range key {
			targets = append(targets, &key[i])
		}
		err := row.Scan(append(targets, rest...)...)
		r.walking, r.key = part == 0, key
		return r, err
	}
	secret := func(row capacityRowScanner) (sealedKeySampleRow, error) {
		var provider string
		var sample SealedKeySample
		key := make([]string, 2)
		r, err := head(row, key, &provider, &sample.Wrapped)
		sample.ID, sample.Name = key[0], key[1]
		if err == nil && provider == encryptedSecretProvider && sample.Wrapped != "" {
			r.samples = []SealedKeySample{sample}
		}
		return r, err
	}
	keyed := func(row capacityRowScanner) (sealedKeySampleRow, error) {
		var sample SealedKeySample
		key := make([]string, 1)
		r, err := head(row, key, &sample.Wrapped)
		sample.ID = key[0]
		if err == nil && sample.Wrapped != "" {
			r.samples = []SealedKeySample{sample}
		}
		return r, err
	}
	seeded := func(row capacityRowScanner) (sealedKeySampleRow, error) {
		var prefix string
		key := make([]string, 1)
		r, err := head(row, key, &prefix)
		if wrapped := sealedKeyOfSeedMetadata(prefix); err == nil && wrapped != "" {
			r.samples = []SealedKeySample{{ID: key[0], Wrapped: wrapped}}
		}
		return r, err
	}
	connection := func(columns ...string) func(row capacityRowScanner) (sealedKeySampleRow, error) {
		return func(row capacityRowScanner) (sealedKeySampleRow, error) {
			key := make([]string, 1)
			values := make([]string, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			r, err := head(row, key, targets...)
			if err != nil {
				return r, err
			}
			for i, column := range columns {
				if values[i] != "" {
					r.samples = append(r.samples, SealedKeySample{ID: key[0], Name: column, Wrapped: values[i]})
				}
			}
			return r, nil
		}
	}
	seedPrefix := `substr(seed_metadata, 1, ` + fmt.Sprint(liveTableKeyPrefixChars) + `) AS seed_prefix`
	return []sealedKeySampleQuery{
		{
			source: SealedKeyProjectSecret, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 2, scan: secret,
			table: "project_secrets", indexes: []string{"pk", "idx_project_secrets_project_updated"},
			sql: walkedSampleSQL("project_secrets", []string{"project_id", "secret_name"},
				[]string{"provider", "wrapped_key_json"}, []string{"provider", "wrapped_key_json"},
				"updated_at", "project_id DESC, updated_at DESC"),
		},
		{
			source: SealedKeyApplicationSecret, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 2, scan: secret,
			table: "application_secrets", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("application_secrets", []string{"application_id", "secret_name"},
				[]string{"provider", "wrapped_key_json"}, []string{"provider", "wrapped_key_json"},
				"updated_at", "application_id DESC, secret_name DESC"),
		},
		{
			// The newest-expiring unexpired sessions; the table holds at most
			// 128 rows (capacity_slot), all sealed within a session's lifetime.
			source: SealedKeyProtectedSourceSession, window: sealedKeySampleWindow, now: true,
			table: "protected_source_secret_sessions", indexes: []string{"idx_protected_source_secret_sessions_expiry"},
			sql: `SELECT 1 AS part, 0 AS pos, id, project_id, actor_subject, wrapped_key_json, expires_at FROM (
				SELECT id, project_id, actor_subject, wrapped_key_json, expires_at FROM protected_source_secret_sessions
				WHERE expires_at > ? ORDER BY expires_at DESC LIMIT ?) w
				ORDER BY expires_at DESC, id`,
			scan: func(row capacityRowScanner) (sealedKeySampleRow, error) {
				var sample SealedKeySample
				key := make([]string, 1)
				r, err := head(row, key, &sample.ProjectID, &sample.Actor, &sample.Wrapped, &sample.ExpiresAt)
				sample.ID = key[0]
				if err == nil && sample.Wrapped != "" {
					r.samples = []SealedKeySample{sample}
				}
				return r, err
			},
		},
		{
			// A business key is sealed once, when its project first needs it.
			source: SealedKeyBusinessKey, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 1, scan: keyed,
			table: "business_key_project_keys", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("business_key_project_keys", []string{"project_id"},
				[]string{"wrapped_key"}, []string{"wrapped_key"}, "created_at", "project_id DESC"),
		},
		{
			// Only a prefix of the seed metadata; rows without a key are
			// dropped in Go (sealedKeyOfSeedMetadata). The key is sealed when
			// the table is created; later checkpoints do not seal it again.
			source: SealedKeyRunLiveTable, window: sealedKeySampleSeedWindow, walkWindow: sealedKeySampleSeedWindow, keyColumns: 1, scan: seeded,
			table: "live_tables", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("live_tables", []string{"id"},
				[]string{seedPrefix}, []string{"seed_prefix"}, "created_at", "id DESC"),
		},
		{
			source: SealedKeyProjectLiveTable, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 1, scan: seeded,
			table: "project_live_table_instances", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("project_live_table_instances", []string{"id"},
				[]string{seedPrefix}, []string{"seed_prefix"}, "created_at", "id DESC"),
		},
		{
			source: SealedKeyClusterConnection, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 1,
			scan:  connection(SealedKeyClientSecret, SealedKeyStaticToken, SealedKeyAWSSecretKey, SealedKeyAWSExternalID),
			table: "cluster_connections", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("cluster_connections", []string{"id"},
				[]string{"COALESCE(client_secret_wrapped_key, '') AS client_secret", "COALESCE(static_token_wrapped_key, '') AS static_token",
					"COALESCE(aws_secret_key_wrapped_key, '') AS aws_secret_key", "COALESCE(aws_external_id_wrapped_key, '') AS aws_external_id"},
				[]string{"client_secret", "static_token", "aws_secret_key", "aws_external_id"}, "updated_at", "id DESC"),
		},
		{
			source: SealedKeyCloudConnection, window: sealedKeySampleWindow, walkWindow: sealedKeySampleWalkWindow, keyColumns: 1,
			scan:  connection(SealedKeyClientSecret, SealedKeyAWSSecretKey, SealedKeyAWSExternalID),
			table: "cloud_connections", indexes: []string{"pk", "pk"},
			sql: walkedSampleSQL("cloud_connections", []string{"id"},
				[]string{"COALESCE(client_secret_wrapped_key, '') AS client_secret",
					"COALESCE(aws_secret_key_wrapped_key, '') AS aws_secret_key", "COALESCE(aws_external_id_wrapped_key, '') AS aws_external_id"},
				[]string{"client_secret", "aws_secret_key", "aws_external_id"}, "updated_at", "id DESC"),
		},
	}
}

// SampleSealedKeys returns, for each store that keeps a data key wrapped by
// the installation's wrapping key, at most request.PerSource wrapped keys:
// encrypted project and application secrets, unexpired protected-source
// sessions, business keys, run and project live tables holding a key, and
// cluster and cloud connection credentials; and where each store's walking
// window resumes. It only reads. Each store is one query over at most two
// bounded windows of its rows (see sealedKeySampleWindow), of which the
// newest holding a key are returned, each query bounded by
// sealedKeySampleQueryTimeout (a whole call by SealedKeySampleTimeout).
func (s *SQLiteStore) SampleSealedKeys(ctx context.Context, request SealedKeySampleRequest) (SealedKeySampleSet, error) {
	var set SealedKeySampleSet
	if s == nil || s.db == nil {
		return set, errors.New("sealed key sampling needs a store")
	}
	if request.PerSource <= 0 {
		return set, nil
	}
	now := time.Now().UTC()
	set.Cursors = SealedKeySampleCursors{}
	for _, query := range sealedKeySampleQueries() {
		if err := ctx.Err(); err != nil {
			return SealedKeySampleSet{}, err
		}
		query.walkWindow = sealedKeySampleWalkWindowFor(query, request.WalkWindow, s.db.dialect)
		found, next, err := s.sampleSealedKeys(ctx, query, now, request.PerSource, request.Cursors[query.source])
		if err != nil {
			return SealedKeySampleSet{}, fmt.Errorf("sample the %s store: %w", strings.ReplaceAll(string(query.source), "_", " "), err)
		}
		if next != nil {
			set.Cursors[query.source] = next
		} else {
			set.Ended = append(set.Ended, query.source)
		}
		set.Samples = append(set.Samples, found...)
		if request.First && len(set.Samples) > 0 {
			break
		}
	}
	return set, nil
}

// sealedKeySampleWalkWindowFor is query's walking window for a request whose
// WalkWindow is requested (see SealedKeySampleRequest.WalkWindow).
func sealedKeySampleWalkWindowFor(query sealedKeySampleQuery, requested int, dialect storeDialect) int {
	if query.walkWindow == 0 {
		return 0
	}
	limit := sealedKeySampleMaxWalkWindow
	if query.source == SealedKeyRunLiveTable {
		limit = sealedKeySampleSeedWalkWindowSQLite
		if dialect == storeDialectPostgres {
			limit = sealedKeySampleSeedWalkWindowPostgres
		}
	}
	return max(query.walkWindow, min(requested, limit))
}

// sampleSealedKeys runs one store's query and keeps at most perSource of the
// keys it returns, newest first, each row once; next is where its walking
// window resumes (nil: at the beginning).
func (s *SQLiteStore) sampleSealedKeys(ctx context.Context, query sealedKeySampleQuery, now time.Time, perSource int, cursor []string) (samples []SealedKeySample, next []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, sealedKeySampleQueryTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, query.sql, query.args(now, perSource, cursor)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	walked, last := 0, int64(0)
	// Every row is read: the walking window's last key is the next cursor.
	for rows.Next() {
		row, err := query.scan(rows)
		if err != nil {
			return nil, nil, err
		}
		if row.walking {
			walked++
			if row.pos > last {
				last, next = row.pos, row.key
			}
		}
		id := strings.Join(row.key, "\x00")
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, sample := range row.samples {
			if len(samples) < perSource {
				sample.Source = query.source
				samples = append(samples, sample)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if query.walkWindow == 0 || walked < max(query.walkWindow, perSource) {
		// The walking window reached the end of the index: the next starts
		// over.
		next = nil
	}
	return samples, next, nil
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
