import TooltipButton from './components/ux/TooltipButton'
import TopbarActionButton from './components/TopbarActionButton'
import { takeMonitoringTabFocus } from './components/monitoringWorkspaceModel';
import { contextualHelpHash } from './contextualHelp';
import { preserveWorkspaceScopeHref } from './workspaceScopeHref';
import { scenarioRouteForAuthoringState, scriptsPageStep, scriptsPageStepDepth, scriptsRouteForAuthoringState, terminalRunReportView, type ScenarioAuthoringRouteState, type ScriptsBuilderCategory, type ScriptsBuilderWorkflow, type ScriptsRecordMethod } from './appRouting';
import PageHeader from './components/ux/PageHeader'
import { settingsOwner, sharedAssetsKindForSetting, sharedAssetsSectionForSetting } from "./components/settingsNavigation";
import { sanitizeReturnToOrigin } from "./components/sharedAssetsNavigation";
import type { AccessNavigationCounts } from "./components/AccessNavigation";
import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { usePersonalAppearance } from "./hooks/usePersonalPreferences";
import "./components/PersonalSettings.css";
import { useDashboardTheme } from "./hooks/useDashboardTheme";
import { requestDashboardZoom, useDashboardZoomShortcuts } from "./hooks/useDashboardZoomShortcuts";
import { useDesktopWindowTitle } from "./desktop/useDesktopWindowTitle";
import { desktopActionView } from "./desktop/desktopActions";
import { useAsyncTask } from "./hooks/useAsyncTask";
import { isMacLike, useKeyboardShortcutHelp, useKeyboardShortcuts } from "./hooks/KeyboardShortcutProvider";
import { KeyboardShortcutProvider } from "./hooks/KeyboardShortcutRoot";
import { useWebSocket } from "./hooks/useWebSocket";
import { ApplicationProvider } from "./hooks/ApplicationProvider";
import { useApplication } from "./hooks/useApplication";
import {
  ApplicationContext,
  type ApplicationContextValue,
} from "./hooks/applicationContext";
import {
  MetricsHistoryPoint,
  TelemetryDiagnostic,
  TelemetryDiagnosticEntry,
  WSMessage,
} from "./types";
import Sidebar, { type NavPage } from "./components/Sidebar";
import TablePaginationManager from "./components/TablePaginationManager";
import {
  type AppView,
  handleGuardedRouteChange,
  mergeAppViewWithWorkspace,
  navPageForAppView,
  normalizeReportViewForFeatureFlag,
  parseAppViewFromHash,
  parseDesktopDeepLink,
  projectAssetForAppView,
  projectIdForAppView,
  readAppHistoryIndex,
  recoveryViewForUnscopedProjectAsset,
  resetProjectScopedAssetView,
  scopeAppViewToProject,
  scopeAppViewToWorkspace,
  testIdForAppView,
  type TestWorkspaceTabID,
  unscopedProjectAssetForAppView,
  viewToLocationHash,
  withAppHistoryIndex,
  workspaceScopeForAppView,
} from "./appRouting";
import type { CommandCenterRouteTab, CommandCenterRouteView } from "./appRouting";
import { appendBoundedMetricsHistory } from "./appMetricsHistory";
import { resolveScenarioDraftOwner } from "./appProjectScope";
import { mapExecutionMetricToHistoryPoint } from "./components/testExecutionMetricsModel";
import AuthGate from "./components/AuthGate";
import { clearPoolSessionNotes } from "./components/poolSessionOwner";
import { useAuthStatus } from "./hooks/useAuthStatus";
import { ProjectProvider } from "./hooks/ProjectProvider";
import { useProject } from "./hooks/useProject";
import {
  ProjectContext,
  type ProjectContextValue,
} from "./hooks/projectContext";
import { DevViewProvider } from "./hooks/DevViewProvider";
import { useDevView } from "./hooks/useDevView";
import { useSystemApi } from "./hooks/api/useSystemApi";
import { useRepositoryApi } from "./hooks/api/useRepositoryApi";
import { useLibraryApi } from "./hooks/api/useLibraryApi";
import { useProjectApi } from "./hooks/api/useProjectApi";
import { useScriptApi } from "./hooks/api/useScriptApi";
import { useTestApi } from "./hooks/api/useTestApi";
import { useSharedTestList } from "./hooks/useSharedTestList";
import {
  useActiveTopbarContribution,
  type TopbarMetaChip,
} from "./hooks/TopbarContributionProvider";
import { TopbarContributionProvider } from "./hooks/TopbarContributionRoot";
import { useNavigationGuardRunner } from "./hooks/NavigationGuardProvider";
import { NavigationGuardProvider } from "./hooks/NavigationGuardRoot";
import { isEffectiveOperationAllowed } from "./utils/authAccessUtils";
import { isRunReportEnabled } from "./utils/featureFlags";
import { isCompletedTestStatus, resolveTestStatus } from "./utils/testStatusUtils";
import {
  readStoredString,
  removeStoredItem,
  writeStoredString,
} from "./utils/browserStorage";
import { DesktopStatusResponse } from "./types/library";
import {
  getDesktopBridge,
  isDesktopSurface,
  isMacDesktop,
} from "./desktop/desktopBridge";
import { useDesktopNotifications } from "./hooks/useDesktopNotifications";
import {
  announceDesktopOpenActivation,
  useDesktopShellEvents,
  type DesktopShellEventHandlers,
} from "./desktop/useDesktopShellEvents";
import { DesktopShellHandlerCoordinator } from "./desktop/desktopShellHandlerCoordinator";
import { useKeepAwakeDuringRuns } from "./desktop/useKeepAwake";
import { useDockBadge } from "./desktop/useDockBadge";
import {
  filesFromDroppedPaths,
  nativeFileReadErrorMessage,
  openImportFilesFromDisk,
} from "./desktop/desktopFiles";
import { useDesktopRoutePersistence } from "./desktop/useDesktopRoutePersistence";
import LazyLoadBoundary from "./components/LazyLoadBoundary";
import type { DesktopQuickAction } from "./components/DesktopHome";
import {
  addRecent,
  clearRecents,
  getRecents,
  toggleRecentPin,
  type RecentItem,
} from "./desktop/desktopRecents";
import DeploymentBanner from "./components/DeploymentBanner";
import ThemeToggle from "./components/ThemeToggle";
import {
  pageTitleForScriptSubView,
  pageTitleForView,
  selectTopbarActiveRuns,
  shouldShowTopbarClientDownloads,
  topbarRunStatusLabel,
  topbarRunTone,
  updateTopbarActiveRuns,
  type TopbarRunSummary,
} from "./appTopbar";
import {
  buildNavigationShortcuts,
  focusCurrentPageSearch,
} from "./appKeyboardShortcuts";
import { clearRecentApiFailures, openDesktopBrowserWithPreview } from "./hooks/apiClient";
import { clearRecentClientErrors } from "./utils/clientErrorReporting";
import { useAdminSupport } from "./hooks/AdminSupportContext";
import { AdminSupportProvider } from "./hooks/AdminSupportRoot";
import {
  appendProjectTelemetryDiagnostic,
  dashboardSnapshotAudience,
  isCurrentApplicationCreateScope,
  isCurrentCatalogRequest,
  isCurrentRepositoryRequest,
  isProjectScopedMessageCurrent,
  projectForActiveDomain,
  scriptEditorAuthority,
  resolveApplicationCreateTarget,
  telemetryDiagnosticsForProject,
} from "./appProjectScope";
import {
  createRepositoryCatalogState,
  createRepositoryCategoryMutationLedger,
  mergeRepositoryCatalogRefresh,
  reconcileRepositoryCategorySnapshot,
  recordCommittedRepositoryCategory,
  repositoryCatalogForDomain,
  type RepositoryCatalogRefreshPatch,
} from "./repositoryCatalogState";
import {
  acknowledgeProjectThresholdAlert,
  appendProjectThresholdAlert,
  isThresholdAlertTerminalStatus,
  resolveProjectThresholdAlertsBefore,
  resolveProjectThresholdAlertsForTest,
  thresholdAlertFromMessage,
  thresholdAlertsForProject,
  type ThresholdAlertEntry,
} from "./thresholdAlerts";
import type { ScriptsAuthoringSubView } from "./components/useScriptsAuthoringState";
import type { MonitorCategoryId } from "./components/MonitoringPage";
import { commitGuardedNavigation } from "./guardedNavigation";
import type { NativeImportRequest } from "./nativeImportRouting";
import "./App.css";
import "./components/Pages.css";

const ScriptsPage = lazy(() => import("./components/ScriptsPage"));
const DesktopHome = lazy(() => import("./components/DesktopHome"));
const DashboardPage = lazy(() => import("./components/DashboardPage"));
const CommandCenterPrototype = lazy(
  () => import("./components/CommandCenterPrototype"),
);
const TestHub = lazy(() => import("./components/TestHub"));
const TestExecution = lazy(() => import("./components/TestExecution"));
const RunReportPage = lazy(() => import("./components/RunReportPage"));
import ActivityWarning from "./components/ActivityWarning";
const DesktopStatusMenu = lazy(() => import("./components/DesktopStatusMenu"));
const ClientDownloadsMenu = lazy(() => import("./components/ClientDownloadsMenu"));
import LoadingState from "./components/ux/LoadingState";
import { isLegacyApplicationId, isLegacyReleaseId } from "./utils/legacyPlacement";
const ActivityPage = lazy(() => import("./components/ActivityPage"));
const ResultsPage = lazy(() => import("./components/ResultsPage"));
const NewTestPage = lazy(() => import("./components/NewTestPage"));
const MonitoringPage = lazy(() => import("./components/MonitoringPage"));
const ApiGuidePage = lazy(() => import("./components/ApiGuidePage"));
const SwaggerDocsPage = lazy(() => import("./components/SwaggerDocsPage"));
const ApplicationRepositoryPage = lazy(
  () => import("./components/ApplicationRepositoryPage"),
);
const AccessPage = lazy(() => import("./components/AccessPage"));
const UserSettingsPage = lazy(() => import("./components/UserSettingsPage"));
const SharedAssetsPage = lazy(() => import("./components/SharedAssetsPage"));
const SettingsPage = lazy(() => import("./components/SettingsPage"));
const BrowserRecorderControlPanel = lazy(
  () => import("./components/BrowserRecorderControlPanel"),
);
const AboutDialog = lazy(() => import("./components/AboutDialog"));
const AdminSupportLauncher = lazy(
  () => import("./components/AdminSupportLauncher"),
);
const AdminSupportDialog = lazy(
  () => import("./components/AdminSupportDialog"),
);

const getWailsDesktopBridge = getDesktopBridge;
const NO_EFFECTIVE_ACCESS_RESOURCES: import("./types").DashboardAuthEffectiveAccessResource[] = [];
const NO_VISIBLE_PROJECTS: import("./types").Project[] = [];

const PROTECTED_METRICS_STATUSES = new Set([
  "SHAKEOUT",
  "SHAKEOUT_REVIEW",
  "INITIALIZING",
  "RUNNING",
  "PAUSED",
  "STOPPING",
]);

type PendingGuardedHistoryTraversal = {
  originHash: string;
  originIndex: number;
  targetHash: string;
  targetIndex: number;
  targetView: AppView;
};

function renderTopbarMetaChip(chip: TopbarMetaChip) {
  if (chip.hidden) return null;
  if (chip.onClick) {
    return (
      <TooltipButton
        key={chip.id}
        type="button"
        className={`topbar-meta-chip issue-pill-button ${chip.tone || "default"}`}
        title={chip.title}
        aria-label={chip.ariaLabel}
        onClick={chip.onClick}
      >
        {chip.label}
      </TooltipButton>
    );
  }
  return (
    <span
      key={chip.id}
      className={`topbar-meta-chip ${chip.tone || "default"}`}
      title={chip.title}
    >
      {chip.label}
    </span>
  );
}

function viewConsumesMetrics(view: AppView, testId: string) {
  if (view.page === "dashboard") return true;
  if (view.page === "test") return view.testId === testId;
  if (view.page === "command-center") return view.testId === testId;
  return false;
}

function hasEffectiveOp(
  resources: Parameters<typeof isEffectiveOperationAllowed>[0],
  operation: string,
) {
  return isEffectiveOperationAllowed(resources, operation, false);
}

export function ScopedAppContextProviders({
  projectValue,
  applicationValue,
  children,
}: {
  projectValue: ProjectContextValue;
  applicationValue: ApplicationContextValue;
  children: ReactNode;
}) {
  return (
    <ProjectContext.Provider value={projectValue}>
      <ApplicationContext.Provider value={applicationValue}>
        {children}
      </ApplicationContext.Provider>
    </ProjectContext.Provider>
  );
}

function monitorCategoryForView(view: AppView): MonitorCategoryId {
  if (view.page === "fleet") return "fleet";
  if (view.page === "schedules") return "schedules";
  if (view.page === "monitoring" && view.category) return view.category;
  return "overview";
}

function viewForMonitorCategory(categoryId: MonitorCategoryId, returnTo?: string): AppView {
  if (categoryId === "fleet") return { page: "fleet" };
  if (categoryId === "schedules") return { page: "schedules" };
  if (categoryId === "telemetry" || categoryId === "alerts")
    return { page: "monitoring", category: categoryId, ...(returnTo ? { returnTo } : {}) };
  return { page: "monitoring", ...(returnTo ? { returnTo } : {}) };
}

function projectScope(projectID?: string) {
  return projectID ? { projectId: projectID } : {};
}

const DETAILS_ORIGIN_STORAGE_KEY = "apexload.commandCenterDetailsRun";

function readDetailsOriginRunId(): string {
  try {
    return typeof window === "undefined" ? "" : window.sessionStorage.getItem(DETAILS_ORIGIN_STORAGE_KEY) || "";
  } catch {
    return "";
  }
}

function writeDetailsOriginRunId(testId?: string): void {
  try {
    if (typeof window === "undefined") return;
    if (testId) window.sessionStorage.setItem(DETAILS_ORIGIN_STORAGE_KEY, testId);
    else window.sessionStorage.removeItem(DETAILS_ORIGIN_STORAGE_KEY);
  } catch {
    // sessionStorage can be unavailable in restricted contexts.
  }
}

function syncHelpHashForPage(page: AppView["page"]) {
  if ((page === "docs" || page === "swagger") && typeof window !== "undefined") {
    window.dispatchEvent(new Event("apexload:help-hash-sync"));
  }
}

