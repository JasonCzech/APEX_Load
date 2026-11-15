package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/storage"
)

type commitBetweenPublishedScriptScansStore struct {
	Store   storage.Store
	once    sync.Once
	between func()
}

func (s *commitBetweenPublishedScriptScansStore) ListScripts(projectID string, folderID *string) ([]*dsl.Script, error) {
	scripts, err := s.Store.ListScripts(projectID, folderID)
	if err == nil {
		s.once.Do(s.between)
	}
	return scripts, err
}

func TestListPublishedImportScriptsRejectsCommitBetweenScans(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "published-script-list-commit-race.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()

	server := NewServer(ServerConfig{Store: base})
	first := libraryTestScript("list-race-first", "First staged script", storage.DefaultProjectID, "/first")
	second := libraryTestScript("list-race-second", "Second staged script", storage.DefaultProjectID, "/second")
	transaction, err := newCreateImportTransaction(server, "list-commit-race", []*dsl.Script{first, second}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.rollback()
	if _, err := transaction.createScript(first); err != nil {
		t.Fatal(err)
	}

	var commitErr error
	raceStore := &commitBetweenPublishedScriptScansStore{
		Store: base,
		between: func() {
			if _, err := transaction.createScript(second); err != nil {
				commitErr = err
				return
			}
			commitErr = transaction.commit()
		},
	}
	listed, err := listPublishedImportScripts(storeOverlay(raceStore), storage.DefaultProjectID, nil)
	if commitErr != nil {
		t.Fatalf("commit between publication scans: %v", commitErr)
	}
	if err != nil {
		t.Fatalf("list published scripts: %v", err)
	}
	if len(listed) != 0 {
		t.Fatalf("mixed pre-commit candidates with post-commit publication state: %#v", listed)
	}

	// A fresh read sees the complete committed set; the raced read only fails
	// closed for its inconsistent snapshot.
	listed, err = listPublishedImportScripts(base, storage.DefaultProjectID, nil)
	if err != nil {
		t.Fatalf("list committed scripts: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("committed script count = %d, want 2", len(listed))
	}
}

type publicationDispatchStore struct {
	SQLiteStore   *storage.SQLiteStore
	claimCAS      atomic.Int64
	legacyCAS     atomic.Int64
	snapshotReads atomic.Int64
	conflictOnce  atomic.Bool
}

func (s *publicationDispatchStore) GetLibraryImportPublicationSnapshot() (*storage.LibraryImportPublicationSnapshot, error) {
	s.snapshotReads.Add(1)
	return s.SQLiteStore.GetLibraryImportPublicationSnapshot()
}
func (s *publicationDispatchStore) CompareAndSwapLibraryImportClaims(expected, value string) (bool, error) {
	s.claimCAS.Add(1)
	if s.conflictOnce.CompareAndSwap(true, false) {
		if applied, err := s.SQLiteStore.CompareAndSwapLibraryImportClaims(expected, "[]"); err != nil || !applied {
			return applied, err
		}
		return false, nil
	}
	return s.SQLiteStore.CompareAndSwapLibraryImportClaims(expected, value)
}
func (s *publicationDispatchStore) CompareAndSwapSetting(key, expected, value string) (bool, error) {
	if key == libraryImportClaimsSettingKey {
		s.legacyCAS.Add(1)
		return false, errors.New("qualified claims writer bypassed publication fence")
	}
	return s.SQLiteStore.CompareAndSwapSetting(key, expected, value)
}

func TestLibraryImportClaimsUseQualifiedPublicationAndRereadConflict(t *testing.T) {
	base, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "qualified-claims.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	store := &publicationDispatchStore{SQLiteStore: base}
	server := NewServer(ServerConfig{Store: sqliteOverlay(store)})
	script := libraryTestScript("qualified-existing", "Published source", storage.DefaultProjectID, "/published")
	if _, err := server.runner.CreateScriptDurable(script); err != nil {
		t.Fatal(err)
	}
	before, err := base.GetScriptAuthoringSnapshot(script.ID)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := base.GetLibraryImportPublicationSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	store.conflictOnce.Store(true)
	transaction, err := newCreateImportTransaction(server, "qualified-existing", []*dsl.Script{script}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := transaction.commitUnmutatedClaims(); err != nil {
			t.Error(err)
		}
		transaction.closeWithoutAssetCompensation()
	}()
	prepared, err := base.GetLibraryImportPublicationSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if prepared.State == initial.State || !prepared.State.Exists {
		t.Fatal("prepare did not change publication evidence")
	}
	after, err := base.GetScriptAuthoringSnapshot(script.ID)
	if err != nil || after.ContentRevision != before.ContentRevision {
		t.Fatalf("claim preparation mutated source content: %v", err)
	}
	if _, err := getPublishedImportScript(sqliteOverlay(store), script.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("prepared source remained published: %v", err)
	}
	if transaction.mutationStarted {
		t.Fatal("prepared claim started an asset mutation")
	}
	if store.claimCAS.Load() < 3 || store.legacyCAS.Load() != 0 || store.snapshotReads.Load() < 3 {
		t.Fatalf("qualified calls: CAS=%d generic=%d reads=%d", store.claimCAS.Load(), store.legacyCAS.Load(), store.snapshotReads.Load())
	}
	if err := transaction.commitUnmutatedClaims(); err != nil {
		t.Fatal(err)
	}
	transaction.closeWithoutAssetCompensation()
	if _, err := getPublishedImportScript(sqliteOverlay(store), script.ID); err != nil {
		t.Fatalf("terminal no-op lost source: %v", err)
	}
}

func TestLibraryImportClaimsRejectInvalidUTF8(t *testing.T) {
	if _, err := decodeLibraryImportClaims("[{\"identity\":\"\xff\"}]"); err == nil {
		t.Fatal("claims decoder normalized invalid identity bytes")
	}
}

// Crash recovery rolls a linked scenario back from the claim's copy. The copy
// keeps secret reference names, so a project-secret binding the import removed
// comes back; a sealed credential whose value the import retired cannot come
// back, and recovery stops listing it rather than storing an empty credential.
func TestLibraryImportRecoveryRestoresSecretReferencesFromTheClaim(t *testing.T) {
	server, _ := newRuntimeOverrideTestServer(t)
	script := httpScript("recovery-reference-script", "Recovery references")
	script.ProjectID = storage.DefaultProjectID
	server.runner.StoreScript(script)
	created := authoringAPIRequest(t, server, http.MethodPost, "/api/v1/scenarios", map[string]any{
		"name": "Recovery", "duration": "1m",
		"groups": []map[string]any{{
			"name": "Shop", "script_id": "recovery-reference-script", "vusers": 1,
			"runtime_settings": map[string]any{
				"database":        map[string]any{"driver": "postgres", "dsn": "{{secret.DSN}}"},
				"http":            map[string]any{"auth": map[string]any{"type": "bearer", "token": "literal-token-value"}},
				"env":             map[string]any{"API_TOKEN": "literal-env-token", "REGION": "east"},
				"override_fields": []string{"database.driver", "database.dsn", "http.auth.type", "http.auth.token", "env.API_TOKEN", "env.REGION"},
			},
		}},
	}, "")
	if created.Code != http.StatusCreated {
		t.Fatalf("scenario create: %d %s", created.Code, created.Body.String())
	}
	before, _ := server.runner.GetScenario(decodeScenarioResponse(t, created).ID)
	beforeRow := before.Scripts[0].RuntimeSettings
	if !isReservedRuntimeOverrideSecretReference(beforeRow.HTTP.Auth.Token) || !isReservedRuntimeOverrideSecretReference(beforeRow.Env["API_TOKEN"]) {
		t.Fatalf("literals were not sealed: %+v %+v", beforeRow.HTTP.Auth, beforeRow.Env)
	}

	// The source dropped the database and auth overrides.
	incoming := portableScenarioRequestFromStored(maskStoredScenarioPortable(before))
	incoming.Name = "Recovery remote"
	row := incoming.Groups[0].RuntimeSettings
	row.Database, row.HTTP = nil, nil
	row.OverrideFields = []string{"env.API_TOKEN", "env.REGION"}
	item := LibraryBundleItem{Kind: "scenario", SourceInstanceID: "recovery-source", SourceItemID: "source-scenario", ProjectID: storage.DefaultProjectID,
		Scenario: &LibraryScenarioPayload{ID: "source-scenario", Request: incoming}, ContentHash: hashCanonical(incoming), importMutationID: "recovery-owned"}
	const remote = "recovery-remote"
	if err := server.rememberLibraryLink(remote, storage.DefaultProjectID, item.Kind, item.SourceInstanceID, item.SourceItemID, before.ID, item.SourceItemID, hashLibraryScenario(before), item.ContentHash); err != nil {
		t.Fatal(err)
	}
	linkBefore := server.exactLibraryLink(remote, storage.DefaultProjectID, item.Kind, item.SourceInstanceID, item.SourceItemID)
	claim := libraryImportClaim{Prepared: true, Kind: item.Kind, RemoteID: remote, ProjectID: storage.DefaultProjectID, SourceInstanceID: item.SourceInstanceID,
		SourceItemID: item.SourceItemID, MutationID: item.importMutationID, LocalItemID: before.ID,
		BeforeScenario: libraryImportClaimScenarioCopy(before), BeforeLink: cloneLibrarySyncLink(linkBefore)}
	payload, _ := json.Marshal(claim.BeforeScenario)
	if strings.Contains(string(payload), "literal-") {
		t.Fatalf("the claim copy holds a literal credential: %s", payload)
	}
	if _, action, conflict := server.importLibraryScenario(item, storage.DefaultProjectID, remote, nil); conflict != nil || action != "updated" {
		t.Fatalf("import action=%s conflict=%+v", action, conflict)
	}
	current, _ := server.runner.GetScenario(before.ID)
	claim.IntendedHash = server.libraryScenarioRecoveryHash(current)
	if _, notes := server.libraryScenarioRollbackRequest(claim.BeforeScenario, current); len(notes) != 1 || !strings.Contains(notes[0], "http.auth.token") || strings.Contains(notes[0], "database") {
		t.Fatalf("rollback notes = %q, want only the retired auth token named", notes)
	}

	if err := server.recoverLibraryImportClaim(claim); err != nil {
		t.Fatalf("recover: %v", err)
	}
	restored, _ := server.runner.GetScenario(before.ID)
	if restored.Name != before.Name {
		t.Fatalf("recovery did not roll the scenario back: %q", restored.Name)
	}
	got := restored.Scripts[0].RuntimeSettings
	if got.Database == nil || got.Database.DSN != "{{secret.DSN}}" {
		t.Fatalf("database = %+v, want the project reference restored", got.Database)
	}
	if got.Env["API_TOKEN"] != beforeRow.Env["API_TOKEN"] || got.Env["REGION"] != "east" {
		t.Fatalf("env = %v, want the sealed token and region kept", got.Env)
	}
	// The sealed auth token was retired by the import; it is not stored as an
	// empty credential the row still lists.
	if slices.Contains(got.OverrideFields, "http.auth.token") {
		t.Fatalf("override_fields = %v, still lists an auth token it cannot restore", got.OverrideFields)
	}
	if got.HTTP != nil && got.HTTP.Auth.Token != "" && !isReservedRuntimeOverrideSecretReference(got.HTTP.Auth.Token) {
		t.Fatalf("auth token = %q", got.HTTP.Auth.Token)
	}
}
