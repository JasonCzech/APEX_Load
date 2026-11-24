package storage

import "time"

// RunNotificationClaimStore records a run's once-only notifications, so a
// repeated archive attach (an adjunct refresh, a recovered publication, a new
// leader) never announces the same run again.
type RunNotificationClaimStore interface {
	// ClaimRunNotification reports true for the first claim of a run's
	// notification kind, and false once it was claimed or when the run no
	// longer exists (a deletion that raced the announcement).
	ClaimRunNotification(testID, kind string, now time.Time) (bool, error)
}

func (s *SQLiteStore) ClaimRunNotification(testID, kind string, now time.Time) (bool, error) {
	// The claim row references its run, so a claim for a deleted run fails on
	// the foreign key and a deletion racing the announcement leaves no claim
	// behind. On PostgreSQL the key check waits for a deletion that holds the
	// run row and then fails once it commits.
	claimed, err := execAffectedOne(s.db.Exec(`INSERT INTO run_notification_claims (test_id, kind, claimed_at, marker) VALUES (?, ?, ?, '')
		ON CONFLICT(test_id, kind) DO NOTHING`, testID, kind, now.UTC()))
	if isForeignKeyConstraintErr(err) {
		return false, nil
	}
	return claimed, err
}
