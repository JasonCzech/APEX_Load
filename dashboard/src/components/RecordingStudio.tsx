import { useRecordingRequestSelection, type RecordingRequestUpdate } from "./useRecordingRequestSelection";
import type { RecorderRequestRecord as RecordedRequest, RecorderSession as RecordingSession } from "../hooks/api/useRecorderApi";
import { confirmAction } from './ux/confirmAction'
import LazyLoadBoundary from './LazyLoadBoundary'
import {
  lazy,
  Suspense,
  useState,
  useEffect,
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  type MouseEvent,
  type ReactNode,
} from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  downloadBlob,
  downloadFilenameFromDisposition,
} from "../utils/fileUtils";
import { useAsyncTask } from "../hooks/useAsyncTask";
import {
  useNavigationGuardRunner,
  useUnsavedWorkGuard,
} from "../hooks/NavigationGuardProvider";
import { useHasTopbarContributionProvider } from "../hooks/TopbarContributionProvider";
import { useRecordingApi } from "../hooks/useApi";
import {
  API_ORIGIN,
  apiFetch,
  hasDesktopApiCapability,
  trimTrailingSlash,
} from "../hooks/apiClient";
import {
  type BrowserRecorderAvailability,
  type BrowserRecorderPeerFailure,
  type BrowserRecorderSession,
  type BrowserRecorderStorageState,
  type BrowserRecordingListResponse,
} from "../hooks/api/useBrowserRecorderApi";
import { getDesktopBridge, isDesktopSurface } from "../desktop/desktopBridge";
import {
  saveApiResourceViaBridge,
  startDesktopBrowserDownload,
} from "../desktop/desktopFiles";
import { Project, type StoredScript } from "../types";
import {
  type RecorderImportResult,
  type SalesforceImportResult,
  type SecretBindingSelection,
} from "../types/scriptImports";
import { type ScriptDefinition } from "../types/scripts";
import {
  composeHttpURL,
  DEFAULT_HTTP_URL_SCHEME,
  normalizeHttpURLInput,
  type HttpURLScheme,
} from "../utils/httpUrlInput";
import { withFallbackPersistedScript } from "./importSaveUtils";
import { useSourceSecretSessionLifecycle } from "./sourceSecretSessionLifecycle";
import BrowserRecorderControlPanel, {
  type SelectedRecordingStepSummary,
} from "./BrowserRecorderControlPanel";
import DeviceCapturePanel from "./DeviceCapturePanel";
import type { RecordingHelpFieldId } from "./RecordingHelpPopover";
import type { DeviceCaptureDetailsSummary } from "./RecordingRightRail";
import { readStoredString, writeStoredString } from "../utils/browserStorage";
import RecordingMarkerControls from "./RecordingMarkerControls";
import {
  CLIENT_DOWNLOAD_PLATFORMS,
  INTEL_MAC_UNSUPPORTED,
  detectClientPlatform,
  platformLabel,
} from "./clientDownloadPlatforms";
import PageViewToggle from "./PageViewToggle";
import ParameterizationReview, {
  type ParameterizationReviewHandle,
} from "./ParameterizationReview";
import UnappliedParameterizationModal from "./UnappliedParameterizationModal";
import SecretBindingReview, {
  type PreparedSecretBindings,
  type RequirementDestinationState,
  type SecretBindingReviewHandle,
} from "./SecretBindingReview";
import {
  credentialPreservingImportDraftRequiresSave,
  importDraftExpiryStatus,
} from "./protectedImportSession";
import {
  attachImportCorrelationSuggestions,
  createReplaySessionId,
} from "./scriptEditorUtils";
import { type ImportedSaveResult } from "./useScriptsAuthoringState";
import {
  DEFAULT_MACOS_NETWORK_SERVICE,
  buildMacOSRestoreProxyCommand,
  buildMacOSStartProxyCommand,
  buildMacOSStartProxyCommandPreview,
  buildWindowsRestoreProxyCommand,
  buildWindowsStartProxyCommand,
  recorderProxyHost,
  recorderProxyHostIsLocal,
  recorderProxyPort,
} from "./recordingProxyCommands";
import "./recordingSharedControls.css";
import "./RecordingStudio.css";
import { HTTPVersionModeField } from "./HTTPVersionModeField";
import { type HTTPVersionImportMode } from "./httpVersionModel";
import AuraOutcomeReview from "./AuraOutcomeReview";
import RecordingProfilesCard from "./RecordingProfilesCard";
import RecordingReviewWorkspace from "./RecordingReviewWorkspace";
import { useProxyRecordingReview } from "./useProxyRecordingReview";
import {
  RECORDING_REVIEW_STEP_LIMIT,
  activeSelectedSecretBindingCount,
  applyRecordingBaseScriptName,
  buildSecretBindingSignature,
  isDraftAttestationRejectedError,
  isPreClaimValidationError,
  normalizeRecordingCorrelations,
  recordedScriptSteps,
  sentenceCaseNote,
} from "./recordingReviewModel";
import { isNoReusableCorrelationNote } from "./importIssueWorkspaceModel";
import { requirementNeedsSecretBinding } from "./secretBindingUtils";
import type { RecordingProfile } from "../types/recordingProfiles";
import { formatDateTime } from "../utils/dateTime";
import { importWarningsText } from "./importSaveWarnings";
import type { ScriptsRecordMethod } from "../appRouting";

const RecordingRightRail = lazy(() => import("./RecordingRightRail"));
const RECORDING_RIGHT_RAIL_COLLAPSED_KEY = "apexload.recording.rightRailCollapsed";

type RecentRecording =
  | { kind: "browser"; session: BrowserRecorderSession; at: string }
  | { kind: "proxy"; session: RecordingSession; at: string };

function recordingTime(at: string): number {
  const time = new Date(at).getTime();
  return Number.isNaN(time) ? 0 : time;
}

function scriptHasImportAttestation(
  candidate: ScriptDefinition | null | undefined,
): boolean {
  const token =
    candidate?.metadata?.import?.preserved?.server_import_attestation_v1;
  return typeof token === "string" && token.trim().length > 0;
}

function updatedSingleScriptDraftExpiry(
  previousScript: ScriptDefinition | null | undefined,
  nextScript: ScriptDefinition | null | undefined,
  returnedRawExpiry: string | undefined,
  scriptCount = 1,
): { import_draft_expires_at?: string } {
  const returnedExpiry = returnedRawExpiry?.trim() || undefined;
  if (scriptCount <= 1) {
    if (returnedExpiry) {
      return { import_draft_expires_at: returnedExpiry };
    }
    if (
      scriptHasImportAttestation(previousScript) &&
      !scriptHasImportAttestation(nextScript)
    ) {
      return { import_draft_expires_at: undefined };
    }
    return {};
  }
  return returnedExpiry ? { import_draft_expires_at: returnedExpiry } : {};
}

const STORAGE_STATE_NOT_KEPT =
  "The recorder could not keep this login state, so it cannot be reused.";

// hostFilterList is a profile's host filter without blank entries.
function hostFilterList(hosts?: string[]): string[] {
  return (hosts || []).map((host) => host.trim()).filter(Boolean);
}

function parseHostList(value: string): string[] {
  return value
    .split(/[\s,]+/)
    .map((host) => host.trim())
    .filter(Boolean);
}

// confidenceTone buckets a 0..1 correlation confidence for badge styling.
// >=0.8 is auto-applicable in the engine; the UI mirrors that threshold.
function confidenceTone(confidence?: number): "high" | "medium" | "low" | null {
  if (typeof confidence !== "number") return null;
  if (confidence >= 0.8) return "high";
  if (confidence >= 0.6) return "medium";
  return "low";
}

function safeRecordingFileName(name?: string): string {
  return (
    (name || "recording")
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-|-$/g, "") || "recording"
  );
}

function recordingLooksSalesforce(session: RecordingSession): boolean {
  const text = [
    session.base_url,
    ...(session.requests || []).flatMap((req) => [
      req.host,
      req.url,
      req.path,
      req.content_type,
    ]),
  ]
    .join(" ")
    .toLowerCase();
  return [
    "salesforce.com",
    ".force.com",
    "lightning.force",
    "/aura",
    "agentforce",
    "mulesoft",
    "anypoint",
  ].some((signal) => text.includes(signal));
}

const PROXY_SETUP_STORAGE_KEY = "apexload.recording.proxySetupOpen";

function readProxySetupPreference(): boolean | null {
  if (typeof window === "undefined") return null;
  try {
    const value = window.localStorage.getItem(PROXY_SETUP_STORAGE_KEY);
    if (value === "open" || value === "true") return true;
    if (value === "collapsed" || value === "false") return false;
    return null;
  } catch {
    return null;
  }
}

function writeProxySetupPreference(open: boolean): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(
      PROXY_SETUP_STORAGE_KEY,
      open ? "open" : "collapsed",
    );
  } catch {
    // Storage unavailable (private mode or disabled); keep in-memory state.
  }
}

function isWindowsClientOS(): boolean {
  if (typeof navigator === "undefined") return false;
  const uaDataPlatform = (
    navigator as Navigator & { userAgentData?: { platform?: string } }
  ).userAgentData?.platform;
  if (typeof uaDataPlatform === "string" && uaDataPlatform.trim()) {
    return /\bwin/i.test(uaDataPlatform);
  }
  return /\bwin/i.test(
    `${navigator.userAgent || ""} ${navigator.platform || ""}`,
  );
}

function uniqueSessionWarnings(warnings?: string[]): string[] {
  if (!warnings?.length) return [];
  const seen = new Set<string>();
  const unique: string[] = [];
  for (const warning of warnings) {
    const trimmed = warning.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    unique.push(trimmed);
  }
  return unique;
}

function mergeRecordingSession(
  previous: RecordingSession | null,
  next: RecordingSession,
): RecordingSession {
  const incoming = next.requests || [];
  if (!previous || previous.id !== next.id) {
    return { ...next, requests: incoming };
  }
  // A session omits open_transactions once none is open.
  const current = { ...next, open_transactions: next.open_transactions ?? [] };
  if (incoming.length === 0) {
    return { ...previous, ...current, requests: previous.requests || [] };
  }
  const bySeq = new Map<number, RecordedRequest>();
  (previous.requests || []).forEach((req) => bySeq.set(req.seq, req));
  incoming.forEach((req) => bySeq.set(req.seq, req));
  return {
    ...previous,
    ...current,
    requests: Array.from(bySeq.values()).sort((a, b) => a.seq - b.seq).slice(-20),
  };
}

function isStoredScriptLike(value: unknown): value is StoredScript {
  const candidate = value as Partial<StoredScript> | null | undefined;
  return (
    !!candidate &&
    typeof candidate === "object" &&
    typeof candidate.id === "string" &&
    candidate.id.trim() !== "" &&
    typeof candidate.name === "string" &&
    typeof candidate.protocol === "string"
  );
}

function isScriptDefinitionLike(value: unknown): value is ScriptDefinition {
  const candidate = value as Partial<ScriptDefinition> | null | undefined;
  return (
    !!candidate &&
    typeof candidate === "object" &&
    typeof candidate.name === "string" &&
    typeof candidate.protocol === "string" &&
    (Array.isArray(candidate.actions) ||
      Array.isArray(candidate.init) ||
      Array.isArray(candidate.teardown))
  );
}

function recorderImportStoredScript(
  result?: RecorderImportResult | null,
): StoredScript | null {
  const script = result?.script as unknown;
  return isStoredScriptLike(script) ? script : null;
}

function recorderImportReviewScript(
  result?: RecorderImportResult | null,
): ScriptDefinition | null {
  const script = result?.script as unknown;
  if (isStoredScriptLike(script)) {
    return script.script || null;
  }
  return isScriptDefinitionLike(script) ? script : null;
}

// Whether this browser can record through the controller's HTTP proxy, and
// why not. reason is operator-facing; reason_code is what the studio words.
interface RecorderProxyAvailability {
  available: boolean;
  running?: boolean;
  reason_code?: string;
  reason?: string;
  private_targets_allowed?: boolean;
}

// The notice for a recording list some controllers did not answer.
function partialBrowserRecordingListMessage(
  failed: BrowserRecorderPeerFailure[],
): string {
  const known = failed.filter((failure) => failure.slot >= 0);
  const unslotted = failed.filter((failure) => failure.slot < 0);
  const leaseUnreadable = unslotted.some(
    (failure) => failure.reason === "lease_state_unavailable",
  );
  const registryUnreadable = unslotted.some(
    (failure) => failure.reason !== "lease_state_unavailable",
  );
  const parts: string[] = [];
  if (known.length > 0) {
    const names = known.map((failure) =>
      failure.controller_id
        ? `slot ${failure.slot} (${failure.controller_id})`
        : `slot ${failure.slot}`,
    );
    const list =
      names.length === 1
        ? names[0]
        : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
    parts.push(
      known.length === 1
        ? `the controller in ${list} did not respond`
        : `the controllers in ${list} did not respond`,
    );
  }
  if (registryUnreadable) {
    parts.push("the list of controllers could not be read");
  }
  if (leaseUnreadable) {
    parts.push("which controllers hold a slot could not be read");
  }
  if (parts.length === 0) {
    parts.push("a controller did not respond");
  }
  return `Some browser recordings may be missing: ${parts.join(", and ")}. Retrying…`;
}

interface RecorderStatus {
  proxy_addr?: string;
  proxy?: RecorderProxyAvailability;
  local_client?: boolean;
  proxy_auth_token?: string;
  ca_cert_path?: string;
  active?: {
    id: string;
    name: string;
    status: string;
    request_count: number;
    started_at: string;
  } | null;
  browser?: {
    availability: BrowserRecorderAvailability;
    active?: { id: string; name: string; status: string } | null;
    install?: { status: string; error?: string };
  };
}

interface RecordingAgentChecksum {
  algorithm?: string;
  filename?: string;
  sha256?: string;
}

const MISSING_BROWSER_RECORDER_CAPABILITY: BrowserRecorderAvailability = {
  available: false,
  code: "not_supported",
  reason: "controller does not expose browser recording endpoints",
};
const DEFAULT_BRIDGE_ORIGIN = "http://127.0.0.1:27777";
const DEFAULT_RECORDING_AGENT_DOWNLOAD_PATH =
  "/api/v1/downloads/recording-agent/latest";
const BRIDGE_PAIRING_TOKEN_BYTES = 24;
const RECORDING_AGENT_COMMAND = "apexload-record-agent";

function generateBridgePairingToken(): string {
  const cryptoObj =
    typeof globalThis !== "undefined" ? globalThis.crypto : undefined;
  if (cryptoObj?.getRandomValues) {
    const bytes = new Uint8Array(BRIDGE_PAIRING_TOKEN_BYTES);
    cryptoObj.getRandomValues(bytes);
    return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join(
      "",
    );
  }
  if (cryptoObj?.randomUUID) {
    return cryptoObj.randomUUID().replace(/-/g, "");
  }
  throw new Error(
    "Secure browser crypto is required to generate a pairing token",
  );
}

// The pairing token lives for this tab, so an agent started with it still
// pairs after the studio reloads or is opened again. Regenerate replaces it.
const BRIDGE_PAIRING_TOKEN_SESSION_KEY = "apexload.recorder.pairingToken";
const BRIDGE_PAIRING_TOKEN_PATTERN = /^[0-9a-f]{32,128}$/;

function rememberBridgePairingToken(token: string): void {
  try {
    window.sessionStorage.setItem(BRIDGE_PAIRING_TOKEN_SESSION_KEY, token);
  } catch {
    // Storage blocked: the token still works until this page reloads.
  }
}

function initialBridgePairingToken(): string {
  try {
    const remembered = window.sessionStorage.getItem(BRIDGE_PAIRING_TOKEN_SESSION_KEY);
    if (remembered && BRIDGE_PAIRING_TOKEN_PATTERN.test(remembered)) return remembered;
  } catch {
    // Storage blocked: generate a token for this page.
  }
  try {
    const token = generateBridgePairingToken();
    rememberBridgePairingToken(token);
    return token;
  } catch {
    return "";
  }
}

function browserRecorderInstallRetryable(
  availability: BrowserRecorderAvailability | null,
  installState: { status: string; error?: string } | null,
): boolean {
  if (!installState || installState.status === "installed") {
    return false;
  }
  const code = availability?.code?.trim();
  if (code === "browsers_not_installed") {
    return true;
  }
  if (
    code &&
    [
      "display_missing",
      "production_disabled",
      "disabled",
      "not_supported",
    ].includes(code)
  ) {
    return false;
  }
  const reason = availability?.reason || "";
  const normalizedReason = reason.toLowerCase();
  return ![
    "no display detected",
    "production mode",
    "disabled via",
    "does not expose browser recording endpoints",
  ].some((blockingReason) => normalizedReason.includes(blockingReason));
}

function browserRecorderInstallTone(
  status: string,
): "info" | "success" | "error" {
  if (status === "failed") return "error";
  if (status === "installed") return "success";
  return "info";
}

function browserRecorderInstallLabel(status: string): string {
  switch (status) {
    case "failed":
      return "Recording browser install failed";
    case "installed":
      return "Recording browser install completed";
    case "installing":
      return "Recording browser install is running";
    default:
      return `Recording browser install: ${status}`;
  }
}

function currentDashboardOrigin(): string {
  if (
    typeof window === "undefined" ||
    !window.location.origin ||
    window.location.origin === "null"
  ) {
    return "https://your-apexload-controller.example";
  }
  return window.location.origin;
}

function bridgeAllowedDashboardOrigins(): string[] {
  const origin = currentDashboardOrigin();
  const origins = new Set([origin]);
  try {
    const url = new URL(origin);
    if (url.hostname === "127.0.0.1") {
      origins.add(
        `${url.protocol}//localhost${url.port ? `:${url.port}` : ""}`,
      );
    } else if (url.hostname === "localhost") {
      origins.add(
        `${url.protocol}//127.0.0.1${url.port ? `:${url.port}` : ""}`,
      );
    }
  } catch {
    // Keep the primary origin if parsing fails.
  }
  return Array.from(origins);
}

function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`;
}

function bridgeListenAddress(bridgeOrigin: string): string {
  try {
    const url = new URL(bridgeOrigin);
    return url.host || DEFAULT_BRIDGE_ORIGIN.replace(/^https?:\/\//i, "");
  } catch {
    return (
      bridgeOrigin
        .replace(/^https?:\/\//i, "")
        .replace(/\/+$/, "")
        .trim() || DEFAULT_BRIDGE_ORIGIN.replace(/^https?:\/\//i, "")
    );
  }
}

// Whether the paired agent is a different build from this controller. They
// share the conversion and import-review code, so a mismatch can explain odd
// behavior; builds are compared by commit, which both health answers carry.
function recordingAgentBuildNotice(
  agent: { version?: string; display_version?: string; commit?: string },
  controller: { version?: string; display_version?: string; commit?: string },
): string {
  const agentCommit = (agent.commit || "").trim();
  const controllerCommit = (controller.commit || "").trim();
  if (!agentCommit || !controllerCommit || agentCommit === controllerCommit) return "";
  let agentLabel = agent.display_version || agent.version || agentCommit;
  let controllerLabel = controller.display_version || controller.version || controllerCommit;
  // Same version, different commits: the commits are what tell them apart.
  if (agentLabel === controllerLabel) {
    agentLabel = `${agentLabel}, commit ${agentCommit}`;
    controllerLabel = `${controllerLabel}, commit ${controllerCommit}`;
  }
  return `This Recording Agent (${agentLabel}) is a different build from this controller (${controllerLabel}). If recording, conversion or saving misbehaves, disconnect, download the agent again and restart it. If this note stays after that, the controller's agent download is out of date; tell your administrator.`;
}

// The agent runs from the folder its download was extracted into, which is
// not on PATH: ./name on macOS and Linux, .\name.exe in Windows PowerShell.
function recordingAgentExecutable(platform: string): string {
  return platform.toLowerCase().startsWith("windows")
    ? `.\\${RECORDING_AGENT_COMMAND}.exe`
    : `./${RECORDING_AGENT_COMMAND}`;
}

function bridgeRecordAgentCommand(bridgeOrigin: string, platform = ""): string {
  const parts = [
    recordingAgentExecutable(platform),
    "--addr",
    bridgeListenAddress(bridgeOrigin),
    "--token-stdin",
  ];
  for (const origin of bridgeAllowedDashboardOrigins()) {
    parts.push("--allow-origin", shellQuote(origin));
  }
  return parts.join(" ");
}

function recordingAgentDownloadConfig(): { url: string; managed: boolean } {
  const env = import.meta.env?.VITE_APEXLOAD_RECORDING_AGENT_DOWNLOAD_URL;
  if (typeof env === "string" && env.trim()) {
    return { url: env.trim(), managed: false };
  }
  return {
    url: `${trimTrailingSlash(API_ORIGIN)}${DEFAULT_RECORDING_AGENT_DOWNLOAD_PATH}`,
    managed: true,
  };
}

// Requests the proxy blocked for their target, in words for the author.
function proxyRejectionSummary(session: RecordingSession): string {
  const count = session.rejected_requests ?? 0;
  const host = session.last_rejected_host?.trim();
  const what = count === 1 ? "1 request was" : `${count} requests were`;
  return `${what} blocked because ${host ? `${host} is` : "the target is"} a private or internal address; ${count === 1 ? "it was" : "they were"} not recorded.`;
}

// How long a proxy recording may stay empty before the studio suggests the
// browser is not using the proxy.
const PROXY_QUIET_HINT_MS = 20_000;

// The author-facing words for a proxy this browser cannot record through;
// the operator's cause goes under "Details for administrators".
function proxyUnavailableExplanation(
  availability: RecorderProxyAvailability | null,
): { summary: string; details: string } | null {
  if (!availability || availability.available) return null;
  const summary =
    availability.reason_code === "loopback_only"
      ? "HTTP proxy recording isn't available here: this controller's proxy only accepts browsers on its own host, so recording uses browser actions."
      : "HTTP proxy recording isn't available on this controller, so recording uses browser actions.";
  return { summary, details: availability.reason?.trim() || "" };
}

function bridgeUnreachableMessage(error: any, bridgeOrigin: string): string {
  const message = error?.message || "";
  if (
    error instanceof TypeError ||
    /failed to fetch|networkerror/i.test(message)
  ) {
    return `Could not reach ${bridgeOrigin}. Confirm ${RECORDING_AGENT_COMMAND} is running; if this dashboard is served over HTTPS, the browser may also be blocking localhost private-network access.`;
  }
  return "";
}

function bridgePairingErrorMessage(error: any, bridgeOrigin: string): string {
  const unreachable = bridgeUnreachableMessage(error, bridgeOrigin);
  if (unreachable) return unreachable;
  const message = error?.message || "";
  // Repeated refusals lock pairing from this browser for a minute; the usual
  // cause is an agent started with another token.
  if (error?.status === 429 || /too many invalid .*pairing attempts/i.test(message)) {
    return `Too many failed pairing attempts. Wait a minute, check that the Recording Agent at ${bridgeOrigin} was started with the pairing token shown here, then click Connect.`;
  }
  // Pairing answers 401 once the agent's pairing window has closed, or for a
  // token it was not started with; both are fixed by starting it again.
  if (/pairing token has expired/i.test(message)) {
    return `The Recording Agent at ${bridgeOrigin} is no longer accepting new pairings. Stop it with Ctrl-C, run the command above again and paste the pairing token shown here.`;
  }
  if (error?.status === 401 || /token is missing or invalid/i.test(message)) {
    return `The Recording Agent at ${bridgeOrigin} was started with a different pairing token. Stop it with Ctrl-C, run the command above again and paste the pairing token shown here.`;
  }
  return message || "Failed to pair with the Recording Agent";
}

// A paired agent answers 401 once it no longer knows this connection: it was
// restarted, or the paired session expired. Pairing again fixes both, and
// pairing says if the agent itself needs restarting.
function bridgeConnectionRejected(error: any): boolean {
  return error?.status === 401 || /token is missing or invalid|pairing session is invalid or expired/i.test(error?.message || "");
}

function bridgeConnectionErrorMessage(error: any, bridgeOrigin: string): string {
  const unreachable = bridgeUnreachableMessage(error, bridgeOrigin);
  if (unreachable) return unreachable;
  if (bridgeConnectionRejected(error)) {
    return `The Recording Agent at ${bridgeOrigin} no longer accepts this connection: it was restarted or the connection expired. Click Connect to pair again.`;
  }
  return error?.message || `The Recording Agent at ${bridgeOrigin} is not responding`;
}

function bridgeVerificationErrorMessage(
  error: any,
  bridgeOrigin: string,
): string {
  const message = error?.message || "";
  if (
    error instanceof TypeError ||
    /failed to fetch|networkerror/i.test(message)
  ) {
    return `APEX Load Recording Agent is not reachable at ${bridgeOrigin}. Download and run the agent command, then click Connect. If this dashboard is served over HTTPS, the browser may also be blocking localhost private-network access.`;
  }
  return (
    message || `APEX Load Recording Agent is not reachable at ${bridgeOrigin}`
  );
}

function copyTextWithSelectionFallback(text: string): boolean {
  if (typeof document === "undefined" || !document.body) return false;
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.left = "-9999px";
  textarea.style.top = "0";
  document.body.appendChild(textarea);
  textarea.focus();
  textarea.select();
  try {
    return document.execCommand?.("copy") === true;
  } catch {
    return false;
  } finally {
    document.body.removeChild(textarea);
  }
}

async function writeClipboardText(text: string): Promise<void> {
  let clipboardError: unknown;
  try {
    const clipboard =
      typeof navigator !== "undefined" ? navigator.clipboard : undefined;
    if (clipboard?.writeText) {
      await clipboard.writeText(text);
      return;
    }
  } catch (error) {
    clipboardError = error;
  }
  if (copyTextWithSelectionFallback(text)) return;
  if (clipboardError instanceof Error) {
    throw new Error(
      "Clipboard is blocked in this browser. Select the terminal command and press Cmd+C or Ctrl+C.",
    );
  }
  throw new Error("Clipboard access is not available in this browser");
}

interface RecordingStudioProps {
  activeProject?: Project | null;
  // Destination folder for saved recordings, matching the import surfaces. A
  // recording started while a folder is open belongs in that folder.
  folderId?: string | null;
  destinationControl?: ReactNode;
  onImported?: (result: ImportedSaveResult) => void;
  onEdit?: (script: ScriptDefinition) => void;
  /** The recording method, when the page holds it (to route it). */
  method?: ScriptsRecordMethod;
  /** byUser is false when the studio changes the method itself. */
  onMethodChange?: (
    method: ScriptsRecordMethod,
    choice: { byUser: boolean },
  ) => void;
  /** Active or reviewed recording session ID, when held by the route. */
  sessionId?: string | null;
  onSessionChange?: (sessionId: string | null) => void;
  hidden?: boolean;
  onClose?: () => void;
  onOperationBusyChange?: (busy: boolean) => void;
}

