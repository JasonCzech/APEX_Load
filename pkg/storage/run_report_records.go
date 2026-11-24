package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// RunReportRecord is one stored report document of a run: the analyst
// commentary of one report profile, or the run's analyst verdict (Profile
// empty). PayloadJSON is the exact stored text, which is also the
// compare-and-swap witness for the next write.
type RunReportRecord struct {
	TestID      string
	Profile     string
	PayloadJSON string
	UpdatedAt   time.Time
	UpdatedBy   string
}

// RunReportStore keeps report commentary and verdicts in their run-owned
// tables; deleting the run deletes them. A write for a run that is not stored
// returns ErrRunReportRunMissing.
type RunReportStore interface {
	// GetRunReportAnnotations returns the stored commentary text for a run's
	// profile, or "" when none was saved.
	GetRunReportAnnotations(testID, profile string) (string, error)
	SaveRunReportAnnotations(record RunReportRecord) error
	// CompareAndSwapRunReportAnnotations writes the record only while the
	// stored text equals expected; an empty expected creates the row only
	// when it is absent.
	CompareAndSwapRunReportAnnotations(record RunReportRecord, expected string) (bool, error)
	// GetRunReportVerdict returns the stored verdict text of a run, or "".
	GetRunReportVerdict(testID string) (string, error)
	CompareAndSwapRunReportVerdict(record RunReportRecord, expected string) (bool, error)
}

var errRunReportRecordInvalid = errors.New("run report record requires a run id and a payload")

// ErrRunReportRunMissing refuses a report record for a run that is not
// stored: the record's foreign key names a deleted or unknown run.
var ErrRunReportRunMissing = errors.New("report record refused: the run does not exist")

func (s *SQLiteStore) GetRunReportAnnotations(testID, profile string) (string, error) {
	var raw string
	err := s.db.QueryRow(`SELECT payload_json FROM run_report_annotations WHERE test_id = ? AND profile = ?`, testID, profile).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return raw, err
}

func (s *SQLiteStore) SaveRunReportAnnotations(record RunReportRecord) error {
	if strings.TrimSpace(record.TestID) == "" || record.PayloadJSON == "" {
		return errRunReportRecordInvalid
	}
	_, err := s.db.Exec(`INSERT INTO run_report_annotations (test_id, profile, payload_json, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(test_id, profile) DO UPDATE SET payload_json = excluded.payload_json, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		record.TestID, record.Profile, record.PayloadJSON, runReportRecordTime(record.UpdatedAt), record.UpdatedBy)
	if isForeignKeyConstraintErr(err) {
		return ErrRunReportRunMissing
	}
	return err
}

func (s *SQLiteStore) CompareAndSwapRunReportAnnotations(record RunReportRecord, expected string) (bool, error) {
	if strings.TrimSpace(record.TestID) == "" || record.PayloadJSON == "" {
		return false, errRunReportRecordInvalid
	}
	if expected == "" {
		return runReportWrite(s.db.Exec(`INSERT INTO run_report_annotations (test_id, profile, payload_json, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(test_id, profile) DO NOTHING`, record.TestID, record.Profile, record.PayloadJSON, runReportRecordTime(record.UpdatedAt), record.UpdatedBy))
	}
	return s.runReportUpdate(record.TestID)(s.db.Exec(`UPDATE run_report_annotations SET payload_json = ?, updated_at = ?, updated_by = ?
		WHERE test_id = ? AND profile = ? AND payload_json = ?`, record.PayloadJSON, runReportRecordTime(record.UpdatedAt), record.UpdatedBy, record.TestID, record.Profile, expected))
}

func (s *SQLiteStore) GetRunReportVerdict(testID string) (string, error) {
	var raw string
	err := s.db.QueryRow(`SELECT payload_json FROM run_report_verdicts WHERE test_id = ?`, testID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return raw, err
}

func (s *SQLiteStore) CompareAndSwapRunReportVerdict(record RunReportRecord, expected string) (bool, error) {
	if strings.TrimSpace(record.TestID) == "" || record.PayloadJSON == "" {
		return false, errRunReportRecordInvalid
	}
	if expected == "" {
		return runReportWrite(s.db.Exec(`INSERT INTO run_report_verdicts (test_id, payload_json, updated_at, updated_by) VALUES (?, ?, ?, ?)
			ON CONFLICT(test_id) DO NOTHING`, record.TestID, record.PayloadJSON, runReportRecordTime(record.UpdatedAt), record.UpdatedBy))
	}
	return s.runReportUpdate(record.TestID)(s.db.Exec(`UPDATE run_report_verdicts SET payload_json = ?, updated_at = ?, updated_by = ?
		WHERE test_id = ? AND payload_json = ?`, record.PayloadJSON, runReportRecordTime(record.UpdatedAt), record.UpdatedBy, record.TestID, expected))
}

func runReportRecordTime(at time.Time) time.Time {
	if at.IsZero() {
		return time.Now().UTC()
	}
	return at.UTC()
}

func execAffectedOne(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows == 1, err
}

// runReportUpdate finishes a compare-and-swap update: when no row changed and
// the run is no longer stored (its rows went with it), the write reports
// ErrRunReportRunMissing rather than a conflict.
func (s *SQLiteStore) runReportUpdate(testID string) func(sql.Result, error) (bool, error) {
	return func(result sql.Result, err error) (bool, error) {
		updated, err := execAffectedOne(result, err)
		if err != nil || updated {
			return updated, err
		}
		var exists int
		err = s.db.QueryRow(`SELECT COUNT(*) FROM tests WHERE id = ?`, testID).Scan(&exists)
		if err != nil {
			return false, err
		}
		if exists == 0 {
			return false, ErrRunReportRunMissing
		}
		return false, nil
	}
}

// runReportWrite maps a write that failed on the run foreign key to
// ErrRunReportRunMissing.
func runReportWrite(result sql.Result, err error) (bool, error) {
	if isForeignKeyConstraintErr(err) {
		return false, ErrRunReportRunMissing
	}
	return execAffectedOne(result, err)
}
