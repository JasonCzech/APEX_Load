package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func confluenceReportURLFromBase(base string, r *http.Request, testID string) (string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base != "" {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return "", errors.New("APEXLOAD_PUBLIC_URL is invalid")
		}
		if productionMode() && !strings.EqualFold(u.Scheme, "https") {
			return "", errors.New("APEXLOAD_PUBLIC_URL must use https in production")
		}
		return base + "/#/report/" + url.PathEscape(testID), nil
	}
	if r == nil {
		return "", errors.New("APEXLOAD_PUBLIC_URL is required for automatic publishing")
	}
	if !validPowerBILinkHost(strings.TrimSpace(r.Host)) {
		return "", errors.New("cannot derive a safe APEX Load report link")
	}
	scheme := "http"
	if requestDirectOrPeerTLS(r) || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s/#/report/%s", scheme, strings.TrimSpace(r.Host), url.PathEscape(testID)), nil
}

func confluenceReportURL(r *http.Request, testID string) (string, error) {
	return confluenceReportURLFromBase(os.Getenv("APEXLOAD_PUBLIC_URL"), r, testID)
}

func (s *Server) confluenceReportURL(r *http.Request, testID string) (string, error) {
	if s != nil {
		if sysBase := strings.TrimSpace(s.effectiveConfluenceSettings().PublicBaseURL); sysBase != "" {
			return confluenceReportURLFromBase(sysBase, r, testID)
		}
	}
	return confluenceReportURL(r, testID)
}

func confluencePublishTotalTimeout(cfg ConfluenceSystemSettings) time.Duration {
	perReq := max(cfg.TimeoutSeconds, 15)
	return time.Duration(min(max(perReq*3, 60), 300)) * time.Second
}

func extendConfluencePublishWriteDeadline(w http.ResponseWriter, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 15*time.Second))
}

var errConfluenceGovernanceDisabled = errors.New("Confluence governance policy blocks this connection")

func (s *Server) confluenceConnectionGovernanceError(c *storage.ConfluenceConnection) error {
	if c == nil {
		return errors.New("Confluence connection is required")
	}
	cfg := s.effectiveConfluenceSettings()
	if !cfg.Enabled {
		return fmt.Errorf("%w: Confluence integration is disabled by system administrator", errConfluenceGovernanceDisabled)
	}
	deployment := c.DeploymentType
	if deployment == "" {
		deployment = storage.ConfluenceDeploymentCloud
	}
	if deployment == storage.ConfluenceDeploymentDataCenter && !cfg.AllowDataCenter {
		return fmt.Errorf("%w: self-managed Confluence Data Center connections are disabled by system administrator", errConfluenceGovernanceDisabled)
	}
	if deployment == storage.ConfluenceDeploymentCloud && !cfg.AllowCloud {
		return fmt.Errorf("%w: Confluence Cloud connections are disabled by system administrator", errConfluenceGovernanceDisabled)
	}
	return nil
}

