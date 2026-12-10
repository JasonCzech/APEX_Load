package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/storage"
)

func (s *Server) handleListExecutionPlanApprovals(w http.ResponseWriter, r *http.Request) {
	limit, offset := parseLimitOffsetQuery(r, defaultScheduleHistoryListLimit)
	if limit > maxScheduleHistoryListLimit {
		limit = maxScheduleHistoryListLimit
	}
	approvals, err := s.executionPlanDomainService().ListApprovals(r.PathValue("id"), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": approvals, "count": len(approvals), "limit": limit, "offset": offset})
}

// OpenAPI-Responses: 409, 503
func (s *Server) handleApproveExecutionPlanApproval(w http.ResponseWriter, r *http.Request) {
	s.resolveExecutionPlanApproval(w, r, true, "execution_plan.approval.approve")
}

// OpenAPI-Responses: 409, 503
func (s *Server) handleRejectExecutionPlanApproval(w http.ResponseWriter, r *http.Request) {
	s.resolveExecutionPlanApproval(w, r, false, "execution_plan.approval.reject")
}

func (s *Server) resolveExecutionPlanApproval(w http.ResponseWriter, r *http.Request, approve bool, action string) {
	// Scale-out only: HA without scale-out serves these on every controller.
	if !requireScaleOutPrimaryLeader(s, w) {
		return
	}
	planID := r.PathValue("id")
	approvalIDParam := r.PathValue("approval_id")
	// Reason is optional.
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeOptionalJSONBody(w, r, &body) {
		return
	}
	_, actorSubject, _ := s.resolveAuditActor(r)
	var approval *storage.ExecutionPlanApproval
	approval, found, err := s.executionPlanDomainService().ResolveApproval(planID, approvalIDParam, approve, actorSubject, strings.TrimSpace(body.Reason))
	if err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		if found {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "execution plan approval not found")
		return
	}
	s.recordAuditEvent(r, action, "success", "execution_plan_approval", approval.ID, approval.ProjectID, map[string]any{"plan_id": planID, "status": approval.Status})
	writeJSON(w, http.StatusOK, approval)
}
