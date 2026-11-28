package engine

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/fileasset"
)

func writeCSV(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := fileasset.RegisterRoot(dir); err != nil {
		t.Fatalf("register data root: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestNewDataProvider_CSV(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "users.csv", "username,password\nalice,pass1\nbob,pass2\n")

	dp, err := NewDataProvider([]dsl.DataSource{
		{Name: "users", Type: "csv", Path: path, FirstRowHeader: true, Strategy: "sequential"},
	})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	if !dp.HasSources() {
		t.Error("HasSources should be true")
	}
	names := dp.SourceNames()
	if len(names) != 1 || names[0] != "users" {
		t.Errorf("SourceNames = %v", names)
	}
}

func TestNewDataProvider_CSVStorageRef(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "users.csv", "username,password\nalice,pass1\n")
	ref := (&url.URL{Scheme: "file", Path: path}).String()

	dp, err := NewDataProvider([]dsl.DataSource{{
		Name: "users", Type: "csv", StorageRef: ref, FirstRowHeader: true, Strategy: "sequential",
	}})
	if err != nil {
		t.Fatalf("NewDataProvider CSV storage_ref: %v", err)
	}
	row := dp.GetRow("users", 0)
	if row["users.username"] != "alice" || row["users.password"] != "pass1" {
		t.Fatalf("storage_ref row = %#v", row)
	}
}

func TestNewDataProvider_CSVStorageRefRejectsOutsideAllowedRoots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.csv")
	if err := os.WriteFile(path, []byte("username\nalice\n"), 0o600); err != nil {
		t.Fatalf("write ungoverned CSV: %v", err)
	}
	ref := (&url.URL{Scheme: "file", Path: path}).String()

	_, err := NewDataProvider([]dsl.DataSource{{
		Name: "users", Type: "csv", StorageRef: ref, FirstRowHeader: true, Strategy: "sequential",
	}})
	if err == nil || !strings.Contains(err.Error(), "outside allowed roots") {
		t.Fatalf("ungoverned CSV storage_ref error = %v", err)
	}
}

func TestDataProvider_Sequential(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "id,name\n1,alice\n2,bob\n3,charlie\n")

	dp, err := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true, Strategy: "sequential"},
	})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	row1 := dp.GetRow("data", 0)
	if row1["data.id"] != "1" || row1["data.name"] != "alice" {
		t.Errorf("row1 = %v", row1)
	}

	row2 := dp.GetRow("data", 0)
	if row2["data.id"] != "2" || row2["data.name"] != "bob" {
		t.Errorf("row2 = %v", row2)
	}

	row3 := dp.GetRow("data", 0)
	if row3["data.id"] != "3" || row3["data.name"] != "charlie" {
		t.Errorf("row3 = %v", row3)
	}

	// Should wrap around
	row4 := dp.GetRow("data", 0)
	if row4["data.id"] != "1" {
		t.Errorf("row4 should wrap to first, got id=%q", row4["data.id"])
	}
}

func TestDataProvider_Unique(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "id\n1\n2\n3\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true, Strategy: "unique"},
	})

	row0 := dp.GetRow("data", 0)
	row1 := dp.GetRow("data", 1)
	row2 := dp.GetRow("data", 2)

	if row0["data.id"] != "1" {
		t.Errorf("vuser 0 should get row 0, got id=%q", row0["data.id"])
	}
	if row1["data.id"] != "2" {
		t.Errorf("vuser 1 should get row 1, got id=%q", row1["data.id"])
	}
	if row2["data.id"] != "3" {
		t.Errorf("vuser 2 should get row 2, got id=%q", row2["data.id"])
	}

	// Wraps around
	row3 := dp.GetRow("data", 3)
	if row3["data.id"] != "1" {
		t.Errorf("vuser 3 should wrap to row 0, got id=%q", row3["data.id"])
	}
}

