package api

import "net/http"

var runArchiveAPIRouteCatalog = preserveRawAccessRequirementsForMethod(apiRouteCatalog{
	Domain: "run-archives",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/analysis/annotations", "handleGetRunAnnotations", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleGetRunAnnotations) }),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/analysis/annotations", "handleCreateRunAnnotation", editorProjectAccessWithBodyLimit(resolveTestProjectID, 8<<10), func(s *Server) http.Handler { return http.HandlerFunc(s.handleCreateRunAnnotation) }),
		newAuthenticatedAPIRoute(http.MethodDelete, "/api/v1/tests/{id}/analysis/annotations/{annotation_id}", "handleDeleteRunAnnotation", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleDeleteRunAnnotation) }),

		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/telemetry/notifications", "handleTelemetryNotificationStatus", withServiceAccountScope(viewerProjectAccess(resolveTestProjectID), "results:read"), func(s *Server) http.Handler { return http.HandlerFunc(s.handleTelemetryNotificationStatus) }),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/telemetry/client-render", "handleReportClientRender", viewerProjectAccessWithBodyLimit(resolveTestProjectID, clientRenderMaxBodyBytes), func(s *Server) http.Handler { return http.HandlerFunc(s.handleReportClientRender) }),
		newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/projects/{id}/telemetry-policy", "handleUpdateProjectTelemetryPolicy", editorProjectAccessWithBodyLimit(resolveProjectIDFromPath, 4<<10), func(s *Server) http.Handler { return http.HandlerFunc(s.handleUpdateProjectTelemetryPolicy) }),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/projects/{id}/analysis-settings", "handleGetProjectAnalysisSettings", viewerProjectAccess(resolveProjectIDFromPath), func(s *Server) http.Handler { return http.HandlerFunc(s.handleGetProjectAnalysisSettings) }),
		newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/projects/{id}/analysis-settings", "handleUpdateProjectAnalysisSettings", projectAdminAccessWithBodyLimit(resolveProjectIDFromPath, 4<<10), func(s *Server) http.Handler { return http.HandlerFunc(s.handleUpdateProjectAnalysisSettings) }),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/messaging-progress", "handleMessagingProgress", analysisQueryAccess(resolveTestProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleMessagingProgress) }),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/native-series", "handleNativeEvidenceSeries", analysisQueryAccess(resolveTestProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleNativeEvidenceSeries) }),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/native-series", "handleNativeArchiveSeries", analysisQueryAccess(resolveTestProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleNativeArchiveSeries) }),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive", "handleDownloadRunArchive", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDownloadRunArchive)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/dataset", "handleExportRunDataset", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleExportRunDataset)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/import", "handleImportRunDataset", runDatasetImportAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleImportRunDataset)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/manifest", "handleGetRunArchiveManifest", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveManifest)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/verify", "handleVerifyRunArchive", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleVerifyRunArchive)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/files/{name}", "handleDownloadRunArchiveArtifact", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDownloadRunArchiveArtifact)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser-diagnostics", "handleDownloadRunArchiveBrowserDiagnostics", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDownloadRunArchiveBrowserDiagnostics)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser/har", "handleListRunArchiveBrowserHARs", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRunArchiveBrowserHARs)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser/har/{artifact}", "handleDownloadRunArchiveBrowserHAR", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDownloadRunArchiveBrowserHAR)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/device/sessions", "handleListRunArchiveDeviceSessions", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRunArchiveDeviceSessions)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/device/sessions/{session}/steps", "handleGetRunArchiveDeviceSessionSteps", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveDeviceSessionSteps)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/device/sessions/{session}/log", "handleGetRunArchiveDeviceSessionLog", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveDeviceSessionLog)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/device/artifacts/{artifact}", "handleDownloadRunArchiveDeviceArtifact", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleDownloadRunArchiveDeviceArtifact)
		}),
		browserResourceDeadlineRoute(newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser/har-entry", "handleGetRunArchiveBrowserHAREntry", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveBrowserHAREntry)
		})),
		browserResourceDeadlineRoute(newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser-resources", "handleGetRunArchiveBrowserResources", viewerProjectAccess(resolveBrowserResourceArchiveProjectID), func(s *Server) http.Handler { return http.HandlerFunc(s.handleGetRunArchiveBrowserResources) })),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/transactions", "handleGetRunArchiveTransactions", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveTransactions)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/transactions/{event_id}/waterfall", "handleGetRunArchiveTransactionWaterfall", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveTransactionWaterfall)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/iterations/waterfall", "handleGetRunArchiveIterationWaterfall", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveIterationWaterfall)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser-findings", "handleGetRunArchiveBrowserFindings", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveBrowserFindings)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/browser-interactions", "handleGetRunArchiveBrowserInteractions", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveBrowserInteractions)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/journeys", "handleGetRunArchiveJourneys", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveJourneys)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/resources", "handleGetRunArchiveResources", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveResources)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/exemplars", "handleGetRunArchiveExemplars", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveExemplars)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/summaries", "handleGetRunArchiveSummaries", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveSummaries)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/latency-distribution", "handleGetRunArchiveLatencyDistribution", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveLatencyDistribution)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/report", "handleGetRunArchiveReport", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveReport)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/archive/reports", "handleGetRunArchiveReportsBatch", accessRequirement{
			GlobalRoles:   []string{RoleViewer, RoleEditor, RoleProjectAdmin, RoleSystemAdmin},
			ProjectRoles:  []string{RoleViewer, RoleEditor, RoleProjectAdmin},
			ProjectLookup: resolveProjectIDFromQuery,
			MaxBodyBytes:  65536,
		}, func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveReportsBatch)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/analysis", "handleGetRunArchiveAnalysis", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveAnalysis)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause", "handleGetRunArchiveRootCause", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveRootCause)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/ai-root-cause", "handleGetRunArchiveAIRootCause", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveAIRootCause)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses", "handleCreateRCAAnalysis", editorProjectAccessWithBodyLimit(resolveTestProjectID, 16<<10), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCreateRCAAnalysis)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}", "handleGetRCAAnalysis", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCAAnalysis)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/cancel", "handleCancelRCAAnalysis", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCancelRCAAnalysis)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/links", "handleGetRCAWindowLinks", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCAWindowLinks)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/live/trace-links", "handleLiveTraceLinks", withServiceAccountScope(viewerProjectAccessWithBodyLimit(resolveTestProjectID, liveTraceLinksMaxBodyBytes), "results:read"), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleLiveTraceLinks)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/bundle", "handleGetRCABundle", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCABundle)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/charts", "handleGetRCACharts", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCACharts)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/handoff", "handleGetRCAHandoff", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCAHandoff)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/diff", "handleGetRCARevisionDiff", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCARevisionDiff)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/projects/{id}/scenarios/{scenario_id}/root-cause/history", "handleGetRCAHistory", viewerProjectAccess(resolveProjectIDFromPath), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCAHistory)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/agent-brief", "handleGetAgentBrief", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetAgentBrief)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/agent-brief/findings/{finding_id}", "handleGetAgentFinding", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetAgentFinding)
		}),
		// Narration checks are reads: they change nothing.
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/narration-check", "handleCheckRCANarration", rcaNarrationAccess(viewerProjectAccess(resolveTestProjectID)), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCheckRCANarration)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/narrative", "handleWriteUpRCAAnalysis", editorProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleWriteUpRCAAnalysis)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/critiques", "handleListRCACritiques", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRCACritiques)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/critiques", "handleCreateRCACritique", rcaNarrationAccess(editorProjectAccess(resolveTestProjectID)), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCreateRCACritique)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/verdicts", "handleListRCAVerdicts", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRCAVerdicts)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/root-cause/analyses/{analysis_id}/verdicts", "handleCreateRCAVerdict", editorProjectAccessWithBodyLimit(resolveTestProjectID, maxRCAVerdictBodyBytes), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCreateRCAVerdict)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/projects/{id}/root-cause/accepted-causes", "handleListRCAAcceptedCauses", viewerProjectAccess(resolveProjectIDFromPath), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRCAAcceptedCauses)
		}),
		newAuthenticatedAPIRoute(http.MethodPut, "/api/v1/projects/{id}/root-cause/accepted-causes", "handleAcceptRCACause", projectAdminAccessWithBodyLimit(resolveProjectIDFromPath, maxRCAVerdictBodyBytes), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleAcceptRCACause)
		}),
		newAuthenticatedAPIRoute(http.MethodDelete, "/api/v1/projects/{id}/root-cause/accepted-causes", "handleRemoveRCAAcceptedCause", projectAdminAccess(resolveProjectIDFromPath), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleRemoveRCAAcceptedCause)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/projects/{id}/root-cause/trial-candidates", "handleListRCATrialCandidates", viewerProjectAccess(resolveProjectIDFromPath), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleListRCATrialCandidates)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/root-cause/v2", "handleGetRCAAssessmentV2", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRCAAssessmentV2)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/business-keys/lookup", "handleBusinessKeyLookup", editorProjectAccessWithBodyLimit(resolveTestProjectID, 16<<10), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleBusinessKeyLookup)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/comparison", "handleGetRunArchiveComparison", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveComparison)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/capacity-sweep", "handleGetRunArchiveCapacitySweep", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveCapacitySweep)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/llm-latency-decomposition", "handleGetRunArchiveLLMLatencyDecomposition", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGetRunArchiveLLMLatencyDecomposition)
		}),
		newAuthenticatedAPIRoute(http.MethodGet, "/api/v1/tests/{id}/archive/llm-samples", "handleExportRunArchiveLLMSamples", viewerProjectAccess(resolveTestProjectID), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleExportRunArchiveLLMSamples)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/tests/{id}/archive/genai-spans/lookup", "handleGenAISpanLookup", viewerProjectAccessWithBodyLimit(resolveTestProjectID, 16<<10), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleGenAISpanLookup)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/llm/prompt-datasets/import", "handleImportLLMPromptDataset", editorProjectAccessWithBodyLimit(resolveProjectIDFromQuery, 16<<20), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleImportLLMPromptDataset)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/llm/prompt-datasets/synthesize", "handleSynthesizeLLMPromptDataset", editorProjectAccessWithBodyLimit(resolveProjectIDFromQuery, 64<<10), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleSynthesizeLLMPromptDataset)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/llm/prompt-datasets/calibrate", "handleCalibrateLLMPromptDataset", editorProjectAccessWithBodyLimit(resolveProjectIDFromQuery, 1<<20), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCalibrateLLMPromptDataset)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/llm/capacity-plan", "handleEvaluateLLMCapacityPlan", viewerProjectAccessWithBodyLimit(resolveProjectIDFromQuery, 256<<10), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleEvaluateLLMCapacityPlan)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/llm/compare", "handleCompareLLMRuns", viewerProjectAccessWithBodyLimit(resolveProjectIDFromQuery, 1<<20), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleCompareLLMRuns)
		}),
	},
}, http.MethodGet)

var archiveRetentionAPIRouteCatalog = apiRouteCatalog{
	Domain: "archive-retention",
	Routes: []apiRouteSpec{
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/archives/retention/plan", "handlePlanArchiveRetention", systemAdminAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handlePlanArchiveRetention)
		}),
		newAuthenticatedAPIRoute(http.MethodPost, "/api/v1/archives/retention/apply", "handleApplyArchiveRetention", systemAdminAccess(), func(s *Server) http.Handler {
			return http.HandlerFunc(s.handleApplyArchiveRetention)
		}),
	},
}
