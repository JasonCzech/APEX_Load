//go:build postgres_integration

package storage

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestReviewAUDForeignKeyCheckOrderAgainstProjectDelete (audit D): for every
// table that holds a key to tests and a key to projects, insert a row while
// DeleteProject's first lock (the project row FOR UPDATE) is held and report
// whether the insert took the run's key share before it waited for the
// project. Such an insert deadlocks with DeleteProject's next lock (the
// project's runs FOR UPDATE) unless its writer locks the project first.
// Report only.
func TestReviewAUDForeignKeyCheckOrderAgainstProjectDelete(t *testing.T) {
	store := openAUDStore(t, "fkorder")
	s := store.SQLiteStore
	filled, _ := audFill(t, s)
	catalog, err := s.LoadSchemaCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var runFirst, projectFirst, other []string
	for _, name := range catalog.TableNames() {
		table := catalog.Table(name)
		var testColumn, projectColumn bool
		for _, fk := range table.ForeignKeys {
			testColumn = testColumn || fk.ParentTable == "tests"
			projectColumn = projectColumn || fk.ParentTable == "projects"
		}
		if !testColumn || !projectColumn || !filled[name] || name == "tests" {
			continue
		}
		var columns, marks []string
		var args []any
		fkParent := map[string]bool{}
		for _, fk := range table.ForeignKeys {
			for _, column := range fk.Columns {
				fkParent[column] = true
			}
		}
		for _, column := range table.Columns {
			var value any
			if v, ok := audColumnOverrides[name+"."+column.Name]; ok {
				value = v
			} else if fkParent[column.Name] {
				value = audID
			} else {
				value = audValueFor(s.db.dialect, name, column)
			}
			columns = append(columns, column.Name)
			marks = append(marks, "?")
			args = append(args, value)
		}
		if _, err := s.db.Exec(`DELETE FROM ` + name); err != nil {
			other = append(other, name+": delete: "+err.Error())
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`SELECT id FROM projects WHERE id = ? FOR UPDATE`, audID); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := s.db.Exec(`INSERT INTO `+name+` (`+strings.Join(columns, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
			done <- err
		}()
		blocked := false
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if raceStoreLockWaiters(t, store) >= 1 {
				blocked = true
				break
			}
			if len(done) > 0 {
				break
			}
		}
		if !blocked {
			_ = tx.Rollback()
			other = append(other, name+": did not wait for the project")
			<-done
			continue
		}
		_, probeErr := tx.Exec(`SAVEPOINT p`)
		if probeErr == nil {
			_, probeErr = tx.Exec(`SELECT id FROM tests WHERE id = ? FOR UPDATE NOWAIT`, audID)
		}
		if probeErr != nil {
			runFirst = append(runFirst, name)
		} else {
			projectFirst = append(projectFirst, name)
		}
		_ = tx.Rollback()
		if err := <-done; err != nil {
			other = append(other, name+": insert: "+err.Error())
		}
	}
	sort.Strings(runFirst)
	t.Logf("an autocommit INSERT key-shares the RUN before it waits for the project (deadlocks with DeleteProject unless the writer locks the project first): %s", strings.Join(runFirst, " "))
	t.Logf("project first: %s", strings.Join(projectFirst, " "))
	t.Logf("other: %s", strings.Join(other, "\n"))
}
