// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useNavigationGuardRunner, useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { RECORDING_STUDIO_RETURN_TARGET } from './useScriptsAuthoringState'
import { blockerTitle } from './replayReadinessIssues'
import BrowserRecorderControlPanel from './BrowserRecorderControlPanel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const { apiFetchMock, downloadBlobMock, hasDesktopApiCapabilityMock, saveApiResourceViaBridgeMock, startDesktopBrowserDownloadMock } = vi.hoisted(() => ({
  apiFetchMock: vi.fn(),
  downloadBlobMock: vi.fn(),
  hasDesktopApiCapabilityMock: vi.fn(),
  saveApiResourceViaBridgeMock: vi.fn(),
  startDesktopBrowserDownloadMock: vi.fn(),
}))

const apiMock = {
  getBrowserRecording: vi.fn(),
  getRawBrowserRecording: vi.fn(),
  stopBrowserRecording: vi.fn(),
  forceStopBrowserRecording: vi.fn(),
  pauseBrowserRecording: vi.fn(),
  resumeBrowserRecording: vi.fn(),
  navigateBrowserRecording: vi.fn(),
  focusBrowserRecording: vi.fn(),
  startBrowserRecordingTransaction: vi.fn(),
  endBrowserRecordingTransaction: vi.fn(),
  addBrowserRecordingNote: vi.fn(),
  previewBrowserRecordingConversion: vi.fn(),
  convertBrowserRecording: vi.fn(),
  attestBridgedBrowserRecordingImport: vi.fn(),
  setBrowserRecordingSection: vi.fn(),
  setBrowserRecordingPickMode: vi.fn(),
  deleteLastBrowserRecordingStep: vi.fn(),
  updateBrowserRecordingStep: vi.fn(),
  suggestBrowserRecordingTransactions: vi.fn(),
  verifyBrowserRecording: vi.fn(),
  exportBrowserRecording: vi.fn(),
  importSalesforce: vi.fn(),
  applySecretBindings: vi.fn(),
  applyImportParameterization: vi.fn(),
  applyBrowserRecordingSecretBindings: vi.fn(),
  applyBrowserRecordingImportParameterization: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  createProjectSecrets: vi.fn(),
  migrateImportSecrets: vi.fn(),
  discardImportSecretSession: vi.fn(),
  commitGenericImportBatch: vi.fn(),
  createScript: vi.fn(),
  // Keyed creates reach the createScript mock; intent tests assert the key.
  createScriptKeyed: vi.fn(async (...args: [script: unknown, projectId?: string, folderId?: string | null, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScript(args[0], args[1], args[2]) })),
  updateScript: vi.fn(),
  deleteScript: vi.fn(),
  browserRecorderBridge: null as any,
  browserRecorderRequestScope: 'api:http://controller.test',
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
  useRecordingApi: () => apiMock,
}))

vi.mock('../hooks/useWebSocket', () => ({
  useWebSocket: () => ({ connectionState: 'open' }),
}))

vi.mock('../hooks/apiClient', () => ({
  apiFetch: apiFetchMock,
  hasDesktopApiCapability: () => hasDesktopApiCapabilityMock(),
}))

vi.mock('../utils/fileUtils', () => ({
  downloadBlob: downloadBlobMock,
}))

vi.mock('../desktop/desktopFiles', () => ({
  saveApiResourceViaBridge: (...args: unknown[]) => saveApiResourceViaBridgeMock(...args),
  startDesktopBrowserDownload: (...args: unknown[]) => startDesktopBrowserDownloadMock(...args),
}))

vi.mock('./BrowserReplayProgress', () => ({
  default: ({ replaySessionId, onApplySuggestion, onComplete, onProgress }: { replaySessionId: string; onApplySuggestion?: (suggestion: any) => void; onComplete?: (report: any, events: any[]) => void; onProgress?: (progress: { steps: number; lastError?: string }) => void }) => (
    <div data-testid="replay-progress">
      <span>Replay {replaySessionId}</span>
      <button type="button" onClick={() => onProgress?.({ steps: 2, lastError: 'skipped: the site refused the page: https://shop.example/ answered HTTP 403 ("Access Denied")' })}>
        Report Replay Progress
      </button>
      <button
        type="button"
        onClick={() => onApplySuggestion?.({ id: 'repair-unsupported', title: 'Patch wait', description: 'Change timeout', draft_patch_type: 'update_timeout', fields: {} })}
      >
        Apply Unsupported Repair
      </button>
      <button
        type="button"
        onClick={() => onApplySuggestion?.({ id: 'repair-promote', title: 'Promote selector', description: 'Use fallback', draft_patch_type: 'promote_selector', fields: { selector: '#signin-btn', recorder_step_seq: 2 } })}
      >
        Promote Replay Selector
      </button>
      <button
        type="button"
        onClick={() => onComplete?.({ success: true, events: [] }, [])}
      >
        Complete Replay
      </button>
      <button
        type="button"
        onClick={() => onComplete?.({
          success: false,
          events: [
            { action_name: 'Open home', action_type: 'browser_navigate', success: false, error_message: 'the site refused the page: https://shop.example/ answered HTTP 403 ("Access Denied")' },
            { action_name: 'Click', action_type: 'browser_click', success: false, error_message: 'skipped: the site refused the page' },
          ],
        }, [])}
      >
        Fail Replay
      </button>
    </div>
  ),
}))

const recordingSession = {
  id: 'brec-1',
  name: 'Checkout Flow',
  status: 'recording',
  start_url: 'https://shop.example/login',
  capture_har: true,
  started_at: '2026-05-12T20:00:00Z',
  current_url: 'https://shop.example/cart',
  step_count: 2,
  navigation_count: 2,
  network_request_count: 14,
  websocket_count: 1,
  warning_count: 0,
  har_available: false,
  steps: [
    { seq: 1, kind: 'fill', masked: true, timestamp: '2026-05-12T20:00:01Z', url: 'https://shop.example/login' },
    { seq: 2, kind: 'click', value: '', title: 'Sign in', timestamp: '2026-05-12T20:00:02Z', url: 'https://shop.example/login' },
  ],
}

const stoppedSession = {
  ...recordingSession,
  status: 'stopped',
  stop_reason: 'requested',
  har_available: true,
  warnings: ['step 1 filled a password input; the value was masked at capture — Provide it at runtime as {{env.PW}}'],
}

const forceStoppedSession = {
  ...stoppedSession,
  stop_reason: 'forced',
  warnings: ['graceful stop did not finish; force-finished recording and preserved captured browser steps'],
}

const stoppingSession = {
  ...recordingSession,
  status: 'stopping',
}

const salesforceStoppedSession = {
  ...stoppedSession,
  start_url: 'https://acme.my.salesforce.com/lightning/setup',
  current_url: 'https://acme.lightning.force.com/lightning/page/home',
  warnings: ['Salesforce traffic detected; use /api/v1/scripts/import/salesforce for the native HTTP draft.'],
}

const credentialScript = {
  name: 'Checkout Flow',
  protocol: 'browser',
  project_id: 'project-1',
  config: { http: { auth: { password: '[REDACTED]' } } },
  actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/login' }],
}

const credentialRequirement = {
  id: 'credential-password',
  path: '/config/http/auth/password',
  occurrence: 0,
  label: 'Password',
  context: 'Script configuration',
  suggested_name: 'LOGIN_PASSWORD',
  script_index: 0,
  script_name: 'Checkout Flow',
}

function credentialPreviewResult() {
  return {
    scripts: [credentialScript],
    script: credentialScript,
    warnings: [],
    unsupported_elements: [],
    assumptions: [],
    review_sections: [],
    repair_suggestions: [],
    correlations: [],
    stats: {},
    summary: {},
    parameterization: { suggestions: [], summary: { total: 0 } },
    secret_binding_requirements: [credentialRequirement],
  }
}

