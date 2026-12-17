package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sort"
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

func canonicalConfluenceEndpoint(deploymentType, rawURL string) string {
	canon, err := storage.CanonicalConfluenceSiteURL(deploymentType, rawURL)
	if err != nil {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
	}
	return canon
}

func normalizedConfluenceAuthMode(deploymentType, authMode string) string {
	mode := strings.ToLower(strings.TrimSpace(authMode))
	if mode != "" {
		return mode
	}
	if deploymentType == storage.ConfluenceDeploymentDataCenter {
		return storage.ConfluenceAuthBearerPAT
	}
	return storage.ConfluenceAuthBasic
}

func applyConfluenceConnectionRequest(c *storage.ConfluenceConnection, req confluenceConnectionRequest) {
	prevDeployment := strings.ToLower(strings.TrimSpace(c.DeploymentType))
	if prevDeployment == "" {
		prevDeployment = storage.ConfluenceDeploymentCloud
	}
	prevEndpoint := canonicalConfluenceEndpoint(prevDeployment, c.SiteURL)
	prevAuthMode := normalizedConfluenceAuthMode(prevDeployment, c.AuthMode)
	prevEmail := strings.TrimSpace(c.Email)
	prevUsername := strings.TrimSpace(c.Username)
	prevCAPEM := strings.TrimSpace(c.CAPEM)
	prevCIDRs := normalizeConfluenceCIDRList(c.ApprovedCIDRs)
	prevToken := strings.TrimSpace(c.TokenSecretName)

	nextDeployment := strings.ToLower(strings.TrimSpace(req.DeploymentType))
	if nextDeployment == "" {
		nextDeployment = storage.ConfluenceDeploymentCloud
	}
	nextEndpoint := canonicalConfluenceEndpoint(nextDeployment, req.SiteURL)
	nextAuthMode := normalizedConfluenceAuthMode(nextDeployment, req.AuthMode)
	nextEmail := strings.TrimSpace(req.Email)
	nextUsername := strings.TrimSpace(req.Username)
	if nextDeployment == storage.ConfluenceDeploymentCloud {
		nextUsername = ""
	} else {
		nextEmail = ""
		if nextAuthMode == storage.ConfluenceAuthBearerPAT {
			nextUsername = ""
		}
	}
	sameEndpointAndDeployment := prevDeployment == nextDeployment && prevEndpoint != "" && prevEndpoint == nextEndpoint

	c.Name = req.Name
	c.Enabled = req.Enabled
	c.DeploymentType = nextDeployment
	c.SiteURL = req.SiteURL
	c.AuthMode = nextAuthMode
	c.Email = nextEmail
	c.Username = nextUsername
	c.SpaceID = req.SpaceID
	c.SpaceKey = req.SpaceKey
	c.ParentPageID = req.ParentPageID
	c.AutoPublish = req.AutoPublish

	switch {
	case req.ClearCustomCA:
		c.CAPEM = ""
	case req.CAPEM != nil:
		if strings.TrimSpace(*req.CAPEM) != "" {
			c.CAPEM = strings.TrimSpace(*req.CAPEM)
		} else if sameEndpointAndDeployment {
			c.CAPEM = prevCAPEM
		} else {
			c.CAPEM = ""
		}
	case sameEndpointAndDeployment:
		c.CAPEM = prevCAPEM
	default:
		c.CAPEM = ""
	}

	if req.ApprovedCIDRs != nil {
		c.ApprovedCIDRs = append([]string(nil), (*req.ApprovedCIDRs)...)
	} else if sameEndpointAndDeployment {
		c.ApprovedCIDRs = slices.Clone(prevCIDRs)
	} else {
		c.ApprovedCIDRs = nil
	}

	nextCIDRs := normalizeConfluenceCIDRList(c.ApprovedCIDRs)
	sameCredentialIdentity := sameEndpointAndDeployment &&
		prevAuthMode == nextAuthMode &&
		strings.EqualFold(prevEmail, nextEmail) &&
		prevUsername == nextUsername &&
		prevCAPEM == strings.TrimSpace(c.CAPEM) &&
		slices.Equal(prevCIDRs, nextCIDRs)

	if sameCredentialIdentity {
		c.TokenSecretName = prevToken
	} else {
		c.TokenSecretName = ""
	}
	if req.TokenSecretName != nil && strings.TrimSpace(*req.TokenSecretName) != "" {
		c.TokenSecretName = strings.TrimSpace(*req.TokenSecretName)
	}
}