function AppShell({
  authStatus,
  entraAccessKey,
  entraSessionUnverified,
  desktopHandlerCoordinator,
  onDevPreviewLogout,
}: {
  authStatus?: import("./types").DashboardAuthStatus;
  entraAccessKey?: string;
  entraSessionUnverified: boolean;
  desktopHandlerCoordinator: DesktopShellHandlerCoordinator;
  onDevPreviewLogout?: () => void;
}) {
  const [view, setView] = useState<AppView>(() =>
    typeof window === "undefined"
      ? { page: "dashboard" }
      : normalizeReportViewForFeatureFlag(
          parseAppViewFromHash(window.location.hash),
          isRunReportEnabled(),
        ),
  );
  // Keep the cockpit mounted during a same-run details visit so staged load,
  // filters, and graph choices survive the return. Release it on other routes.
  const [detailsOrigin, setDetailsOrigin] = useState<{ testId: string; projectId?: string; routeKey: string; focusTarget?: "live-tables" } | null>(null);
  const retainedCommandCenter = view.page === "test" && detailsOrigin?.testId === view.testId
    && detailsOrigin.projectId === view.projectId;
  const commandCenterTestId = view.page === "command-center" ? view.testId : retainedCommandCenter ? detailsOrigin.testId : undefined;
  const returningCommandCenter = view.page === "command-center" && detailsOrigin
    && (!view.testId || view.testId === detailsOrigin.testId) && view.projectId === detailsOrigin.projectId;
  useEffect(() => {
    if (!returningCommandCenter && !retainedCommandCenter) setDetailsOrigin(null);
    if (view.page !== "test") writeDetailsOriginRunId();
  }, [returningCommandCenter, retainedCommandCenter, view.page]);
  const viewRef = useRef(view);
  const renderedViewRef = useRef(view);
  renderedViewRef.current = view;
  const routeSyncInitialized = useRef(false);
  const appHistoryIndex = useRef(
    typeof window === "undefined"
      ? 0
      : (readAppHistoryIndex(window.history.state) ?? 0),
  );
  const popstateHashToIgnore = useRef<string | null>(null);
  const replaceRouteOnNextViewSync = useRef(false);
  const replaceRouteTargetHash = useRef<string | null>(null);
  const lastResultsQueryRef = useRef("");
  const syncedViewRef = useRef(view);
  const pendingScenarioBatchViewRef = useRef<AppView | null>(null);
  const scenarioPushPendingInBatchRef = useRef(false);
  // The Script builder entry each builder step was pushed from, by history
  // index, so closing the step goes back to that entry instead of adding one.
  const scriptsBuilderParents = useRef(new Map<number, string>());
  const pendingScriptsBuilderParent = useRef<string | null>(null);
  // A surface already returned to its retained parent; history only catches up.
  // This one-shot acknowledgement never applies to user-initiated traversal.
  const pendingScriptsSurfaceReturn = useRef<{
    originIndex: number; originHash: string; targetHash: string; targetView: AppView;
  } | null>(null);
  // What the Scripts page last reported: whether its surface moved since (a
  // Close may go back to the entry it came from), and what to name instead of
  // a draft route the page cannot open.
  const lastScriptsState = useRef<Parameters<typeof scriptsRouteForAuthoringState>[0] | null>(null);
  const guardedHistoryTraversal = useRef<{
    phase: "restoring" | "proceeding";
    pending: PendingGuardedHistoryTraversal;
  } | null>(null);
  const mainContentRef = useRef<HTMLElement | null>(null);
  // The first stop on every page skips the navigation. A page can offer a
  // nearer target, such as the script editor's workbench, by marking a
  // visible element with data-skip-target and naming it in data-skip-label.
  const [skipLinkLabel, setSkipLinkLabel] = useState("Skip to main content");
  const skipTarget = () => Array.from(document.querySelectorAll<HTMLElement>("[data-skip-target]")).find(element => element.getClientRects().length > 0);
  const commandRunViewMemory = useRef(new Map<string, Map<string, unknown>>());
  const [settingsFocusRequest, setSettingsFocusRequest] = useState<{ destination: string; control: string } | null>(null);
  const clearSettingsFocusRequest = useCallback(() => setSettingsFocusRequest(null), []);
  const metricsHistoryRef = useRef<Record<string, MetricsHistoryPoint[]>>({});
  const [, setMetricsHistoryVersion] = useState(0);
  const [testStatuses, setTestStatuses] = useState<Record<string, string>>({});
  const testStatusesRef = useRef(testStatuses);
  testStatusesRef.current = testStatuses;
  const protectedMetricsTestIDsRef = useRef<ReadonlySet<string>>(new Set());
  const [telemetryDiagnosticsByProject, setTelemetryDiagnosticsByProject] =
    useState<Record<string, TelemetryDiagnosticEntry[]>>({});
  const [thresholdAlertsByProject, setThresholdAlertsByProject] = useState<
    Record<string, ThresholdAlertEntry[]>
  >({});
  const thresholdAlertSampleTimestampByTestRef = useRef<Record<string, string>>(
    {},
  );
  const { theme, setTheme } = useDashboardTheme();
  usePersonalAppearance();
  const { mode: devViewMode } = useDevView();
  const { getAuthEffectiveAccess, listAuthUsers, listAuthServiceAccounts, getAccessReview } = useSystemApi();
  const libraryApi = useLibraryApi();
  const repositoryApi = useRepositoryApi();
  const isDevUserPreview = authStatus?.mode === "dev" && devViewMode === "user";
  const scriptMode =
    view.page === "scripts" && "mode" in view ? view.mode : undefined;
  // The library, the builder, Recording Studio, an importer and an unsaved
  // draft are steps of one mounted page: the route moves the page between
  // them rather than remounting it, which would drop the draft (or the files
  // an importer was opened with).
  const scriptsStep = scriptsPageStep(view);
  const scriptsBuilderRoute =
    view.page === "scripts" && scriptsStep
      ? {
          step: scriptsStep,
          ...(view.workflow ? { workflow: view.workflow } : {}),
          ...(view.category ? { category: view.category } : {}),
          ...(view.method ? { method: view.method } : {}),
          ...(view.session ? { session: view.session } : {}),
        }
      : null;
  // An import route names its importer (the route boundary translates older
  // addresses); the page opens it by launcher descriptor.
  const scriptImport =
    view.page === "scripts" && view.mode === "import" && view.importLauncher
      ? { launcher: view.importLauncher, mode: view.importMode || null }
      : null;

  const [scriptsNavigationVersion, setScriptsNavigationVersion] = useState(0);
  const [scenarioScriptWorkflow, setScenarioScriptWorkflow] = useState(false);
  const [scriptsTopbarState, setScriptsTopbarState] = useState<{
    subView: ScriptsAuthoringSubView;
    editingId: string | null;
    importLauncher?: string | null;
    importMode?: string | null;
  } | null>(null);
  const [effectiveAccessResources, setEffectiveAccessResources] = useState<
    import("./types").DashboardAuthEffectiveAccessResource[]
  >([]);
  const [effectiveAccessLoaded, setEffectiveAccessLoaded] = useState(false);
  const [loadedEffectiveAccessScope, setLoadedEffectiveAccessScope] = useState<string | null>(null);
  const accessAuthority = useMemo(() => entraAccessKey ? { key: entraAccessKey } : undefined, [entraAccessKey]);
  const liveAccessAuthority = useRef<typeof accessAuthority>();
  useLayoutEffect(() => {
    liveAccessAuthority.current = accessAuthority;
    return () => { liveAccessAuthority.current = undefined; };
  }, [accessAuthority]);
  const canUseDomainAuthority = useCallback(() => !entraSessionUnverified &&
    (!accessAuthority || liveAccessAuthority.current === accessAuthority), [accessAuthority, entraSessionUnverified]);
  const [loadedEffectiveAccessAuthority, setLoadedEffectiveAccessAuthority] = useState<typeof accessAuthority>();
  const [accessPermissionsInitialized, setAccessPermissionsInitialized] = useState(false);
  const [effectiveAccessError, setEffectiveAccessError] = useState(false);
  const [domains, setDomains] = useState<import("./types").Domain[]>([]);
  const [domainsLoaded, setDomainsLoaded] = useState(false);
  const [domainsError, setDomainsError] = useState("");
  const domainsRef = useRef(domains);
  domainsRef.current = domains;
  const domainsRequestGenerationRef = useRef(0);
  const [activeDomain, setActiveDomainState] = useState<
    import("./types").Domain | null
  >(null);
  const [repositoryCatalogState, setRepositoryCatalogState] = useState(
    createRepositoryCatalogState,
  );
  const repositoryCategoryMutationLedgerRef = useRef(
    createRepositoryCategoryMutationLedger(),
  );
  const repositoryRequestGenerationRef = useRef(0);
  const activeDomainIDRef = useRef(activeDomain?.id || "");
  activeDomainIDRef.current = activeDomain?.id || "";
  const setActiveDomain = useCallback((domain: import("./types").Domain) => {
    // Mutation responses are authoritative even when a follow-up catalog read
    // fails or observes an older snapshot. Keep that row available locally.
    setDomains((current) => {
      const next = current.some((candidate) => candidate.id === domain.id)
        ? current.map((candidate) =>
            candidate.id === domain.id ? domain : candidate,
          )
        : [...current, domain];
      return next.sort((left, right) => left.name.localeCompare(right.name));
    });
    setActiveDomainState(domain);
    writeStoredString("apexload.activeDomainId", domain.id);
  }, []);
  const [desktopStatus, setDesktopStatus] =
    useState<DesktopStatusResponse | null>(null);
  const [activeTopbarRuns, setActiveTopbarRuns] = useState<TopbarRunSummary[]>(
    [],
  );
  const [nativeImportRequest, setNativeImportRequest] =
    useState<NativeImportRequest | null>(null);
  const nativeImportRequestGenerationRef = useRef(0);
  const [fleetEventSignal, setFleetEventSignal] = useState(0);
  // Bumped by the content-free `access_review_changed` WebSocket ping so the Access page
  // refetches its (admin-gated) review when the posture changes server-side.
  const [accessReviewSignal, setAccessReviewSignal] = useState(0);
  const [featurePolicySignal, setFeaturePolicySignal] = useState(0);
  const testApi = useTestApi();
  const scriptApi = useScriptApi();
  const projectApi = useProjectApi();
  const runReportEnabled = useMemo(() => isRunReportEnabled(), []);
  const activeTopbarContribution = useActiveTopbarContribution();
  const { hasDirtyGuard, runGuarded } = useNavigationGuardRunner();
  const { notifyTestStatus } = useDesktopNotifications();
  const desktopSurface = isDesktopSurface();
  const [recents, setRecents] = useState<RecentItem[]>([]);
  const [desktopStartupError, setDesktopStartupError] = useState("");
  const [desktopImportError, setDesktopImportError] = useState("");
  const {
    run: runDesktopBrowserLaunch,
    error: desktopBrowserLaunchError,
  } = useAsyncTask<void>();
  const handleOpenDesktopBrowser = useCallback(async () => {
    // useAsyncTask records the rejection for the topbar alert and fences stale
    // overlapping launches. The terminal catch prevents an unhandled promise
    // while preserving that visible error state.
    try {
      await runDesktopBrowserLaunch(() =>
        openDesktopBrowserWithPreview(getDesktopBridge()),
      );
    } catch {
      // useAsyncTask already exposed the actionable error in the topbar.
    }
  }, [runDesktopBrowserLaunch]);
  const reloadRecents = useCallback(() => {
    void getRecents().then(setRecents);
  }, []);
  useEffect(() => {
    if (!desktopSurface) {
      return;
    }
    reloadRecents();
    const bridge = getDesktopBridge();
    if (bridge?.GetStartupError) {
      void bridge
        .GetStartupError()
        .then(setDesktopStartupError)
        .catch(() => undefined);
    }
  }, [desktopSurface, reloadRecents]);

  const handleWSMessage = useCallback(
    (msg: WSMessage, projectScopeID?: string) => {
      if (!isProjectScopedMessageCurrent(msg.project_id, projectScopeID))
        return;

      if (msg.type === "access_review_changed") {
        setAccessReviewSignal((n) => n + 1);
        return;
      }

      if (msg.type === "domain_feature_policy_changed") {
        setFeaturePolicySignal((n) => n + 1);
        return;
      }

      if (msg.type === "fleet_event") {
        setFleetEventSignal((n) => n + 1);
        return;
      }

      if (msg.type === "threshold_alert" && projectScopeID) {
        const entry = thresholdAlertFromMessage(msg);
        if (entry) {
          setThresholdAlertsByProject((prev) =>
            appendProjectThresholdAlert(prev, projectScopeID, entry),
          );
        }
        return;
      }

      if (
        msg.type === "metrics_update" &&
        msg.data &&
        msg.test_id &&
        msg.timestamp
      ) {
        const testId = msg.test_id;
        const previousSampleTimestamp =
          thresholdAlertSampleTimestampByTestRef.current[testId];
        thresholdAlertSampleTimestampByTestRef.current[testId] = msg.timestamp;
        if (projectScopeID && previousSampleTimestamp) {
          // Threshold alerts follow metrics_update on the same websocket. Use
          // the prior sample as the cutoff so a still-active alert has one
          // message cycle to refresh without flickering, while a recovered
          // breach resolves after one omitted sample.
          setThresholdAlertsByProject((prev) =>
            resolveProjectThresholdAlertsBefore(
              prev,
              projectScopeID,
              testId,
              previousSampleTimestamp,
            ),
          );
        }
        const point = mapExecutionMetricToHistoryPoint({
          ...msg.data,
          timestamp: String(msg.timestamp),
        });
        const protectedTestIDs = new Set(protectedMetricsTestIDsRef.current);
        protectedTestIDs.add(testId);
        metricsHistoryRef.current = appendBoundedMetricsHistory(
          metricsHistoryRef.current,
          testId,
          point,
          undefined,
          undefined,
          protectedTestIDs,
        );
        if (viewConsumesMetrics(viewRef.current, testId)) {
          setMetricsHistoryVersion((version) => version + 1);
        }
      }

      if (
        msg.type === "telemetry_diagnostic" &&
        msg.data &&
        msg.test_id &&
        msg.timestamp &&
        projectScopeID
      ) {
        if (msg.project_id && msg.project_id !== projectScopeID) return;
        const diagnostic = msg.data as unknown as TelemetryDiagnostic;
        if (diagnostic.summary && diagnostic.severity) {
          const testId = msg.test_id;
          const timestamp = msg.timestamp;
          setTelemetryDiagnosticsByProject((prev) =>
            appendProjectTelemetryDiagnostic(prev, projectScopeID, {
              test_id: testId,
              test_name: msg.test_name,
              timestamp,
              diagnostic,
            }),
          );
        }
      }

      if (msg.status && msg.test_id) {
        const testId = msg.test_id;
        if (
          projectScopeID &&
          isThresholdAlertTerminalStatus(msg.status)
        ) {
          delete thresholdAlertSampleTimestampByTestRef.current[testId];
          setThresholdAlertsByProject((prev) =>
            resolveProjectThresholdAlertsForTest(
              prev,
              projectScopeID,
              testId,
            ),
          );
        }
        setTestStatuses((prev) => ({ ...prev, [testId]: msg.status! }));
        setActiveTopbarRuns((prev) =>
          updateTopbarActiveRuns(prev, {
            id: testId,
            name: msg.test_name,
            status: msg.status,
            timestamp: msg.timestamp,
          }),
        );
        notifyTestStatus(msg.type, msg.test_name, testId);
      }
    },
    [notifyTestStatus],
  );
  const metricsHistory = metricsHistoryRef.current;

  const outerProjectContext = useProject();
  const {
    projects,
    projectsAuthorized = true,
    projectsLoading,
    projectsError,
    activeProject: selectedProject,
    setActiveProject: setOuterActiveProject,
		removeProject: removeOuterProject,
    createAndSelectProject: createOuterProject,
		updateProject: updateOuterProject,
		deleteProject: deleteOuterProject,
    refreshProjects,
  } = outerProjectContext;
  const applicationCreateScopeRef = useRef({
    projectId: selectedProject?.id,
    generation: 0,
  });
  if (applicationCreateScopeRef.current.projectId !== selectedProject?.id) {
    applicationCreateScopeRef.current = {
      projectId: selectedProject?.id,
      generation: applicationCreateScopeRef.current.generation + 1,
    };
  }
  const domainProjects = useMemo(() => {
    const domainID = activeDomain?.id || "default";
    return projects.filter(
      (project) => (project.domain_id || "default") === domainID,
    );
  }, [activeDomain?.id, projects]);
  const activeProject = projectForActiveDomain(activeDomain, selectedProject);
  const projectAuthorityVersion = useRef(0);
  useLayoutEffect(() => {
    projectAuthorityVersion.current += 1;
  }, [entraAccessKey]);
  const setActiveProject = useCallback<ProjectContextValue["setActiveProject"]>(
    (project) => {
      if (projectForActiveDomain(activeDomain, project)) {
        const projectChanged = selectedProject?.id !== project.id;
        setOuterActiveProject(project);
        if (projectChanged) {
          setView((current) =>
            scopeAppViewToWorkspace(
              resetProjectScopedAssetView(current, project.id),
              { projectId: project.id },
            ),
          );
        }
      }
    },
    [activeDomain, selectedProject?.id, setOuterActiveProject],
  );
  const createAndSelectProject = useCallback<
    ProjectContextValue["createAndSelectProject"]
  >(
    async (project) => {
      const authorityVersion = projectAuthorityVersion.current;
      const domainID = activeDomain?.id;
      const payload =
        typeof project === "string"
          ? { name: project, domain_id: domainID }
          : { ...project, domain_id: project.domain_id || domainID };
      const created = await createOuterProject(payload);
      if (authorityVersion !== projectAuthorityVersion.current) return created;
      setView((current) =>
        scopeAppViewToWorkspace(
          resetProjectScopedAssetView(current, created.id),
          { projectId: created.id },
        ),
      );
      return created;
    },
    [activeDomain?.id, createOuterProject],
  );
	const removeProject = useCallback<ProjectContextValue["removeProject"]>(
		(projectID) => {
			if (domainProjects.some((project) => project.id === projectID)) {
				removeOuterProject(projectID);
				if (selectedProject?.id === projectID) {
					setView((current) =>
						scopeAppViewToWorkspace(resetProjectScopedAssetView(current), {}),
					);
				}
			}
		},
		[domainProjects, removeOuterProject, selectedProject?.id],
	);
	const updateProject = useCallback<ProjectContextValue["updateProject"]>(
		(projectID, project) => {
			if (!domainProjects.some((candidate) => candidate.id === projectID))
				return Promise.reject(new Error("The project belongs to a different domain."));
			return updateOuterProject(projectID, project);
		},
		[domainProjects, updateOuterProject],
	);
	const deleteProject = useCallback<ProjectContextValue["deleteProject"]>(
		async (projectID) => {
			if (!domainProjects.some((candidate) => candidate.id === projectID))
				return Promise.reject(new Error("The project belongs to a different domain."));
			const authorityVersion = projectAuthorityVersion.current;
			const deleted = await deleteOuterProject(projectID);
			if (authorityVersion === projectAuthorityVersion.current && selectedProject?.id === projectID) {
				setView((current) =>
					scopeAppViewToWorkspace(resetProjectScopedAssetView(current), {}),
				);
			}
			return deleted;
		},
		[deleteOuterProject, domainProjects, selectedProject?.id],
	);
  const telemetryDiagnostics = telemetryDiagnosticsForProject(
    telemetryDiagnosticsByProject,
    activeProject?.id,
  );
  const thresholdAlerts = thresholdAlertsForProject(
    thresholdAlertsByProject,
    activeProject?.id,
  );
  const activeProjectIdForAlerts = activeProject?.id;
  const acknowledgeThresholdAlertByKey = useCallback(
    (key: string) => {
      if (!activeProjectIdForAlerts) return;
      setThresholdAlertsByProject((prev) =>
        acknowledgeProjectThresholdAlert(prev, activeProjectIdForAlerts, key),
      );
    },
    [activeProjectIdForAlerts],
  );
  const handleProjectWSMessage = useCallback(
    (message: WSMessage) => handleWSMessage(message, activeProject?.id),
    [activeProject?.id, handleWSMessage],
  );
  // A dropped socket may have missed a `domain_feature_policy_changed`
  // broadcast, so the policy is resynced when it comes back. The very first
  // open is skipped because mount already fetched, and rapid reconnects are
  // coalesced: consumers of this signal refetch whole pages, and one of them
  // abandons an in-progress importer when its probe fails, so a flaky link must
  // not turn into a request storm.
  const featurePolicyResyncRef = useRef<{
    opened: boolean;
    timer: ReturnType<typeof setTimeout> | null;
  }>({ opened: false, timer: null });
  const handleProjectWSOpen = useCallback(() => {
    const resync = featurePolicyResyncRef.current;
    if (!resync.opened) {
      resync.opened = true;
      return;
    }
    if (resync.timer) return;
    resync.timer = setTimeout(() => {
      resync.timer = null;
      setFeaturePolicySignal((n) => n + 1);
    }, 2000);
  }, []);
  useEffect(() => {
    const resync = featurePolicyResyncRef.current;
    return () => {
      if (resync.timer) clearTimeout(resync.timer);
    };
  }, []);
  const { connectionState } = useWebSocket({
    onMessage: handleProjectWSMessage,
    onOpen: handleProjectWSOpen,
    projectId: activeProject?.id,
    // Keep an unfiltered global socket alive before a project is selected so
    // connection health and global events remain observable.
    enabled: true,
  });
  const outerApplicationContext = useApplication();
  const applications = useMemo(
    () =>
      activeProject
        ? outerApplicationContext.applications.filter(
            (application) =>
              !application.project_id ||
              application.project_id === activeProject.id,
          )
        : [],
    [activeProject, outerApplicationContext.applications],
  );
  const applicationsLoading = activeProject
    ? outerApplicationContext.applicationsLoading
    : false;
  const applicationsError = activeProject
    ? outerApplicationContext.applicationsError
    : "";
  const activeApplication =
    activeProject &&
    outerApplicationContext.activeApplication &&
    (!outerApplicationContext.activeApplication.project_id ||
      outerApplicationContext.activeApplication.project_id === activeProject.id)
      ? outerApplicationContext.activeApplication
      : null;
  const releases = useMemo(
    () =>
      activeApplication
        ? outerApplicationContext.releases.filter(
            (release) =>
              !release.application_id ||
              release.application_id === activeApplication.id,
          )
        : [],
    [activeApplication, outerApplicationContext.releases],
  );
  const releasesLoading = activeApplication
    ? outerApplicationContext.releasesLoading
    : false;
  const releasesError = activeApplication
    ? outerApplicationContext.releasesError
    : "";
  const activeRelease =
    activeApplication &&
    outerApplicationContext.activeRelease &&
    (!outerApplicationContext.activeRelease.application_id ||
      outerApplicationContext.activeRelease.application_id ===
        activeApplication.id)
      ? outerApplicationContext.activeRelease
      : null;
  const currentWorkspaceScope = useMemo(
    () => ({
      ...(activeProject?.id ? { projectId: activeProject.id } : {}),
      ...(activeApplication?.id
        ? { applicationId: activeApplication.id }
        : {}),
      ...(activeRelease?.id ? { releaseId: activeRelease.id } : {}),
    }),
    [activeApplication?.id, activeProject?.id, activeRelease?.id],
  );
  const setActiveApplication = useCallback<
    ApplicationContextValue["setActiveApplication"]
  >(
    (application) => {
      if (
        activeProject &&
        (!application.project_id || application.project_id === activeProject.id)
      ) {
        const applicationChanged = activeApplication?.id !== application.id;
        outerApplicationContext.setActiveApplication(application);
        if (applicationChanged) {
          setView((current) =>
            scopeAppViewToWorkspace(
              resetProjectScopedAssetView(current, activeProject.id),
              { projectId: activeProject.id, applicationId: application.id },
            ),
          );
        }
      }
    },
    [activeApplication?.id, activeProject, outerApplicationContext],
  );
  const setActiveRelease = useCallback<
    ApplicationContextValue["setActiveRelease"]
  >(
    (release) => {
      if (
        activeApplication &&
        (!release.application_id ||
          release.application_id === activeApplication.id)
      ) {
        const releaseChanged = activeRelease?.id !== release.id;
        outerApplicationContext.setActiveRelease(release);
        if (releaseChanged) {
          setView((current) =>
            scopeAppViewToWorkspace(
              resetProjectScopedAssetView(current, activeProject?.id),
              {
                ...(activeProject?.id ? { projectId: activeProject.id } : {}),
                applicationId: activeApplication.id,
                releaseId: release.id,
              },
            ),
          );
        }
      }
    },
    [activeApplication, activeProject?.id, activeRelease?.id, outerApplicationContext],
  );
  const removeApplication = useCallback<
    ApplicationContextValue["removeApplication"]
  >(
    (applicationID) => {
      if (applications.some((application) => application.id === applicationID)) {
        outerApplicationContext.removeApplication(applicationID);
        if (activeApplication?.id === applicationID) {
          setView((current) =>
            scopeAppViewToWorkspace(
              resetProjectScopedAssetView(current, activeProject?.id),
              activeProject?.id ? { projectId: activeProject.id } : {},
            ),
          );
        }
      }
    },
    [activeApplication?.id, activeProject?.id, applications, outerApplicationContext],
  );
  const removeRelease = useCallback<ApplicationContextValue["removeRelease"]>(
    (releaseID) => {
      if (releases.some((release) => release.id === releaseID)) {
        outerApplicationContext.removeRelease(releaseID);
        if (activeRelease?.id === releaseID) {
          setView((current) =>
            scopeAppViewToWorkspace(
              resetProjectScopedAssetView(current, activeProject?.id),
              {
                ...(activeProject?.id ? { projectId: activeProject.id } : {}),
                ...(activeApplication?.id
                  ? { applicationId: activeApplication.id }
                  : {}),
              },
            ),
          );
        }
      }
    },
    [
      activeApplication?.id,
      activeProject?.id,
      activeRelease?.id,
      outerApplicationContext,
      releases,
    ],
  );
  const refreshApplications = useCallback<
    ApplicationContextValue["refreshApplications"]
  >(
    (options) =>
      activeProject
        ? outerApplicationContext.refreshApplications(options)
        : Promise.resolve(),
    [activeProject, outerApplicationContext],
  );
  const refreshReleases = useCallback<
    ApplicationContextValue["refreshReleases"]
  >(
    (applicationID, options) =>
      activeApplication &&
      (!applicationID || applicationID === activeApplication.id)
        ? outerApplicationContext.refreshReleases(applicationID, options)
        : Promise.resolve(),
    [activeApplication, outerApplicationContext],
  );
  const createAndSelectApplication = useCallback<
    ApplicationContextValue["createAndSelectApplication"]
  >(
    async (name, projectID) => {
      const invocationScope = { ...applicationCreateScopeRef.current };
      const target = resolveApplicationCreateTarget(
        projects,
        domainProjects,
        activeProject,
        projectID,
      );
      if (!target)
        throw new Error(
          projectID
            ? "The project selected for this application is no longer available. Choose another project."
            : "Select a project before creating an application.",
        );
      // Defensive: an explicitly pinned project outside the active domain.
      // Today every scope switch remounts the page and clears drafts before
      // this can be reached, but if a draft ever survives one, commit it to
      // its pinned project without pulling the workspace to a hidden scope.
      if (!target.inDomain)
        return outerApplicationContext.createAndSelectApplication(
          name,
          target.project.id,
        );
      // Create before touching workspace scope: a failed create must leave the
      // workspace where it was, and flipping the project first would put the
      // view and the active project out of step for a commit, unmounting the
      // page that initiated the create.
      const created = await outerApplicationContext.createAndSelectApplication(
        name,
        target.project.id,
      );
      if (!isCurrentApplicationCreateScope(invocationScope, applicationCreateScopeRef.current)) {
        return created;
      }
      if (target.project.id !== selectedProject?.id) {
        // The provider refused to select the created application because the
        // workspace still pointed at the previous project. Flip the scope in
        // the same commit as the view, and hand the provider the created row:
        // its storage cursor makes the post-flip refresh select it. Do not
        // park the applicationId in the route — it is not active until that
        // refresh lands, and a pending route scope blocks rendering.
        setOuterActiveProject(target.project);
        outerApplicationContext.setActiveApplication(created);
        setView((current) =>
          scopeAppViewToWorkspace(
            resetProjectScopedAssetView(current, target.project.id),
            { projectId: target.project.id },
          ),
        );
        return created;
      }
      setView((current) =>
        scopeAppViewToWorkspace(
          resetProjectScopedAssetView(current, target.project.id),
          { projectId: target.project.id, applicationId: created.id },
        ),
      );
      return created;
    },
    [
      activeProject,
      domainProjects,
      outerApplicationContext,
      projects,
      selectedProject?.id,
      setOuterActiveProject,
    ],
  );
  const createAndSelectRelease = useCallback<
    ApplicationContextValue["createAndSelectRelease"]
  >(
    async (name) => {
      if (!activeApplication) return null;
      const created = await outerApplicationContext.createAndSelectRelease(name);
      if (!created) return null;
      setView((current) =>
        scopeAppViewToWorkspace(
          resetProjectScopedAssetView(current, activeProject?.id),
          {
            ...(activeProject?.id ? { projectId: activeProject.id } : {}),
            applicationId: activeApplication.id,
            releaseId: created.id,
          },
        ),
      );
      return created;
    },
    [activeApplication, activeProject?.id, outerApplicationContext],
  );
  // During an unrelated grant refresh, keep the open editor scoped to its
  // verified project. The picker still waits for the new project catalog.
  const editorAuthority = view.page === "scripts" && view.scriptId
    ? scriptEditorAuthority(authStatus, activeProject)
    : undefined;
  const verifiedEditorAuthority = useRef<string>();
  useLayoutEffect(() => {
    if (projectsAuthorized || verifiedEditorAuthority.current !== editorAuthority) {
      verifiedEditorAuthority.current = projectsAuthorized ? editorAuthority : undefined;
    }
  }, [projectsAuthorized, editorAuthority]);
  const retainEditorProject = Boolean(editorAuthority && editorAuthority === verifiedEditorAuthority.current && !projectsError);
  const scopedProjectContextValue = useMemo<ProjectContextValue>(
    () => ({
      projects: projectsAuthorized ? domainProjects : NO_VISIBLE_PROJECTS,
      projectsLoading,
      projectsError,
      activeProject: projectsAuthorized || retainEditorProject ? activeProject : null,
      setActiveProject,
			removeProject,
      refreshProjects,
      createAndSelectProject,
			updateProject,
			deleteProject,
    }),
    [
      activeProject,
      createAndSelectProject,
			deleteProject,
      domainProjects,
      projectsError,
      projectsAuthorized,
      retainEditorProject,
      projectsLoading,
      refreshProjects,
			removeProject,
      setActiveProject,
			updateProject,
    ],
  );
  const scopedApplicationContextValue = useMemo<ApplicationContextValue>(
    () => ({
      applications,
      applicationsLoading,
      applicationsError,
      releases,
      releasesLoading,
      releasesError,
      activeApplication,
      activeRelease,
      setActiveApplication,
      setActiveRelease,
      removeApplication,
      removeRelease,
      refreshApplications,
      refreshReleases,
      createAndSelectApplication,
      createAndSelectRelease,
    }),
    [
      activeApplication,
      activeRelease,
      applications,
      applicationsError,
      applicationsLoading,
      createAndSelectApplication,
      createAndSelectRelease,
      removeApplication,
      removeRelease,
      refreshApplications,
      refreshReleases,
      releases,
      releasesError,
      releasesLoading,
      setActiveApplication,
      setActiveRelease,
    ],
  );
  const scopedTestListParams = useMemo(
    () =>
      activeProject?.id
        ? {
            project_id: activeProject.id,
            application_id: activeApplication?.id,
            release_id: activeRelease?.id,
            summary: true,
            active_only: true,
            limit: 100,
          }
        : null,
    [activeApplication?.id, activeProject?.id, activeRelease?.id],
  );
  const desktopTestListParams = useMemo(
    () =>
      desktopSurface
        ? {
            summary: true,
            active_only: true,
            limit: 100,
          }
        : null,
    [desktopSurface],
  );
  const { tests: scopedTestSnapshots } = useSharedTestList(
    scopedTestListParams,
    {
      loader: testApi.listTests,
      pollIntervalMs: 10000,
    },
  );
  const { tests: desktopTestSnapshots } = useSharedTestList(
    desktopTestListParams,
    {
      loader: testApi.listTests,
      pollIntervalMs: 10000,
      // The native sleep inhibitor is safety-critical while the window is in the
      // background: scheduled or remote runs in any project must still be seen.
      pollWhenHidden: true,
    },
  );
  protectedMetricsTestIDsRef.current = new Set([
    ...activeTopbarRuns.map((run) => run.id),
    ...scopedTestSnapshots
      .filter((test) =>
        PROTECTED_METRICS_STATUSES.has(
          (test.status || "").trim().toUpperCase(),
        ),
      )
      .map((test) => test.id),
  ]);
  useEffect(() => {
    if (!activeProject?.id) {
      setActiveTopbarRuns([]);
      return;
    }
    setActiveTopbarRuns(
      selectTopbarActiveRuns(scopedTestSnapshots, testStatusesRef.current),
    );
  }, [activeApplication?.id, activeProject?.id, scopedTestSnapshots]);
  const desktopActiveRunCount = useMemo(() => {
    if (!desktopSurface) return activeTopbarRuns.length;
    const globalSnapshotCount = selectTopbarActiveRuns(
      desktopTestSnapshots,
      testStatuses,
    ).length;
    return Math.max(globalSnapshotCount, activeTopbarRuns.length);
  }, [
    activeTopbarRuns.length,
    desktopSurface,
    desktopTestSnapshots,
    testStatuses,
  ]);
  const { repository: applicationRepository, categories: repositoryCategories } =
    repositoryCatalogForDomain(
      repositoryCatalogState,
      activeDomain?.id,
    );
  const effectiveAccessScope = [
    activeProject?.id || "",
    activeDomain?.id || "",
    applicationRepository?.id || "",
    authStatus?.mode || "",
    devViewMode,
  ].join("\u0000");
  const loadedEffectiveAccessScopeRef = useRef(loadedEffectiveAccessScope);
  loadedEffectiveAccessScopeRef.current = loadedEffectiveAccessScope;
  const currentScopeAccessLoaded =
    effectiveAccessLoaded && loadedEffectiveAccessScope === effectiveAccessScope;
  const settingsAuthorityPending = Boolean(
    accessAuthority && currentScopeAccessLoaded && (entraSessionUnverified || loadedEffectiveAccessAuthority !== accessAuthority),
  );
  const effectiveAccessChecking = !currentScopeAccessLoaded || (settingsAuthorityPending && !effectiveAccessError);
  const effectiveAccessReady = currentScopeAccessLoaded && !settingsAuthorityPending && !effectiveAccessError && !entraSessionUnverified;
  const visibleEffectiveAccessResources = accessAuthority && !effectiveAccessReady
    ? NO_EFFECTIVE_ACCESS_RESOURCES
    : effectiveAccessResources;
  const visibleProjects = projectsAuthorized ? projects : NO_VISIBLE_PROJECTS;
  const visibleActiveProject = projectsAuthorized ? activeProject : null;
  const canAccessOp = (op: string) =>
    !isDevUserPreview &&
    effectiveAccessReady &&
    hasEffectiveOp(effectiveAccessResources, op);
  const canManageServiceAccounts = canAccessOp("manage_service_accounts");
  const canManageUserLifecycle = canAccessOp("manage_users");
  const entraPrincipal = authStatus?.provider === "entra" ? authStatus.user : undefined;
  const canDelegateEntraBindings = !!entraPrincipal && [
    entraPrincipal.project_roles,
    entraPrincipal.domain_roles,
    entraPrincipal.application_repository_roles,
  ].some((roles) => Object.values(roles ?? {}).some((grants) => grants.includes("project_admin")));
  const canManageUserBindings =
    canManageUserLifecycle || canAccessOp("manage_user_bindings") || canDelegateEntraBindings;
  const canViewUserActivity = canAccessOp("view_user_activity");
  const canUseAccessWorkspace =
    canManageServiceAccounts || canManageUserBindings || canViewUserActivity;
  const canManageRepositoryProjects = !isDevUserPreview && effectiveAccessReady && hasEffectiveOp(visibleEffectiveAccessResources, "manage_repository_projects");
  const canManageRepositoryReleases = !isDevUserPreview && effectiveAccessReady && hasEffectiveOp(visibleEffectiveAccessResources, "manage_repository_releases");
  const canManageApplications =
    !isDevUserPreview && effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, "manage_applications");
  const canCreateReleases =
    !isDevUserPreview && effectiveAccessReady && (canManageApplications || canManageRepositoryReleases);
  const canManageRepository = !isDevUserPreview && effectiveAccessReady && hasEffectiveOp(visibleEffectiveAccessResources, "manage_application_repository");
  const canManageSystem = canAccessOp("manage_system");
  const canManageProjects =
    effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, "manage_projects");
  const canManageTests =
    effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, "manage_tests");
  const canManageDomains =
    effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, "manage_domains");
  const canViewAudit =
    effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, "view_audit");
  const canAccessSecurityPolicies =
    !isDevUserPreview &&
    effectiveAccessReady &&
    (canManageSystem || canManageDomains || canManageProjects);
  const canOpenAccessAuditSetting =
    !isDevUserPreview && effectiveAccessReady && canViewAudit;
  const canEnterAccessSurface =
    canUseAccessWorkspace || canAccessSecurityPolicies || canOpenAccessAuditSetting;
  const hasSettingsManagement = ["manage_system", "manage_domains", "manage_projects"].some(
    (operation) => hasEffectiveOp(effectiveAccessResources, operation),
  );
  const canOpenAdminSettingsPage = !isDevUserPreview && (effectiveAccessReady || settingsAuthorityPending) &&
    (hasSettingsManagement || (hasEffectiveOp(effectiveAccessResources, "view_audit") && hasEffectiveOp(effectiveAccessResources, "view_system")));
  const retainAccessSettings = settingsAuthorityPending && (hasSettingsManagement ||
    (view.page === "access" && view.setting === "audit" && hasEffectiveOp(effectiveAccessResources, "view_audit")));
  const currentViewHash =
    view.page === "access" ||
    view.page === "settings" ||
    view.page === "shared-assets" ||
    view.page === "monitoring" ||
    view.page === "fleet" ||
    view.page === "schedules"
      ? viewToLocationHash(view)
      : "";
  const accessPolicySummaryActive = canAccessSecurityPolicies && (
    (view.page === "access" && Boolean(view.setting))
    || (view.page === "settings" && typeof view.setting === "string" && settingsOwner(view.setting) === "access")
  );
  const [accessSummaryCounts, setAccessSummaryCounts] = useState<AccessNavigationCounts>({});
  const accessCountsGenerationRef = useRef(0);
  useEffect(() => {
    if (!accessPolicySummaryActive) {
      accessCountsGenerationRef.current += 1;
      return;
    }
    const generation = ++accessCountsGenerationRef.current;
    void import("./hooks/useAccessSummaryCounts")
      .then(({ fetchAccessSummaryCountUpdater }) =>
        fetchAccessSummaryCountUpdater(
          { listAuthUsers, listAuthServiceAccounts, getAccessReview },
          {
            canUseUsers: canManageUserBindings,
            canManageUserLifecycle,
            canManageServiceAccounts,
          },
        ),
      )
      .then((updater) => {
        if (accessCountsGenerationRef.current === generation) {
          setAccessSummaryCounts(updater);
        }
      })
      .catch(() => undefined);
    return () => {
      accessCountsGenerationRef.current += 1;
    };
  }, [
    accessPolicySummaryActive,
    accessReviewSignal,
    canManageServiceAccounts,
    canManageUserBindings,
    canManageUserLifecycle,
    getAccessReview,
    listAuthServiceAccounts,
    listAuthUsers,
  ]);
  const handleAccessCountsChange = useCallback((nextCounts: AccessNavigationCounts) => {
    accessCountsGenerationRef.current += 1;
    setAccessSummaryCounts(current => (
      current.users === nextCounts.users
      && current.accounts === nextCounts.accounts
      && current.reviewAttention === nextCounts.reviewAttention
    ) ? current : nextCounts);
  }, []);
  // What Shared assets lets this role change, by the API's own operations.
  const sharedAssetsPermissions = useMemo(() => {
    const allowed = (op: string) => effectiveAccessReady && hasEffectiveOp(effectiveAccessResources, op);
    return { manageDataPools: allowed("manage_data_pools"), manageScripts: allowed("manage_scripts"), manageProjects: allowed("manage_projects") };
  }, [effectiveAccessReady, effectiveAccessResources]);
  const selectProjectScopeForRoute = useCallback(
    (projectID: string) => {
      if (!projectsAuthorized) return false;
      const project = projects.find((candidate) => candidate.id === projectID);
      if (!project) return false;

      const projectDomainID = project.domain_id || "default";
      if (activeDomain?.id !== projectDomainID) {
        const projectDomain = domains.find(
          (candidate) => candidate.id === projectDomainID,
        );
        if (!projectDomain) return false;
        setActiveDomain(projectDomain);
      }
      setOuterActiveProject(project);
      return true;
    },
    [activeDomain?.id, domains, projects, projectsAuthorized, setActiveDomain, setOuterActiveProject],
  );
  const requestedRouteProjectID = projectIdForAppView(view);
  const requestedRouteApplicationID = view.applicationId;
  const requestedRouteReleaseID = view.releaseId;
  const routeTestID = testIdForAppView(view);
  const requestedRouteProject = requestedRouteProjectID
    ? projects.find((project) => project.id === requestedRouteProjectID)
    : undefined;
  const requestedRouteDomainID = requestedRouteProject
    ? requestedRouteProject.domain_id || "default"
    : undefined;
  const routeProjectScopePending = Boolean(
    requestedRouteProjectID && activeProject?.id !== requestedRouteProjectID,
  );
  const routeProjectUnlisted = Boolean(
    requestedRouteProjectID &&
      projectsAuthorized &&
      !projectsLoading &&
      !requestedRouteProject,
  );
  const routeProjectDomainUnlisted = Boolean(
    requestedRouteProject &&
      requestedRouteDomainID &&
      domainsLoaded &&
      !domains.some((domain) => domain.id === requestedRouteDomainID),
  );
  // A link can name a project, or a domain, created after this app loaded its
  // lists, so they are fetched again once (see the effect after
  // refreshDomains) before the link's project is called missing.
  const [routeScopeRecheck, setRouteScopeRecheck] = useState<{ projectId: string; done: boolean } | null>(null);
  const routeScopeRechecked = Boolean(
    requestedRouteProjectID &&
      routeScopeRecheck?.projectId === requestedRouteProjectID &&
      routeScopeRecheck.done,
  );
  const routeProjectMissing = routeProjectUnlisted && routeScopeRechecked;
  const routeProjectDomainMissing = routeProjectDomainUnlisted && routeScopeRechecked;
  const routeProjectScopeMissing =
    routeProjectMissing || routeProjectDomainMissing;
  const routeWorkspaceHierarchyError = requestedRouteApplicationID && !requestedRouteProjectID
    ? "Application workspace scope requires a project scope."
    : requestedRouteReleaseID && !requestedRouteApplicationID
      ? "Release workspace scope requires an application scope."
      : "";
  const genericRouteWorkspaceKey =
    !routeTestID && requestedRouteProjectID && requestedRouteApplicationID
      ? `${requestedRouteProjectID}\u0000${requestedRouteApplicationID}\u0000${requestedRouteReleaseID || ""}`
      : "";
  const [genericRouteWorkspaceResolution, setGenericRouteWorkspaceResolution] =
    useState<{
      key: string;
      status: "reconciling" | "resolved" | "error";
      applicationsRefreshRequested?: boolean;
      releasesRefreshRequested?: boolean;
      message?: string;
    } | null>(null);

  useEffect(() => {
    setGenericRouteWorkspaceResolution(
      genericRouteWorkspaceKey
        ? { key: genericRouteWorkspaceKey, status: "reconciling" }
        : null,
    );
  }, [genericRouteWorkspaceKey]);

  useEffect(() => {
    const resolution = genericRouteWorkspaceResolution;
    if (
      !resolution ||
      resolution.key !== genericRouteWorkspaceKey ||
      resolution.status !== "reconciling" ||
      !requestedRouteProjectID ||
      !requestedRouteApplicationID ||
      activeProject?.id !== requestedRouteProjectID
    ) {
      return;
    }

    const targetApplication = applications.find(
      (application) => application.id === requestedRouteApplicationID,
    );
    if (!targetApplication) {
      if (applicationsLoading) return;
      if (!resolution.applicationsRefreshRequested) {
        setGenericRouteWorkspaceResolution({
          ...resolution,
          applicationsRefreshRequested: true,
        });
        void outerApplicationContext.refreshApplications().catch(() => undefined);
        return;
      }
      setGenericRouteWorkspaceResolution({
        ...resolution,
        status: "error",
        message:
          applicationsError ||
          `Application ${requestedRouteApplicationID} is unavailable in project ${requestedRouteProjectID}.`,
      });
      return;
    }

    if (activeApplication?.id !== targetApplication.id) {
      outerApplicationContext.setActiveApplication(targetApplication);
      setGenericRouteWorkspaceResolution({
        ...resolution,
        releasesRefreshRequested: Boolean(requestedRouteReleaseID),
      });
      if (requestedRouteReleaseID) {
        void outerApplicationContext
          .refreshReleases(targetApplication.id)
          .catch(() => undefined);
      }
      return;
    }

    if (!requestedRouteReleaseID) {
      setGenericRouteWorkspaceResolution({ ...resolution, status: "resolved" });
      return;
    }

    const targetRelease = releases.find(
      (release) => release.id === requestedRouteReleaseID,
    );
    if (!targetRelease) {
      if (releasesLoading) return;
      if (!resolution.releasesRefreshRequested) {
        setGenericRouteWorkspaceResolution({
          ...resolution,
          releasesRefreshRequested: true,
        });
        void outerApplicationContext
          .refreshReleases(targetApplication.id)
          .catch(() => undefined);
        return;
      }
      setGenericRouteWorkspaceResolution({
        ...resolution,
        status: "error",
        message:
          releasesError ||
          `Release ${requestedRouteReleaseID} is unavailable in application ${targetApplication.name}.`,
      });
      return;
    }

    if (activeRelease?.id !== targetRelease.id) {
      outerApplicationContext.setActiveRelease(targetRelease);
    }
    setGenericRouteWorkspaceResolution({ ...resolution, status: "resolved" });
  }, [
    activeApplication?.id,
    activeProject?.id,
    activeRelease?.id,
    applications,
    applicationsError,
    applicationsLoading,
    genericRouteWorkspaceKey,
    genericRouteWorkspaceResolution,
    outerApplicationContext,
    releases,
    releasesError,
    releasesLoading,
    requestedRouteApplicationID,
    requestedRouteProjectID,
    requestedRouteReleaseID,
    setActiveApplication,
    setActiveRelease,
  ]);

  // Route canonicalization writes ids that are already active, so a scope the
  // workspace already satisfies has nothing to reconcile. Without this
  // shortcut, the commits between the key changing and the reconciliation
  // effect resolving block the route and unmount the current page — losing
  // per-page state (for example the open Settings section) on every
  // canonicalized scope write.
  const genericRouteWorkspaceSettled = Boolean(
    requestedRouteProjectID &&
      activeProject?.id === requestedRouteProjectID &&
      (!requestedRouteApplicationID ||
        activeApplication?.id === requestedRouteApplicationID) &&
      (!requestedRouteReleaseID ||
        activeRelease?.id === requestedRouteReleaseID),
  );
  const genericRouteWorkspacePending = Boolean(
    genericRouteWorkspaceKey &&
      !genericRouteWorkspaceSettled &&
      (genericRouteWorkspaceResolution?.key !== genericRouteWorkspaceKey ||
        genericRouteWorkspaceResolution.status === "reconciling"),
  );
  // An error verdict is stale once the workspace already satisfies the route
  // (for example a failed list refresh after a create whose application is
  // nonetheless active): blocking the page then would report "unavailable"
  // about a coherent workspace with no retry affordance.
  const genericRouteWorkspaceError =
    !genericRouteWorkspaceSettled &&
    genericRouteWorkspaceResolution?.key === genericRouteWorkspaceKey &&
    genericRouteWorkspaceResolution.status === "error"
      ? genericRouteWorkspaceResolution.message || "Workspace scope is unavailable."
      : "";

  const unscopedRouteAsset = unscopedProjectAssetForAppView(view);
  const unscopedRouteAssetKind = unscopedRouteAsset?.kind;
  const unscopedRouteAssetID = unscopedRouteAsset?.id;
  const unscopedRouteAssetKey = unscopedRouteAsset
    ? `${unscopedRouteAsset.kind}:${unscopedRouteAsset.id}`
    : "";
  const [unscopedRouteScopeResolution, setUnscopedRouteScopeResolution] =
    useState<{
      key: string;
      status: "resolving" | "error";
      message?: string;
    } | null>(null);

  const verifiedInPageScopedAssetKeyRef = useRef("");
  const draftProjectIdsKey = useMemo(
    () => (projectsLoading ? "" : projects.map((project) => project.id).join("\u0000")),
    [projects, projectsLoading],
  );
  const unscopedDraftProjectIds = useMemo(
    () =>
      unscopedRouteAssetKind === "scenario-draft" && draftProjectIdsKey
        ? draftProjectIdsKey.split("\u0000")
        : [],
    [draftProjectIdsKey, unscopedRouteAssetKind],
  );
  const unscopedDraftProjectsLoading =
    unscopedRouteAssetKind === "scenario-draft" ? projectsLoading : false;

  useEffect(() => {
    if (!unscopedRouteAssetKind || !unscopedRouteAssetID) {
      setUnscopedRouteScopeResolution(null);
      return;
    }
    if (unscopedDraftProjectsLoading) {
      return;
    }

    const key = `${unscopedRouteAssetKind}:${unscopedRouteAssetID}`;
    let cancelled = false;
    const abortController = new AbortController();
    setUnscopedRouteScopeResolution({ key, status: "resolving" });

    const ownerRequest =
      unscopedRouteAssetKind === "script"
        ? scriptApi.getScript(unscopedRouteAssetID)
        : unscopedRouteAssetKind === "scenario"
          ? scriptApi.getScenario(unscopedRouteAssetID)
          : unscopedRouteAssetKind === "scenario-draft"
            ? resolveScenarioDraftOwner(
                projectApi.getScenarioDraft,
                unscopedRouteAssetID,
                unscopedDraftProjectIds,
                { signal: abortController.signal },
              )
            : testApi.getTest(unscopedRouteAssetID);

    void ownerRequest
      .then((asset) => {
        if (cancelled) return;
        const ownerProjectID = asset.project_id?.trim();
        if (!ownerProjectID) {
          throw new Error("the server response did not identify an owning project");
        }
        setView((current) => {
          const currentAsset = unscopedProjectAssetForAppView(current);
          if (
            !currentAsset ||
            `${currentAsset.kind}:${currentAsset.id}` !== key
          ) {
            return current;
          }
          const scopedView = scopeAppViewToProject(current, ownerProjectID);
          if (typeof window !== "undefined") {
            window.history.replaceState(
              window.history.state,
              "",
              viewToLocationHash(scopedView),
            );
          }
          return scopedView;
        });
      })
      .catch((error: unknown) => {
        if (cancelled || abortController.signal.aborted) return;
        const detail =
          error instanceof Error && error.message
            ? ` ${error.message}`
            : "";
        setUnscopedRouteScopeResolution({
          key,
          status: "error",
          message: `This older link does not include project scope, and the owning project could not be resolved.${detail}`,
        });
      });

    return () => {
      cancelled = true;
      abortController.abort();
    };
  }, [
    projectApi,
    scriptApi,
    testApi,
    unscopedDraftProjectIds,
    unscopedDraftProjectsLoading,
    unscopedRouteAssetID,
    unscopedRouteAssetKind,
  ]);

  const unscopedRouteScopeError =
    unscopedRouteScopeResolution?.key === unscopedRouteAssetKey &&
    unscopedRouteScopeResolution.status === "error"
      ? unscopedRouteScopeResolution.message || "Project scope is unavailable."
      : "";
  const scopedRouteAssetCandidate = requestedRouteProjectID
    ? projectAssetForAppView(view)
    : null;
  // Runs also reconcile application/release identity below. Scripts and
  // scenarios still need an owner lookup: a stale projectId must never cause
  // their pages to mount against another project's catalog.
  const scopedRouteAsset =
    scopedRouteAssetCandidate?.kind === "test"
      ? null
      : scopedRouteAssetCandidate;
  const scopedRouteAssetKind = scopedRouteAsset?.kind;
  const scopedRouteAssetID = scopedRouteAsset?.id;
  const scopedRouteAssetKey =
    scopedRouteAsset && requestedRouteProjectID
      ? `${scopedRouteAsset.kind}:${scopedRouteAsset.id}:${requestedRouteProjectID}`
      : "";
  // A grant refresh can add unrelated projects. Only scenario drafts search
  // across projects. Rechecking an open script would unmount its dirty editor.
  const scopedDraftIdsKey = scopedRouteAssetKind === "scenario-draft" ? draftProjectIdsKey : "";
  const scopedDraftProjectIds = useMemo(
    () =>
      scopedDraftIdsKey ? scopedDraftIdsKey.split("\u0000") : [],
    [scopedDraftIdsKey],
  );
  const scopedDraftProjectsLoading =
    scopedRouteAssetKind === "scenario-draft" ? projectsLoading : false;
  const [scopedRouteScopeResolution, setScopedRouteScopeResolution] =
    useState<{
      key: string;
      status: "resolving" | "resolved" | "error";
      message?: string;
    } | null>(null);

  useEffect(() => {
    if (
      !scopedRouteAssetKind ||
      !scopedRouteAssetID ||
      !requestedRouteProjectID
    ) {
      verifiedInPageScopedAssetKeyRef.current = "";
      setScopedRouteScopeResolution(null);
      return;
    }

    const key = `${scopedRouteAssetKind}:${scopedRouteAssetID}:${requestedRouteProjectID}`;
    if (verifiedInPageScopedAssetKeyRef.current === key) {
      setScopedRouteScopeResolution({ key, status: "resolved" });
      return;
    }
    if (scopedDraftProjectsLoading) {
      setScopedRouteScopeResolution({ key, status: "resolving" });
      return;
    }
    verifiedInPageScopedAssetKeyRef.current = "";
    let cancelled = false;
    const abortController = new AbortController();
    setScopedRouteScopeResolution({ key, status: "resolving" });
    const ownerRequest =
      scopedRouteAssetKind === "script"
        ? scriptApi.getScript(scopedRouteAssetID)
        : scopedRouteAssetKind === "scenario-draft"
          ? resolveScenarioDraftOwner(
              projectApi.getScenarioDraft,
              scopedRouteAssetID,
              [requestedRouteProjectID, ...scopedDraftProjectIds],
              { signal: abortController.signal },
            )
          : scriptApi.getScenario(scopedRouteAssetID);

    void ownerRequest
      .then((asset) => {
        if (cancelled) return;
        const ownerProjectID = asset.project_id?.trim();
        if (!ownerProjectID) {
          throw new Error("the server response did not identify an owning project");
        }
        if (ownerProjectID !== requestedRouteProjectID) {
          setView((current) => {
            const currentAsset = projectAssetForAppView(current);
            if (
              projectIdForAppView(current) !== requestedRouteProjectID ||
              !currentAsset ||
              `${currentAsset.kind}:${currentAsset.id}` !==
                `${scopedRouteAssetKind}:${scopedRouteAssetID}`
            ) {
              return current;
            }
            const corrected = scopeAppViewToProject(current, ownerProjectID);
            if (typeof window !== "undefined") {
              window.history.replaceState(
                window.history.state,
                "",
                viewToLocationHash(corrected),
              );
            }
            return corrected;
          });
          return;
        }
        setScopedRouteScopeResolution({ key, status: "resolved" });
      })
      .catch((cause: unknown) => {
        if (cancelled || abortController.signal.aborted) return;
        const detail =
          cause instanceof Error && cause.message ? ` ${cause.message}` : "";
        const assetLabel =
          scopedRouteAssetKind === "scenario-draft"
            ? "scenario draft"
            : scopedRouteAssetKind;
        setScopedRouteScopeResolution({
          key,
          status: "error",
          message: `The ${assetLabel} workspace could not be resolved.${detail}`,
        });
      });

    return () => {
      cancelled = true;
      abortController.abort();
    };
  }, [
    projectApi,
    requestedRouteProjectID,
    scopedDraftProjectIds,
    scopedDraftProjectsLoading,
    scopedRouteAssetID,
    scopedRouteAssetKind,
    scriptApi,
  ]);

  const scopedRouteScopePending = Boolean(
    scopedRouteAssetKey &&
      (scopedRouteScopeResolution?.key !== scopedRouteAssetKey ||
        scopedRouteScopeResolution.status === "resolving"),
  );
  const scopedRouteScopeError =
    scopedRouteScopeResolution?.key === scopedRouteAssetKey &&
    scopedRouteScopeResolution.status === "error"
      ? scopedRouteScopeResolution.message || "Project scope is unavailable."
      : "";
  const routeTestScopeKey =
    routeTestID && requestedRouteProjectID
      ? `${routeTestID}\u0000${requestedRouteProjectID}\u0000${requestedRouteApplicationID || ""}\u0000${requestedRouteReleaseID || ""}`
      : "";
  const [routeTestScopeResolution, setRouteTestScopeResolution] = useState<{
    key: string;
    status: "resolving" | "reconciling" | "resolved" | "error";
    test?: import("./types").TestSummary;
    applicationsRefreshRequested?: boolean;
    releasesRefreshRequested?: boolean;
    message?: string;
  } | null>(null);
  // Bumped by "Retry" after a failed run lookup (an outage must not dead-end).
  const [routeTestScopeAttempt, setRouteTestScopeAttempt] = useState(0);

  useEffect(() => {
    if (!routeTestID || !requestedRouteProjectID || unscopedRouteAsset) {
      setRouteTestScopeResolution(null);
      return;
    }
    const key = `${routeTestID}\u0000${requestedRouteProjectID}\u0000${requestedRouteApplicationID || ""}\u0000${requestedRouteReleaseID || ""}`;
    let cancelled = false;
    setRouteTestScopeResolution({ key, status: "resolving" });
    void testApi
      .getTest(routeTestID)
      .then((test) => {
        if (cancelled) return;
        const ownerProjectID = test.project_id?.trim();
        if (!ownerProjectID) {
          throw new Error("the run response did not identify an owning project");
        }
        if (!test.application_id?.trim() || !test.release_id?.trim()) {
          throw new Error(
            "the run response did not identify its application and release",
          );
        }
        const ownerScope = {
          projectId: ownerProjectID,
          applicationId: test.application_id,
          releaseId: test.release_id,
        };
        if (
          ownerProjectID !== requestedRouteProjectID ||
          requestedRouteApplicationID !== test.application_id ||
          requestedRouteReleaseID !== test.release_id
        ) {
          setView((current) => {
            if (
              testIdForAppView(current) !== routeTestID ||
              current.projectId !== requestedRouteProjectID ||
              current.applicationId !== requestedRouteApplicationID ||
              current.releaseId !== requestedRouteReleaseID
            ) {
              return current;
            }
            const corrected = scopeAppViewToWorkspace(current, ownerScope);
            if (typeof window !== "undefined") {
              window.history.replaceState(
                window.history.state,
                "",
                viewToLocationHash(corrected),
              );
            }
            return corrected;
          });
          return;
        }
        setRouteTestScopeResolution({ key, status: "reconciling", test });
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        const detail =
          cause instanceof Error && cause.message ? ` ${cause.message}` : "";
        setRouteTestScopeResolution({
          key,
          status: "error",
          message: `The run workspace could not be resolved.${detail}`,
        });
      });
    return () => {
      cancelled = true;
    };
  }, [
    requestedRouteApplicationID,
    requestedRouteProjectID,
    requestedRouteReleaseID,
    routeTestID,
    routeTestScopeAttempt,
    testApi,
    unscopedRouteAsset,
  ]);

  useEffect(() => {
    const resolution = routeTestScopeResolution;
    if (
      !resolution ||
      resolution.key !== routeTestScopeKey ||
      resolution.status !== "reconciling" ||
      !resolution.test ||
      activeProject?.id !== resolution.test.project_id
    )
      return;

    // A run filed under the bare legacy bucket outside the default project
    // (before runs took their project's own) opens in that project's legacy
    // application and release.
    const runApplicationID = resolution.test.application_id;
    const targetApplication =
      applications.find((application) => application.id === runApplicationID) ||
      (isLegacyApplicationId(runApplicationID)
        ? applications.find((application) => isLegacyApplicationId(application.id))
        : undefined);
    if (!targetApplication) {
      if (applicationsLoading) return;
      if (!resolution.applicationsRefreshRequested) {
        setRouteTestScopeResolution((current) =>
          current?.key === resolution.key
            ? { ...current, applicationsRefreshRequested: true }
            : current,
        );
        void outerApplicationContext.refreshApplications().catch(() => undefined);
        return;
      }
      setRouteTestScopeResolution({
        ...resolution,
        status: "error",
        message:
          applicationsError ||
          `Application ${resolution.test.application_id} for this run is unavailable in project ${resolution.test.project_id}.`,
      });
      return;
    }

    if (activeApplication?.id !== targetApplication.id) {
      outerApplicationContext.setActiveApplication(targetApplication);
      setRouteTestScopeResolution((current) =>
        current?.key === resolution.key
          ? { ...current, releasesRefreshRequested: true }
          : current,
      );
      void outerApplicationContext
        .refreshReleases(targetApplication.id)
        .catch(() => undefined);
      return;
    }

    const runReleaseID = resolution.test.release_id;
    const targetRelease =
      releases.find((release) => release.id === runReleaseID) ||
      (isLegacyReleaseId(runReleaseID)
        ? releases.find(
            (release) =>
              isLegacyReleaseId(release.id) &&
              release.application_id === targetApplication.id,
          )
        : undefined);
    if (!targetRelease) {
      if (releasesLoading) return;
      if (!resolution.releasesRefreshRequested) {
        setRouteTestScopeResolution((current) =>
          current?.key === resolution.key
            ? { ...current, releasesRefreshRequested: true }
            : current,
        );
        void outerApplicationContext
          .refreshReleases(targetApplication.id)
          .catch(() => undefined);
        return;
      }
      setRouteTestScopeResolution({
        ...resolution,
        status: "error",
        message:
          releasesError ||
          `Release ${resolution.test.release_id} for this run is unavailable in application ${targetApplication.name}.`,
      });
      return;
    }

    if (activeRelease?.id !== targetRelease.id) {
      outerApplicationContext.setActiveRelease(targetRelease);
    }
    setRouteTestScopeResolution({ ...resolution, status: "resolved" });
  }, [
    activeApplication?.id,
    activeProject?.id,
    activeRelease?.id,
    applications,
    applicationsError,
    applicationsLoading,
    outerApplicationContext,
    releases,
    releasesError,
    releasesLoading,
    routeTestScopeKey,
    routeTestScopeResolution,
    setActiveApplication,
    setActiveRelease,
  ]);

  const routeTestScopePending = Boolean(
    routeTestScopeKey &&
      (routeTestScopeResolution?.key !== routeTestScopeKey ||
        routeTestScopeResolution.status === "resolving" ||
        routeTestScopeResolution.status === "reconciling"),
  );
  const routeTestScopeError =
    routeTestScopeResolution?.key === routeTestScopeKey &&
    routeTestScopeResolution.status === "error"
      ? routeTestScopeResolution.message || "The run workspace is unavailable."
      : "";
  const routeProjectScopeError = projectsError && requestedRouteProjectID
    ? projectsError
    : routeProjectMissing
    ? `The project in this link (ID ${requestedRouteProjectID}) is not available to you or no longer exists. Choose a project to continue.`
    : routeProjectDomainMissing
      ? `The domain that owns the project in this link (domain ID ${requestedRouteDomainID}, project ID ${requestedRouteProjectID}) is not available to you. Choose a project to continue.`
      : "";
  const routeAssetOwnerScopeError =
    unscopedRouteScopeError || scopedRouteScopeError;
  const recoverableRouteAsset = unscopedRouteAsset || scopedRouteAsset;
  const routeAssetScopeError =
    routeWorkspaceHierarchyError ||
    routeAssetOwnerScopeError ||
    routeProjectScopeError ||
    genericRouteWorkspaceError ||
    routeTestScopeError;
  const routeAssetScopeBlocked = Boolean(
    routeWorkspaceHierarchyError ||
      unscopedRouteAsset ||
      scopedRouteScopePending ||
      scopedRouteScopeError ||
      routeProjectScopePending ||
      routeProjectScopeMissing ||
      genericRouteWorkspacePending ||
      genericRouteWorkspaceError ||
      routeTestScopePending ||
      routeTestScopeError,
  );

  useEffect(() => {
    if (!requestedRouteProjectID || activeProject?.id === requestedRouteProjectID)
      return;
    selectProjectScopeForRoute(requestedRouteProjectID);
  }, [activeProject?.id, requestedRouteProjectID, selectProjectScopeForRoute]);

  useEffect(() => {
    // A project-scoped generic route may initially omit child scope while the
    // provider loads it (for example immediately after a project selection).
    // Canonicalize only after the route's requested parents are active; never
    // fill a deep link from the previous workspace's transient context.
    if (
      !requestedRouteProjectID ||
      routeTestID ||
      routeWorkspaceHierarchyError ||
      routeProjectScopeMissing ||
      genericRouteWorkspacePending ||
      genericRouteWorkspaceError ||
      activeProject?.id !== requestedRouteProjectID ||
      (requestedRouteApplicationID &&
        activeApplication?.id !== requestedRouteApplicationID) ||
      (requestedRouteReleaseID && activeRelease?.id !== requestedRouteReleaseID)
    ) {
      return;
    }

    const nextScope = {
      projectId: requestedRouteProjectID,
      ...(requestedRouteApplicationID
        ? { applicationId: requestedRouteApplicationID }
        : activeApplication?.id
          ? { applicationId: activeApplication.id }
          : {}),
      ...(requestedRouteReleaseID
        ? { releaseId: requestedRouteReleaseID }
        : activeRelease?.id &&
            (requestedRouteApplicationID || activeApplication?.id) ===
              activeApplication?.id
          ? { releaseId: activeRelease.id }
          : {}),
    };
    const currentScope = workspaceScopeForAppView(view);
    if (
      currentScope.projectId === nextScope.projectId &&
      currentScope.applicationId === nextScope.applicationId &&
      currentScope.releaseId === nextScope.releaseId
    ) {
      return;
    }

    const currentHash = viewToLocationHash(view);
    setView((current) => {
      if (viewToLocationHash(current) !== currentHash) return current;
      replaceRouteOnNextViewSync.current = true;
      return scopeAppViewToWorkspace(current, nextScope);
    });
  }, [
    activeApplication?.id,
    activeProject?.id,
    activeRelease?.id,
    genericRouteWorkspaceError,
    genericRouteWorkspacePending,
    requestedRouteApplicationID,
    requestedRouteProjectID,
    requestedRouteReleaseID,
    routeProjectScopeMissing,
    routeTestID,
    routeWorkspaceHierarchyError,
    view,
  ]);

  const setGuardedView = useCallback(
    (
      next: AppView | ((current: AppView) => AppView),
      afterCommit?: () => void,
      options?: { preserveUnscopedWorkspace?: boolean; retainedGuardIds?: readonly string[]; replace?: boolean },
    ) => {
      const commitNavigation = () => {
        const prepareView = (candidate: AppView) =>
          options?.preserveUnscopedWorkspace
            ? candidate
            : mergeAppViewWithWorkspace(candidate, currentWorkspaceScope);
        if (typeof next !== "function") {
          const nextProjectID = projectIdForAppView(prepareView(next));
          if (nextProjectID) selectProjectScopeForRoute(nextProjectID);
        }
        if (!options?.replace) {
          replaceRouteTargetHash.current = null;
        }
        setView((current) => {
          const candidate = typeof next === "function" ? next(current) : next;
          const resolved = prepareView(candidate);
          const normalized = normalizeReportViewForFeatureFlag(resolved, runReportEnabled);
          if (options?.replace) {
            replaceRouteTargetHash.current = viewToLocationHash(normalized);
          }
          return normalized;
        });
      };
      commitGuardedNavigation(runGuarded, commitNavigation, afterCommit, options?.retainedGuardIds);
    },
    [currentWorkspaceScope, runGuarded, runReportEnabled, selectProjectScopeForRoute],
  );

  const viewReturnTo = "returnTo" in view ? view.returnTo : undefined;
  const settingsRouteActive = view.page === "settings" || ((view.page === "access" || view.page === "repository") && Boolean(view.setting));

  const handleSettingsDestinationChange = (
    setting: string,
    control?: string,
    options?: { preserveDraft?: boolean; replace?: boolean; resourceId?: string | null },
  ) => {
    const section = sharedAssetsSectionForSetting(setting);
    if (section) {
      const kind = sharedAssetsKindForSetting(setting);
      const currentReturnTo = currentViewHash || viewReturnTo;
      setGuardedView({ page: "shared-assets", section, ...(kind ? { kind } : {}), ...(currentReturnTo ? { returnTo: currentReturnTo } : {}) });
      return;
    }
    if (setting === "audit" && canViewUserActivity) {
      setGuardedView(
        { page: "access", accessView: "events" },
        undefined,
        options?.replace ? { replace: true } : undefined,
      );
      return;
    }
    const targetOwner = settingsOwner(setting) as "settings" | "access";
    const preservedReturnTo = sanitizeReturnToOrigin(viewReturnTo, targetOwner) || undefined;
    const nextReturnTo =
      (view.page === "settings" || view.page === "access") && targetOwner !== view.page
        ? (preservedReturnTo ?? currentViewHash)
        : preservedReturnTo;
    setGuardedView(
      {
        page: targetOwner,
        setting,
        ...(options?.resourceId ? { resourceId: options.resourceId } : {}),
        ...(nextReturnTo ? { returnTo: nextReturnTo } : {}),
      },
      () => setSettingsFocusRequest(control ? { destination: setting, control } : null),
      options?.preserveDraft && settingsRouteActive
        ? { retainedGuardIds: ["system-settings"], replace: options.replace }
        : options?.replace
          ? { replace: true }
          : undefined,
    );
  };

  const handleSidebarDomainChange = useCallback(
    (domain: import("./types").Domain) => {
      if (!canUseDomainAuthority()) return;
      // Settings also routes domain mutations (rename/save) through this
      // handler. A same-id call is a metadata refresh, not a switch: take the
      // new object without guards, project moves, or a view rewrite — the
      // full switch path would pop a spurious unsaved-changes prompt (the
      // dirty ref has not flushed yet) and remount the page, losing the
      // save/create outcome messages.
      if (domain.id === activeDomain?.id) {
        setActiveDomain(domain);
        return;
      }
      if (!projectsAuthorized) return;
      const authorityVersion = projectAuthorityVersion.current;
      runGuarded(() => {
        if (!canUseDomainAuthority() || authorityVersion !== projectAuthorityVersion.current) return;
        const targetProject = projects.find(
          (project) => (project.domain_id || "default") === domain.id,
        );
        setActiveDomain(domain);
        // Move the workspace project in the same commit as the domain and the
        // view. Leaving it to the auto-select effect puts view.projectId ahead
        // of the active project for one commit, which blocks the route scope
        // and unmounts the current page mid-switch.
        if (targetProject) setOuterActiveProject(targetProject);
        replaceRouteTargetHash.current = null;
        setView((current) =>
          scopeAppViewToWorkspace(
            resetProjectScopedAssetView(current, targetProject?.id),
            targetProject?.id ? { projectId: targetProject.id } : {},
          ),
        );
      });
    },
    [activeDomain?.id, canUseDomainAuthority, projects, projectsAuthorized, runGuarded, setActiveDomain, setOuterActiveProject],
  );
  const handleSidebarProjectChange = useCallback(
    (project: import("./types").Project) => {
      const authorityVersion = projectAuthorityVersion.current;
      runGuarded(() => {
        if (authorityVersion !== projectAuthorityVersion.current) return;
        if (!selectProjectScopeForRoute(project.id)) return;
        replaceRouteTargetHash.current = null;
        setView((current) =>
          scopeAppViewToWorkspace(
            resetProjectScopedAssetView(current, project.id),
            { projectId: project.id },
          ),
        );
      });
    },
    [runGuarded, selectProjectScopeForRoute],
  );
  const handleSidebarApplicationChange = useCallback(
    (application: import("./types").Application) => {
      runGuarded(() => {
        setActiveApplication(application);
        replaceRouteTargetHash.current = null;
        setView((current) =>
          scopeAppViewToWorkspace(
            resetProjectScopedAssetView(current, activeProject?.id),
            {
              ...(activeProject?.id ? { projectId: activeProject.id } : {}),
              applicationId: application.id,
            },
          ),
        );
      });
    },
    [activeProject?.id, runGuarded, setActiveApplication],
  );
  const handleSidebarReleaseChange = useCallback(
    (release: import("./types").Release) => {
      runGuarded(() => {
        setActiveRelease(release);
        replaceRouteTargetHash.current = null;
        setView((current) =>
          scopeAppViewToWorkspace(
            resetProjectScopedAssetView(current, activeProject?.id),
            {
              ...(activeProject?.id ? { projectId: activeProject.id } : {}),
              ...(activeApplication?.id
                ? { applicationId: activeApplication.id }
                : {}),
              releaseId: release.id,
            },
          ),
        );
      });
    },
    [activeApplication?.id, activeProject?.id, runGuarded, setActiveRelease],
  );

  const openRecentView = useCallback(
    (kind: "test" | "script", id: string, next: AppView) => {
      setGuardedView(next, () => {
        const recentRouteView = ('returnTo' in next ? { ...next, returnTo: undefined } : next) as AppView;
        void addRecent({
          kind,
          id,
          name: id,
          route: viewToLocationHash(recentRouteView),
        }).then(reloadRecents);
      });
    },
    [reloadRecents, setGuardedView],
  );
  const navigateToTest = useCallback(
    (id: string, tab?: TestWorkspaceTabID, projectID = activeProject?.id) =>
      openRecentView("test", id, {
        page: "test",
        testId: id,
        ...(tab ? { tab } : {}),
        ...projectScope(projectID),
      }),
    [activeProject?.id, openRecentView],
  );
  const handleTestWorkspaceTabChange = useCallback(
    (tab: TestWorkspaceTabID | undefined, options: { replace: boolean }) => {
      setView((current) => {
        if (current.page !== "test" || current.tab === tab) return current;
        replaceRouteOnNextViewSync.current = options.replace;
        return tab
          ? { ...current, tab }
          : {
              page: "test",
              testId: current.testId,
              ...workspaceScopeForAppView(current),
            };
      });
    },
    [],
  );
  // Activity filters and page follow the URL without adding history entries.
  const handleCommandCenterViewChange = useCallback((ccView: CommandCenterRouteView | undefined) => {
    setView((current) => {
      if (current.page !== "command-center" || current.ccView === ccView) return current;
      replaceRouteOnNextViewSync.current = true;
      const next = { ...current };
      delete next.ccView;
      return ccView ? { ...next, ccView } : next;
    });
  }, []);
  const handleCommandCenterTabChange = useCallback((ccTab: CommandCenterRouteTab | undefined) => {
    setView((current) => {
      if (current.page !== "command-center" || current.ccTab === ccTab) return current;
      replaceRouteOnNextViewSync.current = true;
      const next = { ...current };
      delete next.ccTab;
      return ccTab ? { ...next, ccTab } : next;
    });
  }, []);
  const handleActivityQueryChange = useCallback((activityQuery: string) => {
    setView((current) => {
      if (current.page !== "activity" || (current.activityQuery || "") === activityQuery) return current;
      replaceRouteOnNextViewSync.current = true;
      return { ...current, activityQuery: activityQuery || undefined };
    });
  }, []);
  const handleResultsQueryChange = useCallback((resultsQuery: string) => {
    setView((current) => {
      if (current.page !== "results" || (current.resultsQuery || "") === resultsQuery) return current;
      replaceRouteOnNextViewSync.current = true;
      return { ...current, resultsQuery: resultsQuery || undefined };
    });
  }, []);
  const prevResultsScopeRef = useRef<{ projectId?: string; applicationId?: string }>({
    projectId: activeProject?.id,
    applicationId: activeApplication?.id,
  });
  useEffect(() => {
    const prev = prevResultsScopeRef.current;
    if (
      (prev.projectId && activeProject?.id && prev.projectId !== activeProject.id) ||
      (prev.applicationId && activeApplication?.id && prev.applicationId !== activeApplication.id)
    ) {
      lastResultsQueryRef.current = "";
    }
    prevResultsScopeRef.current = {
      projectId: activeProject?.id || prev.projectId,
      applicationId: activeApplication?.id || prev.applicationId,
    };
    if (view.page === "results") {
      lastResultsQueryRef.current = view.resultsQuery || "";
    }
  }, [activeApplication?.id, activeProject?.id, view]);
  const handleReplaceHelpRoute = useCallback((nextHash: string) => {
    setView((current) => {
      if (current.page !== "docs" && current.page !== "swagger") return current;
      const next = scopeAppViewToWorkspace(parseAppViewFromHash(nextHash), workspaceScopeForAppView(current));
      const targetHash = viewToLocationHash(next);
      if (next.page !== current.page || targetHash === viewToLocationHash(current)) return current;
      replaceRouteTargetHash.current = targetHash;
      return next;
    });
  }, []);
  const navigateToTestArchive = useCallback(
    (id: string) => navigateToTest(id, "archive"),
    [navigateToTest],
  );
  const navigateToRunReport = useCallback(
    (id: string, projectID = activeProject?.id) => {
      if (!runReportEnabled) {
        navigateToTest(id, "archive", projectID);
        return;
      }
      openRecentView("test", id, {
        page: "report",
        testId: id,
        ...projectScope(projectID),
      });
    },
    [activeProject?.id, navigateToTest, openRecentView, runReportEnabled],
  );
  const navigateToCommandCenter = useCallback(
    (id?: string, projectID = activeProject?.id) => {
      setGuardedView({
        page: "command-center",
        ...(id ? { testId: id } : {}),
        ...projectScope(projectID),
        // Switching runs inside Command Center keeps the analysis view open.
        ...(id && viewRef.current.page === "command-center" && viewRef.current.ccView ? { ccView: viewRef.current.ccView } : {}),
      });
    },
    [activeProject?.id, setGuardedView],
  );
  const openCompletedRun = runReportEnabled
    ? navigateToRunReport
    : navigateToTestArchive;
  const openRunRequestRef = useRef(0);
  const openRun = useCallback((id: string, projectID = activeProject?.id) => {
    const request = ++openRunRequestRef.current;
    const sourceView = viewRef.current;
    void testApi.getTest(id).then(test => {
      if (request !== openRunRequestRef.current || sourceView !== viewRef.current) return;
      // A fetched terminal status beats a live entry left stale by a lost
      // terminal event (resolveTestStatus never rolls a run backward).
      const status = resolveTestStatus({ id, status: test.status }, testStatusesRef.current);
      if (isCompletedTestStatus(status)) openCompletedRun(id, projectID);
      else navigateToCommandCenter(id, projectID);
    }).catch(() => {
      if (request === openRunRequestRef.current && sourceView === viewRef.current) navigateToCommandCenter(id, projectID);
    });
  }, [activeProject?.id, navigateToCommandCenter, openCompletedRun, testApi]);
  const routeScopeTest = routeTestScopeResolution?.test;
  const terminalRouteStatus = routeTestScopeResolution?.key === routeTestScopeKey
    ? routeScopeTest
      ? resolveTestStatus({ id: routeTestID || "", status: routeScopeTest.status }, testStatuses)
      : testStatuses[routeTestID || ""] || ""
    : "";
  useEffect(() => {
    if (routeAssetScopeBlocked) return;
    const next = terminalRunReportView(view, terminalRouteStatus, runReportEnabled);
    if (next === view) return;
    runGuarded(() => {
      replaceRouteOnNextViewSync.current = true;
      setDetailsOrigin(null);
      setView(next);
    });
  }, [view, terminalRouteStatus, routeAssetScopeBlocked, runReportEnabled, runGuarded]);
  const activePage = navPageForAppView(view);

  const navigateToScriptEdit = (scriptId: string, projectID = activeProject?.id, returnTo?: string) =>
    openRecentView("script", scriptId, {
      page: "scripts",
      mode: "edit",
      scriptId,
      ...(returnTo ? { returnTo } : {}),
      ...projectScope(projectID),
    });
  const navigateToScenario = (
    scenarioView: "builder" | "inspect",
    scenarioId?: string,
    projectID = activeProject?.id,
    returnTo?: string,
  ) =>
    setGuardedView({
      page: "tests",
      scenarioView,
      ...(scenarioId ? { scenarioId } : {}),
      ...(returnTo ? { returnTo } : {}),
      ...projectScope(projectID),
    });
  const navigateToScenarioInspect = (scenarioId: string, projectID?: string, returnTo?: string) =>
    navigateToScenario("inspect", scenarioId, projectID, returnTo);
  const navigateToNewTestForScenario = (
    scenarioId: string,
    projectID = activeProject?.id,
  ) => {
    setGuardedView({
      page: "new-test",
      scenarioId,
      ...projectScope(projectID),
    });
  };

  const navigateToScheduleForDate = useCallback(
    (prefillStartLocal: string) => {
      setGuardedView({ page: "new-test", prefillStartLocal });
    },
    [setGuardedView],
  );
  const suppressNextMonitorRouteFocusRef = useRef(false);
  const navigateToMonitorCategory = useCallback(
    (categoryId: MonitorCategoryId) => {
      const categoryChanged = monitorCategoryForView(viewRef.current) !== categoryId;
      const currentReturnTo = viewRef.current.page === "monitoring" ? viewRef.current.returnTo : undefined;
      setGuardedView(viewForMonitorCategory(categoryId, currentReturnTo), () => {
        if (categoryChanged) suppressNextMonitorRouteFocusRef.current = true;
      });
    },
    [setGuardedView],
  );

  const performNavigate = useCallback((page: NavPage) => {
    suppressNextMonitorRouteFocusRef.current = false;
    if (page === "scripts") {
      setScriptsNavigationVersion((version) => version + 1);
      setScriptsTopbarState(null);
      lastScriptsState.current = null;
    }
    replaceRouteTargetHash.current = null;
    setView(mergeAppViewWithWorkspace({ page }, currentWorkspaceScope));
  }, [currentWorkspaceScope]);

  const handleNavigate = useCallback(
    (page: NavPage) => {
      runGuarded(() => performNavigate(page));
    },
    [performNavigate, runGuarded],
  );

  const openNativeImportFiles = useCallback(
    (files: File[]) => {
      const usable = files.filter(Boolean);
      if (usable.length === 0) return;
      setDesktopImportError("");
      const requestID = ++nativeImportRequestGenerationRef.current;
      const isCurrent = (candidate: number) =>
        nativeImportRequestGenerationRef.current === candidate;
      void import("./nativeImportRouting")
        .then(({ resolveNativeImportRequest }) =>
          resolveNativeImportRequest(usable, requestID, isCurrent),
        )
        .then((request) => {
          if (!request) return;
          runGuarded(() => {
            if (!isCurrent(requestID)) return;
            setNativeImportRequest(request);
            setScriptsNavigationVersion((version) => version + 1);
            setScriptsTopbarState(null);
            lastScriptsState.current = null;
            setView(
              mergeAppViewWithWorkspace(
                { page: "scripts" },
                currentWorkspaceScope,
              ),
            );
          });
        })
        .catch((error: unknown) => {
          if (isCurrent(requestID)) {
            setDesktopImportError(nativeFileReadErrorMessage(error));
          }
        });
    },
    [currentWorkspaceScope, runGuarded],
  );

  // Desktop workspace hub wiring.
  const handleDesktopQuickAction = useCallback(
    (action: DesktopQuickAction) => {
      const next = desktopActionView(action);
      if (next) setGuardedView(next);
      else if (action === "scripts" || action === "results") handleNavigate(action);
    },
    [setGuardedView, handleNavigate],
  );

  const handleOpenRecent = useCallback(
    (item: RecentItem) => {
      if (item.route) {
        setGuardedView(parseAppViewFromHash(item.route), undefined, {
          preserveUnscopedWorkspace: true,
        });
      }
    },
    [setGuardedView],
  );

  const handleClearRecents = useCallback(() => {
    void clearRecents().then(reloadRecents);
  }, [reloadRecents]);

  const handleTogglePin = useCallback(
    (item: RecentItem) => {
      void toggleRecentPin(item.kind, item.id).then(reloadRecents);
    },
    [reloadRecents],
  );

  const handleRevealFolder = useCallback((which: "logs" | "appdata") => {
    const bridge = getDesktopBridge();
    if (which === "logs") void bridge?.OpenLogsFolder?.();
    else void bridge?.OpenAppDataFolder?.();
  }, []);

  const openShortcutHelp = useKeyboardShortcutHelp();
  const openScriptFilesFromDisk = useCallback(
    () =>
      openImportFilesFromDisk({
        importFiles: openNativeImportFiles,
        openLibrary: () => handleNavigate("scripts"),
        reportError: setDesktopImportError,
      }),
    [handleNavigate, openNativeImportFiles],
  );
  const handleDesktopMenuAction = useCallback(
    (action: string) => {
      const next = desktopActionView(action);
      if (next) setGuardedView(next);
      else if (action === "help") handleNavigate("docs");
      else if (action === "shortcuts") openShortcutHelp();
      else if (action === "open-script") void openScriptFilesFromDisk();
      else handleNavigate("scripts");
    },
    [setGuardedView, handleNavigate, openShortcutHelp, openScriptFilesFromDisk],
  );
  const handleDesktopOpenFile = useCallback(
    async (path: string) => {
      try {
        const files = await filesFromDroppedPaths([path]);
        if (files.length > 0) {
          setDesktopImportError("");
          openNativeImportFiles(files);
        } else {
          handleNavigate("scripts");
        }
      } catch (error) {
        setDesktopImportError(nativeFileReadErrorMessage(error));
        handleNavigate("scripts");
      }
    },
    [handleNavigate, openNativeImportFiles],
  );
  const handleDesktopOpenURL = useCallback(
    (url: string) => {
      const nextView = parseDesktopDeepLink(url);
      if (nextView) {
        setGuardedView(nextView, undefined, {
          preserveUnscopedWorkspace: true,
        });
      }
    },
    [setGuardedView],
  );
  const handleDesktopOpenRecent = useCallback(
    (route: string) => {
      // Native File > Open Recent click → navigate to the recent's route.
      if (route) {
        setGuardedView(parseAppViewFromHash(route), undefined, {
          preserveUnscopedWorkspace: true,
        });
      }
    },
    [setGuardedView],
  );

  const desktopShellHandlers = useMemo<DesktopShellEventHandlers>(
    () => ({
      onMenuOpenBrowser: handleOpenDesktopBrowser,
      onMenuAction: handleDesktopMenuAction,
      onOpenFile: handleDesktopOpenFile,
      onOpenURL: handleDesktopOpenURL,
      onOpenRecent: handleDesktopOpenRecent,
      onRecentsChanged: reloadRecents,
    }),
    [
      handleOpenDesktopBrowser,
      handleDesktopMenuAction,
      handleDesktopOpenFile,
      handleDesktopOpenURL,
      handleDesktopOpenRecent,
      reloadRecents,
    ],
  );
  // Keep the machine awake while runs are active so long tests aren't corrupted
  // by the host sleeping (desktop shell only; no-op in the browser).
  const desktopShellActiveRunCount = desktopSurface
    ? desktopActiveRunCount
    : activeTopbarRuns.length;
  useKeepAwakeDuringRuns(desktopShellActiveRunCount);
  // Reflect the active-run count on the dock/taskbar badge.
  useDockBadge(desktopShellActiveRunCount);

  const handleScriptsAuthoringStateChange = useCallback(
    (state: {
      subView: ScriptsAuthoringSubView;
      editingId: string | null;
      editingWorkspace?: "author" | "debug" | null;
      editingTab?: string | null;
      importLauncher?: string | null;
      importMode?: string | null;
      createWorkflow?: ScriptsBuilderWorkflow | null;
      createCategory?: ScriptsBuilderCategory | null;
      recordMethod?: ScriptsRecordMethod | null;
      recordSession?: string | null;
    }) => {
      setScriptsTopbarState(state);
      const surfaceMoved = lastScriptsState.current !== null && lastScriptsState.current.subView !== state.subView;
      lastScriptsState.current = state;
      // Keep the URL naming what is open (library, editor, import, builder
      // step) so a refresh, a shared link or Back returns to it.
      const located = parseAppViewFromHash(window.location.hash);
      if (located.page !== "scripts") return;
      const scope = workspaceScopeForAppView(located);
      const nextView = scriptsRouteForAuthoringState(state, scope, located);
      const next = viewToLocationHash(nextView);
      if (next === window.location.hash) return;
      const nextStep = scriptsPageStep(nextView);
      const curView = renderedViewRef.current;
      if (
        curView !== viewRef.current &&
        curView.page === "scripts" &&
        scriptsPageStep(curView) === nextStep &&
        (!curView.mode || curView.mode === nextView.mode)
      ) return;
      const parentHash = scriptsBuilderParents.current.get(appHistoryIndex.current);
      if (
        surfaceMoved &&
        parentHash &&
        (parentHash === next || (nextView.mode === "list" && parentHash === viewToLocationHash({ page: "scripts", ...scope })))
      ) {
        pendingScriptsSurfaceReturn.current = {
          originIndex: appHistoryIndex.current,
          originHash: viewToLocationHash(viewRef.current),
          targetHash: parentHash,
          targetView: parseAppViewFromHash(parentHash),
        };
        window.history.back();
        return;
      }
      const locatedStep = scriptsPageStep(located);
      const deeper = locatedStep !== null && (
        nextView.mode === "edit" && Boolean(nextView.scriptId)
          ? locatedStep !== "draft"
          : nextStep !== null && scriptsPageStepDepth(nextStep) > scriptsPageStepDepth(locatedStep)
      );
      if (deeper) pendingScriptsBuilderParent.current = window.location.hash;
      else replaceRouteOnNextViewSync.current = true;
      // Always a new view object: the route sync writes the URL even when the
      // view it last saw already names this step (the URL had moved on to an
      // editor or importer since).
      setView(nextView);
    },
    [],
  );

  // A link into a script's data names a dataset or parameter once: when ScriptsPage
  // reports it has taken the target, the address drops it (as a replace), so the same
  // link can be followed again and a refresh does not jump back to it.
  // The strip waits until this commit's route sync has run, touches only the view that
  // still carries this target, and has the route sync replace the current history
  // entry (by hash), so it never adds an entry: Back leaves the script.
  const focusStripTimers = useRef(new Set<number>());
  useEffect(() => {
    const timers = focusStripTimers.current;
    return () => {
      timers.forEach((timer) => window.clearTimeout(timer));
      timers.clear();
    };
  }, []);
  const handleScriptFocusTargetTaken = useCallback((target: { scriptId: string; dataSource?: string; parameter?: string }) => {
    const timer = window.setTimeout(() => {
      focusStripTimers.current.delete(timer);
      setView((current) => {
        if (
          current.page !== "scripts" ||
          current.scriptId !== target.scriptId ||
          (current.scriptDataSource || "") !== (target.dataSource || "") ||
          (current.scriptParameter || "") !== (target.parameter || "")
        ) return current;
        const withoutFocus = { ...current };
        delete withoutFocus.scriptDataSource;
        delete withoutFocus.scriptParameter;
        replaceRouteTargetHash.current = viewToLocationHash(withoutFocus);
        return withoutFocus;
      });
    }, 0);
    focusStripTimers.current.add(timer);
  }, []);

  const activeProjectIdRef = useRef(activeProject?.id);
  activeProjectIdRef.current = activeProject?.id;

  const handleScenarioRouteChange = useCallback(
    (route: ScenarioAuthoringRouteState, options?: { replace?: boolean }) => {
      // Updating the active wizard step or saved scenario/draft ID inside the
      // builder replaces the current history entry so Back exits the builder
      // cleanly, while view transitions push normal history entries.
      const baseView = pendingScenarioBatchViewRef.current ?? viewRef.current;
      if (baseView.page !== "tests") return;
      const effectiveProjectId =
        baseView.projectId || activeProjectIdRef.current;
      const scope = workspaceScopeForAppView(baseView);
      const needsProjectScope = Boolean(
        scope.projectId || route.scenarioId || route.scenarioDraftId,
      );
      const resolvedScope =
        needsProjectScope && effectiveProjectId && !scope.projectId
          ? { ...scope, projectId: effectiveProjectId }
          : scope;
      const expectedReturnTo =
        route.view === "builder" || route.view === "inspect"
          ? baseView.returnTo
          : undefined;
      const expectedNext = {
        ...scenarioRouteForAuthoringState(route, resolvedScope),
        ...(expectedReturnTo ? { returnTo: expectedReturnTo } : {}),
      };
      const expectedNextHash = viewToLocationHash(expectedNext);
      const baseHash = viewToLocationHash(baseView);
      const nextScenarioId =
        route.view === "builder" || route.view === "inspect" ? route.scenarioId?.trim() : undefined;
      const nextDraftId =
        route.view === "builder" && !nextScenarioId
          ? route.scenarioDraftId?.trim()
          : undefined;
      if (nextScenarioId && effectiveProjectId) {
        const key = `scenario:${nextScenarioId}:${effectiveProjectId}`;
        verifiedInPageScopedAssetKeyRef.current = key;
        setScopedRouteScopeResolution({ key, status: "resolved" });
      } else if (nextDraftId && effectiveProjectId) {
        const key = `scenario-draft:${nextDraftId}:${effectiveProjectId}`;
        verifiedInPageScopedAssetKeyRef.current = key;
        setScopedRouteScopeResolution({ key, status: "resolved" });
      }
      if (baseHash !== expectedNextHash) {
        const committed = syncedViewRef.current;
        if (expectedNextHash === viewToLocationHash(committed)) {
          pendingScenarioBatchViewRef.current = null;
          scenarioPushPendingInBatchRef.current = false;
          replaceRouteTargetHash.current = null;
        } else {
          const stayingInBuilderFromCommitted =
            committed.page === "tests" &&
            committed.scenarioView === "builder" &&
            route.view === "builder";
          const shouldPush = !options?.replace && !stayingInBuilderFromCommitted;
          if (shouldPush) {
            scenarioPushPendingInBatchRef.current = true;
            replaceRouteTargetHash.current = null;
          } else if (!scenarioPushPendingInBatchRef.current) {
            replaceRouteTargetHash.current = expectedNextHash;
          }
          pendingScenarioBatchViewRef.current = expectedNext;
        }
      }
      setView((current) => {
        if (current.page !== "tests") return current;
        const currentScope = workspaceScopeForAppView(current);
        const currentResolvedScope =
          needsProjectScope && effectiveProjectId && !currentScope.projectId
            ? { ...currentScope, projectId: effectiveProjectId }
            : currentScope;
        const nextReturnTo =
          route.view === "builder" || route.view === "inspect"
            ? current.returnTo
            : undefined;
        const next = {
          ...scenarioRouteForAuthoringState(route, currentResolvedScope),
          ...(nextReturnTo ? { returnTo: nextReturnTo } : {}),
        };
        return viewToLocationHash(current) === viewToLocationHash(next)
          ? current
          : next;
      });
    },
    [],
  );

  useEffect(() => {
    if (view.page !== "scripts") {
      setScriptsTopbarState(null);
      lastScriptsState.current = null;
    }
  }, [view.page]);

  // A draft lives only in the page: a route to one it does not hold (Forward
  // to a closed draft, a reload) names what the page shows instead.
  useEffect(() => {
    const reported = lastScriptsState.current;
    if (view.page !== "scripts" || scriptsPageStep(view) !== "draft" || !reported) return;
    // Only a surface the page shows in place of the draft corrects it; one it
    // left the draft for (a saved script's editor) keeps its own address.
    const showsAnotherStep = reported.subView === "list" || reported.subView === "create-options" || reported.subView === "recorder" || Boolean(reported.importLauncher);
    if (!showsAnotherStep) return;
    replaceRouteOnNextViewSync.current = true;
    setView(scriptsRouteForAuthoringState(reported, workspaceScopeForAppView(view)));
  }, [view]);

  const navigateBack = useCallback(
    (fallbackPage: NavPage = "dashboard") => {
      if (appHistoryIndex.current > 0) {
        runGuarded(() => window.history.back());
      } else {
        setGuardedView({ page: fallbackPage });
      }
    },
    [runGuarded, setGuardedView],
  );
  const navigateBackFromTest = useCallback(
    () => {
      const current = viewRef.current;
      navigateBack(
        current.page === "test"
          ? navPageForAppView(current)
          : "command-center",
      );
    },
    [navigateBack],
  );

  const appShellShortcuts = useMemo(
    () => [
      {
        id: "global.back",
        label: "Go back",
        // The platform's back keys, as in a browser. Backspace is left alone:
        // pressed outside a field by mistake, it threw away the page's work
        // or results (a debugger run).
        keys: isMacLike() ? ["Cmd+[", "Cmd+ArrowLeft"] : ["Alt+ArrowLeft"],
        group: "Global",
        priority: 600,
        onTrigger: () => navigateBack("dashboard"),
      },
      {
        id: "current-page.search",
        label: "Focus page search or filter",
        keys: "/",
        group: "Current Page",
        priority: 200,
        onTrigger: () => {
          focusCurrentPageSearch();
        },
      },
      {
        id: "global.zoom-in",
        label: "Zoom dashboard in",
        keys: "Cmd/Ctrl+=",
        group: "Global",
        preventDefault: false,
        priority: 20,
        onTrigger: () => requestDashboardZoom("in"),
      },
      {
        id: "global.zoom-out",
        label: "Zoom dashboard out",
        keys: "Cmd/Ctrl+-",
        group: "Global",
        preventDefault: false,
        priority: 20,
        onTrigger: () => requestDashboardZoom("out"),
      },
      {
        id: "global.zoom-reset",
        label: "Reset dashboard zoom",
        keys: "Cmd/Ctrl+0",
        group: "Global",
        preventDefault: false,
        priority: 20,
        onTrigger: () => requestDashboardZoom("reset"),
      },
      ...buildNavigationShortcuts({
        canUseAccessWorkspace: canEnterAccessSurface,
        isDevUserPreview,
        onNavigate: handleNavigate,
      }),
    ],
    [canEnterAccessSurface, handleNavigate, isDevUserPreview, navigateBack],
  );
  useKeyboardShortcuts(appShellShortcuts);

  useEffect(() => {
    viewRef.current = view;
  }, [view]);

  useEffect(() => {
    if (typeof window === "undefined") return undefined;

    const handleRouteChange = (event: PopStateEvent | HashChangeEvent) => {
      const isPopState = event.type === "popstate";
      if (
        !isPopState &&
        popstateHashToIgnore.current === window.location.hash
      ) {
        popstateHashToIgnore.current = null;
        return;
      }
      if (!isPopState) {
        popstateHashToIgnore.current = null;
      }
      if (isPopState) {
        popstateHashToIgnore.current = window.location.hash;
      }

      const targetHistoryIndex = isPopState
        ? readAppHistoryIndex((event as PopStateEvent).state)
        : null;

      const surfaceReturn = pendingScriptsSurfaceReturn.current;
      pendingScriptsSurfaceReturn.current = null;
      if (surfaceReturn && isPopState && !guardedHistoryTraversal.current
        && appHistoryIndex.current === surfaceReturn.originIndex
        && viewToLocationHash(viewRef.current) === surfaceReturn.originHash
        && targetHistoryIndex === surfaceReturn.originIndex - 1
        && window.location.hash === surfaceReturn.targetHash) {
        // The Scripts page has already changed surfaces without unmounting its
        // source. Retained sibling guards remain dirty for genuine navigation.
        appHistoryIndex.current = targetHistoryIndex;
        setView(surfaceReturn.targetView);
        return;
      }

      if (
        isPopState &&
        targetHistoryIndex !== null &&
        guardedHistoryTraversal.current
      ) {
        const traversal = guardedHistoryTraversal.current;
        if (traversal.phase === "restoring") {
          guardedHistoryTraversal.current = null;
          appHistoryIndex.current = traversal.pending.originIndex;
          runGuarded(() => {
            if (
              appHistoryIndex.current !== traversal.pending.originIndex ||
              viewToLocationHash(viewRef.current) !==
                traversal.pending.originHash
            ) {
              return;
            }
            guardedHistoryTraversal.current = {
              phase: "proceeding",
              pending: traversal.pending,
            };
            window.history.go(
              traversal.pending.targetIndex - traversal.pending.originIndex,
            );
          });
          return;
        }

        guardedHistoryTraversal.current = null;
        appHistoryIndex.current = traversal.pending.targetIndex;
        const normalizedTarget = normalizeReportViewForFeatureFlag(
          traversal.pending.targetView,
          runReportEnabled,
        );
        const normalizedHash = traversal.pending.targetHash;
        if (
          window.location.hash !== normalizedHash ||
          readAppHistoryIndex(window.history.state) !==
            traversal.pending.targetIndex
        ) {
          popstateHashToIgnore.current = normalizedHash;
          window.history.replaceState(
            withAppHistoryIndex(
              window.history.state,
              traversal.pending.targetIndex,
            ),
            "",
            normalizedHash,
          );
          syncHelpHashForPage(normalizedTarget.page);
        }
        replaceRouteTargetHash.current = null;
        setView((current) =>
          viewToLocationHash(current) === normalizedHash
            ? current
            : normalizedTarget,
        );
        return;
      }

      if (isPopState && targetHistoryIndex !== null && hasDirtyGuard()) {
        const originIndex = appHistoryIndex.current;
        const restoreDelta = originIndex - targetHistoryIndex;
        if (restoreDelta !== 0) {
          const targetView = normalizeReportViewForFeatureFlag(
            parseAppViewFromHash(window.location.hash),
            runReportEnabled,
          );
          guardedHistoryTraversal.current = {
            phase: "restoring",
            pending: {
              originHash: viewToLocationHash(viewRef.current),
              originIndex,
              targetHash: viewToLocationHash(targetView),
              targetIndex: targetHistoryIndex,
              targetView,
            },
          };
          window.history.go(restoreDelta);
          return;
        }
      }

      handleGuardedRouteChange({
        currentView: viewRef.current,
        locationHash: window.location.hash,
        hasDirtyGuard,
        runGuarded,
        restoreHash: (hash) => {
          window.history.pushState(
            withAppHistoryIndex(window.history.state, appHistoryIndex.current),
            "",
            hash,
          );
        },
        applyView: (nextView) => {
          const normalizedView = normalizeReportViewForFeatureFlag(
            nextView,
            runReportEnabled,
          );
          const nextHash = viewToLocationHash(normalizedView);
          const nextHistoryIndex =
            targetHistoryIndex ?? appHistoryIndex.current + 1;
          appHistoryIndex.current = nextHistoryIndex;
          if (
            window.location.hash !== nextHash ||
            readAppHistoryIndex(window.history.state) !== nextHistoryIndex
          ) {
            if (isPopState) popstateHashToIgnore.current = nextHash;
            window.history.replaceState(
              withAppHistoryIndex(window.history.state, nextHistoryIndex),
              "",
              nextHash,
            );
            syncHelpHashForPage(normalizedView.page);
          }
          replaceRouteTargetHash.current = null;
          setView((current) =>
            viewToLocationHash(current) === nextHash ? current : normalizedView,
          );
        },
      });
    };

    window.addEventListener("popstate", handleRouteChange);
    window.addEventListener("hashchange", handleRouteChange);
    return () => {
      window.removeEventListener("popstate", handleRouteChange);
      window.removeEventListener("hashchange", handleRouteChange);
      popstateHashToIgnore.current = null;
    };
  }, [hasDirtyGuard, runGuarded, runReportEnabled]);

  useEffect(() => {
    if (typeof window === "undefined") return;

    pendingScenarioBatchViewRef.current = null;
    scenarioPushPendingInBatchRef.current = false;
    syncedViewRef.current = view;
    const nextHash = viewToLocationHash(view);
    if (!routeSyncInitialized.current) {
      routeSyncInitialized.current = true;
      if (replaceRouteTargetHash.current === nextHash) {
        replaceRouteTargetHash.current = null;
      }
      appHistoryIndex.current =
        readAppHistoryIndex(window.history.state) ?? appHistoryIndex.current;
      const indexedState = withAppHistoryIndex(
        window.history.state,
        appHistoryIndex.current,
      );
      if (!window.location.hash && view.page === "dashboard") {
        window.history.replaceState(indexedState, "", window.location.href);
        return;
      }
      if (window.location.hash !== nextHash) {
        window.history.replaceState(indexedState, "", nextHash);
        syncHelpHashForPage(view.page);
      } else if (
        readAppHistoryIndex(window.history.state) !== appHistoryIndex.current
      ) {
        window.history.replaceState(indexedState, "", window.location.href);
      }
      return;
    }

    const matchedTargetReplace =
      replaceRouteTargetHash.current !== null &&
      replaceRouteTargetHash.current === nextHash;
    replaceRouteTargetHash.current = null;
    const replaceCurrentRoute =
      replaceRouteOnNextViewSync.current || matchedTargetReplace;
    replaceRouteOnNextViewSync.current = false;
    const scriptsBuilderParent = pendingScriptsBuilderParent.current;
    pendingScriptsBuilderParent.current = null;
    if (window.location.hash !== nextHash) {
      if (replaceCurrentRoute) {
        window.history.replaceState(
          withAppHistoryIndex(window.history.state, appHistoryIndex.current),
          "",
          nextHash,
        );
        syncHelpHashForPage(view.page);
        return;
      }
      const nextHistoryIndex = appHistoryIndex.current + 1;
      appHistoryIndex.current = nextHistoryIndex;
      popstateHashToIgnore.current = null;
      if (scriptsBuilderParent) scriptsBuilderParents.current.set(nextHistoryIndex, scriptsBuilderParent);
      else scriptsBuilderParents.current.delete(nextHistoryIndex);
      window.history.pushState(
        withAppHistoryIndex(window.history.state, nextHistoryIndex),
        "",
        nextHash,
      );
      syncHelpHashForPage(view.page);
    }
  }, [view]);

  const currentRouteHash = viewToLocationHash(view);

  useDesktopRoutePersistence({
    enabled: desktopSurface,
    route: currentRouteHash,
    restoreRoute: useCallback(
      (route) => setGuardedView(parseAppViewFromHash(route), undefined, {
        preserveUnscopedWorkspace: true,
      }),
      [setGuardedView],
    ),
  });

  // The renderer handshake lives above AuthGate, but these handlers must not
  // become deliverable until AppShell's route-restoration listener is mounted.
  // This effect follows useDesktopRoutePersistence and runs before the parent
  // AppContent effect, retaining gated native intents without acknowledging a
  // no-op handler.
  useEffect(() => {
    desktopHandlerCoordinator.setWorkspaceHandlers(desktopShellHandlers);
    return () => {
      desktopHandlerCoordinator.clearWorkspaceHandlers(desktopShellHandlers);
    };
  }, [desktopHandlerCoordinator, desktopShellHandlers]);

  const refreshDomains = useCallback(
    async (
      preferredId?: string,
      reconciliation?: {
        preserveDomain?: import("./types").Domain;
        removeDomainId?: string;
      },
    ) => {
      if (!canUseDomainAuthority()) return domainsRef.current;
      const requestGeneration = ++domainsRequestGenerationRef.current;
      const requestIsCurrent = () => canUseDomainAuthority() &&
        isCurrentCatalogRequest(
          requestGeneration,
          domainsRequestGenerationRef.current,
        );
      const reconcile = (catalog: import("./types").Domain[]) => {
        const withoutRemoved = reconciliation?.removeDomainId
          ? catalog.filter(
              (domain) => domain.id !== reconciliation.removeDomainId,
            )
          : catalog;
        const preserved = reconciliation?.preserveDomain;
        const merged = preserved
          ? withoutRemoved.some((domain) => domain.id === preserved.id)
            ? withoutRemoved.map((domain) =>
                domain.id === preserved.id ? preserved : domain,
              )
            : [...withoutRemoved, preserved]
          : withoutRemoved;
        return [...merged].sort((left, right) => left.name.localeCompare(right.name));
      };
      try {
        const response = await repositoryApi.listDomains();
        if (!requestIsCurrent()) return domainsRef.current;
        const next = reconcile(response.domains || []);
        setDomains(next);
        setDomainsLoaded(true);
        setDomainsError("");
        setActiveDomainState((prev) => {
          const storedId = readStoredString("apexload.activeDomainId");
          const selected =
            next.find((domain) => domain.id === preferredId) ||
            next.find((domain) => domain.id === storedId) ||
            next.find((domain) => domain.id === prev?.id) ||
            next[0] ||
            null;
          if (selected)
            writeStoredString("apexload.activeDomainId", selected.id);
          else removeStoredItem("apexload.activeDomainId");
          return selected;
        });
        return next;
      } catch (cause: unknown) {
        if (!requestIsCurrent()) return domainsRef.current;
        const message =
          cause instanceof Error && cause.message
            ? `Unable to load domains: ${cause.message}`
            : "Unable to load domains.";
        setDomains((current) => reconcile(current));
        setDomainsLoaded(true);
        setDomainsError(message);
        if (reconciliation?.removeDomainId) {
          setActiveDomainState((current) => {
            if (current?.id !== reconciliation.removeDomainId) return current;
            removeStoredItem("apexload.activeDomainId");
            return null;
          });
        }
        throw cause;
      }
    },
    [canUseDomainAuthority, repositoryApi],
  );

  const refreshRepository = useCallback(async () => {
    const domainID = activeDomain?.id || "";
    const requestGeneration = ++repositoryRequestGenerationRef.current;
    if (!domainID) return;

    const [repositoryResult, categoriesResult] = await Promise.allSettled([
      repositoryApi.getApplicationRepository(domainID),
      repositoryApi.listRepositoryCategories(domainID),
    ]);
    if (
      !isCurrentRepositoryRequest(
        requestGeneration,
        domainID,
        repositoryRequestGenerationRef.current,
        activeDomainIDRef.current,
      )
    )
      return;

    const patch: RepositoryCatalogRefreshPatch = {};
    if (repositoryResult.status === "fulfilled") {
      patch.repository = repositoryResult.value;
    }
    if (categoriesResult.status === "fulfilled") {
      const reconciliation = reconcileRepositoryCategorySnapshot(
        domainID,
        categoriesResult.value.categories || [],
        repositoryCategoryMutationLedgerRef.current,
      );
      for (const categoryID of reconciliation.acknowledgedCommittedIDs) {
        repositoryCategoryMutationLedgerRef.current.committedByID.delete(categoryID);
      }
      patch.categories = reconciliation.categories;
    }
    setRepositoryCatalogState((current) =>
      mergeRepositoryCatalogRefresh(current, domainID, patch),
    );

    const failedResult = [repositoryResult, categoriesResult].find(
      (result) => result.status === "rejected",
    );
    if (failedResult?.status === "rejected") throw failedResult.reason;
  }, [activeDomain?.id, repositoryApi]);

  const createRepositoryCategory = useCallback(
    async (
      domainID: string,
      data: { name: string; description?: string; sort_order?: number },
    ) => {
      const category = await repositoryApi.createRepositoryCategory(domainID, data);
      recordCommittedRepositoryCategory(
        repositoryCategoryMutationLedgerRef.current,
        category,
      );
      setRepositoryCatalogState((current) => {
        const previousCategories = current.categoriesByDomain[domainID] || [];
        return mergeRepositoryCatalogRefresh(current, domainID, {
          categories: [
            ...previousCategories.filter((candidate) => candidate.id !== category.id),
            category,
          ],
        });
      });
      return category;
    },
    [repositoryApi],
  );

  useEffect(() => {
    void refreshDomains().catch(() => undefined);
  }, [entraAccessKey, refreshDomains]);

  // Fetch the project and domain lists again before a link's project is called
  // missing. Once the route's project and its domain are listed (or there is
  // no route project), a later unlisted link is checked afresh; a check in
  // flight is never restarted, since the refetch itself flips the lists.
  const routeScopeUnlisted = routeProjectUnlisted || routeProjectDomainUnlisted;
  const routeScopeListed = Boolean(requestedRouteProject) && !routeProjectDomainUnlisted;
  useEffect(() => {
    if (routeScopeRecheck && !routeScopeRecheck.done) return;
    if (!requestedRouteProjectID || routeScopeListed) {
      if (routeScopeRecheck) setRouteScopeRecheck(null);
      return;
    }
    if (!routeScopeUnlisted || routeScopeRecheck?.projectId === requestedRouteProjectID) return;
    const projectId = requestedRouteProjectID;
    setRouteScopeRecheck({ projectId, done: false });
    void Promise.allSettled([refreshProjects(), refreshDomains()]).then(() =>
      setRouteScopeRecheck((current) => current?.projectId === projectId ? { projectId, done: true } : current),
    );
  }, [refreshDomains, refreshProjects, requestedRouteProjectID, routeScopeListed, routeScopeRecheck, routeScopeUnlisted]);

  useEffect(() => {
    void refreshRepository().catch(() => undefined);
  }, [refreshRepository]);

  useEffect(() => {
    if (!activeDomain || domainProjects.length === 0) return;
    if (
      !selectedProject ||
      (selectedProject.domain_id || "default") !== activeDomain.id
    ) {
      // Provider initialization is a fallback, not a user navigation. Keep an
      // explicit route workspace authoritative until its reconciliation effect
      // selects the requested project.
      setOuterActiveProject(domainProjects[0]);
    }
  }, [activeDomain, domainProjects, selectedProject, setOuterActiveProject]);

  const snapshotAudience = dashboardSnapshotAudience(
    authStatus,
    devViewMode,
    activeProject?.id,
    activeDomain?.id,
    applicationRepository?.id,
  );

  useEffect(() => {
    if (entraSessionUnverified) return;
    let cancelled = false;
    const shouldPreserveAccessResults =
      loadedEffectiveAccessScopeRef.current === effectiveAccessScope;
    const loadEffectiveAccess = async () => {
      if (!shouldPreserveAccessResults) {
        setEffectiveAccessLoaded(false);
        setEffectiveAccessError(false);
      }
      try {
        const response = await getAuthEffectiveAccess(activeProject?.id, {
          domain_id: activeDomain?.id,
          application_repository_id: applicationRepository?.id,
        });
        if (!cancelled) {
          setEffectiveAccessResources(response.resources || []);
          setEffectiveAccessError(false);
          setLoadedEffectiveAccessAuthority(accessAuthority);
        }
      } catch {
        if (!cancelled) {
          if (!shouldPreserveAccessResults) {
            setEffectiveAccessResources([]);
          }
          setEffectiveAccessError(true);
        }
      } finally {
        if (!cancelled) {
          setLoadedEffectiveAccessScope(effectiveAccessScope);
          setEffectiveAccessLoaded(true);
          setAccessPermissionsInitialized(true);
        }
      }
    };

    loadEffectiveAccess();
    return () => {
      cancelled = true;
    };
  }, [
    activeProject?.id,
    activeDomain?.id,
    applicationRepository?.id,
    authStatus?.mode,
    accessAuthority,
    entraSessionUnverified,
    accessReviewSignal,
    devViewMode,
    effectiveAccessScope,
    getAuthEffectiveAccess,
  ]);


  // A link to Access that the session's role cannot open lands on the
  // Dashboard with a note, rather than silently somewhere else.
  const [accessRedirectNotice, setAccessRedirectNotice] = useState(false);
  useEffect(() => {
    if (view.page !== "dashboard") setAccessRedirectNotice(false);
  }, [view.page]);
  useEffect(() => {
    if (view.page !== "access" || settingsAuthorityPending) return;
    const redirectAccess = (page: AppView) => {
      setView((current) => {
        const target = scopeAppViewToWorkspace(page, workspaceScopeForAppView(current));
        replaceRouteTargetHash.current = viewToLocationHash(target);
        return target;
      });
    };
    if (!view.setting) {
      if (!currentScopeAccessLoaded || canUseAccessWorkspace) return;
      const targetPage: AppView | null = effectiveAccessReady && !isDevUserPreview
        ? (canManageProjects
          ? { page: "access", setting: "redaction" }
          : canManageDomains
            ? { page: "settings", setting: "domains" }
            : canViewAudit
              ? { page: "access", setting: "audit" }
              : null)
        : null;
      if (targetPage) {
        redirectAccess(targetPage);
        return;
      }
      setAccessRedirectNotice(true);
      setView((current) => scopeAppViewToWorkspace({ page: "dashboard" }, workspaceScopeForAppView(current)));
      return;
    }
    if (view.setting === "audit" && currentScopeAccessLoaded && !isDevUserPreview && canViewUserActivity) {
      redirectAccess({ page: "access", accessView: "events" });
      return;
    }
    const canViewCurrentAccessSetting =
      canAccessSecurityPolicies || (view.setting === "audit" && canOpenAccessAuditSetting);
    if (isDevUserPreview || (currentScopeAccessLoaded && !canViewCurrentAccessSetting)) {
      redirectAccess(
        !isDevUserPreview && canOpenAccessAuditSetting
          ? { page: "access", setting: "audit" }
          : { page: "settings", setting: "preferences" },
      );
    }
  }, [canAccessSecurityPolicies, canManageDomains, canManageProjects, canOpenAccessAuditSetting, canUseAccessWorkspace, canViewAudit, canViewUserActivity, currentScopeAccessLoaded, effectiveAccessReady, isDevUserPreview, settingsAuthorityPending, view]);

  useEffect(() => {
    let cancelled = false;
    const loadDesktopStatus = async () => {
      try {
        const status = await libraryApi.getDesktopStatus();
        if (!cancelled) {
          setDesktopStatus(status);
        }
      } catch {
        if (!cancelled) {
          setDesktopStatus(null);
        }
      }
    };

    void loadDesktopStatus();
    const interval = window.setInterval(() => {
      void loadDesktopStatus();
    }, 30000);
    return () => {
      cancelled = true;
      window.clearInterval(interval);
    };
  }, [libraryApi]);

  const desktopBridge = getWailsDesktopBridge();
  const showDesktopStatus = Boolean(desktopStatus?.desktop_mode);
  const currentRouteTestId =
    view.page === "test" || view.page === "command-center"
      ? view.testId
      : undefined;
  const currentTestRun = currentRouteTestId
    ? activeTopbarRuns.find((run) => run.id === currentRouteTestId)
    : undefined;
  const topbarPageTitle =
    view.page === "scripts" && scriptsTopbarState
      ? pageTitleForScriptSubView(scriptsTopbarState.subView, scriptsTopbarState.importLauncher)
      : pageTitleForView(view, {
          testName: currentTestRun?.name,
        });
  const orderedTopbarRuns =
    (view.page === "test" || view.page === "command-center") && currentTestRun
      ? [
          currentTestRun,
          ...activeTopbarRuns.filter((run) => run.id !== currentTestRun.id),
        ]
      : activeTopbarRuns;
  const visibleTopbarRuns = orderedTopbarRuns.slice(0, 2);
  const hiddenTopbarRunCount = Math.max(
    0,
    orderedTopbarRuns.length - visibleTopbarRuns.length,
  );
  const topbarPrimaryActions = useMemo(
    () =>
      (activeTopbarContribution?.primaryActions || []).filter(
        (action) => !action.hidden,
      ),
    [activeTopbarContribution?.primaryActions],
  );
  const topbarSecondaryActions = useMemo(
    () =>
      (activeTopbarContribution?.secondaryActions || []).filter(
        (action) => !action.hidden,
      ),
    [activeTopbarContribution?.secondaryActions],
  );
  const topbarMeta = useMemo(
    () => (activeTopbarContribution?.meta || []).filter((chip) => !chip.hidden),
    [activeTopbarContribution?.meta],
  );
  const hasContextualTopbarActions =
    topbarPrimaryActions.length > 0 ||
    topbarSecondaryActions.length > 0 ||
    Boolean(activeTopbarContribution?.controls);
  const showTopbarRunChips =
    visibleTopbarRuns.length > 0 && !hasContextualTopbarActions;
  // Pages with their own top-bar controls still show that a run is live (the
  // engineer editing a script or scenario must not lose sight of it), as one
  // compact chip instead of the full list.
  const compactTopbarRun =
    hasContextualTopbarActions && orderedTopbarRuns.length > 0
      ? orderedTopbarRuns[0]
      : undefined;
  // The route is the authoritative page identity. A lazily suspended previous
  // page can keep its contribution mounted briefly. Only an active script
  // editor may refine its route (or an explicitly active scenario detour) title.
  const effectiveTopbarTitle = view.page === "tests" && scenarioScriptWorkflow
    ? ((activeTopbarContribution?.id === "script-editor" || activeTopbarContribution?.id === "scripts-page" || activeTopbarContribution?.id === "scenario-detour-fallback"
        ? activeTopbarContribution.title
        : undefined) || "Script builder")
    : view.page === "scripts" && scriptsTopbarState?.editingId && activeTopbarContribution?.id === "script-editor"
      ? activeTopbarContribution.title || topbarPageTitle
      : topbarPageTitle;
  // The open script editor (editing or creating) names its script in place.
  const topbarTitleEditor = activeTopbarContribution?.id === "script-editor"
    && ((view.page === "scripts" && (scriptsTopbarState?.subView === "edit" || scriptsTopbarState?.subView === "create")) || (view.page === "tests" && scenarioScriptWorkflow))
    ? activeTopbarContribution.titleNode
    : undefined;
  const rawTaskHelpHash = view.page === "tests" && scenarioScriptWorkflow ? "#/docs?guide=user-guide&article=authoring" : contextualHelpHash(view, view.page === "scripts" ? scriptsTopbarState?.subView : undefined);
  const taskHelpHash = rawTaskHelpHash ? preserveWorkspaceScopeHref(rawTaskHelpHash, currentRouteHash) : undefined;
  const showTopbarClientDownloads = shouldShowTopbarClientDownloads(view);
  const mainContentClassName = `main-content topbar-title-mode page-${view.page}`;
  // Adding the active projectId onto an unscoped #/tests boundary (on Edit,
  // Save, or draft routes that require an owner scope) must keep the mounted
  // TestHub subtree alive, while an explicit switch to another project still remounts.
  const testsBoundaryProjectRef = useRef<{
    active: boolean;
    implicitProjectId?: string;
    boundaryProjectId?: string;
  }>({ active: false });
  let nextTestsBoundaryProjectId = view.projectId;
  if (view.page !== "tests") {
    testsBoundaryProjectRef.current = { active: false };
  } else {
    const prev = testsBoundaryProjectRef.current;
    if (!prev.active) {
      nextTestsBoundaryProjectId = view.projectId;
      testsBoundaryProjectRef.current = {
        active: true,
        implicitProjectId: view.projectId ? undefined : activeProject?.id,
        boundaryProjectId: nextTestsBoundaryProjectId,
      };
    } else if (!view.projectId) {
      nextTestsBoundaryProjectId = prev.boundaryProjectId;
      testsBoundaryProjectRef.current = {
        active: true,
        implicitProjectId: prev.boundaryProjectId ? undefined : (activeProject?.id ?? prev.implicitProjectId),
        boundaryProjectId: nextTestsBoundaryProjectId,
      };
    } else if (
      prev.boundaryProjectId === undefined &&
      view.projectId === (prev.implicitProjectId ?? activeProject?.id)
    ) {
      nextTestsBoundaryProjectId = undefined;
      testsBoundaryProjectRef.current = {
        active: true,
        implicitProjectId: view.projectId,
        boundaryProjectId: undefined,
      };
    } else {
      nextTestsBoundaryProjectId = view.projectId;
      testsBoundaryProjectRef.current = {
        active: true,
        implicitProjectId: undefined,
        boundaryProjectId: nextTestsBoundaryProjectId,
      };
    }
  }

  // Application/release ids are appended to the route by canonicalization
  // after their catalogs load — up to two extra hash writes per scope switch.
  // Remounting the page subtree (and stealing focus) for those appends would
  // wipe state the operator is already typing into, so the boundary identity
  // excludes them: page changes, project switches, and asset navigation still
  // remount; child-scope appends do not.
  const routeBoundaryView: AppView =
    view.page === "settings" || ((view.page === "access" || view.page === "repository") && view.setting)
      ? {
          // Settings destinations and Access/Repository policy subviews render one
          // SettingsPage instance; keep it mounted across in-page and cross-section
          // Review jumps while still remounting between AccessPage and SettingsPage.
          page: "settings",
          ...(view.projectId ? { projectId: view.projectId } : {}),
        }
      : view.page === "monitoring" || view.page === "fleet" || view.page === "schedules"
        ? {
            // Monitoring, Fleet, and Schedules share one MonitoringPage instance; keep it
            // mounted across category switches and Configured jumps so state, child
            // summaries, and jump highlights survive category transitions.
            page: "monitoring",
            ...(view.projectId ? { projectId: view.projectId } : {}),
          }
      : view.page === "docs" || view.page === "swagger" || view.page === "scripts"
        ? { page: view.page, ...(view.projectId ? { projectId: view.projectId } : {}) }
        : {
          ...view,
          // Scenario subviews share one editor instance. Re-keying on its own view
          // toggle loses the selected saved scenario and the save confirmation; a
          // link's scenario, once opened, leaves the address without re-keying it.
          ...(view.page === "tests" ? { projectId: nextTestsBoundaryProjectId, scenarioView: undefined, scenarioId: undefined, scenarioStep: undefined, scenarioDraftId: undefined } : {}),
          // Access subtabs share directory selections, filters, drafts, and issued keys.
          ...(view.page === "access" ? { accessView: undefined } : {}),
          // Report sections/lenses belong to the same run. Keep focus and population
          // selection while their controlled route props update inside that page.
          ...(view.page === "report" ? {
            section: undefined,
            lens: undefined,
            compare: undefined,
            comparisonId: undefined,
            transaction: undefined,
            population: undefined,
            focus: undefined,
            analysis: undefined,
            rev: undefined,
            hypothesis: undefined,
            window: undefined,
            // What the reader looks at changes with every graph, zoom and sort.
            reportViewQuery: undefined,
          } : {}),
          // Workspace tabs of a run switch in place; re-keying remounted the run page
          // behind a loading fallback and moved keyboard focus off the tab list.
          ...(view.page === "test" ? { tab: undefined } : {}),
          ...(view.page === "activity" ? { activityQuery: undefined } : {}),
          ...(view.page === "results" ? { resultsQuery: undefined } : {}),
          // Command Center analysis views and workspace tabs switch in place.
          ...(view.page === "command-center" ? { ccView: undefined, ccTab: undefined } : {}),
          ...("returnTo" in view ? { returnTo: undefined } : {}),
          applicationId: undefined,
          releaseId: undefined,
        };
  const routeBoundaryKey = (retainedCommandCenter || returningCommandCenter) && detailsOrigin
    ? detailsOrigin.routeKey
    : viewToLocationHash(routeBoundaryView);
  // A crashed page no longer heals on application/release switches (they do
  // not re-key the boundary), so its Retry must be able to rebuild the
  // subtree itself instead of falling back to a full page reload.
  const [routeBoundaryRetryNonce, setRouteBoundaryRetryNonce] = useState(0);
  const retryRouteBoundary = useCallback(
    () => setRouteBoundaryRetryNonce((nonce) => nonce + 1),
    [],
  );

  const resolvedDocumentTitle =
    (view.page === "docs" || view.page === "swagger") &&
    activeTopbarContribution?.id === "api-guide-navigation" &&
    activeTopbarContribution.documentTitle
      ? activeTopbarContribution.documentTitle
      : effectiveTopbarTitle;
  useEffect(() => {
    if (typeof document === "undefined") return;
    document.title = `${resolvedDocumentTitle} | APEX Load`;
  }, [resolvedDocumentTitle]);

  const hasMountedRouteFocusRef = useRef(false);
  const monitoringCategoryView = view.page === "monitoring" ? view.category : undefined;
  useEffect(() => {
    const suppressMonitorFocus = suppressNextMonitorRouteFocusRef.current;
    suppressNextMonitorRouteFocusRef.current = false;
    const returnTarget = returningCommandCenter
      ? mainContentRef.current?.querySelector<HTMLElement>("[data-command-details]")
      : null;
    const monitorFocus = takeMonitoringTabFocus();
    if (!hasMountedRouteFocusRef.current) {
      hasMountedRouteFocusRef.current = true;
      if (!monitorFocus && !returnTarget) {
        return;
      }
    }
    if (monitorFocus) {
      // Topbar contributions settle after the route panel mounts.
      const frame = requestAnimationFrame(() => {
        const tab = document.querySelector<HTMLElement>(`[data-monitor-category="${monitorFocus}"]`);
        (tab || mainContentRef.current)?.focus({ preventScroll: true });
      });
      return () => cancelAnimationFrame(frame);
    }
    if (suppressMonitorFocus && !returnTarget) {
      return;
    }
    (returnTarget || mainContentRef.current)?.focus({ preventScroll: true });
  }, [routeBoundaryKey, view.page, monitoringCategoryView, returningCommandCenter, scriptsNavigationVersion]);


  // The recorder control panel renders chrome-less so it works as a compact
  // companion popup window next to the recording browser.
  if (
    view.page === "recorder-panel" &&
    view.sessionId &&
    !routeAssetScopeBlocked
  ) {
    return (
      <ScopedAppContextProviders
        projectValue={scopedProjectContextValue}
        applicationValue={scopedApplicationContextValue}
      >
        <LazyLoadBoundary title="The recording control panel could not be loaded.">
          <Suspense fallback={<LoadingState what="page" />}>
            <BrowserRecorderControlPanel sessionId={view.sessionId} folderId={view.folderId} standalone />
          </Suspense>
        </LazyLoadBoundary>
      </ScopedAppContextProviders>
    );
  }

  const reportProjectScope = activeProject?.id ? { projectId: activeProject.id } : {};
  const commandCenterHref = (testId?: string) => viewToLocationHash(
    mergeAppViewWithWorkspace(
      testId ? { page: "command-center", testId } : { page: "command-center" },
      currentWorkspaceScope,
    ),
  );

  const appLayoutClassName = [
    "app-layout",
    view.page === "tests" ? "has-sticky-footer" : "",
    (view.page === "scripts" && (scriptsTopbarState?.subView === "edit" || scriptsTopbarState?.subView === "create"))
      || (view.page === "tests" && scenarioScriptWorkflow)
      ? "has-parameter-editor"
      : "",
  ].filter(Boolean).join(" ");

  return (
    <ScopedAppContextProviders
      projectValue={scopedProjectContextValue}
      applicationValue={scopedApplicationContextValue}
    >
      <div className={appLayoutClassName}>
        <a
          className="app-skip-link"
          href="#app-main"
          onFocus={() => setSkipLinkLabel(skipTarget()?.dataset.skipLabel || "Skip to main content")}
          onClick={event => {
            event.preventDefault();
            (skipTarget() || mainContentRef.current)?.focus();
          }}
        >
          {skipLinkLabel}
        </a>
        <Sidebar
          active={activePage}
          onNavigate={handleNavigate}
          connectionState={connectionState}
          authStatus={authStatus}
          projects={authStatus?.provider === "entra" ? visibleProjects : domainProjects}
          activeProject={visibleActiveProject}
          onProjectChange={handleSidebarProjectChange}
          onCreateProject={createAndSelectProject}
          domains={domains}
          activeDomain={activeDomain}
          applicationRepository={applicationRepository}
          onDomainChange={handleSidebarDomainChange}
          applications={applications}
          releases={releases}
          activeApplication={activeApplication}
          activeRelease={activeRelease}
          onApplicationChange={handleSidebarApplicationChange}
          onReleaseChange={handleSidebarReleaseChange}
          onCreateApplication={createAndSelectApplication}
          onCreateRelease={createAndSelectRelease}
          canCreateProjects={canManageRepositoryProjects}
          canCreateReleases={canCreateReleases}
          showAccess={canEnterAccessSurface}
          onDevPreviewLogout={onDevPreviewLogout}
        />
        <main
          id="app-main"
          ref={mainContentRef}
          className={mainContentClassName}
          tabIndex={-1}
          aria-labelledby="app-page-title"
        >
          <ActivityWarning />
          <span
            className="app-route-announcement"
            role="status"
            aria-live="polite"
            aria-atomic="true"
          >
            {effectiveTopbarTitle}
          </span>
          <PageHeader title={effectiveTopbarTitle} titleEditor={topbarTitleEditor} contextual={Boolean(activeTopbarContribution)}>

            {topbarMeta.length > 0 && (
              <div className="topbar-meta-strip" aria-label="Current context">
                {topbarMeta.map(renderTopbarMetaChip)}
              </div>
            )}
            {activeTopbarContribution?.controls && (
              <div className="topbar-contribution-controls">
                {activeTopbarContribution.controls}
              </div>
            )}
            {compactTopbarRun && (
              <nav className="topbar-active-runs compact" aria-label="Active test runs">
                {orderedTopbarRuns.length === 1 ? (
                  <a
                    className={`topbar-run-chip compact ${topbarRunTone(compactTopbarRun.status)}`}
                    aria-current={currentRouteTestId === compactTopbarRun.id ? "page" : undefined}
                    href={commandCenterHref(compactTopbarRun.id)}
                    title={`Open ${compactTopbarRun.name} (${topbarRunStatusLabel(compactTopbarRun.status)})`}
                    onClick={(event) => {
                      event.preventDefault();
                      navigateToCommandCenter(compactTopbarRun.id);
                    }}
                  >
                    <span className="topbar-run-dot" aria-hidden="true" />
                    <span className="topbar-run-name">{compactTopbarRun.name}</span>
                    <span className="sr-only">{topbarRunStatusLabel(compactTopbarRun.status)}</span>
                  </a>
                ) : (
                  <a
                    className="topbar-run-chip compact"
                    href={commandCenterHref()}
                    title="Open Command Center"
                    onClick={(event) => {
                      event.preventDefault();
                      navigateToCommandCenter();
                    }}
                  >
                    <span className="topbar-run-dot" aria-hidden="true" />
                    <span className="topbar-run-name">{orderedTopbarRuns.length} active runs</span>
                  </a>
                )}
              </nav>
            )}
            {showTopbarRunChips && (
              <nav className="topbar-active-runs" aria-label="Active test runs">
                {visibleTopbarRuns.map((run) => {
                  const statusLabel = topbarRunStatusLabel(run.status);
                  const tone = topbarRunTone(run.status);
                  return (
                    <a
                      key={run.id}
                      className={`topbar-run-chip ${tone}`}
                      aria-current={currentRouteTestId === run.id ? "page" : undefined}
                      href={commandCenterHref(run.id)}
                      title={`Open ${run.name} (${statusLabel})`}
                      onClick={(event) => {
                        event.preventDefault();
                        navigateToCommandCenter(run.id);
                      }}
                    >
                      <span className="topbar-run-dot" aria-hidden="true" />
                      <span className="topbar-run-name">{run.name}</span>
                      <span className="topbar-run-status">{statusLabel}</span>
                    </a>
                  );
                })}
                {hiddenTopbarRunCount > 0 && (
                  <a
                    className="topbar-run-chip topbar-run-more"
                    href={viewToLocationHash(
                      mergeAppViewWithWorkspace(
                        { page: "command-center" },
                        currentWorkspaceScope,
                      ),
                    )}
                    onClick={(event) => {
                      event.preventDefault();
                      navigateToCommandCenter();
                    }}
                  >
                    +{hiddenTopbarRunCount} run
                    {hiddenTopbarRunCount === 1 ? "" : "s"}
                  </a>
                )}
              </nav>
            )}
            <div className="main-topbar-actions">
              {taskHelpHash && <a className="btn btn-sm btn-ghost" href={taskHelpHash}>Help for this page</a>}
              {topbarSecondaryActions.length > 0 && (
                <div
                  className="topbar-action-group secondary"
                  role="group"
                  aria-label="Contextual secondary actions"
                >
                  {topbarSecondaryActions.map(action => <TopbarActionButton key={action.id} action={action} />)}
                </div>
              )}
              {topbarPrimaryActions.length > 0 && (
                <div
                  className="topbar-action-group primary"
                  role="group"
                  aria-label="Contextual primary actions"
                >
                  {topbarPrimaryActions.map(action => <TopbarActionButton key={action.id} action={action} />)}
                </div>
              )}
              {showDesktopStatus && (
                <LazyLoadBoundary title="The desktop status menu could not be loaded.">
                  <Suspense fallback={null}>
                    <DesktopStatusMenu
                      status={desktopStatus}
                      onOpenBrowser={desktopBridge?.OpenInBrowser ? () => void handleOpenDesktopBrowser() : undefined}
                      onOpenLogs={desktopBridge?.OpenLogsFolder ? () => void desktopBridge.OpenLogsFolder?.() : undefined}
                      onOpenAppData={desktopBridge?.OpenAppDataFolder ? () => void desktopBridge.OpenAppDataFolder?.() : undefined}
                    />
                  </Suspense>
                </LazyLoadBoundary>
              )}
              {showTopbarClientDownloads && (
                <LazyLoadBoundary title="The client downloads menu could not be loaded.">
                  <Suspense fallback={null}>
                    <ClientDownloadsMenu />
                  </Suspense>
                </LazyLoadBoundary>
              )}
              <DeploymentBanner />
              <ThemeToggle theme={theme} onThemeChange={setTheme} />

            </div>
          </PageHeader>
          {activeTopbarContribution?.feedback && (
            <div className="main-topbar-feedback">
              {activeTopbarContribution.feedback}
            </div>
          )}
          {accessRedirectNotice && view.page === "dashboard" && (
            <div className="main-topbar-feedback" role="status">
              <span>Access is for administrators. Your role in this workspace cannot open it, so the Dashboard opened instead.</span>
              <button className="btn btn-sm btn-ghost" type="button" onClick={() => setAccessRedirectNotice(false)}>Dismiss</button>
            </div>
          )}
          {desktopImportError && (
            <div className="main-topbar-feedback" role="alert">
              {desktopImportError}
            </div>
          )}
          {desktopBrowserLaunchError && (
            <div className="main-topbar-feedback" role="alert">
              {desktopBrowserLaunchError}
            </div>
          )}
          {(projectsError || domainsError) && (
            <div className="main-topbar-feedback" role="alert">
              <span>{[projectsError, domainsError].filter(Boolean).join(" ")}</span>
              <button
                className="btn btn-sm btn-secondary"
                type="button"
                onClick={() => {
                  void Promise.allSettled([refreshProjects(), refreshDomains()]);
                }}
              >
                Retry workspace catalogs
              </button>
            </div>
          )}
          {settingsRouteActive && settingsAuthorityPending && effectiveAccessError && (
            <div className="main-topbar-feedback" role="alert">
              <span>Settings access could not be verified. Your draft is still open.</span>
              <button className="btn btn-sm btn-secondary" type="button" onClick={() => setAccessReviewSignal(signal => signal + 1)}>
                Retry access check
              </button>
            </div>
          )}
          <LazyLoadBoundary
            key={`${routeBoundaryKey}#${routeBoundaryRetryNonce}`}
            title="This dashboard page could not be loaded."
            onRetry={retryRouteBoundary}
          >
            <Suspense fallback={<LoadingState what="page" className="page" />}>
              {routeAssetScopeBlocked && (
                <div
                  className={routeAssetScopeError ? "error-message" : "page-loading"}
                  role={routeAssetScopeError ? "alert" : "status"}
                >
                  {routeAssetScopeError ||
                    (unscopedRouteAsset
                      ? "Resolving the asset's project workspace…"
                      : scopedRouteScopePending
                        ? "Verifying the asset's project workspace…"
                      : genericRouteWorkspacePending
                        ? "Restoring the application and release workspace…"
                      : routeTestScopePending
                        ? "Loading the run's application and release workspace…"
                        : "Loading project workspace…")}
                  {routeProjectScopeError && !projectsError && routeAssetScopeError === routeProjectScopeError && (
                    <div className="route-scope-recovery">
                      <span>Expand the sidebar and choose a project under Workspace.</span>
                      {activeProject && activeProject.id !== requestedRouteProjectID && (
                        <button
                          className="btn btn-sm btn-ghost"
                          type="button"
                          onClick={() => setGuardedView(resetProjectScopedAssetView(view, activeProject.id))}
                        >
                          Open in {activeProject.name}
                        </button>
                      )}
                    </div>
                  )}
                  {routeTestScopeError && routeAssetScopeError === routeTestScopeError && (
                    <div className="route-scope-recovery">
                      <button
                        className="btn btn-sm btn-secondary"
                        type="button"
                        onClick={() => setRouteTestScopeAttempt((attempt) => attempt + 1)}
                      >
                        Retry
                      </button>
                      <button
                        className="btn btn-sm btn-ghost"
                        type="button"
                        onClick={() => setGuardedView(mergeAppViewWithWorkspace({ page: "command-center" }, currentWorkspaceScope))}
                      >
                        Open Command Center
                      </button>
                      <button
                        className="btn btn-sm btn-ghost"
                        type="button"
                        onClick={() => setGuardedView(mergeAppViewWithWorkspace({ page: "results" }, currentWorkspaceScope))}
                      >
                        Open Results
                      </button>
                    </div>
                  )}
                  {routeAssetOwnerScopeError && recoverableRouteAsset && (
                    <div>
                      <button
                        className="btn btn-sm btn-secondary"
                        type="button"
                        onClick={() =>
                          setGuardedView(
                            recoveryViewForUnscopedProjectAsset(
                              recoverableRouteAsset,
                            ),
                          )
                        }
                      >
                        {recoverableRouteAsset.kind === "script"
                          ? "Open script library"
                          : recoverableRouteAsset.kind === "scenario" ||
                              recoverableRouteAsset.kind === "scenario-draft"
                            ? "Open scenario library"
                            : "Open Results"}
                      </button>
                    </div>
                  )}
                </div>
              )}
              {view.page === "dashboard" &&
                desktopSurface &&
                !routeAssetScopeBlocked && (
                <DesktopHome
                  status={desktopStatus}
                  startupError={desktopStartupError}
                  recents={recents}
                  runningTests={activeTopbarRuns}
                  onQuickAction={handleDesktopQuickAction}
                  onOpenRecent={handleOpenRecent}
                  onOpenRun={openRun}
                  onTogglePin={handleTogglePin}
                  onClearRecents={handleClearRecents}
                  onReveal={handleRevealFolder}
                  onDropFiles={openNativeImportFiles}
                  onDropError={setDesktopImportError}
                />
              )}
              {view.page === "dashboard" && !routeAssetScopeBlocked && (
                <DashboardPage
                  testStatuses={testStatuses}
                  metricsHistory={metricsHistory}
                  connectionState={connectionState}
                  onSelectTest={openRun}
                  onOpenTestArchive={openCompletedRun}
                  onOpenAnalysisReport={runReportEnabled ? (id, context) => setGuardedView({page: "report", testId: id, lens: "engineer", section: "performance", ...context, ...reportProjectScope}) : undefined}
                  onOpenRootCause={runReportEnabled ? (id, rootCause) => setGuardedView({page: "report", testId: id, section: "time", ...(rootCause.analysis ? {analysis: rootCause.analysis} : {}), ...(rootCause.hypothesis ? {hypothesis: rootCause.hypothesis} : {focus: "root-cause"}), ...reportProjectScope}) : undefined}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onNavigate={handleNavigate}
                  snapshotAudience={snapshotAudience}
                />
              )}
              {(view.page === "command-center" || retainedCommandCenter) && !routeAssetScopeBlocked && (
                <div hidden={view.page !== "command-center"}>
                <CommandCenterPrototype
                  routeView={view.page === "command-center" ? view.ccView : undefined}
                  onRouteViewChange={handleCommandCenterViewChange}
                  routeTab={view.page === "command-center" ? view.ccTab : undefined}
                  onRouteTabChange={handleCommandCenterTabChange}
                  canManageTests={canManageTests}
                  // Only when access is known: the server still enforces every control.
                  liveStreamState={connectionState}
                  runControlsReadOnlyReason={effectiveAccessReady && !canManageTests ? "Your role in this project can watch this run but not control it. A project editor or admin can pause, stop or adjust it." : undefined}
                  runViewMemory={commandRunViewMemory.current}
                  testId={commandCenterTestId}
                  currentHash={currentRouteHash}
                  active={view.page === "command-center"}
                  history={commandCenterTestId ? metricsHistory[commandCenterTestId] || [] : []}
                  statusOverride={
                    commandCenterTestId ? testStatuses[commandCenterTestId] : undefined
                  }
                  applicationId={activeApplication?.id}
                  projectId={activeProject?.id}
                  releaseId={activeRelease?.id}
                  scopeLabel={`${activeProject?.name || "Choose a project"} / ${activeApplication?.name || "All applications"} / ${activeRelease?.name || "All releases"}`}
                  onSelectRun={navigateToCommandCenter}
                  onOpenOverview={() => navigateToCommandCenter()}
                  overviewActions={{
                    onNewTest: () => handleNavigate("new-test"),
                    newTestDisabledReason: effectiveAccessChecking ? "Checking permissions…" : effectiveAccessError ? "Permissions could not be verified. Open New run from the sidebar to retry." : !canManageTests ? "Your current role cannot create test runs." : undefined,
                    onBrowseScenarios: () => handleNavigate("tests"),
                    releases,
                    onSelectRelease: handleSidebarReleaseChange,
                    onOpenRepository: () => handleNavigate("repository"),
                  }}
                  thresholdAlerts={thresholdAlerts}
                  onAcknowledgeThresholdAlert={acknowledgeThresholdAlertByKey}
                  telemetryDiagnostics={telemetryDiagnostics}
                  onOpenExecution={(id, focusTarget) => {
                    writeDetailsOriginRunId(id);
                    setDetailsOrigin({ testId: id, projectId: activeProject?.id, routeKey: routeBoundaryKey, ...(focusTarget ? { focusTarget } : {}) });
                    navigateToTest(id, focusTarget === "live-tables" ? "inputs" : "scenario");
                  }}
                  onEditScript={navigateToScriptEdit}
                  onOpenScenario={navigateToScenarioInspect}
                  onOpenArchive={openCompletedRun}
                  onOpenRootCause={runReportEnabled ? id => setGuardedView({page: "report", testId: id, section: "time", focus: "root-cause", ...reportProjectScope}) : undefined}
                  onOpenResults={() => handleNavigate("results")}
                />
                </div>
              )}
              {view.page === "tests" && !routeAssetScopeBlocked && (
                <TestHub
                  onScriptWorkflowChange={setScenarioScriptWorkflow}
                  featurePolicySignal={featurePolicySignal}
                  applicationRepository={applicationRepository}
                  initialView={view.scenarioView}
                  initialScenarioId={view.scenarioId}
                  initialScenarioStep={view.scenarioStep}
                  initialScenarioRunTab={view.scenarioRunTab}
                  initialScenarioDraftId={view.scenarioDraftId}
                  returnTo={view.returnTo}
                  effectiveAccessResources={visibleEffectiveAccessResources}
                  effectiveAccessLoaded={!effectiveAccessChecking}
                  effectiveAccessError={effectiveAccessError}
                  canCreateReleases={canCreateReleases}
                  testStatuses={testStatuses}
                  onSelectTest={openRun}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onCreateTestFromScenario={navigateToNewTestForScenario}
                  onNavigate={handleNavigate}
                  onScenarioRouteChange={handleScenarioRouteChange}
                />
              )}
              {view.page === "new-test" && !routeAssetScopeBlocked && (
                <NewTestPage
                  activeApplication={activeApplication}
                  applicationRepository={applicationRepository}
                  activeRelease={activeRelease}
                  releases={releases}
                  initialScenarioId={
                    "scenarioId" in view ? view.scenarioId : undefined
                  }
                  initialPrefillStartLocal={
                    "prefillStartLocal" in view
                      ? view.prefillStartLocal
                      : undefined
                  }
                  effectiveAccessResources={visibleEffectiveAccessResources}
                  effectiveAccessLoaded={!effectiveAccessChecking}
                  effectiveAccessError={effectiveAccessError}
                  onSelectTest={openRun}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onCreateRelease={createAndSelectRelease}
                  onOpenScenarioBuilder={(sid, ret) => navigateToScenario("builder", sid, activeProject?.id, ret)}
                />
              )}
              {view.page === "test" && !routeAssetScopeBlocked && (
                <TestExecution
                  canManageTests={canManageTests}
                  runReportEnabled={runReportEnabled}
                  testId={view.testId}
                  currentHash={currentRouteHash}
                  history={metricsHistory[view.testId] || []}
                  initialWorkspaceTabId={view.tab}
                  fromCommandCenter={retainedCommandCenter || readDetailsOriginRunId() === view.testId}
                  focusTarget={retainedCommandCenter ? detailsOrigin?.focusTarget ?? null : null}
                  onFocusTargetHandled={() => setDetailsOrigin(current => current?.focusTarget ? { ...current, focusTarget: undefined } : current)}
                  onBack={navigateBackFromTest}
                  onEditScript={navigateToScriptEdit}
                  onOpenScenario={navigateToScenarioInspect}
                  onWorkspaceTabChange={handleTestWorkspaceTabChange}
                  onSelectTest={openRun}
                  onOpenCommandCenter={navigateToCommandCenter}
                />
              )}
              {view.page === "report" && !routeAssetScopeBlocked && (
                <RunReportPage
                  testId={view.testId}
                  canManageTests={canManageTests}
                  canPublishConfluence={canManageTests}
                  canManageProject={canManageProjects}
                  initialSection={view.section}
                  initialFocus={view.focus}
                  initialLens={view.lens}
                  initialCompare={view.compare}
                  initialComparisonId={view.comparisonId}
                  initialTransaction={view.transaction}
                  initialPopulation={view.population}
                  initialRootCause={{ analysis: view.analysis, rev: view.rev, hypothesis: view.hypothesis, window: view.window }}
                  viewQuery={view.reportViewQuery}
                  onViewQueryChange={(testId, reportViewQuery) =>
                    // What the reader looks at is not a navigation: it never
                    // asks about unsaved work, and it replaces the entry.
                    setView((current) => {
                      if (current.page !== "report" || current.testId !== testId || (current.reportViewQuery || "") === reportViewQuery) return current;
                      const updated = { ...current };
                      if (reportViewQuery) updated.reportViewQuery = reportViewQuery;
                      else delete updated.reportViewQuery;
                      replaceRouteTargetHash.current = viewToLocationHash(updated);
                      return updated;
                    })
                  }
                  statusOverride={testStatuses[view.testId]}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onBack={() =>
                    setGuardedView(
                      mergeAppViewWithWorkspace(
                        { page: "results", ...(lastResultsQueryRef.current ? { resultsQuery: lastResultsQueryRef.current } : {}) },
                        currentWorkspaceScope,
                      ),
                    )
                  }
                  onEditScript={navigateToScriptEdit}
                  onOpenScenario={navigateToScenarioInspect}
                  currentHash={currentRouteHash}
                  onNavigateReport={(next, options) =>
                    setGuardedView((current) => {
                      if (current.page !== "report") return current;
                      const updated: AppView = {
                        ...current,
                        ...next,
                      };
                      for (const [key, value] of Object.entries(updated)) {
                        if (value === undefined) {
                          delete (updated as unknown as Record<string, unknown>)[key];
                        }
                      }
                      return updated;
                    }, undefined, { replace: true, ...options })
                  }
                />
              )}
              {view.page === "scripts" && !routeAssetScopeBlocked && (
                <ScriptsPage
                  featurePolicySignal={featurePolicySignal}
                  key={`scripts-${scriptsNavigationVersion}`}
                  applicationRepository={applicationRepository}
                  initialMode={scriptsStep ? "create" : scriptMode === "edit" ? "edit" : undefined}
                  builderRoute={scriptsBuilderRoute}
                  initialImport={scriptImport}
                  initialEditId={view.scriptId}
                  initialWorkspace={view.scriptWorkspace}
                  initialEditTab={view.scriptTab}
                  initialFocusedDataSourceName={view.scriptDataSource}
                  initialFocusedParameterName={view.scriptParameter}
                  onFocusTargetTaken={handleScriptFocusTargetTaken}
                  returnTo={view.returnTo}
                  nativeImportRequest={nativeImportRequest}
                  onNativeImportRequestHandled={() =>
                    setNativeImportRequest(null)
                  }
                  onSelectScenario={openRun}
                  onNavigate={handleNavigate}
                  onAuthoringStateChange={handleScriptsAuthoringStateChange}
                />
              )}
              {view.page === "activity" && !routeAssetScopeBlocked && <ActivityPage key={activeProject?.id} projectId={activeProject?.id} projectName={activeProject?.name} query={view.activityQuery} onQueryChange={handleActivityQueryChange} />}
              {view.page === "results" && !routeAssetScopeBlocked && (
                <ResultsPage
                  testStatuses={testStatuses}
                  onSelectTest={openRun}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onOpenTestArchive={navigateToTestArchive}
                  onOpenReport={runReportEnabled ? navigateToRunReport : undefined}
                  onOpenBaselineComparison={runReportEnabled ? (id: string, baselineIds?: string[]) => setGuardedView(
                    mergeAppViewWithWorkspace(
                      { page: "report", testId: id, section: "comparison", ...(baselineIds?.length ? { compare: baselineIds.slice(0, 5).join(",") } : {}) },
                      currentWorkspaceScope,
                    ),
                  ) : undefined}
                  onEditScript={navigateToScriptEdit}
                  onOpenScenario={navigateToScenarioInspect}
                  onNavigate={handleNavigate}
                  query={view.resultsQuery}
                  onQueryChange={handleResultsQueryChange}
                  currentHash={currentRouteHash}
                  activeApplication={activeApplication}
                  activeRelease={activeRelease}
                  activeProjectName={activeProject?.name}
                  canManageTests={canManageTests}
                  canManageProjects={canManageProjects}
                  canManageSystem={canManageSystem}
                  canOpenAdminSettingsPage={canOpenAdminSettingsPage}
                />
              )}
              {!routeAssetScopeBlocked &&
                (view.page === "monitoring" ||
                  view.page === "fleet" ||
                  view.page === "schedules") && (
                <MonitoringPage
                  canManageTests={canManageTests}
                  connectionState={connectionState}
                  telemetryDiagnostics={telemetryDiagnostics}
                  thresholdAlerts={thresholdAlerts}
                  onAcknowledgeThresholdAlert={acknowledgeThresholdAlertByKey}
                  onSelectTest={openRun}
                  canManageSystem={canManageSystem}
                  canManageProjects={canManageProjects}
                  globalObservers={effectiveAccessChecking ? "loading" : accessAuthority && !effectiveAccessReady ? "denied" : effectiveAccessError || isEffectiveOperationAllowed(visibleEffectiveAccessResources, "view_global_observers", true) ? "allowed" : "denied"}
                  onScheduleForDate={navigateToScheduleForDate}
                  activeCategoryId={monitorCategoryForView(view)}
                  onCategoryChange={navigateToMonitorCategory}
                  returnTo={view.page === "monitoring" ? view.returnTo : undefined}
                  currentHash={currentViewHash}
                  fleetEventSignal={fleetEventSignal}
                />
              )}
              {view.page === "docs" && !routeAssetScopeBlocked && (
                <ApiGuidePage
                  activePage={view.guidePage}
                  onNavigate={handleNavigate}
                  onReplaceRoute={handleReplaceHelpRoute}
                  effectiveAccessResources={visibleEffectiveAccessResources}
                  effectiveAccessLoaded={!effectiveAccessChecking}
                  effectiveAccessError={effectiveAccessError}
                />
              )}
              {view.page === "swagger" && !routeAssetScopeBlocked && (
                <SwaggerDocsPage
                  onReplaceRoute={handleReplaceHelpRoute}
                  effectiveAccessResources={visibleEffectiveAccessResources}
                  effectiveAccessLoaded={!effectiveAccessChecking}
                  effectiveAccessError={effectiveAccessError}
                />
              )}
              {view.page === "repository" && !view.setting && !routeAssetScopeBlocked && (
                <ApplicationRepositoryPage
                  domains={domains}
                  activeDomain={activeDomain}
                  activeApplication={activeApplication}
                  activeProject={visibleActiveProject}
                  activeRelease={activeRelease}
                  applicationRepository={applicationRepository}
                  categories={repositoryCategories}
                  projects={visibleProjects}
                  canManageRepository={canManageRepository}
                  canManageProjects={canManageRepositoryProjects}
                  canManageReleases={canManageRepositoryReleases}
                  canDeleteProjects={canManageProjects}
                  canManageScripts={sharedAssetsPermissions.manageScripts}
                  canManageTests={canManageTests}
                  canManageDataPools={sharedAssetsPermissions.manageDataPools}
                  canOpenAdminSettingsPage={canOpenAdminSettingsPage}
                  onDomainChange={handleSidebarDomainChange}
                  onProjectSelect={handleSidebarProjectChange}
                  onRepositoryRefresh={refreshRepository}
                  onRepositoryCategoryCreate={createRepositoryCategory}
                  onProjectsRefresh={refreshProjects}
                  onProjectCreated={createAndSelectProject}
                  onProjectDelete={deleteProject}
                  onOpenScript={navigateToScriptEdit}
                  onOpenTest={openRun}
                  onOpenCommandCenter={navigateToCommandCenter}
                  onCreateTestFromScenario={navigateToNewTestForScenario}
                />
              )}
              {view.page === "access" && !view.setting && !routeAssetScopeBlocked && (
                accessPermissionsInitialized ? <AccessPage
                  accessView={view.accessView}
                  onViewChange={(accessView, options) => setGuardedView(
                    { ...view, accessView },
                    undefined,
                    { retainedGuardIds: ["access-uncopied-issued-key"], ...(options?.replace ? { replace: true } : {}) },
                  )}
                  onDestinationChange={handleSettingsDestinationChange}
                  authStatus={authStatus}
                  projects={visibleProjects}
                  domains={domains}
                  applicationRepository={applicationRepository}
                  activeDomain={activeDomain}
                  activeProject={visibleActiveProject}
                  canManageUserLifecycle={canManageUserLifecycle}
                  canManageUserBindings={canManageUserBindings}
                  canViewUserActivity={canViewUserActivity}
                  canManageServiceAccounts={canManageServiceAccounts}
                  canManageSystem={canManageSystem}
                  canAccessSecurityPolicies={canAccessSecurityPolicies}
                  canViewAudit={canViewAudit}
                  canManageProjects={canManageProjects}
                  effectiveAccessLoading={effectiveAccessChecking}
                  returnTo={viewReturnTo}
                  currentHash={currentViewHash}
                  summaryCounts={accessSummaryCounts}
                  onCountsChange={handleAccessCountsChange}
                  accessReviewRefreshSignal={accessReviewSignal}
                /> : <p role="status">Loading Access permissions…</p>
              )}
              {view.page === "shared-assets" && !routeAssetScopeBlocked && (
                isDevUserPreview || currentScopeAccessLoaded
                  ? <SharedAssetsPage
                    activeProject={activeProject}
                    applications={applications}
                    section={view.section}
                    resourceId={view.resourceId}
                    kind={view.kind}
                    returnTo={view.returnTo}
                    currentHash={currentViewHash}
                    permissions={sharedAssetsPermissions} />
                  // Until access is known, do not tell an editor they cannot change anything.
                  : <p className="page" role="status">Checking access…</p>
              )}
              {settingsRouteActive && !routeAssetScopeBlocked && (
                (view.page === "access" && view.setting === "audit" && currentScopeAccessLoaded && !isDevUserPreview && canViewUserActivity)
                  ? <p className="page" role="status">Redirecting to Audit &amp; review…</p>
                  : (view.page === "settings"
                      ? canOpenAdminSettingsPage
                      : (canAccessSecurityPolicies || (view.setting === "audit" && canOpenAccessAuditSetting) || retainAccessSettings)) ? <SettingsPage
                  destinationId={view.setting}
                  resourceId={"resourceId" in view ? view.resourceId : undefined}
                  returnTo={viewReturnTo}
                  currentHash={currentViewHash}
                  accessCounts={accessSummaryCounts}
                  onOpenAccessView={accessView => setGuardedView({ page: "access", accessView })}
                  focusRequest={settingsFocusRequest}
                  onFocusHandled={clearSettingsFocusRequest}
                  onDestinationChange={handleSettingsDestinationChange}
                  theme={theme}
                  onThemeChange={setTheme}
                  authStatus={authStatus}
                  authorityRefreshPending={settingsAuthorityPending}
                  authorityKey={entraAccessKey}
                  onNavigate={handleNavigate}
                  allProjects={visibleProjects}
                  domains={domains}
                  activeDomain={activeDomain}
                  applicationRepository={applicationRepository}
                  onDomainChange={handleSidebarDomainChange}
                  onDomainsRefresh={refreshDomains}
                  onProjectUpdate={updateOuterProject}
                /> : view.page === "settings"
                  ? <UserSettingsPage destinationId={view.setting} returnTo={view.returnTo} onDestinationChange={setting => setGuardedView({ page: "settings", setting, returnTo: view.returnTo })} theme={theme} onThemeChange={setTheme} authStatus={authStatus} />
                  : <p className="page" role="status">Checking access…</p>
              )}
            </Suspense>
          </LazyLoadBoundary>
        </main>
        <LazyLoadBoundary title="The admin support launcher could not be loaded.">
          <Suspense fallback={null}>
            <AdminSupportLauncher
              canManageSystem={canManageSystem}
              isDevUserPreview={isDevUserPreview}
              currentHash={viewToLocationHash(view)}
              viewingAdminSupportSetting={view.page === "settings" && view.setting === "admin-support"}
            />
          </Suspense>
        </LazyLoadBoundary>
        <AdminSupportDialogGate
          authStatus={authStatus}
          canManageSystem={canManageSystem && !isDevUserPreview}
          currentHash={viewToLocationHash(view)}
          activeProjectId={activeProject?.id}
          activeProjectName={activeProject?.name}
          activeTestId={testIdForAppView(view) || undefined}
          activeScriptId={scriptsTopbarState?.editingId || ("scriptId" in view ? view.scriptId : undefined)}
        />
      </div>
    </ScopedAppContextProviders>
  );
}

