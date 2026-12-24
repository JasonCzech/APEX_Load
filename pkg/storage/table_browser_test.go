package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage/schemacatalog"
)

func newTableBrowserStore(t *testing.T) *SQLiteStore {
	t.Helper()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "browse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestTableBrowserSQLite(t *testing.T) {
	exerciseTableBrowser(t, newTableBrowserStore(t))
}

// The secret strings seeded below must never appear in anything the browser
// returns.
var tableBrowserSecrets = []string{
	"CIPHER-project-secret", "WRAPPED-data-key",
	"sk-live-agent-credential", "hash-of-session-token", "WEBHOOK-api-token", "HMAC-raw-key", "DIGEST-raw-key",
}

func seedTableBrowser(t *testing.T, s *SQLiteStore) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for index := 1; index <= 5; index++ {
		exec(`INSERT INTO domains (id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			fmt.Sprintf("browse-d%d", index), fmt.Sprintf("Domain %d", index), strings.Repeat("x", 3000*index), now, now)
		exec(`INSERT INTO project_secrets (project_id, secret_name, provider, ciphertext, wrapped_key_json, created_at, updated_at, created_by, bound_values_json)
			VALUES (?, ?, 'local', ?, ?, ?, ?, 'admin', ?)`,
			DefaultProjectID, fmt.Sprintf("SECRET_%d", index), "CIPHER-project-secret", `{"k":"WRAPPED-data-key"}`, now, now, `{"user":"BOUND-username-value"}`)
	}
	exec(`INSERT INTO users (id, subject, email, created_at, updated_at) VALUES ('browse-user', 'browse@example.test', 'browse@example.test', ?, ?)`, now, now)
	for index := 1; index <= 3; index++ {
		exec(`INSERT INTO local_auth_sessions (token_hash, user_id, session_epoch, created_at, expires_at) VALUES (?, 'browse-user', 0, ?, ?)`,
			fmt.Sprintf("hash-of-session-token-%d", index), now, now.Add(time.Hour))
	}
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('ai_agent_credentials', '{"api_key":"sk-live-agent-credential"}', ?)`, now)
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('system_settings', '{"webhook":{"api_token":"WEBHOOK-api-token"}}', ?)`, now)
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('security.validation_context_hmac_key.v1', 'HMAC-raw-key', ?)`, now)
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('telemetry_notification_digest_key:v1', 'DIGEST-raw-key', ?)`, now)
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('refseq:scripts', '42', ?)`, now)
	exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ('generator_drain_states', '{}', ?)`, now)
}

func exerciseTableBrowser(t *testing.T, s *SQLiteStore) {
	t.Helper()
	seedTableBrowser(t, s)
	ctx := context.Background()
	var browser TableBrowser = s
	var returned []any

	catalog, err := browser.BrowseCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	returned = append(returned, catalog)
	tables := map[string]BrowseTable{}
	for _, table := range catalog.Tables {
		tables[table.Name] = table
		if table.Domain == "" {
			t.Errorf("%s has no domain", table.Name)
		}
	}
	// Every table schemacatalog lists exists and is browsable.
	for _, domain := range schemacatalog.Domains {
		for _, name := range domain.Tables {
			if _, ok := tables[name]; !ok {
				t.Errorf("schemacatalog lists %s but the browser does not offer it", name)
			}
		}
	}
	column := func(table, name string) BrowseColumn {
		t.Helper()
		for _, c := range tables[table].Columns {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("%s.%s missing from the catalog", table, name)
		return BrowseColumn{}
	}
	if got := column("project_secrets", "ciphertext").Class; got != schemacatalog.ColumnRedacted {
		t.Errorf("project_secrets.ciphertext class = %s", got)
	}
	if got := column("app_settings", "value").Class; got != schemacatalog.ColumnConditional {
		t.Errorf("app_settings.value class = %s", got)
	}
	if got := tables["local_auth_sessions"].Paging; got != browsePagingOffset {
		t.Errorf("local_auth_sessions pages by %s; its primary key is a token hash", got)
	}
	if got := tables["test_history"].Paging; got != browsePagingOffset {
		t.Errorf("test_history (no primary key) pages by %s", got)
	}
	if got := tables["project_secrets"].PrimaryKey; strings.Join(got, ",") != "project_id,secret_name" {
		t.Errorf("project_secrets primary key = %v", got)
	}
	if ref := column("project_secrets", "project_id").References; ref == nil || ref.Table != "projects" || !ref.Declared || ref.Column != "id" {
		t.Errorf("project_secrets.project_id reference = %+v", ref)
	}
	// A logical reference (schemacatalog.LogicalRefs) is shown undeclared;
	// tests.timeslot_id has a foreign key since WP4.5.
	if ref := column("capacity_reservations", "scenario_id").References; ref == nil || ref.Table != "scenarios" || ref.Declared {
		t.Errorf("capacity_reservations.scenario_id reference = %+v", ref)
	}
	if ref := column("tests", "timeslot_id").References; ref == nil || ref.Table != "capacity_reservations" || !ref.Declared {
		t.Errorf("tests.timeslot_id reference = %+v", ref)
	}
	if !column("schema_migrations", "version").Filterable || column("project_secrets", "provider").Filterable {
		t.Error("filterable must mean an indexed text or integer column")
	}

	// Every table's statement runs on this backend: the first page and, for
	// keyed tables, a row detail lookup.
	for _, table := range catalog.Tables {
		page, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: table.Name, Limit: 1, Descending: table.Paging == browsePagingOffset})
		if err != nil {
			t.Errorf("browse %s: %v", table.Name, err)
			continue
		}
		returned = append(returned, page)
		if len(page.Rows) == 1 {
			if _, err := browser.BrowseTableRow(ctx, table.Name, page.Rows[0].Key); err != nil {
				t.Errorf("row detail %s: %v", table.Name, err)
			}
		}
	}

	// Composite primary key paging, both directions.
	for _, descending := range []bool{false, true} {
		var names []string
		cursor := ""
		for pages := 0; ; pages++ {
			if pages > 5 {
				t.Fatal("paging did not end")
			}
			page, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "project_secrets", Cursor: cursor, Limit: 2, Descending: descending,
				FilterColumn: "project_id", FilterValue: DefaultProjectID})
			if err != nil {
				t.Fatal(err)
			}
			returned = append(returned, page)
			nameIndex := indexOf(page.Columns, "secret_name")
			for _, row := range page.Rows {
				names = append(names, *row.Cells[nameIndex].Value)
				cipher := row.Cells[indexOf(page.Columns, "ciphertext")]
				if !cipher.Redacted || cipher.Value != nil || cipher.Bytes != int64(len("CIPHER-project-secret")) {
					t.Errorf("ciphertext cell = %+v", cipher)
				}
				// Bound values are the secret's plain companions (a user name
				// beside a password); the secret store keeps them in clear.
				if bound := row.Cells[indexOf(page.Columns, "bound_values_json")]; bound.Value == nil {
					t.Errorf("bound_values_json cell = %+v", bound)
				}
			}
			if !page.HasMore {
				break
			}
			cursor = page.NextCursor
		}
		want := []string{"SECRET_1", "SECRET_2", "SECRET_3", "SECRET_4", "SECRET_5"}
		if descending {
			sort.Sort(sort.Reverse(sort.StringSlice(want)))
		}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Errorf("descending=%v pages = %v, want %v", descending, names, want)
		}
	}

	// Long values are cut in lists and returned in full in the row detail.
	page, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "domains", FilterColumn: "id", FilterValue: "browse-d5"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("filtered domains rows = %d", len(page.Rows))
	}
	description := page.Rows[0].Cells[indexOf(page.Columns, "description")]
	if !description.Truncated || len(*description.Value) != BrowseListCellChars || description.Bytes != 15000 {
		t.Errorf("list description cell = truncated %v, %d chars, %d bytes", description.Truncated, len(*description.Value), description.Bytes)
	}
	detail, err := browser.BrowseTableRow(ctx, "domains", page.Rows[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	if full := detail.Row.Cells[indexOf(detail.Columns, "description")]; full.Truncated || len(*full.Value) != 15000 {
		t.Errorf("detail description = truncated %v, %d chars", full.Truncated, len(*full.Value))
	}

	// A page may ask for longer values, up to the detail length; redacted
	// columns are still only sized.
	long, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "domains", FilterColumn: "id", FilterValue: "browse-d5", CellChars: BrowseDetailCellChars})
	if err != nil {
		t.Fatal(err)
	}
	if full := long.Rows[0].Cells[indexOf(long.Columns, "description")]; full.Truncated || len(*full.Value) != 15000 {
		t.Errorf("CellChars page description = truncated %v, %d chars", full.Truncated, len(*full.Value))
	}
	short, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "domains", FilterColumn: "id", FilterValue: "browse-d5", CellChars: 100})
	if err != nil {
		t.Fatal(err)
	}
	if cut := short.Rows[0].Cells[indexOf(short.Columns, "description")]; !cut.Truncated || len(*cut.Value) != 100 || cut.Bytes != 15000 {
		t.Errorf("CellChars 100 description = truncated %v, %d chars, %d bytes", cut.Truncated, len(*cut.Value), cut.Bytes)
	}
	longSecrets, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "project_secrets", CellChars: BrowseDetailCellChars, Limit: BrowseMaxPageSize})
	if err != nil {
		t.Fatal(err)
	}
	returned = append(returned, longSecrets)
	for _, row := range longSecrets.Rows {
		if cipher := row.Cells[indexOf(longSecrets.Columns, "ciphertext")]; !cipher.Redacted || cipher.Value != nil {
			t.Errorf("CellChars ciphertext cell = %+v", cipher)
		}
	}
	secretsShape, err := s.browseShape(ctx, "project_secrets")
	if err != nil {
		t.Fatal(err)
	}
	if statement, _ := (browsePlan{shape: secretsShape, dialect: s.db.dialect, cellChars: BrowseDetailCellChars, limit: 1}).sql(); strings.Contains(statement, `CAST("ciphertext" AS TEXT), 1`) || strings.Contains(statement, `left("ciphertext"`) {
		t.Errorf("project_secrets statement reads its ciphertext: %s", statement)
	}
	// A page whose values pass MaxBytes stops instead of holding them.
	if _, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "domains", CellChars: BrowseDetailCellChars, MaxBytes: 20000}); !errors.Is(err, ErrBrowseTooLarge) {
		t.Errorf("MaxBytes 20000 over 45000 description bytes: err = %v, want ErrBrowseTooLarge", err)
	}
	if page, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "domains", CellChars: BrowseDetailCellChars, MaxBytes: 1 << 20}); err != nil || len(page.Rows) < 5 {
		t.Errorf("MaxBytes 1 MiB: %d rows, err %v", len(page.Rows), err)
	}

	// A token-hash primary key pages by offset and never reaches the client.
	sessions, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "local_auth_sessions", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	returned = append(returned, sessions)
	if len(sessions.Rows) != 2 || !sessions.HasMore {
		t.Fatalf("sessions page = %d rows, has_more %v", len(sessions.Rows), sessions.HasMore)
	}
	rest, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "local_auth_sessions", Limit: 2, Cursor: sessions.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Rows) != 1 || rest.HasMore {
		t.Fatalf("second sessions page = %d rows, has_more %v", len(rest.Rows), rest.HasMore)
	}
	sessionDetail, err := browser.BrowseTableRow(ctx, "local_auth_sessions", rest.Rows[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	returned = append(returned, sessionDetail)
	if cell := sessionDetail.Row.Cells[indexOf(sessionDetail.Columns, "token_hash")]; !cell.Redacted {
		t.Errorf("token_hash detail cell = %+v", cell)
	}

	// An offset-paged table never reads or orders by its redacted key.
	sessionsShape, err := s.browseShape(ctx, "local_auth_sessions")
	if err != nil {
		t.Fatal(err)
	}
	statement, _ := browsePlan{shape: sessionsShape, dialect: s.db.dialect, cellChars: 10, limit: 1}.sql()
	// Its size is selected (that is all a redacted cell shows); its value is not.
	if strings.Contains(statement, `AS "__browse_k`) || strings.Contains(statement, `left("token_hash"`) ||
		strings.Contains(statement, `substr(CAST("token_hash"`) || strings.Contains(statement, `ORDER BY "token_hash"`) {
		t.Errorf("local_auth_sessions statement reads its token hash: %s", statement)
	}

	// app_settings values are withheld for every key not known to be safe.
	settings, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "app_settings"})
	if err != nil {
		t.Fatal(err)
	}
	returned = append(returned, settings)
	shown := map[string]bool{}
	for _, row := range settings.Rows {
		key := *row.Cells[indexOf(settings.Columns, "key")].Value
		value := row.Cells[indexOf(settings.Columns, "value")]
		shown[key] = value.Value != nil
		if value.Value == nil && !value.Redacted {
			t.Errorf("app_settings %s value = %+v", key, value)
		}
	}
	if !shown["refseq:scripts"] || !shown["generator_drain_states"] || shown["system_settings"] || shown["ai_agent_credentials"] || shown["security.validation_context_hmac_key.v1"] || shown["telemetry_notification_digest_key:v1"] {
		t.Errorf("app_settings values shown = %v", shown)
	}

	// Rejected requests.
	for name, query := range map[string]BrowseRowsQuery{
		"filter on an unindexed column":  {Table: "project_secrets", FilterColumn: "provider", FilterValue: "local"},
		"filter on a redacted column":    {Table: "local_auth_sessions", FilterColumn: "token_hash", FilterValue: "x"},
		"filter on a missing column":     {Table: "domains", FilterColumn: "nope", FilterValue: "x"},
		"text into an integer column":    {Table: "schema_migrations", FilterColumn: "version", FilterValue: "1 OR 1=1"},
		"oversized page":                 {Table: "domains", Limit: BrowseMaxPageSize + 1},
		"values longer than the detail":  {Table: "domains", CellChars: BrowseDetailCellChars + 1},
		"garbage cursor":                 {Table: "domains", Cursor: "%%%"},
		"offset cursor on a keyed table": {Table: "domains", Cursor: browsePosition{Offset: intPointer(3)}.encode()},
		"key cursor on an offset table":  {Table: "local_auth_sessions", Cursor: browsePosition{Key: browseKey("x")}.encode()},
		"offset past the cap":            {Table: "local_auth_sessions", Cursor: browsePosition{Offset: intPointer(BrowseMaxOffset + 1)}.encode()},
	} {
		if _, err := browser.BrowseTableRows(ctx, query); !errors.Is(err, ErrBrowseInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrBrowseInvalidQuery", name, err)
		}
	}
	for _, table := range []string{"nope", `domains"; DROP TABLE domains; --`, "sqlite_master", "pg_class"} {
		if _, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: table}); !errors.Is(err, ErrBrowseUnknownTable) {
			t.Errorf("table %q: err = %v, want ErrBrowseUnknownTable", table, err)
		}
	}
	if _, err := browser.BrowseTableRow(ctx, "domains", browsePosition{Key: browseKey("no-such-domain")}.encode()); !errors.Is(err, ErrBrowseRowNotFound) {
		t.Errorf("missing row: err = %v", err)
	}
	// The ledger of a fresh database holds the baseline plus applied
	// migrations; add rows below it so its integer key has pages to walk
	// (the store is not reopened).
	expectedVersions := []string{}
	for version := 1; version <= 24; version++ {
		if _, err := s.db.Exec(`INSERT INTO schema_migrations (version, name, fingerprint, applied_at) VALUES (?, ?, ?, ?)`,
			version, fmt.Sprintf("browse-fixture-%d", version), "fixture", time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		expectedVersions = append(expectedVersions, fmt.Sprint(version))
	}
	for _, release := range schemaReleasesFor(storeDialectSQLite) {
		expectedVersions = append(expectedVersions, fmt.Sprint(release.Version))
	}
	if rows, err := browser.BrowseTableRows(ctx, BrowseRowsQuery{Table: "schema_migrations", FilterColumn: "version", FilterValue: "1"}); err != nil || len(rows.Rows) != 1 {
		t.Errorf("integer filter: %d rows, err %v", len(rows.Rows), err)
	}

	// Integer keys page in numeric order, both ways.
	versions := collectBrowseColumn(t, browser, BrowseRowsQuery{Table: "schema_migrations", Limit: 7}, "version")
	reversed := collectBrowseColumn(t, browser, BrowseRowsQuery{Table: "schema_migrations", Limit: 7, Descending: true}, "version")
	if len(versions) != len(expectedVersions) || len(reversed) != len(versions) {
		t.Fatalf("schema_migrations paged %d rows ascending, %d descending", len(versions), len(reversed))
	}
	for index := range versions {
		if versions[index] != expectedVersions[index] || reversed[index] != expectedVersions[len(versions)-1-index] {
			t.Fatalf("integer key order broken at %d: ascending %v, descending %v", index, versions, reversed)
		}
	}

	// A query whose deadline has passed, or whose request went away, is
	// reported as stopped.
	cancelled, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if _, err := browser.BrowseTableRows(cancelled, BrowseRowsQuery{Table: "domains"}); !errors.Is(err, ErrBrowseTimeout) {
		t.Errorf("cancelled context: err = %v, want ErrBrowseTimeout", err)
	}
	// A query whose deadline has passed is reported as a timeout.
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := browser.BrowseTableRows(expired, BrowseRowsQuery{Table: "domains"}); !errors.Is(err, ErrBrowseTimeout) {
		t.Errorf("expired context: err = %v, want ErrBrowseTimeout", err)
	}

	encoded, err := json.Marshal(returned)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range tableBrowserSecrets {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("browser output contains %q", secret)
		}
	}
}