func TestDataProvider_DistributedShardPartitionsDoNotOverlap(t *testing.T) {
	const assetName = "sha256-users.csv"
	source := dsl.DataSource{
		Name:           "data",
		Type:           "csv",
		StagedAsset:    assetName,
		FirstRowHeader: true,
	}
	assets := map[string][]byte{assetName: []byte("id\n0\n1\n2\n3\n4\n5\n")}

	for _, strategy := range []string{"sequential", "unique", "pop"} {
		t.Run(strategy, func(t *testing.T) {
			source.Strategy = strategy
			providers := make([]*DataProvider, 2)
			for ordinal := range providers {
				provider, err := NewShardedDataProviderWithAssets(
					[]dsl.DataSource{source},
					DataShardConfig{Ordinal: uint32(ordinal), Count: 2},
					assets,
				)
				if err != nil {
					t.Fatalf("new shard %d: %v", ordinal, err)
				}
				providers[ordinal] = provider
			}

			seen := [2]map[string]struct{}{{}, {}}
			for ordinal, provider := range providers {
				for localID := 0; localID < 3; localID++ {
					// Exercise the large disjoint runtime namespaces used by the
					// controller instead of assuming compact IDs.
					vuserID := ordinal*int(1<<31-1) + localID
					row := provider.GetRow("data", vuserID)
					if row == nil {
						t.Fatalf("shard %d row %d is nil", ordinal, localID)
					}
					seen[ordinal][row["data.id"]] = struct{}{}
				}
			}
			for value := range seen[0] {
				if _, duplicate := seen[1][value]; duplicate {
					t.Fatalf("row %q was selected by both shards: %#v", value, seen)
				}
			}

			if strategy == "pop" {
				if row := providers[0].GetRow("data", 99); row != nil {
					t.Fatalf("pop shard returned row after its partition was exhausted: %#v", row)
				}
			}
			for ordinal, provider := range providers {
				rows := provider.GetAllRows("data")
				values, ok := provider.GetColumnValues("data", "id")
				if !ok || len(rows) != 3 || len(values) != 3 {
					t.Fatalf("shard %d views = rows:%#v values:%#v ok:%v", ordinal, rows, values, ok)
				}
				for index := range rows {
					if rows[index]["id"] != values[index] {
						t.Fatalf("shard %d row/column view mismatch at %d: %#v vs %#v", ordinal, index, rows, values)
					}
				}
			}
		})
	}
}

func TestDataProvider_StagedAssetMustBePresent(t *testing.T) {
	_, err := NewShardedDataProviderWithAssets([]dsl.DataSource{{
		Name:           "data",
		Type:           "csv",
		StagedAsset:    "missing.csv",
		FirstRowHeader: true,
	}}, DataShardConfig{}, nil)
	if err == nil {
		t.Fatal("missing staged asset was accepted")
	}
}

func TestDataProvider_Pop(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "id\n1\n2\n3\n")

	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:           "data",
		Type:           "csv",
		Path:           path,
		FirstRowHeader: true,
		Strategy:       "pop",
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	row1 := dp.GetRow("data", 0)
	row2 := dp.GetRow("data", 99)
	row3 := dp.GetRow("data", 1)
	row4 := dp.GetRow("data", 2)

	if row1["data.id"] != "1" {
		t.Fatalf("first pop row id = %q, want 1", row1["data.id"])
	}
	if row2["data.id"] != "2" {
		t.Fatalf("second pop row id = %q, want 2", row2["data.id"])
	}
	if row3["data.id"] != "3" {
		t.Fatalf("third pop row id = %q, want 3", row3["data.id"])
	}
	if row4 != nil {
		t.Fatalf("expected pop source exhaustion to return nil, got %#v", row4)
	}
}

func TestDataProvider_Random(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "val\na\nb\nc\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true, Strategy: "random"},
	})

	seen := make(map[string]bool)
	for i := 0; i < 100; i++ {
		row := dp.GetRow("data", 0)
		seen[row["data.val"]] = true
	}

	// With 100 draws from 3 values, we should see all three
	if len(seen) < 2 {
		t.Errorf("random strategy should produce varied results, only got %v", seen)
	}
}

func TestDataProvider_AutoColumns(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "alice,pass1\nbob,pass2\n")

	dp, err := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: false, Strategy: "sequential"},
	})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	row := dp.GetRow("data", 0)
	if row["data.col_1"] != "alice" {
		t.Errorf("col_1 = %q, want %q", row["data.col_1"], "alice")
	}
	if row["data.col_2"] != "pass1" {
		t.Errorf("col_2 = %q, want %q", row["data.col_2"], "pass1")
	}
}

