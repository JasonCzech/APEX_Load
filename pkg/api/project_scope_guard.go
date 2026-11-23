package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

// storage.AllProjects ("*") is an internal list scope, not part of the HTTP
// contract. A client that wants every project it may see omits project_id;
// a client-sent "*" is refused at the request boundary so it can neither
// widen a read (storage would treat it as "every project") nor be stored as a
// row's project (which would then read back as every project).
const allProjectsSentinelRejection = `project_id "*" is not a project id; omit project_id to list every project you can see`

// isAllProjectsSentinel reports whether a request-supplied project id is the
// internal list sentinel.
func isAllProjectsSentinel(projectID string) bool {
	return storage.IsAllProjects(projectID)
}

// rejectAllProjectsSentinelQuery refuses any request whose project_id query
// parameter is the sentinel. It wraps every CORS-wrapped route, so it also
// covers global principals, whose reads skip the per-route project lookup.
func rejectAllProjectsSentinelQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r != nil && r.URL != nil {
			for _, value := range r.URL.Query()["project_id"] {
				if isAllProjectsSentinel(value) {
					writeError(w, http.StatusBadRequest, allProjectsSentinelRejection)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// refuseAllProjectsSentinel writes a 400 and returns false when a
// request-supplied project id is the list sentinel. Create handlers whose
// storage write already locks the owning project row (so a missing project is
// refused there) use this; the others use requireStorableProjectID.
func refuseAllProjectsSentinel(w http.ResponseWriter, projectID string) bool {
	if isAllProjectsSentinel(projectID) {
		writeError(w, http.StatusBadRequest, allProjectsSentinelRejection)
		return false
	}
	return true
}

// requireStorableProjectID validates a request-supplied project id that a
// create handler is about to store as a row's project. It refuses the list
// sentinel and, when metadata storage is configured, a project that does not
// exist (an empty id means the default project, which always exists). It
// writes the error response and returns false when the id is refused.
func (s *Server) requireStorableProjectID(w http.ResponseWriter, projectID string) bool {
	if !refuseAllProjectsSentinel(w, projectID) {
		return false
	}
	if s == nil || s.store == nil {
		return true
	}
	normalized := normalizeProjectID(strings.TrimSpace(projectID))
	if _, err := s.store.GetProject(normalized); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("project %q not found", normalized))
			return false
		}
		writeError(w, http.StatusServiceUnavailable, "failed to verify project")
		return false
	}
	return true
}