func (s *Server) publishRunConfluence(ctx context.Context, testID, connectionID, actor string, automatic, includeCharts, includeLightHTML bool, r *http.Request) (*storage.ConfluencePublication, error) {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		return nil, errors.New("Confluence storage is unavailable")
	}
	test, err := s.store.GetTest(testID)
	if err != nil {
		return nil, errors.New("test not found")
	}
	testID = test.ID
	c, err := store.GetConfluenceConnection(connectionID)
	if err != nil || c == nil || c.ProjectID != test.ProjectID {
		return nil, errors.New("Confluence connection not found in this project")
	}
	if !c.Enabled {
		return nil, errors.New("Confluence connection is disabled")
	}
	if govErr := s.confluenceConnectionGovernanceError(c); govErr != nil {
		return nil, govErr
	}
	if automatic && !c.AutoPublish {
		return nil, errors.New("automatic publishing is disabled for this connection")
	}
	if includeLightHTML && !s.effectiveConfluenceSettings().AllowHTMLAttachments {
		return nil, errConfluenceHTMLAttachmentDisabled
	}
	var (
		link        string
		client      *http.Client
		token       string
		report      *RunArchiveReport
		body        string
		attachments []confluenceAttachment
		cfg         ConfluenceSystemSettings
	)
	prepare := func() error {
		var pErr error
		link, pErr = s.confluenceReportURL(r, testID)
		if pErr != nil {
			return pErr
		}
		client, pErr = s.confluenceHTTPClient(c)
		if pErr != nil {
			return pErr
		}
		token, pErr = s.confluenceToken(ctx, c)
		if pErr != nil {
			return pErr
		}
		record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
		if !ok {
			return errors.New("archived run is unavailable")
		}
		lease, pErr := acquireArchiveMaterialized(ctx, record)
		if pErr != nil {
			return fmt.Errorf("materialize run archive: %w", pErr)
		}
		report, pErr = s.archiveReadCaches().cachedRunArchiveReport(record)
		lease.Release()
		if pErr != nil {
			return fmt.Errorf("build archived report: %w", pErr)
		}
		if report.Manifest == nil {
			return errors.New("archived report manifest is missing")
		}
		attachReportVerdictAndSLA(report)
		applyPowerBIVerdictOverride(s.store, report, testID)

		var (
			charts         []reportDocumentChart
			chartFilenames map[string]string
		)
		if includeCharts {
			charts, pErr = buildReportDocumentCharts(report)
			if pErr != nil {
				return fmt.Errorf("render Confluence charts: %w", pErr)
			}
			attachments, chartFilenames = buildConfluenceChartAttachments(charts)
		}
		var lightHTMLFilename string
		if includeLightHTML {
			if lightProfile, ok := lookupRunArchiveReportProfile("engineer"); ok {
				s.enrichArchiveReportForResolvedProfile(ctx, report, lightProfile)
				lightAnnotations, _ := resolveReportAnnotations(s.store, report, testID, lightProfile.ID)
				lightBytes, _, lightErr := renderLightDashboardHTML(report, lightProfile, lightAnnotations, s.reportTestManifest(testID), lightDashboardRenderOptions{
					FullReportURL: link,
				})
				if lightErr != nil {
					return fmt.Errorf("render interactive Light HTML dashboard: %w", lightErr)
				}
				lightHTMLFilename = fmt.Sprintf("apexload-dashboard-%s.html", sanitizeConfluenceAttachmentSlug(testID))
				attachments = append(attachments, confluenceAttachment{
					Filename:    lightHTMLFilename,
					ContentType: "text/html; charset=utf-8",
					Data:        lightBytes,
					Comment:     "APEX Load interactive Light HTML dashboard",
				})
			}
		}
		cfg = s.effectiveConfluenceSettings()
		if pErr = validateConfluenceAttachments(attachments, cfg.MaxAttachmentMB, cfg.AllowHTMLAttachments); pErr != nil {
			return pErr
		}
		body = confluencePageBodyWithOptions(report, link, lightHTMLFilename, charts, chartFilenames)
		return nil
	}
	if !automatic {
		if existing, getErr := store.GetConfluencePublication(testID, connectionID); getErr == nil && existing != nil && existing.Status == "publishing" && time.Since(existing.UpdatedAt) < 10*time.Minute {
			return existing, errors.New("Confluence publication is already in progress or complete")
		}
		if err := prepare(); err != nil {
			return nil, err
		}
	}
	previous, claimed, err := store.ClaimConfluencePublication(testID, test.ProjectID, connectionID, actor, automatic)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return previous, errors.New("Confluence publication is already in progress or complete")
	}
	reusablePageID := confluenceReusablePageID(c, previous)
	failWithPage := func(pageID, pageURL string, cause error) (*storage.ConfluencePublication, error) {
		targetFP := ""
		if pageID != "" {
			targetFP = c.ComputeTargetFingerprint()
		}
		if finishErr := store.FinishConfluencePublicationWithTarget(testID, connectionID, "failed", pageID, pageURL, targetFP, cause.Error()); finishErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("save Confluence publication failure: %w", finishErr))
		}
		if !automatic && (reusablePageID != "" || pageID != "") {
			_ = store.AbandonConfluencePublication(testID, connectionID, cause.Error())
		}
		return nil, cause
	}
	fail := func(cause error) (*storage.ConfluencePublication, error) {
		return failWithPage("", "", cause)
	}
	if automatic {
		if err := prepare(); err != nil {
			return fail(err)
		}
	}
	pageID, pageURL, err := publishConfluencePageContentWithPolicy(
		ctx, client, c, token, reusablePageID,
		confluencePageTitle(report, report.Manifest.TestID),
		body, attachments, cfg.MaxAttachmentMB, cfg.AllowHTMLAttachments,
	)
	if err != nil {
		return failWithPage(pageID, pageURL, err)
	}
	if err := store.FinishConfluencePublicationWithTarget(testID, connectionID, "complete", pageID, pageURL, c.ComputeTargetFingerprint(), ""); err != nil {
		return nil, err
	}
	return store.GetConfluencePublication(testID, connectionID)
}