function AdminSupportDialogGate(props: {
  authStatus?: import("./types").DashboardAuthStatus;
  canManageSystem?: boolean;
  currentHash?: string;
  activeProjectId?: string;
  activeProjectName?: string;
  activeTestId?: string;
  activeScriptId?: string;
}) {
  const { dialogOpen, activeReplaySessionId, closeSupportDialog } = useAdminSupport();
  if (!dialogOpen) return null;
  return (
    <LazyLoadBoundary dialog title="The admin support dialog could not be loaded." onDismiss={closeSupportDialog}>
      <Suspense fallback={null}>
        <AdminSupportDialog {...props} activeReplaySessionId={activeReplaySessionId} />
      </Suspense>
    </LazyLoadBoundary>
  );
}

export default function App() {
  useEffect(() => {
    if (typeof window === "undefined") return;
    if (isDesktopSurface()) {
      document.body.classList.add("is-desktop");
      if (isMacDesktop()) {
        document.body.classList.add("is-mac");
      }
    }
  }, []);

  return (
    <DevViewProvider>
      <AppContent />
    </DevViewProvider>
  );
}

function AppContent() {
  const authState = useAuthStatus();
  const auth = authState.status === "ready" ? authState.auth : undefined;
  const hadEntraWorkspace = useRef(false);
  const hadAuthenticatedWorkspace = useRef(false);
  useLayoutEffect(() => {
    if (auth && (!auth.enabled || auth.authenticated)) {
      hadEntraWorkspace.current = auth.enabled && auth.provider === "entra";
      hadAuthenticatedWorkspace.current = auth.enabled;
    }
  }, [auth]);
  const entraSessionUnverified = hadEntraWorkspace.current &&
    (authState.status === "error" || Boolean(auth?.enabled && !auth.authenticated));
  const sessionRecoveryActive = entraSessionUnverified || (hadAuthenticatedWorkspace.current &&
    (authState.status === "error" || Boolean(auth?.enabled && !auth.authenticated)));
  const workspaceAuth = entraSessionUnverified
    ? { enabled: true, authenticated: false, mode: "oidc", provider: "entra" } as const
    : auth;
  const entraUser = auth?.provider === "entra" && auth.authenticated ? auth.user : undefined;
  // The server serializes sorted effective role sets. Profile changes and
  // session countdowns do not change this authorization key.
  const entraAccessKey = entraSessionUnverified ? "unverified-entra-session" : entraUser && JSON.stringify([
    entraUser.subject, entraUser.global_roles, entraUser.project_roles,
    entraUser.domain_roles, entraUser.application_repository_roles,
  ]);
  const { setMode: setDevViewMode } = useDevView();
  const [devPersonaSignedOut, setDevPersonaSignedOut] = useState(
    () => readStoredString("apexload.devPersonaSignedOut") === "true",
  );
  const [desktopHandlerCoordinator] = useState(
    () =>
      new DesktopShellHandlerCoordinator(announceDesktopOpenActivation),
  );
  const [aboutOpen, setAboutOpen] = useState(false);
  useDashboardZoomShortcuts();
  useDesktopWindowTitle();

  // Own the renderer handshake above AuthGate. In native-auth configurations
  // AppShell is intentionally not rendered, but About, Zoom, external-link
  // routing, and "Open in System Browser" must still remain functional.
  useDesktopShellEvents(
    {
      onMenuAbout: () => setAboutOpen(true),
      onMenuOpenBrowser: desktopHandlerCoordinator.dispatchMenuOpenBrowser,
      onMenuAction: desktopHandlerCoordinator.dispatchMenuAction,
      onOpenFile: desktopHandlerCoordinator.dispatchOpenFile,
      onOpenURL: desktopHandlerCoordinator.dispatchOpenURL,
      onOpenRecent: desktopHandlerCoordinator.dispatchOpenRecent,
      onRecentsChanged: desktopHandlerCoordinator.dispatchRecentsChanged,
    },
    authState.status !== "loading",
  );

  return (
    <>
      <AuthGate
        state={authState}
        onDesktopHandlersChange={desktopHandlerCoordinator.setGatedHandlers}
        onAuthenticationChanged={() => window.location.reload()}
        devPersonaSignedOut={devPersonaSignedOut}
        onDevPersonaLogin={(mode) => {
          clearRecentClientErrors();
          clearRecentApiFailures();
          setDevViewMode(mode);
          removeStoredItem("apexload.devPersonaSignedOut");
          setDevPersonaSignedOut(false);
        }}
      >
        <ProjectProvider authorityKey={entraAccessKey} authorityUnavailable={entraSessionUnverified}>
          <ApplicationProvider>
            <KeyboardShortcutProvider>
              <AdminSupportProvider
                refreshKey={entraSessionUnverified ? undefined : entraAccessKey}
                suspended={sessionRecoveryActive}
              >
                <TopbarContributionProvider>
                  <NavigationGuardProvider>
                    <TablePaginationManager />
                    <AppShell
                      authStatus={workspaceAuth}
                      entraAccessKey={entraAccessKey}
                      entraSessionUnverified={entraSessionUnverified}
                      desktopHandlerCoordinator={desktopHandlerCoordinator}
                      onDevPreviewLogout={() => {
                        // Signed out: notes about data pools a script editor left behind are forgotten.
                        clearPoolSessionNotes();
                        clearRecentClientErrors();
                        clearRecentApiFailures();
                        writeStoredString("apexload.devPersonaSignedOut", "true");
                        setDevPersonaSignedOut(true);
                      }}
                    />
                  </NavigationGuardProvider>
                </TopbarContributionProvider>
              </AdminSupportProvider>
            </KeyboardShortcutProvider>
          </ApplicationProvider>
        </ProjectProvider>
      </AuthGate>
      {aboutOpen && (
        <LazyLoadBoundary dialog title="The application version dialog could not be loaded." onDismiss={() => setAboutOpen(false)}>
          <Suspense fallback={null}>
            <AboutDialog open={aboutOpen} onClose={() => setAboutOpen(false)} />
          </Suspense>
        </LazyLoadBoundary>
      )}
    </>
  );
}
