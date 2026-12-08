package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Report auto-output queue (export track EX6.4). A project template whose
// definition sets auto.on_run_end produces its report when a run's archive is
// first committed: the archive-save transaction inserts one row per template
// and format (and one "confluence" row when the template publishes a page),
// and the execution leader at slot 0 drains the queue. A row never changes
// the run's recorded outcome.
const (
	ReportAutoOutputQueued     = "queued"
	ReportAutoOutputGenerating = "generating"
	ReportAutoOutputComplete   = "complete"
	ReportAutoOutputFailed     = "failed"
	ReportAutoOutputAbandoned  = "abandoned"

	// ReportAutoOutputMaxAttempts bounds the attempts on one row; a row that
	// fails this many times stays failed.
	ReportAutoOutputMaxAttempts = 3
	// ReportAutoOutputFormatConfluence is the row of the Confluence page a
	// template publishes (auto.confluence).
	ReportAutoOutputFormatConfluence = "confluence"
	// reportAutoOutputStaleClaim is how long a generating row is held before
	// another sweep may take it over (a controller that died mid-render).
	reportAutoOutputStaleClaim       = 15 * time.Minute
	reportAutoOutputMaxErrorBytes    = 2 << 10
	reportAutoOutputMaxArtifactBytes = 4 << 10
)

// ErrReportAutoOutputClaimLost is a finish whose claim no longer holds the
// row: a stale claim another sweep took over, or a row given up meanwhile.
var ErrReportAutoOutputClaimLost = errors.New("report auto-output claim was lost")