func (s *Server) confluenceCallerIsSystemAdmin(r *http.Request) bool {
	if r == nil {
		return false
	}
	user, hasUser := AuthenticatedUserFromContext(r.Context())
	sa, hasSA := AuthenticatedServiceAccountFromContext(r.Context())
	effectiveAuth := s.authSettingsForRequest()
	if !hasUser && !hasSA {
		return !productionMode() && isAuthBypassMode(effectiveAuth.Mode)
	}
	return hasUser && user != nil && user.hasGlobalRole(RoleSystemAdmin) && serviceAccountAllowsScopes(sa, []string{"settings:manage"})
}

func (s *Server) confluenceTrustDenial(r *http.Request, effective, existing *storage.ConfluenceConnection) string {
	reason := ""
	sameEndpoint := false
	effCA := ""
	var effCIDRs []string
	if effective.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		effCA = strings.TrimSpace(effective.CAPEM)
		effCIDRs = normalizeConfluenceCIDRList(effective.ApprovedCIDRs)
	}
	prevCA := ""
	var prevCIDRs []string
	if existing != nil {
		sameEndpoint = canonicalConfluenceEndpoint(effective.DeploymentType, effective.SiteURL) == canonicalConfluenceEndpoint(existing.DeploymentType, existing.SiteURL)
		prevCA = strings.TrimSpace(existing.CAPEM)
		prevCIDRs = normalizeConfluenceCIDRList(existing.ApprovedCIDRs)
	}
	var caChanged, cidrsChanged bool
	if effective.DeploymentType == storage.ConfluenceDeploymentDataCenter {
		caChanged = (existing == nil && effCA != "") ||
			(existing != nil && (effCA != prevCA || (effCA != "" && (!sameEndpoint || effective.DeploymentType != existing.DeploymentType))))
		cidrsChanged = (existing == nil && len(effCIDRs) > 0) ||
			(existing != nil && (!slices.Equal(effCIDRs, prevCIDRs) || (len(effCIDRs) > 0 && (!sameEndpoint || effective.DeploymentType != existing.DeploymentType || effCA != prevCA))))
	} else {
		// Switching away from Data Center to Cloud discards prior DC CA/CIDR trust;
		// only reject if Cloud somehow carried a non-empty CA or CIDR set.
		caChanged = strings.TrimSpace(effective.CAPEM) != ""
		cidrsChanged = len(effective.ApprovedCIDRs) > 0
	}

	switch {
	case caChanged:
		reason = "system administrator approval is required to configure or modify a custom Confluence Root CA"
	case cidrsChanged:
		reason = "system administrator approval is required for Confluence private network CIDRs"
	case effective.DeploymentType == storage.ConfluenceDeploymentDataCenter && strings.TrimSpace(effective.SiteURL) != "":
		cfg := s.effectiveConfluenceSettings()
		if !s.confluenceIsHostExplicitlyAllowed(cfg, effective.SiteURL) &&
			!(existing != nil &&
				existing.DeploymentType == storage.ConfluenceDeploymentDataCenter &&
				sameEndpoint &&
				effCA == prevCA &&
				slices.Equal(effCIDRs, prevCIDRs) &&
				(existing.Enabled || !effective.Enabled)) {
			reason = "system administrator approval is required to configure an unallowlisted Confluence Data Center host"
		}
	}
	if reason == "" || s.confluenceCallerIsSystemAdmin(r) {
		return ""
	}
	return reason
}