func indexOf(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

func intPointer(value int) *int { return &value }

func browseKey(values ...string) []*string {
	out := make([]*string, len(values))
	for index := range values {
		out[index] = &values[index]
	}
	return out
}

// collectBrowseColumn pages a whole table and returns one column's values.
func collectBrowseColumn(t *testing.T, browser TableBrowser, query BrowseRowsQuery, column string) []string {
	t.Helper()
	var values []string
	for pages := 0; ; pages++ {
		if pages > 1000 {
			t.Fatal("paging did not end")
		}
		page, err := browser.BrowseTableRows(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		index := indexOf(page.Columns, column)
		for _, row := range page.Rows {
			value := "<NULL>"
			if row.Cells[index].Value != nil {
				value = *row.Cells[index].Value
			}
			values = append(values, value)
		}
		if !page.HasMore {
			return values
		}
		query.Cursor = page.NextCursor
	}
}

// SQLite lets a TEXT primary key hold NULL. Such a row pages in its place,
// does not stand in for the row keyed ”, and cannot be opened by key.
func TestTableBrowserNullTextKeySQLite(t *testing.T) {
	store := newTableBrowserStore(t)
	now := time.Now().UTC()
	for _, id := range []any{nil, "", nil, "x1", nil, "x2"} {
		if _, err := store.db.Exec(`INSERT INTO domains (id, name, created_at, updated_at) VALUES (?, 'n', ?, ?)`, id, now, now); err != nil {
			t.Fatal(err)
		}
	}
	got := collectBrowseColumn(t, store, BrowseRowsQuery{Table: "domains", Limit: 1}, "id")
	if strings.Join(got, ",") != "<NULL>,<NULL>,<NULL>,,default,x1,x2" {
		t.Fatalf("ascending ids = %q", got)
	}
	got = collectBrowseColumn(t, store, BrowseRowsQuery{Table: "domains", Limit: 1, Descending: true}, "id")
	if strings.Join(got, ",") != "x2,x1,default,,<NULL>,<NULL>,<NULL>" {
		t.Fatalf("descending ids = %q", got)
	}
	for _, limit := range []int{2, 3} {
		if got := collectBrowseColumn(t, store, BrowseRowsQuery{Table: "domains", Limit: limit}, "id"); len(got) != 7 {
			t.Fatalf("limit %d ascending = %q", limit, got)
		}
		if got := collectBrowseColumn(t, store, BrowseRowsQuery{Table: "domains", Limit: limit, Descending: true}, "id"); len(got) != 7 {
			t.Fatalf("limit %d descending = %q", limit, got)
		}
	}
	page, err := store.BrowseTableRows(context.Background(), BrowseRowsQuery{Table: "domains", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BrowseTableRow(context.Background(), "domains", page.Rows[0].Key); !errors.Is(err, ErrBrowseInvalidQuery) {
		t.Fatalf("detail of the NULL-keyed row: err = %v", err)
	}
}

// TestTableBrowserNeverShowsSecretShapedColumns pins which secret-looking
// columns the browser shows. A column whose name looks like secret material is
// redacted unless it is listed here after review; relaxing the policy, or a
// migration adding such a column that the policy lets through, fails this test.
func TestTableBrowserNeverShowsSecretShapedColumns(t *testing.T) {
	store := newTableBrowserStore(t)
	catalog, err := store.BrowseCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	secretShaped := regexp.MustCompile(`(?i)cipher|wrapped|_enc$|password|secret|token|credential|private_key|api_key|nonce|_hash$|encryption|checkpoint`)
	// Reviewed: these describe or digest secret material without holding it.
	reviewedVisible := map[string]bool{
		"application_secret_provider_metadata.secret_name": true, "application_secrets.secret_name": true,
		"project_secret_provider_metadata.secret_name": true, "project_secrets.secret_name": true,
		"cloud_connections.credential_env_var": true, "cluster_connections.client_secret_env_var": true,
		"cluster_connections.aws_credential_mode": true, "confluence_connections.token_secret_name": true,
		"elk_connections.api_key_secret_name": true, "elk_connections.password_secret_name": true,
		"elk_connections.username_secret_name": true, "github_connections.token_type": true,
		"execution_targets.reverse_token_expires_at": true, "execution_targets.reverse_previous_token_valid_until": true,
		"local_auth_sessions.expires_at": true,
		// Content digests identify data; they unlock nothing.
		"execution_plan_approvals.plan_content_hash": true, "github_script_links.content_hash": true,
		"script_debug_runs.script_content_hash": true,
		"live_table_journal.payload_hash":       true, "live_tables.checkpoint_hash": true,
		"live_tables.initial_checkpoint_hash": true, "monitor_collection_leases.identity_hash": true,
		"monitor_collection_leases.scope_hash": true, "monitor_management_polls.identity_hash": true,
		"monitor_management_polls.scope_hash": true, "project_live_table_instances.checkpoint_hash": true,
		"project_live_table_instances.initial_checkpoint_hash": true, "project_live_table_journal.payload_hash": true,
		"run_rendezvous.snapshot_hash":    true,
		"live_tables.checkpoint_revision": true, "project_live_table_instances.checkpoint_revision": true,
		"tests.telemetry_checkpoint_revision": true,
		// Algorithm and key IDs of the envelope, no key bytes.
		"bruno_source_artifacts.encryption_json": true,
		// Counters and coverage cursors.
		"tests.telemetry_checkpoint_json": true,
	}
	var unexpected []string
	for _, table := range catalog.Tables {
		for _, column := range table.Columns {
			name := table.Name + "." + column.Name
			if !secretShaped.MatchString(column.Name) || column.Class != schemacatalog.ColumnVisible {
				delete(reviewedVisible, name)
				continue
			}
			if !reviewedVisible[name] {
				unexpected = append(unexpected, name)
			}
			delete(reviewedVisible, name)
		}
	}
	if len(unexpected) > 0 {
		t.Errorf("secret-shaped columns the browser would show (redact them in schemacatalog or review and list them here):\n%s", strings.Join(unexpected, "\n"))
	}
	if len(reviewedVisible) > 0 {
		t.Errorf("reviewed columns no longer exist or are no longer visible; prune them: %v", reviewedVisible)
	}
	// Known secret material stays withheld whatever its name: every hand-listed
	// redaction, and these pins, which stay even if the list loses an entry.
	pinned := []string{}
	for _, ref := range schemacatalog.RedactedColumns() {
		pinned = append(pinned, ref.Table+"."+ref.Column)
	}
	for _, name := range append(pinned, []string{
		"project_secrets.ciphertext", "project_secrets.wrapped_key_json",
		"application_secrets.ciphertext", "application_secrets.wrapped_key_json",
		"protected_source_secret_sessions.ciphertext", "protected_source_secret_sessions.wrapped_key_json",
		"cluster_connections.static_token_ciphertext", "cluster_connections.client_secret_wrapped_key",
		"cloud_connections.aws_secret_key_ciphertext", "business_key_project_keys.wrapped_key",
		"github_connections.access_token_enc", "github_connections.refresh_token_enc",
		"local_auth_credentials.password_hash", "local_auth_sessions.token_hash", "service_accounts.key_hash",
		"entra_login_attempts.state_hash", "entra_login_attempts.browser_hash", "entra_login_attempts.nonce", "entra_login_attempts.verifier",
		"entra_sessions.token_hash", "user_directory_memberships.external_id",
		"monitoring_collectors.token_hash", "deployment_leases.token_hash", "execution_targets.reverse_token_hash",
		"tests.continuity_checkpoint_json", "app_settings.value", "live_tables.seed_metadata",
		"live_tables.checkpoint_payload", "project_live_table_journal.payload", "script_recordings.correlation_observations_json", "rca_analyses.payload",
		"replay_session_leases.owner_token", "grafana_import_sessions.claim_token",
		"live_table_journal.payload", "project_live_table_instances.seed_metadata",
		"project_live_table_instances.checkpoint_payload", "project_live_table_operator_receipts.outcome",
	}...) {
		parts := strings.SplitN(name, ".", 2)
		found := false
		for _, table := range catalog.Tables {
			if table.Name != parts[0] {
				continue
			}
			for _, column := range table.Columns {
				if column.Name == parts[1] {
					found = true
					if column.Class == schemacatalog.ColumnVisible {
						t.Errorf("%s is visible", name)
					}
				}
			}
		}
		if !found {
			t.Errorf("%s is not in the schema; update this pin", name)
		}
	}
}