func TestDataProvider_ExplicitColumns(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "alice,pass1\nbob,pass2\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "users", Type: "csv", Path: path, Columns: []string{"username", "password"}, Strategy: "sequential"},
	})

	row := dp.GetRow("users", 0)
	if row["users.username"] != "alice" {
		t.Errorf("username = %q", row["users.username"])
	}
}

func TestDataProvider_TabDelimited(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.dat", "id\tname\n1\talice\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "dat", Path: path, FirstRowHeader: true, Strategy: "sequential"},
	})

	row := dp.GetRow("data", 0)
	if row["data.id"] != "1" || row["data.name"] != "alice" {
		t.Errorf("dat row = %v", row)
	}
}

func TestDataProvider_CustomDelimiter(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "id;name\n1;alice\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true, Delimiter: ";", Strategy: "sequential"},
	})

	row := dp.GetRow("data", 0)
	if row["data.id"] != "1" || row["data.name"] != "alice" {
		t.Errorf("custom delimiter row = %v", row)
	}
}

func TestDataProvider_AutoDelimiter(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{
		{
			Name:           "users",
			Type:           "csv",
			InlineData:     "username\tpassword\nalice\tpass1\nbob\tpass2\n",
			Delimiter:      "auto",
			FirstRowHeader: true,
			Strategy:       "sequential",
		},
	})
	if err != nil {
		t.Fatalf("NewDataProvider auto delimiter: %v", err)
	}

	row := dp.GetRow("users", 0)
	if row["users.username"] != "alice" || row["users.password"] != "pass1" {
		t.Fatalf("auto delimiter row = %#v", row)
	}
}

func TestDataProvider_DelimiterAliases(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{
		{
			Name:           "users",
			Type:           "csv",
			InlineData:     "username,password\nalice,pass1\n",
			Delimiter:      "comma",
			FirstRowHeader: true,
			Strategy:       "sequential",
		},
	})
	if err != nil {
		t.Fatalf("NewDataProvider comma delimiter: %v", err)
	}

	row := dp.GetRow("users", 0)
	if row["users.username"] != "alice" || row["users.password"] != "pass1" {
		t.Fatalf("comma delimiter row = %#v", row)
	}
}

func TestDataProvider_FileNotFound(t *testing.T) {
	_, err := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: "/nonexistent/file.csv"},
	})
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestDataProvider_EmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "empty.csv", "")

	_, err := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path},
	})
	if err == nil {
		t.Fatal("expected error for empty file")
	}
}

func TestDataProvider_HeaderOnly(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "header.csv", "id,name\n")

	_, err := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true},
	})
	if err == nil {
		t.Fatal("expected error for header-only file (no data rows)")
	}
}

func TestDataProvider_GetRow_UnknownSource(t *testing.T) {
	dp := &DataProvider{sources: make(map[string]*dataSource)}
	row := dp.GetRow("nonexistent", 0)
	if row != nil {
		t.Errorf("expected nil for unknown source, got %v", row)
	}
}

func TestDataProvider_NoSources(t *testing.T) {
	dp := &DataProvider{sources: make(map[string]*dataSource)}
	if dp.HasSources() {
		t.Error("HasSources should be false for empty provider")
	}
}

func TestDataProvider_DefaultStrategy(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "data.csv", "val\na\nb\n")

	dp, _ := NewDataProvider([]dsl.DataSource{
		{Name: "data", Type: "csv", Path: path, FirstRowHeader: true},
	})

	// Default should be sequential
	row := dp.GetRow("data", 0)
	if row["data.val"] != "a" {
		t.Errorf("default strategy should be sequential, got val=%q", row["data.val"])
	}
}

func TestDataProvider_InlineData(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{
		{
			Name:           "users",
			Type:           "csv",
			InlineData:     "username,password\nalice,pass1\nbob,pass2\n",
			FirstRowHeader: true,
			Strategy:       "sequential",
		},
	})
	if err != nil {
		t.Fatalf("NewDataProvider inline_data: %v", err)
	}

	row := dp.GetRow("users", 0)
	if row["users.username"] != "alice" || row["users.password"] != "pass1" {
		t.Fatalf("unexpected row: %#v", row)
	}
}

