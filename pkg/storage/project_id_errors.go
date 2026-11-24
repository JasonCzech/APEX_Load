package storage

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrProjectIDRequired reports a write that reached the project_id NOT NULL or
// not-empty CHECK of a WP4.1 table: the default project is spelled
// DefaultProjectID, never NULL or an empty string. Supported writers
// normalize before writing, so this is a writer regression; the API answers it
// as a bad request rather than an internal error.
var ErrProjectIDRequired = errors.New(`project id is required (the default project is "` + DefaultProjectID + `")`)

type projectIDConstraintError struct{ cause error }

func (e *projectIDConstraintError) Error() string {
	return ErrProjectIDRequired.Error() + ": " + e.cause.Error()
}

func (e *projectIDConstraintError) Unwrap() []error { return []error{ErrProjectIDRequired, e.cause} }

// classifyProjectIDConstraint wraps a driver error raised by a project_id
// NOT NULL (SQLite 1299, PostgreSQL 23502) or <table>_project_id_check
// (SQLite 275, PostgreSQL 23514) constraint so callers can match
// ErrProjectIDRequired; any other error is returned unchanged.
func classifyProjectIDConstraint(err error) error {
	if err == nil || errors.Is(err, ErrProjectIDRequired) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if (pgErr.Code == "23502" && pgErr.ColumnName == "project_id") ||
			(pgErr.Code == "23514" && strings.HasSuffix(pgErr.ConstraintName, "_project_id_check")) {
			return &projectIDConstraintError{cause: err}
		}
		return err
	}
	message := err.Error()
	if (strings.Contains(message, "NOT NULL constraint failed: ") && strings.Contains(message, ".project_id")) ||
		strings.Contains(message, "CHECK constraint failed: project_id <> ''") {
		return &projectIDConstraintError{cause: err}
	}
	return err
}

// ErrReferenceConflict reports a write refused by a foreign key: it names a
// row that does not exist, or deletes one that a NO ACTION reference still
// names (data-model remediation WP4.5). The API answers it as a conflict
// rather than an internal error.
var ErrReferenceConflict = errors.New("the change names a record that does not exist, or removes one that another record still uses")

type referenceConstraintError struct{ cause error }

func (e *referenceConstraintError) Error() string {
	return ErrReferenceConflict.Error() + ": " + e.cause.Error()
}

func (e *referenceConstraintError) Unwrap() []error { return []error{ErrReferenceConflict, e.cause} }

// classifyReferenceConstraint wraps a foreign-key violation (SQLite 787,
// PostgreSQL 23503) so callers can match ErrReferenceConflict; the driver
// error stays reachable, so isForeignKeyConstraintErr still matches. Any
// other error is returned unchanged.
func classifyReferenceConstraint(err error) error {
	if err == nil || errors.Is(err, ErrReferenceConflict) || !isForeignKeyConstraintErr(err) {
		return err
	}
	return &referenceConstraintError{cause: err}
}
