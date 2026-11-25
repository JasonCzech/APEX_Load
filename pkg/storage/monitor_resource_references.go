package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// monitorSourceJobInUseQuery finds a live job of a monitor source.
var monitorSourceJobInUseQuery = `SELECT 1 FROM run_monitor_jobs WHERE project_id=? AND source_id=? AND state IN ` + monitorJobLiveIn + ` LIMIT 1`

// Source deletion and preparation consumption share the project row lock.
// Checking both sides of the handoff prevents deleting a resource between the
// prepared authorization and its immutable active job.
func monitorResourceInUseTx(tx *storeTx, project, source, connection string) (bool, error) {
	if source != "" {
		// A job names its source in source_id (idx_monitor_jobs_source).
		var one int
		err := tx.QueryRow(monitorSourceJobInUseQuery, joinArgs([]any{project, source}, monitorJobLiveArgs)...).Scan(&one)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	if connection != "" {
		// Only Elastic jobs name a connection; pack is promoted (WP5.6).
		jobs, err := tx.Query(`SELECT payload FROM run_monitor_jobs WHERE project_id=? AND pack='elastic' AND state IN `+monitorJobLiveIn, joinArgs([]any{project}, monitorJobLiveArgs)...)
		if err != nil {
			return false, err
		}
		inUse := false
		for jobs.Next() && !inUse {
			var body string
			if err = jobs.Scan(&body); err != nil {
				jobs.Close()
				return false, err
			}
			var job RunMonitorJob
			if err = json.Unmarshal([]byte(body), &job); err != nil {
				jobs.Close()
				return false, err
			}
			inUse = job.Source.ConnectionID == connection
		}
		err = jobs.Err()
		jobs.Close()
		if err != nil || inUse {
			return inUse, err
		}
	}
	rows, err := tx.Query(`SELECT p.payload FROM preparations p JOIN tests t ON t.id=p.test_id AND t.project_id=p.project_id WHERE p.project_id=? AND (p.state IN `+preparationOpenIn+` OR (p.state='consumed' AND t.status IN `+monitorReferenceRunStatusIn+` AND NOT EXISTS (SELECT 1 FROM run_monitor_jobs j WHERE j.project_id=p.project_id AND j.test_id=p.test_id)))`,
		joinArgs([]any{project}, preparationOpenArgs, monitorReferenceRunStatusArgs)...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return false, err
		}
		var preparation Preparation
		if err = json.Unmarshal([]byte(body), &preparation); err != nil {
			return false, err
		}
		if preparation.Monitors == nil {
			continue
		}
		for _, selected := range preparation.Monitors.Sources {
			if source != "" && selected.ID == source || connection != "" && selected.Pack == "elastic" && selected.ConnectionID == connection {
				return true, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	rows.Close()
	if connection == "" {
		return false, nil
	}
	inspections, err := tx.Query(`SELECT `+elasticInspectionColumns+` FROM elastic_inspections WHERE project_id=? AND connection_id=?`, project, connection)
	if err != nil {
		return false, err
	}
	defer inspections.Close()
	now := time.Now().UTC()
	for inspections.Next() {
		op, err := scanElasticInspection(inspections)
		if err != nil {
			return false, err
		}
		if elasticInspectionNeedsCredentials(op, now) {
			return true, nil
		}
	}
	return false, inspections.Err()
}