func TestDataProvider_InlineDataPreferredOverPath(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "users.csv", "username,password\nfile,source\n")

	dp, err := NewDataProvider([]dsl.DataSource{
		{
			Name:           "users",
			Type:           "csv",
			Path:           path,
			InlineData:     "username,password\ninline,source\n",
			FirstRowHeader: true,
		},
	})
	if err != nil {
		t.Fatalf("NewDataProvider inline preferred: %v", err)
	}

	row := dp.GetRow("users", 0)
	if row["users.username"] != "inline" {
		t.Fatalf("expected inline data to win, got %#v", row)
	}
}

func TestDataProvider_FileDataSourceInlineBase64(t *testing.T) {
	payload := []byte{0x00, 0x01, 'A', 'P', 'E', 'X'}
	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:       "payload",
		Type:       "file",
		InlineData: base64.StdEncoding.EncodeToString(payload),
		Encoding:   "base64",
		FileName:   "payload.bin",
	}})
	if err != nil {
		t.Fatalf("NewDataProvider file inline base64: %v", err)
	}
	got, ok := dp.GetFileContent("payload")
	if !ok {
		t.Fatal("expected file content")
	}
	if string(payload) != got {
		t.Fatalf("file content = %v, want %v", []byte(got), payload)
	}
	if row := dp.GetRow("payload", 0); row != nil {
		t.Fatalf("file data source should not be exposed as tabular rows: %#v", row)
	}
}

func TestDataProvider_FileDataSourceStorageRef(t *testing.T) {
	dir := t.TempDir()
	if err := fileasset.RegisterRoot(dir); err != nil {
		t.Fatalf("RegisterRoot: %v", err)
	}
	path := filepath.Join(dir, "upload.txt")
	if err := os.WriteFile(path, []byte("asset bytes"), 0o600); err != nil {
		t.Fatalf("write asset: %v", err)
	}
	ref := (&url.URL{Scheme: "file", Path: path}).String()
	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:       "upload",
		Type:       "file",
		StorageRef: ref,
		FileName:   "upload.txt",
	}})
	if err != nil {
		t.Fatalf("NewDataProvider file storage_ref: %v", err)
	}
	got, ok := dp.GetFileContent("upload")
	if !ok || got != "asset bytes" {
		t.Fatalf("file content = %q/%v, want asset bytes/true", got, ok)
	}
}

func TestDataProvider_FileDataSourceStorageRefRejectsOutsideAllowedRoots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("secret bytes"), 0o600); err != nil {
		t.Fatalf("write asset: %v", err)
	}
	ref := (&url.URL{Scheme: "file", Path: path}).String()

	_, err := NewDataProvider([]dsl.DataSource{{
		Name:       "secret",
		Type:       "file",
		StorageRef: ref,
		FileName:   "secret.txt",
	}})
	if err == nil {
		t.Fatal("expected file storage_ref outside allowed roots to fail")
	}
}

func TestDataProvider_FileDataSourceStorageRefRejectsSymlinkEscape(t *testing.T) {
	assetRoot := t.TempDir()
	if err := fileasset.RegisterRoot(assetRoot); err != nil {
		t.Fatalf("RegisterRoot: %v", err)
	}
	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsidePath, []byte("secret bytes"), 0o600); err != nil {
		t.Fatalf("write outside asset: %v", err)
	}
	linkPath := filepath.Join(assetRoot, "linked-secret.txt")
	if err := os.Symlink(outsidePath, linkPath); err != nil {
		t.Skipf("symlink not available: %v", err)
	}
	ref := (&url.URL{Scheme: "file", Path: linkPath}).String()

	_, err := NewDataProvider([]dsl.DataSource{{
		Name:       "linked_secret",
		Type:       "file",
		StorageRef: ref,
		FileName:   "linked-secret.txt",
	}})
	if err == nil {
		t.Fatal("expected symlink escaping allowed roots to fail")
	}
}

