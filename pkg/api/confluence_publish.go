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
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("APEXLOAD_PUBLIC_URL is invalid")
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

func (s *Server) publishRunConfluence(ctx context.Context, testID, connectionID, actor string, automatic, includeCharts bool, r *http.Request) (*storage.ConfluencePublication, error) {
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
	if automatic && !c.AutoPublish {
		return nil, errors.New("automatic publishing is disabled for this connection")
	}
	previous, claimed, err := store.ClaimConfluencePublication(testID, test.ProjectID, connectionID, actor, automatic)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return previous, errors.New("Confluence publication is already in progress or complete")
	}
	failWithPage := func(pageID, pageURL string, cause error) (*storage.ConfluencePublication, error) {
		targetFP := ""
		if pageID != "" {
			targetFP = c.ComputeTargetFingerprint()
		}
		if finishErr := store.FinishConfluencePublicationWithTarget(testID, connectionID, "failed", pageID, pageURL, targetFP, cause.Error()); finishErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("save Confluence publication failure: %w", finishErr))
		}
		return nil, cause
	}
	fail := func(cause error) (*storage.ConfluencePublication, error) {
		return failWithPage("", "", cause)
	}
	link, err := s.confluenceReportURL(r, testID)
	if err != nil {
		return fail(err)
	}
	client, err := s.confluenceHTTPClient(c)
	if err != nil {
		return fail(err)
	}
	token, err := s.confluenceToken(ctx, c)
	if err != nil {
		return fail(err)
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(ctx, testID)
	if !ok {
		return fail(errors.New("archived run is unavailable"))
	}
	lease, err := acquireArchiveMaterialized(ctx, record)
	if err != nil {
		return fail(fmt.Errorf("materialize run archive: %w", err))
	}
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	lease.Release()
	if err != nil {
		return fail(fmt.Errorf("build archived report: %w", err))
	}
	if report.Manifest == nil {
		return fail(errors.New("archived report manifest is missing"))
	}
	attachReportVerdictAndSLA(report)
	applyPowerBIVerdictOverride(s.store, report, testID)

	var (
		charts         []reportDocumentChart
		attachments    []confluenceAttachment
		chartFilenames map[string]string
	)
	if includeCharts {
		var chartErr error
		charts, chartErr = buildReportDocumentCharts(report)
		if chartErr != nil {
			return fail(fmt.Errorf("render Confluence charts: %w", chartErr))
		}
		attachments, chartFilenames = buildConfluenceChartAttachments(charts)
	}
	body := confluencePageBodyWithCharts(report, link, charts, chartFilenames)
	reusablePageID := confluenceReusablePageID(c, previous)
	cfg := s.effectiveConfluenceSettings()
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
		ConnectionID  string `json:"connection_id"`
		IncludeCharts *bool  `json:"include_charts,omitempty"`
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
	_, lease, ok := s.requireRunArchive(w, r)
	if !ok {
		return
	}
	lease.Release()
	_, actor, _ := s.resolveAuditActor(r)
	ctx, cancel := context.WithTimeout(r.Context(), confluencePublishTotalTimeout(s.effectiveConfluenceSettings()))
	defer cancel()
	result, err := s.publishRunConfluence(ctx, r.PathValue("id"), body.ConnectionID, actor, false, includeCharts, r)
	if err != nil {
		status := http.StatusBadGateway
		if result != nil {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	s.recordAuditEvent(r, "confluence.publish", "success", "test", r.PathValue("id"), result.ProjectID, map[string]any{"connection_id": result.ConnectionID, "page_id": result.PageID})
	writeJSON(w, 200, ConfluencePublishResponse{Publication: result})
}

type ConfluenceComposedPublishRequest struct {
	ConnectionID  string           `json:"connection_id"`
	Definition    ReportDefinition `json:"definition"`
	Snapshots     []BlockSnapshot  `json:"snapshots,omitempty"`
	TimeZone      string           `json:"time_zone,omitempty"`
	ComparisonID  string           `json:"comparison_id,omitempty"`
	IncludeCharts *bool            `json:"include_charts,omitempty"`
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
	var body ConfluenceComposedPublishRequest
	if err := decodeConfluenceComposedPublishRequest(raw, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	connectionID := strings.TrimSpace(body.ConnectionID)
	if connectionID == "" {
		writeError(w, http.StatusBadRequest, "connection_id is required")
		return
	}
	includeCharts := true
	if body.IncludeCharts != nil {
		includeCharts = *body.IncludeCharts
	}
	location, err := composeTimeZone(body.TimeZone)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	definition, statusCode, err := s.resolveComposeDefinitionForRun(r, body.Definition)
	if err != nil {
		writeError(w, statusCode, err.Error())
		return
	}
	snapshots, err := validateBlockSnapshots(definition, body.Snapshots)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid snapshot: "+err.Error())
		return
	}

	store, ok := s.confluenceStore(w)
	if !ok {
		return
	}
	test, err := s.store.GetTest(r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "test not found")
		return
	}
	c, err := store.GetConfluenceConnection(connectionID)
	if err != nil || c == nil || c.ProjectID != test.ProjectID {
		writeError(w, 404, "Confluence connection not found in this project")
		return
	}
	if !c.Enabled {
		writeError(w, 409, "Confluence connection is disabled")
		return
	}
	link, err := s.confluenceReportURL(r, test.ID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	var baselineProbe RunArchiveReport
	if !s.attachSelectedBaselineComparison(w, r, &baselineProbe, strings.TrimSpace(body.ComparisonID)) {
		return
	}

	_, actorSubject, actorDisplay := s.resolveAuditActor(r)
	releaseActor, ok := acquireComposeActor(actorSubject)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(reportComposeRetryAfterSeconds))
		writeError(w, http.StatusTooManyRequests, "you already have a report being composed; retry when it finishes")
		return
	}
	defer releaseActor()

	previous, claimed, err := store.ClaimConfluencePublication(test.ID, test.ProjectID, connectionID, actorSubject, false)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if !claimed {
		writeError(w, 409, "Confluence publication is already in progress")
		return
	}
	failWithPage := func(status int, pageID, pageURL string, cause error) {
		targetFP := ""
		if pageID != "" {
			targetFP = c.ComputeTargetFingerprint()
		}
		_ = store.FinishConfluencePublicationWithTarget(test.ID, connectionID, "failed", pageID, pageURL, targetFP, cause.Error())
		writeError(w, status, cause.Error())
	}
	fail := func(status int, cause error) {
		failWithPage(status, "", "", cause)
	}

	client, err := s.confluenceHTTPClient(c)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}
	token, err := s.confluenceToken(r.Context(), c)
	if err != nil {
		fail(http.StatusBadGateway, err)
		return
	}

	select {
	case reportComposeSlots <- struct{}{}:
		defer func() { <-reportComposeSlots }()
	default:
		fail(http.StatusTooManyRequests, errors.New("the controller is composing other reports; retry shortly"))
		return
	}

	provenance := composeProvenance{
		Actor:      composeActorName(actorDisplay, actorSubject),
		ReceivedAt: reportGeneratedAt(),
		Location:   location,
	}
	profile, err := reportProfileForComposition(definition, buildCapturedBlocks(definition, snapshots, provenance))
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	record, ok := s.archiveDomainService().GetRunArchiveContext(r.Context(), test.ID)
	if !ok {
		fail(http.StatusNotFound, errors.New("archived run is unavailable"))
		return
	}
	lease, err := acquireArchiveMaterialized(r.Context(), record)
	if err != nil {
		fail(http.StatusInternalServerError, fmt.Errorf("materialize run archive: %w", err))
		return
	}
	report, err := s.archiveReadCaches().cachedRunArchiveReport(record)
	if err != nil {
		lease.Release()
		fail(http.StatusInternalServerError, fmt.Errorf("build archive report: %w", err))
		return
	}
	if definition.BaseProfile == "audit" {
		report.Integrity = verifyRunArchiveIntegrity(record, report.Manifest)
	}
	lease.Release()
	if report.Manifest == nil {
		fail(http.StatusInternalServerError, errors.New("archived report manifest is missing"))
		return
	}
	reportCopy := *report
	report = &reportCopy
	report.SelectedPopulation = definition.populationFor(report)
	s.attachReportServerSeries(r.Context(), record, report, profile)
	report.TimeLocation = location
	if baselineProbe.BaselineComparison != nil {
		report.BaselineComparison = baselineProbe.BaselineComparison
	}
	s.enrichArchiveReportForResolvedProfile(r.Context(), report, profile)
	annotations, err := resolveReportAnnotations(s.store, report, test.ID, profile.ID)
	if err != nil {
		fail(http.StatusInternalServerError, fmt.Errorf("failed to load report commentary: %w", err))
		return
	}
	manifest := s.reportTestManifest(test.ID)
	htmlReport, err := renderRunArchiveHTMLReportForProfile(report, profile, annotations, manifest)
	if err != nil {
		fail(http.StatusInternalServerError, fmt.Errorf("failed to render HTML report: %w", err))
		return
	}

	var (
		attachments    []confluenceAttachment
		chartFilenames map[string]string
	)
	if includeCharts {
		charts, chartErr := buildReportDocumentChartsForProfile(report, profile)
		if chartErr != nil {
			fail(http.StatusInternalServerError, fmt.Errorf("failed to rasterize Confluence charts: %w", chartErr))
			return
		}
		attachments, chartFilenames = buildConfluenceChartAttachments(charts)
	}
	storageBlocks, err := confluenceStorageFromReportHTMLWithCharts(htmlReport, chartFilenames)
	if err != nil {
		fail(http.StatusBadRequest, err)
		return
	}

	cfg := s.effectiveConfluenceSettings()
	pubCtx, cancel := context.WithTimeout(r.Context(), confluencePublishTotalTimeout(cfg))
	defer cancel()

	reusablePageID := confluenceReusablePageID(c, previous)
	pageBody := confluencePageBody(report, link, storageBlocks)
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
		if c.Enabled {
			available = append(available, confluenceSelectableView(c))
		}
	}
	publications, err := store.ListConfluencePublications(test.ID)
	if err != nil {
		writeError(w, 500, "failed to load Confluence publications")
		return
	}
	writeJSON(w, 200, map[string]any{"connections": available, "publications": publications})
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
		// A deleted or disabled destination fails visibly and stops retrying after
		// the bounded attempt count; it never changes the recorded run outcome.
		timeout := confluencePublishTotalTimeout(s.effectiveConfluenceSettings())
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		_, err := s.publishRunConfluence(attemptCtx, item.TestID, item.ConnectionID, "automatic", true, true, nil)
		cancel()
		if err != nil {
			slog.Warn("Confluence automatic publish failed", "test_id", item.TestID, "connection_id", item.ConnectionID, "error", err)
		}
	}
	return nil
}
