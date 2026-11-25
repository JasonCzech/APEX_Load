package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrOwnedProjectNotFound is returned when a project-owned mutation names a
// project that does not exist.
var ErrOwnedProjectNotFound = errors.New("project not found")

// lockProjectForOwnedMutation both validates a project owner and serializes the
// child mutation with project deletion. Several newer project-owned tables do
// not carry schema-level foreign keys for legacy-database compatibility, so
// their write paths must enforce the same invariant explicitly.
// keyShareOwningProjectFirst takes, on PostgreSQL and inside a transaction,
// the FOR KEY SHARE lock that a project_id foreign key takes, before the
// writer locks any other row of the project (a scenario, a plan, a schedule)
// or inserts a row whose other foreign keys key-share such rows. Project
// delete holds the project row FOR UPDATE and then deletes those rows; a
// writer that held one of them while waiting for the project's key share
// would deadlock with it (WP4.5 added the project keys). Taken first, the
// writer waits for the delete instead. A no-op on SQLite and outside a
// transaction. A missing project is left to the write's own key to refuse.
func keyShareOwningProjectFirst(executor testSaveExecutor, projectID string) error {
	return keyShareOwningProjectFirstContext(context.Background(), executor, projectID)
}

func keyShareOwningProjectFirstContext(ctx context.Context, executor testSaveExecutor, projectID string) error {
	tx, ok := executor.(*storeTx)
	if !ok || tx.dialect != storeDialectPostgres {
		return nil
	}
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM projects WHERE id = ? FOR KEY SHARE`, normalizeProjectID(projectID)).Scan(&id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lock the owning project: %w", err)
	}
	return nil
}

// keyShareRunProjectFirst is keyShareOwningProjectFirst for a writer that
// knows only the run: it reads the run's project without a lock and
// key-shares it before the caller locks the run row (DeleteProject locks the
// project, then every run). A missing run is left to the caller's own lock to
// report. A no-op on SQLite and outside a transaction.
func keyShareRunProjectFirst(executor testSaveExecutor, testID string) error {
	tx, ok := executor.(*storeTx)
	if !ok || tx.dialect != storeDialectPostgres {
		return nil
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM tests WHERE id = ?`, strings.TrimSpace(testID)).Scan(&projectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("read the run's project: %w", err)
	}
	return keyShareOwningProjectFirst(tx, projectID)
}

func lockProjectForOwnedMutation(tx *storeTx, projectID string) (string, error) {
	return lockProjectForOwnedMutationContext(context.Background(), tx, projectID)
}

func lockProjectForOwnedMutationContext(ctx context.Context, tx *storeTx, projectID string) (string, error) {
	if err := rejectAllProjectsProjectID(projectID); err != nil {
		return "", err
	}
	projectID = normalizeProjectID(projectID)
	result, err := tx.ExecContext(ctx, `UPDATE projects SET updated_at = updated_at WHERE id = ?`, projectID)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected != 1 {
		return "", fmt.Errorf("%w: %s", ErrOwnedProjectNotFound, projectID)
	}
	return projectID, nil
}