// ReportAutoOutput is one queued run-end report.
type ReportAutoOutput struct {
	TestID       string    `json:"test_id"`
	DefinitionID string    `json:"definition_id"`
	Format       string    `json:"format"`
	Status       string    `json:"status"`
	Attempts     int       `json:"attempts"`
	Error        string    `json:"error,omitempty"`
	Artifact     string    `json:"artifact,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	// UpdatedAt is when the row last changed, except on a queued row whose
	// run was passed over (its error begins "waiting to retry:"): there it is
	// the time the row may next run, which can be in the future.
	UpdatedAt time.Time `json:"updated_at"`
}

// ReportAutoOutputStore is the queue's store.
type ReportAutoOutputStore interface {
	// ListReportAutoOutputs lists a run's rows by template and format.
	ListReportAutoOutputs(testID string) ([]ReportAutoOutput, error)
	// ListPendingReportAutoOutputs lists rows a sweep must look at, oldest
	// update first: those it may claim (queued, a deferred row once its wait
	// is over; a failed row last tried at least retryAfter ago; or a
	// generating row whose claim went stale; each with attempts left) and a
	// stale claim with no attempt left, which the sweep ends (complete when
	// its file or page was published, else failed).
	ListPendingReportAutoOutputs(limit int, retryAfter time.Duration) ([]ReportAutoOutput, error)
	// DeferReportAutoOutputs passes over a run whose processing failed
	// without progress, without counting an attempt. Each of its rows that is
	// not held by a live claim, not finished and not a stale claim on its
	// last attempt (the sweep ends those, after checking whether they were
	// published) is either ended or put back: a row queued at least maxAge
	// ago that was already deferred before (its error begins "waiting to
	// retry:") fails with no attempt left (the reason recorded), so a run
	// that can never be processed ends; any other row with attempts left
	// (queued, failed, or a stale claim) becomes queued with the error
	// "waiting to retry: <reason>", followed by the row's own last failure
	// when it had one, and is not listed again for delay (its update time is
	// the time it may next run).
	DeferReportAutoOutputs(testID string, delay, maxAge time.Duration, reason string) error
	// RequeueReportAutoOutputClaim gives back the claim attempt holds on a
	// row without counting the attempt: the row is queued again, due now.
	// Used when the controller lost leadership before anything of the
	// attempt was stored. A row that claim no longer holds is left as it is
	// and ErrReportAutoOutputClaimLost returned.
	RequeueReportAutoOutputClaim(testID, definitionID, format string, attempt int) error
	// RefreshReportAutoOutputClaim keeps the claim attempt holds on a row
	// from going stale and, when artifact is not empty, records it on the
	// row (a Confluence row's page title, kept across attempts). A row that
	// claim no longer holds is left as it is and ErrReportAutoOutputClaimLost
	// returned.
	RefreshReportAutoOutputClaim(testID, definitionID, format string, attempt int, artifact string) error
	// ClaimReportAutoOutput marks a pending row generating and counts the
	// attempt; false (no error) is a row another sweep holds, one that is
	// finished, or one with no attempt left.
	ClaimReportAutoOutput(testID, definitionID, format string, retryAfter time.Duration) (*ReportAutoOutput, bool, error)
	// FinishReportAutoOutput records the end of the attempt claimed as
	// attempt (the claimed row's Attempts): complete with its artifact, or
	// failed with the error. A row that claim no longer holds is left as it
	// is and ErrReportAutoOutputClaimLost returned; sql.ErrNoRows is a row
	// that does not exist.
	FinishReportAutoOutput(testID, definitionID, format string, attempt int, status, artifact, message string) error
	// GiveUpReportAutoOutput ends a row that will never succeed: abandoned
	// (its template is gone) or failed with no attempt left. A complete row
	// is kept.
	GiveUpReportAutoOutput(testID, definitionID, format, status, message string) error
}

const reportAutoOutputColumns = `test_id, definition_id, format, status, attempts, error, artifact, created_at, updated_at`

func scanReportAutoOutput(row capacityRowScanner) (ReportAutoOutput, error) {
	var out ReportAutoOutput
	err := row.Scan(&out.TestID, &out.DefinitionID, &out.Format, &out.Status, &out.Attempts, &out.Error, &out.Artifact, &out.CreatedAt, &out.UpdatedAt)
	return out, err
}

func collectReportAutoOutputs(rows *sql.Rows, err error) ([]ReportAutoOutput, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReportAutoOutput{}
	for rows.Next() {
		item, err := scanReportAutoOutput(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListReportAutoOutputs(testID string) ([]ReportAutoOutput, error) {
	return collectReportAutoOutputs(s.db.Query(`SELECT `+reportAutoOutputColumns+` FROM report_auto_outputs WHERE test_id = ? ORDER BY definition_id, format`, strings.TrimSpace(testID)))
}

// reportAutoOutputPendingCondition is the claimable rows: attempts left and
// queued (once its update time, the time a deferred row may next run, has
// come), a failed row past its retry delay, or a stale generating claim.
// Parameters: max attempts, now, retry cutoff, stale cutoff.
const reportAutoOutputPendingCondition = `attempts < ? AND ((status = 'queued' AND updated_at <= ?) OR (status = 'failed' AND updated_at <= ?) OR (status = 'generating' AND updated_at < ?))`

// reportAutoOutputListedCondition is the rows a sweep looks at: the
// claimable rows and a stale claim with no attempt left (which the sweep
// ends, after checking whether its file reached the archive).
const reportAutoOutputListedCondition = `((` + reportAutoOutputPendingCondition + `) OR (status = 'generating' AND updated_at < ?))`

func (s *SQLiteStore) ListPendingReportAutoOutputs(limit int, retryAfter time.Duration) ([]ReportAutoOutput, error) {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	now := time.Now().UTC()
	stale := now.Add(-reportAutoOutputStaleClaim)
	return collectReportAutoOutputs(s.db.Query(`SELECT `+reportAutoOutputColumns+` FROM report_auto_outputs WHERE `+reportAutoOutputListedCondition+` ORDER BY updated_at, test_id, definition_id, format LIMIT ?`,
		ReportAutoOutputMaxAttempts, now, now.Add(-retryAfter), stale, stale, limit))
}

// reportAutoOutputOpenCondition is the rows a deferral may touch: not
// finished, not held by a live claim, and not a stale claim on its last
// attempt (the sweep ends it after checking whether it was published).
// Parameters: max attempts, stale cutoff, max attempts.
const reportAutoOutputOpenCondition = `(status = 'queued' OR (status = 'failed' AND attempts < ?) OR (status = 'generating' AND updated_at < ? AND attempts < ?))`

// reportAutoOutputWaitingPrefix begins the error of a deferred row; a row
// that carries it was passed over before, which the deferral bound requires.
const reportAutoOutputWaitingPrefix = "waiting to retry: "

// reportAutoOutputLastFailureSeparator joins a deferred row's waiting reason
// and its own last failure.
const reportAutoOutputLastFailureSeparator = "; last failure: "

// reportAutoOutputDeferredError is a deferred row's error: the waiting
// reason, then the row's own last failure when it had one (kept across
// deferrals, so a later deferral does not lose it).
func reportAutoOutputDeferredError(previous, reason string) string {
	previous = strings.TrimSpace(previous)
	lastFailure := previous
	if strings.HasPrefix(previous, reportAutoOutputWaitingPrefix) {
		lastFailure = ""
		if i := strings.Index(previous, reportAutoOutputLastFailureSeparator); i >= 0 {
			lastFailure = strings.TrimSpace(previous[i+len(reportAutoOutputLastFailureSeparator):])
		}
	}
	waiting := reportAutoOutputWaitingPrefix + reason
	if lastFailure == "" {
		return truncateReportAutoOutputText(waiting, reportAutoOutputMaxErrorBytes)
	}
	// The last failure keeps at least half the room.
	waiting = truncateReportAutoOutputText(waiting, reportAutoOutputMaxErrorBytes/2)
	return truncateReportAutoOutputText(waiting+reportAutoOutputLastFailureSeparator+lastFailure, reportAutoOutputMaxErrorBytes)
}

func (s *SQLiteStore) DeferReportAutoOutputs(testID string, delay, maxAge time.Duration, reason string) error {
	testID = strings.TrimSpace(testID)
	now := time.Now().UTC()
	stale := now.Add(-reportAutoOutputStaleClaim)
	if delay < 0 {
		delay = 0
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "the run's reports could not be processed"
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// The bound: a run already passed over, that still could not be
	// processed maxAge after its rows were queued, ends. A run's first
	// deferral never ends it, however old its rows (no drain for a day).
	if _, err := tx.Exec(`UPDATE report_auto_outputs SET status = 'failed', attempts = CASE WHEN attempts < ? THEN ? ELSE attempts END, error = ?, updated_at = ? WHERE test_id = ? AND created_at <= ? AND status = 'queued' AND error LIKE ?`,
		ReportAutoOutputMaxAttempts, ReportAutoOutputMaxAttempts,
		truncateReportAutoOutputText("gave up: the run's reports could not be processed for "+reportAutoOutputDurationText(maxAge)+": "+reason, reportAutoOutputMaxErrorBytes),
		now, testID, now.Add(-maxAge), reportAutoOutputWaitingPrefix+"%"); err != nil {
		return err
	}
	// The rest waits: queued again, not listed before now+delay, each row
	// keeping its own last failure after the waiting reason.
	type openRow struct{ definitionID, format, status, previous string }
	rows, err := tx.Query(`SELECT definition_id, format, status, error FROM report_auto_outputs WHERE test_id = ? AND attempts < ? AND `+reportAutoOutputOpenCondition+` ORDER BY definition_id, format`,
		testID, ReportAutoOutputMaxAttempts, ReportAutoOutputMaxAttempts, stale, ReportAutoOutputMaxAttempts)
	if err != nil {
		return err
	}
	var open []openRow
	for rows.Next() {
		var row openRow
		if err := rows.Scan(&row.definitionID, &row.format, &row.status, &row.previous); err != nil {
			rows.Close()
			return err
		}
		open = append(open, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, row := range open {
		// Fenced on the row as read: a claim or finish in between wins.
		if _, err := tx.Exec(`UPDATE report_auto_outputs SET status = 'queued', error = ?, updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status = ? AND error = ? AND attempts < ? AND `+reportAutoOutputOpenCondition,
			reportAutoOutputDeferredError(row.previous, reason), now.Add(delay), testID, row.definitionID, row.format, row.status, row.previous,
			ReportAutoOutputMaxAttempts, ReportAutoOutputMaxAttempts, stale, ReportAutoOutputMaxAttempts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) RequeueReportAutoOutputClaim(testID, definitionID, format string, attempt int) error {
	r, err := s.db.Exec(`UPDATE report_auto_outputs SET status = 'queued', attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END, error = '', updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status = 'generating' AND attempts = ?`,
		time.Now().UTC(), testID, definitionID, format, attempt)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrReportAutoOutputClaimLost
	}
	return nil
}

func (s *SQLiteStore) RefreshReportAutoOutputClaim(testID, definitionID, format string, attempt int, artifact string) error {
	now := time.Now().UTC()
	var r sql.Result
	var err error
	if artifact = truncateReportAutoOutputText(artifact, reportAutoOutputMaxArtifactBytes); artifact != "" {
		r, err = s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ?, artifact = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status = 'generating' AND attempts = ?`,
			now, artifact, testID, definitionID, format, attempt)
	} else {
		r, err = s.db.Exec(`UPDATE report_auto_outputs SET updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status = 'generating' AND attempts = ?`,
			now, testID, definitionID, format, attempt)
	}
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrReportAutoOutputClaimLost
	}
	return nil
}