func TestDataProvider_MissingPathAndInlineData(t *testing.T) {
	_, err := NewDataProvider([]dsl.DataSource{
		{Name: "users", Type: "csv"},
	})
	if err == nil {
		t.Fatal("expected error for missing path and inline_data")
	}
}

func TestDataProvider_CSVRejectsPathOutsideAssetRoots(t *testing.T) {
	// A separate unregistered directory is used because roots are process-wide.
	outside := t.TempDir()
	path := filepath.Join(outside, "secret.csv")
	if err := os.WriteFile(path, []byte("value\nsecret\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDataProvider([]dsl.DataSource{{Name: "secret", Type: "csv", Path: path, FirstRowHeader: true}}); err == nil {
		t.Fatal("expected CSV path outside registered asset roots to fail")
	}
}

func TestDataProvider_RejectsUnsupportedStrategy(t *testing.T) {
	dir := t.TempDir()
	path := writeCSV(t, dir, "users.csv", "username\nalice\n")

	_, err := NewDataProvider([]dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		Path:           path,
		FirstRowHeader: true,
		Strategy:       "mystery",
	}})
	if err == nil {
		t.Fatal("expected unsupported strategy to fail")
	}
}

func TestDataProviderRejectsDuplicateAndExcessiveSources(t *testing.T) {
	if _, err := NewDataProvider([]dsl.DataSource{
		{Name: "shared", Type: "csv", InlineData: "value\none\n", FirstRowHeader: true},
		{Name: " shared ", Type: "file", InlineData: "two"},
	}); err == nil || !strings.Contains(err.Error(), "duplicate data source") {
		t.Fatalf("duplicate source error = %v", err)
	}

	sources := make([]dsl.DataSource, maxDataProviderSources+1)
	for index := range sources {
		sources[index] = dsl.DataSource{Name: fmt.Sprintf("source-%d", index), Type: "file", InlineData: "x"}
	}
	if _, err := NewDataProvider(sources); err == nil || !strings.Contains(err.Error(), "source limit") {
		t.Fatalf("source cardinality error = %v", err)
	}
}

func TestDataProviderRejectsCSVColumnExpansion(t *testing.T) {
	header := strings.Repeat("column,", maxDataSourceColumns) + "last\n"
	_, err := NewDataProvider([]dsl.DataSource{{
		Name:           "wide",
		Type:           "csv",
		InlineData:     header,
		FirstRowHeader: true,
	}})
	if err == nil || !strings.Contains(err.Error(), "column limit") {
		t.Fatalf("wide CSV error = %v", err)
	}
}

func TestDataProvider_JSONL(t *testing.T) {
	jsonl := strings.Join([]string{
		`{"prompt":"Explain KV cache","messages":[{"role":"user","content":"Explain KV cache"}],"metadata":{"prompt_id":"p-1","expected_tokens":128}}`,
		`{"prompt":"Explain FlashAttention","messages":[{"role":"user","content":"Explain FlashAttention"}],"metadata":{"prompt_id":"p-2","expected_tokens":256}}`,
	}, "\n")
	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:       "prompts",
		Type:       "jsonl",
		InlineData: jsonl,
		Strategy:   "sequential",
		Fields: map[string]string{
			"prompt":          "prompt",
			"first_user":      "$.messages[0].content",
			"messages":        "messages",
			"prompt_id":       "metadata.prompt_id",
			"expected_tokens": "metadata.expected_tokens",
		},
	}})
	if err != nil {
		t.Fatalf("NewDataProvider jsonl: %v", err)
	}

	row0 := dp.GetRow("prompts", 0)
	if row0["prompts.prompt"] != "Explain KV cache" ||
		row0["prompts.first_user"] != "Explain KV cache" ||
		row0["prompts.prompt_id"] != "p-1" ||
		row0["prompts.expected_tokens"] != "128" ||
		row0["prompts.messages"] != `[{"content":"Explain KV cache","role":"user"}]` {
		t.Fatalf("unexpected row0: %#v", row0)
	}
	row1 := dp.GetRow("prompts", 0)
	if row1["prompts.prompt_id"] != "p-2" {
		t.Fatalf("unexpected row1: %#v", row1)
	}
}

