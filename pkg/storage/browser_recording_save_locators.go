package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Browser recording save locators (audit 2026-11-25, R11): the signed
// locator of each stopped browser recording's save, one
// browser_recording_save_locators row per recording, owned by its project
// (ON DELETE CASCADE). It replaces the per-recording app_settings key
// family the save locators were stored in. Every write is a
// compare-and-swap against the exact stored encoding, as the settings CAS
// was; clearing a locator deletes its row.

// Browser recording save locator states.
const (
	BrowserRecordingSaveLocatorStaged    = "staged"
	BrowserRecordingSaveLocatorPublished = "published"
)

// BrowserRecordingSaveLocator is one stored locator. LocatorJSON is the exact
// signed encoding and the witness of the next compare-and-swap.
type BrowserRecordingSaveLocator struct {
	RecordingID string
	ProjectID   string
	State       string
	LocatorJSON string
}

// BrowserRecordingSaveLocatorStore keeps the save locators.
type BrowserRecordingSaveLocatorStore interface {
	// GetBrowserRecordingSaveLocator returns the stored encoding of the
	// recording's locator, or "" when none is stored.
	GetBrowserRecordingSaveLocator(recordingID string) (string, error)
	// CompareAndSwapBrowserRecordingSaveLocator writes locator only while the
	// stored encoding equals expected; an empty expected creates the row only
	// when none exists. It reports whether it wrote.
	CompareAndSwapBrowserRecordingSaveLocator(locator BrowserRecordingSaveLocator, expected string) (bool, error)
	// DeleteBrowserRecordingSaveLocator deletes the row only while its stored
	// encoding equals expected, and reports whether it did.
	DeleteBrowserRecordingSaveLocator(recordingID, expected string) (bool, error)
}

var _ BrowserRecordingSaveLocatorStore = (*SQLiteStore)(nil)

var errBrowserRecordingSaveLocatorInvalid = errors.New("browser recording save locator requires a recording id, a project, a state and an encoding")

func (s *SQLiteStore) GetBrowserRecordingSaveLocator(recordingID string) (string, error) {
	var raw string
	err := s.db.QueryRow(`SELECT locator_json FROM browser_recording_save_locators WHERE recording_id = ?`, strings.TrimSpace(recordingID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return raw, err
}

func (s *SQLiteStore) CompareAndSwapBrowserRecordingSaveLocator(locator BrowserRecordingSaveLocator, expected string) (bool, error) {
	locator.RecordingID = strings.TrimSpace(locator.RecordingID)
	locator.ProjectID = normalizeProjectID(strings.TrimSpace(locator.ProjectID))
	if locator.RecordingID == "" || locator.LocatorJSON == "" ||
		(locator.State != BrowserRecordingSaveLocatorStaged && locator.State != BrowserRecordingSaveLocatorPublished) {
		return false, errBrowserRecordingSaveLocatorInvalid
	}
	now := time.Now().UTC()
	if expected == "" {
		return execAffectedOne(s.db.Exec(`INSERT INTO browser_recording_save_locators (recording_id, project_id, state, locator_json, updated_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(recording_id) DO NOTHING`,
			locator.RecordingID, locator.ProjectID, locator.State, locator.LocatorJSON, now))
	}
	// The project is part of the row's identity: a swap never moves a
	// locator to another project.
	return execAffectedOne(s.db.Exec(`UPDATE browser_recording_save_locators SET state = ?, locator_json = ?, updated_at = ?
		WHERE recording_id = ? AND project_id = ? AND locator_json = ?`,
		locator.State, locator.LocatorJSON, now, locator.RecordingID, locator.ProjectID, expected))
}

func (s *SQLiteStore) DeleteBrowserRecordingSaveLocator(recordingID, expected string) (bool, error) {
	recordingID = strings.TrimSpace(recordingID)
	if recordingID == "" || expected == "" {
		return false, errBrowserRecordingSaveLocatorInvalid
	}
	return execAffectedOne(s.db.Exec(`DELETE FROM browser_recording_save_locators WHERE recording_id = ? AND locator_json = ?`, recordingID, expected))
}
