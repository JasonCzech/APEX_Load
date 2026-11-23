package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"modernc.org/sqlite"
)

// beforeDraftUpdateConnector runs before right before a draft update's
// statement reaches SQLite on its connection.
type beforeDraftUpdateConnector struct {
	path   string
	base   sqlite.Driver
	before func()
}

func (c *beforeDraftUpdateConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(sqliteDSN(c.path))
	if err != nil {
		return nil, err
	}
	return &beforeDraftUpdateConn{Conn: conn, before: c.before}, nil
}

func (c *beforeDraftUpdateConnector) Driver() driver.Driver { return &c.base }

type beforeDraftUpdateConn struct {
	driver.Conn
	before func()
}

func (c *beforeDraftUpdateConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.HasPrefix(query, "UPDATE scenario_drafts SET scenario_id") {
		c.before()
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *beforeDraftUpdateConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

// On SQLite the draft update's scenario check is part of its UPDATE: a
// delete of the auto scenario that commits just before the statement leaves
// no draft naming the deleted scenario, and the update says why.
func TestSQLiteDraftUpdateChecksItsScenarioInTheSameStatement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drafts.db")
	other, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	scriptID := seedScriptsOnlyProject(t, other, "draft-race")
	run := scriptsOnlyRun("draft-race-1", "Smoke", "draft-race", scriptID)
	if err := other.SaveTest(run); err != nil {
		t.Fatal(err)
	}
	draft := &ScenarioDraft{ID: "draft-race", ProjectID: "draft-race", Name: "d", Document: "{}"}
	if err := other.CreateScenarioDraft(draft); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	deleted := false
	connector := &beforeDraftUpdateConnector{path: path, before: func() {
		once.Do(func() {
			if err := other.DeleteTest(run.ID); err != nil {
				t.Errorf("delete: %v", err)
			}
			deleted = true
		})
	}}
	db := sql.OpenDB(connector)
	defer db.Close()
	first := &SQLiteStore{db: &storeDB{db: db, dialect: storeDialectSQLite}}
	draft.ScenarioID = run.ScenarioID
	ok, err := first.UpdateScenarioDraftIfRevision(draft, 1)
	if !deleted {
		t.Fatal("the delete did not interleave")
	}
	if _, _, getErr := other.GetScenario(run.ScenarioID); getErr == nil {
		t.Fatal("setup: the auto scenario survived its last run's delete")
	}
	if ok || !errors.Is(err, ErrScenarioDeletedConcurrently) {
		stored, _ := other.GetScenarioDraft("draft-race", "draft-race")
		t.Fatalf("update = %t, %v; stored scenario_id = %q", ok, err, stored.ScenarioID)
	}
}