func TestDataProviderMatchesSourceNamesCaseInsensitively(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{
		{Name: "Users", Type: "csv", InlineData: "email\na@example.test\nb@example.test\n", FirstRowHeader: true},
		{Name: "Avatar", Type: "file", InlineData: "png-bytes"},
	})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	if row := dp.GetRow("users", 0); !reflect.DeepEqual(row, map[string]string{"Users.email": "a@example.test"}) {
		t.Fatalf("GetRow(users, 0) = %#v", row)
	}
	if vals, ok := dp.GetColumnValues("USERS", "email"); !ok || !reflect.DeepEqual(vals, []string{"a@example.test", "b@example.test"}) {
		t.Fatalf("GetColumnValues(USERS, email) = %#v, %v", vals, ok)
	}
	if _, ok := dp.GetColumnValues("users", "Email"); ok {
		t.Fatal("GetColumnValues matched column case-insensitively")
	}
	if rows := dp.GetAllRows(" uSeRs "); len(rows) != 2 {
		t.Fatalf("len(GetAllRows) = %d, want 2", len(rows))
	}
	if content, ok := dp.GetFileContent("avatar"); !ok || content != "png-bytes" {
		t.Fatalf("GetFileContent(avatar) = %q, %v", content, ok)
	}
	if names := dp.SourceNames(); !reflect.DeepEqual(names, []string{"Users"}) {
		t.Fatalf("SourceNames = %#v, want [\"Users\"]", names)
	}
	for _, dup := range [][]dsl.DataSource{
		{{Name: "users", Type: "csv", InlineData: "a\n1\n", FirstRowHeader: true}, {Name: "Users", Type: "csv", InlineData: "a\n2\n", FirstRowHeader: true}},
		{{Name: "users", Type: "csv", InlineData: "a\n1\n", FirstRowHeader: true}, {Name: "USERS", Type: "file", InlineData: "x"}},
	} {
		if _, err := NewDataProvider(dup); err == nil || !strings.Contains(err.Error(), "duplicate data source") {
			t.Fatalf("expected duplicate data source error, got %v", err)
		}
	}
	runtime := NewParameterRuntime([]dsl.Parameter{{Name: "mail", Type: "file", DataSource: "USERS", Column: "email"}}, dp, 0)
	runtime.Prime()
	if got, ok := runtime.ResolveNamed("mail"); !ok || got != "a@example.test" {
		t.Fatalf("ResolveNamed(mail) = %q, %v", got, ok)
	}
}

func TestLoadDataSourceTabDelimitedKeepsEmptyCells(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:           "tsv",
		Type:           "csv",
		Delimiter:      "tab",
		FirstRowHeader: true,
		InlineData:     "a\tb\tc\n\tmid\t\n1\t\t3\n",
	}})
	if err != nil {
		t.Fatalf("tab-delimited loadDataSource failed: %v", err)
	}
	r0 := dp.GetRow("tsv", 0)
	if r0["tsv.a"] != "" || r0["tsv.b"] != "mid" || r0["tsv.c"] != "" {
		t.Fatalf("row 0 = %#v, want empty first and last cells preserved", r0)
	}
	r1 := dp.GetRow("tsv", 0)
	if r1["tsv.a"] != "1" || r1["tsv.b"] != "" || r1["tsv.c"] != "3" {
		t.Fatalf("row 1 = %#v, want empty middle cell preserved", r1)
	}
}

func TestLoadDataSourceCommaStillTrimsLeadingSpace(t *testing.T) {
	dp, err := NewDataProvider([]dsl.DataSource{{
		Name:           "csv",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "first, second\na, b\n",
	}})
	if err != nil {
		t.Fatalf("comma loadDataSource failed: %v", err)
	}
	row := dp.GetRow("csv", 0)
	if row["csv.first"] != "a" || row["csv.second"] != "b" {
		t.Fatalf("row = %#v, want leading spaces trimmed cleanly", row)
	}
}

