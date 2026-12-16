package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

type confluenceConnectionRequest struct {
	Name            string    `json:"name"`
	Enabled         bool      `json:"enabled"`
	DeploymentType  string    `json:"deployment_type,omitempty"`
	SiteURL         string    `json:"site_url"`
	AuthMode        string    `json:"auth_mode,omitempty"`
	Email           string    `json:"email"`
	Username        string    `json:"username,omitempty"`
	SpaceID         string    `json:"space_id"`
	SpaceKey        string    `json:"space_key,omitempty"`
	ParentPageID    string    `json:"parent_page_id"`
	TokenSecretName *string   `json:"token_secret_name,omitempty"`
	CAPEM           *string   `json:"ca_pem,omitempty"`
	ClearCustomCA   bool      `json:"clear_custom_ca,omitempty"`
	ApprovedCIDRs   *[]string `json:"approved_cidrs,omitempty"`
	AutoPublish     bool      `json:"auto_publish"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type confluenceConnectionResponse struct {
	ID                         string     `json:"id"`
	ProjectID                  string     `json:"project_id"`
	Name                       string     `json:"name"`
	Enabled                    bool       `json:"enabled"`
	DeploymentType             string     `json:"deployment_type"`
	SiteURL                    string     `json:"site_url"`
	AuthMode                   string     `json:"auth_mode"`
	Email                      string     `json:"email"`
	Username                   string     `json:"username,omitempty"`
	SpaceID                    string     `json:"space_id"`
	SpaceKey                   string     `json:"space_key,omitempty"`
	ParentPageID               string     `json:"parent_page_id"`
	HasToken                   bool       `json:"has_token"`
	HasCustomCA                bool       `json:"has_custom_ca"`
	HasApprovedPrivateNetworks bool       `json:"has_approved_private_networks"`
	ApprovedCIDRs              []string   `json:"approved_cidrs,omitempty"`
	AutoPublish                bool       `json:"auto_publish"`
	Status                     string     `json:"status"`
	LastCheckedAt              *time.Time `json:"last_checked_at,omitempty"`
	LastCheckStatus            string     `json:"last_check_status,omitempty"`
	LastCheckMessage           string     `json:"last_check_message,omitempty"`
	CreatedAt                  time.Time  `json:"created_at"`
	UpdatedAt                  time.Time  `json:"updated_at"`
}

func confluenceConnectionView(c *storage.ConfluenceConnection) confluenceConnectionResponse {
	return confluenceConnectionViewForCaller(c, false)
}

func confluenceConnectionViewForCaller(c *storage.ConfluenceConnection, includeAdminNetwork bool) confluenceConnectionResponse {
	status := "disabled"
	if c.Enabled {
		status = "unverified"
		if c.LastCheckStatus != "" {
			status = c.LastCheckStatus
		}
	}
	deploymentType := c.DeploymentType
	if deploymentType == "" {
		deploymentType = storage.ConfluenceDeploymentCloud
	}
	authMode := c.AuthMode
	if authMode == "" {
		if deploymentType == storage.ConfluenceDeploymentDataCenter {
			authMode = storage.ConfluenceAuthBearerPAT
		} else {
			authMode = storage.ConfluenceAuthBasic
		}
	}
	var approvedCIDRs []string
	if includeAdminNetwork && len(c.ApprovedCIDRs) > 0 {
		approvedCIDRs = append([]string(nil), c.ApprovedCIDRs...)
	}
	return confluenceConnectionResponse{
		ID:                         c.ID,
		ProjectID:                  c.ProjectID,
		Name:                       c.Name,
		Enabled:                    c.Enabled,
		DeploymentType:             deploymentType,
		SiteURL:                    c.SiteURL,
		AuthMode:                   authMode,
		Email:                      c.Email,
		Username:                   c.Username,
		SpaceID:                    c.SpaceID,
		SpaceKey:                   c.SpaceKey,
		ParentPageID:               c.ParentPageID,
		HasToken:                   c.TokenSecretName != "",
		HasCustomCA:                strings.TrimSpace(c.CAPEM) != "",
		HasApprovedPrivateNetworks: len(c.ApprovedCIDRs) > 0,
		ApprovedCIDRs:              approvedCIDRs,
		AutoPublish:                c.AutoPublish,
		Status:                     status,
		LastCheckedAt:              c.LastCheckedAt,
		LastCheckStatus:            c.LastCheckStatus,
		LastCheckMessage:           c.LastCheckMessage,
		CreatedAt:                  c.CreatedAt,
		UpdatedAt:                  c.UpdatedAt,
	}
}

func confluenceSelectableView(c *storage.ConfluenceConnection) confluenceConnectionResponse {
	view := confluenceConnectionView(c)
	view.SiteURL, view.Email, view.Username, view.SpaceID, view.SpaceKey, view.ParentPageID = "", "", "", "", "", ""
	view.HasToken = false
	view.HasCustomCA = false
	view.HasApprovedPrivateNetworks = false
	view.ApprovedCIDRs = nil
	view.LastCheckMessage = ""
	return view
}

func confluenceSiteOriginHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}

func applyConfluenceConnectionRequest(c *storage.ConfluenceConnection, req confluenceConnectionRequest) {
	prevDeployment := c.DeploymentType
	if prevDeployment == "" {
		prevDeployment = storage.ConfluenceDeploymentCloud
	}
	prevHost := confluenceSiteOriginHost(c.SiteURL)
	prevCAPEM := c.CAPEM
	prevCIDRs := slices.Clone(c.ApprovedCIDRs)

	nextDeployment := strings.ToLower(strings.TrimSpace(req.DeploymentType))
	if nextDeployment == "" {
		nextDeployment = storage.ConfluenceDeploymentCloud
	}
	nextHost := confluenceSiteOriginHost(req.SiteURL)
	sameHostAndDeployment := prevDeployment == nextDeployment && prevHost != "" && prevHost == nextHost

	c.Name = req.Name
	c.Enabled = req.Enabled
	c.DeploymentType = nextDeployment
	c.SiteURL = req.SiteURL
	c.AuthMode = req.AuthMode
	c.Email = req.Email
	c.Username = req.Username
	c.SpaceID = req.SpaceID
	c.SpaceKey = req.SpaceKey
	c.ParentPageID = req.ParentPageID
	c.AutoPublish = req.AutoPublish
	if req.TokenSecretName != nil && strings.TrimSpace(*req.TokenSecretName) != "" {
		c.TokenSecretName = *req.TokenSecretName
	}

	switch {
	case req.ClearCustomCA:
		c.CAPEM = ""
	case req.CAPEM != nil:
		if strings.TrimSpace(*req.CAPEM) != "" {
			c.CAPEM = *req.CAPEM
		} else if sameHostAndDeployment {
			c.CAPEM = prevCAPEM
		} else {
			c.CAPEM = ""
		}
	case sameHostAndDeployment:
		c.CAPEM = prevCAPEM
	default:
		c.CAPEM = ""
	}

	if req.ApprovedCIDRs != nil {
		c.ApprovedCIDRs = append([]string(nil), (*req.ApprovedCIDRs)...)
	} else if sameHostAndDeployment {
		c.ApprovedCIDRs = prevCIDRs
	} else {
		c.ApprovedCIDRs = nil
	}
}

func (s *Server) confluenceCallerIsSystemAdmin(r *http.Request) bool {
	if r == nil {
		return false
	}
	if s.authSettingsForRequest().Mode == authModeDev {
		return true
	}
	user, _ := AuthenticatedUserFromContext(r.Context())
	return user != nil && user.hasGlobalRole(RoleSystemAdmin)
}

func (s *Server) confluenceTrustDenial(r *http.Request, effective, existing *storage.ConfluenceConnection) string {
	reason := ""
	approvedChanged := len(effective.ApprovedCIDRs) > 0 && (existing == nil ||
		!slices.Equal(effective.ApprovedCIDRs, existing.ApprovedCIDRs) ||
		!strings.EqualFold(confluenceSiteOriginHost(effective.SiteURL), confluenceSiteOriginHost(existing.SiteURL)) ||
		effective.DeploymentType != existing.DeploymentType)
	if approvedChanged {
		reason = "system administrator approval is required for Confluence private network CIDRs"
	} else if effective.DeploymentType == storage.ConfluenceDeploymentDataCenter && strings.TrimSpace(effective.SiteURL) != "" {
		cfg := s.effectiveConfluenceSettings()
		if !s.confluenceIsHostExplicitlyAllowed(cfg, effective.SiteURL) &&
			!(existing != nil && existing.DeploymentType == storage.ConfluenceDeploymentDataCenter && strings.EqualFold(confluenceSiteOriginHost(effective.SiteURL), confluenceSiteOriginHost(existing.SiteURL))) {
			reason = "system administrator approval is required to configure an unallowlisted Confluence Data Center host"
		}
	}
	if reason == "" || s.confluenceCallerIsSystemAdmin(r) {
		return ""
	}
	return reason
}

func (s *Server) confluenceStore(w http.ResponseWriter) (storage.ConfluenceStore, bool) {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		writeError(w, 500, "Confluence storage is unavailable")
	}
	return store, ok
}

func (s *Server) loadConfluenceConnection(w http.ResponseWriter, r *http.Request) (*storage.ConfluenceConnection, storage.ConfluenceStore, bool) {
	store, ok := s.confluenceStore(w)
	if !ok {
		return nil, nil, false
	}
	c, err := store.GetConfluenceConnection(r.PathValue("connection_id"))
	if errors.Is(err, sql.ErrNoRows) || c == nil || c.ProjectID != r.PathValue("id") {
		writeError(w, 404, "Confluence connection not found")
		return nil, nil, false
	}
	if err != nil {
		writeError(w, 500, "failed to load Confluence connection")
		return nil, nil, false
	}
	return c, store, true
}

func (s *Server) handleListConfluenceConnections(w http.ResponseWriter, r *http.Request) {
	store, ok := s.confluenceStore(w)
	if !ok {
		return
	}
	items, err := store.ListConfluenceConnections(r.PathValue("id"))
	if err != nil {
		writeError(w, 500, "failed to list Confluence connections")
		return
	}
	views := make([]confluenceConnectionResponse, 0, len(items))
	projectID := r.PathValue("id")
	user, _ := AuthenticatedUserFromContext(r.Context())
	isSystemAdmin := s.confluenceCallerIsSystemAdmin(r)
	canManage := isSystemAdmin || (user != nil && (user.hasGlobalRole(RoleProjectAdmin) || userHasProjectOrParentRole(s.store, user, projectID, RoleProjectAdmin)))
	for _, c := range items {
		if canManage {
			views = append(views, confluenceConnectionViewForCaller(c, isSystemAdmin))
		} else if c.Enabled {
			views = append(views, confluenceSelectableView(c))
		}
	}
	_, publicURLErr := s.confluenceReportURL(nil, "probe")
	cfg := s.effectiveConfluenceSettings()
	writeJSON(w, 200, map[string]any{
		"connections":            views,
		"count":                  len(views),
		"public_url_configured":  publicURLErr == nil,
		"allow_data_center":      cfg.Enabled && cfg.AllowDataCenter,
		"allow_cloud":            cfg.Enabled && cfg.AllowCloud,
		"allow_html_attachments": cfg.Enabled && cfg.AllowHTMLAttachments,
	})
}

func (s *Server) handleCreateConfluenceConnection(w http.ResponseWriter, r *http.Request) {
	store, ok := s.confluenceStore(w)
	if !ok {
		return
	}
	var req confluenceConnectionRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	c := &storage.ConfluenceConnection{ID: uuid.NewString(), ProjectID: r.PathValue("id")}
	applyConfluenceConnectionRequest(c, req)
	if err := c.Validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if denied := s.confluenceTrustDenial(r, c, nil); denied != "" {
		writeError(w, 403, denied)
		return
	}
	if _, err := s.confluenceReportURL(nil, "probe"); c.AutoPublish && err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err := store.CreateConfluenceConnection(c); err != nil {
		writeError(w, 409, "failed to create Confluence connection: "+err.Error())
		return
	}
	s.recordAuditEvent(r, "confluence.connection.create", "success", "confluence_connection", c.ID, c.ProjectID, map[string]any{"deployment_type": c.DeploymentType, "auth_mode": c.AuthMode})
	writeJSON(w, 201, confluenceConnectionViewForCaller(c, s.confluenceCallerIsSystemAdmin(r)))
}

func (s *Server) handleUpdateConfluenceConnection(w http.ResponseWriter, r *http.Request) {
	existing, store, ok := s.loadConfluenceConnection(w, r)
	if !ok {
		return
	}
	var req confluenceConnectionRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.UpdatedAt.IsZero() {
		writeError(w, 400, "updated_at is required")
		return
	}
	next := *existing
	next.ApprovedCIDRs = slices.Clone(existing.ApprovedCIDRs)
	applyConfluenceConnectionRequest(&next, req)
	next.LastCheckedAt = nil
	next.LastCheckStatus = ""
	next.LastCheckMessage = ""
	if err := next.Validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if denied := s.confluenceTrustDenial(r, &next, existing); denied != "" {
		writeError(w, 403, denied)
		return
	}
	if _, err := s.confluenceReportURL(nil, "probe"); next.AutoPublish && err != nil {
		writeError(w, 400, err.Error())
		return
	}
	updated, err := store.UpdateConfluenceConnectionIfUnchanged(&next, req.UpdatedAt)
	if err != nil {
		writeError(w, 409, "failed to update Confluence connection: "+err.Error())
		return
	}
	if !updated {
		writeError(w, 409, "Confluence connection changed; reload and retry")
		return
	}
	s.recordAuditEvent(r, "confluence.connection.update", "success", "confluence_connection", next.ID, next.ProjectID, map[string]any{"deployment_type": next.DeploymentType, "auth_mode": next.AuthMode})
	writeJSON(w, 200, confluenceConnectionViewForCaller(&next, s.confluenceCallerIsSystemAdmin(r)))
}

func (s *Server) handleDeleteConfluenceConnection(w http.ResponseWriter, r *http.Request) {
	c, store, ok := s.loadConfluenceConnection(w, r)
	if !ok {
		return
	}
	deleted, err := store.DeleteConfluenceConnection(c.ID, c.ProjectID)
	if err != nil {
		writeError(w, 500, "failed to delete Confluence connection")
		return
	}
	if !deleted {
		writeError(w, 404, "Confluence connection not found")
		return
	}
	s.recordAuditEvent(r, "confluence.connection.delete", "success", "confluence_connection", c.ID, c.ProjectID, nil)
	w.WriteHeader(204)
}

func (s *Server) handleTestConfluenceConnection(w http.ResponseWriter, r *http.Request) {
	c, store, ok := s.loadConfluenceConnection(w, r)
	if !ok {
		return
	}
	candidate := *c
	candidate.Enabled = true
	if err := candidate.Validate(); err != nil {
		writeError(w, 409, "Confluence connection is incomplete: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	detail, err := s.verifyConfluenceDestination(ctx, c)
	now := time.Now().UTC()
	status, message := "connected", detail
	if message == "" {
		message = "Parent page and space verified"
	}
	if err != nil {
		status, message = "error", err.Error()
	}
	if updateErr := store.UpdateConfluenceConnectionHealth(c.ID, c.ProjectID, status, message, now, c.UpdatedAt); updateErr != nil {
		if errors.Is(updateErr, sql.ErrNoRows) {
			writeError(w, 409, "Confluence connection changed; test it again")
			return
		}
		writeError(w, 500, "failed to save Confluence connection health")
		return
	}
	if err != nil {
		writeError(w, 502, "Confluence connection test failed: "+message)
		return
	}
	writeJSON(w, 200, map[string]any{"status": status, "message": message, "checked_at": now})
}