func (s *Server) validateConfluenceConnectionSecretsAndPolicy(w http.ResponseWriter, c *storage.ConfluenceConnection) bool {
	if c.TokenSecretName != "" {
		normalized, err := normalizeProjectSecretName(c.TokenSecretName)
		if err != nil {
			writeError(w, 400, "Confluence credentials require a valid logical project secret name")
			return false
		}
		c.TokenSecretName = normalized
	}
	if c.Enabled {
		cfg := s.effectiveConfluenceSettings()
		if !cfg.Enabled {
			writeError(w, 409, "Confluence integration is disabled by system administrator")
			return false
		}
		if c.DeploymentType == storage.ConfluenceDeploymentDataCenter && !cfg.AllowDataCenter {
			writeError(w, 409, "self-managed Confluence Data Center connections are disabled by system administrator")
			return false
		}
		if c.DeploymentType == storage.ConfluenceDeploymentCloud && !cfg.AllowCloud {
			writeError(w, 409, "Confluence Cloud connections are disabled by system administrator")
			return false
		}
	}
	return true
}

func (s *Server) appendConfluenceSecretUsage(usage projectSecretUsage) (projectSecretUsage, error) {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		return usage, nil
	}
	connections, err := store.ListConfluenceConnections(usage.ProjectID)
	if err != nil {
		return usage, err
	}
	for _, c := range connections {
		if strings.TrimSpace(c.TokenSecretName) != usage.Name {
			continue
		}
		usage.Consumers = append(usage.Consumers, projectSecretConsumer{
			ScriptID:       "confluence_connection:" + c.ID,
			ScriptName:     scrubELKText(c.Name),
			ResourceType:   "confluence_connection",
			ResourceID:     c.ID,
			ReferenceCount: 1,
		})
		usage.ReferenceCount++
	}
	sort.Slice(usage.Consumers, func(i, j int) bool {
		if usage.Consumers[i].ScriptName == usage.Consumers[j].ScriptName {
			return usage.Consumers[i].ScriptID < usage.Consumers[j].ScriptID
		}
		return usage.Consumers[i].ScriptName < usage.Consumers[j].ScriptName
	})
	usage.ConsumerCount = len(usage.Consumers)
	usage.UsageRevision = projectSecretUsageRevision(usage.ProjectID, usage.Name, usage.Consumers)
	return usage, nil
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
	canManage := isSystemAdmin || (user != nil && (user.hasGlobalRole(RoleSystemAdmin, RoleProjectAdmin) || userHasProjectOrParentRole(s.store, user, projectID, RoleProjectAdmin)))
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
	release, err := s.acquireSecretReferenceMutation(r.PathValue("id"))
	if err != nil {
		writeError(w, 503, "project credential references are temporarily unavailable")
		return
	}
	defer release()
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
	if !s.validateConfluenceConnectionSecretsAndPolicy(w, c) {
		return
	}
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
	release, err := s.acquireSecretReferenceMutation(r.PathValue("id"))
	if err != nil {
		writeError(w, 503, "project credential references are temporarily unavailable")
		return
	}
	defer release()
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
	if !s.validateConfluenceConnectionSecretsAndPolicy(w, &next) {
		return
	}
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
	release, err := s.acquireSecretReferenceMutation(r.PathValue("id"))
	if err != nil {
		writeError(w, 503, "project credential references are temporarily unavailable")
		return
	}
	defer release()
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
	if !c.Enabled {
		if denied := s.confluenceTrustDenial(r, &candidate, c); denied != "" {
			writeError(w, http.StatusForbidden, denied)
			return
		}
	}
	if govErr := s.confluenceConnectionGovernanceError(&candidate); govErr != nil {
		writeError(w, http.StatusForbidden, govErr.Error())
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