func TestDataSourceStrategyOptionsLoad(t *testing.T) {
	for _, strategy := range dsl.DataSourceStrategyOptions() {
		if _, err := NewDataProvider([]dsl.DataSource{{
			Name:           "d",
			Type:           "csv",
			InlineData:     "id\n1\n",
			FirstRowHeader: true,
			Strategy:       strategy,
		}}); err != nil {
			t.Fatalf("strategy %q rejected by NewDataProvider: %v", strategy, err)
		}
	}
	if _, err := NewDataProvider([]dsl.DataSource{{
		Name:           "d",
		Type:           "csv",
		InlineData:     "id\n1\n",
		FirstRowHeader: true,
		Strategy:       "roundrobin",
	}}); err == nil || !strings.Contains(err.Error(), "unsupported data source strategy") {
		t.Fatalf("err = %v, want unsupported data source strategy", err)
	}
}

// MeasureInlineDataSource counts what the provider counts toward its
// aggregate limits: the header as a record, a file's decoded bytes, and
// nothing for content that lives elsewhere or a data pool link.
func TestMeasureInlineDataSource(t *testing.T) {
	csvBytes, csvCells, measured, err := MeasureInlineDataSource(dsl.DataSource{Name: "c", Type: "csv", FirstRowHeader: true, Delimiter: ",", InlineData: "a,b\n1,2\n3,4\n"})
	if err != nil || !measured || csvBytes != 12 || csvCells != 6 {
		t.Fatalf("csv: bytes=%d cells=%d measured=%v err=%v", csvBytes, csvCells, measured, err)
	}
	fileBytes, fileCells, measured, err := MeasureInlineDataSource(dsl.DataSource{Name: "f", Type: "file", Encoding: "base64", InlineData: "aGVsbG8="})
	if err != nil || !measured || fileBytes != 5 || fileCells != 0 {
		t.Fatalf("file: bytes=%d cells=%d measured=%v err=%v", fileBytes, fileCells, measured, err)
	}
	for _, source := range []dsl.DataSource{
		{Name: "p", Type: "csv", Path: "/data/users.csv"},
		{Name: "l", Type: dsl.DataSourceTypeDataPool, PoolID: "pool-1"},
	} {
		if _, _, measured, err := MeasureInlineDataSource(source); measured || err != nil {
			t.Fatalf("%s: measured=%v err=%v", source.Name, measured, err)
		}
	}
}

