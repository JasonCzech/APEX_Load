package storage

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

var monitorQuotaKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

// AllocateMonitorQuota admits at most two distinct executor identities to a
// resource for sixty seconds. Each executor must independently enforce half of
// the configured account request budget, shared across its concurrent jobs.
func (s *SQLiteStore) AllocateMonitorQuota(resourceKey, executorID string, now time.Time) (bool, error) {
	if !monitorQuotaKey.MatchString(resourceKey) || executorID == "" || len(executorID) > 256 || strings.ContainsAny(executorID, "\r\n\x00") || now.IsZero() {
		return false, errors.New("invalid monitor quota identity")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now = now.UTC()
	if _, err = tx.Exec(`INSERT INTO appdynamics_quota_pools(resource_key,updated_at) VALUES(?,?) ON CONFLICT(resource_key) DO NOTHING`, resourceKey, now); err != nil {
		return false, err
	}
	// PostgreSQL locks the shared resource row before inspecting its leases;
	// SQLite's write transaction takes its corresponding database write lock.
	if tx.dialect == storeDialectPostgres {
		var locked string
		if err = tx.QueryRow(`SELECT resource_key FROM appdynamics_quota_pools WHERE resource_key=? FOR UPDATE`, resourceKey).Scan(&locked); err != nil {
			return false, err
		}
	} else if _, err = tx.Exec(`UPDATE appdynamics_quota_pools SET updated_at=updated_at WHERE resource_key=?`, resourceKey); err != nil {
		return false, err
	}
	if _, err = tx.Exec(`DELETE FROM appdynamics_quota_leases WHERE resource_key=? AND expires_at<=?`, resourceKey, now); err != nil {
		return false, err
	}
	var current, count int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM appdynamics_quota_leases WHERE resource_key=? AND executor_id=?`, resourceKey, executorID).Scan(&current); err != nil {
		return false, err
	}
	if current == 0 {
		if err = tx.QueryRow(`SELECT COUNT(*) FROM appdynamics_quota_leases WHERE resource_key=?`, resourceKey).Scan(&count); err != nil {
			return false, err
		}
		if count >= 2 {
			return false, tx.Commit()
		}
	}
	if _, err = tx.Exec(`INSERT INTO appdynamics_quota_leases(resource_key,executor_id,expires_at) VALUES(?,?,?) ON CONFLICT(resource_key,executor_id) DO UPDATE SET expires_at=excluded.expires_at`, resourceKey, executorID, now.Add(time.Minute)); err != nil {
		return false, err
	}
	if _, err = tx.Exec(`UPDATE appdynamics_quota_pools SET updated_at=? WHERE resource_key=?`, now, resourceKey); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
