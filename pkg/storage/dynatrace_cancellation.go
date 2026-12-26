package storage

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

// PollDynatraceCancellationJobs discovers bounded direct cleanup work after
// terminality. The private cursor survives archive closure and owner changes;
// cleanup cannot extend collection or mutate canonical observations.
func (s *SQLiteStore) PollDynatraceCancellationJobs(now time.Time, limit int) ([]RunMonitorJob, error) {
	if now.IsZero() || limit < 1 || limit > 100 {
		return nil, errors.New("invalid Dynatrace cancellation poll")
	}
	rows, err := s.db.Query(dynatraceCancellationJobsQuery, dynatraceCancellationJobsArgs(now, limit)...)
	if err != nil {
		return nil, err
	}
	jobs, err := readRunMonitorJobs(rows)
	if err != nil {
		return nil, err
	}
	out := make([]RunMonitorJob, 0, len(jobs))
	for _, job := range jobs {
		if job.Source.Pack == monitorprovider.PackDynatrace && job.Source.ExecutorMode == "direct" && job.DynatraceSnapshot != nil && (job.ProviderCursor != "" || job.AbandonedCursor != "") {
			out = append(out, job)
		}
	}
	return out, nil
}

// dynatraceCancellationJobsQuery reads the jobs that may hold Dynatrace
// cleanup work by the promoted pack and has_provider_cursor columns
// (idx_run_monitor_jobs_pack_has_provider_cursor_expires_at_id), in expiry
// order.
var dynatraceCancellationJobsQuery = `SELECT payload,state,next_sequence FROM run_monitor_jobs WHERE pack=? AND has_provider_cursor=? AND collector_id='' AND (state IN ` + monitorJobEndedIn + ` OR expires_at<=?) ORDER BY expires_at,id LIMIT ?`

func dynatraceCancellationJobsArgs(now time.Time, limit int) []any {
	return joinArgs([]any{monitorprovider.PackDynatrace, true}, monitorJobEndedArgs, []any{now.UTC(), limit})
}

func (s *SQLiteStore) ClearDynatraceCancellationCursorFenced(project, jobID, cursor, leaseName, owner string, generation uint64) (bool, error) {
	if project == "" || jobID == "" || cursor == "" || len(cursor) > 16<<10 || leaseName != "" && (owner == "" || generation == 0) {
		return false, errors.New("invalid Dynatrace cancellation completion")
	}
	var (
		slot int
		tx   *storeTx
		err  error
	)
	if leaseName != "" {
		var slotErr error
		slot, slotErr = resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, errors.New("monitor execution owner fence rejected")
		}
		tx, err = s.beginExecutionLeaseTermTransaction(leaseName, owner, generation)
		if err == nil && tx == nil {
			return false, errors.New("monitor execution owner fence rejected")
		}
	} else {
		tx, err = s.db.Begin()
	}
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = lockProjectForOwnedMutation(tx, project); err != nil {
		return false, err
	}
	var body, state string
	var expires time.Time
	var currentSlot int
	if err = tx.QueryRow(`SELECT j.payload,j.state,j.expires_at,t.execution_slot FROM run_monitor_jobs j JOIN tests t ON t.id=j.test_id AND t.project_id=j.project_id WHERE j.id=? AND j.project_id=? AND j.collector_id=''`, jobID, project).Scan(&body, &state, &expires, &currentSlot); err != nil {
		return false, err
	}
	if leaseName != "" && currentSlot != slot {
		return false, errors.New("monitor execution owner fence rejected")
	}
	var job RunMonitorJob
	if err = json.Unmarshal([]byte(body), &job); err != nil {
		return false, err
	}
	if job.Source.Pack != monitorprovider.PackDynatrace || job.Source.ExecutorMode != "direct" || job.ProviderCursor != cursor && job.AbandonedCursor != cursor || state != "stopped" && state != "incomplete" && expires.After(time.Now().UTC()) {
		return false, nil
	}
	if job.ProviderCursor == cursor {
		job.ProviderCursor = ""
	}
	if job.AbandonedCursor == cursor {
		job.AbandonedCursor = ""
	}
	job.State = state
	raw, err := json.Marshal(job)
	if err != nil {
		return false, err
	}
	values, err := runMonitorJobPayloadValues(string(raw))
	if err != nil {
		return false, err
	}
	result, err := tx.Exec(`UPDATE run_monitor_jobs SET `+runMonitorJobPayloadSet+` WHERE id=? AND project_id=? AND payload=?`, joinArgs(values, []any{jobID, project, body})...)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, tx.Commit()
}