func TestDataProvider_ColumnRowCountsJaggedColumnsAndShards(t *testing.T) {
	source := dsl.DataSource{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "username,region,empty_col\nalice,US,\nbob,CA,\ncarol,,\ndave,,\n",
		ColumnRowCounts: map[string]int{
			"username":  4,
			"region":    2,
			"empty_col": 0,
		},
	}

	dp, err := NewDataProvider([]dsl.DataSource{source})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	if users, ok := dp.GetColumnValues("merged_parameters", "username"); !ok || !reflect.DeepEqual(users, []string{"alice", "bob", "carol", "dave"}) {
		t.Fatalf("username values = %#v (%v), want 4 values", users, ok)
	}
	if regions, ok := dp.GetColumnValues("merged_parameters", "region"); !ok || !reflect.DeepEqual(regions, []string{"US", "CA"}) {
		t.Fatalf("region values = %#v (%v), want [US CA]", regions, ok)
	}
	if empty, ok := dp.GetColumnValues("merged_parameters", "empty_col"); !ok || len(empty) != 0 {
		t.Fatalf("empty_col values = %#v (%v), want empty slice", empty, ok)
	}

	// Oversized explicit counts clamp safely to actual parsed rows.
	clamped, err := NewDataProvider([]dsl.DataSource{{
		Name:            "clamped",
		Type:            "csv",
		FirstRowHeader:  true,
		InlineData:      "username\nalice\nbob\n",
		ColumnRowCounts: map[string]int{"username": 99},
	}})
	if err != nil {
		t.Fatalf("NewDataProvider clamped: %v", err)
	}
	if vals, ok := clamped.GetColumnValues("clamped", "username"); !ok || !reflect.DeepEqual(vals, []string{"alice", "bob"}) {
		t.Fatalf("clamped values = %#v (%v), want [alice bob]", vals, ok)
	}

	// Distributed shards partition each column over its own row count rather than padding.
	shard0, err := NewShardedDataProvider([]dsl.DataSource{source}, DataShardConfig{Ordinal: 0, Count: 2})
	if err != nil {
		t.Fatalf("shard0: %v", err)
	}
	shard1, err := NewShardedDataProvider([]dsl.DataSource{source}, DataShardConfig{Ordinal: 1, Count: 2})
	if err != nil {
		t.Fatalf("shard1: %v", err)
	}
	r0, _ := shard0.GetColumnValues("merged_parameters", "region")
	r1, _ := shard1.GetColumnValues("merged_parameters", "region")
	if !reflect.DeepEqual(r0, []string{"US"}) || !reflect.DeepEqual(r1, []string{"CA"}) {
		t.Fatalf("sharded region values = %#v / %#v, want [US] / [CA]", r0, r1)
	}

	// Row-wide GetRow/GetAllRows and imported credential locators never expose
	// cells past an explicit per-column row count even if raw inline_data holds text there.
	staleTail := dsl.DataSource{
		Name:            "jagged_tail",
		Type:            "csv",
		FirstRowHeader:  true,
		Strategy:        "sequential",
		InlineData:      "username,region\nalice,US\nbob,CA\ncarol,STALE_REGION\n",
		ColumnRowCounts: map[string]int{"username": 3, "region": 2},
	}
	tailDP, err := NewDataProvider([]dsl.DataSource{staleTail})
	if err != nil {
		t.Fatalf("tailDP: %v", err)
	}
	_ = tailDP.GetRow("jagged_tail", 0)
	_ = tailDP.GetRow("jagged_tail", 0)
	row3 := tailDP.GetRow("jagged_tail", 0)
	if row3["jagged_tail.username"] != "carol" || row3["jagged_tail.region"] != "" {
		t.Fatalf("row 3 GetRow = %#v, want username=carol region=\"\"", row3)
	}
	allRows := tailDP.GetAllRows("jagged_tail")
	if len(allRows) != 3 || allRows[2]["region"] != "" {
		t.Fatalf("GetAllRows = %#v, want row 3 region blanked", allRows)
	}
	if locVals := importedDataSourceColumnValues(staleTail, "region"); !reflect.DeepEqual(locVals, []string{"US", "CA"}) {
		t.Fatalf("importedDataSourceColumnValues = %#v, want [US CA]", locVals)
	}
	if count, ok := lookupColumnRowCount(map[string]int{" ": 2}, ""); ok || count != 0 {
		t.Fatalf("lookupColumnRowCount empty column = %d/%v, want 0/false", count, ok)
	}

	// Pop strategy and zero-row columns on GetRow/GetAllRows (used by for_each loops)
	// blank exhausted/zero-row columns without leaking physical tail rows.
	popJagged := dsl.DataSource{
		Name:            "jagged_pop",
		Type:            "csv",
		FirstRowHeader:  true,
		Strategy:        "pop",
		InlineData:      "username,empty_col\nalice,STALE_1\nbob,STALE_2\n",
		ColumnRowCounts: map[string]int{"username": 2, "empty_col": 0},
	}
	popDP, err := NewDataProvider([]dsl.DataSource{popJagged})
	if err != nil {
		t.Fatalf("popDP: %v", err)
	}
	forEachRows := popDP.GetAllRows("jagged_pop")
	if len(forEachRows) != 2 || forEachRows[0]["empty_col"] != "" || forEachRows[1]["empty_col"] != "" {
		t.Fatalf("GetAllRows jagged_pop = %#v, want 2 rows with empty_col blanked", forEachRows)
	}
	firstPop := popDP.GetRow("jagged_pop", 0)
	secondPop := popDP.GetRow("jagged_pop", 0)
	thirdPop := popDP.GetRow("jagged_pop", 0)
	if firstPop["jagged_pop.username"] != "alice" || firstPop["jagged_pop.empty_col"] != "" {
		t.Fatalf("firstPop = %#v, want alice with blank empty_col", firstPop)
	}
	if secondPop["jagged_pop.username"] != "bob" || secondPop["jagged_pop.empty_col"] != "" {
		t.Fatalf("secondPop = %#v, want bob with blank empty_col", secondPop)
	}
	if len(thirdPop) != 0 {
		t.Fatalf("thirdPop after pop exhaustion = %#v, want empty map", thirdPop)
	}
}
