package api

import "strings"

// notificationEventTestAborted is sent once when a run ends ABORTED (HA-18):
// stopped by a user, or by the controller itself, for example a leader that
// is shut down gracefully stops its fail-policy runs. It was broadcast before
// but could not be subscribed to, so a rolling restart ended every
// fail-policy run without telling anyone who subscribed to test_complete and
// test_failed.
const notificationEventTestAborted = "test_aborted"

// The values of a test_aborted notification's aborted_by condition.
const (
	// testAbortOriginUser: a user or API client stopped the run.
	testAbortOriginUser = "user"
	// testAbortOriginControllerShutdown: the controller stopped the run
	// because it was shutting down.
	testAbortOriginControllerShutdown = "controller_shutdown"
	// testAbortOriginControllerFailover: a successor controller finished a
	// stop that was in flight when the previous leader was lost, or ended a
	// run held as interrupted, with no user stop on record.
	testAbortOriginControllerFailover = "controller_failover"
	// testAbortOriginController: any other stop the controller made itself.
	testAbortOriginController = "controller"
)

// noteTestAbortOriginLocked records who stopped test, once: the first stop
// that moved the run to STOPPING (or ABORTED before it started) decides it,
// as stopped_by keeps the first operator. A stop with an actor is a user's;
// one without is the controller's, and a shutdown's while the runner is
// shutting down. The caller holds tr.mu.
func (tr *TestRunner) noteTestAbortOriginLocked(test *ManagedTest, actor testCreationActor) {
	if test == nil || test.abortOrigin != "" {
		return
	}
	switch {
	case strings.TrimSpace(actor.Subject) != "":
		test.abortOrigin = testAbortOriginUser
	case tr.shuttingDown:
		test.abortOrigin = testAbortOriginControllerShutdown
	default:
		test.abortOrigin = testAbortOriginController
	}
}

// noteFailoverAbortOriginLocked marks a run whose ABORTED outcome a
// successor decided without having received its stop. It is noted when the
// outcome is applied (completeAdoptedRunAfterStopProof, the interrupted-run
// finalizer), never when Phase A binds it: stop proof can still fail, and
// the run, held as interrupted, then be ended by another stop, whose origin
// is the one reported. The origin is held in memory only: a lost leader's
// shutdown stop that a successor finishes reports controller_failover, as
// the successor never saw the shutdown. The caller holds tr.mu.
func noteFailoverAbortOriginLocked(test *ManagedTest) {
	if test != nil && test.abortOrigin == "" {
		test.abortOrigin = testAbortOriginControllerFailover
	}
}

// testAbortOrigin is who aborted test: a stop recorded with an operator
// (stopped_by, durable, so it holds across a failover) is a user's;
// otherwise the origin this process noted, and the controller when none was.
func testAbortOrigin(test *ManagedTest) string {
	if test == nil {
		return testAbortOriginController
	}
	if strings.TrimSpace(test.StoppedBySubject) != "" {
		return testAbortOriginUser
	}
	if test.abortOrigin != "" {
		return test.abortOrigin
	}
	return testAbortOriginController
}

// applyTestAbortedNotificationDetail says who aborted the run in a
// test_aborted notification: the machine-readable aborted_by condition, a
// summary, and warning severity when it was not a user (an abort nobody asked
// for).
func applyTestAbortedNotificationDetail(event *NotificationEvent, test *ManagedTest) {
	origin := testAbortOrigin(test)
	event.Conditions = append(event.Conditions, "aborted_by="+origin)
	switch origin {
	case testAbortOriginUser:
		// Who it was stays on the run (stopped_by); webhook receivers such as
		// chat channels are not sent the operator's identity.
		event.Summary = "Aborted by a user"
		return
	case testAbortOriginControllerShutdown:
		event.Summary = "Aborted by the controller: it was shut down while the run was active"
	case testAbortOriginControllerFailover:
		event.Summary = "Aborted by the controller after a controller failover"
	default:
		event.Summary = "Aborted by the controller"
	}
	event.Severity = "warning"
}