func (s *Server) handlePublishRunToConfluence(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ConnectionID     string `json:"connection_id"`
		IncludeCharts    *bool  `json:"include_charts,omitempty"`
		IncludeLightHTML *bool  `json:"include_light_html,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.ConnectionID) == "" {
		writeError(w, 400, "connection_id is required")
		return
	}
	includeCharts := true
	if body.IncludeCharts != nil {
		includeCharts = *body.IncludeCharts
	}
	includeLightHTML := body.IncludeLightHTML != nil && *body.IncludeLightHTML
	if includeLightHTML && !s.effectiveConfluenceSettings().AllowHTMLAttachments {
		writeError(w, http.StatusForbidden, "interactive HTML attachments are disabled by Confluence system governance")
		return
	}
	_, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	lease.Release()
	_, actor, _ := s.resolveAuditActor(r)
	pubTimeout := confluencePublishTotalTimeout(s.effectiveConfluenceSettings())
	extendConfluencePublishWriteDeadline(w, pubTimeout)
	ctx, cancel := context.WithTimeout(r.Context(), pubTimeout)
	defer cancel()
	result, err := s.publishRunConfluence(ctx, r.PathValue("id"), body.ConnectionID, actor, false, includeCharts, includeLightHTML, r)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errConfluenceGovernanceDisabled) || errors.Is(err, errConfluenceHTMLAttachmentDisabled) {
			status = http.StatusForbidden
		} else if errors.Is(err, errConfluenceAttachmentTooLarge) {
			status = http.StatusRequestEntityTooLarge
		} else if result != nil {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	s.recordAuditEvent(r, "confluence.publish", "success", "test", r.PathValue("id"), result.ProjectID, map[string]any{"connection_id": result.ConnectionID, "page_id": result.PageID})
	writeJSON(w, 200, ConfluencePublishResponse{Publication: result})
}

type ConfluenceComposedPublishRequest struct {
	ConnectionID     string           `json:"connection_id"`
	Definition       ReportDefinition `json:"definition"`
	Snapshots        []BlockSnapshot  `json:"snapshots,omitempty"`
	TimeZone         string           `json:"time_zone,omitempty"`
	ComparisonID     string           `json:"comparison_id,omitempty"`
	IncludeCharts    *bool            `json:"include_charts,omitempty"`
	IncludeLightHTML *bool            `json:"include_light_html,omitempty"`
}

type ConfluencePublishResponse struct {
	Publication *storage.ConfluencePublication `json:"publication"`
}

func decodeConfluenceComposedPublishRequest(raw []byte, dst *ConfluenceComposedPublishRequest) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("request body must contain a single JSON value")
		}
		return err
	}
	return nil
}

func (s *Server) handlePublishComposedReportToConfluence(w http.ResponseWriter, r *http.Request) {
	extendArtifactWriteDeadline(w)
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "invalid request body: empty body")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	store, ok := s.confluenceStore(w)
	if !ok {
		return
	}

	// Decoding, PNG snapshot rasterization, baseline loading, and chart rendering
	// allocate significant buffers: guard before decode/validation with the
	// per-actor lock and controller-wide compose semaphore (releasing before
	// outbound Confluence HTTP requests).
	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	releaseActor, ok := acquireComposeActor(actorSubject)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "you already have a report being composed; retry when it finishes")
		return
	}
	defer releaseActor()

	var (
		connectionID      string
		test              *storage.TestRecord
		c                 *storage.ConfluenceConnection
		link              string
		client            *http.Client
		token             string
		provenance        composeProvenance
		profile           RunArchiveReportProfile
		report            *RunArchiveReport
		annotations       *ReportAnnotations
		attachments       []confluenceAttachment
		lightHTMLFilename string
		storageBlocks     string
	)
	select {
	case reportComposeSlots <- struct{}{}:
		composeErr := func() error {
			defer func() { <-reportComposeSlots }()
			var body ConfluenceComposedPublishRequest
			if err := decodeConfluenceComposedPublishRequest(raw, &body); err != nil {
				writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
				return err
			}
			connectionID = strings.TrimSpace(body.ConnectionID)
			if connectionID == "" {
				writeError(w, http.StatusBadRequest, "connection_id is required")
				return errors.New("connection_id is required")
			}
			includeCharts := true
			if body.IncludeCharts != nil {
				includeCharts = *body.IncludeCharts
			}
			includeLightHTML := body.IncludeLightHTML != nil && *body.IncludeLightHTML
			if includeLightHTML && !s.effectiveConfluenceSettings().AllowHTMLAttachments {
				writeError(w, http.StatusForbidden, "interactive HTML attachments are disabled by Confluence system governance")
				return errors.New("interactive HTML attachments disabled")
			}
			selectedPopulation, popOK := parseOptionalReportPopulation(w, r)
			if !popOK {
				return errors.New("invalid population")
			}
			intervalScope, scopeErr := parseArchiveIntervalScopeQuery(r.URL.Query())
			if scopeErr != "" {
				writeError(w, http.StatusBadRequest, scopeErr)
				return errors.New(scopeErr)
			}
			location, err := composeTimeZone(body.TimeZone)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return err
			}
			definition, statusCode, err := s.resolveComposeDefinitionForRun(r, body.Definition)
			if err != nil {
				writeError(w, statusCode, err.Error())
				return err
			}
			snapshots, err := validateBlockSnapshots(definition, body.Snapshots)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid snapshot: "+err.Error())
				return err
			}
			test, err = s.store.GetTest(r.PathValue("id"))
			if err != nil {
				writeError(w, 404, "test not found")
				return errors.New("test not found")
			}
			c, err = store.GetConfluenceConnection(connectionID)
			if err != nil || c == nil || c.ProjectID != test.ProjectID {
				writeError(w, 404, "Confluence connection not found in this project")
				return errors.New("Confluence connection not found")
			}
			if !c.Enabled {
				writeError(w, 409, "Confluence connection is disabled")
				return errors.New("Confluence connection is disabled")
			}
			if govErr := s.confluenceConnectionGovernanceError(c); govErr != nil {
				writeError(w, http.StatusForbidden, govErr.Error())
				return govErr
			}
			link, err = s.confluenceReportURL(r, test.ID)
			if err != nil {
				writeError(w, 400, err.Error())
				return err
			}
			client, err = s.confluenceHTTPClient(c)
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return err
			}
			token, err = s.confluenceToken(r.Context(), c)
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return err
			}
			provenance = composeProvenance{
				Actor:      composeActorName(actorDisplay, actorSubject),
				ReceivedAt: reportGeneratedAt(),
				Location:   location,
			}
			var pErr error
			profile, pErr = reportProfileForComposition(definition, buildCapturedBlocks(definition, snapshots, provenance))
			if pErr != nil {
				writeError(w, http.StatusBadRequest, pErr.Error())
				return pErr
			}
			record, ok := s.archiveDomainService().GetRunArchiveContext(r.Context(), test.ID)
			if !ok {
				writeError(w, http.StatusNotFound, "archived run is unavailable")
				return errors.New("archived run is unavailable")
			}
			lease, lErr := acquireArchiveMaterialized(r.Context(), record)
			if lErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("materialize run archive: %w", lErr).Error())
				return lErr
			}
			baseReport, rErr := s.archiveReadCaches().cachedRunArchiveReport(record)
			if rErr != nil {
				lease.Release()
				writeError(w, http.StatusInternalServerError, fmt.Errorf("build archive report: %w", rErr).Error())
				return rErr
			}
			if intervalScope.active() {
				baseReport, rErr = buildScopedRunArchiveReport(r.Context(), record, baseReport, intervalScope)
				if rErr != nil {
					lease.Release()
					writeError(w, http.StatusInternalServerError, fmt.Errorf("scope archive report: %w", rErr).Error())
					return rErr
				}
			}
			if definition.BaseProfile == "audit" {
				baseReport.Integrity = verifyRunArchiveIntegrity(record, baseReport.Manifest)
			}
			lease.Release()
			if baseReport.Manifest == nil {
				writeError(w, http.StatusInternalServerError, "archived report manifest is missing")
				return errors.New("archived report manifest is missing")
			}
			reportCopy := *baseReport
			report = &reportCopy
			if selectedPopulation == "" {
				selectedPopulation = definition.populationFor(report)
			}
			report.SelectedPopulation = selectedPopulation
			s.attachReportServerSeries(r.Context(), record, report, profile)
			report.TimeLocation = location
			if !s.attachSelectedBaselineComparison(w, r, report, strings.TrimSpace(body.ComparisonID)) {
				return errors.New("baseline comparison error")
			}
			s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
			if !intervalScope.active() {
				applyPowerBIVerdictOverride(s.store, report, test.ID)
			}
			var aErr error
			annotations, aErr = resolveReportAnnotations(s.store, report, test.ID, profile.ID)
			if aErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("failed to load report commentary: %w", aErr).Error())
				return aErr
			}
			manifest := s.reportTestManifest(test.ID)
			htmlReport, hErr := renderRunArchiveHTMLReportForProfile(report, profile, annotations, manifest)
			if hErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("failed to render HTML report: %w", hErr).Error())
				return hErr
			}
			if len(htmlReport) > reportComposeMaxHTMLBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "composed report exceeds maximum HTML size")
				return errors.New("composed report exceeds maximum HTML size")
			}
			var chartFilenames map[string]string
			if includeCharts {
				charts, chartErr := buildReportDocumentChartsForProfile(report, profile)
				if chartErr != nil {
					writeError(w, http.StatusInternalServerError, fmt.Errorf("failed to rasterize Confluence charts: %w", chartErr).Error())
					return chartErr
				}
				attachments, chartFilenames = buildConfluenceChartAttachments(charts)
			}
			if includeLightHTML {
				lightBytes, _, lightErr := renderLightDashboardHTML(report, profile, annotations, manifest, lightDashboardRenderOptions{
					Definition:    &definition,
					Snapshots:     snapshots,
					Provenance:    &provenance,
					FullReportURL: link,
				})
				if lightErr != nil {
					writeError(w, http.StatusInternalServerError, fmt.Errorf("render interactive Light HTML dashboard: %w", lightErr).Error())
					return lightErr
				}
				lightHTMLFilename = fmt.Sprintf("apexload-dashboard-%s.html", sanitizeConfluenceAttachmentSlug(test.ID))
				attachments = append(attachments, confluenceAttachment{
					Filename:    lightHTMLFilename,
					ContentType: "text/html; charset=utf-8",
					Data:        lightBytes,
					Comment:     "APEX Load interactive Light HTML dashboard",
				})
			}
			cfg := s.effectiveConfluenceSettings()
			if attErr := validateConfluenceAttachments(attachments, cfg.MaxAttachmentMB, cfg.AllowHTMLAttachments); attErr != nil {
				status := http.StatusBadRequest
				if errors.Is(attErr, errConfluenceHTMLAttachmentDisabled) {
					status = http.StatusForbidden
				} else if errors.Is(attErr, errConfluenceAttachmentTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				writeError(w, status, attErr.Error())
				return attErr
			}
			var sErr error
			storageBlocks, sErr = confluenceStorageFromReportHTMLWithCharts(htmlReport, chartFilenames)
			if sErr != nil {
				writeError(w, http.StatusBadRequest, sErr.Error())
				return sErr
			}
			return nil
		}()
		if composeErr != nil {
			return
		}
	default:
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "the controller is composing other reports; retry shortly")
		return
	}

	previous, claimed, err := store.ClaimConfluencePublication(test.ID, test.ProjectID, connectionID, actorSubject, false)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if !claimed {
		writeError(w, 409, "Confluence publication is already in progress")
		return
	}
	reusablePageID := confluenceReusablePageID(c, previous)
	failWithPage := func(status int, pageID, pageURL string, cause error) {
		targetFP := ""
		if pageID != "" {
			targetFP = c.ComputeTargetFingerprint()
		}
		_ = store.FinishConfluencePublicationWithTarget(test.ID, connectionID, "failed", pageID, pageURL, targetFP, cause.Error())
		// Do not leave a failed manual update on an existing custom/published page
		// eligible for background auto_publish retries (which publish the generic summary).
		if reusablePageID != "" || pageID != "" {
			_ = store.AbandonConfluencePublication(test.ID, connectionID, cause.Error())
		}
		writeError(w, status, cause.Error())
	}

	cfg := s.effectiveConfluenceSettings()
	pubTimeout := confluencePublishTotalTimeout(cfg)
	extendConfluencePublishWriteDeadline(w, pubTimeout)
	pubCtx, cancel := context.WithTimeout(r.Context(), pubTimeout)
	defer cancel()

	pageBody := confluencePageBodyWithOptions(report, link, lightHTMLFilename, nil, nil, storageBlocks)
	pageID, pageURL, err := publishConfluencePageContentWithPolicy(
		pubCtx, client, c, token, reusablePageID,
		confluencePageTitle(report, test.ID),
		pageBody, attachments, cfg.MaxAttachmentMB, cfg.AllowHTMLAttachments,
	)
	if err != nil {
		failWithPage(http.StatusBadGateway, pageID, pageURL, err)
		return
	}
	if err := store.FinishConfluencePublicationWithTarget(test.ID, connectionID, "complete", pageID, pageURL, c.ComputeTargetFingerprint(), ""); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	saved, err := store.GetConfluencePublication(test.ID, connectionID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.recordAuditEvent(r, "confluence.report.publish", "success", "test", test.ID, saved.ProjectID, map[string]any{"connection_id": saved.ConnectionID, "page_id": saved.PageID, "attachments": len(attachments)})
	writeJSON(w, 200, ConfluencePublishResponse{Publication: saved})
}

func (s *Server) handleGetConfluencePublicationStatus(w http.ResponseWriter, r *http.Request) {
	store, ok := s.confluenceStore(w)
	if !ok {
		return
	}
	test, err := s.store.GetTest(r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "test not found")
		return
	}
	if err != nil {
		writeError(w, 500, "failed to load test")
		return
	}
	connections, err := store.ListConfluenceConnections(test.ProjectID)
	if err != nil {
		writeError(w, 500, "failed to list Confluence connections")
		return
	}
	available := make([]confluenceConnectionResponse, 0)
	for _, c := range connections {
		if c.Enabled && s.confluenceConnectionGovernanceError(c) == nil {
			available = append(available, confluenceSelectableView(c))
		}
	}
	publications, err := store.ListConfluencePublications(test.ID)
	if err != nil {
		writeError(w, 500, "failed to load Confluence publications")
		return
	}
	cfg := s.effectiveConfluenceSettings()
	writeJSON(w, 200, map[string]any{
		"connections":            available,
		"publications":           publications,
		"allow_html_attachments": cfg.Enabled && cfg.AllowHTMLAttachments,
	})
}

func (s *Server) retryConfluencePublications(ctx context.Context) error {
	store, ok := s.store.(storage.ConfluenceStore)
	if !ok {
		return nil
	}
	items, err := store.ListPendingConfluencePublications(20)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		connection, connectionErr := store.GetConfluenceConnection(item.ConnectionID)
		if connectionErr != nil || connection == nil || !connection.Enabled || !connection.AutoPublish {
			if err := store.AbandonConfluencePublication(item.TestID, item.ConnectionID, "automatic Confluence destination is unavailable"); err != nil {
				return fmt.Errorf("abandon Confluence publication for run %s: %w", item.TestID, err)
			}
			continue
		}
		if govErr := s.confluenceConnectionGovernanceError(connection); govErr != nil {
			if err := store.AbandonConfluencePublication(item.TestID, item.ConnectionID, govErr.Error()); err != nil {
				return fmt.Errorf("abandon Confluence publication for run %s: %w", item.TestID, err)
			}
			continue
		}
		// A deleted or disabled destination fails visibly and stops retrying after
		// the bounded attempt count; it never changes the recorded run outcome.
		timeout := confluencePublishTotalTimeout(s.effectiveConfluenceSettings())
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		_, err := s.publishRunConfluence(attemptCtx, item.TestID, item.ConnectionID, "automatic", true, true, false, nil)
		cancel()
		if err != nil {
			slog.Warn("Confluence automatic publish failed", "test_id", item.TestID, "connection_id", item.ConnectionID, "error", err)
		}
	}
	return nil
}
