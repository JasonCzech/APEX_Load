package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	testNoteBodyMaxCharacters = 64000
	defaultTestNoteListLimit  = 100
	maxTestNoteListLimit      = 250
)

type testNotesListResponse struct {
	TestID string              `json:"test_id"`
	Notes  []*storage.TestNote `json:"notes"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
}

type testNoteRequest struct {
	Body              string     `json:"body"`
	ExpectedUpdatedAt *time.Time `json:"expected_updated_at,omitempty"`
}

type atomicTestNoteArchiveStore interface {
	CreateTestNoteAndArchiveRefresh(note *storage.TestNote) error
	UpdateTestNoteAndArchiveRefresh(note *storage.TestNote) error
	DeleteTestNoteAndArchiveRefresh(id string, testID string) error
}

type fencedTestNoteArchiveStore interface {
	CreateTestNoteAndArchiveRefreshIfLeaseHeld(note *storage.TestNote, leaseName, leaseOwnerID string) (bool, error)
	UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld(note *storage.TestNote, expectedUpdatedAt time.Time, leaseName, leaseOwnerID string) (bool, bool, error)
	DeleteTestNoteAndArchiveRefreshIfLeaseHeld(id, testID, leaseName, leaseOwnerID string) (bool, error)
}

func (s *Server) handleTestNoteFencedRejection(w http.ResponseWriter, leaseName, leaseOwner string) {
	if s.runner == nil || !s.runner.durableExecutionLeaseStillHeld(leaseName, leaseOwner) {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	writeOwnerSlotMismatchConflict(w, "test note ownership moved to another controller slot")
}

func (s *Server) checkTestExecutionSlotForNoteMutation(ctx context.Context, testID string) error {
	if s == nil || s.runner == nil {
		return nil
	}
	err := s.runner.checkTestExecutionSlot(testID)
	if err == nil {
		return nil
	}
	if !s.scaleOutEnabled || s.runner.runnerExecutionSlot() != 0 || s.store == nil {
		return err
	}
	rec, getErr := s.store.GetTest(testID)
	if getErr == nil && rec != nil && rec.ExecutionSlot >= 1 &&
		recordEffectivePlacementState(rec) == "in_window" &&
		isTerminalTestStatus(rec.Status) &&
		!s.runner.isRemoteWorkerInWindowLeaseActive(ctx, rec.ExecutionSlot) {
		return nil
	}
	return err
}

func (s *Server) handleListTestNotes(w http.ResponseWriter, r *http.Request) {
	limit, offset := parseLimitOffsetQuery(r, defaultTestNoteListLimit)
	if limit > maxTestNoteListLimit {
		limit = maxTestNoteListLimit
	}
	testID := r.PathValue("id")
	test, ok := s.runner.GetTest(testID)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	testID = test.ID
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	var notes []*storage.TestNote
	var err error
	if paged, ok := s.store.(interface {
		ListTestNotesPage(string, int, int) ([]*storage.TestNote, error)
	}); ok {
		notes, err = paged.ListTestNotesPage(testID, limit, offset)
	} else {
		notes, err = s.store.ListTestNotes(testID)
		if err == nil {
			if offset >= len(notes) {
				notes = []*storage.TestNote{}
			} else {
				end := len(notes)
				if limit < len(notes)-offset {
					end = offset + limit
				}
				notes = notes[offset:end]
			}
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load test notes: "+err.Error())
		return
	}
	if notes == nil {
		notes = []*storage.TestNote{}
	}
	writeJSON(w, http.StatusOK, testNotesListResponse{TestID: testID, Notes: notes, Limit: limit, Offset: offset})
}

func (s *Server) handleCreateTestNote(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	testID := r.PathValue("id")
	test, ok := s.runner.GetTest(testID)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if err := s.checkTestExecutionSlotForNoteMutation(r.Context(), test.ID); err != nil {
		writeOwnerSlotMismatchConflict(w, err.Error())
		return
	}
	testID = test.ID
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	body, _, ok := decodeTestNoteBody(w, r)
	if !ok {
		return
	}
	// Notes are stored at microseconds, and an edit sends this updated_at back.
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	actor := firstNonEmpty(actorDisplay, actorSubject)
	note := &storage.TestNote{
		ID:        newTestNoteID(),
		TestID:    testID,
		Body:      body,
		CreatedAt: now,
		UpdatedAt: now,
		CreatedBy: actor,
		UpdatedBy: actor,
	}
	var err error
	if s.runner != nil && s.runner.durableExecutionFence {
		fencedStore, ok := s.store.(fencedTestNoteArchiveStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "test note persistence does not support execution-lease fencing")
			return
		}
		leaseOwner, leaseErr := s.runner.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			writeNotExecutionLeader(w, "", leaseErr)
			return
		}
		var held bool
		held, err = fencedStore.CreateTestNoteAndArchiveRefreshIfLeaseHeld(note, s.runner.executionLeaseName(), leaseOwner)
		if err == nil && !held {
			s.handleTestNoteFencedRejection(w, s.runner.executionLeaseName(), leaseOwner)
			return
		}
	} else if atomicStore, ok := s.store.(atomicTestNoteArchiveStore); ok {
		err = atomicStore.CreateTestNoteAndArchiveRefresh(note)
	} else {
		err = s.store.CreateTestNote(note)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create test note: "+err.Error())
		return
	}
	projectID, _, _ := resolveTestProjectID(r, s.store)
	s.recordAuditEvent(r, "test.notes.create", "success", "test", testID, projectID, map[string]any{
		"note_id": note.ID,
	})
	s.scheduleTestNotesArchiveRefresh(testID)
	writeJSON(w, http.StatusCreated, note)
}

func (s *Server) handleUpdateTestNote(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	testID := r.PathValue("id")
	noteID := r.PathValue("note_id")
	test, ok := s.runner.GetTest(testID)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if err := s.checkTestExecutionSlotForNoteMutation(r.Context(), test.ID); err != nil {
		writeOwnerSlotMismatchConflict(w, err.Error())
		return
	}
	testID = test.ID
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	body, requestedUpdatedAt, ok := decodeTestNoteBody(w, r)
	if !ok {
		return
	}
	note, err := s.store.GetTestNote(noteID)
	if err != nil || note == nil || note.TestID != testID {
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "test note not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load test note: "+err.Error())
		return
	}
	expectedUpdatedAt := note.UpdatedAt
	if requestedUpdatedAt != nil {
		if requestedUpdatedAt.IsZero() {
			writeError(w, http.StatusBadRequest, "expected_updated_at must be a valid timestamp")
			return
		}
		if !note.UpdatedAt.Equal(*requestedUpdatedAt) {
			writeError(w, http.StatusConflict, "test note changed since it was loaded; reload and retry")
			return
		}
		expectedUpdatedAt = *requestedUpdatedAt
	}
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	note.Body = body
	note.UpdatedAt = time.Now().UTC()
	note.UpdatedBy = firstNonEmpty(actorDisplay, actorSubject)
	if s.runner != nil && s.runner.durableExecutionFence {
		fencedStore, ok := s.store.(fencedTestNoteArchiveStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "test note persistence does not support execution-lease fencing")
			return
		}
		leaseOwner, leaseErr := s.runner.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			writeNotExecutionLeader(w, "", leaseErr)
			return
		}
		var leaseHeld, updated bool
		leaseHeld, updated, err = fencedStore.UpdateTestNoteAndArchiveRefreshIfUnchangedAndLeaseHeld(note, expectedUpdatedAt, s.runner.executionLeaseName(), leaseOwner)
		if err == nil && !leaseHeld {
			s.handleTestNoteFencedRejection(w, s.runner.executionLeaseName(), leaseOwner)
			return
		}
		if err == nil && !updated {
			writeError(w, http.StatusConflict, "test note changed while the update was in flight; reload and retry")
			return
		}
	} else if conditionalStore, ok := s.store.(interface {
		UpdateTestNoteAndArchiveRefreshIfUnchanged(*storage.TestNote, time.Time) (bool, error)
	}); ok {
		var updated bool
		updated, err = conditionalStore.UpdateTestNoteAndArchiveRefreshIfUnchanged(note, expectedUpdatedAt)
		if err == nil && !updated {
			writeError(w, http.StatusConflict, "test note changed while the update was in flight; reload and retry")
			return
		}
	} else if atomicStore, ok := s.store.(atomicTestNoteArchiveStore); ok {
		err = atomicStore.UpdateTestNoteAndArchiveRefresh(note)
	} else {
		err = s.store.UpdateTestNote(note)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "test note not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update test note: "+err.Error())
		return
	}
	projectID, _, _ := resolveTestProjectID(r, s.store)
	s.recordAuditEvent(r, "test.notes.update", "success", "test", testID, projectID, map[string]any{
		"note_id": note.ID,
	})
	s.scheduleTestNotesArchiveRefresh(testID)
	writeJSON(w, http.StatusOK, note)
}

func (s *Server) handleDeleteTestNote(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	testID := r.PathValue("id")
	noteID := r.PathValue("note_id")
	test, ok := s.runner.GetTest(testID)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if err := s.checkTestExecutionSlotForNoteMutation(r.Context(), test.ID); err != nil {
		writeOwnerSlotMismatchConflict(w, err.Error())
		return
	}
	testID = test.ID
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "storage backend unavailable")
		return
	}
	note, err := s.store.GetTestNote(noteID)
	if err != nil || note == nil || note.TestID != testID {
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "test note not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load test note: "+err.Error())
		return
	}
	if s.runner != nil && s.runner.durableExecutionFence {
		fencedStore, ok := s.store.(fencedTestNoteArchiveStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "test note persistence does not support execution-lease fencing")
			return
		}
		leaseOwner, leaseErr := s.runner.requireCurrentExecutionFenceToken()
		if leaseErr != nil {
			writeNotExecutionLeader(w, "", leaseErr)
			return
		}
		var leaseHeld bool
		leaseHeld, err = fencedStore.DeleteTestNoteAndArchiveRefreshIfLeaseHeld(noteID, testID, s.runner.executionLeaseName(), leaseOwner)
		if err == nil && !leaseHeld {
			s.handleTestNoteFencedRejection(w, s.runner.executionLeaseName(), leaseOwner)
			return
		}
	} else if atomicStore, ok := s.store.(atomicTestNoteArchiveStore); ok {
		err = atomicStore.DeleteTestNoteAndArchiveRefresh(noteID, testID)
	} else {
		err = s.store.DeleteTestNote(noteID)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "test note not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete test note: "+err.Error())
		return
	}
	projectID, _, _ := resolveTestProjectID(r, s.store)
	s.recordAuditEvent(r, "test.notes.delete", "success", "test", testID, projectID, map[string]any{
		"note_id": noteID,
	})
	s.scheduleTestNotesArchiveRefresh(testID)
	writeJSON(w, http.StatusOK, map[string]string{"deleted": noteID})
}

func decodeTestNoteBody(w http.ResponseWriter, r *http.Request) (string, *time.Time, bool) {
	var req testNoteRequest
	if !decodeJSONBody(w, r, &req) {
		return "", nil, false
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeError(w, http.StatusBadRequest, "note body cannot be empty")
		return "", nil, false
	}
	if utf8.RuneCountInString(body) > testNoteBodyMaxCharacters {
		writeError(w, http.StatusBadRequest, "note too long (max 64000 characters)")
		return "", nil, false
	}
	return body, req.ExpectedUpdatedAt, true
}