func (s *SQLiteStore) ClaimReportAutoOutput(testID, definitionID, format string, retryAfter time.Duration) (*ReportAutoOutput, bool, error) {
	now := time.Now().UTC()
	claimed, err := execAffectedOne(s.db.Exec(`UPDATE report_auto_outputs SET status = 'generating', attempts = attempts + 1, error = '', updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND `+reportAutoOutputPendingCondition,
		now, testID, definitionID, format, ReportAutoOutputMaxAttempts, now, now.Add(-retryAfter), now.Add(-reportAutoOutputStaleClaim)))
	if err != nil {
		return nil, false, err
	}
	item, err := scanReportAutoOutput(s.db.QueryRow(`SELECT `+reportAutoOutputColumns+` FROM report_auto_outputs WHERE test_id = ? AND definition_id = ? AND format = ?`, testID, definitionID, format))
	if err != nil {
		return nil, false, err
	}
	return &item, claimed, nil
}

func (s *SQLiteStore) FinishReportAutoOutput(testID, definitionID, format string, attempt int, status, artifact, message string) error {
	if status != ReportAutoOutputComplete && status != ReportAutoOutputFailed {
		return errors.New("invalid report auto-output status")
	}
	if status == ReportAutoOutputComplete {
		message = ""
	}
	// The claim fence: only the generating row of this attempt is finished.
	r, err := s.db.Exec(`UPDATE report_auto_outputs SET status = ?, artifact = ?, error = ?, updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status = 'generating' AND attempts = ?`,
		status, truncateReportAutoOutputText(artifact, reportAutoOutputMaxArtifactBytes), truncateReportAutoOutputText(message, reportAutoOutputMaxErrorBytes), time.Now().UTC(), testID, definitionID, format, attempt)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM report_auto_outputs WHERE test_id = ? AND definition_id = ? AND format = ?`, testID, definitionID, format).Scan(&rows); err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return ErrReportAutoOutputClaimLost
}

func (s *SQLiteStore) GiveUpReportAutoOutput(testID, definitionID, format, status, message string) error {
	if status != ReportAutoOutputAbandoned && status != ReportAutoOutputFailed {
		return errors.New("invalid report auto-output status")
	}
	_, err := s.db.Exec(`UPDATE report_auto_outputs SET status = ?, error = ?, attempts = CASE WHEN attempts < ? THEN ? ELSE attempts END, updated_at = ? WHERE test_id = ? AND definition_id = ? AND format = ? AND status <> 'complete'`,
		status, truncateReportAutoOutputText(message, reportAutoOutputMaxErrorBytes), ReportAutoOutputMaxAttempts, ReportAutoOutputMaxAttempts, time.Now().UTC(), testID, definitionID, format)
	return err
}

// reportAutoOutputDurationText is a deferral bound in words ("24 hours").
func reportAutoOutputDurationText(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		if d == time.Hour {
			return "1 hour"
		}
		return strconv.FormatInt(int64(d/time.Hour), 10) + " hours"
	case d >= time.Minute && d%time.Minute == 0:
		if d == time.Minute {
			return "1 minute"
		}
		return strconv.FormatInt(int64(d/time.Minute), 10) + " minutes"
	default:
		return d.String()
	}
}

func truncateReportAutoOutputText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// reportAutoOutputFormatToken is a stored format the queue accepts; the API
// decides which it can render and fails the rest visibly.
var reportAutoOutputFormatToken = regexp.MustCompile(`^[a-z][a-z0-9_]{0,15}$`)

// storedReportDefinitionAuto is the part of a stored template the enqueue
// reads. The API validated the definition when it was saved.
type storedReportDefinitionAuto struct {
	Auto *struct {
		OnRunEnd   bool     `json:"on_run_end"`
		Formats    []string `json:"formats"`
		Confluence bool     `json:"confluence"`
	} `json:"auto"`
}

// reportAutoOutputFormatsFor is the rows a stored template queues for a run:
// its formats, deduplicated, then "confluence" when it publishes a page.
// nil when the template does not generate at run end.
func reportAutoOutputFormatsFor(definitionJSON string) []string {
	var def storedReportDefinitionAuto
	if err := json.Unmarshal([]byte(definitionJSON), &def); err != nil || def.Auto == nil || !def.Auto.OnRunEnd {
		return nil
	}
	formats := []string{}
	seen := map[string]bool{}
	for _, format := range def.Auto.Formats {
		format = strings.ToLower(strings.TrimSpace(format))
		if !reportAutoOutputFormatToken.MatchString(format) || format == ReportAutoOutputFormatConfluence || seen[format] {
			continue
		}
		seen[format] = true
		formats = append(formats, format)
	}
	if def.Auto.Confluence {
		formats = append(formats, ReportAutoOutputFormatConfluence)
	}
	return formats
}

// enqueueReportAutoOutputsTx queues, inside the archive-save transaction, a
// row per template of the run's project that generates at run end, and per
// format. A row already queued for the run is kept as it is, so a re-save
// queues nothing twice.
func enqueueReportAutoOutputsTx(tx *storeTx, testID, projectID string) error {
	rows, err := tx.Query(`SELECT id, definition_json FROM report_definitions WHERE project_id = ? ORDER BY id`, normalizeProjectID(projectID))
	if err != nil {
		return err
	}
	type queued struct{ definitionID, format string }
	var pending []queued
	for rows.Next() {
		var id, definitionJSON string
		if err := rows.Scan(&id, &definitionJSON); err != nil {
			rows.Close()
			return err
		}
		for _, format := range reportAutoOutputFormatsFor(definitionJSON) {
			pending = append(pending, queued{definitionID: id, format: format})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, item := range pending {
		if _, err := tx.Exec(`INSERT INTO report_auto_outputs (`+reportAutoOutputColumns+`) VALUES (?, ?, ?, 'queued', 0, '', '', ?, ?) ON CONFLICT(test_id, definition_id, format) DO NOTHING`,
			testID, item.definitionID, item.format, now, now); err != nil {
			return err
		}
	}
	return nil
}