export default function RecordingStudio({
  activeProject,
  folderId,
  destinationControl,
  onImported,
  onEdit,
  onClose,
  onOperationBusyChange,
  method,
  onMethodChange,
  sessionId,
  onSessionChange,
  hidden = false,
}: RecordingStudioProps) {
  const [internalRecordingMode, setInternalRecordingMode] =
    useState<ScriptsRecordMethod>("browser");
  const recordingMode = method ?? internalRecordingMode;
  const setRecordingMode = useCallback(
    (nextMode: ScriptsRecordMethod, byUser = true) => {
      if (onMethodChange) onMethodChange(nextMode, { byUser });
      else setInternalRecordingMode(nextMode);
    },
    [onMethodChange],
  );
  const [browserURLError, setBrowserURLError] = useState('');
  const browserURLRef = useRef<HTMLInputElement>(null);
  const api = useRecordingApi();
  const navigationGuardRunner = useNavigationGuardRunner();
  const studioRootRef = useRef<HTMLDivElement | null>(null);
  const studioActiveRef = useRef(true);
  useEffect(() => {
    studioActiveRef.current = true;
    const hostNode = studioRootRef.current;
    const wasConnected = Boolean(hostNode?.isConnected);
    return () => {
      if (wasConnected && hostNode?.isConnected) return;
      studioActiveRef.current = false;
    };
  }, []);
  const sourceSecretSessions = useSourceSecretSessionLifecycle(
    api.discardImportSecretSession,
    { hostRef: studioRootRef },
  );
  const [sessions, setSessions] = useState<RecordingSession[]>([]);
  const [activeSession, setActiveSession] = useState<RecordingSession | null>(
    null,
  );
  const [certificateFormatView, setCertificateFormatView] = useState<
    "crt" | "pem"
  >("crt");
  const [proxyPlatformView, setProxyPlatformView] = useState<
    "macos" | "windows"
  >("macos");
  const [proxyAddr, setProxyAddr] = useState("");
  const [proxyAuthToken, setProxyAuthToken] = useState("");
  const [proxyPasswordRevealed, setProxyPasswordRevealed] = useState(false);
  const [caCertPath, setCaCertPath] = useState("");
  const [proxyAvailability, setProxyAvailability] =
    useState<RecorderProxyAvailability | null>(null);
  // Whether the last recorder status poll failed.
  const [recorderStatusFailed, setRecorderStatusFailed] = useState(false);
  // Whether this browser runs on the controller's host; null until known.
  const [localClient, setLocalClient] = useState<boolean | null>(null);
  const [macOSNetworkService, setMacOSNetworkService] = useState(
    DEFAULT_MACOS_NETWORK_SERVICE,
  );
  const [sessionName, setSessionName] = useState("");
  const [includeHosts, setIncludeHosts] = useState("");
  const [excludeHosts, setExcludeHosts] = useState("");
  const [captureCookies, setCaptureCookies] = useState(false);
  const [scrubSensitive, setScrubSensitive] = useState(false);
  const userChangedCaptureCookiesRef = useRef(false);
  const userChangedScrubRef = useRef(false);
  // The project recording profile recordings started here apply.
  const [recordingProfileId, setRecordingProfileId] = useState("");
  const [recordingProfileLevel, setRecordingProfileLevel] = useState<
    "url" | "html" | undefined
  >(undefined);
  // The selected profile, to show the host filters it adds to the form's.
  const [recordingProfile, setRecordingProfile] = useState<
    RecordingProfile | undefined
  >(undefined);
  const selectRecordingProfile = useCallback(
    (id: string, profile?: RecordingProfile) => {
      setRecordingProfileId(id);
      setRecordingProfile(id ? profile : undefined);
      setRecordingProfileLevel(profile?.http_script_level || undefined);
      if (!userChangedCaptureCookiesRef.current) {
        setCaptureCookies(profile?.capture_cookies === true);
      }
      if (!userChangedScrubRef.current) {
        setScrubSensitive(profile?.scrub_sensitive === true);
      }
    },
    [],
  );
  const [feedback, setFeedback] = useState("");
  const [feedbackType, setFeedbackType] = useState<"success" | "error">(
    "success",
  );
  const {
    selectedSession, selectedRequest, requestDraft, setRequestDraft,
    selectSession, selectRequest, clearSelection, getSelectedSessionId, beginRequestUpdate, acceptRequestUpdate, isRequestUpdateCurrent, isRequestUpdating, finishRequestUpdate,
  } = useRecordingRequestSelection(
    JSON.stringify([activeProject?.id, api.browserRecorderRequestScope]),
    { hostRef: studioRootRef },
  );
  const selectedSessionRef = useRef(selectedSession);
  selectedSessionRef.current = selectedSession;
  const requestTableRef = useRef<HTMLDivElement | null>(null);
  const selectedRequests = selectedSession?.requests || [];
  const virtualizeSelectedRequests = selectedRequests.length > 100;
  const selectedRequestVirtualizer = useVirtualizer({
    count: selectedRequests.length,
    getScrollElement: () => requestTableRef.current,
    estimateSize: () => 42,
    overscan: 12,
    enabled: virtualizeSelectedRequests,
  });
  const selectedRequestVirtualRows = virtualizeSelectedRequests
    ? selectedRequestVirtualizer.getVirtualItems()
    : [];
  const selectedRequestPaddingTop = selectedRequestVirtualRows[0]?.start || 0;
  const selectedRequestPaddingBottom = selectedRequestVirtualRows.length > 0
    ? Math.max(0, selectedRequestVirtualizer.getTotalSize() - selectedRequestVirtualRows[selectedRequestVirtualRows.length - 1].end)
    : 0;
  const [showSetup, setShowSetup] = useState(false);
  const proxySetupInitializedRef = useRef(false);
  const proxySetupUserToggledRef = useRef(false);
  useEffect(() => {
    setProxyPasswordRevealed(false);
  }, [proxyAuthToken]);
  const [parameterizeInputs, setParameterizeInputs] = useState(false);
  const [httpVersionMode, setHTTPVersionMode] =
    useState<HTTPVersionImportMode>("upgrade");
  const [convertedOptionsSnapshot, setConvertedOptionsSnapshot] = useState<
    string | null
  >(null);
  const [browserAvailability, setBrowserAvailability] =
    useState<BrowserRecorderAvailability | null>(null);
  const [browserSessions, setBrowserSessions] = useState<
    BrowserRecorderSession[]
  >([]);
  // Controllers that did not answer the last recording list; their
  // recordings are missing from it (scale-out only).
  const [browserListFailedControllers, setBrowserListFailedControllers] =
    useState<BrowserRecorderPeerFailure[] | null>(null);
  // The last browser recording list request failed outright; the studio
  // keeps showing the last list it loaded.
  const [browserListUnavailable, setBrowserListUnavailable] = useState(false);
  const normalizedPropSessionId = sessionId?.trim() || null;
  const initialMethod: ScriptsRecordMethod = method ?? "browser";
  const [browserPanelSessionId, setBrowserPanelSessionId] = useState<
    string | null
  >(() => (initialMethod === "browser" ? normalizedPropSessionId : null));
  const [browserPanelState, setBrowserPanelState] = useState<{
    sessionId: string;
    status: BrowserRecorderSession["status"] | null;
    loadError: string;
  } | null>(null);
  const [deviceCaptureStage, setDeviceCaptureStage] = useState<
    "setup" | "capture" | "review"
  >("setup");
  const [proxySessionsLoadedScope, setProxySessionsLoadedScope] = useState<
    string | null
  >(null);
  const restoredBrowserSessionRef = useRef<string | null>(
    initialMethod === "browser" ? normalizedPropSessionId : null,
  );
  const pendingRestoreRef = useRef<{
    method: ScriptsRecordMethod;
    sessionId: string;
    inFlight: boolean;
  } | null>(
    initialMethod === "proxy" && normalizedPropSessionId
      ? { method: "proxy", sessionId: normalizedPropSessionId, inFlight: false }
      : null,
  );
  const lastReportedSessionRef = useRef<string | null | undefined>(
    normalizedPropSessionId,
  );
  const prevPropSessionRef = useRef<string | null>(normalizedPropSessionId);
  const prevPropMethodRef = useRef<ScriptsRecordMethod>(recordingMode);
  const clearedStaleSessionRef = useRef<string | null>(null);
  const recordingModeRef = useRef(recordingMode);
  recordingModeRef.current = recordingMode;
  const normalizedPropSessionRef = useRef(normalizedPropSessionId);
  normalizedPropSessionRef.current = normalizedPropSessionId;
  const restoreRequestIdRef = useRef(0);
  const [browserStartInProgress, setBrowserStartInProgress] = useState(false);
  const [browserName, setBrowserName] = useState("");
  const [browserStartScheme, setBrowserStartScheme] = useState<HttpURLScheme>(
    DEFAULT_HTTP_URL_SCHEME,
  );
  const [browserStartAddress, setBrowserStartAddress] = useState("");
  const [browserCaptureHAR, setBrowserCaptureHAR] = useState(true);
  const [browserDevice, setBrowserDevice] = useState("");
  const [browserInitialSection, setBrowserInitialSection] = useState<
    "actions" | "init" | "teardown"
  >("actions");
  const [browserDevices, setBrowserDevices] = useState<
    { name: string; platform: string }[]
  >([]);
  const [browserScreenshots, setBrowserScreenshots] = useState(false);
  const [browserWSPayloads, setBrowserWSPayloads] = useState(false);
  const [browserDisableQUIC, setBrowserDisableQUIC] = useState(false);
  // The saved login state (its storage_state_path) a recording starts with.
  const [browserStorageState, setBrowserStorageState] = useState("");
  const [storageStates, setStorageStates] = useState<
    BrowserRecorderStorageState[]
  >([]);
  // Whether this recorder lists saved login states; null until it answers.
  const [storageStatesListed, setStorageStatesListed] = useState<
    boolean | null
  >(null);
  const [storageStateSavingId, setStorageStateSavingId] = useState<
    string | null
  >(null);
  const [browserIncludeHosts, setBrowserIncludeHosts] = useState("");
  const [browserExcludeHosts, setBrowserExcludeHosts] = useState("");
  const [browserSidebar, setBrowserSidebar] = useState(true);
  // Hover steps are opt-in for each recording.
  const [browserCaptureHovers, setBrowserCaptureHovers] = useState(false);
  const [browserOptionsOpen, setBrowserOptionsOpen] = useState(false);
  const [rightRailCollapsed, setRightRailCollapsed] = useState(
    () => readStoredString(RECORDING_RIGHT_RAIL_COLLAPSED_KEY) === "true",
  );
  const toggleRightRailCollapsed = useCallback(() => {
    setRightRailCollapsed((previous) => {
      const next = !previous;
      writeStoredString(RECORDING_RIGHT_RAIL_COLLAPSED_KEY, String(next));
      return next;
    });
  }, []);
  const [selectedHelpField, setSelectedHelpField] =
    useState<string | null>(null);
  const [deviceCaptureSummary, setDeviceCaptureSummary] =
    useState<DeviceCaptureDetailsSummary | null>(null);
  const [detailsFocusTrigger, setDetailsFocusTrigger] = useState(0);
  const [helpFocusTrigger, setHelpFocusTrigger] = useState(0);
  const handleSelectHelpField = useCallback((fieldId: RecordingHelpFieldId | string) => {
    setSelectedHelpField(fieldId);
    setHelpFocusTrigger((count) => count + 1);
  }, []);
  const handleClearHelpField = useCallback(() => {
    setSelectedHelpField(null);
  }, []);
  useEffect(() => {
    const root = studioRootRef.current;
    if (!root) return;
    const handleWorkspaceTopicInteraction = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Element)) return;
      if (target.closest('[data-testid="recording-right-rail"], [aria-modal="true"]')) return;
      const host = target.closest<HTMLElement>('[data-help-topic]');
      const key = host?.dataset.helpTopic?.trim();
      if (key) {
        setSelectedHelpField(key);
      }
    };
    root.addEventListener('focusin', handleWorkspaceTopicInteraction);
    root.addEventListener('click', handleWorkspaceTopicInteraction);
    return () => {
      root.removeEventListener('focusin', handleWorkspaceTopicInteraction);
      root.removeEventListener('click', handleWorkspaceTopicInteraction);
    };
  }, []);
  const [selectedBrowserStepSummary, setSelectedBrowserStepSummary] =
    useState<SelectedRecordingStepSummary | null>(null);
  const handleBrowserStepSelected = useCallback(() => {
    setDetailsFocusTrigger((count) => count + 1);
  }, []);
  const [browserConversionOptions, setBrowserConversionOptions] = useState<{
    alsoCreateHTTP: boolean;
    httpScriptLevel: "url" | "html";
  }>({ alsoCreateHTTP: false, httpScriptLevel: "url" });
  const [deviceIncludeHosts, setDeviceIncludeHosts] = useState<string[]>([]);
  const [resolvedFolderName, setResolvedFolderName] = useState<string | null>(
    null,
  );
  const [installState, setInstallState] = useState<{
    status: string;
    error?: string;
  } | null>(null);
  const [bridgeOrigin, setBridgeOrigin] = useState(DEFAULT_BRIDGE_ORIGIN);
  const [bridgeToken, setBridgeToken] = useState(initialBridgePairingToken);
  const [bridgeTokenRevealed, setBridgeTokenRevealed] = useState(false);
  const [bridgePairing, setBridgePairing] = useState(false);
  const [bridgeVerifying, setBridgeVerifying] = useState(false);
  const [bridgeStatus, setBridgeStatus] = useState("");
  const [agentBuildNotice, setAgentBuildNotice] = useState("");
  const [bridgeStatusTone, setBridgeStatusTone] = useState<
    "info" | "success" | "error"
  >("info");
  const [recordingAgentPlatform, setRecordingAgentPlatform] = useState("");
  const [recordingAgentPlatformDetecting, setRecordingAgentPlatformDetecting] =
    useState(true);
  const [recordingAgentIntelMac, setRecordingAgentIntelMac] = useState(false);
  const [recordingAgentChecksum, setRecordingAgentChecksum] =
    useState<RecordingAgentChecksum | null>(null);
  const [recordingAgentChecksumStatus, setRecordingAgentChecksumStatus] =
    useState("");
  const convertTask = useAsyncTask<RecorderImportResult>();
  const convertResultRef = useRef<HTMLDivElement | null>(null);
  const salesforceTask = useAsyncTask<SalesforceImportResult>();
  const [convertedSourceMeta, setConvertedSourceMeta] = useState<{
    sessionId: string;
    sessionName: string;
    baseUrl?: string;
    revision: number;
  } | null>(null);
  const convertedSourceMetaRef = useRef(convertedSourceMeta);
  convertedSourceMetaRef.current = convertedSourceMeta;
  const [salesforceSourceMeta, setSalesforceSourceMeta] = useState<{
    sessionId: string;
    sessionName: string;
    baseUrl?: string;
    revision: number;
  } | null>(null);
  const salesforceSourceMetaRef = useRef(salesforceSourceMeta);
  salesforceSourceMetaRef.current = salesforceSourceMeta;
  const [unselectedProxySessionId, setUnselectedProxySessionId] = useState<
    string | null
  >(null);
  const unselectedProxySessionIdRef = useRef(unselectedProxySessionId);
  unselectedProxySessionIdRef.current = unselectedProxySessionId;
  const activeProxyTargetSessionId =
    selectedSession?.id ||
    unselectedProxySessionId ||
    convertedSourceMeta?.sessionId ||
    salesforceSourceMeta?.sessionId;
  const convertMatchesActiveSession = Boolean(
    convertTask.value &&
      (recorderImportReviewScript(convertTask.value) ||
        recorderImportStoredScript(convertTask.value)) &&
      (!activeProxyTargetSessionId ||
        convertedSourceMeta?.sessionId === activeProxyTargetSessionId),
  );
  const salesforceMatchesActiveSession = Boolean(
    salesforceTask.value &&
      (salesforceTask.value.script || salesforceTask.value.scripts?.[0]) &&
      (!activeProxyTargetSessionId ||
        salesforceSourceMeta?.sessionId === activeProxyTargetSessionId),
  );
  const {
    activeTab: activeProxyReviewTab,
    setActiveTab: setActiveProxyReviewTab,
    notifyConvertArrived: notifyProxyConvertArrived,
    notifySalesforceArrived: notifyProxySalesforceArrived,
    resetReviewTabs: resetProxyReviewTabs,
  } = useProxyRecordingReview({
    hasConvertResult: convertMatchesActiveSession,
    hasSalesforceResult: salesforceMatchesActiveSession,
  });
  const resetProxyReviewTabsRef = useRef(resetProxyReviewTabs);
  resetProxyReviewTabsRef.current = resetProxyReviewTabs;
  const [handedOffLane, setHandedOffLane] = useState<
    "converted" | "salesforce" | null
  >(null);
  const convertedCredentialReviewRef = useRef<SecretBindingReviewHandle | null>(
    null,
  );
  const salesforceCredentialReviewRef =
    useRef<SecretBindingReviewHandle | null>(null);
  const convertedParamReviewRef =
    useRef<ParameterizationReviewHandle | null>(null);
  const salesforceParamReviewRef =
    useRef<ParameterizationReviewHandle | null>(null);
  const [proxyScriptNamesBySession, setProxyScriptNamesBySession] = useState<
    Record<string, { draft: string; initial: string }>
  >({});
  const proxyScriptNamesBySessionRef = useRef(proxyScriptNamesBySession);
  proxyScriptNamesBySessionRef.current = proxyScriptNamesBySession;
  const activeProxyNameSessionKey =
    selectedSession?.id ||
    unselectedProxySessionId ||
    convertedSourceMeta?.sessionId ||
    salesforceSourceMeta?.sessionId ||
    "__default__";
  const convertedOwnerSessionKey =
    convertedSourceMeta?.sessionId || selectedSession?.id || "__default__";
  const proxyScriptName =
    proxyScriptNamesBySession[activeProxyNameSessionKey]?.draft ?? "";
  const initialProxyScriptName =
    proxyScriptNamesBySession[activeProxyNameSessionKey]?.initial ?? "";
  const setProxyScriptNameForSession = useCallback(
    (sessionKey: string | undefined | null, draft: string) => {
      const key = sessionKey || "__default__";
      setProxyScriptNamesBySession((prev) => ({
        ...prev,
        [key]: { draft, initial: prev[key]?.initial ?? "" },
      }));
    },
    [],
  );
  const seedProxyScriptNameForSession = useCallback(
    (
      sessionKey: string | undefined | null,
      draft: string,
      initial = draft,
    ) => {
      const key = sessionKey || "__default__";
      setProxyScriptNamesBySession((prev) => ({
        ...prev,
        [key]: { draft, initial },
      }));
    },
    [],
  );
  const clearProxyScriptNameForSession = useCallback(
    (sessionKey?: string | null) => {
      if (!sessionKey) {
        setProxyScriptNamesBySession({});
        return;
      }
      setProxyScriptNamesBySession((prev) => {
        if (!(sessionKey in prev)) return prev;
        const next = { ...prev };
        delete next[sessionKey];
        return next;
      });
    },
    [],
  );
  const [savedConvertedGeneration, setSavedConvertedGeneration] =
    useState<number | null>(null);
  const savedConvertedGenerationRef = useRef<number | null>(null);
  const updateSavedConvertedGeneration = useCallback((value: number | null) => {
    savedConvertedGenerationRef.current = value;
    setSavedConvertedGeneration(value);
  }, []);
  const [savedProxyScriptName, setSavedProxyScriptName] =
    useState<string | null>(null);
  const savedProxyScriptNameRef = useRef<string | null>(null);
  const updateSavedProxyScriptName = useCallback((value: string | null) => {
    savedProxyScriptNameRef.current = value;
    setSavedProxyScriptName(value);
  }, []);
  const [savedConvertedRecord, setSavedConvertedRecord] = useState<{
    generation: number;
    name: string;
    secretSignature: string | null;
    script: StoredScript;
  } | null>(null);
  const savedConvertedRecordRef = useRef<{
    generation: number;
    name: string;
    secretSignature: string | null;
    script: StoredScript;
  } | null>(null);
  const updateSavedConvertedRecord = useCallback(
    (
      next: {
        generation: number;
        name: string;
        secretSignature: string | null;
        script: StoredScript;
      } | null,
    ) => {
      savedConvertedRecordRef.current = next;
      setSavedConvertedRecord(next);
    },
    [],
  );
  const [savedSalesforceGeneration, setSavedSalesforceGeneration] =
    useState<number | null>(null);
  const savedSalesforceGenerationRef = useRef<number | null>(null);
  const updateSavedSalesforceGeneration = useCallback(
    (value: number | null) => {
      savedSalesforceGenerationRef.current = value;
      setSavedSalesforceGeneration(value);
    },
    [],
  );
  const [savedSalesforceRecord, setSavedSalesforceRecord] = useState<{
    generation: number;
    secretSignature: string | null;
    script: StoredScript;
  } | null>(null);
  const savedSalesforceRecordRef = useRef<{
    generation: number;
    secretSignature: string | null;
    script: StoredScript;
  } | null>(null);
  const updateSavedSalesforceRecord = useCallback(
    (
      next: {
        generation: number;
        secretSignature: string | null;
        script: StoredScript;
      } | null,
    ) => {
      savedSalesforceRecordRef.current = next;
      setSavedSalesforceRecord(next);
    },
    [],
  );
  const discardEpochRef = useRef(0);
  const [convertedParamResetEpoch, setConvertedParamResetEpoch] = useState(0);
  const [salesforceParamResetEpoch, setSalesforceParamResetEpoch] = useState(0);
  const sessionRevisionsRef = useRef<Record<string, number>>({});
  const [sessionRevisions, setSessionRevisions] = useState<
    Record<string, number>
  >({});
  const [unappliedParamPrompt, setUnappliedParamPrompt] = useState<{
    target: "converted" | "salesforce";
    count: number;
    applying: boolean;
    error: string | null;
  } | null>(null);
  const [pendingPostParamSaveTarget, setPendingPostParamSaveTarget] = useState<{
    target: "converted" | "salesforce";
    discardEpoch: number;
  } | null>(null);
  const convertedReviewGenerationRef = useRef(0);
  const salesforceReviewGenerationRef = useRef(0);
  const convertedConversionAttemptRef = useRef(0);
  const salesforceConversionAttemptRef = useRef(0);
  const [inFlightConvertedAttempt, setInFlightConvertedAttempt] = useState<{
    attemptId: number;
    sessionId: string;
    sourceGeneration: number;
  } | null>(null);
  const inFlightConvertedAttemptRef = useRef<{
    attemptId: number;
    sessionId: string;
    sourceGeneration: number;
  } | null>(null);
  const [inFlightSalesforceAttempt, setInFlightSalesforceAttempt] = useState<{
    attemptId: number;
    sessionId: string;
    sourceGeneration: number;
  } | null>(null);
  const inFlightSalesforceAttemptRef = useRef<{
    attemptId: number;
    sessionId: string;
    sourceGeneration: number;
  } | null>(null);
  const [convertedReviewGeneration, setConvertedReviewGeneration] = useState(0);
  const [salesforceReviewGeneration, setSalesforceReviewGeneration] =
    useState(0);
  const [convertedConfiguredCredentialReviewIdentity, setConvertedConfiguredCredentialReviewIdentity] =
    useState("");
  const [salesforceConfiguredCredentialReviewIdentity, setSalesforceConfiguredCredentialReviewIdentity] =
    useState("");
  const convertedCredentialReviewIdentity = `${convertedReviewGeneration}:${activeProject?.id || ""}`;
  const salesforceCredentialReviewIdentity = `${salesforceReviewGeneration}:${activeProject?.id || ""}`;
  const convertedProjectSecretsConfiguredForReview =
    convertedConfiguredCredentialReviewIdentity === convertedCredentialReviewIdentity;
  const salesforceProjectSecretsConfiguredForReview =
    salesforceConfiguredCredentialReviewIdentity === salesforceCredentialReviewIdentity;
  const advanceConvertedReviewGeneration = useCallback(() => {
    const next = convertedReviewGenerationRef.current + 1;
    convertedReviewGenerationRef.current = next;
    setConvertedReviewGeneration(next);
    const activeAttempt = inFlightConvertedAttemptRef.current;
    if (activeAttempt && activeAttempt.sourceGeneration !== next) {
      convertedConversionAttemptRef.current += 1;
      inFlightConvertedAttemptRef.current = null;
      setInFlightConvertedAttempt((prev) => (prev === null ? prev : null));
      if (
        convertedSourceRecordingSessionIDRef.current === activeAttempt.sessionId &&
        !convertedSourceMetaRef.current
      ) {
        convertedSourceRecordingSessionIDRef.current = null;
      }
    }
    savedConvertedRecordRef.current = null;
    setSavedConvertedRecord(null);
    convertedBatchSaveOperationRef.current = null;
    setPendingProxyBatchSave(false);
    return next;
  }, []);
  const advanceSalesforceReviewGeneration = useCallback(() => {
    const next = salesforceReviewGenerationRef.current + 1;
    salesforceReviewGenerationRef.current = next;
    setSalesforceReviewGeneration(next);
    const activeAttempt = inFlightSalesforceAttemptRef.current;
    if (activeAttempt && activeAttempt.sourceGeneration !== next) {
      salesforceConversionAttemptRef.current += 1;
      inFlightSalesforceAttemptRef.current = null;
      setInFlightSalesforceAttempt((prev) => (prev === null ? prev : null));
      if (
        salesforceSourceRecordingSessionIDRef.current === activeAttempt.sessionId &&
        !salesforceSourceMetaRef.current
      ) {
        salesforceSourceRecordingSessionIDRef.current = null;
      }
    }
    savedSalesforceRecordRef.current = null;
    setSavedSalesforceRecord(null);
    salesforceBatchSaveOperationRef.current = null;
    setPendingSalesforceBatchSave(false);
    return next;
  }, []);
  const convertedPreparedScriptRef = useRef<ScriptDefinition | null>(null);
  const salesforcePreparedScriptRef = useRef<ScriptDefinition | null>(null);
  // A conversion can be launched directly from any session card without
  // selecting that session in the request-detail panel. Keep provenance with
  // the review result instead of deriving it later from selectedSession.
  const convertedSourceRecordingSessionIDRef = useRef<string | null>(null);
  const salesforceSourceRecordingSessionIDRef = useRef<string | null>(null);
  const [convertedPreparedSecrets, setConvertedPreparedSecrets] =
    useState<PreparedSecretBindings | null>(null);
  const convertedPreparedSecretsRef = useRef<PreparedSecretBindings | null>(
    null,
  );
  const handleConvertedPreparedSecretsChange = useCallback(
    (next: PreparedSecretBindings | null) => {
      convertedPreparedSecretsRef.current = next;
      setConvertedPreparedSecrets(next);
    },
    [],
  );
  const [convertedSecretDestState, setConvertedSecretDestState] = useState<
    Record<string, RequirementDestinationState>
  >({});
  const convertedSecretDestStateRef = useRef<
    Record<string, RequirementDestinationState>
  >({});
  const handleConvertedSecretDestStateChange = useCallback(
    (next: Record<string, RequirementDestinationState>) => {
      convertedSecretDestStateRef.current = next;
      setConvertedSecretDestState(next);
    },
    [],
  );
  const [convertedConfiguredSecretsSeq, setConvertedConfiguredSecretsSeq] =
    useState(0);
  const convertedConfiguredSecretsSeqRef = useRef(0);
  const [salesforcePreparedSecrets, setSalesforcePreparedSecrets] =
    useState<PreparedSecretBindings | null>(null);
  const salesforcePreparedSecretsRef = useRef<PreparedSecretBindings | null>(
    null,
  );
  const handleSalesforcePreparedSecretsChange = useCallback(
    (next: PreparedSecretBindings | null) => {
      salesforcePreparedSecretsRef.current = next;
      setSalesforcePreparedSecrets(next);
    },
    [],
  );
  const [salesforceSecretDestState, setSalesforceSecretDestState] = useState<
    Record<string, RequirementDestinationState>
  >({});
  const salesforceSecretDestStateRef = useRef<
    Record<string, RequirementDestinationState>
  >({});
  const handleSalesforceSecretDestStateChange = useCallback(
    (next: Record<string, RequirementDestinationState>) => {
      salesforceSecretDestStateRef.current = next;
      setSalesforceSecretDestState(next);
    },
    [],
  );
  const [salesforceConfiguredSecretsSeq, setSalesforceConfiguredSecretsSeq] =
    useState(0);
  const salesforceConfiguredSecretsSeqRef = useRef(0);
  const [
    convertedParameterizationApplying,
    setConvertedParameterizationApplying,
  ] = useState(false);
  const convertedParameterizationApplyingRef = useRef(false);
  convertedParameterizationApplyingRef.current = convertedParameterizationApplying;
  const updateConvertedParameterizationApplying = useCallback((next: boolean) => {
    convertedParameterizationApplyingRef.current = next;
    setConvertedParameterizationApplying(next);
  }, []);
  const [
    salesforceParameterizationApplying,
    setSalesforceParameterizationApplying,
  ] = useState(false);
  const salesforceParameterizationApplyingRef = useRef(false);
  salesforceParameterizationApplyingRef.current = salesforceParameterizationApplying;
  const updateSalesforceParameterizationApplying = useCallback((next: boolean) => {
    salesforceParameterizationApplyingRef.current = next;
    setSalesforceParameterizationApplying(next);
  }, []);
  const [
    convertedCredentialActionInProgress,
    setConvertedCredentialActionInProgress,
  ] = useState(false);
  const [
    salesforceCredentialActionInProgress,
    setSalesforceCredentialActionInProgress,
  ] = useState(false);
  const convertedSaveInFlightRef = useRef<object | null>(null);
  const salesforceSaveInFlightRef = useRef<object | null>(null);
  const convertedCredentialActionTokenRef = useRef(0);
  const convertedCredentialActionInFlightRef = useRef<number | null>(null);
  const salesforceCredentialActionTokenRef = useRef(0);
  const salesforceCredentialActionInFlightRef = useRef<number | null>(null);
  const convertedBatchSaveOperationRef = useRef<{
    generation: number;
    projectId?: string;
    folderId: string | null;
    recordingSessionId: string;
    secretSignature: string;
    scriptName: string;
    operationId: string;
    uncertain: boolean;
    scripts?: ScriptDefinition[];
  } | null>(null);
  const [pendingProxyBatchSave, setPendingProxyBatchSave] = useState(false);
  const salesforceBatchSaveOperationRef = useRef<{
    generation: number;
    projectId?: string;
    folderId: string | null;
    secretSignature: string;
    scriptName: string;
    operationId: string;
    uncertain: boolean;
    scripts?: ScriptDefinition[];
  } | null>(null);
  const [pendingSalesforceBatchSave, setPendingSalesforceBatchSave] =
    useState(false);
  const [convertedSaveInProgress, setConvertedSaveInProgress] = useState(false);
  const [salesforceSaveInProgress, setSalesforceSaveInProgress] =
    useState(false);
  const [browserPanelOperationBusy, setBrowserPanelOperationBusy] =
    useState(false);
  const converting = inFlightConvertedAttempt !== null;
  const reviewingSalesforce = inFlightSalesforceAttempt !== null;
  const convertedOwnerSessionId = convertedSourceMeta?.sessionId;
  const offSessionSalesforceBusyForConverted = Boolean(
    inFlightSalesforceAttempt &&
      convertedOwnerSessionId &&
      inFlightSalesforceAttempt.sessionId !== convertedOwnerSessionId,
  );
  const convertedLockedByPending =
    converting || offSessionSalesforceBusyForConverted;
  const salesforceOwnerSessionId = salesforceSourceMeta?.sessionId;
  const offSessionConvertedBusyForSalesforce = Boolean(
    inFlightConvertedAttempt &&
      salesforceOwnerSessionId &&
      inFlightConvertedAttempt.sessionId !== salesforceOwnerSessionId,
  );
  const salesforceLockedByPending =
    reviewingSalesforce || offSessionConvertedBusyForSalesforce;
  const hasConvertedPendingLock = () =>
    inFlightConvertedAttemptRef.current !== null ||
    Boolean(
      inFlightSalesforceAttemptRef.current &&
        convertedSourceMetaRef.current?.sessionId &&
        inFlightSalesforceAttemptRef.current.sessionId !==
          convertedSourceMetaRef.current.sessionId,
    );
  const hasSalesforcePendingLock = () =>
    inFlightSalesforceAttemptRef.current !== null ||
    Boolean(
      inFlightConvertedAttemptRef.current &&
        salesforceSourceMetaRef.current?.sessionId &&
        inFlightConvertedAttemptRef.current.sessionId !==
          salesforceSourceMetaRef.current.sessionId,
    );
  const operationBusy =
    converting ||
    reviewingSalesforce ||
    convertedSaveInProgress ||
    salesforceSaveInProgress ||
    convertedParameterizationApplying ||
    salesforceParameterizationApplying ||
    convertedCredentialActionInProgress ||
    salesforceCredentialActionInProgress ||
    browserPanelOperationBusy;
  const operationBusyRef = useRef(operationBusy);
  operationBusyRef.current = operationBusy;
  useEffect(() => {
    onOperationBusyChange?.(operationBusy);
    return () => onOperationBusyChange?.(false);
  }, [onOperationBusyChange, operationBusy]);
  const clearInFlightConvertedAttempt = useCallback((onlySessionId?: string) => {
    const current = inFlightConvertedAttemptRef.current;
    if (onlySessionId && current?.sessionId !== onlySessionId) {
      return;
    }
    convertedConversionAttemptRef.current += 1;
    inFlightConvertedAttemptRef.current = null;
    setInFlightConvertedAttempt((prev) => (prev === null ? prev : null));
    if (
      current &&
      convertedSourceRecordingSessionIDRef.current === current.sessionId &&
      !convertedSourceMetaRef.current
    ) {
      convertedSourceRecordingSessionIDRef.current = null;
    }
  }, []);
  const clearInFlightSalesforceAttempt = useCallback(
    (onlySessionId?: string) => {
      const current = inFlightSalesforceAttemptRef.current;
      if (onlySessionId && current?.sessionId !== onlySessionId) {
        return;
      }
      salesforceConversionAttemptRef.current += 1;
      inFlightSalesforceAttemptRef.current = null;
      setInFlightSalesforceAttempt((prev) => (prev === null ? prev : null));
      if (
        current &&
        salesforceSourceRecordingSessionIDRef.current === current.sessionId &&
        !salesforceSourceMetaRef.current
      ) {
        salesforceSourceRecordingSessionIDRef.current = null;
      }
    },
    [],
  );
  const resetConvertTaskRaw = convertTask.reset;
  const resetConvertTask = useCallback(() => {
    resetConvertTaskRaw();
    setConvertedOptionsSnapshot(null);
  }, [resetConvertTaskRaw]);
  const resetSalesforceTask = salesforceTask.reset;
  const resetConvertedDraftState = useCallback(
    (options?: {
      advanceGeneration?: boolean;
      clearSourceMeta?: boolean;
      clearTask?: boolean;
      clearSecretSession?: boolean;
      sourceRecordingSessionId?: string | null;
    }) => {
      if (options?.advanceGeneration) {
        advanceConvertedReviewGeneration();
      }
      setHandedOffLane((current) =>
        current === "converted" ? null : current,
      );
      convertedCredentialActionTokenRef.current += 1;
      convertedCredentialActionInFlightRef.current = null;
      convertedParameterizationApplyingRef.current = false;
      setConvertedParameterizationApplying(false);
      setConvertedCredentialActionInProgress(false);
      if (options?.clearSourceMeta) {
        convertedSourceMetaRef.current = null;
        setConvertedSourceMeta(null);
      }
      if (options?.clearTask) {
        resetConvertTask();
      }
      updateSavedConvertedGeneration(null);
      updateSavedProxyScriptName(null);
      updateSavedConvertedRecord(null);
      setConvertedParamResetEpoch((c) => c + 1);
      convertedPreparedScriptRef.current = null;
      if (options && "sourceRecordingSessionId" in options) {
        convertedSourceRecordingSessionIDRef.current =
          options.sourceRecordingSessionId ?? null;
      } else if (options?.clearSourceMeta) {
        convertedSourceRecordingSessionIDRef.current = null;
      }
      convertedBatchSaveOperationRef.current = null;
      setPendingProxyBatchSave(false);
      handleConvertedPreparedSecretsChange(null);
      handleConvertedSecretDestStateChange({});
      convertedConfiguredSecretsSeqRef.current = 0;
      setConvertedConfiguredSecretsSeq(0);
      if (
        options?.advanceGeneration ||
        options?.clearSourceMeta ||
        options?.clearTask
      ) {
        setUnappliedParamPrompt((current) =>
          current?.target === "converted" ? null : current,
        );
        setPendingPostParamSaveTarget((current) =>
          current?.target === "converted" ? null : current,
        );
      }
      if (options?.clearSecretSession) {
        sourceSecretSessions.clear("converted");
      }
    },
    [
      advanceConvertedReviewGeneration,
      handleConvertedPreparedSecretsChange,
      handleConvertedSecretDestStateChange,
      resetConvertTask,
      sourceSecretSessions,
      updateSavedConvertedGeneration,
      updateSavedConvertedRecord,
      updateSavedProxyScriptName,
    ],
  );
  const resetSalesforceDraftState = useCallback(
    (options?: {
      advanceGeneration?: boolean;
      clearSourceMeta?: boolean;
      clearTask?: boolean;
      clearSecretSession?: boolean;
      sourceRecordingSessionId?: string | null;
    }) => {
      if (options?.advanceGeneration) {
        advanceSalesforceReviewGeneration();
      }
      setHandedOffLane((current) =>
        current === "salesforce" ? null : current,
      );
      salesforceCredentialActionTokenRef.current += 1;
      salesforceCredentialActionInFlightRef.current = null;
      salesforceParameterizationApplyingRef.current = false;
      setSalesforceParameterizationApplying(false);
      setSalesforceCredentialActionInProgress(false);
      if (options?.clearSourceMeta) {
        salesforceSourceMetaRef.current = null;
        setSalesforceSourceMeta(null);
      }
      if (options?.clearTask) {
        resetSalesforceTask();
      }
      updateSavedSalesforceGeneration(null);
      updateSavedSalesforceRecord(null);
      setSalesforceParamResetEpoch((c) => c + 1);
      salesforcePreparedScriptRef.current = null;
      if (options && "sourceRecordingSessionId" in options) {
        salesforceSourceRecordingSessionIDRef.current =
          options.sourceRecordingSessionId ?? null;
      } else if (options?.clearSourceMeta) {
        salesforceSourceRecordingSessionIDRef.current = null;
      }
      salesforceBatchSaveOperationRef.current = null;
      setPendingSalesforceBatchSave(false);
      handleSalesforcePreparedSecretsChange(null);
      handleSalesforceSecretDestStateChange({});
      salesforceConfiguredSecretsSeqRef.current = 0;
      setSalesforceConfiguredSecretsSeq(0);
      if (
        options?.advanceGeneration ||
        options?.clearSourceMeta ||
        options?.clearTask
      ) {
        setUnappliedParamPrompt((current) =>
          current?.target === "salesforce" ? null : current,
        );
        setPendingPostParamSaveTarget((current) =>
          current?.target === "salesforce" ? null : current,
        );
      }
      if (options?.clearSecretSession) {
        sourceSecretSessions.clear("salesforce");
      }
    },
    [
      advanceSalesforceReviewGeneration,
      handleSalesforcePreparedSecretsChange,
      handleSalesforceSecretDestStateChange,
      resetSalesforceTask,
      sourceSecretSessions,
      updateSavedSalesforceGeneration,
      updateSavedSalesforceRecord,
    ],
  );
  const refreshInFlightRef = useRef<{
    projectId?: string;
    recorderRequestScope: string;
    request: Promise<void>;
  } | null>(null);
  const recorderRequestScope = api.browserRecorderRequestScope;
  const refreshScopeRef = useRef({
    projectId: activeProject?.id,
    recorderRequestScope,
    generation: 0,
  });
  const browserStartScopeRef = useRef<typeof refreshScopeRef.current | null>(
    null,
  );
  const previousRecorderRequestScopeRef = useRef(recorderRequestScope);
  const feedbackTimerRef = useRef<number | null>(null);
  // What to show once a recorder endpoint change this studio made (connecting
  // to the agent, or leaving it) has landed. The change resets the studio and
  // can render after the handler has finished, so the reset applies this when
  // the studio has moved to a matching scope.
  const endpointArrivalRef = useRef<{ scopePrefix: string; apply: () => void } | null>(null);

  if (
    refreshScopeRef.current.projectId !== activeProject?.id ||
    refreshScopeRef.current.recorderRequestScope !== recorderRequestScope
  ) {
    refreshScopeRef.current = {
      projectId: activeProject?.id,
      recorderRequestScope,
      generation: refreshScopeRef.current.generation + 1,
    };
  }
  const renderedProjectScope = refreshScopeRef.current;
  const isCurrentProject = () =>
    refreshScopeRef.current === renderedProjectScope;
  const activeSessionRef = useRef<RecordingSession | null>(null);

  const proxyPort = recorderProxyPort(proxyAddr);
  const proxyHost = recorderProxyHost(proxyAddr, currentDashboardOrigin());
  // Only a browser on the controller's host reaches a loopback proxy.
  const proxyHostIsLocal = recorderProxyHostIsLocal(proxyHost) && localClient !== false;

  useEffect(() => {
    activeSessionRef.current = activeSession;
  }, [activeSession]);

  // Leave the HTTP proxy method once the controller says this browser cannot
  // use it, unless a live proxy recording, pending deep-link restore, or proxy
  // review is active. Earlier proxy recordings stay in Recent recordings.
  useEffect(() => {
    if (
      proxyAvailability?.available === false &&
      !activeSession &&
      !selectedSession &&
      !convertTask.value &&
      !salesforceTask.value &&
      !converting &&
      !reviewingSalesforce &&
      !pendingRestoreRef.current &&
      !(method === "proxy" && normalizedPropSessionId) &&
      recordingMode === "proxy"
    ) {
      setRecordingMode("browser", false);
    }
  }, [
    activeSession,
    converting,
    convertTask.value,
    method,
    normalizedPropSessionId,
    proxyAvailability?.available,
    recordingMode,
    reviewingSalesforce,
    salesforceTask.value,
    selectedSession,
    setRecordingMode,
  ]);

  // A proxy recording that stays empty suggests the browser is not sending
  // its traffic through the proxy; say so once it has been quiet a while.
  const activeSessionRequestCount =
    activeSession?.request_count ?? activeSession?.requests?.length ?? 0;
  const activeSessionId = activeSession?.id;
  const activeSessionStatus = activeSession?.status;
  const activeSessionStartedAt = activeSession?.started_at;
  const [quietProxySessionId, setQuietProxySessionId] = useState<string | null>(null);
  useEffect(() => {
    if (!activeSessionId || activeSessionStatus !== "recording" || activeSessionRequestCount > 0) {
      return undefined;
    }
    const startedAt = Date.parse(activeSessionStartedAt || "");
    const wait = Number.isNaN(startedAt)
      ? PROXY_QUIET_HINT_MS
      : Math.max(0, startedAt + PROXY_QUIET_HINT_MS - Date.now());
    const timer = window.setTimeout(() => setQuietProxySessionId(activeSessionId), wait);
    return () => window.clearTimeout(timer);
  }, [activeSessionId, activeSessionStatus, activeSessionStartedAt, activeSessionRequestCount]);
  const proxyQuiet =
    !!activeSession &&
    quietProxySessionId === activeSession.id &&
    activeSession.status === "recording" &&
    activeSessionRequestCount === 0;

  useEffect(() => {
    let cancelled = false;
    setRecordingAgentPlatformDetecting(true);
    detectClientPlatform()
      .then((detected) => {
        if (cancelled) return;
        setRecordingAgentPlatform(detected.platform || "");
        setRecordingAgentIntelMac(detected.intelMac);
        setRecordingAgentPlatformDetecting(false);
      })
      .catch(() => {
        if (cancelled) return;
        setRecordingAgentPlatform("");
        setRecordingAgentPlatformDetecting(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    const agentDownload = recordingAgentDownloadConfig();
    const shouldShowBridgeDownload =
      browserAvailability?.available === false || !!api.browserRecorderBridge;
    if (
      !agentDownload.managed ||
      !shouldShowBridgeDownload ||
      !recordingAgentPlatform
    ) {
      setRecordingAgentChecksum(null);
      setRecordingAgentChecksumStatus("");
      return;
    }

    let cancelled = false;
    setRecordingAgentChecksum(null);
    setRecordingAgentChecksumStatus("Checking SHA-256…");
    apiFetch(
      `/downloads/recording-agent/latest/checksum?platform=${encodeURIComponent(recordingAgentPlatform)}`,
    )
      .then(async (response) => {
        if (cancelled) return;
        if (!response.ok) {
          setRecordingAgentChecksumStatus(
            "SHA-256 unavailable until this platform package is staged.",
          );
          return;
        }
        const payload = (await response.json()) as RecordingAgentChecksum;
        if (cancelled) return;
        setRecordingAgentChecksum(payload);
        setRecordingAgentChecksumStatus("");
      })
      .catch(() => {
        if (!cancelled)
          setRecordingAgentChecksumStatus(
            "SHA-256 unavailable until this platform package is staged.",
          );
      });
    return () => {
      cancelled = true;
    };
  }, [
    api.browserRecorderBridge,
    browserAvailability?.available,
    recordingAgentPlatform,
  ]);

  const dismissFeedback = useCallback(() => {
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current);
      feedbackTimerRef.current = null;
    }
    setFeedback("");
  }, []);

  const handleCopyCAPath = async () => {
    if (!caCertPath) return;
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error("Clipboard access is not available in this browser");
      }
      await navigator.clipboard.writeText(caCertPath);
      showFeedback("CA certificate path copied");
    } catch (e: any) {
      showFeedback(e.message || "Failed to copy CA certificate path", "error");
    }
  };

  const handleDownloadCA = async (format: "crt" | "pem" = "crt") => {
    try {
      const url =
        format === "pem" ? "/recorder/ca.pem?format=pem" : "/recorder/ca.pem";
      const res = await apiFetch(url);
      if (!res.ok) throw new Error("Failed to download CA certificate");
      const blob = await res.blob();
      const filename = format === "pem" ? "apexload-ca.pem" : "apexload-ca.crt";
      await downloadBlob(blob, filename);
    } catch (e: any) {
      showFeedback(e.message || "Failed to download CA certificate", "error");
    }
  };

  const handleDownloadRecordingAgent = async (
    event: MouseEvent<HTMLAnchorElement>,
    managedDownload: boolean,
  ) => {
    if (!managedDownload) return;
    event.preventDefault();
    if (!recordingAgentPlatform) {
      showFeedback(
        "Choose a Recording Agent platform before downloading.",
        "error",
      );
      return;
    }
    dismissFeedback();
    try {
      const resourcePath = `${DEFAULT_RECORDING_AGENT_DOWNLOAD_PATH}?platform=${encodeURIComponent(recordingAgentPlatform)}`;
      const filename =
        recordingAgentChecksum?.filename?.trim() ||
        "apexload-recording-agent.tar.gz";
      const nativeOutcome = await saveApiResourceViaBridge(
        resourcePath,
        filename,
      );
      if (nativeOutcome === "saved") {
        const sum = recordingAgentChecksum?.sha256;
        showFeedback(
          sum
            ? `APEX Load Recording Agent saved (${platformLabel(recordingAgentPlatform)}). SHA-256: ${sum}`
            : `APEX Load Recording Agent saved (${platformLabel(recordingAgentPlatform)})`,
        );
        return;
      }
      if (nativeOutcome === "cancelled") return;
      if (!isDesktopSurface() && hasDesktopApiCapability()) {
        await startDesktopBrowserDownload(resourcePath, filename);
        const sum = recordingAgentChecksum?.sha256;
        showFeedback(
          sum
            ? `APEX Load Recording Agent download request opened (${platformLabel(recordingAgentPlatform)}). SHA-256: ${sum}`
            : `APEX Load Recording Agent download request opened (${platformLabel(recordingAgentPlatform)}); any server error will appear in the browser.`,
        );
        return;
      }
      const res = await apiFetch(
        `/downloads/recording-agent/latest?platform=${encodeURIComponent(recordingAgentPlatform)}`,
      );
      const contentType = (res.headers.get("content-type") || "").toLowerCase();
      if (!res.ok)
        throw new Error(
          "Recording Agent package is not available from this controller",
        );
      if (contentType.includes("text/html")) {
        throw new Error(
          "Recording Agent download endpoint returned the dashboard instead of an agent archive. Restart the controller with the latest build and stage the agent packages.",
        );
      }
      const blob = await res.blob();
      const outcome = await downloadBlob(
        blob,
        downloadFilenameFromDisposition(
          res.headers.get("content-disposition"),
          filename,
        ),
      );
      if (outcome === "cancelled") return;
      const sum =
        res.headers.get("x-content-sha256") || recordingAgentChecksum?.sha256;
      showFeedback(
        sum
          ? `APEX Load Recording Agent download started (${platformLabel(recordingAgentPlatform)}). SHA-256: ${sum}`
          : `APEX Load Recording Agent download started (${platformLabel(recordingAgentPlatform)})`,
      );
    } catch (e: any) {
      showFeedback(
        e.message || "Failed to download the APEX Load Recording Agent",
        "error",
      );
    }
  };

  const copyProxyCommand = async (
    command: string,
    successMessage: string,
    failureMessage: string,
  ) => {
    try {
      await writeClipboardText(command);
      showFeedback(successMessage);
    } catch (e: any) {
      showFeedback(e.message || failureMessage, "error");
    }
  };

  const ensureBridgeToken = (): string => {
    if (bridgeToken) return bridgeToken;
    try {
      const token = generateBridgePairingToken();
      rememberBridgePairingToken(token);
      setBridgeToken(token);
      return token;
    } catch (e: any) {
      showFeedback(
        e.message || "Failed to generate a pairing token",
        "error",
      );
      return "";
    }
  };

  const handleCopyBridgeCommand = async () => {
    ensureBridgeToken();
    await copyProxyCommand(
      bridgeRecordAgentCommand(bridgeOrigin, recordingAgentPlatform),
      "Terminal command copied. Run it in the folder you extracted the agent into, then paste the pairing token at the prompt.",
      "Failed to copy the agent command",
    );
  };

  const handleCopyBridgeToken = async () => {
    const token = ensureBridgeToken();
    if (!token) return;
    await copyProxyCommand(
      token,
      "Pairing token copied. Paste it into the local agent prompt.",
      "Failed to copy pairing token",
    );
  };

  const handleRegenerateBridgeToken = () => {
    try {
      const token = generateBridgePairingToken();
      rememberBridgePairingToken(token);
      setBridgeToken(token);
      setBridgeStatus("");
      setBridgeStatusTone("info");
      showFeedback("New pairing token generated. Start the Recording Agent again with it before you connect.");
    } catch (e: any) {
      showFeedback(
        e.message || "Failed to generate a pairing token",
        "error",
      );
    }
  };

  const handleCopyMacOSProxyCommand = async (mode: "start" | "restore") => {
    const command =
      mode === "start"
        ? buildMacOSStartProxyCommand(
            proxyPort,
            macOSNetworkService,
            proxyHost,
            proxyAuthToken,
          )
        : buildMacOSRestoreProxyCommand(
            macOSNetworkService,
            proxyHost,
            proxyPort,
            proxyAuthToken,
          );
    await copyProxyCommand(
      command,
      mode === "start"
        ? "macOS start proxy command copied"
        : "macOS restore proxy command copied",
      "Failed to copy macOS proxy command",
    );
  };

  const handleCopyWindowsProxyCommand = async (mode: "start" | "restore") => {
    const command =
      mode === "start"
        ? buildWindowsStartProxyCommand(proxyPort, proxyHost)
        : buildWindowsRestoreProxyCommand(proxyPort, proxyHost);
    await copyProxyCommand(
      command,
      mode === "start"
        ? "Windows start proxy command copied"
        : "Windows restore proxy command copied",
      "Failed to copy Windows proxy command",
    );
  };

  const handleOpenMacOSNetworkSettings = async () => {
    const openSystemSettings = getDesktopBridge()?.OpenSystemSettings;
    if (!openSystemSettings) {
      showFeedback(
        "Open System Settings > Network manually on this device.",
        "error",
      );
      return;
    }
    try {
      await openSystemSettings("network");
    } catch (e: any) {
      showFeedback(
        e.message || "Failed to open macOS Network settings.",
        "error",
      );
    }
  };

  const handleOpenWindowsProxySettings = async () => {
    const openSystemSettings = getDesktopBridge()?.OpenSystemSettings;
    if (!openSystemSettings) {
      showFeedback(
        "Open Windows Settings > Network & internet > Proxy manually on this device.",
        "error",
      );
      return;
    }
    try {
      await openSystemSettings("proxy");
    } catch (e: any) {
      showFeedback(
        e.message || "Failed to open Windows Proxy settings.",
        "error",
      );
    }
  };

  const showFeedback = useCallback(
    (msg: string, type: "success" | "error" = "success") => {
      setFeedback(msg);
      setFeedbackType(type);
      if (feedbackTimerRef.current !== null) {
        window.clearTimeout(feedbackTimerRef.current);
        feedbackTimerRef.current = null;
      }
      if (type !== "error") {
        feedbackTimerRef.current = window.setTimeout(() => {
          feedbackTimerRef.current = null;
          setFeedback("");
        }, 4000);
      }
    },
    [],
  );

  const refresh = useCallback(async () => {
    const projectId = activeProject?.id;
    const inFlight = refreshInFlightRef.current;
    if (
      inFlight &&
      inFlight.projectId === projectId &&
      inFlight.recorderRequestScope === recorderRequestScope
    )
      return inFlight.request;
    if (typeof document !== "undefined" && document.hidden) return;
    const scope = { ...refreshScopeRef.current };
    const isCurrentScope = () =>
      refreshScopeRef.current.projectId === scope.projectId &&
      refreshScopeRef.current.recorderRequestScope ===
        scope.recorderRequestScope &&
      refreshScopeRef.current.generation === scope.generation;
    const request = (async () => {
      try {
        const [listRes, statusRes, browserListRes] = await Promise.all([
          api.listRecordings(projectId),
          api.getRecorderStatus(projectId),
          api
            .listBrowserRecordings(projectId)
            .catch((): BrowserRecordingListResponse | null => null),
        ]);
        if (!isCurrentScope()) return;
        const recorderStatus = statusRes as RecorderStatus;
        const loadedSessions = listRes.sessions || [];
        setSessions(loadedSessions);
        setProxySessionsLoadedScope(scope.recorderRequestScope);
        if (!proxySetupInitializedRef.current) {
          proxySetupInitializedRef.current = true;
          if (!proxySetupUserToggledRef.current) {
            const remembered = readProxySetupPreference();
            if (remembered !== null) {
              setShowSetup(remembered);
            } else if (loadedSessions.length === 0) {
              setShowSetup(true);
            }
          }
        }
        if (browserListRes) {
          setBrowserSessions(browserListRes.sessions || []);
          setBrowserListUnavailable(false);
          setBrowserListFailedControllers(
            browserListRes.partial
              ? browserListRes.failed_controllers || []
              : null,
          );
        } else {
          // Keep the last list instead of showing an empty one.
          setBrowserListUnavailable(true);
        }
        setProxyAddr(recorderStatus.proxy_addr || "");
        setProxyAuthToken(recorderStatus.proxy_auth_token || "");
        setCaCertPath(recorderStatus.ca_cert_path || "");
        // A controller that predates the field always offered its proxy.
        setProxyAvailability(recorderStatus.proxy ?? { available: true });
        setLocalClient(
          typeof recorderStatus.local_client === "boolean"
            ? recorderStatus.local_client
            : null,
        );
        let liveBrowser = recorderStatus.browser?.active;
        if (api.browserRecorderBridge) {
          try {
            const bridgeRes = await api.getBrowserRecorderBridgeStatus();
            if (!isCurrentScope()) return;
            if (bridgeRes?.bridge) {
              setBrowserAvailability(bridgeRes.bridge.availability);
              setInstallState(null);
              liveBrowser = bridgeRes.bridge.active || null;
              setBridgeStatusTone("success");
              setBridgeStatus(
                `Connected to ${api.browserRecorderBridge.origin}`,
              );
            }
          } catch (e: any) {
            if (!isCurrentScope()) return;
            const message = bridgeConnectionErrorMessage(
              e,
              api.browserRecorderBridge.origin,
            );
            if (bridgeConnectionRejected(e)) {
              // The agent will not take this connection again. Drop it, so
              // the studio stops polling the agent with it (each refusal is a
              // line in the agent's terminal), and say why by Connect. Only
              // this connection: a pairing that replaced it meanwhile stays,
              // and the next move consumes the reason without showing it.
              endpointArrivalRef.current = {
                scopePrefix: "api:",
                apply: () => {
                  setBridgeStatusTone("error");
                  setBridgeStatus(message);
                  showFeedback(message, "error");
                },
              };
              api.clearBrowserRecorderBridge(api.browserRecorderBridge.session_id);
              return;
            }
            setBrowserAvailability({ available: false, reason: message });
            setBridgeStatusTone("error");
            setBridgeStatus("The Recording Agent is not responding");
          }
        } else if (recorderStatus.browser) {
          setBrowserAvailability(recorderStatus.browser.availability);
          setInstallState(recorderStatus.browser.install ?? null);
        } else {
          setBrowserAvailability(MISSING_BROWSER_RECORDER_CAPABILITY);
          setInstallState(null);
        }
        if (liveBrowser?.id) {
          // Adopt a recording started elsewhere (popup, another tab, reload).
          setBrowserPanelSessionId((current) => current ?? liveBrowser.id);
        }
        if (recorderStatus.active) {
          // Refresh only the bounded tail rendered by the live feed. Tail
          // snapshots include in-place WebSocket/exclusion edits while avoiding
          // a full body download every two seconds.
          const full = await api.getRecording(recorderStatus.active.id, {
            tail: 20,
          });
          if (!isCurrentScope()) return;
          setActiveSession((prev) => mergeRecordingSession(prev, full));
        } else {
          setActiveSession(null);
        }
        if (isCurrentScope()) setRecorderStatusFailed(false);
      } catch {
        // The API may not be ready; the next poll retries. Until one answers,
        // say the proxy could not be checked rather than "checking".
        if (isCurrentScope()) setRecorderStatusFailed(true);
      }
    })();
    refreshInFlightRef.current = { projectId, recorderRequestScope, request };
    try {
      await request;
    } finally {
      if (refreshInFlightRef.current?.request === request)
        refreshInFlightRef.current = null;
    }
  }, [api, activeProject?.id, recorderRequestScope, showFeedback]);

  // Saved login states change only when one is saved or expires, so they are
  // listed on entry, when the browser options open and after a save — not on
  // every poll. A selection that has gone (expired) is cleared.
  // Only the latest listing is shown: an earlier one that answers later
  // must not hide a state saved since.
  const storageStatesRequestRef = useRef(0);
  const refreshStorageStates = useCallback(async () => {
    const scope = refreshScopeRef.current;
    const request = ++storageStatesRequestRef.current;
    const isLatest = () =>
      refreshScopeRef.current === scope &&
      storageStatesRequestRef.current === request;
    try {
      const res = await api.listBrowserRecordingStorageStates(scope.projectId);
      const states = res.states || [];
      if (isLatest()) {
        setStorageStates(states);
        setStorageStatesListed(true);
        setBrowserStorageState((current) =>
          current && !states.some((state) => state.path === current)
            ? ""
            : current,
        );
      }
      return states;
    } catch (e: any) {
      // A recorder that predates the listing (404) cannot offer a saved state;
      // another failure keeps what was listed, or offers nothing yet.
      if (isLatest()) {
        if (e?.status === 404) {
          setStorageStates([]);
          setStorageStatesListed(false);
          setBrowserStorageState("");
        } else {
          setStorageStatesListed((listed) => listed ?? false);
        }
      }
      return null;
    }
  }, [api]);

  useEffect(() => {
    void refreshStorageStates();
  }, [refreshStorageStates, activeProject?.id, recorderRequestScope]);

  useEffect(() => {
    if (browserOptionsOpen) void refreshStorageStates();
  }, [browserOptionsOpen, refreshStorageStates]);

  const previousScopeResetKeyRef = useRef<string | null>(null);
  useLayoutEffect(() => {
    const scopeResetKey = JSON.stringify([activeProject?.id ?? null, recorderRequestScope]);
    const recorderEndpointChanged =
      previousRecorderRequestScopeRef.current !== recorderRequestScope;
    previousRecorderRequestScopeRef.current = recorderRequestScope;
    if (
      previousScopeResetKeyRef.current === null ||
      previousScopeResetKeyRef.current === scopeResetKey
    ) {
      previousScopeResetKeyRef.current = scopeResetKey;
      return;
    }
    previousScopeResetKeyRef.current = scopeResetKey;
    sourceSecretSessions.clear("converted");
    sourceSecretSessions.clear("salesforce");
    if (feedbackTimerRef.current !== null) {
      window.clearTimeout(feedbackTimerRef.current);
      feedbackTimerRef.current = null;
    }
    setSessions([]);
    setProxySessionsLoadedScope(null);
    setActiveSession(null);
    clearSelection();
    setBrowserSessions([]);
    setBrowserListFailedControllers(null);
    setBrowserListUnavailable(false);
    setBrowserPanelSessionId(null);
    setBrowserPanelState(null);
    setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
    setSelectedHelpField(null);
    restoredBrowserSessionRef.current = null;
    pendingRestoreRef.current = null;
    clearedStaleSessionRef.current = null;
    restoreRequestIdRef.current += 1;
    setDeviceCaptureStage("setup");
    setBrowserInitialSection("actions");
    setBrowserIncludeHosts("");
    setStorageStates([]);
    setStorageStatesListed(null);
    setBrowserStorageState("");
    setStorageStateSavingId(null);
    browserStartScopeRef.current = null;
    setBrowserStartInProgress(false);
    if (recorderEndpointChanged) {
      setRecorderStatusFailed(false);
      setProxyAddr("");
      setProxyAuthToken("");
      setProxyPasswordRevealed(false);
      setCaCertPath("");
      setProxyAvailability(null);
      setLocalClient(null);
      setBrowserAvailability(null);
      setInstallState(null);
      setBrowserDevices([]);
      setBridgePairing(false);
      setBridgeVerifying(false);
      setBridgeStatus("");
      setBridgeStatusTone("info");
    }
    setFeedback("");
    if (recorderEndpointChanged) {
      const arrival = endpointArrivalRef.current;
      endpointArrivalRef.current = null;
      if (arrival && recorderRequestScope.startsWith(arrival.scopePrefix)) arrival.apply();
    }
    discardEpochRef.current += 1;
    clearInFlightConvertedAttempt();
    clearInFlightSalesforceAttempt();
    convertedSaveInFlightRef.current = null;
    salesforceSaveInFlightRef.current = null;
    convertedCredentialActionTokenRef.current += 1;
    convertedCredentialActionInFlightRef.current = null;
    salesforceCredentialActionTokenRef.current += 1;
    salesforceCredentialActionInFlightRef.current = null;
    setConvertedSaveInProgress(false);
    setSalesforceSaveInProgress(false);
    convertedParameterizationApplyingRef.current = false;
    salesforceParameterizationApplyingRef.current = false;
    setConvertedParameterizationApplying(false);
    setSalesforceParameterizationApplying(false);
    setConvertedCredentialActionInProgress(false);
    setSalesforceCredentialActionInProgress(false);
    updateSavedConvertedGeneration(null);
    updateSavedProxyScriptName(null);
    updateSavedConvertedRecord(null);
    updateSavedSalesforceGeneration(null);
    updateSavedSalesforceRecord(null);
    setConvertedParamResetEpoch((c) => c + 1);
    setSalesforceParamResetEpoch((c) => c + 1);
    handleConvertedPreparedSecretsChange(null);
    handleConvertedSecretDestStateChange({});
    convertedConfiguredSecretsSeqRef.current = 0;
    setConvertedConfiguredSecretsSeq(0);
    handleSalesforcePreparedSecretsChange(null);
    handleSalesforceSecretDestStateChange({});
    salesforceConfiguredSecretsSeqRef.current = 0;
    setSalesforceConfiguredSecretsSeq(0);
    sessionRevisionsRef.current = {};
    setSessionRevisions({});
    convertedSourceMetaRef.current = null;
    setConvertedSourceMeta(null);
    salesforceSourceMetaRef.current = null;
    setSalesforceSourceMeta(null);
    setUnselectedProxySessionId(null);
    clearProxyScriptNameForSession();
    resetProxyReviewTabsRef.current("requests");
    setUnappliedParamPrompt(null);
    setPendingPostParamSaveTarget(null);
    advanceConvertedReviewGeneration();
    advanceSalesforceReviewGeneration();
    resetConvertTask();
    resetSalesforceTask();
    setHandedOffLane(null);
    convertedSourceRecordingSessionIDRef.current = null;
    salesforceSourceRecordingSessionIDRef.current = null;
    convertedBatchSaveOperationRef.current = null;
    salesforceBatchSaveOperationRef.current = null;
    setPendingProxyBatchSave(false);
    setPendingSalesforceBatchSave(false);
  }, [
    activeProject?.id,
    recorderRequestScope,
    clearInFlightConvertedAttempt,
    clearInFlightSalesforceAttempt,
    clearProxyScriptNameForSession,
    clearSelection,
    advanceConvertedReviewGeneration,
    advanceSalesforceReviewGeneration,
    handleConvertedPreparedSecretsChange,
    handleConvertedSecretDestStateChange,
    handleSalesforcePreparedSecretsChange,
    handleSalesforceSecretDestStateChange,
    resetConvertTask,
    resetSalesforceTask,
    sourceSecretSessions,
    updateSavedConvertedGeneration,
    updateSavedConvertedRecord,
    updateSavedProxyScriptName,
    updateSavedSalesforceGeneration,
    updateSavedSalesforceRecord,
  ]);

  useEffect(() => {
    if (!api.browserRecorderBridge) {
      setDeviceCaptureStage("setup");
    }
  }, [api.browserRecorderBridge]);

  useEffect(() => {
    void refresh();
    const interval = setInterval(refresh, 2000);
    return () => clearInterval(interval);
  }, [refresh]);

  useEffect(
    () => () => {
      if (feedbackTimerRef.current !== null)
        window.clearTimeout(feedbackTimerRef.current);
    },
    [],
  );

  const [importDraftExpiryGeneration, setImportDraftExpiryGeneration] =
    useState(0);
  useEffect(() => {
    const now = Date.now();
    const nextExpiry = [
      Date.parse(convertTask.value?.import_draft_expires_at || ""),
      Date.parse(salesforceTask.value?.import_draft_expires_at || ""),
    ]
      .filter((expiry) => Number.isFinite(expiry) && expiry > now)
      .sort((left, right) => left - right)[0];
    if (nextExpiry === undefined) return;
    const timeout = window.setTimeout(
      () => setImportDraftExpiryGeneration((current) => current + 1),
      Math.min(nextExpiry - now + 10, 2_147_483_647),
    );
    return () => window.clearTimeout(timeout);
  }, [
    importDraftExpiryGeneration,
    convertTask.value?.import_draft_expires_at,
    salesforceTask.value?.import_draft_expires_at,
  ]);

  // Load device presets once for the launcher.
  useEffect(() => {
    const scope = refreshScopeRef.current;
    let cancelled = false;
    api
      .listBrowserRecorderDevices()
      .then((res) => {
        if (!cancelled && refreshScopeRef.current === scope) {
          setBrowserDevices(res.devices || []);
        }
      })
      .catch(() => {
        /* devices are optional */
      });
    return () => {
      cancelled = true;
    };
  }, [api, recorderRequestScope]);

  const handleInstallBrowsers = async () => {
    const sourceRecorderScope = refreshScopeRef.current;
    try {
      const res = await api.installBrowserRecorder();
      if (refreshScopeRef.current !== sourceRecorderScope) return;
      setInstallState(res.install);
      showFeedback(
        "Installing the recording browser — this can take a few minutes",
      );
    } catch (e: any) {
      if (refreshScopeRef.current === sourceRecorderScope) {
        showFeedback(e.message, "error");
      }
    }
  };

  const handlePairBridge = async () => {
    const sourceRecorderScope = refreshScopeRef.current;
    const origin = bridgeOrigin.trim().replace(/\/+$/, "");
    if (!/^https?:\/\/.+/i.test(origin)) {
      const message = `Enter the agent address ${RECORDING_AGENT_COMMAND} shows, for example ${DEFAULT_BRIDGE_ORIGIN}`;
      setBridgeStatusTone("error");
      setBridgeStatus(message);
      showFeedback(message, "error");
      return;
    }
    const token = ensureBridgeToken();
    if (!token) return;
    setBridgePairing(true);
    setBridgeStatusTone("info");
    setBridgeStatus(`Connecting to ${origin}…`);
    try {
      const paired = await api.pairBrowserRecorderBridge(origin, token);
      // A successful pair deliberately changes the recorder request scope from
      // the controller to the newly paired bridge before this promise resumes.
      // Accept that exact transition, but reject a project/origin change or a
      // different bridge pairing that completed while this request was live.
      const pairedRequestScope = `bridge:${paired.origin.replace(/\/+$/, "")}:${paired.session_id}`;
      const currentScope = refreshScopeRef.current;
      if (
        currentScope.projectId !== sourceRecorderScope.projectId ||
        (currentScope !== sourceRecorderScope &&
          currentScope.recorderRequestScope !== pairedRequestScope)
      ) {
        return;
      }
      const arrive = () => {
        setBridgeStatusTone("success");
        setBridgeStatus(`Connected to ${origin}`);
        setBrowserAvailability(paired.status.availability);
        setInstallState(null);
        showFeedback("Connected to the Recording Agent");
      };
      arrive();
      // The move to the agent resets the studio; arrive again once it lands.
      if (currentScope.recorderRequestScope !== pairedRequestScope) {
        endpointArrivalRef.current = { scopePrefix: pairedRequestScope, apply: arrive };
      }
    } catch (e: any) {
      if (refreshScopeRef.current !== sourceRecorderScope) return;
      const message = bridgePairingErrorMessage(e, origin);
      setBridgeStatusTone("error");
      setBridgeStatus(message);
      showFeedback(message, "error");
    } finally {
      if (refreshScopeRef.current === sourceRecorderScope) {
        setBridgePairing(false);
      }
    }
  };

  // Whether the Recording Agent answers at the bridge address; a failure says
  // why in the bridge status. False too when the recorder scope moved on.
  const verifyBridgeAgent = async (): Promise<boolean> => {
    const sourceRecorderScope = refreshScopeRef.current;
    const origin = bridgeOrigin.trim().replace(/\/+$/, "");
    if (!/^https?:\/\/.+/i.test(origin)) {
      setBridgeStatusTone("error");
      setBridgeStatus(
        `Enter the agent address ${RECORDING_AGENT_COMMAND} shows, for example ${DEFAULT_BRIDGE_ORIGIN}`,
      );
      return false;
    }
    setBridgeVerifying(true);
    setBridgeStatusTone("info");
    setBridgeStatus(`Checking APEX Load Recording Agent at ${origin}…`);
    try {
      await api.verifyBrowserRecorderBridgeAgent(origin);
      if (refreshScopeRef.current !== sourceRecorderScope) return false;
      setBridgeOrigin(origin);
      setBridgeStatusTone("info");
      setBridgeStatus(
        `APEX Load Recording Agent is running at ${origin}. Connecting…`,
      );
      return true;
    } catch (e: any) {
      if (refreshScopeRef.current !== sourceRecorderScope) return false;
      const message = bridgeVerificationErrorMessage(e, origin);
      setBridgeStatusTone("error");
      setBridgeStatus(message);
      showFeedback(message, "error");
      return false;
    } finally {
      if (refreshScopeRef.current === sourceRecorderScope) {
        setBridgeVerifying(false);
      }
    }
  };

  // Connect = check that the agent answers, then pair with it, so a missing
  // agent is reported as such rather than as a pairing failure.
  const handleConnectBridge = async () => {
    if (await verifyBridgeAgent()) await handlePairBridge();
  };

  const pairedAgentOrigin = api.browserRecorderBridge?.origin || "";
  const { verifyBrowserRecorderBridgeAgent, getHealth } = api;
  useEffect(() => {
    if (!pairedAgentOrigin) {
      setAgentBuildNotice("");
      return;
    }
    let cancelled = false;
    Promise.all([verifyBrowserRecorderBridgeAgent(pairedAgentOrigin), getHealth()])
      .then(([agent, controller]) => {
        if (!cancelled) setAgentBuildNotice(recordingAgentBuildNotice(agent, controller));
      })
      .catch(() => {
        if (!cancelled) setAgentBuildNotice("");
      });
    return () => {
      cancelled = true;
    };
  }, [pairedAgentOrigin, verifyBrowserRecorderBridgeAgent, getHealth]);

  const handleDisconnectBridge = () => {
    const leave = () => {
      setBridgeStatusTone("info");
      setBridgeStatus("");
      showFeedback("Disconnected from the Recording Agent");
    };
    endpointArrivalRef.current = { scopePrefix: "api:", apply: leave };
    api.clearBrowserRecorderBridge();
    leave();
  };

  const handleBrowserStartAddressChange = (value: string) => {
    const normalized = normalizeHttpURLInput(value, browserStartScheme);
    setBrowserStartScheme(normalized.scheme);
    setBrowserStartAddress(normalized.address);
  };

  const handleStartBrowserRecording = async () => {
    const sourceRecorderScope = refreshScopeRef.current;
    if (browserStartScopeRef.current === sourceRecorderScope) return;
    const startURL = composeHttpURL(browserStartScheme, browserStartAddress);
    if (!startURL) {
      setBrowserURLError("Enter an http(s) URL to record");
      browserURLRef.current?.focus();
      return;
    }
    setBrowserURLError('');
    browserStartScopeRef.current = sourceRecorderScope;
    setBrowserStartInProgress(true);
    try {
      const browserIncludeHostList = parseHostList(browserIncludeHosts);
      const res = await api.startBrowserRecording({
        name: browserName.trim() || "Browser Recording",
        start_url: startURL,
        project_id: sourceRecorderScope.projectId,
        capture_har: browserCaptureHAR,
        device_preset: browserDevice || undefined,
        capture_screenshots: browserScreenshots,
        capture_ws_payloads: browserWSPayloads,
        ...(scrubSensitive ? { scrub_sensitive: true } : {}),
        quic_mode: browserDisableQUIC ? "off" : undefined,
        storage_state_path: browserStorageState.trim() || undefined,
        sidebar: browserSidebar,
        capture_hovers: browserCaptureHovers,
        ...(browserInitialSection !== "actions"
          ? { section: browserInitialSection }
          : {}),
        ...(browserIncludeHostList.length > 0
          ? { include_hosts: browserIncludeHostList }
          : {}),
        exclude_hosts: browserExcludeHosts.trim()
          ? browserExcludeHosts
              .split(",")
              .map((h) => h.trim())
              .filter(Boolean)
          : undefined,
      });
      if (refreshScopeRef.current !== sourceRecorderScope) return;
      const sessionId = res.session.id;
      restoredBrowserSessionRef.current = null;
      setBrowserPanelState({
        sessionId,
        status: res.session.status,
        loadError: "",
      });
      setBrowserPanelSessionId(sessionId);
      // The recorded page carries its own control bar and this studio docks
      // the full panel below, so no companion window is opened.
      showFeedback(
        "Recording browser launched — use the bar in the recorded page or the panel below",
      );
    } catch (e: any) {
      // Older controllers return the browser engine's call log; keep only the cause.
      if (refreshScopeRef.current === sourceRecorderScope)
        showFeedback(String(e?.message || "Recording could not start").split(/\n\s*Call log:/)[0].trim(), "error");
    } finally {
      if (browserStartScopeRef.current === sourceRecorderScope) {
        browserStartScopeRef.current = null;
        setBrowserStartInProgress(false);
      }
    }
  };

  const handleOpenBrowserRecordingSession = (
    session: BrowserRecorderSession,
  ) => {
    // The control panel lives on the browser method's card; opening one is
    // not a choice of method to remember.
    setRecordingMode("browser", false);
    restoredBrowserSessionRef.current = null;
    setBrowserPanelState({
      sessionId: session.id,
      status: session.status,
      loadError: "",
    });
    setBrowserPanelSessionId(session.id);
    showFeedback(
      activeSession
        ? `Opened browser recording "${session.name}". Your HTTP proxy recording is still running; choose HTTP proxy to stop it.`
        : `Opened browser recording "${session.name}"`,
    );
  };

  // Saving keeps the recording's cookies and storage on the controller (never
  // in the browser) so a later recording can start signed in with them.
  const handleSaveBrowserLoginState = async (
    session: BrowserRecorderSession,
  ) => {
    const scope = refreshScopeRef.current;
    setStorageStateSavingId(session.id);
    try {
      const saved = await api.saveBrowserRecordingStorageState(session.id);
      if (refreshScopeRef.current !== scope) return;
      const states = await refreshStorageStates();
      if (refreshScopeRef.current !== scope) return;
      // The recorder answers with the kept state's path; one that predates
      // that answer is checked against the list instead.
      const answeredPath = typeof saved?.path === "string" && saved.path !== "";
      if (
        !answeredPath &&
        states !== null &&
        !states.some((state) => state.recording_id === session.id)
      ) {
        showFeedback(STORAGE_STATE_NOT_KEPT, "error");
      } else if (states === null) {
        showFeedback(
          `Saved the login state from "${session.name}", but the saved login states could not be listed. Open Advanced options to try again.`,
        );
      } else if (saved?.shared === false) {
        // Several controllers, but the state stayed on this one (for
        // example, no wrapping key to share it encrypted).
        showFeedback(
          `Saved the login state from "${session.name}" on this controller only. Recordings that start on another controller can't use it.`,
        );
      } else {
        showFeedback(
          `Saved the login state from "${session.name}". Choose it under Start signed in to record signed in.`,
        );
      }
    } catch (e: any) {
      // The recorder refuses (500) a state it could not keep.
      if (refreshScopeRef.current === scope)
        showFeedback(e?.status === 500 ? STORAGE_STATE_NOT_KEPT : e.message, "error");
    } finally {
      if (refreshScopeRef.current === scope) setStorageStateSavingId(null);
    }
  };

  const handleDeleteBrowserRecordingSession = async (
    session: BrowserRecorderSession,
    event?: MouseEvent,
  ) => {
    event?.stopPropagation();
    if (
      typeof window !== "undefined" &&
      !(await confirmAction(
        "Delete this stopped browser recording? This cannot be undone.",
        { title: "Delete recording", confirmLabel: "Delete", destructive: true },
      ))
    ) {
      return;
    }
    try {
      await api.deleteBrowserRecording(session.id);
      if (!isCurrentProject()) return;
      if (browserPanelSessionId === session.id) {
        setBrowserPanelSessionId(null);
        setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
      }
      setBrowserSessions((prev) =>
        prev.filter((item) => item.id !== session.id),
      );
      showFeedback(`Deleted browser recording "${session.name}"`);
      void refresh();
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const handleStart = async () => {
    try {
      const data: any = {
        name: sessionName || "Recording Session",
        project_id: activeProject?.id,
        exclude_static: true,
        capture_cookies: captureCookies,
        ...(scrubSensitive || recordingProfile?.scrub_sensitive === true
          ? { scrub_sensitive: scrubSensitive }
          : {}),
      };
      if (recordingProfileId) data.recording_profile_id = recordingProfileId;
      if (includeHosts.trim()) {
        data.include_hosts = includeHosts
          .split(",")
          .map((h: string) => h.trim())
          .filter(Boolean);
      }
      if (excludeHosts.trim()) {
        data.exclude_hosts = excludeHosts
          .split(",")
          .map((h: string) => h.trim())
          .filter(Boolean);
      }
      const res = await api.startRecording(data);
      if (!isCurrentProject()) return;
      setActiveSession(res.session);
      showFeedback(
        "Recording started — configure your browser proxy and navigate the target site",
      );
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const handleStop = async () => {
    if (!activeSession) return;
    const stoppingSession = activeSession;
    const stoppedId = stoppingSession.id;
    try {
      const stopped = await api.stopRecording(stoppedId);
      if (!isCurrentProject()) return;
      const blocked = stoppingSession.rejected_requests ?? 0;
      // Transactions still open at the stop end there.
      const autoClosed = (stopped?.markers ?? [])
        .filter((marker) => marker.auto && marker.kind === "transaction_end")
        .map((marker) => `"${marker.name}"`);
      const ended =
        autoClosed.length > 3
          ? `${autoClosed.slice(0, 3).join(", ")} and ${autoClosed.length - 3} more`
          : autoClosed.join(", ");
      showFeedback(
        `Recording stopped — ${stoppingSession.request_count ?? stoppingSession.requests?.length ?? 0} requests captured${blocked > 0 ? `, ${blocked} blocked (private address)` : ""}${ended ? `. Ended ${ended}, still open at the stop` : ""}`,
      );
      setActiveSession(null);
      const stoppedSession = stopped ?? stoppingSession;
      const currentSelection = selectedSessionRef.current;
      if (!currentSelection || currentSelection.id === stoppedId) {
        if (currentSelection?.id === stoppedId) {
          clearSelection(stoppedId);
        }
        void handleSelectSession(stoppedSession);
      }
      void refresh();
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const handlePauseResume = async () => {
    if (!activeSession) return;
    try {
      const next =
        activeSession.status === "paused"
          ? await api.resumeRecording(activeSession.id)
          : await api.pauseRecording(activeSession.id);
      if (!isCurrentProject()) return;
      setActiveSession(next);
      showFeedback(
        next.status === "paused" ? "Recording paused" : "Recording resumed",
      );
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  // A marker response is a summary: keep the live feed's requests.
  const acceptMarkerSession = (sessionId: string, session: RecordingSession) =>
    setActiveSession((prev) =>
      prev?.id === sessionId ? mergeRecordingSession(prev, session) : prev,
    );

  const handleStartProxyTransaction = async (name: string) => {
    if (!activeSession) return false;
    const sessionId = activeSession.id;
    try {
      const res = await api.startRecordingTransaction(sessionId, name);
      if (!isCurrentProject()) return false;
      acceptMarkerSession(sessionId, res.session);
      showFeedback(`Transaction "${name}" started`);
      return true;
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
      return false;
    }
  };

  const handleEndProxyTransaction = async (name: string) => {
    if (!activeSession) return;
    const sessionId = activeSession.id;
    try {
      const res = await api.endRecordingTransaction(sessionId, name);
      if (!isCurrentProject()) return;
      acceptMarkerSession(sessionId, res.session);
      showFeedback(`Transaction "${res.marker.name || name}" ended`);
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const handleAddProxyNote = async (text: string) => {
    if (!activeSession) return false;
    const sessionId = activeSession.id;
    try {
      const res = await api.addRecordingNote(sessionId, text);
      if (!isCurrentProject()) return false;
      acceptMarkerSession(sessionId, res.session);
      showFeedback("Note added — it will attach to the next recorded request");
      return true;
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
      return false;
    }
  };

  const replaceRequest = (update: RecordingRequestUpdate, updated: RecordedRequest, excludedOnly = false) => {
    if (!acceptRequestUpdate(update, updated, excludedOnly)) return false;
    const apply = (session: RecordingSession | null) => {
      if (!session || session.id !== update.sessionId || !session.requests) return session;
      return {
        ...session,
        requests: session.requests.map((req) => req.seq === updated.seq ? updated : req),
      };
    };
    setActiveSession(apply);
    setSessions((prev) => prev.map((session) => apply(session) || session));
    return true;
  };

  const bumpSessionRevision = useCallback((mutatedSessionId: string) => {
    const nextRevision = (sessionRevisionsRef.current[mutatedSessionId] ?? 0) + 1;
    sessionRevisionsRef.current = {
      ...sessionRevisionsRef.current,
      [mutatedSessionId]: nextRevision,
    };
    setSessionRevisions((prev) => ({
      ...prev,
      [mutatedSessionId]: nextRevision,
    }));
  }, []);

  const effectiveProxySessionId = activeProxyTargetSessionId || undefined;
  const prevEffectiveProxySessionIdRef = useRef<string | undefined>(
    effectiveProxySessionId,
  );
  useLayoutEffect(() => {
    if (selectedSession?.id && unselectedProxySessionId) {
      setUnselectedProxySessionId(null);
    }
    if (prevEffectiveProxySessionIdRef.current === effectiveProxySessionId) {
      return;
    }
    prevEffectiveProxySessionIdRef.current = effectiveProxySessionId;
    setUnappliedParamPrompt((current) => {
      if (!current) return null;
      const staleConverted =
        current.target === "converted" &&
        convertedSourceMetaRef.current?.sessionId !== effectiveProxySessionId;
      const staleSalesforce =
        current.target === "salesforce" &&
        salesforceSourceMetaRef.current?.sessionId !== effectiveProxySessionId;
      return staleConverted || staleSalesforce ? null : current;
    });
    setPendingPostParamSaveTarget((current) => {
      if (!current) return null;
      const staleConverted =
        current.target === "converted" &&
        convertedSourceMetaRef.current?.sessionId !== effectiveProxySessionId;
      const staleSalesforce =
        current.target === "salesforce" &&
        salesforceSourceMetaRef.current?.sessionId !== effectiveProxySessionId;
      return staleConverted || staleSalesforce ? null : current;
    });
    if (!effectiveProxySessionId) {
      resetProxyReviewTabsRef.current("requests");
      return;
    }
    const matchesConverted = Boolean(
      convertTaskValueRef.current &&
        convertedSourceMetaRef.current?.sessionId === effectiveProxySessionId,
    );
    const matchesSalesforce = Boolean(
      salesforceTaskValueRef.current &&
        salesforceSourceMetaRef.current?.sessionId === effectiveProxySessionId,
    );
    resetProxyReviewTabsRef.current(
      matchesConverted
        ? "review"
        : matchesSalesforce
          ? "salesforce"
          : "requests",
    );
  }, [effectiveProxySessionId, selectedSession?.id, unselectedProxySessionId]);

  const handleSelectSession = (session: RecordingSession) => {
    if (
      inFlightConvertedAttemptRef.current &&
      inFlightConvertedAttemptRef.current.sessionId !== session.id
    ) {
      clearInFlightConvertedAttempt();
    }
    if (
      inFlightSalesforceAttemptRef.current &&
      inFlightSalesforceAttemptRef.current.sessionId !== session.id
    ) {
      clearInFlightSalesforceAttempt();
    }
    if (selectedSession?.id !== session.id) {
      const matchesConverted = Boolean(
        convertTask.value && convertedSourceMeta?.sessionId === session.id,
      );
      const matchesSalesforce = Boolean(
        salesforceTask.value && salesforceSourceMeta?.sessionId === session.id,
      );
      resetProxyReviewTabs(
        matchesConverted
          ? "review"
          : matchesSalesforce
            ? "salesforce"
            : "requests",
      );
    }
    if (recordingModeRef.current !== "proxy") {
      setRecordingMode("proxy", false);
      if (selectedSession?.id === session.id) {
        return Promise.resolve();
      }
    }
    return selectSession(session, (id) =>
      api.getRecording(id, { includeRequests: true }),
    );
  };

  const handleToggleRequestExcluded = async (
    session: RecordingSession,
    req: RecordedRequest,
  ) => {
    const update = beginRequestUpdate(session.id, req.seq);
    if (!update) return;
    try {
      const updated = await api.updateRecordedRequest(session.id, req.seq, {
        excluded: !req.excluded,
      });
      if (!isCurrentProject()) return;
      if (replaceRequest(update, updated, true)) {
        bumpSessionRevision(session.id);
      }
    } catch (e: any) {
      if (isCurrentProject() && isRequestUpdateCurrent(update)) showFeedback(e.message, "error");
    } finally {
      finishRequestUpdate(update);
    }
  };

  const handleSaveRequestDetails = async () => {
    if (!selectedSession || !selectedRequest) return;
    const update = beginRequestUpdate(selectedSession.id, selectedRequest.seq);
    if (!update) return;
    try {
      const updated = await api.updateRecordedRequest(
        selectedSession.id,
        selectedRequest.seq,
        requestDraft,
      );
      if (!isCurrentProject()) return;
      if (replaceRequest(update, updated)) {
        bumpSessionRevision(selectedSession.id);
        showFeedback(`Request #${updated.seq} updated`);
      }
    } catch (e: any) {
      if (isCurrentProject() && isRequestUpdateCurrent(update)) showFeedback(e.message, "error");
    } finally {
      finishRequestUpdate(update);
    }
  };

  const runRecordingConversion = useCallback(
    async (session: RecordingSession) => {
      if (
        inFlightConvertedAttemptRef.current !== null ||
        convertedSaveInFlightRef.current !== null ||
        convertedCredentialActionInFlightRef.current !== null ||
        convertedParameterizationApplyingRef.current ||
        (inFlightSalesforceAttemptRef.current &&
          convertedSourceMetaRef.current?.sessionId === session.id &&
          inFlightSalesforceAttemptRef.current.sessionId !== session.id) ||
        (salesforceSourceMetaRef.current?.sessionId &&
          salesforceSourceMetaRef.current.sessionId !== session.id &&
          (salesforceSaveInFlightRef.current !== null ||
            salesforceCredentialActionInFlightRef.current !== null ||
            salesforceParameterizationApplyingRef.current))
      ) {
        return;
      }
      if (recordingModeRef.current !== "proxy") {
        setRecordingMode("proxy", false);
      }
      const initialSelectedId = getSelectedSessionId();
      if (initialSelectedId && initialSelectedId !== session.id) {
        if (
          inFlightSalesforceAttemptRef.current &&
          inFlightSalesforceAttemptRef.current.sessionId !== session.id
        ) {
          clearInFlightSalesforceAttempt();
        }
        void selectSession(session, (id) =>
          api.getRecording(id, { includeRequests: true }),
        );
      }
      const preserveExistingConverted =
        !getSelectedSessionId() &&
        Boolean(
          convertedSourceMetaRef.current &&
            convertedSourceMetaRef.current.sessionId !== session.id,
        );
      const attemptId = ++convertedConversionAttemptRef.current;
      const sourceGeneration = preserveExistingConverted
        ? convertedReviewGenerationRef.current
        : advanceConvertedReviewGeneration();
      const sourceScope = refreshScopeRef.current;
      const sourceProjectId = sourceScope.projectId;
      const startedRevision = sessionRevisionsRef.current[session.id] ?? 0;
      const startDiscardEpoch = discardEpochRef.current;
      const requestIsCurrent = () => {
        const currentSelected = getSelectedSessionId();
        const selectionMatches =
          !currentSelected || currentSelected === session.id;
        return (
          studioActiveRef.current &&
          discardEpochRef.current === startDiscardEpoch &&
          refreshScopeRef.current === sourceScope &&
          convertedConversionAttemptRef.current === attemptId &&
          convertedReviewGenerationRef.current === sourceGeneration &&
          selectionMatches
        );
      };
      const attempt = { attemptId, sessionId: session.id, sourceGeneration };
      inFlightConvertedAttemptRef.current = attempt;
      setInFlightConvertedAttempt(attempt);
      try {
        if (!preserveExistingConverted) {
          resetConvertedDraftState({
            clearSourceMeta: true,
            sourceRecordingSessionId: session.id,
          });
        }
        const requestedOptions = { http_version_mode: httpVersionMode };
        const optionsSnapshot = JSON.stringify({
          parameterizeInputs,
          httpVersionMode,
        });
        const existingDraftName =
          proxyScriptNamesBySessionRef.current[session.id]?.draft?.trim() || "";
        const conversionName = existingDraftName || session.name;
        const result = await convertTask.run(
          async () => {
            const response = await api.previewRecordingConversion(
              session.id,
              conversionName,
              parameterizeInputs,
              requestedOptions,
            );
            if (!requestIsCurrent()) {
              sourceSecretSessions.discardUnaccepted(
                sourceProjectId,
                response.source_secret_session_id,
              );
              throw new Error(
                "The recording source changed while conversion was running.",
              );
            }
            sourceSecretSessions.replace(
              "converted",
              sourceProjectId,
              response.source_secret_session_id,
            );
            return response;
          },
          { clearValue: !preserveExistingConverted },
        );
        if (!requestIsCurrent()) return;
        if (
          inFlightSalesforceAttemptRef.current &&
          inFlightSalesforceAttemptRef.current.sessionId !== session.id
        ) {
          clearInFlightSalesforceAttempt();
        }
        if (preserveExistingConverted) {
          resetConvertedDraftState({
            advanceGeneration: true,
            sourceRecordingSessionId: session.id,
          });
        }
        if (
          salesforceSourceMetaRef.current &&
          salesforceSourceMetaRef.current.sessionId !== session.id
        ) {
          resetSalesforceDraftState({
            advanceGeneration: true,
            clearSourceMeta: true,
            clearTask: true,
            clearSecretSession: true,
            sourceRecordingSessionId: null,
          });
        }
        const seededName =
          existingDraftName ||
          recorderImportReviewScript(result)?.name ||
          recorderImportStoredScript(result)?.name ||
          session.name ||
          selectedSessionRef.current?.name ||
          "Recorded Script";
        seedProxyScriptNameForSession(session.id, seededName, seededName);
        setConvertedOptionsSnapshot(optionsSnapshot);
        if (!getSelectedSessionId()) {
          setUnselectedProxySessionId(session.id);
        }
        const nextConvertedMeta = {
          sessionId: session.id,
          sessionName: session.name,
          baseUrl: session.base_url,
          revision: startedRevision,
        };
        convertedSourceMetaRef.current = nextConvertedMeta;
        setConvertedSourceMeta(nextConvertedMeta);
        notifyProxyConvertArrived();
        const steps = recordedScriptSteps(recorderImportReviewScript(result)).length;
        const correlations = result.correlations?.length || 0;
        showFeedback(
          `Converted "${session.name}": ${steps} ${steps === 1 ? "step" : "steps"}, ${correlations} ${correlations === 1 ? "correlation" : "correlations"}. Review them below, then save.`,
        );
        window.requestAnimationFrame(() =>
          convertResultRef.current?.scrollIntoView?.({ block: "start" }),
        );
      } catch (e: any) {
        if (requestIsCurrent()) {
          if (!preserveExistingConverted) {
            convertedSourceRecordingSessionIDRef.current = null;
            sourceSecretSessions.clear("converted");
            if (
              !getSelectedSessionId() &&
              salesforceSourceMetaRef.current?.sessionId !== session.id
            ) {
              setUnselectedProxySessionId((current) =>
                current === session.id ? null : current,
              );
            }
          }
          showFeedback(e.message, "error");
        }
      } finally {
        if (inFlightConvertedAttemptRef.current?.attemptId === attemptId) {
          inFlightConvertedAttemptRef.current = null;
          setInFlightConvertedAttempt(null);
        }
      }
    },
    [
      advanceConvertedReviewGeneration,
      clearInFlightSalesforceAttempt,
      convertedReviewGenerationRef,
      convertTask,
      getSelectedSessionId,
      httpVersionMode,
      notifyProxyConvertArrived,
      parameterizeInputs,
      refreshScopeRef,
      resetConvertedDraftState,
      resetSalesforceDraftState,
      seedProxyScriptNameForSession,
      selectSession,
      api,
      sourceSecretSessions,
      showFeedback,
      setRecordingMode,
    ],
  );

  const handleConvert = (session: RecordingSession) => {
    void runRecordingConversion(session);
  };

  const handleExportHAR = async (session: RecordingSession) => {
    dismissFeedback();
    try {
      const safeName = safeRecordingFileName(session.name);
      const filename = `${safeName}.har`;
      const nativeResourcePath = `/api/v1/recorder/${encodeURIComponent(session.id)}/export?format=har`;
      const nativeOutcome = await saveApiResourceViaBridge(
        nativeResourcePath,
        filename,
      );
      if (nativeOutcome === "saved") {
        if (isCurrentProject()) {
          showFeedback(`Exported "${session.name}" as HAR`);
        }
        return;
      }
      if (nativeOutcome === "cancelled") return;
      if (!isDesktopSurface() && hasDesktopApiCapability()) {
        await startDesktopBrowserDownload(nativeResourcePath, filename);
        if (isCurrentProject()) {
          showFeedback(
            `HAR download request opened for "${session.name}"; any server error will appear in the browser.`,
          );
        }
        return;
      }
      const res = await apiFetch(`/recorder/${session.id}/export?format=har`);
      if (!isCurrentProject()) return;
      if (!res.ok) {
        const payload = await res
          .json()
          .catch(() => ({ error: "Failed to export HAR" }));
        throw new Error(payload.error || "Failed to export HAR");
      }
      const blob = await res.blob();
      if (!isCurrentProject()) return;
      const outcome = await downloadBlob(blob, filename);
      if (outcome === "cancelled") return;
      showFeedback(`Exported "${session.name}" as HAR`);
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const handleReviewSalesforceSession = async (session: RecordingSession) => {
    if (
      inFlightSalesforceAttemptRef.current !== null ||
      salesforceSaveInFlightRef.current !== null ||
      salesforceCredentialActionInFlightRef.current !== null ||
      salesforceParameterizationApplyingRef.current ||
      (inFlightConvertedAttemptRef.current &&
        salesforceSourceMetaRef.current?.sessionId === session.id &&
        inFlightConvertedAttemptRef.current.sessionId !== session.id) ||
      (convertedSourceMetaRef.current?.sessionId &&
        convertedSourceMetaRef.current.sessionId !== session.id &&
        (convertedSaveInFlightRef.current !== null ||
          convertedCredentialActionInFlightRef.current !== null ||
          convertedParameterizationApplyingRef.current))
    ) {
      return;
    }
    if (recordingModeRef.current !== "proxy") {
      setRecordingMode("proxy", false);
    }
    const initialSelectedId = getSelectedSessionId();
    if (initialSelectedId && initialSelectedId !== session.id) {
      if (
        inFlightConvertedAttemptRef.current &&
        inFlightConvertedAttemptRef.current.sessionId !== session.id
      ) {
        clearInFlightConvertedAttempt();
      }
      void selectSession(session, (id) =>
        api.getRecording(id, { includeRequests: true }),
      );
    }
    const preserveExistingSalesforce =
      !getSelectedSessionId() &&
      Boolean(
        salesforceSourceMetaRef.current &&
          salesforceSourceMetaRef.current.sessionId !== session.id,
      );
    const attemptId = ++salesforceConversionAttemptRef.current;
    const sourceGeneration = preserveExistingSalesforce
      ? salesforceReviewGenerationRef.current
      : advanceSalesforceReviewGeneration();
    const sourceScope = refreshScopeRef.current;
    const sourceProjectId = sourceScope.projectId;
    const startedRevision = sessionRevisionsRef.current[session.id] ?? 0;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () => {
      const currentSelected = getSelectedSessionId();
      const selectionMatches =
        !currentSelected || currentSelected === session.id;
      return (
        studioActiveRef.current &&
        discardEpochRef.current === startDiscardEpoch &&
        refreshScopeRef.current === sourceScope &&
        salesforceConversionAttemptRef.current === attemptId &&
        salesforceReviewGenerationRef.current === sourceGeneration &&
        selectionMatches
      );
    };
    const attempt = { attemptId, sessionId: session.id, sourceGeneration };
    inFlightSalesforceAttemptRef.current = attempt;
    setInFlightSalesforceAttempt(attempt);
    try {
      if (!preserveExistingSalesforce) {
        resetSalesforceDraftState({
          clearSourceMeta: true,
          sourceRecordingSessionId: session.id,
        });
      }
      const result = await salesforceTask.run(
        async () => {
          const res = await apiFetch(
            `/recorder/${session.id}/export?format=har`,
          );
          if (!res.ok) {
            const payload = await res
              .json()
              .catch(() => ({ error: "Failed to export HAR" }));
            throw new Error(payload.error || "Failed to export HAR");
          }
          const blob = await res.blob();
          const file = new File(
            [blob],
            `${safeRecordingFileName(session.name)}.har`,
            { type: blob.type || "application/json" },
          );
          const response = await api.importSalesforce(file, {
            name: `${session.name} Salesforce HTTP`,
            base_url: session.base_url,
            project_id: sourceProjectId,
          });
          if (!requestIsCurrent()) {
            sourceSecretSessions.discardUnaccepted(
              sourceProjectId,
              response.source_secret_session_id,
            );
            throw new Error(
              "The recording source changed while Salesforce review was running.",
            );
          }
          sourceSecretSessions.replace(
            "salesforce",
            sourceProjectId,
            response.source_secret_session_id,
          );
          return response;
        },
        { clearValue: !preserveExistingSalesforce },
      );
      if (!requestIsCurrent()) return;
      if (
        inFlightConvertedAttemptRef.current &&
        inFlightConvertedAttemptRef.current.sessionId !== session.id
      ) {
        clearInFlightConvertedAttempt();
      }
      if (preserveExistingSalesforce) {
        resetSalesforceDraftState({
          advanceGeneration: true,
          sourceRecordingSessionId: session.id,
        });
      }
      if (
        convertedSourceMetaRef.current &&
        convertedSourceMetaRef.current.sessionId !== session.id
      ) {
        resetConvertedDraftState({
          advanceGeneration: true,
          clearSourceMeta: true,
          clearTask: true,
          clearSecretSession: true,
          sourceRecordingSessionId: null,
        });
      }
      if (!getSelectedSessionId()) {
        setUnselectedProxySessionId(session.id);
      }
      const nextSalesforceMeta = {
        sessionId: session.id,
        sessionName: session.name,
        baseUrl: session.base_url,
        revision: startedRevision,
      };
      salesforceSourceMetaRef.current = nextSalesforceMeta;
      setSalesforceSourceMeta(nextSalesforceMeta);
      notifyProxySalesforceArrived();
      showFeedback(
        `Salesforce HTTP draft generated with ${result.script?.actions?.length || 0} actions`,
      );
    } catch (e: any) {
      if (requestIsCurrent()) {
        if (!preserveExistingSalesforce) {
          salesforceSourceRecordingSessionIDRef.current = null;
          sourceSecretSessions.clear("salesforce");
          if (
            !getSelectedSessionId() &&
            convertedSourceMetaRef.current?.sessionId !== session.id
          ) {
            setUnselectedProxySessionId((current) =>
              current === session.id ? null : current,
            );
          }
        }
        showFeedback(e.message, "error");
      }
    } finally {
      if (inFlightSalesforceAttemptRef.current?.attemptId === attemptId) {
        inFlightSalesforceAttemptRef.current = null;
        setInFlightSalesforceAttempt(null);
      }
    }
  };

  const buildReviewedScript = (): ScriptDefinition | null => {
    const current = convertTaskValueRef.current;
    const script = recorderImportReviewScript(current);
    if (!script) {
      return null;
    }
    return attachImportCorrelationSuggestions(
      script,
      "recorder",
      current?.correlations,
    );
  };

  const handleApplyConvertedSecretBindings = async (
    bindings: SecretBindingSelection[],
  ) => {
    const result = convertTaskValueRef.current;
    const script = buildReviewedScript();
    if (!result || !script) return;
    const sourceGeneration = convertedReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const resolved = await api.applySecretBindings({ script, bindings });
    if (
      convertedReviewGenerationRef.current !== sourceGeneration ||
      refreshScopeRef.current !== sourceRecorderScope
    ) {
      throw new Error(
        "The recording conversion changed while credentials were being prepared. Review the current draft and try again.",
      );
    }
    const preparedScript = attachImportCorrelationSuggestions(
      resolved.script,
      "recorder",
      result.correlations,
    );
    convertedPreparedScriptRef.current = preparedScript;
    updateSavedConvertedRecord(null);
    updateSavedConvertedGeneration(null);
    const nextScripts = result.scripts?.length
      ? result.scripts.map((entry, index) =>
          index === 0 ? preparedScript : entry,
        )
      : [preparedScript];
    const nextConverted = {
      ...result,
      script: preparedScript,
      scripts: nextScripts,
      secret_binding_requirements: resolved.secret_binding_requirements,
      ...updatedSingleScriptDraftExpiry(
        script,
        preparedScript,
        resolved.import_draft_expires_at,
        nextScripts.length,
      ),
    };
    convertTaskValueRef.current = nextConverted;
    convertTask.setValue(nextConverted);
  };

  const handleConvertedProjectSecretsConfigured = useCallback(
    (names: readonly string[]) => {
      if (names.length > 0) {
        convertedConfiguredSecretsSeqRef.current += 1;
        setConvertedConfiguredSecretsSeq(
          convertedConfiguredSecretsSeqRef.current,
        );
        setConvertedConfiguredCredentialReviewIdentity(
          convertedCredentialReviewIdentity,
        );
      }
    },
    [convertedCredentialReviewIdentity],
  );

  const handleApplyConvertedParameterization = (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    _selectedIds: string[],
    importDraftExpiresAt?: string,
  ) => {
    const result = convertTaskValueRef.current;
    if (!result) return;
    const previousScript = recorderImportReviewScript(result);
    advanceConvertedReviewGeneration();
    const preparedScript = attachImportCorrelationSuggestions(
      parameterizedScript,
      "recorder",
      result.correlations,
    );
    convertedPreparedScriptRef.current = null;
    const nextScripts = result.scripts?.length
      ? result.scripts.map((entry, index) =>
          index === 0 ? preparedScript : entry,
        )
      : [preparedScript];
    const nextConverted = {
      ...result,
      script: preparedScript,
      scripts: nextScripts,
      ...updatedSingleScriptDraftExpiry(
        previousScript,
        preparedScript,
        importDraftExpiresAt,
        nextScripts.length,
      ),
    };
    convertTaskValueRef.current = nextConverted;
    convertTask.setValue(nextConverted);
  };

  const prepareConvertedScript = async (
    startDiscardEpoch = discardEpochRef.current,
    allowExpiredRetry = false,
  ): Promise<ScriptDefinition | null> => {
    const current = convertTaskValueRef.current;
    if (
      !allowExpiredRetry &&
      !recorderImportStoredScript(current) &&
      importDraftExpiryStatus(current?.import_draft_expires_at)?.expired
    ) {
      throw new Error(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
      );
    }
    const requirements = current?.secret_binding_requirements || [];
    if (requirements.length === 0) return buildReviewedScript();
    const reviewedScript = buildReviewedScript();
    const fallbackSelectedCount = requirements.filter(
      requirementNeedsSecretBinding,
    ).length;
    const selectedBindingCount = activeSelectedSecretBindingCount(
      requirements,
      convertedPreparedSecretsRef.current,
      convertedSecretDestStateRef.current,
      fallbackSelectedCount,
    );
    if (allowExpiredRetry && selectedBindingCount === 0) {
      return reviewedScript;
    }
    if (
      !recorderImportStoredScript(current) &&
      importDraftExpiryStatus(current?.import_draft_expires_at)?.expired
    ) {
      throw new Error(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
      );
    }
    const sourceGeneration = convertedReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    convertedPreparedScriptRef.current = null;
    const committed = await convertedCredentialReviewRef.current?.commit();
    if (
      committed &&
      selectedBindingCount === 0 &&
      discardEpochRef.current === startDiscardEpoch &&
      convertedReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope
    ) {
      return reviewedScript;
    }
    return committed &&
      discardEpochRef.current === startDiscardEpoch &&
      convertedReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope
      ? convertedPreparedScriptRef.current
      : null;
  };

  const currentProxyOptionsKey = JSON.stringify({
    parameterizeInputs,
    httpVersionMode,
  });
  const convertOptionsStale = Boolean(
    convertTask.value &&
      convertedOptionsSnapshot !== null &&
      convertedOptionsSnapshot !== currentProxyOptionsKey,
  );
  const convertResultStale = Boolean(
    convertTask.value &&
      ((convertedSourceMeta &&
        (sessionRevisions[convertedSourceMeta.sessionId] ?? 0) !==
          convertedSourceMeta.revision) ||
        convertOptionsStale),
  );
  const salesforceResultStale = Boolean(
    salesforceTask.value &&
      salesforceSourceMeta &&
      (sessionRevisions[salesforceSourceMeta.sessionId] ?? 0) !==
        salesforceSourceMeta.revision,
  );
  const resolveSessionForRefresh = (meta: {
    sessionId: string;
    sessionName: string;
    baseUrl?: string;
  }): RecordingSession =>
    (selectedSession?.id === meta.sessionId
      ? selectedSession
      : sessions.find((s) => s.id === meta.sessionId)) ?? {
      id: meta.sessionId,
      name: meta.sessionName,
      status: "stopped",
      started_at: "",
      base_url: meta.baseUrl,
      filters: { exclude_static: true },
    };

  const getConvertedOwnerNameEntry = () => {
    const ownerKey =
      convertedSourceMetaRef.current?.sessionId ||
      selectedSessionRef.current?.id ||
      "__default__";
    return proxyScriptNamesBySessionRef.current[ownerKey];
  };

  const applyProxyNameToScript = (script: ScriptDefinition): ScriptDefinition => {
    const ownerName = getConvertedOwnerNameEntry();
    const draftName = ownerName?.draft ?? "";
    const initialName = ownerName?.initial ?? "";
    const fallbackName =
      initialName ||
      script.name ||
      convertedSourceMetaRef.current?.sessionName ||
      selectedSessionRef.current?.name ||
      "Recorded Script";
    return (
      applyRecordingBaseScriptName(
        [script],
        draftName,
        initialName,
        fallbackName,
      )[0] ?? script
    );
  };

  const studioDirtyLiveRef = useRef(false);
  const requestDraftDirty = Boolean(
    selectedRequest &&
      (requestDraft.step_name !== (selectedRequest.step_name || "") ||
        requestDraft.transaction_name !==
          (selectedRequest.transaction_name || "") ||
        requestDraft.note !== (selectedRequest.note || "") ||
        requestDraft.think_time_ms !== (selectedRequest.think_time_ms || 0) ||
        requestDraft.excluded !== Boolean(selectedRequest.excluded)),
  );
  const requestDraftDirtyRef = useRef(requestDraftDirty);
  requestDraftDirtyRef.current = requestDraftDirty;
  const selectedRequestRef = useRef(selectedRequest);
  selectedRequestRef.current = selectedRequest;
  const convertTaskValueRef = useRef(convertTask.value);
  convertTaskValueRef.current = convertTask.value;
  const salesforceTaskValueRef = useRef(salesforceTask.value);
  salesforceTaskValueRef.current = salesforceTask.value;
  const selectedSessionNameRef = useRef(selectedSession?.name);
  selectedSessionNameRef.current = selectedSession?.name;

  const getConvertedSecretSignature = () =>
    buildSecretBindingSignature(
      convertTaskValueRef.current?.secret_binding_requirements,
      convertedPreparedSecretsRef.current,
      convertedSecretDestStateRef.current,
      convertedConfiguredSecretsSeqRef.current,
    );
  const getSalesforceSecretSignature = () =>
    buildSecretBindingSignature(
      salesforceTaskValueRef.current?.secret_binding_requirements,
      salesforcePreparedSecretsRef.current,
      salesforceSecretDestStateRef.current,
      salesforceConfiguredSecretsSeqRef.current,
    );
  useEffect(() => {
    if (
      savedConvertedRecordRef.current &&
      savedConvertedRecordRef.current.secretSignature === null
    ) {
      savedConvertedRecordRef.current.secretSignature =
        getConvertedSecretSignature();
    }
    if (
      savedSalesforceRecordRef.current &&
      savedSalesforceRecordRef.current.secretSignature === null
    ) {
      savedSalesforceRecordRef.current.secretSignature =
        getSalesforceSecretSignature();
    }
  });

  const resetSelectedRequestDraft = useCallback(() => {
    const currentReq = selectedRequestRef.current;
    if (currentReq) {
      setRequestDraft({
        step_name: currentReq.step_name || "",
        transaction_name: currentReq.transaction_name || "",
        note: currentReq.note || "",
        think_time_ms: currentReq.think_time_ms || 0,
        excluded: Boolean(currentReq.excluded),
      });
    }
    requestDraftDirtyRef.current = false;
  }, [setRequestDraft]);

  const isSalesforceDraftStillDirty = () => {
    const currentSalesforce = salesforceTaskValueRef.current;
    if (!currentSalesforce) return false;
    const currentCredSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforce,
      currentSalesforce.script || currentSalesforce.scripts?.[0],
      currentSalesforce.secret_binding_requirements,
    );
    const currentSavedCred = Boolean(
      savedSalesforceRecordRef.current &&
        savedSalesforceRecordRef.current.generation ===
          salesforceReviewGenerationRef.current &&
        currentCredSave,
    );
    const currentPostSaveSecretEdited = Boolean(
      !currentSavedCred &&
        savedSalesforceRecordRef.current &&
        savedSalesforceRecordRef.current.generation ===
          salesforceReviewGenerationRef.current &&
        savedSalesforceRecordRef.current.secretSignature !== null &&
        savedSalesforceRecordRef.current.secretSignature !==
          getSalesforceSecretSignature(),
    );
    return (
      savedSalesforceGenerationRef.current !==
        salesforceReviewGenerationRef.current || currentPostSaveSecretEdited
    );
  };

  const isConvertedDraftStillDirty = () => {
    const currentConverted = convertTaskValueRef.current;
    if (!currentConverted || recorderImportStoredScript(currentConverted)) {
      return false;
    }
    const reviewScript = recorderImportReviewScript(currentConverted);
    const currentCredSave = credentialPreservingImportDraftRequiresSave(
      currentConverted,
      reviewScript,
      currentConverted.secret_binding_requirements,
    );
    const currentSavedCred = Boolean(
      savedConvertedRecordRef.current &&
        savedConvertedRecordRef.current.generation ===
          convertedReviewGenerationRef.current &&
        currentCredSave,
    );
    const currentPostSaveSecretEdited = Boolean(
      !currentSavedCred &&
        savedConvertedRecordRef.current &&
        savedConvertedRecordRef.current.generation ===
          convertedReviewGenerationRef.current &&
        savedConvertedRecordRef.current.secretSignature !== null &&
        savedConvertedRecordRef.current.secretSignature !==
          getConvertedSecretSignature(),
    );
    const ownerName = getConvertedOwnerNameEntry();
    const currentEffectiveName =
      ownerName?.draft?.trim() ||
      ownerName?.initial ||
      reviewScript?.name ||
      convertedSourceMetaRef.current?.sessionName ||
      selectedSessionNameRef.current ||
      "Recorded Script";
    return (
      savedConvertedGenerationRef.current !==
        convertedReviewGenerationRef.current ||
      (!currentSavedCred &&
        savedProxyScriptNameRef.current !== currentEffectiveName) ||
      currentPostSaveSecretEdited
    );
  };

  const handleEditConvertedScript = async () => {
    if (
      hasConvertedPendingLock() ||
      convertedCredentialActionInFlightRef.current !== null ||
      convertedCredentialActionInProgress ||
      convertResultStale
    ) {
      return;
    }
    const actionToken = ++convertedCredentialActionTokenRef.current;
    convertedCredentialActionInFlightRef.current = actionToken;
    setConvertedCredentialActionInProgress(true);
    const sourceGeneration = convertedReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const sourceMeta = convertedSourceMeta;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () =>
      studioActiveRef.current &&
      discardEpochRef.current === startDiscardEpoch &&
      convertedReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope &&
      (sourceMeta === null ||
        (sessionRevisionsRef.current[sourceMeta.sessionId] ?? 0) ===
          sourceMeta.revision);
    try {
      const result = convertTask.value;
      const storedFromResult = recorderImportStoredScript(result);
      const reviewedScript = buildReviewedScript();
      const requiresCredentialSave = credentialPreservingImportDraftRequiresSave(
        result,
        reviewedScript,
        result?.secret_binding_requirements,
      );
      const ownerName = getConvertedOwnerNameEntry();
      const currentEffectiveName = reviewedScript
        ? applyProxyNameToScript(reviewedScript).name
        : ownerName?.draft?.trim() ||
          ownerName?.initial ||
          convertedSourceMetaRef.current?.sessionName ||
          selectedSessionNameRef.current ||
          "Recorded Script";
      const reusableSavedRecord =
        savedConvertedRecordRef.current &&
        savedConvertedRecordRef.current.generation === sourceGeneration &&
        (requiresCredentialSave ||
          savedConvertedRecordRef.current.name === currentEffectiveName) &&
        (requiresCredentialSave ||
          savedConvertedRecordRef.current.secretSignature === null ||
          savedConvertedRecordRef.current.secretSignature ===
            getConvertedSecretSignature())
          ? savedConvertedRecordRef.current
          : null;

      // A conversion that is already stored (or already saved during an earlier
      // stay-in-review save of this exact draft) opens as that stored script
      // without re-POSTing a consumed attestation or duplicating it.
      if (storedFromResult && (result?.secret_binding_requirements?.length || 0) === 0) {
        let confirmedDiscardRequestDraft = false;
        if (requestDraftDirtyRef.current) {
          if (
            typeof window !== "undefined" &&
            !(await confirmAction(
              "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
              {
                title: "Discard unsaved request edits?",
                confirmLabel: "Discard & open editor",
                destructive: true,
              },
            ))
          ) {
            return;
          }
          confirmedDiscardRequestDraft = true;
        }
        if (!requestIsCurrent()) return;
        const persistedStored = reviewedScript
          ? withFallbackPersistedScript(
              storedFromResult,
              applyProxyNameToScript(reviewedScript),
            )
          : storedFromResult;
        const otherStillDirty =
          isSalesforceDraftStillDirty() ||
          (!confirmedDiscardRequestDraft && requestDraftDirtyRef.current);
        navigationGuardRunner.runGuarded(
          () => {
            if (confirmedDiscardRequestDraft) {
              resetSelectedRequestDraft();
            }
            const stillDirty =
              isSalesforceDraftStillDirty() || requestDraftDirtyRef.current;
            studioDirtyLiveRef.current = stillDirty;
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            onImported?.({ scripts: [persistedStored] });
          },
          otherStillDirty ? [] : ["RecordingStudio"],
        );
        return;
      }
      if (storedFromResult) {
        await handleSaveConvertedScript();
        return;
      }

      if (reusableSavedRecord && (Boolean(onImported) || requiresCredentialSave)) {
        if (!onImported) {
          showFeedback(
            "Save this credential-preserving import before opening it in the Visual Editor.",
            "error",
          );
          return;
        }
        let confirmedDiscardRequestDraft = false;
        if (requestDraftDirtyRef.current) {
          if (
            typeof window !== "undefined" &&
            !(await confirmAction(
              "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
              {
                title: "Discard unsaved request edits?",
                confirmLabel: "Discard & open editor",
                destructive: true,
              },
            ))
          ) {
            return;
          }
          confirmedDiscardRequestDraft = true;
        }
        if (!requestIsCurrent()) return;
        const savedToOpen = reusableSavedRecord.script;
        const otherStillDirty =
          isSalesforceDraftStillDirty() ||
          (!confirmedDiscardRequestDraft && requestDraftDirtyRef.current);
        navigationGuardRunner.runGuarded(
          () => {
            if (confirmedDiscardRequestDraft) {
              resetSelectedRequestDraft();
            }
            const stillDirty =
              isSalesforceDraftStillDirty() || requestDraftDirtyRef.current;
            studioDirtyLiveRef.current = stillDirty;
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            onImported({ scripts: [savedToOpen] });
          },
          otherStillDirty ? [] : ["RecordingStudio"],
        );
        return;
      }

      if (requiresCredentialSave) {
        if (!onImported) {
          showFeedback(
            "Save this credential-preserving import before opening it in the Visual Editor.",
            "error",
          );
          return;
        }
        await handleSaveConvertedScript();
        return;
      }

      let confirmedDiscardRequestDraft = false;
      if (requestDraftDirtyRef.current) {
        if (
          typeof window !== "undefined" &&
          !(await confirmAction(
            "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
            {
              title: "Discard unsaved request edits?",
              confirmLabel: "Discard & open editor",
              destructive: true,
            },
          ))
        ) {
          return;
        }
        confirmedDiscardRequestDraft = true;
      }
      if (!requestIsCurrent()) return;
      const prepared = await prepareConvertedScript(startDiscardEpoch);
      if (prepared && requestIsCurrent()) {
        const named = applyProxyNameToScript(prepared);
        const convertedScriptCount = result?.scripts?.length
          ? result.scripts.length
          : 1;
        const hasCompanionConvertedScripts = convertedScriptCount > 1;
        const otherStillDirty =
          isSalesforceDraftStillDirty() ||
          (!confirmedDiscardRequestDraft && requestDraftDirtyRef.current);
        navigationGuardRunner.runGuarded(
          () => {
            if (confirmedDiscardRequestDraft) {
              resetSelectedRequestDraft();
            }
            const stillDirty =
              isSalesforceDraftStillDirty() ||
              requestDraftDirtyRef.current ||
              hasCompanionConvertedScripts;
            studioDirtyLiveRef.current = stillDirty;
            if (!hasCompanionConvertedScripts) {
              setHandedOffLane("converted");
            }
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            onEdit?.(named);
          },
          otherStillDirty ? [] : ["RecordingStudio"],
        );
      }
    } catch (error: unknown) {
      if (requestIsCurrent()) {
        showFeedback(
          error instanceof Error && error.message
            ? error.message
            : "Failed to prepare the script for the Visual Editor.",
          "error",
        );
      }
    } finally {
      if (convertedCredentialActionTokenRef.current === actionToken) {
        convertedCredentialActionInFlightRef.current = null;
        if (studioActiveRef.current) {
          setConvertedCredentialActionInProgress(false);
        }
      }
    }
  };

  const handleSaveConvertedScript = async (options?: {
    skipUnappliedPrompt?: boolean;
  }) => {
    if (
      convertedSaveInFlightRef.current ||
      hasConvertedPendingLock() ||
      convertResultStale
    ) {
      return;
    }
    const sourceGeneration = convertedReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const sourceProjectId = sourceRecorderScope.projectId;
    const sourceMeta = convertedSourceMeta;
    const sourceRecordingSessionId =
      convertedSourceRecordingSessionIDRef.current || undefined;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () =>
      studioActiveRef.current &&
      discardEpochRef.current === startDiscardEpoch &&
      convertedReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope &&
      (sourceMeta === null ||
        (sessionRevisionsRef.current[sourceMeta.sessionId] ?? 0) ===
          sourceMeta.revision);

    const currentResult = convertTask.value;
    const currentReviewedScript = buildReviewedScript();
    const requiresCredentialSave = credentialPreservingImportDraftRequiresSave(
      currentResult,
      currentReviewedScript,
      currentResult?.secret_binding_requirements,
    );
    const hasSavedCredConvertedNow = Boolean(
      savedConvertedRecordRef.current &&
        savedConvertedRecordRef.current.generation === sourceGeneration &&
        requiresCredentialSave,
    );
    const candidateNamedConverted = currentReviewedScript
      ? applyProxyNameToScript(currentReviewedScript)
      : null;
    const candidateConvertedFolderId =
      candidateNamedConverted?.folder_id ?? folderId ?? null;
    const retainedConvertedBeforePrepare = convertedBatchSaveOperationRef.current;
    const matchingUncertainConverted =
      retainedConvertedBeforePrepare &&
      retainedConvertedBeforePrepare.uncertain &&
      retainedConvertedBeforePrepare.generation === sourceGeneration &&
      retainedConvertedBeforePrepare.projectId === sourceProjectId &&
      retainedConvertedBeforePrepare.folderId === candidateConvertedFolderId &&
      retainedConvertedBeforePrepare.recordingSessionId ===
        sourceRecordingSessionId &&
      retainedConvertedBeforePrepare.secretSignature ===
        getConvertedSecretSignature() &&
      candidateNamedConverted &&
      retainedConvertedBeforePrepare.scriptName ===
        candidateNamedConverted.name &&
      retainedConvertedBeforePrepare.scripts?.length === 1
        ? retainedConvertedBeforePrepare
        : null;
    const convertedIsExpired = Boolean(
      !recorderImportStoredScript(currentResult) &&
        importDraftExpiryStatus(currentResult?.import_draft_expires_at)?.expired,
    );
    const paramHandle = convertedParamReviewRef.current;
    if (
      !options?.skipUnappliedPrompt &&
      !hasSavedCredConvertedNow &&
      !(matchingUncertainConverted && convertedIsExpired) &&
      paramHandle &&
      paramHandle.userModified &&
      paramHandle.unappliedCount > 0
    ) {
      setUnappliedParamPrompt({
        target: "converted",
        count: paramHandle.unappliedCount,
        applying: false,
        error: null,
      });
      return;
    }

    const ownerName = getConvertedOwnerNameEntry();
    const currentEffectiveName = candidateNamedConverted
      ? candidateNamedConverted.name
      : ownerName?.draft?.trim() ||
        ownerName?.initial ||
        convertedSourceMetaRef.current?.sessionName ||
        selectedSessionNameRef.current ||
        "Recorded Script";
    const reusableSavedRecord =
      savedConvertedRecordRef.current &&
      savedConvertedRecordRef.current.generation === sourceGeneration &&
      (requiresCredentialSave ||
        savedConvertedRecordRef.current.name === currentEffectiveName) &&
      (requiresCredentialSave ||
        savedConvertedRecordRef.current.secretSignature === null ||
        savedConvertedRecordRef.current.secretSignature ===
          getConvertedSecretSignature())
        ? savedConvertedRecordRef.current
        : null;
    if (reusableSavedRecord) {
      const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
      const stillDirty =
        isSalesforceDraftStillDirty() || hasUnsavedRequestDraft;
      studioDirtyLiveRef.current = stillDirty;
      if (!stillDirty) {
        navigationGuardRunner.markClean("RecordingStudio");
      }
      const keepInReview =
        !requestIsCurrent() ||
        stillDirty ||
        navigationGuardRunner.hasDirtyGuard();
      onImported?.({
        scripts: [reusableSavedRecord.script],
        ...(keepInReview ? { stayInImportReview: true } : {}),
      });
      if (requestIsCurrent()) {
        showFeedback(
          `Script "${reusableSavedRecord.script.name}" is already in the script library${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
        );
      }
      return;
    }

    if (!matchingUncertainConverted && convertedIsExpired) {
      showFeedback(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
        "error",
      );
      return;
    }

    const saveToken = {};
    convertedSaveInFlightRef.current = saveToken;
    setConvertedSaveInProgress(true);
    try {
      const allowExpiredRetry = matchingUncertainConverted !== null;
      let script: ScriptDefinition;
      let currentSecretSignature: string;
      if (matchingUncertainConverted?.scripts?.[0]) {
        script = matchingUncertainConverted.scripts[0];
        currentSecretSignature = matchingUncertainConverted.secretSignature;
      } else {
        const hasSecretRequirements =
          (convertTaskValueRef.current?.secret_binding_requirements?.length || 0) > 0;
        const preparedScript = await prepareConvertedScript(
          startDiscardEpoch,
          allowExpiredRetry,
        );
        if (!requestIsCurrent()) return;
        if (!preparedScript) {
          if (hasSecretRequirements) return;
          const stored = recorderImportStoredScript(convertTaskValueRef.current);
          if (stored) {
            const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
            const stillDirty =
              isSalesforceDraftStillDirty() || hasUnsavedRequestDraft;
            studioDirtyLiveRef.current = stillDirty;
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            const keepInReview =
              !requestIsCurrent() ||
              stillDirty ||
              navigationGuardRunner.hasDirtyGuard();
            onImported?.({
              scripts: [stored],
              ...(keepInReview ? { stayInImportReview: true } : {}),
            });
            showFeedback(
              `Script "${stored.name}" is already in the script library${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
            );
          }
          return;
        }
        script = applyProxyNameToScript(preparedScript);
        const stored = recorderImportStoredScript(convertTaskValueRef.current);
        if (stored) {
          const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
          const stillDirty =
            isSalesforceDraftStillDirty() || hasUnsavedRequestDraft;
          studioDirtyLiveRef.current = stillDirty;
          if (!stillDirty) {
            navigationGuardRunner.markClean("RecordingStudio");
          }
          const keepInReview =
            !requestIsCurrent() ||
            stillDirty ||
            navigationGuardRunner.hasDirtyGuard();
          onImported?.({
            scripts: [withFallbackPersistedScript(stored, script)],
            ...(keepInReview ? { stayInImportReview: true } : {}),
          });
          showFeedback(
            `Script "${stored.name}" is already in the script library${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
          );
          return;
        }
        if (
          !allowExpiredRetry &&
          importDraftExpiryStatus(
            convertTaskValueRef.current?.import_draft_expires_at,
          )?.expired
        ) {
          throw new Error(
            "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
          );
        }
        currentSecretSignature = getConvertedSecretSignature();
      }
      if (!sourceRecordingSessionId) {
        throw new Error(
          "The source recording session is unavailable. Generate the recording preview again before saving.",
        );
      }
      const destinationFolderId = script.folder_id ?? folderId ?? null;
      const retained = convertedBatchSaveOperationRef.current;
      const reuseRetained = Boolean(
        retained &&
          retained.generation === sourceGeneration &&
          retained.projectId === sourceProjectId &&
          retained.folderId === destinationFolderId &&
          retained.recordingSessionId === sourceRecordingSessionId &&
          retained.secretSignature === currentSecretSignature &&
          retained.scriptName === script.name,
      );
      const operationId =
        reuseRetained && retained
          ? retained.operationId
          : `recording-proxy-import-${createReplaySessionId()}`;
      const operation = {
        generation: sourceGeneration,
        projectId: sourceProjectId,
        folderId: destinationFolderId,
        recordingSessionId: sourceRecordingSessionId,
        secretSignature: currentSecretSignature,
        scriptName: script.name,
        operationId,
        uncertain: reuseRetained && retained ? retained.uncertain : false,
        scripts: [script],
      };
      convertedBatchSaveOperationRef.current = operation;
      let response: Awaited<ReturnType<typeof api.commitGenericImportBatch>>;
      try {
        response = await api.commitGenericImportBatch({
          scripts: [script],
          folder_id: destinationFolderId,
          operation_id: operationId,
          source_profile: "recorder",
          source_recording_session_ids: [sourceRecordingSessionId],
        });
      } catch (error) {
        if (!requestIsCurrent()) {
          throw error;
        }
        if (isDraftAttestationRejectedError(error)) {
          if (convertedBatchSaveOperationRef.current === operation) {
            convertedBatchSaveOperationRef.current = null;
          }
          if (studioActiveRef.current) setPendingProxyBatchSave(false);
          throw new Error(
            "The controller rejected this expired or invalid draft. Run conversion again before saving.",
          );
        }
        if (!operation.uncertain && isPreClaimValidationError(error)) {
          if (convertedBatchSaveOperationRef.current === operation) {
            convertedBatchSaveOperationRef.current = null;
          }
          if (studioActiveRef.current) setPendingProxyBatchSave(false);
          throw error;
        }
        operation.uncertain = true;
        if (studioActiveRef.current) setPendingProxyBatchSave(true);
        throw error;
      }
      if (response.count !== 1 || response.scripts.length !== 1) {
        if (requestIsCurrent()) {
          operation.uncertain = true;
          if (studioActiveRef.current) setPendingProxyBatchSave(true);
        }
        throw new Error(
          "The atomic recording import save did not return the stored script. Retry the same save to reconcile its result.",
        );
      }
      if (convertedBatchSaveOperationRef.current === operation) {
        convertedBatchSaveOperationRef.current = null;
      }
      if (studioActiveRef.current && requestIsCurrent()) {
        setPendingProxyBatchSave(false);
      }
      const savedScript = response.scripts[0];
      const persistedScript = withFallbackPersistedScript(savedScript, script);
      const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
      let stillDirty = false;
      if (requestIsCurrent()) {
        updateSavedConvertedGeneration(sourceGeneration);
        updateSavedProxyScriptName(script.name);
        updateSavedConvertedRecord({
          generation: sourceGeneration,
          name: script.name,
          secretSignature: null,
          script: persistedScript,
        });
        stillDirty =
          isSalesforceDraftStillDirty() || hasUnsavedRequestDraft;
        studioDirtyLiveRef.current = stillDirty;
        if (!stillDirty) {
          navigationGuardRunner.markClean("RecordingStudio");
        }
      }
      const keepInReview =
        !requestIsCurrent() ||
        stillDirty ||
        navigationGuardRunner.hasDirtyGuard();
      onImported?.({
        scripts: [persistedScript],
        ...(response.warnings?.length ? { warnings: response.warnings } : {}),
        ...(keepInReview ? { stayInImportReview: true } : {}),
      });
      if (!requestIsCurrent()) return;
      showFeedback(
        `Script "${script.name}" created with ${convertTask.value?.correlations?.length || 0} correlations detected${importWarningsText(response.warnings)}${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
      );
    } catch (e: any) {
      if (requestIsCurrent()) showFeedback(e.message, "error");
    } finally {
      if (convertedSaveInFlightRef.current === saveToken) {
        convertedSaveInFlightRef.current = null;
        if (studioActiveRef.current) setConvertedSaveInProgress(false);
      }
    }
  };

  const handleApplySalesforceSecretBindings = async (
    bindings: SecretBindingSelection[],
  ) => {
    const result = salesforceTaskValueRef.current;
    const script = result?.script || result?.scripts?.[0];
    if (!result || !script) return;
    const sourceGeneration = salesforceReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const resolved = await api.applySecretBindings({ script, bindings });
    if (
      salesforceReviewGenerationRef.current !== sourceGeneration ||
      refreshScopeRef.current !== sourceRecorderScope
    ) {
      throw new Error(
        "The Salesforce draft changed while credentials were being prepared. Review the current draft and try again.",
      );
    }
    salesforcePreparedScriptRef.current = resolved.script;
    updateSavedSalesforceRecord(null);
    updateSavedSalesforceGeneration(null);
    const nextScripts = result.scripts?.length
      ? result.scripts.map((entry, index) =>
          index === 0 ? resolved.script : entry,
        )
      : [resolved.script];
    const nextSalesforce = {
      ...result,
      script: resolved.script,
      scripts: nextScripts,
      secret_binding_requirements: resolved.secret_binding_requirements,
      ...updatedSingleScriptDraftExpiry(
        script,
        resolved.script,
        resolved.import_draft_expires_at,
        nextScripts.length,
      ),
    };
    salesforceTaskValueRef.current = nextSalesforce;
    salesforceTask.setValue(nextSalesforce);
  };

  const handleSalesforceProjectSecretsConfigured = useCallback(
    (names: readonly string[]) => {
      if (names.length > 0) {
        salesforceConfiguredSecretsSeqRef.current += 1;
        setSalesforceConfiguredSecretsSeq(
          salesforceConfiguredSecretsSeqRef.current,
        );
        setSalesforceConfiguredCredentialReviewIdentity(
          salesforceCredentialReviewIdentity,
        );
      }
    },
    [salesforceCredentialReviewIdentity],
  );

  const handleApplySalesforceParameterization = (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    _selectedIds: string[],
    importDraftExpiresAt?: string,
  ) => {
    const result = salesforceTaskValueRef.current;
    if (!result) return;
    const previousScript = result.script || result.scripts?.[0];
    advanceSalesforceReviewGeneration();
    salesforcePreparedScriptRef.current = null;
    const nextScripts = result.scripts?.length
      ? result.scripts.map((entry, index) =>
          index === 0 ? parameterizedScript : entry,
        )
      : [parameterizedScript];
    const nextSalesforce = {
      ...result,
      script: parameterizedScript,
      scripts: nextScripts,
      ...updatedSingleScriptDraftExpiry(
        previousScript,
        parameterizedScript,
        importDraftExpiresAt,
        nextScripts.length,
      ),
    };
    salesforceTaskValueRef.current = nextSalesforce;
    salesforceTask.setValue(nextSalesforce);
  };

  const prepareSalesforceScript = async (
    startDiscardEpoch = discardEpochRef.current,
    allowExpiredRetry = false,
  ): Promise<ScriptDefinition | null> => {
    const result = salesforceTaskValueRef.current;
    const script = result?.script || result?.scripts?.[0];
    if (!script) return null;
    if (
      !allowExpiredRetry &&
      importDraftExpiryStatus(result?.import_draft_expires_at)?.expired
    ) {
      throw new Error(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
      );
    }
    const requirements = result?.secret_binding_requirements || [];
    if (requirements.length === 0) return script;
    const fallbackSelectedCount = requirements.filter(
      requirementNeedsSecretBinding,
    ).length;
    const selectedBindingCount = activeSelectedSecretBindingCount(
      requirements,
      salesforcePreparedSecretsRef.current,
      salesforceSecretDestStateRef.current,
      fallbackSelectedCount,
    );
    if (allowExpiredRetry && selectedBindingCount === 0) {
      return script;
    }
    if (importDraftExpiryStatus(result?.import_draft_expires_at)?.expired) {
      throw new Error(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
      );
    }
    const sourceGeneration = salesforceReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    salesforcePreparedScriptRef.current = null;
    const committed = await salesforceCredentialReviewRef.current?.commit();
    if (
      committed &&
      selectedBindingCount === 0 &&
      discardEpochRef.current === startDiscardEpoch &&
      salesforceReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope
    ) {
      return script;
    }
    return committed &&
      discardEpochRef.current === startDiscardEpoch &&
      salesforceReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope
      ? salesforcePreparedScriptRef.current
      : null;
  };

  const handleEditSalesforceScript = async () => {
    if (
      hasSalesforcePendingLock() ||
      salesforceCredentialActionInFlightRef.current !== null ||
      salesforceCredentialActionInProgress ||
      salesforceResultStale
    ) {
      return;
    }
    const actionToken = ++salesforceCredentialActionTokenRef.current;
    salesforceCredentialActionInFlightRef.current = actionToken;
    setSalesforceCredentialActionInProgress(true);
    const sourceGeneration = salesforceReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const sourceMeta = salesforceSourceMeta;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () =>
      studioActiveRef.current &&
      discardEpochRef.current === startDiscardEpoch &&
      salesforceReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope &&
      (sourceMeta === null ||
        (sessionRevisionsRef.current[sourceMeta.sessionId] ?? 0) ===
          sourceMeta.revision);
    try {
      const result = salesforceTask.value;
      const reviewedScript = result?.script || result?.scripts?.[0];
      const requiresCredentialSave = credentialPreservingImportDraftRequiresSave(
        result,
        reviewedScript,
        result?.secret_binding_requirements,
      );
      const reusableSalesforceRecord =
        savedSalesforceRecordRef.current &&
        savedSalesforceRecordRef.current.generation === sourceGeneration &&
        (requiresCredentialSave ||
          savedSalesforceRecordRef.current.secretSignature === null ||
          savedSalesforceRecordRef.current.secretSignature ===
            getSalesforceSecretSignature())
          ? savedSalesforceRecordRef.current
          : null;
      if (reusableSalesforceRecord && (Boolean(onImported) || requiresCredentialSave)) {
        if (!onImported) {
          showFeedback(
            "Save this credential-preserving import before opening it in the Visual Editor.",
            "error",
          );
          return;
        }
        let confirmedDiscardRequestDraft = false;
        if (requestDraftDirtyRef.current) {
          if (
            typeof window !== "undefined" &&
            !(await confirmAction(
              "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
              {
                title: "Discard unsaved request edits?",
                confirmLabel: "Discard & open editor",
                destructive: true,
              },
            ))
          ) {
            return;
          }
          confirmedDiscardRequestDraft = true;
        }
        if (!requestIsCurrent()) return;
        const savedToOpen = reusableSalesforceRecord.script;
        const otherStillDirty =
          isConvertedDraftStillDirty() ||
          (!confirmedDiscardRequestDraft && requestDraftDirtyRef.current);
        navigationGuardRunner.runGuarded(
          () => {
            if (confirmedDiscardRequestDraft) {
              resetSelectedRequestDraft();
            }
            const stillDirty =
              isConvertedDraftStillDirty() || requestDraftDirtyRef.current;
            studioDirtyLiveRef.current = stillDirty;
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            onImported({ scripts: [savedToOpen] });
          },
          otherStillDirty ? [] : ["RecordingStudio"],
        );
        return;
      }

      if (requiresCredentialSave) {
        if (!onImported) {
          showFeedback(
            "Save this credential-preserving import before opening it in the Visual Editor.",
            "error",
          );
          return;
        }
        await handleSaveSalesforceScript();
        return;
      }
      let confirmedDiscardRequestDraft = false;
      if (requestDraftDirtyRef.current) {
        if (
          typeof window !== "undefined" &&
          !(await confirmAction(
            "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
            {
              title: "Discard unsaved request edits?",
              confirmLabel: "Discard & open editor",
              destructive: true,
            },
          ))
        ) {
          return;
        }
        confirmedDiscardRequestDraft = true;
      }
      if (!requestIsCurrent()) return;
      const script = await prepareSalesforceScript(startDiscardEpoch);
      if (script && requestIsCurrent()) {
        const salesforceScriptCount = result?.scripts?.length
          ? result.scripts.length
          : 1;
        const hasCompanionSalesforceScripts = salesforceScriptCount > 1;
        const otherStillDirty =
          isConvertedDraftStillDirty() ||
          (!confirmedDiscardRequestDraft && requestDraftDirtyRef.current);
        navigationGuardRunner.runGuarded(
          () => {
            if (confirmedDiscardRequestDraft) {
              resetSelectedRequestDraft();
            }
            const stillDirty =
              isConvertedDraftStillDirty() ||
              requestDraftDirtyRef.current ||
              hasCompanionSalesforceScripts;
            studioDirtyLiveRef.current = stillDirty;
            if (!hasCompanionSalesforceScripts) {
              setHandedOffLane("salesforce");
            }
            if (!stillDirty) {
              navigationGuardRunner.markClean("RecordingStudio");
            }
            onEdit?.(script);
          },
          otherStillDirty ? [] : ["RecordingStudio"],
        );
      }
    } catch (error: unknown) {
      if (requestIsCurrent()) {
        showFeedback(
          error instanceof Error && error.message
            ? error.message
            : "Failed to prepare the Salesforce draft for the Visual Editor.",
          "error",
        );
      }
    } finally {
      if (salesforceCredentialActionTokenRef.current === actionToken) {
        salesforceCredentialActionInFlightRef.current = null;
        if (studioActiveRef.current) {
          setSalesforceCredentialActionInProgress(false);
        }
      }
    }
  };

  const handleSaveSalesforceScript = async (options?: {
    skipUnappliedPrompt?: boolean;
  }) => {
    if (
      salesforceSaveInFlightRef.current ||
      hasSalesforcePendingLock() ||
      salesforceResultStale
    ) {
      return;
    }
    const sourceGeneration = salesforceReviewGenerationRef.current;
    const sourceRecorderScope = refreshScopeRef.current;
    const sourceProjectId = sourceRecorderScope.projectId;
    const sourceMeta = salesforceSourceMeta;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () =>
      studioActiveRef.current &&
      discardEpochRef.current === startDiscardEpoch &&
      salesforceReviewGenerationRef.current === sourceGeneration &&
      refreshScopeRef.current === sourceRecorderScope &&
      (sourceMeta === null ||
        (sessionRevisionsRef.current[sourceMeta.sessionId] ?? 0) ===
          sourceMeta.revision);

    const currentSalesforceResult = salesforceTask.value;
    const currentSalesforceScript =
      currentSalesforceResult?.script || currentSalesforceResult?.scripts?.[0];
    const requiresCredentialSave = credentialPreservingImportDraftRequiresSave(
      currentSalesforceResult,
      currentSalesforceScript,
      currentSalesforceResult?.secret_binding_requirements,
    );
    const hasSavedCredSalesforceNow = Boolean(
      savedSalesforceRecordRef.current &&
        savedSalesforceRecordRef.current.generation === sourceGeneration &&
        requiresCredentialSave,
    );
    const candidateSfFolderId =
      currentSalesforceScript?.folder_id ?? folderId ?? null;
    const retainedSfBeforePrepare = salesforceBatchSaveOperationRef.current;
    const matchingUncertainSalesforce =
      retainedSfBeforePrepare &&
      retainedSfBeforePrepare.uncertain &&
      retainedSfBeforePrepare.generation === sourceGeneration &&
      retainedSfBeforePrepare.projectId === sourceProjectId &&
      retainedSfBeforePrepare.folderId === candidateSfFolderId &&
      retainedSfBeforePrepare.secretSignature ===
        getSalesforceSecretSignature() &&
      currentSalesforceScript &&
      retainedSfBeforePrepare.scriptName === currentSalesforceScript.name &&
      retainedSfBeforePrepare.scripts?.length === 1
        ? retainedSfBeforePrepare
        : null;
    const salesforceIsExpired = Boolean(
      importDraftExpiryStatus(currentSalesforceResult?.import_draft_expires_at)
        ?.expired,
    );
    const paramHandle = salesforceParamReviewRef.current;
    if (
      !options?.skipUnappliedPrompt &&
      !hasSavedCredSalesforceNow &&
      !(matchingUncertainSalesforce && salesforceIsExpired) &&
      paramHandle &&
      paramHandle.userModified &&
      paramHandle.unappliedCount > 0
    ) {
      setUnappliedParamPrompt({
        target: "salesforce",
        count: paramHandle.unappliedCount,
        applying: false,
        error: null,
      });
      return;
    }

    const reusableSalesforceRecord =
      savedSalesforceRecordRef.current &&
      savedSalesforceRecordRef.current.generation === sourceGeneration &&
      (requiresCredentialSave ||
        savedSalesforceRecordRef.current.secretSignature === null ||
        savedSalesforceRecordRef.current.secretSignature ===
          getSalesforceSecretSignature())
        ? savedSalesforceRecordRef.current
        : null;
    if (reusableSalesforceRecord) {
      const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
      const stillDirty =
        isConvertedDraftStillDirty() || hasUnsavedRequestDraft;
      studioDirtyLiveRef.current = stillDirty;
      if (!stillDirty) {
        navigationGuardRunner.markClean("RecordingStudio");
      }
      const keepInReview =
        !requestIsCurrent() ||
        stillDirty ||
        navigationGuardRunner.hasDirtyGuard();
      onImported?.({
        scripts: [reusableSalesforceRecord.script],
        ...(keepInReview ? { stayInImportReview: true } : {}),
      });
      if (requestIsCurrent()) {
        showFeedback(
          `Salesforce HTTP script "${reusableSalesforceRecord.script.name}" is already in the script library${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
        );
      }
      return;
    }

    if (!matchingUncertainSalesforce && salesforceIsExpired) {
      showFeedback(
        "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
        "error",
      );
      return;
    }

    const saveToken = {};
    salesforceSaveInFlightRef.current = saveToken;
    setSalesforceSaveInProgress(true);
    try {
      const allowExpiredRetry = matchingUncertainSalesforce !== null;
      let script: ScriptDefinition | null;
      let currentSecretSignature: string;
      if (matchingUncertainSalesforce?.scripts?.[0]) {
        script = matchingUncertainSalesforce.scripts[0];
        currentSecretSignature = matchingUncertainSalesforce.secretSignature;
      } else {
        script = await prepareSalesforceScript(
          startDiscardEpoch,
          allowExpiredRetry,
        );
        if (!script || !requestIsCurrent()) return;
        if (
          !allowExpiredRetry &&
          importDraftExpiryStatus(
            salesforceTaskValueRef.current?.import_draft_expires_at,
          )?.expired
        ) {
          throw new Error(
            "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
          );
        }
        currentSecretSignature = getSalesforceSecretSignature();
      }
      // The Salesforce-analyzed draft is not a verbatim conversion of the
      // recording, so it can never pass the server's provenance attestation —
      // save it without claiming the recording session as its source. The
      // stable batch receipt makes a lost successful response safe to retry.
      const destinationFolderId = script.folder_id ?? folderId ?? null;
      const retained = salesforceBatchSaveOperationRef.current;
      const reuseRetained = Boolean(
        retained &&
          retained.generation === sourceGeneration &&
          retained.projectId === sourceProjectId &&
          retained.folderId === destinationFolderId &&
          retained.secretSignature === currentSecretSignature &&
          retained.scriptName === script.name,
      );
      const operationId =
        reuseRetained && retained
          ? retained.operationId
          : `recording-salesforce-import-${createReplaySessionId()}`;
      const operation = {
        generation: sourceGeneration,
        projectId: sourceProjectId,
        folderId: destinationFolderId,
        secretSignature: currentSecretSignature,
        scriptName: script.name,
        operationId,
        uncertain: reuseRetained && retained ? retained.uncertain : false,
        scripts: [script],
      };
      salesforceBatchSaveOperationRef.current = operation;
      let response: Awaited<ReturnType<typeof api.commitGenericImportBatch>>;
      try {
        response = await api.commitGenericImportBatch({
          scripts: [script],
          folder_id: destinationFolderId,
          operation_id: operationId,
          source_profile: "salesforce",
        });
      } catch (error) {
        if (!requestIsCurrent()) {
          throw error;
        }
        if (isDraftAttestationRejectedError(error)) {
          if (salesforceBatchSaveOperationRef.current === operation) {
            salesforceBatchSaveOperationRef.current = null;
          }
          if (studioActiveRef.current) setPendingSalesforceBatchSave(false);
          throw new Error(
            "The controller rejected this expired or invalid draft. Run conversion again before saving.",
          );
        }
        if (!operation.uncertain && isPreClaimValidationError(error)) {
          if (salesforceBatchSaveOperationRef.current === operation) {
            salesforceBatchSaveOperationRef.current = null;
          }
          if (studioActiveRef.current) setPendingSalesforceBatchSave(false);
          throw error;
        }
        operation.uncertain = true;
        if (studioActiveRef.current) setPendingSalesforceBatchSave(true);
        throw error;
      }
      if (response.count !== 1 || response.scripts.length !== 1) {
        if (requestIsCurrent()) {
          operation.uncertain = true;
          if (studioActiveRef.current) setPendingSalesforceBatchSave(true);
        }
        throw new Error(
          "The atomic Salesforce import save did not return the stored script. Retry the same save to reconcile its result.",
        );
      }
      if (salesforceBatchSaveOperationRef.current === operation) {
        salesforceBatchSaveOperationRef.current = null;
      }
      if (studioActiveRef.current && requestIsCurrent()) {
        setPendingSalesforceBatchSave(false);
      }
      const savedScript = response.scripts[0];
      const persistedSalesforceScript = withFallbackPersistedScript(
        savedScript,
        script,
      );
      const hasUnsavedRequestDraft = requestDraftDirtyRef.current;
      let stillDirty = false;
      if (requestIsCurrent()) {
        updateSavedSalesforceGeneration(sourceGeneration);
        updateSavedSalesforceRecord({
          generation: sourceGeneration,
          secretSignature: null,
          script: persistedSalesforceScript,
        });
        stillDirty =
          isConvertedDraftStillDirty() || hasUnsavedRequestDraft;
        studioDirtyLiveRef.current = stillDirty;
        if (!stillDirty) {
          navigationGuardRunner.markClean("RecordingStudio");
        }
      }
      const keepInReview =
        !requestIsCurrent() ||
        stillDirty ||
        navigationGuardRunner.hasDirtyGuard();
      onImported?.({
        scripts: [persistedSalesforceScript],
        ...(response.warnings?.length ? { warnings: response.warnings } : {}),
        ...(keepInReview ? { stayInImportReview: true } : {}),
      });
      if (!requestIsCurrent()) return;
      showFeedback(
        `Salesforce HTTP script "${script.name}" saved to the script library${importWarningsText(response.warnings)}${hasUnsavedRequestDraft ? " — stayed in Recording Studio because the selected request has unsaved edits" : ""}`,
      );
    } catch (e: any) {
      if (requestIsCurrent()) showFeedback(e.message, "error");
    } finally {
      if (salesforceSaveInFlightRef.current === saveToken) {
        salesforceSaveInFlightRef.current = null;
        if (studioActiveRef.current) setSalesforceSaveInProgress(false);
      }
    }
  };

  useEffect(() => {
    if (!pendingPostParamSaveTarget) return;
    const { target, discardEpoch } = pendingPostParamSaveTarget;
    setPendingPostParamSaveTarget(null);
    if (!studioActiveRef.current || discardEpochRef.current !== discardEpoch) {
      return;
    }
    if (target === "converted") {
      void handleSaveConvertedScript({ skipUnappliedPrompt: true });
    } else {
      void handleSaveSalesforceScript({ skipUnappliedPrompt: true });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pendingPostParamSaveTarget]);

  const handleConfirmApplyUnappliedParam = async () => {
    if (!unappliedParamPrompt || unappliedParamPrompt.applying) return;
    const { target } = unappliedParamPrompt;
    if (
      (target === "converted" && hasConvertedPendingLock()) ||
      (target === "salesforce" && hasSalesforcePendingLock())
    ) {
      return;
    }
    const startScope = refreshScopeRef.current;
    const startDiscardEpoch = discardEpochRef.current;
    const requestIsCurrent = () =>
      studioActiveRef.current &&
      refreshScopeRef.current === startScope &&
      discardEpochRef.current === startDiscardEpoch &&
      (target === "converted"
        ? !hasConvertedPendingLock()
        : !hasSalesforcePendingLock());
    setUnappliedParamPrompt((prev) =>
      prev ? { ...prev, applying: true, error: null } : null,
    );
    const handle =
      target === "converted"
        ? convertedParamReviewRef.current
        : salesforceParamReviewRef.current;
    if (handle && handle.userModified && handle.unappliedCount > 0) {
      const appliedOk = await handle.applySelected();
      if (!requestIsCurrent()) return;
      if (!appliedOk) {
        setUnappliedParamPrompt((prev) =>
          prev
            ? {
                ...prev,
                applying: false,
                error:
                  "Selected parameterization changes could not be applied. Review the parameterization panel above and try again.",
              }
            : null,
        );
        return;
      }
    }
    if (!requestIsCurrent()) return;
    setUnappliedParamPrompt(null);
    setPendingPostParamSaveTarget({ target, discardEpoch: startDiscardEpoch });
  };

  const handleSaveWithoutApplyingParam = () => {
    if (!unappliedParamPrompt || unappliedParamPrompt.applying) return;
    const { target } = unappliedParamPrompt;
    if (
      (target === "converted" && hasConvertedPendingLock()) ||
      (target === "salesforce" && hasSalesforcePendingLock())
    ) {
      return;
    }
    setUnappliedParamPrompt(null);
    if (target === "converted") {
      void handleSaveConvertedScript({ skipUnappliedPrompt: true });
    } else {
      void handleSaveSalesforceScript({ skipUnappliedPrompt: true });
    }
  };

  const handleDelete = async (id: string) => {
    if (
      typeof window !== "undefined" &&
      !(await confirmAction(
        "Delete this stopped recording session? This cannot be undone.",
        { title: "Delete recording session", confirmLabel: "Delete", destructive: true },
      ))
    ) {
      return;
    }
    try {
      await api.deleteRecording(id);
      if (!isCurrentProject()) return;
      const wasSelected = getSelectedSessionId() === id;
      const wasUnselected = unselectedProxySessionIdRef.current === id;
      const deletedConverted =
        convertedSourceMetaRef.current?.sessionId === id ||
        convertedSourceRecordingSessionIDRef.current === id;
      const deletedSalesforce =
        salesforceSourceMetaRef.current?.sessionId === id ||
        salesforceSourceRecordingSessionIDRef.current === id;
      clearSelection(id);
      clearProxyScriptNameForSession(id);
      setUnselectedProxySessionId((current) =>
        current === id ? null : current,
      );
      if (pendingRestoreRef.current?.sessionId === id) {
        pendingRestoreRef.current = null;
      }
      clearInFlightConvertedAttempt(id);
      clearInFlightSalesforceAttempt(id);
      if (deletedConverted) {
        resetConvertedDraftState({
          advanceGeneration: true,
          clearSourceMeta: true,
          clearTask: true,
          clearSecretSession: true,
          sourceRecordingSessionId: null,
        });
      }
      if (deletedSalesforce) {
        resetSalesforceDraftState({
          advanceGeneration: true,
          clearSourceMeta: true,
          clearTask: true,
          clearSecretSession: true,
          sourceRecordingSessionId: null,
        });
      }
      if (
        wasSelected ||
        wasUnselected ||
        deletedConverted ||
        deletedSalesforce
      ) {
        resetProxyReviewTabsRef.current("requests");
      }
      if (normalizedPropSessionRef.current === id) {
        lastReportedSessionRef.current = null;
        onSessionChange?.(null);
      }
      void refresh();
    } catch (e: any) {
      if (isCurrentProject()) showFeedback(e.message, "error");
    }
  };

  const stoppedSessions = sessions.filter((s) => s.status === "stopped");
  // One list of both methods' finished recordings, newest first.
  const recentRecordings: RecentRecording[] = [
    ...browserSessions
      .filter((s) => s.status === "stopped" || s.status === "failed")
      .map((session): RecentRecording => ({
        kind: "browser",
        session,
        at: session.stopped_at || session.started_at,
      })),
    ...stoppedSessions.map((session): RecentRecording => ({
      kind: "proxy",
      session,
      at: session.stopped_at || session.started_at,
    })),
  ].sort((a, b) => recordingTime(b.at) - recordingTime(a.at));
  const convertResult = convertTask.value;
  const salesforceResult = salesforceTask.value;
  const salesforceScript =
    salesforceResult?.script || salesforceResult?.scripts?.[0];
  // Informational observations (for example origins that advertise HTTP/3);
  // warnings and blockers arrive in convertResult.warnings.
  const recordingNotes = (convertResult?.diagnostics || []).filter(
    (item) => item.severity === "info",
  );
  const convertedStoredScript = recorderImportStoredScript(convertResult);
  const convertedReviewScript = recorderImportReviewScript(convertResult);
  const convertedScript = convertedReviewScript || convertedStoredScript;
  const convertedSteps = useMemo(
    () => recordedScriptSteps(convertedReviewScript),
    [convertedReviewScript],
  );
  const convertedExcludedRequests = Number(
    (convertResult?.stats as { requests_excluded?: unknown } | undefined)
      ?.requests_excluded ?? 0,
  ) || 0;
  // "No correlation found" is information; the rest stay warnings.
  const convertedWarnings = (convertResult?.warnings || []).filter(
    (warning) => !isNoReusableCorrelationNote(warning),
  );
  const convertedInfoNotes = (convertResult?.warnings || []).filter(
    isNoReusableCorrelationNote,
  );
  const convertedSecretRequirements =
    convertResult?.secret_binding_requirements || [];
  const convertedRequiresCredentialPreservingSave =
    !convertedStoredScript &&
    credentialPreservingImportDraftRequiresSave(
      convertResult,
      convertedReviewScript,
      convertedSecretRequirements,
    );
  const convertedImportDraftExpiry = convertedStoredScript
    ? null
    : importDraftExpiryStatus(convertResult?.import_draft_expires_at);
  const convertedCredentialsValid =
    convertedSecretRequirements.length === 0 ||
    convertedPreparedSecrets?.valid === true;
  const convertedDeferredSecretCount =
    convertedPreparedSecrets?.configureLaterCount ??
    new Set(
      convertedSecretRequirements
        .filter(
          requirementNeedsSecretBinding,
        )
        .map((requirement) => requirement.suggested_name),
    ).size;
  const convertedSaveLabel = convertedSaveInProgress
    ? "Saving…"
    : convertedDeferredSecretCount > 0
      ? `Save with ${convertedDeferredSecretCount} ${convertedDeferredSecretCount === 1 ? "secret" : "secrets"} to configure`
      : "Save to script library";
  const salesforceSecretRequirements =
    salesforceResult?.secret_binding_requirements || [];
  const salesforceRequiresCredentialPreservingSave =
    credentialPreservingImportDraftRequiresSave(
      salesforceResult,
      salesforceScript,
      salesforceSecretRequirements,
    );
  const salesforceImportDraftExpiry = importDraftExpiryStatus(
    salesforceResult?.import_draft_expires_at,
  );
  const salesforceCredentialsValid =
    salesforceSecretRequirements.length === 0 ||
    salesforcePreparedSecrets?.valid === true;
  const salesforceDeferredSecretCount =
    salesforcePreparedSecrets?.configureLaterCount ??
    new Set(
      salesforceSecretRequirements
        .filter(
          requirementNeedsSecretBinding,
        )
        .map((requirement) => requirement.suggested_name),
    ).size;
  const salesforceSaveLabel = salesforceSaveInProgress
    ? "Saving…"
    : salesforceDeferredSecretCount > 0
      ? `Save with ${salesforceDeferredSecretCount} ${salesforceDeferredSecretCount === 1 ? "secret" : "secrets"} to configure`
      : "Save to script library";
  const browserUnavailableReason = browserAvailability?.reason?.trim() || "";
  const browserUnavailableCode = browserAvailability?.code?.trim() || "";
  const browserUnavailableDueToDisplay =
    browserUnavailableCode === "display_missing" ||
    browserUnavailableReason.toLowerCase().includes("no display detected");
  const canRetryBrowserInstall = browserRecorderInstallRetryable(
    browserAvailability,
    installState,
  );
  // Installing fixes only this controller lacking the browser, and only when
  // it can install one; a paired agent's missing browser is the workstation's.
  const browserInstallOffered =
    !api.browserRecorderBridge &&
    browserAvailability?.available === false &&
    !!installState &&
    (canRetryBrowserInstall || installState.status === "installing");
  // A profile's host filters add to the typed ones: the proxy merges them when
  // a recording starts, and a browser recording's HTTP conversion applies them.
  const profileIncludeHosts = hostFilterList(recordingProfile?.include_hosts);
  const profileExcludeHosts = hostFilterList(recordingProfile?.exclude_hosts);
  const profileBrowserHostsNote =
    profileIncludeHosts.length > 0 || profileExcludeHosts.length > 0
      ? `Recording profile “${recordingProfile?.name}” also filters the HTTP script converted from this recording: ${[
          profileIncludeHosts.length > 0
            ? `keeps only ${profileIncludeHosts.join(", ")}`
            : "",
          profileExcludeHosts.length > 0
            ? `leaves out ${profileExcludeHosts.join(", ")}`
            : "",
        ]
          .filter(Boolean)
          .join("; ")}.`
      : "";
  // The browser control panel holds the destination while it is open; the
  // proxy conversion review shows it otherwise (never both at once).
  const destinationInBrowserPanel =
    !!browserPanelSessionId && recordingMode === "browser";
  const proxyOffered = proxyAvailability?.available === true;
  // A live proxy session keeps the proxy method usable so it can be stopped.
  const proxyCanRecord = proxyOffered || !!activeSession;
  const proxyUnavailableNote = proxyUnavailableExplanation(proxyAvailability);
  const browserLaunchDescription = api.browserRecorderBridge
    ? "Opens Chromium on your computer through the Recording Agent and records what you do."
    : !browserAvailability?.available
      ? "Records what you do in a Chromium browser and turns it into a script."
      : localClient === false
        ? "Opens Chromium on the controller's host and records what you do."
        : "Opens Chromium on this computer and records what you do.";
  const browserWindowLocation = api.browserRecorderBridge
    ? "Chromium opens on your computer"
    : localClient === false
      ? "Chromium opens on the controller's host"
      : "Chromium opens on this computer";
  const installStatusTone = installState
    ? browserRecorderInstallTone(installState.status)
    : "info";
  const installStatusVisible = !!installState && installState.status !== "idle";
  const bridgeCommand = bridgeRecordAgentCommand(bridgeOrigin, recordingAgentPlatform);
  const agentDownload = recordingAgentDownloadConfig();
  const agentDownloadHref =
    agentDownload.managed && recordingAgentPlatform
      ? `${agentDownload.url}?platform=${encodeURIComponent(recordingAgentPlatform)}`
      : agentDownload.url;
  const convertedOwnerNameEntry = proxyScriptNamesBySession[convertedOwnerSessionKey];
  const effectiveConvertedScriptName =
    convertedOwnerNameEntry?.draft?.trim() ||
    convertedOwnerNameEntry?.initial ||
    convertedScript?.name ||
    convertedSourceMeta?.sessionName ||
    selectedSession?.name ||
    "Recorded Script";
  const effectiveProxyScriptName =
    proxyScriptName.trim() ||
    initialProxyScriptName ||
    selectedSession?.name ||
    convertedScript?.name ||
    "Recorded Script";
  const hasSavedCredentialPreservingConverted = Boolean(
    savedConvertedRecord &&
      savedConvertedRecord.generation === convertedReviewGeneration &&
      convertedRequiresCredentialPreservingSave,
  );
  const hasSavedCredentialPreservingSalesforce = Boolean(
    savedSalesforceRecord &&
      savedSalesforceRecord.generation === salesforceReviewGeneration &&
      salesforceRequiresCredentialPreservingSave,
  );
  const currentConvertedSecretSignature = convertResult
    ? buildSecretBindingSignature(
        convertResult.secret_binding_requirements,
        convertedPreparedSecrets,
        convertedSecretDestState,
        convertedConfiguredSecretsSeq,
      )
    : "none";
  const convertedPostSaveSecretEdited = Boolean(
    !hasSavedCredentialPreservingConverted &&
      savedConvertedRecord &&
      savedConvertedRecord.generation === convertedReviewGeneration &&
      savedConvertedRecord.secretSignature !== null &&
      savedConvertedRecord.secretSignature !== currentConvertedSecretSignature,
  );
  const currentSalesforceSecretSignature = salesforceResult
    ? buildSecretBindingSignature(
        salesforceResult.secret_binding_requirements,
        salesforcePreparedSecrets,
        salesforceSecretDestState,
        salesforceConfiguredSecretsSeq,
      )
    : "none";
  const salesforcePostSaveSecretEdited = Boolean(
    !hasSavedCredentialPreservingSalesforce &&
      savedSalesforceRecord &&
      savedSalesforceRecord.generation === salesforceReviewGeneration &&
      savedSalesforceRecord.secretSignature !== null &&
      savedSalesforceRecord.secretSignature !== currentSalesforceSecretSignature,
  );
  const convertedNamedReviewScript = convertedReviewScript
    ? applyProxyNameToScript(convertedReviewScript)
    : null;
  const convertedDestinationFolderId =
    convertedNamedReviewScript?.folder_id ?? folderId ?? null;
  const convertedRetainedBatch = convertedBatchSaveOperationRef.current;
  const convertedUncertainRetryPending = Boolean(
    pendingProxyBatchSave &&
      !convertedStoredScript &&
      convertedNamedReviewScript &&
      convertedRetainedBatch &&
      convertedRetainedBatch.uncertain &&
      convertedRetainedBatch.generation === convertedReviewGeneration &&
      convertedRetainedBatch.projectId === activeProject?.id &&
      convertedRetainedBatch.folderId === convertedDestinationFolderId &&
      convertedRetainedBatch.recordingSessionId ===
        convertedSourceRecordingSessionIDRef.current &&
      convertedRetainedBatch.secretSignature ===
        currentConvertedSecretSignature &&
      convertedRetainedBatch.scriptName === convertedNamedReviewScript.name &&
      convertedRetainedBatch.scripts?.length === 1,
  );
  const salesforceDestinationFolderId =
    salesforceScript?.folder_id ?? folderId ?? null;
  const salesforceRetainedBatch = salesforceBatchSaveOperationRef.current;
  const salesforceUncertainRetryPending = Boolean(
    pendingSalesforceBatchSave &&
      salesforceScript &&
      salesforceRetainedBatch &&
      salesforceRetainedBatch.uncertain &&
      salesforceRetainedBatch.generation === salesforceReviewGeneration &&
      salesforceRetainedBatch.projectId === activeProject?.id &&
      salesforceRetainedBatch.folderId === salesforceDestinationFolderId &&
      salesforceRetainedBatch.secretSignature ===
        currentSalesforceSecretSignature &&
      salesforceRetainedBatch.scriptName === salesforceScript.name &&
      salesforceRetainedBatch.scripts?.length === 1,
  );
  useEffect(() => {
    if (convertedPostSaveSecretEdited) {
      updateSavedConvertedGeneration(null);
      updateSavedConvertedRecord(null);
    }
  }, [
    convertedPostSaveSecretEdited,
    updateSavedConvertedGeneration,
    updateSavedConvertedRecord,
  ]);
  useEffect(() => {
    if (salesforcePostSaveSecretEdited) {
      updateSavedSalesforceGeneration(null);
      updateSavedSalesforceRecord(null);
    }
  }, [
    salesforcePostSaveSecretEdited,
    updateSavedSalesforceGeneration,
    updateSavedSalesforceRecord,
  ]);

  const convertedResultUnsaved = Boolean(
    convertResult &&
      !convertedStoredScript &&
      (savedConvertedGeneration !== convertedReviewGeneration ||
        (!hasSavedCredentialPreservingConverted &&
          savedProxyScriptName !== effectiveConvertedScriptName) ||
        convertedPostSaveSecretEdited),
  );
  const salesforceResultUnsaved = Boolean(
    salesforceResult &&
      (savedSalesforceGeneration !== salesforceReviewGeneration ||
        salesforcePostSaveSecretEdited),
  );
  const studioHasUnsavedWork =
    convertedResultUnsaved || salesforceResultUnsaved || requestDraftDirty;
  const effectiveConvertedResultUnsaved =
    convertedResultUnsaved && !(hidden && handedOffLane === "converted");
  const effectiveSalesforceResultUnsaved =
    salesforceResultUnsaved && !(hidden && handedOffLane === "salesforce");
  const effectiveStudioHasUnsavedWork =
    effectiveConvertedResultUnsaved ||
    effectiveSalesforceResultUnsaved ||
    requestDraftDirty;
  studioDirtyLiveRef.current = effectiveStudioHasUnsavedWork;
  const discardStudioUnsavedWork = useCallback(() => {
    discardEpochRef.current += 1;
    clearInFlightConvertedAttempt();
    clearInFlightSalesforceAttempt();
    convertedSaveInFlightRef.current = null;
    salesforceSaveInFlightRef.current = null;
    convertedCredentialActionTokenRef.current += 1;
    convertedCredentialActionInFlightRef.current = null;
    salesforceCredentialActionTokenRef.current += 1;
    salesforceCredentialActionInFlightRef.current = null;
    if (studioActiveRef.current) {
      setHandedOffLane(null);
      setConvertedSaveInProgress(false);
      setSalesforceSaveInProgress(false);
      setConvertedCredentialActionInProgress(false);
      setSalesforceCredentialActionInProgress(false);
    }
    let nextConvertedMeta = convertedSourceMetaRef.current;
    let nextSalesforceMeta = salesforceSourceMetaRef.current;
    const currentConverted = convertTaskValueRef.current;
    if (currentConverted && !recorderImportStoredScript(currentConverted)) {
      const reviewScript = recorderImportReviewScript(currentConverted);
      const currentCredSave = credentialPreservingImportDraftRequiresSave(
        currentConverted,
        reviewScript,
        currentConverted.secret_binding_requirements,
      );
      const currentSavedCred = Boolean(
        savedConvertedRecordRef.current &&
          savedConvertedRecordRef.current.generation ===
            convertedReviewGenerationRef.current &&
          currentCredSave,
      );
      const currentPostSaveConvertedSecretEdited = Boolean(
        !currentSavedCred &&
          savedConvertedRecordRef.current &&
          savedConvertedRecordRef.current.generation ===
            convertedReviewGenerationRef.current &&
          savedConvertedRecordRef.current.secretSignature !== null &&
          savedConvertedRecordRef.current.secretSignature !==
            getConvertedSecretSignature(),
      );
      const ownerName = getConvertedOwnerNameEntry();
      const currentEffectiveName =
        ownerName?.draft?.trim() ||
        ownerName?.initial ||
        reviewScript?.name ||
        convertedSourceMetaRef.current?.sessionName ||
        selectedSessionNameRef.current ||
        "Recorded Script";
      if (
        savedConvertedGenerationRef.current !==
          convertedReviewGenerationRef.current ||
        currentPostSaveConvertedSecretEdited
      ) {
        advanceConvertedReviewGeneration();
        setConvertedParamResetEpoch((c) => c + 1);
        convertedParameterizationApplyingRef.current = false;
        setConvertedParameterizationApplying(false);
        resetConvertTask();
        clearProxyScriptNameForSession();
        nextConvertedMeta = null;
        convertedSourceMetaRef.current = null;
        setConvertedSourceMeta(null);
        updateSavedConvertedGeneration(null);
        updateSavedProxyScriptName(null);
        updateSavedConvertedRecord(null);
        convertedPreparedScriptRef.current = null;
        convertedSourceRecordingSessionIDRef.current = null;
        convertedBatchSaveOperationRef.current = null;
        setPendingProxyBatchSave(false);
        handleConvertedPreparedSecretsChange(null);
        handleConvertedSecretDestStateChange({});
        convertedConfiguredSecretsSeqRef.current = 0;
        setConvertedConfiguredSecretsSeq(0);
        sourceSecretSessions.clear("converted");
      } else {
        if (convertedParamReviewRef.current?.userModified) {
          setConvertedParamResetEpoch((c) => c + 1);
        }
        if (
          !currentSavedCred &&
          savedProxyScriptNameRef.current !== null &&
          savedProxyScriptNameRef.current !== currentEffectiveName
        ) {
          seedProxyScriptNameForSession(
            convertedSourceMetaRef.current?.sessionId ??
              selectedSessionRef.current?.id,
            savedProxyScriptNameRef.current,
            savedProxyScriptNameRef.current,
          );
          convertedBatchSaveOperationRef.current = null;
          setPendingProxyBatchSave(false);
        }
      }
    }
    const currentSalesforce = salesforceTaskValueRef.current;
    if (currentSalesforce) {
      const currentCredSave = credentialPreservingImportDraftRequiresSave(
        currentSalesforce,
        currentSalesforce.script || currentSalesforce.scripts?.[0],
        currentSalesforce.secret_binding_requirements,
      );
      const currentSavedCred = Boolean(
        savedSalesforceRecordRef.current &&
          savedSalesforceRecordRef.current.generation ===
            salesforceReviewGenerationRef.current &&
          currentCredSave,
      );
      const currentPostSaveSalesforceSecretEdited = Boolean(
        !currentSavedCred &&
          savedSalesforceRecordRef.current &&
          savedSalesforceRecordRef.current.generation ===
            salesforceReviewGenerationRef.current &&
          savedSalesforceRecordRef.current.secretSignature !== null &&
          savedSalesforceRecordRef.current.secretSignature !==
            getSalesforceSecretSignature(),
      );
      if (
        savedSalesforceGenerationRef.current !==
          salesforceReviewGenerationRef.current ||
        currentPostSaveSalesforceSecretEdited
      ) {
        advanceSalesforceReviewGeneration();
        setSalesforceParamResetEpoch((c) => c + 1);
        salesforceParameterizationApplyingRef.current = false;
        setSalesforceParameterizationApplying(false);
        resetSalesforceTask();
        nextSalesforceMeta = null;
        salesforceSourceMetaRef.current = null;
        setSalesforceSourceMeta(null);
        updateSavedSalesforceGeneration(null);
        updateSavedSalesforceRecord(null);
        salesforcePreparedScriptRef.current = null;
        salesforceSourceRecordingSessionIDRef.current = null;
        salesforceBatchSaveOperationRef.current = null;
        setPendingSalesforceBatchSave(false);
        handleSalesforcePreparedSecretsChange(null);
        handleSalesforceSecretDestStateChange({});
        salesforceConfiguredSecretsSeqRef.current = 0;
        setSalesforceConfiguredSecretsSeq(0);
        sourceSecretSessions.clear("salesforce");
      } else if (salesforceParamReviewRef.current?.userModified) {
        setSalesforceParamResetEpoch((c) => c + 1);
      }
    }
    resetSelectedRequestDraft();
    if (!selectedSessionRef.current && !nextConvertedMeta && !nextSalesforceMeta) {
      setUnselectedProxySessionId(null);
    }
    resetProxyReviewTabsRef.current("requests");
    setUnappliedParamPrompt(null);
    setPendingPostParamSaveTarget(null);
    studioDirtyLiveRef.current = false;
  }, [
    advanceConvertedReviewGeneration,
    advanceSalesforceReviewGeneration,
    clearInFlightConvertedAttempt,
    clearInFlightSalesforceAttempt,
    clearProxyScriptNameForSession,
    handleConvertedPreparedSecretsChange,
    handleConvertedSecretDestStateChange,
    handleSalesforcePreparedSecretsChange,
    handleSalesforceSecretDestStateChange,
    resetConvertTask,
    resetSalesforceTask,
    resetSelectedRequestDraft,
    seedProxyScriptNameForSession,
    sourceSecretSessions,
    updateSavedConvertedGeneration,
    updateSavedConvertedRecord,
    updateSavedProxyScriptName,
    updateSavedSalesforceGeneration,
    updateSavedSalesforceRecord,
  ]);

  useUnsavedWorkGuard(
    "RecordingStudio",
    "Recording review",
    effectiveStudioHasUnsavedWork,
    discardStudioUnsavedWork,
    () => studioDirtyLiveRef.current,
  );

  const finishLeavingStudio = () => {
    discardEpochRef.current += 1;
    studioDirtyLiveRef.current = false;
    navigationGuardRunner.markClean("RecordingStudio");
    studioActiveRef.current = false;
    advanceConvertedReviewGeneration();
    advanceSalesforceReviewGeneration();
    sourceSecretSessions.clear();
    onClose?.();
  };

  const handleBrowserSessionStateChange = useCallback(
    (next: {
      sessionId: string;
      status: BrowserRecorderSession["status"] | null;
      loadError: string;
    }) => {
      setBrowserPanelState((previous) =>
        previous?.sessionId === next.sessionId &&
        previous.status === next.status &&
        previous.loadError === next.loadError
          ? previous
          : next,
      );
    },
    [],
  );

  useEffect(() => {
    if (!browserPanelSessionId) return;
    if (
      browserPanelState?.sessionId === browserPanelSessionId &&
      browserPanelState.status !== null
    ) {
      restoredBrowserSessionRef.current = null;
      return;
    }
    if (
      browserPanelState?.sessionId === browserPanelSessionId &&
      browserPanelState.loadError &&
      browserPanelState.status === null &&
      restoredBrowserSessionRef.current === browserPanelSessionId
    ) {
      restoredBrowserSessionRef.current = null;
      setBrowserPanelSessionId(null);
      setBrowserPanelState(null);
      setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
      showFeedback(browserPanelState.loadError, "error");
    }
  }, [browserPanelSessionId, browserPanelState, showFeedback]);

  const browserPanelSessionIdRef = useRef<string | null>(browserPanelSessionId);
  browserPanelSessionIdRef.current = browserPanelSessionId;
  const selectedSessionIdRef = useRef<string | null>(selectedSession?.id ?? null);
  selectedSessionIdRef.current = selectedSession?.id ?? null;

  useEffect(() => {
    const prevPropMethod = prevPropMethodRef.current;
    prevPropMethodRef.current = recordingMode;
    if (normalizedPropSessionId === prevPropSessionRef.current) return;
    prevPropSessionRef.current = normalizedPropSessionId;
    restoreRequestIdRef.current += 1;
    if (normalizedPropSessionId === lastReportedSessionRef.current) return;
    if (!normalizedPropSessionId) {
      const pendingRestoreSessionId =
        pendingRestoreRef.current?.method === "proxy"
          ? pendingRestoreRef.current.sessionId
          : null;
      clearedStaleSessionRef.current =
        recordingMode === "browser"
          ? browserPanelSessionIdRef.current
          : recordingMode === "proxy" && !activeSessionRef.current
            ? selectedSessionIdRef.current || pendingRestoreSessionId
            : null;
      pendingRestoreRef.current = null;
      restoredBrowserSessionRef.current = null;
      lastReportedSessionRef.current = null;
      if (recordingMode === "browser" || prevPropMethod === "browser") {
        setBrowserPanelSessionId(null);
        setBrowserPanelState(null);
        setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
      }
      if (recordingMode === "proxy" || prevPropMethod === "proxy") {
        discardStudioUnsavedWork();
        navigationGuardRunner.markClean("RecordingStudio");
        clearSelection();
        clearProxyScriptNameForSession();
        setUnselectedProxySessionId(null);
        convertedSourceMetaRef.current = null;
        setConvertedSourceMeta(null);
        convertedSourceRecordingSessionIDRef.current = null;
        salesforceSourceMetaRef.current = null;
        setSalesforceSourceMeta(null);
        salesforceSourceRecordingSessionIDRef.current = null;
        resetConvertTask();
        resetSalesforceTask();
        sourceSecretSessions.clear("converted");
        sourceSecretSessions.clear("salesforce");
      }
      return;
    }
    if (recordingMode === "browser") {
      restoredBrowserSessionRef.current = normalizedPropSessionId;
      setBrowserPanelSessionId(normalizedPropSessionId);
    } else if (recordingMode === "proxy") {
      pendingRestoreRef.current = {
        method: "proxy",
        sessionId: normalizedPropSessionId,
        inFlight: false,
      };
    }
  }, [
    clearProxyScriptNameForSession,
    clearSelection,
    discardStudioUnsavedWork,
    navigationGuardRunner,
    normalizedPropSessionId,
    recordingMode,
    resetConvertTask,
    resetSalesforceTask,
    sourceSecretSessions,
  ]);

  useEffect(() => {
    if (recordingMode !== "proxy" && pendingRestoreRef.current?.method === "proxy") {
      pendingRestoreRef.current = null;
      restoreRequestIdRef.current += 1;
    }
  }, [recordingMode]);

  useEffect(() => {
    const pending = pendingRestoreRef.current;
    if (!pending || pending.method !== "proxy" || pending.inFlight) return;
    if (recordingMode !== "proxy") return;
    if (proxySessionsLoadedScope !== recorderRequestScope) return;
    if (
      activeSession?.id === pending.sessionId ||
      selectedSession?.id === pending.sessionId
    ) {
      pendingRestoreRef.current = null;
      return;
    }
    const match = sessions.find((s) => s.id === pending.sessionId);
    if (match) {
      pendingRestoreRef.current = null;
      void selectSession(match, (id) =>
        api.getRecording(id, { includeRequests: true }),
      );
      return;
    }
    pending.inFlight = true;
    const targetId = pending.sessionId;
    const scope = refreshScopeRef.current;
    const restoreId = ++restoreRequestIdRef.current;
    const isStillWanted = () =>
      refreshScopeRef.current === scope &&
      restoreRequestIdRef.current === restoreId &&
      recordingModeRef.current === "proxy" &&
      normalizedPropSessionRef.current === targetId;
    void api
      .getRecording(targetId, { includeRequests: true })
      .then((session) => {
        if (pendingRestoreRef.current?.sessionId === targetId) {
          pendingRestoreRef.current = null;
        }
        if (!isStillWanted()) return;
        void selectSession(session, () => Promise.resolve(session));
      })
      .catch((err: unknown) => {
        if (pendingRestoreRef.current?.sessionId === targetId) {
          pendingRestoreRef.current = null;
        }
        if (!isStillWanted()) return;
        const message =
          err instanceof Error && err.message
            ? err.message
            : "Recording session not found";
        showFeedback(message, "error");
        lastReportedSessionRef.current = null;
        onSessionChange?.(null);
      });
  }, [
    activeSession?.id,
    api,
    onSessionChange,
    proxySessionsLoadedScope,
    recorderRequestScope,
    recordingMode,
    selectSession,
    selectedSession?.id,
    sessions,
    showFeedback,
  ]);

  const activeMethodSessionId: string | null =
    recordingMode === "browser"
      ? browserPanelSessionId
      : recordingMode === "proxy"
        ? activeSession?.id ||
          selectedSession?.id ||
          (pendingRestoreRef.current?.method === "proxy"
            ? pendingRestoreRef.current.sessionId
            : null)
        : null;
  useEffect(() => {
    const staleClearedId = clearedStaleSessionRef.current;
    clearedStaleSessionRef.current = null;
    if (staleClearedId && activeMethodSessionId === staleClearedId) {
      return;
    }
    if (!onSessionChange) return;
    if (lastReportedSessionRef.current === activeMethodSessionId) return;
    lastReportedSessionRef.current = activeMethodSessionId;
    onSessionChange(activeMethodSessionId);
  }, [activeMethodSessionId, onSessionChange]);

  const activeBrowserSummary = browserPanelSessionId
    ? browserSessions.find((s) => s.id === browserPanelSessionId) || null
    : null;
  const browserLiveStatus =
    browserPanelState?.sessionId === browserPanelSessionId
      ? browserPanelState.status
      : (activeBrowserSummary?.status ?? null);
  const browserStage: "setup" | "capture" | "review" = browserPanelSessionId
    ? browserLiveStatus === "recording" ||
      browserLiveStatus === "paused" ||
      browserLiveStatus === "stopping"
      ? "capture"
      : "review"
    : "setup";
  const proxyStage: "setup" | "capture" | "review" = activeSession
    ? "capture"
    : selectedSession || convertTask.value || salesforceTask.value
      ? "review"
      : "setup";
  const stage: "setup" | "capture" | "review" =
    recordingMode === "browser"
      ? browserStage
      : recordingMode === "proxy"
        ? proxyStage
        : deviceCaptureStage;
  // The live region's text: an unavailable list, else a partial one.
  const browserListNotice =
    stage === "capture"
      ? null
      : browserListUnavailable
        ? "Browser recordings could not be listed; showing the last list loaded. Retrying…"
        : browserListFailedControllers
          ? partialBrowserRecordingListMessage(browserListFailedControllers)
          : null;
  const stageHeadingText =
    stage === "capture"
      ? recordingMode === "proxy"
        ? "Live proxy capture"
        : recordingMode === "device"
          ? "Live device capture"
          : "Live browser capture"
      : stage === "review"
        ? recordingMode === "proxy"
          ? "Review proxy recording"
          : recordingMode === "device"
            ? "Review device capture"
            : "Review recorded script"
        : recordingMode === "proxy"
          ? "Set up HTTP proxy recording"
          : recordingMode === "device"
            ? "Set up device capture"
            : "Set up browser recording";
  const stageHeadingRef = useRef<HTMLHeadingElement>(null);
  const prevStageRef = useRef(stage);
  const [stageAnnouncement, setStageAnnouncement] = useState("");
  useEffect(() => {
    const projectId = activeProject?.id;
    if (!folderId || !projectId || typeof api.listFolders !== "function") {
      setResolvedFolderName(null);
      return;
    }
    let cancelled = false;
    void api
      .listFolders(projectId, "scripts")
      .then((response) => {
        if (cancelled) return;
        const matched = (response.folders || []).find((f) => f.id === folderId);
        setResolvedFolderName(matched?.name ?? null);
      })
      .catch(() => {
        if (!cancelled) setResolvedFolderName(null);
      });
    return () => {
      cancelled = true;
    };
  }, [activeProject?.id, api, folderId]);
  useEffect(() => {
    const prevStage = prevStageRef.current;
    prevStageRef.current = stage;
    if (hidden || prevStage === stage) return;
    stageHeadingRef.current?.focus();
    setStageAnnouncement(`${stageHeadingText}.`);
  }, [hidden, stage, stageHeadingText]);

  const prevStudioHiddenRef = useRef(hidden);
  useLayoutEffect(() => {
    const wasHidden = prevStudioHiddenRef.current;
    prevStudioHiddenRef.current = hidden;
    if (wasHidden && !hidden) {
      setHandedOffLane(null);
      studioDirtyLiveRef.current = studioHasUnsavedWork;
      setImportDraftExpiryGeneration((current) => current + 1);
      stageHeadingRef.current?.focus();
    }
  }, [hidden, studioHasUnsavedWork]);

  const handleDiscardProxyReview = async () => {
    if (operationBusyRef.current || operationBusy) return;
    if (
      !(await confirmAction(
        "Discard unsaved review changes and close this recording?",
        {
          title: "Discard recording",
          confirmLabel: "Discard recording",
          destructive: true,
        },
      ))
    ) {
      return;
    }
    if (operationBusyRef.current) return;
    setHandedOffLane(null);
    discardStudioUnsavedWork();
    navigationGuardRunner.markClean("RecordingStudio");
    clearSelection();
    setUnselectedProxySessionId(null);
    resetConvertTask();
    resetSalesforceTask();
    clearProxyScriptNameForSession();
    convertedSourceMetaRef.current = null;
    setConvertedSourceMeta(null);
    convertedSourceRecordingSessionIDRef.current = null;
    salesforceSourceMetaRef.current = null;
    setSalesforceSourceMeta(null);
    salesforceSourceRecordingSessionIDRef.current = null;
    resetProxyReviewTabs("requests");
    sourceSecretSessions.clear("converted");
    sourceSecretSessions.clear("salesforce");
    lastReportedSessionRef.current = null;
    onSessionChange?.(null);
    showFeedback("Recording review discarded.");
  };

  const renderBridgePairingPanel = (forDevice: boolean) => (
    <div
      className="rec-bridge-panel"
      data-testid="browser-recorder-bridge-panel"
    >
      <div className="rec-bridge-panel-header">
        <div className="rec-browser-unavailable-title">
          {forDevice
            ? "Pair the Recording Agent"
            : browserInstallOffered
              ? "Or record from your workstation"
              : "Record from your workstation"}
        </div>
      </div>
      <p className="rec-bridge-lead">
        {forDevice
          ? "To capture a phone or tablet, run the APEX Load Recording Agent on a computer on the device's network."
          : api.browserRecorderBridge
            ? "If the agent is not running, run the command again on your computer; then connect to the Recording Agent."
            : browserInstallOffered
              ? "The browser opens on your computer instead, through the APEX Load Recording Agent."
              : "This controller can't open a browser for you, so the browser opens on your computer instead, through the APEX Load Recording Agent."}
      </p>
      <div className="rec-bridge-steps">
        <div className="rec-bridge-step">
          <div className="rec-bridge-step-number">1</div>
          <div className="rec-bridge-step-content">
            <div className="rec-bridge-step-title">
              Download the Recording Agent
            </div>
            {agentDownload.managed && (
              <div className="rec-form-row rec-agent-platform-row">
                <label className="rec-label" htmlFor="rec-agent-platform">
                  Platform
                </label>
                <select
                  id="rec-agent-platform"
                  className="rec-input"
                  value={recordingAgentPlatform}
                  onChange={(event) =>
                    setRecordingAgentPlatform(event.target.value)
                  }
                  aria-label="Recording Agent platform"
                >
                  <option value="">
                    {recordingAgentPlatformDetecting
                      ? "Detecting platform…"
                      : "Choose platform"}
                  </option>
                  {CLIENT_DOWNLOAD_PLATFORMS.map((platform) => (
                    <option key={platform.value} value={platform.value}>
                      {platform.label}
                    </option>
                  ))}
                </select>
              </div>
            )}
            {agentDownload.managed && recordingAgentIntelMac && (
              <div
                className="rec-bridge-install-note"
                data-testid="recording-agent-intel-mac"
              >
                {INTEL_MAC_UNSUPPORTED}
              </div>
            )}
            <div className="rec-bridge-install-note">
              <a
                href={agentDownloadHref}
                target="_blank"
                rel="noreferrer"
                data-desktop-managed-resource={
                  agentDownload.managed ? "true" : undefined
                }
                onClick={(event) =>
                  handleDownloadRecordingAgent(event, agentDownload.managed)
                }
              >
                Download the APEX Load Recording Agent
                {agentDownload.managed && recordingAgentPlatform
                  ? ` for ${platformLabel(recordingAgentPlatform)}`
                  : ""}
              </a>
            </div>
            {agentDownload.managed && (
              <div className="rec-bridge-help">
                {recordingAgentChecksum?.sha256 ? (
                  <>
                    SHA-256 <code>{recordingAgentChecksum.sha256}</code>
                    {recordingAgentChecksum.filename ? (
                      <>
                        {" "}
                        for <code>{recordingAgentChecksum.filename}</code>
                      </>
                    ) : null}
                  </>
                ) : (
                  recordingAgentChecksumStatus ||
                  (recordingAgentPlatform
                    ? "SHA-256 will appear when the package manifest is staged."
                    : "Choose a platform to show the package SHA-256.")
                )}
              </div>
            )}
          </div>
        </div>
        <div className="rec-bridge-step">
          <div className="rec-bridge-step-number">2</div>
          <div className="rec-bridge-step-content">
            <div className="rec-bridge-step-title">Run the local command</div>
            <div className="rec-bridge-step-desc">
              Paste this command into Terminal (PowerShell on Windows), in the
              folder you extracted the agent into.
            </div>
            <div
              className="rec-bridge-terminal"
              data-testid="browser-recorder-bridge-terminal"
            >
              <div className="rec-bridge-terminal-header">
                <span>Local terminal command</span>
                <span>Token entered at prompt</span>
              </div>
              <div className="rec-bridge-command-row">
                <span className="rec-terminal-prompt">$</span>
                <code
                  className="rec-command"
                  data-testid="browser-recorder-bridge-command"
                >
                  {bridgeCommand}
                </code>
              </div>
              <div className="rec-bridge-command-actions">
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={handleCopyBridgeCommand}
                >
                  Copy terminal command
                </button>
                <button
                  type="button"
                  className="rec-inline-action"
                  onClick={handleRegenerateBridgeToken}
                >
                  Regenerate token
                </button>
              </div>
            </div>
            <div className="rec-bridge-help">
              When the agent asks, paste this pairing token. It is not included
              in the command or process arguments.
            </div>
            <div className="rec-bridge-command-row">
              <span className="rec-terminal-prompt">#</span>
              {/* Masked so screen shares and recordings do not capture it. */}
              <code
                className="rec-command"
                data-testid="browser-recorder-bridge-token"
              >
                {bridgeTokenRevealed ? (
                  bridgeToken
                ) : (
                  <>
                    <span aria-hidden="true">
                      {"•".repeat(Math.min(Math.max(bridgeToken.length, 8), 32))}
                    </span>
                    <span className="sr-only">Pairing token hidden</span>
                  </>
                )}
              </code>
            </div>
            <div className="rec-bridge-command-actions">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={handleCopyBridgeToken}
              >
                Copy pairing token
              </button>
              <button
                type="button"
                className="rec-inline-action"
                aria-pressed={bridgeTokenRevealed}
                onClick={() => setBridgeTokenRevealed((revealed) => !revealed)}
              >
                {bridgeTokenRevealed ? "Hide token" : "Show token"}
              </button>
            </div>
          </div>
        </div>
        <div className="rec-bridge-step">
          <div className="rec-bridge-step-number">3</div>
          <div className="rec-bridge-step-content">
            <div className="rec-bridge-step-title">Connect to the agent</div>
            <label className="rec-form-row">
              <span className="rec-label">Agent address</span>
              <input
                className="rec-input"
                value={bridgeOrigin}
                onChange={(e) => setBridgeOrigin(e.target.value)}
                placeholder="http://127.0.0.1:27777"
              />
            </label>
            <button
              className="btn btn-secondary btn-sm"
              onClick={handleConnectBridge}
              disabled={bridgeVerifying || bridgePairing}
            >
              {bridgeVerifying
                ? "Checking the agent…"
                : bridgePairing
                  ? "Connecting…"
                  : "Connect"}
            </button>
          </div>
        </div>
      </div>
      {bridgeStatus && (
        <div
          className={`rec-bridge-status ${bridgeStatusTone}`}
          role={bridgeStatusTone === "error" ? "alert" : "status"}
        >
          {bridgeStatus}
        </div>
      )}
    </div>
  );

  const handleBack = () => {
    if (!onClose) return;
    const hadDirtyGuard = navigationGuardRunner.hasDirtyGuard();
    const confirmActiveProxyOrLeave = () => {
      if (activeSessionRef.current) {
        void confirmAction(
          "A proxy recording is still running on the controller. Leave Recording Studio and keep it running?",
          { title: "Leave Recording Studio?", confirmLabel: "Leave" },
        ).then((confirmed) => {
          if (confirmed) finishLeavingStudio();
        });
        return;
      }
      finishLeavingStudio();
    };
    navigationGuardRunner.runGuarded(() => {
      if (hadDirtyGuard) {
        if (navigationGuardRunner.afterPromptClose) {
          navigationGuardRunner.afterPromptClose(confirmActiveProxyOrLeave);
        } else {
          void Promise.resolve().then(confirmActiveProxyOrLeave);
        }
        return;
      }
      confirmActiveProxyOrLeave();
    });
  };

  const targetFolderName = folderId
    ? resolvedFolderName || folderId
    : "Project root";
  const browserStorageStateName = browserStorageState
    ? storageStates.find((state) => state.path === browserStorageState)?.name ||
      "Saved login state"
    : undefined;
  const activeDetailsItem =
    recordingMode === "browser" &&
    browserPanelSessionId &&
    selectedBrowserStepSummary
      ? ({ kind: "step", step: selectedBrowserStepSummary } as const)
      : recordingMode === "proxy" && selectedSession && selectedRequest
        ? ({ kind: "request", request: selectedRequest } as const)
        : recordingMode === "device"
          ? ({
              kind: "device",
              device: deviceCaptureSummary ?? {
                name: "Phone or tablet capture",
                status: "setup",
                address: api.browserRecorderBridge ? "Loading interface…" : "Recording Agent required",
                requestCount: 0,
              },
            } as const)
          : null;
  const activeFormIncludeHosts =
    recordingMode === "browser"
      ? parseHostList(browserIncludeHosts)
      : recordingMode === "proxy"
        ? parseHostList(includeHosts)
        : deviceIncludeHosts;
  const activeFormExcludeHosts =
    recordingMode === "browser"
      ? parseHostList(browserExcludeHosts)
      : recordingMode === "proxy"
        ? parseHostList(excludeHosts)
        : [];

  const hasTopbarContributionProvider = useHasTopbarContributionProvider();

  return (
    <div ref={studioRootRef} className="page recording-studio">
      <div
        className={`recording-studio-layout has-recording-right-rail${rightRailCollapsed ? " right-rail-collapsed" : ""}`}
      >
        <div className="recording-studio-main">
      {(!hasTopbarContributionProvider || onClose) && (
        <div className={hasTopbarContributionProvider ? "rec-page-header-compact" : "page-header"}>
          {hasTopbarContributionProvider ? (
            <h2 className="sr-only">Recording Studio</h2>
          ) : (
            <div>
              <h2>Recording Studio</h2>
              <p className="page-subtitle">
                Record a browser session and convert it to a test script
              </p>
            </div>
          )}
          {onClose && (
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={handleBack}
            >
              Back
            </button>
          )}
        </div>
      )}

      {feedback && (
        <div
          className={`rec-feedback ${feedbackType}${feedbackType === "error" ? " rec-feedback-dismissible" : ""}`}
          role={feedbackType === "error" ? "alert" : "status"}
        >
          <span className="rec-feedback-text">{feedback}</span>
          {feedbackType === "error" && (
            <button
              type="button"
              className="rec-inline-action rec-feedback-dismiss"
              aria-label="Dismiss error"
              onClick={dismissFeedback}
            >
              Dismiss
            </button>
          )}
        </div>
      )}

      <PageViewToggle
        value={recordingMode}
        ariaLabel="Recording method"
        className="rec-mode-picker script-page-toggle"
        onChange={(value) => setRecordingMode(value)}
        options={[
          { value: "browser", label: "Browser actions" },
          ...(proxyCanRecord
            ? [{ value: "proxy" as const, label: "HTTP proxy (advanced)" }]
            : []),
          { value: "device", label: "Phone or tablet" },
        ]}
      />
      {!proxyCanRecord && proxyUnavailableNote && (
        <div className="rec-method-note" data-testid="recording-proxy-unavailable">
          <p>{proxyUnavailableNote.summary}</p>
          {proxyUnavailableNote.details && (
            <details className="rec-admin-details">
              <summary>Details for administrators</summary>
              <p>{proxyUnavailableNote.details}</p>
            </details>
          )}
        </div>
      )}
      <div
        className="sr-only"
        role="status"
        aria-live="polite"
        aria-atomic="true"
        data-testid="recording-stage-announcement"
      >
        {stageAnnouncement}
      </div>
      <div className="rec-stage-bar" data-testid="recording-stage-bar">
        <ol className="rec-stage-stepper" aria-label="Recording progress">
          {([
            { id: "setup", label: "Setup" },
            { id: "capture", label: "Capture" },
            { id: "review", label: "Review" },
          ] as const).map((step) => (
            <li
              key={step.id}
              className={`rec-stage-step${stage === step.id ? " is-active" : ""}`}
              aria-current={stage === step.id ? "step" : undefined}
            >
              {step.label}
            </li>
          ))}
        </ol>
        <div className="rec-stage-header">
          <h2 className="rec-stage-heading" tabIndex={-1} ref={stageHeadingRef}>
            {stageHeadingText}
          </h2>
        </div>
      </div>
      <RecordingProfilesCard
        projectId={activeProject?.id}
        selectedId={recordingProfileId}
        onSelect={selectRecordingProfile}
        onSelectHelpField={handleSelectHelpField}
        hidden={Boolean(hidden) || stage === "capture"}
      />
      <div className="rec-recorder-options-grid" style={{ gridTemplateColumns: 'minmax(0, 1fr)' }}>
        <div className="rec-controls-card rec-browser-launcher" hidden={recordingMode !== 'browser'}>
          <div className="rec-option-heading">
            <h3 className="rec-section-title">Record a browser session</h3>
            <p>{browserLaunchDescription}</p>
          </div>
          {browserPanelSessionId && (
            <BrowserRecorderControlPanel
              destinationControl={destinationInBrowserPanel ? destinationControl : undefined}
              sessionId={browserPanelSessionId}
              hidden={Boolean(hidden) || recordingMode !== "browser"}
              recordingProfileId={recordingProfileId || undefined}
              recordingProfileHTTPScriptLevel={recordingProfileLevel}
              folderId={folderId}
              onImported={onImported}
              onEdit={onEdit}
              onSessionStateChange={handleBrowserSessionStateChange}
              onOperationBusyChange={setBrowserPanelOperationBusy}
              onSelectedStepSummaryChange={setSelectedBrowserStepSummary}
              onStepSelected={handleBrowserStepSelected}
              onConversionOptionsChange={setBrowserConversionOptions}
              onDiscard={() => {
                setBrowserPanelOperationBusy(false);
                setBrowserPanelSessionId(null);
                setBrowserPanelState(null);
                setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
                restoredBrowserSessionRef.current = null;
                lastReportedSessionRef.current = null;
                onSessionChange?.(null);
                showFeedback("Recording review discarded.");
              }}
              onDismiss={() => {
                setBrowserPanelOperationBusy(false);
                setBrowserPanelSessionId(null);
                setBrowserPanelState(null);
                setBrowserConversionOptions({ alsoCreateHTTP: false, httpScriptLevel: "url" });
                restoredBrowserSessionRef.current = null;
                refresh();
              }}
            />
          )}
          {!browserAvailability ? (
            <p className="rec-browser-note" role="status">
              Checking how this controller can record…
            </p>
          ) : !browserAvailability.available ? (
            <div
              className="rec-browser-workstation"
              data-testid="browser-recorder-unavailable"
            >
              {browserInstallOffered && (
                <div className="rec-browser-unavailable">
                  <div className="rec-browser-unavailable-title">
                    The recording browser isn't installed on this controller
                  </div>
                  <div>
                    Install it here, or record from your workstation below.
                  </div>
                  {installStatusVisible && (
                    <div
                      className={`rec-install-status ${installStatusTone}`}
                      role={installState.status === "failed" ? "alert" : "status"}
                    >
                      <strong>
                        {browserRecorderInstallLabel(installState.status)}
                      </strong>
                      {installState.error && <span>{installState.error}</span>}
                    </div>
                  )}
                  {installState && canRetryBrowserInstall && (
                    <button
                      className="btn btn-secondary btn-sm"
                      onClick={handleInstallBrowsers}
                      disabled={installState.status === "installing"}
                    >
                      {installState.status === "installing"
                        ? "Installing…"
                        : "Install recording browser"}
                    </button>
                  )}
                </div>
              )}
              {api.browserRecorderBridge && browserUnavailableReason && (
                <div className="rec-browser-unavailable" role="alert">
                  {browserUnavailableReason}
                </div>
              )}
              {recordingMode === "browser" && renderBridgePairingPanel(false)}
              {!api.browserRecorderBridge && browserUnavailableReason && (
                <details className="rec-admin-details">
                  <summary>Details for administrators</summary>
                  <p>{browserUnavailableReason}</p>
                  {browserUnavailableDueToDisplay && (
                    <p>
                      Installing the browser cannot add a display. Run the
                      controller on a desktop host with DISPLAY or
                      WAYLAND_DISPLAY to record on it.
                    </p>
                  )}
                  {installStatusVisible && !browserInstallOffered && (
                    <p>
                      {browserRecorderInstallLabel(installState.status)}
                      {installState.error ? `: ${installState.error}` : ""}
                    </p>
                  )}
                </details>
              )}
              {proxyOffered && (
                <p className="rec-browser-note">
                  You can also record HTTP traffic with the{" "}
                  <button
                    type="button"
                    className="rec-inline-action"
                    onClick={() => setRecordingMode("proxy")}
                  >
                    HTTP proxy
                  </button>{" "}
                  method.
                </p>
              )}
            </div>
          ) : (
            <div className="rec-start-form" hidden={!!browserPanelSessionId}>
              {api.browserRecorderBridge && (
                <div
                  className="rec-bridge-connected"
                  data-testid="browser-recorder-bridge-connected"
                >
                  <span>Recording Agent: {api.browserRecorderBridge.origin}</span>
                  <button
                    type="button"
                    className="rec-inline-action"
                    onClick={handleDisconnectBridge}
                  >
                    Disconnect
                  </button>
                </div>
              )}
              {api.browserRecorderBridge && agentBuildNotice && (
                <div className="rec-feedback" role="status" data-testid="recording-agent-build-notice">
                  {agentBuildNotice}
                </div>
              )}
              <div className="rec-form-grid">
              <div className="rec-form-row rec-form-row--full" data-help-topic="start_url">
                <label className="rec-label" htmlFor="rec-browser-start-url">
                  Start URL
                </label>
                <div className="rec-url-input-group">
                  <select
                    className="rec-input rec-url-scheme-select"
                    value={browserStartScheme}
                    onChange={(e) =>
                      setBrowserStartScheme(e.target.value as HttpURLScheme)
                    }
                    aria-label="Start URL scheme"
                  >
                    <option value="https://">https://</option>
                    <option value="http://">http://</option>
                  </select>
                  <input
                    id="rec-browser-start-url"
                    className="rec-input"
                    value={browserStartAddress}
                    onChange={(e) =>
                      handleBrowserStartAddressChange(e.target.value)
                    }
                    placeholder="app.example.com/login"
                    aria-label="Start URL address"
                    ref={browserURLRef}
                    aria-invalid={!!browserURLError}
                    aria-describedby={browserURLError ? 'browser-url-error' : undefined}
                  />
                </div>
              </div>
              {browserURLError && <p id="browser-url-error" role="alert">{browserURLError}</p>}
              <div className="rec-form-row" data-help-topic="session_name">
                <label className="rec-label" htmlFor="rec-browser-session-name">Session name</label>
                <input
                  id="rec-browser-session-name"
                  className="rec-input"
                  value={browserName}
                  onChange={(e) => setBrowserName(e.target.value)}
                  placeholder="e.g. Login & Checkout Flow"
                />
              </div>
              <div className="rec-form-row" data-help-topic="device_preset">
                <label className="rec-label" htmlFor="rec-browser-device-preset">
                  Emulated device preset
                </label>
                <select
                  id="rec-browser-device-preset"
                  className="rec-input"
                  value={browserDevice}
                  onChange={(e) => setBrowserDevice(e.target.value)}
                  aria-label="Emulated device preset"
                >
                  <option value="">Desktop (default)</option>
                  {browserDevices
                    .filter((d) => d.name !== "desktop_1080p")
                    .map((d) => (
                      <option key={d.name} value={d.name}>
                        {d.name.replace(/_/g, " ")} ({d.platform})
                      </option>
                    ))}
                </select>
              </div>
              <p className="rec-browser-emulation-note rec-form-row--full sr-only">
                Presets emulate viewport, mobile mode and touch on the recording
                workstation. They do not qualify Chrome on a physical iPad.
              </p>
              <div className="rec-form-row" data-help-topic="initial_section">
                <label className="rec-label" htmlFor="rec-browser-initial-section">
                  Initial section
                </label>
                <select
                  id="rec-browser-initial-section"
                  className="rec-input"
                  value={browserInitialSection}
                  onChange={(e) =>
                    setBrowserInitialSection(
                      e.target.value as "actions" | "init" | "teardown",
                    )
                  }
                  aria-label="Initial section"
                >
                  <option value="actions">Main (actions)</option>
                  <option value="init">Init (setup)</option>
                  <option value="teardown">Teardown (cleanup)</option>
                </select>
              </div>
              </div>
              <label className="rec-checkbox-row" data-help-topic="capture_har">
                <input
                  type="checkbox"
                  checked={browserCaptureHAR}
                  onChange={(e) => setBrowserCaptureHAR(e.target.checked)}
                />
                <span>
                  Capture side-car HAR (network traffic for protocol-level
                  scripting)
                </span>
              </label>
              <label className="rec-checkbox-row" data-help-topic="capture_hovers">
                <input
                  type="checkbox"
                  checked={browserCaptureHovers}
                  onChange={(e) => setBrowserCaptureHovers(e.target.checked)}
                />
                <span>Record hover actions</span>
              </label>

              <button
                type="button"
                className="rec-disclosure"
                aria-expanded={browserOptionsOpen}
                aria-controls="rec-browser-options"
                onClick={() => setBrowserOptionsOpen((v) => !v)}
              >
                Advanced options
              </button>
              {browserOptionsOpen && (
                <div className="rec-browser-options" id="rec-browser-options">
                  <label className="rec-checkbox-row" data-help-topic="allow_sidebar">
                    <input
                      type="checkbox"
                      checked={browserSidebar}
                      onChange={(e) => setBrowserSidebar(e.target.checked)}
                    />
                    <span>
                      Allow the in-page advanced sidebar{" "}
                      <span className="rec-hint">
                        (section, transactions, notes, recent steps behind the
                        bar's ⋯ button — uncheck for the minimal pause/assert bar)
                      </span>
                    </span>
                  </label>
                  <label className="rec-checkbox-row" data-help-topic="screenshots">
                    <input
                      type="checkbox"
                      checked={browserScreenshots}
                      onChange={(e) => setBrowserScreenshots(e.target.checked)}
                    />
                    <span>Capture per-step screenshot thumbnails</span>
                  </label>
                  <label className="rec-checkbox-row" data-help-topic="ws_payloads">
                    <input
                      type="checkbox"
                      checked={browserWSPayloads}
                      onChange={(e) => setBrowserWSPayloads(e.target.checked)}
                    />
                    <span>
                      {scrubSensitive
                        ? "Capture WebSocket frame payloads (scrubbed)"
                        : "Capture WebSocket frame payloads"}
                    </span>
                  </label>
                  <label className="rec-checkbox-row" data-help-topic="scrub_sensitive">
                    <input
                      type="checkbox"
                      checked={scrubSensitive}
                      onChange={(e) => {
                        userChangedScrubRef.current = true;
                        setScrubSensitive(e.target.checked);
                      }}
                    />
                    <span>Scrub sensitive credentials and headers</span>
                  </label>
                  <label className="rec-checkbox-row" data-help-topic="disable_quic">
                    <input
                      type="checkbox"
                      checked={browserDisableQUIC}
                      onChange={(e) => setBrowserDisableQUIC(e.target.checked)}
                    />
                    <span>Disable HTTP/3 (QUIC) in the recorded browser</span>
                  </label>
                  <div className="rec-form-row" data-help-topic="include_hosts">
                    <div>
                      <label className="rec-label" htmlFor="rec-browser-include-hosts">
                        Include hosts
                      </label>{" "}
                      <span className="rec-hint">
                        (comma-separated, optional; each also covers its subdomains)
                      </span>
                    </div>
                    <input
                      id="rec-browser-include-hosts"
                      className="rec-input"
                      aria-describedby={profileIncludeHosts.length > 0 ? "rec-profile-browser-include-hosts" : undefined}
                      value={browserIncludeHosts}
                      onChange={(e) => setBrowserIncludeHosts(e.target.value)}
                      placeholder="api.example.com, app.example.com"
                    />
                    {profileIncludeHosts.length > 0 && (
                      <span className="rec-hint" id="rec-profile-browser-include-hosts">
                        Recording profile “{recordingProfile?.name}” also includes: {profileIncludeHosts.join(", ")}
                      </span>
                    )}
                  </div>
                  <div className="rec-form-row" data-help-topic="exclude_hosts">
                    <div>
                      <label className="rec-label" htmlFor="rec-browser-exclude-hosts">
                        Exclude hosts
                      </label>{" "}
                      <span className="rec-hint">
                        (comma-separated; each also covers its subdomains)
                      </span>
                    </div>
                    <input
                      id="rec-browser-exclude-hosts"
                      className="rec-input"
                      aria-label="Exclude hosts"
                      aria-describedby={profileBrowserHostsNote ? "rec-profile-browser-hosts" : undefined}
                      value={browserExcludeHosts}
                      onChange={(e) => setBrowserExcludeHosts(e.target.value)}
                      placeholder="analytics.google.com, cdn.example.com"
                    />
                    {profileBrowserHostsNote && (
                      <span className="rec-hint" id="rec-profile-browser-hosts">
                        {profileBrowserHostsNote}
                      </span>
                    )}
                  </div>
                  {storageStatesListed && (
                    <div className="rec-form-row" data-help-topic="start_signed_in">
                      <label className="rec-label" htmlFor="rec-browser-storage-state">
                        Start signed in{" "}
                        <span className="rec-hint">
                          (a login state saved from an earlier recording)
                        </span>
                      </label>
                      <select
                        id="rec-browser-storage-state"
                        className="rec-input"
                        value={browserStorageState}
                        onChange={(e) => setBrowserStorageState(e.target.value)}
                      >
                        <option value="">No, start signed out</option>
                        {storageStates.map((state) => (
                          <option key={state.path} value={state.path}>
                            {`${state.name} · saved ${formatDateTime(state.saved_at)}`}
                          </option>
                        ))}
                      </select>
                      {storageStates.length === 0 && (
                        <span className="rec-hint" data-testid="rec-storage-state-empty">
                          None saved yet. Stop a recording after signing in,
                          then choose Save login state on it in Recent
                          recordings.
                        </span>
                      )}
                    </div>
                  )}
                </div>
              )}

              <button
                aria-label="Start browser recording"
                className="btn btn-primary rec-start-btn"
                onClick={handleStartBrowserRecording}
                disabled={!!browserPanelSessionId || browserStartInProgress}
              >
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="currentColor"
                >
                  <circle cx="12" cy="12" r="10" />
                </svg>
                {browserStartInProgress ? "Starting browser…" : "Start browser recording"}
              </button>
              <p className="rec-browser-note">
                {browserWindowLocation} with a small recording bar (pause,
                assert, stop) that you can drag along any edge or hide to a
                tab
                {browserSidebar
                  ? "; its ⋯ button opens sections, transactions, notes and recent steps"
                  : ""}
                . Manage the session from there or from the control panel that
                opens here.
              </p>
            </div>
          )}

        </div>
        {api.browserRecorderBridge ? (
          <div
            data-testid="device-capture-slot"
            hidden={recordingMode !== 'device'}
          >
            <DeviceCapturePanel
              connection={api.browserRecorderBridge}
              projectId={activeProject?.id}
              folderId={folderId}
              hidden={Boolean(hidden) || recordingMode !== 'device'}
              onStageChange={setDeviceCaptureStage}
              commitGenericImportBatch={api.commitGenericImportBatch}
              onImported={onImported}
              recordingProfile={recordingProfile}
              scrubSensitive={scrubSensitive}
              onIncludeHostsChange={setDeviceIncludeHosts}
              onDeviceSummaryChange={setDeviceCaptureSummary}
            />
          </div>
        ) : (
          <div
            className="rec-controls-card rec-device-capture"
            data-testid="device-capture-setup"
            hidden={recordingMode !== 'device'}
          >
            <div className="rec-option-heading">
              <h3 className="rec-section-title">Capture a phone or tablet</h3>
              <p>
                Pair your workstation&apos;s APEX Load Recording Agent to proxy traffic from a phone or tablet on the same network.
              </p>
            </div>
            {recordingMode === 'device' && renderBridgePairingPanel(true)}
          </div>
        )}

        <div
          className="rec-controls-card rec-proxy-recorder-option"
          data-testid="rec-proxy-recorder-option"
          hidden={recordingMode !== 'proxy'}
        >
          <div className="rec-option-heading">
            <h3 className="rec-section-title">HTTP proxy recorder</h3>
            <p>
              Capture HTTP(S) traffic through the controller recording proxy
              when headed browser recording is unavailable.
            </p>
          </div>

          {proxyCanRecord ? (
          <>
          {/* Proxy setup */}
          <div className="rec-setup-section">
            <button
              type="button"
              className="rec-setup-toggle"
              aria-expanded={showSetup}
              aria-controls="recording-proxy-setup-steps"
              onClick={() => {
                proxySetupUserToggledRef.current = true;
                setShowSetup((prev) => {
                  const next = !prev;
                  writeProxySetupPreference(next);
                  return next;
                });
              }}
            >
              <div className="rec-proxy-header">
                <svg
                  aria-hidden="true"
                  width="18"
                  height="18"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="var(--accent)"
                  strokeWidth="2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                >
                  <circle cx="12" cy="12" r="10" />
                  <line x1="12" y1="16" x2="12" y2="12" />
                  <line x1="12" y1="8" x2="12.01" y2="8" />
                </svg>
                <span>Proxy setup</span>
              </div>
              <svg
                aria-hidden="true"
                className={`rec-chevron ${showSetup ? "open" : ""}`}
                width="16"
                height="16"
                viewBox="0 0 24 24"
                fill="none"
                stroke="var(--text-muted)"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <polyline points="6 9 12 15 18 9" />
              </svg>
            </button>

            {showSetup && (
              <div className="rec-setup-steps" id="recording-proxy-setup-steps">
                <div className="rec-step">
                  <div className="rec-step-number">1</div>
                  <div className="rec-step-content">
                    <div className="rec-step-title">
                      Download and install the CA certificate
                    </div>
                    <div className="rec-step-desc">
                      Install and trust the APEX Load CA certificate for SSL/TLS
                      so the proxy can intercept HTTPS traffic.
                    </div>
                    <div className="rec-step-note">
                      Only trust this private recording CA on a workstation you
                      control. The recorder reuses the same CA across controller
                      restarts, so install it again only if you delete the CA
                      files or change the recorder CA directory.
                      {caCertPath && (
                        <div className="rec-step-note-path">
                          <span>Current certificate path:</span>
                          <code>{caCertPath}</code>
                          <button
                            type="button"
                            className="rec-inline-action"
                            onClick={handleCopyCAPath}
                          >
                            Copy path
                          </button>
                        </div>
                      )}
                      <div className="rec-step-note-troubleshoot">
                        If the browser still reports{" "}
                        <code>ERR_CERT_AUTHORITY_INVALID</code>, the CA is
                        imported but not trusted for SSL/TLS, the browser is
                        using a separate trust store, or an older APEX Load CA
                        is still selected.
                      </div>
                    </div>
                    <div className="rec-download-row">
                      <PageViewToggle
                        value={certificateFormatView}
                        ariaLabel="Certificate format"
                        className="rec-certificate-format-toggle script-page-toggle"
                        onChange={(value) => setCertificateFormatView(value)}
                        options={[
                          { value: "crt", label: "CRT" },
                          { value: "pem", label: "PEM" },
                        ]}
                      />
                      <button
                        className="rec-download-btn"
                        onClick={() => handleDownloadCA(certificateFormatView)}
                      >
                        <svg
                          width="14"
                          height="14"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth="2"
                          strokeLinecap="round"
                          strokeLinejoin="round"
                        >
                          <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                          <polyline points="7 10 12 15 17 10" />
                          <line x1="12" y1="15" x2="12" y2="3" />
                        </svg>
                        {certificateFormatView === "crt"
                          ? "Download CA certificate (.crt)"
                          : "Download CA certificate (.pem)"}
                      </button>
                    </div>
                    <div className="rec-os-instructions">
                      {certificateFormatView === "crt" ? (
                        <>
                          <div>
                            <span className="rec-os-label">
                              macOS Chrome, Edge, Safari:
                            </span>{" "}
                            Download .crt &rarr; open Keychain Access &rarr;
                            import into your login keychain &rarr; open
                            &ldquo;APEX Load Recording Proxy CA&rdquo; &rarr;
                            expand Trust &rarr; set &ldquo;When using this
                            certificate&rdquo; or &ldquo;Secure Sockets Layer
                            (SSL)&rdquo; to Always Trust &rarr; close the
                            window, enter your password, and restart the
                            browser.
                          </div>
                          <div>
                            <span className="rec-os-label">
                              Windows Chrome, Edge:
                            </span>{" "}
                            Download .crt &rarr; Install Certificate &rarr;
                            Current User &rarr; place it in &ldquo;Trusted Root
                            Certification Authorities&rdquo; &rarr; finish the
                            wizard and restart the browser.
                          </div>
                        </>
                      ) : (
                        <>
                          <div>
                            <span className="rec-os-label">Firefox:</span>{" "}
                            Download PEM format &rarr; Settings &rarr; Privacy
                            &amp; Security &rarr; Certificates &rarr; View
                            Certificates &rarr; Authorities &rarr; Import &rarr;
                            enable &ldquo;Trust this CA to identify
                            websites&rdquo; &rarr; restart Firefox. If Firefox
                            is configured to use system roots, restart after
                            trusting the OS root instead.
                          </div>
                          <div>
                            <span className="rec-os-label">Linux:</span>{" "}
                            Download PEM format and prefer the current
                            browser/profile trust store. Use a distro-wide trust
                            store only on a dedicated test host where an
                            administrator explicitly requires it.
                          </div>
                        </>
                      )}
                      <div>
                        <span className="rec-os-label">Cleanup:</span> Remove
                        the &ldquo;APEX Load Recording Proxy CA&rdquo; from the
                        same per-user trust store when recording is finished;
                        remove older entries before trusting the current CA.
                        Machine-wide System keychain or Local Machine trust is
                        an explicit administrator-only exception for dedicated
                        test hosts, not the default.
                      </div>
                    </div>
                  </div>
                </div>

                <div className="rec-step">
                  <div className="rec-step-number">2</div>
                  <div className="rec-step-content">
                    <div className="rec-step-title">
                      Configure browser proxy
                    </div>
                    <div className="rec-step-desc">
                      Route browser traffic through{" "}
                      <code>
                        {proxyHost}:{proxyPort}
                      </code>
                    </div>
                    {proxyAuthToken && (
                      <div className="rec-step-note">
                        When the browser requests proxy credentials, use
                        username <code>apexload</code> and password{" "}
                        <code data-testid="proxy-auth-password">
                          {proxyPasswordRevealed ? (
                            proxyAuthToken
                          ) : (
                            <>
                              <span aria-hidden="true">••••••••</span>
                              <span className="sr-only">Proxy password hidden</span>
                            </>
                          )}
                        </code>
                        . This per-launch password changes whenever APEX Load
                        restarts.{" "}
                        <button
                          className="rec-inline-action"
                          type="button"
                          aria-pressed={proxyPasswordRevealed}
                          onClick={() =>
                            setProxyPasswordRevealed((revealed) => !revealed)
                          }
                        >
                          {proxyPasswordRevealed
                            ? "Hide password"
                            : "Show password"}
                        </button>{" "}
                        <button
                          className="rec-inline-action"
                          type="button"
                          onClick={() => {
                            void copyProxyCommand(
                              proxyAuthToken,
                              "Proxy password copied",
                              "Failed to copy proxy password",
                            );
                          }}
                        >
                          Copy password
                        </button>
                      </div>
                    )}
                    {proxyAvailability?.private_targets_allowed === false && (
                      <div className="rec-step-note rec-step-note-troubleshoot" data-testid="recording-proxy-public-only">
                        This controller's proxy records public addresses only.
                        Requests to private or internal addresses (such as
                        10.x.x.x, 192.168.x.x or localhost) are blocked unless
                        an administrator allows private targets.
                        <details className="rec-admin-details">
                          <summary>Details for administrators</summary>
                          <p>
                            Set APEXLOAD_RECORDER_ALLOW_PRIVATE_TARGETS=true on
                            the controller to record applications on private
                            networks.
                          </p>
                        </details>
                      </div>
                    )}
                    {!proxyHostIsLocal && (
                      <div className="rec-step-note rec-step-note-troubleshoot">
                        This controller is remote. Use the Recording Agent
                        bridge for workstation-local browser capture unless an
                        operator has explicitly exposed the proxy on{" "}
                        <code>{proxyHost}</code>.
                      </div>
                    )}
                    <div className="rec-os-instructions">
                      <div>
                        Use a browser extension like SwitchyOmega (Chrome) or
                        FoxyProxy (Firefox) to route traffic through the proxy.
                      </div>
                      <div>
                        <span className="rec-os-label">System proxy:</span>{" "}
                        macOS System Settings &rarr; Network &rarr; Wi-Fi &rarr;
                        Details &rarr; Proxies &rarr; Web Proxy (HTTP) &amp;
                        Secure Web Proxy (HTTPS) &rarr; <code>{proxyHost}</code>{" "}
                        port <code>{proxyPort}</code>
                      </div>
                      <div>
                        <span className="rec-os-label">Windows 11:</span>{" "}
                        Settings &rarr; Network &amp; internet &rarr; Proxy
                        &rarr; Manual proxy setup &rarr;{" "}
                        <code>{proxyHost}</code> port <code>{proxyPort}</code>
                      </div>
                    </div>
                    <div className="rec-proxy-shortcut">
                      <PageViewToggle
                        value={proxyPlatformView}
                        ariaLabel="Proxy command platform"
                        className="rec-proxy-platform-toggle script-page-toggle"
                        onChange={(value) => setProxyPlatformView(value)}
                        options={[
                          { value: "macos", label: "macOS" },
                          { value: "windows", label: "Windows 11" },
                        ]}
                      />
                      {proxyPlatformView === "macos" ? (
                        <div className="rec-proxy-platform">
                          <div className="rec-proxy-platform-title">macOS</div>
                          <label className="rec-proxy-service">
                            <span>Network service</span>
                            <input
                              className="rec-input"
                              aria-label="macOS network service"
                              value={macOSNetworkService}
                              onChange={(e) =>
                                setMacOSNetworkService(e.target.value)
                              }
                            />
                          </label>
                          <div className="rec-shortcut-actions">
                            <button
                              className="rec-download-alt"
                              type="button"
                              onClick={() =>
                                handleCopyMacOSProxyCommand("start")
                              }
                            >
                              Copy start proxy command
                            </button>
                            <button
                              className="rec-download-alt"
                              type="button"
                              onClick={() =>
                                handleCopyMacOSProxyCommand("restore")
                              }
                            >
                              Copy restore proxy command
                            </button>
                            {isDesktopSurface() ? (
                              <button
                                className="rec-download-alt"
                                type="button"
                                onClick={handleOpenMacOSNetworkSettings}
                              >
                                Open network settings
                              </button>
                            ) : (
                              <span className="rec-hint">
                                Open System Settings &gt; Network manually on this
                                device.
                              </span>
                            )}
                          </div>
                          <details className="rec-script-preview">
                            <summary>Preview terminal script</summary>
                            <pre>
                              <code>
                                {buildMacOSStartProxyCommandPreview(
                                  proxyPort,
                                  macOSNetworkService,
                                  proxyHost,
                                  Boolean(proxyAuthToken.trim()),
                                )}
                              </code>
                            </pre>
                          </details>
                        </div>
                      ) : (
                        <div className="rec-proxy-platform">
                          <div className="rec-proxy-platform-title">
                            Windows 11
                          </div>
                          <div className="rec-shortcut-actions">
                            <button
                              className="rec-download-alt"
                              type="button"
                              onClick={() =>
                                handleCopyWindowsProxyCommand("start")
                              }
                            >
                              Copy Windows start command
                            </button>
                            <button
                              className="rec-download-alt"
                              type="button"
                              onClick={() =>
                                handleCopyWindowsProxyCommand("restore")
                              }
                            >
                              Copy Windows restore command
                            </button>
                            {isDesktopSurface() ? (
                              <button
                                className="rec-download-alt"
                                type="button"
                                onClick={handleOpenWindowsProxySettings}
                              >
                                Open Windows proxy settings
                              </button>
                            ) : (
                              <span className="rec-hint">
                                Open Windows Settings &gt; Network &amp;
                                internet &gt; Proxy manually on this device.
                              </span>
                            )}
                          </div>
                          <details className="rec-script-preview">
                            <summary>Preview terminal script</summary>
                            <pre>
                              <code>
                                {buildWindowsStartProxyCommand(
                                  proxyPort,
                                  proxyHost,
                                )}
                              </code>
                            </pre>
                          </details>
                        </div>
                      )}
                    </div>
                  </div>
                </div>

                <div className="rec-step">
                  <div className="rec-step-number">3</div>
                  <div className="rec-step-content">
                    <div className="rec-step-title">Start recording</div>
                    <div className="rec-step-desc">
                      Click &ldquo;Start recording&rdquo; below, then browse the
                      target website. All HTTP and HTTPS traffic will be
                      captured.
                    </div>
                  </div>
                </div>

                <div className="rec-step">
                  <div className="rec-step-number">4</div>
                  <div className="rec-step-content">
                    <div className="rec-step-title">Stop and convert</div>
                    <div className="rec-step-desc">
                      When done, stop the recording and convert to a test
                      script. Remember to disable the proxy.
                    </div>
                  </div>
                </div>
              </div>
            )}
          </div>

          <div className="rec-proxy-run-panel">
            <h3 className="rec-section-title">
              {activeSession ? (
                <>
                  <span className="rec-live-dot" />
                  {activeSession.status === "paused"
                    ? "Paused"
                    : "Recording"}: {activeSession.name}
                </>
              ) : (
                "New recording"
              )}
            </h3>

            {!activeSession ? (
              <div className="rec-start-form">
                <div className="rec-form-row" data-help-topic="session_name">
                  <label className="rec-label" htmlFor="rec-proxy-session-name">Session name</label>
                  <input
                    id="rec-proxy-session-name"
                    className="rec-input"
                    value={sessionName}
                    onChange={(e) => setSessionName(e.target.value)}
                    placeholder="e.g. Login & Checkout Flow"
                  />
                </div>
                <div className="rec-form-row" data-help-topic="include_hosts">
                  <label className="rec-label" htmlFor="rec-proxy-include-hosts">
                    Include hosts{" "}
                    <span className="rec-hint">
                      (comma-separated, optional; each also covers its subdomains)
                    </span>
                  </label>
                  <input
                    id="rec-proxy-include-hosts"
                    className="rec-input"
                    aria-describedby={profileIncludeHosts.length > 0 ? "rec-profile-include-hosts" : undefined}
                    value={includeHosts}
                    onChange={(e) => setIncludeHosts(e.target.value)}
                    placeholder="e.g. api.example.com, app.example.com"
                  />
                  {profileIncludeHosts.length > 0 && (
                    <span className="rec-hint" id="rec-profile-include-hosts">
                      Recording profile “{recordingProfile?.name}” records
                      only these hosts, plus any typed here:{" "}
                      {profileIncludeHosts.join(", ")}
                    </span>
                  )}
                </div>
                <div className="rec-form-row" data-help-topic="exclude_hosts">
                  <label className="rec-label" htmlFor="rec-proxy-exclude-hosts">
                    Exclude hosts{" "}
                    <span className="rec-hint">
                      (comma-separated, optional; each also covers its subdomains)
                    </span>
                  </label>
                  <input
                    id="rec-proxy-exclude-hosts"
                    className="rec-input"
                    aria-describedby={profileExcludeHosts.length > 0 ? "rec-profile-exclude-hosts" : undefined}
                    value={excludeHosts}
                    onChange={(e) => setExcludeHosts(e.target.value)}
                    placeholder="e.g. analytics.google.com, cdn.example.com"
                  />
                  {profileExcludeHosts.length > 0 && (
                    <span className="rec-hint" id="rec-profile-exclude-hosts">
                      Recording profile “{recordingProfile?.name}” also
                      leaves out: {profileExcludeHosts.join(", ")}
                    </span>
                  )}
                </div>
                <label className="rec-checkbox-row" data-help-topic="capture_cookies">
                  <input
                    type="checkbox"
                    checked={captureCookies}
                    onChange={(e) => {
                      userChangedCaptureCookiesRef.current = true;
                      setCaptureCookies(e.target.checked);
                    }}
                  />
                  <span>Capture cookies (may include secrets)</span>
                </label>
                <label className="rec-checkbox-row" data-help-topic="scrub_sensitive">
                  <input
                    type="checkbox"
                    checked={scrubSensitive}
                    onChange={(e) => {
                      userChangedScrubRef.current = true;
                      setScrubSensitive(e.target.checked);
                    }}
                  />
                  <span>Scrub sensitive credentials and headers</span>
                </label>
                <button
                  className="btn btn-primary rec-start-btn"
                  onClick={handleStart}
                >
                  <svg
                    width="14"
                    height="14"
                    viewBox="0 0 24 24"
                    fill="currentColor"
                  >
                    <circle cx="12" cy="12" r="10" />
                  </svg>
                  Start recording
                </button>
              </div>
            ) : (
              <div className="rec-active-panel">
                <div className="rec-active-stats">
                  <div className="rec-stat">
                    <span className="rec-stat-value">
                      {activeSession.request_count ??
                        activeSession.requests?.length ??
                        0}
                    </span>
                    <span className="rec-stat-label">Requests</span>
                  </div>
                  <div className="rec-stat">
                    <span className="rec-stat-value">
                      {activeSession.base_url || "—"}
                    </span>
                    <span className="rec-stat-label">Base URL</span>
                  </div>
                  <div className="rec-stat">
                    <span className="rec-stat-value">
                      {new Date(activeSession.started_at).toLocaleTimeString()}
                    </span>
                    <span className="rec-stat-label">Started</span>
                  </div>
                </div>
                {(activeSession.rejected_requests ?? 0) > 0 && (
                  <div className="rec-feedback error" role="alert" data-testid="recording-proxy-rejected">
                    {proxyRejectionSummary(activeSession)} An administrator can
                    allow private targets for the recording proxy.
                  </div>
                )}
                {(() => {
                  const activeWarnings = uniqueSessionWarnings(
                    activeSession.warnings,
                  );
                  return (
                    activeWarnings.length > 0 && (
                      <ul
                        className="rec-session-warnings"
                        aria-label="Active session warnings"
                      >
                        {activeWarnings.map((warning) => (
                          <li key={warning} className="rec-session-warning">
                            {warning}
                          </li>
                        ))}
                      </ul>
                    )
                  );
                })()}
                {proxyQuiet && (activeSession.rejected_requests ?? 0) === 0 && (
                  <div className="rec-feedback" role="status" data-testid="recording-proxy-quiet">
                    No requests yet. Check that your browser sends its traffic
                    through {proxyHost}:{proxyPort}.{" "}
                    <button
                      type="button"
                      className="rec-inline-action"
                      onClick={() => {
                        proxySetupUserToggledRef.current = true;
                        setShowSetup(true);
                      }}
                    >
                      Show proxy setup
                    </button>
                  </div>
                )}

                <RecordingMarkerControls
                  key={activeSession.id}
                  openTransactions={activeSession.open_transactions || []}
                  onStartTransaction={handleStartProxyTransaction}
                  onEndTransaction={handleEndProxyTransaction}
                  onAddNote={handleAddProxyNote}
                  onInvalid={(message) => showFeedback(message, "error")}
                />

                {/* Live request feed */}
                {activeSession.requests &&
                  activeSession.requests.length > 0 && (() => {
                    const totalLiveCount =
                      activeSession.request_count ??
                      activeSession.requests.length;
                    const visibleLiveRequests = [...activeSession.requests]
                      .reverse()
                      .slice(0, 20);
                    return (
                      <div className="rec-live-feed">
                        <div className="rec-feed-header">
                          <span>Live requests</span>
                          <span className="rec-feed-count">
                            {totalLiveCount}
                          </span>
                        </div>
                        {(totalLiveCount > 20 ||
                          activeSession.requests.length > 20) && (
                          <div className="rec-feed-cap-note">
                            Showing latest 20 of {totalLiveCount} requests
                          </div>
                        )}
                        <div className="rec-feed-list">
                          {visibleLiveRequests.map((req) => (
                            <div key={req.seq} className="rec-feed-item">
                              <span
                                className={`rec-method ${req.method.toLowerCase()}`}
                              >
                                {req.method}
                              </span>
                              <span className="rec-path" title={req.url}>
                                {req.path}
                              </span>
                              <span
                                className={`rec-status ${req.status_code >= 400 ? "error" : ""}`}
                              >
                                {req.status_code}
                              </span>
                              <span className="rec-timing">
                                {req.response_time_ms.toFixed(0)}ms
                              </span>
                            </div>
                          ))}
                        </div>
                      </div>
                    );
                  })()}

                <button
                  className="btn btn-secondary rec-stop-btn"
                  onClick={handleStop}
                >
                  <svg
                    width="14"
                    height="14"
                    viewBox="0 0 24 24"
                    fill="currentColor"
                  >
                    <rect x="4" y="4" width="16" height="16" rx="2" />
                  </svg>
                  Stop recording
                </button>
                <button
                  className="btn btn-secondary rec-stop-btn"
                  onClick={handlePauseResume}
                >
                  {activeSession.status === "paused"
                    ? "Resume recording"
                    : "Pause recording"}
                </button>
                {(() => {
                  const windowsPrimary = isWindowsClientOS();
                  const macRestoreButton = (
                    <button
                      className="btn btn-secondary rec-stop-btn"
                      type="button"
                      onClick={() => handleCopyMacOSProxyCommand("restore")}
                    >
                      Copy restore proxy command
                    </button>
                  );
                  const windowsRestoreButton = (
                    <button
                      className="btn btn-secondary rec-stop-btn"
                      type="button"
                      onClick={() => handleCopyWindowsProxyCommand("restore")}
                    >
                      Copy Windows restore command
                    </button>
                  );
                  return (
                    <>
                      {windowsPrimary ? windowsRestoreButton : macRestoreButton}
                      <details className="rec-other-os">
                        <summary>Other OS</summary>
                        <div className="rec-other-os-actions">
                          {windowsPrimary ? macRestoreButton : windowsRestoreButton}
                        </div>
                      </details>
                    </>
                  );
                })()}
              </div>
            )}
          </div>
          </>
          ) : (
            // Earlier proxy recordings stay in Recent recordings; a new one cannot start.
            <div className="rec-method-note" data-testid="recording-proxy-card-unavailable">
              <p>
                {proxyAvailability === null
                  ? recorderStatusFailed
                    ? "Could not check whether this controller can record through its HTTP proxy. Retrying…"
                    : "Checking whether this controller can record through its HTTP proxy…"
                  : proxyUnavailableNote?.summary ||
                    "HTTP proxy recording isn't available on this controller."}
              </p>
            </div>
          )}
        </div>
      </div>

      {/* A persistent live region: screen readers announce a change of its
          text, not a region inserted with its text already present. */}
      <div
        className={browserListNotice ? "rec-method-note" : undefined}
        role="status"
        aria-live="polite"
        data-testid="recent-recordings-partial"
      >
        {browserListNotice && <p>{browserListNotice}</p>}
      </div>

      {/* Recent recordings, of both methods */}
      {recentRecordings.length > 0 && (
        <div
          className="rec-sessions-section"
          data-testid="recent-recordings"
          hidden={stage === "capture" || undefined}
        >
          <h3 className="rec-section-title">Recent recordings</h3>
          {proxyStage === "setup" && stoppedSessions.length > 0 && (
            <label className="rec-convert-option">
              <input
                type="checkbox"
                checked={parameterizeInputs}
                disabled={
                  converting ||
                  convertedSaveInProgress ||
                  convertedCredentialActionInProgress ||
                  convertedParameterizationApplying
                }
                onChange={(e) => {
                  sourceSecretSessions.clear("converted");
                  advanceConvertedReviewGeneration();
                  convertedCredentialActionTokenRef.current += 1;
                  convertedCredentialActionInFlightRef.current = null;
                  setConvertedCredentialActionInProgress(false);
                  setConvertedParamResetEpoch((c) => c + 1);
                  convertedParameterizationApplyingRef.current = false;
                  setConvertedParameterizationApplying(false);
                  resetConvertTask();
                  clearProxyScriptNameForSession();
                  setConvertedSourceMeta(null);
                  updateSavedConvertedGeneration(null);
                  updateSavedProxyScriptName(null);
                  updateSavedConvertedRecord(null);
                  convertedPreparedScriptRef.current = null;
                  convertedSourceRecordingSessionIDRef.current = null;
                  convertedBatchSaveOperationRef.current = null;
                  setPendingProxyBatchSave(false);
                  handleConvertedPreparedSecretsChange(null);
                  handleConvertedSecretDestStateChange({});
                  convertedConfiguredSecretsSeqRef.current = 0;
                  setConvertedConfiguredSecretsSeq(0);
                  setParameterizeInputs(e.target.checked);
                }}
              />
              Parameterize input values when converting an HTTP proxy
              recording (promote recorded form/query inputs into a data
              source)
            </label>
          )}
          <div className="rec-sessions-list">
            {recentRecordings.map((recording) =>
              recording.kind === "browser" ? (
                <div
                  key={`browser:${recording.session.id}`}
                  className={`rec-session-card ${browserPanelSessionId === recording.session.id ? "selected" : ""}`}
                >
                  <button
                    aria-label={`Open browser recording ${recording.session.name || "Browser Recording"}`}
                    type="button"
                    className="rec-session-select"
                    aria-pressed={browserPanelSessionId === recording.session.id}
                    onClick={() =>
                      handleOpenBrowserRecordingSession(recording.session)
                    }
                  >
                    <span className="rec-session-header">
                      <span className="rec-session-name">
                        {recording.session.name || "Browser Recording"}
                      </span>
                      <span className="rec-recording-kind">Browser</span>
                    </span>
                    <span className="rec-session-meta">
                      <span>{recording.session.step_count || 0} steps</span>
                      <span>
                        {recording.session.network_request_count || 0}{" "}
                        requests
                      </span>
                      {recording.session.status === "failed" && (
                        <span>Failed</span>
                      )}
                      <span>
                        {formatDateTime(recording.at, { seconds: true })}
                      </span>
                    </span>
                  </button>
                  <div className="rec-session-actions">
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      onClick={() =>
                        handleOpenBrowserRecordingSession(recording.session)
                      }
                    >
                      Open
                    </button>
                    {recording.session.storage_state_available &&
                      storageStatesListed && (
                        <button
                          type="button"
                          className="btn btn-sm btn-secondary"
                          disabled={storageStateSavingId !== null}
                          onClick={() => {
                            void handleSaveBrowserLoginState(recording.session);
                          }}
                        >
                          {storageStateSavingId === recording.session.id
                            ? "Saving login state…"
                            : storageStates.some(
                                  (state) =>
                                    state.recording_id === recording.session.id,
                                )
                              ? "Save login state again"
                              : "Save login state"}
                        </button>
                      )}
                    <button
                      type="button"
                      className="btn btn-sm btn-danger"
                      onClick={(event) =>
                        handleDeleteBrowserRecordingSession(
                          recording.session,
                          event,
                        )
                      }
                    >
                      Delete
                    </button>
                  </div>
                </div>
              ) : (() => {
                const sessionRequestCount =
                  recording.session.request_count ??
                  recording.session.requests?.length ??
                  0;
                const sessionWarnings = uniqueSessionWarnings(
                  recording.session.warnings,
                );
                return (
                <div
                  key={`proxy:${recording.session.id}`}
                  className={`rec-session-card ${selectedSession?.id === recording.session.id ? "selected" : ""}`}
                >
                  <button
                    aria-label={`Select recording session ${recording.session.name}`}
                    type="button"
                    className="rec-session-select"
                    aria-pressed={selectedSession?.id === recording.session.id}
                    onClick={() => handleSelectSession(recording.session)}
                  >
                    <span className="rec-session-header">
                      <span className="rec-session-name">
                        {recording.session.name}
                      </span>
                      <span className="rec-recording-kind">HTTP proxy</span>
                    </span>
                    <span className="rec-session-meta">
                      <span>
                        {sessionRequestCount}{" "}
                        requests
                      </span>
                      <span>{recording.session.base_url || "No base URL"}</span>
                      {(recording.session.rejected_requests ?? 0) > 0 && (
                        <span>
                          {recording.session.rejected_requests} blocked
                          (private address)
                        </span>
                      )}
                      <span>
                        {formatDateTime(recording.at, { seconds: true })}
                      </span>
                    </span>
                  </button>
                  {sessionWarnings.length > 0 && (
                    <ul
                      className="rec-session-warnings"
                      aria-label="Session warnings"
                    >
                      {sessionWarnings.slice(0, 3).map((warning) => (
                        <li key={warning} className="rec-session-warning">
                          {warning}
                        </li>
                      ))}
                      {sessionWarnings.length > 3 && (
                        <li className="rec-session-warning rec-session-warning-more">
                          +{sessionWarnings.length - 3} more{" "}
                          {sessionWarnings.length - 3 === 1
                            ? "warning"
                            : "warnings"}
                        </li>
                      )}
                    </ul>
                  )}
                  <div className="rec-session-actions">
                    <button
                      type="button"
                      className="btn btn-sm btn-primary"
                      aria-label={
                        converting
                          ? `Converting… (${recording.session.name})`
                          : `Convert to script (${recording.session.name})`
                      }
                      onClick={(e) => {
                        e.stopPropagation();
                        handleConvert(recording.session);
                      }}
                      disabled={
                        sessionRequestCount === 0 ||
                        converting ||
                        convertedSaveInProgress ||
                        convertedCredentialActionInProgress ||
                        convertedParameterizationApplying ||
                        Boolean(
                          inFlightSalesforceAttempt &&
                            convertedSourceMeta?.sessionId ===
                              recording.session.id &&
                            inFlightSalesforceAttempt.sessionId !==
                              recording.session.id,
                        ) ||
                        Boolean(
                          salesforceSourceMeta?.sessionId &&
                            salesforceSourceMeta.sessionId !==
                              recording.session.id &&
                            (salesforceSaveInProgress ||
                              salesforceCredentialActionInProgress ||
                              salesforceParameterizationApplying),
                        )
                      }
                      title={
                        sessionRequestCount === 0
                          ? "Record at least 1 request before converting"
                          : undefined
                      }
                    >
                      {converting ? "Converting…" : "Convert to script"}
                    </button>
                    {recordingLooksSalesforce(recording.session) && (
                      <button
                        type="button"
                        className="btn btn-sm btn-secondary"
                        aria-label={
                          reviewingSalesforce
                            ? `Reviewing… (${recording.session.name})`
                            : `Review Salesforce HTTP (${recording.session.name})`
                        }
                        onClick={(e) => {
                          e.stopPropagation();
                          handleReviewSalesforceSession(recording.session);
                        }}
                        disabled={
                          reviewingSalesforce ||
                          salesforceSaveInProgress ||
                          salesforceCredentialActionInProgress ||
                          salesforceParameterizationApplying ||
                          Boolean(
                            inFlightConvertedAttempt &&
                              salesforceSourceMeta?.sessionId ===
                                recording.session.id &&
                              inFlightConvertedAttempt.sessionId !==
                                recording.session.id,
                          ) ||
                          Boolean(
                            convertedSourceMeta?.sessionId &&
                              convertedSourceMeta.sessionId !==
                                recording.session.id &&
                              (convertedSaveInProgress ||
                                convertedCredentialActionInProgress ||
                                convertedParameterizationApplying),
                          )
                        }
                      >
                        {reviewingSalesforce
                          ? "Reviewing…"
                          : "Review Salesforce HTTP"}
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-sm btn-secondary"
                      aria-label={`Export HAR (${recording.session.name})`}
                      onClick={(e) => {
                        e.stopPropagation();
                        handleExportHAR(recording.session);
                      }}
                    >
                      Export HAR
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-danger"
                      onClick={(e) => {
                        e.stopPropagation();
                        handleDelete(recording.session.id);
                      }}
                    >
                      Delete
                    </button>
                  </div>
                </div>
                );
              })(),
            )}
          </div>
        </div>
      )}

      {/* Proxy recording review workspace */}
      {(selectedSession ||
        unselectedProxySessionId ||
        (convertResult && convertedScript) ||
        (salesforceResult && salesforceScript)) &&
        (() => {
          const unselectedSessionSummary = unselectedProxySessionId
            ? sessions.find((s) => s.id === unselectedProxySessionId) || null
            : null;
          const proxyReviewSession =
            selectedSession ||
            (unselectedProxySessionId
              ? unselectedSessionSummary ||
                (convertedSourceMeta?.sessionId === unselectedProxySessionId
                  ? resolveSessionForRefresh(convertedSourceMeta)
                  : null) ||
                (salesforceSourceMeta?.sessionId === unselectedProxySessionId
                  ? resolveSessionForRefresh(salesforceSourceMeta)
                  : null)
              : null) ||
            (convertedSourceMeta
              ? resolveSessionForRefresh(convertedSourceMeta)
              : null) ||
            (salesforceSourceMeta
              ? resolveSessionForRefresh(salesforceSourceMeta)
              : null);
          const proxySessionRequestCount =
            proxyReviewSession?.request_count ??
            proxyReviewSession?.requests?.length ??
            0;
          const selectedSessionWarnings = proxyReviewSession
            ? uniqueSessionWarnings(proxyReviewSession.warnings)
            : [];
          const hasConvertedDraft = Boolean(
            convertResult &&
              convertedScript &&
              (!proxyReviewSession ||
                convertedSourceMeta?.sessionId === proxyReviewSession.id),
          );
          const hasSalesforceDraft = Boolean(
            salesforceResult &&
              salesforceScript &&
              (!proxyReviewSession ||
                salesforceSourceMeta?.sessionId === proxyReviewSession.id),
          );
          const proxyConvertStale = hasConvertedDraft && convertResultStale;
          const proxyCredentialsBlocked =
            hasConvertedDraft &&
            !hasSavedCredentialPreservingConverted &&
            !convertedCredentialsValid;
          const proxyBlockingCredentialCount = proxyCredentialsBlocked
            ? Math.max(
                1,
                convertedDeferredSecretCount ||
                  convertedSecretRequirements.length,
              )
            : 0;
          const proxyCredentialsBadgeCount = hasConvertedDraft
            ? proxyBlockingCredentialCount > 0
              ? proxyBlockingCredentialCount
              : convertedDeferredSecretCount
            : 0;
          const salesforceCredentialsBlocked =
            hasSalesforceDraft &&
            !hasSavedCredentialPreservingSalesforce &&
            !salesforceCredentialsValid;
          const normalizedProxyCorrelations = hasConvertedDraft
            ? normalizeRecordingCorrelations(convertResult?.correlations)
            : [];
          const proxyDataParametersCount = hasConvertedDraft
            ? (convertResult?.parameterization?.suggestions?.length || 0) +
              normalizedProxyCorrelations.length
            : 0;
          const activeConvertedWarnings = hasConvertedDraft
            ? convertedWarnings
            : [];
          const activeConvertedInfoNotes = hasConvertedDraft
            ? convertedInfoNotes
            : [];
          const activeRecordingNotes = hasConvertedDraft ? recordingNotes : [];
          const proxyUnsupportedCount = hasConvertedDraft
            ? (convertResult?.unsupported_elements?.length ?? 0)
            : 0;
          const proxyDiagnosticsCount =
            selectedSessionWarnings.length +
            activeConvertedWarnings.length +
            activeConvertedInfoNotes.length +
            activeRecordingNotes.length +
            proxyUnsupportedCount;
          const convertButtonDisabled =
            !proxyReviewSession ||
            proxySessionRequestCount === 0 ||
            converting ||
            Boolean(hasConvertedDraft && convertedLockedByPending) ||
            convertedSaveInProgress ||
            convertedCredentialActionInProgress ||
            convertedParameterizationApplying ||
            Boolean(
              salesforceSourceMeta?.sessionId &&
                salesforceSourceMeta.sessionId !== proxyReviewSession.id &&
                (salesforceSaveInProgress ||
                  salesforceCredentialActionInProgress ||
                  salesforceParameterizationApplying),
            );
          const saveConvertedDisabled =
            convertedLockedByPending ||
            !hasConvertedDraft ||
            proxyConvertStale ||
            (!hasSavedCredentialPreservingConverted &&
              ((!convertedUncertainRetryPending &&
                Boolean(convertedImportDraftExpiry?.expired)) ||
                !convertedCredentialsValid)) ||
            convertedSaveInProgress ||
            convertedCredentialActionInProgress ||
            convertedParameterizationApplying;
          const editConvertedDisabled =
            convertedLockedByPending ||
            !hasConvertedDraft ||
            proxyConvertStale ||
            !convertedReviewScript ||
            (!hasSavedCredentialPreservingConverted &&
              (convertedImportDraftExpiry?.expired ||
                !convertedCredentialsValid)) ||
            convertedSaveInProgress ||
            convertedCredentialActionInProgress ||
            convertedParameterizationApplying;
          const refreshSourceSession =
            hasConvertedDraft && convertedSourceMeta
              ? resolveSessionForRefresh(convertedSourceMeta)
              : proxyReviewSession;

          const proxyReviewHeader = (
            <div className="rec-review-header-bar">
              <div className="rec-review-title-row">
                <div className="rec-review-title-meta">
                  <span className="rec-review-title-name">
                    {proxyReviewSession?.name || effectiveProxyScriptName}
                  </span>
                  {proxyReviewSession && (
                    <span className="rec-detail-count">
                      {proxySessionRequestCount} requests
                    </span>
                  )}
                </div>
                <div className="rec-review-header-actions">
                  {hasConvertedDraft && onEdit && (
                    <button
                      className="btn btn-secondary"
                      type="button"
                      onClick={() => {
                        void handleEditConvertedScript();
                      }}
                      disabled={editConvertedDisabled}
                    >
                      {convertedCredentialActionInProgress
                        ? "Preparing editor…"
                        : convertedRequiresCredentialPreservingSave
                          ? "Save and open in Visual Editor"
                          : "Open in Visual Editor"}
                    </button>
                  )}
                  {proxyReviewSession && (
                    <button
                      type="button"
                      className="btn btn-secondary"
                      onClick={() => handleExportHAR(proxyReviewSession)}
                    >
                      Export HAR
                    </button>
                  )}
                  {proxyReviewSession &&
                    recordingLooksSalesforce(proxyReviewSession) && (
                      <button
                        type="button"
                        className="btn btn-secondary"
                        onClick={() =>
                          handleReviewSalesforceSession(proxyReviewSession)
                        }
                        disabled={
                          reviewingSalesforce ||
                          Boolean(hasSalesforceDraft && salesforceLockedByPending) ||
                          salesforceSaveInProgress ||
                          salesforceCredentialActionInProgress ||
                          salesforceParameterizationApplying ||
                          Boolean(
                            convertedSourceMeta?.sessionId &&
                              convertedSourceMeta.sessionId !==
                                proxyReviewSession.id &&
                              (convertedSaveInProgress ||
                                convertedCredentialActionInProgress ||
                                convertedParameterizationApplying),
                          )
                        }
                      >
                        {reviewingSalesforce
                          ? "Reviewing…"
                          : "Review Salesforce HTTP"}
                      </button>
                    )}
                  <button
                    type="button"
                    className="rec-inline-action"
                    disabled={operationBusy}
                    onClick={() => {
                      void handleDiscardProxyReview();
                    }}
                  >
                    Discard recording
                  </button>
                </div>
              </div>

              <div className="rec-review-header-main rec-review-header-controls">
                <div className="rec-review-header-fields">
                  <div className="rec-form-row rec-review-name-field">
                    <label className="rec-label" htmlFor="rec-proxy-script-name">
                      Script name
                    </label>
                    <input
                      id="rec-proxy-script-name"
                      className="rec-input"
                      value={proxyScriptName}
                      onChange={(e) =>
                        setProxyScriptNameForSession(
                          proxyReviewSession?.id ?? activeProxyNameSessionKey,
                          e.target.value,
                        )
                      }
                      disabled={
                        convertedLockedByPending ||
                        (hasConvertedDraft &&
                          (convertedSaveInProgress ||
                            convertedCredentialActionInProgress ||
                            convertedParameterizationApplying ||
                            pendingProxyBatchSave ||
                            hasSavedCredentialPreservingConverted))
                      }
                      placeholder={
                        proxyReviewSession?.name || "e.g. Login & Checkout Flow"
                      }
                    />
                  </div>
                  {!destinationInBrowserPanel && destinationControl}
                </div>
                <div className="rec-review-header-actions rec-review-header-cta">
                  {!hasConvertedDraft || proxyConvertStale ? (
                    <button
                      type="button"
                      className="btn btn-primary"
                      disabled={convertButtonDisabled}
                      title={
                        proxySessionRequestCount === 0
                          ? "Record at least 1 request before converting"
                          : undefined
                      }
                      onClick={() => {
                        if (refreshSourceSession) {
                          handleConvert(refreshSourceSession);
                        }
                      }}
                    >
                      {converting ? "Converting…" : "Convert to script"}
                    </button>
                  ) : (
                    <button
                      className="btn btn-primary"
                      type="button"
                      onClick={() => {
                        void handleSaveConvertedScript();
                      }}
                      disabled={saveConvertedDisabled}
                    >
                      {convertedSaveLabel}
                    </button>
                  )}
                </div>
              </div>

              {proxyConvertStale && (
                <div
                  className="rec-feedback"
                  role="status"
                  data-testid="proxy-conversion-stale"
                >
                  {convertOptionsStale
                    ? "Conversion options changed since this conversion. Refresh conversion before saving. "
                    : "Recorded requests changed since this conversion. Refresh conversion before saving. "}
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    disabled={convertedLockedByPending || convertButtonDisabled}
                    onClick={() => {
                      if (refreshSourceSession) {
                        handleConvert(refreshSourceSession);
                      }
                    }}
                  >
                    Refresh conversion
                  </button>
                </div>
              )}
              {hasConvertedDraft &&
              pendingProxyBatchSave &&
              !convertedSaveInProgress ? (
                <p
                  className="rec-hint"
                  data-testid="proxy-script-name-locked-note"
                >
                  A previous save has not been confirmed. Retry saving before
                  renaming, or convert to script again to start a new draft.
                </p>
              ) : hasConvertedDraft &&
                hasSavedCredentialPreservingConverted &&
                !convertedSaveInProgress ? (
                <p
                  className="rec-hint"
                  data-testid="proxy-script-name-locked-note"
                >
                  Saved — open in Visual Editor to rename or edit, or convert to
                  script again for a new draft.
                </p>
              ) : null}
              {hasConvertedDraft && convertedImportDraftExpiry && (
                <div
                  className={`rec-feedback ${convertedImportDraftExpiry.expired ? "error" : ""}`}
                  role={convertedImportDraftExpiry.expired ? "alert" : "status"}
                >
                  {convertedImportDraftExpiry.label}
                </div>
              )}
            </div>
          );

          const proxyOptionsStrip = (
            <div
              className="rec-review-options-group"
              aria-label="Proxy conversion options"
            >
              <span className="rec-review-profile-note">
                Recording profile:{" "}
                {recordingProfile ? recordingProfile.name : "Default"}
              </span>
              <label className="rec-checkbox-row">
                <input
                  type="checkbox"
                  checked={parameterizeInputs}
                  disabled={
                    convertedLockedByPending ||
                    (hasConvertedDraft &&
                      (convertedSaveInProgress ||
                        convertedCredentialActionInProgress ||
                        convertedParameterizationApplying))
                  }
                  onChange={(e) => setParameterizeInputs(e.target.checked)}
                />
                <span>Parameterize inputs</span>
              </label>
              <HTTPVersionModeField
                className="rec-checkbox-row rec-http-version-mode"
                value={httpVersionMode}
                disabled={
                  convertedLockedByPending ||
                  (hasConvertedDraft &&
                    (convertedSaveInProgress ||
                      convertedCredentialActionInProgress ||
                      convertedParameterizationApplying))
                }
                onChange={setHTTPVersionMode}
              />
              {hasConvertedDraft && !proxyConvertStale && refreshSourceSession && (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  disabled={convertedLockedByPending || convertButtonDisabled}
                  onClick={() => handleConvert(refreshSourceSession)}
                >
                  Refresh conversion
                </button>
              )}
            </div>
          );

          const proxyReviewTabs = [
            {
              id: "review" as const,
              label: "Review",
              count: hasConvertedDraft ? convertedSteps.length : undefined,
              panel: (
                <div
                  className={
                    hasConvertedDraft
                      ? "rec-convert-result"
                      : "rec-convert-empty"
                  }
                >
                  <h3 className="rec-section-title">
                    Review the converted script
                  </h3>
                  {hasConvertedDraft && convertResult && convertedScript ? (
                    <>
                      <div className="rec-result-summary">
                        <div className="rec-result-item">
                          <span className="rec-result-label">Script</span>
                          <span className="rec-result-value">
                            {effectiveConvertedScriptName}
                          </span>
                        </div>
                        <div className="rec-result-item">
                          <span className="rec-result-label">Protocol</span>
                          <span className="rec-result-value">
                            {convertedScript.protocol}
                          </span>
                        </div>
                        <div className="rec-result-item">
                          <span className="rec-result-label">Steps</span>
                          <span className="rec-result-value">
                            {convertedSteps.length}
                          </span>
                        </div>
                        <div className="rec-result-item">
                          <span className="rec-result-label">Correlations</span>
                          <span className="rec-result-value">
                            {normalizedProxyCorrelations.length}
                          </span>
                        </div>
                        {convertedExcludedRequests > 0 && (
                          <div className="rec-result-item">
                            <span className="rec-result-label">Left out</span>
                            <span className="rec-result-value">
                              {convertedExcludedRequests} excluded{" "}
                              {convertedExcludedRequests === 1
                                ? "request"
                                : "requests"}
                            </span>
                          </div>
                        )}
                        {convertedStoredScript?.id && (
                          <div className="rec-result-item">
                            <span className="rec-result-label">Script ID</span>
                            <code className="rec-result-value">
                              {convertedStoredScript.id}
                            </code>
                          </div>
                        )}
                      </div>
                      {convertedSteps.length > 0 && (
                        <div className="rec-detail-table-wrap rec-review-steps">
                          <table
                            className="rec-detail-table"
                            aria-label="Converted steps"
                          >
                            <thead>
                              <tr>
                                <th scope="col">#</th>
                                <th scope="col">Step</th>
                                <th scope="col">Method</th>
                                <th scope="col">Target</th>
                                <th scope="col">Transaction</th>
                                <th scope="col">Think time</th>
                                <th scope="col">Checks</th>
                                <th scope="col">Extracts</th>
                              </tr>
                            </thead>
                            <tbody>
                              {convertedSteps
                                .slice(0, RECORDING_REVIEW_STEP_LIMIT)
                                .map((step) => (
                                  <tr key={step.index}>
                                    <td className="cell-mono">{step.index}</td>
                                    <td>{step.name}</td>
                                    <td className="cell-mono">{step.method}</td>
                                    <td
                                      className="cell-mono rec-review-target"
                                      title={step.target}
                                    >
                                      {step.target}
                                    </td>
                                    <td>{step.transaction}</td>
                                    <td>{step.thinkTime}</td>
                                    <td>{step.checks || ""}</td>
                                    <td>{step.extracts || ""}</td>
                                  </tr>
                                ))}
                            </tbody>
                          </table>
                          {convertedSteps.length >
                            RECORDING_REVIEW_STEP_LIMIT && (
                            <p className="rec-hint">
                              And{" "}
                              {convertedSteps.length -
                                RECORDING_REVIEW_STEP_LIMIT}{" "}
                              more steps; open the script in the editor to see
                              them all.
                            </p>
                          )}
                        </div>
                      )}
                    </>
                  ) : (
                    <p className="rec-hint">
                      Click Convert to script to preview generated HTTP actions,
                      correlations, and credentials.
                    </p>
                  )}
                </div>
              ),
            },
            {
              id: "requests" as const,
              label: "Captured requests",
              hidden: !selectedSession,
              count: selectedSession ? proxySessionRequestCount : undefined,
              panel: selectedSession ? (
                <div className="rec-detail-section">
                  <h3 className="rec-section-title">
                    Request detail: {selectedSession.name}
                    <span className="rec-detail-count">
                      {proxySessionRequestCount} requests
                    </span>
                  </h3>
                  {selectedSessionWarnings.length > 0 && (
                    <ul
                      className="rec-session-warnings"
                      aria-label="Selected session warnings"
                    >
                      {selectedSessionWarnings.map((warning) => (
                        <li key={warning} className="rec-session-warning">
                          {warning}
                        </li>
                      ))}
                    </ul>
                  )}
                  <div ref={requestTableRef} className="rec-detail-table-wrap">
                    <table
                      className="rec-detail-table"
                      aria-label="Captured HTTP requests"
                    >
                      <thead>
                        <tr>
                          <th scope="col">#</th>
                          <th scope="col">Method</th>
                          <th scope="col">Path</th>
                          <th scope="col">Status</th>
                          <th scope="col">Time</th>
                          <th scope="col">Think</th>
                          <th scope="col">Type</th>
                          <th scope="col">Size</th>
                          <th scope="col">Use</th>
                        </tr>
                      </thead>
                      <tbody>
                        {virtualizeSelectedRequests &&
                          selectedRequestPaddingTop > 0 && (
                            <tr aria-hidden="true">
                              <td
                                aria-label="Virtualized rows omitted"
                                colSpan={9}
                                style={{
                                  height: selectedRequestPaddingTop,
                                  padding: 0,
                                  border: 0,
                                }}
                              />
                            </tr>
                          )}
                        {(virtualizeSelectedRequests
                          ? selectedRequestVirtualRows.map(
                              (item) => selectedRequests[item.index],
                            )
                          : selectedRequests
                        ).map((req) => {
                          const visibleLabel = `${req.step_name || req.path || ""}${req.query_string ? `?${req.query_string}` : ""}`;
                          return (
                            <tr
                              key={req.seq}
                              className={`${req.is_static ? "static" : ""} ${req.excluded ? "static" : ""} ${selectedRequest?.seq === req.seq ? "selected" : ""}`}
                            >
                              <td className="cell-mono">{req.seq}</td>
                              <td>
                                <span
                                  className={`rec-method ${req.method.toLowerCase()}`}
                                >
                                  {req.method}
                                </span>
                              </td>
                              <td className="cell-path" title={req.url}>
                                <button
                                  aria-label={
                                    visibleLabel
                                      ? `Select request ${req.seq} — ${visibleLabel}`
                                      : `Select request ${req.seq}`
                                  }
                                  type="button"
                                  className="rec-request-select"
                                  aria-pressed={selectedRequest?.seq === req.seq}
                                  onClick={() => {
                                    selectRequest(req);
                                    setDetailsFocusTrigger((count) => count + 1);
                                  }}
                                >
                                  {visibleLabel}
                                </button>
                              </td>
                              <td
                                className={
                                  req.status_code >= 400 ? "text-danger" : ""
                                }
                              >
                                {req.status_code}
                              </td>
                              <td className="cell-mono">
                                {req.response_time_ms.toFixed(0)}ms
                              </td>
                              <td className="cell-mono">
                                {req.think_time_ms > 0
                                  ? `${req.think_time_ms}ms`
                                  : "—"}
                              </td>
                              <td className="cell-muted">
                                {req.resource_type ||
                                  (req.content_type
                                    ? req.content_type.split(";")[0]
                                    : "—")}
                              </td>
                              <td className="cell-mono">
                                {(req.body_size_bytes || 0) +
                                  (req.response_body_size_bytes || 0)}
                                B
                                {req.body_truncated ||
                                req.response_body_truncated
                                  ? "*"
                                  : ""}
                              </td>
                              <td>
                                <button
                                  type="button"
                                  className="btn btn-sm btn-secondary"
                                  disabled={isRequestUpdating(
                                    selectedSession.id,
                                    req.seq,
                                  )}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    handleToggleRequestExcluded(
                                      selectedSession,
                                      req,
                                    );
                                  }}
                                >
                                  {req.excluded ? "Include" : "Exclude"}
                                </button>
                              </td>
                            </tr>
                          );
                        })}
                        {virtualizeSelectedRequests &&
                          selectedRequestPaddingBottom > 0 && (
                            <tr aria-hidden="true">
                              <td
                                aria-label="Virtualized rows omitted"
                                colSpan={9}
                                style={{
                                  height: selectedRequestPaddingBottom,
                                  padding: 0,
                                  border: 0,
                                }}
                              />
                            </tr>
                          )}
                      </tbody>
                    </table>
                  </div>
                  {selectedRequest && (
                    <div className="rec-request-editor">
                      <div className="rec-editor-header">
                        <div>
                          <span
                            className={`rec-method ${selectedRequest.method.toLowerCase()}`}
                          >
                            {selectedRequest.method}
                          </span>
                          <code>
                            {selectedRequest.path}
                            {selectedRequest.query_string
                              ? `?${selectedRequest.query_string}`
                              : ""}
                          </code>
                        </div>
                        <span className="cell-mono">#{selectedRequest.seq}</span>
                      </div>
                      <div className="rec-editor-grid">
                        <label className="rec-form-row">
                          <span className="rec-label">Step name</span>
                          <input
                            className="rec-input"
                            value={requestDraft.step_name}
                            onChange={(e) =>
                              setRequestDraft((prev) => ({
                                ...prev,
                                step_name: e.target.value,
                              }))
                            }
                            placeholder={`${selectedRequest.method} ${selectedRequest.path}`}
                          />
                        </label>
                        <label className="rec-form-row">
                          <span className="rec-label">Transaction</span>
                          <input
                            className="rec-input"
                            value={requestDraft.transaction_name}
                            onChange={(e) =>
                              setRequestDraft((prev) => ({
                                ...prev,
                                transaction_name: e.target.value,
                              }))
                            }
                            placeholder="e.g. Login, Browse Catalog, Checkout"
                          />
                        </label>
                        <label className="rec-form-row">
                          <span className="rec-label">Think time (ms)</span>
                          <input
                            className="rec-input"
                            type="number"
                            min="0"
                            value={requestDraft.think_time_ms}
                            onChange={(e) =>
                              setRequestDraft((prev) => ({
                                ...prev,
                                think_time_ms: Math.max(
                                  0,
                                  Number(e.target.value) || 0,
                                ),
                              }))
                            }
                          />
                        </label>
                        <label className="rec-editor-check">
                          <input
                            type="checkbox"
                            checked={!requestDraft.excluded}
                            onChange={(e) =>
                              setRequestDraft((prev) => ({
                                ...prev,
                                excluded: !e.target.checked,
                              }))
                            }
                          />
                          Use in generated script
                        </label>
                      </div>
                      <label className="rec-form-row">
                        <span className="rec-label">Note</span>
                        <textarea
                          className="rec-input rec-textarea"
                          value={requestDraft.note}
                          onChange={(e) =>
                            setRequestDraft((prev) => ({
                              ...prev,
                              note: e.target.value,
                            }))
                          }
                          placeholder="Capture intent, manual correlation notes, or cleanup reminders"
                        />
                      </label>
                      <div className="rec-editor-actions">
                        <button
                          className="btn btn-primary btn-sm"
                          onClick={handleSaveRequestDetails}
                          disabled={isRequestUpdating(
                            selectedSession.id,
                            selectedRequest.seq,
                          )}
                        >
                          Save request
                        </button>
                        <button
                          className="btn btn-secondary btn-sm"
                          onClick={() => selectRequest(null)}
                        >
                          Close
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              ) : null,
            },
            {
              id: "credentials" as const,
              label: "Credentials",
              count:
                proxyCredentialsBadgeCount > 0
                  ? proxyCredentialsBadgeCount
                  : undefined,
              panel: (
                <div className="rec-credentials-panel">
                  {hasConvertedDraft &&
                  convertResult &&
                  convertedSecretRequirements.length > 0 ? (
                    <SecretBindingReview
                      ref={convertedCredentialReviewRef}
                      requirements={convertedSecretRequirements}
                      reviewGeneration={convertedCredentialReviewIdentity}
                      projectId={activeProject?.id}
                      sourceSecretSessionId={
                        convertResult.source_secret_session_id
                      }
                      sourceSecretSessionExpiresAt={
                        convertResult.source_secret_session_expires_at
                      }
                      sourceMigrationAllowed={
                        convertResult.source_secret_migration_allowed
                      }
                      disabled={
                        convertedLockedByPending ||
                        Boolean(convertedImportDraftExpiry?.expired) ||
                        convertedSaveInProgress ||
                        convertedCredentialActionInProgress ||
                        convertedParameterizationApplying ||
                        hasSavedCredentialPreservingConverted
                      }
                      onApply={handleApplyConvertedSecretBindings}
                      onPreparedChange={handleConvertedPreparedSecretsChange}
                      onRequirementDestinationStateChange={
                        handleConvertedSecretDestStateChange
                      }
                      onProjectSecretsConfigured={
                        handleConvertedProjectSecretsConfigured
                      }
                      onSourceSessionSettled={(settledSessionId) => {
                        sourceSecretSessions.settle(
                          "converted",
                          activeProject?.id,
                          settledSessionId,
                        );
                      }}
                    />
                  ) : (
                    <p className="rec-hint">
                      {hasConvertedDraft
                        ? "No credentials were detected in this recording conversion."
                        : "Convert to script to inspect and bind credential requirements."}
                    </p>
                  )}
                  {hasConvertedDraft &&
                    convertedProjectSecretsConfiguredForReview && (
                      <div className="rec-feedback" role="status">
                        Project-secret values configured during this review remain
                        in Project secrets independently of script saving. If
                        script saving fails, retrying this save reuses those
                        configured values. Any atomic-save promise on this page
                        applies to scripts, not external secret-store writes.
                      </div>
                    )}
                </div>
              ),
            },
            {
              id: "data" as const,
              label: "Data & parameters",
              count:
                proxyDataParametersCount > 0
                  ? proxyDataParametersCount
                  : undefined,
              panel: (
                <div className="rec-data-panel">
                  {hasConvertedDraft &&
                    convertResult?.parameterization &&
                    (convertResult.parameterization.suggestions?.length || 0) >
                      0 &&
                    convertedReviewScript && (
                      <ParameterizationReview
                        ref={convertedParamReviewRef}
                        parameterization={convertResult.parameterization}
                        script={convertedReviewScript}
                        reviewGeneration={`${convertedParamResetEpoch}:${convertedReviewGeneration}:${activeProject?.id || ""}`}
                        disabled={
                          convertedLockedByPending ||
                          Boolean(convertedImportDraftExpiry?.expired) ||
                          convertedSaveInProgress ||
                          convertedCredentialActionInProgress ||
                          convertedParameterizationApplying ||
                          hasSavedCredentialPreservingConverted
                        }
                        onApplyingChange={updateConvertedParameterizationApplying}
                        onApplied={handleApplyConvertedParameterization}
                      />
                    )}
                  {hasConvertedDraft &&
                    normalizedProxyCorrelations.length > 0 && (
                      <div className="rec-correlations">
                        <h4 className="rec-subsection-title">
                          Auto-detected correlations (
                          {normalizedProxyCorrelations.length})
                        </h4>
                        <div className="rec-corr-list">
                          {normalizedProxyCorrelations.map((c, i) => {
                            const statusLabel = c.preApplied
                              ? "Auto-applied"
                              : c.reviewAction === "manual_review_required" ||
                                  Boolean(c.reviewAction)
                                ? "Manual review required"
                                : "Needs review";
                            const typeLabel = [c.extractType, c.source]
                              .filter(Boolean)
                              .join(" / ");
                            return (
                              <div key={i} className="rec-corr-item">
                                <div className="rec-corr-header">
                                  <code className="rec-corr-name">{`{{var.${c.name}}}`}</code>
                                  <span
                                    className={`rec-corr-status ${c.preApplied ? "rec-corr-status-applied" : "rec-corr-status-review"}`}
                                  >
                                    {statusLabel}
                                  </span>
                                  {confidenceTone(c.confidence) && (
                                    <span
                                      className={`rec-corr-confidence tone-${confidenceTone(c.confidence)}`}
                                      title={
                                        c.ruleId
                                          ? `rule: ${c.ruleId}`
                                          : undefined
                                      }
                                    >
                                      {Math.round(
                                        (c.confidence as number) * 100,
                                      )}
                                      % confidence
                                    </span>
                                  )}
                                  {typeLabel && (
                                    <span className="rec-corr-type">
                                      {typeLabel}
                                    </span>
                                  )}
                                </div>
                                {(c.foundInSeq !== undefined ||
                                  c.usedInSeqs.length > 0) && (
                                  <div className="rec-corr-detail">
                                    {c.foundInSeq !== undefined && (
                                      <span>
                                        Extracted from request #{c.foundInSeq}
                                      </span>
                                    )}
                                    {c.usedInSeqs.length > 0 && (
                                      <span>
                                        Used in #{c.usedInSeqs.join(", #")}
                                      </span>
                                    )}
                                  </div>
                                )}
                                {c.reasons.length > 0 && (
                                  <div className="rec-corr-reasons">
                                    Why: {c.reasons.join("; ")}
                                  </div>
                                )}
                                {c.sampleValue && (
                                  <div className="rec-corr-sample">
                                    Sample: <code>{c.sampleValue}</code>
                                  </div>
                                )}
                              </div>
                            );
                          })}
                        </div>
                      </div>
                    )}
                  {hasConvertedDraft &&
                    convertResult?.summary?.salesforce_review
                      ?.aura_outcomes && (
                      <AuraOutcomeReview
                        report={
                          convertResult.summary.salesforce_review.aura_outcomes
                        }
                        script={convertedReviewScript ?? undefined}
                      />
                    )}
                  {(!hasConvertedDraft ||
                    ((convertResult?.parameterization?.suggestions?.length ||
                      0) === 0 &&
                      normalizedProxyCorrelations.length === 0)) && (
                    <p className="rec-hint">
                      {hasConvertedDraft
                        ? "No parameterization suggestions or correlations were detected in this conversion."
                        : "Convert to script to review parameterization suggestions and correlations."}
                    </p>
                  )}
                </div>
              ),
            },
            {
              id: "diagnostics" as const,
              label: "Diagnostics",
              count:
                proxyDiagnosticsCount > 0 ? proxyDiagnosticsCount : undefined,
              panel: (
                <div className="rec-diagnostics-panel">
                  {selectedSessionWarnings.length > 0 && (
                    <ul
                      className="rec-session-warnings"
                      aria-label="Session diagnostics warnings"
                    >
                      {selectedSessionWarnings.map((warning) => (
                        <li key={warning} className="rec-session-warning">
                          {warning}
                        </li>
                      ))}
                    </ul>
                  )}
                  {activeConvertedWarnings.length > 0 && (
                    <div className="rec-warnings">
                      {activeConvertedWarnings.map((w, i) => (
                        <div key={i} className="rec-warning-item">
                          {sentenceCaseNote(w)}
                        </div>
                      ))}
                    </div>
                  )}
                  {(activeConvertedInfoNotes.length > 0 ||
                    activeRecordingNotes.length > 0) && (
                    <div
                      className="rec-notes"
                      role="group"
                      aria-label="Recording notes"
                    >
                      {activeConvertedInfoNotes.map((note, i) => (
                        <div key={`note-${i}`} className="rec-note-item">
                          {sentenceCaseNote(note)}
                        </div>
                      ))}
                      {activeRecordingNotes.map((note) => (
                        <div
                          key={`${note.code}-${note.location}`}
                          className="rec-note-item"
                        >
                          {note.element}
                          {note.location ? ` (${note.location})` : ""}:{" "}
                          {note.detail}
                        </div>
                      ))}
                    </div>
                  )}
                  {hasConvertedDraft &&
                    (convertResult?.unsupported_elements?.length ?? 0) > 0 && (
                      <div className="rec-warnings">
                        {convertResult!.unsupported_elements!.map((item, i) => (
                          <div key={i} className="rec-warning-item">
                            {typeof item === "string" ? item : String(item)}
                          </div>
                        ))}
                      </div>
                    )}
                  {proxyDiagnosticsCount === 0 && (
                    <p className="rec-hint">
                      No session warnings, protocol diagnostics, or unsupported
                      items reported.
                    </p>
                  )}
                </div>
              ),
            },
            {
              id: "salesforce" as const,
              label: "Salesforce HTTP draft",
              hidden: !hasSalesforceDraft,
              panel: (
                <div className="rec-salesforce-panel">
                  {hasSalesforceDraft && salesforceResult && salesforceScript && (
                    <>
                      <h3 className="rec-section-title">
                        Salesforce HTTP draft
                      </h3>
                      {salesforceResultStale && salesforceSourceMeta && (
                        <div
                          className="rec-feedback"
                          role="status"
                          data-testid="salesforce-conversion-stale"
                        >
                          Recorded requests changed since this conversion.
                          Refresh conversion before saving.{" "}
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            disabled={
                              salesforceLockedByPending ||
                              salesforceSaveInProgress ||
                              salesforceCredentialActionInProgress ||
                              salesforceParameterizationApplying
                            }
                            onClick={() => {
                              void handleReviewSalesforceSession(
                                resolveSessionForRefresh(salesforceSourceMeta),
                              );
                            }}
                          >
                            Refresh conversion
                          </button>
                        </div>
                      )}
                      {salesforceSecretRequirements.length > 0 && (
                        <SecretBindingReview
                          ref={salesforceCredentialReviewRef}
                          requirements={salesforceSecretRequirements}
                          reviewGeneration={salesforceCredentialReviewIdentity}
                          projectId={activeProject?.id}
                          sourceSecretSessionId={
                            salesforceResult.source_secret_session_id
                          }
                          sourceSecretSessionExpiresAt={
                            salesforceResult.source_secret_session_expires_at
                          }
                          sourceMigrationAllowed={
                            salesforceResult.source_secret_migration_allowed
                          }
                          disabled={
                            salesforceLockedByPending ||
                            Boolean(salesforceImportDraftExpiry?.expired) ||
                            salesforceSaveInProgress ||
                            salesforceCredentialActionInProgress ||
                            salesforceParameterizationApplying ||
                            hasSavedCredentialPreservingSalesforce
                          }
                          onApply={handleApplySalesforceSecretBindings}
                          onPreparedChange={
                            handleSalesforcePreparedSecretsChange
                          }
                          onRequirementDestinationStateChange={
                            handleSalesforceSecretDestStateChange
                          }
                          onProjectSecretsConfigured={
                            handleSalesforceProjectSecretsConfigured
                          }
                          onSourceSessionSettled={(settledSessionId) => {
                            sourceSecretSessions.settle(
                              "salesforce",
                              activeProject?.id,
                              settledSessionId,
                            );
                          }}
                        />
                      )}
                      {salesforceProjectSecretsConfiguredForReview && (
                        <div className="rec-feedback" role="status">
                          Project-secret values configured during this review
                          remain in Project secrets independently of script
                          saving. If script saving fails, retrying this save
                          reuses those configured values. Any atomic-save
                          promise on this page applies to scripts, not external
                          secret-store writes.
                        </div>
                      )}
                      {salesforceResult.parameterization &&
                        (salesforceResult.parameterization.suggestions?.length ||
                          0) > 0 && (
                          <ParameterizationReview
                            ref={salesforceParamReviewRef}
                            parameterization={salesforceResult.parameterization}
                            script={salesforceScript}
                            reviewGeneration={`${salesforceParamResetEpoch}:${salesforceReviewGeneration}:${activeProject?.id || ""}`}
                            disabled={
                              salesforceLockedByPending ||
                              Boolean(salesforceImportDraftExpiry?.expired) ||
                              salesforceSaveInProgress ||
                              salesforceCredentialActionInProgress ||
                              salesforceParameterizationApplying ||
                              hasSavedCredentialPreservingSalesforce
                            }
                            onApplyingChange={
                              updateSalesforceParameterizationApplying
                            }
                            onApplied={handleApplySalesforceParameterization}
                          />
                        )}
                      <div className="rec-result-summary">
                        <div className="rec-result-item">
                          <span className="rec-result-label">Script</span>
                          <span className="rec-result-value">
                            {salesforceScript.name}
                          </span>
                        </div>
                        <div className="rec-result-item">
                          <span className="rec-result-label">Protocol</span>
                          <span className="rec-result-value">
                            {salesforceScript.protocol}
                          </span>
                        </div>
                        <div className="rec-result-item">
                          <span className="rec-result-label">HAR coverage</span>
                          <span className="rec-result-value">
                            {Math.round(
                              salesforceResult.summary?.salesforce_review
                                ?.har_match_coverage?.coverage_pct || 0,
                            )}
                            %
                          </span>
                        </div>
                      </div>
                      <AuraOutcomeReview
                        report={
                          salesforceResult.summary?.salesforce_review
                            ?.aura_outcomes
                        }
                        script={salesforceScript}
                      />
                      <div className="rec-result-actions">
                        <button
                          className="btn btn-primary"
                          type="button"
                          onClick={() => {
                            void handleSaveSalesforceScript();
                          }}
                          disabled={
                            salesforceLockedByPending ||
                            salesforceResultStale ||
                            (!hasSavedCredentialPreservingSalesforce &&
                              ((!salesforceUncertainRetryPending &&
                                Boolean(
                                  salesforceImportDraftExpiry?.expired,
                                )) ||
                                !salesforceCredentialsValid)) ||
                            salesforceSaveInProgress ||
                            salesforceCredentialActionInProgress ||
                            salesforceParameterizationApplying
                          }
                        >
                          {salesforceSaveLabel}
                        </button>
                        {onEdit && (
                          <button
                            className="btn btn-secondary"
                            type="button"
                            onClick={() => {
                              void handleEditSalesforceScript();
                            }}
                            disabled={
                              salesforceLockedByPending ||
                              salesforceResultStale ||
                              (!hasSavedCredentialPreservingSalesforce &&
                                (salesforceImportDraftExpiry?.expired ||
                                  !salesforceCredentialsValid)) ||
                              salesforceSaveInProgress ||
                              salesforceCredentialActionInProgress ||
                              salesforceParameterizationApplying
                            }
                          >
                            {salesforceCredentialActionInProgress
                              ? "Preparing editor…"
                              : salesforceRequiresCredentialPreservingSave
                                ? "Save and open in Visual Editor"
                                : "Open in Visual Editor"}
                          </button>
                        )}
                      </div>
                      {salesforceImportDraftExpiry && (
                        <div
                          className={`rec-feedback ${salesforceImportDraftExpiry.expired ? "error" : ""}`}
                          role={
                            salesforceImportDraftExpiry.expired
                              ? "alert"
                              : "status"
                          }
                        >
                          {salesforceImportDraftExpiry.label}
                        </div>
                      )}
                      {(salesforceResult.warnings?.length || 0) > 0 && (
                        <div className="rec-warnings">
                          {salesforceResult.warnings
                            .slice(0, 4)
                            .map((warning, idx) => (
                              <div key={idx} className="rec-warning-item">
                                {warning}
                              </div>
                            ))}
                        </div>
                      )}
                    </>
                  )}
                </div>
              ),
            },
          ];

          const resolvedProxyReviewTab =
            !selectedSession && activeProxyReviewTab === "requests"
              ? hasSalesforceDraft && !hasConvertedDraft
                ? "salesforce"
                : "review"
              : activeProxyReviewTab;

          return (
            <div
              className="rec-proxy-review"
              ref={convertResultRef}
              hidden={
                recordingMode !== "proxy" || stage === "capture" || undefined
              }
            >
              <RecordingReviewWorkspace
                header={proxyReviewHeader}
                optionsStrip={proxyOptionsStrip}
                blockingNotice={
                  proxyBlockingCredentialCount > 0
                    ? {
                        count: proxyBlockingCredentialCount,
                        targetTabId: "credentials",
                      }
                    : salesforceCredentialsBlocked
                      ? {
                          count: Math.max(
                            1,
                            salesforceDeferredSecretCount ||
                              salesforceSecretRequirements.length,
                          ),
                          targetTabId: "salesforce",
                          label:
                            "Salesforce draft credential bindings need attention before saving.",
                        }
                      : null
                }
                tabs={proxyReviewTabs}
                activeTab={resolvedProxyReviewTab}
                onTabChange={setActiveProxyReviewTab}
                ariaLabel="HTTP proxy recording review"
                idPrefix={`proxy-review-${proxyReviewSession?.id || "draft"}`}
              />
            </div>
          );
        })()}
      {unappliedParamPrompt && (
        <UnappliedParameterizationModal
          count={unappliedParamPrompt.count}
          applying={unappliedParamPrompt.applying}
          error={unappliedParamPrompt.error}
          onApplyChanges={() => {
            void handleConfirmApplyUnappliedParam();
          }}
          onSaveWithoutApplying={handleSaveWithoutApplyingParam}
          onCancel={() => setUnappliedParamPrompt(null)}
        />
      )}
        </div>
        <LazyLoadBoundary title="The recording companion panel could not be loaded.">
          <Suspense fallback={null}>
            <RecordingRightRail
              recordingMode={recordingMode}
              stage={stage}
              detailsItem={activeDetailsItem}
              selectedHelpField={selectedHelpField}
              onClearHelpField={handleClearHelpField}
              detailsFocusTrigger={detailsFocusTrigger}
              helpFocusTrigger={helpFocusTrigger}
              collapsed={rightRailCollapsed}
              onToggleCollapsed={toggleRightRailCollapsed}
              recordingProfile={recordingProfile}
              profileIncludeHosts={profileIncludeHosts}
              profileExcludeHosts={profileExcludeHosts}
              formIncludeHosts={activeFormIncludeHosts}
              formExcludeHosts={activeFormExcludeHosts}
              browserAlsoCreateHTTP={Boolean(browserPanelSessionId) && browserConversionOptions.alsoCreateHTTP}
              browserHTTPScriptLevel={browserPanelSessionId ? browserConversionOptions.httpScriptLevel : undefined}
              scrubSensitive={scrubSensitive}
              captureCookies={
                recordingMode === "proxy"
                  ? captureCookies
                  : recordingMode === "device"
                    ? recordingProfile?.capture_cookies === true
                    : false
              }
              browserDisableQUIC={browserDisableQUIC}
              browserStorageStateName={browserStorageStateName}
              targetFolderName={targetFolderName}
            />
          </Suspense>
        </LazyLoadBoundary>
      </div>
    </div>
  );
}
