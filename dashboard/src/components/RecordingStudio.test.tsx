// @vitest-environment jsdom

import { act, Suspense, useEffect, useState } from "react";
import { createRoot, Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import RecordingStudio from "./RecordingStudio";
import type { WailsDesktopBridge } from "../desktop/desktopBridge";
import {
  useNavigationGuardRunner,
  useUnsavedWorkGuard,
} from "../hooks/NavigationGuardProvider";
import { NavigationGuardProvider } from "../hooks/NavigationGuardRoot";
import {
  buildMacOSRestoreProxyCommand,
  buildMacOSStartProxyCommand,
  buildWindowsRestoreProxyCommand,
  buildWindowsStartProxyCommand,
  recorderProxyHost,
  recorderProxyHostIsLocal,
  recorderProxyPort,
} from "./recordingProxyCommands";
(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

const {
  apiFetchMock,
  downloadBlobMock,
  hasDesktopApiCapabilityMock,
  saveApiResourceViaBridgeMock,
  startDesktopBrowserDownloadMock,
  deviceCaptureMockState,
} = vi.hoisted(() => ({
  apiFetchMock: vi.fn(),
  downloadBlobMock: vi.fn(),
  hasDesktopApiCapabilityMock: vi.fn(),
  saveApiResourceViaBridgeMock: vi.fn(),
  startDesktopBrowserDownloadMock: vi.fn(),
  deviceCaptureMockState: {
    setDirty: null as ((dirty: boolean) => void) | null,
    setStage: null as ((stage: "setup" | "capture" | "review") => void) | null,
    mounts: 0,
    unmounts: 0,
  },
}));

type BridgeWindow = typeof window & {
  go?: { main?: { App?: WailsDesktopBridge } };
};

const apiMock = {
  listRecordings: vi.fn(),
  getRecorderStatus: vi.fn(),
  getRecording: vi.fn(),
  previewRecordingConversion: vi.fn(),
  convertRecording: vi.fn(),
  applyImportParameterization: vi.fn(),
  importSalesforce: vi.fn(),
  applySecretBindings: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  createProjectSecrets: vi.fn(),
  migrateImportSecrets: vi.fn(),
  discardImportSecretSession: vi.fn(),
  createScript: vi.fn(),
  // Keyed creates reach the createScript mock; intent tests assert the key.
  createScriptKeyed: vi.fn(async (...args: [script: unknown, projectId?: string, folderId?: string | null, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScript(args[0], args[1], args[2]) })),
  commitGenericImportBatch: vi.fn(),
  startRecording: vi.fn(),
  stopRecording: vi.fn(),
  pauseRecording: vi.fn(),
  resumeRecording: vi.fn(),
  startRecordingTransaction: vi.fn(),
  endRecordingTransaction: vi.fn(),
  addRecordingNote: vi.fn(),
  deleteRecording: vi.fn(),
  updateRecordedRequest: vi.fn(),
  startBrowserRecording: vi.fn(),
  getBrowserRecording: vi.fn(),
  listBrowserRecordings: vi.fn(),
  deleteBrowserRecording: vi.fn(),
  stopBrowserRecording: vi.fn(),
  previewBrowserRecordingConversion: vi.fn(),
  convertBrowserRecording: vi.fn(),
  listBrowserRecorderDevices: vi.fn(),
  installBrowserRecorder: vi.fn(),
  suggestBrowserRecordingTransactions: vi.fn(),
  pairBrowserRecorderBridge: vi.fn(),
  verifyBrowserRecorderBridgeAgent: vi.fn(),
  getHealth: vi.fn(),
  clearBrowserRecorderBridge: vi.fn(),
  getBrowserRecorderBridgeStatus: vi.fn(),
  exportBrowserRecording: vi.fn(),
  saveBrowserRecordingStorageState: vi.fn(),
  listBrowserRecordingStorageStates: vi.fn(),
  getRecordingProfiles: vi.fn(),
  saveRecordingProfiles: vi.fn(),
  browserRecorderBridge: null as any,
  browserRecorderRequestScope: "api:http://127.0.0.1:3000",
};

const clipboardWriteMock = vi.fn();

vi.mock("../hooks/useApi", () => ({
  useApi: () => apiMock,
  useRecordingApi: () => apiMock,
}));

vi.mock("../hooks/apiClient", () => ({
  API_ORIGIN: "http://127.0.0.1:3000",
  DESKTOP_CAPABILITY_SESSION_KEY: "apexload.desktopCapability",
  apiFetch: apiFetchMock,
  hasDesktopApiCapability: () => hasDesktopApiCapabilityMock(),
  trimTrailingSlash: (value: string) => value.replace(/\/+$/, ""),
}));

// The device capture panel talks to the agent itself (its own test covers it).
vi.mock("./DeviceCapturePanel", () => ({
  default: function MockDeviceCapturePanel({
    scrubSensitive,
    recordingProfile,
    onStageChange,
  }: {
    scrubSensitive?: boolean;
    recordingProfile?: { name?: string; include_hosts?: string[] };
    onStageChange?: (stage: "setup" | "capture" | "review") => void;
  }) {
    const [dirty, setDirty] = useState(false);
    useEffect(() => {
      deviceCaptureMockState.mounts += 1;
      deviceCaptureMockState.setDirty = setDirty;
      deviceCaptureMockState.setStage = onStageChange ?? null;
      return () => {
        deviceCaptureMockState.unmounts += 1;
        if (deviceCaptureMockState.setDirty === setDirty) {
          deviceCaptureMockState.setDirty = null;
        }
        if (deviceCaptureMockState.setStage === (onStageChange ?? null)) {
          deviceCaptureMockState.setStage = null;
        }
      };
    }, [onStageChange]);
    useUnsavedWorkGuard(
      "DeviceCapturePanel",
      "Device capture review",
      dirty,
      () => setDirty(false),
    );
    return (
      <div
        data-testid="device-capture-panel"
        data-scrub-sensitive={String(Boolean(scrubSensitive))}
        data-profile-name={recordingProfile?.name ?? ""}
        data-profile-include-hosts={(recordingProfile?.include_hosts || []).join(",")}
        data-dirty={String(dirty)}
      />
    );
  },
}));

vi.mock("../utils/fileUtils", () => ({
  downloadBlob: downloadBlobMock,
  downloadFilenameFromDisposition: (_header: string | null, fallback: string) =>
    fallback,
}));

vi.mock("../desktop/desktopFiles", () => ({
  saveApiResourceViaBridge: (...args: unknown[]) =>
    saveApiResourceViaBridgeMock(...args),
  startDesktopBrowserDownload: (...args: unknown[]) =>
    startDesktopBrowserDownloadMock(...args),
}));

describe("RecordingStudio", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    window.sessionStorage.clear();
    window.localStorage.clear();
    apiFetchMock.mockReset();
    apiFetchMock.mockResolvedValue({
      ok: true,
      headers: new Headers({ "content-type": "application/octet-stream" }),
      blob: vi.fn().mockResolvedValue(new Blob(["certificate"])),
    });
    downloadBlobMock.mockReset();
    saveApiResourceViaBridgeMock.mockReset();
    saveApiResourceViaBridgeMock.mockResolvedValue("unavailable");
    startDesktopBrowserDownloadMock.mockReset();
    startDesktopBrowserDownloadMock.mockResolvedValue(undefined);
    hasDesktopApiCapabilityMock.mockReset();
    hasDesktopApiCapabilityMock.mockReturnValue(false);
    deviceCaptureMockState.setDirty = null;
    deviceCaptureMockState.setStage = null;
    deviceCaptureMockState.mounts = 0;
    deviceCaptureMockState.unmounts = 0;
    apiMock.browserRecorderBridge = null;
    apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    apiMock.getRecordingProfiles.mockReset();
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [], rules: [], updated_at: "2026-10-09T00:00:00Z" });
    apiMock.saveBrowserRecordingStorageState.mockReset();
    apiMock.saveBrowserRecordingStorageState.mockResolvedValue({});
    apiMock.listBrowserRecordingStorageStates.mockReset();
    apiMock.listBrowserRecordingStorageStates.mockResolvedValue({ states: [], count: 0 });
    clipboardWriteMock.mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: clipboardWriteMock },
    });

    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-1",
          name: "Checkout Capture",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          base_url: "https://shop.example.com",
          requests: [
            {
              seq: 1,
              timestamp: "2026-05-12T20:00:01Z",
              method: "GET",
              url: "https://shop.example.com/",
              path: "/",
              host: "shop.example.com",
              status_code: 200,
              response_time_ms: 123,
              content_type: "text/html",
              body: "",
              think_time_ms: 0,
              is_static: false,
            },
          ],
          filters: { exclude_static: true },
        },
      ],
    });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: true },
        active: null,
        install: { status: "idle" },
      },
    });
    apiMock.getRecording.mockResolvedValue(null);
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /" }],
      },
      correlations: [
        {
          name: "session_id",
          source: "response",
          expression: "$.sessionId",
          extract_type: "jsonpath",
          found_in_seq: 1,
          used_in_seqs: [2],
          sample_value: "abc123",
          rule_id: "json.session_id",
          confidence: 0.85,
          reasons: ["reused in a later request"],
        },
      ],
      warnings: ["review dynamic headers"],
      diagnostics: [
        {
          code: "origin_advertises_h3",
          element: "HTTP/3 advertisement",
          location: "https://shop.example.test",
          detail: "The origin advertises HTTP/3 (Alt-Svc), but no captured request used it. Its requests keep their captured HTTP version; moving the origin to auto+h3 is an explicit choice.",
          severity: "info",
        },
      ],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      stats: {},
      summary: {},
    });
    apiMock.convertRecording.mockResolvedValue({
      script: {
        id: "script-1",
        name: "Checkout Converted",
        protocol: "http",
        actions: [{ name: "01 - GET /" }],
      },
      correlations: [
        {
          name: "session_id",
          source: "response",
          expression: "$.sessionId",
          extract_type: "jsonpath",
          found_in_seq: 1,
          used_in_seqs: [2],
          sample_value: "abc123",
        },
      ],
      warnings: ["review dynamic headers"],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      stats: {},
      summary: {},
    });
    apiMock.importSalesforce.mockResolvedValue({
      scripts: [],
      script: {
        name: "Salesforce Capture HTTP",
        version: "1.0.0",
        protocol: "http",
        config: { base_url: "https://acme.my.salesforce.com" },
        actions: [
          {
            name: "Aura Bootstrap",
            type: "request",
            method: "POST",
            target: "/aura",
          },
        ],
      },
      warnings: ["Review Salesforce correlation extractors before approval."],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      secret_binding_requirements: [
        {
          id: "salesforce-session-token",
          path: "/actions/0/headers/Authorization",
          label: "Salesforce session token",
          context: "Aura Bootstrap",
          suggested_name: "SALESFORCE_SESSION_TOKEN",
          replacement: "Bearer {{secret.SALESFORCE_SESSION_TOKEN}}",
        },
      ],
      stats: { converted_actions: 1 },
      summary: {
        salesforce_review: {
          detected: true,
          har_match_coverage: {
            har_provided: true,
            imported_requests: 1,
            matched_requests: 1,
            coverage_pct: 100,
          },
        },
      },
    });
    apiMock.applySecretBindings.mockImplementation(
      async ({ script }: { script: Record<string, unknown> }) => ({
        script,
        secret_binding_requirements: [],
      }),
    );
    apiMock.getProjectSecretStatuses.mockResolvedValue({
      project_id: "proj-1",
      capabilities: {
        provider: "encrypted_database",
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
    });
    apiMock.createProjectSecrets.mockResolvedValue({
      project_id: "proj-1",
      secrets: [],
      count: 0,
    });
    apiMock.migrateImportSecrets.mockResolvedValue({
      project_id: "proj-1",
      secrets: [],
      count: 0,
    });
    apiMock.createScript.mockImplementation(
      async (script: {
        name?: string;
        protocol?: string;
        version?: string;
      }) => ({
        id: "script-1",
        name: script.name || "Saved Script",
        protocol: script.protocol || "http",
        version: script.version || "1.0.0",
        created_at: "2026-05-17T00:00:00Z",
      }),
    );
    apiMock.commitGenericImportBatch.mockImplementation(
      async (payload: {
        scripts: Array<{ name?: string; protocol?: string; version?: string; project_id?: string }>;
        folder_id?: string | null;
        source_recording_session_ids?: string[];
      }) => {
        const sourceRecordingSessionId = payload.source_recording_session_ids?.[0];
        const stored = sourceRecordingSessionId
          ? await apiMock.createScript(
              payload.scripts[0],
              payload.scripts[0]?.project_id,
              payload.folder_id ?? null,
              sourceRecordingSessionId,
            )
          : await apiMock.createScript(
              payload.scripts[0],
              payload.scripts[0]?.project_id,
              payload.folder_id ?? null,
            );
        return { scripts: [stored], count: 1 };
      },
    );
    apiMock.startBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-1",
        name: "Browser Recording",
        status: "recording",
        start_url: "https://app.example.com/login",
        capture_har: true,
        started_at: "2026-05-12T20:00:00Z",
        step_count: 0,
        navigation_count: 0,
        network_request_count: 0,
        websocket_count: 0,
        warning_count: 0,
        har_available: false,
      },
    });
    apiMock.listBrowserRecordings.mockResolvedValue({ sessions: [], count: 0 });
    apiMock.deleteBrowserRecording.mockResolvedValue({
      deleted: "brec-1",
      session: { id: "brec-1", name: "Browser Recording", status: "stopped" },
    });
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-1",
        name: "Browser Recording",
        status: "recording",
        start_url: "https://app.example.com/login",
        capture_har: true,
        started_at: "2026-05-12T20:00:00Z",
        step_count: 1,
        navigation_count: 1,
        network_request_count: 3,
        websocket_count: 0,
        warning_count: 0,
        har_available: false,
        steps: [
          {
            seq: 1,
            kind: "click",
            timestamp: "2026-05-12T20:00:02Z",
            url: "https://app.example.com/login",
          },
        ],
      },
    });
    apiMock.listBrowserRecorderDevices.mockResolvedValue({
      devices: [{ name: "iphone_15_pro", platform: "ios" }],
    });
    apiMock.installBrowserRecorder.mockResolvedValue({
      install: { status: "installing" },
    });
    apiMock.suggestBrowserRecordingTransactions.mockResolvedValue({
      suggestions: [],
    });
    apiMock.pairBrowserRecorderBridge.mockResolvedValue({
      origin: "http://127.0.0.1:49152",
      token: "tok",
      session_id: "ws-1",
      status: {
        availability: { available: true },
        api_origin: "http://127.0.0.1:49152",
        paired: true,
      },
    });
    apiMock.getHealth.mockResolvedValue({ status: "healthy", version: "1.4.0", commit: "abc1234", ws_clients: 0, test_count: 0 });
    apiMock.verifyBrowserRecorderBridgeAgent.mockResolvedValue({
      status: "healthy",
      version: "test",
    });
    apiMock.clearBrowserRecorderBridge.mockReset();
    apiMock.getBrowserRecorderBridgeStatus.mockResolvedValue({
      bridge: {
        availability: { available: true },
        api_origin: "http://127.0.0.1:49152",
        paired: true,
        active: null,
      },
    });
    apiMock.exportBrowserRecording.mockResolvedValue({
      ok: true,
      blob: vi.fn().mockResolvedValue(new Blob(['{"log":{}}'])),
    });
    apiMock.browserRecorderBridge = null;
    vi.spyOn(window, "open").mockImplementation(() => null);
  });

  afterEach(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
    window.localStorage.clear();
    delete (window as BridgeWindow).go;
    vi.clearAllMocks();
  });

  it("renders an optional page header Back action", async () => {
    const onClose = vi.fn();

    await act(async () => {
      root.render(<RecordingStudio onClose={onClose} />);
    });

    const backButtons = Array.from(
      container.querySelectorAll(".page-header button"),
    ).filter((button) => button.textContent?.trim() === "Back");
    expect(backButtons).toHaveLength(1);

    await act(async () => {
      backButtons[0]?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("builds macOS proxy shortcuts that save and restore the selected service", () => {
    const startCommand = buildMacOSStartProxyCommand(
      "9090",
      `USB Bob's LAN`,
      "controller.example.com",
    );
    const authenticatedCommand = buildMacOSStartProxyCommand(
      "9090",
      "Wi-Fi",
      "localhost",
      `secret'password`,
    );
    const restoreCommand = buildMacOSRestoreProxyCommand(
      `USB Bob's LAN`,
      "localhost",
      "9090",
      `secret'password`,
    );

    expect(recorderProxyPort("127.0.0.1:9090")).toBe("9090");
    expect(recorderProxyPort("bad-port")).toBe("8081");
    expect(recorderProxyHost(":8081", "https://controller.example.com")).toBe(
      "controller.example.com",
    );
    // The controller's loopback is not the workstation's: a remote dashboard
    // keeps the literal address, a local one names localhost.
    expect(
      recorderProxyHost("127.0.0.1:8081", "https://controller.example.com"),
    ).toBe("127.0.0.1");
    expect(recorderProxyHost("127.0.0.1:8081", "http://127.0.0.1:8080")).toBe(
      "localhost",
    );
    expect(recorderProxyHostIsLocal("controller.example.com")).toBe(false);
    expect(recorderProxyHostIsLocal("localhost")).toBe(true);
    expect(startCommand).toContain(`SERVICE='USB Bob'\\''s LAN'`);
    expect(startCommand).toContain(`PROXY_HOST='controller.example.com'`);
    expect(startCommand).toContain(`PROXY_PORT='9090'`);
    expect(startCommand).toMatch(/^\(\nset -e\n/);
    expect(restoreCommand).toMatch(/^\(\nset -e\n/);
    expect(startCommand).toContain(
      `Library/Application Support/APEX Load/recorder-proxy-state`,
    );
    expect(restoreCommand).toContain(
      `Library/Application Support/APEX Load/recorder-proxy-state`,
    );
    expect(startCommand).not.toContain("TMPDIR");
    expect(restoreCommand).not.toContain("TMPDIR");
    expect(startCommand).toContain(`/usr/bin/shasum -a 256`);
    expect(restoreCommand).toContain(`/usr/bin/shasum -a 256`);
    expect(startCommand).toContain(`exec 9>"$LOCK_FILE"`);
    expect(restoreCommand).toContain(`exec 9>"$LOCK_FILE"`);
    expect(startCommand).toContain(`/usr/bin/lockf -s -t 0 9`);
    expect(restoreCommand).toContain(`/usr/bin/lockf -s -t 0 9`);
    expect(startCommand).not.toContain(`mkdir "$LOCK_DIR"`);
    expect(restoreCommand).not.toContain(`mkdir "$LOCK_DIR"`);
    expect(startCommand).not.toContain(`tr -c 'A-Za-z0-9._-'`);
    expect(startCommand).toContain(`chmod 700 "$STATE_DIR"`);
    expect(startCommand).toContain('networksetup -getwebproxy "$SERVICE"');
    expect(startCommand).toContain(
      'if [ -e "$STATE_HTTP" ] || [ -e "$STATE_HTTPS" ]; then',
    );
    expect(startCommand).toContain(
      "Preserving the existing original proxy backup",
    );
    expect(startCommand).toContain(
      "The macOS proxy state contains an authenticated proxy",
    );
    expect(startCommand).toContain(
      "macOS does not expose arbitrary proxy credentials needed for a safe automatic restore",
    );
    expect(startCommand.indexOf('if [ -e "$STATE_HTTP" ]')).toBeLessThan(
      startCommand.lastIndexOf('networksetup -getwebproxy "$SERVICE"'),
    );
    expect(
      startCommand.indexOf(
        'preflight_proxy_state_pair "$STATE_HTTP" "$STATE_HTTPS"',
      ),
    ).toBeLessThan(
      startCommand.indexOf('networksetup -setwebproxy "$SERVICE"'),
    );
    expect(startCommand).toContain(
      'networksetup -setsecurewebproxystate "$SERVICE" on',
    );
    expect(startCommand).toContain(
      "and rolling back the partial update also failed",
    );
    expect(authenticatedCommand).toContain(`PROXY_USER='apexload'`);
    expect(authenticatedCommand).toContain(
      `PROXY_PASSWORD='secret'\\''password'`,
    );
    expect(authenticatedCommand).toContain(
      'networksetup -setwebproxy "$SERVICE" "$PROXY_HOST" "$PROXY_PORT" on "$PROXY_USER" "$PROXY_PASSWORD"',
    );
    expect(restoreCommand).toContain(`SERVICE='USB Bob'\\''s LAN'`);
    expect(restoreCommand).toContain(`PROXY_HOST='localhost'`);
    expect(restoreCommand).toContain(`PROXY_PORT='9090'`);
    expect(restoreCommand).toContain(`PROXY_PASSWORD='secret'\\''password'`);
    expect(restoreCommand).toContain(
      `preflight_expected_apex_proxy_state_pair "$ROLLBACK_HTTP" "$ROLLBACK_HTTPS"`,
    );
    expect(restoreCommand).toContain(
      'networksetup "$APPLY_STATE_CMD" "$SERVICE" off',
    );
    expect(restoreCommand).toContain(
      'networksetup "$APPLY_SET_CMD" "$SERVICE" "$APPLY_SERVER" "$APPLY_PORT" off',
    );
    expect(restoreCommand).toContain(
      'networksetup "$APPLY_SET_CMD" "$SERVICE" "" 0 off',
    );
    expect(restoreCommand).toContain(
      'verify_proxy_state_pair "$STATE_HTTP" "$STATE_HTTPS" "$VERIFY_HTTP" "$VERIFY_HTTPS"',
    );
    expect(
      restoreCommand.indexOf('networksetup "$APPLY_SET_CMD"'),
    ).toBeLessThan(restoreCommand.indexOf('networksetup "$APPLY_STATE_CMD"'));
    expect(restoreCommand).toContain(
      "The macOS proxy state contains an authenticated proxy",
    );
    expect(restoreCommand).toContain(
      "and rolling back the partial update also failed",
    );
    expect(
      restoreCommand.indexOf(
        'preflight_proxy_state_pair "$STATE_HTTP" "$STATE_HTTPS"',
      ),
    ).toBeLessThan(
      restoreCommand.indexOf(
        'apply_validated_proxy_state_pair "$TARGET_HTTP_ENABLED" "$TARGET_HTTP_SERVER"',
      ),
    );
    expect(restoreCommand).toContain('rm -f "$STATE_HTTP" "$STATE_HTTPS"');
    expect(
      restoreCommand.lastIndexOf(
        'apply_validated_proxy_state_pair "$TARGET_HTTP_ENABLED" "$TARGET_HTTP_SERVER"',
      ),
    ).toBeLessThan(
      restoreCommand.indexOf('rm -f "$STATE_HTTP" "$STATE_HTTPS"'),
    );
    expect(startCommand).toContain(`trap 'exit 1' HUP INT TERM`);
    expect(restoreCommand).toContain(`trap 'exit 1' HUP INT TERM`);
    expect(startCommand).toContain(
      `trap handle_proxy_start_signal HUP INT TERM`,
    );
    expect(restoreCommand).toContain(
      `trap handle_proxy_restore_signal HUP INT TERM`,
    );
  });

  it("shows the protected desktop proxy credentials and lets the user copy the password", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:49161",
      proxy_auth_token: "per-launch-proxy-secret",
      ca_cert_path: "private/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: true },
        active: null,
        install: { status: "idle" },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);
    expect(container.textContent).not.toContain("per-launch-proxy-secret");
    expect(
      container.querySelector('[data-testid="proxy-auth-password"]')?.textContent,
    ).toContain("••••••••");
    expect(container.textContent).toContain("username apexload");
    const copy = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Copy password",
    );
    await act(async () => copy?.click());
    expect(clipboardWriteMock).toHaveBeenCalledWith("per-launch-proxy-secret");

    const toggle = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Show password",
    );
    expect(toggle).toBeDefined();
    expect(toggle?.getAttribute("aria-pressed")).toBe("false");
    await act(async () => toggle?.click());
    expect(toggle?.getAttribute("aria-pressed")).toBe("true");
    expect(toggle?.textContent?.trim()).toBe("Hide password");
    expect(
      container.querySelector('[data-testid="proxy-auth-password"]')?.textContent,
    ).toBe("per-launch-proxy-secret");
    const preview = container.querySelector(".rec-script-preview pre");
    expect(preview?.textContent).toContain("PROXY_PASSWORD='••••••••'");
    expect(preview?.textContent).not.toContain("per-launch-proxy-secret");
  });

  it("builds Windows 11 proxy shortcuts that save and restore per-user proxy settings", () => {
    const startCommand = buildWindowsStartProxyCommand(
      "9090",
      "controller.example.com",
    );
    const restoreCommand = buildWindowsRestoreProxyCommand(
      "9090",
      "controller.example.com",
    );
    const fallbackStartCommand = buildWindowsStartProxyCommand("not-a-port");

    expect(startCommand).toContain(`$proxyHost = 'controller.example.com'`);
    expect(startCommand).toContain(`$proxyPort = '9090'`);
    expect(startCommand).toContain(
      `$proxyServer = 'http={0}:{1};https={0}:{1}' -f $proxyHost, $proxyPort`,
    );
    expect(startCommand).toContain(
      `$settingsPath = 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings'`,
    );
    expect(startCommand).toContain(
      `[Environment+SpecialFolder]::LocalApplicationData`,
    );
    expect(restoreCommand).toContain(
      `[Environment+SpecialFolder]::LocalApplicationData`,
    );
    expect(restoreCommand).toContain(`$proxyHost = 'controller.example.com'`);
    expect(restoreCommand).toContain(`$proxyPort = '9090'`);
    expect(startCommand).toContain(`'APEX Load\\recorder-proxy-state'`);
    expect(startCommand).not.toContain(`$env:TEMP`);
    expect(restoreCommand).not.toContain(`$env:TEMP`);
    expect(startCommand).toContain(
      `Get-ItemProperty -LiteralPath $settingsPath -Name $Name`,
    );
    expect(startCommand).toContain(`$key.GetValueNames() -contains $Name`);
    expect(startCommand).toContain(
      `if (!(Test-Path -LiteralPath $statePath)) {`,
    );
    expect(startCommand).toContain(
      `Preserving the existing original proxy backup at {0}.`,
    );
    expect(
      startCommand.indexOf(`Test-Path -LiteralPath $statePath`),
    ).toBeLessThan(
      startCommand.indexOf(
        `[System.IO.File]::Move($stateTempPath, $statePath)`,
      ),
    );
    expect(startCommand).toContain(`[System.IO.FileShare]::None`);
    expect(restoreCommand).toContain(`[System.IO.FileShare]::None`);
    expect(startCommand).toContain(
      `if ($backupAlreadyPresent) { Assert-CurrentApexProxyState -SavedOriginal $savedOriginal }`,
    );
    expect(restoreCommand).toContain(
      `Assert-CurrentApexProxyState -SavedOriginal $state`,
    );
    expect(restoreCommand).toContain(
      `current Windows proxy state does not exactly match the active APEX Load proxy transaction`,
    );
    expect(restoreCommand).toContain(
      `$currentProxyOverride = Get-ProxyRegistryValue 'ProxyOverride'`,
    );
    expect(restoreCommand).toContain(`$null -eq $SavedOriginal.ProxyOverride`);
    expect(restoreCommand).toContain(
      `$currentProxyOverride -ceq [string]$SavedOriginal.ProxyOverride`,
    );
    expect(startCommand).toContain(`$stateStream.Flush($true)`);
    expect(startCommand).toContain(
      `[System.IO.File]::Move($stateTempPath, $statePath)`,
    );
    expect(startCommand).not.toContain(`Set-Content -Path $statePath`);
    expect(startCommand).toContain(
      `$savedOriginal = Read-SavedProxyState $statePath`,
    );
    expect(restoreCommand).toContain(
      `$state = Read-SavedProxyState $statePath`,
    );
    expect(startCommand).toContain(
      `saved APEX Load Windows proxy state is corrupt or incomplete`,
    );
    expect(startCommand).toContain(
      `New-ItemProperty -Path $settingsPath -Name ProxyEnable -PropertyType DWord -Value 1 -Force`,
    );
    expect(startCommand).toContain(`$rollbackState = [pscustomobject]@{`);
    expect(startCommand).toContain(
      `$null = Assert-SavedProxyState -Saved $rollbackState`,
    );
    expect(
      startCommand.indexOf(`$rollbackState = [pscustomobject]@{`),
    ).toBeLessThan(
      startCommand.indexOf(
        `  New-ItemProperty -Path $settingsPath -Name ProxyEnable -PropertyType DWord -Value 1 -Force`,
      ),
    );
    expect(
      startCommand.lastIndexOf(
        `Restore-ProxyRegistryState -SavedState $rollbackState`,
      ),
    ).toBeGreaterThan(
      startCommand.indexOf(
        `  New-ItemProperty -Path $settingsPath -Name ProxyEnable -PropertyType DWord -Value 1 -Force`,
      ),
    );
    expect(startCommand).toContain(
      `Setting the APEX Load Windows proxy failed and rolling back the partial registry update also failed`,
    );
    expect(startCommand).toContain(
      `Remove-ItemProperty -LiteralPath $settingsPath -Name AutoConfigURL -ErrorAction Stop`,
    );
    expect(startCommand).toContain("Notify-ProxySettingsChanged");
    expect(startCommand).toContain(`$sendResult = $native::SendMessageTimeout`);
    expect(startCommand).toContain(
      `[Runtime.InteropServices.Marshal]::GetLastWin32Error()`,
    );
    expect(startCommand).toContain(
      `Windows did not acknowledge the proxy settings change notification`,
    );
    expect(fallbackStartCommand).toContain(`$proxyPort = '8081'`);
    expect(restoreCommand).toContain(
      `Get-Content -LiteralPath $Path -Raw -ErrorAction Stop | ConvertFrom-Json -ErrorAction Stop`,
    );
    expect(restoreCommand).toContain(
      `Restore-DwordRegistryValue -Name ProxyEnable`,
    );
    expect(restoreCommand).toContain(
      `Restore-DwordRegistryValue -Name AutoDetect`,
    );
    expect(restoreCommand).toContain(
      `if (Has-SavedValue -SavedState $SavedState -Name $Name) {`,
    );
    expect(restoreCommand).toContain(`Remove-ProxyRegistryValue $Name`);
    expect(restoreCommand).toContain(
      `Remove-ItemProperty -LiteralPath $settingsPath -Name $Name -ErrorAction Stop`,
    );
    expect(restoreCommand).not.toContain(`DefaultValue`);
    expect(restoreCommand).not.toContain(
      `[string]::IsNullOrWhiteSpace([string]$state.$Name)`,
    );
    expect(restoreCommand).toContain(
      `Restore-StringRegistryValue -Name ProxyServer`,
    );
    expect(restoreCommand).toContain(
      `Restore-StringRegistryValue -Name AutoConfigURL`,
    );
    expect(restoreCommand).toContain(
      `Remove-Item -LiteralPath $statePath -ErrorAction Stop`,
    );
    expect(startCommand).toContain(
      `$null = Assert-SavedProxyState -Saved $snapshot`,
    );
    expect(restoreCommand).toContain(
      `$Saved -isnot [System.Management.Automation.PSCustomObject]`,
    );
    expect(restoreCommand).toContain(`$actual -cnotcontains $name`);
    expect(restoreCommand).toContain(
      `($value -isnot [int]) -and ($value -isnot [long])`,
    );
    expect(restoreCommand).toContain(
      `[long]$value -lt 0 -or [long]$value -gt 1`,
    );
    expect(restoreCommand).toContain(`$value -isnot [string]`);
    expect(
      restoreCommand.indexOf(`$state = Read-SavedProxyState $statePath`),
    ).toBeLessThan(
      restoreCommand.indexOf(`$rollbackState = [pscustomobject]@{`),
    );
    expect(
      restoreCommand.indexOf(`$rollbackState = [pscustomobject]@{`),
    ).toBeLessThan(
      restoreCommand.indexOf(`Restore-ProxyRegistryState -SavedState $state`),
    );
    expect(restoreCommand).toContain(
      `Restore-ProxyRegistryState -SavedState $rollbackState`,
    );
    expect(
      restoreCommand.indexOf(
        `Restore-ProxyRegistryState -SavedState $rollbackState`,
      ),
    ).toBeLessThan(restoreCommand.indexOf(`throw $restoreFailure`));
    expect(restoreCommand.indexOf(`throw $restoreFailure`)).toBeLessThan(
      restoreCommand.indexOf(
        `Remove-Item -LiteralPath $statePath -ErrorAction Stop`,
      ),
    );
  });

  it("renders corrected CA installation and trust instructions", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    expect(container.textContent).toContain(
      "Install and trust the APEX Load CA certificate for SSL/TLS",
    );
    expect(container.textContent).toContain("ERR_CERT_AUTHORITY_INVALID");
    expect(container.textContent).toContain("Download CA certificate (.crt)");
    expect(container.textContent).not.toContain(
      "Download CA certificate (.pem)",
    );
    expect(container.textContent).toContain("import into your login keychain");
    expect(container.textContent).toContain("Secure Sockets Layer (SSL)");
    expect(container.textContent).toContain("Always Trust");
    expect(container.textContent).toContain(
      "Trusted Root Certification Authorities",
    );
    expect(container.textContent).toContain("Current User");
    expect(container.textContent).toContain(
      "same per-user trust store when recording is finished",
    );
    expect(container.textContent).toContain("administrator-only exception");
    expect(container.textContent).not.toContain("Local Machine → place it");
    expect(container.textContent).not.toContain(
      "Trust this CA to identify websites",
    );
    expect(container.textContent).not.toContain(
      "browser or distro trust store",
    );
    expect(container.textContent).toContain("remove older");

    const formatToggle = container.querySelector(
      ".rec-certificate-format-toggle",
    );
    expect(formatToggle).toBeDefined();
    const crtButton = Array.from(
      formatToggle?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "CRT");
    const pemButton = Array.from(
      formatToggle?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "PEM");
    expect(crtButton?.getAttribute("aria-pressed")).toBe("true");
    expect(pemButton?.getAttribute("aria-pressed")).toBe("false");
  });

  it("switches Step 1 certificate guidance to PEM format", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const formatToggle = container.querySelector(
      ".rec-certificate-format-toggle",
    );
    const crtButton = Array.from(
      formatToggle?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "CRT");
    const pemButton = Array.from(
      formatToggle?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "PEM");
    expect(crtButton).toBeDefined();
    expect(pemButton).toBeTruthy();
    if (!pemButton) return;

    await act(async () => {
      pemButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(crtButton?.getAttribute("aria-pressed")).toBe("false");
    expect(pemButton.getAttribute("aria-pressed")).toBe("true");
    expect(container.textContent).toContain("Download CA certificate (.pem)");
    expect(container.textContent).not.toContain(
      "Download CA certificate (.crt)",
    );
    expect(container.textContent).toContain(
      "Trust this CA to identify websites",
    );
    expect(container.textContent).toContain("browser/profile trust store");
    expect(container.textContent).not.toContain(
      "import into your login keychain",
    );
    expect(container.textContent).not.toContain(
      "Trusted Root Certification Authorities",
    );
    expect(container.textContent).toContain("remove older");
  });

  it("downloads the selected Step 1 certificate format", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const crtDownload = Array.from(container.querySelectorAll("button")).find(
      (button) =>
        button.textContent?.trim() === "Download CA certificate (.crt)",
    );
    expect(crtDownload).toBeTruthy();
    if (!crtDownload) return;

    await act(async () => {
      crtDownload.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiFetchMock).toHaveBeenCalledTimes(1);
    expect(apiFetchMock).toHaveBeenLastCalledWith("/recorder/ca.pem");
    expect(downloadBlobMock).toHaveBeenCalledTimes(1);
    expect(downloadBlobMock).toHaveBeenLastCalledWith(
      expect.any(Blob),
      "apexload-ca.crt",
    );

    const formatToggle = container.querySelector(
      ".rec-certificate-format-toggle",
    );
    const pemButton = Array.from(
      formatToggle?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "PEM");
    expect(pemButton).toBeTruthy();
    if (!pemButton) return;

    await act(async () => {
      pemButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    const pemDownload = Array.from(container.querySelectorAll("button")).find(
      (button) =>
        button.textContent?.trim() === "Download CA certificate (.pem)",
    );
    expect(pemDownload).toBeTruthy();
    if (!pemDownload) return;

    await act(async () => {
      pemDownload.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiFetchMock).toHaveBeenCalledTimes(2);
    expect(apiFetchMock).toHaveBeenLastCalledWith(
      "/recorder/ca.pem?format=pem",
    );
    expect(downloadBlobMock).toHaveBeenCalledTimes(2);
    expect(downloadBlobMock).toHaveBeenLastCalledWith(
      expect.any(Blob),
      "apexload-ca.pem",
    );
  });

  it("reviews a recording conversion and saves it through the shared script flow", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    let resolveSave: ((value: unknown) => void) | undefined;
    apiMock.createScript.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSave = resolve;
      }),
    );

    await act(async () => {
      root.render(<RecordingStudio onImported={onImported} onEdit={onEdit} />);
    });

    await flushPromises();
    await openProxyAdvanced(container);

    expect(container.textContent).toContain("Recent recordings");
    expect(container.textContent).toContain("Checkout Capture");

    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    expect(reviewButton).toBeTruthy();
    if (!reviewButton) {
      return;
    }

    await act(async () => {
      reviewButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    await flushPromises();

    expect(apiMock.previewRecordingConversion).toHaveBeenCalledWith(
      "rec-1",
      "Checkout Capture",
      false,
      { http_version_mode: "upgrade" },
    );
    expect(container.textContent).toContain(
      'Converted "Checkout Capture": 1 step, 1 correlation. Review them below, then save.',
    );
    expect(container.textContent).toContain("Review the converted script");
    expect(container.textContent).toContain("Checkout Preview");
    // The review lists the steps before anything is saved, and no preview ID.
    const steps = container.querySelector('[aria-label="Converted steps"]');
    expect(steps?.querySelectorAll("tbody tr")).toHaveLength(1);
    expect(steps?.textContent).toContain("01 - GET /");
    expect(container.textContent).not.toContain("Script ID");
    expect(container.querySelector(".rec-warnings")?.textContent).toContain("Review dynamic headers");
    const notes = container.querySelector('[aria-label="Recording notes"]');
    expect(notes?.textContent).toContain(
      "HTTP/3 advertisement (https://shop.example.test): The origin advertises HTTP/3 (Alt-Svc), but no captured request used it.",
    );
    expect(container.querySelector(".rec-warnings")?.textContent).not.toContain("HTTP/3");
    expect(container.textContent).toContain("{{var.session_id}}");
    expect(container.textContent).toContain("85% confidence");
    expect(container.textContent).toContain("reused in a later request");
    expect(container.textContent).toContain("Save to script library");
    expect(container.textContent).toContain("Open in Visual Editor");

    const editButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Open in Visual Editor",
    );
    expect(editButton).toBeTruthy();
    if (!editButton) {
      return;
    }

    await act(async () => {
      editButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    expect(onEdit).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Checkout Preview",
        protocol: "http",
        metadata: expect.objectContaining({
          import: expect.objectContaining({
            source: "recorder",
            preserved: expect.objectContaining({
              correlation_suggestions: [
                expect.objectContaining({
                  name: "session_id",
                  found_at: "Request 1",
                  used_at: ["Request 2"],
                }),
              ],
            }),
          }),
        }),
      }),
    );

    const saveButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Save to script library",
    );
    expect(saveButton).toBeTruthy();
    if (!saveButton) {
      return;
    }

    act(() => {
      saveButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      saveButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.createScript).toHaveBeenCalledTimes(1);
    const pendingSave = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Saving…");
    expect(pendingSave?.disabled).toBe(true);
    const parameterizeInputs = container.querySelector<HTMLInputElement>(
      ".rec-proxy-review .rec-checkbox-row input[type='checkbox']",
    );
    expect(parameterizeInputs?.disabled).toBe(true);
    expect(reviewButton.disabled).toBe(true);
    await act(async () => {
      resolveSave?.({
        id: "script-1",
        name: "Checkout Preview",
        protocol: "http",
        version: "1.0.0",
        created_at: "2026-05-17T00:00:00Z",
      });
      await Promise.resolve();
    });
    await flushPromises();

    expect(apiMock.convertRecording).not.toHaveBeenCalled();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ name: "Checkout Preview" })],
        folder_id: null,
        operation_id: expect.stringMatching(/^recording-proxy-import-/),
        source_profile: "recorder",
        source_recording_session_ids: ["rec-1"],
      }),
    );
    expect(onImported).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ id: "script-1" })],
      }),
    );
    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Checkout Preview",
        protocol: "http",
        metadata: expect.objectContaining({
          import: expect.objectContaining({
            source: "recorder",
          }),
        }),
      }),
      undefined,
      null,
      "rec-1",
    );
    expect(container.textContent).toContain(
      'Script "Checkout Preview" created with 1 correlations detected',
    );
    expect(onImported).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [
          expect.objectContaining({
            name: "Checkout Preview",
            protocol: "http",
          }),
        ],
      }),
    );
  });

  it("applies recording parameterization to the draft that is saved", async () => {
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Parameterized Recording",
        version: "1.0.0",
        protocol: "http",
        actions: [
          {
            name: "Get Order",
            type: "request",
            method: "GET",
            target: "/orders?customer_id=42",
          },
        ],
      },
      correlations: [],
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      stats: {},
      summary: {},
      parameterization: {
        suggestions: [
          {
            id: "pz_recording_customer",
            kind: "data_param",
            var_name: "customer_id",
            replacement: "{{var.customer_id}}",
            sample_value: "42",
            confidence: 0.9,
            rule_id: "test.recording.customer",
            rationale: "Customer id should vary by virtual user",
            auto_apply: true,
            high_risk: false,
            locations: [
              {
                section: "actions",
                action_index: 0,
                action_name: "Get Order",
                field: "target",
              },
            ],
          },
        ],
        summary: {
          total: 1,
          by_kind: { data_param: 1 },
          auto_apply_count: 1,
          review_count: 0,
          high_risk_count: 0,
          pre_applied_count: 0,
        },
      },
    });
    apiMock.applyImportParameterization.mockResolvedValueOnce({
      script: {
        name: "Parameterized Recording",
        version: "1.0.0",
        protocol: "http",
        actions: [
          {
            name: "Get Order",
            type: "request",
            method: "GET",
            target: "/orders?customer_id={{var.customer_id}}",
          },
        ],
      },
      diffs: [
        {
          kind: "value_replaced",
          path: "/actions/0/target",
          suggestion_id: "pz_recording_customer",
        },
      ],
      applied_count: 1,
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Convert to script");
    await act(async () => reviewButton?.click());
    await flushPromises();

    await openProxyTab(container, "Data & parameters");
    expect(container.querySelector(".rec-proxy-review .rec-data-panel")?.textContent).toContain("Parameterization review (1)");
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(".rec-proxy-review .rec-data-panel .paramize-review-header button")
        ?.click();
      await Promise.resolve();
      await Promise.resolve();
    });
    const saveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Save to script library");
    await act(async () => {
      saveButton?.click();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(apiMock.applyImportParameterization).toHaveBeenCalledWith(
      expect.objectContaining({
        selected_ids: ["pz_recording_customer"],
      }),
    );
    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({
        actions: [
          expect.objectContaining({
            target: "/orders?customer_id={{var.customer_id}}",
          }),
        ],
      }),
      undefined,
      null,
      "rec-1",
    );
  });

  it("shows recorder credentials and saves safe references while values are deferred", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const maskedScript = {
      name: "Credential Preview",
      version: "1.0.0",
      protocol: "http",
      project_id: "proj-1",
      config: { base_url: "https://shop.example.com" },
      actions: [
        {
          name: "Login",
          type: "request",
          method: "POST",
          target: "/login",
          headers: { Authorization: "Bearer [REDACTED]" },
        },
      ],
    };
    const safeScript = {
      ...maskedScript,
      actions: [
        {
          ...maskedScript.actions[0],
          headers: { Authorization: "Bearer {{secret.LOGIN_TOKEN}}" },
        },
      ],
    };
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: maskedScript,
      scripts: [maskedScript],
      correlations: [],
      warnings: [],
      secret_binding_requirements: [
        {
          id: "login-token",
          path: "/actions/0/headers/Authorization",
          occurrence: 0,
          label: "Authorization credential",
          context: "Login",
          suggested_name: "LOGIN_TOKEN",
          replacement: "Bearer {{secret.LOGIN_TOKEN}}",
        },
      ],
    });
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: safeScript,
      secret_binding_requirements: [],
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          onImported={onImported}
          onEdit={onEdit}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    await openProxyTab(container, "Credentials");
    expect(container.querySelector(".rec-proxy-review .rec-credentials-panel")?.textContent).toContain("Credential groups (1)");
    expect(container.querySelector(".rec-proxy-review .rec-credentials-panel")?.textContent).toContain("Configure later");
    expect(container.textContent).toContain("Save with 1 secret to configure");
    const saveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) =>
        button.textContent?.trim() === "Save with 1 secret to configure",
    );
    const editButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Open in Visual Editor");
    const bindingInput = container.querySelector<HTMLInputElement>(
      '.rec-proxy-review .rec-credentials-panel .secret-binding-review input[type="text"]',
    )!;
    act(() => setInput(bindingInput, "INVALID/NAME"));
    expect(saveButton?.disabled).toBe(true);
    expect(editButton?.disabled).toBe(true);
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled();
    act(() => setInput(bindingInput, "LOGIN_TOKEN"));
    expect(saveButton?.disabled).toBe(false);
    expect(editButton?.disabled).toBe(false);
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: expect.objectContaining({ name: "Credential Preview" }),
      bindings: [{ requirement_id: "login-token", secret_name: "LOGIN_TOKEN" }],
    });
    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled();
    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({
        actions: [
          expect.objectContaining({
            headers: { Authorization: "Bearer {{secret.LOGIN_TOKEN}}" },
          }),
        ],
      }),
      "proj-1",
      null,
      "rec-1",
    );
    expect(onImported).toHaveBeenCalled();
  });

  it("explains durable project-secret recovery and reuses the configured value on recorder save retry", async () => {
    const maskedScript = {
      name: "Credential Retry",
      version: "1.0.0",
      protocol: "http",
      project_id: "proj-1",
      config: { base_url: "https://shop.example.com" },
      actions: [{
        name: "Login",
        type: "request",
        method: "POST",
        target: "/login",
        headers: { Authorization: "Bearer [REDACTED]" },
      }],
    };
    const safeScript = {
      ...maskedScript,
      actions: [{
        ...maskedScript.actions[0],
        headers: { Authorization: "Bearer {{secret.LOGIN_TOKEN}}" },
      }],
    };
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: maskedScript,
      scripts: [maskedScript],
      correlations: [],
      warnings: [],
      secret_binding_requirements: [{
        id: "login-token",
        path: "/actions/0/headers/Authorization",
        occurrence: 0,
        label: "Authorization credential",
        context: "Login",
        suggested_name: "LOGIN_TOKEN",
        replacement: "Bearer {{secret.LOGIN_TOKEN}}",
      }],
    });
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: safeScript,
      secret_binding_requirements: [],
    });
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(
      new Error("temporary recorder script-store failure"),
    );

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          onImported={vi.fn()}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    const valueInput = container.querySelector<HTMLInputElement>(
      'input[aria-label="Secret value for LOGIN_TOKEN"]',
    )!;
    act(() => setInput(valueInput, "write-only-recorder-value"));
    let saveButton = container.querySelector<HTMLButtonElement>(
      ".rec-proxy-review .rec-review-header-cta .btn-primary",
    ) ?? undefined;
    await act(async () => {
      saveButton?.click();
    });
    await flushPromises();

    expect(apiMock.createProjectSecrets).toHaveBeenCalledWith("proj-1", [{
      name: "LOGIN_TOKEN",
      value: "write-only-recorder-value",
    }]);
    expect(container.textContent).toContain(
      "Project-secret values configured during this review remain in Project secrets independently of script saving",
    );
    expect(container.textContent).toContain(
      "retrying this save reuses those configured values",
    );
    expect(container.textContent).toContain(
      "applies to scripts, not external secret-store writes",
    );
    expect(container.textContent).toContain("temporary recorder script-store failure");

    saveButton = container.querySelector<HTMLButtonElement>(
      ".rec-proxy-review .rec-review-header-cta .btn-primary",
    ) ?? undefined;
    await act(async () => {
      saveButton?.click();
    });
    await flushPromises();

    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1);
    expect(apiMock.createScript).toHaveBeenCalledTimes(1);
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2);
    const firstOperationID = apiMock.commitGenericImportBatch.mock.calls[0][0]
      .operation_id;
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0]).toEqual(
      expect.objectContaining({
        operation_id: firstOperationID,
        source_profile: "recorder",
        source_recording_session_ids: ["rec-1"],
      }),
    );
    expect(container.textContent).toContain('Script "Credential Retry" created');
  });

  it("saves a preservation-marked recorder draft without masking its imported credential", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const preservedScript = {
      name: "Runnable Credential Preview",
      version: "1.0.0",
      protocol: "http",
      project_id: "proj-1",
      config: { base_url: "https://shop.example.com" },
      metadata: {
        import: {
          source: "recorder",
          preserved: { import_value_policy: "preserve" },
        },
      },
      actions: [
        {
          name: "Login",
          type: "request",
          method: "POST",
          target: "/login",
          headers: { Authorization: "Bearer imported-runtime-token" },
        },
      ],
    };
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: preservedScript,
      scripts: [preservedScript],
      import_draft_expires_at: "2099-07-26T12:30:00Z",
      correlations: [],
      warnings: [],
      secret_binding_requirements: [
        {
          id: "login-token",
          path: "/actions/0/headers/Authorization",
          occurrence: 0,
          label: "Authorization credential",
          context: "Login",
          suggested_name: "LOGIN_TOKEN",
          replacement: "Bearer {{secret.LOGIN_TOKEN}}",
          destination_value_preserved: true,
        },
      ],
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          onImported={onImported}
          onEdit={onEdit}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(container.textContent).toContain("Preserved in script");
    expect(container.textContent).toContain("0 bindings need setup");
    expect(container.textContent).not.toContain("Save with 1 secret to configure");
    const saveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) =>
        button.textContent?.trim() === "Save and open in Visual Editor",
    );
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.applySecretBindings).not.toHaveBeenCalled();
    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({
        actions: [
          expect.objectContaining({
            headers: { Authorization: "Bearer imported-runtime-token" },
          }),
        ],
      }),
      "proj-1",
      null,
      "rec-1",
    );
    expect(onImported).toHaveBeenCalled();
    expect(onEdit).not.toHaveBeenCalled();
  });

  it("locks recording parameterization while credentials are being prepared for the editor", async () => {
    const maskedScript = {
      name: "Credential Parameterization Preview",
      version: "1.0.0",
      protocol: "http",
      project_id: "proj-1",
      config: { base_url: "https://shop.example.com" },
      actions: [
        {
          name: "Login",
          type: "request",
          method: "POST",
          target: "/login?customer_id=42",
          headers: { Authorization: "Bearer [REDACTED]" },
        },
      ],
    };
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: maskedScript,
      scripts: [maskedScript],
      correlations: [],
      warnings: [],
      secret_binding_requirements: [
        {
          id: "login-token",
          path: "/actions/0/headers/Authorization",
          occurrence: 0,
          label: "Authorization credential",
          context: "Login",
          suggested_name: "LOGIN_TOKEN",
          replacement: "Bearer {{secret.LOGIN_TOKEN}}",
        },
      ],
      parameterization: {
        suggestions: [
          {
            id: "pz_recording_customer",
            kind: "data_param",
            var_name: "customer_id",
            replacement: "{{var.customer_id}}",
            sample_value: "42",
            confidence: 0.9,
            rule_id: "test.recording.customer",
            rationale: "Customer id should vary by virtual user",
            auto_apply: true,
            high_risk: false,
          },
        ],
        summary: {
          total: 1,
          by_kind: { data_param: 1 },
          auto_apply_count: 1,
          review_count: 0,
          high_risk_count: 0,
          pre_applied_count: 0,
        },
      },
    });
    apiMock.applySecretBindings.mockImplementationOnce(
      () => new Promise(() => {}),
    );

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          onEdit={vi.fn()}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Convert to script");
    await act(async () => reviewButton?.click());
    await flushPromises();
    const editButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Open in Visual Editor");
    await act(async () => {
      editButton?.click();
      await Promise.resolve();
      await Promise.resolve();
    });

    await openProxyTab(container, "Data & parameters");
    expect(
      container.querySelector<HTMLButtonElement>(
        ".rec-proxy-review .rec-data-panel .paramize-review-header button",
      )?.disabled,
    ).toBe(true);
    expect(container.textContent).toContain("Preparing editor…");
  });

  it("ignores a late recorder credential result after a newer conversion", async () => {
    const buildResult = (
      name: string,
      requirements: unknown[],
      sourceSecretSessionId?: string,
    ) => ({
      script: {
        name,
        version: "1.0.0",
        protocol: "http",
        config: { base_url: "" },
        actions: [
          { name: "GET /", type: "request", method: "GET", target: "/" },
        ],
      },
      scripts: [],
      correlations: [],
      warnings: [],
      secret_binding_requirements: requirements,
      source_secret_session_id: sourceSecretSessionId,
    });
    const requirement = {
      id: "auth",
      path: "/actions/0/headers/Authorization",
      label: "Authorization",
      context: "Bearer credential",
      suggested_name: "API_TOKEN",
    };
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce(
        buildResult("Generation A", [requirement], "recording-source-a"),
      )
      .mockResolvedValueOnce(
        buildResult("Generation B", [], "recording-source-b"),
      );
    let resolveApply: ((value: unknown) => void) | undefined;
    apiMock.applySecretBindings.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveApply = resolve;
      }),
    );

    function DiscardMidSaveTrigger() {
      const runner = useNavigationGuardRunner();
      return (
        <button
          type="button"
          data-testid="discard-mid-save"
          onClick={() => runner.runGuarded(() => undefined)}
        >
          Discard mid-save
        </button>
      );
    }

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <DiscardMidSaveTrigger />
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Web" } as any}
          />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Convert to script")!;
    await act(async () => reviewButton.click());
    await flushPromises();
    const saveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) =>
        button.textContent?.trim() === "Save with 1 secret to configure",
    )!;
    act(() => saveButton.click());
    await flushPromises();
    expect(reviewButton.disabled).toBe(true);

    // Discard the in-flight draft via NavigationGuardProvider, then start Generation B before resolveApply settles
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="discard-mid-save"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();
    expect(reviewButton.disabled).toBe(false);
    await act(async () => reviewButton.click());
    await flushPromises();
    await act(async () => {
      resolveApply?.({
        script: buildResult("Resolved A", []).script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(container.textContent).toContain("Generation B");
    expect(container.textContent).not.toContain("Resolved A");
    expect(apiMock.createScript).not.toHaveBeenCalled();
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "recording-source-a",
    });
  });

  it("treats preview scripts with empty ids as unsaved drafts and reconciles a save after Back", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const onClose = vi.fn();
    let resolveSave: ((value: unknown) => void) | undefined;
    apiMock.createScript.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSave = resolve;
      }),
    );
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        id: "",
        name: "Unsaved Preview",
        protocol: "http",
        version: "1.0.0",
        actions: [
          { name: "01 - GET /", type: "request", method: "GET", target: "/" },
        ],
      },
      correlations: [],
      warnings: [],
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          onImported={onImported}
          onEdit={onEdit}
          onClose={onClose}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    expect(reviewButton).toBeDefined();
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(container.textContent).toContain("Unsaved Preview");
    const editButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Open in Visual Editor",
    );
    await act(async () => {
      editButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(onEdit).toHaveBeenCalledWith(
      expect.objectContaining({ name: "Unsaved Preview", protocol: "http" }),
    );

    const saveButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Save to script library",
    );
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({ name: "Unsaved Preview", protocol: "http" }),
      undefined,
      null,
      "rec-1",
    );
    const backButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Back",
    );
    await act(async () => {
      backButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(onClose).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveSave?.({
        id: "saved-unsaved-preview",
        name: "Unsaved Preview",
        protocol: "http",
        version: "1.0.0",
        created_at: "2026-05-17T00:00:00Z",
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(onImported).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [
          expect.objectContaining({
            id: "saved-unsaved-preview",
            name: "Unsaved Preview",
            protocol: "http",
          }),
        ],
        stayInImportReview: true,
      }),
    );
  });

  it("confirms before deleting a stopped proxy recording", async () => {
    const confirmSpy = vi
      .spyOn(window, "confirm")
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true);
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const deleteButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Delete",
    );
    expect(deleteButton).toBeTruthy();
    if (!deleteButton) return;

    await act(async () => {
      deleteButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(confirmSpy).toHaveBeenCalledWith(
      "Delete this stopped recording session? This cannot be undone.",
    );
    expect(apiMock.deleteRecording).not.toHaveBeenCalled();

    await act(async () => {
      deleteButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.deleteRecording).toHaveBeenCalledWith("rec-1");
  });

  it("streams proxy HAR exports through the native desktop bridge", async () => {
    saveApiResourceViaBridgeMock.mockResolvedValue("saved");
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const exportButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Export HAR",
    );
    expect(exportButton).toBeDefined();
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(saveApiResourceViaBridgeMock).toHaveBeenCalledWith(
      "/api/v1/recorder/rec-1/export?format=har",
      "checkout-capture.har",
    );
    expect(apiFetchMock).not.toHaveBeenCalledWith(
      "/recorder/rec-1/export?format=har",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).toContain(
      'Exported "Checkout Capture" as HAR',
    );
  });

  it("does not report a cancelled native proxy HAR save as exported", async () => {
    saveApiResourceViaBridgeMock.mockResolvedValue("cancelled");
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const exportButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Export HAR",
    );
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiFetchMock).not.toHaveBeenCalledWith(
      "/recorder/rec-1/export?format=har",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).not.toContain(
      'Exported "Checkout Capture" as HAR',
    );
  });

  it("retains the hosted Blob fallback for proxy HAR exports", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const exportButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Export HAR",
    );
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(saveApiResourceViaBridgeMock).toHaveBeenCalledWith(
      "/api/v1/recorder/rec-1/export?format=har",
      "checkout-capture.har",
    );
    expect(apiFetchMock).toHaveBeenCalledWith(
      "/recorder/rec-1/export?format=har",
    );
    expect(downloadBlobMock).toHaveBeenCalledWith(
      expect.any(Blob),
      "checkout-capture.har",
    );
  });

  it("streams proxy HAR exports without Blob buffering in the desktop bootstrap browser", async () => {
    hasDesktopApiCapabilityMock.mockReturnValue(true);
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const exportButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Export HAR",
    );
    await act(async () => {
      exportButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(startDesktopBrowserDownloadMock).toHaveBeenCalledWith(
      "/api/v1/recorder/rec-1/export?format=har",
      "checkout-capture.har",
    );
    expect(apiFetchMock).not.toHaveBeenCalledWith(
      "/recorder/rec-1/export?format=har",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).toContain(
      'HAR download request opened for "Checkout Capture"',
    );
  });

  it("announces a partial or unavailable browser recording list in a persistent live region", async () => {
    // Only the list poll's interval is faked, so the next poll can be run now.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stopped = {
      id: "brec-kept",
      name: "Kept Browser Recording",
      status: "stopped",
      start_url: "https://shop.example/login",
      capture_har: true,
      started_at: "2026-05-12T20:00:00Z",
      stopped_at: "2026-05-12T20:05:00Z",
      step_count: 2,
      navigation_count: 1,
      network_request_count: 3,
      websocket_count: 0,
      warning_count: 0,
      har_available: true,
    };
    const poll = async () => {
      await act(async () => {
        vi.advanceTimersByTime(2000);
      });
      await flushPromises();
    };
    const recent = () =>
      container.querySelector('[data-testid="recent-recordings"]')?.textContent ?? "";
    apiMock.listBrowserRecordings.mockResolvedValue({ sessions: [stopped], count: 1 });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    // The live region exists, empty, before anything is missing.
    const region = container.querySelector<HTMLElement>(
      '[data-testid="recent-recordings-partial"]',
    );
    expect(region).not.toBeNull();
    expect(region?.getAttribute("role")).toBe("status");
    expect(region?.getAttribute("aria-live")).toBe("polite");
    expect(region?.textContent).toBe("");
    expect(recent()).toContain("Kept Browser Recording");

    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [stopped],
      count: 1,
      partial: true,
      failed_controllers: [
        { slot: 1, controller_id: "controller-worker-1" },
        { slot: 2 },
      ],
    });
    await poll();
    // The same element changes its text, so screen readers announce it.
    expect(
      container.querySelector('[data-testid="recent-recordings-partial"]'),
    ).toBe(region);
    expect(region?.textContent).toBe(
      "Some browser recordings may be missing: the controllers in slot 1 (controller-worker-1) and slot 2 did not respond. Retrying…",
    );

    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [stopped],
      count: 1,
      partial: true,
      failed_controllers: [{ slot: -1, reason: "controller_registry_unavailable" }],
    });
    await poll();
    expect(region?.textContent).toBe(
      "Some browser recordings may be missing: the list of controllers could not be read. Retrying…",
    );

    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [stopped],
      count: 1,
      partial: true,
      failed_controllers: [{ slot: -1, reason: "lease_state_unavailable" }],
    });
    await poll();
    expect(region?.textContent).toBe(
      "Some browser recordings may be missing: which controllers hold a slot could not be read. Retrying…",
    );

    // An outright list failure keeps the last list and says so.
    apiMock.listBrowserRecordings.mockRejectedValue(new Error("list failed"));
    await poll();
    expect(region?.textContent).toBe(
      "Browser recordings could not be listed; showing the last list loaded. Retrying…",
    );
    expect(recent()).toContain("Kept Browser Recording");

    apiMock.listBrowserRecordings.mockResolvedValue({ sessions: [stopped], count: 1 });
    await poll();
    expect(
      container.querySelector('[data-testid="recent-recordings-partial"]'),
    ).toBe(region);
    expect(region?.textContent).toBe("");
    expect(recent()).toContain("Kept Browser Recording");
  });

  it("surfaces stopped browser recordings after reload and can delete them", async () => {
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-stopped",
          name: "Checkout Browser",
          status: "stopped",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-12T20:00:00Z",
          stopped_at: "2026-05-12T20:05:00Z",
          step_count: 4,
          navigation_count: 2,
          network_request_count: 9,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
        },
      ],
      count: 1,
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const recoveryList = container.querySelector(
      '[data-testid="recent-recordings"]',
    );
    expect(recoveryList?.textContent).toContain("Recent recordings");
    expect(recoveryList?.textContent).toContain("Checkout Browser");
    expect(recoveryList?.textContent).toContain("4 steps");
    expect(recoveryList?.textContent).toContain("9 requests");

    const openButton = Array.from(
      recoveryList?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "Open");
    await act(async () => {
      openButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith("brec-stopped");

    const deleteButton = Array.from(
      recoveryList?.querySelectorAll("button") || [],
    ).find((button) => button.textContent?.trim() === "Delete");
    await act(async () => {
      deleteButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(confirmSpy).toHaveBeenCalledWith(
      "Delete this stopped browser recording? This cannot be undone.",
    );
    expect(apiMock.deleteBrowserRecording).toHaveBeenCalledWith("brec-stopped");
  });

  it("normalizes stored proxy conversion results before edit or save handoff", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const nestedScript = {
      name: "Checkout Converted",
      version: "1.0.0",
      protocol: "http",
      config: { base_url: "https://shop.example.com" },
      actions: [
        { name: "01 - GET /", type: "request", method: "GET", target: "/" },
      ],
    };
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        id: "stored-recorder-script",
        name: "Checkout Converted",
        protocol: "http",
        version: "1.0.0",
        created_at: "2026-05-17T00:00:00Z",
        script: nestedScript,
      },
      correlations: [],
      warnings: [],
    });

    await act(async () => {
      root.render(<RecordingStudio onImported={onImported} onEdit={onEdit} />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    expect(convertButton).toBeTruthy();
    if (!convertButton) return;
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(container.textContent).toContain("stored-recorder-script");
    const editButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Open in Visual Editor",
    );
    expect(editButton).toBeDefined();
    await act(async () => {
      editButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    // Already in the library: it opens as that script, never as a new draft
    // whose save would make a second copy.
    expect(onEdit).not.toHaveBeenCalled();
    expect(onImported).toHaveBeenCalledWith({
      scripts: [
        expect.objectContaining({
          id: "stored-recorder-script",
          script: expect.objectContaining({ actions: nestedScript.actions }),
        }),
      ],
    });
    onImported.mockClear();

    const saveButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Save to script library",
    );
    expect(saveButton).toBeDefined();
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    expect(apiMock.createScript).not.toHaveBeenCalled();
    expect(onImported).toHaveBeenCalledWith({
      scripts: [
        expect.objectContaining({
          id: "stored-recorder-script",
          script: expect.objectContaining({ actions: nestedScript.actions }),
        }),
      ],
    });
  });

  it("reviews Salesforce-looking proxy recordings through the native HTTP importer", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    let resolveSave: ((value: unknown) => void) | undefined;
    apiMock.createScript.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSave = resolve;
      }),
    );
    apiMock.listRecordings.mockResolvedValueOnce({
      sessions: [
        {
          id: "rec-sf",
          name: "Salesforce Capture",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          base_url: "https://acme.my.salesforce.com",
          requests: [
            {
              seq: 1,
              timestamp: "2026-05-12T20:00:01Z",
              method: "POST",
              url: "https://acme.my.salesforce.com/aura",
              path: "/aura",
              host: "acme.my.salesforce.com",
              status_code: 200,
              response_time_ms: 88,
              content_type: "application/json",
              body: "",
              think_time_ms: 0,
              is_static: false,
            },
          ],
          filters: { exclude_static: true },
        },
      ],
    });

    await act(async () => {
      root.render(<RecordingStudio onImported={onImported} onEdit={onEdit} />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    expect(container.textContent).toContain("Review Salesforce HTTP");

    const reviewButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Review Salesforce HTTP",
    );
    expect(reviewButton).toBeTruthy();
    if (!reviewButton) return;

    await act(async () => {
      reviewButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiFetchMock).toHaveBeenCalledWith(
      "/recorder/rec-sf/export?format=har",
    );
    expect(apiMock.importSalesforce).toHaveBeenCalledWith(
      expect.any(File),
      expect.objectContaining({
        name: "Salesforce Capture Salesforce HTTP",
        base_url: "https://acme.my.salesforce.com",
      }),
    );
    expect(container.textContent).toContain("Salesforce HTTP draft");
    expect(container.textContent).toContain("Salesforce Capture HTTP");
    expect(container.textContent).toContain("100%");
    expect(container.textContent).toContain(
      "Review Salesforce correlation extractors before approval.",
    );

    expect(container.textContent).toContain("Save with 1 secret to configure");
    const editButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((button) => button.textContent?.trim() === "Open in Visual Editor");
    const deferredSaveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) =>
        button.textContent?.trim() === "Save with 1 secret to configure",
    );
    const bindingInput = container.querySelector<HTMLInputElement>(
      '.secret-binding-review input[type="text"]',
    )!;
    act(() => setInput(bindingInput, "INVALID/NAME"));
    expect(editButton?.disabled).toBe(true);
    expect(deferredSaveButton?.disabled).toBe(true);
    act(() => setInput(bindingInput, "SALESFORCE_SESSION_TOKEN"));
    expect(editButton?.disabled).toBe(false);
    expect(deferredSaveButton?.disabled).toBe(false);
    expect(editButton).toBeTruthy();
    if (!editButton) return;
    await act(async () => {
      editButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(onEdit).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Salesforce Capture HTTP",
        protocol: "http",
      }),
    );

    const saveButton = container.querySelector<HTMLButtonElement>(
      ".rec-salesforce-panel .rec-result-actions .btn-primary",
    );
    expect(saveButton).toBeTruthy();
    expect(saveButton?.disabled).toBe(false);
    if (!saveButton) return;
    act(() => {
      saveButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      saveButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.createScript).toHaveBeenCalledTimes(1);
    expect(
      container.querySelector<HTMLButtonElement>(
        ".rec-salesforce-panel .rec-result-actions .btn-primary",
      )?.textContent,
    ).toBe("Saving…");
    expect(
      container.querySelector<HTMLButtonElement>(
        ".rec-salesforce-panel .rec-result-actions .btn-primary",
      )?.disabled,
    ).toBe(true);
    // The Salesforce-analyzed draft is not a verbatim conversion of the
    // recording, so the save must not claim the recording session as its
    // source — the server's provenance attestation would reject it.
    expect(apiMock.createScript).toHaveBeenCalledWith(
      expect.objectContaining({ name: "Salesforce Capture HTTP" }),
      undefined,
      null,
    );
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ name: "Salesforce Capture HTTP" })],
        source_profile: "salesforce",
        operation_id: expect.any(String),
      }),
    );
    await act(async () => {
      resolveSave?.({
        id: "salesforce-script",
        name: "Salesforce Capture HTTP",
        protocol: "http",
        version: "1.0.0",
        created_at: "2026-05-17T00:00:00Z",
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(onImported).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ name: "Salesforce Capture HTTP" })],
      }),
    );
  });

  it("ignores a late Salesforce credential result after a newer native review", async () => {
    apiMock.listRecordings.mockResolvedValueOnce({
      sessions: [
        {
          id: "rec-sf",
          name: "Salesforce Capture",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          base_url: "https://acme.my.salesforce.com",
          requests: [
            {
              seq: 1,
              method: "POST",
              url: "https://acme.my.salesforce.com/aura",
              path: "/aura",
              host: "acme.my.salesforce.com",
              status_code: 200,
              response_time_ms: 10,
              content_type: "application/json",
              body: "",
              think_time_ms: 0,
              is_static: false,
            },
          ],
          filters: { exclude_static: true },
        },
      ],
    });
    const buildResult = (name: string, requirements: unknown[]) => ({
      scripts: [],
      script: {
        name,
        version: "1.0.0",
        protocol: "http",
        config: { base_url: "https://acme.my.salesforce.com" },
        actions: [
          { name: "Aura", type: "request", method: "POST", target: "/aura" },
        ],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      secret_binding_requirements: requirements,
      stats: { converted_actions: 1 },
      summary: {
        salesforce_review: {
          detected: true,
          har_match_coverage: { coverage_pct: 100 },
        },
      },
    });
    const requirement = {
      id: "sf-auth",
      path: "/actions/0/headers/Authorization",
      label: "Authorization",
      context: "Aura",
      suggested_name: "SF_TOKEN",
    };
    apiMock.importSalesforce
      .mockResolvedValueOnce(buildResult("Salesforce A", [requirement]))
      .mockResolvedValueOnce(buildResult("Salesforce B", []));
    let resolveApply: ((value: unknown) => void) | undefined;
    apiMock.applySecretBindings.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveApply = resolve;
      }),
    );

    function DiscardSfMidSaveTrigger() {
      const runner = useNavigationGuardRunner();
      return (
        <button
          type="button"
          data-testid="discard-sf-mid-save"
          onClick={() => runner.runGuarded(() => undefined)}
        >
          Discard SF mid-save
        </button>
      );
    }

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <DiscardSfMidSaveTrigger />
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Web" } as any}
          />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);
    const reviewButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) => button.textContent?.trim() === "Review Salesforce HTTP",
    )!;
    await act(async () => reviewButton.click());
    await flushPromises();
    const saveButton = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find(
      (button) =>
        button.textContent?.trim() === "Save with 1 secret to configure",
    )!;
    act(() => saveButton.click());
    await flushPromises();
    expect(reviewButton.disabled).toBe(true);

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="discard-sf-mid-save"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();
    expect(reviewButton.disabled).toBe(false);
    await act(async () => reviewButton.click());
    await flushPromises();
    await act(async () => {
      resolveApply?.({
        script: buildResult("Resolved Salesforce A", []).script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(container.textContent).toContain("Salesforce B");
    expect(container.textContent).not.toContain("Resolved Salesforce A");
    expect(apiMock.createScript).not.toHaveBeenCalled();
  });

  it("passes the parameterize option through when toggled", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const toggle = Array.from(
      container.querySelectorAll('input[type="checkbox"]'),
    ).find((input) =>
      (input as HTMLInputElement).parentElement?.textContent?.includes(
        "Parameterize input values",
      ),
    ) as HTMLInputElement | undefined;
    expect(toggle).toBeTruthy();
    if (!toggle) return;

    await act(async () => {
      toggle.click();
    });

    const convertButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Convert to script",
    );
    expect(convertButton).toBeTruthy();
    if (!convertButton) return;

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.previewRecordingConversion).toHaveBeenCalledWith(
      "rec-1",
      "Checkout Capture",
      true,
      { http_version_mode: "upgrade" },
    );
    expect(apiMock.convertRecording).not.toHaveBeenCalled();
    expect(
      container.querySelector(".rec-convert-result")?.textContent,
    ).toContain("Checkout Preview");

    const reviewParamToggle = container.querySelector<HTMLInputElement>(
      ".rec-proxy-review .rec-checkbox-row input[type='checkbox']",
    )!;
    await act(async () => {
      reviewParamToggle.click();
    });
    expect(container.querySelector('[data-testid="proxy-conversion-stale"]')).not.toBeNull();
  });

  it("threads the capture cookies option into the start request", async () => {
    apiMock.startRecording.mockResolvedValue({
      session: {
        id: "rec-cookie",
        name: "Recording Session",
        status: "recording",
        started_at: "2026-05-12T20:00:00Z",
        requests: [],
        filters: { exclude_static: true, capture_cookies: true },
      },
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const captureToggle = Array.from(
      container.querySelectorAll('input[type="checkbox"]'),
    ).find((input) =>
      (input as HTMLInputElement).parentElement?.textContent?.includes(
        "Capture cookies",
      ),
    ) as HTMLInputElement | undefined;
    expect(captureToggle).toBeTruthy();
    if (!captureToggle) return;

    await act(async () => {
      captureToggle.click();
    });

    const startButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Start recording",
    );
    expect(startButton).toBeTruthy();
    if (!startButton) return;

    await act(async () => {
      startButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        capture_cookies: true,
        exclude_static: true,
      }),
    );
  });

  it("threads the selected recording profile into the proxy start request", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: "checkout", name: "Checkout profile", http_script_level: "html", capture_cookies: true }],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });
    apiMock.startRecording.mockResolvedValue({
      session: {
        id: "rec-profile",
        name: "Recording Session",
        status: "recording",
        started_at: "2026-10-09T00:00:00Z",
        requests: [],
        filters: { exclude_static: true, recording_profile_id: "checkout" },
      },
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    expect(apiMock.getRecordingProfiles).toHaveBeenCalledWith("proj-1");
    const picker = container.querySelector('select[aria-label="Recording profile"]') as HTMLSelectElement;
    expect(picker.textContent).toContain("Checkout profile");
    await act(async () => {
      picker.value = "checkout";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await openProxyAdvanced(container);
    const startButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Start recording",
    )!;
    await act(async () => {
      startButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    // The cookie checkbox shows the profile's choice, and that is what is sent.
    expect(apiMock.startRecording).toHaveBeenCalledWith(
      expect.objectContaining({ project_id: "proj-1", recording_profile_id: "checkout", capture_cookies: true }),
    );
    expect(apiMock.startRecording.mock.calls[0][0].scrub_sensitive).toBeUndefined();
  });

  it("keeps scrub_sensitive unchecked by default and threads profile or manual opt-in into startRecording", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: "scrubbed", name: "Scrubbed profile", scrub_sensitive: true }],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });
    apiMock.startRecording.mockResolvedValue({
      session: {
        id: "rec-scrub",
        name: "Recording Session",
        status: "recording",
        started_at: "2026-10-09T00:00:00Z",
        requests: [],
        filters: { exclude_static: true, scrub_sensitive: true },
      },
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    const advancedBtn = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    if (advancedBtn) {
      await act(async () => {
        advancedBtn.click();
      });
    }
    expect(container.textContent).toContain("Capture WebSocket frame payloads");
    expect(container.textContent).not.toContain("Capture WebSocket frame payloads (scrubbed)");

    await openProxyAdvanced(container);
    const scrubCheckbox = () => Array.from(
      container.querySelectorAll('input[type="checkbox"]'),
    ).find((input) =>
      (input as HTMLInputElement).parentElement?.textContent?.includes(
        "Scrub sensitive credentials and headers",
      ),
    ) as HTMLInputElement | undefined;
    expect(scrubCheckbox()?.checked).toBe(false);

    const picker = container.querySelector('select[aria-label="Recording profile"]') as HTMLSelectElement;
    await act(async () => {
      picker.value = "scrubbed";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox()?.checked).toBe(true);
    expect(container.textContent).toContain("Capture WebSocket frame payloads (scrubbed)");

    const startButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Start recording",
    )!;
    await act(async () => {
      startButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        project_id: "proj-1",
        recording_profile_id: "scrubbed",
        scrub_sensitive: true,
      }),
    );
  });

  it("sends scrub_sensitive false when the operator unchecks a scrubbing profile and threads scrub_sensitive into browser recordings", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: "scrubbed", name: "Scrubbed profile", scrub_sensitive: true }],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });
    apiMock.startRecording.mockResolvedValue({
      session: {
        id: "rec-unscrubbed",
        name: "Recording Session",
        status: "recording",
        started_at: "2026-10-09T00:00:00Z",
        requests: [],
        filters: { exclude_static: true, scrub_sensitive: false },
      },
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();

    // Select the scrubbing profile first so scrubSensitive syncs to true.
    const picker = container.querySelector('select[aria-label="Recording profile"]') as HTMLSelectElement;
    await act(async () => {
      picker.value = "scrubbed";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });

    // Open Browser Advanced options and verify scrub_sensitive threads into startBrowserRecording without recording_profile_id.
    const browserAdvancedBtn = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    )!;
    await act(async () => {
      browserAdvancedBtn.click();
    });
    const findScrubCheckboxes = () =>
      Array.from(container.querySelectorAll('input[type="checkbox"]')).filter((input) =>
        (input as HTMLInputElement).parentElement?.textContent?.includes(
          "Scrub sensitive credentials and headers",
        ),
      ) as HTMLInputElement[];
    expect(findScrubCheckboxes()[0]?.checked).toBe(true);
    expect(container.textContent).toContain("Capture WebSocket frame payloads (scrubbed)");

    const urlInput = container.querySelector('input[aria-label="Start URL address"]') as HTMLInputElement;
    await act(async () => {
      setInput(urlInput, "shop.example/checkout");
    });
    const browserStartBtn = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    )!;
    await act(async () => {
      browserStartBtn.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        start_url: "https://shop.example/checkout",
        scrub_sensitive: true,
      }),
    );
    expect(apiMock.startBrowserRecording.mock.calls[0][0]).not.toHaveProperty("recording_profile_id");

    // Now uncheck scrubbing and start a proxy recording: scrub_sensitive: false must be sent to override the profile.
    await openProxyAdvanced(container);
    const activeScrubBox = findScrubCheckboxes()[0]!;
    expect(activeScrubBox.checked).toBe(true);
    await act(async () => {
      activeScrubBox.click();
    });
    expect(activeScrubBox.checked).toBe(false);

    const proxyStartBtn = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Start recording",
    )!;
    await act(async () => {
      proxyStartBtn.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        project_id: "proj-1",
        recording_profile_id: "scrubbed",
        scrub_sensitive: false,
      }),
    );
  });

  it("shows the host filters a selected profile adds beside the fields they add to", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: "checkout", name: "Checkout profile", include_hosts: ["api.example.com", " "], exclude_hosts: ["cdn.example.com"] }],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    expect(container.querySelector("#rec-profile-browser-hosts")).toBeNull();
    // Advanced options is a disclosure: same label, state in aria-expanded.
    const disclosure = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    )!;
    expect(disclosure.className).toBe("rec-disclosure");
    expect(disclosure.getAttribute("aria-expanded")).toBe("false");
    const picker = container.querySelector('select[aria-label="Recording profile"]') as HTMLSelectElement;
    await act(async () => {
      picker.value = "checkout";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(disclosure.getAttribute("aria-expanded")).toBe("true");
    expect(disclosure.textContent).toBe("Advanced options");
    expect(container.querySelector("#rec-profile-browser-hosts")?.textContent).toBe(
      "Recording profile “Checkout profile” also filters the HTTP script converted from this recording: keeps only api.example.com; leaves out cdn.example.com.",
    );
    expect(
      container.querySelector('input[aria-label="Exclude hosts"]')?.getAttribute("aria-describedby"),
    ).toBe("rec-profile-browser-hosts");

    await openProxyAdvanced(container);
    expect(container.querySelector("#rec-profile-include-hosts")?.textContent?.replace(/\s+/g, " ")).toBe(
      "Recording profile “Checkout profile” records only these hosts, plus any typed here: api.example.com",
    );
    expect(container.querySelector("#rec-profile-exclude-hosts")?.textContent?.replace(/\s+/g, " ")).toBe(
      "Recording profile “Checkout profile” also leaves out: cdn.example.com",
    );

    // No profile, no hints.
    await act(async () => {
      picker.value = "";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(container.querySelector("#rec-profile-include-hosts")).toBeNull();
    expect(container.querySelector("#rec-profile-exclude-hosts")).toBeNull();
  });

  it("lists browser and proxy recordings together, newest first, and opens a browser one on its own method", async () => {
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-new",
          name: "Newer Browser",
          status: "stopped",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-13T08:00:00Z",
          stopped_at: "2026-05-13T08:05:00Z",
          step_count: 2,
          navigation_count: 1,
          network_request_count: 3,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
        },
        {
          id: "brec-old",
          name: "Older Browser",
          status: "failed",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-11T08:00:00Z",
          stopped_at: "2026-05-11T08:01:00Z",
          step_count: 0,
          navigation_count: 0,
          network_request_count: 0,
          websocket_count: 0,
          warning_count: 0,
          har_available: false,
        },
      ],
      count: 2,
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const recent = container.querySelector('[data-testid="recent-recordings"]')!;
    const rows = Array.from(recent.querySelectorAll(".rec-session-card"));
    expect(rows.map((row) => row.querySelector(".rec-session-name")?.textContent)).toEqual([
      "Newer Browser",
      "Checkout Capture",
      "Older Browser",
    ]);
    expect(rows.map((row) => row.querySelector(".rec-recording-kind")?.textContent)).toEqual([
      "Browser",
      "HTTP proxy",
      "Browser",
    ]);
    expect(rows[2].textContent).toContain("Failed");
    // One Delete style for both methods.
    expect(
      rows.map((row) => Array.from(row.querySelectorAll("button")).find((button) => button.textContent === "Delete")?.className),
    ).toEqual(["btn btn-sm btn-danger", "btn btn-sm btn-danger", "btn btn-sm btn-danger"]);

    const proxyMethod = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "HTTP proxy (advanced)",
    )!;
    await act(async () => {
      proxyMethod.click();
    });
    expect(container.querySelector('[data-testid="recent-recordings"]')).not.toBeNull();
    const open = Array.from(rows[0].querySelectorAll("button")).find((button) => button.textContent === "Open")!;
    await act(async () => {
      open.click();
    });
    await flushPromises();
    expect(proxyMethod.getAttribute("aria-pressed")).toBe("false");
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith("brec-new");
  });

  it("saves a browser recording's login state and starts a later recording signed in with it", async () => {
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-login",
          name: "Signed-in Browser",
          status: "stopped",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-13T08:00:00Z",
          stopped_at: "2026-05-13T08:05:00Z",
          step_count: 2,
          navigation_count: 1,
          network_request_count: 3,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
          storage_state_available: true,
        },
      ],
      count: 1,
    });
    const saved = {
      path: "proj-1/Signed-in-Browser-brec-login-state.json",
      name: "Signed-in Browser",
      recording_id: "brec-login",
      saved_at: "2026-05-13T08:06:00Z",
    };
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    expect(apiMock.listBrowserRecordingStorageStates).toHaveBeenCalledWith("proj-1");

    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    // Nothing saved yet: say how to save one, not a path to type.
    const signedIn = container.querySelector("#rec-browser-storage-state") as HTMLSelectElement;
    expect(signedIn.options).toHaveLength(1);
    expect(container.querySelector('[data-testid="rec-storage-state-empty"]')).not.toBeNull();
    expect(container.textContent).not.toContain("/path/to/state.json");

    apiMock.listBrowserRecordingStorageStates.mockResolvedValue({ states: [saved], count: 1 });
    apiMock.saveBrowserRecordingStorageState.mockResolvedValue({ path: saved.path });
    const save = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Save login state",
    )!;
    await act(async () => {
      save.click();
    });
    await flushPromises();
    expect(apiMock.saveBrowserRecordingStorageState).toHaveBeenCalledWith("brec-login");
    expect(container.textContent).toContain(
      'Saved the login state from "Signed-in Browser". Choose it under Start signed in to record signed in.',
    );
    expect(
      Array.from(container.querySelectorAll("button")).some((button) => button.textContent === "Save login state again"),
    ).toBe(true);
    expect(container.querySelector('[data-testid="rec-storage-state-empty"]')).toBeNull();

    await act(async () => {
      signedIn.value = saved.path;
      signedIn.dispatchEvent(new Event("change", { bubbles: true }));
    });
    const urlInput = container.querySelector('input[aria-label="Start URL address"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")!.set!;
      setter.call(urlInput, "shop.example/account");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({ storage_state_path: saved.path }),
    );
  });

  it("says a saved login state stayed on this controller when it was not shared", async () => {
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-local",
          name: "Local Browser",
          status: "stopped",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-13T08:00:00Z",
          stopped_at: "2026-05-13T08:05:00Z",
          step_count: 2,
          navigation_count: 1,
          network_request_count: 3,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
          storage_state_available: true,
        },
      ],
      count: 1,
    });
    const saved = {
      path: "proj-1/local-browser-brec-local-state.json",
      recording_id: "brec-local",
      recording_name: "Local Browser",
      saved_at: "2026-05-13T08:06:00Z",
    };
    apiMock.listBrowserRecordingStorageStates.mockResolvedValue({ states: [], count: 0 });
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    apiMock.listBrowserRecordingStorageStates.mockResolvedValue({ states: [saved], count: 1 });
    apiMock.saveBrowserRecordingStorageState.mockResolvedValue({ path: saved.path, shared: false });
    const save = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Save login state",
    )!;
    await act(async () => {
      save.click();
    });
    await flushPromises();
    expect(apiMock.saveBrowserRecordingStorageState).toHaveBeenCalledWith("brec-local");
    expect(container.textContent).toContain(
      'Saved the login state from "Local Browser" on this controller only.',
    );
  });

  it("reports a login state the recorder could not keep, and hides the choice when it cannot list them", async () => {
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-login",
          name: "Signed-in Browser",
          status: "stopped",
          start_url: "https://shop.example/login",
          capture_har: true,
          started_at: "2026-05-13T08:00:00Z",
          stopped_at: "2026-05-13T08:05:00Z",
          step_count: 2,
          navigation_count: 1,
          network_request_count: 3,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
          storage_state_available: true,
        },
      ],
      count: 1,
    });
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    const save = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Save login state",
    )!;
    await act(async () => {
      save.click();
    });
    await flushPromises();
    expect(container.querySelector(".rec-feedback.error .rec-feedback-text")?.textContent).toBe(
      "The recorder could not keep this login state, so it cannot be reused.",
    );
    expect(container.querySelector(".rec-feedback.error button")?.textContent).toBe("Dismiss");
    // A recorder that refuses the save says the same, not its raw message.
    apiMock.saveBrowserRecordingStorageState.mockRejectedValueOnce(
      Object.assign(new Error("the login state could not be kept on this recorder"), { status: 500 }),
    );
    await act(async () => {
      save.click();
    });
    await flushPromises();
    expect(container.querySelector(".rec-feedback.error .rec-feedback-text")?.textContent).toBe(
      "The recorder could not keep this login state, so it cannot be reused.",
    );

    // A listing that fails once keeps what was listed...
    apiMock.listBrowserRecordingStorageStates.mockRejectedValue(
      Object.assign(new Error("unavailable"), { status: 503 }),
    );
    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(container.querySelector("#rec-browser-storage-state")).not.toBeNull();

    // ...and a recorder without the listing offers neither the choice nor the save.
    apiMock.listBrowserRecordingStorageStates.mockRejectedValue(
      Object.assign(new Error("not found"), { status: 404 }),
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(container.querySelector("#rec-browser-storage-state")).toBeNull();
    expect(
      Array.from(container.querySelectorAll("button")).some((button) => button.textContent?.startsWith("Save login state")),
    ).toBe(false);
  });

  it("keeps the newest saved login states when an older listing answers later", async () => {
    const saved = {
      path: "proj-1/Signed-in-Browser-brec-login-state.json",
      name: "Signed-in Browser",
      recording_id: "brec-login",
      saved_at: "2026-05-13T08:06:00Z",
    };
    let answerFirst!: (value: unknown) => void;
    apiMock.listBrowserRecordingStorageStates
      .mockReturnValueOnce(new Promise((resolve) => { answerFirst = resolve; }))
      .mockResolvedValue({ states: [saved], count: 1 });
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    const signedIn = container.querySelector("#rec-browser-storage-state") as HTMLSelectElement;
    expect(signedIn.options).toHaveLength(2);
    await act(async () => {
      answerFirst({ states: [], count: 0 });
    });
    await flushPromises();
    expect((container.querySelector("#rec-browser-storage-state") as HTMLSelectElement).options).toHaveLength(2);
  });

  it("says when the proxy could not be checked, and leaves an unavailable proxy without it counting as a choice", async () => {
    const onMethodChange = vi.fn();
    apiMock.getRecorderStatus.mockRejectedValue(new Error("controller restarting"));
    await act(async () => {
      root.render(<RecordingStudio method="proxy" onMethodChange={onMethodChange} />);
    });
    await flushPromises();
    expect(
      container.querySelector('[data-testid="recording-proxy-card-unavailable"]')?.textContent,
    ).toBe("Could not check whether this controller can record through its HTTP proxy. Retrying…");
    expect(onMethodChange).not.toHaveBeenCalled();

    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "",
      proxy: { available: false, running: false, reason_code: "production_disabled", reason: "disabled in production mode" },
      local_client: false,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    await act(async () => {
      root.render(<RecordingStudio key="again" method="proxy" onMethodChange={onMethodChange} />);
    });
    await flushPromises();
    expect(onMethodChange).toHaveBeenCalledWith("browser", { byUser: false });
  });

  it("shows a no-correlation note as information and leaves real warnings as warnings", async () => {
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [
          {
            name: "Login",
            type: "http_sequence",
            target: "",
            params: {
              requests: [
                { name: "POST /login", type: "http", method: "post", target: "/login", metadata: { source_transaction: "Sign in" }, think_time: { type: "fixed", mean_ms: 1500 }, think_time_after: true, assertions: [{ type: "status", value: "200" }] },
                { name: "GET /home", type: "http", method: "GET", target: "/home", extractors: [{ name: "token", type: "regex", expression: "t=(\\w+)" }] },
              ],
            },
          },
        ],
      },
      correlations: [],
      warnings: ["no reusable correlation values were detected across the provided samples", "body was truncated"],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      stats: { requests_recorded: 5, requests_excluded: 2 },
      summary: {},
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    const convert = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Convert to script",
    )!;
    await act(async () => {
      convert.click();
    });
    await flushPromises();
    expect(container.querySelector(".rec-warnings")?.textContent).toBe("Body was truncated");
    expect(container.querySelector('[aria-label="Recording notes"]')?.textContent).toContain(
      "No reusable correlation values were detected across the provided samples",
    );
    expect(container.textContent).toContain("2 excluded requests");
    const rows = Array.from(container.querySelectorAll('[aria-label="Converted steps"] tbody tr')).map((row) =>
      Array.from(row.querySelectorAll("td")).map((cell) => cell.textContent),
    );
    expect(rows).toEqual([
      ["1", "POST /login", "POST", "/login", "Sign in", "1.5 s after", "1", ""],
      ["2", "GET /home", "GET", "/home", "", "", "", "1"],
    ]);
  });

  it("copies macOS start and restore proxy commands from the setup shortcut", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:49161",
      proxy_auth_token: "active-recorder-token",
      ca_cert_path: "private/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: true },
        active: null,
        install: { status: "idle" },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    expect(container.textContent).not.toContain("Copy Windows start command");
    const serviceInput = container.querySelector(
      'input[aria-label="macOS network service"]',
    ) as HTMLInputElement | null;
    expect(serviceInput).toBeTruthy();
    if (!serviceInput) return;

    const startShortcut = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Copy start proxy command",
    );
    expect(startShortcut).toBeTruthy();
    if (!startShortcut) return;

    await act(async () => {
      startShortcut.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`SERVICE='Wi-Fi'`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`PROXY_HOST='localhost'`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`PROXY_PORT='49161'`),
    );
    expect(container.textContent).toContain("macOS start proxy command copied");

    const restoreShortcut = Array.from(
      container.querySelectorAll("button"),
    ).find(
      (button) => button.textContent?.trim() === "Copy restore proxy command",
    );
    expect(restoreShortcut).toBeTruthy();
    if (!restoreShortcut) return;

    await act(async () => {
      restoreShortcut.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(
        `apply_validated_proxy_state_pair "$TARGET_HTTP_ENABLED" "$TARGET_HTTP_SERVER"`,
      ),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`PROXY_PORT='49161'`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`PROXY_PASSWORD='active-recorder-token'`),
    );
    expect(container.textContent).toContain(
      "macOS restore proxy command copied",
    );
  });

  it("opens proxy settings through the feature-detected desktop bridge", async () => {
    const openSystemSettings = vi.fn().mockResolvedValue(undefined);
    (window as BridgeWindow).go = {
      main: { App: { OpenSystemSettings: openSystemSettings } },
    };

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const macSettings = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Open network settings",
    );
    expect(macSettings).toBeDefined();
    await act(async () => {
      macSettings?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(openSystemSettings).toHaveBeenCalledWith("network");

    const windowsToggle = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Windows 11",
    );
    await act(async () => {
      windowsToggle?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    const windowsSettings = Array.from(
      container.querySelectorAll("button"),
    ).find(
      (button) => button.textContent?.trim() === "Open Windows proxy settings",
    );
    await act(async () => {
      windowsSettings?.dispatchEvent(
        new MouseEvent("click", { bubbles: true }),
      );
    });
    await flushPromises();
    expect(openSystemSettings).toHaveBeenCalledWith("proxy");
  });

  it("shows manual proxy-settings guidance when the native bridge is unavailable", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const macSettings = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Open network settings",
    );
    expect(macSettings).toBeUndefined();
    expect(container.textContent).toContain(
      "Open System Settings > Network manually on this device.",
    );

    const windowsToggle = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Windows 11",
    );
    await act(async () => {
      windowsToggle?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    const windowsSettings = Array.from(
      container.querySelectorAll("button"),
    ).find(
      (button) => button.textContent?.trim() === "Open Windows proxy settings",
    );
    expect(windowsSettings).toBeUndefined();
    expect(container.textContent).toContain(
      "Open Windows Settings > Network & internet > Proxy manually on this device.",
    );
  });

  it("copies Windows 11 start and restore proxy commands from the setup shortcut", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const windowsToggle = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Windows 11",
    );
    expect(windowsToggle).toBeTruthy();
    if (!windowsToggle) return;

    await act(async () => {
      windowsToggle.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(
      container.querySelector('input[aria-label="macOS network service"]'),
    ).toBeNull();
    const startShortcut = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Copy Windows start command",
    );
    expect(startShortcut).toBeTruthy();
    if (!startShortcut) return;

    await act(async () => {
      startShortcut.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`$proxyPort = '8081'`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`$proxyHost = 'localhost'`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining("windows-11-wininet.json"),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining("Notify-ProxySettingsChanged"),
    );
    expect(container.textContent).toContain(
      "Windows start proxy command copied",
    );

    const restoreShortcut = Array.from(
      container.querySelectorAll("button"),
    ).find(
      (button) => button.textContent?.trim() === "Copy Windows restore command",
    );
    expect(restoreShortcut).toBeTruthy();
    if (!restoreShortcut) return;

    await act(async () => {
      restoreShortcut.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`Restore-DwordRegistryValue -Name ProxyEnable`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`Restore-DwordRegistryValue -Name AutoDetect`),
    );
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining(`Restore-StringRegistryValue -Name ProxyServer`),
    );
    expect(container.textContent).toContain(
      "Windows restore proxy command copied",
    );
  });

  it("renders browser and proxy recorder options side by side", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(container.textContent).toContain("Record a browser session");
    expect(
      container.querySelector('[data-testid="rec-proxy-recorder-option"]'),
    ).not.toBeNull();
    expect(container.textContent).toContain("HTTP proxy recorder");
    expect(container.textContent).toContain("Proxy setup");
    expect(container.textContent).not.toContain("Download CA certificate");
  });

  it("rejects non-http(s) start URLs before calling the API", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    expect(urlInput).not.toBeNull();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "file:///etc/passwd");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    expect(recordButton).toBeDefined();
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startBrowserRecording).not.toHaveBeenCalled();
    expect(container.textContent).toContain("Enter an http(s) URL to record");
  });

  it("normalizes pasted full browser start URLs into scheme and address controls", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const scheme = container.querySelector(
      'select[aria-label="Start URL scheme"]',
    ) as HTMLSelectElement;
    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    expect(scheme).not.toBeNull();
    expect(urlInput).not.toBeNull();

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "http://app.example.com:8080/login?source=qa");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });

    expect(scheme.value).toBe("http://");
    expect(urlInput.value).toBe("app.example.com:8080/login?source=qa");
  });

  it("records hover steps only when asked before the recording starts", async () => {
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          folderId="folder-9"
        />,
      );
    });
    await flushPromises();
    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/login");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    // The choice is on the start form itself, not behind Advanced options.
    const hoverLabel = Array.from(container.querySelectorAll("label")).find(
      (label) => label.textContent?.includes("Record hover actions"),
    );
    expect(hoverLabel).toBeDefined();
    const hoverBox = hoverLabel!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    expect(hoverBox.checked).toBe(false);
    const recordButton = () =>
      Array.from(container.querySelectorAll("button")).find(
        (button) => button.textContent?.includes("Start browser recording"),
      )!;
    await act(async () => {
      recordButton().dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenLastCalledWith(
      expect.objectContaining({ capture_hovers: false }),
    );
  });

  it("asks the recorder for hover steps when the hover option is checked", async () => {
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          folderId="folder-9"
        />,
      );
    });
    await flushPromises();
    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/menu");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const hoverBox = Array.from(container.querySelectorAll("label"))
      .find((label) => label.textContent?.includes("Record hover actions"))!
      .querySelector('input[type="checkbox"]') as HTMLInputElement;
    await act(async () => {
      hoverBox.click();
    });
    expect(hoverBox.checked).toBe(true);
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({ start_url: "https://app.example.com/menu", capture_hovers: true }),
    );
  });

  it("starts a browser recording with QUIC disabled when asked", async () => {
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          folderId="folder-9"
        />,
      );
    });
    await flushPromises();
    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/login");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    const quicLabel = Array.from(container.querySelectorAll("label")).find(
      (label) => label.textContent?.includes("Disable HTTP/3 (QUIC) in the recorded browser"),
    );
    expect(quicLabel).toBeDefined();
    const quicBox = quicLabel!.querySelector('input[type="checkbox"]') as HTMLInputElement;
    expect(quicBox.checked).toBe(false);
    await act(async () => {
      quicBox.click();
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({ start_url: "https://app.example.com/login", quic_mode: "off" }),
    );
  });

  it("starts a browser recording and docks the control panel", async () => {
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          folderId="folder-9"
        />,
      );
    });
    await flushPromises();

    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/login");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        start_url: "https://app.example.com/login",
        project_id: "proj-1",
        capture_har: true,
        quic_mode: undefined,
      }),
    );
    // The recorded page has its own bar and the full panel docks here, so no
    // second window opens in the recording browser or as a popup.
    expect(window.open).not.toHaveBeenCalled();
    expect(container.textContent).toContain(
      "Recording browser launched — use the bar in the recorded page or the panel below",
    );
    expect(
      container.querySelector('[data-testid="browser-recorder-panel"]'),
    ).not.toBeNull();
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith("brec-1");
  });

  it("deduplicates rapid browser recording starts before the button rerenders", async () => {
    let resolveStart!: (value: {
      session: {
        id: string;
        name: string;
        status: string;
        start_url: string;
        capture_har: boolean;
        started_at: string;
        step_count: number;
        navigation_count: number;
        network_request_count: number;
        websocket_count: number;
        warning_count: number;
        har_available: boolean;
      };
    }) => void;
    apiMock.startBrowserRecording.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveStart = resolve;
      }),
    );
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
        />,
      );
    });
    await flushPromises();

    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/login");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Start browser recording"),
    );
    act(() => {
      recordButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      recordButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    expect(apiMock.startBrowserRecording).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain("Starting browser…");
    await act(async () => {
      resolveStart({
        session: {
          id: "brec-rapid",
          name: "Browser Recording",
          status: "recording",
          start_url: "https://app.example.com/login",
          capture_har: true,
          started_at: "2026-05-12T20:00:00Z",
          step_count: 0,
          navigation_count: 0,
          network_request_count: 0,
          websocket_count: 0,
          warning_count: 0,
          har_available: false,
        },
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(apiMock.startBrowserRecording).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain(
      "Recording browser launched — use the bar in the recorded page or the panel below",
    );
  });

  it("offers the Recording Agent for a device capture under Phone or tablet where the controller opens a browser itself", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        // A stale retryable install state must not read as a missing browser.
        availability: { available: true },
        active: null,
        install: { status: "failed", error: "earlier attempt" },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    expect(container.querySelector('[data-testid="browser-recorder-unavailable"]')).toBeNull();
    const setup = container.querySelector<HTMLElement>('[data-testid="device-capture-setup"]')!;
    expect(setup.hidden).toBe(true);
    const deviceTab = Array.from(container.querySelectorAll("button")).find((b) => b.textContent === "Phone or tablet")!;
    await act(async () => {
      deviceTab.click();
    });
    expect(setup.hidden).toBe(false);
    expect(setup.textContent).toContain("Capture a phone or tablet");
    expect(setup.querySelector('[data-testid="browser-recorder-bridge-panel"]')).not.toBeNull();
    expect(setup.textContent).toContain("To capture a phone or tablet, run the APEX Load Recording Agent");
    expect(setup.textContent).not.toContain("isn't installed on this controller");
  });

  it("leads with the workstation path and keeps the proxy as an alternative when the controller cannot open a browser", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="browser-recorder-unavailable"]'),
    ).not.toBeNull();
    // The operator's cause is under "Details for administrators", not the lead.
    const unavailable = container.querySelector(
      '[data-testid="browser-recorder-unavailable"]',
    )!;
    expect(unavailable.textContent).toContain("Record from your workstation");
    expect(unavailable.querySelector("details.rec-admin-details")?.textContent).toContain(
      "disabled in production mode",
    );
    expect(unavailable.textContent).not.toContain("Use the proxy recorder option instead");
    expect(unavailable.textContent).toContain(
      "You can also record HTTP traffic with the HTTP proxy method.",
    );
    expect(container.textContent).toContain("HTTP proxy recorder");
    expect(container.textContent).toContain("Proxy setup");
    expect(container.textContent).not.toContain("Download CA certificate");
  });

  it("pairs a local recording bridge when the remote controller cannot launch a browser", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="browser-recorder-bridge-panel"]'),
    ).not.toBeNull();
    const downloadLink = Array.from(container.querySelectorAll("a")).find(
      (link) =>
        link.textContent?.includes("Download the APEX Load Recording Agent"),
    );
    expect(downloadLink).toBeDefined();
    expect(downloadLink?.getAttribute("href")).toContain(
      "/api/v1/downloads/recording-agent/latest",
    );
    expect(
      container.querySelector('select[aria-label="Recording Agent platform"]'),
    ).not.toBeNull();
    expect(container.textContent).toContain("SHA-256");
    expect(container.textContent).not.toContain(
      "Install it from your enterprise software catalog",
    );
    expect(container.textContent).toContain("1Download the Recording Agent");
    expect(container.textContent).toContain("2Run the local command");
    expect(container.textContent).toContain("3Connect to the agent");
    expect(container.querySelectorAll(".rec-bridge-step-number")).toHaveLength(3);
    expect(container.textContent).toContain(
      "Paste this command into Terminal (PowerShell on Windows), in the folder you extracted the agent into.",
    );
    expect(container.textContent).toContain("Token entered at prompt");
    expect(container.textContent).toContain("paste this pairing token");
    const command =
      container.querySelector('[data-testid="browser-recorder-bridge-command"]')
        ?.textContent || "";
    // The token is masked until revealed (screen shares, recordings).
    const tokenElement = container.querySelector('[data-testid="browser-recorder-bridge-token"]');
    expect(tokenElement?.querySelector('[aria-hidden="true"]')?.textContent).toMatch(/^•+$/);
    expect(tokenElement?.querySelector(".sr-only")?.textContent).toBe("Pairing token hidden");
    await revealBridgeToken(container);
    const generatedToken =
      container.querySelector('[data-testid="browser-recorder-bridge-token"]')
        ?.textContent || "";
    // Run from the extracted folder, which is not on PATH.
    expect(command).toContain(
      "./apexload-record-agent --addr 127.0.0.1:27777 --token-stdin",
    );
    expect(command).not.toContain("--token ");
    expect(command).toContain("--allow-origin");
    expect(generatedToken).toMatch(/^[0-9a-f]{48}$/);

    const inputs = Array.from(
      container.querySelectorAll(".rec-bridge-panel input"),
    ) as HTMLInputElement[];
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(inputs[0], "http://127.0.0.1:49152");
      inputs[0].dispatchEvent(new Event("input", { bubbles: true }));
    });
    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    );
    expect(connectButton).toBeDefined();
    await act(async () => {
      connectButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.verifyBrowserRecorderBridgeAgent).toHaveBeenCalledWith(
      "http://127.0.0.1:49152",
    );
    expect(apiMock.pairBrowserRecorderBridge).toHaveBeenCalledWith(
      "http://127.0.0.1:49152",
      generatedToken,
    );
    expect(container.textContent).toContain(
      "Connected to the Recording Agent",
    );
    expect(container.textContent).toContain("Start browser recording");
  });

  const unavailableBrowserStatus = {
    proxy_addr: ":8081",
    ca_cert_path: "artifacts/recorder/ca-cert.pem",
    active: null,
    browser: {
      availability: { available: false, reason: "browser recording is disabled in production mode" },
      active: null,
    },
  };

  async function readBridgeToken() {
    await revealBridgeToken(container);
    const token = container.querySelector('[data-testid="browser-recorder-bridge-token"]')?.textContent || "";
    const hide = Array.from(container.querySelectorAll("button")).find((button) => button.textContent === "Hide token");
    await act(async () => {
      hide?.click();
    });
    return token;
  }

  it("keeps the pairing token across studio loads until it is regenerated", async () => {
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    await act(async () => {
      root.render(<RecordingStudio key="first" />);
    });
    await flushPromises();
    const first = await readBridgeToken();
    expect(first).toMatch(/^[0-9a-f]{48}$/);

    // An agent started with that token still pairs after the studio reloads.
    await act(async () => {
      root.render(<RecordingStudio key="second" />);
    });
    await flushPromises();
    expect(await readBridgeToken()).toBe(first);

    const regenerate = Array.from(container.querySelectorAll("button")).find((button) => button.textContent === "Regenerate token");
    await act(async () => {
      regenerate!.click();
    });
    const second = await readBridgeToken();
    expect(second).toMatch(/^[0-9a-f]{48}$/);
    expect(second).not.toBe(first);
    await act(async () => {
      root.render(<RecordingStudio key="third" />);
    });
    await flushPromises();
    expect(await readBridgeToken()).toBe(second);
  });

  it("says how to recover when the agent was started with another pairing token", async () => {
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.pairBrowserRecorderBridge.mockRejectedValueOnce(
      Object.assign(new Error("browser recorder bridge token is missing or invalid"), { status: 401 }),
    );
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    const connect = Array.from(container.querySelectorAll("button")).find((button) => button.textContent === "Connect");
    await act(async () => {
      connect!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(container.textContent).toContain(
      "was started with a different pairing token. Stop it with Ctrl-C, run the command above again and paste the pairing token shown here.",
    );
    expect(container.textContent).not.toContain("browser recorder bridge token is missing or invalid");

    apiMock.pairBrowserRecorderBridge.mockRejectedValueOnce(
      Object.assign(new Error("browser recorder bridge pairing token has expired; restart the APEX Load Recording Agent"), { status: 401 }),
    );
    await act(async () => {
      connect!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(container.textContent).toContain(
      "is no longer accepting new pairings. Stop it with Ctrl-C, run the command above again and paste the pairing token shown here.",
    );

    apiMock.pairBrowserRecorderBridge.mockRejectedValueOnce(
      Object.assign(new Error("too many invalid browser recorder bridge pairing attempts; retry after the lockout window"), { status: 429 }),
    );
    await act(async () => {
      connect!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(container.textContent).toContain("Too many failed pairing attempts. Wait a minute, check that the Recording Agent");
    expect(container.textContent).not.toContain("lockout window");
  });

  it("says to connect again when the paired agent no longer knows this connection", async () => {
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "tok", session_id: "s-old" };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-old";
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.getBrowserRecorderBridgeStatus.mockRejectedValue(
      Object.assign(new Error("browser recorder bridge token is missing or invalid"), { status: 401 }),
    );
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    // The dead connection is dropped, so the studio stops polling the agent
    // with it; the reason shows once the studio is back on the controller.
    expect(apiMock.clearBrowserRecorderBridge).toHaveBeenCalledTimes(1);
    expect(apiMock.clearBrowserRecorderBridge).toHaveBeenCalledWith("s-old");
    apiMock.browserRecorderBridge = null;
    apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    // Restarting the agent cannot fix a stale connection; pairing again does.
    expect(container.querySelector(".rec-bridge-status")?.textContent).toContain(
      "The Recording Agent at http://127.0.0.1:27777 no longer accepts this connection: it was restarted or the connection expired. Click Connect to pair again.",
    );
    expect(container.textContent).not.toContain("was started with a different pairing token");
  });

  it("keeps a pairing that replaced a refused connection", async () => {
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "tok", session_id: "s-old" };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-old";
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.getBrowserRecorderBridgeStatus.mockRejectedValueOnce(
      Object.assign(new Error("browser recorder bridge token is missing or invalid"), { status: 401 }),
    );
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "tok", session_id: "s-new" };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-new";
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    expect(container.textContent).not.toContain("no longer accepts this connection");
    expect(container.querySelector('[data-testid="browser-recorder-bridge-connected"]')).not.toBeNull();
    // A paired agent can also capture a phone or tablet, inheriting scrubSensitive.
    expect(container.querySelector('[data-testid="device-capture-panel"]')?.getAttribute("data-scrub-sensitive")).toBe("false");
    const advancedBtn = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === "Advanced options");
    if (advancedBtn) {
      await act(async () => {
        advancedBtn.click();
      });
    }
    const scrubBox = Array.from(container.querySelectorAll('input[type="checkbox"]')).find((input) =>
      (input as HTMLInputElement).parentElement?.textContent?.includes("Scrub sensitive credentials and headers"),
    ) as HTMLInputElement;
    await act(async () => {
      scrubBox.click();
    });
    expect(container.querySelector('[data-testid="device-capture-panel"]')?.getAttribute("data-scrub-sensitive")).toBe("true");
  });

  it("explains the drop when another tab cleared the refused connection first", async () => {
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "tok", session_id: "s-old" };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-old";
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.getBrowserRecorderBridgeStatus.mockRejectedValueOnce(
      Object.assign(new Error("browser recorder bridge token is missing or invalid"), { status: 401 }),
    );
    // Another tab already cleared storage; this tab's clear finds nothing.
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    apiMock.browserRecorderBridge = null;
    apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    expect(container.querySelector(".rec-bridge-status")?.textContent).toContain("no longer accepts this connection");
  });

  it("gives Windows the agent command PowerShell runs", async () => {
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    const platform = container.querySelector('select[aria-label="Recording Agent platform"]') as HTMLSelectElement;
    await act(async () => {
      platform.value = "windows-amd64";
      platform.dispatchEvent(new Event("change", { bubbles: true }));
    });
    const command = container.querySelector('[data-testid="browser-recorder-bridge-command"]')?.textContent || "";
    expect(command.startsWith(".\\apexload-record-agent.exe --addr")).toBe(true);
  });

  it("tells an Intel Mac that the Recording Agent has no package for it", async () => {
    Object.defineProperty(window.navigator, "userAgentData", {
      value: {
        platform: "macOS",
        getHighEntropyValues: vi.fn().mockResolvedValue({ platform: "macOS", architecture: "x86", bitness: "64" }),
      },
      configurable: true,
    });
    try {
      apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
      await act(async () => {
        root.render(<RecordingStudio />);
      });
      await flushPromises();
      expect(container.querySelector('[data-testid="recording-agent-intel-mac"]')?.textContent).toBe(
        "Intel Macs are not supported. The macOS packages run on Apple Silicon only.",
      );
      const platform = container.querySelector('select[aria-label="Recording Agent platform"]') as HTMLSelectElement;
      expect(platform.value).toBe("");
    } finally {
      Reflect.deleteProperty(window.navigator, "userAgentData");
    }
  });

  it("says when the paired agent is a different build from this controller", async () => {
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:49152", token: "tok", session_id: "ws-1" };
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.verifyBrowserRecorderBridgeAgent.mockResolvedValue({ status: "healthy", display_version: "0.1.0-dev", commit: "e497d9f" });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    expect(container.querySelector('[data-testid="recording-agent-build-notice"]')?.textContent).toBe(
      "This Recording Agent (0.1.0-dev) is a different build from this controller (1.4.0). If recording, conversion or saving misbehaves, disconnect, download the agent again and restart it. If this note stays after that, the controller's agent download is out of date; tell your administrator.",
    );

    // The same version from another commit is told apart by the commits.
    apiMock.verifyBrowserRecorderBridgeAgent.mockResolvedValue({ status: "healthy", version: "1.4.0", commit: "e497d9f" });
    await act(async () => {
      root.render(<RecordingStudio key="same-version" />);
    });
    await flushPromises();
    expect(container.querySelector('[data-testid="recording-agent-build-notice"]')?.textContent).toContain(
      "This Recording Agent (1.4.0, commit e497d9f) is a different build from this controller (1.4.0, commit abc1234).",
    );

    apiMock.verifyBrowserRecorderBridgeAgent.mockResolvedValue({ status: "healthy", version: "1.4.0", commit: "abc1234" });
    await act(async () => {
      root.render(<RecordingStudio key="same-build" />);
    });
    await flushPromises();
    expect(container.querySelector('[data-testid="recording-agent-build-notice"]')).toBeNull();
  });

  it("shows the selected Recording Agent platform and staged SHA-256", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    apiFetchMock.mockImplementation(async (input: string) => {
      if (
        input ===
        "/downloads/recording-agent/latest/checksum?platform=linux-amd64"
      ) {
        return {
          ok: true,
          headers: new Headers({ "content-type": "application/json" }),
          json: vi.fn().mockResolvedValue({
            algorithm: "sha-256",
            filename: "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
            sha256:
              "d8df2adeb0f3718d0beeebb225572273e1677b6208cef613c2378f3b3f41f3b2",
          }),
        };
      }
      return {
        ok: false,
        headers: new Headers({ "content-type": "application/json" }),
        json: vi.fn().mockResolvedValue({ error: "checksum not staged" }),
      };
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const platformSelect = container.querySelector(
      'select[aria-label="Recording Agent platform"]',
    ) as HTMLSelectElement | null;
    expect(platformSelect).not.toBeNull();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLSelectElement.prototype,
        "value",
      )!.set!;
      setter.call(platformSelect, "linux-amd64");
      platformSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();

    expect(apiFetchMock).toHaveBeenCalledWith(
      "/downloads/recording-agent/latest/checksum?platform=linux-amd64",
    );
    expect(container.textContent).toContain(
      "Download the APEX Load Recording Agent for Linux (x64)",
    );
    expect(container.textContent).toContain(
      "d8df2adeb0f3718d0beeebb225572273e1677b6208cef613c2378f3b3f41f3b2",
    );
    expect(container.textContent).toContain(
      "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
    );
  });

  it("streams a managed Recording Agent package through the native save bridge", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    apiFetchMock.mockImplementation(async (input: string) => {
      if (
        input ===
        "/downloads/recording-agent/latest/checksum?platform=linux-amd64"
      ) {
        return {
          ok: true,
          headers: new Headers({ "content-type": "application/json" }),
          json: vi.fn().mockResolvedValue({
            filename: "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
            sha256:
              "d8df2adeb0f3718d0beeebb225572273e1677b6208cef613c2378f3b3f41f3b2",
          }),
        };
      }
      return {
        ok: false,
        headers: new Headers(),
        json: vi.fn().mockResolvedValue({}),
      };
    });
    saveApiResourceViaBridgeMock
      .mockResolvedValueOnce("cancelled")
      .mockResolvedValue("saved");

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const platformSelect = container.querySelector(
      'select[aria-label="Recording Agent platform"]',
    ) as HTMLSelectElement | null;
    const downloadLink = Array.from(container.querySelectorAll("a")).find(
      (link) =>
        link.textContent?.includes("Download the APEX Load Recording Agent"),
    );
    expect(platformSelect).not.toBeNull();
    expect(downloadLink).toBeDefined();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLSelectElement.prototype,
        "value",
      )!.set!;
      setter.call(platformSelect, "linux-amd64");
      platformSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();
    await act(async () => {
      downloadLink?.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true }),
      );
    });
    await flushPromises();

    expect(saveApiResourceViaBridgeMock).toHaveBeenCalledWith(
      "/api/v1/downloads/recording-agent/latest?platform=linux-amd64",
      "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
    );
    expect(apiFetchMock).not.toHaveBeenCalledWith(
      "/downloads/recording-agent/latest?platform=linux-amd64",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).not.toContain(
      "APEX Load Recording Agent saved (Linux (x64))",
    );

    await act(async () => {
      downloadLink?.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true }),
      );
    });
    await flushPromises();
    expect(container.textContent).toContain(
      "APEX Load Recording Agent saved (Linux (x64))",
    );
  });

  it("streams a managed Recording Agent package in the desktop bootstrap browser", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    apiFetchMock.mockImplementation(async (input: string) => {
      if (
        input ===
        "/downloads/recording-agent/latest/checksum?platform=linux-amd64"
      ) {
        return {
          ok: true,
          headers: new Headers({ "content-type": "application/json" }),
          json: vi.fn().mockResolvedValue({
            filename: "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
            sha256:
              "d8df2adeb0f3718d0beeebb225572273e1677b6208cef613c2378f3b3f41f3b2",
          }),
        };
      }
      return {
        ok: false,
        headers: new Headers(),
        json: vi.fn().mockResolvedValue({}),
      };
    });
    hasDesktopApiCapabilityMock.mockReturnValue(true);

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const platformSelect = container.querySelector(
      'select[aria-label="Recording Agent platform"]',
    ) as HTMLSelectElement | null;
    const downloadLink = Array.from(container.querySelectorAll("a")).find(
      (link) =>
        link.textContent?.includes("Download the APEX Load Recording Agent"),
    );
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLSelectElement.prototype,
        "value",
      )!.set!;
      setter.call(platformSelect, "linux-amd64");
      platformSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();
    await act(async () => {
      downloadLink?.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true }),
      );
    });
    await flushPromises();

    expect(startDesktopBrowserDownloadMock).toHaveBeenCalledWith(
      "/api/v1/downloads/recording-agent/latest?platform=linux-amd64",
      "apexload-recording-agent-0.1.0-linux-amd64.tar.gz",
    );
    expect(apiFetchMock).not.toHaveBeenCalledWith(
      "/downloads/recording-agent/latest?platform=linux-amd64",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).toContain(
      "APEX Load Recording Agent download request opened (Linux (x64))",
    );
  });

  it("checks that the local recording agent answers, then pairs, on Connect", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    let resolvePair!: (value: any) => void;
    apiMock.pairBrowserRecorderBridge.mockReturnValueOnce(
      new Promise((resolve) => {
        resolvePair = resolve;
      }),
    );
    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    );
    expect(connectButton).toBeDefined();
    await act(async () => {
      connectButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.verifyBrowserRecorderBridgeAgent).toHaveBeenCalledWith(
      "http://127.0.0.1:27777",
    );
    // The agent answered: pairing is under way.
    expect(apiMock.pairBrowserRecorderBridge).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain(
      "Connecting to http://127.0.0.1:27777…",
    );
    expect(container.textContent).toContain("Connecting…");
    await act(async () => {
      resolvePair({
        origin: "http://127.0.0.1:27777",
        token: "token",
        session_id: "session",
        status: { availability: { available: true }, api_origin: "http://127.0.0.1:27777", paired: true },
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(container.textContent).toContain("Connected to the Recording Agent");
    expect(container.textContent).toContain("Start browser recording");
  });

  it("does not navigate to the dashboard shell when the agent download endpoint returns HTML", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    apiFetchMock.mockImplementation(async (input: string) => {
      if (input === "/downloads/recording-agent/latest?platform=linux-amd64") {
        return {
          ok: true,
          headers: new Headers({ "content-type": "text/html; charset=utf-8" }),
          blob: vi.fn().mockResolvedValue(new Blob(["<html>dashboard</html>"])),
        };
      }
      return {
        ok: false,
        headers: new Headers({ "content-type": "application/json" }),
        json: vi.fn().mockResolvedValue({ error: "checksum not staged" }),
      };
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const downloadLink = Array.from(container.querySelectorAll("a")).find(
      (link) =>
        link.textContent?.includes("Download the APEX Load Recording Agent"),
    );
    expect(downloadLink).toBeDefined();
    const platformSelect = container.querySelector(
      'select[aria-label="Recording Agent platform"]',
    ) as HTMLSelectElement | null;
    expect(platformSelect).not.toBeNull();
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLSelectElement.prototype,
        "value",
      )!.set!;
      setter.call(platformSelect, "linux-amd64");
      platformSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();
    await act(async () => {
      downloadLink!.dispatchEvent(
        new MouseEvent("click", { bubbles: true, cancelable: true }),
      );
    });
    await flushPromises();

    expect(apiFetchMock).toHaveBeenCalledWith(
      "/downloads/recording-agent/latest?platform=linux-amd64",
    );
    expect(downloadBlobMock).not.toHaveBeenCalled();
    expect(container.textContent).toContain(
      "Recording Agent download endpoint returned the dashboard instead of an agent archive",
    );
  });

  it("shows an actionable message when the local recording agent is not reachable", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    apiMock.verifyBrowserRecorderBridgeAgent.mockRejectedValueOnce(
      new TypeError("Failed to fetch"),
    );

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    );
    expect(connectButton).toBeDefined();
    await act(async () => {
      connectButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(container.textContent).toContain(
      "APEX Load Recording Agent is not reachable at http://127.0.0.1:27777",
    );
    expect(container.textContent).toContain(
      "Download and run the agent command",
    );
    // A missing agent is reported as such; no pairing is attempted.
    expect(apiMock.pairBrowserRecorderBridge).not.toHaveBeenCalled();
  });

  it("copies the bridge command without token argv and regenerates the pairing token", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await revealBridgeToken(container);

    const commandBefore =
      container.querySelector('[data-testid="browser-recorder-bridge-command"]')
        ?.textContent || "";
    const tokenBefore =
      container.querySelector('[data-testid="browser-recorder-bridge-token"]')
        ?.textContent || "";
    expect(commandBefore).toContain("--token-stdin");
    expect(commandBefore).not.toContain(tokenBefore);
    expect(commandBefore).toContain("--allow-origin 'http://localhost:3000'");
    expect(commandBefore).toContain("--allow-origin 'http://127.0.0.1:3000'");
    const copyButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.includes("Copy terminal command"),
    );
    expect(copyButton).toBeDefined();

    await act(async () => {
      copyButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenCalledWith(commandBefore);

    const copyTokenButton = Array.from(
      container.querySelectorAll("button"),
    ).find((button) => button.textContent?.includes("Copy pairing token"));
    expect(copyTokenButton).toBeDefined();
    await act(async () => {
      copyTokenButton!.dispatchEvent(
        new MouseEvent("click", { bubbles: true }),
      );
    });
    await flushPromises();

    expect(clipboardWriteMock).toHaveBeenCalledWith(tokenBefore);

    const regenerateButton = Array.from(
      container.querySelectorAll("button"),
    ).find((button) => button.textContent?.includes("Regenerate token"));
    expect(regenerateButton).toBeDefined();
    await act(async () => {
      regenerateButton!.dispatchEvent(
        new MouseEvent("click", { bubbles: true }),
      );
    });
    await flushPromises();

    const commandAfter =
      container.querySelector('[data-testid="browser-recorder-bridge-command"]')
        ?.textContent || "";
    const tokenAfter =
      container.querySelector('[data-testid="browser-recorder-bridge-token"]')
        ?.textContent || "";
    expect(commandAfter).toBe(commandBefore);
    expect(tokenAfter).toMatch(/^[0-9a-f]{48}$/);
    expect(tokenAfter).not.toBe(tokenBefore);
  });

  it("falls back to selection copy when browser clipboard permission is denied", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    clipboardWriteMock.mockRejectedValueOnce(
      new Error("Write permission denied"),
    );
    const originalExecCommand = document.execCommand;
    const execCommandMock = vi.fn().mockReturnValue(true);
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: execCommandMock,
    });

    try {
      await act(async () => {
        root.render(<RecordingStudio />);
      });
      await flushPromises();

      const command =
        container.querySelector(
          '[data-testid="browser-recorder-bridge-command"]',
        )?.textContent || "";
      const copyButton = Array.from(container.querySelectorAll("button")).find(
        (button) => button.textContent?.includes("Copy terminal command"),
      );
      expect(copyButton).toBeDefined();

      await act(async () => {
        copyButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      });
      await flushPromises();

      expect(clipboardWriteMock).toHaveBeenCalledWith(command);
      expect(execCommandMock).toHaveBeenCalledWith("copy");
      expect(container.textContent).toContain("Terminal command copied");
    } finally {
      Object.defineProperty(document, "execCommand", {
        configurable: true,
        value: originalExecCommand,
      });
    }
  });

  it("shows a manual-copy message when all clipboard paths are blocked", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    clipboardWriteMock.mockRejectedValueOnce(
      new Error("Write permission denied"),
    );
    const originalExecCommand = document.execCommand;
    const execCommandMock = vi.fn().mockReturnValue(false);
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: execCommandMock,
    });

    try {
      await act(async () => {
        root.render(<RecordingStudio />);
      });
      await flushPromises();

      const copyButton = Array.from(container.querySelectorAll("button")).find(
        (button) => button.textContent?.includes("Copy terminal command"),
      );
      expect(copyButton).toBeDefined();

      await act(async () => {
        copyButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
      });
      await flushPromises();

      expect(execCommandMock).toHaveBeenCalledWith("copy");
      expect(container.textContent).toContain(
        "Clipboard is blocked in this browser. Select the terminal command and press Cmd+C or Ctrl+C.",
      );
    } finally {
      Object.defineProperty(document, "execCommand", {
        configurable: true,
        value: originalExecCommand,
      });
    }
  });

  it("uses an already paired bridge as the browser recorder backend", async () => {
    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:49152",
      token: "tok",
      session_id: "ws-1",
    };
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: false, reason: "production mode" },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(apiMock.getBrowserRecorderBridgeStatus).toHaveBeenCalled();
    expect(
      container.querySelector(
        '[data-testid="browser-recorder-bridge-connected"]',
      ),
    ).not.toBeNull();
    expect(container.textContent).toContain(
      "Recording Agent: http://127.0.0.1:49152",
    );
  });

  it("does not offer browser recording when the controller omits browser recorder capability", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="browser-recorder-unavailable"]'),
    ).not.toBeNull();
    expect(container.textContent).toContain(
      "controller does not expose browser recording endpoints",
    );
    expect(
      Array.from(container.querySelectorAll("button")).some((button) =>
        button.textContent?.includes("Start browser recording"),
      ),
    ).toBe(false);
    expect(container.textContent).toContain("Proxy setup");
    expect(container.textContent).not.toContain("Download CA certificate");
  });

  it("adopts a live browser recording reported by the controller status", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: true },
        active: {
          id: "brec-1",
          name: "Browser Recording",
          status: "recording",
        },
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="browser-recorder-panel"]'),
    ).not.toBeNull();
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith("brec-1");
  });

  it("labels device presets as workstation emulation and threads the selected preset into start", async () => {
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
        />,
      );
    });
    await flushPromises();

    const deviceSelect = container.querySelector(
      'select[aria-label="Emulated device preset"]',
    ) as HTMLSelectElement;
    expect(deviceSelect).not.toBeNull();
    expect(deviceSelect.textContent).toContain("iphone 15 pro");
    expect(container.textContent).toContain("recording workstation");
    expect(container.textContent).toContain("They do not qualify Chrome on a physical iPad.");

    const urlInput = container.querySelector(
      'input[aria-label="Start URL address"]',
    ) as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLInputElement.prototype,
        "value",
      )!.set!;
      setter.call(urlInput, "app.example.com/login");
      urlInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        window.HTMLSelectElement.prototype,
        "value",
      )!.set!;
      setter.call(deviceSelect, "iphone_15_pro");
      deviceSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    const recordButton = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.includes("Start browser recording"),
    );
    await act(async () => {
      recordButton!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({ device_preset: "iphone_15_pro" }),
    );
  });

  it("offers an install affordance when browser recording is unavailable", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          code: "browsers_not_installed",
          reason: "Playwright Chromium is not installed on the controller host",
        },
        active: null,
        install: { status: "idle" },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const installBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.includes("Install recording browser"),
    );
    expect(installBtn).toBeDefined();
    await act(async () => {
      installBtn!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.installBrowserRecorder).toHaveBeenCalled();
  });

  it("keeps install failures visible and retryable when browser dependencies are missing", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "no recording browser installed",
        },
        active: null,
        install: { status: "failed", error: "download failed" },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const unavailable = container.querySelector(
      '[data-testid="browser-recorder-unavailable"]',
    );
    expect(unavailable?.textContent).toContain(
      "Recording browser install failed",
    );
    expect(unavailable?.textContent).toContain("download failed");
    expect(
      Array.from(unavailable?.querySelectorAll("button") || []).some((b) =>
        b.textContent?.includes("Install recording browser"),
      ),
    ).toBe(true);
  });

  it("exposes proxy setup as a named disclosure button", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const setupToggle = container.querySelector<HTMLButtonElement>(
      "button.rec-setup-toggle",
    );
    expect(setupToggle).not.toBeNull();
    expect(setupToggle?.getAttribute("aria-expanded")).toBe("false");
    expect(setupToggle?.getAttribute("aria-controls")).toBe(
      "recording-proxy-setup-steps",
    );

    await act(async () => {
      setupToggle?.click();
    });

    expect(setupToggle?.getAttribute("aria-expanded")).toBe("true");
    expect(
      container.querySelector("#recording-proxy-setup-steps"),
    ).not.toBeNull();
  });

  it("loads only a bounded request tail for the live recorder feed", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: {
        id: "rec-live",
        name: "Live Capture",
        status: "recording",
        request_count: 250,
        started_at: "2026-05-12T20:00:00Z",
      },
      browser: {
        availability: { available: true },
        active: null,
        install: { status: "idle" },
      },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-live",
      name: "Live Capture",
      status: "recording",
      request_count: 250,
      last_seq: 250,
      started_at: "2026-05-12T20:00:00Z",
      requests: [],
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(apiMock.getRecording).toHaveBeenCalledWith("rec-live", {
      tail: 20,
    });
    expect(
      container.querySelector(".rec-active-stats .rec-stat")?.textContent,
    ).toBe("250Requests");
  });

  it("offers only browser actions, with the reason, on a controller whose proxy this browser cannot use", async () => {
    // No earlier proxy recordings: nothing keeps the proxy method around.
    apiMock.listRecordings.mockResolvedValue({ sessions: [], count: 0 });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: {
        available: false,
        running: false,
        reason_code: "production_disabled",
        reason:
          "recording proxy is disabled in production mode; set APEXLOAD_RECORDER_PROXY_ALLOW_PRODUCTION=true to opt in explicitly",
        private_targets_allowed: false,
      },
      local_client: false,
      active: null,
      browser: {
        availability: {
          available: false,
          code: "production_disabled",
          reason:
            "browser recording launches a headed browser on the controller host and is disabled in production mode (set APEXLOAD_BROWSER_RECORDER=on to override)",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const buttons = Array.from(container.querySelectorAll("button")).map(
      (button) => button.textContent,
    );
    expect(buttons).not.toContain("HTTP proxy (advanced)");
    expect(buttons).not.toContain("HTTP proxy");
    const note = container.querySelector(
      '[data-testid="recording-proxy-unavailable"]',
    )!;
    expect(note.textContent).toContain(
      "HTTP proxy recording isn't available on this controller, so recording uses browser actions.",
    );
    expect(note.querySelector("details.rec-admin-details")?.textContent).toContain(
      "APEXLOAD_RECORDER_PROXY_ALLOW_PRODUCTION",
    );
    const proxyCard = container.querySelector<HTMLElement>(
      '[data-testid="rec-proxy-recorder-option"]',
    )!;
    expect(proxyCard.hidden).toBe(true);
    // The workstation path leads; the operator's switch is tucked away.
    const browserCard = container.querySelector(
      '[data-testid="browser-recorder-unavailable"]',
    )!;
    expect(browserCard.textContent).toContain(
      "This controller can't open a browser for you, so the browser opens on your computer instead",
    );
    expect(browserCard.textContent).not.toContain("You can also record HTTP traffic");
    expect(browserCard.querySelector(".rec-browser-unavailable")).toBeNull();
    expect(browserCard.querySelector("details.rec-admin-details")?.textContent).toContain(
      "APEXLOAD_BROWSER_RECORDER=on",
    );
  });

  it("says a loopback-only proxy serves only browsers on the controller's host", async () => {
    // No earlier proxy recordings: nothing keeps the proxy method around.
    apiMock.listRecordings.mockResolvedValue({ sessions: [], count: 0 });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: {
        available: false,
        running: true,
        reason_code: "loopback_only",
        reason: "the recording proxy listens on 127.0.0.1:8081 on the controller host",
      },
      local_client: false,
      active: null,
      browser: { availability: { available: true }, active: null },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="recording-proxy-unavailable"]')
        ?.textContent,
    ).toContain("this controller's proxy only accepts browsers on its own host");
    // The browser opens where the controller runs, not "on this machine".
    expect(container.textContent).toContain(
      "Opens Chromium on the controller's host and records what you do.",
    );
    expect(container.textContent).toContain(
      "Chromium opens on the controller's host with a small recording bar",
    );
  });

  it("describes the bar's advanced panel only while the sidebar is allowed", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      local_client: true,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    expect(container.textContent).toContain(
      "hide to a tab; its ⋯ button opens sections, transactions, notes and recent steps. Manage the session",
    );

    const advanced = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Advanced options",
    );
    await act(async () => {
      advanced!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    const sidebar = Array.from(container.querySelectorAll("label")).find((label) =>
      label.textContent?.includes("Allow the in-page advanced sidebar"),
    )!.querySelector("input") as HTMLInputElement;
    await act(async () => {
      sidebar.click();
    });

    expect(sidebar.checked).toBe(false);
    expect(container.textContent).not.toContain("its ⋯ button");
    expect(container.textContent).toContain("hide to a tab. Manage the session");
  });

  it("returns to browser actions when the proxy becomes unavailable", async () => {
    // Only the status poll's interval is faked, so the next poll can be run now.
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    onTestFinished(() => {
      vi.useRealTimers();
    });
    apiMock.listRecordings.mockResolvedValue({ sessions: [], count: 0 });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true, private_targets_allowed: true },
      local_client: true,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    const proxyButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "HTTP proxy (advanced)",
    )!;
    await act(async () => {
      proxyButton.click();
    });
    expect(
      container.querySelector<HTMLElement>('[data-testid="rec-proxy-recorder-option"]')!.hidden,
    ).toBe(false);

    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: false, running: false, reason_code: "stopped", reason: "the recording proxy has stopped" },
      local_client: true,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    // The studio's next status poll (every 2 s) learns the proxy is gone.
    await act(async () => {
      vi.advanceTimersByTime(2000);
    });
    await flushPromises();
    expect(
      Array.from(container.querySelectorAll("button")).some(
        (button) => button.textContent === "HTTP proxy (advanced)",
      ),
    ).toBe(false);
    expect(
      container.querySelector<HTMLElement>('[data-testid="rec-proxy-recorder-option"]')!.hidden,
    ).toBe(true);
  });

  it("keeps earlier proxy recordings reachable when the proxy can no longer record", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: false, running: false, reason_code: "production_disabled", reason: "disabled in production mode" },
      local_client: false,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-old",
          name: "Last week",
          status: "stopped",
          started_at: "2026-10-01T10:00:00Z",
          request_count: 4,
          filters: { exclude_static: true },
        },
      ],
      count: 1,
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    // A new proxy recording cannot start, so the method is not offered...
    expect(
      Array.from(container.querySelectorAll("button")).some(
        (button) => button.textContent === "HTTP proxy (advanced)",
      ),
    ).toBe(false);
    expect(
      container.querySelector('[data-testid="recording-proxy-unavailable"]'),
    ).not.toBeNull();
    // ...but the earlier recording is in Recent recordings and converts.
    const recent = container.querySelector('[data-testid="recent-recordings"]');
    expect(recent?.textContent).toContain("Last week");
    expect(recent?.textContent).toContain("HTTP proxy");
    expect(
      Array.from(container.querySelectorAll("button")).some(
        (button) => button.textContent === "Convert to script",
      ),
    ).toBe(true);
    expect(container.textContent).not.toContain("Proxy setup");
    expect(
      Array.from(container.querySelectorAll("button")).some(
        (button) => button.textContent?.includes("Start recording"),
      ),
    ).toBe(false);
  });

  it("does not offer to install the browser on the controller for a paired agent's missing browser", async () => {
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "tok", session_id: "s-1" };
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true },
      local_client: true,
      active: null,
      browser: { availability: { available: true }, active: null, install: { status: "idle" } },
    });
    apiMock.getBrowserRecorderBridgeStatus.mockResolvedValue({
      bridge: {
        availability: {
          available: false,
          code: "browsers_not_installed",
          reason: "Playwright Chromium is not available on the controller host; install the recording browser and retry",
        },
        active: null,
      },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const card = container.querySelector('[data-testid="browser-recorder-unavailable"]')!;
    expect(card.textContent).not.toContain("isn't installed on this controller");
    expect(card.textContent).toContain("If the agent is not running, run the command again on your computer");
    expect(
      Array.from(card.querySelectorAll("button")).some((button) =>
        button.textContent?.includes("Install recording browser"),
      ),
    ).toBe(false);
  });

  it("warns before recording that private addresses are blocked, and counts blocked requests live", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true, private_targets_allowed: false },
      local_client: true,
      active: {
        id: "rec-blocked",
        name: "Intranet",
        status: "recording",
        request_count: 0,
        started_at: new Date().toISOString(),
      },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-blocked",
      name: "Intranet",
      status: "recording",
      request_count: 0,
      rejected_requests: 2,
      last_rejected_host: "10.1.2.3",
      started_at: new Date().toISOString(),
      requests: [],
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(
      container.querySelector('[data-testid="recording-proxy-rejected"]')
        ?.textContent,
    ).toContain(
      "2 requests were blocked because 10.1.2.3 is a private or internal address; they were not recorded.",
    );
    // Traffic is arriving, so the "is the browser using the proxy?" hint stays away.
    expect(container.querySelector('[data-testid="recording-proxy-quiet"]')).toBeNull();

    const setupToggle = container.querySelector<HTMLButtonElement>("button.rec-setup-toggle")!;
    await act(async () => {
      setupToggle.click();
    });
    expect(
      container.querySelector('[data-testid="recording-proxy-public-only"]')
        ?.textContent,
    ).toContain("This controller's proxy records public addresses only.");
  });

  it("suggests checking the browser's proxy when a recording stays empty", async () => {
    const startedAt = new Date(Date.now() - 60_000).toISOString();
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true, private_targets_allowed: true },
      local_client: true,
      active: { id: "rec-quiet", name: "Quiet", status: "recording", request_count: 0, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-quiet",
      name: "Quiet",
      status: "recording",
      request_count: 0,
      started_at: startedAt,
      requests: [],
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    const quiet = container.querySelector('[data-testid="recording-proxy-quiet"]');
    expect(quiet?.textContent).toContain(
      "No requests yet. Check that your browser sends its traffic through localhost:8081.",
    );
    expect(container.querySelector("#recording-proxy-setup-steps")).toBeNull();
    await act(async () => {
      Array.from(quiet!.querySelectorAll("button")).find((button) => button.textContent === "Show proxy setup")!.click();
    });
    expect(container.querySelector("#recording-proxy-setup-steps")).not.toBeNull();
    // Stopping is the normal end of a recording, not a destructive action.
    const stop = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Stop recording",
    );
    expect(stop?.className).toBe("btn btn-secondary rec-stop-btn");
  });

  it("names transactions and notes on a live proxy recording", async () => {
    const startedAt = new Date(Date.now() - 60_000).toISOString();
    const live = {
      id: "rec-device",
      name: "Device sign-in",
      status: "recording",
      request_count: 1,
      started_at: startedAt,
      filters: { exclude_static: true },
    };
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true, private_targets_allowed: true },
      local_client: true,
      active: { id: live.id, name: live.name, status: "recording", request_count: 1, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      ...live,
      requests: [{ seq: 1, method: "GET", url: "https://login.example.com/authorize", path: "/authorize", host: "login.example.com", status_code: 200, response_time_ms: 12, content_type: "text/html", body: "", think_time_ms: 0, is_static: false, timestamp: startedAt }],
    });
    // Marker responses are summaries: no requests, and no open_transactions once none is open.
    apiMock.startRecordingTransaction.mockResolvedValue({
      session: { ...live, open_transactions: ["Login"] },
      marker: { kind: "transaction_start", name: "Login", timestamp: startedAt },
    });
    apiMock.endRecordingTransaction.mockResolvedValue({
      session: live,
      marker: { kind: "transaction_end", name: "Login", timestamp: startedAt },
    });
    apiMock.addRecordingNote.mockResolvedValue({
      session: live,
      marker: { kind: "note", text: "approve on the device", timestamp: startedAt },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    const typeInto = async (label: string, value: string) => {
      const input = container.querySelector(`input[aria-label="${label}"]`) as HTMLInputElement;
      await act(async () => {
        Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")!.set!.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
      return input;
    };
    const click = async (text: string) => {
      await act(async () => {
        Array.from(container.querySelectorAll("button")).find((button) => button.textContent?.trim() === text)!.click();
      });
      await flushPromises();
    };

    await click("Start transaction");
    expect(apiMock.startRecordingTransaction).not.toHaveBeenCalled();
    expect(container.textContent).toContain("Enter a transaction name");

    const nameInput = await typeInto("Transaction name", " Login ");
    await click("Start transaction");
    expect(apiMock.startRecordingTransaction).toHaveBeenCalledWith("rec-device", "Login");
    expect(nameInput.value).toBe("");
    expect(container.querySelector('[data-testid="open-transaction"]')?.textContent).toContain("Login");
    // The live feed keeps its requests across the summary response.
    expect(container.querySelector(".rec-live-feed")?.textContent).toContain("/authorize");

    await click("End transaction");
    expect(apiMock.endRecordingTransaction).toHaveBeenCalledWith("rec-device", "Login");
    expect(container.querySelector('[data-testid="open-transaction"]')).toBeNull();

    await typeInto("Note", "approve on the device");
    await click("Add note");
    expect(apiMock.addRecordingNote).toHaveBeenCalledWith("rec-device", "approve on the device");
    expect(container.textContent).toContain("Note added — it will attach to the next recorded request");

    // A transaction still open at the stop is ended there, and the tester is told.
    apiMock.stopRecording.mockResolvedValue({
      ...live,
      status: "stopped",
      markers: [
        { kind: "transaction_start", name: "Search", timestamp: startedAt },
        { kind: "transaction_end", name: "Search", timestamp: startedAt, auto: true },
      ],
    });
    await click("Stop recording");
    expect(apiMock.stopRecording).toHaveBeenCalledWith("rec-device");
    expect(container.textContent).toContain('Ended "Search", still open at the stop');
  });

  it("labels the proxy recording fields for assistive technology", async () => {
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);
    for (const [id, name] of [
      ["rec-proxy-session-name", "Session name"],
      ["rec-proxy-include-hosts", "Include hosts"],
      ["rec-proxy-exclude-hosts", "Exclude hosts"],
      ["rec-browser-session-name", "Session name"],
    ]) {
      const input = container.querySelector(`#${id}`) as HTMLInputElement | null;
      expect(input, id).not.toBeNull();
      expect(input!.labels?.[0]?.textContent).toContain(name);
    }
  });

  it("fetches the complete request list before opening a summary session", async () => {
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-summary",
          name: "Large Capture",
          status: "stopped",
          request_count: 125,
          started_at: "2026-05-12T20:00:00Z",
          filters: { exclude_static: true },
        },
      ],
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-summary",
      name: "Large Capture",
      status: "stopped",
      request_count: 125,
      started_at: "2026-05-12T20:00:00Z",
      requests: Array.from({ length: 125 }, (_, index) => ({
        seq: index + 1,
        timestamp: "2026-05-12T20:00:01Z",
        method: "GET",
        url: `https://shop.example.com/items/${index + 1}`,
        path: `/items/${index + 1}`,
        host: "shop.example.com",
        status_code: 200,
        response_time_ms: 10,
        content_type: "application/json",
        body: "",
        think_time_ms: 0,
        is_static: false,
      })),
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    const select = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Select recording session Large Capture"]',
    );
    expect(select).not.toBeNull();

    await act(async () => {
      select?.click();
    });
    await flushPromises();

    expect(apiMock.getRecording).toHaveBeenCalledWith("rec-summary", {
      includeRequests: true,
    });
    expect(container.textContent).toContain("Request detail: Large Capture");
    expect(container.textContent).toContain("125 requests");
  });

  it("starts the new project refresh immediately and ignores the previous project response", async () => {
    let resolveOld!: (value: { sessions: any[] }) => void;
    const oldRequest = new Promise<{ sessions: any[] }>((resolve) => {
      resolveOld = resolve;
    });
    apiMock.listRecordings.mockImplementation((projectId?: string) => {
      if (projectId === "proj-1") return oldRequest;
      return Promise.resolve({
        sessions: [
          {
            id: "rec-new",
            name: "New Project Capture",
            status: "stopped",
            started_at: "2026-05-12T20:00:00Z",
            requests: [],
            filters: { exclude_static: true },
          },
        ],
      });
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Old" } as any}
        />,
      );
      await Promise.resolve();
    });
    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-2", name: "New" } as any}
        />,
      );
    });
    await flushPromises();

    expect(apiMock.listRecordings).toHaveBeenCalledWith("proj-2");
    expect(container.textContent).toContain("New Project Capture");

    await act(async () => {
      resolveOld({
        sessions: [
          {
            id: "rec-old",
            name: "Old Project Capture",
            status: "stopped",
            started_at: "2026-05-12T20:00:00Z",
            requests: [],
            filters: { exclude_static: true },
          },
        ],
      });
      await Promise.resolve();
    });
    expect(container.textContent).toContain("New Project Capture");
    expect(container.textContent).not.toContain("Old Project Capture");
  });

  it("starts a fresh refresh and ignores the old response when the recorder API origin changes", async () => {
    let resolveOld!: (value: { sessions: any[] }) => void;
    const oldRequest = new Promise<{ sessions: any[] }>((resolve) => {
      resolveOld = resolve;
    });
    apiMock.listRecordings
      .mockImplementationOnce(() => oldRequest)
      .mockResolvedValueOnce({
        sessions: [
          {
            id: "rec-bridge",
            name: "Bridge Origin Capture",
            status: "stopped",
            started_at: "2026-05-12T20:00:00Z",
            requests: [],
            filters: { exclude_static: true },
          },
        ],
      });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
      await Promise.resolve();
    });
    apiMock.browserRecorderRequestScope =
      "bridge:http://127.0.0.1:8765:bridge-session-2";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();

    expect(apiMock.listRecordings).toHaveBeenCalledTimes(2);
    expect(container.textContent).toContain("Bridge Origin Capture");

    await act(async () => {
      resolveOld({
        sessions: [
          {
            id: "rec-controller",
            name: "Controller Origin Capture",
            status: "stopped",
            started_at: "2026-05-12T20:00:00Z",
            requests: [],
            filters: { exclude_static: true },
          },
        ],
      });
      await Promise.resolve();
    });
    expect(container.textContent).toContain("Bridge Origin Capture");
    expect(container.textContent).not.toContain("Controller Origin Capture");
  });

  it("ignores a bridge pairing result after the recorder API origin changes", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    let resolvePair!: (value: any) => void;
    apiMock.pairBrowserRecorderBridge.mockReturnValueOnce(
      new Promise((resolve) => {
        resolvePair = resolve;
      }),
    );

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    )!;
    await act(async () => {
      connectButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.pairBrowserRecorderBridge).toHaveBeenCalledTimes(1);

    apiMock.browserRecorderRequestScope =
      "bridge:http://127.0.0.1:8765:bridge-session-new";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    await act(async () => {
      resolvePair({
        origin: "http://127.0.0.1:27777",
        token: "old-token",
        session_id: "old-session",
        status: {
          availability: { available: true },
          api_origin: "http://127.0.0.1:27777",
          paired: true,
        },
      });
      await Promise.resolve();
    });

    expect(container.textContent).not.toContain("Connected to the Recording Agent");
    expect(container.textContent).not.toContain("Connected to http://127.0.0.1:27777");
  });

  it("accepts the recorder scope transition created by its own successful pairing", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    let resolvePair!: (value: any) => void;
    apiMock.pairBrowserRecorderBridge.mockReturnValueOnce(
      new Promise((resolve) => {
        resolvePair = resolve;
      }),
    );

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    )!;
    await act(async () => {
      connectButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();
    expect(apiMock.pairBrowserRecorderBridge).toHaveBeenCalledTimes(1);

    apiMock.browserRecorderRequestScope =
      "bridge:http://127.0.0.1:27777:paired-session";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await act(async () => {
      resolvePair({
        origin: "http://127.0.0.1:27777",
        token: "paired-token",
        session_id: "paired-session",
        status: {
          availability: { available: true },
          api_origin: "http://127.0.0.1:27777",
          paired: true,
        },
      });
      await Promise.resolve();
    });

    expect(container.textContent).toContain("Connected to the Recording Agent");
    expect(container.textContent).toContain("Start browser recording");
  });

  it("keeps the connect and disconnect confirmations when the studio moves to and from the agent afterwards", async () => {
    apiMock.getRecorderStatus.mockResolvedValue(unavailableBrowserStatus);
    apiMock.pairBrowserRecorderBridge.mockResolvedValueOnce({
      origin: "http://127.0.0.1:27777",
      token: "paired-token",
      session_id: "paired-session",
      status: { availability: { available: true }, api_origin: "http://127.0.0.1:27777", paired: true },
    });
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    const connect = Array.from(container.querySelectorAll("button")).find((button) => button.textContent === "Connect")!;
    await act(async () => {
      connect.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    await flushPromises();

    // In a browser the move to the agent renders after pairing has finished.
    apiMock.browserRecorderBridge = { origin: "http://127.0.0.1:27777", token: "paired-token", session_id: "paired-session" };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:paired-session";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    expect(container.textContent).toContain("Connected to the Recording Agent");

    const disconnect = Array.from(container.querySelectorAll("button")).find((button) => button.textContent === "Disconnect")!;
    await act(async () => {
      disconnect.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    apiMock.browserRecorderBridge = null;
    apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    expect(container.textContent).toContain("Disconnected from the Recording Agent");
  });

  it("ignores an agent verification result after the recorder API origin changes", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason: "browser recording is disabled in production mode",
        },
        active: null,
      },
    });
    let resolveVerify!: (value: { status: string; version: string }) => void;
    apiMock.verifyBrowserRecorderBridgeAgent.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveVerify = resolve;
      }),
    );

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    const connectButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent === "Connect",
    )!;
    act(() => {
      connectButton.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    apiMock.browserRecorderRequestScope =
      "bridge:http://127.0.0.1:8765:bridge-session-new";
    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Project" } as any} />);
    });
    await flushPromises();
    await act(async () => {
      resolveVerify({ status: "healthy", version: "old" });
      await Promise.resolve();
    });

    expect(container.textContent).not.toContain(
      "APEX Load Recording Agent is running at http://127.0.0.1:27777",
    );
    // Nor does the stale check go on to pair with the old origin.
    expect(apiMock.pairBrowserRecorderBridge).not.toHaveBeenCalled();
  });

  it("ignores a recorder action that completes after the active project changes", async () => {
    let resolveStart!: (value: {
      session: any;
      proxy_addr: string;
      ca_cert_path: string;
    }) => void;
    const startRequest = new Promise<{
      session: any;
      proxy_addr: string;
      ca_cert_path: string;
    }>((resolve) => {
      resolveStart = resolve;
    });
    apiMock.startRecording.mockImplementationOnce(() => startRequest);

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Old" } as any}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);
    const startButton = Array.from(container.querySelectorAll("button")).find(
      (button) => button.textContent?.trim() === "Start recording",
    );
    expect(startButton).toBeDefined();
    await act(async () => {
      startButton?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-2", name: "New" } as any}
        />,
      );
    });
    await flushPromises();
    await act(async () => {
      resolveStart({
        session: {
          id: "rec-old-project",
          name: "Old Project Recording",
          status: "recording",
          started_at: "2026-05-12T20:00:00Z",
          requests: [],
          filters: { exclude_static: true },
        },
        proxy_addr: ":8081",
        ca_cert_path: "artifacts/recorder/ca-cert.pem",
      });
      await Promise.resolve();
    });

    expect(container.textContent).not.toContain("Old Project Recording");
    expect(container.textContent).toContain("New recording");
  });

  it("does not offer install as a fix for no-display Docker controllers", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: {
          available: false,
          reason:
            "no display detected on the controller host for a headed browser",
        },
        active: null,
        install: {
          status: "failed",
          error:
            "could not install driver: could not run driver: fork/exec /usr/bin/node: no such file or directory",
        },
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const unavailable = container.querySelector(
      '[data-testid="browser-recorder-unavailable"]',
    );
    expect(unavailable?.textContent).toContain(
      "no display detected on the controller host for a headed browser",
    );
    expect(unavailable?.textContent).toContain(
      "Installing the browser cannot add a display",
    );
    expect(unavailable?.textContent).toContain(
      "Recording browser install failed",
    );
    expect(unavailable?.textContent).toContain("/usr/bin/node");
    expect(
      Array.from(unavailable?.querySelectorAll("button") || []).some((b) =>
        b.textContent?.includes("Install recording browser"),
      ),
    ).toBe(false);
  });
  const clickRecordingControl = async (label: string) => {
    const button =
      container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`) ??
      Array.from(container.querySelectorAll<HTMLButtonElement>("button[aria-label]")).find(
        (candidate) => candidate.getAttribute("aria-label")?.startsWith(`${label} — `),
      ) ??
      null;
    expect(button).not.toBeNull();
    await act(async () => button!.click());
  };

  it.each([false, true])("session selection response late=%s respects newest selection", async (late) => {
    const a = recordingSelectionFixture("A");
    const b = { ...recordingSelectionFixture("B"), requests: [recordedSelectionRequest("B")] };
    let resolveA!: (value: typeof b) => void;
    apiMock.listRecordings.mockResolvedValue({ sessions: [a, b] });
    apiMock.getRecording.mockImplementation(() => new Promise(resolve => { resolveA = resolve; }));
    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    await clickRecordingControl("Select recording session A");
    if (!late) await act(async () => resolveA({ ...a, requests: [recordedSelectionRequest("A")] }));
    await clickRecordingControl("Select recording session B");
    expect(container.textContent).toContain("Request detail: B");
    if (late) await act(async () => resolveA({ ...a, requests: [recordedSelectionRequest("A")] }));
    expect(container.textContent).toContain("Request detail: B");
  });

  it.each([false, true])("save response late=%s preserves another session draft", async (late) => {
    const a = { ...recordingSelectionFixture("A"), requests: [recordedSelectionRequest("A")] };
    const b = { ...recordingSelectionFixture("B"), requests: [recordedSelectionRequest("B")] };
    let resolveSave!: (value: ReturnType<typeof recordedSelectionRequest>) => void;
    apiMock.listRecordings.mockResolvedValue({ sessions: [a, b] });
    apiMock.updateRecordedRequest.mockReset();
    apiMock.updateRecordedRequest.mockImplementationOnce(() => new Promise(resolve => { resolveSave = resolve; }));
    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    await clickRecordingControl("Select recording session A");
    await clickRecordingControl("Select request 1");
    const save = Array.from(container.querySelectorAll("button")).find(button => button.textContent === "Save request")!;
    await act(async () => save.click());
    if (!late) await act(async () => resolveSave({ ...recordedSelectionRequest("A"), step_name: "A saved" }));
    await clickRecordingControl("Select recording session B");
    await clickRecordingControl("Select request 1");
    const draft = () => container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    expect(draft().value).toBe("B");
    if (late) await act(async () => resolveSave({ ...recordedSelectionRequest("A"), step_name: "A saved" }));
    expect(draft().value).toBe("B");
  });

  it("allows renaming the proxy Script name at save/edit time without resetting SecretBindingReview or ParameterizationReview (R-8)", async () => {
    const onEdit = vi.fn();
    const onImported = vi.fn();
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
      secret_binding_requirements: [
        {
          id: "proxy-token",
          path: "/actions/0/headers/Authorization",
          label: "Authorization header",
          context: "GET /",
          suggested_name: "API_TOKEN",
          replacement: "Bearer {{secret.API_TOKEN}}",
        },
      ],
      parameterization: {
        suggestions: [
          {
            id: "pz_proxy_item",
            kind: "data_param",
            var_name: "item_id",
            replacement: "{{var.item_id}}",
            confidence: 0.9,
            rule_id: "data_param.query",
            rationale: "query item",
            auto_apply: true,
            high_risk: false,
          },
        ],
        summary: { total: 1 },
      },
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Web" } as any}
          onEdit={onEdit}
          onImported={onImported}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    await openProxyTab(container, "Credentials");
    const secretNameInput = container.querySelector<HTMLInputElement>(
      '.rec-proxy-review .rec-credentials-panel .secret-binding-review input[type="text"]',
    )!;
    await act(async () => setInput(secretNameInput, "CUSTOM_PROXY_SECRET"));

    const scriptNameInput = container.querySelector<HTMLInputElement>(
      "#rec-proxy-script-name",
    )!;
    expect(scriptNameInput).not.toBeNull();
    expect(scriptNameInput.value).toBe("Checkout Preview");

    await act(async () => setInput(scriptNameInput, "Renamed Proxy Flow"));

    // Renaming Script name preserves SecretBindingReview edits, ParameterizationReview, and convertResult without re-converting
    expect(apiMock.previewRecordingConversion).toHaveBeenCalledTimes(1);
    expect(
      container.querySelector<HTMLInputElement>(
        '.rec-proxy-review .rec-credentials-panel .secret-binding-review input[type="text"]',
      )?.value,
    ).toBe("CUSTOM_PROXY_SECRET");
    await openProxyTab(container, "Data & parameters");
    expect(container.querySelector(".rec-proxy-review .rec-data-panel .paramize-review")).not.toBeNull();
    await openProxyTab(container, "Review");
    expect(container.querySelector(".rec-convert-result")?.textContent).toContain(
      "Renamed Proxy Flow",
    );

    const editBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Open in Visual Editor",
    )!;
    await act(async () => editBtn.click());
    await flushPromises();
    expect(onEdit).toHaveBeenCalledWith(
      expect.objectContaining({ name: "Renamed Proxy Flow", protocol: "http" }),
    );

    const saveBtn = container.querySelector<HTMLButtonElement>(
      ".rec-proxy-review .rec-review-header-cta .btn-primary",
    )!;
    await act(async () => saveBtn.click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ name: "Renamed Proxy Flow" })],
      }),
    );
  });

  it("prompts before saving proxy conversions when user-modified ParameterizationReview checkboxes are unapplied (R-12)", async () => {
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id=99" }],
      },
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [
          {
            id: "pz_proxy_99",
            kind: "data_param",
            var_name: "order_id",
            replacement: "{{var.order_id}}",
            confidence: 0.7,
            rule_id: "data_param.query",
            rationale: "query param",
            auto_apply: false,
            high_risk: false,
          },
        ],
        summary: { total: 1 },
      },
    });
    apiMock.applyImportParameterization.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id={{var.order_id}}" }],
      },
      diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz_proxy_99" }],
      applied_count: 1,
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = () =>
      Array.from(container.querySelectorAll("button")).find(
        (b) => b.textContent?.trim() === "Convert to script",
      )!;
    await act(async () => convertBtn().click());
    await flushPromises();

    await openProxyTab(container, "Data & parameters");
    const checkbox = () =>
      container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;
    await act(async () => checkbox().click());
    expect(checkbox().checked).toBe(true);

    const saveBtn = () =>
      Array.from(container.querySelectorAll("button")).find(
        (b) => b.textContent?.trim() === "Save to script library",
      )!;
    await act(async () => saveBtn().click());
    await flushPromises();

    const modal = () =>
      document.body.querySelector<HTMLElement>(
        '[role="dialog"][data-testid="unapplied-parameterization-modal"]',
      );
    expect(modal()).not.toBeNull();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();

    // 1) Cancel leaves nothing saved
    await act(async () => {
      Array.from(modal()!.querySelectorAll("button"))
        .find((b) => b.textContent === "Cancel")!
        .click();
    });
    expect(modal()).toBeNull();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();

    // 2) Save without applying saves unparameterized script immediately
    await act(async () => saveBtn().click());
    await flushPromises();
    await act(async () => {
      Array.from(modal()!.querySelectorAll("button"))
        .find((b) => b.textContent === "Save without applying")!
        .click();
    });
    await flushPromises();
    expect(apiMock.applyImportParameterization).not.toHaveBeenCalled();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(apiMock.commitGenericImportBatch).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scripts: [
          expect.objectContaining({
            actions: [expect.objectContaining({ target: "/?id=99" })],
          }),
        ],
      }),
    );

    // 3) Convert again, toggle checkbox, and choose Apply selected changes -> applies parameterization and saves updated script
    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => checkbox().click());
    await act(async () => saveBtn().click());
    await flushPromises();
    await act(async () => {
      Array.from(modal()!.querySelectorAll("button"))
        .find((b) => b.textContent === "Apply selected changes")!
        .click();
    });
    await flushPromises();
    await flushPromises();
    expect(apiMock.applyImportParameterization).toHaveBeenCalledTimes(1);
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2);
    expect(apiMock.commitGenericImportBatch).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scripts: [
          expect.objectContaining({
            actions: [expect.objectContaining({ target: "/?id={{var.order_id}}" })],
          }),
        ],
      }),
    );
  });

  it("marks proxy and Salesforce conversion drafts stale when recorded requests mutate and re-enables saving after Refresh conversion (R-2)", async () => {
    const req1 = {
      seq: 1,
      timestamp: "2026-05-12T20:00:01Z",
      method: "POST",
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
      status_code: 200,
      response_time_ms: 45,
      think_time_ms: 0,
      content_type: "application/x-www-form-urlencoded",
      body: "message=%7B%7D",
      is_static: false,
      excluded: false,
    };
    const sfSession = {
      id: "rec-sf",
      name: "SF Capture",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      requests: [req1],
      filters: { exclude_static: true },
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfSession] });
    apiMock.getRecording.mockResolvedValue(sfSession);
    apiMock.updateRecordedRequest.mockResolvedValue({ ...req1, excluded: true });

    await act(async () => root.render(<RecordingStudio onEdit={vi.fn()} />));
    await flushPromises();

    await clickRecordingControl("Select recording session SF Capture");
    await flushPromises();

    const convertBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const sfAnalyzeBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.includes("Salesforce"),
    );
    if (sfAnalyzeBtn) {
      await act(async () => sfAnalyzeBtn.click());
      await flushPromises();
    }

    const proxySaveBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"),
      ).find((b) => b.textContent?.includes("Save to script library"))!;
    const proxyEditBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
      ).find((b) => b.textContent?.includes("Open in Visual Editor"))!;
    expect(proxySaveBtn().disabled).toBe(false);
    expect(proxyEditBtn().disabled).toBe(false);

    // Mutate request via Exclude button -> marks conversion stale, renders role=status notice, switches CTA to Convert to script & disables Edit
    const excludeBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Exclude",
    )!;
    await act(async () => excludeBtn.click());
    await flushPromises();

    const staleNotice = container.querySelector<HTMLElement>(
      '[data-testid="proxy-conversion-stale"]',
    )!;
    expect(staleNotice).not.toBeNull();
    expect(staleNotice.getAttribute("role")).toBe("status");
    expect(staleNotice.textContent).toContain(
      "Recorded requests changed since this conversion. Refresh conversion before saving.",
    );
    expect(proxySaveBtn()).toBeUndefined();
    expect(proxyEditBtn().disabled).toBe(true);

    // Clicking Refresh conversion re-runs conversion and clears stale state
    const refreshBtn = Array.from(staleNotice.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Refresh conversion",
    )!;
    await act(async () => refreshBtn.click());
    await flushPromises();

    expect(apiMock.previewRecordingConversion).toHaveBeenCalledTimes(2);
    expect(container.querySelector('[data-testid="proxy-conversion-stale"]')).toBeNull();
    expect(proxySaveBtn().disabled).toBe(false);
    expect(proxyEditBtn().disabled).toBe(false);
  });

  it("preserves manual scrub and cookie checkbox choices across RecordingProfile selection and None reset (R-5)", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [
        { id: "p-off", name: "No scrub or cookies", scrub_sensitive: false, capture_cookies: false },
        { id: "p-on", name: "Scrub and cookies", scrub_sensitive: true, capture_cookies: true },
      ],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const scrubCheckbox = () =>
      Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) =>
        input.parentElement?.textContent?.includes("Scrub sensitive credentials and headers"),
      )!;
    const cookieCheckbox = () =>
      Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) =>
        input.parentElement?.textContent?.includes("Capture cookies"),
      )!;

    expect(scrubCheckbox().checked).toBe(false);
    expect(cookieCheckbox().checked).toBe(false);

    // User manually checks both checkboxes
    await act(async () => {
      scrubCheckbox().click();
      cookieCheckbox().click();
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(true);

    // Selecting a profile with scrub_sensitive: false / capture_cookies: false must NOT clobber manual user toggles!
    const picker = container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!;
    await act(async () => {
      picker.value = "p-off";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(true);

    // Selecting None ("") must ALSO preserve both checkboxes!
    await act(async () => {
      picker.value = "";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(true);
  });

  it("switches to Phone or tablet for Agent setup and clears the paired bridge on Disconnect when local browser recording is available (R-4)", async () => {
    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    // Initially in local browser recording mode
    expect(container.querySelector('[data-testid="browser-recorder-unavailable"]')).toBeNull();
    const deviceTab = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Phone or tablet",
    )!;
    await act(async () => deviceTab.click());

    const deviceSetup = container.querySelector<HTMLElement>('[data-testid="device-capture-setup"]')!;
    expect(deviceSetup.hidden).toBe(false);
    expect(deviceSetup.querySelector('[data-testid="browser-recorder-bridge-panel"]')).not.toBeNull();

    const browserTab = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Browser actions",
    )!;
    await act(async () => browserTab.click());
    expect(deviceSetup.hidden).toBe(true);
    expect(container.querySelector('[data-testid="browser-recorder-unavailable"]')).toBeNull();

    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:27777",
      token: "tok",
      session_id: "s1",
      paired_at: "2026-10-15T00:00:00Z",
    };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s1";
    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    const disconnectBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Disconnect",
    )!;
    apiMock.clearBrowserRecorderBridge.mockImplementation(() => {
      apiMock.browserRecorderBridge = null;
      apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    });
    await act(async () => disconnectBtn.click());
    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    expect(apiMock.clearBrowserRecorderBridge).toHaveBeenCalledTimes(1);
    expect(container.querySelector('[data-testid="browser-recorder-unavailable"]')).toBeNull();
  });

  it("guards unsaved conversion/request work and active proxy recordings on Back without discarding secret sessions when cancelled (R-3)", async () => {
    const onClose = vi.fn();
    apiMock.getRecording.mockResolvedValue({
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      requests: [
        {
          seq: 1,
          timestamp: "2026-05-12T20:00:01Z",
          method: "GET",
          url: "https://shop.example.com/",
          path: "/",
          host: "shop.example.com",
          status_code: 200,
          response_time_ms: 123,
          content_type: "text/html",
          body: "",
          think_time_ms: 0,
          is_static: false,
        },
      ],
      filters: { exclude_static: true },
    });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      source_secret_session_id: "proxy-sec-1",
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      secret_binding_requirements: [
        {
          id: "proxy-auth",
          path: "/actions/0/headers/Authorization",
          label: "Authorization",
          context: "GET /",
          suggested_name: "API_TOKEN",
          replacement: "Bearer {{secret.API_TOKEN}}",
        },
      ],
      correlations: [],
      warnings: [],
    });

    const navLeave = vi.fn();
    function NavLeaveBtn() {
      const runner = useNavigationGuardRunner();
      return (
        <button type="button" onClick={() => runner.runGuarded(navLeave)}>
          Shell navigate
        </button>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <NavLeaveBtn />
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Web" } as any}
            onClose={onClose}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // 0) Editing a selected request draft marks RecordingStudio dirty for shell navigation too!
    await clickRecordingControl("Select recording session Checkout Capture");
    await clickRecordingControl("Select request 1");
    const stepNameInput = container.querySelector<HTMLInputElement>(
      ".rec-request-editor input",
    )!;
    await act(async () => setInput(stepNameInput, "Unsaved step edit"));
    const shellNavBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent === "Shell navigate",
      )!;
    await act(async () => shellNavBtn().click());
    expect(navLeave).not.toHaveBeenCalled();
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await act(async () => setInput(stepNameInput, ""));

    // 1) Convert to create an unsaved draft with a secret session, then click Back -> Keep editing preserves secret session!
    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const backBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".page-header button"),
      ).find((b) => b.textContent?.trim() === "Back")!;
    await act(async () => backBtn().click());
    expect(onClose).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain(
      "Recording review has work that is not saved yet",
    );
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();

    // 2) Confirm Discard changes -> now discards secret session and calls onClose!
    await act(async () => backBtn().click());
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "proxy-sec-1",
    });
    expect(onClose).toHaveBeenCalledTimes(1);

    // 3) Active proxy recording with clean studio -> prompts via confirmAction before leaving!
    onClose.mockClear();
    const liveSession = {
      id: "rec-live",
      name: "Live Capture",
      status: "recording",
      started_at: "2026-05-12T20:00:00Z",
      requests: [],
      filters: { exclude_static: true },
    };
    apiMock.getRecording.mockResolvedValue(liveSession);
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: liveSession,
      browser: { availability: { available: true }, active: null, install: { status: "idle" } },
    });
    await act(async () => root.unmount());
    root = createRoot(container);
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio onClose={onClose} />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await flushPromises();

    const confirmSpy = vi
      .spyOn(window, "confirm")
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true);
    try {
      // Cancel (false) stays in RecordingStudio
      await act(async () => backBtn().click());
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledWith(
        "A proxy recording is still running on the controller. Leave Recording Studio and keep it running?",
      );
      expect(onClose).not.toHaveBeenCalled();

      // Leave (true) confirms and calls onClose
      await act(async () => backBtn().click());
      await flushPromises();
      expect(onClose).toHaveBeenCalledTimes(1);
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("reverts untouched scrub and cookie checkboxes to false when switching back to None while preserving manual overrides (Finding #7)", async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [
        { id: "p-on", name: "Scrub and cookies", scrub_sensitive: true, capture_cookies: true },
      ],
      rules: [],
      updated_at: "2026-10-09T00:00:00Z",
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const scrubCheckbox = () =>
      Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) =>
        input.parentElement?.textContent?.includes("Scrub sensitive credentials and headers"),
      )!;
    const cookieCheckbox = () =>
      Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) =>
        input.parentElement?.textContent?.includes("Capture cookies"),
      )!;
    const picker = container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!;

    // 1) Pick profile without touching checkboxes -> both become true
    await act(async () => {
      picker.value = "p-on";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(true);

    // 2) Switch back to None ("") without touching checkboxes -> BOTH revert to false!
    await act(async () => {
      picker.value = "";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(false);
    expect(cookieCheckbox().checked).toBe(false);

    // 3) Manually toggle scrub only, pick profile, then switch back to None -> manual scrub sticks while untouched cookie reverts!
    await act(async () => {
      scrubCheckbox().click();
    });
    expect(scrubCheckbox().checked).toBe(true);
    await act(async () => {
      picker.value = "p-on";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(true);

    await act(async () => {
      picker.value = "";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(scrubCheckbox().checked).toBe(true);
    expect(cookieCheckbox().checked).toBe(false);
  });

  it("clears unsaved review and requestDraft on non-unmounting Discard changes, and runs both dirty-guard and active-proxy prompts on Back (Finding #6)", async () => {
    const onClose = vi.fn();
    const shellAction = vi.fn();
    function ShellBtn() {
      const runner = useNavigationGuardRunner();
      return (
        <button type="button" onClick={() => runner.runGuarded(shellAction)}>
          New project
        </button>
      );
    }

    const stoppedFixture = {
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      requests: [
        {
          seq: 1,
          timestamp: "2026-05-12T20:00:01Z",
          method: "GET",
          url: "https://shop.example.com/",
          path: "/",
          host: "shop.example.com",
          status_code: 200,
          response_time_ms: 50,
          content_type: "text/html",
          body: "",
          think_time_ms: 0,
          is_static: false,
          step_name: "Home",
        },
      ],
      filters: { exclude_static: true },
    };
    const liveSession = {
      id: "rec-live-dirty",
      name: "Live Proxy",
      status: "recording",
      started_at: "2026-05-12T20:05:00Z",
      requests: [],
      filters: { exclude_static: true },
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedFixture] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-live-dirty" ? liveSession : stoppedFixture,
    );
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: liveSession,
      browser: { availability: { available: true }, active: null, install: { status: "idle" } },
    });
    apiMock.previewRecordingConversion.mockResolvedValue({
      source_secret_session_id: "proxy-sec-both",
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
    });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ShellBtn />
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Web" } as any}
            onClose={onClose}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await flushPromises();

    // Select stopped session, dirty requestDraft AND create unsaved conversion
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Dirty step name"));
    const convertBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent?.trim() === "Convert to script",
      )!;
    await act(async () => convertBtn().click());
    await flushPromises();
    expect(container.querySelector(".rec-convert-result")).not.toBeNull();

    // 1) Non-unmounting guarded shell action ("New project") -> Discard changes clears BOTH convertResult AND requestDraft!
    const newProjectBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "New project")!;
    await act(async () => newProjectBtn.click());
    expect(shellAction).not.toHaveBeenCalled();
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();
    expect(shellAction).toHaveBeenCalledTimes(1);
    expect(container.querySelector(".rec-convert-result .rec-result-summary")).toBeNull();
    expect(container.querySelector(".rec-convert-result")).toBeNull();
    expect(container.querySelector(".rec-proxy-review .rec-convert-empty")).not.toBeNull();
    expect(
      container.querySelector('.rec-proxy-review [role="tab"][aria-selected="true"]')?.textContent,
    ).toContain("Captured requests");
    expect(stepInput().value).toBe("Home");
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "proxy-sec-both",
    });

    // Subsequent shell action proceeds immediately without re-prompting
    await act(async () => newProjectBtn.click());
    expect(shellAction).toHaveBeenCalledTimes(2);

    // 2) Now create unsaved conversion again while active proxy recording is STILL running, and click Back -> runs BOTH prompts!
    await act(async () => convertBtn().click());
    await flushPromises();

    const confirmSpy = vi
      .spyOn(window, "confirm")
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true);
    try {
      const backBtn = () =>
        Array.from(
          container.querySelectorAll<HTMLButtonElement>(".page-header button"),
        ).find((b) => b.textContent?.trim() === "Back")!;

      // First attempt: Discard changes in UnsavedChangesModal -> then Cancel (false) in active-proxy confirmAction!
      await act(async () => backBtn().click());
      expect(confirmSpy).not.toHaveBeenCalled();
      await act(async () => {
        Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
          .find((b) => b.textContent === "Discard changes")!
          .click();
      });
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledWith(
        "A proxy recording is still running on the controller. Leave Recording Studio and keep it running?",
      );
      expect(onClose).not.toHaveBeenCalled();

      // Second attempt (studio is now clean, active proxy still running): Leave (true) closes!
      await act(async () => backBtn().click());
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledTimes(2);
      expect(onClose).toHaveBeenCalledTimes(1);
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("locks #rec-proxy-script-name while an ambiguous proxy batch save retry is pending and unlocks on definitive validation failure or success (Finding #3)", async () => {
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const nameInput = () =>
      container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    const saveBtn = () =>
      container.querySelector<HTMLButtonElement>(
        ".rec-proxy-review .rec-review-header-cta .btn-primary",
      )!;

    // 1) Definitive pre-claim 400 validation failure does NOT lock #rec-proxy-script-name
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(
      Object.assign(new Error("folder invalid"), { status: 400 }),
    );
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(nameInput().disabled).toBe(false);
    expect(container.querySelector('[data-testid="proxy-script-name-locked-note"]')).toBeNull();

    // 2) Ambiguous network error locks #rec-proxy-script-name and retains operation_id
    await act(async () => setInput(nameInput(), "Locked Proxy Name"));
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error("socket hang up"));
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(nameInput().disabled).toBe(true);
    expect(container.querySelector('[data-testid="proxy-script-name-locked-note"]')?.textContent).toContain(
      "A previous save has not been confirmed",
    );
    const retainedOpId = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id;

    // 3) Retry succeeds with exact same operation_id and unlocks #rec-proxy-script-name
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: "saved-proxy-1", name: "Locked Proxy Name", protocol: "http", version: "1" }],
    });
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id).toBe(retainedOpId);
    expect(nameInput().disabled).toBe(false);
    expect(container.querySelector('[data-testid="proxy-script-name-locked-note"]')).toBeNull();
  });

  it("prompts before discarding unsaved requestDraft edits when opening a converted draft in Visual Editor (Round 3 Medium #1a)", async () => {
    const openedEditor = vi.fn();
    const shellAction = vi.fn();
    const stoppedWithHome = {
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("Home")],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedWithHome] });
    apiMock.getRecording.mockResolvedValue(stoppedWithHome);
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
    });

    function GuardedHarness() {
      const runner = useNavigationGuardRunner();
      return (
        <div>
          <button
            type="button"
            onClick={() => runner.runGuarded(shellAction)}
          >
            New project
          </button>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={(script) => runner.runGuarded(() => openedEditor(script))}
          />
        </div>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedHarness />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Select session & request #1, then edit step_name without clicking Save request
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    expect(stepInput().value).toBe("Home");
    await act(async () => setInput(stepInput(), "Unsaved Step Edit"));
    expect(stepInput().value).toBe("Unsaved Step Edit");

    // Convert session to script
    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const openEditorBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
      ).find((b) => b.textContent?.trim() === "Open in Visual Editor")!;

    const confirmSpy = vi
      .spyOn(window, "confirm")
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true);
    try {
      // 1) Cancel prompt -> aborts onEdit and preserves unsaved requestDraft + guard!
      await act(async () => openEditorBtn().click());
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledWith(
        "Unsaved edits to the selected request have not been applied. Discard those request edits and open the current draft in Visual Editor?",
      );
      expect(openedEditor).not.toHaveBeenCalled();
      expect(stepInput().value).toBe("Unsaved Step Edit");

      // Guard is still dirty
      const newProjectBtn = Array.from(
        container.querySelectorAll<HTMLButtonElement>("button"),
      ).find((b) => b.textContent === "New project")!;
      await act(async () => newProjectBtn.click());
      expect(shellAction).not.toHaveBeenCalled();
      await act(async () => {
        Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
          .find((b) => b.textContent === "Keep editing")!
          .click();
      });
      await flushPromises();

      // 2) Confirm prompt -> resets requestDraft, marks RecordingStudio guard clean for synchronous guarded handoff, and opens Visual Editor without a second modal!
      await act(async () => openEditorBtn().click());
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledTimes(2);
      expect(openedEditor).toHaveBeenCalledTimes(1);
      expect(stepInput().value).toBe("Home");
      expect(document.body.querySelector('[role="dialog"]')).toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("passes stayInImportReview: true and keeps RecordingStudio guard dirty when saving a script while requestDraft has unsaved edits (Round 3 Medium #1b)", async () => {
    const onImported = vi.fn();
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    apiMock.getRecording.mockResolvedValue({
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("Home")],
    });
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
    });
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: "saved-proxy-req", name: "Checkout Preview", protocol: "http", version: "1" }],
    });

    function GuardedSaveHarness() {
      const runner = useNavigationGuardRunner();
      capturedRunner = runner;
      return (
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={onImported}
        />
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedSaveHarness />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Select session & request #1, then edit step_name without clicking Save request
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Unsaved Step Before Save"));

    // Convert and click Save to script library
    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const saveBtn = container.querySelector<HTMLButtonElement>(
      ".rec-proxy-review .rec-review-header-cta .btn-primary",
    )!;
    await act(async () => saveBtn.click());
    await flushPromises();

    expect(onImported).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenCalledWith(
      expect.objectContaining({
        stayInImportReview: true,
        scripts: [expect.objectContaining({ id: "saved-proxy-req", name: "Checkout Preview" })],
      }),
    );
    expect(capturedRunner!.hasDirtyGuard()).toBe(true);
    expect(stepInput().value).toBe("Unsaved Step Before Save");
  });

  it("keeps DeviceCapturePanel mounted via hidden across Recording method toggles so its state and NavigationGuard survive (Round 3 Medium #2)", async () => {
    const shellAction = vi.fn();
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:27777",
      token: "tok",
      session_id: "s-keep-mounted",
    };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-keep-mounted";
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      proxy: { available: true },
      browser: { available: false, reason: "headless" },
    });
    apiMock.getBrowserRecorderBridgeStatus.mockResolvedValue({
      bridge: {
        paired: true,
        api_origin: "http://127.0.0.1:27777",
        availability: { available: true },
        active: null,
      },
    });

    function GuardedMethodSwitchHarness() {
      const runner = useNavigationGuardRunner();
      capturedRunner = runner;
      return (
        <div>
          <button
            type="button"
            onClick={() => runner.runGuarded(shellAction)}
          >
            New project
          </button>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          />
        </div>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedMethodSwitchHarness />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();

    const slot = () => container.querySelector<HTMLElement>('[data-testid="device-capture-slot"]')!;
    const panel = () => container.querySelector<HTMLElement>('[data-testid="device-capture-panel"]')!;

    expect(slot().hidden).toBe(true);
    expect(deviceCaptureMockState.mounts).toBe(1);
    expect(deviceCaptureMockState.unmounts).toBe(0);

    // Switch to Phone or tablet -> unhides slot
    const deviceMethodBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Phone or tablet")!;
    await act(async () => deviceMethodBtn.click());
    await flushPromises();

    expect(slot().hidden).toBe(false);
    expect(deviceCaptureMockState.mounts).toBe(1);
    expect(deviceCaptureMockState.unmounts).toBe(0);

    // Mark DeviceCapturePanel dirty while on Phone or tablet
    await act(async () => {
      deviceCaptureMockState.setDirty?.(true);
    });
    expect(panel().getAttribute("data-dirty")).toBe("true");
    expect(capturedRunner!.hasDirtyGuard()).toBe(true);

    // Switch Recording method to HTTP proxy (advanced) -> hides slot without unmounting DeviceCapturePanel!
    const proxyMethodBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "HTTP proxy (advanced)")!;
    await act(async () => proxyMethodBtn.click());
    await flushPromises();

    expect(slot().hidden).toBe(true);
    expect(deviceCaptureMockState.mounts).toBe(1);
    expect(deviceCaptureMockState.unmounts).toBe(0);
    expect(panel().getAttribute("data-dirty")).toBe("true");
    expect(capturedRunner!.hasDirtyGuard()).toBe(true);

    // Navigation guard STILL protects DeviceCapturePanel while viewing HTTP proxy (advanced)!
    const newProjectBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "New project")!;
    await act(async () => newProjectBtn.click());
    expect(shellAction).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("Device capture review");
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await flushPromises();

    // Switch back to Phone or tablet -> unhides the exact same mounted instance with its state preserved!
    await act(async () => deviceMethodBtn.click());
    await flushPromises();

    expect(slot().hidden).toBe(false);
    expect(deviceCaptureMockState.mounts).toBe(1);
    expect(deviceCaptureMockState.unmounts).toBe(0);
    expect(panel().getAttribute("data-dirty")).toBe("true");
  });

  it("prompts via NavigationGuard before invoking direct onEdit when a sibling draft or DeviceCapturePanel is dirty (Round 4 High #2)", async () => {
    const onEdit = vi.fn();
    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:27777",
      token: "tok",
      session_id: "s-r4-high2",
    };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-r4-high2";
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      proxy: { available: true },
      browser: { available: false, reason: "headless" },
    });
    apiMock.getBrowserRecorderBridgeStatus.mockResolvedValue({
      bridge: {
        paired: true,
        api_origin: "http://127.0.0.1:27777",
        availability: { available: true },
        active: null,
      },
    });
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      correlations: [],
      warnings: [],
    });

    // Render with DIRECT onEdit={onEdit} (not wrapped in runGuarded externally, matching ScriptsAuthoringSurface.tsx:340)
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();

    // Dirty sibling DeviceCapturePanel, switch to HTTP proxy, convert, and click Open in Visual Editor
    await act(async () => {
      deviceCaptureMockState.setDirty?.(true);
    });
    const proxyMethodBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "HTTP proxy (advanced)")!;
    await act(async () => proxyMethodBtn.click());
    await flushPromises();

    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const openEditorBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
    ).find((b) => b.textContent?.trim() === "Open in Visual Editor")!;
    await act(async () => openEditorBtn.click());
    await flushPromises();

    // Must prompt UnsavedChangesModal for Device capture review instead of immediately unmounting via onEdit!
    expect(onEdit).not.toHaveBeenCalled();
    expect(document.body.textContent).toContain("Device capture review");

    // Keep editing preserves both!
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await flushPromises();
    expect(onEdit).not.toHaveBeenCalled();
    expect(container.querySelector(".rec-convert-result")).not.toBeNull();
  });

  it("reuses the already-persisted StoredScript without re-POSTing commitGenericImportBatch after a stayInImportReview save on credential-preserving proxy and Salesforce drafts (Round 4 Medium #3)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const stoppedWithHome = {
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [
        {
          ...recordedSelectionRequest("Home"),
          method: "POST",
          url: "https://acme.my.salesforce.com/aura",
          path: "/aura",
          host: "acme.my.salesforce.com",
        },
      ],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedWithHome] });
    apiMock.getRecording.mockResolvedValue(stoppedWithHome);
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      import_draft_expires_at: "2099-01-01T00:00:00Z",
      script: {
        name: "Preserved Proxy",
        protocol: "http",
        actions: [{ name: "01 - POST /aura", type: "request", method: "POST", target: "/aura" }],
        metadata: {
          import: {
            source: "recorder",
            preserved: {
              import_value_policy: "preserve",
              server_import_attestation_v1: "one-shot-attestation",
            },
          },
        },
      },
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Checkout Capture Salesforce HTTP",
        protocol: "http",
        actions: [{ name: "Aura Action", type: "request", method: "POST", target: "/aura" }],
      },
      scripts: [
        {
          name: "Checkout Capture Salesforce HTTP",
          protocol: "http",
          actions: [{ name: "Aura Action", type: "request", method: "POST", target: "/aura" }],
        },
      ],
      warnings: [],
      summary: { salesforce_review: { detected: true } },
    });
    apiMock.commitGenericImportBatch
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-preserved-1", name: "Preserved Proxy", protocol: "http", version: "1" }],
      })
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-sf-1", name: "Checkout Capture Salesforce HTTP", protocol: "http", version: "1" }],
      });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={onImported}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Dirty requestDraft so saves pass stayInImportReview: true
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Dirty Before Save"));

    // 1) Convert credential-preserving proxy draft and save while requestDraft is dirty
    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const saveAndOpenBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
      ).find((b) => b.textContent?.trim() === "Save and open in Visual Editor")!;
    await act(async () => saveAndOpenBtn().click());
    await flushPromises();

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({
        stayInImportReview: true,
        scripts: [expect.objectContaining({ id: "saved-preserved-1" })],
      }),
    );
    // Script name input is locked so user cannot rename into a 409 consumed attestation!
    expect(container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!.disabled).toBe(true);
    expect(container.querySelector('[data-testid="proxy-script-name-locked-note"]')?.textContent).toContain(
      "Saved — open in Visual Editor to rename or edit, or convert to script again for a new draft.",
    );

    // Revert requestDraft back to "Home" and click Save and open in Visual Editor -> reuses saved-preserved-1 WITHOUT re-POSTing!
    await openProxyTab(container, "Captured requests");
    await act(async () => setInput(stepInput(), "Home"));
    await act(async () => saveAndOpenBtn().click());
    await flushPromises();

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: "saved-preserved-1" })],
    });

    // 2) Symmetric Salesforce check: dirty requestDraft, Review Salesforce HTTP, Save -> stayInImportReview: true; revert -> re-save/open without duplicate POST!
    await act(async () => setInput(stepInput(), "Dirty For Salesforce"));
    const reviewSfBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.includes("Review Salesforce HTTP"))!;
    await act(async () => reviewSfBtn.click());
    await flushPromises();

    const sfSaveBtn = () =>
      container.querySelector<HTMLButtonElement>(".rec-salesforce-panel .rec-result-actions .btn-primary")!;
    await act(async () => sfSaveBtn().click());
    await flushPromises();

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2);
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({
        stayInImportReview: true,
        scripts: [expect.objectContaining({ id: "saved-sf-1" })],
      }),
    );

    await openProxyTab(container, "Captured requests");
    await act(async () => setInput(stepInput(), "Home"));
    await openProxyTab(container, "Salesforce HTTP");
    await act(async () => sfSaveBtn().click());
    await flushPromises();

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2);
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: "saved-sf-1" })],
    });
  });

  it("confirms discarding requestDraft BEFORE committing secrets and aborts if recorded requests mutate while secret preparation is in flight (Round 4 Medium #4)", async () => {
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const stoppedWithHome = {
      id: "rec-1",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedWithHome] });
    apiMock.getRecording.mockResolvedValue(stoppedWithHome);
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      source_secret_session_id: "sec-r4-m4",
      script: {
        name: "Secret Proxy",
        protocol: "http",
        config: { http: { auth: { token: "[REDACTED]" } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      secret_binding_requirements: [
        {
          id: "req-tok-1",
          kind: "bearer_token",
          path: "/config/http/auth/token",
          label: "API token",
          suggested_name: "API_TOKEN",
          required: true,
        },
      ],
      correlations: [],
      warnings: [],
    });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Unsaved Before Secret Commit"));

    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const openEditorBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
      ).find((b) => b.textContent?.trim() === "Open in Visual Editor")!;

    const confirmSpy = vi
      .spyOn(window, "confirm")
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true);
    try {
      // Part A: Cancelling confirmAction returns BEFORE calling applySecretBindings!
      await act(async () => openEditorBtn().click());
      await flushPromises();
      expect(confirmSpy).toHaveBeenCalledTimes(1);
      expect(apiMock.applySecretBindings).not.toHaveBeenCalled();
      expect(onEdit).not.toHaveBeenCalled();

      // Part B: Confirming proceeds to applySecretBindings, and if a request exclusion mutates the session while awaiting, it aborts without calling onEdit!
      let resolveBindings!: (value: unknown) => void;
      apiMock.applySecretBindings.mockImplementationOnce(
        () => new Promise((resolve) => { resolveBindings = resolve; }),
      );
      apiMock.updateRecordedRequest.mockResolvedValueOnce({
        ...req1,
        excluded: true,
      });

      await act(async () => openEditorBtn().click());
      await flushPromises();
      expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1);

      // Mutate session revision while applySecretBindings is in flight
      await openProxyTab(container, "Captured requests");
      const excludeBtn = Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-detail-table button"),
      ).find((b) => b.textContent?.trim() === "Exclude")!;
      await act(async () => excludeBtn.click());
      await flushPromises();

      await act(async () => {
        resolveBindings({
          script: {
            name: "Secret Proxy",
            protocol: "http",
            config: { http: { auth: { token: "{{secret.API_TOKEN}}" } } },
            actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
          },
          secret_binding_requirements: [],
        });
        await Promise.resolve();
      });
      await flushPromises();

      expect(onEdit).not.toHaveBeenCalled();
      expect(container.querySelector('[data-testid="proxy-conversion-stale"]')).not.toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("guards rename-revert Discard changes during in-flight proxy save and UnappliedParameterizationModal applySelected() (Round 5 High #1)", async () => {
    const leave = vi.fn();
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const stoppedWithHome = {
      id: "rec-r5-1",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedWithHome] });
    apiMock.getRecording.mockResolvedValue(stoppedWithHome);
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Proxy Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id=42" }],
      },
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [{
          id: "pz_id",
          kind: "data_param",
          var_name: "order_id",
          replacement: "{{var.order_id}}",
          confidence: 0.7,
          rule_id: "data_param.query",
          rationale: "query id",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });

    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardedStudioShell() {
      const runner = useNavigationGuardRunner();
      capturedRunner = runner;
      return (
        <div>
          <button type="button" data-testid="shell-leave" onClick={() => runner.runGuarded(leave)}>
            Shell Leave
          </button>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={onImported}
            onEdit={onEdit}
          />
        </div>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedStudioShell />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Dirty requestDraft so initial save passes stayInImportReview: true
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Dirty Step"));

    const convertBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: "saved-proxy-1", name: "Proxy Draft", protocol: "http", version: "1" }],
    });
    const saveBtn = () =>
      Array.from(
        container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"),
      ).find((b) => b.textContent?.includes("Save to script library"))!;
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(onImported).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({ stayInImportReview: true }),
    );

    // Revert requestDraft so guard is clean
    await openProxyTab(container, "Captured requests");
    await act(async () => setInput(stepInput(), "Home"));
    await flushPromises();
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);

    // (a) Rename to "Renamed Proxy", click Save while commitGenericImportBatch is in flight, then Discard changes!
    const nameInput = () =>
      container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    await act(async () => setInput(nameInput(), "Renamed Proxy"));
    expect(capturedRunner!.hasDirtyGuard()).toBe(true);

    let resolveRenameBatch!: (value: unknown) => void;
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise((resolve) => { resolveRenameBatch = resolve; }),
    );
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2);

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="shell-leave"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll("button")).find((b) => b.textContent === "Discard changes")!.click();
    });
    await flushPromises();
    expect(leave).toHaveBeenCalledTimes(1);
    expect(nameInput().value).toBe("Proxy Draft");
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);

    // Resolve the abandoned rename batch: must pass stayInImportReview: true and NOT overwrite savedProxyScriptName!
    await act(async () => {
      resolveRenameBatch({
        count: 1,
        scripts: [{ id: "saved-proxy-renamed", name: "Renamed Proxy", protocol: "http", version: "1" }],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(onImported).toHaveBeenCalledTimes(2);
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: "saved-proxy-renamed" })],
      stayInImportReview: true,
    });
    expect(nameInput().value).toBe("Proxy Draft");
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);

    // (b) Discard changes while UnappliedParameterizationModal applySelected() is in flight!
    await act(async () => setInput(nameInput(), "Proxy Draft v2"));
    await openProxyTab(container, "Data & parameters");
    const paramCheckbox = container.querySelector<HTMLInputElement>(".rec-data-panel .paramize-item input[type=\"checkbox\"]")!;
    await act(async () => paramCheckbox.click());
    expect(paramCheckbox.checked).toBe(true);

    await act(async () => saveBtn().click());
    await flushPromises();
    expect(document.body.textContent).toContain("Unapplied parameterization");

    let resolveParamApply!: (value: unknown) => void;
    apiMock.applyImportParameterization.mockImplementationOnce(
      () => new Promise((resolve) => { resolveParamApply = resolve; }),
    );
    await act(async () => {
      Array.from(document.body.querySelectorAll("button")).find((b) => b.textContent === "Apply selected changes")!.click();
    });
    expect(apiMock.applyImportParameterization).toHaveBeenCalledTimes(1);

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="shell-leave"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll("button")).find((b) => b.textContent === "Discard changes")!.click();
    });
    await flushPromises();
    expect(leave).toHaveBeenCalledTimes(2);
    expect(document.body.textContent).not.toContain("Unapplied parameterization");

    apiMock.commitGenericImportBatch.mockClear();
    await act(async () => {
      resolveParamApply({
        script: {
          name: "Proxy Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id={{var.order_id}}" }],
        },
        diffs: [],
        applied_count: 1,
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();
  });

  it("locks SecretBindingReview & ParameterizationReview on saved credential-preserving drafts, invalidates savedConvertedRecord on post-save secret edits, and prompts UnappliedParameterizationModal on post-save param edits (Round 5 High #3)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const sfStopped = {
      id: "rec-r5-3",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [{ ...req1, url: "https://acme.my.salesforce.com/aura", host: "acme.my.salesforce.com" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfStopped] });
    apiMock.getRecording.mockResolvedValue(sfStopped);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    // 1) Credential-preserving proxy AND Salesforce drafts disable SecretBindingReview & ParameterizationReview after stayInImportReview save!
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      script: {
        name: "Cred Proxy",
        protocol: "http",
        actions: [{ name: "01 - POST /login", type: "request", method: "POST", target: "/login" }],
        metadata: { import: { preserved: { server_import_attestation_v1: "cred-proxy-att" } } },
      },
      secret_binding_requirements: [{
        id: "cred-req-1",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "Authorization",
        suggested_name: "AUTH_TOKEN",
        destination_value_preserved: true,
      }],
      parameterization: {
        suggestions: [{
          id: "pz_cred_1",
          kind: "data_param",
          var_name: "login_user",
          replacement: "{{var.login_user}}",
          confidence: 0.7,
          rule_id: "data_param.body",
          rationale: "body user",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      script: {
        name: "Checkout Capture Salesforce HTTP",
        protocol: "http",
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        metadata: { import: { preserved: { server_import_attestation_v1: "cred-sf-att" } } },
      },
      scripts: [],
      secret_binding_requirements: [{
        id: "sf-cred-req-1",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "Authorization",
        suggested_name: "SF_AUTH",
        destination_value_preserved: true,
      }],
      parameterization: {
        suggestions: [{
          id: "pz_sf_1",
          kind: "correlation",
          var_name: "aura_token",
          replacement: "{{var.aura_token}}",
          confidence: 0.8,
          rule_id: "sf.aura",
          rationale: "aura token",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });
    apiMock.commitGenericImportBatch
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-cred-proxy", name: "Cred Proxy", protocol: "http", version: "1" }],
      })
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-cred-sf", name: "Checkout Capture Salesforce HTTP", protocol: "http", version: "1" }],
      });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={onImported}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Dirty requestDraft so saves pass stayInImportReview: true
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Dirty Request"));

    const convertBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent?.trim() === "Convert to script",
      )!;
    await act(async () => convertBtn().click());
    await flushPromises();

    const reviewSfBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent?.includes("Review Salesforce HTTP"),
      )!;
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    const proxyHeaderEl = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    const proxyDataEl = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-data-panel")!;
    const proxyCredsEl = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-credentials-panel")!;
    const sfPanelEl = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    await act(async () => {
      proxyHeaderEl().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.click();
    });
    await flushPromises();
    await openProxyTab(container, "Salesforce HTTP draft");
    await act(async () => {
      sfPanelEl().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!.click();
    });
    await flushPromises();

    // Both converted and Salesforce SecretBindingReview & ParameterizationReview are disabled after saving credential-preserving drafts!
    await openProxyTab(container, "Data & parameters");
    expect(proxyDataEl().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.disabled).toBe(true);
    await openProxyTab(container, "Credentials");
    expect(
      Array.from(proxyCredsEl().querySelectorAll<HTMLInputElement>(".secret-binding-review input")).every((i) => i.disabled),
    ).toBe(true);
    await openProxyTab(container, "Salesforce HTTP draft");
    expect(sfPanelEl().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.disabled).toBe(true);
    expect(
      Array.from(sfPanelEl().querySelectorAll<HTMLInputElement>(".secret-binding-review input")).every((i) => i.disabled),
    ).toBe(true);

    // 2) Non-credential stayInImportReview save:
    //    (a) editing SecretBindingReview secret name invalidates savedConvertedRecord so Save re-runs applySecretBindings + commitGenericImportBatch!
    //    (b) modifying ParameterizationReview checkboxes after save opens UnappliedParameterizationModal on Save!
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "NonCred Proxy",
        protocol: "http",
        config: { http: { auth: { token: "[REDACTED]" } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?q=test" }],
      },
      secret_binding_requirements: [{
        id: "noncred-req-1",
        kind: "bearer_token",
        path: "/config/http/auth/token",
        label: "API token",
        suggested_name: "API_TOKEN",
        required: true,
      }],
      parameterization: {
        suggestions: [{
          id: "pz_noncred_1",
          kind: "data_param",
          var_name: "search_q",
          replacement: "{{var.search_q}}",
          confidence: 0.7,
          rule_id: "data_param.query",
          rationale: "query q",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
      correlations: [],
      warnings: [],
    });
    apiMock.applySecretBindings.mockImplementation(async ({ bindings }: { bindings: Array<{ secret_name: string }> }) => ({
      script: {
        name: "NonCred Proxy",
        protocol: "http",
        config: { http: { auth: { token: `{{secret.${bindings[0]?.secret_name || "API_TOKEN"}}}` } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?q=test" }],
      },
      secret_binding_requirements: [{
        id: "noncred-req-1",
        kind: "bearer_token",
        path: "/config/http/auth/token",
        label: "API token",
        suggested_name: bindings[0]?.secret_name || "API_TOKEN",
        required: true,
      }],
    }));
    apiMock.commitGenericImportBatch
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-noncred-1", name: "NonCred Proxy", protocol: "http", version: "1" }],
      })
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-noncred-2", name: "NonCred Proxy", protocol: "http", version: "1" }],
      });

    await act(async () => convertBtn().click());
    await flushPromises();

    // Save first time while requestDraft is dirty -> stays in review
    await act(async () => {
      proxyHeaderEl().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.click();
    });
    await flushPromises();
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ id: "saved-noncred-1" })],
        stayInImportReview: true,
      }),
    );

    // Edit SecretBindingReview secret name -> invalidates savedConvertedRecord so clicking Save re-runs applySecretBindings & commitGenericImportBatch!
    await openProxyTab(container, "Credentials");
    const secretNameInput = Array.from(
      proxyCredsEl().querySelectorAll<HTMLInputElement>(".secret-binding-review input[type=\"text\"]"),
    ).find((input) => input.value === "API_TOKEN")!;
    expect(secretNameInput.disabled).toBe(false);
    await act(async () => setInput(secretNameInput, "RENAMED_API_TOKEN"));
    await flushPromises();

    apiMock.applySecretBindings.mockClear();
    apiMock.commitGenericImportBatch.mockClear();
    await act(async () => {
      proxyHeaderEl().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.click();
    });
    await flushPromises();
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1);
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ id: "saved-noncred-2" })],
        stayInImportReview: true,
      }),
    );

    // Now modify ParameterizationReview checkbox after save -> clicking Save MUST open UnappliedParameterizationModal!
    await openProxyTab(container, "Data & parameters");
    const nonCredParamBox = proxyDataEl().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!;
    expect(nonCredParamBox.disabled).toBe(false);
    await act(async () => nonCredParamBox.click());
    expect(nonCredParamBox.checked).toBe(true);

    await act(async () => {
      proxyHeaderEl().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.click();
    });
    await flushPromises();
    expect(document.body.textContent).toContain("Unapplied parameterization");
  });

  it("keeps NavigationGuard clean and reuses savedConvertedRecord when window focus transitions a deferred secret to configured: true after a stayInImportReview save (Round 6 Medium #1)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const stoppedSession = {
      id: "rec-r6-m1",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedSession] });
    apiMock.getRecording.mockResolvedValue(stoppedSession);

    let secretConfigured = false;
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: _projectId,
      capabilities: {
        provider: "database_encrypted",
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
      secrets: names.map((name) => ({ name, configured: secretConfigured })),
    }));
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Deferred Secret Proxy",
        protocol: "http",
        config: { http: { auth: { token: "[REDACTED]" } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      secret_binding_requirements: [{
        id: "focus-req-1",
        kind: "bearer_token",
        path: "/config/http/auth/token",
        label: "API token",
        suggested_name: "API_TOKEN",
        required: true,
      }],
      correlations: [],
      warnings: [],
    });
    // Real Go backend strips resolved requirements (returning [] when all bound).
    apiMock.applySecretBindings.mockImplementation(async ({ bindings }: { bindings: Array<{ secret_name: string }> }) => ({
      script: {
        name: "Deferred Secret Proxy",
        protocol: "http",
        config: { http: { auth: { token: `{{secret.${bindings[0]?.secret_name || "API_TOKEN"}}}` } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      secret_binding_requirements: [],
    }));
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(Object.assign(new Error("gateway timeout"), { status: 504 }))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-focus-1", name: "Deferred Secret Proxy", protocol: "http", version: "1" }],
      });

    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function FocusStudioShell() {
      const runner = useNavigationGuardRunner();
      capturedRunner = runner;
      return (
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={onImported}
          onEdit={onEdit}
        />
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <FocusStudioShell />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Dirty requestDraft so first save passes stayInImportReview: true
    await clickRecordingControl("Select recording session Checkout Capture");
    await flushPromises();
    await clickRecordingControl("Select request 1");
    const stepInput = () =>
      container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Dirty Step"));

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const saveBtn = () =>
      container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    expect(saveBtn().textContent).toContain("Save with 1 secret to configure");

    // Attempt 1: applySecretBindings strips bound requirement to [], commitGenericImportBatch fails 504
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1);
    const opAttempt1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id;

    // Attempt 2 (unchanged retry when secret_binding_requirements is now []): preserves exact operation_id!
    await act(async () => saveBtn().click());
    await flushPromises();
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1);
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(opAttempt1);
    expect(onImported).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scripts: [expect.objectContaining({ id: "saved-focus-1" })],
        stayInImportReview: true,
      }),
    );

    // Revert requestDraft -> guard is clean, and dispatching window focus keeps guard clean and reuses savedConvertedRecord
    await openProxyTab(container, "Captured requests");
    await act(async () => setInput(stepInput(), "Home"));
    await flushPromises();
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);

    secretConfigured = true;
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    await flushPromises();
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);
    apiMock.commitGenericImportBatch.mockClear();
    onImported.mockClear();

    await act(async () => saveBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();
    expect(onImported).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: "saved-focus-1" })],
    });
  });

  it("preserves batch operation_id across mixed-requirement ([Req A bound, Req B preserved]) uncertain retries and mints a fresh operation_id when Req B is edited or after pre-claim 400 errors (Round 7 High #2)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const sfStopped = {
      id: "rec-r6-m2",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [{ ...req1, url: "https://acme.my.salesforce.com/aura", host: "acme.my.salesforce.com" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfStopped] });
    apiMock.getRecording.mockResolvedValue(sfStopped);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    let activeProxyReqs = [
      {
        id: "proxy-req-bound",
        kind: "bearer_token" as const,
        path: "/config/http/auth/token",
        label: "API token",
        suggested_name: "TOKEN_A",
        required: true,
        destination_value_preserved: false,
      },
      {
        id: "proxy-req-preserved",
        kind: "api_key" as const,
        path: "/actions/0/headers/X-Api-Key",
        label: "Partner API key",
        suggested_name: "PARTNER_KEY",
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      },
    ];
    let activeSfReqs = [
      {
        id: "sf-req-bound",
        kind: "bearer_token" as const,
        path: "/config/http/auth/token",
        label: "Salesforce token",
        suggested_name: "SF_TOKEN_A",
        required: true,
        destination_value_preserved: false,
      },
      {
        id: "sf-req-preserved",
        kind: "cookie" as const,
        path: "/actions/0/headers/Cookie",
        label: "Salesforce session cookie",
        suggested_name: "SF_COOKIE",
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      },
    ];

    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Proxy Batch Retry",
        protocol: "http",
        config: { http: { auth: { token: "[REDACTED]" } } },
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      secret_binding_requirements: activeProxyReqs,
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Salesforce Batch Retry",
        protocol: "http",
        config: { http: { auth: { token: "[REDACTED]" } } },
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
      },
      scripts: [],
      secret_binding_requirements: activeSfReqs,
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });
    // Real Go backend removes bound requirement IDs and returns only remaining unbound requirements!
    apiMock.applySecretBindings.mockImplementation(async ({ script, bindings }: { script: { name: string }; bindings: Array<{ requirement_id: string; secret_name: string }> }) => {
      const boundIds = new Set(bindings.map((b) => b.requirement_id));
      const isSf = script.name === "Salesforce Batch Retry";
      if (isSf) {
        activeSfReqs = activeSfReqs.filter((r) => !boundIds.has(r.id));
      } else {
        activeProxyReqs = activeProxyReqs.filter((r) => !boundIds.has(r.id));
      }
      return {
        script: {
          ...script,
          config: { http: { auth: { token: `{{secret.${bindings[0]?.secret_name}}}` } } },
        },
        secret_binding_requirements: isSf ? activeSfReqs : activeProxyReqs,
      };
    });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={onImported}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Convert BOTH proxy and Salesforce drafts so saving either stays in review
    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const reviewSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;
    await act(async () => reviewSfBtn.click());
    await flushPromises();

    const proxyCredsEl = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-credentials-panel")!;
    const sfPanelEl = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    const proxySaveBtn = () =>
      container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    const sfSaveBtn = () =>
      sfPanelEl().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!;

    // --- Part A: Converted Proxy Draft ([proxy-req-bound, proxy-req-preserved] -> [proxy-req-preserved]) ---
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(Object.assign(new Error("gateway timeout"), { status: 504 }))
      .mockRejectedValueOnce(Object.assign(new Error("gateway timeout"), { status: 504 }))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-proxy-token-b", name: "Proxy Batch Retry", protocol: "http", version: "1" }],
      });

    await act(async () => proxySaveBtn().click());
    await flushPromises();
    const proxyOp1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id;
    expect(container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!.disabled).toBe(true);

    // Unchanged retry after SecretBindingReview re-rendered with [proxy-req-preserved] -> preserves exact proxyOp1!
    await act(async () => proxySaveBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(proxyOp1);

    // Switch remaining proxy-req-preserved to Use project secret -> mints fresh proxyOp2 and clears pendingProxyBatchSave!
    await openProxyTab(container, "Credentials");
    const proxyUseProjectSecretRadio = Array.from(
      proxyCredsEl().querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="radio"]'),
    ).find((r) => r.id.endsWith("-project-secret"))!;
    await act(async () => proxyUseProjectSecretRadio.click());
    await flushPromises();

    await act(async () => proxySaveBtn().click());
    await flushPromises();
    const proxyOp2 = apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id;
    expect(proxyOp2).not.toBe(proxyOp1);
    expect(container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!.disabled).toBe(false);

    // --- Part B: Salesforce Draft ([sf-req-bound, sf-req-preserved] -> [sf-req-preserved]) ---
    apiMock.commitGenericImportBatch.mockClear();
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(Object.assign(new Error("folder not found"), { status: 400 }))
      .mockRejectedValueOnce(Object.assign(new Error("upstream 502"), { status: 502 }))
      .mockRejectedValueOnce(Object.assign(new Error("upstream 502"), { status: 502 }))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "saved-sf-token-b", name: "Salesforce Batch Retry", protocol: "http", version: "1" }],
      });

    await openProxyTab(container, "Salesforce HTTP draft");
    await act(async () => sfSaveBtn().click());
    await flushPromises();
    const sfOp400 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id;

    // Retry unchanged after pre-claim 400 -> fresh sfOp500; retry unchanged after 502 -> reuses sfOp500!
    await act(async () => sfSaveBtn().click());
    await flushPromises();
    const sfOp500 = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id;
    expect(sfOp500).not.toBe(sfOp400);

    await act(async () => sfSaveBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id).toBe(sfOp500);

    // Switch remaining sf-req-preserved to Use project secret -> mints fresh sfOpRebound !== sfOp500!
    const sfUseProjectSecretRadio = Array.from(
      sfPanelEl().querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="radio"]'),
    ).find((r) => r.id.endsWith("-project-secret"))!;
    await act(async () => sfUseProjectSecretRadio.click());
    await flushPromises();

    await act(async () => sfSaveBtn().click());
    await flushPromises();
    const sfOpRebound = apiMock.commitGenericImportBatch.mock.calls[3][0].operation_id;
    expect(sfOpRebound).not.toBe(sfOp500);
  });

  it("propagates edited and saved selected recording profile changes to RecordingStudio host hints, scrub_sensitive, and DeviceCapturePanel (Round 7 Medium #3)", async () => {
    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:27777",
      token: "tok",
      session_id: "s-profile-propagate",
    };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-profile-propagate";
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: "prof-checkout", name: "Checkout", scrub_sensitive: false, include_hosts: ["old.example.com"] }],
      rules: [],
      updated_at: "2026-10-09T01:00:00Z",
    });
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({
      profiles,
      rules: [],
      updated_at: "2026-10-09T02:00:00Z",
    }));

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
        />,
      );
    });
    await flushPromises();

    // Select the profile from the dropdown
    const picker = container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!;
    await act(async () => {
      picker.value = "prof-checkout";
      picker.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();

    const devicePanel = () => container.querySelector<HTMLElement>('[data-testid="device-capture-panel"]')!;
    expect(container.textContent).toContain("Recording profile “Checkout” records only these hosts, plus any typed here: old.example.com");
    expect(devicePanel().getAttribute("data-profile-name")).toBe("Checkout");
    expect(devicePanel().getAttribute("data-profile-include-hosts")).toBe("old.example.com");
    expect(devicePanel().getAttribute("data-scrub-sensitive")).toBe("false");

    // Edit the selected profile inside Manage profiles and click Save profiles
    const manageBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Manage profiles",
    )!;
    await act(async () => manageBtn.click());

    await act(async () => {
      setInput(container.querySelector<HTMLInputElement>('input[aria-label="Profile name"]')!, "Checkout V2");
      setInput(container.querySelector<HTMLInputElement>('input[aria-label="Record only hosts"]')!, "api.shop.example.com");
    });
    const profileScrubToggle = Array.from(container.querySelectorAll<HTMLLabelElement>(".rec-profile-editor label"))
      .find((label) => label.textContent?.includes("Scrub sensitive credentials and headers in recorded script"))!
      .querySelector("input")!;
    await act(async () => profileScrubToggle.click());

    const saveProfilesBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Save profiles",
    )!;
    await act(async () => saveProfilesBtn.click());
    await flushPromises();

    // RecordingStudio host-filter note, DeviceCapturePanel recordingProfile, and scrubSensitive all reflect the saved profile!
    expect(container.textContent).toContain("Recording profile “Checkout V2” records only these hosts, plus any typed here: api.shop.example.com");
    expect(devicePanel().getAttribute("data-profile-name")).toBe("Checkout V2");
    expect(devicePanel().getAttribute("data-profile-include-hosts")).toBe("api.shop.example.com");
    expect(devicePanel().getAttribute("data-scrub-sensitive")).toBe("true");

    await openProxyAdvanced(container);
    const proxyScrubCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find((input) =>
      input.parentElement?.textContent?.includes("Scrub sensitive credentials and headers"),
    )!;
    expect(proxyScrubCheckbox.checked).toBe(true);
  });

  it("clears pendingProxyBatchSave and unlocks proxy Script Name when applying parameterization after an uncertain batch save (Round 7 Low #4)", async () => {
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id=42" }],
      },
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [{
          id: "pz-proxy-low4",
          kind: "data_param",
          var_name: "item_id",
          replacement: "{{var.item_id}}",
          confidence: 0.85,
          rule_id: "data_param.query",
          rationale: "query param",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    apiMock.applyImportParameterization.mockResolvedValue({
      script: {
        name: "Checkout Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?id={{var.item_id}}" }],
      },
      diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz-proxy-low4" }],
      applied_count: 1,
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={vi.fn()}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    // Trigger uncertain 502 batch save -> locks #rec-proxy-script-name and renders retry hint
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(Object.assign(new Error("502 Bad Gateway"), { status: 502 }));
    const saveBtn = () =>
      container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => saveBtn().click());
    await flushPromises();

    const scriptNameInput = () => container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    expect(scriptNameInput().disabled).toBe(true);
    expect(container.querySelector(".rec-proxy-review .rec-review-header")?.textContent).toContain(
      "A previous save has not been confirmed.",
    );

    // Apply parameterization -> advances convertedReviewGeneration, clearing pendingProxyBatchSave and unlocking Script Name!
    await openProxyTab(container, "Data & parameters");
    const paramCheckbox = container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;
    await act(async () => paramCheckbox.click());
    const applyParamBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-data-panel button")).find(
      (b) => b.textContent?.trim() === "Apply selected (1)",
    )!;
    await act(async () => applyParamBtn.click());
    await flushPromises();

    expect(scriptNameInput().disabled).toBe(false);
    expect(container.querySelector(".rec-proxy-review .rec-review-header")?.textContent).not.toContain(
      "A previous save has not been confirmed.",
    );
  });

  it("keeps Save enabled for post-expiry uncertain retries on converted proxy and Salesforce drafts, and unconditionally clears pending batch state on 409 import_draft_attestation_invalid (Round 8 High #3 & Medium #4)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const sfStopped = {
      id: "rec-r8-exp",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [{ ...req1, url: "https://acme.my.salesforce.com/aura", host: "acme.my.salesforce.com" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfStopped] });
    apiMock.getRecording.mockResolvedValue(sfStopped);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    let nowMs = Date.parse("2026-11-22T14:00:00Z");
    const dateNowSpy = vi.spyOn(Date, "now").mockImplementation(() => nowMs);
    try {
      const firstExpiry = "2026-11-22T14:05:00Z";
      const preservedProxyReq = {
        id: "r8-proxy-preserved",
        kind: "api_key" as const,
        path: "/actions/0/headers/X-Api-Key",
        label: "API key",
        suggested_name: "PROXY_API_KEY",
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      };
      const preservedSfReq = {
        id: "r8-sf-preserved",
        kind: "cookie" as const,
        path: "/actions/0/headers/Cookie",
        label: "SF cookie",
        suggested_name: "SF_COOKIE",
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      };

      apiMock.previewRecordingConversion.mockResolvedValueOnce({
        script: {
          name: "Expired Retry Proxy",
          protocol: "http",
          actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
        },
        import_draft_expires_at: firstExpiry,
        secret_binding_requirements: [preservedProxyReq],
        correlations: [],
        warnings: [],
      });
      apiMock.importSalesforce.mockResolvedValueOnce({
        script: {
          name: "Expired Retry Salesforce",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        },
        scripts: [],
        import_draft_expires_at: firstExpiry,
        secret_binding_requirements: [preservedSfReq],
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
      });

      const renderStudio = async () => {
        await act(async () => {
          root.render(
            <NavigationGuardProvider>
              <RecordingStudio
                activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
                onImported={onImported}
                onEdit={onEdit}
              />
            </NavigationGuardProvider>,
          );
        });
        await flushPromises();
      };

      await renderStudio();
      await openProxyAdvanced(container);

      const sfPanelEl = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
      const proxySaveBtn = () =>
        container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
      const proxyEditBtn = () =>
        Array.from(
          container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
        ).find((b) => b.textContent?.includes("Open in Visual Editor") || b.textContent?.includes("Save and open"))!;
      const sfSaveBtn = () =>
        sfPanelEl().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!;
      const sfEditBtn = () =>
        sfPanelEl().querySelector<HTMLButtonElement>(".rec-result-actions .btn-secondary")!;

      const convertBtn = () =>
        Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
          (b) => b.textContent?.trim() === "Convert to script",
        )!;
      await act(async () => convertBtn().click());
      await flushPromises();
      await flushPromises();
      expect(proxySaveBtn().disabled).toBe(false);

      const reviewSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent?.includes("Review Salesforce HTTP"),
      )!;
      await act(async () => reviewSfBtn.click());
      await flushPromises();
      await flushPromises();

      // 1) Both proxy and Salesforce fail 502 BEFORE expiry
      apiMock.commitGenericImportBatch
        .mockRejectedValueOnce(Object.assign(new Error("502 Bad Gateway"), { status: 502 }))
        .mockRejectedValueOnce(Object.assign(new Error("502 Bad Gateway"), { status: 502 }));

      await act(async () => proxySaveBtn().click());
      await flushPromises();
      const proxyOp1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id;
      expect(container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!.disabled).toBe(true);

      await act(async () => sfSaveBtn().click());
      await flushPromises();
      const sfOp1 = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id;

      // 2) Advance wall clock past firstExpiry and re-render!
      nowMs = Date.parse("2026-11-22T14:10:00Z");
      await renderStudio();

      // Open in Visual Editor buttons are disabled on expired drafts, while BOTH Save buttons remain enabled for uncertain retry reconciliation!
      expect(proxyEditBtn().disabled).toBe(true);
      expect(sfEditBtn().disabled).toBe(true);
      expect(proxySaveBtn().disabled).toBe(false);
      expect(sfSaveBtn().disabled).toBe(false);

      // 3) Proxy post-expiry retry receives 409 import_draft_attestation_invalid -> unconditionally clears pendingProxyBatchSave, unlocks #rec-proxy-script-name, and disables expired Save!
      apiMock.commitGenericImportBatch.mockRejectedValueOnce(
        Object.assign(new Error("imported script 1 draft is invalid or expired; run the conversion again"), {
          status: 409,
          code: "import_draft_attestation_invalid",
        }),
      );
      await act(async () => proxySaveBtn().click());
      await flushPromises();
      expect(apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id).toBe(proxyOp1);
      expect(container.textContent).toContain(
        "The controller rejected this expired or invalid draft. Run conversion again before saving.",
      );
      expect(container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!.disabled).toBe(false);
      expect(proxySaveBtn().disabled).toBe(true);

      // 4) Salesforce post-expiry retry reconciles 200 OK receipt using exact sfOp1 without hitting expired-draft rejection!
      apiMock.commitGenericImportBatch.mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: "sf-reconciled-r8", name: "Expired Retry Salesforce", protocol: "http", version: "1" }],
      });
      await act(async () => sfSaveBtn().click());
      await flushPromises();
      expect(apiMock.commitGenericImportBatch.mock.calls[3][0].operation_id).toBe(sfOp1);
      expect(onImported).toHaveBeenCalledWith(
        expect.objectContaining({
          scripts: [expect.objectContaining({ id: "sf-reconciled-r8" })],
        }),
      );

      // 5) Re-convert proxy with a fresh expiry, trigger 502, advance past expiry, and verify proxy 200 OK receipt reconciliation post-expiry!
      const secondExpiry = "2026-11-22T14:15:00Z";
      apiMock.previewRecordingConversion.mockResolvedValueOnce({
        script: {
          name: "Expired Retry Proxy",
          protocol: "http",
          actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
        },
        import_draft_expires_at: secondExpiry,
        secret_binding_requirements: [preservedProxyReq],
        correlations: [],
        warnings: [],
      });
      await act(async () => convertBtn().click());
      await flushPromises();
      await flushPromises();
      expect(proxySaveBtn().disabled).toBe(false);

      apiMock.commitGenericImportBatch
        .mockRejectedValueOnce(Object.assign(new Error("502 Bad Gateway"), { status: 502 }))
        .mockResolvedValueOnce({
          count: 1,
          scripts: [{ id: "proxy-reconciled-r8", name: "Expired Retry Proxy", protocol: "http", version: "1" }],
        });
      await act(async () => proxySaveBtn().click());
      await flushPromises();
      const proxyOp2 = apiMock.commitGenericImportBatch.mock.calls[4][0].operation_id;
      expect(proxyOp2).not.toBe(proxyOp1);

      nowMs = Date.parse("2026-11-22T14:20:00Z");
      await renderStudio();
      expect(proxySaveBtn().disabled).toBe(false);

      await act(async () => proxySaveBtn().click());
      await flushPromises();
      expect(apiMock.commitGenericImportBatch.mock.calls[5][0].operation_id).toBe(proxyOp2);
      expect(onImported).toHaveBeenLastCalledWith(
        expect.objectContaining({
          scripts: [expect.objectContaining({ id: "proxy-reconciled-r8" })],
        }),
      );
    } finally {
      dateNowSpy.mockRestore();
    }
  });

  it("preserves existing import_draft_expires_at banner and credential-preserving save gate when applyImportParameterization omits import_draft_expires_at (Round 9 Low #1)", async () => {
    const onImported = vi.fn();
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const sfStopped = {
      id: "rec-r9-param-exp",
      name: "Checkout Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [{ ...req1, url: "https://acme.my.salesforce.com/aura", host: "acme.my.salesforce.com" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfStopped] });
    apiMock.getRecording.mockResolvedValue(sfStopped);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    const futureExpiry = new Date(Date.now() + 15 * 60_000).toISOString();
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Proxy Expiry Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?q=laptop" }],
      },
      import_draft_expires_at: futureExpiry,
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [{
          id: "pz-r9-proxy",
          kind: "data_param",
          var_name: "query",
          replacement: "{{var.query}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "search query",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Salesforce Expiry Draft",
        protocol: "http",
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura?record=001" }],
      },
      scripts: [],
      import_draft_expires_at: futureExpiry,
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      parameterization: {
        suggestions: [{
          id: "pz-r9-sf",
          kind: "data_param",
          var_name: "record_id",
          replacement: "{{var.record_id}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "record id",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    // Server omits import_draft_expires_at (undefined) on parameterization apply
    apiMock.applyImportParameterization
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Expiry Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/?q={{var.query}}" }],
        },
        diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz-r9-proxy" }],
        applied_count: 1,
      })
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Expiry Draft",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura?record={{var.record_id}}" }],
        },
        diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz-r9-sf" }],
        applied_count: 1,
      });

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={onImported}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const reviewSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;
    await act(async () => reviewSfBtn.click());
    await flushPromises();

    const proxyHeader = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    const proxyDataPanel = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-data-panel")!;
    const sfPanel = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    expect(proxyHeader().textContent).toContain("This import review expires at ");
    expect(proxyHeader().textContent).toContain("Save and open in Visual Editor");
    expect(sfPanel().textContent).toContain("This import review expires at ");
    expect(sfPanel().textContent).toContain("Save and open in Visual Editor");

    // Apply parameterization on Proxy draft (response omits import_draft_expires_at)
    await openProxyTab(container, "Data & parameters");
    const proxyCheckbox = proxyDataPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!;
    await act(async () => proxyCheckbox.click());
    const proxyApplyBtn = Array.from(proxyDataPanel().querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Apply selected (1)",
    )!;
    await act(async () => proxyApplyBtn.click());
    await flushPromises();

    expect(proxyHeader().textContent).toContain("This import review expires at ");
    expect(proxyHeader().textContent).toContain("Save and open in Visual Editor");

    // Apply parameterization on Salesforce draft (response omits import_draft_expires_at)
    await openProxyTab(container, "Salesforce HTTP draft");
    const sfCheckbox = sfPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!;
    await act(async () => sfCheckbox.click());
    const sfApplyBtn = Array.from(sfPanel().querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Apply selected (1)",
    )!;
    await act(async () => sfApplyBtn.click());
    await flushPromises();

    expect(sfPanel().textContent).toContain("This import review expires at ");
    expect(sfPanel().textContent).toContain("Save and open in Visual Editor");
  });

  it("keeps migration failure notice visible and calls discardImportSecretSession only once after an uncertain migrateImportSecrets error (Round 13 Finding #2)", async () => {
    const onClose = vi.fn();
    const req1 = recordedSelectionRequest("Home");
    const stoppedSession = {
      id: "rec-r13-uncertain",
      name: "Uncertain Migration Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedSession] });
    apiMock.getRecording.mockResolvedValue(stoppedSession);
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Uncertain Migration Script",
        protocol: "http",
        actions: [{ name: "01 - GET /", type: "request", method: "GET", target: "/" }],
      },
      source_secret_session_id: "r13-studio-uncertain-sec",
      source_secret_session_expires_at: "2099-01-01T00:00:00Z",
      source_secret_migration_allowed: true,
      secret_binding_requirements: [{
        id: "r13-studio-req",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "Session bearer",
        context: "Authorization header",
        suggested_name: "SESSION_BEARER",
        replacement: "Bearer {{secret.SESSION_BEARER}}",
        required: true,
        source_value_available: true,
      }],
      correlations: [],
      warnings: [],
    });
    apiMock.migrateImportSecrets.mockRejectedValueOnce(new Error("network interrupted"));

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={vi.fn()}
            onClose={onClose}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();
    await flushPromises();

    const migrateCheckbox = container.querySelector<HTMLInputElement>(".credentials-source-migration input")!;
    await act(async () => migrateCheckbox.click());

    apiMock.discardImportSecretSession.mockClear();

    const saveBtn = container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => saveBtn.click());
    await flushPromises();
    await flushPromises();

    expect(apiMock.migrateImportSecrets).toHaveBeenCalledTimes(1);
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1);
    expect(container.textContent).toContain("Detected credential migration could not be confirmed");

    // Now leave Studio via Back -> Discard changes: sourceSecretSessions MUST NOT re-discard the already-retired session!
    const backBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Back"),
    )!;
    await act(async () => backBtn.click());
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();

    expect(onClose).toHaveBeenCalledTimes(1);
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1);
  });

  it("disables parameterizeInputs while proxy parameterization is applying and clears operationBusy on reset/unmount (Round 14 Finding #1)", async () => {
    let resolveParamApply: ((value: unknown) => void) | undefined;
    const req1 = recordedSelectionRequest("Search");
    const stoppedSession = {
      id: "rec-r14-param-busy",
      name: "Search Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedSession] });
    apiMock.getRecording.mockResolvedValue(stoppedSession);
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Search Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /search", type: "request", method: "GET", target: "/search?q=shoes" }],
      },
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [{
          id: "pz-r14-busy",
          kind: "data_param",
          var_name: "query",
          replacement: "{{var.query}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "query string",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    apiMock.applyImportParameterization.mockImplementationOnce(
      () => new Promise((resolve) => { resolveParamApply = resolve; }),
    );

    const busyHistory: boolean[] = [];
    function BusyHarness() {
      const [busy, setBusy] = useState(false);
      const runner = useNavigationGuardRunner();
      useEffect(() => {
        busyHistory.push(busy);
      }, [busy]);
      return (
        <div>
          <button
            type="button"
            data-testid="reset-via-guard"
            onClick={() => runner.runGuarded(() => undefined)}
          >
            Reset via guard
          </button>
          <button
            type="button"
            data-testid="outer-dest-probe"
            disabled={busy}
          >
            Outer Destination Probe
          </button>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            destinationControl={<button type="button" data-testid="dest-folder-btn" disabled={busy}>Destination Folder</button>}
            onOperationBusyChange={setBusy}
          />
        </div>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <BusyHarness />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn().click());
    await flushPromises();

    await openProxyTab(container, "Data & parameters");
    const suggestionCheckbox = container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;
    await act(async () => suggestionCheckbox.click());

    const applyBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-data-panel button")).find(
      (b) => b.textContent?.trim() === "Apply selected (1)",
    )!;
    await act(async () => applyBtn.click());
    await flushPromises();

    const paramInputsToggle = () => (
      container.querySelector<HTMLInputElement>(".rec-proxy-review .rec-checkbox-row input[type='checkbox']") ??
      container.querySelector<HTMLInputElement>(".rec-convert-option input[type='checkbox']")
    )!;
    const outerDestProbe = () => container.querySelector<HTMLButtonElement>('[data-testid="outer-dest-probe"]')!;
    const innerDestBtn = () => container.querySelector<HTMLButtonElement>('[data-testid="dest-folder-btn"]');
    expect(paramInputsToggle().disabled).toBe(true);
    expect(outerDestProbe().disabled).toBe(true);
    expect(innerDestBtn()?.disabled).toBe(true);
    expect(busyHistory[busyHistory.length - 1]).toBe(true);

    // Discard unsaved conversion while applyImportParameterization is STILL pending -> ParameterizationReview unmounts!
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="reset-via-guard"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();

    expect(paramInputsToggle().disabled).toBe(false);
    expect(outerDestProbe().disabled).toBe(false);
    expect(busyHistory[busyHistory.length - 1]).toBe(false);

    // Resolve the late parameterization response and verify busy stays false and re-conversion mounts enabled destinationControl
    await act(async () => {
      resolveParamApply?.({
        script: { name: "Late Search Draft", protocol: "http", actions: [] },
        diffs: [],
        applied_count: 1,
      });
      await Promise.resolve();
    });
    await flushPromises();

    await act(async () => convertBtn().click());
    await flushPromises();

    expect(paramInputsToggle().disabled).toBe(false);
    expect(outerDestProbe().disabled).toBe(false);
    expect(innerDestBtn()?.disabled).toBe(false);
    expect(busyHistory[busyHistory.length - 1]).toBe(false);
  });

  it('retains RecordingStudio unsaved-work guard when sibling BrowserRecorderControlPanel cancels Open in Visual Editor ("Keep editing") on proxy and Salesforce drafts (Round 14 Finding #2)', async () => {
    const onEdit = vi.fn();
    const onImported = vi.fn();
    const onClose = vi.fn();
    const req1 = {
      ...recordedSelectionRequest("Home"),
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
    };
    const sfProxySession = {
      id: "rec-r14-guard",
      name: "Proxy Guard Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:05:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    const browserStopped = {
      id: "brec-r14-sibling",
      name: "Sibling Browser Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:06:00Z",
      start_url: "https://shop.example.com",
      current_url: "https://shop.example.com/cart",
      step_count: 1,
      steps: [{ seq: 1, kind: "navigate", url: "https://shop.example.com", timestamp: "2026-05-12T20:06:01Z" }],
      network_request_count: 1,
      har_available: true,
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfProxySession] });
    apiMock.getRecording.mockResolvedValue(sfProxySession);
    apiMock.listBrowserRecordings.mockResolvedValue({ sessions: [browserStopped] });
    apiMock.getBrowserRecording.mockResolvedValue({ session: browserStopped });
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: {
        name: "Sibling Browser Script",
        protocol: "browser",
        actions: [{ name: "Navigate", type: "navigate", target: "https://shop.example.com" }],
      },
      scripts: [{
        name: "Sibling Browser Script",
        protocol: "browser",
        actions: [{ name: "Navigate", type: "navigate", target: "https://shop.example.com" }],
      }],
      warnings: [],
      stats: {},
    });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Unsaved Proxy Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
      },
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Unsaved Salesforce Draft",
        protocol: "http",
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
      },
      scripts: [],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });
    apiMock.commitGenericImportBatch.mockImplementation(async ({ scripts }: { scripts: any[] }) => ({
      count: scripts.length,
      scripts: scripts.map((s, idx) => ({
        id: `saved-r14-${idx}`,
        name: s.name,
        protocol: s.protocol,
        version: "1.0.0",
        created_at: "2026-05-12T20:10:00Z",
        script: s,
      })),
    }));

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={onEdit}
            onImported={onImported}
            onClose={onClose}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();

    // Open sibling BrowserRecorderControlPanel and preview conversion so sibling guard is dirty
    const openBrowserBtn = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Open browser recording Sibling Browser Capture"]',
    )!;
    await act(async () => openBrowserBtn.click());
    await flushPromises();
    const previewBrowserBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Preview conversion",
    )!;
    await act(async () => previewBrowserBtn.click());
    await flushPromises();

    // 1) Convert Proxy recording -> Open in Visual Editor -> sibling guard prompts -> Keep editing -> save sibling -> Back MUST still prompt RecordingStudio!
    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const proxyHeaderEl = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    const proxyOpenBtn = Array.from(proxyHeaderEl().querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Open in Visual Editor",
    )!;
    await act(async () => proxyOpenBtn.click());
    await flushPromises();

    const unsavedDialog = () => document.body.querySelector<HTMLElement>('[role="dialog"]');
    expect(unsavedDialog()).not.toBeNull();
    expect(onEdit).not.toHaveBeenCalled();

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await flushPromises();
    expect(onEdit).not.toHaveBeenCalled();

    // Clean sibling BrowserRecorderControlPanel by saving its unverified draft
    const saveBrowserBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Save unverified draft",
    )!;
    await act(async () => saveBrowserBtn.click());
    await flushPromises();
    await flushPromises();

    // Click Back on RecordingStudio: RecordingStudio's own guard MUST still prompt!
    const backBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Back"),
    )!;
    await act(async () => backBtn().click());
    expect(onClose).not.toHaveBeenCalled();
    expect(unsavedDialog()).not.toBeNull();

    // Keep editing, discard proxy draft by saving it, then test Salesforce HTTP draft path with dirty sibling
    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await flushPromises();
    const saveProxyBtn = Array.from(proxyHeaderEl().querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Save to script library",
    )!;
    await act(async () => saveProxyBtn.click());
    await flushPromises();
    await flushPromises();

    // Make sibling BrowserRecorderControlPanel dirty again via Preview conversion
    const previewBrowserAgainBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Preview conversion",
    )!;
    await act(async () => previewBrowserAgainBtn.click());
    await flushPromises();

    // 2) Review Salesforce HTTP -> Open in Visual Editor -> sibling guard prompts -> Keep editing -> save sibling -> Back MUST still prompt RecordingStudio!
    const reviewSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;
    await act(async () => reviewSfBtn.click());
    await flushPromises();

    const sfCard = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    const sfOpenBtn = Array.from(sfCard().querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Open in Visual Editor",
    )!;
    await act(async () => sfOpenBtn.click());
    await flushPromises();

    expect(unsavedDialog()).not.toBeNull();
    expect(onEdit).not.toHaveBeenCalled();

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
    await flushPromises();
    expect(onEdit).not.toHaveBeenCalled();

    const saveBrowserAgainBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Save unverified draft",
    )!;
    await act(async () => saveBrowserAgainBtn.click());
    await flushPromises();
    await flushPromises();

    await act(async () => backBtn().click());
    expect(onClose).not.toHaveBeenCalled();
    expect(unsavedDialog()).not.toBeNull();

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Keep editing")!
        .click();
    });
  });

  it("preserves existing import_draft_expires_at when applySecretBindings omits import_draft_expires_at on Proxy and Salesforce HTTP drafts (Round 14 Finding #4)", async () => {
    const futureExpiry = new Date(Date.now() + 900_000).toISOString();
    const req1 = {
      ...recordedSelectionRequest("Home"),
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
    };
    const sfProxySession = {
      id: "rec-r14-expiry",
      name: "Expiry Secret Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfProxySession] });
    apiMock.getRecording.mockResolvedValue(sfProxySession);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Proxy Secret Expiry",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "proxy-att-1" } } },
        actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
      },
      import_draft_expires_at: futureExpiry,
      secret_binding_requirements: [
        {
          id: "r14-proxy-req-bind",
          kind: "bearer_token",
          path: "/actions/0/headers/Authorization",
          label: "API bearer",
          context: "Authorization header",
          suggested_name: "PROXY_BEARER",
          replacement: "Bearer {{secret.PROXY_BEARER}}",
          required: true,
        },
        {
          id: "r14-proxy-req-preserved",
          kind: "api_key",
          path: "/actions/0/headers/X-Api-Key",
          label: "Preserved key",
          context: "X-Api-Key header",
          suggested_name: "PRESERVED_KEY",
          replacement: "{{secret.PRESERVED_KEY}}",
          destination_value_preserved: true,
        },
      ],
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Salesforce Secret Expiry",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "sf-att-1" } } },
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
      },
      scripts: [],
      import_draft_expires_at: futureExpiry,
      secret_binding_requirements: [
        {
          id: "r14-sf-req-bind",
          kind: "bearer_token",
          path: "/actions/0/headers/Authorization",
          label: "SF bearer",
          context: "Authorization header",
          suggested_name: "SF_BEARER",
          replacement: "Bearer {{secret.SF_BEARER}}",
          required: true,
        },
        {
          id: "r14-sf-req-preserved",
          kind: "api_key",
          path: "/actions/0/headers/X-SF-Key",
          label: "Preserved SF key",
          context: "X-SF-Key header",
          suggested_name: "SF_PRESERVED_KEY",
          replacement: "{{secret.SF_PRESERVED_KEY}}",
          destination_value_preserved: true,
        },
      ],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });
    // Server omits import_draft_expires_at while rotated attestation remains on both scripts
    apiMock.applySecretBindings
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Secret Expiry",
          protocol: "http",
          metadata: { import: { preserved: { server_import_attestation_v1: "proxy-att-2" } } },
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        secret_binding_requirements: [{
          id: "r14-proxy-req-preserved",
          kind: "api_key",
          path: "/actions/0/headers/X-Api-Key",
          label: "Preserved key",
          context: "X-Api-Key header",
          suggested_name: "PRESERVED_KEY",
          replacement: "{{secret.PRESERVED_KEY}}",
          destination_value_preserved: true,
        }],
      })
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Secret Expiry",
          protocol: "http",
          metadata: { import: { preserved: { server_import_attestation_v1: "sf-att-2" } } },
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        },
        secret_binding_requirements: [{
          id: "r14-sf-req-preserved",
          kind: "api_key",
          path: "/actions/0/headers/X-SF-Key",
          label: "Preserved SF key",
          context: "X-SF-Key header",
          suggested_name: "SF_PRESERVED_KEY",
          replacement: "{{secret.SF_PRESERVED_KEY}}",
          destination_value_preserved: true,
        }],
      });
    // Reject batch save with pre-claim 422 so review stays open after applySecretBindings resolves
    apiMock.commitGenericImportBatch.mockRejectedValue(
      Object.assign(new Error("folder validation failed"), { status: 422 }),
    );

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={vi.fn()}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const reviewSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;
    await act(async () => reviewSfBtn.click());
    await flushPromises();

    const proxyHeader = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    const sfPanel = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    expect(proxyHeader().textContent).toContain("This import review expires at ");
    expect(sfPanel().textContent).toContain("This import review expires at ");

    // Trigger applySecretBindings on Proxy draft
    const proxySaveBtn = proxyHeader().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!;
    await act(async () => proxySaveBtn.click());
    await flushPromises();
    await flushPromises();

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1);
    expect(proxyHeader().textContent).toContain("This import review expires at ");

    // Trigger applySecretBindings on Salesforce HTTP draft
    const sfSaveBtn = sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!;
    await act(async () => sfSaveBtn.click());
    await flushPromises();
    await flushPromises();

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(2);
    expect(sfPanel().textContent).toContain("This import review expires at ");
  });

  it("clears stale import_draft_expires_at when parameterization or secret binding strips server_import_attestation_v1 and omits import_draft_expires_at on Proxy and Salesforce HTTP drafts (Round 15 Finding #2)", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const baseNow = new Date("2026-05-12T20:00:00Z");
    vi.setSystemTime(baseNow);
    onTestFinished(() => {
      vi.useRealTimers();
    });

    const shortExpiry = new Date(baseNow.getTime() + 10_000).toISOString();
    const onEdit = vi.fn();
    const req1 = {
      ...recordedSelectionRequest("Home"),
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
    };
    const sfProxySession = {
      id: "rec-r15-strip-expiry",
      name: "Stripped Attestation Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T19:55:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfProxySession] });
    apiMock.getRecording.mockResolvedValue(sfProxySession);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    // Part A: applyImportParameterization strips server_import_attestation_v1 and omits import_draft_expires_at
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Proxy Attested Param",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "proxy-att-param" } } },
        actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura?q=1" }],
      },
      import_draft_expires_at: shortExpiry,
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [{
          id: "pz-r15-strip-proxy",
          kind: "data_param",
          var_name: "q",
          replacement: "{{var.q}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "query",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Salesforce Attested Param",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "sf-att-param" } } },
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura?record=001" }],
      },
      scripts: [],
      import_draft_expires_at: shortExpiry,
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      parameterization: {
        suggestions: [{
          id: "pz-r15-strip-sf",
          kind: "data_param",
          var_name: "record",
          replacement: "{{var.record}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "record",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    });
    apiMock.applyImportParameterization
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Attested Param",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura?q={{var.q}}" }],
        },
        diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz-r15-strip-proxy" }],
        applied_count: 1,
      })
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Attested Param",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura?record={{var.record}}" }],
        },
        diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz-r15-strip-sf" }],
        applied_count: 1,
      });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={vi.fn()}
          onEdit={onEdit}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    const reviewSfBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;

    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    const proxyHeader = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    const proxyDataPanel = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-data-panel")!;
    const sfPanel = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    expect(proxyHeader().textContent).toContain("This import review expires at ");
    expect(sfPanel().textContent).toContain("This import review expires at ");

    // Apply parameterization on both cards (stripping server_import_attestation_v1 & omitting expiry)
    await openProxyTab(container, "Data & parameters");
    await act(async () => {
      proxyDataPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.click();
    });
    await act(async () => {
      Array.from(proxyDataPanel().querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Apply selected (1)")!
        .click();
    });
    await flushPromises();

    await openProxyTab(container, "Salesforce HTTP draft");
    await act(async () => {
      sfPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.click();
    });
    await act(async () => {
      Array.from(sfPanel().querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Apply selected (1)")!
        .click();
    });
    await flushPromises();

    expect(proxyHeader().textContent).not.toContain("This import review expires at ");
    expect(sfPanel().textContent).not.toContain("This import review expires at ");

    // Advance clock well past shortExpiry: both cards MUST stay interactive!
    await act(async () => {
      vi.setSystemTime(new Date(baseNow.getTime() + 60_000));
      vi.advanceTimersByTime(60_000);
    });
    await flushPromises();

    const proxySaveBtnA = proxyHeader().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!;
    const proxyOpenBtnA = Array.from(proxyHeader().querySelectorAll<HTMLButtonElement>(".rec-review-header-actions button"))
      .find((b) => b.textContent?.includes("Open in Visual Editor") || b.textContent?.includes("Save and open"))!;
    const sfSaveBtnA = sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!;
    const sfOpenBtnA = sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-secondary")!;
    expect(proxySaveBtnA.disabled).toBe(false);
    expect(proxyOpenBtnA.disabled).toBe(false);
    expect(sfSaveBtnA.disabled).toBe(false);
    expect(sfOpenBtnA.disabled).toBe(false);

    // Part B: applySecretBindings strips server_import_attestation_v1 and omits import_draft_expires_at
    const secondExpiry = new Date(Date.now() + 10_000).toISOString();
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Proxy Attested Secret",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "proxy-att-sec" } } },
        actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
      },
      import_draft_expires_at: secondExpiry,
      secret_binding_requirements: [{
        id: "r15-proxy-strip-sec",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "API bearer",
        context: "Authorization header",
        suggested_name: "PROXY_STRIP_SECRET",
        replacement: "Bearer {{secret.PROXY_STRIP_SECRET}}",
        required: true,
      }],
      correlations: [],
      warnings: [],
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Salesforce Attested Secret",
        protocol: "http",
        metadata: { import: { preserved: { server_import_attestation_v1: "sf-att-sec" } } },
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
      },
      scripts: [],
      import_draft_expires_at: secondExpiry,
      secret_binding_requirements: [{
        id: "r15-sf-strip-sec",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "SF bearer",
        context: "Authorization header",
        suggested_name: "SF_STRIP_SECRET",
        replacement: "Bearer {{secret.SF_STRIP_SECRET}}",
        required: true,
      }],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });
    apiMock.applySecretBindings
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Attested Secret",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        secret_binding_requirements: [],
      })
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Attested Secret",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        },
        secret_binding_requirements: [],
      });
    apiMock.commitGenericImportBatch.mockRejectedValue(
      Object.assign(new Error("folder validation failed"), { status: 422 }),
    );

    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    expect(proxyHeader().textContent).toContain("This import review expires at ");
    expect(sfPanel().textContent).toContain("This import review expires at ");

    await act(async () => {
      proxyHeader().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.click();
    });
    await flushPromises();
    await flushPromises();

    await act(async () => {
      sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!.click();
    });
    await flushPromises();
    await flushPromises();

    expect(proxyHeader().textContent).not.toContain("This import review expires at ");
    expect(sfPanel().textContent).not.toContain("This import review expires at ");

    await act(async () => {
      vi.setSystemTime(new Date(Date.now() + 60_000));
      vi.advanceTimersByTime(60_000);
    });
    await flushPromises();

    expect(proxyHeader().querySelector<HTMLButtonElement>(".rec-review-header-cta .btn-primary")!.disabled).toBe(false);
    expect(
      Array.from(proxyHeader().querySelectorAll<HTMLButtonElement>(".rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Open in Visual Editor") || b.textContent?.includes("Save and open"))!.disabled,
    ).toBe(false);
    expect(sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!.disabled).toBe(false);
    expect(sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-secondary")!.disabled).toBe(false);
  });

  it("gates proxy parameterizeInputs checkbox during converting, convertedSaveInProgress, and convertedCredentialActionInProgress (Round 15 Finding #3)", async () => {
    let resolveConvert: ((value: unknown) => void) | undefined;
    let resolveSecretApply: ((value: unknown) => void) | undefined;
    let resolveBatchSave: ((value: unknown) => void) | undefined;
    const onEdit = vi.fn();
    const req1 = recordedSelectionRequest("Checkout");
    const stoppedSession = {
      id: "rec-r15-opt-gate",
      name: "Checkout Gate Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [stoppedSession] });
    apiMock.getRecording.mockResolvedValue(stoppedSession);
    apiMock.previewRecordingConversion.mockImplementationOnce(
      () => new Promise((resolve) => { resolveConvert = resolve; }),
    );
    apiMock.applySecretBindings.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSecretApply = resolve; }),
    );
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise((resolve) => { resolveBatchSave = resolve; }),
    );

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={vi.fn()}
          onEdit={onEdit}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const paramInputsToggle = () => (
      container.querySelector<HTMLInputElement>(".rec-proxy-review .rec-checkbox-row input[type='checkbox']") ??
      container.querySelector<HTMLInputElement>(".rec-convert-option input[type='checkbox']")
    )!;
    expect(paramInputsToggle().disabled).toBe(false);

    // 1) Gated during converting
    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();
    expect(paramInputsToggle().disabled).toBe(true);

    await act(async () => {
      resolveConvert?.({
        script: {
          name: "Checkout Gate Script",
          protocol: "http",
          actions: [{ name: "01 - GET /checkout", type: "request", method: "GET", target: "/checkout" }],
        },
        secret_binding_requirements: [{
          id: "r15-gate-req",
          kind: "bearer_token",
          path: "/actions/0/headers/Authorization",
          label: "API bearer",
          context: "Authorization header",
          suggested_name: "GATE_TOKEN",
          replacement: "Bearer {{secret.GATE_TOKEN}}",
          required: true,
        }],
        correlations: [],
        warnings: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(paramInputsToggle().disabled).toBe(false);

    // 2) Gated during convertedCredentialActionInProgress (Open in Visual Editor preparing secret bindings)
    const openEditorBtn = Array.from(
      container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"),
    ).find((b) => b.textContent?.trim() === "Open in Visual Editor")!;
    await act(async () => openEditorBtn.click());
    await flushPromises();
    expect(paramInputsToggle().disabled).toBe(true);

    await act(async () => {
      resolveSecretApply?.({
        script: {
          name: "Checkout Gate Script",
          protocol: "http",
          actions: [{ name: "01 - GET /checkout", type: "request", method: "GET", target: "/checkout" }],
        },
        secret_binding_requirements: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(onEdit).toHaveBeenCalledTimes(1);
    expect(paramInputsToggle().disabled).toBe(false);

    // 3) Gated during convertedSaveInProgress
    const saveBtn = container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => saveBtn.click());
    await flushPromises();
    expect(paramInputsToggle().disabled).toBe(true);

    await act(async () => {
      resolveBatchSave?.({
        count: 1,
        scripts: [{
          id: "saved-r15-gate",
          name: "Checkout Gate Script",
          protocol: "http",
          version: "1.0.0",
          created_at: "2026-05-12T20:10:00Z",
        }],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(paramInputsToggle().disabled).toBe(false);
  });

  it("gates Convert to script, Review Salesforce HTTP, and Salesforce stale Refresh conversion during in-flight async work, and prevents stale credential-action settlement from clearing a newer token (Round 16 Finding #1)", async () => {
    const onEdit = vi.fn();
    const req1 = {
      ...recordedSelectionRequest("Home"),
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
    };
    const sfProxySession = {
      id: "rec-r16-gates",
      name: "Gate Check Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfProxySession] });
    apiMock.getRecording.mockResolvedValue(sfProxySession);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    const buildConvertPayload = (name: string) => ({
      script: {
        name,
        protocol: "http",
        actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura?q=1" }],
      },
      secret_binding_requirements: [{
        id: `req-${name}`,
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "API bearer",
        context: "Authorization header",
        suggested_name: "PROXY_R16_TOKEN",
        replacement: "Bearer {{secret.PROXY_R16_TOKEN}}",
        required: true,
      }],
      parameterization: {
        suggestions: [{
          id: `pz-${name}`,
          kind: "data_param",
          var_name: "q",
          replacement: "{{var.q}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "query",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
      correlations: [],
      warnings: [],
    });
    const buildSfPayload = (name: string) => ({
      script: {
        name,
        protocol: "http",
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura?r=1" }],
      },
      scripts: [],
      secret_binding_requirements: [{
        id: `sf-req-${name}`,
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "SF bearer",
        context: "Authorization header",
        suggested_name: "SF_R16_TOKEN",
        replacement: "Bearer {{secret.SF_R16_TOKEN}}",
        required: true,
      }],
      parameterization: {
        suggestions: [{
          id: `sf-pz-${name}`,
          kind: "data_param",
          var_name: "r",
          replacement: "{{var.r}}",
          confidence: 0.9,
          rule_id: "data_param.query",
          rationale: "record",
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    });

    apiMock.previewRecordingConversion
      .mockResolvedValueOnce(buildConvertPayload("Proxy R16 A"))
      .mockResolvedValueOnce(buildConvertPayload("Proxy R16 B"));
    apiMock.importSalesforce
      .mockResolvedValueOnce(buildSfPayload("SF R16 A"))
      .mockResolvedValueOnce(buildSfPayload("SF R16 B"));

    function DiscardTrigger() {
      const runner = useNavigationGuardRunner();
      return (
        <button
          type="button"
          data-testid="r16-discard-trigger"
          onClick={() => runner.runGuarded(() => undefined)}
        >
          Discard trigger
        </button>
      );
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <DiscardTrigger />
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onImported={vi.fn()}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const convertBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script" || b.textContent?.trim() === "Converting…",
    )!;
    const reviewSfBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Review Salesforce HTTP" || b.textContent?.trim() === "Reviewing…",
    )!;

    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    const proxyDataPanel = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-data-panel")!;
    const proxyOpenBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Open in Visual Editor") || b.textContent?.includes("Save and open") || b.textContent?.includes("Preparing editor"))!;
    const sfPanel = () => container.querySelector<HTMLElement>(".rec-salesforce-panel")!;

    // 1) Parameterization apply gates Convert to script (proxy) and Review Salesforce HTTP + stale Refresh conversion (Salesforce)
    let resolveProxyParam!: (value: unknown) => void;
    let resolveSfParam!: (value: unknown) => void;
    apiMock.applyImportParameterization
      .mockImplementationOnce(() => new Promise((resolve) => { resolveProxyParam = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSfParam = resolve; }));

    await openProxyTab(container, "Data & parameters");
    await act(async () => {
      proxyDataPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.click();
    });
    await act(async () => {
      Array.from(proxyDataPanel().querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Apply selected (1)")!
        .click();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(true);

    // Mutate request exclusion so Salesforce card shows stale "Refresh conversion" banner, then start Salesforce parameterization apply!
    apiMock.updateRecordedRequest.mockResolvedValueOnce({ ...req1, excluded: true });
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.getAttribute("aria-label") === "Select recording session Gate Check Capture")!
        .click();
    });
    await flushPromises();
    await openProxyTab(container, "Captured requests");
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Exclude")!
        .click();
    });
    await flushPromises();

    await openProxyTab(container, "Salesforce HTTP draft");
    const sfStaleRefreshBtn = () => container.querySelector<HTMLButtonElement>('[data-testid="salesforce-conversion-stale"] button')!;
    expect(sfStaleRefreshBtn().disabled).toBe(false);

    await act(async () => {
      sfPanel().querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.click();
    });

    await act(async () => {
      Array.from(sfPanel().querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Apply selected (1)")!
        .click();
    });
    await flushPromises();
    expect(reviewSfBtn().disabled).toBe(true);
    expect(sfStaleRefreshBtn().disabled).toBe(true);

    await act(async () => {
      resolveProxyParam({
        script: buildConvertPayload("Proxy R16 A").script,
        diffs: [],
        applied_count: 1,
      });
      resolveSfParam({
        script: buildSfPayload("SF R16 A").script,
        diffs: [],
        applied_count: 1,
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(false);
    expect(reviewSfBtn().disabled).toBe(false);
    expect(sfStaleRefreshBtn().disabled).toBe(false);

    // Refresh both drafts so neither is stale, then test tokenized CredentialActionInProgress!
    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => sfStaleRefreshBtn().click());
    await flushPromises();

    // 2) Start credential action #1 on BOTH Proxy and Salesforce (Open in Visual Editor), discard via guard, re-open fresh drafts and start credential action #2:
    //    resolving stale action #1 MUST NOT clear CredentialActionInProgress or re-enable Convert to script / Review Salesforce HTTP!
    let resolveProxySec1!: (value: unknown) => void;
    let resolveSfSec1!: (value: unknown) => void;
    let resolveProxySec2!: (value: unknown) => void;
    let resolveSfSec2!: (value: unknown) => void;
    apiMock.applySecretBindings
      .mockImplementationOnce(() => new Promise((resolve) => { resolveProxySec1 = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSfSec1 = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveProxySec2 = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSfSec2 = resolve; }));

    await act(async () => {
      proxyOpenBtn().click();
      sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-secondary")!.click();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(true);
    expect(reviewSfBtn().disabled).toBe(true);

    // Discard via NavigationGuardProvider -> bumps token refs and clears in-progress flags
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="r16-discard-trigger"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(false);
    expect(reviewSfBtn().disabled).toBe(false);

    // Re-convert Proxy R16 C alone, start Proxy credential action #2, and verify stale action #1 settlement does NOT clear action #2's busy state!
    apiMock.previewRecordingConversion.mockResolvedValueOnce(buildConvertPayload("Proxy R16 C"));
    await act(async () => convertBtn().click());
    await flushPromises();

    await act(async () => {
      proxyOpenBtn().click();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(true);

    await act(async () => {
      resolveProxySec1({
        script: buildConvertPayload("Proxy R16 B").script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(true);
    expect(onEdit).not.toHaveBeenCalled();

    await act(async () => {
      resolveProxySec2({
        script: buildConvertPayload("Proxy R16 C").script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(convertBtn().disabled).toBe(false);
    expect(onEdit).toHaveBeenCalledTimes(1);

    // Discard Proxy R16 C, then re-review SF R16 C alone, start SF credential action #2, and verify stale SF action #1 settlement does NOT clear action #2's busy state!
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="r16-discard-trigger"]')!.click();
    });
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent === "Discard changes")!
        .click();
    });
    await flushPromises();

    apiMock.importSalesforce.mockResolvedValueOnce(buildSfPayload("SF R16 C"));
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    await act(async () => {
      sfPanel().querySelector<HTMLButtonElement>(".rec-result-actions .btn-secondary")!.click();
    });
    await flushPromises();
    expect(reviewSfBtn().disabled).toBe(true);

    await act(async () => {
      resolveSfSec1({
        script: buildSfPayload("SF R16 B").script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(reviewSfBtn().disabled).toBe(true);
    expect(onEdit).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveSfSec2({
        script: buildSfPayload("SF R16 C").script,
        secret_binding_requirements: [],
      });
      await Promise.resolve();
    });
    await flushPromises();
    expect(reviewSfBtn().disabled).toBe(false);
    expect(onEdit).toHaveBeenCalledTimes(2);
  });

  it("catches mid-action errors in handleEditConvertedScript and handleEditSalesforceScript without unhandled rejections and renders error feedback (Round 17 Finding #2)", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const baseNow = new Date("2026-05-12T20:00:00Z");
    vi.setSystemTime(baseNow);
    onTestFinished(() => {
      vi.useRealTimers();
    });

    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason);
    };
    const onWindowUnhandled = (event: PromiseRejectionEvent) => {
      unhandled.push(event.reason);
    };
    const nodeProcess = (
      globalThis as {
        process?: {
          on(event: string, listener: (reason: unknown) => void): void;
          off(event: string, listener: (reason: unknown) => void): void;
        };
      }
    ).process;
    nodeProcess?.on("unhandledRejection", onUnhandled);
    window.addEventListener("unhandledrejection", onWindowUnhandled);
    onTestFinished(() => {
      nodeProcess?.off("unhandledRejection", onUnhandled);
      window.removeEventListener("unhandledrejection", onWindowUnhandled);
    });

    const onEdit = vi.fn();
    const busyStates: boolean[] = [];
    const req1 = {
      ...recordedSelectionRequest("Home"),
      url: "https://acme.my.salesforce.com/aura",
      path: "/aura",
      host: "acme.my.salesforce.com",
    };
    const sfProxySession = {
      id: "rec-r17-edit-catch",
      name: "Edit Catch Capture",
      status: "stopped" as const,
      started_at: "2026-05-12T19:55:00Z",
      base_url: "https://acme.my.salesforce.com",
      filters: { exclude_static: true },
      requests: [req1],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfProxySession] });
    apiMock.getRecording.mockResolvedValue(sfProxySession);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: () => Promise.resolve(new Blob(['{"log":{"entries":[]}}'], { type: "application/json" })),
    });

    const shortExpiry = new Date(baseNow.getTime() + 5_000).toISOString();
    const proxyRequirement = {
      id: "r17-proxy-edit-req",
      kind: "bearer_token",
      path: "/actions/0/headers/Authorization",
      label: "API bearer",
      context: "Authorization header",
      suggested_name: "PROXY_EDIT_TOKEN",
      replacement: "Bearer {{secret.PROXY_EDIT_TOKEN}}",
      required: true,
    };
    const sfRequirement = {
      id: "r17-sf-edit-req",
      kind: "bearer_token",
      path: "/actions/0/headers/Authorization",
      label: "SF bearer",
      context: "Authorization header",
      suggested_name: "SF_EDIT_TOKEN",
      replacement: "Bearer {{secret.SF_EDIT_TOKEN}}",
      required: true,
    };
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Direct Edit",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        secret_binding_requirements: [proxyRequirement],
        correlations: [],
        warnings: [],
      })
      .mockResolvedValueOnce({
        script: {
          name: "Proxy Expiring Edit",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        import_draft_expires_at: shortExpiry,
        secret_binding_requirements: [proxyRequirement],
        correlations: [],
        warnings: [],
      });
    apiMock.importSalesforce
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Direct Edit",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        },
        scripts: [],
        secret_binding_requirements: [sfRequirement],
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
      })
      .mockResolvedValueOnce({
        script: {
          name: "Salesforce Expiring Edit",
          protocol: "http",
          actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
        },
        scripts: [],
        import_draft_expires_at: shortExpiry,
        secret_binding_requirements: [sfRequirement],
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
      });

    await act(async () => {
      root.render(
        <RecordingStudio
          activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
          onImported={vi.fn()}
          onEdit={onEdit}
          onOperationBusyChange={(busy) => {
            busyStates.push(busy);
          }}
        />,
      );
    });
    await flushPromises();
    await openProxyAdvanced(container);

    // Dirty requestDraft so Open in Visual Editor prompts confirmAction before prepare*Script
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.getAttribute("aria-label") === "Select recording session Edit Catch Capture")!
        .click();
    });
    await flushPromises();
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.getAttribute("aria-label") === "Select request 1 — Home")!
        .click();
    });
    const stepInput = () => container.querySelector<HTMLInputElement>(".rec-request-editor input")!;
    await act(async () => setInput(stepInput(), "Unsaved Request Edit"));

    const convertBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    const reviewSfBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.includes("Review Salesforce HTTP"),
    )!;

    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    const proxyOpenBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Open in Visual Editor") || b.textContent?.includes("Save and open"))!;
    const sfOpenBtn = () =>
      container.querySelector<HTMLButtonElement>(".rec-salesforce-panel .rec-result-actions .btn-secondary")!;
    expect(proxyOpenBtn()).toBeTruthy();
    expect(sfOpenBtn()).toBeTruthy();

    // Part A: Direct uncaught exception inside handleEditConvertedScript / handleEditSalesforceScript try block
    const confirmSpy = vi.spyOn(window, "confirm");
    onTestFinished(() => {
      confirmSpy.mockRestore();
    });
    confirmSpy.mockImplementationOnce(() => {
      throw new Error("Proxy Visual Editor preparation aborted");
    });

    await act(async () => {
      proxyOpenBtn().click();
    });
    await flushPromises();
    await flushPromises();

    expect(unhandled).toEqual([]);
    expect(onEdit).not.toHaveBeenCalled();
    expect(stepInput().value).toBe("Unsaved Request Edit");
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain(
      "Proxy Visual Editor preparation aborted",
    );
    expect(busyStates[busyStates.length - 1]).toBe(false);
    expect(convertBtn().disabled).toBe(false);

    confirmSpy.mockImplementationOnce(() => {
      throw new Error("Salesforce Visual Editor preparation aborted");
    });

    await act(async () => {
      sfOpenBtn().click();
    });
    await flushPromises();
    await flushPromises();

    expect(unhandled).toEqual([]);
    expect(onEdit).not.toHaveBeenCalled();
    expect(stepInput().value).toBe("Unsaved Request Edit");
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain(
      "Salesforce Visual Editor preparation aborted",
    );
    expect(busyStates[busyStates.length - 1]).toBe(false);
    expect(reviewSfBtn().disabled).toBe(false);

    // Part B: Draft expires right before Save and open in Visual Editor click (between timer ticks) on BOTH Proxy and Salesforce
    await act(async () => convertBtn().click());
    await flushPromises();
    await act(async () => reviewSfBtn().click());
    await flushPromises();

    vi.setSystemTime(new Date(baseNow.getTime() + 10_000));

    await act(async () => {
      proxyOpenBtn().click();
    });
    await flushPromises();
    expect(unhandled).toEqual([]);
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain(
      "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
    );
    expect(busyStates[busyStates.length - 1]).toBe(false);

    await act(async () => {
      sfOpenBtn().click();
    });
    await flushPromises();
    expect(unhandled).toEqual([]);
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain(
      "This credential-preserving import draft has expired. Re-run the import before saving or editing it.",
    );
    expect(busyStates[busyStates.length - 1]).toBe(false);
  });

  it("places BrowserRecorderControlPanel ahead of hidden start form in DOM order without 'docked below' copy (R-17)", async () => {
    apiMock.listBrowserRecordings.mockResolvedValue({
      sessions: [
        {
          id: "brec-order",
          name: "Order Check",
          status: "stopped",
          start_url: "https://shop.example/cart",
          capture_har: true,
          started_at: "2026-05-12T20:00:00Z",
          stopped_at: "2026-05-12T20:01:00Z",
          step_count: 1,
          navigation_count: 1,
          network_request_count: 2,
          websocket_count: 0,
          warning_count: 0,
          har_available: true,
        },
      ],
      count: 1,
    });
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-order",
        name: "Order Check",
        status: "stopped",
        start_url: "https://shop.example/cart",
        capture_har: true,
        started_at: "2026-05-12T20:00:00Z",
        stopped_at: "2026-05-12T20:01:00Z",
        step_count: 1,
        navigation_count: 1,
        network_request_count: 2,
        websocket_count: 0,
        warning_count: 0,
        har_available: true,
        steps: [],
      },
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();

    expect(container.textContent).not.toContain("docked below");
    expect(container.textContent).toContain("from the control panel that opens here.");

    const launcher = container.querySelector(".rec-browser-launcher")!;
    const startFormBefore = launcher.querySelector(".rec-start-form")!;
    expect(startFormBefore.hasAttribute("hidden")).toBe(false);

    const openBtn = container.querySelector<HTMLButtonElement>(
      'button[aria-label="Open browser recording Order Check"]',
    )!;
    await act(async () => {
      openBtn.click();
    });
    await flushPromises();

    const panel = launcher.querySelector('[data-testid="browser-recorder-panel"]')!;
    const startFormAfter = launcher.querySelector(".rec-start-form")!;
    expect(panel).not.toBeNull();
    expect(startFormAfter.hasAttribute("hidden")).toBe(true);
    expect(
      Boolean(panel.compareDocumentPosition(startFormAfter) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
  });

  it("associates browser/bridge labels via htmlFor, aligns Proxy setup & request row accessible names, and names request table (R-18, R-19)", async () => {
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-a11y",
          name: "A11y Capture",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          base_url: "https://shop.example.com",
          filters: { exclude_static: true },
          requests: [
            {
              seq: 1,
              timestamp: "2026-05-12T20:00:01Z",
              method: "GET",
              url: "https://shop.example.com/checkout?step=2",
              path: "/checkout",
              query_string: "step=2",
              host: "shop.example.com",
              status_code: 200,
              response_time_ms: 42,
              content_type: "text/html",
              body: "",
              think_time_ms: 0,
              is_static: false,
            },
          ],
        },
      ],
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-a11y",
      name: "A11y Capture",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://shop.example.com",
      filters: { exclude_static: true },
      requests: [
        {
          seq: 1,
          timestamp: "2026-05-12T20:00:01Z",
          method: "GET",
          url: "https://shop.example.com/checkout?step=2",
          path: "/checkout",
          query_string: "step=2",
          host: "shop.example.com",
          status_code: 200,
          response_time_ms: 42,
          content_type: "text/html",
          body: "",
          think_time_ms: 0,
          is_static: false,
        },
      ],
    });

    await act(async () => {
      root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();

    // Open Advanced options to verify Exclude hosts <label htmlFor>
    const advBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Advanced options",
    )!;
    await act(async () => {
      advBtn.click();
    });

    for (const [id, expectedLabel] of [
      ["rec-browser-start-url", "Start URL"],
      ["rec-browser-device-preset", "Emulated device preset"],
      ["rec-browser-exclude-hosts", "Exclude hosts"],
    ] as const) {
      const control = container.querySelector<HTMLInputElement | HTMLSelectElement>(`#${id}`);
      expect(control, id).not.toBeNull();
      expect(control!.labels?.[0]?.textContent?.trim()).toBe(expectedLabel);
    }

    // Proxy setup button accessible name matches visible text
    const setupToggle = container.querySelector<HTMLButtonElement>(".rec-setup-toggle")!;
    expect(setupToggle.getAttribute("aria-label")).toBeNull();
    expect(setupToggle.textContent?.trim()).toBe("Proxy setup");

    // Captured HTTP requests table has accessible name, column scopes, and WCAG 2.5.3 request button label
    await clickRecordingControl("Select recording session A11y Capture");
    const reqTable = container.querySelector('table[aria-label="Captured HTTP requests"]');
    expect(reqTable).not.toBeNull();
    expect(Array.from(reqTable!.querySelectorAll("thead th")).every((th) => th.getAttribute("scope") === "col")).toBe(true);
    const reqBtn = reqTable!.querySelector<HTMLButtonElement>("button.rec-request-select")!;
    expect(reqBtn.textContent?.trim()).toBe("/checkout?step=2");
    expect(reqBtn.getAttribute("aria-label")).toBe("Select request 1 — /checkout?step=2");

    // Bridge view: Platform <label htmlFor> & .rec-bridge-status alert/status role
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      ca_cert_path: "artifacts/recorder/ca-cert.pem",
      active: null,
      browser: {
        availability: { available: false, reason: "no display" },
        active: null,
      },
    });
    apiMock.pairBrowserRecorderBridge.mockRejectedValueOnce(
      Object.assign(new Error("connection refused"), { status: 503 }),
    );
    await act(async () => {
      root.render(<RecordingStudio key="bridge-a11y" activeProject={{ id: "proj-1", name: "Web" } as any} />);
    });
    await flushPromises();
    const platformSelect = container.querySelector<HTMLSelectElement>("#rec-agent-platform");
    expect(platformSelect).not.toBeNull();
    expect(platformSelect!.labels?.[0]?.textContent?.trim()).toBe("Platform");

    const connectBtn = Array.from(container.querySelectorAll("button")).find((b) => b.textContent === "Connect")!;
    await act(async () => {
      connectBtn.click();
    });
    await flushPromises();
    const bridgeStatus = container.querySelector(".rec-bridge-status");
    expect(bridgeStatus).not.toBeNull();
    expect(bridgeStatus!.getAttribute("role")).toBe("alert");
  });

  it("flips .rec-bridge-status between role='alert'/error on bridge drop and role='status'/success on recovery (R-19)", async () => {
    vi.useFakeTimers();
    try {
      apiMock.browserRecorderBridge = {
        origin: "http://127.0.0.1:27777",
        token: "tok",
        session_id: "s-drop",
      };
      apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-drop";
      apiMock.getRecorderStatus.mockResolvedValue({
        proxy_addr: ":8081",
        ca_cert_path: "artifacts/recorder/ca-cert.pem",
        active: null,
        browser: {
          availability: { available: false, reason: "production mode" },
          active: null,
        },
      });
      apiMock.getBrowserRecorderBridgeStatus
        .mockRejectedValueOnce(new Error("Failed to fetch"))
        .mockResolvedValueOnce({
          bridge: {
            availability: { available: false, reason: "browser not ready yet" },
            active: null,
          },
        });

      await act(async () => {
        root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
      });
      await flushPromises();

      const dropped = container.querySelector(".rec-bridge-status");
      expect(dropped).not.toBeNull();
      expect(dropped!.className).toContain("error");
      expect(dropped!.getAttribute("role")).toBe("alert");
      expect(dropped!.textContent).toBe("The Recording Agent is not responding");

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2000);
      });
      await flushPromises();

      const recovered = container.querySelector(".rec-bridge-status");
      expect(recovered).not.toBeNull();
      expect(recovered!.className).toContain("success");
      expect(recovered!.getAttribute("role")).toBe("status");
      expect(recovered!.textContent).toBe("Connected to http://127.0.0.1:27777");
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps error banners persistent with role='alert' and Dismiss button while auto-clearing success banners at 4000ms (R-19)", async () => {
    vi.useFakeTimers();
    try {
      apiMock.listRecordings.mockResolvedValue({ sessions: [] });
      apiMock.startBrowserRecording.mockRejectedValueOnce(new Error("Browser launch blocked"));

      await act(async () => {
        root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
      });
      await flushPromises();

      // Trigger error feedback
      const urlInput = container.querySelector<HTMLInputElement>("#rec-browser-start-url")!;
      await act(async () => {
        setInput(urlInput, "shop.example/login");
      });
      const startBtn = Array.from(container.querySelectorAll("button")).find((b) =>
        b.textContent?.includes("Start browser recording"),
      )!;
      await act(async () => {
        startBtn.click();
      });
      await flushPromises();

      const errorBanner = container.querySelector(".rec-feedback.error");
      expect(errorBanner).not.toBeNull();
      expect(errorBanner!.getAttribute("role")).toBe("alert");
      expect(errorBanner!.querySelector(".rec-feedback-text")?.textContent).toBe("Browser launch blocked");

      // Persists past 4000ms
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000);
      });
      expect(container.querySelector(".rec-feedback.error")).not.toBeNull();

      // Dismisses explicitly
      const dismissBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Dismiss error"]')!;
      expect(dismissBtn.textContent).toBe("Dismiss");
      await act(async () => {
        dismissBtn.click();
      });
      expect(container.querySelector(".rec-feedback.error")).toBeNull();

      // Success feedback still auto-clears at 4000ms with role="status" and no Dismiss button
      await openProxyAdvanced(container);
      const copyCaBtn = Array.from(container.querySelectorAll("button")).find((b) =>
        b.textContent?.includes("Copy path"),
      )!;
      await act(async () => {
        copyCaBtn.click();
      });
      await flushPromises();

      const successBanner = container.querySelector(".rec-feedback.success");
      expect(successBanner).not.toBeNull();
      expect(successBanner!.getAttribute("role")).toBe("status");
      expect(successBanner!.querySelector('button[aria-label="Dismiss error"]')).toBeNull();

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000);
      });
      expect(container.querySelector(".rec-feedback")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("auto-expands Proxy setup on first run with zero proxy sessions and remembers explicit collapse/open choices (R-9)", async () => {
    let resolveList!: (value: { sessions: unknown[] }) => void;
    apiMock.listRecordings.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveList = resolve;
        }),
    );

    await act(async () => {
      root.render(<RecordingStudio />);
    });

    // Pre-load default remains collapsed before listRecordings settles
    expect(container.querySelector("#recording-proxy-setup-steps")).toBeNull();

    await act(async () => {
      resolveList({ sessions: [] });
    });
    await flushPromises();

    // Auto-expanded on first run when 0 proxy sessions exist
    expect(container.querySelector("#recording-proxy-setup-steps")).not.toBeNull();
    expect(window.localStorage.getItem("apexload.recording.proxySetupOpen")).toBeNull();

    // Collapsing saves explicit preference and survives reload even with 0 sessions
    const toggle = container.querySelector<HTMLButtonElement>("button.rec-setup-toggle")!;
    await act(async () => {
      toggle.click();
    });
    expect(container.querySelector("#recording-proxy-setup-steps")).toBeNull();
    expect(window.localStorage.getItem("apexload.recording.proxySetupOpen")).toBe("collapsed");

    apiMock.listRecordings.mockResolvedValue({ sessions: [] });
    await act(async () => {
      root.render(<RecordingStudio key="reloaded-collapsed" />);
    });
    await flushPromises();
    expect(container.querySelector("#recording-proxy-setup-steps")).toBeNull();

    // Expanding saves "open" and survives reload even when sessions exist
    await act(async () => {
      container.querySelector<HTMLButtonElement>("button.rec-setup-toggle")!.click();
    });
    expect(window.localStorage.getItem("apexload.recording.proxySetupOpen")).toBe("open");

    apiMock.listRecordings.mockResolvedValue({
      sessions: [recordingSelectionFixture("Existing")],
    });
    await act(async () => {
      root.render(<RecordingStudio key="reloaded-open" />);
    });
    await flushPromises();
    expect(container.querySelector("#recording-proxy-setup-steps")).not.toBeNull();

    // Storage access errors (e.g. private mode) do not break toggling Proxy setup
    const getItemSpy = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("storage blocked");
    });
    const setItemSpy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("storage blocked");
    });
    try {
      apiMock.listRecordings.mockResolvedValue({ sessions: [] });
      await act(async () => {
        root.render(<RecordingStudio key="storage-blocked" />);
      });
      await flushPromises();
      expect(container.querySelector("#recording-proxy-setup-steps")).not.toBeNull();
      await act(async () => {
        container.querySelector<HTMLButtonElement>("button.rec-setup-toggle")!.click();
      });
      expect(container.querySelector("#recording-proxy-setup-steps")).toBeNull();
    } finally {
      getItemSpy.mockRestore();
      setItemSpy.mockRestore();
    }
  });

  it("renders masked macOS and uncredentialed Windows terminal script previews (C17)", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:49161",
      proxy_auth_token: "live-proxy-secret",
      ca_cert_path: "private/recorder/ca-cert.pem",
      active: null,
      browser: { availability: { available: true }, active: null },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();
    await openProxyAdvanced(container);

    const macDetails = container.querySelector<HTMLDetailsElement>("details.rec-script-preview");
    expect(macDetails).not.toBeNull();
    expect(macDetails?.querySelector("summary")?.textContent?.trim()).toBe("Preview terminal script");
    expect(macDetails?.querySelector("pre code")?.textContent).toContain("PROXY_PASSWORD='••••••••'");
    expect(macDetails?.querySelector("pre code")?.textContent).not.toContain("live-proxy-secret");

    const copyMacStart = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Copy start proxy command",
    )!;
    await act(async () => copyMacStart.click());
    expect(clipboardWriteMock).toHaveBeenLastCalledWith(
      expect.stringContaining("PROXY_PASSWORD='live-proxy-secret'"),
    );

    const windowsToggle = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Windows 11",
    )!;
    await act(async () => windowsToggle.click());
    const winDetails = container.querySelector<HTMLDetailsElement>("details.rec-script-preview");
    expect(winDetails?.querySelector("summary")?.textContent?.trim()).toBe("Preview terminal script");
    expect(winDetails?.querySelector("pre code")?.textContent).toContain("windows-11-wininet.json");
    expect(winDetails?.querySelector("pre code")?.textContent).not.toContain("live-proxy-secret");
    expect(winDetails?.querySelector("pre code")?.textContent).not.toContain("PROXY_PASSWORD");
  });

  it("shows OS-matched restore button at top level and places alternate OS inside Other OS disclosure", async () => {
    const startedAt = "2026-05-12T20:00:00Z";
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true, private_targets_allowed: true },
      active: { id: "rec-os", name: "OS Restore", status: "recording", request_count: 1, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-os",
      name: "OS Restore",
      status: "recording",
      request_count: 1,
      started_at: startedAt,
      requests: [recordedSelectionRequest("Home")],
      filters: { exclude_static: true },
    });

    // Default (macOS / non-Windows)
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const activePanel = () => container.querySelector(".rec-active-panel")!;
    const otherOsMac = activePanel().querySelector("details.rec-other-os")!;
    expect(otherOsMac.querySelector("summary")?.textContent?.trim()).toBe("Other OS");
    const topMacButtons = Array.from(activePanel().querySelectorAll(":scope > button")).map((b) => b.textContent?.trim());
    expect(topMacButtons).toContain("Copy restore proxy command");
    expect(topMacButtons).not.toContain("Copy Windows restore command");
    expect(otherOsMac.textContent).toContain("Copy Windows restore command");

    // Windows primary OS
    const originalPlatformDesc = Object.getOwnPropertyDescriptor(navigator, "platform");
    const originalUADesc = Object.getOwnPropertyDescriptor(navigator, "userAgent");
    Object.defineProperty(navigator, "platform", { configurable: true, value: "Win32" });
    Object.defineProperty(navigator, "userAgent", { configurable: true, value: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)" });
    try {
      await act(async () => {
        root.render(<RecordingStudio key="win-restore" />);
      });
      await flushPromises();
      const otherOsWin = activePanel().querySelector("details.rec-other-os")!;
      const topWinButtons = Array.from(activePanel().querySelectorAll(":scope > button")).map((b) => b.textContent?.trim());
      expect(topWinButtons).toContain("Copy Windows restore command");
      expect(topWinButtons).not.toContain("Copy restore proxy command");
      expect(otherOsWin.textContent).toContain("Copy restore proxy command");
    } finally {
      if (originalPlatformDesc) Object.defineProperty(navigator, "platform", originalPlatformDesc);
      else delete (navigator as unknown as Record<string, unknown>).platform;
      if (originalUADesc) Object.defineProperty(navigator, "userAgent", originalUADesc);
      else delete (navigator as unknown as Record<string, unknown>).userAgent;
    }
  });

  it("shows 'Showing latest 20 of N requests' notice in live feed only when count exceeds 20", async () => {
    const startedAt = "2026-05-12T20:00:00Z";
    const tailRequests = Array.from({ length: 20 }, (_, i) => ({
      ...recordedSelectionRequest(`req-${i + 16}`),
      seq: i + 16,
    }));
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: { id: "rec-cap", name: "Cap Feed", status: "recording", request_count: 35, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-cap",
      name: "Cap Feed",
      status: "recording",
      request_count: 35,
      started_at: startedAt,
      requests: tailRequests,
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    expect(container.querySelector(".rec-live-feed .rec-feed-cap-note")?.textContent).toBe(
      "Showing latest 20 of 35 requests",
    );

    // 5 requests -> no cap notice
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: { id: "rec-small", name: "Small Feed", status: "recording", request_count: 5, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-small",
      name: "Small Feed",
      status: "recording",
      request_count: 5,
      started_at: startedAt,
      requests: tailRequests.slice(0, 5),
      filters: { exclude_static: true },
    });
    await act(async () => {
      root.render(<RecordingStudio key="small-feed" />);
    });
    await flushPromises();

    expect(container.querySelector(".rec-live-feed .rec-feed-cap-note")).toBeNull();
  });

  it("auto-selects newly stopped proxy session unless another session is selected", async () => {
    const startedAt = "2026-05-12T20:00:00Z";
    const existing = {
      ...recordingSelectionFixture("Existing Capture"),
      id: "rec-existing",
      requests: [recordedSelectionRequest("OldStep")],
    };
    const live = {
      id: "rec-new",
      name: "Fresh Capture",
      status: "recording",
      request_count: 2,
      started_at: startedAt,
      filters: { exclude_static: true },
    };
    const fullStopped = {
      ...live,
      status: "stopped",
      stopped_at: "2026-05-12T20:01:00Z",
      requests: [
        recordedSelectionRequest("StepOne"),
        { ...recordedSelectionRequest("StepTwo"), seq: 2 },
      ],
    };

    // 1) No selection -> stopping auto-selects newly stopped session and fetches details when summary returned
    apiMock.listRecordings.mockResolvedValue({ sessions: [existing] });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: { id: live.id, name: live.name, status: "recording", request_count: 2, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording
      .mockResolvedValueOnce({ ...live, requests: [recordedSelectionRequest("StepOne")] })
      .mockResolvedValueOnce(fullStopped);
    apiMock.stopRecording.mockResolvedValueOnce({ ...live, status: "stopped" });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    apiMock.listRecordings.mockResolvedValue({ sessions: [fullStopped, existing] });

    const stopBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Stop recording",
    )!;
    await act(async () => {
      stopBtn.click();
    });
    await flushPromises();

    expect(apiMock.getRecording).toHaveBeenCalledWith("rec-new", { includeRequests: true });
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Fresh Capture");
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("StepTwo");

    // 2) Manual selection of another session is NOT overridden when stopping active recording
    apiMock.listRecordings.mockResolvedValue({ sessions: [existing] });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: { id: "rec-second", name: "Second Capture", status: "recording", request_count: 1, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-second",
      name: "Second Capture",
      status: "recording",
      request_count: 1,
      started_at: startedAt,
      requests: [recordedSelectionRequest("SecondStep")],
      filters: { exclude_static: true },
    });
    apiMock.stopRecording.mockResolvedValueOnce({
      id: "rec-second",
      name: "Second Capture",
      status: "stopped",
      request_count: 1,
      started_at: startedAt,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("SecondStep")],
    });

    await act(async () => {
      root.render(<RecordingStudio key="keep-manual-selection" />);
    });
    await flushPromises();

    await clickRecordingControl("Select recording session Existing Capture");
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Existing Capture");

    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    const stopSecond = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Stop recording",
    )!;
    await act(async () => {
      stopSecond.click();
    });
    await flushPromises();

    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Existing Capture");
    expect(container.querySelector(".rec-detail-section")?.textContent).not.toContain("Request detail: Second Capture");

    // 3) Stopping when selectedSession.id === activeSession.id refreshes/selects stopped session without toggling selection off
    const samePrior = {
      id: "rec-same",
      name: "Same Capture",
      status: "stopped",
      request_count: 1,
      started_at: startedAt,
      requests: [recordedSelectionRequest("PriorStep")],
      filters: { exclude_static: true },
    };
    const sameStoppedSummary = {
      id: "rec-same",
      name: "Same Capture",
      status: "stopped",
      request_count: 2,
      started_at: startedAt,
      stopped_at: "2026-05-12T20:02:00Z",
      filters: { exclude_static: true },
    };
    const sameStoppedFull = {
      ...sameStoppedSummary,
      requests: [
        recordedSelectionRequest("PriorStep"),
        { ...recordedSelectionRequest("StoppedLatestStep"), seq: 2 },
      ],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [samePrior] });
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: { id: "rec-same", name: "Same Capture", status: "recording", request_count: 2, started_at: startedAt },
      browser: { availability: { available: true }, active: null },
    });
    apiMock.getRecording
      .mockResolvedValueOnce({ ...sameStoppedSummary, status: "recording", requests: [recordedSelectionRequest("PriorStep")] })
      .mockResolvedValueOnce(sameStoppedFull);
    apiMock.stopRecording.mockResolvedValueOnce(sameStoppedSummary);

    await act(async () => {
      root.render(<RecordingStudio key="reselect-same-id" />);
    });
    await flushPromises();

    await clickRecordingControl("Select recording session Same Capture");
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Same Capture");

    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: ":8081",
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    apiMock.listRecordings.mockResolvedValue({ sessions: [sameStoppedFull] });

    const stopSame = Array.from(container.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Stop recording",
    )!;
    await act(async () => {
      stopSame.click();
    });
    await flushPromises();

    expect(apiMock.getRecording).toHaveBeenCalledWith("rec-same", { includeRequests: true });
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Same Capture");
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("StoppedLatestStep");
  });

  it("disables Convert to script for 0-request proxy sessions and renders deduplicated session warnings", async () => {
    const emptySession = {
      id: "rec-empty",
      name: "Empty Capture",
      status: "stopped",
      started_at: "2026-05-12T20:05:00Z",
      request_count: 0,
      requests: [],
      warnings: [
        "Request cap reached",
        "Request cap reached",
        'Transaction "Login" closed automatically',
        "Third warning",
        "Fourth warning",
      ],
      filters: { exclude_static: true },
    };
    const populatedSession = {
      ...recordingSelectionFixture("Populated Capture"),
      id: "rec-populated",
      started_at: "2026-05-12T20:00:00Z",
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [emptySession, populatedSession] });
    apiMock.getRecording.mockResolvedValue(emptySession);

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const cards = Array.from(container.querySelectorAll(".rec-session-card"));
    const emptyCard = cards.find((c) => c.textContent?.includes("Empty Capture"))!;
    const populatedCard = cards.find((c) => c.textContent?.includes("Populated Capture"))!;

    const emptyConvert = Array.from(emptyCard.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    ) as HTMLButtonElement;
    const populatedConvert = Array.from(populatedCard.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    ) as HTMLButtonElement;
    expect(emptyConvert.disabled).toBe(true);
    expect(populatedConvert.disabled).toBe(false);

    // Card shows deduplicated concise warnings (3 + "+1 more warning")
    const cardWarnings = Array.from(emptyCard.querySelectorAll(".rec-session-warnings li")).map((li) => li.textContent);
    expect(cardWarnings).toEqual([
      "Request cap reached",
      'Transaction "Login" closed automatically',
      "Third warning",
      "+1 more warning",
    ]);

    // Selecting session shows full deduplicated warnings in detail panel
    await clickRecordingControl("Select recording session Empty Capture");
    const detailWarnings = Array.from(
      container.querySelectorAll('.rec-detail-section [aria-label="Selected session warnings"] li'),
    ).map((li) => li.textContent);
    expect(detailWarnings).toEqual([
      "Request cap reached",
      'Transaction "Login" closed automatically',
      "Third warning",
      "Fourth warning",
    ]);
  });

  it("keeps 3-way Recording method toggle with Phone or tablet even when proxy recording is unavailable", async () => {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "",
      ca_cert_path: "",
      proxy: { available: false, reason: "loopback_only" },
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    const modeButtons = Array.from(
      container.querySelectorAll<HTMLButtonElement>('[aria-label="Recording method"] button'),
    ).map((b) => b.textContent?.trim());
    expect(modeButtons).toEqual(["Browser actions", "Phone or tablet"]);
    expect(container.querySelector('[data-testid="recording-proxy-unavailable"]')).not.toBeNull();
  });

  it("derives Setup/Capture/Review stages without stealing focus on initial mount, announces transitions, and hides profiles & Recent recordings only during Capture", async () => {
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-hist",
          name: "Existing proxy run",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          request_count: 1,
          filters: { exclude_static: true },
        },
      ],
    });
    const externalFocus = document.createElement("button");
    externalFocus.textContent = "External";
    document.body.appendChild(externalFocus);
    externalFocus.focus();

    try {
      await act(async () => {
        root.render(<RecordingStudio activeProject={{ id: "proj-1", name: "Web" } as any} />);
      });
      await flushPromises();

      // Initial mount stays in Setup without stealing focus or emitting stage announcement.
      const heading = () => container.querySelector<HTMLHeadingElement>(".rec-stage-heading")!;
      expect(heading().textContent).toBe("Set up browser recording");
      expect(document.activeElement).toBe(externalFocus);
      expect(container.querySelector('[data-testid="recording-stage-announcement"]')?.textContent).toBe("");
      expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(false);
      expect(container.querySelector<HTMLElement>('[data-testid="recent-recordings"]')!.hidden).toBe(false);

      // Start browser recording -> Capture stage: hides profiles & Recent recordings, focuses heading & announces.
      apiMock.startBrowserRecording.mockResolvedValueOnce({
        session: {
          id: "brec-live",
          name: "Flow",
          status: "recording",
          start_url: "https://shop.example.com",
          started_at: "2026-05-12T20:05:00Z",
        },
      });
      apiMock.getBrowserRecording.mockResolvedValue({
        session: {
          id: "brec-live",
          name: "Flow",
          status: "recording",
          start_url: "https://shop.example.com",
          started_at: "2026-05-12T20:05:00Z",
          steps: [],
        },
      });
      await act(async () => {
        setInput(container.querySelector<HTMLInputElement>("#rec-browser-start-url")!, "shop.example.com");
      });
      const startBtn = Array.from(container.querySelectorAll("button")).find(
        (b) => b.getAttribute("aria-label") === "Start browser recording",
      )!;
      await act(async () => {
        startBtn.click();
      });
      await flushPromises();

      expect(heading().textContent).toBe("Live browser capture");
      expect(document.activeElement).toBe(heading());
      expect(container.querySelector('[data-testid="recording-stage-announcement"]')?.textContent).toBe("Live browser capture.");
      expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(true);
      expect(container.querySelector<HTMLElement>('[data-testid="recent-recordings"]')!.hidden).toBe(true);

      // Stop capture -> Review stage: restores visibility of profiles & Recent recordings, focuses heading & announces.
      apiMock.stopBrowserRecording.mockResolvedValueOnce({
        session: {
          id: "brec-live",
          name: "Flow",
          status: "stopped",
          start_url: "https://shop.example.com",
          started_at: "2026-05-12T20:05:00Z",
          steps: [],
        },
      });
      const stopBtn = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === "Stop recording")!;
      await act(async () => {
        stopBtn.click();
      });
      await flushPromises();

      expect(heading().textContent).toBe("Review recorded script");
      expect(document.activeElement).toBe(heading());
      expect(container.querySelector('[data-testid="recording-stage-announcement"]')?.textContent).toBe("Review recorded script.");
      expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(false);
      expect(container.querySelector<HTMLElement>('[data-testid="recent-recordings"]')!.hidden).toBe(false);
    } finally {
      externalFocus.remove();
    }
  });

  it("threads Browser pre-start Initial section and Include hosts only when set/non-default", async () => {
    apiMock.startBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-pre",
        name: "Pre opts",
        status: "recording",
        start_url: "https://shop.example.com",
        started_at: "2026-05-12T20:05:00Z",
      },
    });
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-pre",
        name: "Pre opts",
        status: "recording",
        start_url: "https://shop.example.com",
        started_at: "2026-05-12T20:05:00Z",
        steps: [],
      },
    });
    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await flushPromises();

    await act(async () => {
      setInput(container.querySelector<HTMLInputElement>("#rec-browser-start-url")!, "shop.example.com");
    });
    const sectionSelect = container.querySelector<HTMLSelectElement>("#rec-browser-initial-section")!;
    expect(sectionSelect.value).toBe("actions");
    await act(async () => {
      sectionSelect.value = "init";
      sectionSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    const advBtn = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === "Advanced options")!;
    await act(async () => {
      advBtn.click();
    });
    await act(async () => {
      setInput(container.querySelector<HTMLInputElement>("#rec-browser-include-hosts")!, "api.example.com, cdn.example.com");
    });

    const startBtn = Array.from(container.querySelectorAll("button")).find(
      (b) => b.getAttribute("aria-label") === "Start browser recording",
    )!;
    await act(async () => {
      startBtn.click();
    });
    await flushPromises();

    expect(apiMock.startBrowserRecording).toHaveBeenCalledWith(
      expect.objectContaining({
        section: "init",
        include_hosts: ["api.example.com", "cdn.example.com"],
      }),
    );
  });

  it("restores browser and proxy sessionId from route props, clears stale session on 404/method switch, and supports Discard recording in Proxy review", async () => {
    const onSessionChange = vi.fn();
    const onMethodChange = vi.fn();
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-route-1",
          name: "Route Proxy",
          status: "stopped",
          started_at: "2026-05-12T20:00:00Z",
          request_count: 1,
          filters: { exclude_static: true },
        },
      ],
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-route-1",
      name: "Route Proxy",
      status: "stopped",
      started_at: "2026-05-12T20:00:00Z",
      requests: [],
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          method="proxy"
          onMethodChange={onMethodChange}
          sessionId="rec-route-1"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();

    expect(apiMock.getRecording).toHaveBeenCalledWith("rec-route-1", { includeRequests: true });
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");

    // Confirmed Discard recording closes proxy review, returns to Setup, and clears sessionId
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    const discardBtn = Array.from(container.querySelectorAll("button")).find((b) => b.textContent?.trim() === "Discard recording")!;
    await act(async () => {
      discardBtn.click();
    });
    await flushPromises();
    expect(confirmSpy).toHaveBeenCalled();
    expect(onSessionChange).toHaveBeenLastCalledWith(null);
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Set up HTTP proxy recording");
    confirmSpy.mockRestore();

    // Missing browser deep-link 404 clears session and shows error feedback
    apiMock.getBrowserRecording.mockRejectedValueOnce(new Error("Browser recording session not found"));
    await act(async () => {
      root.render(
        <RecordingStudio
          method="browser"
          onMethodChange={onMethodChange}
          sessionId="brec-missing"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();
    expect(onSessionChange).toHaveBeenLastCalledWith(null);
    expect(container.textContent).toContain("Browser recording session not found");
  });

  it("ignores slow proxy getRecording rejection after switching to browser method and opening a browser session", async () => {
    const onSessionChange = vi.fn();
    const onMethodChange = vi.fn();
    let rejectSlowProxy!: (error: Error) => void;
    apiMock.listRecordings.mockResolvedValue({ sessions: [], count: 0 });
    apiMock.getRecording.mockImplementationOnce(
      () => new Promise((_, reject) => { rejectSlowProxy = reject; }),
    );
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-1",
        name: "Browser 1",
        status: "stopped",
        start_url: "https://shop.example.com",
        started_at: "2026-05-12T20:05:00Z",
        steps: [],
      },
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          method="proxy"
          onMethodChange={onMethodChange}
          sessionId="rec-missing"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();

    // Switch to Browser actions and open brec-1 before the slow proxy restore fails
    await act(async () => {
      root.render(
        <RecordingStudio
          method="browser"
          onMethodChange={onMethodChange}
          sessionId="brec-1"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();
    onSessionChange.mockClear();

    await act(async () => {
      rejectSlowProxy(new Error("Recording session not found"));
    });
    await flushPromises();

    expect(onSessionChange).not.toHaveBeenCalledWith(null);
    expect(container.textContent).not.toContain("Recording session not found");
    expect(container.querySelector('[data-testid="browser-recorder-panel"]')).not.toBeNull();
  });

  it("restores a deep-linked proxy session when proxy recording is unavailable without falling back to browser or orphaning Request detail", async () => {
    const onSessionChange = vi.fn();
    const onMethodChange = vi.fn();
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: false, running: false, reason_code: "production_disabled", reason: "disabled in production mode" },
      local_client: false,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    apiMock.listRecordings.mockResolvedValue({
      sessions: [
        {
          id: "rec-unavail-1",
          name: "Historical Proxy",
          status: "stopped",
          started_at: "2026-10-01T10:00:00Z",
          request_count: 1,
          filters: { exclude_static: true },
        },
      ],
      count: 1,
    });
    apiMock.getRecording.mockResolvedValue({
      id: "rec-unavail-1",
      name: "Historical Proxy",
      status: "stopped",
      started_at: "2026-10-01T10:00:00Z",
      requests: [recordedSelectionRequest("req-1")],
      filters: { exclude_static: true },
    });

    await act(async () => {
      root.render(
        <RecordingStudio
          method="proxy"
          onMethodChange={onMethodChange}
          sessionId="rec-unavail-1"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();

    expect(onMethodChange).not.toHaveBeenCalledWith("browser", { byUser: false });
    expect(onSessionChange).not.toHaveBeenCalledWith(null);
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");
    expect(Array.from(container.querySelectorAll("button")).some((b) => b.textContent?.trim() === "Discard recording")).toBe(true);
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: Historical Proxy");
  });

  it("switches to proxy review stage when selecting a proxy recording from Recent recordings while in browser mode", async () => {
    const onSessionChange = vi.fn();
    const proxySummary = recordingSelectionFixture("FromRecent");
    apiMock.listRecordings.mockResolvedValue({ sessions: [proxySummary], count: 1 });
    apiMock.getRecording.mockResolvedValue({
      ...proxySummary,
      requests: [recordedSelectionRequest("FromRecent")],
    });

    await act(async () => {
      root.render(<RecordingStudio onSessionChange={onSessionChange} />);
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Set up browser recording");

    const selectBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Select recording session FromRecent"]')!;
    await act(async () => {
      selectBtn.click();
    });
    await flushPromises();

    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");
    expect(onSessionChange).toHaveBeenLastCalledWith("FromRecent");
    expect(Array.from(container.querySelectorAll("button")).some((b) => b.textContent?.trim() === "Discard recording")).toBe(true);
    expect(container.querySelector(".rec-detail-section")?.textContent).toContain("Request detail: FromRecent");
  });

  it("hides proxy review panels off Proxy/during capture and enters Proxy review when re-clicking, converting, or opening Salesforce HTTP from Recent recordings even when proxy capture is unavailable (Round 2 #1)", async () => {
    vi.useFakeTimers();
    const onMethodChange = vi.fn();
    let resolveConvert!: (value: unknown) => void;
    let resolveSalesforce!: (value: unknown) => void;
    try {
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: false, running: false, reason_code: "production_disabled", reason: "disabled" },
      local_client: false,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    const proxyA = recordingSelectionFixture("rec-proxy-a");
    const proxySf = {
      ...recordingSelectionFixture("rec-proxy-sf"),
      name: "SF Capture",
      requests: [
        {
          ...recordedSelectionRequest("req-sf"),
          url: "https://acme.my.salesforce.com/aura",
          host: "acme.my.salesforce.com",
          path: "/aura",
        },
      ],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [proxyA, proxySf], count: 2 });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-proxy-a"
        ? { ...proxyA, requests: [recordedSelectionRequest("req-a")] }
        : proxySf,
    );
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "Proxy A Script",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "GET", type: "request", method: "GET", target: "/a" }],
        },
        warnings: [],
        correlations: [],
      })
      .mockImplementationOnce(
        () => new Promise((resolve) => { resolveConvert = resolve; }),
      );
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSalesforce = resolve; }),
    );

    function Harness({ externalMethod }: { externalMethod?: "browser" | "proxy" | "device" }) {
      const [method, setMethod] = useState<"browser" | "proxy" | "device">(externalMethod ?? "browser");
      useEffect(() => {
        if (externalMethod) setMethod(externalMethod);
      }, [externalMethod]);
      return (
        <RecordingStudio
          method={method}
          onMethodChange={(next, choice) => {
            onMethodChange(next, choice);
            setMethod(next);
          }}
        />
      );
    }

    await act(async () => {
      root.render(<Harness externalMethod="browser" />);
    });
    await flushPromises();

    // 1) Selecting proxy row switches to Proxy review, shows .rec-detail-section; converting shows .rec-convert-result
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Select recording session rec-proxy-a"]')!.click();
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(false);
    expect(container.querySelector(".rec-detail-section")).not.toBeNull();

    const convertBtns = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button")).filter(
        (b) => b.textContent?.trim() === "Convert to script",
      );
    await act(async () => {
      convertBtns()[0]!.click();
    });
    await flushPromises();
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(false);
    expect(container.querySelector(".rec-convert-result")).not.toBeNull();

    // 2) Switching to Browser pill hides proxy review workspace instead of leaking across methods
    const browserPill = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Recording method"] button')).find(
        (b) => b.textContent?.trim() === "Browser actions",
      )!;
    await act(async () => {
      browserPill().click();
    });
    await flushPromises();
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(true);

    // 3) Re-clicking already-selected rec-proxy-a from Browser returns directly to Proxy review without toggling it off
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Select recording session rec-proxy-a"]')!.click();
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(false);

    // 4) Clicking Convert to script from Browser while proxy.available === false switches to Proxy and does NOT bounce back to Browser while pending
    await act(async () => {
      browserPill().click();
    });
    await flushPromises();
    onMethodChange.mockClear();

    const sfRowConvertBtn = convertBtns().find((b) =>
      b.closest(".rec-session-card")?.textContent?.includes("SF Capture"),
    )!;
    await act(async () => {
      sfRowConvertBtn.click();
    });
    await flushPromises();
    expect(onMethodChange).toHaveBeenCalledWith("proxy", { byUser: false });
    expect(onMethodChange).not.toHaveBeenCalledWith("browser", { byUser: false });
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");

    await act(async () => {
      resolveConvert({
        script: {
          name: "Converted From Recent",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "GET", type: "request", method: "GET", target: "/sf" }],
        },
        warnings: [],
        correlations: [],
      });
    });
    await flushPromises();
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(false);

    // 5) Clicking Review Salesforce HTTP from Browser while proxy.available === false also enters Proxy review cleanly
    await act(async () => {
      browserPill().click();
    });
    await flushPromises();
    onMethodChange.mockClear();
    const sfReviewBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Review Salesforce HTTP",
    )!;
    await act(async () => {
      sfReviewBtn.click();
    });
    await flushPromises();
    expect(onMethodChange).toHaveBeenCalledWith("proxy", { byUser: false });
    expect(onMethodChange).not.toHaveBeenCalledWith("browser", { byUser: false });

    await act(async () => {
      resolveSalesforce({
        script: {
          name: "SF HTTP Draft",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "POST /aura", type: "request", method: "POST", target: "/aura" }],
        },
        warnings: [],
      });
    });
    await flushPromises();
    const sfResultCard = container.querySelector<HTMLElement>(".rec-salesforce-panel")!;
    expect(sfResultCard.textContent).toContain("Salesforce HTTP draft");
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(false);

    // 6) Active proxy capture hides proxy review panels too (stage === "capture")
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true },
      local_client: true,
      active: {
        id: "rec-live-proxy",
        name: "Live Capture",
        status: "recording",
        started_at: "2026-05-12T20:05:00Z",
        request_count: 0,
        filters: { exclude_static: true },
      },
      browser: { availability: { available: true }, active: null },
    });
    await act(async () => {
      root.render(<Harness externalMethod="proxy" />);
      await vi.advanceTimersByTimeAsync(2000);
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live proxy capture");
    expect(container.querySelector<HTMLElement>(".rec-proxy-review")!.hidden).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("clears departing proxy/browser session and unsaved work on simultaneous method + sessionless route change while preserving in-studio tab switches (Round 2 #2)", async () => {
    let guardRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardWatcher() {
      guardRunner = useNavigationGuardRunner();
      return null;
    }
    const proxySession = recordingSelectionFixture("rec-nav-1");
    apiMock.listRecordings.mockResolvedValue({ sessions: [proxySession], count: 1 });
    apiMock.getRecording.mockResolvedValue({
      ...proxySession,
      requests: [recordedSelectionRequest("req-1")],
    });
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Unsaved Proxy Draft",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "GET", type: "request", method: "GET", target: "/1" }],
      },
      warnings: [],
      correlations: [],
    });

    const renderStudio = async (method: "browser" | "proxy" | "device", sessionId: string | null) => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <GuardWatcher />
            <RecordingStudio method={method} sessionId={sessionId} onSessionChange={vi.fn()} />
          </NavigationGuardProvider>,
        );
      });
      await flushPromises();
    };

    // Open rec-nav-1 in proxy, convert, and ensure unsaved work guard becomes dirty
    await renderStudio("proxy", "rec-nav-1");
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Convert to script")!
        .click();
    });
    await flushPromises();
    await flushPromises();
    expect(apiMock.previewRecordingConversion).toHaveBeenCalledTimes(1);
    expect(container.querySelector(".rec-convert-result")).not.toBeNull();
    expect(guardRunner!.hasDirtyGuard()).toBe(true);

    // Simultaneous Back / deep-link change to sessionless browser route (method=browser, sessionId=null in same render)
    await renderStudio("browser", null);
    expect(guardRunner!.hasDirtyGuard()).toBe(false);

    // Switching back to sessionless proxy route later must NOT resurrect rec-nav-1 or its converted result
    await renderStudio("proxy", null);
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Set up HTTP proxy recording");
    expect(container.querySelector(".rec-detail-section")).toBeNull();
    expect(container.querySelector(".rec-convert-result")).toBeNull();

    // Reverse: open browser session brec-nav-1, then simultaneously move to sessionless proxy route -> browser session clears
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-nav-1",
        name: "Browser Session",
        status: "stopped",
        start_url: "https://shop.example.com",
        step_count: 1,
        steps: [],
      },
    });
    await renderStudio("browser", "brec-nav-1");
    expect(container.querySelector('[data-testid="browser-recorder-panel"]')).not.toBeNull();

    await renderStudio("proxy", null);
    await renderStudio("browser", null);
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Set up browser recording");
    expect(container.querySelector('[data-testid="browser-recorder-panel"]')).toBeNull();
  });

  it("resets deviceCaptureStage to setup when the Recording Agent disconnects so Phone or tablet setup, profiles, and Recent recordings become visible again (Round 2 #3)", async () => {
    const project = { id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" };
    apiMock.browserRecorderBridge = {
      origin: "http://127.0.0.1:27777",
      token: "tok",
      session_id: "s-device-reset",
    };
    apiMock.browserRecorderRequestScope = "bridge:http://127.0.0.1:27777:s-device-reset";

    await act(async () => {
      root.render(<RecordingStudio activeProject={project} method="device" />);
    });
    await flushPromises();

    await act(async () => {
      deviceCaptureMockState.setStage?.("capture");
    });
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live device capture");
    expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(true);
    expect(container.querySelector<HTMLElement>(".rec-sessions-section")!.hidden).toBe(true);

    // Agent disconnects while capture/review stage was active -> resets deviceCaptureStage back to setup
    apiMock.browserRecorderBridge = null;
    apiMock.browserRecorderRequestScope = "api:http://127.0.0.1:3000";
    await act(async () => {
      root.render(<RecordingStudio activeProject={project} method="device" />);
    });
    await flushPromises();

    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Set up device capture");
    expect(container.querySelector('[data-testid="device-capture-setup"]')).not.toBeNull();
    expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(false);
    expect(container.querySelector<HTMLElement>(".rec-sessions-section")!.hidden).toBe(false);
  });

  it("disables Proxy Discard recording across full operationBusy including parameterization apply (Round 2 #6)", async () => {
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    let resolveApply!: (value: unknown) => void;
    const proxySession = recordingSelectionFixture("rec-busy-1");
    apiMock.listRecordings.mockResolvedValue({ sessions: [proxySession], count: 1 });
    apiMock.getRecording.mockResolvedValue({
      ...proxySession,
      requests: [recordedSelectionRequest("req-1")],
    });
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Busy Script",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Get Order", type: "request", method: "GET", target: "/orders?id=42" }],
      },
      warnings: [],
      correlations: [],
      parameterization: {
        suggestions: [
          {
            id: "pz_busy",
            kind: "data_param",
            var_name: "id",
            replacement: "{{var.id}}",
            confidence: 0.9,
            rule_id: "data_param.query",
            rationale: "query",
            auto_apply: true,
            high_risk: false,
          },
        ],
        summary: {
          total: 1,
          auto_applied_count: 1,
          manual_review_count: 0,
          high_risk_count: 0,
          pre_applied_count: 0,
        },
      },
    });
    apiMock.applyImportParameterization.mockImplementationOnce(
      () => new Promise((resolve) => { resolveApply = resolve; }),
    );

    try {
      await act(async () => {
        root.render(<RecordingStudio method="proxy" sessionId="rec-busy-1" />);
      });
      await flushPromises();
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
          .find((b) => b.textContent?.trim() === "Convert to script")!
          .click();
      });
      await flushPromises();

      const discardBtn = () =>
        Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
          (b) => b.textContent?.trim() === "Discard recording",
        )!;
      expect(discardBtn().disabled).toBe(false);

      await openProxyTab(container, "Data & parameters");
      await act(async () => {
        container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-data-panel .paramize-review-header button")!.click();
      });
      expect(discardBtn().disabled).toBe(true);
      await act(async () => {
        discardBtn().click();
      });
      expect(confirmSpy).not.toHaveBeenCalled();

      await act(async () => {
        resolveApply({
          script: {
            name: "Busy Script",
            version: "1.0.0",
            protocol: "http",
            actions: [{ name: "Get Order", type: "request", method: "GET", target: "/orders?id={{var.id}}" }],
          },
          diffs: [{ kind: "value_replaced", path: "/actions/0/target", suggestion_id: "pz_busy" }],
          applied_count: 1,
        });
      });
      await flushPromises();
      expect(discardBtn().disabled).toBe(false);
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("keeps RecordingStudio guard clean across hidden={true} re-renders after Open in Visual Editor and restores dirtiness when hidden returns false (Round 3 #1)", async () => {
    const onEdit = vi.fn();
    const leaveWorkspace = vi.fn();
    let guardRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardWatcher() {
      guardRunner = useNavigationGuardRunner();
      return null;
    }
    const proxySession = recordingSelectionFixture("rec-handoff-1");
    apiMock.listRecordings.mockResolvedValue({ sessions: [proxySession], count: 1 });
    apiMock.getRecording.mockResolvedValue({
      ...proxySession,
      requests: [recordedSelectionRequest("req-1")],
    });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Handoff Script",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Get Item", type: "request", method: "GET", target: "/item" }],
      },
      warnings: [],
      correlations: [],
    });

    const renderStudio = async (hidden: boolean) => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <GuardWatcher />
            <RecordingStudio method="proxy" sessionId="rec-handoff-1" hidden={hidden} onEdit={onEdit} />
          </NavigationGuardProvider>,
        );
      });
      await flushPromises();
    };

    await renderStudio(false);
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Convert to script")!
        .click();
    });
    await flushPromises();
    expect(guardRunner!.hasDirtyGuard()).toBe(true);

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Open in Visual Editor")!
        .click();
    });
    await flushPromises();
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: "Handoff Script" }));

    // Re-rendering with hidden={true} (parked behind ScriptEditor) must keep guard clean across re-renders
    await renderStudio(true);
    expect(guardRunner!.hasDirtyGuard()).toBe(false);
    await act(async () => {
      guardRunner!.runGuarded(leaveWorkspace);
    });
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();
    expect(leaveWorkspace).toHaveBeenCalledTimes(1);

    // Returning to RecordingStudio (hidden={false}) restores dirty guard for the un-saved review draft
    await renderStudio(false);
    expect(guardRunner!.hasDirtyGuard()).toBe(true);
  });

  it("does not leave clearedStaleSessionRef stuck when sessionId clears while a live proxy activeSession is running (Round 5 #1)", async () => {
    const onSessionChange = vi.fn();
    const liveProxy = {
      id: "rec-live-1",
      name: "Live Capture",
      status: "recording",
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
    };
    const nextProxy = recordingSelectionFixture("rec-next-1");
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true },
      local_client: true,
      active: liveProxy,
      browser: { availability: { available: true }, active: null },
    });
    apiMock.listRecordings.mockResolvedValue({ sessions: [nextProxy], count: 1 });
    apiMock.stopRecording.mockResolvedValue({ ...liveProxy, status: "stopped" });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-live-1"
        ? { ...liveProxy, status: "stopped", requests: [recordedSelectionRequest("req-live")] }
        : { ...nextProxy, requests: [recordedSelectionRequest("req-next")] },
    );

    await act(async () => {
      root.render(
        <RecordingStudio
          method="proxy"
          sessionId="rec-live-1"
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live proxy capture");

    // sessionId clears to null externally while activeSession rec-live-1 is still capturing
    await act(async () => {
      root.render(
        <RecordingStudio
          method="proxy"
          sessionId={null}
          onSessionChange={onSessionChange}
        />,
      );
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live proxy capture");

    // Stop live session -> update status mock so refresh sees no active session, then select rec-next-1
    apiMock.getRecorderStatus.mockResolvedValue({
      proxy_addr: "127.0.0.1:8081",
      proxy: { available: true, running: true },
      local_client: true,
      active: null,
      browser: { availability: { available: true }, active: null },
    });
    onSessionChange.mockClear();
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Stop recording")!
        .click();
    });
    await flushPromises();
    expect(apiMock.stopRecording).toHaveBeenCalledWith("rec-live-1");
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review proxy recording");

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>('button[aria-label="Select recording session rec-next-1"]')!
        .click();
    });
    await flushPromises();
    expect(onSessionChange).toHaveBeenLastCalledWith("rec-next-1");
  });

  it("keeps a restored live browser session mounted across transient polling loadError after initial load (Round 6 #1)", async () => {
    vi.useFakeTimers();
    const onSessionChange = vi.fn();
    const liveBrowser = {
      id: "brec-live",
      name: "Live Browser",
      status: "recording" as const,
      start_url: "https://shop.example.com",
      step_count: 1,
      steps: [],
    };
    apiMock.getBrowserRecording
      .mockResolvedValueOnce({ session: liveBrowser })
      .mockRejectedValueOnce(new Error("transient poll timeout"));

    try {
      await act(async () => {
        root.render(
          <RecordingStudio
            method="browser"
            sessionId="brec-live"
            onSessionChange={onSessionChange}
          />,
        );
      });
      await flushPromises();

      expect(container.querySelector('[data-testid="browser-recorder-panel"]')).not.toBeNull();
      expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live browser capture");
      onSessionChange.mockClear();

      // Next 1500ms live poll fails -> transient loadError must NOT tear down the running capture!
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1600);
      });
      await flushPromises();

      expect(apiMock.getBrowserRecording).toHaveBeenCalledTimes(2);
      expect(container.querySelector('[data-testid="browser-recorder-panel"]')).not.toBeNull();
      expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Live browser capture");
      expect(container.textContent).toContain("transient poll timeout");
      expect(onSessionChange).not.toHaveBeenCalledWith(null);
    } finally {
      vi.useRealTimers();
    }
  });

  it("wires Proxy Review workspace: default requests tab, one-shot transitions, HTTPVersionModeField staleness, correlation badges, AuraOutcomeReview, blocking jump, and exact header CTAs", async () => {
    const sfSession = {
      id: "rec-s5-proxy",
      name: "SF Checkout",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 2,
      filters: { exclude_static: true },
      requests: [
        recordedSelectionRequest("One"),
        { ...recordedSelectionRequest("Two"), seq: 2, path: "/aura", url: "https://acme.my.salesforce.com/aura" },
      ],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfSession] });
    apiMock.getRecording.mockResolvedValue(sfSession);
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "SF Checkout Preview",
          protocol: "http",
          actions: [{ name: "01 - GET /One", type: "request", method: "GET", target: "/One" }],
        },
        correlations: [
          {
            name: "csrf",
            source: "response",
            expression: "$.csrf",
            extract_type: "jsonpath",
            found_in_seq: 1,
            used_in_seqs: [2],
            sample_value: "tok",
            pre_applied: true,
          },
          {
            name: "order_id",
            source: "response",
            expression: "$.id",
            extract_type: "jsonpath",
            found_in_seq: 1,
            used_in_seqs: [2],
            sample_value: "42",
            review_action: "manual_review_required",
          },
        ],
        warnings: [],
        secret_binding_requirements: [{
          id: "proxy-sec-s5",
          kind: "bearer_token",
          path: "/actions/0/headers/Authorization",
          label: "Bearer token",
          suggested_name: "SF_TOKEN",
          required: true,
        }],
      })
      .mockResolvedValueOnce({
        script: {
          name: "SF Checkout Preview",
          protocol: "http",
          actions: [{ name: "01 - GET /One", type: "request", method: "GET", target: "/One" }],
        },
        correlations: [],
        warnings: [],
        secret_binding_requirements: [],
      });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await clickRecordingControl("Select recording session SF Checkout");
    await flushPromises();

    // Recent recordings cards carry session-disambiguated aria-labels while Proxy Review header carries exact labels.
    expect(container.querySelector('button[aria-label="Convert to script (SF Checkout)"]')).not.toBeNull();
    expect(container.querySelector('button[aria-label="Export HAR (SF Checkout)"]')).not.toBeNull();
    const reviewHeader = () => container.querySelector<HTMLElement>(".rec-proxy-review .rec-review-header")!;
    expect(reviewHeader().querySelectorAll(".btn-primary")).toHaveLength(1);
    expect(reviewHeader().querySelector(".btn-primary")!.textContent).toBe("Convert to script");

    const tabs = () => Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"));
    const tabByLabel = (label: string) => tabs().find((t) => t.textContent?.includes(label))!;
    expect(tabByLabel("Captured requests").getAttribute("aria-selected")).toBe("true");
    // Before conversion, Review tab uses neutral .rec-convert-empty (never green .rec-convert-result).
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    expect(container.querySelector(".rec-proxy-review .rec-convert-empty")).not.toBeNull();

    const convertHeaderBtn = Array.from(reviewHeader().querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertHeaderBtn.click());
    await flushPromises();

    expect(apiMock.previewRecordingConversion).toHaveBeenNthCalledWith(1, "rec-s5-proxy", "SF Checkout", false, {
      http_version_mode: "upgrade",
    });
    expect(tabByLabel("Review").getAttribute("aria-selected")).toBe("true");
    expect(reviewHeader().querySelectorAll(".btn-primary")).toHaveLength(1);
    expect(reviewHeader().querySelector(".btn-primary")!.textContent).toContain("Save");

    // Server correlation pre_applied vs manual_review_required badges render inside Data & parameters.
    await openProxyTab(container, "Data & parameters");
    const dataText = container.querySelector(".rec-proxy-review .rec-data-panel")?.textContent || "";
    expect(dataText).toContain("Auto-applied");
    expect(dataText).toContain("Manual review required");

    // Edit secret inside Credentials tab, switch back to Review, then verify blocking jump returns to Credentials and focuses tab.
    await openProxyTab(container, "Credentials");
    const secretInput = container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-credentials-panel input[type="text"]')!;
    await act(async () => setInput(secretInput, "BAD/NAME"));
    await openProxyTab(container, "Review");
    const jumpBtn = container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-blocking-jump")!;
    expect(jumpBtn).not.toBeNull();
    await act(async () => jumpBtn.click());
    expect(tabByLabel("Credentials").getAttribute("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(tabByLabel("Credentials"));

    // Changing HTTPVersionModeField marks conversion stale instead of wiping convertResult and switches CTA back to Convert to script.
    const httpSelect = container.querySelector<HTMLSelectElement>(".rec-proxy-review select[aria-labelledby]")!;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!;
      setter.call(httpSelect, "exact");
      httpSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(container.querySelector('[data-testid="proxy-conversion-stale"]')).not.toBeNull();
    expect(container.querySelector(".rec-convert-result")?.textContent).toContain("SF Checkout Preview");
    expect(reviewHeader().querySelector(".btn-primary")!.textContent).toBe("Convert to script");

    const staleRefreshBtn = container.querySelector<HTMLButtonElement>('[data-testid="proxy-conversion-stale"] button')!;
    await act(async () => staleRefreshBtn.click());
    await flushPromises();
    expect(apiMock.previewRecordingConversion).toHaveBeenNthCalledWith(2, "rec-s5-proxy", "SF Checkout Preview", false, {
      http_version_mode: "exact",
    });

    // Opening Salesforce HTTP draft renders AuraOutcomeReview when aura_outcomes exists and switches ONCE to Salesforce tab.
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "SF HTTP Draft",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }],
      },
      warnings: [],
      summary: {
        salesforce_review: {
          detected: true,
          har_match_coverage: { har_provided: true, imported_requests: 1, matched_requests: 1, coverage_pct: 100 },
          aura_outcomes: {
            version: "1",
            total_requests: 1,
            decoded_requests: 1,
            encoded_requests: 0,
            opaque_requests: 0,
            partial_requests: 0,
            outcomes: [],
          },
        },
      },
    });
    const reviewSfHeaderBtn = Array.from(reviewHeader().querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.trim() === "Review Salesforce HTTP")!;
    await act(async () => reviewSfHeaderBtn.click());
    await flushPromises();
    const sfTab = tabByLabel("Salesforce HTTP draft");
    expect(sfTab.getAttribute("aria-selected")).toBe("true");
    const sfPanel = document.getElementById(sfTab.getAttribute("aria-controls")!);
    expect(sfPanel).not.toBeNull();
    expect(sfPanel!.hidden).toBe(false);
    expect(sfPanel!.querySelector(".rec-salesforce-panel")?.textContent).toContain("Aura");
  });

  it("integrates the lazy RecordingRightRail with Help popovers, proxy Details inspection, and persisted collapse state without stealing focus", async () => {
    window.localStorage.removeItem("apexload.recording.rightRailCollapsed");
    window.localStorage.removeItem("apexload.recording.rightRailTab");
    const session = {
      id: "rec-rail-proxy",
      name: "Rail Proxy Session",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("Cart")],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [session] });
    apiMock.getRecording.mockResolvedValue(session);

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await act(async () => {
      await import("./RecordingRightRail");
    });
    await flushPromises();

    expect(container.querySelector(".recording-studio-layout.has-recording-right-rail")).not.toBeNull();
    expect(container.querySelector('[data-testid="recording-right-rail"]')).not.toBeNull();

    // Focusing a tagged control updates selectedHelpField in the rail without stealing DOM focus.
    const advButton = container.querySelector<HTMLButtonElement>('button[aria-controls="rec-browser-options"]')!;
    expect(advButton).not.toBeNull();
    await act(async () => {
      advButton.click();
    });

    const quicLabel = container.querySelector<HTMLLabelElement>('[data-help-topic="disable_quic"]')!;
    const quicInput = quicLabel.querySelector<HTMLInputElement>('input')!;
    expect(quicLabel).not.toBeNull();
    expect(container.querySelector('#rec-browser-options button[aria-label^="About "]')).toBeNull();
    await act(async () => {
      quicInput.focus();
      quicInput.dispatchEvent(new FocusEvent('focusin', { bubbles: true }));
    });
    await flushPromises();

    const fieldHelp = container.querySelector('[data-testid="recording-field-help"]');
    expect(fieldHelp).not.toBeNull();
    expect(fieldHelp!.textContent).toContain("Disable HTTP/3 (QUIC)");
    expect(document.activeElement).toBe(quicInput);

    // Selecting a proxy request updates the Details tab read-only without stealing focus.
    await clickRecordingControl("Select recording session Rail Proxy Session");
    await flushPromises();
    const requestBtn = container.querySelector<HTMLButtonElement>(".rec-request-select")!;
    expect(requestBtn).not.toBeNull();
    requestBtn.focus();
    await act(async () => {
      requestBtn.click();
    });
    await flushPromises();
    expect(document.activeElement).toBe(requestBtn);
    const detailsPanel = container.querySelector('[data-testid="recording-panel-details"]');
    expect(detailsPanel).not.toBeNull();
    expect(detailsPanel!.textContent).toContain("GET");
    expect(detailsPanel!.textContent).toContain("https://shop.example.com/Cart");

    // Collapsing via the right rail PanelToggle persists across remount.
    const toggleBtn = container.querySelector<HTMLButtonElement>('[data-testid="recording-right-rail"] .ux-panel-toggle');
    expect(toggleBtn).not.toBeNull();
    await act(async () => {
      toggleBtn!.click();
    });
    expect(window.localStorage.getItem("apexload.recording.rightRailCollapsed")).toBe("true");
    expect(container.querySelector('[data-testid="recording-right-rail"]')).toBeNull();

    await act(async () => {
      root.unmount();
      root = createRoot(container);
      root.render(<RecordingStudio />);
    });
    await act(async () => {
      await import("./RecordingRightRail");
    });
    await flushPromises();
    expect(container.querySelector('[data-testid="recording-right-rail"]')).toBeNull();
    expect(container.querySelector(".recording-studio-layout.right-rail-collapsed")).not.toBeNull();

    window.localStorage.removeItem("apexload.recording.rightRailCollapsed");
    window.localStorage.removeItem("apexload.recording.rightRailTab");
  });

  it("clears browser conversion options in RecordingRightRail Configured tab when dismissing a stopped browser recording", async () => {
    window.localStorage.removeItem("apexload.recording.rightRailCollapsed");
    window.localStorage.removeItem("apexload.recording.rightRailTab");
    const stoppedSession = {
      id: "brec-stopped-cfg",
      name: "Checkout Browser",
      status: "stopped" as const,
      start_url: "https://shop.example/login",
      capture_har: true,
      started_at: "2026-05-12T20:00:00Z",
      stopped_at: "2026-05-12T20:05:00Z",
      step_count: 1,
      navigation_count: 1,
      network_request_count: 3,
      websocket_count: 0,
      warning_count: 0,
      har_available: true,
      steps: [
        { seq: 1, timestamp: "2026-05-12T20:00:01Z", kind: "goto" as const, url: "https://shop.example/login", title: "Login" },
      ],
    };
    apiMock.listBrowserRecordings.mockResolvedValue({ sessions: [stoppedSession], count: 1 });
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession });

    await act(async () => {
      root.render(<RecordingStudio />);
    });
    await act(async () => {
      await import("./RecordingRightRail");
    });
    await flushPromises();

    const recoveryList = container.querySelector('[data-testid="recent-recordings"]')!;
    const openButton = Array.from(recoveryList.querySelectorAll("button"))
      .find((button) => button.textContent?.trim() === "Open")!;
    expect(openButton).toBeDefined();
    await act(async () => {
      openButton.click();
    });
    await flushPromises();

    const alsoCreateHTTP = Array.from(container.querySelectorAll<HTMLLabelElement>("label"))
      .find((label) => label.textContent?.includes("Also create a protocol-level HTTP script from the recorded HAR"))
      ?.querySelector<HTMLInputElement>('input[type="checkbox"]');
    expect(alsoCreateHTTP).toBeDefined();
    await act(async () => {
      alsoCreateHTTP!.click();
    });

    const levelSelect = container.querySelector<HTMLSelectElement>('select[aria-label="HTTP script level"]')!;
    expect(levelSelect).not.toBeNull();
    await act(async () => {
      levelSelect.value = "html";
      levelSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushPromises();

    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="recording-right-rail"] [role="tab"]'))
      .find((tab) => tab.textContent?.includes("Configured"))!;
    await act(async () => {
      configuredTab.click();
    });
    const configuredBefore = container.querySelector('[data-testid="recording-configured-panel"]')!;
    expect(configuredBefore.textContent).toContain("HTML-based (HTTP companion)");

    const dismissButton = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="browser-recorder-panel"] button'))
      .find((button) => button.textContent?.trim() === "Dismiss")!;
    expect(dismissButton).toBeDefined();
    await act(async () => {
      dismissButton.click();
    });
    await flushPromises();

    const configuredAfter = container.querySelector('[data-testid="recording-configured-panel"]')!;
    expect(configuredAfter.textContent).toContain("URL-based (default)");
    expect(configuredAfter.textContent).not.toContain("HTML-based (HTTP companion)");

    window.localStorage.removeItem("apexload.recording.rightRailCollapsed");
    window.localStorage.removeItem("apexload.recording.rightRailTab");
  });

  it("scopes Proxy Review strictly to selectedSession and preserves per-session Script name across session switches (A -> B -> A)", async () => {
    const sessionA = {
      id: "rec-scope-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      warnings: ["Session A warning"],
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-scope-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      request_count: 0,
      filters: { exclude_static: true },
      requests: [],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-scope-a" ? sessionA : sessionB,
    );
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Session A Script",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
      },
      correlations: [{ name: "sid_a", source: "response", expression: "$.a", extract_type: "jsonpath", found_in_seq: 1, used_in_seqs: [1], sample_value: "va", pre_applied: true }],
      warnings: ["Conversion A warning"],
      secret_binding_requirements: [{
        id: "sec-a",
        kind: "bearer_token",
        path: "/actions/0/headers/Authorization",
        label: "Token A",
        suggested_name: "TOKEN_A",
        required: true,
      }],
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();

    // 1. Convert Session A and customize Script name
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const nameInput = () => container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    await act(async () => setInput(nameInput(), "Custom Name A"));
    const headerPrimaryBtn = () => container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => headerPrimaryBtn().click());
    await flushPromises();

    expect(apiMock.previewRecordingConversion).toHaveBeenCalledWith("rec-scope-a", "Custom Name A", false, { http_version_mode: "upgrade" });
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Custom Name A");

    // 2. Switch to Session B (0 requests): no Session A draft, Review, Credentials, Data, or Save leaks into B; Convert targets B and is disabled because request_count === 0.
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();

    const tabs = () => Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"));
    const tabByLabel = (label: string) => tabs().find((t) => t.textContent?.includes(label))!;
    expect(tabByLabel("Captured requests").getAttribute("aria-selected")).toBe("true");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-row")?.textContent).toContain("Session B");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-row")?.textContent).toContain("0 requests");
    expect(nameInput().value).toBe("");
    expect(headerPrimaryBtn().textContent).toBe("Convert to script");
    expect(headerPrimaryBtn().disabled).toBe(true);
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    await openProxyTab(container, "Data & parameters");
    expect(container.querySelector(".rec-proxy-review .rec-data-panel")?.textContent).not.toContain("sid_a");
    await openProxyTab(container, "Credentials");
    expect(container.querySelector(".rec-proxy-review .rec-credentials-panel")?.textContent).not.toContain("Token A");
    await openProxyTab(container, "Diagnostics");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).not.toContain("Conversion A warning");

    // 3. Switch back to Session A: Session A's converted draft, Review tab, and Custom Name A are intact!
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    expect(tabByLabel("Review").getAttribute("aria-selected")).toBe("true");
    expect(nameInput().value).toBe("Custom Name A");
    expect(headerPrimaryBtn().textContent).toContain("Save");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Custom Name A");
  });

  it("clears per-session Script name and source metadata on Discard recording after pre-conversion edits and saved conversions", async () => {
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
    const session = {
      ...recordingSelectionFixture("rec-discard-name"),
      name: "Discard Capture",
      requests: [recordedSelectionRequest("Home")],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [session] });
    apiMock.getRecording.mockResolvedValue(session);
    apiMock.previewRecordingConversion.mockResolvedValue({
      script: {
        name: "Discard Capture",
        protocol: "http",
        actions: [{ name: "01 - GET /Home", type: "request", method: "GET", target: "/Home" }],
      },
      correlations: [],
      warnings: [],
    });
    apiMock.commitGenericImportBatch.mockResolvedValue({
      count: 1,
      scripts: [{ id: "saved-discard-1", name: "Saved Custom Name", protocol: "http", version: "1" }],
    });

    const onImported = vi.fn();
    await act(async () => root.render(<RecordingStudio onImported={onImported} />));
    await flushPromises();

    // 1) Pre-conversion rename -> Discard recording -> re-selecting session starts with empty Script name
    await clickRecordingControl("Select recording session Discard Capture");
    await flushPromises();
    const nameInput = () => container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    await act(async () => setInput(nameInput(), "Pre-conversion Custom"));
    const discardBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review button")).find(
        (b) => b.textContent?.trim() === "Discard recording",
      )!;
    await act(async () => discardBtn().click());
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review")).toBeNull();

    await clickRecordingControl("Select recording session Discard Capture");
    await flushPromises();
    expect(nameInput().value).toBe("");

    // 2) Saved conversion -> Discard recording -> re-selecting session clears saved name & draft cleanly
    await act(async () => setInput(nameInput(), "Saved Custom Name"));
    const headerPrimaryBtn = () => container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => headerPrimaryBtn().click());
    await flushPromises();
    await act(async () => headerPrimaryBtn().click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(onImported).toHaveBeenCalledTimes(1);

    await act(async () => discardBtn().click());
    await flushPromises();

    await clickRecordingControl("Select recording session Discard Capture");
    await flushPromises();
    expect(nameInput().value).toBe("");
    expect(headerPrimaryBtn().textContent).toBe("Convert to script");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("retargets unselected proxy review (selectedSession === null) from Card A convert to Card B Salesforce HTTP without mixing drafts", async () => {
    const sessionA = {
      id: "rec-nosel-a",
      name: "Card A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      warnings: ["Card A session warning"],
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-nosel-b",
      name: "Card B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      warnings: ["Card B session warning"],
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Card A Preview",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
      },
      correlations: [],
      warnings: ["Conversion A warning"],
    });
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Card B Salesforce",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
      },
      warnings: [],
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);

    // Click Convert directly on Card A without selecting a session -> proxyReviewSession resolves to Card A.
    const cardAConvertBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Convert to script (Card A)"]')!;
    await act(async () => cardAConvertBtn.click());
    await flushPromises();

    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");
    await openProxyTab(container, "Diagnostics");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).toContain("Card A session warning");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).toContain("Conversion A warning");

    // Now trigger Review Salesforce HTTP directly on Card B (while selectedSession is still null):
    // Workspace cleanly retargets to Card B, hides Card A's conversion, and opens Card B's Salesforce HTTP draft tab!
    const cardBSfBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-session-card button"))
      .filter((b) => b.closest(".rec-session-card")?.textContent?.includes("Card B"))
      .find((b) => b.textContent?.trim() === "Review Salesforce HTTP")!;
    await act(async () => cardBSfBtn.click());
    await flushPromises();

    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card B");
    const sfTab = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"));
    expect(sfTab).toBeDefined();
    expect(sfTab!.getAttribute("aria-selected")).toBe("true");
    const sfPanel = document.getElementById(sfTab!.getAttribute("aria-controls")!)!;
    expect(sfPanel.hidden).toBe(false);
    expect(sfPanel.textContent).toContain("Card B Salesforce");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    await openProxyTab(container, "Diagnostics");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).toContain("Card B session warning");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).not.toContain("Card A session warning");
    expect(container.querySelector(".rec-proxy-review .rec-diagnostics-panel")?.textContent).not.toContain("Conversion A warning");
  });

  it("renders Salesforce-style proxy correlations cleanly when used_in_seqs, extract_type, and sample_value are omitted or null", async () => {
    const sfSession = {
      id: "rec-sf-corr",
      name: "SF Correlation Session",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 2,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("Login"), { ...recordedSelectionRequest("Aura"), seq: 2 }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfSession] });
    apiMock.getRecording.mockResolvedValue({ session: sfSession });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "SF Correlation Script",
        protocol: "http",
        actions: [{ name: "01 - GET /Login", type: "request", method: "GET", target: "/Login" }],
      },
      correlations: [
        {
          name: "auraToken",
          expression: "aura.token",
          found_in_seq: 1,
          review_action: "manual_review_required",
        },
        {
          name: "viewState",
          source: "body",
          expression: "vs",
          extract_type: "regex",
          found_in_seq: 2,
          used_in_seqs: null,
          pre_applied: true,
        },
      ],
      warnings: [],
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);
    await clickRecordingControl("Select recording session SF Correlation Session");
    await flushPromises();

    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find(
      (b) => b.textContent?.trim() === "Convert to script",
    )!;
    await act(async () => convertBtn.click());
    await flushPromises();

    const dataTab = await openProxyTab(container, "Data & parameters");
    const dataPanel = document.getElementById(dataTab.getAttribute("aria-controls")!)!;
    expect(dataPanel.hidden).toBe(false);
    const listText = dataPanel.querySelector(".rec-corr-list")?.textContent || "";
    expect(listText).toContain("{{var.auraToken}}");
    expect(listText).toContain("Manual review required");
    expect(listText).toContain("Extracted from request #1");
    expect(listText).toContain("{{var.viewState}}");
    expect(listText).toContain("Auto-applied");
    expect(listText).toContain("regex / body");
    expect(listText).toContain("Extracted from request #2");
    expect(listText).not.toContain("Used in #");
    expect(listText).not.toContain("Sample:");
  });

  it("does not open an orphaned workspace or displace an existing Card A review when unselected card actions fail", async () => {
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
    const sessionA = {
      id: "rec-fail-a",
      name: "Card A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("OneA"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    const sessionB = {
      id: "rec-fail-b",
      name: "Card B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.previewRecordingConversion
      .mockRejectedValueOnce(new Error("card A convert failed"))
      .mockResolvedValueOnce({
        script: {
          name: "Card A Script",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "card-a-sec-conv",
        correlations: [],
        warnings: [],
      })
      .mockRejectedValueOnce(new Error("card B convert failed"));
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce
      .mockRejectedValueOnce(new Error("card B salesforce failed"))
      .mockResolvedValueOnce({
        script: {
          name: "Card A Salesforce",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "Aura A", type: "request", method: "POST", target: "/aura" }],
        },
        source_secret_session_id: "card-a-sec-sf",
        warnings: [],
      })
      .mockRejectedValueOnce(new Error("card B second salesforce failed"))
      .mockRejectedValueOnce(new Error("card A retry salesforce failed"));

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);

    // (a) Initial card Convert failure while selectedSession === null opens zero orphaned workspace.
    const cardAConvertBtn = () => container.querySelector<HTMLButtonElement>('button[aria-label="Convert to script (Card A)"]')!;
    const cardBConvertBtn = () => container.querySelector<HTMLButtonElement>('button[aria-label="Convert to script (Card B)"]')!;
    const cardSfBtn = (cardName: string) =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-session-card button"))
        .filter((b) => b.closest(".rec-session-card")?.textContent?.includes(cardName))
        .find((b) => b.textContent?.trim() === "Review Salesforce HTTP")!;
    await act(async () => cardAConvertBtn().click());
    await flushPromises();

    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("card A convert failed");
    expect(container.querySelector(".rec-proxy-review")).toBeNull();

    // (b) After Card A converts cleanly, failed Card B Review Salesforce HTTP leaves Card A's workspace intact.
    await act(async () => cardAConvertBtn().click());
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).not.toBeNull();

    await act(async () => cardSfBtn("Card B").click());
    await flushPromises();

    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("card B salesforce failed");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).not.toBeNull();
    expect(
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']")).some((t) =>
        t.textContent?.includes("Salesforce HTTP draft"),
      ),
    ).toBe(false);

    // (c) Card B Convert failure while Card A holds an active converted workspace preserves Card A's draft & secret session intact.
    apiMock.discardImportSecretSession.mockClear();
    await act(async () => cardBConvertBtn().click());
    await flushPromises();

    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("card B convert failed");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).not.toBeNull();
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();

    // (d) Card A Review Salesforce HTTP succeeds, then failed Card B Review Salesforce HTTP preserves Card A's Salesforce draft intact;
    //     subsequent Discard -> clean slate, and failed Card A retry after clearing converted leaves zero orphaned workspace.
    await act(async () => cardSfBtn("Card A").click());
    await flushPromises();
    const sfTabA = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabA.getAttribute("aria-selected")).toBe("true");
    const sfPanelA = document.getElementById(sfTabA.getAttribute("aria-controls")!)!;
    expect(sfPanelA.hidden).toBe(false);
    expect(sfPanelA.textContent).toContain("Card A Salesforce");

    await act(async () => cardSfBtn("Card B").click());
    await flushPromises();

    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("card B second salesforce failed");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");
    expect(sfPanelA.hidden).toBe(false);
    expect(sfPanelA.textContent).toContain("Card A Salesforce");
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();

    // Discard Card A's drafts and confirm failed initial Review Salesforce HTTP leaves zero orphaned workspace.
    const discardHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
      .find((b) => b.textContent?.trim() === "Discard recording")!;
    await act(async () => discardHeaderBtn.click());
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review")).toBeNull();

    await act(async () => cardSfBtn("Card A").click());
    await flushPromises();
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("card A retry salesforce failed");
    expect(container.querySelector(".rec-proxy-review")).toBeNull();

    // Same-card Salesforce retry failure when only Card A Salesforce is active also clears orphaned workspace cleanly.
    apiMock.importSalesforce
      .mockResolvedValueOnce({
        script: {
          name: "Card A Salesforce Retry",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "Aura A", type: "request", method: "POST", target: "/aura" }],
        },
        warnings: [],
      })
      .mockRejectedValueOnce(new Error("same-card retry salesforce failed"));
    await act(async () => cardSfBtn("Card A").click());
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Card A");

    await act(async () => cardSfBtn("Card A").click());
    await flushPromises();
    expect(container.querySelector(".rec-feedback.error")?.textContent).toContain("same-card retry salesforce failed");
    expect(container.querySelector(".rec-proxy-review")).toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("preserves the active Salesforce HTTP draft tab when toggle-deselecting the owning proxy session in Recent recordings", async () => {
    const sfSession = {
      id: "rec-toggle-sf",
      name: "Toggle SF Session",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("Aura"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sfSession] });
    apiMock.getRecording.mockResolvedValue({ session: sfSession });
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Toggle SF Draft",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura Action", type: "request", method: "POST", target: "/aura" }],
      },
      warnings: [],
    });

    await act(async () => root.render(<RecordingStudio />));
    await flushPromises();
    await openProxyAdvanced(container);

    await clickRecordingControl("Select recording session Toggle SF Session");
    await flushPromises();

    const sfHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
      .find((b) => b.textContent?.trim() === "Review Salesforce HTTP")!;
    await act(async () => sfHeaderBtn.click());
    await flushPromises();

    const sfTabBefore = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabBefore.getAttribute("aria-selected")).toBe("true");
    const sfPanelBefore = document.getElementById(sfTabBefore.getAttribute("aria-controls")!)!;
    expect(sfPanelBefore.hidden).toBe(false);

    // Click the same session card again to toggle-deselect (clearSelection): Salesforce HTTP draft must remain active & visible.
    await clickRecordingControl("Select recording session Toggle SF Session");
    await flushPromises();

    const sfTabAfter = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabAfter.getAttribute("aria-selected")).toBe("true");
    const sfPanelAfter = document.getElementById(sfTabAfter.getAttribute("aria-controls")!)!;
    expect(sfPanelAfter.hidden).toBe(false);
    expect(sfPanelAfter.textContent).toContain("Toggle SF Draft");
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Toggle SF Session");
  });

  it("clears off-session A converted draft when B Review Salesforce HTTP succeeds so toggle-deselecting B stays on B with a clean guard after saving B", async () => {
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardWatcher() {
      capturedRunner = useNavigationGuardRunner();
      return null;
    }
    const sessionA = {
      id: "rec-dual-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-dual-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-dual-a" ? sessionA : sessionB,
    );
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Session A Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
      },
      source_secret_session_id: "sec-dual-a",
      correlations: [],
      warnings: [],
    });
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Session B Salesforce",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
      },
      source_secret_session_id: "sec-dual-b",
      warnings: [],
    });
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: "saved-b-sf", name: "Session B Salesforce", protocol: "http", version: "1" }],
    });

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <GuardWatcher />
          <RecordingStudio activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }} />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // 1) Select Session A and Convert to script
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const convertHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
      .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertHeaderBtn.click());
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).not.toBeNull();

    // 2) Select Session B and Review Salesforce HTTP -> clears off-session A converted draft & secret session
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    const sfHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
      .find((b) => b.textContent?.trim() === "Review Salesforce HTTP")!;
    await act(async () => sfHeaderBtn.click());
    await flushPromises();
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "sec-dual-a",
    });

    // 3) Toggle-deselect Session B in Recent recordings -> must stay on Session B's Salesforce draft (NOT jump back to A!)
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    const activeProxyTabLabel = container.querySelector(".rec-proxy-review [role='tab'][aria-selected='true']")?.textContent;
    expect(activeProxyTabLabel).toContain("Salesforce HTTP draft");
    const sfTabB = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabB.getAttribute("aria-selected")).toBe("true");
    const sfPanelB = document.getElementById(sfTabB.getAttribute("aria-controls")!)!;
    expect(sfPanelB.hidden).toBe(false);
    expect(sfPanelB.textContent).toContain("Session B Salesforce");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();

    // 4) Save Session B's Salesforce draft -> navigation guard is completely clean (no false dirty prompt from hidden A)
    const saveSfBtn = sfPanelB.querySelector<HTMLButtonElement>(".rec-result-actions .btn-primary")!;
    expect(saveSfBtn).not.toBeNull();
    await act(async () => saveSfBtn.click());
    await flushPromises();
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1);
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);
  });

  it("discards in-flight Session A conversion when switching selection to Session B and blocks off-session A conversion from overwriting B's Salesforce draft", async () => {
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardWatcher() {
      capturedRunner = useNavigationGuardRunner();
      return null;
    }
    const sessionA = {
      id: "rec-race-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-race-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-race-a" ? sessionA : sessionB,
    );
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });

    let resolveConvA1!: (value: unknown) => void;
    let resolveConvA2!: (value: unknown) => void;
    apiMock.previewRecordingConversion
      .mockImplementationOnce(() => new Promise((resolve) => { resolveConvA1 = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveConvA2 = resolve; }));
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Session B Salesforce",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
      },
      source_secret_session_id: "sec-race-sf-b",
      warnings: [],
    });

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <GuardWatcher />
          <RecordingStudio activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }} />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // Part 1: Start conversion on selected Session A, switch selection to B before A resolves -> A is discarded
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const convertHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
      .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertHeaderBtn.click());
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    await act(async () => {
      resolveConvA1({
        script: {
          name: "Stale A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-race-a1",
        correlations: [],
        warnings: [],
      });
    });
    await flushPromises();

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "sec-race-a1",
    });
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    expect(capturedRunner!.hasDirtyGuard()).toBe(false);

    // Toggle-deselect Session B so both cards operate unselected for Part 2
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();

    // Part 2: Start unselected Convert on Card A, then Review Salesforce HTTP on Card B finishes first -> late A resolves and is discarded without overwriting B
    await clickRecordingControl("Convert to script (Session A)");
    await clickRecordingControl("Review Salesforce HTTP (Session B)");
    await flushPromises();

    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    const activeProxyTabLabel = container.querySelector(".rec-proxy-review [role='tab'][aria-selected='true']")?.textContent;
    expect(activeProxyTabLabel).toContain("Salesforce HTTP draft");
    const sfTabB = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabB.getAttribute("aria-selected")).toBe("true");
    expect(document.getElementById(sfTabB.getAttribute("aria-controls")!)?.textContent).toContain("Session B Salesforce");

    await act(async () => {
      resolveConvA2({
        script: {
          name: "Late A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-race-a2",
        correlations: [],
        warnings: [],
      });
    });
    await flushPromises();

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "sec-race-a2",
    });
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    expect(document.getElementById(sfTabB.getAttribute("aria-controls")!)?.textContent).toContain("Session B Salesforce");
  });

  it("closes the review workspace, clears dirty guard and route session, and discards secret session when deleting a converted recording", async () => {
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null;
    function GuardWatcher() {
      capturedRunner = useNavigationGuardRunner();
      return null;
    }
    const sessionA = {
      id: "rec-del-a",
      name: "Session Delete A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const onSessionChange = vi.fn();
    apiMock.listRecordings
      .mockResolvedValueOnce({ sessions: [sessionA] })
      .mockResolvedValue({ sessions: [] });
    apiMock.getRecording.mockResolvedValue(sessionA);
    apiMock.deleteRecording.mockResolvedValueOnce(undefined);
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Delete A Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
      },
      source_secret_session_id: "sec-del-a",
      correlations: [],
      warnings: [],
    });

    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
      await act(async () =>
        root.render(
          <NavigationGuardProvider>
            <GuardWatcher />
            <RecordingStudio
              activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
              method="proxy"
              sessionId="rec-del-a"
              onSessionChange={onSessionChange}
            />
          </NavigationGuardProvider>,
        ),
      );
      await flushPromises();
      await openProxyAdvanced(container);

      const convertHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
        .find((b) => b.textContent?.trim() === "Convert to script")!;
      await act(async () => convertHeaderBtn.click());
      await flushPromises();
      expect(container.querySelector(".rec-proxy-review .rec-convert-result")).not.toBeNull();
      expect(capturedRunner!.hasDirtyGuard()).toBe(true);

      const cardA = Array.from(container.querySelectorAll<HTMLElement>(".rec-session-card"))
        .find((c) => c.textContent?.includes("Session Delete A"))!;
      const deleteBtn = Array.from(cardA.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Delete")!;
      await act(async () => deleteBtn.click());
      await flushPromises();

      expect(apiMock.deleteRecording).toHaveBeenCalledWith("rec-del-a");
      expect(container.querySelector(".rec-proxy-review")).toBeNull();
      expect(capturedRunner!.hasDirtyGuard()).toBe(false);
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
        project_id: "proj-1",
        source_secret_session_id: "sec-del-a",
      });
      expect(onSessionChange).toHaveBeenCalledWith(null);
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("disables preserved Draft A controls while off-session B conversion runs and closes Draft A's UnappliedParameterizationModal when B arrives", async () => {
    const onEdit = vi.fn();
    const sessionA = {
      id: "rec-off-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-off-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("TwoB")],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-off-a" ? sessionA : sessionB,
    );

    let resolveConvB!: (value: unknown) => void;
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "Session A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA?id=99", headers: { Authorization: "Bearer secret" } }],
        },
        scripts: [
          {
            name: "Session A Draft",
            protocol: "http",
            actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA?id=99", headers: { Authorization: "Bearer secret" } }],
          },
        ],
        source_secret_session_id: "sec-off-a",
        correlations: [],
        warnings: [],
        secret_binding_requirements: [
          {
            id: "tok-off-a",
            path: "/actions/0/headers/Authorization",
            occurrence: 0,
            label: "API Token",
            context: "OneA",
            suggested_name: "TOK_OFF_A",
            replacement: "Bearer {{secret.TOK_OFF_A}}",
          },
        ],
        parameterization: {
          suggestions: [
            {
              id: "pz_off_a",
              kind: "data_param",
              var_name: "order_id",
              replacement: "{{var.order_id}}",
              confidence: 0.7,
              rule_id: "data_param.query",
              rationale: "query param",
              auto_apply: false,
              high_risk: false,
            },
          ],
          summary: { total: 1 },
        },
      })
      .mockImplementationOnce(() => new Promise((resolve) => { resolveConvB = resolve; }));

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // 1) Unselected Convert on Session A -> controls enabled
    await clickRecordingControl("Convert to script (Session A)");
    await flushPromises();

    const nameInput = () => container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    const saveHeaderBtn = () => container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    const editHeaderBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Open in Visual Editor"))!;
    const credInput = () =>
      container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-credentials-panel .secret-binding-review input[type="text"]')!;
    const paramCheckbox = () =>
      container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;

    expect(nameInput().disabled).toBe(false);
    expect(saveHeaderBtn().disabled).toBe(false);
    expect(editHeaderBtn().disabled).toBe(false);
    expect(credInput().disabled).toBe(false);
    expect(paramCheckbox().disabled).toBe(false);

    // Check parameterization suggestion and trigger Save -> opens UnappliedParameterizationModal
    await openProxyTab(container, "Data & parameters");
    await act(async () => paramCheckbox().click());
    await act(async () => saveHeaderBtn().click());
    await flushPromises();
    const modal = () =>
      document.body.querySelector<HTMLElement>('[role="dialog"][data-testid="unapplied-parameterization-modal"]');
    expect(modal()).not.toBeNull();

    // 2) Start unselected Convert on Card B while Draft A + modal are open -> all Draft A controls lock while B runs
    await clickRecordingControl("Convert to script (Session B)");
    expect(nameInput().disabled).toBe(true);
    expect(saveHeaderBtn().disabled).toBe(true);
    expect(editHeaderBtn().disabled).toBe(true);
    expect(credInput().disabled).toBe(true);
    expect(paramCheckbox().disabled).toBe(true);

    // Trying to click "Save without applying" while B is converting does NOT fire A's save
    const saveWithoutApplyingBtn = Array.from(modal()!.querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.includes("Save without applying"))!;
    await act(async () => saveWithoutApplyingBtn.click());
    await flushPromises();
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();

    // 3) Resolve B -> closes Draft A's modal and renders Session B cleanly
    await act(async () => {
      resolveConvB({
        script: {
          name: "Session B Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /TwoB", type: "request", method: "GET", target: "/TwoB" }],
        },
        source_secret_session_id: "sec-off-b",
        correlations: [],
        warnings: [],
      });
    });
    await flushPromises();

    expect(modal()).toBeNull();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Session B Draft");
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();
    expect(nameInput().disabled).toBe(false);
    expect(saveHeaderBtn().disabled).toBe(false);
  });

  it("clears operationBusy and pending indicators immediately when deleting an in-flight recording without wiping preserved drafts", async () => {
    const busyStates: boolean[] = [];
    const sessionA = {
      id: "rec-del-fly-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-del-fly-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings
      .mockResolvedValueOnce({ sessions: [sessionA, sessionB] })
      .mockResolvedValueOnce({ sessions: [sessionA] })
      .mockResolvedValue({ sessions: [] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-del-fly-a" ? sessionA : sessionB,
    );
    apiMock.deleteRecording.mockResolvedValue(undefined);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });

    let resolveSfB!: (value: unknown) => void;
    let resolveConvA2!: (value: unknown) => void;
    apiMock.previewRecordingConversion
      .mockImplementationOnce(() => Promise.resolve({
        script: {
          name: "Session A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-fly-a1",
        correlations: [],
        warnings: [],
      }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveConvA2 = resolve; }));
    apiMock.importSalesforce.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSfB = resolve; }),
    );

    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
      await act(async () =>
        root.render(
          <NavigationGuardProvider>
            <RecordingStudio
              activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
              onOperationBusyChange={(busy) => busyStates.push(busy)}
            />
          </NavigationGuardProvider>,
        ),
      );
      await flushPromises();
      await openProxyAdvanced(container);

      // Part 1: Preserved Draft A active; start off-session Review Salesforce HTTP on Card B (hangs) -> delete B -> busy clears immediately and Draft A survives!
      await clickRecordingControl("Convert to script (Session A)");
      await flushPromises();
      expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Session A Draft");

      await clickRecordingControl("Review Salesforce HTTP (Session B)");
      await flushPromises();
      expect(busyStates[busyStates.length - 1]).toBe(true);
      expect(container.textContent).toContain("Reviewing…");

      const cardB = Array.from(container.querySelectorAll<HTMLElement>(".rec-session-card"))
        .find((c) => c.textContent?.includes("Session B"))!;
      const deleteB = Array.from(cardB.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Delete")!;
      await act(async () => deleteB.click());
      await flushPromises();

      expect(apiMock.deleteRecording).toHaveBeenCalledWith("rec-del-fly-b");
      expect(busyStates[busyStates.length - 1]).toBe(false);
      expect(container.textContent).not.toContain("Reviewing…");
      expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session A");
      expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Session A Draft");

      // Dead Salesforce promise settles later -> secret session discarded and Draft A untouched
      await act(async () => {
        resolveSfB({
          script: { name: "Dead B", version: "1", protocol: "http", actions: [{ name: "Aura", type: "request", method: "POST", target: "/aura" }] },
          source_secret_session_id: "sec-dead-sf-b",
          warnings: [],
        });
      });
      await flushPromises();
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
        project_id: "proj-1",
        source_secret_session_id: "sec-dead-sf-b",
      });
      expect(container.querySelector(".rec-proxy-review .rec-convert-result")?.textContent).toContain("Session A Draft");

      // Part 2: Select Session A, start Refresh conversion (hangs), delete Session A -> busy clears & workspace closes immediately
      await clickRecordingControl("Select recording session Session A");
      await flushPromises();
      const refreshBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review button"))
        .find((b) => b.textContent?.trim() === "Refresh conversion")!;
      expect(refreshBtn).not.toBeUndefined();
      await act(async () => refreshBtn.click());
      expect(busyStates[busyStates.length - 1]).toBe(true);
      expect(container.textContent).toContain("Converting…");

      const cardA = Array.from(container.querySelectorAll<HTMLElement>(".rec-session-card"))
        .find((c) => c.textContent?.includes("Session A"))!;
      const deleteA = Array.from(cardA.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Delete")!;
      await act(async () => deleteA.click());
      await flushPromises();

      expect(apiMock.deleteRecording).toHaveBeenCalledWith("rec-del-fly-a");
      expect(busyStates[busyStates.length - 1]).toBe(false);
      expect(container.querySelector(".rec-proxy-review")).toBeNull();

      await act(async () => {
        resolveConvA2({
          script: { name: "Dead A2", protocol: "http", actions: [{ name: "01", type: "request", method: "GET", target: "/OneA" }] },
          source_secret_session_id: "sec-dead-a2",
          correlations: [],
          warnings: [],
        });
      });
      await flushPromises();
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
        project_id: "proj-1",
        source_secret_session_id: "sec-dead-a2",
      });
      expect(container.querySelector(".rec-proxy-review")).toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("cancels an abandoned in-flight Session A conversion when switching to Session B and deselecting Session B before A resolves", async () => {
    const busyStates: boolean[] = [];
    const sessionA = {
      id: "rec-aban-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-aban-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-aban-a" ? sessionA : sessionB,
    );
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Session B Salesforce",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
      },
      source_secret_session_id: "sec-aban-sf-b",
      warnings: [],
    });
    let resolveConvA!: (value: unknown) => void;
    apiMock.previewRecordingConversion.mockImplementationOnce(
      () => new Promise((resolve) => { resolveConvA = resolve; }),
    );

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onOperationBusyChange={(busy) => busyStates.push(busy)}
          />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // 1) Open Session B Salesforce HTTP draft
    await clickRecordingControl("Review Salesforce HTTP (Session B)");
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");

    // 2) Select Session A and start Convert to script (pending)
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const convertHeaderBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
      .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertHeaderBtn.click());
    expect(busyStates[busyStates.length - 1]).toBe(true);

    // 3) Switch to Session B -> clears in-flight A immediately -> toggle-deselect Session B before A resolves
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    expect(busyStates[busyStates.length - 1]).toBe(false);

    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");

    // 4) Late Session A resolves while selectedSession === null -> still cancelled/discarded!
    await act(async () => {
      resolveConvA({
        script: {
          name: "Stale Abandoned A",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-aban-late-a",
        correlations: [],
        warnings: [],
      });
    });
    await flushPromises();

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "sec-aban-late-a",
    });
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(container.querySelector(".rec-proxy-review .rec-convert-result")).toBeNull();
    const sfTabB = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
      .find((t) => t.textContent?.includes("Salesforce HTTP draft"))!;
    expect(sfTabB.getAttribute("aria-selected")).toBe("true");
    expect(document.getElementById(sfTabB.getAttribute("aria-controls")!)?.textContent).toContain("Session B Salesforce");
  });

  it("locks preserved converted Draft A controls while off-session Salesforce B runs and blocks card Review Salesforce HTTP while Draft A save runs", async () => {
    const onEdit = vi.fn();
    const sessionA = {
      id: "rec-xlane-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-xlane-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-xlane-a" ? sessionA : sessionB,
    );
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Session A Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA?id=99", headers: { Authorization: "Bearer secret" } }],
      },
      scripts: [
        {
          name: "Session A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA?id=99", headers: { Authorization: "Bearer secret" } }],
        },
      ],
      source_secret_session_id: "sec-xlane-a",
      correlations: [],
      warnings: [],
      secret_binding_requirements: [
        {
          id: "tok-xlane-a",
          path: "/actions/0/headers/Authorization",
          occurrence: 0,
          label: "API Token",
          context: "OneA",
          suggested_name: "TOK_XLANE_A",
          replacement: "Bearer {{secret.TOK_XLANE_A}}",
        },
      ],
      parameterization: {
        suggestions: [
          {
            id: "pz_xlane_a",
            kind: "data_param",
            var_name: "order_id",
            replacement: "{{var.order_id}}",
            confidence: 0.7,
            rule_id: "data_param.query",
            rationale: "query param",
            auto_apply: false,
            high_risk: false,
          },
        ],
        summary: { total: 1 },
      },
    });
    let resolveSfB!: (value: unknown) => void;
    apiMock.importSalesforce.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSfB = resolve; }),
    );
    let resolveSaveA!: (value: unknown) => void;
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSaveA = resolve; }),
    );

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio
            activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
            onEdit={onEdit}
          />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // 1) Open unselected Draft A -> verify controls start enabled
    await clickRecordingControl("Convert to script (Session A)");
    await flushPromises();

    const nameInput = () => container.querySelector<HTMLInputElement>("#rec-proxy-script-name")!;
    const saveHeaderBtn = () => container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    const editHeaderBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Open in Visual Editor"))!;
    const credInput = () =>
      container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-credentials-panel .secret-binding-review input[type="text"]')!;
    const paramCheckbox = () =>
      container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;
    const refreshOptBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-options-group button"))
        .find((b) => b.textContent?.trim() === "Refresh conversion")!;

    expect(nameInput().disabled).toBe(false);
    expect(saveHeaderBtn().disabled).toBe(false);
    expect(editHeaderBtn().disabled).toBe(false);
    expect(credInput().disabled).toBe(false);
    expect(paramCheckbox().disabled).toBe(false);
    expect(refreshOptBtn().disabled).toBe(false);

    // 2) Start off-session Review Salesforce HTTP on Session B -> all Draft A controls lock while B runs
    await clickRecordingControl("Review Salesforce HTTP (Session B)");
    await flushPromises();

    expect(nameInput().disabled).toBe(true);
    expect(saveHeaderBtn().disabled).toBe(true);
    expect(editHeaderBtn().disabled).toBe(true);
    expect(credInput().disabled).toBe(true);
    expect(paramCheckbox().disabled).toBe(true);
    expect(refreshOptBtn().disabled).toBe(true);

    // Resolve Salesforce B cleanly, then test the opposite direction: re-convert A and start saving A -> Card B Review Salesforce HTTP disabled
    await act(async () => {
      resolveSfB({
        script: {
          name: "Session B Salesforce",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
        },
        source_secret_session_id: "sec-xlane-sf-b",
        warnings: [],
      });
    });
    await flushPromises();

    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Session A Draft 2",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
      },
      correlations: [],
      warnings: [],
    });
    await clickRecordingControl("Convert to script (Session A)");
    await flushPromises();
    await act(async () => saveHeaderBtn().click());

    const cardBSfBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Review Salesforce HTTP (Session B)"]')!;
    expect(cardBSfBtn.disabled).toBe(true);

    await act(async () => {
      resolveSaveA({
        count: 1,
        scripts: [{ id: "saved-xlane-a", name: "Session A Draft 2", protocol: "http", version: "1" }],
      });
    });
    await flushPromises();
    expect(cardBSfBtn.disabled).toBe(false);
  });

  it("clears doomed preserveExisting Convert(B) immediately on same-session Salesforce(B) completion and on deleting preserved Session A", async () => {
    const busyStates: boolean[] = [];
    const sessionA = {
      id: "rec-doom-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-doom-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings
      .mockResolvedValueOnce({ sessions: [sessionA, sessionB] })
      .mockResolvedValue({ sessions: [sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-doom-a" ? sessionA : sessionB,
    );
    apiMock.deleteRecording.mockResolvedValue(undefined);
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });

    let resolveDoomConvB1!: (value: unknown) => void;
    let resolveDoomConvB2!: (value: unknown) => void;
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "Session A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-doom-a1",
        correlations: [],
        warnings: [],
      })
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDoomConvB1 = resolve; }))
      .mockResolvedValueOnce({
        script: {
          name: "Session A Draft 2",
          protocol: "http",
          actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA" }],
        },
        source_secret_session_id: "sec-doom-a2",
        correlations: [],
        warnings: [],
      })
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDoomConvB2 = resolve; }));
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: {
        name: "Session B Salesforce",
        version: "1.0.0",
        protocol: "http",
        actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
      },
      source_secret_session_id: "sec-doom-sf-b",
      warnings: [],
    });

    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    try {
      await act(async () =>
        root.render(
          <NavigationGuardProvider>
            <RecordingStudio
              activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }}
              onOperationBusyChange={(busy) => busyStates.push(busy)}
            />
          </NavigationGuardProvider>,
        ),
      );
      await flushPromises();
      await openProxyAdvanced(container);

      // Path B: Preserved Draft A active; start Convert(B) (pending) + Review Salesforce HTTP(B) -> SF(B) resolves first and immediately clears Convert(B)
      await clickRecordingControl("Convert to script (Session A)");
      await flushPromises();
      await clickRecordingControl("Convert to script (Session B)");
      expect(busyStates[busyStates.length - 1]).toBe(true);
      await clickRecordingControl("Review Salesforce HTTP (Session B)");
      await flushPromises();

      expect(busyStates[busyStates.length - 1]).toBe(false);
      expect(container.textContent).not.toContain("Converting…");
      expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");

      await act(async () => {
        resolveDoomConvB1({
          script: { name: "Doomed B1", protocol: "http", actions: [{ name: "01", type: "request", method: "GET", target: "/TwoB" }] },
          source_secret_session_id: "sec-doomed-b1",
          correlations: [],
          warnings: [],
        });
      });
      await flushPromises();
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
        project_id: "proj-1",
        source_secret_session_id: "sec-doomed-b1",
      });

      // Path A: Re-establish preserved Draft A; start off-session Convert(B) (pending) -> delete preserved Session A -> Convert(B) clears immediately!
      await clickRecordingControl("Convert to script (Session A)");
      await flushPromises();
      await clickRecordingControl("Convert to script (Session B)");
      expect(busyStates[busyStates.length - 1]).toBe(true);
      expect(container.textContent).toContain("Converting…");

      const cardA = Array.from(container.querySelectorAll<HTMLElement>(".rec-session-card"))
        .find((c) => c.textContent?.includes("Session A"))!;
      const deleteA = Array.from(cardA.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Delete")!;
      await act(async () => deleteA.click());
      await flushPromises();

      expect(busyStates[busyStates.length - 1]).toBe(false);
      expect(container.textContent).not.toContain("Converting…");
      expect(container.querySelector(".rec-proxy-review")).toBeNull();

      await act(async () => {
        resolveDoomConvB2({
          script: { name: "Doomed B2", protocol: "http", actions: [{ name: "01", type: "request", method: "GET", target: "/TwoB" }] },
          source_secret_session_id: "sec-doomed-b2",
          correlations: [],
          warnings: [],
        });
      });
      await flushPromises();
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
        project_id: "proj-1",
        source_secret_session_id: "sec-doomed-b2",
      });
      expect(container.querySelector(".rec-proxy-review")).toBeNull();
    } finally {
      confirmSpy.mockRestore();
    }
  });

  it("closes UnappliedParameterizationModal and does not save when switching effectiveProxySessionId to another session", async () => {
    const sessionA = {
      id: "rec-modal-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("OneA")],
    };
    const sessionB = {
      id: "rec-modal-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [recordedSelectionRequest("TwoB")],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-modal-a" ? sessionA : sessionB,
    );
    apiMock.previewRecordingConversion.mockResolvedValueOnce({
      script: {
        name: "Session A Modal Draft",
        protocol: "http",
        actions: [{ name: "01 - GET /OneA", type: "request", method: "GET", target: "/OneA?id=99" }],
      },
      correlations: [],
      warnings: [],
      parameterization: {
        suggestions: [
          {
            id: "pz_modal_a",
            kind: "data_param",
            var_name: "order_id",
            replacement: "{{var.order_id}}",
            confidence: 0.7,
            rule_id: "data_param.query",
            rationale: "query param",
            auto_apply: false,
            high_risk: false,
          },
        ],
        summary: { total: 1 },
      },
    });

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }} />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const convertBtn = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
      .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => convertBtn.click());
    await flushPromises();

    await openProxyTab(container, "Data & parameters");
    const checkbox = container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-data-panel .paramize-item input[type="checkbox"]')!;
    await act(async () => checkbox.click());
    const saveBtn = container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => saveBtn.click());
    await flushPromises();

    const modal = () =>
      document.body.querySelector<HTMLElement>('[role="dialog"][data-testid="unapplied-parameterization-modal"]');
    expect(modal()).not.toBeNull();

    // Switch effectiveProxySessionId to Session B -> modal closes immediately without saving Draft A
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();

    expect(modal()).toBeNull();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(apiMock.applyImportParameterization).not.toHaveBeenCalled();
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled();
  });

  it("locks header and card Convert / Review Salesforce HTTP buttons across sessions during active saves and cross-lane off-session pending attempts", async () => {
    const sessionA = {
      id: "rec-btnlock-a",
      name: "Session A",
      status: "stopped" as const,
      started_at: "2026-05-12T20:00:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("OneA"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    const sessionB = {
      id: "rec-btnlock-b",
      name: "Session B",
      status: "stopped" as const,
      started_at: "2026-05-12T20:01:00Z",
      base_url: "https://acme.my.salesforce.com",
      request_count: 1,
      filters: { exclude_static: true },
      requests: [{ ...recordedSelectionRequest("TwoB"), path: "/aura", url: "https://acme.my.salesforce.com/aura" }],
    };
    apiMock.listRecordings.mockResolvedValue({ sessions: [sessionA, sessionB] });
    apiMock.getRecording.mockImplementation(async (id: string) =>
      id === "rec-btnlock-a" ? sessionA : sessionB,
    );
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: async () => new Blob([JSON.stringify({ log: { entries: [] } })], { type: "application/json" }),
    });

    let resolveSaveA!: (value: unknown) => void;
    let resolveSfB!: (value: unknown) => void;
    let resolveConvB!: (value: unknown) => void;
    apiMock.previewRecordingConversion
      .mockResolvedValueOnce({
        script: {
          name: "Session A Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        correlations: [],
        warnings: [],
      })
      .mockResolvedValueOnce({
        script: {
          name: "Session A Stale Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        correlations: [],
        warnings: [],
      })
      .mockImplementationOnce(() => new Promise((resolve) => { resolveConvB = resolve; }));
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSaveA = resolve; }),
    );
    apiMock.importSalesforce
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSfB = resolve; }))
      .mockResolvedValueOnce({
        script: {
          name: "Session A Salesforce",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "Aura A", type: "request", method: "POST", target: "/aura" }],
        },
        warnings: [],
      });

    await act(async () =>
      root.render(
        <NavigationGuardProvider>
          <RecordingStudio activeProject={{ id: "proj-1", name: "Proj 1", created_at: "", updated_at: "" }} />
        </NavigationGuardProvider>,
      ),
    );
    await flushPromises();
    await openProxyAdvanced(container);

    // 1) Convert Session A, start saving Draft A (pending save), switch selection to Session B -> Header "Convert to script" is disabled on B
    await clickRecordingControl("Select recording session Session A");
    await flushPromises();
    const headerConvertBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta button"))
        .find((b) => b.textContent?.trim() === "Convert to script")!;
    await act(async () => headerConvertBtn().click());
    await flushPromises();
    const headerSaveBtn = container.querySelector<HTMLButtonElement>(".rec-proxy-review .rec-review-header-cta .btn-primary")!;
    await act(async () => headerSaveBtn.click());

    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    expect(headerConvertBtn().disabled).toBe(true);
    expect(apiMock.previewRecordingConversion).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveSaveA({ count: 1, scripts: [{ id: "saved-btnlock-a", name: "Session A Draft", protocol: "http", version: "1" }] });
    });
    await flushPromises();
    expect(headerConvertBtn().disabled).toBe(false);

    // 2) Stale Draft A + off-session Review Salesforce HTTP(B) pending -> Header & Card A "Convert to script" disabled until B settles
    await clickRecordingControl("Select recording session Session B");
    await flushPromises();
    await clickRecordingControl("Convert to script (Session A)");
    await flushPromises();
    const paramCheckbox = container.querySelector<HTMLInputElement>('.rec-proxy-review .rec-review-options-group input[type="checkbox"]')!;
    await act(async () => paramCheckbox.click());
    expect(container.querySelector('[data-testid="proxy-conversion-stale"]')).not.toBeNull();
    expect(headerConvertBtn().disabled).toBe(false);

    const cardAConvertBtn = () => container.querySelector<HTMLButtonElement>('button[aria-label="Convert to script (Session A)"]')!;
    expect(cardAConvertBtn().disabled).toBe(false);

    await clickRecordingControl("Review Salesforce HTTP (Session B)");
    await flushPromises();
    expect(headerConvertBtn().disabled).toBe(true);
    expect(cardAConvertBtn().disabled).toBe(true);

    await act(async () => {
      resolveSfB({
        script: {
          name: "Session B Salesforce",
          version: "1.0.0",
          protocol: "http",
          actions: [{ name: "Aura B", type: "request", method: "POST", target: "/aura" }],
        },
        warnings: [],
      });
    });
    await flushPromises();

    // 3) Preserved Salesforce Draft A + off-session Convert(B) pending -> Header & Card A "Review Salesforce HTTP" disabled until B settles
    await clickRecordingControl("Review Salesforce HTTP (Session A)");
    await flushPromises();
    const headerSfBtn = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review .rec-review-header-actions button"))
        .find((b) => b.textContent?.includes("Review Salesforce HTTP"))!;
    const cardASfBtn = () => container.querySelector<HTMLButtonElement>('button[aria-label="Review Salesforce HTTP (Session A)"]')!;
    expect(headerSfBtn().disabled).toBe(false);
    expect(cardASfBtn().disabled).toBe(false);

    await clickRecordingControl("Convert to script (Session B)");
    expect(headerSfBtn().disabled).toBe(true);
    expect(cardASfBtn().disabled).toBe(true);

    await act(async () => {
      resolveConvB({
        script: {
          name: "Session B Draft",
          protocol: "http",
          actions: [{ name: "01 - GET /aura", type: "request", method: "GET", target: "/aura" }],
        },
        correlations: [],
        warnings: [],
      });
    });
    await flushPromises();
    expect(container.querySelector(".rec-proxy-review .rec-review-title-name")?.textContent).toBe("Session B");
    expect(cardASfBtn().disabled).toBe(false);
  });

  it("preserves the active browser recording review when a parent Suspense boundary detaches and reattaches layout effects", async () => {
    const steps = Array.from({ length: 26 }, (_, idx) => ({
      seq: idx + 1,
      kind: idx === 0 ? "goto" : "click",
      title: `Step ${idx + 1}`,
      timestamp: `2026-05-12T20:00:${String(idx + 1).padStart(2, "0")}Z`,
      url: "https://en.wikipedia.org/wiki/Main_Page",
    }));
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-suspense",
        project_id: "proj-1",
        name: "Suspended Flow",
        status: "stopped",
        start_url: "https://en.wikipedia.org/wiki/Main_Page",
        capture_har: true,
        started_at: "2026-05-12T20:00:00Z",
        stopped_at: "2026-05-12T20:02:00Z",
        step_count: steps.length,
        navigation_count: 1,
        network_request_count: 4,
        websocket_count: 0,
        warning_count: 0,
        har_available: true,
        steps,
      },
    });
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      source_secret_session_id: "src-sec-suspense",
      script: {
        name: "Suspended Flow",
        protocol: "browser",
        actions: [{ name: "Open Main Page", type: "browser_navigate", url: "https://en.wikipedia.org/wiki/Main_Page" }],
      },
      scripts: [
        {
          name: "Suspended Flow",
          protocol: "browser",
          actions: [{ name: "Open Main Page", type: "browser_navigate", url: "https://en.wikipedia.org/wiki/Main_Page" }],
        },
      ],
      http_script: {
        name: "Suspended Flow (HTTP)",
        protocol: "http",
        actions: [{ name: "GET Main Page", type: "request", method: "GET", url: "https://en.wikipedia.org/wiki/Main_Page" }],
      },
      warnings: [],
      correlations: [],
      stats: { step_count: steps.length },
    });
    const onSessionChange = vi.fn();
    let suspensePromise: Promise<void> | null = null;
    function Sibling() {
      if (suspensePromise) throw suspensePromise;
      return <div data-testid="sibling-ready">ready</div>;
    }
    const project = { id: "proj-1", name: "Web" } as any;
    const renderTree = async () => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <Suspense fallback={<div data-testid="suspense-fallback">Loading</div>}>
              <RecordingStudio
                method="browser"
                sessionId="brec-suspense"
                activeProject={project}
                onSessionChange={onSessionChange}
              />
              <Sibling />
            </Suspense>
          </NavigationGuardProvider>,
        );
        await Promise.resolve();
        await Promise.resolve();
      });
    };

    await renderTree();
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review recorded script");
    expect(container.textContent).toContain("Suspended Flow");

    // Change HTTP conversion options (Also create HTTP + html script level) before previewing.
    const alsoHttpLabel = Array.from(container.querySelectorAll("label"))
      .find((label) => label.textContent?.includes("Also create a protocol-level HTTP script"))!;
    await act(async () => {
      alsoHttpLabel.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    });
    const levelSelect = container.querySelector<HTMLSelectElement>('select[aria-label="HTTP script level"]')!;
    await act(async () => {
      levelSelect.value = "html";
      levelSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(levelSelect.value).toBe("html");

    const previewButton = Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.trim() === "Preview conversion")!;
    await act(async () => {
      previewButton.click();
    });
    await flushPromises();
    expect(container.querySelector('[aria-label="Output 1: Suspended Flow"]')).not.toBeNull();

    const nameInput = container.querySelector<HTMLInputElement>("#browser-recording-script-name")!;
    await act(async () => {
      setInput(nameInput, "Suspended Flow Renamed");
    });
    expect(container.querySelector('[aria-label="Output 1: Suspended Flow Renamed"]')).not.toBeNull();

    // Expand Captured steps list ("Show all 26 steps") before Suspense detach.
    const stepsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find((t) => t.textContent?.includes("Captured steps"))!;
    await act(async () => {
      stepsTab.click();
    });
    const showAllBtn = Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.trim() === "Show all 26 steps")!;
    await act(async () => {
      showAllBtn.click();
    });
    expect(container.textContent).toContain("Step 26");
    onSessionChange.mockClear();
    apiMock.discardImportSecretSession.mockClear();

    let resolveSibling!: () => void;
    suspensePromise = new Promise<void>((resolve) => {
      resolveSibling = resolve;
    });
    await renderTree();
    expect(container.querySelector('[data-testid="suspense-fallback"]')).not.toBeNull();
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();

    suspensePromise = null;
    await act(async () => {
      resolveSibling();
      await Promise.resolve();
      await Promise.resolve();
    });
    await flushPromises();
    expect(container.querySelector(".rec-stage-heading")?.textContent).toBe("Review recorded script");
    expect(container.querySelector<HTMLInputElement>("#browser-recording-script-name")?.value).toBe("Suspended Flow Renamed");
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="HTTP script level"]')?.value).toBe("html");
    expect(container.textContent).not.toContain("Conversion changed. Preview conversion again to review the current outputs.");
    expect(container.textContent).toContain("Step 26");
    expect(container.textContent).toContain("Show fewer");
    expect(container.querySelector('[aria-label="Output 1: Suspended Flow Renamed"]')).not.toBeNull();
    expect(container.querySelector(".rec-stage-heading")?.textContent).not.toBe("Set up browser recording");
    expect(onSessionChange).not.toHaveBeenCalledWith(null);
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();

    await act(async () => {
      root.unmount();
    });
    await flushPromises();
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "src-sec-suspense",
    });
    root = createRoot(container);
  });

  it("completes an in-flight Preview conversion that settles while a parent Suspense boundary is detached without leaving the panel busy", async () => {
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        id: "brec-async-suspense",
        project_id: "proj-1",
        name: "Async Suspense Flow",
        status: "stopped",
        start_url: "https://en.wikipedia.org/wiki/Main_Page",
        capture_har: true,
        started_at: "2026-05-12T20:00:00Z",
        stopped_at: "2026-05-12T20:02:00Z",
        step_count: 2,
        navigation_count: 1,
        network_request_count: 4,
        websocket_count: 0,
        warning_count: 0,
        har_available: true,
        steps: [
          { seq: 1, kind: "goto", timestamp: "2026-05-12T20:00:01Z", url: "https://en.wikipedia.org/wiki/Main_Page" },
          { seq: 2, kind: "click", timestamp: "2026-05-12T20:00:02Z", url: "https://en.wikipedia.org/wiki/Main_Page" },
        ],
      },
    });
    let resolvePreview!: (value: unknown) => void;
    apiMock.previewBrowserRecordingConversion.mockImplementation(
      () => new Promise((resolve) => {
        resolvePreview = resolve;
      }),
    );

    let suspensePromise: Promise<void> | null = null;
    function Sibling() {
      if (suspensePromise) throw suspensePromise;
      return <div data-testid="sibling-ready">ready</div>;
    }
    const project = { id: "proj-1", name: "Web" } as any;
    const renderTree = async () => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <Suspense fallback={<div data-testid="suspense-fallback">Loading</div>}>
              <RecordingStudio
                method="browser"
                sessionId="brec-async-suspense"
                activeProject={project}
              />
              <Sibling />
            </Suspense>
          </NavigationGuardProvider>,
        );
        await Promise.resolve();
        await Promise.resolve();
      });
    };

    await renderTree();
    await flushPromises();
    const previewButton = () =>
      Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
        .find((b) => b.textContent?.trim() === "Preview conversion")!;
    await act(async () => {
      previewButton().click();
    });
    expect(previewButton().disabled).toBe(true);

    let resolveSibling!: () => void;
    suspensePromise = new Promise<void>((resolve) => {
      resolveSibling = resolve;
    });
    await renderTree();
    expect(container.querySelector('[data-testid="suspense-fallback"]')).not.toBeNull();

    // Settle the in-flight Preview conversion while Suspense is STILL showing fallback.
    apiMock.discardImportSecretSession.mockClear();
    await act(async () => {
      resolvePreview({
        source_secret_session_id: "src-sec-async",
        script: {
          name: "Async Suspense Flow",
          protocol: "browser",
          actions: [{ name: "Open Main Page", type: "browser_navigate", url: "https://en.wikipedia.org/wiki/Main_Page" }],
        },
        scripts: [
          {
            name: "Async Suspense Flow",
            protocol: "browser",
            actions: [{ name: "Open Main Page", type: "browser_navigate", url: "https://en.wikipedia.org/wiki/Main_Page" }],
          },
        ],
        warnings: [],
        correlations: [],
        stats: { step_count: 2 },
      });
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled();

    // Resolve Suspense and verify the completed preview & non-busy buttons are intact.
    suspensePromise = null;
    await act(async () => {
      resolveSibling();
      await Promise.resolve();
      await Promise.resolve();
    });
    await flushPromises();
    expect(container.querySelector('[aria-label="Output 1: Async Suspense Flow"]')).not.toBeNull();
    expect(previewButton().disabled).toBe(false);
    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
      .find((b) => b.textContent?.includes("Save unverified draft"))!;
    expect(saveButton.disabled).toBe(false);

    await act(async () => {
      root.unmount();
    });
    await flushPromises();
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: "proj-1",
      source_secret_session_id: "src-sec-async",
    });
    root = createRoot(container);
  });

});

async function openProxyTab(container: HTMLElement, label: string) {
  const tab = Array.from(container.querySelectorAll<HTMLButtonElement>(".rec-proxy-review [role='tab']"))
    .find((t) => t.textContent?.includes(label));
  expect(tab, `proxy tab "${label}"`).toBeDefined();
  await act(async () => {
    tab!.click();
  });
  expect(tab!.getAttribute("aria-selected")).toBe("true");
  const panelId = tab!.getAttribute("aria-controls");
  if (panelId) {
    const panel = document.getElementById(panelId);
    expect(panel, `panel #${panelId}`).not.toBeNull();
    expect(panel!.hidden).toBe(false);
  }
  return tab!;
}

function setInput(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(
    window.HTMLInputElement.prototype,
    "value",
  )?.set;
  setter?.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

// The proxy recorder is a first-class option next to browser recording; keep
// this helper so older proxy tests still assert they are operating in that area.
async function revealBridgeToken(container: HTMLElement) {
  const show = Array.from(container.querySelectorAll("button")).find(
    (button) => button.textContent === "Show token",
  );
  expect(show).toBeDefined();
  await act(async () => {
    show!.click();
  });
  expect(show!.getAttribute("aria-pressed")).toBe("true");
}

async function openProxyAdvanced(container: HTMLElement) {
  expect(
    container.querySelector('[data-testid="rec-proxy-recorder-option"]'),
  ).not.toBeNull();
  if (!container.querySelector(".rec-setup-steps")) {
    const setupToggle = container.querySelector(".rec-setup-toggle");
    expect(setupToggle).not.toBeNull();
    await act(async () => {
      setupToggle!.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
  }
  await flushPromises();
  expect(container.querySelector(".rec-setup-steps")).not.toBeNull();
}

function recordingSelectionFixture(name: string) {
  return { id: name, name, status: "stopped", started_at: "2026-05-12T20:00:00Z", request_count: 1, filters: { exclude_static: true } };
}

function recordedSelectionRequest(name: string) {
  return {
    seq: 1, timestamp: "2026-05-12T20:00:01Z", method: "GET", url: `https://shop.example.com/${name}`,
    path: `/${name}`, host: "shop.example.com", status_code: 200, response_time_ms: 1, think_time_ms: 0,
    content_type: "", body: "", is_static: false, step_name: name, note: name,
  };
}