describe('BrowserRecorderControlPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    sessionStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiFetchMock.mockResolvedValue({
      ok: true,
      blob: vi.fn().mockResolvedValue(new Blob(['{"log":{}}'])),
    })
    apiMock.getBrowserRecording.mockResolvedValue({ session: recordingSession })
    apiMock.getRawBrowserRecording.mockRejectedValue(Object.assign(new Error('raw view forbidden'), { status: 403 }))
    apiMock.stopBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.forceStopBrowserRecording.mockResolvedValue({ session: forceStoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: { name: 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate' }, { name: 'Fill' }] },
      warnings: ['masked password'],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 3 } },
    })
    apiMock.convertBrowserRecording.mockResolvedValue({
      script: {
        id: 'script-9',
        name: 'Checkout Flow',
        protocol: 'browser',
        version: '1',
        created_at: '2026-05-12T20:10:00Z',
        script: { name: 'Checkout Flow', protocol: 'browser', actions: [] },
      },
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: any[]) => ({
      script: scripts[0],
      scripts,
      warnings: [],
      stats: {},
    }))
    apiMock.setBrowserRecordingSection.mockImplementation(async (_id: string, section: string) => ({ session: { ...recordingSession, section } }))
    apiMock.setBrowserRecordingPickMode.mockImplementation(async (_id: string, on: boolean) => ({ session: { ...recordingSession, picking: on } }))
    apiMock.deleteLastBrowserRecordingStep.mockResolvedValue({ session: recordingSession })
    apiMock.updateBrowserRecordingStep.mockResolvedValue({ session: recordingSession })
    apiMock.suggestBrowserRecordingTransactions.mockResolvedValue({ suggestions: [] })
    apiMock.verifyBrowserRecording.mockResolvedValue({ replay_session_id: 'replay-1', replay_session: {}, warnings: [] })
    apiMock.exportBrowserRecording.mockResolvedValue({
      ok: true,
      blob: vi.fn().mockResolvedValue(new Blob(['{"log":{}}'])),
    })
    apiMock.importSalesforce.mockResolvedValue({
      scripts: [],
      script: {
        name: 'Checkout Flow Salesforce HTTP',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [{ name: 'Aura Bootstrap', type: 'request', method: 'POST', target: '/aura' }],
      },
      warnings: ['Review Salesforce correlation extractors before approval.'],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: { converted_actions: 1 },
      summary: {
        salesforce_review: {
          detected: true,
          har_match_coverage: { har_provided: true, imported_requests: 1, matched_requests: 1, coverage_pct: 100 },
        },
      },
    })
    apiMock.createScript.mockResolvedValue({
      id: 'script-remote-1',
      name: 'Checkout Flow',
      protocol: 'browser',
      version: '1',
      created_at: '2026-05-12T20:10:00Z',
      script: { name: 'Checkout Flow', protocol: 'browser', actions: [] },
    })
    apiMock.commitGenericImportBatch.mockImplementation(async ({ scripts }: { scripts: any[] }) => ({
      count: scripts.length,
      scripts: scripts.map((script, index) => ({
        id: `script-remote-${index + 1}`,
        name: script.name,
        protocol: script.protocol,
        version: '1',
        created_at: '2026-05-12T20:10:00Z',
        script: { ...script, actions: [] },
      })),
    }))
    apiMock.updateScript.mockImplementation(async (id: string, script: any) => ({
      id,
      name: script.name,
      protocol: script.protocol,
      version: '2',
      script,
    }))
    apiMock.deleteScript.mockResolvedValue({ deleted: 'script-remote-1' })
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: _projectId,
      capabilities: {
        provider: 'database_encrypted',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
      secrets: names.map(name => ({ name, configured: false })),
    }))
    apiMock.createProjectSecrets.mockResolvedValue({ secrets: [], count: 0 })
    apiMock.migrateImportSecrets.mockResolvedValue({ secrets: [], count: 0 })
    apiMock.discardImportSecretSession.mockResolvedValue(undefined)
    apiMock.browserRecorderBridge = null
    apiMock.browserRecorderRequestScope = 'api:http://controller.test'
    saveApiResourceViaBridgeMock.mockResolvedValue('unavailable')
    startDesktopBrowserDownloadMock.mockResolvedValue(undefined)
    hasDesktopApiCapabilityMock.mockReturnValue(false)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  async function renderPanel(props: Partial<Parameters<typeof BrowserRecorderControlPanel>[0]> = {}) {
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-1" {...props} />)
    })
    await flushPromises()
  }

  function clickButton(label: string) {
    const button = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes(label))
    expect(button, `button "${label}"`).toBeDefined()
    return act(async () => {
      button!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
  }

  async function openReviewTab(label: string) {
    const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes(label))
    expect(tab, `tab "${label}"`).toBeDefined()
    await act(async () => {
      tab!.click()
    })
    expect(tab!.getAttribute('aria-selected')).toBe('true')
    const panelId = tab!.getAttribute('aria-controls')
    if (panelId) {
      const panel = document.getElementById(panelId)
      expect(panel, `panel #${panelId}`).not.toBeNull()
      expect(panel!.hidden).toBe(false)
    }
    return tab!
  }

  async function setInputValue(input: HTMLInputElement, value: string) {
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }

  it('shows live agent-reported environment and retains browser and HTTP receipts in scoped output reviews', async () => {
    const environment = { version: 1, observation_source: 'local_recorder', engine: 'chromium', device_profile: 'ipad_air', profile_browser_family: 'webkit', emulated: true, applied_context: { mobile: true, has_touch: true }, physical_device_qualification: 'unverified' }
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'not-rendered' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, recording_environment: environment } })
    const metadata = { import: { preserved: { recording_environment: { ...environment, observation_source: 'agent_reported' } } } }
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({ scripts: [{ name: 'Browser', protocol: 'browser', config: { browser: { engine: 'webkit' } }, actions: [], metadata }, { name: 'HTTP', protocol: 'http', config: {}, actions: [], metadata }], warnings: [], stats: {} })
    await renderPanel()
    expect(container.querySelector('[aria-label="Recording environment"]')!.textContent).toContain('Recording agent reported')
    await clickButton('Preview conversion')
    const browser = container.querySelector('[aria-label="Output 1: Browser"]')!
    const http = container.querySelector('[aria-label="Output 2: HTTP"]')!
    expect(browser.querySelector('[aria-label="Recording environment"]')!.textContent).toContain('differs')
    expect(http.querySelector('[aria-label="Recording environment"]')).toBeNull()
    expect(container.textContent).not.toContain('not-rendered')
  })

  it('lists the HTTP output correlations from either converter in the preview', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    const browserScript = { name: 'Browser', protocol: 'browser', config: {}, actions: [] }
    const httpScript = { name: 'HTTP', protocol: 'http', config: {}, actions: [] }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      scripts: [browserScript, httpScript], http_script: httpScript, warnings: [], stats: {},
      correlations: [
        { name: 'corr_csrf_token', found_in_step: 1, used_in_steps: [2, 4], pre_applied: true },
        { name: 'corr_session', found_in_seq: 3, used_in_seqs: [5], review_action: 'manual_value_replacement_required' },
      ],
    })
    await renderPanel()
    await clickButton('Preview conversion')
    const http = container.querySelector('[aria-label="Output 2: HTTP"]')!
    expect(http.textContent).toContain('Correlations: 1 applied, 1 to review')
    const items = Array.from(http.querySelectorAll('[aria-label="Correlations"] li')).map(item => item.textContent)
    expect(items).toEqual([
      '{{var.corr_csrf_token}} · Applied · from request 1 · used in 2, 4',
      '{{var.corr_session}} · Not applied · needs review · from request 3 · used in 5',
    ])
    expect(container.querySelector('[aria-label="Output 1: Browser"]')!.textContent).not.toContain('Correlations')

    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      scripts: [browserScript, httpScript], http_script: httpScript, warnings: [], stats: {}, correlations: [],
    })
    await clickButton('Preview conversion')
    expect(container.querySelector('[aria-label="Output 2: HTTP"]')!.textContent).toContain('Correlations: None detected')
  })

  it('shows a running verification\'s progress and latest error beside the output it verifies', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    const browserScript = { name: 'Browser', protocol: 'browser', config: {}, actions: [{ type: 'browser_navigate' }, { type: 'browser_click' }, { type: 'browser_click' }] }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({ scripts: [browserScript], warnings: [], stats: {} })
    await renderPanel()
    await clickButton('Preview conversion')
    const output = () => Array.from(container.querySelectorAll('[aria-label="Output 1: Browser"] [role="status"]'))
      .map(status => status.textContent)
      .find(text => /^(Unverified|Verif)/.test(text || ''))
    expect(output()).toBe('Unverified draft')

    await clickButton('Verify output 1')
    expect(output()).toBe('Verifying — starting the replay')
    await clickButton('Report Replay Progress')
    expect(output()).toBe('Verifying — step 2 of 3 done. Last error: skipped: the site refused the page: https://shop.example/ answered HTTP 403 ("Access Denied")')
    await clickButton('Complete Replay')
    expect(output()).toBe('Verification passed for this conversion')
  })

  it('invalidates current conversion verification when an in-flight refresh returns changed receipt observations', async () => {
    vi.useFakeTimers()
    try {
      const environment = { version: 1, observation_source: 'local_recorder', engine: 'chromium', emulated: false, physical_device_qualification: 'unverified' }
      let finishRefresh!: (value: unknown) => void
      apiMock.getBrowserRecording.mockResolvedValueOnce({ session: { ...recordingSession, recording_environment: environment } }).mockImplementationOnce(() => new Promise(resolve => { finishRefresh = resolve }))
      apiMock.stopBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, recording_environment: environment } })
      await renderPanel()
      await act(async () => { await vi.advanceTimersByTimeAsync(1600) })
      expect(finishRefresh).toBeDefined()
      await clickButton('Stop recording')
      await clickButton('Preview conversion')
      await clickButton('Verify output 1')
      await clickButton('Complete Replay')
      expect(container.textContent).toContain('Verification passed for this conversion')
      await act(async () => { finishRefresh({ session: { ...stoppedSession, recording_environment: { ...environment, engine: 'firefox' } } }); await Promise.resolve() })
      expect(container.textContent).not.toContain('Verification passed for this conversion')
      expect(container.textContent).toContain('Previous recording verification')
      expect(container.textContent).toContain('Conversion changed')
    } finally { vi.useRealTimers() }
  })

  it('keeps an operator rename through a late refresh that changes the recording environment, and saves it', async () => {
    vi.useFakeTimers()
    try {
      const environment = { version: 1, observation_source: 'local_recorder', engine: 'chromium', emulated: false, physical_device_qualification: 'unverified' }
      let finishRefresh!: (value: unknown) => void
      apiMock.getBrowserRecording.mockResolvedValueOnce({ session: { ...recordingSession, recording_environment: environment } }).mockImplementationOnce(() => new Promise(resolve => { finishRefresh = resolve }))
      apiMock.stopBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, recording_environment: environment } })
      await renderPanel()
      await act(async () => { await vi.advanceTimersByTimeAsync(1600) })
      expect(finishRefresh).toBeDefined()
      await clickButton('Stop recording')
      await clickButton('Preview conversion')
      const name = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
      await setInputValue(name, 'Operator checkout')

      await act(async () => { finishRefresh({ session: { ...stoppedSession, recording_environment: { ...environment, engine: 'firefox' } } }); await Promise.resolve() })
      expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.value).toBe('Operator checkout')
      expect(container.querySelector('[aria-label="Output 1: Operator checkout"]')).not.toBeNull()

      // The changed recording makes the preview stale: Save converts again
      // with the operator's name rather than the session's.
      await clickButton('Save unverified draft')
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      expect(apiMock.previewBrowserRecordingConversion).toHaveBeenLastCalledWith('brec-1', expect.objectContaining({ name: 'Operator checkout' }))
      expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Operator checkout' }))
    } finally { vi.useRealTimers() }
  })

  it('asks before leaving an unsaved recording review and lets a saved one go', async () => {
    const leave = vi.fn()
    function Leave() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave recording</button>
    }
    const prompt = 'Recording review has work that is not saved yet'
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await act(async () => {
      root.render(<NavigationGuardProvider><Leave /><BrowserRecorderControlPanel sessionId="brec-1" /></NavigationGuardProvider>)
    })
    await flushPromises()
    await clickButton('Leave recording')
    expect(leave).toHaveBeenCalledTimes(1)

    await clickButton('Preview conversion')
    await clickButton('Leave recording')
    expect(leave).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain(prompt)
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Keep editing')?.click()
    })
    expect(document.body.textContent).not.toContain(prompt)

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    await clickButton('Leave recording')
    expect(leave).toHaveBeenCalledTimes(2)

    // A new conversion after the save is unsaved again.
    await clickButton('Preview conversion')
    await clickButton('Leave recording')
    expect(leave).toHaveBeenCalledTimes(2)
    expect(document.body.textContent).toContain(prompt)
  })

  it('renders the live session with step feed, counts, and masked indicator', async () => {
    await renderPanel()

    expect(container.textContent).toContain('Checkout Flow')
    expect(container.textContent).toContain('Recording')
    expect(container.textContent).toContain('https://shop.example/cart')
    expect(container.textContent).toContain('Live steps')
    // Masked fill never shows a value, only the masked badge.
    expect(container.textContent).toContain('masked')
    expect(container.textContent).not.toContain('hunter2')
    // No conversion controls while recording.
    expect(container.textContent).not.toContain('Save unverified draft')
    expect(apiMock.getRawBrowserRecording).not.toHaveBeenCalled()
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith('brec-1')
  })

  it.each([
    [false, 'Not recorded'],
    [true, 'Recorded'],
  ] as const)('shows whether this recording records hovers (capture_hovers %s)', async (captureHovers, want) => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...recordingSession, capture_hovers: captureHovers } })
    await renderPanel()
    const stat = Array.from(container.querySelectorAll('.rec-stat')).find(el => el.textContent?.includes('Hovers'))
    expect(stat?.querySelector('.rec-stat-value')?.textContent).toBe(want)
  })

  it.each([
    ['recording', undefined, false, 'Capturing', undefined],
    ['stopping', { phase: 'exporting', writer_completed: false }, false, 'Finalizing', undefined],
    ['stopping', { phase: 'processing', writer_completed: true }, false, 'Finalizing', undefined],
    ['stopping', { phase: 'unavailable', reason: 'export_budget_exhausted', writer_completed: true }, false, 'Unavailable', 'time budget'],
    ['stopped', { phase: 'unavailable', reason: 'processing_budget_exhausted', writer_completed: true }, false, 'Unavailable', 'could not be processed'],
    ['stopped', { phase: 'unavailable', reason: 'writer_not_confirmed', writer_completed: false }, false, 'Unavailable', 'could not be confirmed stopped'],
    ['stopped', undefined, false, 'Unavailable', 'see the warnings'],
    ['stopped', { phase: 'complete', writer_completed: true }, true, 'Ready', undefined],
  ] as const)('labels the HAR stat for a %s session (%j)', async (status, finalization, available, want, titleHas) => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: {
      ...recordingSession, status, capture_har: true, har_available: available, har_finalization: finalization,
    } })
    await renderPanel()
    const stat = Array.from(container.querySelectorAll('.rec-stat')).find(el => el.querySelector('.rec-stat-label')?.textContent === 'HAR')
    expect(stat?.querySelector('.rec-stat-value')?.textContent).toBe(want)
    if (titleHas) expect(stat?.getAttribute('title')).toContain(titleHas)
    else expect(stat?.hasAttribute('title')).toBe(false)
  })

  it('keeps checking a force-finished recording for a HAR its graceful stop finishes late', async () => {
    vi.useFakeTimers()
    try {
      const forced = { ...stoppedSession, stop_reason: 'forced', capture_har: true, har_available: false,
        har_finalization: { phase: 'unavailable', reason: 'force_stopped', writer_completed: true } }
      apiMock.getBrowserRecording.mockResolvedValueOnce({ session: forced })
        .mockResolvedValue({ session: { ...forced, har_available: true, har_finalization: { phase: 'complete', writer_completed: true } } })
      await renderPanel()
      const harValue = () => Array.from(container.querySelectorAll('.rec-stat')).find(el => el.querySelector('.rec-stat-label')?.textContent === 'HAR')?.querySelector('.rec-stat-value')?.textContent
      expect(harValue()).toBe('Unavailable')
      await act(async () => { await vi.advanceTimersByTimeAsync(3100) })
      expect(harValue()).toBe('Ready')
      const calls = apiMock.getBrowserRecording.mock.calls.length
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
      expect(apiMock.getBrowserRecording.mock.calls.length).toBe(calls)
    } finally { vi.useRealTimers() }
  })

  it('says nothing about hovers for an older controller that does not report them', async () => {
    // recordingSession has no capture_hovers, as an older controller sends it.
    await renderPanel()
    expect(Array.from(container.querySelectorAll('.rec-stat-label')).some(el => el.textContent === 'Hovers')).toBe(false)
  })

  it('loads retained step thumbnails only after an explicit authorized request', async () => {
    const thumbnail = 'data:image/jpeg;base64,dGh1bWJuYWls'
    apiMock.getRawBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        steps: [{ ...recordingSession.steps[1], thumbnail }],
      },
    })

    await renderPanel()

    expect(apiMock.getRawBrowserRecording).not.toHaveBeenCalled()
    expect(container.querySelector('.brp-step-thumbnail')).toBeNull()
    await clickButton('Load thumbnails')

    expect(container.querySelector<HTMLImageElement>('.brp-step-thumbnail')?.src).toBe(thumbnail)
    expect(apiMock.getRawBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.getRawBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith('brec-1')
  })

  it('keeps live polling on the disclosure-safe session endpoint', async () => {
    vi.useFakeTimers()
    try {
      await renderPanel()
      apiMock.getBrowserRecording.mockClear()
      apiMock.getRawBrowserRecording.mockClear()

      await act(async () => {
        vi.advanceTimersByTime(3_100)
        await Promise.resolve()
        await Promise.resolve()
      })

      expect(apiMock.getBrowserRecording).toHaveBeenCalled()
      expect(apiMock.getRawBrowserRecording).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })

  it('ignores a late response from the previously selected recording session', async () => {
    let resolveFirst!: (value: { session: typeof recordingSession }) => void
    const firstRequest = new Promise<{ session: typeof recordingSession }>(resolve => {
      resolveFirst = resolve
    })
    const secondSession = {
      ...recordingSession,
      id: 'brec-2',
      name: 'Second Recording',
      current_url: 'https://second.example.test/',
    }
    apiMock.getBrowserRecording
      .mockImplementationOnce(() => firstRequest)
      .mockResolvedValueOnce({ session: secondSession })

    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-1" />)
      await Promise.resolve()
    })
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" />)
    })
    await flushPromises()

    expect(apiMock.getBrowserRecording).toHaveBeenCalledWith('brec-2')
    expect(container.textContent).toContain('Second Recording')

    await act(async () => {
      resolveFirst({ session: recordingSession })
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Second Recording')
    expect(container.textContent).not.toContain('Checkout Flow')
  })

  it('starts a fresh refresh and ignores the old response when the recorder API origin changes', async () => {
    let resolveOld!: (value: { session: typeof recordingSession }) => void
    const oldRequest = new Promise<{ session: typeof recordingSession }>(resolve => {
      resolveOld = resolve
    })
    const newOriginSession = {
      ...recordingSession,
      name: 'Local Bridge Recording',
      current_url: 'https://bridge.example.test/',
    }
    apiMock.getBrowserRecording
      .mockImplementationOnce(() => oldRequest)
      .mockResolvedValueOnce({ session: newOriginSession })

    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-1" />)
      await Promise.resolve()
    })
    apiMock.browserRecorderRequestScope = 'bridge:http://127.0.0.1:8765:bridge-session-2'
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-1" />)
    })
    await flushPromises()

    expect(apiMock.getBrowserRecording).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('Local Bridge Recording')

    await act(async () => {
      resolveOld({ session: recordingSession })
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Local Bridge Recording')
    expect(container.textContent).not.toContain('Checkout Flow')
  })

  it('ignores late suggestions and action results from the previously selected session', async () => {
    let resolveSuggestions!: (value: { suggestions: Array<{ name: string; at_step_seq: number; url: string }> }) => void
    let resolveStop!: (value: { session: typeof stoppedSession }) => void
    const suggestionsRequest = new Promise<{ suggestions: Array<{ name: string; at_step_seq: number; url: string }> }>(resolve => {
      resolveSuggestions = resolve
    })
    const stopRequest = new Promise<{ session: typeof stoppedSession }>(resolve => {
      resolveStop = resolve
    })
    const secondSession = {
      ...recordingSession,
      id: 'brec-2',
      name: 'Second Recording',
      navigation_count: 0,
      current_url: 'https://second.example.test/',
    }
    apiMock.getBrowserRecording
      .mockResolvedValueOnce({ session: recordingSession })
      .mockResolvedValueOnce({ session: secondSession })
    apiMock.suggestBrowserRecordingTransactions.mockImplementationOnce(() => suggestionsRequest)
    apiMock.stopBrowserRecording.mockImplementationOnce(() => stopRequest)

    await renderPanel()
    await clickButton('Stop recording')
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" />)
    })
    await flushPromises()

    await act(async () => {
      resolveSuggestions({ suggestions: [{ name: 'Old Cart', at_step_seq: 1, url: 'https://shop.example/cart' }] })
      resolveStop({ session: stoppedSession })
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Second Recording')
    expect(container.textContent).not.toContain('Old Cart')
    expect(container.textContent).not.toContain('Save as script')
  })

  it('caps the unfiltered live step feed at 25 rows', async () => {
    const steps = Array.from({ length: 30 }, (_, index) => ({
      seq: index + 1,
      kind: 'click',
      value: `step-${index + 1}`,
      title: `Step ${index + 1}`,
      timestamp: '2026-05-12T20:00:01Z',
      url: 'https://shop.example/login',
    }))
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        step_count: steps.length,
        steps,
      },
    })
    await renderPanel()

    expect(container.querySelectorAll('.rec-feed-item').length).toBe(25)
    expect(container.textContent).toContain('#30')
    expect(container.textContent).not.toContain('#5')
  })

  it('caps stopped step history until expanded and filters it with search', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        step_count: 30,
        steps: Array.from({ length: 30 }, (_, index) => ({
          seq: index + 1,
          kind: index === 0 ? 'fill' : 'click',
          value: index === 0 ? 'earliest-step' : `step-${index + 1}`,
          title: `Step ${index + 1}`,
          timestamp: '2026-05-12T20:00:01Z',
          url: 'https://shop.example/login',
        })),
      },
    })
    await renderPanel()

    const visibleStepNumbers = () => Array.from(container.querySelectorAll('.brp-step-seq')).map(node => node.textContent)
    expect(visibleStepNumbers()).toContain('#1')
    expect(visibleStepNumbers()).not.toContain('#30')
    expect(container.querySelectorAll('.rec-feed-item')).toHaveLength(25)
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Show all 30 steps')?.click()
    })
    expect(visibleStepNumbers()).toContain('#1')
    expect(container.querySelectorAll('.rec-feed-item')).toHaveLength(30)
    const search = container.querySelector<HTMLInputElement>('input[aria-label="Search recorded steps"]')
    expect(search).not.toBeNull()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(search, 'earliest-step')
      search!.dispatchEvent(new Event('input', { bubbles: true }))
    })

    expect(container.textContent).toContain('1 match')
    expect(container.textContent).toContain('earliest-step')
    expect(container.textContent).not.toContain('step-30')
  })

  it('renders long console and network annotations inside warning rows', async () => {
    const longIssue = 'https://api.shop.example/v1/cart/checkout/really-long-path-without-natural-breaks?trace=abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789 failed with ERR_CONNECTION_RESET'
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        annotation_count: 1,
        annotations: [
          { kind: 'request_failed', text: longIssue, timestamp: '2026-05-12T20:00:03Z' },
        ],
      },
    })

    await renderPanel({ standalone: true })

    const annotations = container.querySelector('[data-testid="recording-annotations"]')
    expect(annotations).not.toBeNull()
    const warning = annotations!.querySelector('.brp-warning')
    expect(warning).not.toBeNull()
    expect(warning!.textContent).toContain('[request]')
    expect(warning!.textContent).toContain(longIssue)
  })

  it('stops the recording and reveals conversion controls', async () => {
    await renderPanel()
    await clickButton('Stop recording')
    await flushPromises()

    expect(apiMock.stopBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('Stopped')
    expect(container.textContent).toContain('Save as script')
    expect(container.textContent).toContain('Save unverified draft')
    // The capture-time masking warning surfaces in the Diagnostics panel.
    const diagnosticsTab = await openReviewTab('Diagnostics')
    const diagnosticsPanel = document.getElementById(diagnosticsTab.getAttribute('aria-controls')!)
    expect(diagnosticsPanel).not.toBeNull()
    expect(diagnosticsPanel!.hidden).toBe(false)
    expect(diagnosticsPanel!.textContent).toContain('{{env.PW}}')
  })

  it('shows force finish when graceful stop is still finalizing', async () => {
    apiMock.stopBrowserRecording.mockResolvedValueOnce({ session: stoppingSession })
    await renderPanel()
    await clickButton('Stop recording')
    await flushPromises()

    expect(apiMock.stopBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('Stopping')
    expect(container.textContent).toContain('Stop requested')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.includes('Stop recording'))).toBe(false)
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.includes('Force finish'))).toBe(true)
  })

  it('force finishes a stuck browser recording while preserving captured steps', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppingSession })
    await renderPanel()
    await clickButton('Force finish')
    await flushPromises()

    expect(apiMock.forceStopBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('Force finished')
    expect(container.textContent).toContain('captured steps preserved')
    expect(container.textContent).toContain('graceful stop did not finish')
    expect(container.textContent).toContain('Save unverified draft')
  })

  it('previews the conversion with parameterization summary', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Checkout Flow' }))
    expect(container.textContent).toContain('0 init · 2 main · 0 teardown actions')
    expect(container.textContent).toContain('3 parameterization suggestions')
  })

  it('discards the superseded protected source session when previewing again', async () => {
    const session = { ...stoppedSession, project_id: 'project-1' }
    const first = {
      script: { name: 'Checkout Flow', project_id: 'project-1', protocol: 'browser', actions: [] },
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
      source_secret_session_id: 'source-session-old',
    }
    const second = {
      ...first,
      source_secret_session_id: 'source-session-new',
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session })
    apiMock.previewBrowserRecordingConversion
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(second)

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Preview conversion')
    await flushPromises()

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'source-session-old',
    })
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'source-session-new',
    })
  })

  it('applies preview parameterization to the browser script that is saved', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: {
        name: 'Checkout Flow',
        version: '1.0.0',
        protocol: 'browser',
        actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?order_id=42' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {},
      summary: {},
      parameterization: {
        suggestions: [{
          id: 'pz_browser_order',
          kind: 'data_param',
          var_name: 'order_id',
          replacement: '{{var.order_id}}',
          sample_value: '42',
          confidence: 0.9,
          rule_id: 'test.browser.order',
          rationale: 'Order id should vary by virtual user',
          auto_apply: true,
          high_risk: false,
          locations: [{ section: 'actions', action_index: 0, action_name: 'Open order', field: 'target' }],
        }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 1, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization.mockResolvedValueOnce({
      script: {
        name: 'Checkout Flow',
        version: '1.0.0',
        protocol: 'browser',
        actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?order_id={{var.order_id}}' }],
      },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_browser_order' }],
      applied_count: 1,
    })

    await renderPanel({ folderId: 'browser-script-folder' })
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Data & parameters')
    expect(container.querySelector('.brp-data-panel')?.textContent).toContain('Parameterization review — Checkout Flow (1)')
    await act(async () => {
      container.querySelector<HTMLButtonElement>('.brp-data-panel .paramize-review-header button')?.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    await vi.waitFor(() => expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1))
    await flushPromises()
    expect(container.querySelector('.brp-data-panel .paramize-applied-badge')?.textContent).toContain('Applied 1 change')
    expect(container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input')?.checked).toBe(true)
    await clickButton('Save unverified draft')
    await flushPromises()
    await vi.waitFor(() => expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1))

    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledWith(expect.objectContaining({
      selected_ids: ['pz_browser_order'],
    }))
    // Persistence goes through one server-side transaction. The UI sends only
    // the selected ID; no fallible post-commit update is needed.
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      folder_id: 'browser-script-folder',
      expected_script_count: 1,
      parameterization_selections: [{
        script_index: 0,
        selected_ids: ['pz_browser_order'],
      }],
    }))
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('reports nested save work through the composite busy callback', async () => {
    const busyChanges = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.convertBrowserRecording.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))

    await renderPanel({ onOperationBusyChange: busyChanges })
    await clickButton('Preview conversion')
    await flushPromises()
    busyChanges.mockClear()

    act(() => {
      const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Save unverified draft'))!
      save.click()
    })
    await vi.waitFor(() => expect(busyChanges).toHaveBeenCalledWith(true))

    await act(async () => {
      resolveSave({
        script: {
          id: 'saved-composite-busy',
          name: 'Checkout Flow',
          protocol: 'browser',
          version: '1',
          created_at: '2026-05-12T20:10:00Z',
          script: { name: 'Checkout Flow', protocol: 'browser', actions: [] },
        },
        warnings: [],
        stats: {},
      })
      await Promise.resolve()
    })
    await vi.waitFor(() => expect(busyChanges).toHaveBeenLastCalledWith(false))
  })

  it('scopes split-script parameterization and saves the updated target script', async () => {
    const first = {
      name: 'Checkout',
      version: '1.0.0',
      protocol: 'browser',
      actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?order_id=42' }],
    }
    const second = {
      name: 'Logout',
      version: '1.0.0',
      protocol: 'browser',
      actions: [{ name: 'Open session', type: 'navigate', target: 'https://shop.example/logout?session_id=99' }],
    }
    const checkoutSuggestion = {
      id: 'pz_checkout_order',
      kind: 'data_param',
      var_name: 'order_id',
      replacement: '{{var.order_id}}',
      sample_value: '42',
      confidence: 0.9,
      rule_id: 'test.browser.order',
      rationale: 'Order id should vary by virtual user',
      auto_apply: true,
      high_risk: false,
      script_name: 'Checkout',
      locations: [{ section: 'actions', action_index: 0, action_name: 'Open order', field: 'target' }],
    }
    const logoutSuggestion = {
      id: 'pz_logout_session',
      kind: 'data_param',
      var_name: 'session_id',
      replacement: '{{var.session_id}}',
      sample_value: '99',
      confidence: 0.9,
      rule_id: 'test.browser.session',
      rationale: 'Session id should vary by virtual user',
      auto_apply: true,
      high_risk: false,
      script_name: 'Logout',
      locations: [{ section: 'actions', action_index: 0, action_name: 'Open session', field: 'target' }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: first,
      scripts: [first, second],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [checkoutSuggestion, logoutSuggestion],
        summary: { total: 2, by_kind: { data_param: 2 }, auto_apply_count: 2, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
      },
    })
    const parameterizedSecond = {
      ...second,
      actions: [{ ...second.actions[0], target: 'https://shop.example/logout?session_id={{var.session_id}}' }],
    }
    apiMock.applyBrowserRecordingImportParameterization.mockResolvedValueOnce({
      script: parameterizedSecond,
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_logout_session' }],
      applied_count: 1,
    })
    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'saved-checkout', name: 'Checkout', protocol: 'browser', version: '1', script: first },
      scripts: [
        { id: 'saved-checkout', name: 'Checkout', protocol: 'browser', version: '1', script: first },
        { id: 'saved-logout', name: 'Logout', protocol: 'browser', version: '1', script: second },
      ],
      warnings: [],
      stats: {},
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    await openReviewTab('Data & parameters')
    const reviews = Array.from(container.querySelectorAll<HTMLElement>('.brp-data-panel .paramize-review'))
    expect(reviews).toHaveLength(2)
    expect(reviews[0].textContent).toContain('Checkout')
    expect(reviews[0].textContent).toContain('order_id')
    expect(reviews[0].textContent).not.toContain('session_id')
    expect(reviews[1].textContent).toContain('Logout')
    expect(reviews[1].textContent).toContain('session_id')
    expect(reviews[1].textContent).not.toContain('order_id')

    await act(async () => {
      reviews[1].querySelector<HTMLButtonElement>('.paramize-review-header button')?.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    await vi.waitFor(() => expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1))
    await clickButton('Save unverified draft')
    await flushPromises()
    await vi.waitFor(() => expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1))

    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledWith(expect.objectContaining({
      script: second,
      suggestions: [logoutSuggestion],
      selected_ids: ['pz_logout_session'],
    }))
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      expected_script_count: 2,
      parameterization_selections: [{
        script_index: 1,
        selected_ids: ['pz_logout_session'],
      }],
    }))
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('prompts for optional credentials and saves a configure-later reference', async () => {
    const onImported = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({
      script: {
        ...credentialScript,
        config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
      },
      secret_binding_requirements: [],
    })

    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await flushPromises()

    await openReviewTab('Credentials')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('Credential groups (1)')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('Configure later')
    expect(container.textContent).toContain('Save unverified draft · 1 secret to configure')
    expect(apiMock.createScript).not.toHaveBeenCalled()

    await clickButton('Save unverified draft · 1 secret to configure')
    await flushPromises()

    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledWith({
      script: credentialScript,
      script_index: 0,
      bindings: [{ requirement_id: 'credential-password', secret_name: 'LOGIN_PASSWORD' }],
    })
    // The server-side conversion endpoint persists the draft and applies the
    // same suggested reference; the kept suggestion needs no follow-up update.
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Checkout Flow' }))
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.updateScript).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-9' })] })
  })

  it('keeps a preservation-marked browser conversion runnable without applying empty bindings', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const preservedScript = {
      ...credentialScript,
      config: { http: { auth: { password: 'imported-runtime-password' } } },
      metadata: {
        import: {
          source: 'browser_recorder',
          preserved: { import_value_policy: 'preserve' },
        },
      },
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      ...credentialPreviewResult(),
      import_draft_expires_at: '2099-07-26T12:30:00Z',
      script: preservedScript,
      scripts: [preservedScript],
      secret_binding_requirements: [{
        ...credentialRequirement,
        destination_value_preserved: true,
      }],
    })

    await renderPanel({ onImported, onEdit })
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(container.textContent).toContain('Preserved in script')
    expect(container.textContent).toContain('0 bindings need setup')
    expect(container.textContent).not.toContain('1 secret to configure')

    expect(container.textContent).toContain('Save and open in Visual Editor')
    await clickButton('Save and open in Visual Editor')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).not.toHaveBeenCalled()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-9' })] })
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('live-disables credential and parameterization controls when a preserved browser draft expires', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-07-28T12:00:00Z'))
    try {
      const preservedScript = {
        ...credentialScript,
        config: { http: { auth: { password: 'operator-known-browser-password' } } },
        metadata: {
          import: {
            source: 'browser_recorder',
            preserved: { import_value_policy: 'preserve' },
          },
        },
      }
      apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
      apiMock.previewBrowserRecordingConversion.mockResolvedValue({
        ...credentialPreviewResult(),
        import_draft_expires_at: '2026-07-28T12:00:01Z',
        script: preservedScript,
        scripts: [preservedScript],
        secret_binding_requirements: [{
          ...credentialRequirement,
          destination_value_preserved: true,
        }],
        parameterization: {
          suggestions: [{
            id: 'expiring-order-id',
            kind: 'data_param',
            var_name: 'ORDER_ID',
            replacement: '{{param.ORDER_ID}}',
            sample_value: '123',
            confidence: 0.95,
            rule_id: 'test.browser.expiry',
            rationale: 'Order id should vary by virtual user',
            auto_apply: true,
            high_risk: false,
          }],
          summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 1, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
        },
      })

      await renderPanel({ onEdit: vi.fn() })
      await clickButton('Preview conversion')
      await flushPromises()

      const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Save unverified draft'))!
      const edit = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Save and open in Visual Editor'))!
      await openReviewTab('Data & parameters')
      const applyParameterization = container.querySelector<HTMLButtonElement>('.brp-data-panel .paramize-review-header button')!
      expect(applyParameterization.disabled).toBe(false)
      await openReviewTab('Credentials')
      const useProjectSecret = container.querySelector<HTMLInputElement>('.brp-credentials-panel input[id$="-project-secret"]')!
      expect(save.disabled).toBe(false)
      expect(edit.disabled).toBe(false)
      expect(useProjectSecret.disabled).toBe(false)
      expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('0 bindings need setup')

      await act(async () => {
        vi.advanceTimersByTime(1_011)
        await Promise.resolve()
      })

      expect(container.textContent).toContain('credential-preserving import draft has expired')
      expect(save.disabled).toBe(true)
      expect(edit.disabled).toBe(true)
      expect(applyParameterization.disabled).toBe(true)
      expect(useProjectSecret.disabled).toBe(true)
      expect(Array.from(container.querySelectorAll<HTMLInputElement | HTMLButtonElement>(
        '.brp-credentials-panel .secret-binding-review input, .brp-credentials-panel .secret-binding-review button',
      )).every(control => control.disabled)).toBe(true)
      const refreshPreview = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Preview conversion'))!
      expect(refreshPreview.disabled).toBe(false)

      await act(async () => {
        save.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        edit.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        applyParameterization.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        useProjectSecret.dispatchEvent(new Event('change', { bubbles: true }))
        await Promise.resolve()
      })
      expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
      expect(apiMock.applyBrowserRecordingSecretBindings).not.toHaveBeenCalled()
      expect(apiMock.applyBrowserRecordingImportParameterization).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })

  it('applies an unchanged suggested project-secret choice inside the headed save conversion', async () => {
    const onImported = vi.fn()
    const preservedScript = {
      ...credentialScript,
      config: { http: { auth: { password: 'captured-browser-password' } } },
      metadata: {
        import: {
          source: 'browser_recorder',
          preserved: { import_value_policy: 'preserve' },
        },
      },
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      ...credentialPreviewResult(),
      script: preservedScript,
      scripts: [preservedScript],
      secret_binding_requirements: [{
        ...credentialRequirement,
        destination_value_preserved: true,
      }],
    })
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({
      script: {
        ...preservedScript,
        config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
      },
      secret_binding_requirements: [],
    })

    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await flushPromises()
    await openReviewTab('Credentials')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('Preserved in script')

    await act(async () => {
      container.querySelector<HTMLInputElement>('.brp-credentials-panel input[id$="-project-secret"]')?.click()
      await Promise.resolve()
    })
    expect(container.textContent).toContain('Save unverified draft · 1 secret to configure')
    await clickButton('Save unverified draft · 1 secret to configure')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledWith({
      script: preservedScript,
      script_index: 0,
      bindings: [{ requirement_id: 'credential-password', secret_name: 'LOGIN_PASSWORD' }],
    })
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      secret_bindings: [{
        requirement_id: 'credential-password',
        secret_name: 'LOGIN_PASSWORD',
        script_index: 0,
      }],
    }))
    expect(apiMock.updateScript).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-9' })] })
  })

  it('stores an optional credential value before saving the prepared script', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({
      script: {
        ...credentialScript,
        config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
      },
      secret_binding_requirements: [],
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    const value = container.querySelector<HTMLInputElement>('input[aria-label="Secret value for LOGIN_PASSWORD"]')
    expect(value).not.toBeNull()
    await setInputValue(value!, 'entered-at-conversion')
    expect(container.textContent).toContain('Will be created')

    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.createProjectSecrets).toHaveBeenCalledWith('project-1', [{
      name: 'LOGIN_PASSWORD',
      value: 'entered-at-conversion',
    }])
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('explains durable project-secret recovery and reuses the configured value on headed save retry', async () => {
    const onImported = vi.fn()
    const safeScript = {
      ...credentialScript,
      config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValueOnce({
      script: safeScript,
      secret_binding_requirements: [],
    })
    apiMock.convertBrowserRecording
      .mockRejectedValueOnce(new Error('temporary headed script-store failure'))
      .mockResolvedValueOnce({
        script: {
          id: 'script-retry',
          name: 'Checkout Flow',
          protocol: 'browser',
          version: '1',
          created_at: '2026-05-12T20:10:00Z',
          script: safeScript,
        },
        warnings: [],
        stats: {},
      })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()

    await openReviewTab('Credentials')
    const valueInput = container.querySelector<HTMLInputElement>(
      '.brp-credentials-panel input[aria-label="Secret value for LOGIN_PASSWORD"]',
    )!
    await setInputValue(valueInput, 'write-only-browser-value')
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.createProjectSecrets).toHaveBeenCalledWith('project-1', [{
      name: 'LOGIN_PASSWORD',
      value: 'write-only-browser-value',
    }])
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain(
      'Project-secret values configured during this review remain in Project secrets independently of script saving',
    )
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('retrying this save reuses those configured values')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('applies to scripts, not external secret-store writes')
    expect(container.textContent).toContain('temporary headed script-store failure')

    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenCalledWith({
      scripts: [expect.objectContaining({ id: 'script-retry' })],
    })
  })

  it('applies credential references across every split conversion script', async () => {
    const first = { ...credentialScript, name: 'Checkout', actions: [{ name: 'Checkout', type: 'navigate', target: '/' }] }
    const second = { ...credentialScript, name: 'Logout', actions: [{ name: 'Logout', type: 'navigate', target: '/logout' }] }
    const requirements = [
      { ...credentialRequirement, id: 'checkout-secret', suggested_name: 'CHECKOUT_TOKEN', script_index: 0, script_name: 'Checkout' },
      { ...credentialRequirement, id: 'logout-secret', suggested_name: 'LOGOUT_TOKEN', script_index: 1, script_name: 'Logout' },
    ]
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      ...credentialPreviewResult(),
      script: first,
      scripts: [first, second],
      secret_binding_requirements: requirements,
    })
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({ script, script_index }: any) => ({
      script: { ...script, config: { token: `{{secret.${script_index === 0 ? 'CHECKOUT_TOKEN' : 'LOGOUT_TOKEN'}}}` } },
      secret_binding_requirements: [],
    }))
    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'saved-checkout', name: 'Checkout', protocol: 'browser', version: '1', script: first },
      scripts: [
        { id: 'saved-checkout', name: 'Checkout', protocol: 'browser', version: '1', script: first },
        { id: 'saved-logout', name: 'Logout', protocol: 'browser', version: '1', script: second },
      ],
      warnings: [],
      stats: {},
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Credentials')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('Credential groups (2)')
    expect(container.textContent).toContain('Save unverified draft · 2 secrets to configure')

    await clickButton('Save unverified draft · 2 secrets to configure')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(2)
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenNthCalledWith(1, expect.objectContaining({ script_index: 0 }))
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenNthCalledWith(2, expect.objectContaining({ script_index: 1 }))
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('submits split bridge scripts through one atomic batch and leaves no client-side cleanup path', async () => {
    const onImported = vi.fn()
    const first = { name: 'Checkout', protocol: 'browser', actions: [{ name: 'Checkout', type: 'navigate', target: '/' }] }
    const second = { name: 'Logout', protocol: 'browser', actions: [{ name: 'Logout', type: 'navigate', target: '/logout' }] }
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: first,
      scripts: [first, second],
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error('atomic batch rejected'))

    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [first, second],
      source_profile: 'browser_recorder',
      operation_id: expect.stringMatching(/^browser-import-/),
    }))
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.deleteScript).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()
    expect(container.textContent).toContain('atomic batch rejected')
  })

  it('reuses the bridge batch operation id after an ambiguous save failure', async () => {
    const first = { name: 'Checkout', protocol: 'browser', actions: [{ name: 'Checkout', type: 'navigate', target: '/' }] }
    const second = { name: 'Logout', protocol: 'browser', actions: [{ name: 'Logout', type: 'navigate', target: '/logout' }] }
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: first,
      scripts: [first, second],
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(new Error('connection reset after commit'))
      .mockResolvedValueOnce({
        count: 2,
        scripts: [
          { id: 'saved-checkout', name: first.name, protocol: first.protocol, script: first },
          { id: 'saved-logout', name: second.name, protocol: second.protocol, script: second },
        ],
      })

    await renderPanel()
    await clickButton('Save unverified draft')
    await flushPromises()
    const firstOperationID = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(firstOperationID)
    expect(container.textContent).toContain('Saved 2 scripts')
  })

  it('prepares deferred credential references before opening the visual editor', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({
      script: { ...credentialScript, config: { password: '{{secret.LOGIN_PASSWORD}}' } },
      secret_binding_requirements: [],
    })

    await renderPanel({ onEdit })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      config: { password: '{{secret.LOGIN_PASSWORD}}' },
    }))
  })

  it('does not open a stale credential-bound preview after the recording session changes', async () => {
    const onEdit = vi.fn()
    const firstSession = { ...stoppedSession, project_id: 'project-1' }
    const secondSession = {
      ...stoppedSession,
      id: 'brec-2',
      name: 'Second Recording',
      project_id: 'project-2',
    }
    let resolveBindings!: (value: any) => void
    const bindingRequest = new Promise<any>(resolve => {
      resolveBindings = resolve
    })
    apiMock.getBrowserRecording
      .mockResolvedValueOnce({ session: firstSession })
      .mockResolvedValueOnce({ session: secondSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockImplementationOnce(() => bindingRequest)

    await renderPanel({ onEdit })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledOnce()

    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" onEdit={onEdit} />)
    })
    await flushPromises()
    expect(container.textContent).toContain('Second Recording')

    await act(async () => {
      resolveBindings({
        script: { ...credentialScript, config: { password: '{{secret.LOGIN_PASSWORD}}' } },
        secret_binding_requirements: [],
      })
      await bindingRequest
    })
    await flushPromises()

    expect(onEdit).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Second Recording')
  })

  it('saves through the server-side conversion endpoint and notifies onImported', async () => {
    const onImported = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Checkout Flow' }))
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Checkout Flow' }))
    // createScript rejects headed-browser session ids server-side; the panel
    // must never fall back to it for embedded recordings.
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-9' })] })
    expect(container.textContent).toContain('saved to the script library')
  })

  it('asks before dismissing an unsaved recording review and dismisses a saved one directly', async () => {
    const onDismiss = vi.fn()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    try {
      apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
      await renderPanel({ onDismiss })
      await clickButton('Preview conversion')

      await clickButton('Dismiss')
      await flushPromises()
      expect(confirm).toHaveBeenCalledWith('Its unsaved conversion is discarded.')
      expect(onDismiss).not.toHaveBeenCalled()
      expect(container.querySelector('[aria-label="Output 1: Checkout Flow"]')).not.toBeNull()

      await clickButton('Save unverified draft')
      await flushPromises()
      confirm.mockClear()
      await clickButton('Dismiss')
      await flushPromises()
      expect(confirm).not.toHaveBeenCalled()
      expect(onDismiss).toHaveBeenCalledTimes(1)
    } finally { confirm.mockRestore() }
  })

  it('dismisses an unsaved recording review once the discard is confirmed', async () => {
    const onDismiss = vi.fn()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    try {
      apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
      await renderPanel({ onDismiss })
      await clickButton('Preview conversion')
      await clickButton('Dismiss')
      await flushPromises()
      expect(confirm).toHaveBeenCalledTimes(1)
      expect(onDismiss).toHaveBeenCalledTimes(1)
    } finally { confirm.mockRestore() }
  })

  it('prevents dismissing the panel while an atomic server save is in flight', async () => {
    const onDismiss = vi.fn()
    const onImported = vi.fn()
    let resolveSave!: (value: any) => void
    const saveRequest = new Promise<any>(resolve => {
      resolveSave = resolve
    })
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.convertBrowserRecording.mockImplementationOnce(() => saveRequest)

    await renderPanel({ onDismiss, onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()

    const dismiss = Array.from(container.querySelectorAll('button'))
      .find(button => button.textContent === 'Dismiss') as HTMLButtonElement
    expect(dismiss.disabled).toBe(true)
    await act(async () => {
      dismiss.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onDismiss).not.toHaveBeenCalled()

    await act(async () => {
      resolveSave({
        script: {
          id: 'script-atomic',
          name: 'Checkout Flow',
          protocol: 'browser',
          version: '1',
          script: { name: 'Checkout Flow', protocol: 'browser', actions: [] },
        },
        warnings: [],
        stats: {},
      })
      await saveRequest
    })
    await flushPromises()

    expect(onImported).toHaveBeenCalledWith({
      scripts: [expect.objectContaining({ id: 'script-atomic' })],
    })
    expect(dismiss.disabled).toBe(false)
  })

  it('publishes an atomic save non-navigating when the panel switches sessions before completion', async () => {
    const onImported = vi.fn()
    let resolveSave!: (value: unknown) => void
    const saveRequest = new Promise(resolve => {
      resolveSave = resolve
    })
    const secondSession = {
      ...stoppedSession,
      id: 'brec-2',
      name: 'Second Recording',
    }
    apiMock.getBrowserRecording
      .mockResolvedValueOnce({ session: stoppedSession })
      .mockResolvedValueOnce({ session: secondSession })
    apiMock.convertBrowserRecording.mockImplementationOnce(() => saveRequest)

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()

    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" onImported={onImported} />)
    })
    await flushPromises()

    await act(async () => {
      resolveSave({
        script: {
          id: 'script-late-session',
          name: 'Checkout Flow',
          protocol: 'browser',
          version: '1',
          script: { name: 'Checkout Flow', protocol: 'browser', actions: [] },
        },
        warnings: [],
        stats: {},
      })
      await saveRequest
    })
    await flushPromises()

    expect(onImported).toHaveBeenCalledWith({
      scripts: [expect.objectContaining({ id: 'script-late-session' })],
      stayInImportReview: true,
    })
    expect(container.textContent).toContain('Second Recording')
  })

  it('does not use a fallible follow-up update for reviewed parameterization', async () => {
    const onImported = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: {
        name: 'Checkout Flow',
        version: '1.0.0',
        protocol: 'browser',
        actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?order_id=42' }],
      },
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_browser_order',
          kind: 'data_param',
          var_name: 'order_id',
          replacement: '{{var.order_id}}',
          sample_value: '42',
          confidence: 0.9,
          rule_id: 'test.browser.order',
          rationale: 'Order id should vary by virtual user',
          auto_apply: true,
          high_risk: false,
          locations: [{ section: 'actions', action_index: 0, action_name: 'Open order', field: 'target' }],
        }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 1, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization.mockResolvedValueOnce({
      script: {
        name: 'Checkout Flow',
        version: '1.0.0',
        protocol: 'browser',
        actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?order_id={{var.order_id}}' }],
      },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_browser_order' }],
      applied_count: 1,
    })
    apiMock.updateScript.mockRejectedValueOnce(new Error('update denied'))

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Data & parameters')
    await act(async () => {
      container.querySelector<HTMLButtonElement>('.brp-data-panel .paramize-review-header button')?.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    await vi.waitFor(() => expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1))
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      expected_script_count: 1,
      parameterization_selections: [{
        script_index: 0,
        selected_ids: ['pz_browser_order'],
      }],
    }))
    expect(apiMock.updateScript).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-9' })] })
  })

  it('opens the previewed script in the visual editor', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel({ onEdit })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Open in Visual Editor')

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Checkout Flow', protocol: 'browser' }))
  })

  it('downloads the side-car HAR when available', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(saveApiResourceViaBridgeMock).toHaveBeenCalledWith(
      '/api/v1/browser-recorder/sessions/brec-1/export?format=har',
      'checkout-flow.har',
    )
    expect(apiMock.exportBrowserRecording).toHaveBeenCalledWith('brec-1', 'har')
    expect(downloadBlobMock).toHaveBeenCalledWith(expect.any(Blob), 'checkout-flow.har')
  })

  it('does not report a cancelled Blob save as a downloaded HAR', async () => {
    downloadBlobMock.mockResolvedValue('cancelled')
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(downloadBlobMock).toHaveBeenCalledWith(expect.any(Blob), 'checkout-flow.har')
    expect(container.textContent).not.toContain('Side-car HAR downloaded')
  })

  it('streams embedded browser-recorder HAR exports through the native desktop bridge', async () => {
    saveApiResourceViaBridgeMock.mockResolvedValue('saved')
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(saveApiResourceViaBridgeMock).toHaveBeenCalledWith(
      '/api/v1/browser-recorder/sessions/brec-1/export?format=har',
      'checkout-flow.har',
    )
    expect(apiMock.exportBrowserRecording).not.toHaveBeenCalled()
    expect(downloadBlobMock).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Side-car HAR downloaded')
  })

  it('streams embedded HAR exports without Blob buffering in the desktop bootstrap browser', async () => {
    hasDesktopApiCapabilityMock.mockReturnValue(true)
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(startDesktopBrowserDownloadMock).toHaveBeenCalledWith(
      '/api/v1/browser-recorder/sessions/brec-1/export?format=har',
      'checkout-flow.har',
    )
    expect(apiMock.exportBrowserRecording).not.toHaveBeenCalled()
    expect(downloadBlobMock).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Side-car HAR download request opened')
  })

  it('treats a cancelled native HAR save as cancellation, not success', async () => {
    saveApiResourceViaBridgeMock.mockResolvedValue('cancelled')
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(apiMock.exportBrowserRecording).not.toHaveBeenCalled()
    expect(downloadBlobMock).not.toHaveBeenCalled()
    expect(container.textContent).not.toContain('Side-car HAR downloaded')
  })

  it('keeps remote recording-agent HAR exports on their authenticated bridge', async () => {
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Download HAR')
    await flushPromises()

    expect(saveApiResourceViaBridgeMock).not.toHaveBeenCalled()
    expect(apiMock.exportBrowserRecording).toHaveBeenCalledWith('brec-1', 'har')
    expect(downloadBlobMock).toHaveBeenCalledWith(expect.any(Blob), 'checkout-flow.har')
  })

  it('saves a recording into the folder the studio is showing', async () => {
    // Recorder saves previously passed no folder at all, so a recording made
    // while a folder was open landed at the project root -- the same defect the
    // import surfaces had. Standalone popup mode still has no folder context and
    // correctly keeps passing null.
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })
    apiMock.createScript.mockResolvedValue({
      id: 'script-salesforce-1',
      name: 'Checkout Flow Salesforce HTTP',
      protocol: 'http',
      version: '1.0.0',
      created_at: '2026-05-12T20:10:00Z',
      script: { name: 'Checkout Flow Salesforce HTTP', protocol: 'http', actions: [] },
    })

    await renderPanel({ folderId: 'folder-9' })

    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      folder_id: 'folder-9',
      source_profile: 'salesforce',
      scripts: [expect.objectContaining({ name: 'Checkout Flow Salesforce HTTP' })],
    }))
  })

  it('reviews Salesforce-family HAR traffic as a native HTTP draft', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })
    apiMock.createScript.mockResolvedValue({
      id: 'script-salesforce-1',
      name: 'Checkout Flow Salesforce HTTP',
      protocol: 'http',
      version: '1.0.0',
      created_at: '2026-05-12T20:10:00Z',
      script: { name: 'Checkout Flow Salesforce HTTP', protocol: 'http', actions: [] },
    })

    await renderPanel({ onEdit, onImported })

    expect(container.textContent).toContain('Review Salesforce HTTP draft')

    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    expect(apiMock.exportBrowserRecording).toHaveBeenCalledWith('brec-1', 'har')
    expect(apiMock.importSalesforce).toHaveBeenCalledWith(expect.any(File), expect.objectContaining({
      name: 'Checkout Flow',
    }))
    expect(container.textContent).toContain('Salesforce HTTP draft: 1 actions')
    expect(container.textContent).toContain('100% HAR coverage')
    expect(container.textContent).toContain('Review Salesforce correlation extractors before approval.')

    await clickButton('Open Salesforce draft')
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Checkout Flow Salesforce HTTP', protocol: 'http' }))

    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      folder_id: null,
      source_profile: 'salesforce',
      scripts: [expect.objectContaining({ name: 'Checkout Flow Salesforce HTTP' })],
    }))
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-remote-1' })] })
  })

  it('uses the deferred credential flow for Salesforce drafts before edit and save', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const salesforceScript = {
      name: 'Salesforce Login',
      protocol: 'http',
      project_id: 'project-1',
      config: { http: { auth: { token: '[REDACTED]' } } },
      actions: [{ name: 'Aura', type: 'request', target: '/aura' }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...salesforceStoppedSession, project_id: 'project-1' } })
    apiMock.importSalesforce.mockResolvedValue({
      ...credentialPreviewResult(),
      script: salesforceScript,
      scripts: [salesforceScript],
      secret_binding_requirements: [{
        ...credentialRequirement,
        id: 'salesforce-token',
        path: '/config/http/auth/token',
        label: 'Token',
        suggested_name: 'SALESFORCE_TOKEN',
        script_name: 'Salesforce Login',
      }],
      summary: { salesforce_review: { detected: true } },
    })
    apiMock.applySecretBindings.mockResolvedValue({
      script: { ...salesforceScript, config: { http: { auth: { token: '{{secret.SALESFORCE_TOKEN}}' } } } },
      secret_binding_requirements: [],
    })
    apiMock.createScript.mockResolvedValue({
      id: 'saved-salesforce-login',
      name: 'Salesforce Login',
      protocol: 'http',
      version: '1',
    })

    await renderPanel({ onEdit, onImported })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    expect(container.querySelector('input[aria-label="Secret value for SALESFORCE_TOKEN"]')).not.toBeNull()
    expect(container.textContent).toContain('Save Salesforce HTTP script · 1 secret to configure')

    await clickButton('Open Salesforce draft')
    await flushPromises()
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      config: { http: { auth: { token: '{{secret.SALESFORCE_TOKEN}}' } } },
    }))

    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      source_profile: 'salesforce',
      scripts: [expect.objectContaining({
        config: { http: { auth: { token: '{{secret.SALESFORCE_TOKEN}}' } } },
      })],
    }))
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'script-remote-1' })] })
  })

  it('does not open a stale credential-bound Salesforce draft after the recording session changes', async () => {
    const onEdit = vi.fn()
    const salesforceScript = {
      name: 'Salesforce Login',
      protocol: 'http',
      project_id: 'project-1',
      config: { token: '[REDACTED]' },
      actions: [{ name: 'Aura', type: 'request', target: '/aura' }],
    }
    const secondSession = {
      ...stoppedSession,
      id: 'brec-2',
      name: 'Second Recording',
      project_id: 'project-2',
    }
    let resolveBindings!: (value: any) => void
    const bindingRequest = new Promise<any>(resolve => {
      resolveBindings = resolve
    })
    apiMock.getBrowserRecording
      .mockResolvedValueOnce({ session: { ...salesforceStoppedSession, project_id: 'project-1' } })
      .mockResolvedValueOnce({ session: secondSession })
    apiMock.importSalesforce.mockResolvedValue({
      ...credentialPreviewResult(),
      script: salesforceScript,
      scripts: [salesforceScript],
      secret_binding_requirements: [{
        ...credentialRequirement,
        id: 'salesforce-token',
        path: '/config/token',
        suggested_name: 'SALESFORCE_TOKEN',
      }],
      summary: { salesforce_review: { detected: true } },
    })
    apiMock.applySecretBindings.mockImplementationOnce(() => bindingRequest)

    await renderPanel({ onEdit })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Open Salesforce draft')
    await flushPromises()
    expect(apiMock.applySecretBindings).toHaveBeenCalledOnce()

    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" onEdit={onEdit} />)
    })
    await flushPromises()

    await act(async () => {
      resolveBindings({
        script: { ...salesforceScript, config: { token: '{{secret.SALESFORCE_TOKEN}}' } },
        secret_binding_requirements: [],
      })
      await bindingRequest
    })
    await flushPromises()

    expect(onEdit).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Second Recording')
  })

  it('shows the load error when the session cannot be fetched', async () => {
    apiMock.getBrowserRecording.mockRejectedValue(new Error('browser recording session not found'))
    await renderPanel()

    expect(container.textContent).toContain('browser recording session not found')
  })

  it('pauses and resumes the recording', async () => {
    const pausedSession = { ...recordingSession, status: 'paused' }
    apiMock.pauseBrowserRecording.mockResolvedValue({ session: pausedSession })
    apiMock.resumeBrowserRecording.mockResolvedValue({ session: recordingSession })
    await renderPanel()

    await clickButton('Pause recording')
    await flushPromises()
    expect(apiMock.pauseBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('Paused')
    expect(container.textContent).toContain('Resume recording')
    expect(container.textContent).toContain('think time are not recorded')

    await clickButton('Resume recording')
    await flushPromises()
    expect(apiMock.resumeBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('Pause recording')
  })

  it('navigates the recording browser with scheme validation', async () => {
    apiMock.navigateBrowserRecording.mockResolvedValue({ session: recordingSession })
    await renderPanel()

    const scheme = container.querySelector('select[aria-label="Navigate URL scheme"]') as HTMLSelectElement
    const input = container.querySelector('input[aria-label="Navigate the recording browser"]') as HTMLInputElement
    expect(scheme).not.toBeNull()
    expect(input).not.toBeNull()

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, 'file:///etc/passwd')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickButton('Go')
    await flushPromises()
    expect(apiMock.navigateBrowserRecording).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Enter an http(s) URL')

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
      setter.call(scheme, 'http://')
      scheme.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, 'localhost:3000/checkout')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickButton('Go')
    await flushPromises()
    expect(apiMock.navigateBrowserRecording).toHaveBeenCalledWith('brec-1', 'http://localhost:3000/checkout')

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(input, 'https://shop.example/checkout')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(scheme.value).toBe('https://')
    expect(input.value).toBe('shop.example/checkout')
    await clickButton('Go')
    await flushPromises()
    expect(apiMock.navigateBrowserRecording).toHaveBeenLastCalledWith('brec-1', 'https://shop.example/checkout')
  })

  it('focuses the recording browser', async () => {
    apiMock.focusBrowserRecording.mockResolvedValue({ session: recordingSession })
    await renderPanel()
    await clickButton('Focus browser')
    await flushPromises()

    expect(apiMock.focusBrowserRecording).toHaveBeenCalledWith('brec-1')
    expect(container.textContent).toContain('brought to the front')
  })

  it('starts and ends transactions with open-transaction chips', async () => {
    const withOpenTxn = { ...recordingSession, open_transactions: ['Checkout'] }
    apiMock.startBrowserRecordingTransaction.mockResolvedValue({
      session: withOpenTxn,
      marker: { kind: 'transaction_start', name: 'Checkout', timestamp: '2026-05-12T20:00:03Z' },
    })
    apiMock.endBrowserRecordingTransaction.mockResolvedValue({
      session: { ...recordingSession, open_transactions: [] },
      marker: { kind: 'transaction_end', name: 'Checkout', timestamp: '2026-05-12T20:00:09Z' },
    })
    await renderPanel()

    const nameInput = container.querySelector('input[aria-label="Transaction name"]') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(nameInput, 'Checkout')
      nameInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickButton('Start transaction')
    await flushPromises()

    expect(apiMock.startBrowserRecordingTransaction).toHaveBeenCalledWith('brec-1', 'Checkout')
    const chip = container.querySelector('[data-testid="open-transaction"]')
    expect(chip).not.toBeNull()
    expect(chip!.textContent).toContain('Checkout')
    expect(chip!.textContent).toContain('End transaction')

    await clickButton('End transaction')
    await flushPromises()
    expect(apiMock.endBrowserRecordingTransaction).toHaveBeenCalledWith('brec-1', 'Checkout')
    expect(container.querySelector('[data-testid="open-transaction"]')).toBeNull()
  })

  it('adds a note for the next action', async () => {
    apiMock.addBrowserRecordingNote.mockResolvedValue({
      session: recordingSession,
      marker: { kind: 'note', text: 'watch the cart badge', timestamp: '2026-05-12T20:00:04Z' },
    })
    await renderPanel()

    await clickButton('Add note')
    expect(apiMock.addBrowserRecordingNote).not.toHaveBeenCalled() // empty note rejected client-side

    const noteInput = container.querySelector('input[aria-label="Note"]') as HTMLInputElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
      setter.call(noteInput, 'watch the cart badge')
      noteInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickButton('Add note')
    await flushPromises()

    expect(apiMock.addBrowserRecordingNote).toHaveBeenCalledWith('brec-1', 'watch the cart badge')
    expect(container.textContent).toContain('Note added')
  })

  it('hides live controls once the recording stops', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()

    expect(container.textContent).not.toContain('Pause recording')
    expect(container.textContent).not.toContain('Focus browser')
    expect(container.querySelector('input[aria-label="Transaction name"]')).toBeNull()
    expect(container.querySelector('input[aria-label="Navigate the recording browser"]')).toBeNull()
  })

  it('switches the recording section', async () => {
    await renderPanel()
    const teardown = container.querySelector('[data-testid="section-teardown"]') as HTMLButtonElement
    expect(teardown).not.toBeNull()
    await act(async () => { teardown.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(apiMock.setBrowserRecordingSection).toHaveBeenCalledWith('brec-1', 'teardown')
  })

  it('toggles the verification picker', async () => {
    await renderPanel()
    const pick = container.querySelector('[data-testid="pick-mode-toggle"]') as HTMLButtonElement
    expect(pick).not.toBeNull()
    await act(async () => { pick.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(apiMock.setBrowserRecordingPickMode).toHaveBeenCalledWith('brec-1', true)
    expect(container.textContent).toContain('Pick mode on')
  })

  it('excludes a step and deletes the last step', async () => {
    await renderPanel()
    // The fill step (#1) is an interaction → has an exclude (−) action.
    const excludeBtn = container.querySelector('.brp-step-actions button[title="Exclude"]') as HTMLButtonElement
    expect(excludeBtn).not.toBeNull()
    await act(async () => { excludeBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(apiMock.updateBrowserRecordingStep).toHaveBeenCalledWith('brec-1', expect.any(Number), { excluded: true })

    await clickButton('Delete last step')
    await flushPromises()
    expect(apiMock.deleteLastBrowserRecordingStep).toHaveBeenCalledWith('brec-1')
  })

  it('marks a fill step as a secret', async () => {
    await renderPanel()
    const secretBtn = container.querySelector('.brp-step-actions button[title="Mark as secret"]') as HTMLButtonElement
    expect(secretBtn).not.toBeNull()
    await act(async () => { secretBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(apiMock.updateBrowserRecordingStep).toHaveBeenCalledWith('brec-1', 1, { mark_secret: true })
  })

  it('renders a selector-quality badge from candidates', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        steps: [{ seq: 1, kind: 'click', timestamp: '2026-05-12T20:00:01Z', candidates: [{ kind: 'css', value: '#go', confidence: 90 }] }],
      },
    })
    await renderPanel()
    const badge = container.querySelector('.brp-quality-badge')
    expect(badge?.textContent).toBe('Selector: high (90/100)')
    expect(badge?.className).toContain('brp-quality-high')
    expect(container.textContent).toContain('not a measured replay success rate')
    expect(badge?.getAttribute('title')).toContain('not a replay success probability')
  })

  it('shows and accepts transaction suggestions', async () => {
    apiMock.suggestBrowserRecordingTransactions.mockResolvedValue({ suggestions: [{ name: 'Cart', at_step_seq: 1, url: 'https://shop.example/cart' }] })
    apiMock.startBrowserRecordingTransaction.mockResolvedValue({ session: { ...recordingSession, open_transactions: ['Cart'] } })
    await renderPanel()
    await flushPromises()

    const block = container.querySelector('[data-testid="transaction-suggestions"]')
    expect(block?.textContent).toContain('Cart')
    await clickButton('Add')
    await flushPromises()
    expect(apiMock.startBrowserRecordingTransaction).toHaveBeenCalledWith('brec-1', 'Cart', 1)
  })

  it('renders console/network annotations', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        annotation_count: 1,
        annotations: [{ kind: 'request_failed', text: '500 https://shop.example/api', timestamp: '2026-05-12T20:00:03Z' }],
      },
    })
    await renderPanel()
    const block = container.querySelector('[data-testid="recording-annotations"]')
    expect(block?.textContent).toContain('500 https://shop.example/api')
  })

  it('groups console and network issues by host and folds requests cancelled by navigation', async () => {
    const at = '2026-05-12T20:00:03Z'
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        start_url: 'https://shop.example/',
        annotation_count: 5,
        annotations: [
          { kind: 'request_failed', text: 'POST https://beacon.tracker.test/c — net::ERR_ABORTED', url: 'https://beacon.tracker.test/c', timestamp: at },
          { kind: 'request_failed', text: 'POST https://beacon.tracker.test/c — net::ERR_ABORTED', url: 'https://beacon.tracker.test/c', timestamp: at },
          { kind: 'request_failed', text: '403 https://beacon.tracker.test/v', url: 'https://beacon.tracker.test/v', status: 403, timestamp: at },
          { kind: 'request_failed', text: '403 https://beacon.tracker.test/w', url: 'https://beacon.tracker.test/w', status: 403, timestamp: at },
          { kind: 'request_failed', text: '500 https://shop.example/api', url: 'https://shop.example/api', status: 500, timestamp: at },
        ],
      },
    })
    await renderPanel()
    const block = container.querySelector('[data-testid="recording-annotations"]')!
    const rows = Array.from(block.querySelectorAll('.brp-warning')).map(row => row.querySelector('.brp-issue-heading')?.textContent)
    // The recorded site's own issue leads; the tracker's two 403s are one row.
    expect(rows).toEqual([
      '[request] shop.example · HTTP 500',
      '[request] beacon.tracker.test · HTTP 403 · 2 times · third party',
    ])
    expect(block.querySelector('.brp-issues-cancelled summary')?.textContent).toContain('2 requests cancelled as the page moved on (net::ERR_ABORTED)')
    expect(block.textContent).not.toContain('POST https://beacon.tracker.test/c')
  })

  it('verifies the recording and shows replay progress', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    const verify = container.querySelector('[data-testid="verify-recording"]') as HTMLButtonElement
    expect(verify).not.toBeNull()
    await act(async () => { verify.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(apiMock.verifyBrowserRecording).toHaveBeenCalledWith('brec-1', expect.stringMatching(/^[0-9a-f-]{36}$/), expect.objectContaining({ parameterize: false, split_at_transactions: false }), 0, false)
    expect(container.querySelector('[data-testid="replay-progress"]')).not.toBeNull()
  })

  it('scopes verification to each output and invalidates it when conversion settings change', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      scripts: [
        { name: 'Browser journey', protocol: 'browser', actions: [{ type: 'browser_click', name: 'Continue' }] },
        { name: 'HTTP journey', protocol: 'http', actions: [{ type: 'http', name: 'Request' }] },
      ], warnings: [], stats: {},
    })
    await renderPanel()
    await clickButton('Preview conversion')
    await clickButton('Verify output 2')
    expect(apiMock.verifyBrowserRecording).toHaveBeenLastCalledWith('brec-1', expect.any(String), expect.objectContaining({ expected_script_count: 2 }), 1, false)
    await clickButton('Complete Replay')
    expect(container.textContent).toContain('Verification passed for this conversion')
    expect(container.textContent).toContain('Save unverified draft')
    const input = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Parameterize inputs'))!.querySelector('input')!
    await act(async () => input.click())
    expect(container.textContent).not.toContain('Verification passed for this conversion')
    expect(container.textContent).not.toContain('Replay verification passed')
    expect(container.textContent).toContain('Previous recording verification')
    expect(container.textContent).toContain('Unverified draft')
  })

  it('restores previous replay access without claiming it verified the current conversion', async () => {
    sessionStorage.setItem('browser-verification-history:api:http://controller.test:brec-1', JSON.stringify(['older-replay']))
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    expect(container.textContent).toContain('Replay older-replay')
    expect(container.textContent).toContain('Historical evidence only')
    expect(container.textContent).toContain('Save unverified draft')
  })

  it('does not restore current verification after an old start response arrives', async () => {
    let finish!: (value: unknown) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Preview conversion')
    apiMock.verifyBrowserRecording.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    await clickButton('Verify output 1')
    const checkbox = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Parameterize inputs'))!.querySelector('input')!
    await act(async () => checkbox.click())
    await act(async () => finish({ replay_session_id: 'old-replay' }))
    expect(container.querySelector('[data-testid="replay-progress"]')).toBeNull()
    expect(container.textContent).toContain('Save unverified draft')
    expect(container.textContent).toContain('Replay old-replay')
  })

  it('does not dispatch duplicate verification starts on rapid clicks', async () => {
    let resolveVerify!: (value: { replay_session_id: string; replay_session: object; warnings: string[] }) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.verifyBrowserRecording.mockReturnValueOnce(new Promise(resolve => {
      resolveVerify = resolve
    }))
    await renderPanel()
    const verify = container.querySelector('[data-testid="verify-recording"]') as HTMLButtonElement
    act(() => {
      verify.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      verify.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(apiMock.verifyBrowserRecording).toHaveBeenCalledTimes(1)
    await act(async () => {
      resolveVerify({ replay_session_id: 'replay-dedupe', replay_session: {}, warnings: [] })
      await Promise.resolve()
    })
  })

  it('keeps reconciling the client replay id when verify loses its start response', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.verifyBrowserRecording.mockRejectedValueOnce(new Error('connection reset'))
    await renderPanel()

    const verify = container.querySelector('[data-testid="verify-recording"]') as HTMLButtonElement
    await act(async () => {
      verify.click()
    })
    await flushPromises()

    const replayCalls = apiMock.verifyBrowserRecording.mock.calls
    const replaySessionId = replayCalls[replayCalls.length - 1]?.[1]
    expect(replaySessionId).toMatch(/^[0-9a-f-]{36}$/)
    expect(container.textContent).toContain(`Replay ${replaySessionId}`)
    expect(container.textContent).toContain('Confirming the accepted replay session')
  })

  it('surfaces unsupported replay-repair patch types instead of no-oping', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    const verify = container.querySelector('[data-testid="verify-recording"]') as HTMLButtonElement
    expect(verify).not.toBeNull()
    await act(async () => { verify.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()

    await clickButton('Apply Unsupported Repair')

    expect(container.textContent).toContain('Replay suggestion type "update_timeout" is not supported')
  })

  it('passes split and dual-http options to convert', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    // Enable split + dual-http checkboxes (click toggles them false→true).
    const checks = Array.from(container.querySelectorAll('.brp-convert input[type="checkbox"]')) as HTMLInputElement[]
    const conversionChecks = checks.filter(c => !c.parentElement?.textContent?.includes('Parameterize inputs'))
    expect(conversionChecks.length).toBe(2)
    for (const c of conversionChecks) {
      await act(async () => { c.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    }
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      split_at_transactions: true,
      also_create_http_script: true,
      parameterize: false,
      http_version_mode: 'upgrade',
    }))
  })

  it('passes the HTTP script version mode only with the HTTP script', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    const modeSelect = () => Array.from(container.querySelectorAll('.brp-convert label')).find(label => label.textContent?.includes('HTTP version in generated script'))?.querySelector('select') as HTMLSelectElement | undefined
    expect(modeSelect()).toBeUndefined()
    const dualHTTP = (Array.from(container.querySelectorAll('.brp-convert input[type="checkbox"]')) as HTMLInputElement[])
      .find(c => c.parentElement?.textContent?.includes('HTTP'))!
    await act(async () => { dualHTTP.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const select = modeSelect()!
    await act(async () => {
      select.value = 'inherit'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({ also_create_http_script: true, http_version_mode: 'inherit' }))
  })

  it('passes the recording profile and its preselected HTTP script level to convert', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel({ recordingProfileId: 'checkout', recordingProfileHTTPScriptLevel: 'html' })
    const dualHTTP = (Array.from(container.querySelectorAll('.brp-convert input[type="checkbox"]')) as HTMLInputElement[])
      .find(c => c.parentElement?.textContent?.includes('HTTP'))!
    await act(async () => { dualHTTP.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect((container.querySelector('select[aria-label="HTTP script level"]') as HTMLSelectElement | null)?.value ?? 'html').toBe('html')
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      also_create_http_script: true,
      http_script_level: 'html',
      recording_profile_id: 'checkout',
    }))
  })

  it('passes the embedded parameterize inputs toggle to convert', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    const parameterize = Array.from(container.querySelectorAll('.brp-convert input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Parameterize inputs')) as HTMLInputElement | undefined
    expect(parameterize).toBeTruthy()
    if (!parameterize) return
    await act(async () => { parameterize.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      parameterize: true,
    }))
  })

  it('saves bridge recordings by previewing locally and creating scripts remotely', async () => {
    const onImported = vi.fn()
    const rawCredential = 'bridge-preview-password-canary'
    const browserDraft = {
      name: 'Checkout Flow',
      protocol: 'browser',
      actions: [{
        name: 'Fill password',
        type: 'browser_fill',
        value: rawCredential,
        metadata: { source_marked_secret: true },
      }],
    }
    const httpDraft = { name: 'Checkout Flow (HTTP)', protocol: 'http', actions: [] }
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserDraft,
      scripts: [browserDraft, httpDraft],
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 2,
      scripts: [
        { id: 'remote-browser', name: 'Checkout Flow', protocol: 'browser', script: { name: 'Checkout Flow', protocol: 'browser', actions: [] } },
        { id: 'remote-http', name: 'Checkout Flow (HTTP)', protocol: 'http', script: { name: 'Checkout Flow (HTTP)', protocol: 'http', actions: [] } },
      ],
    })

    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledWith('brec-1', expect.objectContaining({ name: 'Checkout Flow' }))
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledWith(
      [browserDraft, httpDraft],
      undefined,
    )
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.attestBridgedBrowserRecordingImport.mock.invocationCallOrder[0])
      .toBeLessThan(apiMock.commitGenericImportBatch.mock.invocationCallOrder[0])
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      source_profile: 'browser_recorder',
      scripts: [
        expect.objectContaining({
          name: 'Checkout Flow',
          actions: [expect.objectContaining({ value: rawCredential })],
        }),
        expect.objectContaining({ name: 'Checkout Flow (HTTP)' }),
      ],
      operation_id: expect.stringMatching(/^browser-import-/),
    }))
    expect(onImported).toHaveBeenCalledWith({ scripts: [expect.objectContaining({ id: 'remote-browser' }), expect.objectContaining({ id: 'remote-http' })] })
    // Script-library response mocks model the controller's disclosure-safe
    // response; the raw credential only travels in the attested write.
    expect(JSON.stringify(onImported.mock.calls)).not.toContain(rawCredential)
    expect(container.textContent).toContain('Saved 2 scripts to the script library')
  })

  it('applies credential choices on the Recording Agent that converted the preview, then saves remotely', async () => {
    const onImported = vi.fn()
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    const bound = { ...credentialScript, config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } } }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({ script: bound, secret_binding_requirements: [] })
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: 'remote-browser', name: 'Checkout Flow', protocol: 'browser', script: bound }],
    })

    await renderPanel({ onImported })
    await clickButton('Save unverified draft')
    await clickButton('Save unverified draft · 1 secret to configure')
    await flushPromises()

    // The agent minted the preview's draft, so the binding is applied there.
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledWith(expect.objectContaining({ script: credentialScript, script_index: 0 }))
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledWith([bound], 'project-1')
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
      .toBe('Script "Checkout Flow" saved to the script library')
  })

  it('says beside Save why a save failed', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.convertBrowserRecording.mockRejectedValueOnce(new Error('the script library is read-only'))
    await renderPanel()
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
      .toBe('Not saved: the script library is read-only')
  })

  it('drops a save outcome once the conversion changes', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.convertBrowserRecording.mockRejectedValueOnce(new Error('the script library is read-only'))
    await renderPanel()
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')).not.toBeNull()
    const input = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Parameterize inputs'))!.querySelector('input')!
    await act(async () => input.click())
    expect(container.querySelector('[data-testid="recording-save-feedback"]')).toBeNull()
  })

  it('says why the Visual Editor did not open when credentials could not be prepared', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockRejectedValue(new Error('binding service unavailable'))
    await renderPanel({ onEdit })
    await clickButton('Preview conversion')
    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
      .toBe('Not opened: the credential review above needs attention. Resolve it, then try again.')
  })

  it('says beside the Salesforce Save button why that save failed', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error('script quota reached'))
    await renderPanel()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    expect(container.querySelector('[data-testid="salesforce-save-feedback"]')?.textContent).toBe('Not saved: script quota reached')
  })

  it('groups the review gates that refuse verification beside the output', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      scripts: [
        { name: 'Browser journey', protocol: 'browser', actions: [{ type: 'browser_click', name: 'Continue' }] },
        {
          name: 'HTTP journey', protocol: 'http', config: { base_url: 'https://shop.example' },
          actions: [
            { type: 'http', name: 'POST ctp', target: 'https://beacon.example.test/ctp' },
            { type: 'http', name: 'GET home', target: '/' },
            { type: 'http', name: 'POST ctp', target: 'https://beacon.example.test/ctp' },
            { type: 'http', name: 'POST collect', target: 'https://analytics.example.test/collect' },
          ],
        },
      ], warnings: [], stats: {},
    })
    const issues = [
      'actions[0] "POST ctp": execution blocker import_review_required blocks replay until the imported behavior is resolved',
      'actions[2] "POST ctp": execution blocker import_review_required blocks replay until the imported behavior is resolved',
      'actions[3] "POST collect": execution blocker credential_json_invalid_utf8 blocks replay until the imported behavior is resolved',
    ]
    apiMock.verifyBrowserRecording.mockRejectedValueOnce(Object.assign(new Error(`script replay is blocked: ${issues.join('; ')}`), {
      status: 409, code: 'script_replay_blocked', payload: { error: 'script replay is blocked', code: 'script_replay_blocked', issues },
    }))
    await renderPanel()
    await clickButton('Preview conversion')
    await clickButton('Verify output 2')

    const output = container.querySelector('[aria-label="Output 2: HTTP journey"]')!
    expect(output.textContent).toContain('Verification could not start: 3 steps are blocked from replay.')
    expect(output.textContent).toContain(`2 · ${blockerTitle('import_review_required')} — beacon.example.test (2)`)
    expect(output.textContent).toContain(`1 · ${blockerTitle('credential_json_invalid_utf8')} — analytics.example.test (1)`)
    expect(output.querySelector('.brp-output-status')?.textContent).toBe('Verification could not start')
    // The long refusal is not repeated at the top of the panel.
    expect(container.querySelector('.brp-panel > .rec-feedback')?.textContent ?? '').not.toContain('script replay is blocked')
  })

  it('names why a finished verification failed and drops the not-completed hint', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Preview conversion')
    await clickButton('Verify output 1')
    await clickButton('Fail Replay')
    const status = container.querySelector('[aria-label^="Output 1:"] .brp-output-status')
    expect(status?.textContent).toBe('Verification failed — Open home: the site refused the page: https://shop.example/ answered HTTP 403 ("Access Denied")')
    const replayErrorBanner = Array.from(container.querySelectorAll('.rec-feedback.error[role="alert"]'))
      .find(el => el.textContent?.includes('Latest replay verification found issues'))
    expect(replayErrorBanner).toBeDefined()
    // The report sits with the output it verified.
    expect(container.querySelector('[aria-label^="Output 1:"] [data-testid="replay-progress"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Replay verification has not completed for this recording.')
  })

  // RA-06: on the Recording Agent, verify can replay in a visible browser,
  // and a refusal of the headless one points to it.
  it('offers a visible-browser verify on the agent and suggests it when the site refuses the replay', async () => {
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:27777', token: 'tok', session_id: 's-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Preview conversion')
    await clickButton('Verify output 1')
    expect(apiMock.verifyBrowserRecording).toHaveBeenLastCalledWith('brec-1', expect.any(String), expect.anything(), 0, false)
    await clickButton('Fail Replay')
    const status = () => container.querySelector('[aria-label^="Output 1:"] .brp-output-status')?.textContent
    expect(status()).toContain('The site may have refused the automated browser; turn on Verify in a visible browser and verify again.')

    const visible = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Verify in a visible browser'))!
    // The option sits above the outputs it applies to.
    const firstOutput = container.querySelector('[aria-label^="Output 1:"]')!
    expect(visible.compareDocumentPosition(firstOutput) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await act(async () => { visible.click() })
    // The advice follows how the failed replay ran, not the checkbox.
    expect(status()).toContain('turn on Verify in a visible browser')
    await clickButton('Verify output 1')
    expect(apiMock.verifyBrowserRecording).toHaveBeenLastCalledWith('brec-1', expect.any(String), expect.anything(), 0, true)
  })

  it('offers no visible-browser verify without the agent', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel()
    await clickButton('Preview conversion')
    expect(container.textContent).not.toContain('Verify in a visible browser')
  })

  it('follows a replay only after its start is accepted', async () => {
    let accept!: (value: unknown) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.verifyBrowserRecording.mockReturnValueOnce(new Promise(resolve => { accept = resolve }))
    await renderPanel()
    await clickButton('Preview conversion')
    await clickButton('Verify output 1')
    expect(container.querySelector('[data-testid="replay-progress"]')).toBeNull()
    expect(container.querySelector('[aria-label^="Output 1:"] .brp-output-status')?.textContent).toBe('Verifying — starting the replay')
    await act(async () => accept({ replay_session_id: 'replay-accepted', replay_session: {}, warnings: [] }))
    expect(container.querySelector('[data-testid="replay-progress"]')?.textContent).toContain('Replay replay-accepted')
  })

  it('verifies a previewed conversion only per output, and lists its own warnings once', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, warnings: ['312 HAR entr(ies) dropped by host filters'] } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      scripts: [{ name: 'Browser journey', protocol: 'browser', actions: [{ type: 'browser_click', name: 'Continue' }] }],
      warnings: ['312 HAR entr(ies) dropped by host filters', 'step 2 (scroll) has no replayable selector'],
      stats: {},
    })
    await renderPanel()
    expect(container.querySelector('[data-testid="verify-recording"]')).not.toBeNull()
    await clickButton('Preview conversion')
    expect(container.querySelector('[data-testid="verify-recording"]')).toBeNull()
    expect(container.textContent?.split('312 HAR entr(ies) dropped by host filters').length).toBe(2)
    expect(container.textContent).toContain('step 2 (scroll) has no replayable selector')
  })

  it('enables Open in Visual Editor before Preview conversion, auto-converts, and guards concurrent clicks', async () => {
    const onEdit = vi.fn()
    let resolvePreview!: (value: any) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockImplementationOnce(
      () => new Promise(resolve => { resolvePreview = resolve }),
    )

    await renderPanel({ onEdit })
    const openEditorButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open in Visual Editor')!
    expect(openEditorButton).toBeDefined()
    expect(openEditorButton.disabled).toBe(false)
    expect(openEditorButton.getAttribute('aria-describedby')).toBeNull()
    expect(container.querySelector('[data-testid="recording-empty-steps-reason"]')).toBeNull()

    await act(async () => {
      openEditorButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      openEditorButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(openEditorButton.disabled).toBe(true)

    await act(async () => {
      resolvePreview({
        script: {
          name: 'Checkout Flow',
          protocol: 'browser',
          actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        },
        scripts: [{
          name: 'Checkout Flow',
          protocol: 'browser',
          actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        }],
        warnings: [],
        stats: {},
      })
    })
    await flushPromises()

    expect(onEdit).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Flow',
      protocol: 'browser',
      actions: [expect.objectContaining({ type: 'browser_goto' })],
    }))
  })

  it('converts and opens the browser script instead of silent no-op when Open in Visual Editor is clicked after saving a Salesforce draft', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })

    await renderPanel({ onEdit, onImported })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).not.toHaveBeenCalled()
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Flow',
      protocol: 'browser',
      actions: [{ name: 'Navigate' }, { name: 'Fill' }],
    }))
  })

  it('falls back to opening the Salesforce HTTP draft when Open in Visual Editor is clicked on a zero-step session', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...salesforceStoppedSession,
        navigation_count: 1,
        step_count: 0,
        steps: [],
      },
    })

    await renderPanel({ onEdit })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).not.toHaveBeenCalled()
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Flow Salesforce HTTP',
      protocol: 'http',
      actions: [expect.objectContaining({ name: 'Aura Bootstrap' })],
    }))
  })

  it('surfaces conversion errors cleanly when pre-preview Open in Visual Editor fails', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockRejectedValueOnce(new Error('recorded steps could not be converted'))

    await renderPanel({ onEdit })
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(onEdit).not.toHaveBeenCalled()
    const feedback = container.querySelector('[data-testid="recording-save-feedback"]')
    expect(feedback?.getAttribute('role')).toBe('alert')
    expect(feedback?.textContent).toBe('Not opened: recorded steps could not be converted')
    const openEditorButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open in Visual Editor')!
    expect(openEditorButton.disabled).toBe(false)
  })

  it('mounts credential review first when pre-preview Open in Visual Editor detects credentials', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValue({
      script: { ...credentialScript, config: { password: '{{secret.LOGIN_PASSWORD}}' } },
      secret_binding_requirements: [],
    })

    await renderPanel({ onEdit })
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(onEdit).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
      .toBe('Credentials detected. Review the credential choices above, then open in the Visual Editor.')

    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      config: { password: '{{secret.LOGIN_PASSWORD}}' },
    }))
  })

  it('disables Open in Visual Editor and exposes a visible aria-describedby reason when no convertible steps exist', async () => {
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        navigation_count: 1,
        step_count: 0,
        steps: [],
      },
    })

    await renderPanel({ onEdit })
    const openEditorButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open in Visual Editor')!
    const reason = container.querySelector<HTMLElement>('[data-testid="recording-empty-steps-reason"]')!
    expect(openEditorButton.disabled).toBe(true)
    expect(reason).not.toBeNull()
    expect(reason.getAttribute('role')).toBe('status')
    expect(openEditorButton.getAttribute('aria-describedby')).toBe(reason.id)
    expect(reason.textContent).toContain('This recording has no browser steps to convert. Start a new recording to capture steps.')
  })

  it('requires explicit Save and open in Visual Editor confirmation before persisting fresh credential-preserving drafts without double-fetching or leaking secret sessions', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const preservedResult = (name: string, secretSessionId: string) => ({
      import_draft_expires_at: '2099-01-01T00:00:00Z',
      source_secret_session_id: secretSessionId,
      script: {
        name,
        protocol: 'browser' as const,
        actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        metadata: {
          import: {
            source: 'browser_recorder',
            preserved: { import_value_policy: 'preserve' },
            server_import_attestation_v1: { token: `tok-${secretSessionId}` },
          },
        },
      },
      scripts: [{
        name,
        protocol: 'browser' as const,
        actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        metadata: {
          import: {
            source: 'browser_recorder',
            preserved: { import_value_policy: 'preserve' },
            server_import_attestation_v1: { token: `tok-${secretSessionId}` },
          },
        },
      }],
      secret_binding_requirements: [],
      warnings: [],
      stats: {},
    })

    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion
      .mockResolvedValueOnce(preservedResult('Checkout Flow', 'sec-1'))
      .mockResolvedValueOnce(preservedResult('Renamed Flow', 'sec-2'))

    await renderPanel({ onImported, onEdit })
    // 1) Pre-preview Open in Visual Editor with credential-preserving draft & 0 discrete requirements:
    //    First click previews and relabels to "Save and open in Visual Editor" without making an unannounced library save.
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()
    expect(onEdit).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent).toContain(
      'This conversion preserves imported credentials. Select Save and open in Visual Editor to save it first.',
    )

    //    Second click on the relabelled control performs the durable save without double-fetching:
    await clickButton('Save and open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'sec-1',
    })
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onEdit).not.toHaveBeenCalled()

    // 2) Change a conversion option (alongside scriptName) so preview becomes stale (label reverts to Open in Visual Editor):
    const nameInput = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    await setInputValue(nameInput, 'Renamed Flow')
    const paramCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Parameterize inputs'))!
    await act(async () => { paramCheckbox.click() })
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(2)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent).toContain(
      'This conversion preserves imported credentials. Select Save and open in Visual Editor to save it first.',
    )

    await clickButton('Save and open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(2)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(2)
    expect(apiMock.convertBrowserRecording).toHaveBeenLastCalledWith('brec-1', expect.objectContaining({
      name: 'Renamed Flow',
      expected_script_count: 1,
    }))
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'sec-2',
    })
    expect(onImported).toHaveBeenCalledTimes(2)
  })

  it('shows excluded-steps reason on a stopped session and lets the operator re-include a step to re-enable Open in Visual Editor', async () => {
    const onEdit = vi.fn()
    const allExcludedSteps = stoppedSession.steps.map(step => ({ ...step, excluded: true }))
    const includedSteps = stoppedSession.steps.map((step, index) => ({ ...step, excluded: index !== 0 }))
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        steps: allExcludedSteps,
      },
    })
    apiMock.updateBrowserRecordingStep.mockResolvedValueOnce({
      session: {
        ...stoppedSession,
        steps: includedSteps,
      },
    })

    await renderPanel({ onEdit })
    const openEditorButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open in Visual Editor')!
    expect(openEditorButton().disabled).toBe(true)
    const reason = container.querySelector('[data-testid="recording-empty-steps-reason"]')
    expect(reason?.textContent).toContain('All recorded steps are excluded. Include at least one step')

    const includeButton = container.querySelector<HTMLButtonElement>('.brp-step-actions button[title="Include"]')!
    expect(includeButton).not.toBeNull()
    await act(async () => {
      includeButton.click()
    })
    await flushPromises()

    expect(apiMock.updateBrowserRecordingStep).toHaveBeenCalledWith('brec-1', 1, { excluded: false })
    expect(openEditorButton().disabled).toBe(false)
    expect(container.querySelector('[data-testid="recording-empty-steps-reason"]')).toBeNull()
  })

  it('honors Salesforce credential-preserving and expiry state on zero-step fallback without mislabeling browser sessions after Salesforce save', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const preservedSalesforceScript = {
      name: 'Checkout Flow Salesforce HTTP',
      version: '1.0.0',
      protocol: 'http' as const,
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [{ name: 'Aura Bootstrap', type: 'request', method: 'POST', target: '/aura' }],
      metadata: {
        import: {
          source: 'salesforce',
          preserved: { import_value_policy: 'preserve' },
          server_import_attestation_v1: { token: 'sf-tok' },
        },
      },
    }
    apiMock.importSalesforce.mockResolvedValue({
      import_draft_expires_at: '2099-01-01T00:00:00Z',
      scripts: [preservedSalesforceScript],
      script: preservedSalesforceScript,
      secret_binding_requirements: [],
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    })
    // Omit .script from commitGenericImportBatch so withFallbackPersistedScript attaches preservedSalesforceScript onto savedScript.script:
    apiMock.commitGenericImportBatch.mockImplementation(async ({ scripts }: { scripts: any[] }) => ({
      count: scripts.length,
      scripts: scripts.map((entry, index) => ({
        id: `script-sf-${index + 1}`,
        name: entry.name,
        protocol: entry.protocol,
        version: '1',
        created_at: '2026-05-12T20:10:00Z',
      })),
    }))

    // 1) Normal session WITH browser steps: saving credential-preserving Salesforce draft must NOT relabel browser button to "Save and open in Visual Editor"
    apiMock.getBrowserRecording.mockResolvedValueOnce({ session: salesforceStoppedSession })
    await renderPanel({ onEdit, onImported })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    const browserOpenBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Open in Visual Editor')
    expect(browserOpenBtn).toBeDefined()

    // 2) Zero-step session: main button reflects Salesforce fallback's credential-preserving save label & guards concurrent clicks
    apiMock.getBrowserRecording.mockResolvedValueOnce({
      session: { ...salesforceStoppedSession, id: 'brec-sf-0', navigation_count: 1, step_count: 0, steps: [] },
    })
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-sf-0" onEdit={onEdit} onImported={onImported} />)
    })
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    const fallbackSaveAndOpenBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Save and open in Visual Editor')!
    expect(fallbackSaveAndOpenBtn).toBeDefined()
    expect(fallbackSaveAndOpenBtn.disabled).toBe(false)

    apiMock.commitGenericImportBatch.mockClear()
    await act(async () => {
      fallbackSaveAndOpenBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      fallbackSaveAndOpenBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
  })

  it('uses Salesforce fallback instead of reconverting zero steps after previewing, reviewing Salesforce draft, and excluding every step, and re-enables Open when an expired preview goes stale', async () => {
    const onEdit = vi.fn()
    const singleStepSalesforceSession = {
      ...salesforceStoppedSession,
      step_count: 1,
      steps: [{ seq: 1, kind: 'fill', timestamp: '2026-05-12T20:00:01Z', candidates: [{ kind: 'css', value: '#user', confidence: 90 }] }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: singleStepSalesforceSession })
    apiMock.updateBrowserRecordingStep.mockResolvedValueOnce({
      session: {
        ...singleStepSalesforceSession,
        step_count: 0,
        steps: [{ ...singleStepSalesforceSession.steps[0], excluded: true }],
      },
    })

    await renderPanel({ onEdit })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    await openReviewTab('Captured steps')
    const excludeBtn = container.querySelector<HTMLButtonElement>('.brp-step-actions button[title="Exclude"]')!
    await act(async () => {
      excludeBtn.click()
    })
    await flushPromises()

    apiMock.previewBrowserRecordingConversion.mockClear()
    await clickButton('Open in Visual Editor')
    await flushPromises()

    expect(apiMock.previewBrowserRecordingConversion).not.toHaveBeenCalled()
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Flow Salesforce HTTP',
      protocol: 'http',
    }))

    // Also verify L1: an expired preview disables Save and Open while current, and re-enables both once options change so a fresh conversion can be fetched
    apiMock.getBrowserRecording.mockResolvedValueOnce({
      session: { ...stoppedSession, id: 'brec-expired-stale', project_id: 'project-1' },
    })
    apiMock.previewBrowserRecordingConversion
      .mockResolvedValueOnce({
        ...credentialPreviewResult(),
        import_draft_expires_at: '2020-01-01T00:00:00Z',
      })
      .mockResolvedValueOnce({
        script: {
          name: 'Refreshed Checkout Flow',
          protocol: 'browser',
          actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        },
        scripts: [{
          name: 'Refreshed Checkout Flow',
          protocol: 'browser',
          actions: [{ type: 'browser_goto', name: 'Open shop', url: 'https://shop.example' }],
        }],
        warnings: [],
        stats: {},
      })
    onEdit.mockClear()
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-expired-stale" onEdit={onEdit} />)
    })
    await flushPromises()
    await clickButton('Preview conversion')
    await flushPromises()

    const findSaveBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save unverified draft'))!
    const findOpenBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Open in Visual Editor') || button.textContent?.includes('Save and open in Visual Editor'))!
    expect(findSaveBtn().disabled).toBe(true)
    expect(findOpenBtn().disabled).toBe(true)

    const nameInput = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    await setInputValue(nameInput, 'Refreshed Checkout Flow')
    const paramCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Parameterize inputs'))!
    await act(async () => { paramCheckbox.click() })
    expect(findSaveBtn().disabled).toBe(false)
    expect(findOpenBtn().disabled).toBe(false)
    expect(findOpenBtn().textContent?.trim()).toBe('Open in Visual Editor')

    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenLastCalledWith('brec-expired-stale', expect.objectContaining({
      name: 'Refreshed Checkout Flow',
    }))
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Refreshed Checkout Flow',
      protocol: 'browser',
    }))
  })

  it.each([
    {
      name: 'credential-preserving discrete requirement prompts save-and-open review and relabels the button',
      result: {
        ...credentialPreviewResult(),
        import_draft_expires_at: '2099-07-26T12:30:00Z',
        script: {
          ...credentialScript,
          metadata: {
            import: {
              source: 'browser_recorder',
              preserved: { import_value_policy: 'preserve' },
            },
          },
        },
        scripts: [{
          ...credentialScript,
          metadata: {
            import: {
              source: 'browser_recorder',
              preserved: { import_value_policy: 'preserve' },
            },
          },
        }],
        secret_binding_requirements: [{
          ...credentialRequirement,
          destination_value_preserved: true,
        }],
      },
      expectedRole: 'status',
      expectedMessage: 'Credentials detected. Review the credential choices above, then save and open in the Visual Editor.',
      expectedButtonLabel: 'Save and open in Visual Editor',
      expectedDisabled: false,
    },
    {
      name: 'already-expired fresh conversion draft surfaces role=alert without opening or saving',
      result: {
        ...credentialPreviewResult(),
        import_draft_expires_at: '2020-01-01T00:00:00Z',
      },
      expectedRole: 'alert',
      expectedMessage: 'Not opened: This credential-preserving import draft has expired.',
      expectedButtonLabel: 'Save and open in Visual Editor',
      expectedDisabled: true,
    },
    {
      name: 'empty script conversion result surfaces role=alert without opening or saving',
      result: {
        script: undefined,
        scripts: [],
        warnings: [],
        stats: {},
      },
      expectedRole: 'alert',
      expectedMessage: 'Not opened: conversion produced no script to edit.',
      expectedButtonLabel: 'Open in Visual Editor',
      expectedDisabled: false,
    },
  ])('handles pre-preview Open in Visual Editor fresh-conversion guard: $name', async ({
    result,
    expectedRole,
    expectedMessage,
    expectedButtonLabel,
    expectedDisabled,
  }) => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce(result)

    await renderPanel({ onImported, onEdit })
    await clickButton('Open in Visual Editor')
    await flushPromises()

    const feedback = container.querySelector<HTMLElement>('[data-testid="recording-save-feedback"]')!
    expect(feedback).not.toBeNull()
    expect(feedback.getAttribute('role')).toBe(expectedRole)
    expect(feedback.textContent).toContain(expectedMessage)
    const openBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Open in Visual Editor') || button.textContent?.includes('Save and open in Visual Editor'))!
    expect(openBtn.textContent?.trim()).toBe(expectedButtonLabel)
    expect(openBtn.disabled).toBe(expectedDisabled)
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('applies Script name at save/edit time without invalidating preview, verification, or parameterization, and marks review dirty if renamed after save (R-8)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const leave = vi.fn()
    function LeaveBtn() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave recording</button>
    }

    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: {
        name: 'Checkout Flow — Sign in',
        protocol: 'browser',
        actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/login' }],
      },
      scripts: [
        {
          name: 'Checkout Flow — Sign in',
          protocol: 'browser',
          actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/login' }],
        },
        {
          name: 'Checkout Flow (HTTP)',
          protocol: 'http',
          actions: [
            { name: 'GET /login', type: 'request', method: 'GET', target: 'https://shop.example/login' },
            { name: 'POST /login', type: 'request', method: 'POST', target: 'https://shop.example/login' },
          ],
        },
      ],
      http_script: {
        name: 'Checkout Flow (HTTP)',
        protocol: 'http',
        actions: [
          { name: 'GET /login', type: 'request', method: 'GET', target: 'https://shop.example/login' },
          { name: 'POST /login', type: 'request', method: 'POST', target: 'https://shop.example/login' },
        ],
      },
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_user',
          kind: 'data_param',
          var_name: 'username',
          replacement: '{{var.username}}',
          confidence: 0.9,
          rule_id: 'data_param.input',
          rationale: 'input field',
          auto_apply: true,
          high_risk: false,
          script_name: 'Checkout Flow — Sign in',
        }],
        summary: { total: 1 },
      },
    })
    apiMock.convertBrowserRecording.mockImplementation(async (_id: string, payload: any) => ({
      script: { id: 'saved-1', name: `${payload.name} — Sign in`, protocol: 'browser', version: '1', created_at: '2026-05-12T20:10:00Z' },
      scripts: [
        { id: 'saved-1', name: `${payload.name} — Sign in`, protocol: 'browser', version: '1', created_at: '2026-05-12T20:10:00Z' },
        { id: 'saved-2', name: `${payload.name} (HTTP)`, protocol: 'http', version: '1', created_at: '2026-05-12T20:10:00Z' },
      ],
      warnings: [],
      stats: {},
    }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <LeaveBtn />
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const splitCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Split into one script per transaction'))!
    const httpCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Also create a protocol-level HTTP script'))!
    await act(async () => {
      splitCheckbox.click()
      httpCheckbox.click()
    })
    await clickButton('Preview conversion')
    await flushPromises()

    // HTTP output card shows single-sequence summary instead of 0 init · N main · 0 teardown (R-13)
    const httpCard = container.querySelector('[aria-label="Output 2: Checkout Flow (HTTP)"]')!
    expect(httpCard.textContent).toContain('2 main actions (HTTP scripts replay as a single main sequence)')
    expect(httpCard.textContent).not.toContain('0 init')

    // Verify output 1 — partial verification message for multi-output preview (R-13)
    const verifyOutput1 = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Verify output 1'))!
    await act(async () => { verifyOutput1.click() })
    await flushPromises()
    await clickButton('Complete Replay')
    await flushPromises()
    expect(container.textContent).toContain('Replay verification passed for output 1 (1 of 2 outputs verified)')

    // Rename Script name: preview stays current, no stale notice, verification badge on Output 1 survives, ParameterizationReview stays mounted, and both split & HTTP output cards update!
    const nameInput = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    await setInputValue(nameInput, 'Renamed Checkout')
    expect(container.textContent).not.toContain('Conversion changed. Preview conversion again')
    expect(container.querySelector('[aria-label="Output 1: Renamed Checkout — Sign in"]')?.textContent).toContain('Verification passed for this conversion')
    expect(container.querySelector('[aria-label="Output 2: Renamed Checkout (HTTP)"]')).not.toBeNull()
    expect(container.querySelector('.paramize-review')).not.toBeNull()

    // Open in Visual Editor uses current preview without re-fetching previewBrowserRecordingConversion and applies renamed split title
    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Renamed Checkout — Sign in',
      protocol: 'browser',
    }))

    // Save sends updated name without re-fetching previewBrowserRecordingConversion, and clears unsaved guard
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      name: 'Renamed Checkout',
      expected_script_count: 2,
    }))
    await clickButton('Leave recording')
    expect(leave).toHaveBeenCalledTimes(1)

    // On a controller save, Script name locks with helper guidance until conversion options change (Finding #3)
    expect(nameInput.disabled).toBe(true)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')?.textContent).toContain(
      'Saved — rename the script in Visual Editor or change conversion options to create a new draft.',
    )

    const paramCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.parentElement?.textContent?.includes('Parameterize inputs'))!
    await act(async () => { paramCheckbox.click() })
    expect(nameInput.disabled).toBe(false)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).toBeNull()
  })

  it('prompts before saving when user-modified ParameterizationReview checkboxes are unapplied, supporting Cancel, Save without applying, and Apply selected changes on both verified and unverified drafts (R-12)', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    const makePreviewWithSuggestions = () => ({
      script: {
        name: 'Checkout Flow',
        protocol: 'browser',
        actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/orders?id=42' }],
      },
      scripts: [{
        name: 'Checkout Flow',
        protocol: 'browser',
        actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/orders?id=42' }],
      }],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [
          {
            id: 'pz_order',
            kind: 'data_param',
            var_name: 'order_id',
            replacement: '{{var.order_id}}',
            confidence: 0.65,
            rule_id: 'data_param.query',
            rationale: 'query id',
            auto_apply: false,
            high_risk: false,
          },
        ],
        summary: { total: 1 },
      },
    })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(makePreviewWithSuggestions())
    apiMock.applyBrowserRecordingImportParameterization.mockResolvedValue({
      script: {
        name: 'Checkout Flow',
        protocol: 'browser',
        actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/orders?id={{var.order_id}}' }],
      },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_order' }],
      applied_count: 1,
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    // User toggles the parameterization checkbox without clicking Apply Selected
    await openReviewTab('Data & parameters')
    const suggestionCheckbox = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input[type="checkbox"]')!
    await act(async () => { suggestionCheckbox.click() })
    expect(suggestionCheckbox.checked).toBe(true)

    // Verify replay first so we can test the verified-draft branch!
    await openReviewTab('Review')
    await clickButton('Verify output 1')
    await flushPromises()
    await clickButton('Complete Replay')
    await flushPromises()
    expect(container.textContent).toContain('Save verified draft')

    // Click Save verified draft -> opens UnappliedParameterizationModal noting verification will be cleared
    await clickButton('Save verified draft')
    await flushPromises()
    const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"][data-testid="unapplied-parameterization-modal"]')
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).toContain('Applying selected changes updates the script and clears replay verification')
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()

    // 1) Cancel closes dialog and changes nothing
    await act(async () => {
      Array.from(dialog()!.querySelectorAll('button')).find(b => b.textContent === 'Cancel')!.click()
    })
    expect(dialog()).toBeNull()
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()

    // 2) Apply selected changes on verified draft applies parameterization, clears verification, shows status notice, and leaves user on review without auto-saving
    await clickButton('Save verified draft')
    await flushPromises()
    await act(async () => {
      Array.from(dialog()!.querySelectorAll('button')).find(b => b.textContent === 'Apply selected changes')!.click()
    })
    await flushPromises()
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent).toContain(
      'Replay verification was cleared because the script changed',
    )
    expect(container.textContent).toContain('Save unverified draft')

    // 3) Re-preview fresh unverified draft, toggle checkbox, and test Save without applying + Apply selected changes (auto-saves unverified draft)
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Data & parameters')
    const suggestionCheckbox2 = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input[type="checkbox"]')!
    await act(async () => { suggestionCheckbox2.click() })

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(dialog()).not.toBeNull()
    await act(async () => {
      Array.from(dialog()!.querySelectorAll('button')).find(b => b.textContent === 'Save without applying')!.click()
    })
    await flushPromises()
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)

    // Now preview once more, toggle checkbox, and choose Apply selected changes on unverified draft -> applies AND saves!
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Data & parameters')
    const suggestionCheckbox3 = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input[type="checkbox"]')!
    await act(async () => { suggestionCheckbox3.click() })
    await clickButton('Save unverified draft')
    await flushPromises()
    await act(async () => {
      Array.from(dialog()!.querySelectorAll('button')).find(b => b.textContent === 'Apply selected changes')!.click()
    })
    await flushPromises()
    await flushPromises()
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(2)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(2)
  })

  it('enables Open in Visual Editor for multi-navigation zero-interaction sessions via on-demand conversion and clears the stop banner when stopped (R-6, R-13)', async () => {
    vi.useFakeTimers()
    try {
      const onEdit = vi.fn()
      apiMock.getBrowserRecording
        .mockResolvedValueOnce({ session: recordingSession })
        .mockResolvedValueOnce({
          session: {
            ...stoppedSession,
            step_count: 0,
            steps: [],
            navigation_count: 3,
          },
        })
      apiMock.stopBrowserRecording.mockResolvedValueOnce({ session: stoppingSession })

      await renderPanel({ onEdit })
      const stopBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.trim() === 'Stop recording')!
      await act(async () => { stopBtn.click() })
      await flushPromises()
      expect(container.textContent).toContain('Stop requested — finalizing browser and HAR capture')

      // Advance poll by 1.6s (< 5s feedback timeout): as soon as session transitions to stopped, the finalizing stop banner clears immediately!
      await act(async () => { await vi.advanceTimersByTimeAsync(1600) })
      await flushPromises()
      expect(container.textContent).not.toContain('Stop requested — finalizing browser and HAR capture')

      // Because navigation_count === 3 (> 1), Open in Visual Editor is enabled even with 0 interaction steps!
      const openBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.trim() === 'Open in Visual Editor')!
      expect(openBtn().disabled).toBe(false)
      expect(container.querySelector('[data-testid="recording-empty-steps-reason"]')).toBeNull()

      // Case A: on-demand conversion returns a valid navigation script -> opens in Visual Editor
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: {
          name: 'Checkout Flow',
          protocol: 'browser',
          actions: [{ name: 'Navigate 1', type: 'navigate', target: 'https://shop.example/a' }],
        },
        scripts: [{
          name: 'Checkout Flow',
          protocol: 'browser',
          actions: [{ name: 'Navigate 1', type: 'navigate', target: 'https://shop.example/a' }],
        }],
        warnings: [],
        stats: {},
      })
      await clickButton('Open in Visual Editor')
      await flushPromises()
      expect(apiMock.previewBrowserRecordingConversion).toHaveBeenCalledTimes(1)
      expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
        name: 'Checkout Flow',
        actions: [{ name: 'Navigate 1', type: 'navigate', target: 'https://shop.example/a' }],
      }))

      // Case B: fresh session where on-demand conversion returns 0 actions -> surfaces empty-steps feedback
      onEdit.mockClear()
      apiMock.getBrowserRecording.mockResolvedValueOnce({
        session: { ...stoppedSession, id: 'brec-nav-empty', step_count: 0, steps: [], navigation_count: 2 },
      })
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: { name: 'Empty Nav', protocol: 'browser', actions: [] },
        scripts: [{ name: 'Empty Nav', protocol: 'browser', actions: [] }],
        warnings: [],
        stats: {},
      })
      await act(async () => {
        root.render(<BrowserRecorderControlPanel sessionId="brec-nav-empty" onEdit={onEdit} />)
      })
      await flushPromises()
      await clickButton('Open in Visual Editor')
      await flushPromises()
      expect(onEdit).not.toHaveBeenCalled()
      expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent).toContain(
        'This recording has no browser steps to convert. Start a new recording to capture steps.',
      )
      expect(openBtn().disabled).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('applies user-modified parameterization across multiple outputs without resetting sibling panels (Finding #1)', async () => {
    const out0 = {
      name: 'Checkout — Login',
      protocol: 'browser' as const,
      actions: [{ name: 'Open login', type: 'navigate', target: 'https://shop.example/login?user=alice' }],
    }
    const out1 = {
      name: 'Checkout — Order',
      protocol: 'browser' as const,
      actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?id=42' }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: out0,
      scripts: [out0, out1],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [
          {
            id: 'pz_out0_user',
            kind: 'data_param',
            var_name: 'login_user',
            replacement: '{{var.login_user}}',
            confidence: 0.7,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: false,
            high_risk: false,
            script_name: 'Checkout — Login',
          },
          {
            id: 'pz_out1_order',
            kind: 'data_param',
            var_name: 'order_id',
            replacement: '{{var.order_id}}',
            confidence: 0.7,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: false,
            high_risk: false,
            script_name: 'Checkout — Order',
          },
        ],
        summary: { total: 2 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization
      .mockResolvedValueOnce({
        script: { ...out0, actions: [{ ...out0.actions[0], target: 'https://shop.example/login?user={{var.login_user}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_out0_user' }],
        applied_count: 1,
      })
      .mockResolvedValueOnce({
        script: { ...out1, actions: [{ ...out1.actions[0], target: 'https://shop.example/orders?id={{var.order_id}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_out1_order' }],
        applied_count: 1,
      })
    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'saved-0', name: out0.name, protocol: 'browser', version: '1', script: out0 },
      scripts: [
        { id: 'saved-0', name: out0.name, protocol: 'browser', version: '1', script: out0 },
        { id: 'saved-1', name: out1.name, protocol: 'browser', version: '1', script: out1 },
      ],
      warnings: [],
      stats: {},
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    await openReviewTab('Data & parameters')
    const panels = Array.from(container.querySelectorAll<HTMLElement>('.brp-data-panel .paramize-review'))
    expect(panels).toHaveLength(2)

    // Toggle checkboxes on BOTH Output 0 and Output 1 without clicking individual Apply Selected buttons
    await act(async () => {
      panels[0]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
      panels[1]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })

    await clickButton('Save unverified draft')
    await flushPromises()

    const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"][data-testid="unapplied-parameterization-modal"]')
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).toContain('2 selected parameterization suggestions')

    await act(async () => {
      Array.from(dialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Apply selected changes')!
        .click()
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(2)
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenNthCalledWith(1, expect.objectContaining({
      selected_ids: ['pz_out0_user'],
    }))
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenNthCalledWith(2, expect.objectContaining({
      selected_ids: ['pz_out1_order'],
    }))
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledWith('brec-1', expect.objectContaining({
      expected_script_count: 2,
      parameterization_selections: [
        { script_index: 0, selected_ids: ['pz_out0_user'] },
        { script_index: 1, selected_ids: ['pz_out1_order'] },
      ],
    }))
    // Both panels retain their Applied badges without resetting each other
    const badges = Array.from(container.querySelectorAll('.paramize-applied-badge'))
    expect(badges).toHaveLength(2)
  })

  it('locks Script name during pending bridge batch retries, avoids double-renaming em-dash split names, and tracks post-save bridge renames (Findings #3, #5)', async () => {
    const leave = vi.fn()
    function LeaveBtn() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave bridge review</button>
    }
    const split0 = { name: 'Checkout Flow — Sign in', protocol: 'browser' as const, actions: [{ name: 'Open', type: 'navigate', target: '/' }] }
    const split1 = { name: 'Checkout Flow — Pay', protocol: 'browser' as const, actions: [{ name: 'Pay', type: 'navigate', target: '/pay' }] }
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: split0,
      scripts: [split0, split1],
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <LeaveBtn />
          <BrowserRecorderControlPanel sessionId="brec-1" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()
    await clickButton('Preview conversion')
    await flushPromises()

    const nameInput = () => container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    await setInputValue(nameInput(), 'Team A — Checkout')

    // 1) Definitive 400 validation error on first attempt clears operation and does NOT lock Script name
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(Object.assign(new Error('invalid folder'), { status: 400 }))
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(nameInput().disabled).toBe(false)

    // 2) Ambiguous network error retains operationId and locks Script name until retry completes
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error('network timeout'))
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(nameInput().disabled).toBe(true)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')?.textContent).toContain(
      'A previous save has not been confirmed',
    )
    const pendingOpId = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id

    // 3) Retry succeeds with exact same operationId and single-applied em-dash split names (no double prefixing)
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 2,
      scripts: [
        { id: 'b-1', name: 'Team A — Checkout — Sign in', protocol: 'browser', script: split0 },
        { id: 'b-2', name: 'Team A — Checkout — Pay', protocol: 'browser', script: split1 },
      ],
    })
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch.mock.calls[2][0]).toEqual(expect.objectContaining({
      operation_id: pendingOpId,
      scripts: [
        expect.objectContaining({ name: 'Team A — Checkout — Sign in' }),
        expect.objectContaining({ name: 'Team A — Checkout — Pay' }),
      ],
    }))
    expect(nameInput().disabled).toBe(false)
    await clickButton('Leave bridge review')
    expect(leave).toHaveBeenCalledTimes(1)

    // 4) In bridge mode, renaming after a completed save marks reviewUnsaved true again, and Discard changes restores the saved name
    await setInputValue(nameInput(), 'Team B — Checkout')
    await clickButton('Leave bridge review')
    expect(leave).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('Recording review has work that is not saved yet')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(2)
    expect(nameInput().value).toBe('Team A — Checkout')
  })

  it('keeps #browser-recording-script-name empty when cleared instead of snapping back to session.name, and clears preview on Discard changes (Findings #4, #6)', async () => {
    const leave = vi.fn()
    function LeaveBtn() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Shell action</button>
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockImplementationOnce(async (_id: string, req: { name?: string }) => ({
      source_secret_session_id: 'browser-sec-discard',
      script: { name: req.name || 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate', target: '/' }] },
      scripts: [{ name: req.name || 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate', target: '/' }] }],
      warnings: [],
      stats: {},
    }))

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <LeaveBtn />
          <BrowserRecorderControlPanel sessionId="brec-1" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    const nameInput = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    expect(nameInput.value).toBe('Checkout Flow')

    // Clearing the input stays empty and allows typing a fresh name cleanly
    await setInputValue(nameInput, '')
    expect(nameInput.value).toBe('')
    await setInputValue(nameInput, 'Fresh Name')
    expect(nameInput.value).toBe('Fresh Name')

    // Preview, then trigger non-unmounting shell action -> Discard changes clears preview & retires secret session
    await clickButton('Preview conversion')
    await flushPromises()
    expect(container.querySelector('[aria-label="Output 1: Fresh Name"]')).not.toBeNull()

    await clickButton('Shell action')
    expect(leave).not.toHaveBeenCalled()
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[aria-label="Output 1: Fresh Name"]')).toBeNull()
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'browser-sec-discard',
    })
  })

  it('disables sibling ParameterizationReview panels and keeps previewParameterizationApplying true until all applying outputs settle (Round 2 Medium #2)', async () => {
    const busyStates: boolean[] = []
    const out0 = {
      name: 'Checkout — Login',
      protocol: 'browser' as const,
      actions: [{ name: 'Open login', type: 'navigate', target: 'https://shop.example/login?user=alice' }],
    }
    const out1 = {
      name: 'Checkout — Order',
      protocol: 'browser' as const,
      actions: [{ name: 'Open order', type: 'navigate', target: 'https://shop.example/orders?id=42' }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: out0,
      scripts: [out0, out1],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [
          {
            id: 'pz_out0',
            kind: 'data_param',
            var_name: 'login_user',
            replacement: '{{var.login_user}}',
            confidence: 0.9,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: true,
            high_risk: false,
            script_name: 'Checkout — Login',
          },
          {
            id: 'pz_out1',
            kind: 'data_param',
            var_name: 'order_id',
            replacement: '{{var.order_id}}',
            confidence: 0.9,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: true,
            high_risk: false,
            script_name: 'Checkout — Order',
          },
        ],
        summary: { total: 2 },
      },
    })

    let resolveOut0!: (value: unknown) => void
    apiMock.applyBrowserRecordingImportParameterization.mockImplementationOnce(
      () => new Promise(resolve => { resolveOut0 = resolve }),
    )

    await renderPanel({ onOperationBusyChange: busy => busyStates.push(busy) })
    await clickButton('Preview conversion')
    await flushPromises()

    const panels = () => Array.from(container.querySelectorAll<HTMLElement>('.paramize-review'))
    const saveBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(b => b.textContent?.includes('Save unverified draft'))!
    expect(panels()).toHaveLength(2)
    expect(panels()[0]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.disabled).toBe(false)
    expect(panels()[1]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.disabled).toBe(false)

    // Start Output 0 apply -> sibling Output 1 panel and Save button disable immediately and operationBusy is true
    await act(async () => {
      panels()[0]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.click()
    })
    expect(panels()[0]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.disabled).toBe(true)
    expect(panels()[1]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.disabled).toBe(true)
    expect(panels()[1]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.disabled).toBe(true)
    expect(saveBtn().disabled).toBe(true)
    expect(busyStates[busyStates.length - 1]).toBe(true)

    // Settle Output 0 -> Output 1 re-enables and operationBusy clears
    await act(async () => {
      resolveOut0({
        script: { ...out0, actions: [{ ...out0.actions[0], target: 'https://shop.example/login?user={{var.login_user}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_out0' }],
        applied_count: 1,
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(panels()[1]!.querySelector<HTMLButtonElement>('.paramize-review-header button')!.disabled).toBe(false)
    expect(panels()[1]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.disabled).toBe(false)
    expect(saveBtn().disabled).toBe(false)
    expect(busyStates[busyStates.length - 1]).toBe(false)
  })

  it('unlocks #browser-recording-script-name and marks preview unsaved when a step is excluded or a replay selector is promoted after a controller save (Round 2 Medium #3)', async () => {
    const leave = vi.fn()
    function LeaveBtn() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave review</button>
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.updateBrowserRecordingStep
      .mockResolvedValueOnce({
        session: {
          ...stoppedSession,
          step_count: 1,
          steps: [
            { ...stoppedSession.steps[0], excluded: true },
            stoppedSession.steps[1],
          ],
        },
      })
      .mockResolvedValueOnce({
        session: {
          ...stoppedSession,
          steps: [
            stoppedSession.steps[0],
            { ...stoppedSession.steps[1], candidates: [{ kind: 'css', value: '#signin-btn', confidence: 95 }] },
          ],
        },
      })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <LeaveBtn />
          <BrowserRecorderControlPanel sessionId="brec-1" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1) Preview and save on controller -> #browser-recording-script-name locks and review is clean
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()

    const nameInput = () => container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    expect(nameInput().disabled).toBe(true)
    await clickButton('Leave review')
    expect(leave).toHaveBeenCalledTimes(1)

    // 2) Exclude step #1 -> advances previewReviewGeneration, unlocks #browser-recording-script-name, and marks review dirty
    await openReviewTab('Captured steps')
    const excludeBtn = container.querySelector<HTMLButtonElement>('.brp-step-actions button[title="Exclude"]')!
    await act(async () => { excludeBtn.click() })
    await flushPromises()
    expect(nameInput().disabled).toBe(false)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).toBeNull()

    await clickButton('Leave review')
    expect(leave).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('Recording review has work that is not saved yet')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!.click()
    })

    // 3) Preview, verify, and save again -> locked; then promote replay selector -> unlocks and marks review dirty again!
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Review')
    await clickButton('Verify output 1')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(nameInput().disabled).toBe(true)

    await clickButton('Promote Replay Selector')
    await flushPromises()
    expect(nameInput().disabled).toBe(false)
    await clickButton('Leave review')
    expect(leave).toHaveBeenCalledTimes(1)
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!.click()
    })
  })

  it('discards orphaned secret sessions and suppresses late drafts/errors when Discard changes runs while preview or Salesforce conversion is in flight (Round 2 Medium #4)', async () => {
    const leave = vi.fn()
    function LeaveBtn() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Shell navigate</button>
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...salesforceStoppedSession, project_id: 'project-1' } })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <LeaveBtn />
          <BrowserRecorderControlPanel sessionId="brec-1" />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // Part A: Seed dirty Salesforce draft, start previewBrowserRecordingConversion in flight, then Discard changes before preview settles!
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    expect(container.textContent).toContain('Salesforce HTTP draft:')

    let resolvePreview!: (value: unknown) => void
    apiMock.previewBrowserRecordingConversion.mockImplementationOnce(
      () => new Promise(resolve => { resolvePreview = resolve }),
    )
    await clickButton('Preview conversion')
    await clickButton('Shell navigate')
    expect(leave).not.toHaveBeenCalled()
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)

    // Settle late preview with a source_secret_session_id -> must NOT resurrect preview AND must discard orphaned secret session!
    apiMock.discardImportSecretSession.mockClear()
    await act(async () => {
      resolvePreview({
        source_secret_session_id: 'orphaned-preview-sec',
        script: { name: 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate', target: '/' }] },
        scripts: [{ name: 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate', target: '/' }] }],
        warnings: [],
        stats: {},
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('[aria-label="Output 1: Checkout Flow"]')).toBeNull()
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'orphaned-preview-sec',
    })

    // Part B: Seed dirty preview, start Review Salesforce HTTP draft in flight, then Discard changes before importSalesforce settles!
    await clickButton('Preview conversion')
    await flushPromises()
    expect(container.querySelector('[aria-label="Output 1: Checkout Flow"]')).not.toBeNull()

    let resolveSalesforce!: (value: unknown) => void
    apiMock.importSalesforce.mockImplementationOnce(
      () => new Promise(resolve => { resolveSalesforce = resolve }),
    )
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Shell navigate')
    expect(leave).toHaveBeenCalledTimes(1)
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(2)

    apiMock.discardImportSecretSession.mockClear()
    await act(async () => {
      resolveSalesforce({
        source_secret_session_id: 'orphaned-sf-sec',
        scripts: [],
        script: {
          name: 'Checkout Flow Salesforce HTTP',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://acme.my.salesforce.com' },
          actions: [{ name: 'Aura Bootstrap', type: 'request', method: 'POST', target: '/aura' }],
        },
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).not.toContain('Salesforce HTTP draft:')
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'orphaned-sf-sec',
    })
  })

  it('suppresses spurious credential-attention error banners when Discard changes runs while credential commit() is in flight (Round 3 Low #2)', async () => {
    const leave = vi.fn()
    const onImported = vi.fn()
    const onEdit = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())

    function GuardedCredentialShell() {
      const runner = useNavigationGuardRunner()
      return (
        <div>
          <button type="button" onClick={() => runner.runGuarded(leave)}>
            Shell navigate
          </button>
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </div>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedCredentialShell />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1) Preview with credentials, click Save while applyBrowserRecordingSecretBindings is held in flight, then Discard changes!
    await clickButton('Preview conversion')
    await flushPromises()
    await openReviewTab('Credentials')
    expect(container.querySelector('.brp-credentials-panel')?.textContent).toContain('Credential groups (1)')

    let resolveSaveBindings!: (value: unknown) => void
    apiMock.applyBrowserRecordingSecretBindings.mockImplementationOnce(
      () => new Promise(resolve => { resolveSaveBindings = resolve }),
    )
    await clickButton('Save unverified draft · 1 secret to configure')
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(1)

    await clickButton('Shell navigate')
    expect(leave).not.toHaveBeenCalled()
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)

    // Resolve in-flight applyBrowserRecordingSecretBindings after discard -> must NOT show "Not saved: the credential review above needs attention"!
    await act(async () => {
      resolveSaveBindings({
        script: {
          ...credentialScript,
          config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
        },
        secret_binding_requirements: [],
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="recording-save-feedback"]')).toBeNull()
    expect(container.textContent).not.toContain('Not saved: the credential review above needs attention')
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()

    // 2) Same check for Open in Visual Editor while applyBrowserRecordingSecretBindings is held in flight!
    await clickButton('Preview conversion')
    await flushPromises()

    let resolveOpenBindings!: (value: unknown) => void
    apiMock.applyBrowserRecordingSecretBindings.mockImplementationOnce(
      () => new Promise(resolve => { resolveOpenBindings = resolve }),
    )
    await clickButton('Open in Visual Editor')
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(2)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(2)

    await act(async () => {
      resolveOpenBindings({
        script: {
          ...credentialScript,
          config: { http: { auth: { password: '{{secret.LOGIN_PASSWORD}}' } } },
        },
        secret_binding_requirements: [],
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="recording-save-feedback"]')).toBeNull()
    expect(container.textContent).not.toContain('Not opened: the credential review above needs attention')
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('guards in-flight bridge attestation and persistence across Discard changes on the same sessionId and prompts before unmounting dirty sibling drafts on Open in Visual Editor (Round 4 High #1 & High #2)', async () => {
    const leave = vi.fn()
    const onImported = vi.fn()
    const onEdit = vi.fn()
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    const browserDraft = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example.com' }],
    }
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:49152', token: 'tok', session_id: 'ws-r4' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...salesforceStoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserDraft,
      scripts: [browserDraft],
      warnings: [],
      stats: {},
      parameterization: { suggestions: [], summary: { total: 0 } },
    })

    function GuardedBridgeShell() {
      const runner = useNavigationGuardRunner()
      capturedRunner = runner
      return (
        <div>
          <button type="button" onClick={() => runner.runGuarded(leave)}>
            Shell navigate
          </button>
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </div>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedBridgeShell />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1) Discarding mid-attestBridgedBrowserRecordingImport prevents commitGenericImportBatch from running!
    await clickButton('Preview conversion')
    await flushPromises()

    let resolveAttest!: (value: unknown) => void
    apiMock.attestBridgedBrowserRecordingImport.mockImplementationOnce(
      () => new Promise(resolve => { resolveAttest = resolve }),
    )
    await clickButton('Save unverified draft')
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveAttest({ script: browserDraft, scripts: [browserDraft] })
      await Promise.resolve()
    })
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()

    // 2a) Discarding mid-commitGenericImportBatch when it rejects suppresses pendingBridgeBatchSave and stale error banners!
    await clickButton('Preview conversion')
    await flushPromises()
    apiMock.attestBridgedBrowserRecordingImport.mockResolvedValue({ script: browserDraft, scripts: [browserDraft] })

    let rejectBatch!: (reason: Error) => void
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise((_, reject) => { rejectBatch = reject }),
    )
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()

    await act(async () => {
      rejectBatch(new Error('socket reset during discarded save'))
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')).toBeNull()
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).toBeNull()
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(false)

    // 2b) Discarding mid-commitGenericImportBatch, immediately starting a fresh preview on the same sessionId, and resolving the old batch:
    //     calls onImported with stayInImportReview: true and keeps the new preview dirty!
    await clickButton('Preview conversion')
    await flushPromises()

    let resolveBatch!: (value: unknown) => void
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise(resolve => { resolveBatch = resolve }),
    )
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()

    // Start a fresh preview (new generation) while the discarded batch is still in flight
    await clickButton('Preview conversion')
    await flushPromises()
    expect(capturedRunner!.hasDirtyGuard()).toBe(true)

    await act(async () => {
      resolveBatch({
        count: 1,
        scripts: [{ id: 'saved-old-gen', name: 'Checkout Flow', protocol: 'browser', version: '1' }],
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith({
      scripts: [expect.objectContaining({ id: 'saved-old-gen' })],
      stayInImportReview: true,
    })
    // New preview remains dirty!
    expect(capturedRunner!.hasDirtyGuard()).toBe(true)

    // 3) High #2: With BOTH preview and Salesforce HTTP draft unsaved and direct onEdit, clicking Open in Visual Editor prompts UnsavedChangesModal!
    apiMock.importSalesforce.mockResolvedValueOnce({
      scripts: [],
      script: {
        name: 'Checkout Flow Salesforce HTTP',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [{ name: 'Aura Bootstrap', type: 'request', method: 'POST', target: '/aura' }],
      },
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    })
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Unsaved')

    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!.click()
    })
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Salesforce HTTP draft:')
  })

  it('guards rename-revert Discard changes during in-flight save and UnappliedParameterizationModal applySelected() (Round 5 High #1)', async () => {
    const leave = vi.fn()
    const onImported = vi.fn()
    const onEdit = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })

    const browserDraft = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Navigate', type: 'navigate' as const, target: 'https://shop.example/orders?id=42' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserDraft,
      scripts: [browserDraft],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_order',
          kind: 'data_param',
          var_name: 'order_id',
          replacement: '{{var.order_id}}',
          confidence: 0.7,
          rule_id: 'data_param.query',
          rationale: 'query id',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: unknown[]) => ({
      script: scripts[0],
      scripts,
    }))

    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    function GuardedRenameShell({ siblingDirty }: { siblingDirty: boolean }) {
      const runner = useNavigationGuardRunner()
      capturedRunner = runner
      useUnsavedWorkGuard('SiblingGuard', 'Recording profiles', siblingDirty, () => {})
      return (
        <div>
          <button type="button" onClick={() => runner.runGuarded(leave)}>
            Shell navigate
          </button>
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </div>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedRenameShell siblingDirty />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    await clickButton('Preview conversion')
    await flushPromises()

    // Save first at 'Checkout Flow' with stayInImportReview: true (because SiblingGuard is dirty)
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: 'saved-1', name: 'Checkout Flow', protocol: 'browser', version: '1', script: browserDraft }],
    })
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenLastCalledWith(expect.objectContaining({ stayInImportReview: true }))

    // Clear SiblingGuard so BrowserRecorderControlPanel is the only guard
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardedRenameShell siblingDirty={false} />
        </NavigationGuardProvider>,
      )
    })
    // Wait — re-rendering inside the same NavigationGuardProvider preserves BrowserRecorderControlPanel state:
    // Note: root.render with the same <NavigationGuardProvider><GuardedRenameShell siblingDirty={false} /></NavigationGuardProvider>
    // keeps the same tree instance!
    await flushPromises()
    expect(capturedRunner!.hasDirtyGuard()).toBe(false)

    // (a) Rename to 'Checkout Renamed', start Save in flight, then Discard changes!
    const nameInput = container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    await setInputValue(nameInput, 'Checkout Renamed')
    expect(capturedRunner!.hasDirtyGuard()).toBe(true)

    let resolveRenameBatch!: (value: unknown) => void
    apiMock.commitGenericImportBatch.mockImplementationOnce(
      () => new Promise(resolve => { resolveRenameBatch = resolve }),
    )
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(1)
    // Name reverted to saved 'Checkout Flow' and guard stays clean!
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.value).toBe('Checkout Flow')
    expect(capturedRunner!.hasDirtyGuard()).toBe(false)

    // Late batch resolution must publish with stayInImportReview: true and NOT overwrite savedScriptName!
    await act(async () => {
      resolveRenameBatch({
        count: 1,
        scripts: [{ id: 'saved-renamed', name: 'Checkout Renamed', protocol: 'browser', version: '1', script: { ...browserDraft, name: 'Checkout Renamed' } }],
      })
      await Promise.resolve()
    })
    await flushPromises()
    expect(onImported).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: 'saved-renamed' })],
      stayInImportReview: true,
    })
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.value).toBe('Checkout Flow')
    expect(capturedRunner!.hasDirtyGuard()).toBe(false)

    // (b) Discard changes while UnappliedParameterizationModal applySelected() is in flight!
    await setInputValue(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!, 'Checkout Flow v2')
    await openReviewTab('Data & parameters')
    const suggestionCheckbox = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input[type="checkbox"]')!
    await act(async () => { suggestionCheckbox.click() })
    expect(suggestionCheckbox.checked).toBe(true)

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(document.body.textContent).toContain('Unapplied parameterization')

    let resolveParamApply!: (value: unknown) => void
    apiMock.applyBrowserRecordingImportParameterization.mockImplementationOnce(
      () => new Promise(resolve => { resolveParamApply = resolve }),
    )
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Apply selected changes')!.click()
    })
    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(1)

    await clickButton('Shell navigate')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    await flushPromises()
    expect(leave).toHaveBeenCalledTimes(2)
    expect(document.body.textContent).not.toContain('Unapplied parameterization')

    apiMock.commitGenericImportBatch.mockClear()
    await act(async () => {
      resolveParamApply({
        script: { ...browserDraft, actions: [{ name: 'Navigate', type: 'navigate', target: 'https://shop.example/orders?id={{var.order_id}}' }] },
        diffs: [],
        applied_count: 1,
      })
      await Promise.resolve()
    })
    await flushPromises()
    // Post-apply save must NOT fire after Discard changes!
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
  })

  it('locks credential-preserving drafts after stayInImportReview save, reuses saved records on Open in Visual Editor without 409, and still prompts UnappliedParameterizationModal on post-save param edits (Round 5 High #3)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...salesforceStoppedSession, project_id: 'project-1' },
    })

    const preservedPreviewScript = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'fill' as const, target: '#pw', value: '[REDACTED]' }],
      metadata: { import: { preserved: { server_import_attestation_v1: 'preview-att-token' } } },
    }
    const preservedReq = {
      ...credentialRequirement,
      destination_value_preserved: true,
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: preservedPreviewScript,
      scripts: [preservedPreviewScript],
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      warnings: [],
      stats: {},
      secret_binding_requirements: [preservedReq],
      parameterization: {
        suggestions: [{
          id: 'pz_pw',
          kind: 'data_param',
          var_name: 'user_param',
          replacement: '{{var.user_param}}',
          confidence: 0.7,
          rule_id: 'data_param.input',
          rationale: 'input',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: unknown[]) => ({
      script: scripts[0],
      scripts,
    }))
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: 'stored-cred-preview', name: 'Checkout Flow', protocol: 'browser', version: '1', script: preservedPreviewScript }],
    })

    const preservedSfScript = {
      name: 'Checkout Flow Salesforce HTTP',
      version: '1.0.0',
      protocol: 'http' as const,
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [{ name: 'Aura Bootstrap', type: 'request' as const, method: 'POST', target: '/aura' }],
      metadata: { import: { preserved: { server_import_attestation_v1: 'sf-att-token' } } },
    }
    apiMock.importSalesforce.mockResolvedValueOnce({
      scripts: [preservedSfScript],
      script: preservedSfScript,
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      secret_binding_requirements: [{
        id: 'sf-secret-1',
        path: '/actions/0/headers/Authorization',
        occurrence: 0,
        label: 'Authorization',
        context: 'Aura Bootstrap',
        suggested_name: 'SF_TOKEN',
        destination_value_preserved: true,
      }],
      parameterization: {
        suggestions: [{
          id: 'pz_sf',
          kind: 'correlation',
          var_name: 'sf_ctx',
          replacement: '{{var.sf_ctx}}',
          confidence: 0.8,
          rule_id: 'sf.ctx',
          rationale: 'aura ctx',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // Generate BOTH credential-preserving preview and credential-preserving Salesforce draft
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    // 1) Save preview -> stays in review because Salesforce draft is still dirty!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: 'stored-cred-preview' })],
      stayInImportReview: true,
    })

    // Preview script name, SecretBindingReview, and ParameterizationReview are now LOCKED even in bridge mode!
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(true)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')?.textContent).toContain(
      'Saved — open in Visual Editor to rename or edit',
    )
    const previewConvertSection = container.querySelector('.brp-convert')!
    await openReviewTab('Data & parameters')
    const previewParamCheckbox = previewConvertSection.querySelector<HTMLInputElement>('.brp-data-panel .paramize-review .paramize-item input[type="checkbox"]')!
    expect(previewParamCheckbox.disabled).toBe(true)
    await openReviewTab('Credentials')
    const previewSecretReview = previewConvertSection.querySelector('.brp-credentials-panel .secret-binding-review')!
    const previewSecretInputs = Array.from(previewSecretReview.querySelectorAll<HTMLInputElement>('input'))
    expect(previewSecretInputs.length).toBeGreaterThan(0)
    expect(previewSecretInputs.every(input => input.disabled)).toBe(true)

    // 2) Save Salesforce draft while another guard is dirty -> stays in review and locks Salesforce controls too!
    let setOtherDirty!: (dirty: boolean) => void
    function WrapperWithToggleGuard() {
      const [otherDirty, setDirty] = useState(true)
      setOtherDirty = setDirty
      useUnsavedWorkGuard('ExternalGuard', 'Profile draft', otherDirty, () => setDirty(false))
      return <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <WrapperWithToggleGuard />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // Re-preview & re-review in the fresh wrapper to test both preview and Salesforce reuse end-to-end
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: preservedPreviewScript,
      scripts: [preservedPreviewScript],
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      warnings: [],
      stats: {},
      secret_binding_requirements: [preservedReq],
    })
    apiMock.importSalesforce.mockResolvedValueOnce({
      scripts: [preservedSfScript],
      script: preservedSfScript,
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      secret_binding_requirements: [{
        id: 'sf-secret-1',
        path: '/actions/0/headers/Authorization',
        occurrence: 0,
        label: 'Authorization',
        context: 'Aura Bootstrap',
        suggested_name: 'SF_TOKEN',
        destination_value_preserved: true,
      }],
      parameterization: {
        suggestions: [{
          id: 'pz_sf',
          kind: 'correlation',
          var_name: 'sf_ctx',
          replacement: '{{var.sf_ctx}}',
          confidence: 0.8,
          rule_id: 'sf.ctx',
          rationale: 'aura ctx',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.commitGenericImportBatch
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'stored-cred-preview-2', name: 'Checkout Flow', protocol: 'browser', version: '1', script: preservedPreviewScript }],
      })
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'stored-cred-sf-2', name: 'Checkout Flow Salesforce HTTP', protocol: 'http', version: '1', script: preservedSfScript }],
      })

    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()

    // Salesforce ParameterizationReview & SecretBindingReview are locked after credential-preserving save!
    const sfSummary = Array.from(container.querySelectorAll('.brp-preview-summary')).find(el =>
      el.textContent?.includes('Salesforce HTTP draft:'),
    )!
    expect(sfSummary.querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!.disabled).toBe(true)
    const sfSecretInputs = Array.from(sfSummary.querySelectorAll<HTMLInputElement>('.secret-binding-review input'))
    expect(sfSecretInputs.length).toBeGreaterThan(0)
    expect(sfSecretInputs.every(input => input.disabled)).toBe(true)

    // Clean external guard, then click 'Save and open in Visual Editor' AND 'Save and open Salesforce draft':
    // BOTH reuse cached StoredScripts via onImported WITHOUT calling attestBridgedBrowserRecordingImport or commitGenericImportBatch!
    await act(async () => { setOtherDirty(false) })
    await flushPromises()
    apiMock.attestBridgedBrowserRecordingImport.mockClear()
    apiMock.commitGenericImportBatch.mockClear()
    onImported.mockClear()

    await clickButton('Save and open in Visual Editor')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).not.toHaveBeenCalled()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: 'stored-cred-preview-2' })],
    })

    await clickButton('Save and open Salesforce draft')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: 'stored-cred-sf-2' })],
    })

    // 3) Non-credential stayInImportReview save: modifying ParameterizationReview afterwards MUST open UnappliedParameterizationModal on Save!
    await act(async () => { setOtherDirty(true) })
    const nonCredDraft = {
      name: 'Plain Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Navigate', type: 'navigate' as const, target: 'https://shop.example/items?q=shoes' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: nonCredDraft,
      scripts: [nonCredDraft],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_q',
          kind: 'data_param',
          var_name: 'search_q',
          replacement: '{{var.search_q}}',
          confidence: 0.7,
          rule_id: 'data_param.query',
          rationale: 'query q',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.commitGenericImportBatch.mockResolvedValueOnce({
      count: 1,
      scripts: [{ id: 'stored-plain-1', name: 'Plain Flow', protocol: 'browser', version: '1', script: nonCredDraft }],
    })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(onImported).toHaveBeenLastCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'stored-plain-1' })],
      stayInImportReview: true,
    }))

    // Modify ParameterizationReview checkbox AFTER saving -> remains enabled for non-credential draft and prompts modal on Save!
    await openReviewTab('Data & parameters')
    const plainCheckbox = container.querySelector('.brp-data-panel .paramize-item input[type="checkbox"]') as HTMLInputElement
    expect(plainCheckbox.disabled).toBe(false)
    await act(async () => { plainCheckbox.click() })
    expect(plainCheckbox.checked).toBe(true)

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(document.body.textContent).toContain('Unapplied parameterization')
  })

  it('reuses cached attested scripts and operation_id on bridge uncertain retries when applyBrowserRecordingSecretBindings strips bound requirements to [], and keeps NavigationGuard clean on window focus (Round 7 High #1 & #2)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue(credentialPreviewResult())
    // Real Go backend strips resolved requirements (returning [] when all bound).
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({ bindings }: { bindings: Array<{ secret_name: string }> }) => ({
      script: { ...credentialScript, config: { http: { auth: { password: `{{secret.${bindings[0]?.secret_name || 'LOGIN_PASSWORD'}}}` } } } },
      secret_binding_requirements: [],
    }))
    let attestCalls = 0
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => {
      attestCalls += 1
      const stamped = scripts.map(script => ({
        ...script,
        metadata: {
          import: {
            source: 'browser_recorder',
            preserved: {
              server_import_attestation_v1: `attestation-seq-${attestCalls}`,
              protected_credential_token: `protected:${attestCalls}`,
            },
          },
        },
      }))
      return {
        script: stamped[0],
        scripts: stamped,
        import_draft_expires_at: new Date(Date.now() + 15 * 60_000).toISOString(),
      }
    })

    let secretConfigured = false
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: _projectId,
      capabilities: {
        provider: 'database_encrypted',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
      secrets: names.map(name => ({ name, configured: secretConfigured })),
    }))

    let setSiblingDirty!: (dirty: boolean) => void
    let capturedRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    function FocusTestShell() {
      const [siblingDirty, setDirty] = useState(true)
      setSiblingDirty = setDirty
      const runner = useNavigationGuardRunner()
      capturedRunner = runner
      useUnsavedWorkGuard('SiblingGuard', 'Profile draft', siblingDirty, () => setDirty(false))
      return <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <FocusTestShell />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    await clickButton('Preview conversion')
    await flushPromises()
    expect(container.textContent).toContain('Save unverified draft · 1 secret to configure')

    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'stored-all-bound', name: 'Checkout Flow', protocol: 'browser', version: '1', script: credentialScript }],
      })

    // Attempt 1: binds LOGIN_PASSWORD (remaining = []), calls attest #1, fails on commitGenericImportBatch
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
    const firstBatchPayload = JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[0][0])
    const op1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id

    // Attempt 2 (unchanged retry): MUST skip attestBridgedBrowserRecordingImport and resubmit the exact attested payload + operation_id!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(op1)
    expect(JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[1][0])).toBe(firstBatchPayload)
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenLastCalledWith(expect.objectContaining({ stayInImportReview: true }))

    // Clear SiblingGuard -> guard is clean, and dispatching window focus keeps guard clean and reuses savedPreviewRecord
    await act(async () => { setSiblingDirty(false) })
    await flushPromises()
    expect(capturedRunner!.hasDirtyGuard()).toBe(false)

    secretConfigured = true
    await act(async () => {
      window.dispatchEvent(new Event('focus'))
    })
    await flushPromises()
    expect(capturedRunner!.hasDirtyGuard()).toBe(false)

    apiMock.attestBridgedBrowserRecordingImport.mockClear()
    apiMock.commitGenericImportBatch.mockClear()
    onImported.mockClear()
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).not.toHaveBeenCalled()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [expect.objectContaining({ id: 'stored-all-bound' })],
    })
  })

  it('preserves operation_id and cached attestation across mixed-requirement ([Req A bound, Req B preserved]) uncertain retries, and mints a fresh attestation + operation_id when Req B is edited (Round 7 High #1 & #2)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        project_id: 'project-1',
        har_available: true,
        start_url: 'https://acme.my.salesforce.com',
      },
    })

    const reqBound = {
      ...credentialRequirement,
      id: 'req-bound-a',
      path: '/config/http/auth/password',
      label: 'Login password',
      suggested_name: 'LOGIN_PASSWORD',
      destination_value_preserved: false,
    }
    const reqPreserved = {
      id: 'req-preserved-b',
      kind: 'api_key' as const,
      path: '/actions/0/headers/X-Api-Key',
      label: 'Checkout API key',
      suggested_name: 'CHECKOUT_API_KEY',
      required: false,
      destination_value_preserved: true,
      project_secret_binding_available: true,
    }
    let activePreviewReqs = [reqBound, reqPreserved]
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      ...credentialPreviewResult(),
      secret_binding_requirements: activePreviewReqs,
    })
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({ script, bindings }: { script: Record<string, unknown>; bindings: Array<{ requirement_id: string; secret_name: string }> }) => {
      const boundIds = new Set(bindings.map(b => b.requirement_id))
      activePreviewReqs = activePreviewReqs.filter(r => !boundIds.has(r.id))
      return {
        script: {
          ...script,
          metadata: { bound_secrets: bindings.map(b => `${b.requirement_id}:${b.secret_name}`) },
        },
        secret_binding_requirements: activePreviewReqs,
      }
    })

    const sfReqBound = {
      id: 'sf-req-a',
      kind: 'bearer_token' as const,
      path: '/config/http/auth/token',
      label: 'Salesforce bearer token',
      suggested_name: 'SF_BEARER_TOKEN',
      required: true,
      destination_value_preserved: false,
    }
    const sfReqPreserved = {
      id: 'sf-req-b',
      kind: 'cookie' as const,
      path: '/actions/0/headers/Cookie',
      label: 'Salesforce session cookie',
      suggested_name: 'SF_SESSION_COOKIE',
      required: false,
      destination_value_preserved: true,
      project_secret_binding_available: true,
    }
    let activeSfReqs = [sfReqBound, sfReqPreserved]
    apiMock.importSalesforce.mockResolvedValue({
      script: {
        name: 'Checkout Salesforce HTTP',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura' }],
      },
      scripts: [],
      secret_binding_requirements: activeSfReqs,
      warnings: [],
      stats: { converted_actions: 1 },
    })
    apiMock.applySecretBindings.mockImplementation(async ({ script, bindings }: { script: Record<string, unknown>; bindings: Array<{ requirement_id: string; secret_name: string }> }) => {
      const boundIds = new Set(bindings.map(b => b.requirement_id))
      activeSfReqs = activeSfReqs.filter(r => !boundIds.has(r.id))
      return {
        script: {
          ...script,
          metadata: { bound_secrets: bindings.map(b => `${b.requirement_id}:${b.secret_name}`) },
        },
        secret_binding_requirements: activeSfReqs,
      }
    })

    let attestSeq = 0
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => {
      attestSeq += 1
      const stamped = scripts.map(script => ({
        ...script,
        metadata: {
          ...(script.metadata as Record<string, unknown> | undefined),
          import: {
            source: 'browser_recorder',
            preserved: {
              server_import_attestation_v1: `mixed-att-${attestSeq}`,
              protected_credential_token: `protected:mixed-${attestSeq}`,
            },
          },
        },
      }))
      return {
        script: stamped[0],
        scripts: stamped,
        import_draft_expires_at: new Date(Date.now() + 15 * 60_000).toISOString(),
      }
    })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    // --- Part A: Bridge Preview Mixed Requirements ([reqBound, reqPreserved] -> [reqPreserved]) ---
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'stored-mixed-preview', name: 'Checkout Flow', protocol: 'browser', version: '1', script: credentialScript }],
      })

    // Attempt 1: binds reqBound -> remaining = [reqPreserved], attest #1, fails 502
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    const previewCall0 = JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[0][0])
    const previewOp1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id

    // Attempt 2 (unchanged retry after SecretBindingReview re-rendered with [reqPreserved]):
    // MUST skip attestBridgedBrowserRecordingImport and preserve exact operation_id + attested payload!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(previewOp1)
    expect(JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[1][0])).toBe(previewCall0)

    // Attempt 3: switch remaining reqPreserved to Use project secret -> calls attest #2 and mints fresh previewOp2!
    await openReviewTab('Credentials')
    const previewSecretReview = container.querySelector<HTMLElement>('.brp-credentials-panel .secret-binding-review')!
    const useProjectSecretRadio = Array.from(previewSecretReview.querySelectorAll<HTMLInputElement>('input[type="radio"]'))
      .find(radio => radio.id.endsWith('-project-secret'))!
    await act(async () => { useProjectSecretRadio.click() })
    await flushPromises()

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(2)
    const previewOp2 = apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id
    expect(previewOp2).not.toBe(previewOp1)

    // --- Part B: Salesforce Draft Mixed Requirements ([sfReqBound, sfReqPreserved] -> [sfReqPreserved]) ---
    apiMock.commitGenericImportBatch.mockClear()
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'stored-mixed-sf', name: 'Checkout Salesforce HTTP', protocol: 'http', version: '1' }],
      })

    await openReviewTab('Salesforce HTTP draft')
    await clickButton('Save Salesforce HTTP')
    await flushPromises()
    const sfOp1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id

    await clickButton('Save Salesforce HTTP')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id).toBe(sfOp1)

    const sfSecretReview = container.querySelector<HTMLElement>('.brp-preview-summary .secret-binding-review')!
    const sfUseProjectSecretRadio = Array.from(sfSecretReview.querySelectorAll<HTMLInputElement>('input[type="radio"]'))
      .find(radio => radio.id.endsWith('-project-secret'))!
    await act(async () => { sfUseProjectSecretRadio.click() })
    await flushPromises()

    await clickButton('Save Salesforce HTTP')
    await flushPromises()
    const sfOp2 = apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id
    expect(sfOp2).not.toBe(sfOp1)
  })

  it('clears pendingBridgeBatchSave and unlocks Script Name when toggling conversion options or applying parameterization after an uncertain bridge failure (Round 7 Low #4)', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: {
        name: 'Checkout Flow',
        protocol: 'browser',
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: 'shoes' }],
      },
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz-low4',
          kind: 'data_param',
          var_name: 'query',
          replacement: '{{var.query}}',
          confidence: 0.9,
          rule_id: 'data_param.input',
          rationale: 'search input',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.applyImportParameterization.mockResolvedValue({
      script: {
        name: 'Checkout Flow',
        protocol: 'browser',
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: '{{var.query}}' }],
      },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/value', suggestion_id: 'pz-low4' }],
      applied_count: 1,
    })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    // 1) Uncertain bridge failure locks Script Name and shows retry note; applying parameterization unlocks it!
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error('502 Bad Gateway'))
    await clickButton('Save unverified draft')
    await flushPromises()

    const nameInput = () => container.querySelector<HTMLInputElement>('#browser-recording-script-name')!
    expect(nameInput().disabled).toBe(true)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).not.toBeNull()

    await openReviewTab('Data & parameters')
    const paramCheckbox = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-review .paramize-item input[type="checkbox"]')!
    await act(async () => { paramCheckbox.click() })
    await clickButton('Apply selected (1)')
    await flushPromises()

    expect(nameInput().disabled).toBe(false)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).toBeNull()

    // 2) Uncertain bridge failure again -> toggling Parameterize inputs option also unlocks Script Name and clears note!
    apiMock.commitGenericImportBatch.mockRejectedValueOnce(new Error('502 Bad Gateway'))
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(nameInput().disabled).toBe(true)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).not.toBeNull()

    const paramInputsOption = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
      .find(label => label.textContent?.includes('Parameterize inputs'))!
      .querySelector('input')!
    await act(async () => { paramInputsOption.click() })
    await flushPromises()

    expect(nameInput().disabled).toBe(false)
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')).toBeNull()
  })

  it('preserves and merges previewSaveBindingsRef across controller-mode mixed retries and incremental bindings (Round 8 High #1a)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = null
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1' } })

    const reqBound = {
      ...credentialRequirement,
      id: 'ctrl-req-bound',
      path: '/config/http/auth/password',
      label: 'Login password',
      suggested_name: 'LOGIN_PASSWORD',
      destination_value_preserved: false,
      script_index: 0,
    }
    const reqPreserved = {
      id: 'ctrl-req-preserved',
      kind: 'api_key' as const,
      path: '/actions/0/headers/X-Api-Key',
      label: 'Checkout API key',
      suggested_name: 'CHECKOUT_API_KEY',
      required: false,
      destination_value_preserved: true,
      project_secret_binding_available: true,
      script_index: 0,
    }
    let activeReqs = [reqBound, reqPreserved]
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      ...credentialPreviewResult(),
      secret_binding_requirements: activeReqs,
    })
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({ script, bindings }: { script: Record<string, unknown>; bindings: Array<{ requirement_id: string; secret_name: string }> }) => {
      const boundIds = new Set(bindings.map(b => b.requirement_id))
      activeReqs = activeReqs.filter(r => !boundIds.has(r.id))
      return {
        script: { ...script },
        secret_binding_requirements: activeReqs,
      }
    })

    apiMock.convertBrowserRecording
      .mockRejectedValueOnce(new Error('transient DB timeout'))
      .mockRejectedValueOnce(new Error('transient DB timeout'))
      .mockResolvedValueOnce({
        script: { id: 'ctrl-saved-1', name: 'Checkout Flow', protocol: 'browser', version: '1', script: credentialScript },
        scripts: [{ id: 'ctrl-saved-1', name: 'Checkout Flow', protocol: 'browser', version: '1', script: credentialScript }],
      })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()

    // Attempt 1: binds ctrl-req-bound -> stripped to [ctrl-req-preserved], convertBrowserRecording fails
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording.mock.calls[0][1].secret_bindings).toEqual([
      { requirement_id: 'ctrl-req-bound', secret_name: 'LOGIN_PASSWORD', script_index: 0 },
    ])

    // Attempt 2 (unchanged retry when commit() is a no-op because only ctrl-req-preserved remains):
    // MUST still send ctrl-req-bound in secret_bindings!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(2)
    expect(apiMock.convertBrowserRecording.mock.calls[1][1].secret_bindings).toEqual([
      { requirement_id: 'ctrl-req-bound', secret_name: 'LOGIN_PASSWORD', script_index: 0 },
    ])

    // Attempt 3: switch remaining ctrl-req-preserved to Use project secret -> merges BOTH bindings!
    await openReviewTab('Credentials')
    const useProjectSecretRadio = Array.from(
      container.querySelectorAll<HTMLInputElement>('.brp-credentials-panel .secret-binding-review input[type="radio"]'),
    ).find(radio => radio.id.endsWith('-project-secret'))!
    await act(async () => { useProjectSecretRadio.click() })
    await flushPromises()

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(3)
    expect(apiMock.convertBrowserRecording.mock.calls[2][1].secret_bindings).toEqual([
      { requirement_id: 'ctrl-req-bound', secret_name: 'LOGIN_PASSWORD', script_index: 0 },
      { requirement_id: 'ctrl-req-preserved', secret_name: 'CHECKOUT_API_KEY', script_index: 0 },
    ])
  })

  it('preserves script 0 secret_bindings when script 1 throws a refreshable requirement error during dual-script controller save (Round 8 High #1b)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = null
    apiMock.getBrowserRecording.mockResolvedValue({ session: { ...stoppedSession, project_id: 'project-1', har_available: true } })

    const browserScript = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
    }
    const httpScript = {
      name: 'Checkout Flow (HTTP)',
      protocol: 'http' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'POST /login', type: 'http', method: 'POST', target: '/login' }],
    }
    const req0 = {
      id: 'dual-req-0',
      kind: 'password' as const,
      path: '/actions/0/value',
      label: 'Browser password',
      suggested_name: 'BROWSER_PASSWORD',
      required: true,
      script_index: 0,
      script_name: 'Checkout Flow',
    }
    const req1Stale = {
      id: 'dual-req-1-stale',
      kind: 'bearer_token' as const,
      path: '/config/http/auth/token',
      label: 'HTTP token',
      suggested_name: 'HTTP_TOKEN',
      required: true,
      script_index: 1,
      script_name: 'Checkout Flow (HTTP)',
    }
    const req1Fresh = {
      ...req1Stale,
      id: 'dual-req-1-fresh',
    }

    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserScript,
      scripts: [browserScript, httpScript],
      secret_binding_requirements: [req0, req1Stale],
      warnings: [],
      stats: {},
    })

    let script1FailedOnce = false
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({ script, script_index }: { script: Record<string, unknown>; script_index: number }) => {
      if (script_index === 0) {
        return { script: { ...script }, secret_binding_requirements: [] }
      }
      if (!script1FailedOnce) {
        script1FailedOnce = true
        throw Object.assign(new Error('requirements refreshed'), {
          code: 'secret_binding_requirements_changed',
          payload: { secret_binding_requirements: [req1Fresh] },
        })
      }
      return { script: { ...script }, secret_binding_requirements: [] }
    })

    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'dual-0', name: 'Checkout Flow', protocol: 'browser', version: '1', script: browserScript },
      scripts: [
        { id: 'dual-0', name: 'Checkout Flow', protocol: 'browser', version: '1', script: browserScript },
        { id: 'dual-1', name: 'Checkout Flow (HTTP)', protocol: 'http', version: '1', script: httpScript },
      ],
    })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()

    // Attempt 1: script 0 succeeds (dual-req-0 bound), script 1 throws refreshable error -> convertBrowserRecording not called yet
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()

    // Attempt 2: script 1 binds dual-req-1-fresh, and convertBrowserRecording receives BOTH script 0 and script 1 bindings!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording.mock.calls[0][1].secret_bindings).toEqual([
      { requirement_id: 'dual-req-0', secret_name: 'BROWSER_PASSWORD', script_index: 0 },
      { requirement_id: 'dual-req-1-fresh', secret_name: 'HTTP_TOKEN', script_index: 1 },
    ])
  })

  it('isolates previewBatchSaveRef and salesforceBatchSaveRef so saving one never clobbers an uncertain retry on the other (Round 8 High #2)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        project_id: 'project-1',
        har_available: true,
        start_url: 'https://acme.my.salesforce.com',
      },
    })
    let attestCalls = 0
    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => {
      attestCalls += 1
      const stamped = scripts.map(s => ({
        ...s,
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: `iso-att-${attestCalls}` } } },
      }))
      return { script: stamped[0], scripts: stamped }
    })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    apiMock.commitGenericImportBatch
      // 1) Preview save fails 502 (uncertain)
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      // 2) Salesforce save also fails 502 (uncertain)
      .mockRejectedValueOnce(new Error('502 Bad Gateway'))
      // 3) Salesforce retry succeeds with its own retained operation_id
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'sf-iso-1', name: 'Checkout Flow Salesforce HTTP', protocol: 'http', version: '1' }],
      })
      // 4) Preview retry STILL reuses its original operation_id AND cached attestation without re-calling attest!
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'preview-iso-1', name: 'Checkout Flow', protocol: 'browser', version: '1' }],
      })

    await clickButton('Save unverified draft')
    await flushPromises()
    const previewOp = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id
    const previewDigest = JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[0][0])
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)

    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    const sfOp = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id
    expect(sfOp).not.toBe(previewOp)

    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id).toBe(sfOp)
    // Preview's pendingBridgeBatchSave is STILL active!
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(true)

    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    expect(apiMock.commitGenericImportBatch.mock.calls[3][0].operation_id).toBe(previewOp)
    expect(JSON.stringify(apiMock.commitGenericImportBatch.mock.calls[3][0])).toBe(previewDigest)
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(false)
  })

  it('keeps Save enabled for post-expiry uncertain retries on both bridge preview and Salesforce drafts, and clears pending state on 409 import_draft_attestation_invalid (Round 8 High #3 & Medium #4)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        project_id: 'project-1',
        har_available: true,
        start_url: 'https://acme.my.salesforce.com',
      },
    })

    let nowMs = Date.parse('2026-11-22T12:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    try {
      const expiresSoon = '2026-11-22T12:05:00Z'
      const preservedPreviewReq = {
        id: 'exp-preview-preserved',
        kind: 'api_key' as const,
        path: '/actions/0/headers/X-Api-Key',
        label: 'API key',
        suggested_name: 'API_KEY',
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      }
      const preservedSfReq = {
        id: 'exp-sf-preserved',
        kind: 'cookie' as const,
        path: '/actions/0/headers/Cookie',
        label: 'Session cookie',
        suggested_name: 'SESSION_COOKIE',
        required: false,
        destination_value_preserved: true,
        project_secret_binding_available: true,
      }
      apiMock.previewBrowserRecordingConversion.mockResolvedValue({
        ...credentialPreviewResult(),
        import_draft_expires_at: expiresSoon,
        secret_binding_requirements: [preservedPreviewReq],
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: expiresSoon,
      }))
      apiMock.importSalesforce.mockResolvedValue({
        script: {
          name: 'Checkout Salesforce HTTP',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://acme.my.salesforce.com' },
          actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura' }],
        },
        scripts: [],
        import_draft_expires_at: expiresSoon,
        secret_binding_requirements: [preservedSfReq],
        warnings: [],
        stats: { converted_actions: 1 },
      })

      await renderPanel({ onImported, onEdit })
      await clickButton('Preview conversion')
      await flushPromises()
      await clickButton('Review Salesforce HTTP draft')
      await flushPromises()

      // 1) Both preview and Salesforce fail 502 BEFORE expiry
      apiMock.commitGenericImportBatch
        .mockRejectedValueOnce(new Error('502 Bad Gateway'))
        .mockRejectedValueOnce(new Error('502 Bad Gateway'))

      await clickButton('Save unverified draft')
      await flushPromises()
      const previewOp1 = apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id

      await clickButton('Save Salesforce HTTP script')
      await flushPromises()
      const sfOp1 = apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id

      // 2) Advance wall clock past import_draft_expires_at and re-render!
      nowMs = Date.parse('2026-11-22T12:10:00Z')
      await renderPanel({ onImported, onEdit })

      const previewSaveBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.includes('Save unverified draft'))!
      const previewOpenBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.includes('Save and open in Visual Editor') || b.textContent?.includes('Open in Visual Editor'))!
      const sfSaveBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.includes('Save Salesforce HTTP script'))!

      // Editor button is disabled due to expiry, while BOTH Save buttons remain enabled to reconcile uncertain retries!
      expect(previewOpenBtn().disabled).toBe(true)
      expect(previewSaveBtn().disabled).toBe(false)
      expect(sfSaveBtn().disabled).toBe(false)

      // 3) Post-expiry retry on preview gets 409 import_draft_attestation_invalid -> unconditionally clears pendingBridgeBatchSave and unlocks Script Name!
      apiMock.commitGenericImportBatch.mockRejectedValueOnce(
        Object.assign(new Error('imported script 1 draft is invalid or expired; run the conversion again'), {
          status: 409,
          code: 'import_draft_attestation_invalid',
        }),
      )
      await clickButton('Save unverified draft')
      await flushPromises()
      expect(apiMock.commitGenericImportBatch.mock.calls[2][0].operation_id).toBe(previewOp1)
      expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
        .toContain('The controller rejected this expired or invalid draft. Run conversion again before saving.')
      expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(false)
      // Once cleared by 409 attestation rejection, the expired draft's Save button is now disabled until re-converted!
      expect(previewSaveBtn().disabled).toBe(true)

      // 4) Post-expiry retry on Salesforce reconciles receipt 200 OK using exact sfOp1 without hitting IMPORT_DRAFT_EXPIRED_MESSAGE!
      apiMock.commitGenericImportBatch.mockResolvedValueOnce({
        count: 1,
        scripts: [{ id: 'sf-reconciled-post-expiry', name: 'Checkout Salesforce HTTP', protocol: 'http', version: '1' }],
      })
      await clickButton('Save Salesforce HTTP script')
      await flushPromises()
      expect(apiMock.commitGenericImportBatch.mock.calls[3][0].operation_id).toBe(sfOp1)
      expect(container.querySelector('[data-testid="salesforce-save-feedback"]')?.textContent)
        .toContain('Saved Salesforce HTTP script "Checkout Salesforce HTTP" to the script library')

      // 5) Re-convert preview with a fresh expiry, trigger 502, advance past expiry, and verify bridge preview 200 OK receipt reconciliation post-expiry!
      const secondExpiry = '2026-11-22T12:15:00Z'
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        ...credentialPreviewResult(),
        import_draft_expires_at: secondExpiry,
        secret_binding_requirements: [preservedPreviewReq],
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementationOnce(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: secondExpiry,
      }))
      await clickButton('Preview conversion')
      await flushPromises()

      apiMock.commitGenericImportBatch
        .mockRejectedValueOnce(new Error('502 Bad Gateway'))
        .mockResolvedValueOnce({
          count: 1,
          scripts: [{ id: 'preview-reconciled-post-expiry', name: 'Checkout Flow', protocol: 'browser', version: '1', script: credentialScript }],
        })
      await clickButton('Save unverified draft')
      await flushPromises()
      const previewOp2 = apiMock.commitGenericImportBatch.mock.calls[4][0].operation_id
      expect(previewOp2).not.toBe(previewOp1)
      const attestCountBeforePostExpiryRetry = apiMock.attestBridgedBrowserRecordingImport.mock.calls.length

      nowMs = Date.parse('2026-11-22T12:20:00Z')
      await renderPanel({ onImported, onEdit })
      expect(previewSaveBtn().disabled).toBe(false)

      await clickButton('Save unverified draft')
      await flushPromises()
      expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(attestCountBeforePostExpiryRetry)
      expect(apiMock.commitGenericImportBatch.mock.calls[5][0].operation_id).toBe(previewOp2)
      expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent)
        .toContain('Script "Checkout Flow" saved to the script library')
    } finally {
      dateNowSpy.mockRestore()
    }
  })

  it('publishes script 0 rotated one-shot attestation and invalidates verification when script 1 fails with a non-refreshable 500 in multi-output bridge review (Round 9 High #1a)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    const browserScriptV1 = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
      metadata: {
        import: {
          source: 'browser_recorder',
          preserved: { server_import_attestation_v1: 'agent-tok-v1' },
        },
      },
    }
    const httpScriptRaw = {
      name: 'Checkout Flow (HTTP)',
      protocol: 'http' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'POST /login', type: 'http', method: 'POST', target: '/login' }],
      metadata: {
        import: {
          source: 'browser_recorder',
          preserved: { server_import_attestation_v1: 'agent-http-tok-v1' },
        },
      },
    }
    const req0 = {
      id: 'r9-bridge-req-0',
      kind: 'password' as const,
      path: '/actions/0/value',
      label: 'Browser password',
      suggested_name: 'BROWSER_PASSWORD',
      required: true,
      script_index: 0,
      script_name: 'Checkout Flow',
    }
    const req1 = {
      id: 'r9-bridge-req-1',
      kind: 'bearer_token' as const,
      path: '/config/http/auth/token',
      label: 'HTTP token',
      suggested_name: 'HTTP_TOKEN',
      required: true,
      script_index: 1,
      script_name: 'Checkout Flow (HTTP)',
    }

    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserScriptV1,
      scripts: [browserScriptV1, httpScriptRaw],
      http_script: httpScriptRaw,
      secret_binding_requirements: [req0, req1],
      warnings: [],
      stats: {},
    })

    const spentAgentTokens = new Set<string>()
    let script1Failed500 = false
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
      script,
      script_index,
      bindings,
    }: {
      script: Record<string, any>
      script_index: number
      bindings: Array<{ requirement_id: string; secret_name: string }>
    }) => {
      if (script_index === 0) {
        const tok = script.metadata?.import?.preserved?.server_import_attestation_v1 as string
        if (spentAgentTokens.has(tok)) {
          throw Object.assign(new Error('spent one-shot attestation token'), {
            status: 409,
            code: 'import_draft_attestation_invalid',
          })
        }
        spentAgentTokens.add(tok)
        return {
          script: {
            ...script,
            actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: `{{secret.${bindings[0]!.secret_name}}}` }],
            metadata: {
              import: {
                source: 'browser_recorder',
                preserved: { server_import_attestation_v1: 'agent-tok-v2' },
              },
            },
          },
          secret_binding_requirements: [],
        }
      }
      if (!script1Failed500) {
        script1Failed500 = true
        throw new Error('500 Internal Server Error')
      }
      return {
        script: {
          ...script,
          config: { base_url: 'https://shop.example.com', http: { auth: { token: `{{secret.${bindings[0]!.secret_name}}}` } } },
          metadata: {
            import: {
              source: 'browser_recorder',
              preserved: { server_import_attestation_v1: 'agent-http-tok-v2' },
            },
          },
        },
        secret_binding_requirements: [],
      }
    })

    apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
      script: scripts[0],
      scripts,
    }))

    await renderPanel({ onImported })
    const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
      .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
      .querySelector('input')!
    await act(async () => { alsoHttpCheckbox.click() })
    await flushPromises()

    await clickButton('Preview conversion')
    await flushPromises()

    // Verify Output 1 before saving so outputReports[0] is green
    await clickButton('Verify output 1')
    await clickButton('Complete Replay')
    const output1Status = () => Array.from(
      container.querySelectorAll('[aria-label="Output 1: Checkout Flow"] [role="status"]'),
    ).map(el => el.textContent).find(text => /^(Unverified|Verif)/.test(text || ''))
    expect(output1Status()).toBe('Verification passed for this conversion')

    // Attempt 1: script 0 rotates agent-tok-v1 -> agent-tok-v2 & strips req0; script 1 throws plain 500
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(2)
    expect(apiMock.attestBridgedBrowserRecordingImport).not.toHaveBeenCalled()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    // Output 1 verification MUST be invalidated immediately because script 0 mutated
    expect(output1Status()).toBe('Unverified draft')
    // Preview published script 0's stripped requirements -> only req1 ('HTTP token') remains in SecretBindingReview
    await openReviewTab('Credentials')
    const secretReview = container.querySelector<HTMLElement>('.brp-credentials-panel .secret-binding-review')!
    expect(secretReview.textContent).toContain('HTTP token')
    expect(secretReview.textContent).not.toContain('Browser password')

    // Update remaining req1 name and retry Save: script 0 MUST NOT be re-bound with spent agent-tok-v1,
    // and attestBridgedBrowserRecordingImport MUST receive script 0's rotated agent-tok-v2!
    const req1NameInput = secretReview.querySelector<HTMLInputElement>('input[type="text"]')!
    await setInputValue(req1NameInput, 'HTTP_TOKEN_RETRY')
    await flushPromises()

    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(3)
    expect(apiMock.applyBrowserRecordingSecretBindings.mock.calls[2][0].script_index).toBe(1)
    expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
    const attestedPayload = apiMock.attestBridgedBrowserRecordingImport.mock.calls[0][0] as Array<Record<string, any>>
    expect(attestedPayload[0].metadata.import.preserved.server_import_attestation_v1).toBe('agent-tok-v2')
    expect(attestedPayload[0].actions[0].value).toBe('{{secret.BROWSER_PASSWORD}}')
    expect(attestedPayload[1].config.http.auth.token).toBe('{{secret.HTTP_TOKEN_RETRY}}')
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledTimes(1)
  })

  it('keeps controller-mode dual-output preview & previewSaveBindingsRef synchronized across partial 500 and invalidates outputReports[0] on refreshable script 1 failure (Round 9 High #1b)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = null
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    const browserScriptRaw = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'API Header', type: 'browser_navigate', target: 'https://shop.example.com', headers: { 'X-Api-Key': 'raw-preserved' } }],
    }
    const httpScriptRaw = {
      name: 'Checkout Flow (HTTP)',
      protocol: 'http' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'POST /checkout', type: 'http', method: 'POST', target: '/checkout' }],
    }
    const req0Preserved = {
      id: 'r9-ctrl-req0-preserved',
      kind: 'api_key' as const,
      path: '/actions/0/headers/X-Api-Key',
      label: 'Browser API key',
      suggested_name: 'BROWSER_API_KEY',
      required: false,
      destination_value_preserved: true,
      project_secret_binding_available: true,
      script_index: 0,
      script_name: 'Checkout Flow',
    }
    const req1Stale = {
      id: 'r9-ctrl-req1-stale',
      kind: 'bearer_token' as const,
      path: '/config/http/auth/token',
      label: 'HTTP bearer',
      suggested_name: 'HTTP_BEARER',
      required: true,
      script_index: 1,
      script_name: 'Checkout Flow (HTTP)',
    }
    const req1Fresh = {
      ...req1Stale,
      id: 'r9-ctrl-req1-fresh',
    }

    // --- Phase 1: Refreshable error on script 1 invalidates outputReports[0] ---
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: browserScriptRaw,
      scripts: [browserScriptRaw, httpScriptRaw],
      http_script: httpScriptRaw,
      secret_binding_requirements: [req0Preserved, req1Stale],
      warnings: [],
      stats: {},
    })

    let phase: 'refreshable-fail' | 'plain-500-fail' | 'succeed' = 'refreshable-fail'
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
      script,
      script_index,
      bindings,
    }: {
      script: Record<string, any>
      script_index: number
      bindings: Array<{ requirement_id: string; secret_name: string }>
    }) => {
      if (script_index === 0) {
        return {
          script: {
            ...script,
            actions: [{
              name: 'API Header',
              type: 'browser_navigate',
              target: 'https://shop.example.com',
              headers: { 'X-Api-Key': `{{secret.${bindings[0]!.secret_name}}}` },
            }],
          },
          secret_binding_requirements: [],
        }
      }
      if (phase === 'refreshable-fail') {
        throw Object.assign(new Error('requirements refreshed'), {
          code: 'secret_binding_requirements_changed',
          payload: { secret_binding_requirements: [req1Fresh] },
        })
      }
      if (phase === 'plain-500-fail') {
        throw new Error('500 Internal Server Error')
      }
      return {
        script: {
          ...script,
          config: { base_url: 'https://shop.example.com', http: { auth: { token: `{{secret.${bindings[0]!.secret_name}}}` } } },
        },
        secret_binding_requirements: [],
      }
    })

    await renderPanel({ onImported, onEdit })
    const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
      .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
      .querySelector('input')!
    await act(async () => { alsoHttpCheckbox.click() })
    await flushPromises()

    await clickButton('Preview conversion')
    await flushPromises()

    await clickButton('Verify output 1')
    await clickButton('Complete Replay')
    const output1Status = () => Array.from(
      container.querySelectorAll('[aria-label="Output 1: Checkout Flow"] [role="status"]'),
    ).map(el => el.textContent).find(text => /^(Unverified|Verif)/.test(text || ''))
    expect(output1Status()).toBe('Verification passed for this conversion')

    // Switch script 0's preserved req0 ('Browser API key') to Use project secret
    await openReviewTab('Credentials')
    const selectProjectSecretForBrowserKey = async () => {
      const item = Array.from(
        container.querySelectorAll<HTMLElement>('.brp-credentials-panel .secret-binding-review .secret-binding-review-item'),
      ).find(el => el.textContent?.includes('Browser API key'))!
      const radio = Array.from(item.querySelectorAll<HTMLInputElement>('input[type="radio"]'))
        .find(input => input.id.endsWith('-project-secret'))!
      await act(async () => { radio.click() })
      await flushPromises()
    }
    await selectProjectSecretForBrowserKey()

    // Trigger refreshable failure on script 1 -> outputReports[0] MUST be invalidated immediately!
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(output1Status()).toBe('Unverified draft')

    // --- Phase 2: Non-refreshable 500 on script 1 with preserved req0 on script 0 ---
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: browserScriptRaw,
      scripts: [browserScriptRaw, httpScriptRaw],
      http_script: httpScriptRaw,
      secret_binding_requirements: [req0Preserved, req1Fresh],
      warnings: [],
      stats: {},
    })
    await clickButton('Preview conversion')
    await flushPromises()

    await clickButton('Verify output 1')
    await clickButton('Complete Replay')
    expect(output1Status()).toBe('Verification passed for this conversion')

    await selectProjectSecretForBrowserKey()
    phase = 'plain-500-fail'
    apiMock.applyBrowserRecordingSecretBindings.mockClear()

    // Attempt 1 in Phase 2: script 0 resolves req0Preserved (remaining = []), script 1 fails 500
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(output1Status()).toBe('Unverified draft')
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    // Preview published script 0 bound + stripped req0Preserved -> no ghost/duplicate req0 in UI
    await openReviewTab('Credentials')
    const secretReviewAfter500 = container.querySelector<HTMLElement>('.brp-credentials-panel .secret-binding-review')!
    expect(secretReviewAfter500.textContent).not.toContain('Browser API key')
    expect(secretReviewAfter500.textContent).toContain('HTTP bearer')

    // Attempt 2 in Phase 2: script 1 succeeds -> sends scripts[0] already bound (no re-apply on script 0)
    // and consistent secret_bindings [req0Preserved, req1Fresh] with zero ghost bindings!
    phase = 'succeed'
    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'ctrl-r9-0', name: 'Checkout Flow', protocol: 'browser', version: '1' },
      scripts: [
        { id: 'ctrl-r9-0', name: 'Checkout Flow', protocol: 'browser', version: '1' },
        { id: 'ctrl-r9-1', name: 'Checkout Flow (HTTP)', protocol: 'http', version: '1' },
      ],
    })

    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.applyBrowserRecordingSecretBindings).toHaveBeenCalledTimes(3)
    expect(apiMock.applyBrowserRecordingSecretBindings.mock.calls[2][0].script_index).toBe(1)
    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording.mock.calls[0][1].secret_bindings).toEqual([
      { requirement_id: 'r9-ctrl-req0-preserved', secret_name: 'BROWSER_API_KEY', script_index: 0 },
      { requirement_id: 'r9-ctrl-req1-fresh', secret_name: 'HTTP_BEARER', script_index: 1 },
    ])
    expect(onImported).toHaveBeenCalledTimes(1)
    const importedScripts = onImported.mock.calls[0][0].scripts as Array<Record<string, any>>
    expect(importedScripts[0].script.actions[0].headers['X-Api-Key']).toBe('{{secret.BROWSER_API_KEY}}')
    expect(importedScripts[1].script.config.http.auth.token).toBe('{{secret.HTTP_BEARER}}')
  })

  it('retains pre-save Use project secret choice and custom name on script 1 when script 0 succeeds and script 1 fails 500 (Round 10 Medium #1)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = null
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    const browserScriptRaw = {
      name: 'Checkout Flow',
      protocol: 'browser' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
    }
    const httpScriptRaw = {
      name: 'Checkout Flow (HTTP)',
      protocol: 'http' as const,
      config: { base_url: 'https://shop.example.com' },
      actions: [{ name: 'POST /checkout', type: 'http', method: 'POST', target: '/checkout', headers: { 'X-Api-Key': 'raw-http-key' } }],
    }
    const req0 = {
      id: 'r10-m1-req0',
      kind: 'password' as const,
      path: '/actions/0/value',
      label: 'Browser password',
      suggested_name: 'BROWSER_PASSWORD',
      required: true,
      script_index: 0,
      script_name: 'Checkout Flow',
    }
    const req1Preserved = {
      id: 'r10-m1-req1-preserved',
      kind: 'api_key' as const,
      path: '/actions/0/headers/X-Api-Key',
      label: 'HTTP API key',
      suggested_name: 'HTTP_API_KEY',
      required: false,
      destination_value_preserved: true,
      project_secret_binding_available: true,
      script_index: 1,
      script_name: 'Checkout Flow (HTTP)',
    }

    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserScriptRaw,
      scripts: [browserScriptRaw, httpScriptRaw],
      http_script: httpScriptRaw,
      secret_binding_requirements: [req0, req1Preserved],
      warnings: [],
      stats: {},
    })

    let script1FailedOnce = false
    apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
      script,
      script_index,
      bindings,
    }: {
      script: Record<string, any>
      script_index: number
      bindings: Array<{ requirement_id: string; secret_name: string }>
    }) => {
      if (script_index === 0) {
        return {
          script: {
            ...script,
            actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: `{{secret.${bindings[0]!.secret_name}}}` }],
          },
          secret_binding_requirements: [],
        }
      }
      if (!script1FailedOnce) {
        script1FailedOnce = true
        throw new Error('500 Internal Server Error')
      }
      return {
        script: {
          ...script,
          actions: [{
            name: 'POST /checkout',
            type: 'http',
            method: 'POST',
            target: '/checkout',
            headers: { 'X-Api-Key': `{{secret.${bindings[0]!.secret_name}}}` },
          }],
        },
        secret_binding_requirements: [],
      }
    })

    apiMock.convertBrowserRecording.mockResolvedValueOnce({
      script: { id: 'r10-0', name: 'Checkout Flow', protocol: 'browser', version: '1' },
      scripts: [
        { id: 'r10-0', name: 'Checkout Flow', protocol: 'browser', version: '1' },
        { id: 'r10-1', name: 'Checkout Flow (HTTP)', protocol: 'http', version: '1' },
      ],
    })

    await renderPanel({ onImported })
    const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
      .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
      .querySelector('input')!
    await act(async () => { alsoHttpCheckbox.click() })
    await flushPromises()

    await clickButton('Preview conversion')
    await flushPromises()

    // Before Save Attempt 1: flip req1Preserved ('HTTP API key') to Use project secret and set CUSTOM_HTTP_TOKEN
    await openReviewTab('Credentials')
    const httpItem = () => Array.from(
      container.querySelectorAll<HTMLElement>('.brp-credentials-panel .secret-binding-review .secret-binding-review-item'),
    ).find(el => el.textContent?.includes('HTTP API key'))!
    const httpProjectSecretRadio = Array.from(httpItem().querySelectorAll<HTMLInputElement>('input[type="radio"]'))
      .find(r => r.id.endsWith('-project-secret'))!
    await act(async () => { httpProjectSecretRadio.click() })
    await flushPromises()
    await setInputValue(httpItem().querySelector<HTMLInputElement>('input[type="text"]')!, 'CUSTOM_HTTP_TOKEN')
    await flushPromises()

    // Save Attempt 1: script 0 succeeds (req0 stripped), script 1 fails 500
    await clickButton('Save unverified draft')
    await flushPromises()
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()

    // req1Preserved MUST still have Use project secret checked and CUSTOM_HTTP_TOKEN intact!
    expect(Array.from(httpItem().querySelectorAll<HTMLInputElement>('input[type="radio"]'))
      .find(r => r.id.endsWith('-project-secret'))!.checked).toBe(true)
    expect(httpItem().querySelector<HTMLInputElement>('input[type="text"]')!.value).toBe('CUSTOM_HTTP_TOKEN')

    // Save Attempt 2 (no further UI edits needed!): applies CUSTOM_HTTP_TOKEN to script 1 and saves both!
    await clickButton('Save unverified draft')
    await flushPromises()

    expect(apiMock.convertBrowserRecording).toHaveBeenCalledTimes(1)
    expect(apiMock.convertBrowserRecording.mock.calls[0][1].secret_bindings).toEqual([
      { requirement_id: 'r10-m1-req0', secret_name: 'BROWSER_PASSWORD', script_index: 0 },
      { requirement_id: 'r10-m1-req1-preserved', secret_name: 'CUSTOM_HTTP_TOKEN', script_index: 1 },
    ])
    expect(onImported).toHaveBeenCalledTimes(1)
  })

  it('adopts rotated import_draft_expires_at and publishes resolved script 0 even when wall clock crosses pre-apply T0 mid-flight (Round 10 Medium #2)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    let nowMs = Date.parse('2026-11-22T16:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    try {
      const t0 = '2026-11-22T16:01:00Z'
      const t1 = '2026-11-22T16:15:00Z'

      // --- Part (a): Single-script crosses T0 during applyBrowserRecordingSecretBindings and returns extended T1 ---
      const singleScript = {
        name: 'Checkout Flow',
        protocol: 'browser' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'single-tok-v1' } } },
      }
      const singleReq = {
        id: 'r10-m2-single-req',
        kind: 'password' as const,
        path: '/actions/0/value',
        label: 'Single password',
        suggested_name: 'SINGLE_PASSWORD',
        required: true,
        script_index: 0,
      }

      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: singleScript,
        scripts: [singleScript],
        import_draft_expires_at: t0,
        secret_binding_requirements: [singleReq],
        warnings: [],
        stats: {},
      })

      apiMock.applyBrowserRecordingSecretBindings.mockImplementationOnce(async ({ script }: { script: Record<string, any> }) => {
        // Server accepts before T0, then wall clock crosses T0 before response arrives with extended T1!
        nowMs = Date.parse('2026-11-22T16:02:00Z')
        return {
          script: {
            ...script,
            metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'single-tok-v2' } } },
          },
          import_draft_expires_at: t1,
          secret_binding_requirements: [],
        }
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: t1,
      }))

      await renderPanel({ onImported })
      await clickButton('Preview conversion')
      await flushPromises()

      await clickButton('Save unverified draft')
      await flushPromises()

      expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
      expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
      expect(onImported).toHaveBeenCalledTimes(1)

      // --- Part (b): Dual-script where script 0 resolves before T0 and script 1 fails 500 after T0 ---
      nowMs = Date.parse('2026-11-22T16:00:00Z')
      const dualBrowser = {
        ...singleScript,
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'dual-tok-v1' } } },
      }
      const dualHttp = {
        name: 'Checkout Flow (HTTP)',
        protocol: 'http' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'POST /login', type: 'http', method: 'POST', target: '/login' }],
      }
      const dualReq0 = { ...singleReq, id: 'r10-m2-dual-req0', label: 'Dual browser password', script_index: 0 }
      const dualReq1 = {
        id: 'r10-m2-dual-req1',
        kind: 'bearer_token' as const,
        path: '/config/http/auth/token',
        label: 'Dual HTTP token',
        suggested_name: 'DUAL_HTTP_TOKEN',
        required: true,
        script_index: 1,
      }

      const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
        .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
        .querySelector('input')!
      await act(async () => { alsoHttpCheckbox.click() })
      await flushPromises()

      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: dualBrowser,
        scripts: [dualBrowser, dualHttp],
        http_script: dualHttp,
        import_draft_expires_at: t0,
        secret_binding_requirements: [dualReq0, dualReq1],
        warnings: [],
        stats: {},
      })
      await clickButton('Preview conversion')
      await flushPromises()

      apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
        script,
        script_index,
      }: {
        script: Record<string, any>
        script_index: number
      }) => {
        if (script_index === 0) {
          return {
            script: {
              ...script,
              metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'dual-tok-v2' } } },
            },
            secret_binding_requirements: [],
          }
        }
        // Wall clock crosses T0 while script 1 fails 500!
        nowMs = Date.parse('2026-11-22T16:02:00Z')
        throw new Error('500 Internal Server Error')
      })

      await clickButton('Save unverified draft')
      await flushPromises()

      // publishPreview MUST still have published script 0's stripped dualReq0 + rotated dual-tok-v2!
      await openReviewTab('Credentials')
      const secretReview = container.querySelector<HTMLElement>('.brp-credentials-panel .secret-binding-review')!
      expect(secretReview.textContent).not.toContain('Dual browser password')
      expect(secretReview.textContent).toContain('Dual HTTP token')
    } finally {
      dateNowSpy.mockRestore()
    }
  })

  it('recomputes multi-script import_draft_expires_at via earliestImportDraftExpiry when attested outputs rotate across T0 (Round 11 Medium #2)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    let nowMs = Date.parse('2026-11-22T18:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    try {
      const t0 = '2026-11-22T18:01:00Z'
      const t1 = '2026-11-22T18:15:00Z'
      const t2 = '2026-11-22T18:20:00Z'

      await renderPanel({ onImported })
      const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
        .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
        .querySelector('input')!
      await act(async () => { alsoHttpCheckbox.click() })
      await flushPromises()

      // --- Case (A): [attestedScript0 (req0, T0), unattestedScript1 (no reqs)] crossing T0 while script 0 rotates to T1 > now ---
      const attestedScript0 = {
        name: 'Checkout Flow',
        protocol: 'browser' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-a-tok1' } } },
      }
      const unattestedScript1 = {
        name: 'Checkout Flow (HTTP)',
        protocol: 'http' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'GET /items', type: 'http', method: 'GET', target: '/items' }],
      }
      const req0Only = {
        id: 'r11-m2-req0-only',
        kind: 'password' as const,
        path: '/actions/0/value',
        label: 'Browser password',
        suggested_name: 'BROWSER_PASSWORD',
        required: true,
        script_index: 0,
      }

      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: attestedScript0,
        scripts: [attestedScript0, unattestedScript1],
        http_script: unattestedScript1,
        import_draft_expires_at: t0,
        secret_binding_requirements: [req0Only],
        warnings: [],
        stats: {},
      })
      apiMock.applyBrowserRecordingSecretBindings.mockImplementationOnce(async ({ script }: { script: Record<string, any> }) => {
        nowMs = Date.parse('2026-11-22T18:02:00Z')
        return {
          script: {
            ...script,
            metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-a-tok2' } } },
          },
          import_draft_expires_at: t1,
          secret_binding_requirements: [],
        }
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: t1,
      }))

      await clickButton('Preview conversion')
      await flushPromises()
      await clickButton('Save unverified draft')
      await flushPromises()

      expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(1)
      expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(1)
      expect(onImported).toHaveBeenCalledTimes(1)

      // --- Case (B): [attestedScript0 (req0, T0), attestedScript1 (req1, T0)] where script 0 -> T1 before T0, clock crosses T0, script 1 -> T2 ---
      nowMs = Date.parse('2026-11-22T18:00:00Z')
      const attestedBoth0 = {
        ...attestedScript0,
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-b-0-tok1' } } },
      }
      const attestedBoth1 = {
        ...unattestedScript1,
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-b-1-tok1' } } },
      }
      const reqB0 = { ...req0Only, id: 'r11-m2-b-req0', script_index: 0 }
      const reqB1 = {
        id: 'r11-m2-b-req1',
        kind: 'bearer_token' as const,
        path: '/config/http/auth/token',
        label: 'HTTP token',
        suggested_name: 'HTTP_TOKEN',
        required: true,
        script_index: 1,
      }

      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: attestedBoth0,
        scripts: [attestedBoth0, attestedBoth1],
        http_script: attestedBoth1,
        import_draft_expires_at: t0,
        secret_binding_requirements: [reqB0, reqB1],
        warnings: [],
        stats: {},
      })
      apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
        script,
        script_index,
      }: {
        script: Record<string, any>
        script_index: number
      }) => {
        if (script_index === 0) {
          return {
            script: {
              ...script,
              metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-b-0-tok2' } } },
            },
            import_draft_expires_at: t1,
            secret_binding_requirements: [],
          }
        }
        nowMs = Date.parse('2026-11-22T18:02:00Z')
        return {
          script: {
            ...script,
            metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r11-b-1-tok2' } } },
          },
          import_draft_expires_at: t2,
          secret_binding_requirements: [],
        }
      })

      await clickButton('Preview conversion')
      await flushPromises()
      await clickButton('Save unverified draft')
      await flushPromises()

      expect(apiMock.attestBridgedBrowserRecordingImport).toHaveBeenCalledTimes(2)
      expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
      expect(onImported).toHaveBeenCalledTimes(2)
      // Earliest of [t1 (18:15), t2 (18:20)] at 18:02 is 13 min remaining (not expired!)
      expect(container.textContent).toContain('13 min')
      expect(container.textContent).not.toContain('This credential-preserving import draft has expired')
    } finally {
      dateNowSpy.mockRestore()
    }
  })

  it('retains per-script rotated import_draft_expires_at across partial 500 retries and multi-script parameterization (Round 12 Medium #1)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1', har_available: true },
    })

    let nowMs = Date.parse('2026-11-22T20:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    try {
      const t0 = '2026-11-22T20:01:00Z'
      const t1 = '2026-11-22T20:15:00Z'
      const t2 = '2026-11-22T20:20:00Z'

      await renderPanel({ onImported })
      const alsoHttpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label.rec-checkbox-row'))
        .find(label => label.textContent?.includes('Also create a protocol-level HTTP script'))!
        .querySelector('input')!
      await act(async () => { alsoHttpCheckbox.click() })
      await flushPromises()

      // --- Part (A): Attempt 1 rotates script 0 -> T1 and fails 500 on script 1; Retry Attempt 2 crosses T0 while script 1 rotates -> T2 ---
      const attested0 = {
        name: 'Checkout Flow',
        protocol: 'browser' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Login', type: 'browser_fill', target: '#pw', value: '[REDACTED]' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-a0-v1' } } },
      }
      const attested1 = {
        name: 'Checkout Flow (HTTP)',
        protocol: 'http' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'POST /login', type: 'http', method: 'POST', target: '/login' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-a1-v1' } } },
      }
      const req0 = {
        id: 'r12-m1-req0',
        kind: 'password' as const,
        path: '/actions/0/value',
        label: 'Browser password',
        suggested_name: 'BROWSER_PASSWORD',
        required: true,
        script_index: 0,
      }
      const req1 = {
        id: 'r12-m1-req1',
        kind: 'bearer_token' as const,
        path: '/config/http/auth/token',
        label: 'HTTP token',
        suggested_name: 'HTTP_TOKEN',
        required: true,
        script_index: 1,
      }

      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: attested0,
        scripts: [attested0, attested1],
        http_script: attested1,
        import_draft_expires_at: t0,
        secret_binding_requirements: [req0, req1],
        warnings: [],
        stats: {},
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: t1,
      }))

      let script1FailedOnce = false
      apiMock.applyBrowserRecordingSecretBindings.mockImplementation(async ({
        script,
        script_index,
      }: {
        script: Record<string, any>
        script_index: number
      }) => {
        if (script_index === 0) {
          return {
            script: {
              ...script,
              metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-a0-v2' } } },
            },
            import_draft_expires_at: t1,
            secret_binding_requirements: [],
          }
        }
        if (!script1FailedOnce) {
          script1FailedOnce = true
          throw new Error('500 Internal Server Error')
        }
        // Retry Attempt 2: wall clock crosses T0 while script 1 rotates to T2 > now;
        // script 0 was NOT re-bound, so retained T1 MUST NOT be overwritten back down to T0!
        nowMs = Date.parse('2026-11-22T20:02:00Z')
        return {
          script: {
            ...script,
            metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-a1-v2' } } },
          },
          import_draft_expires_at: t2,
          secret_binding_requirements: [],
        }
      })

      await clickButton('Preview conversion')
      await flushPromises()

      // Attempt 1: script 0 -> T1, script 1 -> 500
      await clickButton('Save unverified draft')
      await flushPromises()
      expect(onImported).not.toHaveBeenCalled()

      // Attempt 2: script 0 keeps retained T1, script 1 -> T2 across T0 -> earliest([T1, T2]) = T1 (13 min remaining)!
      await clickButton('Save unverified draft')
      await flushPromises()

      expect(onImported).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('13 min')
      expect(container.textContent).not.toContain('This credential-preserving import draft has expired')

      // --- Part (B): Multi-script preview ([attestedScript0 (T0), unattestedScript1]) applying ParameterizationReview on script 0 returning T1 ---
      nowMs = Date.parse('2026-11-22T20:00:00Z')
      const paramScript0 = {
        name: 'Checkout Flow',
        protocol: 'browser' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: 'laptop' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-p0-v1' } } },
      }
      const paramScript1 = {
        name: 'Checkout Flow (HTTP)',
        protocol: 'http' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'GET /search', type: 'http', method: 'GET', target: '/search?q=laptop' }],
      }
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: paramScript0,
        scripts: [paramScript0, paramScript1],
        http_script: paramScript1,
        import_draft_expires_at: t0,
        warnings: [],
        stats: {},
        parameterization: {
          suggestions: [{
            id: 'pz-r12-multi',
            kind: 'data_param',
            var_name: 'query',
            replacement: '{{var.query}}',
            confidence: 0.9,
            rule_id: 'data_param.input',
            rationale: 'search input',
            auto_apply: false,
            high_risk: false,
            script_name: 'Checkout Flow',
          }],
          summary: { total: 1 },
        },
      })
      apiMock.applyBrowserRecordingImportParameterization.mockResolvedValueOnce({
        script: {
          ...paramScript0,
          actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: '{{var.query}}' }],
          metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r12-p0-v2' } } },
        },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/value', suggestion_id: 'pz-r12-multi' }],
        applied_count: 1,
        import_draft_expires_at: t1,
      })

      await clickButton('Preview conversion')
      await flushPromises()

      await openReviewTab('Data & parameters')
      const paramCheckbox = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-review .paramize-item input[type="checkbox"]')!
      await act(async () => { paramCheckbox.click() })
      await clickButton('Apply selected (1)')
      await flushPromises()

      // Advance wall clock past T0 -> multi-script preview MUST still be valid under rotated T1!
      nowMs = Date.parse('2026-11-22T20:02:00Z')
      await renderPanel({ onImported })
      expect(container.textContent).toContain('13 min')
      expect(container.textContent).not.toContain('This credential-preserving import draft has expired')

      await clickButton('Save unverified draft')
      await flushPromises()
      expect(onImported).toHaveBeenCalledTimes(2)
    } finally {
      dateNowSpy.mockRestore()
    }
  })

  it('catches rejecting discardImportSecretSession without unhandled rejections or duplicate calls on Dismiss (Round 12 Low #3)', async () => {
    const onDismiss = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...stoppedSession, project_id: 'project-1' },
    })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      ...credentialPreviewResult(),
      source_secret_session_id: 'sec-reject-1',
    })
    apiMock.discardImportSecretSession.mockRejectedValueOnce(new Error('network offline during discard'))

    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => { unhandled.push(reason) }
    const onWindowUnhandled = (event: PromiseRejectionEvent) => { unhandled.push(event.reason) }
    const nodeProcess = (globalThis as {
      process?: {
        on(event: string, listener: (reason: unknown) => void): void
        off(event: string, listener: (reason: unknown) => void): void
      }
    }).process
    nodeProcess?.on('unhandledRejection', onUnhandled)
    window.addEventListener('unhandledrejection', onWindowUnhandled)
    try {
      await renderPanel({ onDismiss })
      await clickButton('Preview conversion')
      await flushPromises()

      apiMock.discardImportSecretSession.mockClear()
      apiMock.discardImportSecretSession.mockRejectedValueOnce(new Error('network offline during discard'))

      await clickButton('Dismiss')
      await flushPromises()
      await new Promise(resolve => setTimeout(resolve, 10))

      expect(onDismiss).toHaveBeenCalledTimes(1)
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1)
      expect(unhandled).toEqual([])
    } finally {
      nodeProcess?.off('unhandledRejection', onUnhandled)
      window.removeEventListener('unhandledrejection', onWindowUnhandled)
    }
  })

  it('applies parameterization and adopts renewed T1 when wall clock crosses pre-apply T0 mid-flight on Preview and Salesforce drafts (Round 13 Finding #1)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        project_id: 'project-1',
        har_available: true,
        start_url: 'https://acme.my.salesforce.com',
      },
    })

    let nowMs = Date.parse('2026-11-22T22:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    try {
      const t0 = '2026-11-22T22:01:00Z'
      const t1 = '2026-11-22T22:15:00Z'

      const previewScriptRaw = {
        name: 'Checkout Flow',
        protocol: 'browser' as const,
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: 'shoes' }],
        metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r13-prev-v1' } } },
      }
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: previewScriptRaw,
        scripts: [previewScriptRaw],
        import_draft_expires_at: t0,
        warnings: [],
        stats: {},
        parameterization: {
          suggestions: [{
            id: 'pz-r13-prev',
            kind: 'data_param',
            var_name: 'query',
            replacement: '{{var.query}}',
            confidence: 0.9,
            rule_id: 'data_param.input',
            rationale: 'search input',
            auto_apply: false,
            high_risk: false,
          }],
          summary: { total: 1 },
        },
      })
      apiMock.applyBrowserRecordingImportParameterization.mockImplementationOnce(async () => {
        // Wall clock crosses T0 WHILE applyBrowserRecordingImportParameterization is in flight!
        nowMs = Date.parse('2026-11-22T22:02:00Z')
        return {
          script: {
            ...previewScriptRaw,
            actions: [{ name: 'Search', type: 'browser_fill', target: '#q', value: '{{var.query}}' }],
            metadata: { import: { source: 'browser_recorder', preserved: { server_import_attestation_v1: 'r13-prev-v2' } } },
          },
          diffs: [{ kind: 'value_replaced', path: '/actions/0/value', suggestion_id: 'pz-r13-prev' }],
          applied_count: 1,
          import_draft_expires_at: t1,
        }
      })
      apiMock.attestBridgedBrowserRecordingImport.mockImplementation(async (scripts: Array<Record<string, unknown>>) => ({
        script: scripts[0],
        scripts,
        import_draft_expires_at: t1,
      }))

      await renderPanel({ onImported })
      await clickButton('Preview conversion')
      await flushPromises()

      await openReviewTab('Data & parameters')
      const previewParamCheckbox = container.querySelector<HTMLInputElement>(
        '.brp-data-panel .paramize-review .paramize-item input[type="checkbox"]',
      )!
      await act(async () => { previewParamCheckbox.click() })
      await clickButton('Apply selected (1)')
      await flushPromises()

      expect(container.textContent).not.toContain('This credential-preserving import draft has expired')
      expect(container.textContent).toContain('13 min')

      await clickButton('Save unverified draft')
      await flushPromises()
      expect(onImported).toHaveBeenCalledTimes(1)
      const savedPreviewPayload = apiMock.attestBridgedBrowserRecordingImport.mock.calls[0][0] as Array<Record<string, any>>
      expect(savedPreviewPayload[0].actions[0].value).toBe('{{var.query}}')

      // --- Part (b): Salesforce HTTP draft crossing T0 WHILE applyImportParameterization is pending ---
      nowMs = Date.parse('2026-11-22T22:00:00Z')
      const sfScriptRaw = {
        name: 'Checkout Salesforce HTTP',
        version: '1.0.0',
        protocol: 'http' as const,
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura?record=001' }],
        metadata: { import: { source: 'salesforce', preserved: { server_import_attestation_v1: 'r13-sf-v1' } } },
      }
      apiMock.importSalesforce.mockResolvedValueOnce({
        script: sfScriptRaw,
        scripts: [],
        import_draft_expires_at: t0,
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
        parameterization: {
          suggestions: [{
            id: 'pz-r13-sf',
            kind: 'data_param',
            var_name: 'record_id',
            replacement: '{{var.record_id}}',
            confidence: 0.9,
            rule_id: 'data_param.query',
            rationale: 'record id',
            auto_apply: false,
            high_risk: false,
          }],
          summary: { total: 1 },
        },
      })
      apiMock.applyImportParameterization.mockImplementationOnce(async () => {
        // Wall clock crosses T0 WHILE Salesforce parameterization is in flight!
        nowMs = Date.parse('2026-11-22T22:02:00Z')
        return {
          script: {
            ...sfScriptRaw,
            actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura?record={{var.record_id}}' }],
            metadata: { import: { source: 'salesforce', preserved: { server_import_attestation_v1: 'r13-sf-v2' } } },
          },
          diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz-r13-sf' }],
          applied_count: 1,
          import_draft_expires_at: t1,
        }
      })

      await clickButton('Review Salesforce HTTP draft')
      await flushPromises()

      const sfParamReview = container.querySelector<HTMLElement>('.brp-preview-summary .paramize-review')!
      const sfParamCheckbox = sfParamReview.querySelector<HTMLInputElement>('.paramize-item input[type="checkbox"]')!
      await act(async () => { sfParamCheckbox.click() })
      const sfApplyBtn = Array.from(sfParamReview.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent?.includes('Apply selected (1)'))!
      await act(async () => { sfApplyBtn.click() })
      await flushPromises()

      expect(container.textContent).not.toContain('This credential-preserving import draft has expired')
      await clickButton('Save Salesforce HTTP script')
      await flushPromises()
      expect(onImported).toHaveBeenCalledTimes(2)
      const savedSfBatch = apiMock.commitGenericImportBatch.mock.calls[1][0]
      expect(savedSfBatch.scripts[0].actions[0].target).toBe('/aura?record={{var.record_id}}')
    } finally {
      dateNowSpy.mockRestore()
    }
  })

  it('deduplicates discardImportSecretSession across save, re-preview, and empty-requirement session teardown (Round 13 Finding #2)', async () => {
    const onImported = vi.fn()
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...stoppedSession,
        project_id: 'project-1',
        har_available: true,
        start_url: 'https://acme.my.salesforce.com',
      },
    })

    apiMock.previewBrowserRecordingConversion
      .mockResolvedValueOnce({
        ...credentialPreviewResult(),
        source_secret_session_id: 'r13-prev-sec-1',
      })
      .mockResolvedValueOnce({
        script: { name: 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate' }] },
        scripts: [{ name: 'Checkout Flow', protocol: 'browser', actions: [{ name: 'Navigate', type: 'navigate' }] }],
        source_secret_session_id: 'r13-prev-sec-empty-reqs',
        secret_binding_requirements: [],
        warnings: [],
        stats: {},
      })
    apiMock.applyBrowserRecordingSecretBindings.mockResolvedValueOnce({
      script: credentialScript,
      secret_binding_requirements: [],
    })
    apiMock.importSalesforce
      .mockResolvedValueOnce({
        script: {
          name: 'Checkout Salesforce HTTP',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://acme.my.salesforce.com' },
          actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura' }],
        },
        scripts: [],
        source_secret_session_id: 'r13-sf-sec-1',
        secret_binding_requirements: [{
          ...credentialRequirement,
          id: 'r13-sf-req-1',
          suggested_name: 'SF_AUTH_TOKEN',
        }],
        warnings: [],
        stats: { converted_actions: 1 },
      })
      .mockResolvedValueOnce({
        script: {
          name: 'Checkout Salesforce HTTP',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://acme.my.salesforce.com' },
          actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura' }],
        },
        scripts: [],
        source_secret_session_id: 'r13-sf-sec-2',
        secret_binding_requirements: [],
        warnings: [],
        stats: { converted_actions: 1 },
      })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: {
        name: 'Checkout Salesforce HTTP',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [{ name: 'Aura', type: 'http', method: 'POST', target: '/aura' }],
      },
      secret_binding_requirements: [],
    })

    await renderPanel({ onImported })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    apiMock.discardImportSecretSession.mockClear()

    // 1) Save preview ('r13-prev-sec-1') AND save Salesforce ('r13-sf-sec-1'), then re-preview BOTH!
    await clickButton('Save unverified draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    const countDiscardsFor = (secId: string) => apiMock.discardImportSecretSession.mock.calls
      .filter(([arg]) => arg.source_secret_session_id === secId).length
    expect(countDiscardsFor('r13-prev-sec-1')).toBe(1)
    expect(countDiscardsFor('r13-sf-sec-1')).toBe(1)

    // 2) Switch sessionId while 'r13-prev-sec-empty-reqs' and 'r13-sf-sec-2' have empty secret_binding_requirements (refs null)!
    await act(async () => {
      root.render(<BrowserRecorderControlPanel sessionId="brec-2" onImported={onImported} />)
    })
    await flushPromises()
    expect(countDiscardsFor('r13-prev-sec-empty-reqs')).toBe(1)
    expect(countDiscardsFor('r13-sf-sec-2')).toBe(1)
  })

  it('retains BrowserRecorderControlPanel unsaved-work guard when sibling guard cancels Open in Visual Editor ("Keep editing") on preview and Salesforce drafts (Round 14 Finding #2)', async () => {
    const onEdit = vi.fn()
    const onLeave = vi.fn()
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })

    function SiblingGuardHarness() {
      const [siblingDirty, setSiblingDirty] = useState(false)
      const runner = useNavigationGuardRunner()
      useUnsavedWorkGuard(
        'RecordingStudio',
        'Proxy studio draft',
        siblingDirty,
        () => setSiblingDirty(false),
      )
      return (
        <div>
          <button type="button" data-testid="sibling-dirty" onClick={() => setSiblingDirty(true)}>Dirty sibling</button>
          <button type="button" data-testid="sibling-clean" onClick={() => { setSiblingDirty(false); runner.markClean('RecordingStudio') }}>Clean sibling</button>
          <button type="button" data-testid="leave-page" onClick={() => runner.runGuarded(onLeave)}>Leave page</button>
          <BrowserRecorderControlPanel sessionId="brec-1" onEdit={onEdit} />
        </div>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <SiblingGuardHarness />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // 1) Unsaved preview + dirty sibling guard -> Open in Visual Editor -> Keep editing -> clean sibling -> Leave page MUST still prompt BrowserRecorderControlPanel!
    await clickButton('Preview conversion')
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="sibling-dirty"]')!.click()
    })

    await clickButton('Open in Visual Editor')
    await flushPromises()

    const unsavedDialog = () => document.body.querySelector<HTMLElement>('[role="dialog"]')
    expect(unsavedDialog()).not.toBeNull()
    expect(unsavedDialog()!.textContent).toContain('Proxy studio draft')
    expect(onEdit).not.toHaveBeenCalled()

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Keep editing')!
        .click()
    })
    await flushPromises()
    expect(unsavedDialog()).toBeNull()
    expect(onEdit).not.toHaveBeenCalled()

    // Clean sibling guard and trigger navigation: BrowserRecorderControlPanel's own guard MUST still prompt!
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="sibling-clean"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="leave-page"]')!.click()
    })
    expect(onLeave).not.toHaveBeenCalled()
    expect(unsavedDialog()).not.toBeNull()
    expect(unsavedDialog()!.textContent).toContain('Recording review')

    // Discard preview so panel is clean, then verify Salesforce draft path identically
    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Discard changes')!
        .click()
    })
    await flushPromises()
    expect(onLeave).toHaveBeenCalledTimes(1)
    onLeave.mockClear()

    // 2) Unsaved Salesforce HTTP draft + dirty sibling guard -> Open Salesforce draft -> Keep editing -> clean sibling -> Leave page MUST still prompt BrowserRecorderControlPanel!
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="sibling-dirty"]')!.click()
    })

    await clickButton('Open Salesforce draft')
    await flushPromises()

    expect(unsavedDialog()).not.toBeNull()
    expect(unsavedDialog()!.textContent).toContain('Proxy studio draft')
    expect(onEdit).not.toHaveBeenCalled()

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Keep editing')!
        .click()
    })
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="sibling-clean"]')!.click()
    })
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="leave-page"]')!.click()
    })
    expect(onLeave).not.toHaveBeenCalled()
    expect(unsavedDialog()).not.toBeNull()
    expect(unsavedDialog()!.textContent).toContain('Recording review')

    await act(async () => {
      Array.from(unsavedDialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Keep editing')!
        .click()
    })
  })

  it('updates UnappliedParameterizationModal count and clearsVerification after partial multi-output failure (Round 14 Finding #3)', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    const out0 = {
      name: 'Checkout — Login',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://shop.example/login?user=alice' }],
    }
    const out1 = {
      name: 'Checkout — Order',
      protocol: 'browser' as const,
      actions: [{ name: 'Order', type: 'navigate' as const, target: 'https://shop.example/orders?id=99' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: out0,
      scripts: [out0, out1],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [
          {
            id: 'pz_r14_out0',
            kind: 'data_param',
            var_name: 'login_user',
            replacement: '{{var.login_user}}',
            confidence: 0.7,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: false,
            high_risk: false,
            script_name: 'Checkout — Login',
          },
          {
            id: 'pz_r14_out1',
            kind: 'data_param',
            var_name: 'order_id',
            replacement: '{{var.order_id}}',
            confidence: 0.7,
            rule_id: 'data_param.query',
            rationale: 'query param',
            auto_apply: false,
            high_risk: false,
            script_name: 'Checkout — Order',
          },
        ],
        summary: { total: 2 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization
      .mockResolvedValueOnce({
        script: { ...out0, actions: [{ ...out0.actions[0], target: 'https://shop.example/login?user={{var.login_user}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r14_out0' }],
        applied_count: 1,
      })
      .mockRejectedValueOnce(new Error('Output 2 parameterization failed'))
      .mockResolvedValueOnce({
        script: { ...out1, actions: [{ ...out1.actions[0], target: 'https://shop.example/orders?id={{var.order_id}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r14_out1' }],
        applied_count: 1,
      })

    await renderPanel()
    await clickButton('Preview conversion')
    await flushPromises()

    // Verify Output 1 so clearsVerification starts true
    await clickButton('Verify output 1')
    await flushPromises()
    await clickButton('Complete Replay')
    await flushPromises()

    await openReviewTab('Data & parameters')
    const panels = Array.from(container.querySelectorAll<HTMLElement>('.brp-data-panel .paramize-review'))
    expect(panels).toHaveLength(2)
    await act(async () => {
      panels[0]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
      panels[1]!.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })

    await clickButton('Save unverified draft')
    await flushPromises()

    const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"][data-testid="unapplied-parameterization-modal"]')
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).toContain('2 selected parameterization suggestions have not been applied to the script yet.')
    expect(dialog()!.textContent).toContain('Applying selected changes updates the script and clears replay verification')

    // Click Apply selected changes: Output 0 succeeds (clearing verification), Output 1 fails
    await act(async () => {
      Array.from(dialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Apply selected changes')!
        .click()
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(2)
    expect(dialog()).not.toBeNull()
    expect(dialog()!.textContent).toContain('Selected parameterization changes could not be applied.')
    expect(dialog()!.textContent).toContain('1 selected parameterization suggestion has not been applied to the script yet.')
    expect(dialog()!.textContent).not.toContain('2 selected parameterization suggestions')
    expect(dialog()!.textContent).not.toContain('clears replay verification')
    expect(dialog()!.textContent).toContain('Replay verification was already cleared by earlier applied changes')

    // Retry Apply selected changes inside the modal: Output 1 now succeeds, and MUST stop for re-verification instead of auto-saving!
    await act(async () => {
      Array.from(dialog()!.querySelectorAll<HTMLButtonElement>('button'))
        .find(b => b.textContent === 'Apply selected changes')!
        .click()
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.applyBrowserRecordingImportParameterization).toHaveBeenCalledTimes(3)
    expect(dialog()).toBeNull()
    expect(apiMock.convertBrowserRecording).not.toHaveBeenCalled()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="recording-save-feedback"]')?.textContent).toContain(
      'Replay verification was cleared because the script changed',
    )
  })

  it('disables browser conversion option controls while parameterization apply is in flight (Round 15 Finding #3)', async () => {
    let resolveParamApply: ((value: unknown) => void) | undefined
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    const browserOut = {
      name: 'Checkout — Browser',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://shop.example/login?user=alice' }],
    }
    const httpOut = {
      name: 'Checkout — HTTP',
      protocol: 'http' as const,
      actions: [{ name: 'GET /login', type: 'request' as const, method: 'GET', target: '/login?user=alice' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValue({
      script: browserOut,
      scripts: [browserOut, httpOut],
      http_script: httpOut,
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_r15_opt_gate',
          kind: 'data_param',
          var_name: 'login_user',
          replacement: '{{var.login_user}}',
          confidence: 0.8,
          rule_id: 'data_param.query',
          rationale: 'query param',
          auto_apply: false,
          high_risk: false,
          script_name: 'Checkout — Browser',
        }],
        summary: { total: 1 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization.mockImplementationOnce(
      () => new Promise(resolve => { resolveParamApply = resolve }),
    )

    await renderPanel()

    const findOptionCheckbox = (text: string) =>
      Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
        .find(l => l.textContent?.includes(text))!
        .querySelector<HTMLInputElement>('input[type="checkbox"]')!

    await act(async () => {
      findOptionCheckbox('Also create a protocol-level HTTP script').click()
    })
    await clickButton('Preview conversion')
    await flushPromises()

    await openReviewTab('Data & parameters')
    const suggestionCheckbox = container.querySelector<HTMLInputElement>('.brp-data-panel .paramize-item input[type="checkbox"]')!
    await act(async () => suggestionCheckbox.click())

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.brp-data-panel .paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()

    const splitToggle = findOptionCheckbox('Split into one script per transaction')
    const alsoHttpToggle = findOptionCheckbox('Also create a protocol-level HTTP script')
    const levelSelect = container.querySelector<HTMLSelectElement>('select[aria-label="HTTP script level"]')!
    const httpVersionControls = Array.from(
      container.querySelectorAll<HTMLInputElement | HTMLSelectElement>('.rec-http-version-mode input, .rec-http-version-mode select'),
    )
    const paramInputsToggle = findOptionCheckbox('Parameterize inputs')

    expect(splitToggle.disabled).toBe(true)
    expect(alsoHttpToggle.disabled).toBe(true)
    expect(levelSelect.disabled).toBe(true)
    expect(httpVersionControls.length).toBeGreaterThan(0)
    expect(httpVersionControls.every(el => el.disabled)).toBe(true)
    expect(paramInputsToggle.disabled).toBe(true)

    await act(async () => {
      resolveParamApply?.({
        script: { ...browserOut, actions: [{ ...browserOut.actions[0], target: 'https://shop.example/login?user={{var.login_user}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r15_opt_gate' }],
        applied_count: 1,
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(splitToggle.disabled).toBe(false)
    expect(alsoHttpToggle.disabled).toBe(false)
    expect(levelSelect.disabled).toBe(false)
    expect(httpVersionControls.every(el => !el.disabled)).toBe(true)
    expect(paramInputsToggle.disabled).toBe(false)
  })

  it('disables Preview conversion and Review Salesforce HTTP draft while preview or Salesforce parameterization apply is in flight and preserves intact state on failed re-preview (Round 16 Finding #2)', async () => {
    let resolvePreviewParam!: (value: unknown) => void
    let resolveSfParam!: (value: unknown) => void
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })
    const browserOut = {
      name: 'Salesforce Browser Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://acme.my.salesforce.com?u=1' }],
    }
    const sfOut = {
      name: 'Salesforce HTTP Flow',
      version: '1.0.0',
      protocol: 'http' as const,
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [{ name: 'Aura', type: 'request' as const, method: 'POST', target: '/aura?r=1' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: browserOut,
      scripts: [browserOut],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_r16_browser',
          kind: 'data_param',
          var_name: 'u',
          replacement: '{{var.u}}',
          confidence: 0.85,
          rule_id: 'data_param.query',
          rationale: 'user query',
          auto_apply: false,
          high_risk: false,
          script_name: 'Salesforce Browser Flow',
        }],
        summary: { total: 1 },
      },
    })
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: sfOut,
      scripts: [],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      parameterization: {
        suggestions: [{
          id: 'pz_r16_sf',
          kind: 'data_param',
          var_name: 'r',
          replacement: '{{var.r}}',
          confidence: 0.85,
          rule_id: 'data_param.query',
          rationale: 'record query',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization.mockImplementationOnce(
      () => new Promise(resolve => { resolvePreviewParam = resolve }),
    )
    apiMock.applyImportParameterization.mockImplementationOnce(
      () => new Promise(resolve => { resolveSfParam = resolve }),
    )

    await renderPanel({ onDismiss: vi.fn() })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    const previewBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(b => b.textContent?.trim() === 'Preview conversion')!
    const reviewSfBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(b => b.textContent?.trim() === 'Review Salesforce HTTP draft')!
    const dismissBtn = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(b => b.textContent?.trim() === 'Dismiss')!

    const previewParamPanel = () => container.querySelector<HTMLElement>('.brp-data-panel .paramize-review')!
    const sfParamPanel = () => container.querySelector<HTMLElement>('.brp-preview-summary .paramize-review')!
    expect(previewParamPanel()).not.toBeNull()
    expect(sfParamPanel()).not.toBeNull()

    // 1) Start preview parameterization apply -> Preview conversion, Review Salesforce HTTP draft, and Dismiss are all disabled!
    await openReviewTab('Data & parameters')
    await act(async () => {
      previewParamPanel().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })
    await act(async () => {
      Array.from(previewParamPanel().querySelectorAll<HTMLButtonElement>('.paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()

    expect(previewBtn().disabled).toBe(true)
    expect(reviewSfBtn().disabled).toBe(true)
    expect(dismissBtn().disabled).toBe(true)

    await act(async () => {
      resolvePreviewParam({
        script: { ...browserOut, actions: [{ ...browserOut.actions[0], target: 'https://acme.my.salesforce.com?u={{var.u}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r16_browser' }],
        applied_count: 1,
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(previewBtn().disabled).toBe(false)
    expect(reviewSfBtn().disabled).toBe(false)
    expect(dismissBtn().disabled).toBe(false)

    // 2) Start Salesforce parameterization apply -> Review Salesforce HTTP draft and Dismiss are disabled!
    await openReviewTab('Salesforce HTTP draft')
    await act(async () => {
      sfParamPanel().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })
    await act(async () => {
      Array.from(sfParamPanel().querySelectorAll<HTMLButtonElement>('.paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()

    expect(reviewSfBtn().disabled).toBe(true)
    expect(dismissBtn().disabled).toBe(true)

    await act(async () => {
      resolveSfParam({
        script: { ...sfOut, actions: [{ ...sfOut.actions[0], target: '/aura?r={{var.r}}' }] },
        diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r16_sf' }],
        applied_count: 1,
      })
      await Promise.resolve()
    })
    await flushPromises()

    expect(reviewSfBtn().disabled).toBe(false)
    expect(dismissBtn().disabled).toBe(false)

    // 3) Failed re-preview preserves applied parameterization badge/diffs on existing preview
    apiMock.previewBrowserRecordingConversion.mockRejectedValueOnce(new Error('transient conversion failure'))
    await clickButton('Preview conversion')
    await flushPromises()

    await openReviewTab('Data & parameters')
    expect(previewParamPanel().textContent).toContain('Applied 1 change(s)')
    expect(previewBtn().disabled).toBe(false)
  })

  it('preserves replay verification, applied parameterization, uncertain batch operation_id, and saved credential-preserving locks across failed Preview conversion and failed Review Salesforce HTTP draft (Round 17 Finding #1)', async () => {
    apiMock.browserRecorderBridge = { agent_url: 'http://127.0.0.1:8123', token: 'bridge-tok' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: salesforceStoppedSession })
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const onLeave = vi.fn()

    const browserOut = {
      name: 'R17 Browser Flow',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://acme.my.salesforce.com?u=1' }],
    }
    const sfOut = {
      name: 'R17 Salesforce HTTP',
      version: '1.0.0',
      protocol: 'http' as const,
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [{ name: 'Aura', type: 'request' as const, method: 'POST', target: '/aura?r=1' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: browserOut,
      scripts: [browserOut],
      warnings: [],
      stats: {},
      parameterization: {
        suggestions: [{
          id: 'pz_r17_browser',
          kind: 'data_param',
          var_name: 'u',
          replacement: '{{var.u}}',
          confidence: 0.85,
          rule_id: 'data_param.query',
          rationale: 'user query',
          auto_apply: false,
          high_risk: false,
          script_name: 'R17 Browser Flow',
        }],
        summary: { total: 1 },
      },
    })
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: sfOut,
      scripts: [],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
      parameterization: {
        suggestions: [{
          id: 'pz_r17_sf',
          kind: 'data_param',
          var_name: 'r',
          replacement: '{{var.r}}',
          confidence: 0.85,
          rule_id: 'data_param.query',
          rationale: 'record query',
          auto_apply: false,
          high_risk: false,
        }],
        summary: { total: 1 },
      },
    })
    apiMock.applyBrowserRecordingImportParameterization.mockResolvedValueOnce({
      script: { ...browserOut, actions: [{ ...browserOut.actions[0], target: 'https://acme.my.salesforce.com?u={{var.u}}' }] },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r17_browser' }],
      applied_count: 1,
    })
    apiMock.applyImportParameterization.mockResolvedValueOnce({
      script: { ...sfOut, actions: [{ ...sfOut.actions[0], target: '/aura?r={{var.r}}' }] },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r17_sf' }],
      applied_count: 1,
    })

    function GuardHarness() {
      const [siblingDirty, setSiblingDirty] = useState(false)
      const runner = useNavigationGuardRunner()
      useUnsavedWorkGuard('SiblingR17', 'Sibling review', siblingDirty, () => setSiblingDirty(false))
      return (
        <div>
          <button type="button" data-testid="r17-sibling-dirty" onClick={() => setSiblingDirty(true)}>Dirty sibling</button>
          <button type="button" data-testid="r17-sibling-clean" onClick={() => { setSiblingDirty(false); runner.markClean('SiblingR17') }}>Clean sibling</button>
          <button type="button" data-testid="r17-leave" onClick={() => runner.runGuarded(onLeave)}>Leave</button>
          <BrowserRecorderControlPanel sessionId="brec-1" onImported={onImported} onEdit={onEdit} />
        </div>
      )
    }

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <GuardHarness />
        </NavigationGuardProvider>,
      )
    })
    await flushPromises()

    // Part 1: Preview & Salesforce uncertain batch receipts + verification + applied parameterization survive failed refresh!
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    const previewParamPanel = () => container.querySelector<HTMLElement>('.brp-data-panel .paramize-review')!
    const sfParamPanel = () => container.querySelector<HTMLElement>('.brp-preview-summary .paramize-review')!
    expect(previewParamPanel()).not.toBeNull()
    expect(sfParamPanel()).not.toBeNull()

    await openReviewTab('Data & parameters')
    await act(async () => {
      previewParamPanel().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })
    await act(async () => {
      Array.from(previewParamPanel().querySelectorAll<HTMLButtonElement>('.paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()
    expect(previewParamPanel().textContent).toContain('Applied 1 change(s)')

    await openReviewTab('Salesforce HTTP draft')
    await act(async () => {
      sfParamPanel().querySelector<HTMLInputElement>('input[type="checkbox"]')!.click()
    })
    await act(async () => {
      Array.from(sfParamPanel().querySelectorAll<HTMLButtonElement>('.paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()
    expect(sfParamPanel().textContent).toContain('Applied 1 change(s)')

    // Verify Preview Output 1 -> "Save verified draft"
    await openReviewTab('Review')
    await clickButton('Verify output 1')
    await flushPromises()
    await clickButton('Complete Replay')
    await flushPromises()
    expect(container.textContent).toContain('Save verified draft')

    // Trigger uncertain 500 batch save failure on BOTH Preview and Salesforce drafts
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(Object.assign(new Error('gateway timeout preview'), { status: 504 }))
      .mockRejectedValueOnce(Object.assign(new Error('gateway timeout sf'), { status: 504 }))

    await clickButton('Save verified draft')
    await flushPromises()
    await flushPromises()
    await openReviewTab('Salesforce HTTP draft')
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
    const initialPreviewOpId = apiMock.commitGenericImportBatch.mock.calls[0]![0].operation_id as string
    const initialSfOpId = apiMock.commitGenericImportBatch.mock.calls[1]![0].operation_id as string
    expect(initialPreviewOpId).toBeTruthy()
    expect(initialSfOpId).toBeTruthy()
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(true)

    // Fail BOTH "Preview conversion" AND "Review Salesforce HTTP draft"
    apiMock.previewBrowserRecordingConversion.mockRejectedValueOnce(new Error('preview refresh failed'))
    apiMock.importSalesforce.mockRejectedValueOnce(new Error('sf refresh failed'))

    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    // Verification ("Save verified draft"), BOTH "Applied 1 change(s)", script-name lock, and BOTH uncertain operation_ids MUST remain intact!
    expect(container.textContent).toContain('Save verified draft')
    await openReviewTab('Data & parameters')
    expect(previewParamPanel().textContent).toContain('Applied 1 change(s)')
    await openReviewTab('Salesforce HTTP draft')
    expect(sfParamPanel().textContent).toContain('Applied 1 change(s)')
    expect(container.querySelector<HTMLInputElement>('#browser-recording-script-name')!.disabled).toBe(true)

    apiMock.commitGenericImportBatch.mockClear()
    apiMock.commitGenericImportBatch.mockImplementation(async ({ scripts }: { scripts: any[] }) => ({
      count: scripts.length,
      scripts: scripts.map((s, idx) => ({
        id: `saved-r17-${idx}`,
        name: s.name,
        protocol: s.protocol,
        version: '1',
        created_at: '2026-05-12T20:10:00Z',
        script: s,
      })),
    }))

    // Dirty sibling guard so both retry saves pass stayInImportReview: true and remain in review
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="r17-sibling-dirty"]')!.click()
    })

    await clickButton('Save verified draft')
    await flushPromises()
    await flushPromises()
    await openReviewTab('Salesforce HTTP draft')
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
    expect(apiMock.commitGenericImportBatch.mock.calls[0]![0].operation_id).toBe(initialPreviewOpId)
    expect(apiMock.commitGenericImportBatch.mock.calls[1]![0].operation_id).toBe(initialSfOpId)

    // Part 2: Saved credential-preserving Preview & Salesforce drafts keep clean guard, credential lock, and cached saved-record reuse across failed refreshes!
    const credBrowserScript = {
      name: 'Cred Browser R17',
      protocol: 'browser' as const,
      metadata: { import: { preserved: { server_import_attestation_v1: 'cred-b-att-r17' } } },
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://acme.my.salesforce.com/login' }],
    }
    const credSfScript = {
      name: 'Cred SF R17',
      version: '1.0.0',
      protocol: 'http' as const,
      metadata: { import: { preserved: { server_import_attestation_v1: 'cred-sf-att-r17' } } },
      actions: [{ name: 'Aura', type: 'request' as const, method: 'POST', target: '/aura' }],
    }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: credBrowserScript,
      scripts: [credBrowserScript],
      source_secret_session_id: 'r17-cred-b-sec-1',
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      secret_binding_requirements: [{
        ...credentialRequirement,
        id: 'r17-cred-b-req',
        destination_value_preserved: true,
      }],
      warnings: [],
      stats: {},
    })
    apiMock.importSalesforce.mockResolvedValueOnce({
      script: credSfScript,
      scripts: [],
      source_secret_session_id: 'r17-cred-sf-sec-1',
      import_draft_expires_at: new Date(Date.now() + 600_000).toISOString(),
      secret_binding_requirements: [{
        ...credentialRequirement,
        id: 'r17-cred-sf-req',
        destination_value_preserved: true,
      }],
      warnings: [],
      stats: { converted_actions: 1 },
      summary: { salesforce_review: { detected: true } },
    })

    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    apiMock.commitGenericImportBatch.mockClear()
    await clickButton('Save unverified draft')
    await flushPromises()
    await flushPromises()
    await openReviewTab('Salesforce HTTP draft')
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="r17-sibling-clean"]')!.click()
    })

    // Fail BOTH refreshes on conversion API rejection
    apiMock.previewBrowserRecordingConversion.mockReset()
    apiMock.previewBrowserRecordingConversion.mockRejectedValueOnce(new Error('cred preview refresh failed'))
    apiMock.importSalesforce.mockRejectedValueOnce(new Error('cred sf refresh failed'))

    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    // Credential lock note, disabled SecretBindingReview inputs, clean navigation guard, and cached saved-record reuse MUST all survive!
    expect(container.querySelector('[data-testid="browser-script-name-locked-note"]')?.textContent).toContain('Saved — open in Visual Editor')
    await openReviewTab('Credentials')
    const previewSecretRadios = Array.from(container.querySelectorAll<HTMLInputElement>('.brp-credentials-panel .secret-binding-review input[type="radio"]'))
    expect(previewSecretRadios.length).toBeGreaterThan(0)
    expect(previewSecretRadios.every(r => r.disabled)).toBe(true)
    await openReviewTab('Salesforce HTTP draft')
    const sfSecretRadios = Array.from(container.querySelectorAll<HTMLInputElement>('.brp-preview-summary .secret-binding-review input[type="radio"]'))
    expect(sfSecretRadios.length).toBeGreaterThan(0)
    expect(sfSecretRadios.every(r => r.disabled)).toBe(true)

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="r17-leave"]')!.click()
    })
    expect(onLeave).toHaveBeenCalledTimes(1)

    apiMock.commitGenericImportBatch.mockClear()
    await clickButton('Save unverified draft')
    await flushPromises()
    await clickButton('Save Salesforce HTTP script')
    await flushPromises()
    expect(apiMock.commitGenericImportBatch).not.toHaveBeenCalled()
  })

  it('preserves existing draft state when discardSupersededSourceSecretSession fails on Preview conversion or Review Salesforce HTTP draft (Round 17 Finding #1b)', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const browserOut = {
      name: 'R17 Superseded Browser',
      protocol: 'browser' as const,
      actions: [{ name: 'Login', type: 'navigate' as const, target: 'https://acme.my.salesforce.com?u=1' }],
    }
    const sfOut = {
      name: 'R17 Superseded SF',
      version: '1.0.0',
      protocol: 'http' as const,
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [{ name: 'Aura', type: 'request' as const, method: 'POST', target: '/aura?r=1' }],
    }
    apiMock.getBrowserRecording.mockResolvedValue({
      session: { ...salesforceStoppedSession, project_id: 'project-1' },
    })
    apiMock.previewBrowserRecordingConversion
      .mockResolvedValueOnce({
        script: browserOut,
        scripts: [browserOut],
        source_secret_session_id: 'r17-sup-b-1',
        warnings: [],
        stats: {},
      })
      .mockResolvedValueOnce({
        script: { ...browserOut, name: 'Should Not Replace Preview' },
        scripts: [{ ...browserOut, name: 'Should Not Replace Preview' }],
        source_secret_session_id: 'r17-sup-b-2',
        warnings: [],
        stats: {},
      })
    apiMock.importSalesforce
      .mockResolvedValueOnce({
        script: sfOut,
        scripts: [],
        source_secret_session_id: 'r17-sup-sf-1',
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
        parameterization: {
          suggestions: [{
            id: 'pz_r17_sup_sf',
            kind: 'data_param',
            var_name: 'r',
            replacement: '{{var.r}}',
            confidence: 0.85,
            rule_id: 'data_param.query',
            rationale: 'record query',
            auto_apply: false,
            high_risk: false,
          }],
          summary: { total: 1 },
        },
      })
      .mockResolvedValueOnce({
        script: { ...sfOut, name: 'Should Not Replace SF' },
        scripts: [],
        source_secret_session_id: 'r17-sup-sf-2',
        warnings: [],
        stats: { converted_actions: 1 },
        summary: { salesforce_review: { detected: true } },
      })
    apiMock.applyImportParameterization.mockResolvedValueOnce({
      script: { ...sfOut, actions: [{ ...sfOut.actions[0], target: '/aura?r={{var.r}}' }] },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_r17_sup_sf' }],
      applied_count: 1,
    })

    await renderPanel({ onImported, onEdit })
    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Verify output 1')
    await flushPromises()
    await clickButton('Complete Replay')
    await flushPromises()
    expect(container.textContent).toContain('Save verified draft')

    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    await act(async () => {
      container.querySelector<HTMLInputElement>('.paramize-review input[type="checkbox"]')!.click()
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.paramize-review-header button'))
        .find(b => b.textContent?.includes('Apply selected'))!
        .click()
    })
    await flushPromises()
    expect(container.querySelector('.paramize-review')!.textContent).toContain('Applied 1 change(s)')

    // Reject retiring r17-sup-b-1 and r17-sup-sf-1 while allowing best-effort retirement of r17-sup-b-2 / r17-sup-sf-2
    apiMock.discardImportSecretSession.mockImplementation(async ({ source_secret_session_id }: { source_secret_session_id: string }) => {
      if (source_secret_session_id === 'r17-sup-b-1' || source_secret_session_id === 'r17-sup-sf-1') {
        throw new Error('cannot retire active session')
      }
    })

    await clickButton('Preview conversion')
    await flushPromises()
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()

    expect(container.textContent).toContain('Save verified draft')
    expect(container.textContent).not.toContain('Should Not Replace Preview')
    expect(container.querySelector('.paramize-review')!.textContent).toContain('Applied 1 change(s)')
    expect(container.textContent).not.toContain('Should Not Replace SF')
  })

  it('exposes aria-pressed on Pick verification and section buttons, labels mark actions without aria-pressed, and sets role="alert" on session.error (R-18, R-19)', async () => {
    apiMock.getBrowserRecording.mockResolvedValue({
      session: {
        ...recordingSession,
        picking: true,
        section: 'init',
        error: 'Target tab navigated away',
      },
    })
    await renderPanel()

    const sessionError = Array.from(container.querySelectorAll('.rec-feedback.error[role="alert"]'))
      .find(el => el.textContent?.includes('Target tab navigated away'))
    expect(sessionError).toBeDefined()

    const pickBtn = container.querySelector<HTMLButtonElement>('[data-testid="pick-mode-toggle"]')!
    expect(pickBtn.getAttribute('aria-pressed')).toBe('true')

    expect(container.querySelector('[data-testid="section-init"]')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('[data-testid="section-actions"]')?.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelector('[data-testid="section-teardown"]')?.getAttribute('aria-pressed')).toBe('false')

    const markSecretBtn = container.querySelector<HTMLButtonElement>('button[title="Mark as secret"]')!
    const markParamBtn = container.querySelector<HTMLButtonElement>('button[title="Mark as data parameter"]')!
    expect(markSecretBtn.getAttribute('aria-label')).toBe('Mark step #1 as secret')
    expect(markSecretBtn.hasAttribute('aria-pressed')).toBe(false)
    expect(markParamBtn.getAttribute('aria-label')).toBe('Mark step #1 as data parameter')
    expect(markParamBtn.hasAttribute('aria-pressed')).toBe(false)
  })

  it('persists error feedback past 4000ms with Dismiss button while auto-clearing success feedback at 4000ms (R-19)', async () => {
    vi.useFakeTimers()
    try {
      await renderPanel()

      // Empty navigate URL triggers error feedback
      await clickButton('Go')
      const errorBanner = container.querySelector('.brp-panel > .rec-feedback.error')
      expect(errorBanner).not.toBeNull()
      expect(errorBanner!.getAttribute('role')).toBe('alert')
      expect(errorBanner!.querySelector('.rec-feedback-text')?.textContent).toBe('Enter an http(s) URL to navigate to')

      // Error persists past 4000ms
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10_000)
      })
      expect(container.querySelector('.brp-panel > .rec-feedback.error')).not.toBeNull()

      // Explicit Dismiss clears it
      const dismissBtn = errorBanner!.querySelector<HTMLButtonElement>('button[aria-label="Dismiss error"]')!
      expect(dismissBtn.textContent).toBe('Dismiss')
      await act(async () => {
        dismissBtn.click()
      })
      expect(container.querySelector('.brp-panel > .rec-feedback.error')).toBeNull()

      // Success feedback auto-clears at 4000ms with role="status" and no Dismiss button
      apiMock.focusBrowserRecording.mockResolvedValueOnce({})
      await clickButton('Focus browser')
      await flushPromises()
      const successBanner = container.querySelector('.brp-panel > .rec-feedback.success')
      expect(successBanner).not.toBeNull()
      expect(successBanner!.getAttribute('role')).toBe('status')
      expect(successBanner!.querySelector('button[aria-label="Dismiss error"]')).toBeNull()

      await act(async () => {
        await vi.advanceTimersByTimeAsync(4000)
      })
      expect(container.querySelector('.brp-panel > .rec-feedback')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('reports session state, refreshes expiry on hidden true -> false, and supports confirmed Discard recording', async () => {
    vi.useFakeTimers()
    let nowMs = Date.parse('2026-11-22T12:00:00Z')
    const dateNowSpy = vi.spyOn(Date, 'now').mockImplementation(() => nowMs)
    const onSessionStateChange = vi.fn()
    const onDiscard = vi.fn()
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    let guardRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    function GuardWatcher() {
      guardRunner = useNavigationGuardRunner()
      return null
    }
    try {
      apiMock.getBrowserRecording.mockResolvedValue({
        session: { ...stoppedSession, project_id: 'project-1' },
      })
      apiMock.previewBrowserRecordingConversion.mockResolvedValue({
        ...credentialPreviewResult(),
        source_secret_session_id: 'sec-discard-1',
        import_draft_expires_at: '2026-11-22T12:05:00Z',
      })
      const renderTree = async (hidden: boolean) => {
        await act(async () => {
          root.render(
            <NavigationGuardProvider>
              <GuardWatcher />
              <BrowserRecorderControlPanel
                sessionId="brec-1"
                hidden={hidden}
                onSessionStateChange={onSessionStateChange}
                onDiscard={onDiscard}
              />
            </NavigationGuardProvider>,
          )
        })
        await flushPromises()
      }

      await renderTree(false)
      expect(onSessionStateChange).toHaveBeenLastCalledWith({
        sessionId: 'brec-1',
        status: 'stopped',
        loadError: '',
      })

      await clickButton('Preview conversion')
      await flushPromises()
      expect(guardRunner!.hasDirtyGuard()).toBe(true)

      // Cancel Discard recording -> keeps review and guard dirty
      await clickButton('Discard recording')
      expect(confirmSpy).toHaveBeenCalledWith(expect.stringContaining('Discard unsaved review changes and close this recording?'))
      expect(onDiscard).not.toHaveBeenCalled()
      expect(guardRunner!.hasDirtyGuard()).toBe(true)

      // Hide behind editor, advance past import_draft_expires_at, and return -> expiry check updates
      await renderTree(true)
      expect(container.querySelector<HTMLElement>('[data-testid="browser-recorder-panel"]')!.hidden).toBe(true)
      nowMs = Date.parse('2026-11-22T12:06:00Z')
      await renderTree(false)
      expect(container.querySelector<HTMLElement>('[data-testid="browser-recorder-panel"]')!.hidden).toBe(false)
      await clickButton('Save unverified draft')
      await flushPromises()
      expect(container.textContent).toContain('This credential-preserving import draft has expired')

      // Confirm Discard recording -> retires source secret session, cleans guard, calls onDiscard
      confirmSpy.mockReturnValue(true)
      await clickButton('Discard recording')
      await flushPromises()
      expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith(
        { project_id: 'project-1', source_secret_session_id: 'sec-discard-1' },
      )
      expect(guardRunner!.hasDirtyGuard()).toBe(false)
      expect(onDiscard).toHaveBeenCalledTimes(1)
    } finally {
      confirmSpy.mockRestore()
      dateNowSpy.mockRestore()
      vi.useRealTimers()
    }
  })

  it('keeps BrowserRecorderControlPanel guard dirty across Open in Visual Editor when multi-output scripts remain unsaved while allowing Back to recording review', async () => {
    const onEdit = vi.fn()
    const leaveWorkspace = vi.fn()
    const returnToReview = vi.fn()
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    let guardRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    function GuardWatcher() {
      guardRunner = useNavigationGuardRunner()
      return null
    }
    try {
      const split0 = { name: 'Checkout — Step 1', protocol: 'browser' as const, actions: [{ name: 'Open', type: 'navigate', target: '/' }] }
      const split1 = { name: 'Checkout (HTTP)', protocol: 'http' as const, actions: [{ name: 'GET /', type: 'request', method: 'GET', target: '/' }] }
      apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
      apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
        script: split0,
        scripts: [split0, split1],
        warnings: [],
        stats: {},
      })

      const renderTree = async (hidden: boolean) => {
        await act(async () => {
          root.render(
            <NavigationGuardProvider>
              <GuardWatcher />
              <BrowserRecorderControlPanel sessionId="brec-1" hidden={hidden} onEdit={onEdit} />
            </NavigationGuardProvider>,
          )
        })
        await flushPromises()
      }

      await renderTree(false)
      await clickButton('Preview conversion')
      await flushPromises()
      expect(guardRunner!.hasDirtyGuard()).toBe(true)

      await clickButton('Open in Visual Editor')
      await flushPromises()
      expect(confirmSpy).not.toHaveBeenCalled()
      expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Checkout — Step 1' }))
      // Park behind ScriptEditor with hidden={true}: companion outputs (scripts[1+]) remain unsaved so guard stays dirty!
      await renderTree(true)
      expect(guardRunner!.hasDirtyGuard()).toBe(true)

      await act(async () => {
        guardRunner!.runGuarded(leaveWorkspace)
      })
      expect(leaveWorkspace).not.toHaveBeenCalled()
      expect(document.body.textContent).toContain('Recording review')

      const keepEditingBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(
        b => b.textContent?.trim() === 'Keep editing',
      )!
      expect(keepEditingBtn).toBeDefined()
      await act(async () => {
        keepEditingBtn.click()
      })

      // Back to recording review retains BrowserRecorderControlPanel and returns without prompting.
      await act(async () => {
        guardRunner!.runGuarded(returnToReview, RECORDING_STUDIO_RETURN_TARGET.retainedGuardIds)
      })
      expect(document.body.querySelector('[role="dialog"]')).toBeNull()
      expect(returnToReview).toHaveBeenCalledTimes(1)
    } finally {
      confirmSpy.mockRestore()
    }
  })

  it('keeps BrowserRecorderControlPanel guard clean across hidden={true} re-renders after single-output Open in Visual Editor and restores dirtiness when hidden returns false (Round 3 #1)', async () => {
    const onEdit = vi.fn()
    const leaveWorkspace = vi.fn()
    let guardRunner: ReturnType<typeof useNavigationGuardRunner> | null = null
    function GuardWatcher() {
      guardRunner = useNavigationGuardRunner()
      return null
    }
    const singleScript = { name: 'Single Browser Script', protocol: 'browser' as const, actions: [{ name: 'Open', type: 'navigate', target: '/' }] }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: singleScript,
      scripts: [singleScript],
      warnings: [],
      stats: {},
    })

    const renderTree = async (hidden: boolean) => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <GuardWatcher />
            <BrowserRecorderControlPanel sessionId="brec-1" hidden={hidden} onEdit={onEdit} />
          </NavigationGuardProvider>,
        )
      })
      await flushPromises()
    }

    await renderTree(false)
    await clickButton('Preview conversion')
    await flushPromises()
    expect(guardRunner!.hasDirtyGuard()).toBe(true)

    await clickButton('Open in Visual Editor')
    await flushPromises()
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Single Browser Script' }))

    // Parking behind ScriptEditor (hidden={true}) marks guard clean and must NOT resurrect dirty state via reviewUnsavedLiveRef
    await renderTree(true)
    expect(guardRunner!.hasDirtyGuard()).toBe(false)
    await act(async () => {
      guardRunner!.runGuarded(leaveWorkspace)
    })
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(leaveWorkspace).toHaveBeenCalledTimes(1)

    // Returning from ScriptEditor (hidden={false}) restores dirty guard for the un-persisted review draft
    await renderTree(false)
    expect(guardRunner!.hasDirtyGuard()).toBe(true)
  })

  it('provides Slice 5 container review workspace: standalone review width, initial steps tab with history, section filter, one-shot auto-switch, HTTP single-sequence copy, and credential jump', async () => {
    apiMock.getBrowserRecording.mockResolvedValueOnce({ session: recordingSession })
    await renderPanel({ standalone: true })
    const panel = () => container.querySelector<HTMLElement>('[data-testid="browser-recorder-panel"]')!
    expect(panel().className).toContain('brp-standalone')
    expect(panel().className).not.toContain('brp-standalone-review')

    const sectionalStopped = {
      ...salesforceStoppedSession,
      id: 'brec-sf-s5',
      steps: [
        { seq: 1, kind: 'navigate', url: 'https://acme.my.salesforce.com/login', section: 'init', timestamp: '2026-05-12T20:00:01Z' },
        { seq: 2, kind: 'click', title: 'Open case', section: 'actions', timestamp: '2026-05-12T20:00:02Z', url: 'https://acme.my.salesforce.com/case' },
        { seq: 3, kind: 'click', title: 'Sign out', section: 'teardown', timestamp: '2026-05-12T20:00:03Z', url: 'https://acme.my.salesforce.com/logout' },
      ],
      step_count: 3,
    }
    sessionStorage.setItem('browser-verification-history:api:http://controller.test:brec-sf-s5', JSON.stringify(['rpl-prev']))
    apiMock.getBrowserRecording.mockResolvedValue({ session: sectionalStopped })
    await renderPanel({ standalone: true, sessionId: 'brec-sf-s5' })
    expect(panel().className).toContain('brp-standalone-review')

    // Starts on Captured steps before preview AND Previous recording verification is immediately visible without switching tabs.
    const tabs = () => Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    const tabByLabel = (label: string) => tabs().find(t => t.textContent?.includes(label))!
    expect(tabByLabel('Captured steps').getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.brp-verification-history')?.textContent).toContain('Previous recording verification')

    // Section filter filters steps by init / actions / teardown.
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.brp-step-section-filter button'))
        .find(b => b.textContent === 'Init')!.click()
    })
    expect(Array.from(container.querySelectorAll('.brp-step')).map(el => el.textContent)).toHaveLength(1)
    expect(container.querySelector('.brp-step')!.textContent).toContain('#1')

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.brp-step-section-filter button'))
        .find(b => b.textContent === 'All sections')!.click()
    })
    expect(container.querySelectorAll('.brp-step')).toHaveLength(3)

    // Single .btn-primary before preview is Preview conversion; preview switches ONCE to Review.
    expect(container.querySelectorAll('.rec-review-header .btn-primary')).toHaveLength(1)
    expect(container.querySelector('.rec-review-header .btn-primary')!.textContent).toBe('Preview conversion')

    const browserScript = { name: 'Checkout Flow', protocol: 'browser' as const, actions: [{ name: 'Open', type: 'navigate', target: '/' }] }
    const httpScript = { name: 'Checkout Flow (HTTP)', protocol: 'http' as const, actions: [{ name: 'GET /case', type: 'request', method: 'GET', target: '/case' }] }
    apiMock.previewBrowserRecordingConversion.mockResolvedValueOnce({
      script: browserScript,
      scripts: [browserScript, httpScript],
      http_script: httpScript,
      warnings: [],
      stats: {},
      correlations: [{ name: 'csrf', found_in_seq: 1, used_in_seqs: [2], pre_applied: true }],
      secret_binding_requirements: [{
        id: 'req-jump',
        kind: 'password',
        path: '/actions/0/value',
        label: 'Login password',
        suggested_name: 'SF_PASSWORD',
        required: true,
        script_index: 0,
      }],
    })

    await clickButton('Preview conversion')
    await flushPromises()

    expect(tabByLabel('Review').getAttribute('aria-selected')).toBe('true')
    expect(container.querySelectorAll('.rec-review-header .btn-primary')).toHaveLength(1)
    expect(container.querySelector('.rec-review-header .btn-primary')!.textContent).toContain('Save unverified draft')
    const httpCard = container.querySelector('[aria-label="Output 2: Checkout Flow (HTTP)"]')!
    expect(httpCard.querySelector('[aria-label="Recording environment"]')).toBeNull()
    expect(httpCard.textContent).toContain('1 main actions (HTTP scripts replay as a single main sequence)')
    await openReviewTab('Data & parameters')
    expect(container.querySelector('.brp-data-panel')?.textContent).toContain('Auto-applied')

    // Edit secret on Credentials tab, return manually to Captured steps (un-overridden), then verify blocking jump returns to Credentials and focuses tab.
    await openReviewTab('Credentials')
    const credInput = container.querySelector<HTMLInputElement>('.brp-credentials-panel .secret-binding-review input[type="text"]')!
    await setInputValue(credInput, 'INVALID/NAME')
    await openReviewTab('Captured steps')
    const jumpBtn = container.querySelector<HTMLButtonElement>('.rec-review-blocking-jump')!
    expect(jumpBtn).not.toBeNull()
    await act(async () => jumpBtn.click())
    expect(tabByLabel('Credentials').getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(tabByLabel('Credentials'))

    // Salesforce HTTP draft switches ONCE to Salesforce HTTP draft tab.
    await clickButton('Review Salesforce HTTP draft')
    await flushPromises()
    expect(tabByLabel('Salesforce HTTP draft').getAttribute('aria-selected')).toBe('true')
  })

  it('keeps Diagnostics badge count strictly consistent with session errors and preview-only warnings rendered in the panel', async () => {
    const failedWithDiagnostics = {
      ...salesforceStoppedSession,
      id: 'brec-diag-consistency',
      status: 'failed' as const,
      error: 'Browser exited unexpectedly',
      warnings: ['Session warning one'],
      annotations: [],
      annotation_count: 0,
      websocket_count: 0,
    }
    apiMock.getBrowserRecording.mockResolvedValue({ session: failedWithDiagnostics })
    await renderPanel({ sessionId: 'brec-diag-consistency' })

    const diagTab = await openReviewTab('Diagnostics')
    // session.error (1) + session.warnings (1) = 2
    expect(diagTab.textContent).toContain('2')
    const diagTabPanel = document.getElementById(diagTab.getAttribute('aria-controls')!)
    expect(diagTabPanel).not.toBeNull()
    expect(diagTabPanel!.hidden).toBe(false)
    const diagPanel = diagTabPanel!.querySelector<HTMLElement>('.brp-diagnostics-panel')!
    expect(diagPanel.textContent).toContain('Session error')
    expect(diagPanel.textContent).toContain('Browser exited unexpectedly')
    expect(diagPanel.textContent).toContain('Session warning one')
    expect(diagPanel.textContent).not.toContain('No console errors')
  })

  it('emits step selection summary read-only on click without stealing focus and wires sibling help popovers', async () => {
    const onSelectHelpField = vi.fn()
    const onSelectedStepSummaryChange = vi.fn()
    const onStepSelected = vi.fn()
    apiMock.browserRecorderBridge = { origin: 'http://127.0.0.1:27777', token: 'tok', session_id: 's-1' }
    apiMock.getBrowserRecording.mockResolvedValue({ session: stoppedSession })
    await renderPanel({
      onSelectHelpField,
      onSelectedStepSummaryChange,
      onStepSelected,
    })

    const stepSelectBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Select step #"]')
    expect(stepSelectBtn).not.toBeNull()
    stepSelectBtn!.focus()
    await act(async () => {
      stepSelectBtn!.click()
    })
    await flushPromises()
    expect(onStepSelected).toHaveBeenCalledTimes(1)
    expect(onSelectedStepSummaryChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ seq: expect.any(Number), kind: expect.any(String) }),
    )
    expect(document.activeElement).toBe(stepSelectBtn)

    await act(async () => {
      stepSelectBtn!.click()
    })
    await flushPromises()
    expect(onSelectedStepSummaryChange).toHaveBeenLastCalledWith(null)

    const httpCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
      .find(label => label.textContent?.includes('Also create a protocol-level HTTP script from the recorded HAR'))
      ?.querySelector<HTMLInputElement>('input[type="checkbox"]')
    expect(httpCheckbox).toBeDefined()
    await act(async () => {
      httpCheckbox!.click()
    })

    for (const [label, fieldId] of [
      ['About HTTP script level', 'http_script_level'],
      ['About split into one script per transaction', 'split_at_transactions'],
      ['About verify in a visible browser', 'verify_visible_browser'],
    ] as const) {
      const trigger = container.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)
      expect(trigger, label).not.toBeNull()
      expect(trigger!.closest('label')).toBeNull()
      await act(async () => {
        trigger!.click()
      })
      expect(onSelectHelpField).toHaveBeenLastCalledWith(fieldId)
    }
  })

})

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}
