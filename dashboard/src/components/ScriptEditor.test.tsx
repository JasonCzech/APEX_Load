import ScriptsAuthoringSurface from './ScriptsAuthoringSurface'
import { setCachedDslActionCatalog } from './dslActionCatalog'
import { LIVE_TABLE_SPEC } from './catalogActionFormFixture'
import type { ScriptSaveOptions, StoredScript } from '../types/storedContent'
// @vitest-environment jsdom

import { act, Suspense, useState, type ComponentProps, type ReactNode } from 'react'
import { flushSync } from 'react-dom'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { ApiError } from '../hooks/apiClient'
import { formatSnapshotRequestSection, formatSnapshotResponseSection } from '../utils/snapshotFormatUtils'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'
import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { KeyboardShortcutProvider } from '../hooks/KeyboardShortcutRoot'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import { formatSOAPFaultSummary } from './soapFaultUtils'
import RealScriptEditor from './ScriptEditor'
import { authoringFixture, savedAuthoringFixture } from '../test/scriptAuthoringFixtures'
import { RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE } from './runtimeVariableEvidence'
import { buildLocalReplayPreflight } from './replayPreflightUtils'

vi.unmock('./ux/confirmAction')

const { downloadTextFileMock } = vi.hoisted(() => ({
  downloadTextFileMock: vi.fn(),
}))

const { codeMirrorDispatchMock, codeMirrorScrollDoms } = vi.hoisted(() => ({
  codeMirrorDispatchMock: vi.fn(),
  codeMirrorScrollDoms: [] as HTMLElement[],
}))

const { useWebSocketMock, activeWebSocketSubscribers } = vi.hoisted(() => ({
  useWebSocketMock: vi.fn(),
  activeWebSocketSubscribers: new Set<{ onMessage?: (message: unknown) => void }>(),
}))

const { replaySessionIdMock } = vi.hoisted(() => ({ replaySessionIdMock: vi.fn() }))

const { aiAgentApiMock } = vi.hoisted(() => ({
  aiAgentApiMock: {
    getAIAgentStatus: vi.fn(),
    getEffectiveAccess: vi.fn(),
    sendAIAgentChat: vi.fn(),
  },
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// Existing rendering cases use an explicit paired baseline. Cases exercising
// loading/refusal pass initialAuthoring={null} to exercise real admission.
function ScriptEditor(props: ComponentProps<typeof RealScriptEditor>) {
  if (props.scriptId && props.initialScript && props.initialAuthoring === undefined) {
    const pair = authoringFixture(props.initialScript, props.scriptId, props.projectId || props.initialScript.project_id)
    return <RealScriptEditor {...props} initialScript={pair.projection.script} initialAuthoring={pair} />
  }
  return <RealScriptEditor {...props} />
}

const apiMock = {
  listScenarios: vi.fn(),
  getScript: vi.fn(),
  getScriptAuthoring: vi.fn(),
  getScriptSecretStatus: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  getApplicationSecretStatuses: vi.fn(),
  getApplicationSecretUsage: vi.fn(),
  listApplicationSecrets: vi.fn(),
  getProjectSecretUsage: vi.fn(),
  listProjectSecrets: vi.fn(),
  createProjectSecrets: vi.fn(),
  rebindScriptSecretReference: vi.fn(),
  createScript: vi.fn(),
  // Keyed creates reach the createScript mock; intent tests assert the key.
  createScriptKeyed: vi.fn(async (...args: [script: unknown, projectId?: string, folderId?: string | null, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScript(args[0], args[1], args[2]) })),
  updateScript: vi.fn(),
  previewScriptRepair: vi.fn(),
  applyScriptRepair: vi.fn(),
  downloadScript: vi.fn(),
  createAuthoringSession: vi.fn(),
  validateScript: vi.fn(),
  validateDraftScript: vi.fn(),
  getScriptValidationContext: vi.fn(),
  replayDraftScript: vi.fn(),
  replayScript: vi.fn(),
  startDraftBrowserReplaySession: vi.fn(),
  startBrowserReplaySession: vi.fn(),
  getBrowserReplaySession: vi.fn(),
  startDraftScriptDebugSession: vi.fn(),
  startScriptDebugSession: vi.fn(),
  previewBrowserToHTTP: vi.fn(),
  getScriptRecordingStatus: vi.fn(),
  pauseBrowserReplaySession: vi.fn(),
  resumeBrowserReplaySession: vi.fn(),
  stopBrowserReplaySession: vi.fn(),
  pauseScriptDebugSession: vi.fn(),
  resumeScriptDebugSession: vi.fn(),
  stepScriptDebugSession: vi.fn(),
  stopScriptDebugSession: vi.fn(),
  getScriptDebugSession: vi.fn(),
  updateScriptDebugBreakpoints: vi.fn(),
  diagnoseScriptReplay: vi.fn(),
  diagnoseCorrelations: vi.fn(),
  listAuthoringComponents: vi.fn(),
  createAuthoringComponent: vi.fn(),
  deleteAuthoringComponent: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
  listDataPools: vi.fn(),
  createDataPool: vi.fn(),
  createDataPoolRow: vi.fn(),
  previewParameterAllocation: vi.fn(),
}

// A compatible controller echoes the binding it validated: the draft
// fingerprint it was sent, or the stored revision it read (the most recent
// authoring baseline it served, else the wrapper's fixture baseline). Tests that exercise the binding
// itself return their own echo fields, which win.
const compatibleApi = new Proxy(apiMock, {
  get(target, key) {
    if (key === 'validateDraftScript') return compatibleValidateDraftScript
    if (key === 'validateScript') return compatibleValidateScript
    return target[key as keyof typeof target]
  },
})
async function compatibleValidateDraftScript(...args: unknown[]) {
  const response = await (apiMock.validateDraftScript as (...values: unknown[]) => unknown)(...args) as Record<string, unknown> | undefined
  const options = args[4] as { fingerprint?: string } | undefined
  return response && typeof response === 'object' && !('validated_fingerprint' in response) ? { ...response, validated_fingerprint: options?.fingerprint } : response
}
async function compatibleValidateScript(...args: unknown[]) {
  const response = await (apiMock.validateScript as (...values: unknown[]) => unknown)(...args) as Record<string, unknown> | undefined
  const served = apiMock.getScriptAuthoring.mock.results.filter(result => result.type === 'return')
  const baseline = served.length ? await (served[served.length - 1].value as Promise<{ projection?: { content_revision?: string } } | undefined>).catch(() => undefined) : undefined
  return response && typeof response === 'object' && !('validated_content_revision' in response) ? { ...response, validated_content_revision: baseline?.projection?.content_revision ?? authoringFixture().projection.content_revision } : response
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => compatibleApi,
}))

vi.mock('../hooks/api/useAIAgentApi', () => ({
  useAIAgentApi: () => aiAgentApiMock,
}))

vi.mock('../hooks/useWebSocket', async () => {
  const { useEffect, useRef } = await import('react')
  return {
    useWebSocket: (options?: { enabled?: boolean; onMessage?: (message: unknown) => void }) => {
      const subRef = useRef<{ onMessage?: (message: unknown) => void }>({})
      subRef.current.onMessage = options?.enabled === false ? undefined : options?.onMessage
      useEffect(() => {
        const entry = subRef.current
        activeWebSocketSubscribers.add(entry)
        return () => {
          activeWebSocketSubscribers.delete(entry)
        }
      }, [])
      return useWebSocketMock(options)
    },
  }
})

vi.mock('@uiw/react-codemirror', async () => {
  const { useEffect, useRef } = await import('react')
  const { apexDslSemanticHighlighting } = await import('./apexDslSemanticHighlighting')
  const flattenExtensions = (extensions: unknown): unknown[] => {
    if (!Array.isArray(extensions)) return [extensions]
    return extensions.flatMap(flattenExtensions)
  }
  const CodeMirrorMock = ({ value = '', onChange, onCreateEditor, extensions, basicSetup, editable = true, readOnly = false }: {
    value?: string
    onChange?: (value: string) => void
    onCreateEditor?: (view: unknown) => void
    extensions?: unknown[]
    basicSetup?: {
      lineNumbers?: boolean
      foldGutter?: boolean
      highlightActiveLine?: boolean
      highlightActiveLineGutter?: boolean
    } | boolean
    editable?: boolean
    readOnly?: boolean
  }) => {
    const ref = useRef<HTMLTextAreaElement | null>(null)
    const created = useRef(false)
    const hasApexDslSemanticHighlighting = flattenExtensions(extensions).includes(apexDslSemanticHighlighting())
    useEffect(() => {
      const el = ref.current
      if (!el) return // not mounted yet
      const lineStarts = (text: string) => {
        const starts: number[] = []
        let offset = 0
        text.split('\n').forEach(line => {
          starts.push(offset)
          offset += line.length + 1
        })
        return starts.length > 0 ? starts : [0]
      }
      const lineLayout = (text: string) => {
        const starts = lineStarts(text)
        const lineTexts = text.split('\n')
        const heights = lineTexts.map(line => (line.includes('WRAPPED_CODEMIRROR_TEST_LINE') ? 90 : 18))
        const tops: number[] = []
        let top = 0
        heights.forEach(height => {
          tops.push(top)
          top += height
        })
        return { starts, heights, tops, totalHeight: Math.max(1, top) }
      }
      const layout = lineLayout(value)
      Object.defineProperty(el, 'clientHeight', { configurable: true, value: 240 })
      Object.defineProperty(el, 'scrollHeight', { configurable: true, value: Math.max(960, layout.totalHeight) })
      if (!codeMirrorScrollDoms.includes(el)) {
        codeMirrorScrollDoms.push(el)
      }
      if (created.current || !onCreateEditor) return
      created.current = true
      // Minimal EditorView stand-in: reports the textarea's live selection + value so the
      // production right-click handler (which reads view.state) can be exercised under test.
      onCreateEditor({
        dispatch: codeMirrorDispatchMock,
        requestMeasure: (spec: { read: () => unknown; write: (value: unknown) => void }) => spec.write(spec.read()),
        scrollDOM: el,
        get state() {
          const el = ref.current
          const from = el?.selectionStart ?? 0
          const to = el?.selectionEnd ?? 0
          const doc = el?.value ?? value
          const { starts } = lineLayout(doc)
          const lineAtOffset = (offset: number) => {
            let lineNo = 1
            for (let index = 0; index < starts.length; index += 1) {
              if (starts[index] <= offset) {
                lineNo = index + 1
              } else {
                break
              }
            }
            return { from: starts[lineNo - 1], number: lineNo }
          }
          return {
            selection: { main: { from, to } },
            doc: {
              toString: () => doc,
              length: doc.length,
              lines: starts.length,
              line: (n: number) => {
                const lineNo = Math.max(1, Math.min(starts.length, n))
                return { from: starts[lineNo - 1], number: lineNo }
              },
              lineAt: lineAtOffset,
            },
          }
        },
        lineBlockAt: (offset: number) => {
          const doc = ref.current?.value ?? value
          const { starts, heights, tops } = lineLayout(doc)
          let lineNo = 1
          for (let index = 0; index < starts.length; index += 1) {
            if (starts[index] <= offset) {
              lineNo = index + 1
            } else {
              break
            }
          }
          const top = tops[lineNo - 1] ?? 0
          const height = heights[lineNo - 1] ?? 18
          return { from: starts[lineNo - 1], top, bottom: top + height, height }
        },
        lineBlockAtHeight: (height: number) => {
          const doc = ref.current?.value ?? value
          const { starts, heights, tops } = lineLayout(doc)
          let lineNo = 1
          for (let index = 0; index < tops.length; index += 1) {
            if (height >= tops[index]) {
              lineNo = index + 1
            } else {
              break
            }
          }
          const top = tops[lineNo - 1] ?? 0
          const blockHeight = heights[lineNo - 1] ?? 18
          return { from: starts[lineNo - 1], top, bottom: top + blockHeight, height: blockHeight }
        },
      })
    }, [onCreateEditor, value])
    return (
      <textarea
        data-testid="codemirror-mock"
        data-has-apex-dsl-semantic-highlighting={hasApexDslSemanticHighlighting ? 'true' : 'false'}
        data-line-numbers={typeof basicSetup === 'object' && basicSetup.lineNumbers ? 'true' : 'false'}
        data-fold-gutter={typeof basicSetup === 'object' && basicSetup.foldGutter ? 'true' : 'false'}
        data-highlight-active-line={typeof basicSetup === 'object' && basicSetup.highlightActiveLine ? 'true' : 'false'}
        data-highlight-active-line-gutter={typeof basicSetup === 'object' && basicSetup.highlightActiveLineGutter ? 'true' : 'false'}
        data-editable={editable ? 'true' : 'false'}
        data-read-only={readOnly ? 'true' : 'false'}
        readOnly={readOnly || !editable}
        ref={ref}
        value={value}
        onChange={event => onChange?.(event.currentTarget.value)}
      />
    )
  }
  return { default: CodeMirrorMock }
})

vi.mock('./scriptEditorUtils', async () => {
  const actual = await vi.importActual<typeof import('./scriptEditorUtils')>('./scriptEditorUtils')
  return {
    ...actual,
    downloadTextFile: downloadTextFileMock,
    createReplaySessionId: replaySessionIdMock,
  }
})

function cssRule(css: string, selector: string) {
  const selectorIndex = css.indexOf(`${selector} {`)
  expect(selectorIndex).toBeGreaterThanOrEqual(0)
  const bodyStart = css.indexOf('{', selectorIndex) + 1
  const bodyEnd = css.indexOf('}', bodyStart)
  return css.slice(bodyStart, bodyEnd)
}

function findButtonByText(root: ParentNode, text: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === text)
}

function findButtonByTitle(root: ParentNode, title: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('button')).find(button => (button.getAttribute('data-tooltip') || button.getAttribute('title')) === title)
}

function findReadinessCard(root: ParentNode) {
  return Array.from(root.querySelectorAll<HTMLElement>('.debug-readiness-card'))
    .find(card => card.textContent?.includes('Ready for debug?'))
}

/** The canonical group that shows each Author runtime section or HTTP panel. */
const RUNTIME_SECTION_GROUP: Record<string, string> = {
  'Script configuration': 'target_identity',
  'Imported source runtime settings': 'target_identity',
  'Run logic': 'run_logic_pacing',
  'Iteration pacing': 'run_logic_pacing',
  'Think time': 'think_time',
  'Error handling': 'errors_logging_diagnostics',
  Logging: 'errors_logging_diagnostics',
  'HTTP transport': 'protocol_behavior_session',
  'Request defaults': 'protocol_behavior_session',
  'Session & cache': 'protocol_behavior_session',
  'Browser (Playwright)': 'protocol_behavior_session',
  'Browser emulation': 'protocol_behavior_session',
  'Web HTTP/HTML compatibility': 'protocol_behavior_session',
  'SOAP settings': 'protocol_behavior_session',
  'Java over HTTP settings': 'protocol_behavior_session',
  Connection: 'transport_connections',
  Timeouts: 'transport_connections',
  'Database runtime': 'transport_connections',
  'TLS / SSL': 'security_proxy_auth',
  Proxy: 'security_proxy_auth',
  Authentication: 'security_proxy_auth',
}

/** The rail pill that opens the canonical group holding a runtime section: the groups are the only navigation. */
function runtimeGroupPill(root: ParentNode, label: string) {
  const groupId = RUNTIME_SECTION_GROUP[label] ?? label
  return root.querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${groupId}"]`) ?? undefined
}

/** The body text of one Author runtime section in the group shown. */
function runtimeSectionText(root: ParentNode, section: string) {
  return root.querySelector(`[data-runtime-section="${section}"]`)?.textContent || ''
}

function findWorkspaceTab(root: ParentNode, label: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent?.trim() === label)
}

function findCenterTab(root: ParentNode, label: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('.center-tab-button')).find(button => button.textContent?.trim() === label)
}

async function activateParameterDetailTab(root: ParentNode, label: 'Settings' | 'Data') {
  const tab = Array.from(root.querySelectorAll('.parameter-detail-tabs [role="tab"]'))
    .find(button => button.textContent?.trim() === label)
  if (tab) {
    await act(async () => {
      tab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
  }
}

async function activateParameterDataTab(root: ParentNode) {
  await activateParameterDetailTab(root, 'Data')
}

async function activateParameterInfoTab(root: ParentNode) {
  await activateParameterDetailTab(root, 'Settings')
}

function changeTextareaValue(textarea: HTMLTextAreaElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
  setter?.call(textarea, value)
  textarea.dispatchEvent(new Event('input', { bubbles: true }))
}

function changeInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function findInputByLabelText(root: ParentNode, labelText: string) {
  return Array.from(root.querySelectorAll('label')).find(label =>
    label.textContent?.includes(labelText),
  )?.querySelector('input') as HTMLInputElement | null | undefined
}

function findRuntimeCheckboxList(root: ParentNode, labelText: string) {
  return Array.from(root.querySelectorAll('.runtime-checkbox-list')).find(list =>
    list.textContent?.includes(labelText),
  ) as HTMLElement | undefined
}

function findOpenDebuggerButton(root: ParentNode) {
  return findWorkspaceTab(root, 'Debug')
}

function debugOutlineRows(root: ParentNode) {
  return Array.from(root.querySelectorAll<HTMLElement>('.debugger-rail [role="treeitem"]'))
}

function debugOutlineRow(root: ParentNode, name: string) {
  return debugOutlineRows(root).find(row => row.getAttribute('data-tooltip') === name)
}

function debugOutlineGutter(root: ParentNode, name: string) {
  return debugOutlineRow(root, name)?.querySelector<HTMLButtonElement>('button.script-outline-gutter') ?? null
}

async function flushReact() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
    await new Promise(resolve => setTimeout(resolve, 0))
  })
}

// These legacy cases inspect action evidence after completion. The completion
// summary itself is covered by its component tests and the browser workflow.
async function returnToDebugger(root: ParentNode) {
  if (!root.querySelector('.center-tab-panel.active .debug-completion-summary')) return
  const tab = findCenterTab(root, 'Request/Response') || findCenterTab(root, 'Browser Replay')
  if (tab) await act(async () => { tab.click() })
}

// The Request/Response inspector shows one view at a time: Response, Request,
// Correlation, Timing & transport, Network and Raw.
function inspectorTab(root: ParentNode, label: string) {
  return Array.from(root.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Request and response views"] [role="tab"]'))
    .find(button => button.firstElementChild?.textContent === label)
}

async function openInspectorTab(root: ParentNode, label: string) {
  const tab = inspectorTab(root, label)
  expect(tab, `inspector tab ${label}`).toBeDefined()
  await act(async () => { tab!.click() })
  return root.querySelector<HTMLElement>('.debugger-request-body [role="tabpanel"]:not([hidden])')!
}

async function showRequestView(root: ParentNode, label: 'Sent on the wire' | 'As scripted') {
  const button = Array.from(root.querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Request view"] button'))
    .find(node => node.textContent === label)
  expect(button, `request view ${label}`).toBeDefined()
  await act(async () => { button!.click() })
}

function findDebuggerRunButton(root: ParentNode, title = 'Run Replay') {
  return findButtonByTitle(root, title)
}

function TopbarContributionHarness() {
  const contribution = useActiveTopbarContribution()
  return (
    <div data-testid="topbar-contribution">
      {contribution?.titleNode}
      {contribution?.meta?.filter(item => !item.hidden).map(item => (
        item.onClick ? (
          <button
            type="button"
            className="topbar-meta-chip issue-pill-button"
            data-tone={item.tone}
            key={item.id}
            title={item.title}
            aria-label={item.ariaLabel}
            onClick={item.onClick}
          >
            {item.label}
          </button>
        ) : (
          <span className="topbar-meta-chip" data-tone={item.tone} key={item.id}>
            {item.label}
          </span>
        )
      ))}
      {contribution?.controls}
      {contribution?.secondaryActions?.filter(action => !action.hidden).map(action => (
        <button
          key={action.id}
          className={action.className}
          disabled={action.disabled}
          title={action.title}
          onClick={action.onClick}
        >
          {action.icon && <span className="topbar-action-icon">{action.icon}</span>}
          {action.label}
        </button>
      ))}
      {contribution?.primaryActions?.filter(action => !action.hidden).map(action => (
        <button
          key={action.id}
          disabled={action.disabled}
          title={action.title}
          onClick={action.onClick}
        >
          {action.label}
        </button>
      ))}
    </div>
  )
}

function AppShellScriptEditorHarness({ initialScript }: { initialScript: ScriptDefinition }) {
  const contribution = useActiveTopbarContribution()
  return (
    <>
      <span data-testid="app-shell-active-contribution">{contribution?.id || 'none'}</span>
      <TopbarContributionHarness />
      <ScriptEditor initialScript={initialScript} />
    </>
  )
}

function unavailableRuntimeMetadata(id: string, status = 'running', revision = '1') {
  const terminal = ['completed', 'failed', 'stopped'].includes(status)
  return { id, session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: revision,
    runtime_state: { version: 1, kind: 'full', session_id: id, session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: revision, state: 'unavailable', reason: terminal ? 'session_terminal' : status === 'paused' ? 'pause_pending' : 'not_paused', snapshot: null } }
}

function debugSessionResponse(report: {
  replay_session_id?: string
  group: string
  protocol: string
  started_at: string
  completed_at?: string
  success: boolean
  error?: string
  final_variables?: Record<string, string>
  runtime_evidence_unavailable?: boolean
  events: unknown[]
}, overrides: Record<string, unknown> = {}) {
  const terminal = Boolean(report.completed_at)
  return {
    replay_session_id: 'debug-session-1',
    debug_session_id: 'debug-session-1',
    session: {
      id: 'debug-session-1',
      session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa',
      state_revision: terminal ? '2' : '1',
      runtime_state: { version: 1, kind: 'full', session_id: 'debug-session-1', session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: terminal ? '2' : '1', state: 'unavailable', reason: terminal ? 'session_terminal' : 'not_paused', snapshot: null },
      group: report.group,
      protocol: report.protocol,
      status: terminal ? (report.success ? 'completed' : 'failed') : 'running',
      started_at: report.started_at,
      completed_at: report.completed_at,
      current_event_index: report.events.length - 1,
      events: report.events,
      report,
      logs: [],
      raw_output: [],
      ...overrides,
    },
  }
}

function heldDebugSession(revision = '10', value = 'held-value') {
  const base = debugSessionResponse({ group: 'held-debug', protocol: 'http', started_at: '2026-10-04T00:00:00Z', success: true, events: [] }).session
  return { ...base, ...unavailableRuntimeMetadata('debug-session-1', 'paused', revision), status: 'paused',
    runtime_state: { ...unavailableRuntimeMetadata('debug-session-1', 'paused', revision).runtime_state, state: 'paused', reason: 'boundary_held', snapshot: {
      state: 'complete', boundary: 'before_action', location: { phase: 'action', action_index: 0, event_index: 0, action_name: 'Get Products', action_type: 'request' },
      variables: [{ name: 'ordinary', value_state: 'assigned', value }], parameters: [], rows: [], frames: [], omissions: { variables: 0, parameters: 0, rows: 0, frames: 0, values: 0 },
    } } }
}

// The editor loads the Runtime Settings and Data and parameters documents on
// demand. Load the modules up front so a test that opens either tab sees the
// document after one act, whatever test runs first.
beforeAll(async () => {
  await import('./ScriptRuntimeSettingsView')
  await import('./DebugRuntimeSettingsWorkspace')
  await import('./ScriptReplayDebuggerView')
  await import('./ScriptEditorParameterDataDialog')
})

describe('ScriptEditor', () => {
  let container: HTMLDivElement
  let root: Root
  const writeText = vi.fn()

  const initialScript: ScriptDefinition = {
    name: 'Checkout Flow',
    version: '1.0.0',
    protocol: 'http',
    config: {
      base_url: 'https://api.example.com',
      think_time: { type: 'fixed', mean_ms: 1000 },
      pacing: { type: 'none' },
      run_logic: { iterations: 1, auto_transactions: 'none', block_scheduling: 'sequential', action_sequence: ['init', 'action', 'teardown'] },
      error_handling: { continue_on_error: false },
      log: { level: 'standard', extended_options: ['parameter_substitution'] },
      http: { proxy_mode: 'custom', proxy: { url: 'http://proxy.example.test:8080' } },
      browser: { cache_enabled: true, download_resources: 'recorded' },
      web_runtime: {
        additional_attributes: { env: 'perf' },
        download_filters: { mode: 'block_list', hosts: ['metrics.example.test'] },
        content_checks: [{ text: 'Access Denied', scope: 'any_response', fail_if_found: true }],
        network_simulation: { mode: 'preset', preset: 'dsl', latency_ms: 50, jitter_ms: 10, packet_loss_pct: 1.5 },
        streaming: { mode: 'adaptive', buffer_size_seconds: 30, bandwidth_estimation: 'rolling' },
        data_formatting: { auto_detect: true, chain: [{ type: 'base64' }] },
      },
    },
    actions: [
      {
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        headers: {
          'Content-Type': 'application/json',
        },
        body: '{"username":"demo"}',
        extractors: [],
        assertions: [{ type: 'status_code', expected: 200 }],
      },
    ],
    parameters: [
      {
        name: 'session_id',
        type: 'counter',
        update: 'each_iteration',
        start: 100,
        step: 1,
      },
    ],
    data_sources: [],
  }

  beforeEach(() => {
    vi.resetAllMocks()
    let debugRunNumber = 0
    replaySessionIdMock.mockImplementation(() => `debug-session-${++debugRunNumber}`)
    window.localStorage.clear()
    window.sessionStorage.clear()
    window.location.hash = ''
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    if (!HTMLElement.prototype.scrollIntoView) {
      Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', {
        configurable: true,
        value: vi.fn(),
      })
    }
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })
    writeText.mockReset()
    downloadTextFileMock.mockReset()
    downloadTextFileMock.mockResolvedValue('saved')
    codeMirrorDispatchMock.mockReset()
    codeMirrorScrollDoms.length = 0
    apiMock.getScript.mockResolvedValue({ script: initialScript })
    apiMock.listScenarios.mockResolvedValue({ scenarios: [] })
    aiAgentApiMock.getAIAgentStatus.mockResolvedValue({
      enabled: true,
      configured: true,
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      status_reason: 'ready',
    })
    aiAgentApiMock.getEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      domain_id: 'dom-1',
      resources: [
        { id: 'scripts_and_imports', name: 'Scripts', description: '', operations: [{ id: 'manage_scripts', label: 'Edit scripts', allowed: true }] },
        { id: 'system_configuration', name: 'System', description: '', operations: [{ id: 'manage_system', label: 'Manage system', allowed: true }] },
      ],
    })
    aiAgentApiMock.sendAIAgentChat.mockResolvedValue({
      reply: 'Sample agent guidance.',
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      usage: { prompt_tokens: 40, completion_tokens: 20, total_tokens: 60 },
    })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      resources: [{ id: 'authoring', operations: [{ id: 'manage_data_pools', allowed: true }] }],
    })
    apiMock.listDataPools.mockResolvedValue({ data_pools: [], count: 0 })
    apiMock.previewParameterAllocation.mockResolvedValue({ block_size: 1, blocks: [] })
    apiMock.getScriptAuthoring.mockImplementation(async (id: string, projectId?: string) => authoringFixture((await apiMock.getScript(id)).script, id, projectId))
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'script-1',
      project_id: 'project-1',
      required: [],
      configured: [],
      missing: [],
      secrets: [],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
    })
    apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
      project_id: projectId,
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: names.map(name => ({ name, configured: false })),
    }))
    apiMock.getProjectSecretUsage.mockImplementation(async (projectId: string, name: string) => ({
      project_id: projectId,
      name,
      usage_revision: `usage-${name}`,
      consumer_count: 1,
      reference_count: 1,
      consumers: [{ script_id: 'script-1', script_name: 'Checkout Flow', reference_count: 1 }],
      limit: 50,
      offset: 0,
      has_more: false,
    }))
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [],
      count: 0,
    })
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 1 })
    apiMock.createScript.mockResolvedValue({ id: 'script-1' })
    apiMock.updateScript.mockImplementation(async (id: string, script: ScriptDefinition) => savedAuthoringFixture(script, id))
    apiMock.downloadScript.mockResolvedValue('{"preserved":"download-password"}')
    apiMock.validateScript.mockResolvedValue({
      script_id: 'script-1',
      valid: true,
      issues: [],
      warnings: [],
    })
    apiMock.validateDraftScript.mockResolvedValue({
      script_id: '',
      valid: true,
      issues: [],
      warnings: [],
    })
    apiMock.replayDraftScript.mockResolvedValue({
      report: {
        group: 'Checkout Flow-replay',
        protocol: 'http',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [],
      },
    })
    apiMock.replayScript.mockResolvedValue({
      report: {
        group: 'Checkout Flow-replay',
        protocol: 'http',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [],
      },
    })
    apiMock.startDraftScriptDebugSession.mockResolvedValue(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [],
    }))
    apiMock.startScriptDebugSession.mockResolvedValue(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [],
    }))
    apiMock.startDraftBrowserReplaySession.mockResolvedValue({
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'running', '1'),
        id: 'browser-replay-1',
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        updated_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })
    apiMock.startBrowserReplaySession.mockResolvedValue({
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'running', '1'),
        id: 'browser-replay-1',
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        updated_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })
    apiMock.getBrowserReplaySession.mockImplementation(async (sessionId: string) => ({
      session: {
        id: sessionId,
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        current_event_index: 0,
        started_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    }))
    apiMock.previewBrowserToHTTP.mockResolvedValue({
      schema_version: 'apexload.browser_to_http_preview.v1',
      generated_at: '2026-05-14T20:00:02Z',
      replay_session_id: 'browser-replay-1',
      generated_script: {
        ...initialScript,
        name: 'Checkout Flow HTTP Draft',
        protocol: 'http',
        actions: [
          { name: 'GET /api/cart', type: 'request', method: 'GET', target: 'https://shop.example.test/api/cart' },
        ],
      },
      review: {
        status: 'needs_repair',
		promotion_status: 'blocked',
        source_browser_actions: 1,
        captured_requests: 1,
        generated_http_actions: 1,
        skipped_static_assets: 0,
		correlation_candidates: [{ name: 'csrf_token', source: 'query', evidence: 'GET /api/cart' }],
        data_source_candidates: [{ name: 'customer_id', source: 'query', value: '123', evidence: 'GET /api/cart' }],
		blocking_findings: [{ severity: 'error', summary: 'Correlation evidence is not durable.', evidence: 'Uploaded network evidence only.', action: 'Run and retain a successful replay.' }],
        findings: ['1 replay network request(s) were converted into an HTTP draft.'],
		next_actions: ['Run and retain a successful replay.'],
		evidence: {
		  replay_session_id: 'browser-replay-1',
		  replay_session_resolved: true,
		  replay_session_status: 'completed',
		  replay_session_successful: true,
		  replay_network_entries: 1,
		  network_durable: true,
		  correlation_durable: false,
		  durable: false,
		  verification_status: 'correlation_evidence_required',
		  network_entries: 1,
		  correlation_observations: 0,
		},
      },
	  governance: {
		status: 'blocked',
		approval_required: true,
		approval_status: 'missing',
		required_evidence: ['durable_correlation_evidence'],
		blockers: [{ severity: 'error', summary: 'Correlation evidence is not durable.', evidence: 'Uploaded network evidence only.', action: 'Run and retain a successful replay.' }],
		next_actions: ['Run and retain a successful replay.'],
	  },
	  diff: {
		source_protocol: 'browser',
		generated_protocol: 'http',
		source_browser_actions: 1,
		generated_http_actions: 1,
		captured_requests: 1,
		endpoint_coverage_pct: 100,
	  },
      scenario_template: {
        name: 'Checkout Flow Canary Plus HTTP Load',
        duration: '10m',
        groups: [
          { name: 'browser_canary', script_id: '{{browser_script_id}}', protocol: 'browser', vusers: 1, purpose: 'UX and migration evidence' },
          { name: 'protocol_load', script_id: '{{generated_http_script_id}}', protocol: 'http', vusers: 50, purpose: 'Protocol-load density after validation and approval' },
        ],
      },
    })
    apiMock.getScriptRecordingStatus.mockResolvedValue({ exists: false })
    apiMock.pauseBrowserReplaySession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'paused', '1'), status: 'paused' } })
    apiMock.resumeBrowserReplaySession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'), status: 'running' } })
    apiMock.stopBrowserReplaySession.mockResolvedValue(undefined)
    apiMock.pauseScriptDebugSession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'paused', '1'), status: 'paused' } })
    apiMock.resumeScriptDebugSession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'), status: 'running' } })
    apiMock.stepScriptDebugSession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'paused', '1'), status: 'paused' } })
    apiMock.stopScriptDebugSession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'stopped', '2'), status: 'stopped' } })
    apiMock.getScriptDebugSession.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'), id: 'debug-session-1', status: 'running', events: [] } })
    apiMock.updateScriptDebugBreakpoints.mockResolvedValue({ session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'), breakpoints: [] } })
    apiMock.listAuthoringComponents.mockResolvedValue({ components: [], count: 0 })
    apiMock.createAuthoringComponent.mockResolvedValue({ component: { id: 'block-1' } })
    apiMock.deleteAuthoringComponent.mockResolvedValue(undefined)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    activeWebSocketSubscribers.clear()
    vi.clearAllMocks()
    window.location.hash = ''
  })

  it('passes APEX DSL semantic highlighting to the Script JSON editor', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const codeEditors = Array.from(container.querySelectorAll('[data-testid="codemirror-mock"]'))
    expect(codeEditors.some(editor => editor.getAttribute('data-has-apex-dsl-semantic-highlighting') === 'true')).toBe(true)
  })

  it('does not render the page title inside the scrollable editor body', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })

    expect(container.querySelector('.editor-header h2')).toBeNull()
    expect(container.querySelector('.editor-header')?.textContent).not.toContain('Edit script')
    expect(container.querySelector('.editor-header .editor-actions')).not.toBeNull()
    expect(container.querySelector('.side-panel-script-name')).not.toBeNull()
  })

  it('loads stored secret status, opens script bindings, and refreshes it after save', async () => {
    apiMock.getProjectSecretStatuses
      .mockResolvedValueOnce({
        project_id: 'project-1',
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
        secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      })
      .mockResolvedValueOnce({
        project_id: 'project-1',
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
        secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      })
      .mockResolvedValueOnce({
        project_id: 'project-1',
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
        secrets: [{ name: 'LOGIN_TOKEN', configured: true }],
      })
    apiMock.getScriptSecretStatus
      .mockResolvedValueOnce({
        script_id: 'script-1',
        project_id: 'project-1',
        required: ['LOGIN_TOKEN'],
        configured: [],
        missing: ['LOGIN_TOKEN'],
        secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
      })
      .mockResolvedValueOnce({
        script_id: 'script-1',
        project_id: 'project-1',
        required: ['LOGIN_TOKEN'],
        configured: [],
        missing: ['LOGIN_TOKEN'],
        secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
        bindings: [{ name: 'LOGIN_TOKEN', configured: false, occurrence_count: 1, locations: ['/actions/0/headers/Authorization'] }],
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
      })
      .mockResolvedValueOnce({
        script_id: 'script-1',
        project_id: 'project-1',
        required: ['LOGIN_TOKEN'],
        configured: ['LOGIN_TOKEN'],
        missing: [],
        secrets: [{ name: 'LOGIN_TOKEN', configured: true }],
        capabilities: {
          provider: 'encrypted_database',
          writable: true,
          create_supported: true,
          replace_supported: true,
          source_secret_migration_policy_enabled: false,
        },
      })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()

    expect(apiMock.getScriptSecretStatus).toHaveBeenCalledWith('script-1')
    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('1 project secret still needs configuration')
    // A known missing secret refuses replay: Debug names it and opens it
    // instead of starting a run the controller refuses.
    const blockedRunButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Resolve 1 blocker'))
    expect(blockedRunButton?.disabled).toBe(false)
    expect((blockedRunButton?.dataset.tooltip || blockedRunButton?.title)).toContain('Configure project secret: LOGIN_TOKEN')
    expect(container.textContent).toContain('Configure missing project secret: LOGIN_TOKEN.')
    expect(container.textContent).toContain('Needs attention')

    const configureButton = findButtonByText(container, 'Configure secrets')
    await act(async () => {
      configureButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()
    expect(document.body.textContent).toContain('Secret Bindings · Checkout Flow')
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
    expect(window.location.hash).toBe('')
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Close')?.click()
    })

    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input')
    expect(nameInput).toBeTruthy()
    if (!nameInput) return
    await act(async () => {
      changeInputValue(nameInput, 'Checkout Flow Updated')
      await Promise.resolve()
    })
    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()

    expect(apiMock.getScriptSecretStatus).toHaveBeenCalledTimes(3)
    expect(container.querySelector('.script-secret-banner')).toBeNull()
  })

  it('probes secret references from valid unsaved raw JSON before replay', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    apiMock.getProjectSecretStatuses.mockClear()

    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const editJsonButton = findButtonByText(container, 'Edit JSON')
    await act(async () => {
      editJsonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const codeArea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(codeArea).toBeTruthy()
    if (!codeArea) return

    const rawDraft: ScriptDefinition = {
      ...initialScript,
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.RAW_JSON_TOKEN}}' },
      }],
    }
    await act(async () => {
      changeTextareaValue(codeArea, JSON.stringify({ script: rawDraft }, null, 2))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['RAW_JSON_TOKEN'])
    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('1 project secret still needs configuration')
    const runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Resolve 1 blocker'))
    expect(runButton?.disabled).toBe(false)
    expect((runButton?.dataset.tooltip || runButton?.title)).toContain('Configure project secret: RAW_JSON_TOKEN')
    expect(apiMock.startDraftScriptDebugSession).not.toHaveBeenCalled()
  })

  it('takes an unsaved draft\'s missing project secret to Save & configure secrets, and never saves it from a start or its row', async () => {
    const secretScript: ScriptDefinition = {
      ...initialScript,
      actions: [{ ...initialScript.actions[0], headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }
    const onSave = vi.fn()
    const frames = new Map<number, FrameRequestCallback>()
    let nextFrame = 0
    const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
    const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
    const runFrames = async () => { await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) }) }
    try {
      await act(async () => {
        root.render(<KeyboardShortcutProvider><ScriptEditor initialScript={secretScript} initiallyDirty projectId="project-1" onSave={onSave} /></KeyboardShortcutProvider>)
      })
      await flushReact()
      const configure = container.querySelector<HTMLButtonElement>('.script-secret-banner button')
      expect(configure?.textContent).toBe('Save & configure secrets')
      // The editor's Debug action, now "Resolve 1 blocker".
      const resolve = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-ide-quick-actions button')).find(button => button.textContent?.includes('Resolve 1 blocker'))
      expect(resolve).toBeTruthy()
      await act(async () => { resolve!.click() })
      await flushReact()
      await runFrames()
      expect(apiMock.createScriptKeyed).not.toHaveBeenCalled()
      expect(document.activeElement).toBe(configure)
      // F5 goes the same way.
      await act(async () => { configure!.blur() })
      await act(async () => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'F5', bubbles: true })) })
      await flushReact()
      await runFrames()
      expect(document.activeElement).toBe(configure)
      // So does its Author Problems row.
      await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!.click() })
      const row = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Configure project secret: LOGIN_TOKEN'))
      expect(row).toBeTruthy()
      await act(async () => { configure!.blur(); row!.click() })
      await flushReact()
      await runFrames()
      expect(document.querySelector('[role="dialog"]')).toBeNull()
      expect(document.activeElement).toBe(configure)
    } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
    expect(apiMock.createScriptKeyed).not.toHaveBeenCalled()
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.updateScript).not.toHaveBeenCalled()
    expect(onSave).not.toHaveBeenCalled()
    expect(apiMock.startDraftScriptDebugSession).not.toHaveBeenCalled()
    expect(document.body.textContent).not.toContain('Secret Bindings')
  })

  it('treats a fresh missing project status as authoritative over persisted configured status', async () => {
    const secretScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.getScriptSecretStatus.mockResolvedValueOnce({
      script_id: 'script-1',
      project_id: 'project-1',
      required: ['LOGIN_TOKEN'],
      configured: ['LOGIN_TOKEN'],
      missing: [],
      secrets: [{ name: 'LOGIN_TOKEN', configured: true }],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
    })
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={secretScript} projectId="project-1" />)
    })
    await flushReact()

    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('1 project secret still needs configuration')
    const runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Resolve 1 blocker'))
    expect(runButton?.disabled).toBe(false)
    expect((runButton?.dataset.tooltip || runButton?.title)).toContain('Configure project secret: LOGIN_TOKEN')
    // Resolving it opens the script's secret bindings; nothing starts.
    await act(async () => { runButton?.click() })
    await flushReact()
    expect(document.body.textContent).toContain('Secret Bindings · Checkout Flow')
    expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
  })

  it('blocks on an unbound Custom proxy secret with the proxy wording, and never outside Custom', async () => {
    const proxied = (mode: string): ScriptDefinition => ({
      ...initialScript,
      config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: mode, proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
    })
    const capabilities = { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false }
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({ project_id: 'project-1', capabilities, secrets: [{ name: 'ENTERPRISE_PROXY_PASSWORD', configured: false }] })
    await act(async () => { root.render(<ScriptEditor initialScript={proxied('custom')} projectId="project-1" />) })
    await flushReact()
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['ENTERPRISE_PROXY_PASSWORD'])
    const runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Resolve 1 blocker'))
    expect((runButton?.dataset.tooltip || runButton?.title)).toContain('Custom proxy credential not bound')
    expect(container.textContent).toContain('The proxy password uses the secret ENTERPRISE_PROXY_PASSWORD, which is not bound to a project secret. Bind a project secret to it, or change Proxy mode to No proxy, System or PAC.')

    // Outside Custom the reference stays in the script but nothing requires it.
    await act(async () => { root.unmount() })
    root = createRoot(container)
    apiMock.getProjectSecretStatuses.mockClear()
    await act(async () => { root.render(<ScriptEditor initialScript={proxied('system')} projectId="project-1" />) })
    await flushReact()
    expect(apiMock.getProjectSecretStatuses).not.toHaveBeenCalled()
    expect(container.querySelector('.script-secret-banner')).toBeNull()
    expect(container.textContent).not.toContain('Custom proxy credential not bound')
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).some(button => /Resolve \d+ blocker/.test(button.textContent || ''))).toBe(false)
  })

  it('drops a saved Custom proxy blocker the server status still lists once the unsaved draft switches Proxy mode, and restores it on switching back', async () => {
    const proxied = (mode: string): ScriptDefinition => ({
      ...initialScript,
      config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: mode, proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
    })
    const capabilities = { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false }
    // The persisted status describes the saved Custom script: it keeps
    // listing the proxy secret as required until a save.
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'script-1',
      project_id: 'project-1',
      required: ['ENTERPRISE_PROXY_PASSWORD'],
      missing: ['ENTERPRISE_PROXY_PASSWORD'],
      configured: [],
      secrets: [{ name: 'ENTERPRISE_PROXY_PASSWORD', configured: false }],
      capabilities,
    })
    apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
      project_id: projectId, capabilities, secrets: names.map(name => ({ name, configured: false })),
    }))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={proxied('custom')} projectId="project-1" />) })
    await flushReact()
    expect(apiMock.getScriptSecretStatus).toHaveBeenCalled()
    const proxyBody = 'The proxy password uses the secret ENTERPRISE_PROXY_PASSWORD, which is not bound to a project secret. Bind a project secret to it, or change Proxy mode to No proxy, System or PAC.'
    const resolveButton = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /Resolve \d+ blocker/.test(button.textContent || ''))
    const expectBlocked = () => {
      expect((resolveButton()?.dataset.tooltip || resolveButton()?.title)).toContain('Custom proxy credential not bound')
      // The banner and the preflight card word it as the problem list does,
      // with the Proxy mode way out, never as a value only binding supplies.
      const banner = container.querySelector('.script-secret-banner')
      expect(banner?.textContent).toContain('Custom proxy credential not bound')
      expect(banner?.textContent).toContain(proxyBody)
      expect(banner?.textContent).toContain('change Proxy mode to No proxy, System or PAC')
      expect(banner?.textContent).not.toContain('project secret still needs configuration')
      expect(banner?.textContent).not.toContain('until values are available')
      const alerts = container.querySelector('.replay-preflight-alerts')
      expect(alerts?.textContent).toContain(proxyBody)
      expect(alerts?.textContent).not.toContain('Missing secret: ENTERPRISE_PROXY_PASSWORD')
    }
    expectBlocked()

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      runtimeGroupPill(container, 'Web HTTP/HTML compatibility')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // Web HTTP/HTML compatibility points to the one proxy editor, on HTTP Transport > Proxy.
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open proxy settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const proxyModeSelect = () => Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'system' && option.textContent?.includes('environment proxy')),
    ) as HTMLSelectElement | undefined
    expect(proxyModeSelect()?.value).toBe('custom')
    const chooseMode = async (mode: string) => {
      const select = proxyModeSelect()
      expect(select).toBeTruthy()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set?.call(select, mode)
        select?.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flushReact()
    }

    apiMock.getProjectSecretStatuses.mockClear()
    await chooseMode('none')
    expect(proxyModeSelect()?.value).toBe('none')
    // Only the unsaved draft changed: the persisted status still lists the
    // secret, and the draft's Proxy mode decides that nothing needs it.
    expect(container.textContent).not.toContain('Custom proxy credential not bound')
    expect(container.querySelector('.script-secret-banner')).toBeNull()
    expect(container.textContent).not.toContain('Missing secret: ENTERPRISE_PROXY_PASSWORD')
    expect(resolveButton()).toBeUndefined()
    expect(apiMock.getProjectSecretStatuses.mock.calls.some(([, names]) => (names as string[]).includes('ENTERPRISE_PROXY_PASSWORD'))).toBe(false)

    await chooseMode('custom')
    expectBlocked()
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('stops waiting on an unavailable secret check for a saved Custom proxy secret once the unsaved draft switches Proxy mode', async () => {
    const proxied = (mode: string): ScriptDefinition => ({
      ...initialScript,
      config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: mode, proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
    })
    const capabilities = { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false }
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'script-1',
      project_id: 'project-1',
      required: ['ENTERPRISE_PROXY_PASSWORD'],
      missing: ['ENTERPRISE_PROXY_PASSWORD'],
      configured: [],
      secrets: [{ name: 'ENTERPRISE_PROXY_PASSWORD', configured: false }],
      capabilities,
    })
    // The project-scoped check cannot answer: while the draft needs the
    // secret, replay waits on it.
    apiMock.getProjectSecretStatuses.mockRejectedValue(new Error('secret status unavailable'))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={proxied('custom')} projectId="project-1" />) })
    await flushReact()
    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('Project secret status is unavailable')

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      runtimeGroupPill(container, 'Web HTTP/HTML compatibility')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // Web HTTP/HTML compatibility points to the one proxy editor, on HTTP Transport > Proxy.
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open proxy settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const chooseMode = async (mode: string) => {
      const select = Array.from(container.querySelectorAll('select')).find(candidate =>
        Array.from(candidate.options).some(option => option.value === 'system' && option.textContent?.includes('environment proxy')),
      ) as HTMLSelectElement | undefined
      expect(select).toBeTruthy()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set?.call(select, mode)
        select?.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flushReact()
    }
    // The persisted status still lists the secret as required; the unsaved
    // draft's Proxy mode says nothing needs it, so there is nothing to check.
    await chooseMode('system')
    expect(container.querySelector('.script-secret-banner')).toBeNull()
    expect(container.textContent).not.toContain('Project secret status is unavailable')
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).some(button => /Resolve \d+ blocker/.test(button.textContent || ''))).toBe(false)

    await chooseMode('custom')
    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('Project secret status is unavailable')
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('counts only the non-proxy secrets in the banner headline and adds the proxy way out after it', async () => {
    const script: ScriptDefinition = {
      ...initialScript,
      config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: 'custom', proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
      actions: [{ ...initialScript.actions[0], headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }
    const capabilities = { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false }
    apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
      project_id: projectId, capabilities, secrets: names.map(name => ({ name, configured: false })),
    }))
    await act(async () => { root.render(<ScriptEditor initialScript={script} projectId="project-1" />) })
    await flushReact()
    const banner = container.querySelector('.script-secret-banner')
    expect(banner?.querySelector('strong')?.textContent).toBe('1 project secret still needs configuration')
    expect(banner?.textContent).toContain('replay will remain blocked until values are available. The proxy password uses the secret ENTERPRISE_PROXY_PASSWORD, which is not bound to a project secret. Bind a project secret to it, or change Proxy mode to No proxy, System or PAC.')
    const alerts = container.querySelector('.replay-preflight-alerts')
    expect(alerts?.textContent).toContain('Missing secret: LOGIN_TOKEN')
    expect(alerts?.textContent).not.toContain('Missing secret: ENTERPRISE_PROXY_PASSWORD')
  })

  it('lists the Custom proxy blocker when only the unapplied JSON draft switches Proxy mode to Custom', async () => {
    const proxied = (mode: string): ScriptDefinition => ({
      ...initialScript,
      config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: mode, proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
    })
    const capabilities = { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false }
    apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
      project_id: projectId, capabilities, secrets: names.map(name => ({ name, configured: false })),
    }))
    await act(async () => { root.render(<ScriptEditor initialScript={proxied('none')} projectId="project-1" />) })
    await flushReact()
    expect(container.textContent).not.toContain('Custom proxy credential not bound')
    await act(async () => { findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => { findButtonByText(container, 'Edit JSON')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const codeArea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement
    await act(async () => {
      changeTextareaValue(codeArea, JSON.stringify({ script: proxied('custom') }, null, 2))
      await Promise.resolve()
    })
    await flushReact()
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['ENTERPRISE_PROXY_PASSWORD'])
    // The start gate and the problem list tell one story about the draft.
    const runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Resolve 1 blocker'))
    expect((runButton?.dataset.tooltip || runButton?.title)).toContain('Custom proxy credential not bound')
    expect(container.textContent).toContain('Custom proxy credential not bound')
  })

  it('reports a created dedicated secret when the later editor save fails', async () => {
    const secretScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        ...initialScript.actions[0],
        headers: {
          ...initialScript.actions[0].headers,
          Authorization: 'Bearer {{secret.LOGIN_TOKEN}}',
        },
      }],
    }
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'script-1',
      project_id: 'project-1',
      required: ['LOGIN_TOKEN'],
      configured: [],
      missing: ['LOGIN_TOKEN'],
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      bindings: [{
        name: 'LOGIN_TOKEN', configured: false, occurrence_count: 1,
        locations: ['/actions/0/headers/Authorization'],
      }],
      capabilities: {
        provider: 'encrypted_database', writable: true, create_supported: true,
        replace_supported: true, source_secret_migration_policy_enabled: false,
      },
    })
    apiMock.getProjectSecretUsage.mockImplementation(async (projectId: string, name: string) => ({
      project_id: projectId,
      name,
      usage_revision: `usage-${name}`,
      consumer_count: name === 'LOGIN_TOKEN' ? 2 : 0,
      reference_count: name === 'LOGIN_TOKEN' ? 2 : 0,
      consumers: name === 'LOGIN_TOKEN'
        ? [
            { script_id: 'script-1', script_name: 'Checkout Flow', reference_count: 1 },
            { script_id: 'script-2', script_name: 'Checkout Clone', reference_count: 1 },
          ]
        : [],
      limit: 50,
      offset: 0,
      has_more: false,
    }))
    apiMock.rebindScriptSecretReference.mockResolvedValue({
      script: {
        ...secretScript,
        actions: [{
          ...secretScript.actions[0],
          headers: {
            ...secretScript.actions[0].headers,
            Authorization: 'Bearer {{secret.LOGIN_TOKEN_CHECKOUT_FLOW}}',
          },
        }],
      },
      old_name: 'LOGIN_TOKEN',
      new_name: 'LOGIN_TOKEN_CHECKOUT_FLOW',
      changed_locations: ['/actions/0/headers/Authorization'],
      changed_count: 1,
    })
    apiMock.updateScript.mockRejectedValueOnce(new Error('save unavailable'))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={secretScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => {
      findButtonByText(container, 'Configure secrets')?.click()
    })
    await flushReact()

    const valueInput = document.body.querySelector<HTMLInputElement>('input[type="password"]')
    expect(valueInput).toBeTruthy()
    if (!valueInput) return
    await act(async () => {
      changeInputValue(valueInput, 'dedicated-secret-value')
    })
    await act(async () => {
      Array.from(document.body.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Create dedicated value')?.click()
    })
    await flushReact()

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton?.disabled).toBe(false)
    await act(async () => {
      saveButton?.click()
    })
    await flushReact()

    expect(container.textContent).toContain('save unavailable')
    expect(container.textContent).toContain('LOGIN_TOKEN_CHECKOUT_FLOW was already created')
    expect(container.textContent).toContain('unused entries')
    expect(container.textContent).not.toContain('dedicated-secret-value')
  })

  it('treats a Model Existing clone as immediately saveable with Save & configure sequencing', async () => {
    const clonedScript: ScriptDefinition = {
      ...initialScript,
      name: 'Copy of Checkout Flow',
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={clonedScript} initiallyDirty projectId="project-1" />
        </NavigationGuardProvider>,
      )
    })
    await flushReact()

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton?.disabled).toBe(false)
    expect((saveButton?.getAttribute('data-tooltip') || saveButton?.getAttribute('title'))).toBe('Save script')
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['LOGIN_TOKEN'])
    expect(container.querySelector('.script-secret-banner')?.textContent).toContain('1 project secret still needs configuration')

    const configureButton = findButtonByText(container, 'Save & configure secrets')
    await act(async () => {
      configureButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalled()
    expect(window.location.hash).toBe('')
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
  })

  it('keeps Save available but fails replay closed while required-secret status is unknown or unavailable', async () => {
    const clonedScript: ScriptDefinition = {
      ...initialScript,
      name: 'Copy of Checkout Flow',
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    let rejectStatus: ((cause: Error) => void) | undefined
    apiMock.getProjectSecretStatuses.mockReturnValueOnce(new Promise((_, reject) => {
      rejectStatus = reject
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={clonedScript} initiallyDirty projectId="project-1" />)
      await Promise.resolve()
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton?.disabled).toBe(false)
    let runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => (button.dataset.tooltip || button.title).includes('Checking project secret configuration'))
    expect(runButton?.disabled).toBe(true)
    expect(apiMock.replayDraftScript).not.toHaveBeenCalled()

    await act(async () => {
      rejectStatus?.(new Error('status unavailable'))
      await Promise.resolve()
      await Promise.resolve()
    })

    runButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => (button.dataset.tooltip || button.title).includes('Project secret status is temporarily unavailable'))
    expect(runButton?.disabled).toBe(true)
    expect(saveButton?.disabled).toBe(false)
    expect(apiMock.replayDraftScript).not.toHaveBeenCalled()
  })

  it('checks required secrets in the saved script project when no project is actively selected', async () => {
    const savedScript: ScriptDefinition = {
      ...initialScript,
      project_id: 'unassigned',
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'unassigned',
      capabilities: {
        provider: 'environment_read_only',
        writable: false,
        create_supported: false,
        replace_supported: false,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="saved-script" initialScript={savedScript} />)
    })
    await flushReact()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('unassigned', ['LOGIN_TOKEN'])
    expect(container.textContent).not.toContain('Project secret configuration is still being checked')
    expect(container.textContent).toContain('LOGIN_TOKEN')
  })

  it('downloads a clean saved script from the exact server artifact', async () => {
    const exact = '{"config":{"http":{"auth":{"password":"download-password"}}}}'
    apiMock.downloadScript.mockResolvedValueOnce(exact)

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })
    await flushReact()

    const downloadButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Download')
    expect(downloadButton).toBeTruthy()
    await act(async () => {
      downloadButton?.click()
      await Promise.resolve()
    })

    expect(apiMock.downloadScript).toHaveBeenCalledWith('script-1')
		expect(downloadTextFileMock).toHaveBeenCalledWith(exact, 'checkout-flow.json')
  })

  it('probes project secret status for an unsaved clone without showing configured references as missing', async () => {
    const clonedScript: ScriptDefinition = {
      ...initialScript,
      name: 'Copy of Checkout Flow',
      config: {
        ...initialScript.config,
        database: { dsn_secret: 'DATABASE_DSN' },
      },
      actions: [{
        ...initialScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [
        { name: 'DATABASE_DSN', configured: true },
        { name: 'LOGIN_TOKEN', configured: true },
      ],
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={clonedScript} initiallyDirty projectId="project-1" />)
    })
    await flushReact()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['DATABASE_DSN', 'LOGIN_TOKEN'])
    expect(container.querySelector('.script-secret-banner')).toBeNull()
    expect(container.textContent).not.toContain('Missing secret: DATABASE_DSN')
    expect(container.textContent).not.toContain('Missing secret: LOGIN_TOKEN')
  })

  it('opens the script history from the History button on the right side of the Author status row', async () => {
    const creator = { id: 'c', project_id: 'project-1', resource_type: 'script' as const, resource_id: 'script-1', resource_name: 'Checkout Flow', actor_type: 'user', actor_subject: 'user:alice', actor_display_name: 'Alice', action: 'create', status: 'success', created_at: '2026-10-01T00:00:00Z' }
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" activity={{ creator }} />)
    })
    await flushReact()
    expect(container.querySelector('section[aria-label="Object history"]')).toBeNull()
    expect(container.querySelector('button[aria-label="More actions for script editor"]')).toBeNull()
    expect(findButtonByText(container, 'Reset layout')).toBeUndefined()
    const history = container.querySelector<HTMLButtonElement>('.script-evidence-states button.script-editor-more')
    expect(history?.textContent?.trim()).toBe('History')
    expect(history?.disabled).toBe(false)
    await act(async () => { history!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')
    expect(dialog?.textContent).toContain('History · Checkout Flow')
    expect(dialog?.querySelector('section[aria-label="Object history"]')?.textContent).toContain('Created by Alice')
    await act(async () => { findButtonByText(dialog!, 'Close')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('disables the History button for a script that is not saved yet', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    expect(container.querySelector('button[aria-label="More actions for script editor"]')).toBeNull()
    expect(findButtonByText(container, 'Reset layout')).toBeUndefined()
    const history = container.querySelector<HTMLButtonElement>('.script-evidence-states button.script-editor-more')
    expect(history?.textContent?.trim()).toBe('History')
    expect(history?.disabled).toBe(true)
  })

  it('opens in Debug when asked to, as after Debug on an import', async () => {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} projectId="project-1" initialWorkspace="debug" />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()
    const chips = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="topbar-contribution"] .script-mode-switcher .mode-chip'))
    expect(chips.map(chip => chip.textContent?.trim())).toEqual(['Author', 'Debug'])
    expect(chips[1]?.classList.contains('active')).toBe(true)
  })

  it('publishes script identity and primary actions to the app topbar contribution', async () => {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} projectId="project-1" />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    const topbar = container.querySelector('[data-testid="topbar-contribution"]')
    // The script is named in place in the top bar; the outline keeps only the steps.
    const topbarNameInput = topbar?.querySelector<HTMLInputElement>('input[aria-label="Script name"]')
    const workspaceToggle = topbar?.querySelector('.page-view-toggle.script-page-toggle.script-mode-switcher')
    const workspaceButtons = Array.from(workspaceToggle?.querySelectorAll<HTMLButtonElement>('.mode-chip') || [])
    expect(topbarNameInput?.value).toBe('Checkout Flow')
    expect(container.querySelector('.side-panel-script-name')).toBeNull()
    expect(topbar?.textContent).toContain('Author')
    expect(topbar?.textContent).toContain('Debug')
    expect(workspaceToggle).not.toBeNull()
    expect(workspaceButtons.map(button => button.textContent?.trim())).toEqual(['Author', 'Debug'])
    expect(workspaceButtons[0]?.classList.contains('active')).toBe(true)
    expect(topbar?.textContent).not.toContain('Validate Draft')
    expect(topbar?.textContent).not.toContain('Validate Saved')
    expect(topbar?.textContent).not.toContain('Save Script')
    expect(topbar?.textContent).not.toContain('Close')
    expect(Array.from(topbar?.querySelectorAll('button') || []).map(button => button.textContent?.trim())).not.toContain('Settings')
    expect(Array.from(topbar?.querySelectorAll('button') || []).map(button => button.textContent?.trim())).not.toContain('Breakpoint')
    const debugActionLabels = () => Array.from(topbar?.querySelectorAll<HTMLButtonElement>('.topbar-debug-action') || []).map(button => button.textContent?.trim())
    const topbarWorkspaceButton = (label: string) => Array.from(topbar?.querySelectorAll<HTMLButtonElement>('.mode-chip') || [])
      .find(button => button.textContent?.trim() === label)
    expect(debugActionLabels()).toEqual([])
    await act(async () => {
      topbarWorkspaceButton('Debug')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    // The top bar keeps the workspace switcher and Save; the Debug dropdown,
    // Debug options, and Checks & readiness lead the debugger's session bar
    // above the left rail (Export session lives on the Summary tab).
    expect(debugActionLabels()).toEqual([])
    const sessionControlLabels = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-session-controls .topbar-debug-action .topbar-action-label')).map(label => label.textContent?.trim())
    expect(sessionControlLabels).toEqual(['Debug'])
    const sessionBarItems = Array.from(container.querySelector('.debug-session-bar')?.children || [])
      .map(item => {
        if (item.classList.contains('debug-session-controls')) return 'run controls'
        if (item.classList.contains('debug-options-summary-trigger')) {
          return (item.getAttribute('aria-label') || item.textContent || '').trim().replace(/ \(\d+\)$/, '')
        }
        return item.querySelector('.topbar-action-label')?.textContent?.trim() || item.textContent?.trim().replace(/ \(\d+\)$/, '')
      })
    expect(sessionBarItems.slice(0, 3)).toEqual(['run controls', 'Debug options', 'Checks & readiness'])
    expect(sessionBarItems).not.toContain('Break on failure: off')
    expect(sessionBarItems).not.toContain('Export session')
    await act(async () => {
      topbarWorkspaceButton('Author')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(debugActionLabels()).toEqual([])
    const metaLabels = Array.from(topbar?.querySelectorAll('.topbar-meta-chip') || []).map(chip => chip.textContent?.trim())
    expect(metaLabels).not.toContain('Create script')
    expect(metaLabels).not.toContain('Edit script')
    expect(metaLabels).not.toContain((initialScript.protocol || 'http').toUpperCase())
    expect(metaLabels).not.toContain('Draft')
    expect(metaLabels).not.toContain('JSON Draft')
    expect(container.querySelector('.script-editor-local-action-proxy')).toBeNull()

    const activeNameInput = topbar?.querySelector<HTMLInputElement>('input[aria-label="Script name"]')
    expect(activeNameInput?.value).toBe('Checkout Flow')
    expect(activeNameInput).toBeTruthy()
    if (!activeNameInput) return
    await act(async () => {
      changeInputValue(activeNameInput, 'Renamed Checkout Flow')
      await Promise.resolve()
    })
    expect(topbar?.querySelector<HTMLInputElement>('input[aria-label="Script name"]')?.value).toBe('Renamed Checkout Flow')

    // With a topbar, Save is its action; the outline drops its icon button.
    expect(container.querySelector('.actions-sidebar')).not.toBeNull()
    expect(container.querySelector('.actions-sidebar button[aria-label="Save script"]')).toBeNull()
    const saveButton = Array.from(topbar?.querySelectorAll<HTMLButtonElement>('button') || [])
      .find(button => button.textContent?.trim() === 'Save')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    expect(saveButton.disabled).toBe(false)

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Renamed Checkout Flow',
    }), 'project-1', undefined)
  })

  it('does not re-register its topbar contribution when the app shell consumes it', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const templateScript: ScriptDefinition = {
      ...initialScript,
      name: 'HTTP API Smoke',
    }

    try {
      await act(async () => {
        root.render(
          <TopbarContributionProvider>
            <AppShellScriptEditorHarness initialScript={templateScript} />
          </TopbarContributionProvider>,
        )
      })
      await flushReact()

      const maximumDepthWarnings = consoleError.mock.calls
        .map(arguments_ => arguments_.map(String).join(' '))
        .filter(message => message.includes('Maximum update depth exceeded'))
      expect(maximumDepthWarnings).toEqual([])
      expect(container.querySelector('[data-testid="app-shell-active-contribution"]')?.textContent).toBe('script-editor')
    } finally {
      consoleError.mockRestore()
    }
  })

  it('keeps source mapping in a fixed tab instead of duplicating imported metadata in the page header', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    let headerActions = container.querySelector('.editor-header .editor-actions')
    expect(headerActions?.textContent).not.toContain('Source Mapping')
    expect(container.querySelector('.editor-outline-nav')?.textContent).not.toContain('Source Mapping')

    const importedScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {
            runtime_files: ['default.cfg'],
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} />)
    })

    headerActions = container.querySelector('.editor-header .editor-actions')
    expect(headerActions?.textContent).not.toContain('Source Mapping')
    const sourceMappingTab = findCenterTab(container, 'Source Mapping')
    expect(sourceMappingTab).toBeDefined()
    expect(sourceMappingTab?.closest('.center-tab-item')?.querySelector('.center-tab-close')).toBeNull()

    await act(async () => {
      sourceMappingTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const metadataSection = container.querySelector('#imported-metadata-section')
    const actionDetail = container.querySelector('.action-detail')
    expect(metadataSection).not.toBeNull()
    // Metadata JSON is not a center tab: Source opens it on demand.
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const metadataJsonLink = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-json-scope-bar button'))
      .find(button => button.textContent === 'Imported metadata JSON')
    expect(metadataJsonLink).toBeDefined()
    metadataJsonLink?.focus()
    await act(async () => {
      metadataJsonLink?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()
    const metadataJsonEditor = container.querySelector('.metadata-json-dialog .metadata-json-viewer textarea') as HTMLTextAreaElement | null
    expect(metadataJsonEditor).not.toBeNull()
    expect(container.querySelector('.metadata-json-dialog')?.contains(document.activeElement)).toBe(true)
    expect(metadataJsonEditor?.value).toContain('checkout.usr')
    expect(metadataJsonEditor?.dataset.lineNumbers).toBe('true')
    expect(metadataJsonEditor?.dataset.foldGutter).toBe('true')
    expect(metadataJsonEditor?.dataset.highlightActiveLine).toBe('true')
    expect(metadataJsonEditor?.dataset.highlightActiveLineGutter).toBe('true')
    expect(metadataJsonEditor?.dataset.readOnly).toBe('true')
    expect(metadataJsonEditor?.dataset.editable).toBe('false')
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    await flushReact()
    expect(container.querySelector('.metadata-json-dialog')).toBeNull()
    expect(document.activeElement).toBe(metadataJsonLink)
    expect(actionDetail).toBeNull()
    expect(container.querySelector('.author-code-center')?.contains(metadataSection)).toBe(true)
    expect(container.querySelector('.actions-sidebar .editor-outline-nav')?.textContent).not.toContain('Outline')
    expect(metadataSection?.getAttribute('role')).toBeNull()
    expect(metadataSection?.classList.contains('editor-support-dialog')).toBe(false)
    expect(container.querySelector('.support-dialog-import')).toBeNull()
  })

  it('surfaces saved TruClient2 promotion review evidence in imported metadata', async () => {
    const importedWeb2Script: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      actions: [
        {
          name: 'Click Checkout',
          type: 'browser_click',
          target: '#checkout',
          selector: '#checkout',
          metadata: {
            source_selector_fallbacks: [
              { kind: 'css', value: '[data-testid="checkout"]', confidence: 92 },
              { kind: 'xpath', value: '//*[@id="checkout"]', confidence: 70 },
            ],
          },
        },
        {
          name: 'Evaluate Ready',
          type: 'browser_evaluate_js',
          target: 'window.checkoutReady === true',
          metadata: {
            review_required: true,
            review_gate: 'javascript',
          },
        },
      ],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'CheckoutWeb2.zip',
          preserved: {
            source_script_type: 'TruClient 2.0 - Web',
            trueclient2_promotion_review: {
              schema_version: 1,
              status: 'replay_evidence_attached',
              generated_at: '2026-05-14T20:00:03Z',
              source: 'enterprise_script_archive',
              source_script_name: 'CheckoutWeb2.zip',
              compatibility: {
                source_profile: 'truclient2_web',
                import_mode: 'review',
                promotion_status: 'review_required',
                promotion_allowed: false,
                runtime_parity_status: 'partial',
                replay_status: 'attached',
                javascript_review_gate: 'required',
                http_conversion_readiness: 'needs_approval',
                selector_confidence_pct: 92,
                frame_window_blockers: 1,
              },
              gates: {
                review_required_actions: 1,
                javascript_review_actions: 1,
                selector_fallback_candidates: 2,
                replay_required: false,
                replay_warnings: ['Review JavaScript before promotion.'],
                import_warnings: ['Frame context requires replay verification.'],
              },
              replay_evidence: {
                session_id: 'draft-browser-validation',
                status: 'completed',
                started_at: '2026-05-14T20:00:00Z',
                completed_at: '2026-05-14T20:00:02Z',
                events: 2,
                passed: 2,
                failed: 0,
                screenshots: 1,
                dom_html_captures: 1,
                console_entries: 3,
                network_entries: 4,
                source_steps: 2,
                source_transactions: 1,
              },
              next_actions: ['Review selector fallbacks and JavaScript approvals before production promotion.'],
            },
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedWeb2Script} />)
    })

    const importedLauncher = findCenterTab(container, 'Source Mapping')
    expect(importedLauncher).toBeDefined()
    await act(async () => {
      importedLauncher?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const metadataSection = container.querySelector('#imported-metadata-section')
    expect(metadataSection?.textContent).toContain('TruClient Promotion Review')
    expect(metadataSection?.textContent).toContain('Replay evidence attached')
    expect(metadataSection?.textContent).toContain('draft-browser-validation')
    expect(metadataSection?.textContent).toContain('2 passed / 0 failed')
    expect(metadataSection?.textContent).toContain('Selector Fallbacks')
    expect(metadataSection?.textContent).toContain('92% selector confidence')
    expect(metadataSection?.textContent).toContain('Frame context requires replay verification.')
    expect(metadataSection?.textContent).toContain('Review selector fallbacks and JavaScript approvals before production promotion.')

    const utilitySidebar = container.querySelector('.editor-utility-sidebar')
    expect(utilitySidebar?.textContent).toContain('TruClient Promotion')
    expect(utilitySidebar?.textContent).toContain('draft-browser-validation')
    expect(utilitySidebar?.textContent).toContain('2 passed / 0 failed')
    expect(utilitySidebar?.textContent).toContain('2 fallbacks')
    expect(utilitySidebar?.textContent).toContain('1 frame/window blocker')
  })

  it('expands an http_sequence action in the Author outline to reveal sub-request rows', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/aura',
        params: { requests: [
          { name: 'Sub_One', type: 'POST', method: 'POST', target: '/one' },
          { name: 'Sub_Two', type: 'GET', method: 'GET', target: '/two' },
        ] },
      }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} />) })

    // Collapsed by default — no nested rows until the container is expanded.
    expect(container.querySelectorAll('.action-item-nested')).toHaveLength(0)
    expect(container.querySelector('.action-expand-glyph')).not.toBeNull()
    expect(container.querySelector('.action-expand-toggle')).toBeNull()
    const actionNameToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('.action-name-toggle'))
      .find(button => button.textContent?.trim() === 'Checkout_Txn')
    expect(actionNameToggle).toBeDefined()
    expect(actionNameToggle?.getAttribute('aria-expanded')).toBe('false')
    await act(async () => { actionNameToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    const nested = container.querySelectorAll('.action-item-nested')
    expect(nested).toHaveLength(2)
    expect(nested[0].textContent).toContain('Sub_One')
    expect(nested[1].textContent).toContain('Sub_Two')
    expect(actionNameToggle?.getAttribute('aria-expanded')).toBe('true')
  })

  it('edits a nested request HTTP policy with script defaults and saves Inherit by removing only that property', async () => {
    const request = {
      name: 'Version_Leaf', type: 'POST', method: 'POST', target: '/leaf', http_version: '1.1',
      body_encoding: 'base64', body: 'YQ==', timeout_ms: 1200,
      header_list: [{ name: 'X-Trace', value: 'keep' }], vendor_extension: { keep: true },
      metadata: { 'har.request.http_version': 'HTTP/2', 'har.response.http_version': 'HTTP/1.1' },
    }
    const sibling = { name: 'Other_Leaf', type: 'GET', target: '/other', http_version: '2' }
    const sequenceScript = {
      ...initialScript, protocol: 'http/1.1',
      config: { ...initialScript.config, http: { ...initialScript.config.http, version: '2' } },
      actions: [{ name: 'Version_Group', type: 'http_sequence', target: '/group', params: { requests: [request, sibling], future_option: true }, metadata: { keep: 'parent' } }],
    } as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} projectId="project-1" />) })
    const expand = Array.from(container.querySelectorAll<HTMLButtonElement>('.action-name-toggle')).find(button => button.textContent?.trim() === 'Version_Group')!
    await act(async () => { expand.click() })
    const leaf = Array.from(container.querySelectorAll<HTMLElement>('.action-item-nested')).find(row => row.textContent?.includes('Version_Leaf'))!
    await act(async () => { leaf.click() })
    const region = container.querySelector('[aria-label="Request HTTP version policy"]')!
    const version = region.querySelector<HTMLSelectElement>('select')!
    expect(version.value).toBe('1.1')
    expect(version.options[0].textContent).toContain('HTTP/2 required')
    expect(region.textContent).toContain('Captured request HTTP versionHTTP/2')
    expect(region.textContent).toContain('Captured response HTTP versionHTTP/1.1')
    await act(async () => { version.value = 'auto'; version.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(JSON.parse(container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!.value).http_version).toBe('auto')
    await act(async () => { version.value = 'inherit'; version.dispatchEvent(new Event('change', { bubbles: true })) })
    const selected = JSON.parse(container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!.value)
    expect(selected).not.toHaveProperty('http_version')
    expect(selected.vendor_extension).toEqual({ keep: true })
    expect(region.textContent).toContain('Authored policy: Inherit script setting (HTTP/2 required')
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click(); await Promise.resolve() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    const payload = apiMock.createScript.mock.calls[0][0] as ScriptDefinition
    const savedRequests = payload.actions[0].params!.requests as typeof request[]
    expect(savedRequests[0]).toEqual(Object.fromEntries(Object.entries(request).filter(([key]) => key !== 'http_version')))
    expect(savedRequests[0]).not.toHaveProperty('http_version')
    expect(savedRequests[1]).toEqual(sibling)
    expect(payload.actions[0].params!.future_option).toBe(true)
    expect(payload.actions[0].metadata).toEqual({ keep: 'parent' })
    expect(payload.protocol).toBe('http/1.1')
    expect(payload.config.http!.version).toBe('2')
    expect(request.http_version).toBe('1.1')
  })

  it('shows selected parent action JSON by default with a full-script override', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/aura',
        params: { requests: [
          { name: 'Sub_One', type: 'POST', method: 'POST', target: '/one' },
          { name: 'Sub_Two', type: 'GET', method: 'GET', target: '/two' },
        ] },
      }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} />) })

    const parentRow = Array.from(container.querySelectorAll('.action-item'))
      .find(item => item.textContent?.includes('Checkout_Txn'))
    await act(async () => {
      parentRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const scopedEditor = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(container.querySelector('.script-json-scope-bar')?.textContent).toContain('Selected Action')
    expect(scopedEditor?.value).toContain('"name": "Checkout_Txn"')
    expect(scopedEditor?.value).toContain('"params"')
    expect(scopedEditor?.value).not.toContain('"script"')

    const fullScriptButton = findButtonByText(container, 'Full Script JSON')
    await act(async () => {
      fullScriptButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const fullEditor = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(fullEditor?.value).toContain('"script"')
    expect(fullEditor?.value).toContain('"Checkout Flow"')
  })

  it('selects sub-actions for scoped JSON and reusable block saving', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/aura',
        params: { requests: [
          { name: 'Sub_One', type: 'POST', method: 'POST', target: '/one' },
          { name: 'Sub_Two', type: 'GET', method: 'GET', target: '/two' },
        ] },
      }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} projectId="project-1" />) })

    const actionNameToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('.action-name-toggle'))
      .find(button => button.textContent?.trim() === 'Checkout_Txn')
    expect(actionNameToggle).toBeDefined()
    await act(async () => { actionNameToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    const nestedRows = Array.from(container.querySelectorAll('.action-item-nested'))
    const subTwoRow = nestedRows.find(row => row.textContent?.includes('Sub_Two')) as HTMLElement | undefined
    expect(subTwoRow).toBeDefined()
    await act(async () => {
      subTwoRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const scopedEditor = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(container.querySelector('.script-json-scope-bar')?.textContent).toContain('Selected Sub-action')
    expect(scopedEditor?.value).toContain('"name": "Sub_Two"')
    expect(scopedEditor?.value).toContain('"target": "/two"')
    expect(scopedEditor?.value).not.toContain('"Sub_One"')

    const subTwoCheckbox = subTwoRow?.querySelector('.action-block-select') as HTMLInputElement | null
    await act(async () => {
      subTwoCheckbox?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findButtonByText(container, 'Save 1 as block')).toBeDefined()
    expect(findButtonByText(container, 'Wrap 1 in transaction')).toBeUndefined()

    await act(async () => {
      findButtonByText(container, 'Save 1 as block')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const blockNameInput = container.querySelector('.save-block-field input') as HTMLInputElement | null
    expect(blockNameInput).toBeTruthy()
    if (!blockNameInput) return
    await act(async () => {
      changeInputValue(blockNameInput, 'Sub action block')
    })
    await act(async () => {
      findButtonByText(container, 'Save block')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createAuthoringComponent).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      name: 'Sub action block',
      actions: [expect.objectContaining({ name: 'Sub_Two', target: '/two' })],
    }))
  })

  it('wraps outline rows in a transaction from the row menu, and undo restores them', async () => {
    const platform = Object.getOwnPropertyDescriptor(navigator, 'platform')
    Object.defineProperty(navigator, 'platform', { configurable: true, value: 'Win32' })
    try {
      const flowScript: ScriptDefinition = { ...initialScript, actions: [
        { ...initialScript.actions[0], name: 'Home', target: '/home' },
        { ...initialScript.actions[0], name: 'Cart', target: '/cart' },
        { ...initialScript.actions[0], name: 'Pay', method: 'POST', target: '/pay' },
      ] }
      await act(async () => { root.render(<ScriptEditor initialScript={flowScript} />) })
      const tree = container.querySelector('nav[aria-label="Script outline"] [role="tree"]')!
      const items = () => Array.from(tree.querySelectorAll('[role="treeitem"]')).map(item => `${item.getAttribute('aria-level')}:${item.getAttribute('data-tooltip')}`)
      const row = (name: string) => tree.querySelector<HTMLElement>(`[role="treeitem"][data-tooltip="${name}"]`)!
      expect(tree.getAttribute('aria-multiselectable')).toBe('true')

      await act(async () => { row('Home').dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await act(async () => { row('Cart').dispatchEvent(new MouseEvent('click', { bubbles: true, ctrlKey: true })) })
      expect(container.querySelector('.script-outline-selection')?.textContent).toContain('2 selected')
      await act(async () => { row('Cart').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 40, clientY: 60 })) })

      const menu = document.querySelector('[role="menu"]')!
      const menuItem = (label: string) => Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find(item => item.textContent === label)
      expect(menuItem('Duplicate')?.getAttribute('aria-disabled')).toBe('true')
      expect(menuItem('Delete 2 rows')).toBeDefined()
      await act(async () => { menuItem('Wrap 2 rows in transaction…')!.click() })
      expect(document.querySelector('[role="menu"]')).toBeNull()

      const dialog = document.querySelector<HTMLFormElement>('form[role="dialog"]')!
      const name = dialog.querySelector<HTMLInputElement>('input[aria-label="Transaction name"]')!
      expect(name.value).toBe('Transaction 1')
      expect(dialog.textContent).toContain('Times the 2 selected rows')
      await act(async () => { changeInputValue(name, 'Checkout') })
      await act(async () => { findButtonByText(dialog, 'Wrap')!.click() })

      expect(document.querySelector('form[role="dialog"]')).toBeNull()
      expect(items()).toEqual(['1:Actions', '2:Checkout', '3:Home', '3:Cart', '2:Pay'])
      expect(container.textContent).toContain('Wrapped 2 rows in transaction Checkout.')

      await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Undo document change"]')!.click() })
      expect(items()).toEqual(['1:Actions', '2:Home', '2:Cart', '2:Pay'])
    } finally {
      if (platform) Object.defineProperty(navigator, 'platform', platform)
      else delete (navigator as unknown as Record<string, unknown>).platform
    }
  })

  it('renames and removes a transaction from its outline row menu', async () => {
    const marker = (fn: string) => ({ name: `${fn} Checkout`, type: 'source_transaction', params: { function: fn, args: fn.includes('end') ? ['Checkout', 'LR_AUTO'] : ['Checkout'] } }) as unknown as ScriptDefinition['actions'][number]
    const transactionScript: ScriptDefinition = { ...initialScript, actions: [
      marker('lr_start_transaction'),
      { ...initialScript.actions[0], name: 'Cart', target: '/cart' },
      marker('lr_end_transaction'),
      { ...initialScript.actions[0], name: 'Pay', method: 'POST', target: '/pay' },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={transactionScript} />) })
    const tree = container.querySelector('nav[aria-label="Script outline"] [role="tree"]')!
    const items = () => Array.from(tree.querySelectorAll('[role="treeitem"]')).map(item => `${item.getAttribute('aria-level')}:${item.getAttribute('data-tooltip')}`)
    const openMenu = async (name: string) => {
      const target = tree.querySelector<HTMLElement>(`[role="treeitem"][data-tooltip="${name}"]`)!
      await act(async () => { target.dispatchEvent(new KeyboardEvent('keydown', { key: 'F10', shiftKey: true, bubbles: true, cancelable: true })) })
      return (label: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]')).find(item => item.textContent === label)!
    }

    let choose = await openMenu('Checkout')
    await act(async () => { choose('Rename transaction…').click() })
    const dialog = document.querySelector<HTMLFormElement>('form[role="dialog"]')!
    expect(dialog.querySelector('h3')?.textContent).toBe('Rename transaction')
    await act(async () => { changeInputValue(dialog.querySelector<HTMLInputElement>('input')!, 'Basket') })
    await act(async () => { findButtonByText(dialog, 'Rename')!.click() })
    expect(items()).toEqual(['1:Actions', '2:Basket', '3:Cart', '2:Pay'])

    choose = await openMenu('Basket')
    await act(async () => { choose('Remove transaction').click() })
    expect(items()).toEqual(['1:Actions', '2:Cart', '2:Pay'])
    expect(container.textContent).toContain('Removed the transaction Basket; its steps stay.')
  })

  it('renders grouped HTTP sequence actions with parent summary details', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        name: 'S01_iPad_BuyFlow_AIA_T06_AddressSearchAndContinue',
        type: 'http_sequence',
        method: 'SEQUENCE',
        target: '/aura',
        metadata: {
          source_transaction: 'S01_iPad_BuyFlow_AIA_T06_AddressSearchAndContinue',
          source_request_count: 2,
        },
        params: {
          requests: [{
            name: 'Address_Search_Aura',
            type: 'POST',
            method: 'POST',
            target: '/aura',
            body: 'message={{param.p_username}}',
            headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
            metadata: {
              source_subtransaction: 'ACTION$execute_getSearchResults',
            },
            extractors: [{ name: 'csrf', source: 'body', type: 'jsonpath', expression: '$.csrf' }],
          }, {
            name: 'Checkout_Aura',
            type: 'POST',
            method: 'POST',
            target: '/aura',
            assertions: [{ type: 'status_code', expected: 200 }],
          }],
        },
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={sequenceScript} />)
    })

    const groupedAction = Array.from(container.querySelectorAll('.action-item'))
      .find(item => item.textContent?.includes('S01_iPad_BuyFlow_AIA_T06_AddressSearchAndContinue'))
    expect(groupedAction).toBeDefined()
    expect(groupedAction?.textContent).toContain('SEQ')
    await act(async () => {
      groupedAction?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    expect(container.querySelector('.script-code-inline-inspector .action-editor-panel')).toBeNull()
    expect(container.querySelector('.author-main-action')?.textContent).toContain('Sequence Summary')
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).not.toContain('Grouped Requests')
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).not.toContain('Address_Search_Aura')
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).not.toContain('Checkout_Aura')

    expect(Array.from(container.querySelectorAll('.script-json-sidebar-tab')).map(button => button.textContent?.trim())).toEqual([
      'Context',
      'Help',
      'Agent',
    ])
    expect(container.querySelector('.json-source-map')).toBeNull()
    expect(container.querySelector('.action-list')?.textContent).toContain('2 req')
    expect(container.querySelector('.action-list')?.textContent).toContain('1 ext')
  })

  it('exposes a Find affordance in the Script JSON toolbar', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
      await Promise.resolve()
    })

    const findButton = findButtonByTitle(container, 'Find in script (⌘F / Ctrl+F)')
    expect(findButton).toBeDefined()
    expect(findButton?.textContent?.trim()).toBe('Find')
  })

  it('layers the parameter data dialog above the sticky app chrome', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const editorCss = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string
    const dataGridCss = readFileSync(`${cwd}/src/components/ux/DataRowGrid.css`, 'utf8') as string
    const backdropRule = cssRule(editorCss, '.editor-dialog-backdrop')
    const dialogRule = cssRule(editorCss, '.parameter-data-dialog')
    const documentDialogRule = cssRule(editorCss, '.editor-dialog.parameter-data-document')
    const gridScrollRule = cssRule(dataGridCss, '.data-grid-scroll.data-grid-scroll-fill')
    const gridHeaderRule = cssRule(dataGridCss, '.data-grid-table thead th')
    const formFocusRule = cssRule(editorCss, '.script-editor :where(input, select, textarea):focus-visible')

    expect(backdropRule).toContain('z-index: var(--z-modal, 220);')
    expect(dialogRule).toContain('width: min(1440px, calc(100% - 48px));')
    expect(documentDialogRule).toContain('width: 100%;')
    expect(documentDialogRule).toContain('max-width: none;')
    expect(documentDialogRule).toContain('align-self: stretch;')
    expect(gridScrollRule).toContain('max-height: max(min(440px, 45vh), var(--room-to-pane-bottom, 0px));')
    expect(gridHeaderRule).toContain('position: sticky;')
    expect(gridHeaderRule).toContain('top: 0;')
    expect(formFocusRule).toContain('outline: 2px solid var(--focus-ring);')
    expect(formFocusRule).toContain('outline-offset: 2px;')
  })

  it('lets the author center workbench fill the desktop editor frame', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const editorCss = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string
    const mainContentRule = cssRule(editorCss, '.main-content:has(.editor-body.workspace-author)')
    const topbarRule = cssRule(editorCss, '.main-content:has(.editor-body.workspace-author) > .main-topbar')
    const editorBodyRule = cssRule(editorCss, '.editor-body.workspace-author')
    const actionsLayoutRule = cssRule(editorCss, '.editor-body.workspace-author .actions-layout')
    const authorCenterRule = cssRule(editorCss, '.editor-body.workspace-author .author-code-center')

    expect(editorCss).toContain('@media (min-width: 901px)')
    expect(mainContentRule).toContain('display: flex;')
    expect(mainContentRule).toContain('overflow-y: hidden;')
    expect(topbarRule).toContain('margin-bottom: 20px;')
    expect(editorBodyRule).toContain('flex: 1;')
    expect(editorBodyRule).toContain('min-height: 0;')
    expect(actionsLayoutRule).toContain('flex: 1;')
    expect(actionsLayoutRule).toContain('min-height: 0;')
    expect(actionsLayoutRule).toContain('margin: 0 -36px;')
    expect(authorCenterRule).toContain('max-height: none;')
  })

  it('lets the Source Mapping tab fill the center workbench frame', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const editorCss = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string
    const sourceMapReviewRule = cssRule(editorCss, '.imported-metadata-section .source-map-review')
    const sourceMapHeaderRule = cssRule(editorCss, '.imported-metadata-section .source-map-header')
    const sourceMapPanelsRule = cssRule(editorCss, '.imported-metadata-section .source-map-panels')

    expect(editorCss).toContain('.center-document.imported-metadata-section {\n  overflow: hidden;')
    expect(editorCss).toContain('  padding: 0;\n  border: 0;\n  border-radius: 0;')
    expect(sourceMapReviewRule).toContain('flex: 1 1 auto;')
    expect(sourceMapReviewRule).toContain('min-height: 0;')
    expect(sourceMapReviewRule).toContain('overflow: hidden;')
    expect(sourceMapReviewRule).toContain('border: 0;')
    expect(sourceMapHeaderRule).toContain('padding: 9px 10px;')
    expect(sourceMapHeaderRule).toContain('border-bottom: 1px solid var(--border);')
    expect(sourceMapPanelsRule).toContain('flex: 0 0 auto;')
    expect(sourceMapPanelsRule).toContain('height: max(200px, var(--source-map-panels-room, 320px));')
    expect(sourceMapPanelsRule).toContain('min-height: 200px;')
    expect(sourceMapPanelsRule).toContain('max-height: none;')
  })

  it('hints when the script name repeats another script in its folder', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} takenScriptNames={[` ${initialScript.name.toLowerCase()} `, 'Other']} />)
    })
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="My_Test_Script"]')!
    const hint = () => container.querySelector('#script-name-duplicate')
    expect(hint()?.textContent).toContain(`already named “${initialScript.name}”`)
    expect(nameInput.getAttribute('aria-describedby')).toBe('script-name-duplicate')
    await act(async () => changeInputValue(nameInput, 'Checkout Flow v2'))
    expect(hint()).toBeNull()
  })

  it('shows transactions as collapsible outline groups and reopens one when a step inside is selected', async () => {
    const marker = (fn: string) => ({ name: 'Checkout', type: 'source_transaction', params: { function: fn } }) as unknown as ScriptDefinition['actions'][number]
    const transactionScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Home', target: '/home' },
      marker('lr_start_transaction'),
      { ...initialScript.actions[0], name: 'Cart', target: '/cart' },
      { ...initialScript.actions[0], name: 'Pay', method: 'POST', target: '/pay' },
      marker('lr_end_transaction'),
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={transactionScript} />) })
    const tree = container.querySelector('nav[aria-label="Script outline"] [role="tree"]')!
    const items = () => Array.from(tree.querySelectorAll('[role="treeitem"]')).map(item => `${item.getAttribute('aria-level')}:${item.getAttribute('data-tooltip')}`)
    // The end marker is not a row; the start marker heads the group.
    expect(items()).toEqual(['1:Actions', '2:Home', '2:Checkout', '3:Cart', '3:Pay'])
    const group = tree.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Checkout"]')!
    expect(group.textContent).toContain('2 steps')
    expect(group.getAttribute('aria-expanded')).toBe('true')

    await act(async () => { group.querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    expect(group.getAttribute('aria-expanded')).toBe('false')
    expect(items()).toEqual(['1:Actions', '2:Home', '2:Checkout'])

    // A search shows its matches inside a collapsed transaction.
    const filter = container.querySelector<HTMLInputElement>('.actions-sidebar input[aria-label="Find action"]')!
    await act(async () => { changeInputValue(filter, 'Pay') })
    expect(items()).toEqual(['1:Actions', '2:Checkout', '3:Pay'])
    // A search that matches nothing leaves no empty tree behind.
    await act(async () => { changeInputValue(filter, 'nothing like this') })
    expect(container.querySelector('nav[aria-label="Script outline"] [role="tree"]')).toBeNull()
    expect(container.querySelector('nav[aria-label="Script outline"]')?.textContent).toContain('No matching steps')
    await act(async () => { changeInputValue(filter, '') })
    expect(items()).toEqual(['1:Actions', '2:Home', '2:Checkout'])

    // Selecting a step inside, from anywhere, opens its transaction and brings the step into view.
    const scrolled = vi.mocked(HTMLElement.prototype.scrollIntoView)
    scrolled.mockClear()
    const payRow = Array.from(container.querySelectorAll<HTMLElement>('.action-item')).find(row => row.textContent?.includes('Pay'))
    await act(async () => { payRow?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(items()).toEqual(['1:Actions', '2:Home', '2:Checkout', '3:Cart', '3:Pay'])
    expect(tree.querySelector('[aria-selected="true"]')?.getAttribute('data-tooltip')).toBe('Pay')
    expect(scrolled.mock.contexts).toContain(tree.querySelector('[role="treeitem"][data-tooltip="Pay"]'))

    // Closed again, it stays closed while the selected step is edited.
    await act(async () => { tree.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Checkout"] .script-outline-toggle')!.click() })
    const nameField = container.querySelector<HTMLInputElement>('input[data-author-field="name"]')!
    await act(async () => { changeInputValue(nameField, 'Pay now') })
    await flushReact()
    expect(items()).toEqual(['1:Actions', '2:Home', '2:Checkout'])
  })

  it('moves through the outline with arrow keys and selects with Enter', async () => {
    const marker = (fn: string) => ({ name: 'Checkout', type: 'source_transaction', params: { function: fn } }) as unknown as ScriptDefinition['actions'][number]
    const transactionScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Home', target: '/home' },
      marker('lr_start_transaction'),
      { ...initialScript.actions[0], name: 'Pay', method: 'POST', target: '/pay' },
      marker('lr_end_transaction'),
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={transactionScript} />) })
    const tree = container.querySelector<HTMLElement>('[role="tree"]')!
    const row = (name: string) => tree.querySelector<HTMLElement>(`[role="treeitem"][data-tooltip="${name}"]`)!
    const press = async (key: string) => {
      await act(async () => { (document.activeElement as HTMLElement).dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true })) })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    }
    // One row is in the tab order.
    expect(tree.querySelectorAll('[role="treeitem"][tabindex="0"]')).toHaveLength(1)
    await act(async () => { row('Home').focus() })
    await press('ArrowDown')
    expect(document.activeElement).toBe(row('Checkout'))
    await press('ArrowLeft')
    expect(row('Checkout').getAttribute('aria-expanded')).toBe('false')
    await press('ArrowRight')
    expect(row('Checkout').getAttribute('aria-expanded')).toBe('true')
    await press('ArrowRight')
    expect(document.activeElement).toBe(row('Pay'))
    await press('ArrowLeft')
    expect(document.activeElement).toBe(row('Checkout'))
    await press('End')
    expect(document.activeElement).toBe(row('Pay'))
    await press('Home')
    expect(document.activeElement?.getAttribute('data-tooltip')).toBe('Actions')
    // Selecting moves focus to the inspector on the next frame, so Enter comes last.
    await act(async () => { row('Pay').focus() })
    await press('Enter')
    expect(row('Pay').getAttribute('aria-selected')).toBe('true')
  })

  it('folds a sub-transaction into the request it measures, and renames or removes it from the inspector', async () => {
    const marker = (role: 'start' | 'end', name: string, sub = false) => ({
      name: `${role === 'start' ? 'Start' : 'End'}_${name}_transaction`,
      type: 'source_transaction',
      params: { function: `lr_${role}_${sub ? 'sub_' : ''}transaction`, args: [name, role === 'end' ? 'LR_AUTO' : 'T02_Login'] },
    }) as unknown as ScriptDefinition['actions'][number]
    const auraScript: ScriptDefinition = { ...initialScript, actions: [
      marker('start', 'T02_Login'),
      marker('start', 'T02_Login||HostConfigController/ACTION$getConfigData', true),
      { ...initialScript.actions[0], name: 'T02_Login_aura_2', method: 'POST', target: '/aura' },
      marker('end', 'T02_Login||HostConfigController/ACTION$getConfigData', true),
      marker('end', 'T02_Login'),
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={auraScript} />) })
    const tree = container.querySelector<HTMLElement>('[role="tree"]')!
    const labels = () => Array.from(tree.querySelectorAll('[role="treeitem"] .script-outline-name')).map(name => name.textContent)
    expect(labels()).toEqual(['Actions', 'T02_Login', 'HostConfigController.getConfigData'])
    const folded = tree.querySelector<HTMLElement>('.script-outline-row.measured')!
    expect(folded.getAttribute('data-tooltip')).toBe('HostConfigController/ACTION$getConfigData — T02_Login_aura_2')
    expect(folded.textContent).toContain('POST')
    // The name read out is the whole one, whatever fits on screen.
    expect(folded.getAttribute('aria-label')).toBe('HostConfigController.getConfigData POST')

    // The action list finds a step by the name the outline shows, as the outline does.
    const filter = container.querySelector<HTMLInputElement>('.actions-sidebar input[aria-label="Find action"]')!
    await act(async () => { changeInputValue(filter, 'HostConfigController.get') })
    expect(Array.from(container.querySelectorAll('.action-item')).map(row => row.textContent?.includes('T02_Login_aura_2'))).toEqual([true])
    const matchedRow = container.querySelector<HTMLElement>('.action-item')!
    expect(matchedRow.querySelector('.action-name-text')?.textContent).toBe('HostConfigController.getConfigData · T02_Login_aura_2')
    expect(matchedRow.querySelector('.action-cell-txn .action-txn-pill')?.textContent).toBe('⏱ HostConfigController/ACTION$getConfigData')
    expect(matchedRow.querySelector('.action-cell-txn .action-txn-pill')?.getAttribute('title')).toBe('Sub-transaction: T02_Login||HostConfigController/ACTION$getConfigData')
    expect(labels()).toEqual(['Actions', 'T02_Login', 'HostConfigController.getConfigData'])
    await act(async () => { changeInputValue(filter, '') })

    // Overview & bulk offers a Hide markers toggle that filters out source_transaction rows when pressed.
    const hideMarkersBtn = container.querySelector<HTMLButtonElement>('[data-testid="action-list-hide-markers"]')!
    expect(hideMarkersBtn).not.toBeNull()
    expect(hideMarkersBtn.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelectorAll('.action-item')).toHaveLength(5)
    await act(async () => { hideMarkersBtn.click() })
    expect(hideMarkersBtn.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelectorAll('.action-item')).toHaveLength(1)
    expect(container.querySelector('.action-list-filter-count')?.textContent).toBe('1/5')
    await act(async () => { hideMarkersBtn.click() })
    expect(hideMarkersBtn.getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelectorAll('.action-item')).toHaveLength(5)

    await act(async () => { folded.click() })
    await flushReact()
    const card = () => container.querySelector<HTMLElement>('.outline-measure-card')
    expect(card()?.textContent).toContain('Measured as a sub-transaction')
    const nameInput = card()!.querySelector<HTMLInputElement>('input')!
    expect(nameInput.value).toBe('HostConfigController/ACTION$getConfigData')
    await act(async () => { changeInputValue(nameInput, 'Load config') })
    await act(async () => { Array.from(card()!.querySelectorAll('button')).find(button => button.textContent === 'Rename')!.click() })
    expect(labels()).toEqual(['Actions', 'T02_Login', 'Load config'])
    expect(container.textContent).toContain('Renamed the sub-transaction to Load config')

    // Shown, the markers carry the new name.
    const markers = container.querySelector<HTMLInputElement>('.script-outline-markers input')!
    await act(async () => { markers.click() })
    expect(labels()).toEqual(['Actions', 'T02_Login', 'Load config', 'aura_2', 'End Load config', 'End T02_Login'])
    await act(async () => { markers.click() })

    await act(async () => { Array.from(card()!.querySelectorAll('button')).find(button => button.textContent === 'Remove sub-transaction')!.click() })
    await flushReact()
    expect(labels()).toEqual(['Actions', 'T02_Login', 'aura_2'])
    expect(tree.querySelector('.script-outline-row.measured')).toBeNull()
    expect(card()).toBeNull()
    await act(async () => { markers.click() })
    expect(labels()).toEqual(['Actions', 'T02_Login', 'aura_2', 'End T02_Login'])

    // If Hide markers is active and markers are removed from the script, the toggle and filter count reset cleanly.
    await act(async () => { container.querySelector<HTMLButtonElement>('[data-testid="action-list-hide-markers"]')!.click() })
    expect(container.querySelector('.action-list-filter-count')?.textContent).toBe('1/3')
    await act(async () => { container.querySelectorAll<HTMLButtonElement>('.action-item-actions button[title="Delete"]')[0]?.click() })
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} />) })
    expect(container.querySelector('[data-testid="action-list-hide-markers"]')).toBeNull()
    expect(container.querySelector('.action-list-filter-count')).toBeNull()
  })

  it('keeps keyboard focus on a transaction it closes, though the list stops rendering only the rows in view', async () => {
    const steps = Array.from({ length: 125 }, (_, index) => ({ ...initialScript.actions[0], name: `Step ${index + 1}`, target: `/s${index}` }))
    const marker = (fn: string) => ({ name: 'Browse', type: 'source_transaction', params: { function: fn } }) as unknown as ScriptDefinition['actions'][number]
    // The list needs a height to render the rows in view.
    const height = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')!
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get(this: HTMLElement) { return this.classList.contains('script-outline-treeview') ? 600 : height.get!.call(this) } })
    try {
      await act(async () => { root.render(<ScriptEditor initialScript={{ ...initialScript, actions: [marker('lr_start_transaction'), ...steps, marker('lr_end_transaction')] }} />) })
      const tree = container.querySelector<HTMLElement>('[role="tree"]')!
      expect(tree.querySelector('.script-outline-virtual')).not.toBeNull()
      const group = () => tree.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Browse"]')!
      await act(async () => { group().focus() })
      await act(async () => { group().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true })) })
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
      expect(tree.querySelector('.script-outline-virtual')).toBeNull()
      expect(group().getAttribute('aria-expanded')).toBe('false')
      expect(document.activeElement).toBe(group())
    } finally {
      Object.defineProperty(HTMLElement.prototype, 'offsetHeight', height)
    }
  })

  it('blocks saving, validation and download for invalid catalog drafts and keeps them across action selection', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [LIVE_TABLE_SPEC] })
    try {
      const tableScript = { ...initialScript, actions: [{ name: 'Increment count', type: 'live_table', target: '', params: { alias: 'work', operation: 'increment', position: 1, columns: ['count'], delta: '1' } }, { ...initialScript.actions[0], name: 'Other step' }] } as ScriptDefinition
      await act(async () => root.render(<ScriptEditor initialScript={tableScript} projectId="project-1" />))
      await flushReact()
      const delta = () => Array.from(container.querySelectorAll('.catalog-action-form label')).find(label => label.querySelector('span')?.textContent?.startsWith('Add') && label.querySelector('input[type="text"]'))!.querySelector<HTMLInputElement>('input')!
      await act(async () => changeInputValue(delta(), '1.5'))
      const save = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
      expect(save.disabled).toBe(true)
      expect(save.getAttribute('data-tooltip')).toBe('Fix action fields before saving')
      await act(async () => { save.click(); findButtonByTitle(container, 'Recheck script readiness')!.click(); findButtonByText(container, 'Download')!.click() })
      expect(apiMock.createScript).not.toHaveBeenCalled()
      expect(apiMock.validateDraftScript).not.toHaveBeenCalled()
      expect(downloadTextFileMock).not.toHaveBeenCalled()
      await act(async () => findCenterTab(container, 'DSL')!.click())
      expect(container.querySelector('.script-json-scope-bar')?.textContent).toContain('Selected Action')
      await act(async () => findButtonByText(container.querySelector('.script-code-pane')!, 'Download')!.click())
      expect(downloadTextFileMock).not.toHaveBeenCalled()
      await act(async () => findCenterTab(container, 'Action editor')!.click())
      const select = (name: string) => container.querySelector<HTMLElement>(`[role="treeitem"][data-tooltip="${name}"]`)!.click()
      await act(async () => select('Other step'))
      expect(container.textContent).toContain('Fix action fields before saving')
      expect(save.disabled).toBe(true)
      await act(async () => select('Increment count'))
      expect(delta().value).toBe('1.5')
      await act(async () => changeInputValue(delta(), '9007199254740993'))
      expect(save.disabled).toBe(false)
      await act(async () => { save.click(); await Promise.resolve() })
      expect(apiMock.createScript.mock.calls[0][0].actions[0].params.delta).toBe('9007199254740993')
    } finally { setCachedDslActionCatalog(null) }
  })

  it('blocks malformed catalog JSON and saves corrected JSON even before blur', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [{ type: 'catalog_test', protocols: ['http'], summary: 'An action with JSON options.', fields: [{ name: 'params.options', kind: 'object' }] }] })
    try {
      const draft = { ...initialScript, actions: [{ name: 'Options', type: 'catalog_test', target: '', params: { options: { old: 'value' } } }] }
      await act(async () => root.render(<ScriptEditor initialScript={draft} projectId="project-1" />))
      await flushReact()
      const input = () => container.querySelector<HTMLTextAreaElement>('.catalog-action-form textarea')!
      const save = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
      await act(async () => changeTextareaValue(input(), '{"next":'))
      expect(input().getAttribute('aria-invalid')).toBe('true')
      expect(save.disabled).toBe(true)
      await act(async () => changeTextareaValue(input(), '{"next":"saved"}'))
      expect(save.disabled).toBe(false)
      await act(async () => findButtonByText(container, 'Download')!.click())
      expect(JSON.parse(downloadTextFileMock.mock.calls[0][0]).script.actions[0].params.options).toEqual({ next: 'saved' })
      await act(async () => changeTextareaValue(input(), '{"next":"selected"}'))
      await act(async () => container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Options"]')!.click())
      await act(async () => findCenterTab(container, 'DSL')!.click())
      expect(container.querySelector('.script-json-scope-bar')?.textContent).toContain('Selected Action')
      await act(async () => findButtonByText(container.querySelector('.script-code-pane')!, 'Download')!.click())
      expect(JSON.parse(downloadTextFileMock.mock.calls[1][0]).params.options).toEqual({ next: 'selected' })
      await act(async () => findCenterTab(container, 'Action editor')!.click())
      await act(async () => changeTextareaValue(input(), '{"next":"keyboard"}'))
      // Programmatic Save has no blur, just like a keyboard shortcut.
      await act(async () => { save.click(); await Promise.resolve() })
      expect(apiMock.createScript.mock.calls[0][0].actions[0].params.options).toEqual({ next: 'keyboard' })
    } finally { setCachedDslActionCatalog(null) }
  })

  it('preserves invalid catalog text when the parent echoes an equivalent baseline object', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [LIVE_TABLE_SPEC] })
    try {
      const draft = { ...initialScript, actions: [{ name: 'Increment', type: 'live_table', target: '', params: { alias: 'work', operation: 'increment', position: 1, columns: ['count'], delta: '1' } }] }
      const render = (initial: ScriptDefinition) => <ScriptEditor scriptId="saved" initialScript={initial} projectId="project-1" />
      await act(async () => root.render(render(draft)))
      await flushReact()
      const delta = () => Array.from(container.querySelectorAll('.catalog-action-form label')).find(label => label.querySelector('span')?.textContent?.startsWith('Add') && label.querySelector('input[type="text"]'))!.querySelector<HTMLInputElement>('input')!
      await act(async () => changeInputValue(delta(), '1.5'))
      await act(async () => root.render(render(structuredClone(draft))))
      expect(delta().value).toBe('1.5')
      expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
      expect(container.textContent).toContain('Fix action fields before saving')
      expect(apiMock.updateScript).not.toHaveBeenCalled()
    } finally { setCachedDslActionCatalog(null) }
  })

  it('gates catalog text while valid DSL changes are pending and allows editing after Apply', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [LIVE_TABLE_SPEC] })
    try {
      const draft = { ...initialScript, actions: [{ name: 'Increment', type: 'live_table', target: '', params: { alias: 'work', operation: 'increment', position: 1, columns: ['count'], delta: '1' } }] }
      await act(async () => root.render(<ScriptEditor initialScript={draft} projectId="project-1" />))
      await flushReact()
      await act(async () => findCenterTab(container, 'DSL')!.click())
      await act(async () => findButtonByText(container, 'Edit JSON')!.click())
      const source = container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!
      await act(async () => changeTextareaValue(source, JSON.stringify({ script: { ...draft, name: 'Edited in DSL' } })))
      await act(async () => findCenterTab(container, 'Action editor')!.click())
      const delta = () => Array.from(container.querySelectorAll('.catalog-action-form label')).find(label => label.querySelector('span')?.textContent?.startsWith('Add') && label.querySelector('input[type="text"]'))!.querySelector<HTMLInputElement>('input')!
      expect(delta().disabled).toBe(true)
      expect(container.textContent).toContain('Apply or reset the DSL changes before editing these fields.')
      await act(async () => changeInputValue(delta(), '1.5'))
      expect(delta().value).toBe('1')
      await act(async () => findCenterTab(container, 'DSL')!.click())
      await act(async () => findButtonByText(container, 'Apply changes')!.click())
      await act(async () => findCenterTab(container, 'Action editor')!.click())
      expect(delta().disabled).toBe(false)
      await act(async () => changeInputValue(delta(), '2'))
      await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click(); await Promise.resolve() })
      expect(apiMock.createScript.mock.calls[0][0].name).toBe('Edited in DSL')
      expect(apiMock.createScript.mock.calls[0][0].actions[0].params.delta).toBe('2')
    } finally { setCachedDslActionCatalog(null) }
  })

  it('disables catalog text drafts while a create is in flight and the saved script opens', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [LIVE_TABLE_SPEC] })
    let finish!: (saved: StoredScript) => void
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const onSave = vi.fn()
    try {
      const draft = { ...initialScript, actions: [{ name: 'Increment', type: 'live_table', target: '', params: { alias: 'work', operation: 'increment', position: 1, columns: ['count'], delta: '1' } }] }
      await act(async () => root.render(<ScriptEditor initialScript={draft} projectId="project-1" onSave={onSave} />))
      await flushReact()
      await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click(); await Promise.resolve() })
      const delta = Array.from(container.querySelectorAll('.catalog-action-form label')).find(label => label.querySelector('span')?.textContent?.startsWith('Add') && label.querySelector('input[type="text"]'))!.querySelector<HTMLInputElement>('input')!
      expect(delta.disabled).toBe(true)
      await act(async () => changeInputValue(delta, '1.5'))
      expect(delta.value).toBe('1')
      await act(async () => finish({ id: 'created', name: draft.name, version: draft.version, protocol: draft.protocol, created_at: '2026-10-17T00:00:00Z', script: draft }))
      expect(onSave).toHaveBeenCalled()
      expect(delta.disabled).toBe(true)
      expect(container.textContent).not.toContain('Fix action fields before saving')
    } finally { setCachedDslActionCatalog(null) }
  })

  it('edits a live-table action from the catalog, never with HTTP fields, and its JSON keeps the keys in order', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [LIVE_TABLE_SPEC] })
    try {
      const tableScript = { ...initialScript, actions: [{ name: 'Read work', type: 'live_table', target: '', params: { alias: 'work', operation: 'read', position: 1, result_prefix: 'row' } }] } as unknown as ScriptDefinition
      await act(async () => { root.render(<ScriptEditor initialScript={tableScript} />) })
      await flushReact()
      const form = container.querySelector<HTMLElement>('.catalog-action-form')!
      expect(form).not.toBeNull()
      const labels = Array.from(container.querySelectorAll('.action-editor-panel label > span')).map(span => span.textContent)
      expect(labels).not.toContain('Target (URL or path)')
      expect(labels).not.toContain('HTTP method')
      expect(Array.from(container.querySelectorAll('[role="tab"]')).map(tab => tab.textContent)).toContain('Settings')
      // A live-table step has no response: its checks tab says so instead of offering HTTP checks.
      await act(async () => { Array.from(container.querySelectorAll<HTMLElement>('[role="tab"]')).find(tab => tab.textContent?.startsWith('Correlation & checks'))!.click() })
      const checks = Array.from(container.querySelectorAll<HTMLElement>('[role="tabpanel"]')).find(panel => !panel.hidden && panel.textContent?.includes('no response'))
      expect(checks?.textContent).toContain('results are the variables under its “Save results as” name')
      await act(async () => { Array.from(container.querySelectorAll<HTMLElement>('[role="tab"]')).find(tab => tab.textContent === 'Settings')!.click() })
      const position = Array.from(form.querySelectorAll('label')).find(label => label.querySelector('span')?.textContent?.startsWith('Position') && label.querySelector('input[type="number"]'))!.querySelector<HTMLInputElement>('input')!
      await act(async () => { changeInputValue(position, '3') })
      await act(async () => { findButtonByText(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await act(async () => { findButtonByText(container, 'Full Script JSON')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const source = JSON.parse(container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!.value)
      const params = (source.script || source).actions[0].params
      expect(Object.keys(params)).toEqual(['alias', 'operation', 'position', 'result_prefix'])
      expect(params.position).toBe(3)
    } finally {
      setCachedDslActionCatalog(null)
    }
  })

  it('inserts a linked table template with the step the user’s own go before selected, and gives a saved block’s table steps free result names', async () => {
    setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [{ type: 'GET', protocols: ['http'], summary: 'GET', fields: [] }, { type: 'control_if', protocols: ['*'], summary: 'If', fields: [] }, LIVE_TABLE_SPEC] })
    apiMock.listAuthoringComponents.mockResolvedValue({ count: 1, components: [{ id: 'block-1', kind: 'request_group', name: 'Take one job', protocols: ['http'], summary: 'Saved', actions: [
      { name: 'Take a job', type: 'live_table', target: '', params: { alias: 'jobs', operation: 'pop', result_prefix: 'leased' } },
      { name: 'Run the job', type: 'GET', target: '/jobs/{{var.leased.values.id}}' },
    ] }] })
    try {
      await act(async () => { root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />) })
      await flushReact()
      await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ Add Action')!.click() })
      const type = document.querySelector<HTMLSelectElement>('[role="dialog"] select[aria-label="Action type"]')!
      await act(async () => { type.value = 'template:lease_ack'; type.dispatchEvent(new Event('change', { bubbles: true })) })
      const alias = document.querySelector<HTMLInputElement>('[role="dialog"] input[name="alias"]')!
      await act(async () => { changeInputValue(alias, 'jobs') })
      await act(async () => { Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Insert 3 steps')!.click() })
      expect(container.textContent).toContain('Your own steps go before “Acknowledge the leased row”, which is selected: + Add Action puts them there.')
      expect(container.querySelector('[role="treeitem"][aria-selected="true"]')?.getAttribute('data-tooltip')).toBe('Acknowledge the leased row')
      // The next insert goes just before the acknowledgment, inside the block that guards it.
      const addAction = async () => { await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ Add Action')!.click() }) }
      const placement = () => document.querySelector<HTMLSelectElement>('[role="dialog"] select[aria-label="Placement"]')!
      await addAction()
      expect(placement().value).toBe('before')
      // Cancelling and opening the dialog again keeps it.
      const cancel = async () => { await act(async () => { Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Cancel')!.click() }) }
      await cancel()
      await addAction()
      expect(placement().value).toBe('before')
      // The spot is that step as inserted: once the script is reshaped (a step added before Login), it is retired, so a
      // step that later lands where the acknowledgment was never takes the user's steps before it by mistake.
      await cancel()
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Login"]')!.click() })
      await addAction()
      await act(async () => { placement().value = 'before'; placement().dispatchEvent(new Event('change', { bubbles: true })) })
      await act(async () => { changeInputValue(Array.from(document.querySelectorAll<HTMLLabelElement>('[role="dialog"] label')).find(label => label.textContent?.startsWith('Action name'))!.querySelector('input')!, 'Warm up') })
      await act(async () => { changeInputValue(document.querySelector<HTMLInputElement>('[role="dialog"] input[name="target"]')!, '/warm') })
      await act(async () => { Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent === 'Insert action')!.click() })
      const guard = container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="When a row was leased"]')!
      await act(async () => { guard.click() })
      await act(async () => { guard.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })) })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Acknowledge the leased row"]')!.click() })
      await addAction()
      expect(placement().value).toBe('after')
      await act(async () => { placement().value = 'before'; placement().dispatchEvent(new Event('change', { bubbles: true })) })
      // Saved blocks are managed (and deleted, with a confirmation) in Shared assets, opened over the editor from where they are inserted.
      expect(document.querySelector<HTMLButtonElement>('.reusable-blocks-group-label button')?.textContent).toBe('Manage saved blocks')
      expect(document.querySelector('[aria-label^="Delete reusable block"]')).toBeNull()
      // A saved block whose result name is taken now gets a free one, and its own reference follows.
      await act(async () => { Array.from(document.querySelectorAll<HTMLButtonElement>('.reusable-blocks-panel .user-block-insert')).find(button => button.textContent?.includes('Take one job'))!.click() })
      await act(async () => { findButtonByText(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await act(async () => { findButtonByText(container, 'Full Script JSON')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      const source = JSON.parse(container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!.value)
      const actions = (source.script || source).actions as Array<{ name: string; target?: string; params?: Record<string, unknown>; control?: { steps?: Array<{ name: string; target?: string; params?: Record<string, unknown> }> } }>
      const steps = [...actions, ...actions.flatMap(action => action.control?.steps || [])]
      expect(steps.find(step => step.name === 'Lease a row from jobs')?.params).toMatchObject({ operation: 'lease', result_prefix: 'leased', on_empty: 'error' })
      expect(steps.find(step => step.name === 'Acknowledge the leased row')?.params).toMatchObject({ operation: 'ack', lease_ref: 'leased' })
      expect(steps.find(step => step.name === 'Take_a_job')?.params).toMatchObject({ result_prefix: 'leased_2' })
      expect(steps.find(step => step.name === 'Run_the_job')?.target).toBe('/jobs/{{var.leased_2.values.id}}')
    } finally {
      setCachedDslActionCatalog(null)
      apiMock.listAuthoringComponents.mockReset()
    }
  })

  it('builds a request from a parameter, a data column and an earlier extractor without typed braces, and flags a misspelling', async () => {
    const referenceScript = {
      ...initialScript,
      parameters: [{ name: 'user', type: 'list', values: ['alice'] }],
      data_sources: [{ name: 'cards', type: 'csv', columns: ['number'] }],
      actions: [
        { ...initialScript.actions[0], name: 'Search', target: '/search', extractors: [{ name: 'order_id', type: 'jsonpath', source: 'body', expression: '$.id' }] },
        { ...initialScript.actions[0], name: 'Pay', target: '/pay/', headers: {} },
      ],
    } as unknown as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={referenceScript} />) })
    await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Pay"]')!.click() })
    await flushReact()
    const target = () => container.querySelector<HTMLInputElement>('.action-editor-panel input[data-author-field="target"]')!
    const insert = async (query: string) => {
      await act(async () => { target().focus(); target().setSelectionRange(target().value.length, target().value.length); target().dispatchEvent(new KeyboardEvent('keyup', { key: 'End', bubbles: true })) })
      await act(async () => { container.querySelector<HTMLButtonElement>('.action-editor-panel button[aria-label^="Insert a reference into Target"]')!.click() })
      const search = container.querySelector<HTMLInputElement>('input[aria-label="Find a reference"]')!
      await act(async () => { changeInputValue(search, query) })
      await act(async () => { search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })) })
      await flushReact()
    }
    await insert('param.user')
    await insert('data.cards')
    await insert('order_id')
    expect(target().value).toBe('/pay/{{param.user}}{{data.cards.number}}{{var.order_id}}')
    expect(container.querySelector('.action-editor-panel .reference-warning')).toBeNull()

    // A misspelling is flagged before any replay, with the name meant.
    await act(async () => { changeInputValue(target(), '/pay/{{var.ordr_id}}') })
    const warning = container.querySelector<HTMLElement>('.action-editor-panel .reference-warning')!
    expect(warning.textContent).toContain('{{var.ordr_id}} is not set by an earlier step')
    await act(async () => { Array.from(warning.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Use {{var.order_id}}')!.click() })
    await flushReact()
    expect(target().value).toBe('/pay/{{var.order_id}}')

    // The earlier step says what it produces and who reads it.
    await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Search"]')!.click() })
    await flushReact()
    const produces = container.querySelector<HTMLElement>('.action-context-outputs')!
    expect(produces.textContent).toContain('{{var.order_id}}')
    expect(produces.textContent).toContain('Used by Pay')
  })

  it('makes any field a parameter through the occurrence review', async () => {
    const literalScript = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Pay', target: '/pay/12345' }, { ...initialScript.actions[0], name: 'Refund', target: '/pay/12345' }] } as unknown as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={literalScript} />) })
    await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Pay"]')!.click() })
    await flushReact()
    const target = container.querySelector<HTMLInputElement>('.action-editor-panel input[data-author-field="target"]')!
    await act(async () => { target.focus(); target.setSelectionRange(5, 10); target.dispatchEvent(new KeyboardEvent('keyup', { key: 'Shift', bubbles: true })) })
    await act(async () => { container.querySelector<HTMLButtonElement>('.action-editor-panel button[aria-label^="Insert a reference into Target"]')!.click() })
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Make the selected text a parameter')!.click() })
    await flushReact()
    const review = document.body.querySelector<HTMLElement>('[aria-label="Review matching occurrences"]')!
    expect(review).not.toBeNull()
    expect(review.textContent).toContain('12345')
  })

  it('labels the Runtime settings tab as the Author editor, not a debug session', async () => {
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} />) })
    await act(async () => { findCenterTab(container, 'Runtime settings')!.click() })
    await flushReact()
    const editor = container.querySelector('[data-runtime-editor-mode]')
    expect(editor?.getAttribute('data-runtime-editor-mode')).toBe('author')
    expect(container.querySelector('[data-testid="runtime-editor-mode-badge"]')?.textContent).toBe('Script runtime settings')
  })

  it('keeps the open tab when a step is picked in the outline', async () => {
    const twoSteps = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Search', target: '/search' }, { ...initialScript.actions[0], name: 'Pay', target: '/pay' }] } as unknown as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={twoSteps} />) })
    const pick = async (name: string) => {
      await act(async () => { container.querySelector<HTMLElement>(`[role="treeitem"][data-tooltip="${name}"]`)!.click() })
      await flushReact()
    }

    await act(async () => { findCenterTab(container, 'DSL')!.click() })
    await pick('Pay')
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[role="treeitem"][aria-selected="true"]')?.getAttribute('data-tooltip')).toBe('Pay')

    await act(async () => { findCenterTab(container, 'Runtime settings')!.click() })
    await pick('Search')
    expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[role="treeitem"][aria-selected="true"]')?.getAttribute('data-tooltip')).toBe('Search')

    // The step is the one the Action editor shows on return.
    await act(async () => { findCenterTab(container, 'Action editor')!.click() })
    await flushReact()
    expect(container.querySelector<HTMLInputElement>('.action-editor-panel input[data-author-field="target"]')?.value).toBe('/search')
  })

  it('expands and collapses every transaction at once', async () => {
    const transaction = (name: string) => [
      { name, type: 'source_transaction', params: { function: 'lr_start_transaction' } },
      { ...initialScript.actions[0], name: `${name} step`, target: '/x' },
      { name, type: 'source_transaction', params: { function: 'lr_end_transaction' } },
    ] as unknown as ScriptDefinition['actions']
    await act(async () => { root.render(<ScriptEditor initialScript={{ ...initialScript, actions: [...transaction('Browse'), ...transaction('Buy')] }} />) })
    const expanded = () => Array.from(container.querySelectorAll('[role="treeitem"][aria-level="2"]')).map(item => item.getAttribute('aria-expanded'))
    const tool = (name: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('.script-outline-tools button')).find(button => button.textContent === name)!
    expect(expanded()).toEqual(['true', 'true'])
    await act(async () => { tool('Collapse all').click() })
    expect(expanded()).toEqual(['false', 'false'])
    await act(async () => { tool('Expand all').click() })
    expect(expanded()).toEqual(['true', 'true'])
  })

  it('opens on the first problem rather than an empty selection', async () => {
    const problemScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Home', target: '/home' },
      { ...initialScript.actions[0], name: 'Socket option', target: '/legacy', metadata: { execution_blocker: 'legacy_tls_replacement' } },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={problemScript} />) })
    expect(container.textContent).not.toContain('Select an action to start editing')
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('script.actions[1]')
    expect(document.activeElement).toBe(document.body)
  })

  it('keeps a fixed tab active when the script\'s tab set changes', async () => {
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} />) })
    await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    // A browser script adds its own fixed tabs, which rebuilds the set on offer.
    await act(async () => { root.render(<ScriptEditor initialScript={{ ...initialScript, protocol: 'browser' }} />) })
    await flushReact()
    expect(findCenterTab(container, 'HTTP Conversion')).toBeDefined()
    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
  })

  it('keeps the script documents in fixed center tabs and only the steps in the outline', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(container.querySelector('.editor-support-toolbar')).toBeNull()
    // Without an app top bar the outline keeps the name field.
    const namePanel = container.querySelector('.side-panel-script-name')
    expect(namePanel?.textContent).toContain('Script name')
    expect(container.querySelectorAll('input[placeholder="My_Test_Script"]')).toHaveLength(1)
    const outline = container.querySelector('.actions-sidebar')
    for (const destination of ['Script configuration', 'Runtime settings', 'Parameter Data', 'Parameters & data']) {
      expect(outline?.textContent).not.toContain(destination)
    }

    // The script's documents are always there and cannot be closed.
    const tabLabels = Array.from(container.querySelectorAll('.center-tab-button')).map(button => button.textContent?.trim())
    expect(tabLabels.slice(0, 4)).toEqual(['Action editor', 'DSL', 'Runtime settings', 'Data and parameters'])
    for (const label of ['Action editor', 'DSL', 'Runtime settings', 'Data and parameters']) {
      const tab = findCenterTab(container, label)
      expect(tab?.closest('.center-tab-item')?.querySelector('.center-tab-close')).toBeNull()
      expect(tab?.getAttribute('aria-keyshortcuts')).toBeNull()
    }

    const runtimeDialog = container.querySelector('[aria-label="Runtime settings"]')
    expect(runtimeDialog?.className).toContain('center-document-runtime')
    expect(findCenterTab(container, 'Configuration')).toBeUndefined()
    expect(container.querySelector('[aria-label="Script Debugger"]')).toBeNull()

    const runtimeTab = findCenterTab(container, 'Runtime settings')!
    await act(async () => {
      runtimeTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(runtimeTab.getAttribute('aria-selected')).toBe('true')
    expect(runtimeDialog?.textContent).toContain('Script configuration')

    // The tablist exposes only tabs, and Delete does not close a fixed one.
    const strip = container.querySelector('.center-tab-strip')!
    expect(Array.from(strip.children).every(child => child.getAttribute('role') === 'presentation')).toBe(true)
    await act(async () => {
      runtimeTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true }))
    })
    expect(findCenterTab(container, 'Runtime settings')).toBeDefined()
  })

  it('collapses the action list and shows a parameter\'s uses in script JSON', async () => {
    const parameterizedScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        ...initialScript.actions[0],
        body: '{"username":"{{param.session_id}}","session":"{{param.session_id}}"}',
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={parameterizedScript} />)
    })

    const actionSection = Array.from(container.querySelectorAll('.outline-section'))
      .find(section => section.textContent?.includes('Action List'))
    expect(actionSection).toBeDefined()
    expect(container.querySelector('.action-list')?.textContent).toContain('Login')

    const actionToggle = actionSection?.querySelector('.outline-section-toggle')
    await act(async () => {
      actionToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(actionToggle?.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('.action-list')).toBeNull()

    // The Parameters tab lists the parameters; its Usage tab shows a table with Action name, Reference, and Line, and clicking an item jumps to the exact DSL element and highlights the parameter.
    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const workspace = container.querySelector('[aria-label="Data and parameters"]')
    const parameterItem = Array.from(workspace?.querySelectorAll<HTMLButtonElement>('nav[aria-label="Parameter selection"] button') || [])
      .find(button => button.textContent?.includes('session_id'))
    await act(async () => {
      parameterItem?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const findUses = Array.from(workspace?.querySelectorAll<HTMLButtonElement>('button') || [])
      .find(button => button.textContent === 'Show uses in DSL')
    expect(findUses).toBeUndefined()

    const usageTab = Array.from(workspace?.querySelectorAll<HTMLButtonElement>('[role="tab"]') || [])
      .find(tab => tab.textContent === 'Usage')
    expect(usageTab).toBeDefined()
    await act(async () => {
      usageTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const usagePanel = workspace?.querySelector('[role="tabpanel"][aria-label="Parameter usage"]')
    expect(usagePanel).not.toBeNull()
    expect(usagePanel?.textContent).not.toContain('Renaming updates these executable references together.')
    const usageTable = usagePanel?.querySelector('table.parameter-usage-table')
    expect(usageTable).not.toBeNull()
    expect(usageTable?.textContent).toContain('Action')
    expect(usageTable?.textContent).toContain('Reference')
    expect(usageTable?.textContent).toContain('Line')
    expect(usageTable?.textContent).toContain('Login')
    expect(usageTable?.textContent).toContain('actions[0].body')

    codeMirrorDispatchMock.mockClear()
    const usageRowBtn = usageTable?.querySelector<HTMLButtonElement>('tbody tr button')
    expect(usageRowBtn).not.toBeNull()
    await act(async () => {
      usageRowBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-code-title')?.textContent).toContain('Parameter: session_id (2 occurrences)')
    expect(container.querySelector('.script-code-title')?.textContent).toContain('actions[0].body')
    expect(codeMirrorDispatchMock).toHaveBeenCalled()
    // Selecting a parameter usage also updates the Parameter companion page showing its details + references.
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Parameter')
    const paramDetails = container.querySelector('.selected-parameter-details')
    expect(paramDetails).not.toBeNull()
    expect(paramDetails?.querySelector('h3')?.textContent).toContain('session_id')
    expect(paramDetails?.querySelector('input')).toBeNull()
    const refButtons = container.querySelectorAll('.selected-parameter-ref')
    expect(refButtons.length).toBeGreaterThan(0)

    codeMirrorDispatchMock.mockClear()
    const firstRef = refButtons[0] as HTMLButtonElement
    await act(async () => {
      firstRef.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(codeMirrorDispatchMock).toHaveBeenCalled()
  })

  it('shows authoring issue badges on init and teardown rows', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Warmup', type: 'GET', method: 'GET', target: '' }],
      actions: [{ ...initialScript.actions[0], name: 'Business_Login' }],
      teardown: [{ name: 'Cleanup', type: 'GET', method: 'GET', target: '' }],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    const rows = Array.from(container.querySelectorAll<HTMLElement>('.action-item'))
    const initRow = rows.find(row => row.textContent?.includes('Init 1') && row.textContent?.includes('Warmup'))
    const teardownRow = rows.find(row => row.textContent?.includes('Teardown 1') && row.textContent?.includes('Cleanup'))

    expect(initRow?.querySelector('.action-signal-pill.error')?.textContent).toBe('1')
    expect(teardownRow?.querySelector('.action-signal-pill.error')?.textContent).toBe('1')
  })

  it('focuses init and teardown rows from Debug Problems', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Warmup', type: 'GET', method: 'GET', target: '' }],
      actions: [{ ...initialScript.actions[0], name: 'Business_Login' }],
      teardown: [{ name: 'Cleanup', type: 'GET', method: 'GET', target: '' }],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    const problemsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]'))
      .find(button => button.textContent?.startsWith('Problems'))
    await act(async () => {
      problemsTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const problemRows = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-problem-row.action-problem'))
    expect(problemRows.some(row => row.textContent?.includes('Init 1') && row.textContent?.includes('Warmup'))).toBe(true)
    const teardownProblem = problemRows.find(row => row.textContent?.includes('Teardown 1') && row.textContent?.includes('Cleanup'))
    expect(teardownProblem).toBeDefined()

    await act(async () => {
      teardownProblem?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findWorkspaceTab(container, 'Author')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.action-item.lifecycle-action.active')?.textContent).toContain('Cleanup')
    expect(container.querySelector('.script-json-scope-bar')?.textContent).toContain('Selected Action')
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"name": "Cleanup"')
  })

  it('edits init and teardown actions from the structured details inspector', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Warmup', type: 'GET', method: 'GET', target: '/warmup' }],
      actions: [{ ...initialScript.actions[0], name: 'Business_Login' }],
      teardown: [{ name: 'Cleanup', type: 'GET', method: 'GET', target: '/logout' }],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    const warmupRow = Array.from(container.querySelectorAll<HTMLElement>('.action-item'))
      .find(row => row.textContent?.includes('Init 1') && row.textContent?.includes('Warmup'))
    await act(async () => {
      warmupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    const warmupName = Array.from(container.querySelectorAll<HTMLInputElement>('.action-editor-panel input'))
      .find(input => input.value === 'Warmup')
    const warmupTarget = Array.from(container.querySelectorAll<HTMLInputElement>('.action-editor-panel input'))
      .find(input => input.value === '/warmup')
    expect(warmupName).toBeDefined()
    expect(warmupTarget).toBeDefined()

    await act(async () => {
      changeInputValue(warmupName!, 'Warmup_Edited')
      changeInputValue(warmupTarget!, '/healthz')
    })
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"name": "Warmup_Edited"')
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"target": "/healthz"')

    const cleanupRow = Array.from(container.querySelectorAll<HTMLElement>('.action-item'))
      .find(row => row.textContent?.includes('Teardown 1') && row.textContent?.includes('Cleanup'))
    await act(async () => {
      cleanupRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const cleanupTarget = Array.from(container.querySelectorAll<HTMLInputElement>('.action-editor-panel input'))
      .find(input => input.value === '/logout')
    expect(cleanupTarget).toBeDefined()
    await act(async () => {
      changeInputValue(cleanupTarget!, '/signed-out')
    })
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"target": "/signed-out"')
  })

  it('keeps the same action selected after deleting an earlier action', async () => {
    const multiActionScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        { ...initialScript.actions[0], name: 'Open Cart', target: '/cart' },
        { ...initialScript.actions[0], name: 'Apply Coupon', target: '/coupon' },
        { ...initialScript.actions[0], name: 'Submit Order', target: '/submit' },
        { ...initialScript.actions[0], name: 'Complete Checkout', target: '/done' },
      ],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={multiActionScript} />)
    })

    const actionRows = () => Array.from(container.querySelectorAll<HTMLElement>('.action-item'))
    const completeCheckout = () => actionRows().find(row => row.textContent?.includes('Complete Checkout'))
    await act(async () => {
      completeCheckout()?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.action-item.active')?.textContent).toContain('Complete Checkout')

    const openCart = actionRows().find(row => row.textContent?.includes('Open Cart'))
    await act(async () => {
      openCart?.querySelector<HTMLButtonElement>('[aria-label="Delete action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(actionRows().some(row => row.textContent?.includes('Open Cart'))).toBe(false)
    expect(container.querySelector('.action-item.active')?.textContent).toContain('Complete Checkout')
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('.author-main-action .action-editor-panel input'))
      .some(input => input.value === 'Complete Checkout')).toBe(true)
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"name": "Complete Checkout"')
  })

  it('moves, duplicates, and deletes lifecycle actions from the author list', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [
        { name: 'Warmup_A', type: 'GET', method: 'GET', target: '/a' },
        { name: 'Warmup_B', type: 'GET', method: 'GET', target: '/b' },
      ],
      actions: [{ ...initialScript.actions[0], name: 'Business_Login' }],
      teardown: [
        { name: 'Cleanup_A', type: 'GET', method: 'GET', target: '/logout-a' },
        { name: 'Cleanup_B', type: 'GET', method: 'GET', target: '/logout-b' },
      ],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    const lifecycleRows = () => Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action'))
    const initA = () => lifecycleRows().find(row => row.textContent?.includes('Init 1') && row.textContent?.includes('Warmup_A')) as HTMLElement | undefined
    const initCopy = () => lifecycleRows().find(row => row.textContent?.includes('Warmup_A (copy)')) as HTMLElement | undefined
    const cleanupA = () => lifecycleRows().find(row => row.textContent?.includes('Cleanup_A')) as HTMLElement | undefined

    await act(async () => {
      initA()?.querySelector<HTMLButtonElement>('[aria-label="Duplicate init action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(initCopy()).toBeDefined()

    await act(async () => {
      initCopy()?.querySelector<HTMLButtonElement>('[aria-label="Move init action up"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(lifecycleRows().find(row => row.textContent?.includes('Init 1'))?.textContent).toContain('Warmup_A (copy)')

    await act(async () => {
      cleanupA()?.querySelector<HTMLButtonElement>('[aria-label="Delete teardown action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(lifecycleRows().some(row => row.textContent?.includes('Cleanup_A'))).toBe(false)
    expect(lifecycleRows().some(row => row.textContent?.includes('Cleanup_B'))).toBe(true)
  })

  it('preserves literal credentials without a warning toast when duplicating a lifecycle step', async () => {
    const importedAuthScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Sign in', type: 'POST', method: 'POST', target: '/login', body: 'un=alice&pw=literal-pw', header_list: [{ name: 'Authorization', value: 'Bearer literal-token' }] } as unknown as ScriptDefinition['actions'][number]],
    } as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={importedAuthScript} />) })
    const signIn = () => Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action')).find(row => row.textContent?.includes('Sign in') && !row.textContent?.includes('(copy)'))
    await act(async () => {
      signIn()?.querySelector<HTMLButtonElement>('[aria-label="Duplicate init action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-toast.warning')).toBeNull()
    expect(Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action')).some(row => row.textContent?.includes('Sign in (copy)'))).toBe(true)
  })

  it('remaps lifecycle breakpoints when lifecycle actions move and delete', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Warmup', type: 'GET', method: 'GET', target: '/warmup' }],
      actions: [{ ...initialScript.actions[0], name: 'Business_Login' }],
      teardown: [
        { name: 'Cleanup_A', type: 'GET', method: 'GET', target: '/logout-a' },
        { name: 'Cleanup_B', type: 'GET', method: 'GET', target: '/logout-b' },
      ],
    } as ScriptDefinition

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    const lifecycleRows = () => Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action'))
    const cleanupB = () => lifecycleRows().find(row => row.textContent?.includes('Cleanup_B')) as HTMLElement | undefined

    await act(async () => {
      cleanupB()?.querySelector<HTMLButtonElement>('[aria-label="Set breakpoint on Teardown 2"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(cleanupB()?.querySelector('.action-breakpoint-button')?.className).toContain('active')

    await act(async () => {
      cleanupB()?.querySelector<HTMLButtonElement>('[aria-label="Move teardown action up"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const movedCleanup = lifecycleRows().find(row => row.textContent?.includes('Teardown 1') && row.textContent?.includes('Cleanup_B'))
    expect(movedCleanup?.querySelector('.action-breakpoint-button')?.className).toContain('active')

    await act(async () => {
      movedCleanup?.querySelector<HTMLButtonElement>('[aria-label="Delete teardown action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(lifecycleRows().some(row => row.querySelector('.action-breakpoint-button.active'))).toBe(false)
  })

  it('opens an http_sequence in the debug outline to its requests, with a breakpoint on every request', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [{
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/aura',
        params: { requests: [
          { name: 'Sub_One', type: 'POST', method: 'POST', target: '/one' },
          { name: 'Sub_Two', type: 'GET', method: 'GET', target: '/two' },
        ] },
      }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} />) })
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })

    // Closed by default: the sequence is one row until opened.
    expect(debugOutlineRow(container, 'Sub_One')).toBeUndefined()
    await act(async () => { debugOutlineRow(container, 'Checkout_Txn')!.querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    expect(debugOutlineRows(container).map(row => row.getAttribute('data-tooltip'))).toEqual(['Actions', 'Checkout_Txn', 'All requests', 'Sub_One', 'Sub_Two'])

    // A request's own breakpoint: the sequence shows breakpoints inside it.
    await act(async () => { debugOutlineGutter(container, 'Sub_One')!.click() })
    expect(debugOutlineGutter(container, 'Sub_One')?.className).toContain('active')
    expect(debugOutlineGutter(container, 'Checkout_Txn')?.className).toContain('partial')
    expect(debugOutlineGutter(container, 'All requests')?.className).toContain('partial')

    // All requests sets the rest, then clears them all; the sequence's own breakpoint is separate.
    await act(async () => { debugOutlineGutter(container, 'All requests')!.click() })
    expect(debugOutlineGutter(container, 'Sub_Two')?.className).toContain('active')
    expect(debugOutlineGutter(container, 'All requests')?.getAttribute('aria-label')).toBe('Remove the breakpoints on all 2 requests')
    await act(async () => { debugOutlineGutter(container, 'All requests')!.click() })
    expect(debugOutlineGutter(container, 'Sub_One')?.className).toContain('none')
    expect(debugOutlineGutter(container, 'Sub_Two')?.className).toContain('none')
    expect(debugOutlineGutter(container, 'Checkout_Txn')?.className).toContain('none')

    // Double-clicking a row toggles its breakpoint; double-clicking its chevron only opens and closes it.
    const doubleClick = (element: Element) => act(async () => { element.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })) })
    await doubleClick(debugOutlineRow(container, 'Checkout_Txn')!.querySelector('.script-outline-toggle')!)
    expect(debugOutlineGutter(container, 'Checkout_Txn')?.className).toContain('none')
    await doubleClick(debugOutlineRow(container, 'Checkout_Txn')!.querySelector('.script-outline-name')!)
    expect(debugOutlineGutter(container, 'Checkout_Txn')?.className).toContain('active')
  })

  it('flags a collapsed transaction for a breakpoint on a request inside it', async () => {
    const marker = (role: 'start' | 'end') => ({
      name: `${role === 'start' ? 'Start' : 'End'}_Checkout_transaction`, type: 'source_transaction',
      params: { function: `lr_${role}_transaction`, args: ['Checkout', role === 'end' ? 'LR_AUTO' : 'Checkout'] },
    }) as unknown as ScriptDefinition['actions'][number]
    const script: ScriptDefinition = { ...initialScript, actions: [
      marker('start'),
      { name: 'Pay', type: 'http_sequence', method: 'SEQUENCE', target: '/pay', params: { requests: [{ name: 'Authorize', type: 'POST', method: 'POST', target: '/authorize' }] } },
      { ...initialScript.actions[0], name: 'Receipt' },
      marker('end'),
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={script} />) })
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    await act(async () => { debugOutlineRow(container, 'Pay')!.querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    await act(async () => { debugOutlineGutter(container, 'Authorize')!.click() })
    await act(async () => { debugOutlineRow(container, 'Checkout')!.querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    expect(debugOutlineRow(container, 'Checkout')?.getAttribute('aria-expanded')).toBe('false')
    expect(debugOutlineRow(container, 'Checkout')?.querySelector('.script-outline-flag.breakpoint')).not.toBeNull()
  })

  it('renders control_loop body steps as breakable rows in the debug outline, toggled by F9', async () => {
    const loopScript = {
      ...initialScript,
      actions: [{
        name: 'Retry_Block', type: 'control_loop',
        control: { count: 2, steps: [{ name: 'Poll', type: 'GET', method: 'GET', target: '/poll' }] },
      }],
    } as unknown as ScriptDefinition
    await act(async () => { root.render(<ScriptEditor initialScript={loopScript} />) })
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })

    expect(debugOutlineRow(container, 'Retry_Block')?.getAttribute('aria-expanded')).toBe('false')
    await act(async () => { debugOutlineRow(container, 'Retry_Block')!.querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    const poll = debugOutlineRow(container, 'Poll')!
    expect(poll.getAttribute('aria-level')).toBe('3')
    // No "All requests" row: that is for sequences.
    expect(debugOutlineRow(container, 'All requests')).toBeUndefined()

    await act(async () => { poll.focus(); poll.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', bubbles: true })) })
    expect(debugOutlineGutter(container, 'Poll')?.className).toContain('active')
    expect(debugOutlineGutter(container, 'Retry_Block')?.className).toContain('partial')
    expect(debugOutlineRow(container, 'Poll')?.getAttribute('aria-label')).toContain('Breakpoint')
  })

  it('folds sub-transactions in the debug outline as Author does, with breakpoints on the step', async () => {
    const marker = (role: 'start' | 'end', name: string, sub = false) => ({
      name: `${role === 'start' ? 'Start' : 'End'}_${name}_transaction`,
      type: 'source_transaction',
      params: { function: `lr_${role}_${sub ? 'sub_' : ''}transaction`, args: [name, role === 'end' ? 'LR_AUTO' : 'T02_Login'] },
    }) as unknown as ScriptDefinition['actions'][number]
    const auraScript: ScriptDefinition = { ...initialScript, actions: [
      marker('start', 'T02_Login'),
      marker('start', 'T02_Login||HostConfigController/ACTION$getConfigData', true),
      { ...initialScript.actions[0], name: 'T02_Login_aura_2', method: 'POST', target: '/aura' },
      marker('end', 'T02_Login||HostConfigController/ACTION$getConfigData', true),
      marker('end', 'T02_Login'),
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={auraScript} />) })
    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    // The transaction heads its step; the four markers are not rows.
    const rows = debugOutlineRows(container)
    expect(rows.map(row => row.querySelector('.script-outline-name')?.textContent)).toEqual(['Actions', 'T02_Login', 'HostConfigController.getConfigData'])
    const step = rows[2]
    expect(step.getAttribute('data-tooltip')).toBe('HostConfigController/ACTION$getConfigData — T02_Login_aura_2')
    // A transaction takes no breakpoint of its own; its step's is the step's.
    expect(rows[1].querySelector('button.script-outline-gutter')).toBeNull()
    const gutter = step.querySelector<HTMLButtonElement>('button.script-outline-gutter')!
    expect(gutter.getAttribute('aria-label')).toBe('Add breakpoint on T02_Login_aura_2')
    await act(async () => { gutter.click() })
    await flushReact()
    expect(debugOutlineRows(container)[2].querySelector('button.script-outline-gutter')?.className).toContain('active')
    // Collapsed, the transaction still shows that a step inside it breaks.
    await act(async () => { debugOutlineRows(container)[1].querySelector<HTMLElement>('.script-outline-toggle')!.click() })
    expect(debugOutlineRows(container)[1].querySelector('.script-outline-flag.breakpoint')).not.toBeNull()
  })

  it('shows the Author outline in the debug rail, with the parameters to inspect below it', async () => {
    const parameterizedScript: ScriptDefinition = {
      ...initialScript,
      actions: [{ ...initialScript.actions[0], body: '{"username":"{{param.session_id}}","session":"{{param.session_id}}"}' }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={parameterizedScript} />) })
    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debugRail = container.querySelector('.debugger-rail')!
    expect(debugRail.querySelector('input[aria-label="Find action"]')).not.toBeNull()
    expect(debugRail.querySelector('nav[aria-label="Script outline"] [role="tree"]')).not.toBeNull()
    expect(Array.from(debugRail.querySelectorAll('.script-outline-tools button')).map(button => button.textContent)).toEqual(['Expand all', 'Collapse all'])
    expect(debugRail.querySelector('.debug-outline-breakpoints')?.textContent).toContain('0 breakpoints')
    // Rename stays in Author.
    expect(debugRail.querySelector('.side-panel-script-name')).toBeNull()

    // A parameter opens its uses and its captured values.
    const parameters = debugRail.querySelector('details.debug-outline-parameters')!
    expect(parameters.querySelector('summary')?.textContent).toBe('Parameters 1')
    const sessionId = Array.from(parameters.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('session_id'))!
    expect(sessionId.textContent).toContain('2 refs · 1 action')
    await act(async () => { sessionId.click() })
    expect(sessionId.getAttribute('aria-pressed')).toBe('true')
    const edit = Array.from(parameters.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Edit in Author')!
    expect(edit.getAttribute('aria-label')).toBe('Edit parameter session_id in Author')
    expect(container.querySelector('.script-code-title')?.textContent).toContain('Parameter: session_id (2 occurrences)')

    // Finding narrows the steps as in Author.
    await act(async () => { changeInputValue(debugRail.querySelector<HTMLInputElement>('input[aria-label="Find action"]')!, 'no such step') })
    expect(debugRail.querySelector('.script-outline-empty')?.textContent).toBe('No matching steps')
  })

  it('finds a request inside a closed sequence from the debug outline', async () => {
    const sequenceScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        { ...initialScript.actions[0], name: 'Browse' },
        { name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/aura', params: { requests: [
          { name: 'Sub_One', type: 'POST', method: 'POST', target: '/one' },
          { name: 'Sub_Two', type: 'GET', method: 'GET', target: '/two' },
        ] } },
      ],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={sequenceScript} />) })
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.debugger-rail input[aria-label="Find action"]')!, 'sub_two') })
    expect(debugOutlineRows(container).map(row => row.getAttribute('data-tooltip'))).toEqual(['Actions', 'Checkout_Txn', 'All requests', 'Sub_One', 'Sub_Two'])
    // The request found takes a breakpoint like any other.
    await act(async () => { debugOutlineGutter(container, 'Sub_Two')!.click() })
    expect(debugOutlineGutter(container, 'Sub_Two')?.className).toContain('active')
  })

  it('keeps Action List first while preserving the DSL pane in Author and Debug workbench modes', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(findWorkspaceTab(container, '{ } JSON')).toBeUndefined()
    expect(findWorkspaceTab(container, 'JSON')).toBeUndefined()
    expect(findCenterTab(container, 'Action editor')?.getAttribute('aria-selected')).toBe('true')
    expect(findCenterTab(container, 'DSL')).not.toBeUndefined()
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('button[aria-label="Close Source"]')).toBeNull()
    expect(container.querySelector('[aria-label="DSL"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="DSL"]')?.textContent).toContain('Synced')
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"Checkout Flow"')

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) return

    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="DSL"]')).not.toBeNull()
    expect(findCenterTab(container, 'DSL')).not.toBeUndefined()
    expect(findCenterTab(container, 'Browser Replay')).toBeUndefined()
    expect((container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null)?.value).toContain('"Checkout Flow"')
  })

  it('reports a recording-status request failure instead of treating it as an absent baseline', async () => {
    apiMock.getScriptRecordingStatus.mockRejectedValueOnce(new Error('status unavailable'))
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: false,
      events: [{
        phase: 'action',
        action_index: 0,
        action_name: 'Login',
        action_type: 'POST',
        target: '/login',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        duration_ms: 1000,
        success: false,
      }],
    }))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()

    const runButton = findDebuggerRunButton(container)
    expect(runButton).toBeDefined()
    await act(async () => {
      runButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()

    await returnToDebugger(container)
    expect(container.textContent).toContain('Could not check whether this script has a stored baseline')
    expect(container.textContent).not.toContain('No stored baseline for this script')
  })

  it('keeps the combined import review tab out of the Debug workbench', async () => {
    const importedScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {
            source_review: {
              source_files: [
                {
                  path: 'Action.c',
                  language: 'c',
                  content: 'Action()\\n{\\n\\tweb_url("Login", "URL=https://example.com/login", LAST);\\n}',
                },
              ],
              mappings: [
                {
                  id: 'login-action',
                  source_file: 'Action.c',
                  start_line: 3,
                  end_line: 3,
                  function: 'web_url',
                  target_path: 'actions[0]',
                  target_name: 'Login',
                  target_kind: 'action',
                  status: 'converted',
                },
              ],
            },
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} />)
    })

    const importedTab = findCenterTab(container, 'Source Mapping')
    expect(importedTab).toBeDefined()
    // Metadata JSON is an on-demand outline dialog, not a center tab.
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    expect(findCenterTab(container, 'Conversion Mapping')).toBeUndefined()

    await act(async () => {
      importedTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(findCenterTab(container, 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('#imported-metadata-section')).not.toBeNull()

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) return

    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debugCenter = container.querySelector('.debugger-code-center')
    expect(debugCenter).not.toBeNull()
    expect(findCenterTab(container, 'Request/Response')?.getAttribute('aria-selected')).toBe('true')
    expect(findCenterTab(debugCenter || container, 'Source Mapping')).toBeUndefined()
    expect(findCenterTab(debugCenter || container, 'Metadata JSON')).toBeUndefined()
    expect(findCenterTab(debugCenter || container, 'Conversion Mapping')).toBeUndefined()
    expect(debugCenter?.textContent).not.toContain('Source Mapping')
    expect(debugCenter?.textContent).not.toContain('Metadata JSON')
    expect(debugCenter?.textContent).not.toContain('Conversion Mapping')
    expect(container.querySelector('#imported-metadata-section')).toBeNull()

    const authorTab = findWorkspaceTab(container, 'Author')
    expect(authorTab).toBeDefined()
    await act(async () => {
      authorTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(findCenterTab(container, 'Source Mapping')).toBeDefined()
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    expect(findCenterTab(container, 'Conversion Mapping')).toBeUndefined()
    expect(findCenterTab(container, 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('#imported-metadata-section')).not.toBeNull()
  })

  it('selects the Browser Replay center tab for browser scripts in Debug mode', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    expect(findCenterTab(container, 'Browser Replay')).toBeUndefined()

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) return

    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(findCenterTab(container, 'Browser Replay')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-browser-evidence')).not.toBeNull()
    expect(container.textContent).toContain('Browser evidence')
    expect(container.textContent).toContain('Choose Debug > Run a single iteration to capture')
  })

  it('renders a dedicated http_oauth2_token param editor', async () => {
    const oauthScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'http',
      actions: [
        {
          name: 'Get Token',
          type: 'http_oauth2_token',
          target: '',
          params: {
            grant_type: 'jwt_bearer',
            token_url: 'https://login.salesforce.com/services/oauth2/token',
            save_as: 'access_token',
          },
        },
        { name: 'List Orders', type: 'GET', method: 'GET', target: '/orders' },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={oauthScript} />)
    })

    const tokenRow = Array.from(container.querySelectorAll('.action-item')).find(row => row.textContent?.includes('Get Token'))
    expect(tokenRow).toBeTruthy()
    if (!tokenRow) return
    await act(async () => {
      tokenRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Token URL')
    expect(container.textContent).toContain('Grant Type')
    expect(container.textContent).toContain('Save As')
    expect(container.textContent).toContain('Private Key')
    const grantSelect = Array.from(container.querySelectorAll('select')).find(select => Array.from(select.options).some(option => option.value === 'jwt_bearer'))
    expect(grantSelect).toBeDefined()
    expect(grantSelect?.value).toBe('jwt_bearer')
  })

  it('surfaces TruClient2 review gates, selector fallbacks, and control actions in the browser editor', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Custom JS',
          type: 'browser_evaluate_js',
          target: 'window.checkoutReady === true',
          selector: '',
          metadata: {
            review_required: true,
            review_gate: 'javascript',
            promotion_blocker: true,
            source_selector_fallbacks: [{ kind: 'css', value: '#checkout-ready', confidence: 80 }],
          },
        },
        {
          name: 'Ready Branch',
          type: 'control_if',
          target: '',
          control: {
            condition: { left: '{{var.checkout_ready}}', op: 'eq', right: 'true' },
            steps: [{ name: 'Hover Pay', type: 'browser_hover', target: '#pay' }],
            else: [{ name: 'Wait Pay', type: 'browser_wait', target: '#pay' }],
          },
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const rows = Array.from(container.querySelectorAll('.action-item'))
    const jsRow = rows.find(row => row.textContent?.includes('Custom JS'))
    const controlRow = rows.find(row => row.textContent?.includes('Ready Branch'))
    expect(jsRow?.textContent).toContain('Review')
    expect(jsRow?.textContent).toContain('1 fb')
    expect(controlRow?.textContent).toContain('ctrl')

    expect(jsRow).toBeTruthy()
    if (!jsRow) return
    await act(async () => {
      jsRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('fallbacks 1')
    const actionTypeSelect = Array.from(container.querySelectorAll('select')).find(select => Array.from(select.options).some(option => option.value === 'browser_hover'))
    expect(actionTypeSelect).toBeDefined()
    expect(Array.from(actionTypeSelect?.options || []).map(option => option.value)).toEqual(expect.arrayContaining([
      'browser_hover',
      'browser_drag_and_drop',
      'browser_set_files',
      'browser_press_key',
      'browser_evaluate_js',
      'browser_switch_frame',
      'browser_switch_window',
      'control_if',
      'control_loop',
    ]))

    const configButton = findCenterTab(container, 'Runtime settings')
    expect(configButton).toBeTruthy()
    if (!configButton) return
    await act(async () => {
      configButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const transportToggle = runtimeGroupPill(container, 'HTTP transport')
    expect(transportToggle).toBeTruthy()
    if (!transportToggle) return
    await act(async () => {
      transportToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const browserEmulationTab = runtimeGroupPill(container, 'Browser (Playwright)')
    expect(browserEmulationTab).toBeTruthy()
    if (!browserEmulationTab) return
    await act(async () => {
      browserEmulationTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    // The review policy is a Security, proxy & auth setting of the Playwright browser.
    expect(container.textContent).not.toContain('Allow reviewed custom JavaScript')
    await act(async () => {
      runtimeGroupPill(container, 'security_proxy_auth')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Allow reviewed custom JavaScript')
    expect(container.textContent).toContain('Allow review-gated browser steps')
  })

  it('shows imported lifecycle phases in the action list and debug rail', async () => {
    const lifecycleScript: ScriptDefinition = {
      ...initialScript,
      init: [{
        name: 'Init Login',
        type: 'request',
        method: 'POST',
        target: '/session',
        headers: {},
        body: '{}',
        extractors: [{ name: 'token', source: 'body', type: 'jsonpath', expression: '$.token' }],
      }],
      actions: [{
        ...initialScript.actions[0],
        name: 'Checkout',
        target: '/checkout',
      }],
      teardown: [{
        name: 'Logout',
        type: 'request',
        method: 'POST',
        target: '/logout',
        headers: {},
        body: '',
      }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {},
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={lifecycleScript} />)
    })

    expect(container.querySelector('.editor-outline-metrics')).toBeNull()
    expect(Array.from(container.querySelectorAll('.action-phase-label')).map(label => label.textContent)).toEqual([
      'Init 1',
      'Action 1',
      'Teardown 1',
    ])

    const initRow = Array.from(container.querySelectorAll('.action-item')).find(row => row.textContent?.includes('Init Login'))
    expect(initRow).toBeDefined()
    await act(async () => {
      initRow?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')?.textContent).toContain('Init Login')

    const debugTab = findOpenDebuggerButton(container)
    await act(async () => {
      debugTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')?.textContent).toContain('3 actions planned')
    expect(debugOutlineRows(container).map(row => row.getAttribute('data-tooltip'))).toEqual(['Init', 'Init Login', 'Actions', 'Checkout', 'Teardown', 'Logout'])
  })

  it('opens each script document from its fixed tab', async () => {
    const importedScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {},
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} />)
    })

    // Script Configuration is a Runtime Settings section, not a tab of its own.
    expect(findCenterTab(container, 'Configuration')).toBeUndefined()
    expect(findCenterTab(container, 'Script configuration')).toBeUndefined()
    expect(container.querySelector('[aria-label="Runtime settings"]')?.textContent).toContain('Script configuration')

    const runtimeLauncher = findCenterTab(container, 'Runtime settings')
    expect(runtimeLauncher).toBeDefined()
    await act(async () => {
      runtimeLauncher?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')

    const importedLauncher = findCenterTab(container, 'Source Mapping')
    expect(importedLauncher).toBeDefined()
    await act(async () => {
      importedLauncher?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findCenterTab(container, 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')

    const parameterLauncher = findCenterTab(container, 'Data and parameters')
    expect(parameterLauncher).toBeDefined()
    await act(async () => {
      parameterLauncher?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('[aria-label="Data and parameters"] nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('session_id')
    expect((container.querySelector('[aria-label="Data and parameters"] input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('session_id')
  })

  it('only exposes the Source Mapping and Metadata JSON center tabs for scripts with actual import metadata', async () => {
    const staleImportShellScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {},
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={staleImportShellScript} />)
    })

    expect(findCenterTab(container, 'Source Mapping')).toBeUndefined()
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    expect(container.querySelector('#imported-metadata-section')).toBeNull()
    expect(container.querySelector('#metadata-json-section')).toBeNull()
    expect(container.querySelector('.editor-outline-nav')?.textContent).not.toContain('Source Mapping')
  })

  it('lets the debug right rail stay open by default across center tabs and collapse to a slim rail', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} scriptId="script-1" onClose={onClose} />)
    })

    // Author mode places Close editor and History on the right without a More menu or Author Problems button.
    expect(container.querySelector('.script-evidence-states button[aria-label="More actions for script editor"]')).toBeNull()
    expect(container.querySelector('.script-evidence-states button[aria-label="Close script editor"]')).not.toBeNull()
    expect(container.querySelector('.script-evidence-states button.script-editor-more')?.textContent?.trim()).toBe('History')
    expect(Array.from(container.querySelectorAll('button')).some(button => /^Author Problems \(/.test(button.textContent || ''))).toBe(false)

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeDefined()
    await act(async () => {
      debugTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    // Debug mode removes the .script-evidence-states row and places Close editor and History in .debug-session-bar alongside Debug options.
    expect(container.querySelector('.script-evidence-states')).toBeNull()
    const closeBtn = container.querySelector<HTMLButtonElement>('.debug-session-bar button[aria-label="Close script editor"]')
    expect(closeBtn?.textContent?.trim()).toBe('Close editor')
    const historyBtn = container.querySelector<HTMLButtonElement>('.debug-session-bar button.script-editor-more')
    expect(historyBtn?.textContent?.trim()).toBe('History')
    expect(historyBtn?.disabled).toBe(false)

    // While Request/Response is the active center tab, the right rail is also present and open by default.
    expect(findCenterTab(container, 'Request/Response')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('#center-tab-panel-action-list .debugger-request-body')).not.toBeNull()
    expect(container.querySelector('#center-tab-panel-action-list .debugger-center-tablist')).toBeNull()
    expect(container.querySelector('.debugger-shell > .debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-center')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.debugger-shell')?.classList.contains('debugger-detail-collapsed')).toBe(false)

    // Right rail tabs contain Variables, Run configuration, Help, and Agent (no Request / Response).
    const rightRailTabs = Array.from(container.querySelectorAll('.debugger-center-tablist [role="tab"]')).map(tab => tab.textContent?.trim())
    expect(rightRailTabs).toEqual(['Variables', 'Run configuration', 'Help', 'Agent'])

    // Run Configuration tab displays all values without pagination.
    const runConfigTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-center-tablist [role="tab"]')).find(tab => tab.textContent?.trim() === 'Run configuration')
    await act(async () => { runConfigTab?.click() })
    const runConfigBody = container.querySelector('.debugger-run-config-body')
    expect(runConfigBody?.getAttribute('data-table-pagination')).toBe('off')
    expect(runConfigBody?.querySelector('table.debug-effective-settings-table')?.getAttribute('data-table-pagination')).toBe('off')

    await act(async () => { findCenterTab(container, 'DSL')?.click() })

    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-center')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.debugger-center-body')).not.toBeNull()
    expect(container.querySelector('.debugger-shell')?.classList.contains('debugger-detail-collapsed')).toBe(false)

    const collapseDetails = findButtonByTitle(container, 'Collapse debug detail panel')
    expect(collapseDetails).toBeDefined()
    await act(async () => {
      collapseDetails?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-center')?.classList.contains('collapsed')).toBe(true)
    expect(container.querySelector('.debugger-center-body')).toBeNull()
    expect(container.querySelector('.debugger-shell')?.classList.contains('debugger-detail-collapsed')).toBe(true)
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')

    const expandDetails = findButtonByTitle(container, 'Expand debug detail panel')
    expect(expandDetails).toBeDefined()
    await act(async () => {
      expandDetails?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-center')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.debugger-center-body')).not.toBeNull()
    expect(container.querySelector('.debugger-shell')?.classList.contains('debugger-detail-collapsed')).toBe(false)
  })

  it('collapses and restores the right sidebars from Author and Debug modes', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(container.querySelector('.editor-utility-sidebar')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('.debugger-icon-btn')).some(button => button.textContent?.trim() === 'Map')).toBe(false)
    // The editor opens on the first action, so the rail shows its context.
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    const collapseAuthorSidebar = container.querySelector('.editor-utility-sidebar button[aria-label="Collapse right sidebar"]') as HTMLButtonElement | null
    expect(collapseAuthorSidebar).not.toBeNull()
    await act(async () => {
      collapseAuthorSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const collapsedAuthorSidebar = container.querySelector('.editor-utility-sidebar')
    expect(collapsedAuthorSidebar).not.toBeNull()
    expect(collapsedAuthorSidebar?.classList.contains('collapsed')).toBe(true)
    expect(findButtonByTitle(container, 'Show right sidebar')).toBeUndefined()
    const expandAuthorSidebar = findButtonByTitle(container, 'Expand right sidebar')
    expect(expandAuthorSidebar).toBeDefined()
    await act(async () => {
      expandAuthorSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-utility-sidebar')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('collapsed')).toBe(false)

    const debugTab = findOpenDebuggerButton(container)
    await act(async () => {
      debugTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => { findCenterTab(container, 'DSL')?.click() })

    // Debug detail panel (request/response + variables tabs) is open by default.
    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('.debugger-center-tablist button')).some(button => button.textContent?.trim() === 'Variables')).toBe(true)

    const collapseDebugSidebar = container.querySelector('.debugger-center button[aria-label="Collapse debug detail panel"]') as HTMLButtonElement | null
    expect(collapseDebugSidebar).not.toBeNull()
    await act(async () => {
      collapseDebugSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const collapsedDebugSidebar = container.querySelector('.debugger-center')
    expect(collapsedDebugSidebar).not.toBeNull()
    expect(collapsedDebugSidebar?.classList.contains('collapsed')).toBe(true)
    expect(container.querySelector('.debugger-shell')?.classList.contains('debugger-detail-collapsed')).toBe(true)

    const expandDebugSidebar = findButtonByTitle(container, 'Expand debug detail panel')
    expect(expandDebugSidebar).toBeDefined()
    await act(async () => {
      expandDebugSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-center')?.classList.contains('collapsed')).toBe(false)
  })

  it('opens action details in the Script JSON right sidebar without exposing the minimap', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const collapseAuthorSidebar = container.querySelector('.editor-utility-sidebar button[aria-label="Collapse right sidebar"]') as HTMLButtonElement | null
    expect(collapseAuthorSidebar).not.toBeNull()
    await act(async () => {
      collapseAuthorSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('collapsed')).toBe(true)
    expect(container.querySelector('.utility-sidebar-restore')?.textContent).toContain('Context')

    const firstAction = container.querySelector('.action-item')
    await act(async () => {
      firstAction?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'Action editor')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('context-inspector')).toBe(true)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    expect(container.querySelector('.script-code-inline-inspector .action-editor-panel')).toBeNull()
    expect(Array.from(container.querySelectorAll('.script-json-sidebar-tab')).map(button => button.textContent?.trim())).toEqual([
      'Context',
      'Help',
      'Agent',
    ])
    expect(container.querySelector('.json-source-map')).toBeNull()
  })

  it('keeps the Script JSON minimap hidden from the dashboard UI', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushReact()

    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('context-signals')).toBe(true)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Insights')
    // The opening selection adds its Details tab alongside Help and Agent.
    expect(Array.from(container.querySelectorAll('.script-json-sidebar-tab')).map(button => button.textContent?.trim())).toEqual([
      'Insights',
      'Parameters',
      'Details',
      'Help',
      'Agent',
    ])
    expect(container.querySelector('.json-source-map')).toBeNull()
    expect(container.querySelector('.json-source-map-scroll-thumb')).toBeNull()
    expect(container.querySelector('.json-source-map-line')).toBeNull()
  })

  it('restores the active tab and an open request body after the fixed tabs, and drops unavailable ones', async () => {
    window.localStorage.setItem('scriptEditorCenterTabs:draft', JSON.stringify({
      tabs: ['script-json', 'request-body', 'parameter-data', 'configuration'],
      activeTabId: 'parameter-data',
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(Array.from(container.querySelectorAll('.center-tab-button')).map(button => button.textContent?.trim())).toEqual([
      'Action editor',
      'DSL',
      'Runtime settings',
      'Data and parameters',
      'Request body',
    ])
    expect(findCenterTab(container, 'Configuration')).toBeUndefined()

    await act(async () => {
      root.unmount()
    })
    container.innerHTML = ''
    root = createRoot(container)
    window.localStorage.setItem('scriptEditorCenterTabs:draft', JSON.stringify({
      tabs: ['script-json', 'imported-metadata', 'parameter-data'],
      activeTabId: 'imported-metadata',
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
      await Promise.resolve()
    })

    expect(findCenterTab(container, 'Source Mapping')).toBeUndefined()
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    expect(findCenterTab(container, 'Action editor')?.getAttribute('aria-selected')).toBe('true')
  })

  it('saves Aura envelope Parameters JSON typed but not applied, and blocks the save while it is invalid', async () => {
    const message = JSON.stringify({ actions: [{ id: '1;a', descriptor: 'aura://RecordUiController/ACTION$getRecord', params: { recordId: '001OLD' } }] })
    const auraBody = `message=${encodeURIComponent(message)}&aura.token={{var.aura_token}}`
    const auraScript: ScriptDefinition = { ...initialScript, actions: [{ name: 'Aura_Record', type: 'request', method: 'POST', target: '/aura', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: auraBody }] }
    window.localStorage.setItem('scriptEditorCenterTabs:draft', JSON.stringify({ tabs: ['script-json', 'request-body'], activeTabId: 'request-body' }))
    await act(async () => { root.render(<ScriptEditor initialScript={auraScript} projectId="project-1" />) })
    const params = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Parameters (JSON) for RecordUiController.getRecord"]')!
    const typeParams = (text: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(params, text)
      params.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await typeParams('{broken')
    const save = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
    expect(save.disabled).toBe(true)
    expect(container.textContent).toContain('Fix Aura envelope edits before saving')
    await typeParams('{"recordId":"001NEW"}')
    expect(save.disabled).toBe(false)
    // No Apply: Save script still writes the edit into the body.
    await act(async () => { save.click(); await Promise.resolve() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    const payload = apiMock.createScript.mock.calls[0][0] as ScriptDefinition
    const sent = decodeURIComponent(payload.actions[0].body!.split('&')[0].slice('message='.length))
    expect(JSON.parse(sent).actions[0].params).toEqual({ recordId: '001NEW' })
    expect(payload.actions[0].body).toContain('aura.token={{var.aura_token}}')
  })

  it('returns unapplied Aura edits to their step when a delete above it is undone', async () => {
    const message = JSON.stringify({ actions: [{ id: '1;a', descriptor: 'aura://RecordUiController/ACTION$getRecord', params: { recordId: '001OLD' } }] })
    const auraBody = `message=${encodeURIComponent(message)}&aura.token={{var.aura_token}}`
    const auraScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Open Cart', target: '/cart' },
      { name: 'Aura_Record', type: 'request', method: 'POST', target: '/aura', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: auraBody },
    ] }
    window.localStorage.setItem('scriptEditorCenterTabs:draft', JSON.stringify({ tabs: ['script-json', 'request-body'], activeTabId: 'request-body' }))
    await act(async () => { root.render(<ScriptEditor initialScript={auraScript} projectId="project-1" />) })
    const actionRow = (name: string) => Array.from(container.querySelectorAll<HTMLElement>('.action-item')).find(row => row.textContent?.includes(name))
    await act(async () => { actionRow('Aura_Record')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const params = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Parameters (JSON) for RecordUiController.getRecord"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(params, '{"recordId":"001NEW"}')
      params.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { actionRow('Open Cart')?.querySelector<HTMLButtonElement>('[aria-label="Delete action"]')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(actionRow('Open Cart')).toBeUndefined()
    await act(async () => { findButtonByTitle(container, 'Undo document change')!.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    expect(actionRow('Open Cart')).toBeTruthy()
    // The edit is back on the Aura step, not left on Open Cart, which took its old place.
    expect(container.textContent).not.toContain('Fix Aura envelope edits before saving')
    const save = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
    expect(save.disabled).toBe(false)
    await act(async () => { save.click(); await Promise.resolve() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    const payload = apiMock.createScript.mock.calls[0][0] as ScriptDefinition
    expect(payload.actions[0].name).toBe('Open Cart')
    expect(payload.actions[0].body).toBe(initialScript.actions[0].body)
    const sent = decodeURIComponent(payload.actions[1].body!.split('&')[0].slice('message='.length))
    expect(JSON.parse(sent).actions[0].params).toEqual({ recordId: '001NEW' })
  })

  it('holds unapplied Aura edits stale after a Script JSON apply that adds steps, and returns them on undo', async () => {
    const message = JSON.stringify({ actions: [{ id: '1;a', descriptor: 'aura://RecordUiController/ACTION$getRecord', params: { recordId: '001OLD' } }] })
    const auraBody = `message=${encodeURIComponent(message)}&aura.token={{var.aura_token}}`
    const auraStep = { name: 'Aura_Record', type: 'request', method: 'POST', target: '/aura', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body: auraBody }
    const auraScript: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Open Cart', target: '/cart' }, auraStep] }
    window.localStorage.setItem('scriptEditorCenterTabs:draft', JSON.stringify({ tabs: ['script-json', 'request-body'], activeTabId: 'request-body' }))
    await act(async () => { root.render(<ScriptEditor initialScript={auraScript} projectId="project-1" />) })
    const actionRow = (name: string) => Array.from(container.querySelectorAll<HTMLElement>('.action-item')).find(row => row.textContent?.includes(name))
    await act(async () => { actionRow('Aura_Record')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const params = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Parameters (JSON) for RecordUiController.getRecord"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(params, '{"recordId":"001NEW"}')
      params.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => { findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const fullJsonButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit in Full Script JSON')
    await act(async () => { fullJsonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    const editJsonButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit JSON')
    await act(async () => { editJsonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    const codeArea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement
    // The JSON inserts an identical copy of the Aura step at actions[1].
    await act(async () => { changeTextareaValue(codeArea, JSON.stringify({ script: { ...auraScript, actions: [auraScript.actions[0], auraStep, auraStep] } }, null, 2)); await Promise.resolve() })
    const applyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Apply changes')!
    await act(async () => { applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    expect(container.textContent).toContain('Fix Aura envelope edits before saving')
    await act(async () => { findButtonByTitle(container, 'Undo document change')!.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
    expect(container.textContent).not.toContain('Fix Aura envelope edits before saving')
    const save = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
    expect(save.disabled).toBe(false)
    await act(async () => { save.click(); await Promise.resolve() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    const payload = apiMock.createScript.mock.calls[0][0] as ScriptDefinition
    expect(payload.actions).toHaveLength(2)
    const sent = decodeURIComponent(payload.actions[1].body!.split('&')[0].slice('message='.length))
    expect(JSON.parse(sent).actions[0].params).toEqual({ recordId: '001NEW' })
  })

  it('applies valid manual JSON edits into the structured authoring tools and save payload', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The raw JSON pane is a read-only mirror by default; enable direct editing
    // first, which reveals the Apply JSON / Reset / Format controls.
    const editJsonButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit JSON')
    expect(editJsonButton).toBeTruthy()
    if (!editJsonButton) return
    await act(async () => {
      editJsonButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const codeArea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(codeArea).toBeTruthy()
    if (!codeArea) return

    const editedScript = {
      ...initialScript,
      name: 'Checkout JSON Draft',
      actions: [
        ...initialScript.actions,
        {
          name: 'Get Cart',
          type: 'request',
          method: 'GET',
          target: '/cart',
          headers: {},
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
        },
      ],
    }

    await act(async () => {
      changeTextareaValue(codeArea, JSON.stringify({ script: editedScript }, null, 2))
      await Promise.resolve()
    })

    expect(container.querySelector('.script-code-status.dirty')?.textContent).toContain('Unsaved JSON edits')

    const applyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Apply changes')
    expect(applyButton).toBeTruthy()
    if (!applyButton) return

    await act(async () => {
      applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect((container.querySelector('input[placeholder="My_Test_Script"]') as HTMLInputElement | null)?.value).toBe('Checkout JSON Draft')
    expect(container.querySelector('.action-list')?.textContent).toContain('Get Cart')

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    // Without a topbar, the outline's Save is an icon button.
    expect(saveButton.textContent?.trim()).toBe('')
    expect(saveButton.querySelector('svg')).not.toBeNull()
    expect(saveButton.disabled).toBe(false)
    expect((saveButton.getAttribute('data-tooltip') || saveButton.getAttribute('title'))).toBe('Save script')

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout JSON Draft',
      actions: expect.arrayContaining([expect.objectContaining({ name: 'Get Cart' })]),
    }), 'project-1', undefined)
  })

  it('blocks save for invalid manual JSON and pins the error in Problems', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const codeArea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(codeArea).toBeTruthy()
    if (!codeArea) return

    await act(async () => {
      changeTextareaValue(codeArea, '{ "script": ')
      await Promise.resolve()
    })

    expect(container.querySelector('.script-code-status.invalid')?.textContent).toContain('Invalid JSON')

    const configTab = findCenterTab(container, 'Runtime settings')
    expect(configTab).toBeDefined()
    await act(async () => {
      configTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.center-document-blocked')?.textContent).toContain('Script JSON is invalid')
    expect(container.querySelector('.center-document-blocked')?.textContent).toContain('Structured editing is paused until the DSL JSON parses again.')

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    expect(saveButton.disabled).toBe(true)
    expect((saveButton.getAttribute('data-tooltip') || saveButton.getAttribute('title'))).toBe('Fix invalid Script JSON before saving')

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(container.querySelector('.script-code-status.invalid')?.textContent).toContain('Invalid JSON')
  })

  it('renders browser actions without outline metric pills', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        run_logic: { ...initialScript.config.run_logic, auto_transactions: 'per_action' },
      },
      actions: [
        {
          name: 'Open login',
          type: 'browser_navigate',
          target: '/login?user={{param.username}}',
          wait_for: { type: 'selector', value: '#login', timeout_ms: 10000 },
          assertions: [{ type: 'visible_text', value: 'Sign in' }],
        },
        {
          name: 'Submit login',
          type: 'browser_click',
          target: '',
          selector: 'button[type="submit"]',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    expect(container.querySelector('[aria-label="Script outline summary"]')).toBeNull()
    expect(container.querySelector('[aria-label="Graphical step outline"]')).toBeNull()
    expect(container.querySelectorAll('.editor-step-outline-row')).toHaveLength(0)

    const actionRows = Array.from(container.querySelectorAll('.action-item'))
    expect(actionRows).toHaveLength(2)
    const submitRow = actionRows.find(row => row.textContent?.includes('Submit login'))
    expect(submitRow).toBeTruthy()
    if (!submitRow) {
      return
    }

    await act(async () => {
      submitRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(submitRow.className).toContain('active')
  })

  it('opens Web2 object descriptor and HTTP conversion review dialogs from the outline', async () => {
    const importedWeb2Script: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      actions: [
        {
          name: 'Click Checkout',
          type: 'browser_click',
          target: '',
          selector: '',
        },
      ],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'CheckoutWeb2.zip',
          preserved: {
            source_script_type: 'TruClient 2.0 - Web',
            trueclient_archive_inspection: {
              object_repositories: [{ path: 'ObjectRepository/MainObjects.xml' }],
              unsupported_fragments: [],
              steps: [
                {
                  step_id: 'step-1',
                  index: '1',
                  action: 'Click',
                  action_name: 'Click Checkout',
                  object_descriptor_id: 'obj_checkout',
                  status: 'supported',
                  frame_context: 'main-frame',
                  replay_diagnostics: [
                    { code: 'frame_mismatch_risk', summary: 'The imported step carries iframe/frame context.' },
                  ],
                  selector_candidates: [
                    { kind: 'css', value: '[data-testid="checkout"]', confidence: 92, reason: 'Stable test id' },
                  ],
                },
              ],
            },
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedWeb2Script} />)
    })

    const objectButton = findCenterTab(container, 'Object Descriptors')
    const conversionButton = findCenterTab(container, 'HTTP Conversion')
    expect(objectButton).toBeTruthy()
    expect(conversionButton).toBeTruthy()
    if (!objectButton || !conversionButton) {
      return
    }

    await act(async () => {
      objectButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const descriptorDialog = container.querySelector('[aria-label="Object Descriptors"]')
    expect(descriptorDialog?.className).toContain('center-document-object')
    expect(descriptorDialog?.textContent).toContain('obj_checkout')
    expect(descriptorDialog?.textContent).toContain('[data-testid="checkout"]')
    expect(descriptorDialog?.textContent).toContain('Frame: main-frame')
    expect(descriptorDialog?.textContent).toContain('The imported step carries iframe/frame context.')

    const useSelectorButton = Array.from(descriptorDialog?.querySelectorAll('button') || []).find(button => button.textContent?.includes('Use Selector'))
    expect(useSelectorButton).toBeTruthy()
    if (!useSelectorButton) {
      return
    }

    await act(async () => {
      useSelectorButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Applied css selector to Click Checkout.')
    expect(container.textContent).toContain('[data-testid="checkout"]')

    await act(async () => {
      conversionButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const conversionDialog = container.querySelector('[aria-label="Browser To HTTP Conversion Review"]')
    expect(conversionDialog?.className).toContain('center-document-conversion')
    expect(conversionDialog?.textContent).toContain('Run browser replay before generating an HTTP draft.')
    expect(conversionDialog?.textContent).toContain('Generate HTTP Draft Preview')
    expect(conversionDialog?.textContent).toContain('Review runtime settings')
  })

  it('generates a Web2 HTTP draft preview from browser replay network evidence', async () => {
    replaySessionIdMock.mockReturnValueOnce('browser-replay-1')
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'browser-replay-1',
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'completed', '3'),
        id: 'browser-replay-1',
        group: 'Checkout Web2-browser-replay',
        protocol: 'browser',
        status: 'completed',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:02Z',
        events: [
          {
            phase: 'action',
            action_name: 'Click Checkout',
            action_type: 'browser_click',
            target: '#checkout',
            success: true,
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:01Z',
            duration_ms: 31,
            network_entries: [
              { method: 'GET', url: 'https://shop.example.test/api/cart?customer_id=123&csrf_token=abcdef0123456789', status_code: 200, resource_type: 'fetch', duration_ms: 24 },
            ],
          },
        ],
      },
    })

    const importedWeb2Script: ScriptDefinition = {
      ...initialScript,
      name: 'Checkout Web2',
      protocol: 'browser',
      actions: [
        {
          name: 'Click Checkout',
          type: 'browser_click',
          target: '#checkout',
          selector: '#checkout',
        },
      ],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'CheckoutWeb2.zip',
          preserved: {
            source_script_type: 'TruClient 2.0 - Web',
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedWeb2Script} projectId="project-1" />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')?.className).toContain('open')
    expect(apiMock.startDraftScriptDebugSession).not.toHaveBeenCalled()

    const runReplayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    const authorTab = findWorkspaceTab(container, 'Author')
    expect(authorTab).toBeTruthy()
    if (!authorTab) {
      return
    }

    await act(async () => {
      authorTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const conversionButton = findCenterTab(container, 'HTTP Conversion')
    expect(conversionButton).toBeTruthy()
    if (!conversionButton) {
      return
    }

    await act(async () => {
      conversionButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const generateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Generate HTTP Draft Preview')) as HTMLButtonElement | undefined
    expect(generateButton).toBeTruthy()
    expect(generateButton?.disabled).toBe(false)
    if (!generateButton) {
      return
    }

    await act(async () => {
      generateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.previewBrowserToHTTP).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Checkout Web2 HTTP Draft',
      project_id: 'project-1',
      replay_session_id: 'browser-replay-1',
      source_browser_script: expect.objectContaining({ name: 'Checkout Web2', protocol: 'browser' }),
      network_entries: [
        expect.objectContaining({ method: 'GET', url: 'https://shop.example.test/api/cart?customer_id=123&csrf_token=abcdef0123456789' }),
      ],
    }))
    expect(container.textContent).toContain('Generated HTTP draft preview from browser replay evidence.')
    expect(container.textContent).toContain('Generated HTTP Draft Preview')
    expect(container.textContent).toContain('Checkout Flow HTTP Draft')
    expect(container.textContent).toContain('Correlation · csrf_token')
    expect(container.textContent).toContain('Data source · customer_id')
	expect(container.textContent).toContain('Promotion Blockers')
	expect(container.textContent).toContain('Correlation evidence is not durable.')
	expect(container.textContent).toContain('correlation evidence required')
    const correlationCard = Array.from(container.querySelectorAll('.import-correlation-card'))
      .find(card => card.textContent?.includes('Correlation · csrf_token'))
    expect(correlationCard?.querySelector('code')).toBeNull()
    expect(container.textContent).toContain('browser_canary: browser / 1 VUsers')

	await act(async () => {
	  root.render(<ScriptEditor initialScript={importedWeb2Script} projectId="project-2" />)
	  await Promise.resolve()
	})
	expect(container.textContent).not.toContain('Generated HTTP Draft Preview')
  })

  it('renders the provided script model without fetching from the API', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(apiMock.getScript).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Action List')
    expect(container.textContent).toContain('Login')
    expect(findCenterTab(container, 'Data and parameters')).toBeDefined()
    expect(container.textContent).not.toContain('Named Parameters')

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'My_Test_Script')
    expect(nameInput?.getAttribute('value')).toBe('Checkout Flow')

    const baseUrlInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'https://api.example.com')
    expect(baseUrlInput?.getAttribute('value')).toBe('https://api.example.com')
    const configPanel = container.querySelector('[aria-label="Runtime settings"]')
    expect(configPanel?.textContent).toContain('Protocol')
    expect(configPanel?.textContent).toContain('HTTP API')
    expect(configPanel?.querySelector('select[aria-label="Protocol"]')).toBeNull()
  })

  it('opens parameter data from the Data and parameters tab', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    expect(container.querySelector('.editor-dialog')).toBeNull()

    const parameterButton = findCenterTab(container, 'Data and parameters')
    expect(parameterButton).toBeTruthy()
    if (!parameterButton) {
      return
    }

    await act(async () => {
      parameterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const parameterDialog = container.querySelector('.parameter-data-dialog') as HTMLDivElement | null
    expect(parameterDialog).not.toBeNull()
    expect(parameterDialog?.textContent).not.toContain('Auto Parameterization')
    expect(parameterDialog?.textContent).not.toContain('Named Parameters')
    expect(parameterDialog?.textContent).toContain('Counter')
    // Right-hand Parameters palette remains open on Data and parameters and exposes Parameters | Help | Agent tabs.
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Parameters')
    expect(
      Array.from(container.querySelectorAll('#script-details-panel .side-pane-header [role="tab"]')).map(tab => tab.textContent?.trim()),
    ).toEqual(['Parameters', 'Help', 'Agent'])
    expect(parameterDialog?.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('COUNTER')
    expect(parameterDialog?.textContent).toContain('session_id')

    const firstAction = container.querySelector('.action-item')
    await act(async () => {
      firstAction?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'Action editor')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
  })

  it('keeps existing parameter type read-only in the parameter data settings', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const parameterButton = findCenterTab(container, 'Data and parameters')
    expect(parameterButton).toBeTruthy()
    if (!parameterButton) {
      return
    }

    await act(async () => {
      parameterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = container.querySelector('[aria-label="Data and parameters"]')
    const typeSelect = dialog?.querySelector('select[aria-label="Type for session_id"]')
    const readonlyType = dialog?.querySelector('.parameter-type-readonly[aria-label="Type for session_id: Counter"]')

    expect(typeSelect).toBeNull()
    expect(readonlyType).not.toBeNull()
    expect(readonlyType?.textContent).toContain('Counter')
    expect(readonlyType?.textContent).toContain('counter')
    expect(container.textContent).toContain('Identity')
    expect(container.textContent).toContain('Generated value')
    expect((dialog?.querySelector('input[aria-label="Start for session_id"]') as HTMLInputElement | null)?.value).toBe('100')
    expect((dialog?.querySelector('input[aria-label="Step for session_id"]') as HTMLInputElement | null)?.value).toBe('1')
    expect(dialog?.querySelector('select[aria-label="Update cadence for session_id"]')).not.toBeNull()
  })

  it('a counter parameter can be made unique from the settings tab', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialFocusedSection="parameter-data" />)
    })

    const selectionSelect = container.querySelector('select[aria-label="Selection for session_id"]') as HTMLSelectElement | null
    expect(selectionSelect).not.toBeNull()
    expect(Array.from(selectionSelect!.options).map(option => option.value)).toEqual(['sequential', 'unique'])

    const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      selectSetter?.call(selectionSelect, 'unique')
      selectionSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('A unique counter needs a block size.')
    const blockSizeInput = container.querySelector('input[aria-label="Block size for session_id"]') as HTMLInputElement | null
    expect(blockSizeInput).not.toBeNull()
    await act(async () => {
      changeInputValue(blockSizeInput!, '10')
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    const savedScript = apiMock.createScript.mock.calls[apiMock.createScript.mock.calls.length - 1]?.[0] as ScriptDefinition
    expect(savedScript.parameters?.[0]).toMatchObject({
      name: 'session_id',
      type: 'counter',
      selection: 'unique',
      step: 1,
      block_size: 10,
    })
  })

  it('auto allocation is authorable on a unique file parameter', async () => {
    const fileScript: ScriptDefinition = {
      ...initialScript,
      data_sources: [{ name: 'users', type: 'csv', inline_data: 'username\nalice\nbob\ncharlie\n', first_row_header: true, strategy: 'sequential' }],
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' }],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={fileScript} initialFocusedSection="parameter-data" />)
    })

    const autoAllocate = container.querySelector('input[aria-label="Allocate blocks automatically for username"]') as HTMLInputElement | null
    expect(autoAllocate).not.toBeNull()
    expect(autoAllocate!.disabled).toBe(true)

    const selectionSelect = container.querySelector('select[aria-label="Selection for username"]') as HTMLSelectElement
    const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      selectSetter?.call(selectionSelect, 'unique')
      selectionSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const enabledAutoAllocate = container.querySelector('input[aria-label="Allocate blocks automatically for username"]') as HTMLInputElement
    expect(enabledAutoAllocate.disabled).toBe(false)
    await act(async () => {
      enabledAutoAllocate.click()
    })
    expect(enabledAutoAllocate.checked).toBe(true)

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    const savedScript = apiMock.createScript.mock.calls[apiMock.createScript.mock.calls.length - 1]?.[0] as ScriptDefinition
    expect(savedScript.parameters?.[0]).toMatchObject({
      name: 'username',
      selection: 'unique',
      auto_allocate: true,
    })
  })

  it('selects a newly added parameter from the Parameters sidebar', async () => {
    const scriptWithoutParameters: ScriptDefinition = {
      ...initialScript,
      parameters: [],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithoutParameters} initialFocusedSection="parameter-data" />)
    })

    const workspaceActions = container.querySelector('.parameter-workspace-actions')
    expect(workspaceActions?.querySelector('select[aria-label="New parameter type"]')).toBeNull()
    expect(Array.from(workspaceActions?.querySelectorAll('button') || []).some(btn => btn.textContent?.trim() === 'Auto params')).toBe(false)
    expect(Array.from(workspaceActions?.querySelectorAll('button') || []).some(btn => btn.textContent?.trim() === 'Deep scan')).toBe(false)

    const addButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    expect(addButton).toBeTruthy()
    if (!addButton) {
      return
    }

    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement | null
    expect(dialog).not.toBeNull()
    const createButton = Array.from(dialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Create parameter',
    )
    expect(createButton).toBeTruthy()
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(document.body.querySelector('.add-parameter-dialog')).toBeNull()
    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('param_1')
    expect((container.querySelector('input[value="param_1"]') as HTMLInputElement | null)?.value).toBe('param_1')
  })

  it('imports a data file and creates a mapped parameter from the Add Parameter popup dialog', async () => {
    const scriptWithoutParameters: ScriptDefinition = {
      ...initialScript,
      data_sources: [],
      parameters: [],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithoutParameters} initialFocusedSection="parameter-data" />)
    })

    const addButton = Array.from(container.querySelectorAll('.parameter-workspace-actions button')).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    expect(addButton).toBeTruthy()
    await act(async () => {
      addButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement | null
    expect(dialog).not.toBeNull()

    const nameInput = dialog?.querySelector('input[aria-label="Parameter name"]') as HTMLInputElement | null
    expect(nameInput).not.toBeNull()
    await act(async () => {
      changeInputValue(nameInput!, 'customer_email')
    })

    const fileInput = dialog?.querySelector('input[aria-label="Import data file"]') as HTMLInputElement | null
    expect(fileInput).not.toBeNull()
    const csvFile = {
      name: 'customers.csv',
      size: 42,
      text: async () => 'email,region\nalice@example.com,us-east\nbob@example.com,eu-west\n',
    } as unknown as File
    Object.defineProperty(fileInput!, 'files', { value: [csvFile], configurable: true })
    await act(async () => {
      fileInput!.dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
    })

    expect(dialog?.textContent).toContain('customers.csv')
    expect(dialog?.textContent).toContain('2 rows · 2 columns')
    const columnSelect = dialog?.querySelector('select[aria-label="Column for customer_email"]') as HTMLSelectElement | null
    expect(columnSelect?.value).toBe('email')

    const createButton = Array.from(dialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Create parameter',
    )
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(document.body.querySelector('.add-parameter-dialog')).toBeNull()
    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('customer_email')
    expect((container.querySelector('.parameter-data-dialog input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('customer_email')
    expect((container.querySelector('.parameter-info-panel select[aria-label="Data source for customer_email"]') as HTMLSelectElement | null)?.value).toBe('customers')
    expect((container.querySelector('.parameter-info-panel select[aria-label="Column for customer_email"]') as HTMLSelectElement | null)?.value).toBe('email')
    expect(container.querySelector('nav[aria-label="Dataset selection"]')?.textContent).toContain('customers')
    expect(container.querySelector('nav[aria-label="Dataset selection"]')?.textContent).toContain('2 rows · 2 cols · 1 parameter')
  })

  it('creating a uuid parameter stores no inert fields', async () => {
    const emptyScript: ScriptDefinition = {
      ...initialScript,
      parameters: [],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={emptyScript} initialFocusedSection="parameter-data" />)
    })

    const addButton = Array.from(container.querySelectorAll('.parameter-workspace-actions button')).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    await act(async () => {
      addButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement
    const nameInput = dialog.querySelector('input[aria-label="Parameter name"]') as HTMLInputElement
    const typeSelect = dialog.querySelector('select[aria-label="New parameter type"]') as HTMLSelectElement
    const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      changeInputValue(nameInput, 'corr_id')
      selectSetter?.call(typeSelect, 'uuid')
      typeSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const createButton = Array.from(dialog.querySelectorAll('button')).find(button =>
      button.textContent?.trim() === 'Create parameter',
    )
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const savedScript = apiMock.createScript.mock.calls[apiMock.createScript.mock.calls.length - 1]?.[0] as ScriptDefinition
    expect(savedScript.parameters).toEqual([
      {
        name: 'corr_id',
        type: 'uuid',
        update: 'each_iteration',
      },
    ])
  })

  it('creating a counter offers unique selection and block size', async () => {
    const emptyScript: ScriptDefinition = {
      ...initialScript,
      parameters: [],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={emptyScript} initialFocusedSection="parameter-data" />)
    })

    const addButton = Array.from(container.querySelectorAll('.parameter-workspace-actions button')).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    await act(async () => {
      addButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement
    const nameInput = dialog.querySelector('input[aria-label="Parameter name"]') as HTMLInputElement
    const typeSelect = dialog.querySelector('select[aria-label="New parameter type"]') as HTMLSelectElement
    const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      changeInputValue(nameInput, 'seq_id')
      selectSetter?.call(typeSelect, 'counter')
      typeSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const selectionSelect = dialog.querySelector('select[aria-label="Selection for seq_id"]') as HTMLSelectElement | null
    expect(selectionSelect).not.toBeNull()
    expect(Array.from(selectionSelect!.options).map(option => option.value)).toEqual(['sequential', 'unique'])
    await act(async () => {
      selectSetter?.call(selectionSelect, 'unique')
      selectionSelect!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(dialog.textContent).toContain('A unique counter needs a block size.')
    expect(dialog.querySelector('input[aria-label="Block size for seq_id"]')).not.toBeNull()
  })

  it('the add dialog previews the unsaved parameter', async () => {
    const emptyScript: ScriptDefinition = {
      ...initialScript,
      parameters: [],
    }
    const capturedPreviewBodies: Array<{ name?: string; parameters?: ScriptDefinition['parameters'] }> = []
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
      if (url.includes('/dsl/parameter-preview')) {
        capturedPreviewBodies.push(JSON.parse(String(init?.body)) as { name?: string; parameters?: ScriptDefinition['parameters'] })
        return new Response(JSON.stringify({ resolved: true, masked: false, value: '42', note: 'engine' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      return new Response('{}', { status: 404, headers: { 'Content-Type': 'application/json' } })
    })
    try {
      await act(async () => {
        root.render(<ScriptEditor initialScript={emptyScript} initialFocusedSection="parameter-data" />)
      })

      const addButton = Array.from(container.querySelectorAll('.parameter-workspace-actions button')).find(button =>
        button.textContent?.trim() === '+ Add parameter',
      )
      await act(async () => {
        addButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement
      const nameInput = dialog.querySelector('input[aria-label="Parameter name"]') as HTMLInputElement
      const typeSelect = dialog.querySelector('select[aria-label="New parameter type"]') as HTMLSelectElement
      const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
      await act(async () => {
        changeInputValue(nameInput, 'preview_num')
        selectSetter?.call(typeSelect, 'random_number')
        typeSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })

      const previewButton = Array.from(dialog.querySelectorAll('button')).find(button =>
        button.textContent?.trim() === 'Preview value',
      ) as HTMLButtonElement | undefined
      expect(previewButton).toBeDefined()
      await act(async () => {
        previewButton!.click()
        await Promise.resolve()
        await Promise.resolve()
      })

      const capturedPreviewBody = capturedPreviewBodies[capturedPreviewBodies.length - 1]
      expect(capturedPreviewBody?.name).toBe('preview_num')
      expect(capturedPreviewBody?.parameters).toEqual(
        expect.arrayContaining([expect.objectContaining({ name: 'preview_num', type: 'random_number' })]),
      )
      const revealButton = Array.from(dialog.querySelectorAll('button')).find(button =>
        button.textContent?.trim() === 'Reveal value',
      ) as HTMLButtonElement | undefined
      if (revealButton) {
        await act(async () => {
          revealButton.click()
        })
      }
      expect(dialog.querySelector('output')?.textContent).toBe('42')
    } finally {
      fetchSpy.mockRestore()
    }
  })

  it('runs auto parameterization from the Parameters tab into the script JSON source tab', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })
    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')

    const parameterWorkspace = container.querySelector('[aria-label="Data and parameters"]')
    const activePanel = container.querySelector('.center-tab-panel.active') as HTMLDivElement | null
    const addButton = Array.from(parameterWorkspace?.querySelectorAll('.parameter-workspace-actions button') || []).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    expect(activePanel?.textContent).not.toContain('Auto Parameterization')
    expect(addButton).toBeTruthy()
    if (!addButton) {
      return
    }

    await act(async () => {
      addButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement | null
    const autoButton = Array.from(dialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Auto params',
    )
    expect(autoButton).toBeTruthy()
    if (!autoButton) {
      return
    }

    await act(async () => {
      autoButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const utilitySidebar = container.querySelector('.editor-utility-sidebar') as HTMLDivElement | null
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(utilitySidebar?.classList.contains('context-auto-parameterization')).toBe(true)
    expect(utilitySidebar?.querySelector('.side-pane-header')?.textContent).toContain('Parameters')
    expect(activePanel?.textContent).not.toContain('Review Candidates')
    expect(utilitySidebar?.textContent).toContain('Suggested fields')
    expect(utilitySidebar?.textContent).toContain('username')
    expect(utilitySidebar?.textContent).toContain('demo')

    const insightsTab = Array.from(utilitySidebar?.querySelectorAll('.script-json-sidebar-tab') || []).find(button => button.textContent?.trim() === 'Insights')
    expect(insightsTab).toBeDefined()
    expect(Array.from(utilitySidebar?.querySelectorAll('.script-json-sidebar-tab') || []).map(button => button.textContent?.trim())).not.toContain('Map')
    await act(async () => {
      insightsTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('context-signals')).toBe(true)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Insights')
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).not.toContain('Suggested fields')

    const autoParamsTab = Array.from(container.querySelectorAll('.script-json-sidebar-tab')).find(button => button.textContent?.trim() === 'Parameters')
    expect(autoParamsTab).toBeDefined()
    await act(async () => {
      autoParamsTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('context-auto-parameterization')).toBe(true)
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).toContain('Suggested fields')

    const nameInput = utilitySidebar?.querySelector<HTMLInputElement>('.auto-parameter-candidate.active .auto-parameter-name-field input')
    expect(nameInput?.value).toBe('username')
    expect(nameInput).toBeTruthy()
    if (!nameInput) {
      return
    }

    await act(async () => {
      changeInputValue(nameInput, 'login_user')
    })

    const applyButton = Array.from(utilitySidebar?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Apply selected',
    )
    expect(applyButton).toBeTruthy()
    if (!applyButton) {
      return
    }

    await act(async () => {
      applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Applied auto-parameterization for 1 candidate.')
    expect(container.textContent).toContain('auto_params')
    expect((container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null)?.value).toContain('{{data.auto_params.login_user}}')
  })

  it('navigates auto parameterization suggestions across target, header, and body locations', async () => {
    const multiFieldScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          target: '/login?username=demo&username=demo',
          headers: {
            'Content-Type': 'application/json',
            'X-Customer': 'customer_12345',
          },
          body: '{"cart_id":"cart_12345"}',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={multiFieldScript} />)
    })

    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const addButton = Array.from(container.querySelectorAll('.parameter-workspace-actions button')).find(button =>
      button.textContent?.trim() === '+ Add parameter',
    )
    expect(addButton).toBeTruthy()
    await act(async () => {
      addButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const dialog = document.body.querySelector('.add-parameter-dialog') as HTMLElement | null
    const autoButton = Array.from(dialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Auto params',
    )
    expect(autoButton).toBeTruthy()
    if (!autoButton) {
      return
    }

    await act(async () => {
      autoButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const utilitySidebar = container.querySelector('.editor-utility-sidebar') as HTMLDivElement | null
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('1 / 2')
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('Action 1 / target')

    const nextButton = Array.from(utilitySidebar?.querySelectorAll('button') || []).find(button => button.textContent?.trim() === 'Next')
    expect(nextButton).toBeTruthy()
    if (!nextButton) {
      return
    }

    await act(async () => {
      nextButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('2 / 2')
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('Action 1 / target')

    const backButton = Array.from(utilitySidebar?.querySelectorAll('button') || []).find(button => button.textContent?.trim() === 'Back')
    expect(backButton).toBeTruthy()
    if (!backButton) {
      return
    }

    await act(async () => {
      backButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('1 / 2')

    const customerCandidate = Array.from(utilitySidebar?.querySelectorAll<HTMLButtonElement>('.auto-parameter-candidate-select') || [])
      .find(button => button.textContent?.includes('X-Customer'))
    expect(customerCandidate).toBeTruthy()
    if (!customerCandidate) {
      return
    }

    await act(async () => {
      customerCandidate.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('Action 1 / header X-Customer')

    const bodyCandidate = Array.from(utilitySidebar?.querySelectorAll<HTMLButtonElement>('.auto-parameter-candidate-select') || [])
      .find(button => button.textContent?.includes('cart_id'))
    expect(bodyCandidate).toBeTruthy()
    if (!bodyCandidate) {
      return
    }

    await act(async () => {
      bodyCandidate.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(utilitySidebar?.querySelector('.auto-parameter-location')?.textContent).toContain('Action 1 / body')
  })

  it('renders jitter and packet loss inputs for network emulation', async () => {
  await act(async () => {
    root.render(<ScriptEditor initialScript={initialScript} />)
  })

  const runtimeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
  expect(runtimeButton).toBeTruthy()
  if (!runtimeButton) {
    return
  }

  await act(async () => {
    runtimeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })

  const webRuntimeButton = runtimeGroupPill(container, 'Web HTTP/HTML compatibility')
  expect(webRuntimeButton).toBeTruthy()
  if (!webRuntimeButton) {
    return
  }

  await act(async () => {
    webRuntimeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })

  expect(container.textContent).toContain('Network emulation')
  expect(container.textContent).toContain('Simulated jitter (ms)')
  expect(container.textContent).toContain('Simulated packet loss (%)')

  // Content checks are edited as rows; Add content check starts an editable one.
  const contentChecks = container.querySelector('[data-testid="web-runtime-content-checks"]')
  expect(contentChecks).toBeTruthy()
  expect(Array.from(contentChecks!.querySelectorAll('button')).some(button => button.textContent === 'Add content check')).toBe(true)

  // Source IP pool and network-profile mix editors are present.
  const sourceIpArea = container.querySelector('textarea[aria-label="Source IP pool"]') as HTMLTextAreaElement | null
  expect(sourceIpArea).toBeTruthy()
  expect(container.textContent).toContain('Network profile mix')

  const addProfileButton = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.trim() === 'Add network profile') as HTMLButtonElement | undefined
  expect(addProfileButton).toBeTruthy()
  if (!addProfileButton) return
  await act(async () => {
    addProfileButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
  expect(container.querySelector('input[aria-label="Profile name"]')).toBeTruthy()
  expect(container.querySelector('input[aria-label="Profile weight"]')).toBeTruthy()
  // The script editor mounts the shared profile row: Mode = Preset offers a preset.
  const modeSelect = container.querySelector('select[aria-label="Profile mode"]') as HTMLSelectElement | null
  expect(modeSelect?.value).toBe('custom')
  expect(container.querySelector('select[aria-label="Profile preset"]')).toBeNull()
  await act(async () => {
    modeSelect!.value = 'preset'
    modeSelect!.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(container.querySelector('select[aria-label="Profile preset"]')).toBeTruthy()
  expect(container.querySelector('input[aria-label="Profile jitter"]')).toBeTruthy()
  })

  it('shows runtime settings by canonical group, each group holding its sections as sub-sections', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const runtimeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeButton).toBeTruthy()
    if (!runtimeButton) return

    await act(async () => {
      runtimeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The seven canonical groups are the only navigation: no second section list.
    expect(container.querySelector('.runtime-settings-tabs')).toBeNull()
    expect(container.querySelector('.runtime-settings-detail')).toBeTruthy()
    expect(Array.from(container.querySelectorAll('.runtime-canonical-group-index')).map(item => item.textContent)).toEqual(['1.', '2.', '3.', '4.', '5.', '6.', '7.'])

    async function openGroup(label: string) {
      const button = runtimeGroupPill(container, label)
      expect(button).toBeTruthy()
      if (!button) return
      await act(async () => {
        button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    const subsections = () => Array.from(container.querySelectorAll('.runtime-group-subsection-heading')).map(heading => heading.firstChild?.textContent?.trim())
    const verticalTabs = () => Array.from(container.querySelectorAll('.runtime-subcategory-tablist [role="tab"]')).map(tab => tab.textContent?.trim())

    await openGroup('Think time')
    expect(verticalTabs()).toEqual([])
    const thinkTimeEnable = container.querySelector('input[aria-label="Enable think time"]') as HTMLInputElement
    expect(thinkTimeEnable).not.toBeNull()
    expect(thinkTimeEnable.checked).toBe(true)
    expect(container.querySelector('fieldset')?.disabled).toBe(false)

    await openGroup('Error handling')
    expect(verticalTabs()).toEqual(['Error handling', 'Logging'])
    expect(subsections()).toEqual(['Error handling', 'Logging'])
    const errorCheckboxList = findRuntimeCheckboxList(container, 'Continue on error')
    expect(errorCheckboxList).toBeTruthy()
    expect(errorCheckboxList?.textContent).toContain('Capture exchange snapshot on error')
    expect(errorCheckboxList?.querySelectorAll('label.checkbox-label')).toHaveLength(2)

    await openGroup('Iteration pacing')
    expect(verticalTabs()).toEqual(['Run logic', 'Iteration pacing'])
    expect(subsections()).toEqual(['Run logic', 'Iteration pacing'])

    // Transport & connections holds the HTTP connection and timeouts sub-sections in vertical tabs.
    await openGroup('Timeouts')
    expect(verticalTabs()).toEqual(['HTTP connection', 'HTTP timeouts'])
    expect(subsections()).toEqual(['HTTP timeouts', 'HTTP connection'])
    expect(container.querySelector('.http-transport-tabs')).toBeNull()
    const timeoutsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.runtime-subcategory-tablist [role="tab"]')).find(tab => tab.textContent?.trim() === 'HTTP timeouts')
    await act(async () => { timeoutsTab?.click() })
    expect((container.querySelector('#http-transport-panel-timeouts') as HTMLElement).hidden).toBe(false)
    expect((container.querySelector('#http-transport-panel-connection') as HTMLElement).hidden).toBe(true)
    expect(runtimeSectionText(container, 'http')).toContain('Connect timeout (ms)')
    expect(runtimeSectionText(container, 'http')).toContain('Maximum connections per host')
    expect(runtimeSectionText(container, 'think')).toBe('')

    const connectTimeoutInput = findInputByLabelText(container, 'Connect timeout (ms)')
    expect(connectTimeoutInput?.value).toBe('30000')
    expect(connectTimeoutInput?.getAttribute('step')).toBe('1')
    expect(connectTimeoutInput).toBeTruthy()
    if (!connectTimeoutInput) return

    await act(async () => {
      connectTimeoutInput.focus()
      changeInputValue(connectTimeoutInput, '60001')
    })

    expect(connectTimeoutInput.value).toBe('60001')

    const scriptJsonTab = findCenterTab(container, 'DSL')
    expect(scriptJsonTab).toBeTruthy()
    if (!scriptJsonTab) return
    await act(async () => {
      scriptJsonTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const jsonEditor = container.querySelector('.center-tab-panel.active textarea') as HTMLTextAreaElement | null
    expect(jsonEditor?.value).toContain('"connect_timeout_ms": 60001')

    // Security, proxy & auth holds the HTTP TLS, proxy and authentication sub-sections.
    await openGroup('TLS / SSL')
    expect(subsections()).toEqual(['HTTP TLS', 'HTTP proxy', 'HTTP authentication'])
    const tlsCheckboxList = findRuntimeCheckboxList(container, 'Skip server certificate verification')
    expect(tlsCheckboxList).toBeTruthy()
    expect(tlsCheckboxList?.querySelectorAll('label.checkbox-label')).toHaveLength(1)

    // Protocol behavior & session: request defaults, session and cache,
    // browser emulation and Web HTTP/HTML compatibility.
    await openGroup('HTTP transport')
    expect(subsections()).toEqual(['HTTP request defaults', 'HTTP session and cache', 'Browser emulation', 'Web HTTP/HTML compatibility'])

    expect(container.querySelector('.runtime-settings-header-actions')).toBeNull()
    expect(findButtonByText(container, 'Save Script')).toBeDefined()
  })

  it('rehydrates editor state when a different initial script is provided', async () => {
    const nextScript: ScriptDefinition = {
      ...initialScript,
      name: 'Search Flow',
      config: {
        ...initialScript.config,
        base_url: 'https://search.example.com',
      },
      actions: [
        {
          ...initialScript.actions[0],
          name: 'Search',
          target: '/search',
        },
      ],
      parameters: [],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const firstAction = container.querySelector('.action-item') as HTMLDivElement | null
    expect(firstAction).toBeTruthy()
    if (!firstAction) {
      return
    }

    await act(async () => {
      firstAction.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      root.render(<ScriptEditor initialScript={nextScript} />)
    })

    const nameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'My_Test_Script')
    const baseUrlInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'https://api.example.com')

    expect(nameInput?.getAttribute('value')).toBe('Search Flow')
    expect(baseUrlInput?.getAttribute('value')).toBe('https://search.example.com')
    expect(container.textContent).toContain('Search')
    expect(container.textContent).not.toContain('session_id')
    expect(container.querySelector('.action-detail')).toBeNull()
    expect(container.textContent).not.toContain('Select an action to edit its details')
  })

  it('shows imported correlation suggestions inside the metadata panel', async () => {
    const importedScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        initialScript.actions[0],
        {
          name: 'Complete Checkout',
          type: 'request',
          method: 'POST',
          target: '/checkout',
          headers: {
            'Content-Type': 'application/json',
          },
          body: '{"cart_id":"demo"}',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
        },
      ],
      metadata: {
        import: {
          source: 'sample-import',
          source_script_name: 'checkout.har',
          preserved: {
            parameter_files: ['LoginUsers.prm'],
            parameter_file_sections: {
              'LoginUsers.prm': {
                LoginUser: {
                  Type: 'File',
                  Table: 'Users.dat',
                  ColumnName: 'username',
                  SelectNextRow: 'Sequential',
                  UpdateValueOn: 'Each Iteration',
                },
              },
            },
            runtime_settings_migration_readiness: {
              score_pct: 72,
              blocked: true,
              summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial, compatibility_only.',
              blocking_statuses: ['partial', 'compatibility_only'],
              blocking_settings: [
                {
                  id: 'logging',
                  area: 'Logging',
                  concept: 'Log level, error-only, and extended logging options',
                  status: 'partial',
                  runtime_files: ['default.cfg'],
                },
              ],
            },
            runtime_settings_parity: [
              {
                id: 'run_logic_iterations',
                area: 'Run Logic',
                concept: 'Iterations',
                status: 'executed',
                runtime_files: ['default.cfg'],
              },
              {
                id: 'logging',
                area: 'Logging',
                concept: 'Log level, error-only, and extended logging options',
                status: 'partial',
                runtime_files: ['default.cfg'],
              },
            ],
            runtime_settings_status_counts: {
              executed: 1,
              partial: 1,
            },
            source_review: {
              source_files: [
                {
                  path: 'Action.c',
                  language: 'c',
                  content: 'Action()\n{\n\tweb_url("Login", "URL=https://example.com/login", LAST);\n\tweb_submit_data("Complete Checkout", "Action=https://example.com/checkout", LAST);\n}',
                  original_bytes: 80,
                  redacted: true,
                },
              ],
              mappings: [
                {
                  id: 'login-action',
                  source_file: 'Action.c',
                  start_line: 3,
                  end_line: 3,
                  function: 'web_url',
                  target_path: 'actions[0]',
                  target_name: 'Login',
                  target_kind: 'action',
                  status: 'converted',
                },
                {
                  id: 'checkout-action',
                  source_file: 'Action.c',
                  start_line: 4,
                  end_line: 4,
                  function: 'web_submit_data',
                  target_path: 'actions[1]',
                  target_name: 'Complete Checkout',
                  target_kind: 'action',
                  status: 'converted',
                },
              ],
            },
            correlation_suggestions: [
              {
                name: 'session_id',
                source: 'response',
                expression: '$.sessionId',
                sample_value: 'abc123',
                found_at: 'Step 1',
                used_at: ['Step 2'],
              },
            ],
          },
        },
      },
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'username\nalice\nbob',
        },
      ],
      parameters: [
        ...(initialScript.parameters || []),
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} />)
    })

    const pageText = container.textContent || ''
    expect(pageText).toContain('Source Mapping')
    expect(pageText).toContain('Runtime settings parity')
    expect(container.textContent).toContain('Migration Readiness')
    expect(container.textContent).toContain('72%')
    expect(container.textContent).toContain('Blocking runtime settings matched the selected block statuses')
    expect(pageText).toContain('Executed: Run Logic')
    expect(pageText).toContain('Partial: Logging')
    expect(pageText).toContain('Iterations')
    expect(pageText).toContain('default.cfg')
    expect(container.textContent).toContain('Open Run Logic Settings')
    expect(container.textContent).toContain('Open Logging Settings')
    expect(container.textContent).toContain('Source Mapping')
    expect(container.textContent).toContain('Action.c:3')
    expect(container.textContent).toContain('web_url')
    expect(container.textContent).toContain('"target": "/login"')
    const metadataSection = container.querySelector('#imported-metadata-section')
    const actionDetail = container.querySelector('.action-detail')
    expect(metadataSection?.classList.contains('open')).toBe(true)
    expect(metadataSection?.querySelector('.import-metadata-header')).toBeNull()
    expect(metadataSection?.querySelector('.import-source-chip')).toBeNull()
    expect(metadataSection?.textContent).not.toContain('This script retains source-specific import metadata')
    expect(metadataSection?.querySelector('.source-map-summary')).toBeNull()
    expect(metadataSection?.querySelector('.import-metadata-body > .import-metadata-grid')).toBeNull()
    expect(metadataSection?.textContent).not.toContain('Source Script')
    expect(metadataSection?.textContent).not.toContain('Generated Data Sources')
    expect(metadataSection?.textContent).not.toContain('Open In Parameter Data')
    expect(actionDetail).toBeNull()
    expect(container.querySelector('.author-code-center')?.contains(metadataSection)).toBe(true)
    expect(container.querySelector('.actions-sidebar .editor-outline-nav')?.textContent).not.toContain('Outline')
    expect(container.querySelector('.actions-sidebar .editor-outline-nav')?.textContent).not.toContain('Conversion Mapping')
    expect(findCenterTab(container, 'Conversion Mapping')).toBeUndefined()
    const centerTabLabels = Array.from(container.querySelectorAll('.center-tab-button')).map(button => button.textContent?.trim())
    const sourceMappingTabIndex = centerTabLabels.indexOf('Source Mapping')
    expect(sourceMappingTabIndex).toBeGreaterThanOrEqual(0)
    expect(centerTabLabels).not.toContain('Metadata JSON')
    const importedMetadataTab = findCenterTab(container, 'Source Mapping')
    expect(importedMetadataTab).toBeDefined()
    await act(async () => {
      importedMetadataTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(metadataSection?.querySelector('.source-map-header h4')).toBeNull()
    expect(metadataSection?.querySelector('.source-map-header p')).toBeNull()
    expect(metadataSection?.textContent).not.toContain('View preserved metadata JSON')
    expect(metadataSection?.querySelector('.import-metadata-details')).toBeNull()
    expect(metadataSection?.querySelector('.metadata-json-pre')).toBeNull()
    // Metadata JSON opens on demand from Source rather than a center tab.
    expect(findCenterTab(container, 'Metadata JSON')).toBeUndefined()
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const metadataJsonLink = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-json-scope-bar button'))
      .find(button => button.textContent === 'Imported metadata JSON')
    expect(metadataJsonLink).toBeDefined()
    await act(async () => {
      metadataJsonLink?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const metadataJsonEditor = container.querySelector('.metadata-json-dialog .metadata-json-viewer textarea') as HTMLTextAreaElement | null
    expect(metadataJsonEditor).not.toBeNull()
    expect(metadataJsonEditor?.value).toContain('"source_script_name": "checkout.har"')
    expect(metadataJsonEditor?.value).toContain('"runtime_settings_parity"')
    expect(metadataJsonEditor?.dataset.lineNumbers).toBe('true')
    expect(metadataJsonEditor?.dataset.foldGutter).toBe('true')
    expect(metadataJsonEditor?.dataset.readOnly).toBe('true')
    const closeMetadataJsonButton = Array.from(container.querySelectorAll('.metadata-json-dialog button')).find(button => button.textContent === 'Close')
    await act(async () => {
      closeMetadataJsonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      importedMetadataTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).toContain('Source Mapping')
    expect(metadataSection?.classList.contains('editor-support-dialog')).toBe(false)
    expect(metadataSection?.getAttribute('role')).toBeNull()
    expect(container.querySelector('.support-dialog-import')).toBeNull()
    expect(metadataSection?.textContent).not.toContain('Parameter File Mappings')
    expect(container.querySelector('.imported-parameter-mappings-dialog')).toBeNull()
    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Datasets'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openMappingsButton = findButtonByText(container, 'Imported parameter files (1)')
    expect(openMappingsButton).toBeDefined()
    await act(async () => {
      openMappingsButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('LoginUsers.prm: LoginUser')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('column username')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('table Users.dat')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('Generated source: users')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('Open Mapped Data Source')

    // Correlation suggestions live in the Source Mapping companion panel. Drive the UI to
    // that panel explicitly so the assertions below do not depend on the active center tab left
    // over from a prior interaction.
    const correlationMetadataTab = findCenterTab(container, 'Source Mapping')
    expect(correlationMetadataTab).toBeDefined()
    await act(async () => {
      correlationMetadataTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const correlationSection = Array.from(
      container.querySelectorAll('#imported-metadata-section .import-correlation-section'),
    ).find(section => section.querySelector('h4')?.textContent?.trim() === 'Correlation Suggestions')
    expect(correlationSection).toBeDefined()
    expect(correlationSection?.textContent).toContain('Correlation Suggestions')
    expect(container.textContent).toContain('Correlation Suggestions')
    expect(container.textContent).toContain('session_id')
    expect(container.textContent).toContain('response via $.sessionId')
    expect(container.textContent).toContain('Found In')
    expect(container.textContent).toContain('Step 1: Login')
    expect(container.textContent).toContain('Used In')
    expect(container.textContent).toContain('Step 2: Complete Checkout')
    expect(container.textContent).toContain('abc123')
    expect(correlationSection?.querySelector('button[aria-label="Open source Step 1: Login for session_id"]')?.textContent?.trim()).toBe('Open source')
    expect(correlationSection?.querySelector('button[aria-label="Open use Step 2: Complete Checkout for session_id"]')?.textContent?.trim()).toBe('Open use')

    const sidebarActions = container.querySelectorAll('.action-item')
    expect(sidebarActions.length).toBeGreaterThan(1)
    await act(async () => {
      sidebarActions[1]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const scriptJsonTab = findCenterTab(container, 'DSL')
    expect(scriptJsonTab).toBeDefined()
    await act(async () => {
      scriptJsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-code-pane')?.textContent).toContain('actions[1]')
    expect(container.querySelector('#imported-metadata-section')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    expect(container.querySelector('.script-code-inline-inspector .action-editor-panel')).toBeNull()
    expect(container.querySelector('.json-source-map')).toBeNull()
    const activeSidebarAction = container.querySelector('.action-item.active') as HTMLDivElement | null
    expect(activeSidebarAction?.textContent).toContain('Complete Checkout')

    const mappingMetadataTab = findCenterTab(container, 'Source Mapping')
    expect(mappingMetadataTab).toBeDefined()
    await act(async () => {
      mappingMetadataTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(findCenterTab(container, 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Source Mapping')
    expect(container.querySelector('.editor-utility-sidebar')?.textContent).toContain('Source Mapping')
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    const workspaceGrid = container.querySelector('.actions-content-grid')
    const maximizeSourceMappingButton = Array.from(metadataSection?.querySelectorAll('.source-map-header button') || []).find(
      button => button.textContent?.trim() === 'Expand workspace',
    )
    expect(maximizeSourceMappingButton).toBeDefined()
    await act(async () => {
      maximizeSourceMappingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(workspaceGrid?.classList.contains('author-outline-collapsed')).toBe(true)
    expect(workspaceGrid?.classList.contains('author-right-sidebar-collapsed')).toBe(true)
    const restoreSourceMappingButton = Array.from(metadataSection?.querySelectorAll('.source-map-header button') || []).find(
      button => button.textContent?.trim() === 'Restore workspace',
    )
    expect(restoreSourceMappingButton?.getAttribute('aria-pressed')).toBe('true')
    await act(async () => {
      restoreSourceMappingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(workspaceGrid?.classList.contains('author-outline-collapsed')).toBe(false)
    expect(workspaceGrid?.classList.contains('author-right-sidebar-collapsed')).toBe(false)

    const restoredSidebarActions = container.querySelectorAll('.action-item')
    expect(restoredSidebarActions.length).toBeGreaterThan(1)
    await act(async () => {
      restoredSidebarActions[1]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findCenterTab(container, 'Action editor')?.getAttribute('aria-selected')).toBe('true')
    await act(async () => { findCenterTab(container, 'Source Mapping')?.click() })

    expect(findCenterTab(container, 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Source Mapping')
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    const activeMappingRow = container.querySelector('.source-map-table tbody tr.active') as HTMLTableRowElement | null
    expect(activeMappingRow?.dataset.mappingId).toBe('checkout-action')
    expect(activeMappingRow?.dataset.targetPath).toBe('actions[1]')

    const openDependentStepButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.getAttribute('aria-label') === 'Open use Step 2: Complete Checkout for session_id',
    )
    expect(openDependentStepButton).toBeTruthy()
    if (!openDependentStepButton) {
      return
    }

    await act(async () => {
      openDependentStepButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const activeAction = container.querySelector('.action-item.active') as HTMLDivElement | null
    expect(activeAction).not.toBeNull()
    expect(activeAction?.textContent).toContain('Complete Checkout')
    expect(container.querySelector('#imported-metadata-section')).not.toBeNull()

    expect(container.querySelector('.editor-header .editor-actions')?.textContent).not.toContain('Source Mapping')
    const reopenMetadataButton = findCenterTab(container, 'Source Mapping')
    expect(reopenMetadataButton).toBeTruthy()
    if (!reopenMetadataButton) {
      return
    }

    await act(async () => {
      reopenMetadataButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('#imported-metadata-section')).not.toBeNull()

    const openRunLogicSettingsButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.trim() === 'Open Run Logic Settings',
    )
    expect(openRunLogicSettingsButton).toBeTruthy()
    if (!openRunLogicSettingsButton) {
      return
    }

    await act(async () => {
      openRunLogicSettingsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The parity link opens the group holding run logic.
    expect(container.querySelector('[data-active-canonical-group]')?.getAttribute('data-active-canonical-group')).toBe('run_logic_pacing')
    expect(runtimeSectionText(container, 'runlogic')).toContain('Iterations')

    const openLoggingSettingsButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.trim() === 'Open Logging Settings',
    )
    expect(openLoggingSettingsButton).toBeTruthy()
    if (!openLoggingSettingsButton) {
      return
    }

    await act(async () => {
      openLoggingSettingsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Parameter substitution')

    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Datasets'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openMappingListButton = findButtonByText(container, 'Imported parameter files (1)')
    expect(openMappingListButton).toBeTruthy()
    if (!openMappingListButton) {
      return
    }

    await act(async () => {
      openMappingListButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const parameterMappingsDialog = container.querySelector('.imported-parameter-mappings-dialog')
    expect(parameterMappingsDialog?.textContent).toContain('LoginUsers.prm: LoginUser')
    expect(parameterMappingsDialog?.textContent).toContain('column username')
    expect(parameterMappingsDialog?.textContent).toContain('table Users.dat')
    expect(parameterMappingsDialog?.textContent).toContain('Generated source: users')

    const openMappedDataSourceButton = Array.from(parameterMappingsDialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Open Mapped Data Source',
    )
    expect(openMappedDataSourceButton).toBeTruthy()
    if (!openMappedDataSourceButton) {
      return
    }

    await act(async () => {
      openMappedDataSourceButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.imported-parameter-mappings-dialog')).toBeNull()
    expect(container.querySelector('.parameter-data-dialog')).not.toBeNull()
    expect(container.querySelector('nav[aria-label="Dataset selection"] button[aria-current="true"]')?.textContent).toContain('users')
    expect(container.querySelector('section[aria-label="Dataset users"]')).not.toBeNull()
    expect(container.querySelector('nav[aria-label="Parameter selection"]')?.textContent).toContain('username')
    const readButton = Array.from(container.querySelectorAll<HTMLButtonElement>('section[aria-label="Dataset users"] button')).find(
      button => button.textContent?.trim() === 'How this data is read',
    )
    expect(readButton).toBeTruthy()
    await act(async () => {
      readButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('[aria-label="Dataset parameter mappings"]')?.textContent).toContain('username')
    expect(container.textContent).toContain('users')
    expect(container.querySelector('section[aria-label="Dataset users"] .data-grid-table')).not.toBeNull()

    expect(Array.from(container.querySelectorAll('button')).some(button =>
      button.textContent?.trim() === 'Open In Parameter Data',
    )).toBe(false)
  })

  it('keeps an operator target edit focused when a selection frame is still pending', async () => {
    const focusScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Health check', target: '/health' },
      { ...initialScript.actions[0], name: 'Create order', method: 'POST', target: '/orders' },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={focusScript} projectId="project-1" />) })
    const frames = new Map<number, FrameRequestCallback>()
    let nextId = 0
    const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => {
      const id = ++nextId; frames.set(id, callback); return id
    })
    const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
    try {
      const select = container.querySelector<HTMLButtonElement>('[data-outline-select][data-tooltip="Create order"]')!
      select.focus()
      await act(async () => { select.click() })
      const target = container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="target"]')!
      expect(target.value).toBe('/orders')
      expect(container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="name"]')!.value).toBe('Create order')
      target.focus(); target.select()
      await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
      expect(document.activeElement).toBe(target)
      await act(async () => { changeInputValue(document.activeElement as HTMLInputElement, '') })
      expect(target.value).toBe('')
      expect(container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="name"]')!.value).toBe('Create order')
      expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('script.actions[1]')
    } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
  })

  it('lists replay-readiness problems in Author Problems and opens the action that uses a missing value', async () => {
    const readinessScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Health check', target: '/health' },
      { ...initialScript.actions[0], name: 'Store cart', method: 'POST', target: '/store/{{var.c_storeid}}/cart' },
    ] }
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={readinessScript} projectId="project-1" />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()
    expect(Array.from(container.querySelectorAll('button')).some(button => /^Author Problems \(/.test(button.textContent || ''))).toBe(false)
    // A warning alone does not turn the top bar's issue chip red.
    const issueChip = Array.from(container.querySelectorAll<HTMLButtonElement>('.topbar-meta-chip')).find(chip => chip.textContent?.trim() === '1 issue')!
    expect(issueChip?.dataset.tone).toBe('warning')
    // The Insights rail (Source's companion) counts and lists the same problem.
    await act(async () => { findCenterTab(container, 'DSL')?.click() })
    const rail = container.querySelector('.utility-problem-summary')?.closest('.utility-card')
    expect(rail?.querySelector('.utility-problem-summary')?.textContent).toContain('1 warning')
    expect(rail?.querySelector('.utility-list')?.textContent).toContain('Missing value: c_storeid')
    await act(async () => { issueChip.click() })
    const missing = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Missing value: c_storeid'))
    expect(missing).toBeTruthy()
    expect(missing!.textContent).toContain('replay sends the placeholder text')
    await act(async () => { missing!.click() })
    await flushReact()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('script.actions[1]')
  })

  it('lists a replay blocker ahead of earlier warnings, titled as the importer titles it', async () => {
    // A script-level authoring warning is found first; the replay blocker still leads.
    const orderScript: ScriptDefinition = { ...initialScript, config: { ...initialScript.config, http: { ...initialScript.config.http, auth: { type: 'bearer' } } }, actions: [
      { ...initialScript.actions[0], name: 'Store cart', method: 'POST', target: '/store/{{var.c_storeid}}/cart' },
      { ...initialScript.actions[0], name: 'Legacy socket', target: '/health', metadata: { execution_blocker: 'legacy_tls_replacement' } },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={orderScript} projectId="project-1" />) })
    await flushReact()
    const problems = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!
    await act(async () => { problems.click() })
    const titles = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy strong')).map(title => title.textContent)
    expect(titles.indexOf('Choose supported TLS settings')).toBe(0)
    expect(titles).toContain('Bearer authentication is enabled without a token value.')
    expect(titles).toContain('Missing value: c_storeid')
  })

  it('titles a value set too late as the import does, from the draft\'s own check and from the server\'s', async () => {
    // Store cart uses cart_id before Create cart extracts it.
    const lateScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Store cart', target: '/store/{{var.cart_id}}/cart', extractors: [] },
      { ...initialScript.actions[0], name: 'Create cart', target: '/cart', extractors: [{ name: 'cart_id', source: 'body', type: 'json_path', expression: '$.cart_id' }] },
      { ...initialScript.actions[0], name: 'Region', target: '/region/{{var.region}}', extractors: [] },
    ] }
    const authorProblems = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!
    const openProblems = async () => {
      await act(async () => { authorProblems().click() })
      return Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).map(button => button.textContent || '')
    }
    const closeProblems = async () => { await act(async () => { (document.querySelector('[role="dialog"] button[aria-label="Close"]') as HTMLButtonElement | null)?.click() }) }
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={lateScript} projectId="project-1" />) })
    await flushReact()

    // The draft's local check: a step sets cart_id, only after its use.
    let rows = await openProblems()
    expect(rows.find(row => row.includes('Check producer order: cart_id'))).toContain('so replay can send the placeholder text')
    expect(rows.some(row => row.includes('Missing value: cart_id'))).toBe(false)
    expect(rows.some(row => row.includes('Missing value: region'))).toBe(true)
    await closeProblems()

    // The server's check of the saved copy reports cart_id as refusing replay.
    apiMock.validateScript.mockResolvedValueOnce({
      script_id: 'script-1', valid: true, issues: [], warnings: [],
      preflight: {
        valid: false, action_count: 3, expected_action_count: 3, data_source_count: 0, parameter_count: 1,
        missing_variables: ['cart_id', 'region'], blocking_variables: ['cart_id'], placeholder_variables: ['region'], late_produced_variables: ['cart_id'],
        required_secrets: [], missing_secrets: [], issues: [], warnings: [], checks: [],
      },
    })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(apiMock.validateScript).toHaveBeenCalledWith('script-1')
    rows = await openProblems()
    expect(rows.find(row => row.includes('Check producer order: cart_id'))).toContain('and replay refuses to run without it')
    expect(rows.some(row => row.includes('Unresolved value: cart_id') || row.includes('Missing value: cart_id'))).toBe(false)
    expect(rows.some(row => row.includes('Missing value: region'))).toBe(true)
  })

  it('lets the latest problem repair focus its target without an earlier selection focus taking ownership', async () => {
    const focusScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Health check', target: '' },
      { ...initialScript.actions[0], name: 'Create order', method: 'POST', target: '/orders' },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={focusScript} projectId="project-1" />) })
    const problems = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!
    await act(async () => { problems.click() })
    const repair = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Action target is required'))!
    expect(repair).toBeDefined()
    const frames = new Map<number, FrameRequestCallback>()
    let nextId = 0
    const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => {
      const id = ++nextId; frames.set(id, callback); return id
    })
    const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
    try {
      repair.focus()
      await act(async () => { repair.click() })
      await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
      const target = container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="target"]')!
      expect(document.activeElement).toBe(target)
      expect(target.value).toBe('')
      expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('script.actions[0]')
    } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
  })

  it('never lets pending repair or selection frames interrupt a newer action and operator field', async () => {
    const focusScript: ScriptDefinition = { ...initialScript, actions: [
      { ...initialScript.actions[0], name: 'Health check', target: '' },
      { ...initialScript.actions[0], name: 'Create order', method: 'POST', target: '/orders' },
    ] }
    await act(async () => { root.render(<ScriptEditor initialScript={focusScript} projectId="project-1" />) })
    const problems = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!
    await act(async () => { problems.click() })
    const repair = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Action target is required'))!
    const frames = new Map<number, FrameRequestCallback>()
    let nextId = 0
    const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => {
      const id = ++nextId; frames.set(id, callback); return id
    })
    const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
    try {
      repair.focus()
      await act(async () => { repair.click() })
      const select = container.querySelector<HTMLButtonElement>('[data-outline-select][data-tooltip="Create order"]')!
      select.focus()
      await act(async () => { select.click() })
      const target = container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="target"]')!
      target.focus()
      const focusEvents: Element[] = []
      const recordFocus = (event: FocusEvent) => { focusEvents.push(event.target as Element) }
      document.addEventListener('focusin', recordFocus)
      try {
        await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
        expect(document.activeElement).toBe(target)
        expect(focusEvents).toEqual([])
        expect(target.value).toBe('/orders')
      } finally { document.removeEventListener('focusin', recordFocus) }
    } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
  })

  it('preselects the requested action when a draft opens with a focus hint', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        initialScript.actions[0],
        {
          name: 'Submit Order',
          type: 'request',
          method: 'POST',
          target: '/checkout',
          headers: {
            'Content-Type': 'application/json',
          },
          body: '{"cart_id":"demo"}',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={focusedScript} initialFocusedActionName="Submit Order" />)
    })

    const activeAction = container.querySelector('.action-item.active') as HTMLDivElement | null
    expect(activeAction).not.toBeNull()
    expect(activeAction?.textContent).toContain('Submit Order')
  })

  it('opens the runtime panel when a draft opens with a runtime focus hint', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialFocusedSection="runtime" />)
    })

    expect(container.querySelector('#runtime-settings-active-heading')?.textContent).toBe('Target & identity')
    expect(container.querySelector('[data-testid="runtime-settings-canonical-groups"]')).toBeTruthy()
  })

  it('opens the requested runtime area when a draft opens with a runtime area focus hint', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialFocusedRuntimeArea="Logging" />)
    })

    expect(container.textContent).toContain('Parameter substitution')
  })

  it('opens parameter data when a draft opens with a parameter-data focus hint', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialFocusedSection="parameter-data" />)
    })

    expect(container.querySelector('.parameter-data-dialog')).not.toBeNull()
    expect(container.textContent).toContain('Parameters')
    expect(container.textContent).not.toContain('Named Parameters')
    expect(container.querySelector('.parameter-workspace-nav')?.textContent).toContain('COUNTER')
    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('session_id')
    expect((container.querySelector('.parameter-data-dialog input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('session_id')
  })

  it('groups parameters by type and shows the selected file parameter data source', async () => {
    const sourceGroupedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'bbclink01',
          type: 'file',
          update: 'each_iteration',
          selection: 'random',
          on_exhaustion: 'wrap',
          data_source: 'bbclinks',
          column: 'URL',
        },
        {
          name: 'bbclink02',
          type: 'file',
          update: 'each_iteration',
          selection: 'random',
          on_exhaustion: 'wrap',
          data_source: 'bbclinks',
          column: 'Label',
        },
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
      data_sources: [
        {
          name: 'bbclinks',
          type: 'dat',
          path: 'BBCRandomLinks.dat',
          strategy: 'random',
          first_row_header: true,
          inline_data: 'URL,Label\nhttps://bbc.example/a,BBC A',
        },
        {
          name: 'users',
          type: 'csv',
          path: 'users.csv',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'username\nalice',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={sourceGroupedScript} initialFocusedSection="parameter-data" />)
    })

    const nav = container.querySelector('.parameter-workspace-nav') as HTMLElement | null
    expect(nav?.textContent).toContain('FILE')
    expect(nav?.textContent).toContain('bbclink01')
    expect(nav?.textContent).toContain('bbclink02')
    expect(nav?.textContent).toContain('username')
    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('bbclink01')
    await activateParameterDataTab(container)
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toContain('https://bbc.example/a')
    const selectedDataView = container.querySelector('.parameter-data-selected-view') as HTMLDivElement | null
    expect(selectedDataView?.textContent).toContain('Shared dataset: bbclinks. Edits affect 2 parameters.')
    expect(selectedDataView?.textContent).toContain('Label')
    expect(Array.from(selectedDataView?.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input') || []).map(input => (input as HTMLInputElement).value)).toEqual([
      'https://bbc.example/a',
      'BBC A',
    ])
    expect(selectedDataView?.textContent).not.toContain('users.csv')
    expect(selectedDataView?.textContent).not.toContain('alice')

    await activateParameterInfoTab(container)
    expect(container.querySelector('.parameter-info-panel select[aria-label="Type for bbclink01"]')).toBeNull()
    const readonlyFileType = container.querySelector('.parameter-info-panel .parameter-type-readonly[aria-label="Type for bbclink01: File"]')
    expect(readonlyFileType).not.toBeNull()
    expect(readonlyFileType?.textContent).toContain('file')
    const columnSelect = container.querySelector('.parameter-info-panel select[aria-label="Column for bbclink01"]') as HTMLSelectElement | null
    expect(columnSelect?.value).toBe('URL')
    const selectValueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      selectValueSetter?.call(columnSelect, 'Label')
      columnSelect?.dispatchEvent(new Event('input', { bubbles: true }))
      columnSelect?.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect((container.querySelector('.parameter-info-panel select[aria-label="Column for bbclink01"]') as HTMLSelectElement | null)?.value).toBe('Label')
    const usernameItem = Array.from(container.querySelectorAll('nav[aria-label="Parameter selection"] button')).find(item => item.textContent?.includes('username'))
    expect(usernameItem).toBeDefined()
    await act(async () => {
      usernameItem?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('username')
    expect((container.querySelector('.parameter-info-panel select[aria-label="Data source for username"]') as HTMLSelectElement | null)?.value).toBe('users')
  })

  it('summarizes record counts and edits behavior in the parameter information panel', async () => {
    const statsScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'city',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'cities',
          column: 'city',
        },
        {
          name: 'market',
          type: 'file',
          update: 'each_iteration',
          selection: 'random',
          on_exhaustion: 'wrap',
          data_source: 'cities',
          column: 'market',
        },
      ],
      data_sources: [
        {
          name: 'cities',
          type: 'csv',
          path: 'cities.csv',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'city,market\nParis,FR\nLyon,FR\nParis,FR',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={statsScript} initialFocusedSection="parameter-data" />)
    })

    const infoPanel = container.querySelector('.parameter-info-panel') as HTMLDivElement | null
    expect(infoPanel).not.toBeNull()
    expect(infoPanel?.querySelector('input[aria-label="Parameter name"]')).not.toBeNull()
    expect(infoPanel?.textContent).toContain('Identity')
    expect(infoPanel?.textContent).toContain('Values and selection')
    expect(infoPanel?.textContent).toContain('Allocation')
    expect(infoPanel?.textContent).toContain('Open the dataset')
    expect(infoPanel?.querySelectorAll('.parameter-form-field .parameter-info-help')).toHaveLength(0)
    expect(container.querySelector('.parameter-workspace-detail .editor-dialog-header')).toBeNull()
    expect(container.querySelector('.parameter-header-stats')).toBeNull()
    expect(findButtonByText(container, 'View rows →')).toBeUndefined()
    expect(container.querySelector('nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('city')
    expect(container.querySelector('nav[aria-label="Dataset selection"]')?.textContent).toContain('3 rows · 2 cols')

    const selectValueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    const cadence = container.querySelector('select[aria-label="Update cadence for city"]') as HTMLSelectElement | null
    expect(cadence?.value).toBe('each_iteration')
    await act(async () => {
      selectValueSetter?.call(cadence, 'once')
      cadence?.dispatchEvent(new Event('input', { bubbles: true }))
      cadence?.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect((container.querySelector('select[aria-label="Update cadence for city"]') as HTMLSelectElement | null)?.value).toBe('once')

    const strategy = container.querySelector('select[aria-label="Selection for city"]') as HTMLSelectElement | null
    expect(strategy?.value).toBe('sequential')
    await act(async () => {
      selectValueSetter?.call(strategy, 'unique')
      strategy?.dispatchEvent(new Event('input', { bubbles: true }))
      strategy?.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect((container.querySelector('select[aria-label="Selection for city"]') as HTMLSelectElement | null)?.value).toBe('unique')

    const linkedStrategy = container.querySelector('select[aria-label="Selection for city"]') as HTMLSelectElement | null
    expect(Array.from(linkedStrategy?.options || []).map(option => option.textContent)).toContain('Same row as parameter')
    await act(async () => {
      selectValueSetter?.call(linkedStrategy, 'same_line_as')
      linkedStrategy?.dispatchEvent(new Event('input', { bubbles: true }))
      linkedStrategy?.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect((container.querySelector('select[aria-label="Selection for city"]') as HTMLSelectElement | null)?.value).toBe('same_line_as')
    const sameRowSelect = container.querySelector('select[aria-label="Same row as for city"]') as HTMLSelectElement | null
    expect(sameRowSelect?.value).toBe('market')

    const exhaustion = container.querySelector('select[aria-label="On exhaustion for city"]') as HTMLSelectElement | null
    expect(Array.from(exhaustion?.options || []).map(option => option.textContent)).toContain('Continue with last row')
    await act(async () => {
      selectValueSetter?.call(exhaustion, 'last')
      exhaustion?.dispatchEvent(new Event('input', { bubbles: true }))
      exhaustion?.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect((container.querySelector('select[aria-label="On exhaustion for city"]') as HTMLSelectElement | null)?.value).toBe('last')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    const createCalls = apiMock.createScript.mock.calls
    const savedScript = createCalls[createCalls.length - 1]?.[0] as ScriptDefinition
    const savedCityParameter = savedScript.parameters?.find(parameter => parameter.name === 'city')
    expect(savedCityParameter).toMatchObject({
      same_line_as: 'market',
      on_exhaustion: 'last',
    })
    expect(savedScript.data_sources?.[0]?.strategy).toBe('sequential')

    // The data table lives under the Data tab: it keeps its display options
    // but drops the old source-metadata header row.
    await activateParameterDataTab(container)
    const activeDataPanel = container.querySelector('.parameter-detail-data:not([hidden])') as HTMLDivElement | null
    expect(activeDataPanel?.textContent).not.toContain('File Type')
    expect(activeDataPanel?.textContent).not.toContain('Delimiter')
    expect(activeDataPanel?.textContent).not.toContain('First row is header')
    const dataView = container.querySelector('.parameter-data-selected-view') as HTMLDivElement | null
    expect(dataView?.querySelector('table.data-grid-table')).not.toBeNull()
    expect(Array.from(dataView?.querySelectorAll('button') || []).some(button => button.textContent?.trim() === 'Raw mode')).toBe(true)
    expect(dataView?.querySelector('input[placeholder="/absolute/path/to/data.csv (optional when inline data is used)"]')).toBeNull()
  })

  it('marks path-backed parameter data statistics and preview as unavailable', async () => {
    const pathBackedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [{
        name: 'username',
        type: 'file',
        update: 'each_iteration',
        selection: 'sequential',
        on_exhaustion: 'wrap',
        data_source: 'users',
        column: 'username',
      }],
      data_sources: [{
        name: 'users',
        type: 'csv',
        path: 'fixtures/users.csv',
        strategy: 'sequential',
        first_row_header: true,
        columns: ['username'],
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={pathBackedScript} initialFocusedSection="parameter-data" />)
    })

    expect(container.querySelector('.parameter-info-stats-table')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail .editor-dialog-header')).toBeNull()
    expect(container.querySelector('.parameter-header-stats')).toBeNull()
    expect(container.querySelector('nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('users')
    expect(container.querySelector('.parameter-info-panel')?.textContent).toContain('belong to the dataset users')

    await activateParameterDataTab(container)
    expect(container.querySelector('.parameter-detail-data')?.textContent).toContain('Data lives in fixtures/users.csv; contents are not available for preview.')
    expect(container.querySelector('.parameter-detail-data')?.textContent).not.toContain('Column does not match this file')
    expect(container.querySelector('.parameter-data-selected-view')).toBeNull()
  })

  it('splits the parameter detail into Settings and Data tabs', async () => {
    const tabScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        { name: 'city', type: 'file', update: 'each_iteration', selection: 'sequential', on_exhaustion: 'wrap', data_source: 'cities', column: 'city' },
        { name: 'visit_no', type: 'counter', update: 'each_iteration', start: 1, step: 1 },
      ],
      data_sources: [
        { name: 'cities', type: 'csv', path: 'cities.csv', strategy: 'sequential', first_row_header: true, inline_data: 'city\nParis\nLyon' },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={tabScript} initialFocusedSection="parameter-data" />)
    })

    const tabLabels = () => Array.from(container.querySelectorAll('.parameter-detail-tabs [role="tab"]')).map(tab => tab.textContent?.trim())
    const tab = (label: string) => Array.from(container.querySelectorAll('.parameter-detail-tabs [role="tab"]')).find(t => t.textContent?.trim() === label) as HTMLButtonElement | undefined
    const infoSection = () => container.querySelector('.parameter-detail-info')
    const dataSection = () => container.querySelector('.parameter-detail-data')

    // Data-backed parameter exposes both tabs; Settings is selected by default.
    expect(tabLabels()).toEqual(['Settings', 'Data', 'Usage'])
    expect(tab('Settings')?.getAttribute('aria-selected')).toBe('true')
    expect(infoSection()?.hasAttribute('hidden')).toBe(false)
    expect(dataSection()?.hasAttribute('hidden')).toBe(true)
    expect(container.querySelector('.parameter-info-panel')).not.toBeNull()

    // Switching to Data reveals the data table and hides the information panel.
    await activateParameterDataTab(container)
    expect(tab('Data')?.getAttribute('aria-selected')).toBe('true')
    expect(infoSection()?.hasAttribute('hidden')).toBe(true)
    expect(dataSection()?.hasAttribute('hidden')).toBe(false)
    expect(container.querySelector('.parameter-detail-data .parameter-data-selected-view table.data-grid-table')).not.toBeNull()

    // Switching back to Settings restores the info panel.
    await activateParameterInfoTab(container)
    expect(tab('Settings')?.getAttribute('aria-selected')).toBe('true')
    expect(infoSection()?.hasAttribute('hidden')).toBe(false)
    expect(dataSection()?.hasAttribute('hidden')).toBe(true)

    // Generated parameters retain Settings and Usage without a dataset tab.
    const counterItem = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-nav button')).find(item => item.textContent?.includes('visit_no'))
    expect(counterItem).toBeDefined()
    await act(async () => {
      counterItem?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(tabLabels()).toEqual(['Settings', 'Usage'])
    expect(container.querySelector('.parameter-detail-tabs')).not.toBeNull()
    expect(infoSection()?.hasAttribute('hidden')).toBe(false)
    expect(container.querySelector('.parameter-detail-data')).toBeNull()
  })

  it('merges csv and dat parameter source files into a common source file', async () => {
    const sourceMergeScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'UserName',
        },
        {
          name: 'password',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'passwords',
          column: 'Password',
        },
        {
          name: 'iteration',
          type: 'current_iteration',
          update: 'each_iteration',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: 'Users.csv',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'UserName\nalice\nbob',
        },
        {
          name: 'passwords',
          type: 'dat',
          path: 'Passwords.dat',
          strategy: 'sequential',
          delimiter: 'comma',
          first_row_header: true,
          inline_data: 'Password\na-pass\nb-pass',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={sourceMergeScript} initialFocusedSection="parameter-data" />)
    })

    expect(container.querySelector('.editor-utility-sidebar .side-panel')).toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Datasets'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const parameterDialog = container.querySelector('.parameter-data-dialog') as HTMLDivElement | null
    const mergeButton = Array.from(parameterDialog?.querySelectorAll('button') || []).find(button =>
      button.textContent?.trim() === 'Merge compatible sources',
    ) as HTMLButtonElement | undefined
    expect(mergeButton).toBeDefined()
    expect(mergeButton?.disabled).toBe(false)

    await act(async () => {
      mergeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Merged 2 parameter source files into merged_parameters.')
    expect(container.textContent).toContain('Save Script to make this file change persist.')
    expect(parameterDialog?.textContent).toContain('merged_parameters')
    expect(parameterDialog?.textContent).not.toContain('Users.csv')
    expect(parameterDialog?.textContent).not.toContain('Passwords.dat')
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Parameters'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const nav = container.querySelector('.parameter-workspace-nav')
    expect(nav?.textContent).toContain('FILE')
    expect(nav?.textContent).toContain('username')
    expect(nav?.textContent).toContain('iteration')
    expect(parameterDialog?.querySelector('select[aria-label="Type for username"]')).toBeNull()
    expect(parameterDialog?.querySelector('.parameter-type-readonly[aria-label="Type for username: File"]')?.textContent).toContain('file')
    await activateParameterDataTab(container)
    const selectedDataView = container.querySelector('.parameter-data-selected-view') as HTMLDivElement | null
    expect(selectedDataView?.textContent).toContain('Shared dataset: merged_parameters. Edits affect 2 parameters.')
    expect(selectedDataView?.textContent).toContain('username')
    expect(selectedDataView?.textContent).toContain('password')
    expect(Array.from(selectedDataView?.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input') || []).map(input => (input as HTMLInputElement).value)).toEqual([
      'alice',
      'a-pass',
      'bob',
      'b-pass',
    ])
  })

  it('omits the center remove row from the selected parameter detail', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialFocusedSection="parameter-data" />)
    })

    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('session_id')
    const removeButton = Array.from(container.querySelectorAll('.parameter-data-dialog button')).find(button =>
      button.textContent?.trim() === 'Remove',
    )
    expect(removeButton).toBeUndefined()
    expect(container.querySelector('.parameter-workspace-detail .editor-dialog-header')).toBeNull()
    expect(container.querySelector('.parameter-workspace-detail')?.textContent).not.toContain('Parameter: session_id')
    expect((container.querySelector('.parameter-data-dialog input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('session_id')
    const toolbarActionLabels = Array.from(container.querySelectorAll('.parameter-workspace-toolbar .parameter-workspace-actions button'))
      .map(button => button.textContent?.trim())
    expect(toolbarActionLabels).toEqual(expect.arrayContaining(['+ Add parameter', 'Delete parameter']))
    expect(toolbarActionLabels.indexOf('Delete parameter')).toBe(toolbarActionLabels.indexOf('+ Add parameter') + 1)
  })

  it('keeps the current parameter selected when its data source changes', async () => {
    const mappedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'value' },
        { name: 'password', type: 'file', data_source: 'passwords', column: 'value' },
      ],
      data_sources: [
        { name: 'users', type: 'csv', inline_data: 'value\nalice', first_row_header: true, strategy: 'sequential' },
        { name: 'passwords', type: 'csv', inline_data: 'value\nsecret', first_row_header: true, strategy: 'sequential' },
      ],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={mappedScript} initialFocusedSection="parameter-data" />)
    })
    const sourceSelect = container.querySelector('select[aria-label="Data source for username"]') as HTMLSelectElement

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!
      setter.call(sourceSelect, 'passwords')
      sourceSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.querySelector('.parameter-workspace-nav button[aria-current="true"]')?.textContent).toContain('username')
    expect((container.querySelector('select[aria-label="Data source for username"]') as HTMLSelectElement)?.value).toBe('passwords')
    expect((container.querySelector('.parameter-data-dialog input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('username')
  })

  it('opens the requested data source when a draft opens with a data source focus hint', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: 'Users.dat',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'username\nalice\nbob',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={focusedScript} initialFocusedDataSourceName="users" />)
    })

    expect(container.querySelector('.parameter-data-dialog')).not.toBeNull()
    expect(container.querySelector('nav[aria-label="Dataset selection"] button[aria-current="true"]')?.textContent).toContain('users')
    expect(container.querySelector('section[aria-label="Dataset users"]')).not.toBeNull()
    expect(container.querySelector('section[aria-label="Dataset users"] .data-grid-table')).not.toBeNull()
    expect(container.textContent).toContain('Users.dat')
    expect(container.textContent).toContain('2 rows · 1 column · Auto: Comma')
    const columnNameInput = container.querySelector('.data-grid-head input[aria-label^="Column 1 name"]') as HTMLInputElement | null
    expect(columnNameInput?.value).toBe('username')
    expect(columnNameInput?.getAttribute('aria-label')).toBe('Column 1 name for users')
    const firstRow = container.querySelector('.data-grid-table tbody tr[data-grid-row]')
    expect(firstRow?.querySelector('th.data-grid-number')?.textContent?.trim()).toBe('1')
    expect(firstRow?.querySelector('td.data-grid-actions button')?.getAttribute('aria-label')).toBe('Remove row 1')
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => input.getAttribute('aria-label'))).toEqual([
      'Row 1, username for users',
      'Row 2, username for users',
    ])
    expect((container.querySelector('select[aria-label="Delimiter for users"]') as HTMLSelectElement | null)?.value).toBe('auto')
  })

  it('saves a focused parameter-grid edit in the exact keyboard-save snapshot and keeps it undoable', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [{
        name: 'username',
        type: 'file',
        data_source: 'users',
        column: 'username',
      }],
      data_sources: [{
        name: 'users',
        type: 'csv',
        strategy: 'sequential',
        first_row_header: true,
        inline_data: 'username\nalice\nbob',
      }],
    }

    await act(async () => {
      root.render(
        <KeyboardShortcutProvider>
          <ScriptEditor
            initialScript={focusedScript}
            initialFocusedDataSourceName="users"
            projectId="project-1"
          />
        </KeyboardShortcutProvider>,
      )
    })
    await flushReact()

    const cell = container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')
    expect(cell).toBeTruthy()
    if (!cell) return

    await act(async () => {
      cell.focus()
      changeInputValue(cell, 'alice-updated')
    })
    await flushReact()

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton?.disabled).toBe(false)
    expect(apiMock.createScript).not.toHaveBeenCalled()

    await act(async () => {
      cell.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    const savedDraft = apiMock.createScript.mock.calls[0][0] as ScriptDefinition
    expect(savedDraft.data_sources?.[0]?.inline_data).toBe('username\nalice-updated\nbob')
    expect(container.textContent).toContain('Script saved successfully!')

    await act(async () => {
      cell.blur()
      findButtonByText(container, 'Undo')?.click()
    })
    await flushReact()
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')?.value).toBe('alice')
  })

  it('auto-detects tab data and lets the focused data source override delimiters for the grid preview', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          delimiter: 'auto',
          first_row_header: true,
          inline_data: 'username\tpassword\nalice\tsecret\nbob\thunter2',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={focusedScript} initialFocusedDataSourceName="users" />)
    })

    expect(container.querySelector('.parameter-data-dialog')).not.toBeNull()
    expect(container.textContent).toContain('2 rows · 2 columns · Auto: Tab')
    expect((container.querySelector('.data-grid-head input[aria-label^="Column 1 name"]') as HTMLInputElement | null)?.value).toBe('username')
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual(['alice', 'secret', 'bob', 'hunter2'])
    expect((container.querySelector('select[aria-label="Delimiter for users"]') as HTMLSelectElement | null)?.value).toBe('auto')
    expect(container.querySelector('.parameter-delimiter-toggle')).toBeNull()

    const rawModeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Raw mode') as HTMLButtonElement | undefined
    expect(rawModeButton).toBeDefined()
    await act(async () => {
      rawModeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const reveal = container.querySelector('input[aria-label="Reveal sensitive columns"]') as HTMLInputElement
    await act(async () => { reveal.click() })
    const rawData = container.querySelector('textarea[aria-label="Raw data for users"]') as HTMLTextAreaElement | null
    expect(rawData?.value).toBe('username\tpassword\nalice\tsecret\nbob\thunter2')
    const textAreaValueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
    await act(async () => {
      textAreaValueSetter?.call(rawData, 'username\tpassword\nanna\tapass\nben\tbpass')
      rawData?.dispatchEvent(new Event('input', { bubbles: true }))
      rawData?.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await act(async () => { findButtonByText(container, 'Review raw changes')?.click() })
    await act(async () => { findButtonByText(document.body, 'Apply dataset change')?.click() })
    const gridModeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Grid mode') as HTMLButtonElement | undefined
    expect(gridModeButton).toBeDefined()
    await act(async () => {
      gridModeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual(['anna', 'apass', 'ben', 'bpass'])

    const delimiterSelect = container.querySelector('select[aria-label="Delimiter for users"]') as HTMLSelectElement | null
    expect(delimiterSelect).toBeTruthy()
    if (!delimiterSelect) {
      return
    }
    const selectValueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set

    await act(async () => {
      selectValueSetter?.call(delimiterSelect, 'comma')
      delimiterSelect.dispatchEvent(new Event('input', { bubbles: true }))
      delimiterSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(document.body.textContent).toContain('Remap these references')
    expect(findButtonByText(document.body, 'Apply dataset change')?.disabled).toBe(true)
    await act(async () => { findButtonByText(document.body, 'Cancel')?.click() })
    expect(container.textContent).toContain('2 rows · 2 columns · Auto: Tab')
    expect((container.querySelector('select[aria-label="Delimiter for users"]') as HTMLSelectElement | null)?.value).toBe('auto')
  })

  it('sorts focused data source rows by a selected grid column', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          delimiter: ',',
          first_row_header: true,
          inline_data: 'username,password\nbob,bpass\nalice,apass\ncarol,cpass',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={focusedScript} initialFocusedDataSourceName="users" />)
    })

    const ascendingSort = container.querySelector('button[aria-label="Sort username ascending"]')
    expect(ascendingSort).not.toBeNull()

    await act(async () => {
      ascendingSort?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.data-grid-table thead th[aria-sort="ascending"]')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual([
      'alice',
      'apass',
      'bob',
      'bpass',
      'carol',
      'cpass',
    ])

    const descendingSort = container.querySelector('button[aria-label="Sort username descending"]')
    expect(descendingSort).not.toBeNull()

    await act(async () => {
      descendingSort?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.data-grid-table thead th[aria-sort="descending"]')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual([
      'carol',
      'cpass',
      'bob',
      'bpass',
      'alice',
      'apass',
    ])

    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(focusedScript.data_sources?.[0]?.inline_data).toBe('username,password\nbob,bpass\nalice,apass\ncarol,cpass')
  })

  it('filters focused data source rows by search text and selected column', async () => {
    const focusedScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        {
          name: 'username',
          type: 'file',
          update: 'each_iteration',
          selection: 'sequential',
          on_exhaustion: 'wrap',
          data_source: 'users',
          column: 'username',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          delimiter: ',',
          first_row_header: true,
          inline_data: 'username,password\nbob,bpass\nalice,apass\ncarol,cpass',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={focusedScript} initialFocusedDataSourceName="users" />)
    })

    const searchInput = container.querySelector('input[aria-label="Search rows for users"]') as HTMLInputElement | null
    const columnSelect = container.querySelector('select[aria-label="Filter column for users"]') as HTMLSelectElement | null
    expect(searchInput).toBeTruthy()
    expect(columnSelect).toBeTruthy()
    if (!searchInput || !columnSelect) {
      return
    }
    const inputValueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    const selectValueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set

    await act(async () => {
      inputValueSetter?.call(searchInput, 'bob')
      searchInput.dispatchEvent(new Event('input', { bubbles: true }))
      searchInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('1/3 rows')
    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual([
      'bob',
      'bpass',
    ])
    expect(container.querySelector('.data-grid-table tbody tr[data-grid-row] th.data-grid-number')?.textContent?.trim()).toBe('1')
    expect(Array.from(columnSelect.options).map(option => option.textContent)).toEqual(['All columns', 'username', 'password'])

    await act(async () => {
      selectValueSetter?.call(columnSelect, '0')
      columnSelect.dispatchEvent(new Event('input', { bubbles: true }))
      columnSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual([
      'bob',
      'bpass',
    ])

    await act(async () => {
      inputValueSetter?.call(searchInput, 'alice')
      searchInput.dispatchEvent(new Event('input', { bubbles: true }))
      searchInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(Array.from(container.querySelectorAll('.data-grid-table tbody tr[data-grid-row] input')).map(input => (input as HTMLInputElement).value)).toEqual([
      'alice',
      'apass',
    ])
    expect(container.querySelector('.data-grid-table tbody tr[data-grid-row] th.data-grid-number')?.textContent?.trim()).toBe('2')
  })

  it('debugs the resolved draft with an unblurred data cell rather than an earlier copy', async () => {
    const pair = authoringFixture({ ...initialScript, parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }], data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' }] })
    await act(async () => { root.render(<KeyboardShortcutProvider><ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialFocusedDataSourceName="users" projectId="project-1" /></KeyboardShortcutProvider>) })
    const cell = container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')!
    await act(async () => { cell.focus(); changeInputValue(cell, 'pending-cell') })
    await act(async () => {
      findOpenDebuggerButton(container)!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await act(async () => {
      findDebuggerRunButton(container)!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    // A stored script's debug session runs the editor's current draft.
    expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    const [scriptId, request] = apiMock.startScriptDebugSession.mock.calls[0]
    expect(scriptId).toBe('script-1')
    expect(request.script.data_sources[0].inline_data).toContain('pending-cell')
    expect(request.script.data_sources[0].inline_data).not.toContain('alice')
  })

  it('includes the active project id in draft replay payloads', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')?.className).toContain('open')
    expect(apiMock.startDraftScriptDebugSession).not.toHaveBeenCalled()

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledWith(expect.objectContaining({
      script: expect.objectContaining({ project_id: 'project-1' }),
    }))
  })

  it('keeps the debugger shell scoped to the Debug workspace after a session exists', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')).toBeNull()
    expect(container.querySelector('.actions-sidebar')?.textContent).not.toContain('Debug Session')

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) {
      return
    }

    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debuggerShell = container.querySelector('[aria-label="Script Debugger"]')
    expect(debuggerShell).not.toBeNull()
    expect(debuggerShell?.className).toContain('open')
    expect(debuggerShell?.querySelector('[aria-label="Debugger controls"]')).toBeNull()
    expect(container.querySelectorAll('button[data-tooltip="Run Replay"]')).toHaveLength(1)
    expect(container.querySelectorAll('button[data-tooltip="Step to next action"]')).toHaveLength(1)
    expect(container.querySelectorAll('button[data-tooltip="Stop debugger"]')).toHaveLength(1)
    expect(container.querySelectorAll('button[data-tooltip="Session overrides"]')).toHaveLength(1)

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('.script-ide-tabs button[data-debug-status="Passed"]')).not.toBeNull()

    const authorTab = findWorkspaceTab(container, 'Author')
    expect(authorTab).toBeTruthy()
    if (!authorTab) {
      return
    }

    await act(async () => {
      authorTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')).toBeNull()
    expect(container.querySelector('[aria-label="Authoring workspace"]')).not.toBeNull()
  })

  it('runs from Author by switching into the Debug workspace', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    expect(container.querySelector('[aria-label="Script Debugger"]')).toBeNull()
    expect(apiMock.startDraftScriptDebugSession).not.toHaveBeenCalled()
    expect(findButtonByTitle(container, 'Step to next action')).toBeUndefined()
    expect(findButtonByTitle(container, 'Stop debugger')).toBeUndefined()
    expect(findButtonByTitle(container, 'Session overrides')).toBeUndefined()

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[aria-label="Script Debugger"]')?.className).toContain('open')
    expect(container.querySelector('[aria-label="Authoring workspace"]')).toBeNull()
  })

  it.each(['script', 'project'])('clears isolated sandbox inputs when switching %s scope', async scope => {
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => findOpenDebuggerButton(container)!.click())
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-controls="debug-session-options"]')!.click())
    const seedText = JSON.stringify([{ alias: 'work', columns: ['id'], rows: [{ values: { id: 'private-seed' } }] }])
    const input = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Sandbox seeds (JSON)"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(input, seedText)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Sandbox seeds (JSON)"]')?.value).toBe(seedText)
    await act(async () => root.render(<ScriptEditor scriptId={scope === 'script' ? 'script-2' : 'script-1'} initialScript={initialScript} projectId={scope === 'project' ? 'project-2' : 'project-1'} />))
    expect(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Sandbox seeds (JSON)"]')?.value).toBe('')
  })

  it('starts paused and enables stepping when step-through mode is selected', async () => {
    const pausedSession = debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      success: true,
      events: [],
    }, {
      ...unavailableRuntimeMetadata('debug-session-1', 'paused', '1'),
      status: 'paused',
      current_event_index: -1,
      current_action: {
        phase: 'action',
        action_index: 0,
        event_index: 0,
        action_name: 'Get Products',
        action_type: 'GET',
        method: 'GET',
        target: '/api/products',
      },
    })
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(pausedSession)
    // The session stays paused until it is stepped.
    apiMock.getScriptDebugSession.mockResolvedValue({ session: pausedSession.session })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    // Step through is a session override, behind the debugger's options button.
    const sessionOptions = container.querySelector<HTMLButtonElement>('button[aria-controls="debug-session-options"]')
    expect(sessionOptions).toBeTruthy()
    if (!sessionOptions) return
    await act(async () => {
      sessionOptions.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    const stepThroughLabel = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Step through'))
    const stepThroughCheckbox = stepThroughLabel?.querySelector('input[type="checkbox"]') as HTMLInputElement | null
    expect(stepThroughCheckbox).toBeTruthy()
    if (!stepThroughCheckbox) {
      return
    }

    await act(async () => {
      stepThroughCheckbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const startStepThroughButton = findDebuggerRunButton(container, 'Start Step Through')
    expect(startStepThroughButton).toBeTruthy()
    if (!startStepThroughButton) {
      return
    }

    await act(async () => {
      startStepThroughButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledWith(expect.objectContaining({
      start_paused: true,
      breakpoints: [],
      script: expect.objectContaining({ project_id: 'project-1' }),
    }))
    expect(container.querySelector('.debugger-center')).not.toBeNull()
    expect(container.querySelector('.debugger-request-body')?.textContent).toContain('Get Products')

    const stepButton = findButtonByTitle(container, 'Step to next action') as HTMLButtonElement | undefined
    expect(stepButton).toBeTruthy()
    expect(stepButton?.disabled).toBe(false)
    if (!stepButton) {
      return
    }

    await act(async () => {
      stepButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.stepScriptDebugSession).toHaveBeenCalledWith('debug-session-1', 'into')
  })

  it('sets debugger breakpoints from the popup and action list', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debuggerBreakpointButton = container.querySelector('.script-ide-debugger.open .debugger-rail [role="treeitem"] button.script-outline-gutter.none') as HTMLButtonElement | null
    expect(debuggerBreakpointButton).toBeTruthy()
    expect(debuggerBreakpointButton?.getAttribute('aria-label')).toMatch(/^Add breakpoint on /)
    if (!debuggerBreakpointButton) {
      return
    }

    await act(async () => {
      debuggerBreakpointButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const authorTab = findWorkspaceTab(container, 'Author')
    expect(authorTab).toBeTruthy()
    if (!authorTab) {
      return
    }

    await act(async () => {
      authorTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Remove breakpoint on action 1"]')).not.toBeNull()

    const removeBreakpointButton = container.querySelector('[aria-label="Remove breakpoint on action 1"]') as HTMLButtonElement | null
    expect(removeBreakpointButton).toBeTruthy()
    if (!removeBreakpointButton) {
      return
    }

    await act(async () => {
      removeBreakpointButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const setBreakpointButton = container.querySelector('[aria-label="Set breakpoint on action 1"]') as HTMLButtonElement | null
    expect(setBreakpointButton).toBeTruthy()
    if (!setBreakpointButton) {
      return
    }

    await act(async () => {
      setBreakpointButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledWith(expect.objectContaining({
      breakpoints: [{ phase: 'action', action_index: 0 }],
    }))
  })

  it('sends sandbox seeds with the Debug options run identity and failure choice', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const optionsButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))!
    await act(async () => { optionsButton.click() })
    expect(container.textContent).toContain('Project secret-store values are always hidden. Credentials and other values written in the script are shown in debugger sessions and exports.')
    expect(container.textContent).not.toContain('redacted automatically')
    expect(container.textContent).not.toContain('unredacted credentials')
    const afterFailure = container.querySelector<HTMLSelectElement>('select[aria-label="After a failure"]')!
    // The default names what a test run of this script does (it opts out of continue-on-error).
    expect(afterFailure.selectedOptions[0].textContent).toBe('As a test run: stop this iteration')
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-center-tablist button[role="tab"]')).find(button => button.textContent?.trim() === 'Run configuration')?.click()
    })
    const failurePolicy = () => Array.from(container.querySelectorAll('.debugger-center .debug-effective-settings th[scope="row"]')).find(term => term.textContent === 'Failure policy')?.nextElementSibling?.textContent
    expect(failurePolicy()).toBe('Stop on error')
    expect(container.querySelector('.debug-session-disclosures .debug-effective-settings')).toBeNull()
    expect(container.querySelector('.debug-session-disclosures .debug-breakpoint-controls')).toBeNull()
    expect(container.querySelector('.debugger-rail > .debug-breakpoint-controls')).not.toBeNull()
    await act(async () => {
      afterFailure.value = 'continue'
      afterFailure.dispatchEvent(new Event('change', { bubbles: true }))
      changeInputValue(container.querySelector<HTMLInputElement>('input[aria-label="Run identity"]')!, 'ticket-42')
    })
    expect(optionsButton.getAttribute('aria-label')).toBe('Debug options (2)')
    expect(optionsButton.textContent).toContain('Debug options (2)')
    // Before any run, the effective configuration already reflects the choice.
    expect(failurePolicy()).toBe('Continue on error')
    const seeds = [{ alias: 'work', columns: ['id'], rows: [{ values: { id: 'isolated-input' } }] }]
    const seedInput = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Sandbox seeds (JSON)"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(seedInput, JSON.stringify(seeds))
      seedInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startScriptDebugSession).toHaveBeenCalledWith('script-1', expect.objectContaining({
      live_table_seeds: seeds,
      run_id: 'ticket-42',
      continue_on_error: true,
    }))
  })

  it('starts an unmodified stored script by id with session runtime overrides and no script body', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const optionsButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))
    expect(optionsButton).toBeTruthy()
    await act(async () => { optionsButton!.click() })
    await vi.waitFor(() => expect(container.querySelector('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')).toBeTruthy())
    await act(async () => {
      changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')!, 'https://staging.example.test')
    })
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    const [, request] = apiMock.startScriptDebugSession.mock.calls[0]
    // The server runs its stored script (import trust and Java approval intact) with the overrides.
    expect(request).not.toHaveProperty('script')
    // Pinned to the revision the editor shows, so a newer stored revision is refused, not run.
    expect(request.expected_content_revision).toBe(`scr-v1-${'a'.repeat(64)}`)
    expect(request.runtime_overrides.base_url).toBe('https://staging.example.test')
    expect(request.runtime_overrides.override_fields).toEqual(expect.arrayContaining(['base_url', 'results.message_detail']))
    expect(request.runtime_overrides.override_fields).not.toContain('log.level')
    expect(request.log_level).toBe('info')
    // Session overrides never dirty the authored script: it still counts as saved.
    expect(container.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent).toContain('The script itself is not sent')
  })

  it('says a clean stored script sends its body while its authoring baseline has not loaded', async () => {
    apiMock.getScriptAuthoring.mockReturnValue(new Promise(() => {}))
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} initialAuthoring={null} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const optionsButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))
    expect(optionsButton).toBeTruthy()
    await act(async () => { optionsButton!.click() })
    await vi.waitFor(() => expect(container.querySelector('[data-testid="debug-session-overrides-source"]')).toBeTruthy())
    expect(apiMock.getScriptAuthoring).toHaveBeenCalled()
    const source = container.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent ?? ''
    expect(source).not.toContain('The script itself is not sent')
    expect(source).toContain('The run sends the editor’s copy of the script')
  })

  it('sends the session runtime overrides with native browser replay', async () => {
    const browserScript: ScriptDefinition = {
      version: '1.0',
      name: 'Browser Checkout',
      protocol: 'browser',
      config: { base_url: 'https://shop.example.test' },
      actions: [{ name: 'Open storefront', type: 'browser_goto', target: 'https://shop.example.test' }],
    }
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-browser-1" initialScript={browserScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()
    expect(container.querySelector('[aria-label="Native browser replay"] [data-testid="native-replay-note"]')).toBeNull()
    const optionsButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))
    await act(async () => { optionsButton!.click() })
    await vi.waitFor(() => expect(container.querySelector('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')).toBeTruthy())
    expect(container.querySelector('[data-testid="debug-session-overrides-native-replay"]')).toBeNull()
    await act(async () => {
      changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')!, 'https://staging.example.test')
    })
    await flushReact()
    expect(container.querySelector('[aria-label="Native browser replay"] [data-testid="native-replay-note"]')).toBeNull()
    const nativeRegion = container.querySelector<HTMLElement>('[aria-label="Native browser replay"]')!
    const runNativeBtn = Array.from(nativeRegion.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Run native browser replay')!
    await act(async () => {
      runNativeBtn.click()
      await Promise.resolve()
    })
    await flushReact()
    expect(apiMock.startBrowserReplaySession).toHaveBeenCalledTimes(1)
    const [, request] = apiMock.startBrowserReplaySession.mock.calls[0]
    expect(request.runtime_overrides?.base_url).toBe('https://staging.example.test')
    expect(request.runtime_overrides?.override_fields).toEqual(['base_url'])
    // The editor's copy still runs; the overrides never change it.
    expect(request.script.config.base_url).toBe('https://shop.example.test')
    // The run's record names the target the session override sends it to.
    const timelineTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent === 'Timeline')
    expect(timelineTab).toBeTruthy()
    await act(async () => { timelineTab!.click() })
    await vi.waitFor(() => expect(container.textContent).toContain('Native browser replay started · https://staging.example.test'))
  })

  it('refuses a clean stored-script debug start when the stored revision moved past the editor baseline', async () => {
    apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('the stored script changed since it was opened; reload it before debugging', 409))
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()
    const [, request] = apiMock.startScriptDebugSession.mock.calls[0]
    expect(request).not.toHaveProperty('script')
    expect(request.expected_content_revision).toBe(`scr-v1-${'a'.repeat(64)}`)
    expect(container.textContent).toContain('the stored script changed since it was opened')
    expect(container.textContent).toContain('No debugger session yet')
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
  })

  it('sends the draft body with session runtime overrides for an unsaved script', async () => {
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '', success: true, events: [],
    }))
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const optionsButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))
    expect(optionsButton).toBeTruthy()
    await act(async () => { optionsButton!.click() })
    await vi.waitFor(() => expect(container.querySelector('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')).toBeTruthy())
    expect(container.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent).toContain('The run sends the editor’s copy of the script')
    await act(async () => {
      changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')!, 'https://staging.example.test')
    })
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledTimes(1)
    const [request] = apiMock.startDraftScriptDebugSession.mock.calls[0]
    expect(request.script.config.base_url).toBe('https://api.example.com')
    expect(request.runtime_overrides).toEqual({ base_url: 'https://staging.example.test', override_fields: ['base_url'] })
  })

  const openDebugOptions = async () => {
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))!.click() })
  }
  const sessionOverridesPanel = () => container.querySelector<HTMLElement>('[data-testid="debug-session-runtime-overrides"]')
  const sessionBaseUrlInput = () => container.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')
  const otherScope = (scope: string) => ({ scriptId: scope === 'script' ? 'script-2' : 'script-1', projectId: scope === 'project' ? 'project-2' : 'project-1' })

  it.each(['script', 'project'])('drops session runtime overrides when the editor switches %s scope', async scope => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await openDebugOptions()
    await vi.waitFor(() => expect(sessionBaseUrlInput()).toBeTruthy())
    await act(async () => { changeInputValue(sessionBaseUrlInput()!, 'https://staging.example.test') })
    expect(sessionBaseUrlInput()!.value).toBe('https://staging.example.test')

    // The authoring surface reuses the same editor for another script or project: A's overrides must not follow.
    const otherScript: ScriptDefinition = { ...initialScript, name: 'Other Flow', config: { ...initialScript.config, base_url: 'https://other.example.test' } }
    await act(async () => {
      root.render(<ScriptEditor {...otherScope(scope)} initialScript={otherScript} />)
    })
    await flushReact()
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    const [id, request] = apiMock.startScriptDebugSession.mock.calls[0]
    expect(id).toBe(otherScope(scope).scriptId)
    // Only the debugger's own capture settings remain; A's base URL override is gone.
    expect(request.runtime_overrides?.override_fields ?? []).not.toContain('base_url')
    expect(request.runtime_overrides).not.toHaveProperty('base_url')
    expect(JSON.stringify(request)).not.toContain('https://staging.example.test')
  })

  it.each(['script', 'project'])('resets the session overrides panel (notice, unsent header, group) when the editor switches %s scope', async scope => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await openDebugOptions()
    await vi.waitFor(() => expect(sessionBaseUrlInput()).toBeTruthy())
    const panel = () => sessionOverridesPanel()!
    const selectGroup = async (id: string) => { await act(async () => { panel().querySelector<HTMLButtonElement>(`[data-testid="runtime-settings-canonical-group-${id}"]`)!.click() }) }
    const headerInput = (name: string) => panel().querySelector<HTMLInputElement>(`input[aria-label="${name}"]`)

    // Promote one override (the panel says so), then start a header without adding it.
    await act(async () => { changeInputValue(sessionBaseUrlInput()!, 'https://promoted.example.test') })
    await act(async () => { findButtonByText(panel(), 'Promote session overrides to script')!.click() })
    await act(async () => { findButtonByText(panel(), 'Promote 1 setting')!.click() })
    await selectGroup('protocol_behavior_session')
    await act(async () => { changeInputValue(headerInput('Header name')!, 'Authorization') })
    await act(async () => { changeInputValue(headerInput('Header value')!, 'Bearer unsent-value') })
    expect(panel().querySelector('[role="status"]')?.textContent).toContain('Save the script to keep it')
    expect(headerInput('Header value')!.value).toBe('Bearer unsent-value')

    await act(async () => {
      root.render(<ScriptEditor {...otherScope(scope)} initialScript={initialScript} />)
    })
    await flushReact()
    await vi.waitFor(() => expect(sessionOverridesPanel()).toBeTruthy())
    expect(panel().textContent).not.toContain('Promoted')
    // The panel opens on its first group again, with empty header inputs.
    expect(headerInput('Header value')).toBeNull()
    await selectGroup('protocol_behavior_session')
    expect(headerInput('Header name')!.value).toBe('')
    expect(headerInput('Header value')!.value).toBe('')
    expect(container.innerHTML).not.toContain('unsent-value')
  })

  it('keeps session runtime overrides when an unsaved draft is saved in place', async () => {
    // The page opens the created script from its authoring projection (useScriptsAuthoringState.handleSavedScript).
    const onSave = vi.fn((saved: StoredScript) => {
      const projection = { projection: saved.authoring_projection!, etag: `"script-authoring-v1:${saved.content_revision}"` }
      root.render(<KeyboardShortcutProvider><ScriptEditor scriptId={saved.id} initialScript={projection.projection.script} initialAuthoring={projection} projectId="project-1" onSave={onSave} /></KeyboardShortcutProvider>)
    })
    apiMock.createScript.mockImplementationOnce(async (script: ScriptDefinition) => savedAuthoringFixture(script, 'script-new'))
    await act(async () => {
      root.render(<KeyboardShortcutProvider><ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" onSave={onSave} /></KeyboardShortcutProvider>)
    })
    await flushReact()
    await openDebugOptions()
    const baseUrlInput = sessionBaseUrlInput
    await vi.waitFor(() => expect(baseUrlInput()).toBeTruthy())
    await act(async () => { changeInputValue(baseUrlInput()!, 'https://staging.example.test') })

    // Save from the debugger with the keyboard shortcut.
    await act(async () => { baseUrlInput()!.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true })); await Promise.resolve() })
    await flushReact()
    await flushReact()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(onSave).toHaveBeenCalledTimes(1)
    // The saved script never carries the session override.
    expect(apiMock.createScript.mock.calls[0][0].config.base_url).toBe('https://api.example.com')
    await vi.waitFor(() => expect(baseUrlInput()?.value).toBe('https://staging.example.test'))

    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()
    const calls = [...apiMock.startScriptDebugSession.mock.calls.map(call => call[1]), ...apiMock.startDraftScriptDebugSession.mock.calls.map(call => call[0])]
    expect(calls).toHaveLength(1)
    expect(calls[0].runtime_overrides).toMatchObject({ base_url: 'https://staging.example.test' })
    expect(calls[0].runtime_overrides.override_fields).toContain('base_url')
  })

  it('refuses to promote session overrides while the Source JSON pane has unapplied edits, keeping the overrides', async () => {
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '', success: true, events: [],
    }))
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()

    // An unapplied edit in Author's Source JSON pane stays unapplied when switching to Debug.
    await act(async () => { findCenterTab(container, 'DSL')?.click() })
    await flushReact()
    const dslPanel = () => container.querySelector<HTMLElement>(`#${findCenterTab(container, 'DSL')!.getAttribute('aria-controls')}`)!
    const code = () => dslPanel().querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!
    const edited = JSON.parse(code().value) as { script: ScriptDefinition }
    edited.script.name = 'Checkout Flow (edited)'
    await act(async () => changeTextareaValue(code(), JSON.stringify(edited, null, 2)))
    await flushReact()
    expect(dslPanel().querySelector('.script-code-status.dirty')).not.toBeNull()

    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))!.click() })
    const baseUrlInput = () => container.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')
    await vi.waitFor(() => expect(baseUrlInput()).toBeTruthy())
    await act(async () => { changeInputValue(baseUrlInput()!, 'https://staging.example.test') })

    const overrides = () => container.querySelector<HTMLElement>('[data-testid="debug-session-runtime-overrides"]')!
    const promote = findButtonByText(overrides(), 'Promote session overrides to script')!
    expect(promote.disabled).toBe(true)
    expect(promote.title).toBe('Apply or reset your Source changes first, then promote the session overrides.')
    expect(overrides().textContent).toContain('Apply or reset your Source changes first, then promote the session overrides.')
    await act(async () => { promote.click() })
    await flushReact()
    expect(overrides().querySelector('[role="status"]')).toBeNull()
    expect(baseUrlInput()!.value).toBe('https://staging.example.test')

    // The next debug start still applies the overrides; nothing was written into the script.
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledTimes(1)
    const [request] = apiMock.startDraftScriptDebugSession.mock.calls[0]
    expect(request.script.name).toBe('Checkout Flow (edited)')
    expect(request.script.config.base_url).toBe('https://api.example.com')
    expect(request.runtime_overrides).toEqual({ base_url: 'https://staging.example.test', override_fields: ['base_url'] })
  })

  it('keeps an unusable run identity from reaching the controller', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()
    await act(async () => { findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))!.click() })
    const runId = container.querySelector<HTMLInputElement>('input[aria-label="Run identity"]')!
    await act(async () => { changeInputValue(runId, 'has space') })
    expect(runId.getAttribute('aria-invalid')).toBe('true')
    await act(async () => {
      findDebuggerRunButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Run identity takes up to 128 letters')
  })

  it('restores saved-script debug breakpoints from local storage', async () => {
    window.localStorage.setItem('apexload.debug.breakpoints.script-1', JSON.stringify([
      { phase: 'action', action_index: 0 },
    ]))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await flushReact()

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startScriptDebugSession).toHaveBeenCalledWith('script-1', expect.objectContaining({
      breakpoints: [{ phase: 'action', action_index: 0 }],
    }))
  })

  it('renders semantic debugger colors in the console without flattening protocol output', async () => {
    const oversizedResponse = `HTTP/1.1 503 Unavailable\n${'x'.repeat(66_000)}`
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [],
    }, {
      logs: [
        {
          id: 'request-log', timestamp: '2026-05-14T20:00:00Z', level: 'info', category: 'request',
          phase: 'action', action_index: 0, message: 'sent',
          raw: 'GET /api/orders HTTP/1.1\nContent-Type: application/json\n{"customer_id":42}',
        },
        {
          id: 'response-log', timestamp: '2026-05-14T20:00:01Z', level: 'error', category: 'response',
          phase: 'action', action_index: 0, message: 'failed', raw: oversizedResponse,
        },
      ],
    }))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    const lines = container.querySelectorAll('.debug-log-line')
    expect(lines).toHaveLength(2)
    expect(lines[0].querySelector('.debug-log-level.level-info')?.textContent).toBe('INFO')
    expect(lines[0].querySelector('.debug-log-category')?.textContent).toBe('request')
    expect(lines[0].querySelector('.debug-log-location')?.textContent).toBe('action 1')
    expect(lines[0].querySelector('.token-method')?.textContent).toBe('GET')
    expect(lines[0].querySelector('.token-target')?.textContent).toBe('/api/orders')
    expect(lines[0].querySelector('.token-header')?.textContent).toBe('Content-Type')
    expect(lines[0].querySelector('.token-key')?.textContent).toBe('"customer_id"')
    expect(lines[0].querySelector('.token-number')?.textContent).toBe('1.1')
    expect(lines[1].querySelector('.debug-log-level.level-error')?.textContent).toBe('ERROR')
    expect(lines[1].querySelector('.token-status-error')?.textContent).toBe('503')
    expect(lines[1].querySelector('.debug-log-omission')?.textContent).toContain('characters omitted from display')
    expect(lines[1].querySelector('.debug-log-raw')?.textContent?.length).toBeLessThan(oversizedResponse.length)
  })

  it('surfaces an expired debugger session when polling returns not found', async () => {
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      success: true,
      events: [],
    }))
    apiMock.getScriptDebugSession.mockRejectedValueOnce(new ApiError('not found', 404))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(container.textContent).toContain('Debugger session expired. Start a new debug run to continue.')
    expect(container.textContent).toContain('Debugger session expired')
  })

  it('does not dispatch duplicate replay starts on rapid clicks', async () => {
    let resolveStart!: (value: ReturnType<typeof debugSessionResponse>) => void
    apiMock.startScriptDebugSession.mockReturnValueOnce(new Promise(resolve => {
      resolveStart = resolve
    }))
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    const runButton = findDebuggerRunButton(container)!
    act(() => {
      runButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      runButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    await act(async () => {
      resolveStart(debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'http',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [],
      }))
      await Promise.resolve()
    })
  })

  it('tolerates a transient not-found while reconciling an ambiguous replay start', async () => {
    apiMock.startScriptDebugSession.mockRejectedValueOnce(new TypeError('connection reset'))
    apiMock.getScriptDebugSession
      .mockRejectedValueOnce(new ApiError('not found', 404))
      .mockImplementationOnce(async (sessionId: string) => ({
        session: {
          ...unavailableRuntimeMetadata(sessionId, 'running', '1'),
          id: sessionId,
          group: 'Checkout Flow-debug',
          protocol: 'http',
          status: 'running',
          started_at: '2026-05-14T20:00:00Z',
          current_event_index: -1,
          events: [],
        },
      }))
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Debugger session expired')
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 1250))
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(container.textContent).toContain('Running · waiting for next action')
    expect(container.textContent).not.toContain('Debugger session expired')
  })

  it.each([true, false])('shows terminal evidence when the start response already completed (success=%s)', async success => {
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http',
      started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
      success, events: [], error: success ? undefined : 'Service unavailable',
    }))
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => findDebuggerRunButton(container)!.click())
    await flushReact()
    expect(container.textContent).toContain(success ? 'Passed' : 'Failed')
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
  })

  it('reconciles and timestamps a terminal polling response when the completion WebSocket event is missed', async () => {
    const terminalReport = {
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      success: true,
      events: [{
        phase: 'action',
        action_index: 0,
        action_name: 'Get Products',
        action_type: 'GET',
        method: 'GET',
        target: '/api/products',
        status_code: 200,
        success: true,
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        duration_ms: 1000,
        snapshot: {
          request_url: '/api/products',
          response_status: 200,
          response_body: '{"csrf":"rotated"}',
        },
      }],
    }
    apiMock.startScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'debug-session-1',
      debug_session_id: 'debug-session-1',
      session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'),
        id: 'debug-session-1',
        group: terminalReport.group,
        protocol: terminalReport.protocol,
        status: 'running',
        started_at: terminalReport.started_at,
        current_event_index: -1,
        events: [],
      },
    })
    apiMock.getScriptDebugSession.mockResolvedValueOnce({
      session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'completed', '3'),
        id: 'debug-session-1',
        group: terminalReport.group,
        protocol: terminalReport.protocol,
        status: 'completed',
        started_at: terminalReport.started_at,
        completed_at: '2026-05-14T20:00:01Z',
        current_event_index: 0,
        events: terminalReport.events,
        report: terminalReport,
      },
    })
    apiMock.getScriptRecordingStatus.mockResolvedValueOnce({
      exists: true,
      correlation_usable: true,
      request_count: 1,
      correlation_request_count: 1,
    })
    apiMock.diagnoseScriptReplay.mockResolvedValueOnce({
      suggestions: [],
      compared_recorded_steps: 1,
      total_recorded_steps: 1,
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) return
    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
    // The recording comparison is the debug Summary's Recording diff sub-tab.
    const recordingDiffTab = container.querySelector<HTMLButtonElement>('.center-tab-panel.active #debug-summary-tab-recording-diff')
    expect(recordingDiffTab).not.toBeNull()
    await act(async () => recordingDiffTab!.click())
    expect(recordingDiffTab!.getAttribute('aria-selected')).toBe('true')
    const recordingDiffPanel = container.querySelector<HTMLElement>('#debug-summary-panel-recording-diff')
    expect(recordingDiffPanel?.hidden).toBe(false)
    const diagnoseButton = Array.from(recordingDiffPanel?.querySelectorAll<HTMLButtonElement>('button') ?? [])
      .find(button => button.textContent === 'Diagnose correlations')
    expect(diagnoseButton).toBeDefined()
    expect(diagnoseButton?.disabled).toBe(false)
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)

    await act(async () => {
      diagnoseButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.diagnoseScriptReplay).toHaveBeenCalledWith(
      'script-1',
      expect.any(Array),
      'debug-session-1',
    )
  })

  it('opens the Summary Recording diff from a correlation failure in Request/Response', async () => {
    const failed = { phase: 'action', action_index: 0, action_name: 'Get Products', action_type: 'GET', method: 'GET', target: '/api/products',
      status_code: 403, success: false, error_message: 'CSRF token rejected', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1,
      diagnosis: { category: 'correlation', severity: 'error', cause: 'A rotated token was replayed.', evidence: 'csrf differs from the recording', action: 'Add an extractor.' },
      snapshot: { request_url: '/api/products', response_status: 403, response_body: '{"error":"csrf"}' } }
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
      success: false, error: 'CSRF token rejected', events: [failed],
    }))
    apiMock.getScriptRecordingStatus.mockResolvedValueOnce({ exists: true, correlation_usable: true, request_count: 1, correlation_request_count: 1 })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    if (!container.querySelector('.debugger-request-body [aria-label="Verdict"]')) {
      await act(async () => debugOutlineRow(container, 'Get Products')!.click())
    }
    const verdict = container.querySelector('.debugger-request-body [aria-label="Verdict"]')!
    // The error appears once, in the verdict; the header shows only the status.
    expect(verdict.querySelector('[role="alert"]')?.textContent).toBe('CSRF token rejected')
    expect(container.querySelector('.debugger-request-body')?.textContent?.split('CSRF token rejected')).toHaveLength(2)
    expect(container.querySelector('.debugger-request-body .rr-inspector-status')?.textContent).toBe('HTTP 403')
    // The comparison no longer sits in the per-action view.
    expect(container.querySelector('.debugger-request-body')?.textContent).not.toContain('Diagnose correlations')
    const compare = Array.from(verdict.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Compare with recording')
    expect(compare).toBeDefined()
    await act(async () => compare!.click())
    const recordingDiffTab = container.querySelector<HTMLButtonElement>('.center-tab-panel.active #debug-summary-tab-recording-diff')
    expect(recordingDiffTab?.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(recordingDiffTab)
    const panel = container.querySelector<HTMLElement>('#debug-summary-panel-recording-diff')
    expect(panel?.hidden).toBe(false)
    expect(panel?.querySelector('section[aria-label="Recording diff"]')).not.toBeNull()
    expect(panel?.querySelector('[aria-label="Recording diff"] h3')).toBeNull()
    expect(Array.from(panel?.querySelectorAll('button') ?? []).some(button => button.textContent === 'Diagnose correlations')).toBe(true)
    // Asking again after choosing another sub-tab returns to the Recording diff.
    await act(async () => container.querySelector<HTMLButtonElement>('#debug-summary-tab-transactions')!.click())
    expect(recordingDiffTab?.getAttribute('aria-selected')).toBe('false')
    await returnToDebugger(container)
    const compareAgain = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-request-body [aria-label="Verdict"] button')).find(button => button.textContent === 'Compare with recording')
    await act(async () => compareAgain!.click())
    expect(container.querySelector('.center-tab-panel.active #debug-summary-tab-recording-diff')?.getAttribute('aria-selected')).toBe('true')
  })

  it('steps between failures from the inspector like the action list, and goes to the first failure from a follower', async () => {
    const step = (index: number, name: string, overrides: Record<string, unknown>) => ({
      event_id: `e${index}`, event_index: index, phase: 'action', action_index: index, action_name: name, action_type: 'POST', method: 'POST', target: `/${name.toLowerCase()}`,
      success: true, status_code: 200, started_at: `2026-05-14T20:00:0${index}Z`, completed_at: `2026-05-14T20:00:0${index}Z`, duration_ms: 1, ...overrides,
    })
    const login = step(0, 'Login', { success: false, error_message: 'extractor "c_cshc" found no match: no match',
      snapshot: { request_method: 'POST', request_url: 'https://api.example.com/login', response_status: 200, response_headers: { 'Content-Type': 'text/html' }, response_body: '<title>Login | Example</title>' } })
    const search = step(1, 'Search', {})
    const pay = step(2, 'Pay', { success: false, status_code: 401, error_message: 'expected status 200, got 401',
      diagnosis: { category: 'assertion', severity: 'error', cause: 'expected status 200, got 401', follows_failure_event_id: 'e0', follows_failure_action: 'Login', follows_reason: 'http_401' },
      snapshot: { request_method: 'POST', request_url: 'https://api.example.com/pay', response_status: 401, response_body: '{}' } })
    const threeSteps = { ...initialScript, actions: [
      { name: 'Login', type: 'POST', target: '/login' }, { name: 'Search', type: 'POST', target: '/search' }, { name: 'Pay', type: 'POST', target: '/pay' },
    ] } as unknown as ScriptDefinition
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:03Z',
      success: false, error: 'expected status 200, got 401', events: [login, search, pay],
    }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={threeSteps} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    if (container.querySelector('.debugger-request-body .rr-inspector-name')?.textContent !== 'Login') {
      await act(async () => debugOutlineRow(container, 'Login')!.click())
    }
    const header = () => container.querySelector<HTMLElement>('.debugger-request-body .rr-inspector-header')!
    const navButton = (label: string) => Array.from(header().querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Failures"] button')).find(button => button.textContent === label)!
    expect(header().querySelector('.rr-inspector-name')?.textContent).toBe('Login')
    expect(navButton('Previous failure').disabled).toBe(true)
    // The failed extractor opens on Correlation.
    expect(container.querySelector('.debugger-request-body [role="tab"][aria-selected="true"]')?.firstElementChild?.textContent).toBe('Correlation')

    const scrolled = vi.mocked(HTMLElement.prototype.scrollIntoView)
    scrolled.mockClear()
    await act(async () => navButton('Next failure').click())
    await flushReact()
    expect(header().querySelector('.rr-inspector-name')?.textContent).toBe('Pay')
    expect(navButton('Next failure').disabled).toBe(true)
    // Selecting from the inspector stops following execution, and the action list marks the step and scrolls it into view.
    expect(findInputByLabelText(container, 'Follow execution')?.checked).toBe(false)
    const payRow = container.querySelector('.debugger-rail [role="treeitem"][aria-selected="true"]')
    expect(payRow?.getAttribute('data-tooltip')).toBe('Pay')
    expect(scrolled.mock.contexts).toContain(payRow)
    expect(scrolled.mock.calls[scrolled.mock.contexts.indexOf(payRow!)]).toEqual([{ block: 'nearest' }])
    scrolled.mockClear()
    const verdict = container.querySelector('.debugger-request-body [aria-label="Verdict"]')!
    expect(verdict.textContent).toContain("This request failed after the run's first failure, Login. The server answered 401.")

    await act(async () => Array.from(verdict.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Go to first failure')!.click())
    await flushReact()
    expect(header().querySelector('.rr-inspector-name')?.textContent).toBe('Login')
    const loginRow = container.querySelector('.debugger-rail [role="treeitem"][aria-selected="true"]')
    expect(loginRow?.getAttribute('data-tooltip')).toBe('Login')
    expect(scrolled.mock.contexts).toContain(loginRow)
  })

  it('scrolls the action list back to the step when Next failure stays on it (a later iteration)', async () => {
    // The outline scrolls a newly selected row itself; only the inspector's
    // navigation scrolls when the selection stays on the same step, which the
    // user may have scrolled out of view.
    const pay = (index: number, iteration: number) => ({
      event_id: `e${index}`, event_index: index, phase: 'action', action_index: 0, action_name: 'Pay', action_type: 'POST', method: 'POST', target: '/pay', iteration,
      success: false, status_code: 401, error_message: 'expected status 200, got 401', started_at: `2026-05-14T20:00:0${index}Z`, completed_at: `2026-05-14T20:00:0${index}Z`, duration_ms: 1,
      snapshot: { request_method: 'POST', request_url: 'https://api.example.com/pay', response_status: 401, response_body: '{}' },
    })
    const search = { event_id: 'e1', event_index: 1, phase: 'action', action_index: 1, action_name: 'Search', action_type: 'POST', method: 'POST', target: '/search', iteration: 1,
      success: true, status_code: 200, started_at: '2026-05-14T20:00:01Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1 }
    const twoSteps = { ...initialScript, actions: [{ name: 'Pay', type: 'POST', target: '/pay' }, { name: 'Search', type: 'POST', target: '/search' }] } as unknown as ScriptDefinition
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:02Z',
      success: false, error: 'expected status 200, got 401', events: [pay(0, 1), search, pay(2, 2)],
    }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={twoSteps} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    const header = () => container.querySelector<HTMLElement>('.debugger-request-body .rr-inspector-header')!
    const navButton = (label: string) => Array.from(header().querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Failures"] button')).find(button => button.textContent === label)!
    if (container.querySelector('.debugger-request-body .rr-inspector-name')?.textContent !== 'Pay' || navButton('Previous failure').disabled === false) {
      await act(async () => debugOutlineRow(container, 'Pay')!.click())
      await flushReact()
    }
    const payRow = container.querySelector('.debugger-rail [role="treeitem"][aria-selected="true"]')
    expect(payRow?.getAttribute('data-tooltip')).toBe('Pay')
    expect(navButton('Previous failure').disabled).toBe(true)

    const scrolled = vi.mocked(HTMLElement.prototype.scrollIntoView)
    scrolled.mockClear()
    await act(async () => navButton('Next failure').click())
    await flushReact()
    // The second iteration's failure, on the same (still selected) step.
    expect(header().querySelector('.rr-inspector-name')?.textContent).toBe('Pay')
    expect(navButton('Next failure').disabled).toBe(true)
    expect(navButton('Previous failure').disabled).toBe(false)
    expect(container.querySelector('.debugger-rail [role="treeitem"][aria-selected="true"]')).toBe(payRow)
    expect(scrolled.mock.contexts).toContain(payRow)
    expect(scrolled.mock.calls[scrolled.mock.contexts.indexOf(payRow!)]).toEqual([{ block: 'nearest' }])
  })

  it("updates the failing extractor in place from the inspector's tester instead of adding a copy", async () => {
    const login = { event_id: 'e0', event_index: 0, phase: 'action', action_index: 0, action_name: 'Login', action_type: 'POST', method: 'POST', target: '/login',
      success: false, status_code: 200, error_message: 'extractor "c_cshc" found no match: no match for regex "cshc=(\\w+)"',
      started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1,
      snapshot: { request_method: 'POST', request_url: 'https://api.example.com/login', response_status: 200, response_headers: { 'Content-Type': 'text/html' }, response_body: '<p>token cshc: abc123</p>' } }
    const withExtractor = { ...initialScript, actions: [
      { name: 'Login', type: 'POST', target: '/login', extractors: [{ name: 'c_cshc', source: 'body', type: 'regex', expression: 'cshc=(\\w+)', on_miss: 'fail' }] },
      { name: 'Pay', type: 'POST', target: '/pay', body: '{"c":"{{var.c_cshc}}"}' },
    ] } as unknown as ScriptDefinition
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
      success: false, error: login.error_message, events: [login],
    }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={withExtractor} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    if (container.querySelector('.debugger-request-body .rr-inspector-name')?.textContent !== 'Login') {
      await act(async () => debugOutlineRow(container, 'Login')!.click())
    }
    const inspector = () => container.querySelector<HTMLElement>('.debugger-request-body')!
    const correlation = () => inspector().querySelector<HTMLElement>('[role="tabpanel"]:not([hidden])')!
    expect(Array.from(correlation().querySelectorAll('h4')).some(node => node.textContent === 'Testing the failing extractor c_cshc')).toBe(true)
    const expression = correlation().querySelector<HTMLInputElement>('[aria-label="Extractor expression"]')!
    await act(async () => { changeInputValue(expression, 'cshc: (\\w+)') })
    expect(correlation().querySelector('.extractor-tester-count')?.textContent).toBe('1 match')
    const update = Array.from(correlation().querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Update extractor c_cshc')!
    expect(Array.from(correlation().querySelectorAll('button')).some(button => button.textContent === 'Add as extractor')).toBe(false)
    await act(async () => update.click())
    await flushReact()
    expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Updated extractor "c_cshc" on Login.')
    expect(correlation().querySelector('.extractor-tester-added')?.textContent).toBe('Updated “c_cshc” on this step. Replay to check it.')

    await act(async () => findWorkspaceTab(container, 'Author')!.click())
    await flushReact()
    const source = JSON.parse(container.querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!.value) as { script: ScriptDefinition }
    // One c_cshc, fixed in place: no c_cshc_2 beside a still-broken one, and its other settings kept.
    expect(source.script.actions[0].extractors).toEqual([{ name: 'c_cshc', source: 'body', type: 'regex', expression: 'cshc: (\\w+)', on_miss: 'fail' }])
  })

  it("refuses the tester's Update while JSON edits are unapplied, and says so rather than that the step changed", async () => {
    const login = { event_id: 'e0', event_index: 0, phase: 'action', action_index: 0, action_name: 'Login', action_type: 'POST', method: 'POST', target: '/login',
      success: false, status_code: 200, error_message: 'extractor "c_cshc" found no match: no match for regex "cshc=(\\w+)"',
      started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1,
      snapshot: { request_method: 'POST', request_url: 'https://api.example.com/login', response_status: 200, response_headers: { 'Content-Type': 'text/html' }, response_body: '<p>token cshc: abc123</p>' } }
    const original = { name: 'c_cshc', source: 'body', type: 'regex', expression: 'cshc=(\\w+)', on_miss: 'fail' }
    const withExtractor = { ...initialScript, actions: [
      { name: 'Login', type: 'POST', target: '/login', extractors: [original] },
      { name: 'Pay', type: 'POST', target: '/pay', body: '{"c":"{{var.c_cshc}}"}' },
    ] } as unknown as ScriptDefinition
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
      success: false, error: login.error_message, events: [login],
    }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={withExtractor} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    if (container.querySelector('.debugger-request-body .rr-inspector-name')?.textContent !== 'Login') {
      await act(async () => debugOutlineRow(container, 'Login')!.click())
    }
    const inspector = () => container.querySelector<HTMLElement>('.debugger-request-body')!
    const correlation = () => inspector().querySelector<HTMLElement>('[role="tabpanel"]:not([hidden])')!
    expect(Array.from(correlation().querySelectorAll('h4')).some(node => node.textContent === 'Testing the failing extractor c_cshc')).toBe(true)
    await act(async () => { changeInputValue(correlation().querySelector<HTMLInputElement>('[aria-label="Extractor expression"]')!, 'cshc: (\\w+)') })

    // Make the script JSON dirty (the steps stay in place) under the mounted,
    // seeded inspector. The debugger's DSL panel stays mounted while hidden, so
    // its editor is driven directly: switching tabs would unmount the inspector,
    // and a remount with dirty JSON starts the tester plain (no Update).
    const dslPanel = () => container.querySelector<HTMLElement>(`#${findCenterTab(container, 'DSL')!.getAttribute('aria-controls')}`)!
    const code = () => dslPanel().querySelector<HTMLTextAreaElement>('.script-code-pane textarea')!
    const edited = JSON.parse(code().value) as { script: ScriptDefinition }
    edited.script.name = 'Checkout Flow (edited)'
    await act(async () => changeTextareaValue(code(), JSON.stringify(edited, null, 2)))
    await flushReact()
    expect(dslPanel().querySelector('.script-code-status.dirty')).not.toBeNull()
    expect(Array.from(correlation().querySelectorAll('h4')).some(node => node.textContent === 'Testing the failing extractor c_cshc')).toBe(true)
    const update = Array.from(correlation().querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Update extractor c_cshc')!
    expect(update).toBeDefined()
    await act(async () => update.click())
    await flushReact()
    expect(correlation().querySelector('.extractor-tester-error')?.textContent).toBe('Could not update “c_cshc”: apply or discard the JSON edits first.')
    expect(correlation().querySelector('.extractor-tester-added')).toBeNull()

    // Nothing changed underneath the unapplied JSON: the extractor is as authored.
    const source = JSON.parse(code().value) as { script: ScriptDefinition }
    expect(source.script.name).toBe('Checkout Flow (edited)')
    expect(source.script.actions[0].extractors).toEqual([original])
  })

  it('opens the plain Recording diff from a live run\'s empty state and focuses it once per request', async () => {
    const failed = { phase: 'action', action_index: 0, action_name: 'Get Products', action_type: 'GET', method: 'GET', target: '/api/products',
      status_code: 403, success: false, error_message: 'CSRF token rejected', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1,
      diagnosis: { category: 'correlation', severity: 'error', cause: 'A rotated token was replayed.', evidence: 'csrf differs from the recording', action: 'Add an extractor.' },
      snapshot: { request_url: '/api/products', response_status: 403, response_body: '{"error":"csrf"}' } }
    // The run is still live: no completed_at, and the poll never settles, so there is no finished summary.
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', success: false, events: [failed],
    }))
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    apiMock.getScriptRecordingStatus.mockResolvedValueOnce({ exists: true, correlation_usable: true, request_count: 1, correlation_request_count: 1 })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    // With no action selected, the inspector's empty state offers the comparison.
    const emptyCompare = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-request-body > .debugger-empty button'))
      .find(button => button.textContent === 'Compare with a recording')
    expect(emptyCompare()).toBeDefined()
    await act(async () => emptyCompare()!.click())

    // Summary shows the Recording diff as a plain section: no sub-tabs, and its heading takes focus.
    const summary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')
    expect(summary?.textContent).toContain('Complete a debug run to view its summary.')
    expect(summary?.querySelector('[role="tablist"][aria-label="Debug summary sections"]')).toBeNull()
    const heading = summary?.querySelector<HTMLElement>('section[aria-label="Recording diff"] h3')
    expect(heading?.textContent).toBe('Recording diff')
    expect(document.activeElement).toBe(heading)
    expect(Array.from(summary?.querySelectorAll('button') ?? []).some(button => button.textContent === 'Diagnose correlations')).toBe(true)

    // Later renders (toggling an unrelated debug option) do not take focus back for the same request.
    const elsewhere = document.createElement('button')
    document.body.appendChild(elsewhere)
    elsewhere.focus()
    const follow = findInputByLabelText(container, 'Follow execution')!
    expect(follow.checked).toBe(true)
    await act(async () => follow.click())
    await flushReact()
    expect(findInputByLabelText(container, 'Follow execution')?.checked).toBe(false)
    expect(container.querySelector('.center-tab-panel.active section[aria-label="Recording diff"] h3')).not.toBeNull()
    expect(document.activeElement).toBe(elsewhere)

    // A new request focuses it again.
    await act(async () => findCenterTab(container, 'Request/Response')!.click())
    await act(async () => emptyCompare()!.click())
    expect(document.activeElement).toBe(container.querySelector('.center-tab-panel.active section[aria-label="Recording diff"] h3'))
    elsewhere.remove()
  })

  it.each([{ follow: true, privacy: false }, { follow: false, privacy: false }, { follow: true, privacy: true }])('selects terminal GET evidence without overriding operator selection or privacy (follow=$follow, privacy=$privacy)', async ({ follow, privacy }) => {
    let resolveGet!: (value: unknown) => void
    const resource = (path: string) => ({ request_url: path, response_status: 200, response_body_state: 'captured', response_body: 'diagnostic evidence' })
    const firstEvent = { event_id: 'first', phase: 'action', action_index: 0, action_name: 'First evidence', action_type: 'GET',
      target: '/first', success: true, started_at: '2026-10-04T00:00:00Z', completed_at: '2026-10-04T00:00:01Z', duration_ms: 1,
      snapshot: { resources: [resource('/first-resource')] } }
    const failedEvent = { ...firstEvent, event_id: 'failed', action_index: 1, action_name: 'Failed evidence', target: '/failed', success: false,
      snapshot: { resources: [resource('/failed-resource')] } }
    const terminalReport = { replay_session_id: 'debug-session-1', group: 'Recovered resource evidence', protocol: 'http',
      started_at: firstEvent.started_at, completed_at: '2026-10-04T00:00:03Z', success: false,
      events: [firstEvent, failedEvent, { ...firstEvent, event_id: 'cleanup', phase: 'teardown', action_name: 'Cleanup', snapshot: undefined }] }
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: {
      ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'), id: 'debug-session-1', status: 'running',
      group: terminalReport.group, protocol: 'http', started_at: firstEvent.started_at,
      current_event_index: 0, events: [firstEvent], report: { ...terminalReport, completed_at: '', success: true, events: [firstEvent] },
    } })
    apiMock.getScriptDebugSession.mockReturnValueOnce(new Promise(resolve => { resolveGet = resolve }))
    const script: ScriptDefinition = { ...initialScript, actions: [
      { name: 'First evidence', type: 'GET', target: '/first' }, { name: 'Failed evidence', type: 'GET', target: '/failed' },
    ], teardown: [{ name: 'Cleanup', type: 'GET', target: '/cleanup' }] }
    apiMock.getScript.mockResolvedValueOnce({ script })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    expect(apiMock.getScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
    if (!follow) {
      const firstRow = debugOutlineRow(container, 'First evidence')!
      await act(async () => firstRow.click())
      expect(findInputByLabelText(container, 'Follow execution')?.checked).toBe(false)
      // Captured resources are rows of the inspector's Network table.
      const firstNetwork = await openInspectorTab(container, 'Network')
      expect(firstNetwork.querySelector('[aria-label="Network requests"] table')?.textContent).toContain('/first-resource')
    }
    await act(async () => {
      resolveGet({ session: { ...unavailableRuntimeMetadata('debug-session-1', 'failed', '3'), id: 'debug-session-1',
        group: terminalReport.group, protocol: 'http', status: 'failed', started_at: terminalReport.started_at,
        completed_at: terminalReport.completed_at, current_event_index: 2, events: [], runtime_evidence_unavailable: privacy,
        report: { ...terminalReport, runtime_evidence_unavailable: privacy } } })
      await Promise.resolve()
    })
    await flushReact()
    // The outline marks each step's outcome.
    expect(debugOutlineRow(container, 'First evidence')?.querySelector('.script-outline-status.pass')).not.toBeNull()
    expect(debugOutlineRow(container, 'Failed evidence')?.querySelector('.script-outline-status.fail')).not.toBeNull()
    expect(debugOutlineRow(container, 'Failed evidence')?.getAttribute('aria-label')).toContain('Failed')
    await returnToDebugger(container)
    const networkTab = inspectorTab(container, 'Network')
    if (!privacy) expect(networkTab).toBeDefined()
    const networkPanel = networkTab ? await openInspectorTab(container, 'Network') : null
    // With privacy on, nothing anywhere may show the resources; otherwise they are in the Network view.
    const resources = (privacy ? container : networkPanel!).querySelector('[aria-label="Network requests"]')
    if (privacy) {
      expect(resources).toBeNull()
      expect(container.textContent).not.toContain('/failed-resource')
      expect(container.textContent).not.toContain('diagnostic evidence')
    } else {
      expect(resources?.textContent).toContain(follow ? '/failed-resource' : '/first-resource')
      expect(resources?.textContent).not.toContain(follow ? '/first-resource' : '/failed-resource')
    }
    expect(findInputByLabelText(container, 'Follow execution')?.checked).toBe(follow)
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Variables')!.click())
    const watches = () => container.querySelector('[aria-label="Variable watches"]')
    if (privacy) {
      expect(watches()?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
      return
    }
    // An ended session opens on the selected execution's values, not an empty "current" state.
    const valuesAt = () => watches()!.querySelector<HTMLSelectElement>('select')!
    expect(valuesAt().value).toBe('selected')
    expect(watches()?.textContent).toContain('This is historical evidence, not current engine state.')
    await act(async () => {
      valuesAt().value = 'current'
      valuesAt().dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(valuesAt().value).toBe('current')
    expect(watches()?.textContent).toContain('Current state unavailable: the session has ended.')
  })

  it('binds a deferred trusted start despite matching early full and leaf WebSocket broadcasts', async () => {
    let resolveStart!: (value: unknown) => void
    apiMock.startScriptDebugSession.mockReturnValueOnce(new Promise(resolve => { resolveStart = resolve }))
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => {
      socket()({ type: 'script_debug_paused', debug_session_id: 'debug-session-1', session: heldDebugSession('10', 'untrusted-early-value') })
      socket()({ type: 'script_debug_action_started', debug_session_id: 'debug-session-1', session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: '9', status: 'running' })
    })
    expect(container.textContent).not.toContain('untrusted-early-value')
    await act(async () => { resolveStart({ session: heldDebugSession() }); await Promise.resolve() })
    await flushReact()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('held-value')
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('untrusted-early-value')
    expect(apiMock.getScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
  })

  it('keeps malformed trusted starts reachable for a full GET that binds the requested public ID', async () => {
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: { id: 'debug-session-1', status: 'paused' } })
    apiMock.getScriptDebugSession.mockResolvedValueOnce({ session: heldDebugSession('11', 'get-authorized-value') })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    expect(apiMock.getScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('get-authorized-value')
  })

  it('clears current values on a leaf update and rejects an in-flight pre-update full GET', async () => {
    let resolveOldGet!: (value: unknown) => void
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: heldDebugSession('9007199254740993') })
    apiMock.getScriptDebugSession.mockReturnValueOnce(new Promise(resolve => { resolveOldGet = resolve })).mockResolvedValue({ session: heldDebugSession('9007199254740994', 'fresh-resynchronized-value') })
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('held-value')
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_action_started', debug_session_id: 'debug-session-1', session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: '9007199254740994', status: 'running' }))
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('held-value')
    await act(async () => { resolveOldGet({ session: heldDebugSession('9007199254740994', 'stale-get-value') }); await Promise.resolve() })
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('stale-get-value')
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 1250)) })
    await flushReact()
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('fresh-resynchronized-value')
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('stale-get-value')
  })

  it.each([false, true])('continues Run To after its socket acknowledgement without replacing newer breakpoints (newer=%s)', async newer => {
    let resolveUpdate!: (value: unknown) => void
    const script = { ...initialScript, actions: [...initialScript.actions, { name: 'Run To target', type: 'GET', target: '/target' }] }
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: heldDebugSession('10') })
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    apiMock.updateScriptDebugBreakpoints.mockReturnValueOnce(new Promise(resolve => { resolveUpdate = resolve }))
    apiMock.resumeScriptDebugSession.mockReturnValueOnce(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => debugOutlineRow(container, 'Run To target')!.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Run to selected action')!.click())
    expect(apiMock.updateScriptDebugBreakpoints).toHaveBeenCalledTimes(1)
    const requested = apiMock.updateScriptDebugBreakpoints.mock.calls[0][1]
    const acknowledgement = { ...heldDebugSession('11', 'acknowledgement-value'), breakpoints: requested }
    const latestBreakpoints = newer ? [{ phase: 'action', action_index: 0, disabled: true }, ...requested] : requested
    const latest = { ...heldDebugSession(newer ? '12' : '11', 'latest-held-value'), breakpoints: latestBreakpoints }
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_breakpoints_updated', debug_session_id: 'debug-session-1', session: latest }))
    expect(apiMock.resumeScriptDebugSession).not.toHaveBeenCalled()
    expect(container.querySelector('.debugger-statusbar')?.textContent).toContain(`${latestBreakpoints.length} breakpoint`)
    await act(async () => { resolveUpdate({ session: acknowledgement }); await Promise.resolve() })
    expect(apiMock.resumeScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
    expect(container.querySelector('.debugger-statusbar')?.textContent).toContain(`${latestBreakpoints.length} breakpoint`)
    expect(container.textContent).not.toContain('acknowledgement-value')
  })

  it.each(['terminal', 'foreign', 'rejected', 'incomplete', 'context reset', 'superseded command', 'session expiry'])('does not continue a delayed Run To after %s', async gate => {
    let resolveUpdate!: (value: unknown) => void, rejectUpdate!: (cause: unknown) => void
    const script = { ...initialScript, actions: [...initialScript.actions, { name: 'Run To target', type: 'GET', target: '/target' }] }
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: heldDebugSession('10') })
    if (gate === 'session expiry') apiMock.getScriptDebugSession.mockResolvedValue({ session: heldDebugSession('10') })
    else apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    apiMock.updateScriptDebugBreakpoints.mockReturnValueOnce(new Promise((resolve, reject) => { resolveUpdate = resolve; rejectUpdate = reject }))
    apiMock.resumeScriptDebugSession.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => debugOutlineRow(container, 'Run To target')!.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Run to selected action')!.click())
    const requested = apiMock.updateScriptDebugBreakpoints.mock.calls[0][1]
    const acknowledgement = { ...heldDebugSession('11', 'acknowledgement-value'), breakpoints: requested }
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_breakpoints_updated', debug_session_id: 'debug-session-1', session: acknowledgement }))
    let expectedResumes = 0
    if (gate === 'terminal') {
      const ended = { ...heldDebugSession('12'), status: 'completed', completed_at: '2026-10-04T00:00:02Z', runtime_state: { ...heldDebugSession('12').runtime_state, state: 'unavailable', reason: 'session_terminal', snapshot: null } }
      await act(async () => socket()({ type: 'script_debug_completed', debug_session_id: 'debug-session-1', session: ended }))
    } else if (gate === 'session expiry') {
      apiMock.getScriptDebugSession.mockRejectedValue(new ApiError('Session not found', 404))
      await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 1250)) })
      await flushReact()
      expect(container.textContent).toContain('Debugger session expired')
    } else if (gate === 'context reset') {
      await act(async () => root.render(<ScriptEditor scriptId="script-2" initialScript={script} projectId="project-2" />))
    } else if (gate === 'superseded command') {
      expect(findButtonByTitle(container, 'Continue')).toBeDefined()
      await act(async () => findButtonByTitle(container, 'Continue')!.click())
      expectedResumes = 1
    }
    await act(async () => {
      if (gate === 'rejected') rejectUpdate(new ApiError('Breakpoint command rejected', 409))
      else if (gate === 'foreign') resolveUpdate({ session: { ...acknowledgement, id: 'foreign-session' } })
      else if (gate === 'incomplete') resolveUpdate({})
      else resolveUpdate({ session: acknowledgement })
      await Promise.resolve()
    })
    expect(apiMock.resumeScriptDebugSession).toHaveBeenCalledTimes(expectedResumes)
  })

  it('continues an acknowledged Run To while keeping runtime privacy suppression sticky', async () => {
    let resolveUpdate!: (value: unknown) => void
    const script = { ...initialScript, actions: [...initialScript.actions, { name: 'Run To target', type: 'GET', target: '/target' }] }
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: heldDebugSession('10') })
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    apiMock.updateScriptDebugBreakpoints.mockReturnValueOnce(new Promise(resolve => { resolveUpdate = resolve }))
    apiMock.resumeScriptDebugSession.mockReturnValueOnce(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => debugOutlineRow(container, 'Run To target')!.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Run to selected action')!.click())
    const requested = apiMock.updateScriptDebugBreakpoints.mock.calls[0][1]
    const acknowledgement = { ...heldDebugSession('11', 'stale-unmasked-value'), breakpoints: requested }
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_breakpoints_updated', debug_session_id: 'debug-session-1', session: { ...heldDebugSession('12', 'private-value'), breakpoints: requested, runtime_evidence_unavailable: true } }))
    await act(async () => { resolveUpdate({ session: acknowledgement }); await Promise.resolve() })
    expect(apiMock.resumeScriptDebugSession).toHaveBeenCalledWith('debug-session-1')
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    expect(container.textContent).not.toContain('private-value')
    expect(container.textContent).not.toContain('stale-unmasked-value')
  })

  it('keeps an explicitly inspected runtime frame source distinct from an older retained event', async () => {
    const event = { phase: 'action', action_index: 0, action_name: 'Earlier request', action_type: 'request', target: '/earlier', success: true, started_at: '2026-10-04T00:00:00Z', completed_at: '2026-10-04T00:00:01Z', duration_ms: 1 }
    const script = { ...initialScript, actions: [initialScript.actions[0], { type: 'http_sequence', name: 'Current sequence', target: '', params: { requests: [{ type: 'request', name: 'Current child', method: 'GET', target: '/child' }] } }] } as ScriptDefinition
    const held = heldDebugSession()
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: { ...held, current_event_index: 0, events: [event], report: { ...held.report, events: [event] }, runtime_state: { ...held.runtime_state, snapshot: { ...held.runtime_state.snapshot, location: { ...held.runtime_state.snapshot.location, action_index: 1, step_path: ['requests[0]'] }, frames: [{ kind: 'phase', phase: 'action', action_index: -1 }, { kind: 'http_sequence', phase: 'action', action_index: 1 }] } } } })
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    const frame = container.querySelector<HTMLButtonElement>('[aria-label="Inspect runtime frame 2 source"]')
    expect(frame).not.toBeNull()
    expect(container.querySelector('[aria-label="Inspect runtime frame 1 source"]')).toBeNull()
    await act(async () => frame!.click())
    const source = container.querySelector('[aria-label="DSL"]')
    expect(source?.querySelector('.script-code-title > span')?.textContent).toBe('actions[1]')
    expect(container.querySelector('.center-tab.active')?.textContent || container.querySelector('.center-tab-panel.active')?.textContent).toContain('DSL')
  })

  it('latches a same-incarnation privacy failure from a stale in-flight GET and hides current/history/download detail', async () => {
    let resolveGet!: (value: unknown) => void
    const retained = { phase: 'action', action_index: 0, action_name: 'Captured', action_type: 'request', target: '/captured', success: true, started_at: '2026-10-04T00:00:00Z', completed_at: '2026-10-04T00:00:01Z', duration_ms: 1, body: 'retained-private-body', extractions: { ordinary: 'retained-private-value' } }
    const held = heldDebugSession('10', 'old-held-private-value')
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ session: { ...held, events: [retained], report: { ...held.report, events: [retained] } } })
    apiMock.getScriptDebugSession.mockReturnValueOnce(new Promise(resolve => { resolveGet = resolve }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_paused', debug_session_id: 'debug-session-1', session: heldDebugSession('11', 'new-held-private-value') }))
    await act(async () => { resolveGet({ session: { ...held, runtime_evidence_unavailable: true } }); await Promise.resolve() })
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    for (const value of ['old-held-private-value', 'new-held-private-value', 'retained-private-body', 'retained-private-value']) expect(container.textContent).not.toContain(value)
    await act(async () => findButtonByTitle(container, 'Download Debug JSON')!.click())
    const exported = downloadTextFileMock.mock.calls[downloadTextFileMock.mock.calls.length - 1][0] as string
    expect(JSON.parse(exported).session.runtime_state).toMatchObject({ state_revision: '11', state: 'unavailable', reason: 'runtime_evidence_unavailable', snapshot: null })
    for (const value of ['old-held-private-value', 'new-held-private-value', 'retained-private-body', 'retained-private-value']) expect(exported).not.toContain(value)
  })

  it('keeps delta-only runtime unavailability sticky across stale session snapshots and clears it for a new run', async () => {
    const retainedReport = {
      group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', success: true,
      events: [{ phase: 'action', action_index: 0, action_name: 'Read products', action_type: 'GET', target: '/api/products', success: true,
        started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 1, body: 'retained-runtime-value', snapshot: { response_body: 'retained-runtime-value', screenshot_base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0nQAAAAASUVORK5CYII=' }, protocol_evidence: { detail: 'retained-runtime-value' }, extractions: { ordinary: 'retained-runtime-value' } }],
    }
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse(retainedReport))
    apiMock.getScriptDebugSession.mockReturnValue(new Promise(() => {}))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    const socket = () => (useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage: (message: unknown) => void }).onMessage
    await act(async () => socket()({ type: 'script_debug_event', debug_session_id: 'debug-session-1', session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: '1', event_index: 0, event: retainedReport.events[0] }))
    // The screenshot is a page artifact in the inspector's Network view.
    const networkPanel = await openInspectorTab(container, 'Network')
    const fullSize = Array.from(networkPanel.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'View full size')
    expect(fullSize).toBeDefined()
    await act(async () => fullSize!.click())
    expect(container.querySelector('[aria-label="Replay Screenshot"]')).not.toBeNull()
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Live Variables')!.click())
    await act(async () => { const select = container.querySelector('[aria-label="Variable watches"] select') as HTMLSelectElement; select.value = 'retained'; select.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('retained-runtime-value')
    await act(async () => socket()({ type: 'script_debug_condition', debug_session_id: 'foreign-session', runtime_evidence_unavailable: true }))
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    await act(async () => socket()({ type: 'script_debug_condition', debug_session_id: 'debug-session-1', session_incarnation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', state_revision: '0', runtime_evidence_unavailable: true }))
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    expect(container.querySelector('[aria-label="Replay Screenshot"]')).toBeNull()
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('retained-runtime-value')
    const terminal = { ...retainedReport, replay_session_id: 'stale-embedded-report', completed_at: '2026-05-14T20:00:02Z', final_variables: { ordinary: 'stale-final-value' }, runtime_evidence_unavailable: false }
    await act(async () => socket()({ type: 'script_debug_completed', debug_session_id: 'debug-session-1', report: terminal,
      session: { ...debugSessionResponse(terminal).session, id: 'stale-embedded-session', runtime_evidence_unavailable: false, logs: [{ message: 'retained-runtime-value' }], raw_output: ['retained-runtime-value'], condition_evidence: { 'action#0#': { left: 'retained-runtime-value', result: true } } } }))
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('stale-final-value')
    expect(container.querySelector('.replay-variable-timeline')).toBeNull()
    await act(async () => socket()({ type: 'script_debug_completed', debug_session_id: 'debug-session-1', session: { ...debugSessionResponse({ ...terminal, replay_session_id: 'debug-session-1' }).session, ...unavailableRuntimeMetadata('debug-session-1', 'completed', '3') } }))
    // A stale terminal DTO must not restore detail through history or downloads.
    expect(container.textContent).not.toContain('retained-runtime-value')
    expect(container.textContent).not.toContain('stale-final-value')
    await act(async () => findButtonByTitle(container, 'Download Debug JSON')!.click())
    const exported = JSON.parse(downloadTextFileMock.mock.calls[downloadTextFileMock.mock.calls.length - 1][0])
    expect(exported.report.runtime_evidence_unavailable).toBe(true)
    expect(exported.session.runtime_evidence_unavailable).toBe(true)
    expect(exported.report.events[0]).toMatchObject({ phase: 'action', action_index: 0, success: true, duration_ms: 1 })
    expect(JSON.stringify(exported)).not.toContain('retained-runtime-value')
    expect(JSON.stringify(exported)).not.toContain('stale-final-value')
    replaySessionIdMock.mockReturnValueOnce('debug-session-2')
    apiMock.startScriptDebugSession.mockResolvedValueOnce({ ...debugSessionResponse(terminal), replay_session_id: 'debug-session-2', debug_session_id: 'debug-session-2', session: { ...debugSessionResponse({ ...terminal, replay_session_id: 'debug-session-2' }).session, ...unavailableRuntimeMetadata('debug-session-2', 'completed', '3') } })
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('stale-final-value')
    await act(async () => { const select = container.querySelector('[aria-label="Variable watches"] select') as HTMLSelectElement; select.value = 'retained'; select.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(container.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('stale-final-value')
  })

  it.each(['session', 'report'] as const)('hides retained variables when terminal polling marks %s evidence unavailable', async source => {
    const running = { group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', success: true, events: [] }
    const terminal = { ...running, completed_at: '2026-05-14T20:00:02Z', final_variables: { ordinary: 'terminal-retained-value' },
      runtime_evidence_unavailable: source === 'report' }
    apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse(running))
    apiMock.getScriptDebugSession.mockResolvedValueOnce(debugSessionResponse(terminal, { runtime_evidence_unavailable: source === 'session' }))
    await act(async () => root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />))
    await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
    await flushReact()
    await returnToDebugger(container)
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="tab"]')).find(button => button.textContent === 'Variables')!.click())
    const watches = container.querySelector('[aria-label="Variable watches"]')
    expect(watches?.textContent).toContain(RUNTIME_VARIABLE_EVIDENCE_UNAVAILABLE)
    expect(watches?.textContent).not.toContain('terminal-retained-value')
    expect(watches?.querySelector('table')).toBeNull()
    expect(watches?.querySelector('details')).toBeNull()
  })

  it('keeps tracking an acknowledged stop until the final WebSocket event arrives', async () => {
    apiMock.startScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'debug-session-1',
      debug_session_id: 'debug-session-1',
      session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'),
        id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http', status: 'running',
        started_at: '2026-05-14T20:00:00Z', current_event_index: -1, events: [],
      },
    })
    apiMock.getScriptDebugSession.mockReturnValueOnce(new Promise(() => {}))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    const runReplayButton = findDebuggerRunButton(container)!
    await act(async () => {
      runReplayButton.click()
      await Promise.resolve()
    })
    await flushReact()

    const socketOptions = useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage?: (message: unknown) => void } | undefined
    await act(async () => {
      socketOptions?.onMessage?.({
        type: 'script_debug_stopped',
        replay_session_id: 'debug-session-1',
        debug_session_id: 'debug-session-1',
        session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'stopped', '2'),
          id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http', status: 'stopped',
          started_at: '2026-05-14T20:00:00Z', current_event_index: -1, events: [],
          report: {
            replay_session_id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http',
            started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
            success: false, events: [],
          },
        },
      })
      await Promise.resolve()
    })

    expect(findDebuggerRunButton(container)?.disabled).toBe(true)
    expect(container.textContent).toContain('Stopping debugger')

    const finalReport = {
      replay_session_id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http',
      started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:02Z',
      success: false, stopped: true, error: '', events: [],
    }
    await act(async () => {
      socketOptions?.onMessage?.({
        type: 'script_debug_stopped',
        replay_session_id: 'debug-session-1',
        debug_session_id: 'debug-session-1',
        report: finalReport,
        session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'stopped', (finalReport.completed_at) ? '3' : '2'),
          id: 'debug-session-1', group: finalReport.group, protocol: finalReport.protocol, status: 'stopped',
          started_at: finalReport.started_at, completed_at: finalReport.completed_at,
          current_event_index: -1, events: [], report: finalReport,
        },
      })
      await Promise.resolve()
    })

    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    // The session bar's badge is the one place the outcome is shown.
    expect(container.querySelector('.debugger-statusbar')?.textContent).not.toContain('Stopped')
    expect(container.textContent).toContain('Restart in step mode')
    expect(container.textContent).not.toContain('Stopping debugger…')
    expect(container.querySelector('.replay-live-badge')?.textContent).toBe('Stopped')
  })

  it('keeps polling an unfinalized stopped session until CompletedAt and the final report are available', async () => {
    apiMock.startScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'debug-session-1',
      debug_session_id: 'debug-session-1',
      session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'running', '1'),
        id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http', status: 'running',
        started_at: '2026-05-14T20:00:00Z', current_event_index: -1, events: [],
      },
    })
    apiMock.getScriptDebugSession
      .mockResolvedValueOnce({
        session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'stopped', '2'),
          id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http', status: 'stopped',
          started_at: '2026-05-14T20:00:00Z', current_event_index: -1, events: [],
          report: {
            replay_session_id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http',
            started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
            success: false, events: [],
          },
        },
      })
      .mockResolvedValue({
        session: {
          ...unavailableRuntimeMetadata('debug-session-1', 'stopped', '3'),
          id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http', status: 'stopped',
          started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:02Z',
          current_event_index: -1, events: [],
          report: {
            replay_session_id: 'debug-session-1', group: 'Checkout Flow-debug', protocol: 'http',
            started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:02Z',
            success: false, stopped: true, error: '', events: [],
          },
        },
      })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession).toHaveBeenCalledTimes(1)
    expect(findDebuggerRunButton(container)?.disabled).toBe(true)
    expect(container.textContent).toContain('Stopping debugger')

    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 1250))
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
  })

  it('reconciles terminal evidence by trusted GET after an early unbound WebSocket and stale running start response', async () => {
    let resolveStart: ((value: unknown) => void) | undefined
    apiMock.startScriptDebugSession.mockReturnValueOnce(new Promise(resolve => {
      resolveStart = resolve
    }))
    apiMock.getScriptRecordingStatus.mockResolvedValueOnce({
      exists: true,
      correlation_usable: true,
      request_count: 1,
      correlation_request_count: 1,
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeDefined()
    await act(async () => {
      runReplayButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const requestedSessionId = apiMock.startScriptDebugSession.mock.calls[0]?.[1]?.replay_session_id as string
    expect(requestedSessionId).toBeTruthy()
    const socketOptions = useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage?: (message: unknown) => void } | undefined
    const terminalReport = {
      replay_session_id: requestedSessionId,
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: false,
      events: [{
        phase: 'action',
        action_index: 0,
        action_name: 'Get Products',
        action_type: 'GET',
        target: '/api/products',
        success: false,
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        duration_ms: 1000,
      }],
    }
    apiMock.getScriptDebugSession.mockResolvedValue({ session: { ...debugSessionResponse(terminalReport).session, ...unavailableRuntimeMetadata(requestedSessionId, 'failed', '3') } })
    await act(async () => {
      socketOptions?.onMessage?.({
        type: 'script_debug_failed',
        replay_session_id: requestedSessionId,
        debug_session_id: requestedSessionId,
        report: terminalReport,
        session: {
          ...unavailableRuntimeMetadata(requestedSessionId, 'failed', (terminalReport.completed_at) ? '3' : '2'),
          id: requestedSessionId,
          group: terminalReport.group,
          protocol: terminalReport.protocol,
          status: 'failed',
          started_at: terminalReport.started_at,
          completed_at: terminalReport.completed_at,
          current_event_index: 0,
          events: terminalReport.events,
          report: terminalReport,
        },
      })
      await Promise.resolve()
    })
    await act(async () => {
      resolveStart?.({
        replay_session_id: requestedSessionId,
        debug_session_id: requestedSessionId,
        session: {
          ...unavailableRuntimeMetadata(requestedSessionId, 'running', '1'),
          id: requestedSessionId,
          group: terminalReport.group,
          protocol: terminalReport.protocol,
          status: 'running',
          started_at: terminalReport.started_at,
          current_event_index: -1,
          events: [],
        },
      })
      await Promise.resolve()
    })
    await flushReact()

    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    expect(container.textContent).not.toContain('Wait for the replay session to finish before diagnosing correlations.')
  })

  it.each([
    ['a network failure', () => new TypeError('network connection closed')],
    ['a 5xx response', () => new ApiError('controller response failed', 503)],
  ])('reconciles an accepted replay after %s before the terminal event', async (_failure, createError) => {
    apiMock.startScriptDebugSession.mockRejectedValueOnce(createError())
    apiMock.getScriptDebugSession.mockImplementationOnce(async (sessionId: string) => ({
      session: {
          ...unavailableRuntimeMetadata(sessionId, 'running', '1'),
        id: sessionId,
        group: 'Checkout Flow-debug',
        protocol: 'http',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        current_event_index: -1,
        events: [],
      },
    }))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    const requestedSessionId = apiMock.startScriptDebugSession.mock.calls[0]?.[1]?.replay_session_id as string
    expect(requestedSessionId).toBeTruthy()
    expect(apiMock.getScriptDebugSession).toHaveBeenCalledWith(requestedSessionId)
    expect(findDebuggerRunButton(container)?.disabled).toBe(true)
    expect(container.textContent).toContain('Running · waiting for next action')
    expect(container.textContent).not.toContain('Replay failed before completion')

    const terminalReport = {
      replay_session_id: requestedSessionId,
      group: 'Checkout Flow-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [],
    }
    const socketOptions = useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage?: (message: unknown) => void } | undefined
    await act(async () => {
      socketOptions?.onMessage?.({
        type: 'script_debug_completed',
        replay_session_id: requestedSessionId,
        debug_session_id: requestedSessionId,
        report: terminalReport,
        session: {
          ...unavailableRuntimeMetadata(requestedSessionId, 'completed', (terminalReport.completed_at) ? '3' : '2'),
          id: requestedSessionId,
          group: terminalReport.group,
          protocol: terminalReport.protocol,
          status: 'completed',
          started_at: terminalReport.started_at,
          completed_at: terminalReport.completed_at,
          current_event_index: -1,
          events: [],
          report: terminalReport,
        },
      })
      await Promise.resolve()
    })
    await flushReact()

    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    expect(container.textContent).toContain('Passed')
    expect(container.textContent).not.toContain('network connection closed')
    expect(container.textContent).not.toContain('controller response failed')
  })

  it('clears replay state immediately when the start request is definitively rejected', async () => {
    apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('invalid replay options', 422))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.getScriptDebugSession).not.toHaveBeenCalled()
    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    expect(container.textContent).toContain('invalid replay options')
    expect(container.textContent).toContain('No debugger session yet')
    expect(container.textContent).not.toContain('Confirming replay start')
  })

  it('reconciles terminal evidence by trusted GET after an early unbound WebSocket and ambiguous start failure', async () => {
    let rejectStart: ((reason: unknown) => void) | undefined
    apiMock.startScriptDebugSession.mockReturnValueOnce(new Promise((_resolve, reject) => {
      rejectStart = reject
    }))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    const requestedSessionId = apiMock.startScriptDebugSession.mock.calls[0]?.[1]?.replay_session_id as string
    const socketOptions = useWebSocketMock.mock.calls[useWebSocketMock.mock.calls.length - 1]?.[0] as { onMessage?: (message: unknown) => void } | undefined
    const terminalReport = {
      replay_session_id: requestedSessionId, group: 'Checkout Flow-debug', protocol: 'http',
      started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z',
      success: true, events: [],
    }
    apiMock.getScriptDebugSession.mockResolvedValue({ session: { ...debugSessionResponse(terminalReport).session, ...unavailableRuntimeMetadata(requestedSessionId, 'failed', '3') } })
    await act(async () => {
      socketOptions?.onMessage?.({
        type: 'script_debug_completed', replay_session_id: requestedSessionId, debug_session_id: requestedSessionId,
        report: terminalReport,
        session: {
          ...unavailableRuntimeMetadata(requestedSessionId, 'completed', (terminalReport.completed_at) ? '3' : '2'),
          id: requestedSessionId, group: terminalReport.group, protocol: terminalReport.protocol, status: 'completed',
          started_at: terminalReport.started_at, completed_at: terminalReport.completed_at,
          current_event_index: -1, events: [], report: terminalReport,
        },
      })
      await Promise.resolve()
    })
    await act(async () => {
      rejectStart?.(new TypeError('network connection closed'))
      await Promise.resolve()
    })
    await flushReact()

    expect(findDebuggerRunButton(container)?.disabled).toBe(false)
    expect(container.textContent).toContain('Passed')
    expect(container.textContent).not.toContain('Replay failed before completion')
    expect(container.textContent).not.toContain('No debugger session yet')
    expect(container.textContent).not.toContain('network connection closed')
  })

  it('allows dismissing a debug panel warning message via its close button', async () => {
    const shakeoutWarning = 'Debugger replay validates one deterministic VUser path; randomized or VUser-partitioned parameter data still requires a scenario shakeout before load execution.'
    apiMock.startScriptDebugSession.mockResolvedValueOnce({
      ...debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'http',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [],
      }),
      warnings: [shakeoutWarning],
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    const warningToast = container.querySelector('.editor-feedback-strip .editor-toast.warning')
    expect(warningToast?.textContent).toContain(shakeoutWarning)

    const closeButton = warningToast?.querySelector('button[aria-label="Close message"]') as HTMLButtonElement | null
    expect(closeButton).not.toBeNull()
    await act(async () => {
      closeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.editor-feedback-strip .editor-toast.warning')).toBeNull()
  })

  it('resizes debugger panels with accessible splitters without the shell header controls', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const utilityResizer = container.querySelector('[aria-label="Resize right sidebar"]') as HTMLDivElement | null
    expect(utilityResizer).toBeTruthy()
    expect(utilityResizer?.getAttribute('aria-controls')).toBe('script-details-panel')
    await act(async () => {
      utilityResizer?.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(Number(utilityResizer?.getAttribute('aria-valuenow'))).toBeGreaterThan(600)
    expect(Number(window.localStorage.getItem('authorUtilityWidth'))).toBeGreaterThan(600)

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) {
      return
    }

    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debuggerShell = container.querySelector('[aria-label="Script Debugger"]')
    expect(debuggerShell).not.toBeNull()
    expect(debuggerShell?.querySelector('.debugger-toolbar')).toBeNull()
    expect(debuggerShell?.textContent).not.toContain('Script Debugger')
    expect(findButtonByTitle(container, 'Reset debugger layout')).toBeUndefined()
    expect(findButtonByTitle(container, 'Maximize')).toBeUndefined()
    expect(findButtonByTitle(container, 'Restore')).toBeUndefined()

    // The merged detail panel is open by default, so its resizer is present.
    const actionsResizer = container.querySelector('[aria-label="Resize actions panel"]') as HTMLDivElement | null
    const panelResizer = container.querySelector('[aria-label="Resize debug panel"]') as HTMLDivElement | null
    const bottomResizer = container.querySelector('[aria-label="Resize bottom panel"]') as HTMLDivElement | null
    expect(actionsResizer).toBeTruthy()
    expect(panelResizer).toBeTruthy()
    expect(bottomResizer).toBeTruthy()
    if (!actionsResizer || !panelResizer || !bottomResizer) {
      return
    }

    expect(actionsResizer.getAttribute('role')).toBe('separator')
    expect(actionsResizer.getAttribute('aria-orientation')).toBe('vertical')
    expect(actionsResizer.getAttribute('aria-valuenow')).toBe('300')
    expect(panelResizer.getAttribute('aria-valuenow')).toBe('360')
    expect(bottomResizer.getAttribute('aria-orientation')).toBe('horizontal')
    expect(bottomResizer.getAttribute('aria-valuenow')).toBe('220')

    await act(async () => {
      actionsResizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
      panelResizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
      bottomResizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
      await Promise.resolve()
    })

    expect(actionsResizer.getAttribute('aria-valuenow')).toBe('324')
    expect(panelResizer.getAttribute('aria-valuenow')).toBe('384')
    expect(bottomResizer.getAttribute('aria-valuenow')).toBe('244')

    await act(async () => {
      panelResizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
      bottomResizer.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(Number(panelResizer.getAttribute('aria-valuenow'))).toBeGreaterThan(600)
    const expectedBottomMax = Math.round(window.innerHeight * 0.5)
    expect(bottomResizer.getAttribute('aria-valuemax')).toBe(String(expectedBottomMax))
    expect(bottomResizer.getAttribute('aria-valuenow')).toBe(String(expectedBottomMax))
  })

  it('surfaces script load failures when fetching by id', async () => {
    apiMock.getScriptAuthoring.mockRejectedValueOnce(new Error('Network unavailable'))

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" />)
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Network unavailable')
  })

  it('keeps protocol read-only when editing an existing script', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })

    const configPanel = container.querySelector('[aria-label="Runtime settings"]')
    expect(configPanel?.textContent).toContain('Protocol')
    expect(configPanel?.textContent).toContain('HTTP API')
    expect(configPanel?.querySelector('select[aria-label="Protocol"]')).toBeNull()
  })

  it('allows protocol selection only for a blank unsaved draft', async () => {
    await act(async () => {
      root.render(<ScriptEditor />)
    })

    const configPanel = container.querySelector('[aria-label="Runtime settings"]')
    const protocolSelect = configPanel?.querySelector('select[aria-label="Protocol"]') as HTMLSelectElement | null
    expect(protocolSelect).not.toBeNull()
    expect(protocolSelect?.value).toBe('http')
    expect(Array.from(protocolSelect?.options || []).some(option => option.value === 'jms-servicebus')).toBe(true)
  })

  it('keeps protocol selection open after the first pick while the seeded step is untouched', async () => {
    await act(async () => {
      root.render(<ScriptEditor />)
    })
    const protocolSelect = () => container.querySelector('[aria-label="Runtime settings"]')?.querySelector('select[aria-label="Protocol"]') as HTMLSelectElement | null
    for (const protocol of ['websocket', 'grpc']) {
      expect(protocolSelect(), protocol).not.toBeNull()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set?.call(protocolSelect()!, protocol)
        protocolSelect()!.dispatchEvent(new Event('change', { bubbles: true }))
      })
    }
    expect(protocolSelect()?.value).toBe('grpc')
    expect(Array.from(protocolSelect()?.options || []).map(option => option.value)).not.toContain('https')
  })

  it('keeps the protocol selector aligned with newer blank script protocols', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={{ ...initialScript, actions: [], protocol: 'kafka' }} />)
    })

    const configPanel = container.querySelector('[aria-label="Runtime settings"]')
    const protocolSelect = configPanel?.querySelector('select[aria-label="Protocol"]') as HTMLSelectElement | null
    expect(protocolSelect).not.toBeNull()
    expect(protocolSelect?.value).toBe('kafka')
    expect(Array.from(protocolSelect?.options || []).some(option => option.value === 'kafka')).toBe(true)
  })

  it('keeps imported draft protocol read-only even before save', async () => {
    const importedDraft: ScriptDefinition = {
      ...initialScript,
      actions: [],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedDraft} />)
    })

    const configPanel = container.querySelector('[aria-label="Runtime settings"]')
    expect(configPanel?.textContent).toContain('Protocol')
    expect(configPanel?.textContent).toContain('HTTP API')
    expect(configPanel?.querySelector('select[aria-label="Protocol"]')).toBeNull()
  })

  it('validates a saved script and renders returned warnings', async () => {
    apiMock.validateScript.mockResolvedValueOnce({
      script_id: 'script-1',
      valid: true,
      issues: [],
      warnings: ['WebKit execution depends on Playwright assets being installed on the controller host.'],
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.validateScript).toHaveBeenCalledWith('script-1')
    const readinessCard = findReadinessCard(container)
    expect(readinessCard?.textContent).toContain('Script validation passed with warnings.')
    expect(readinessCard?.textContent).toContain('WebKit execution depends on Playwright assets being installed on the controller host.')
    expect(container.querySelector('.editor-feedback-strip')?.textContent || '').not.toContain('Script validation passed')
  })

  it('validates unsaved saved-script edits as a draft instead of attesting the stored revision', async () => {
    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findCenterTab(container, 'DSL')?.click()
    })
    await act(async () => {
      findButtonByText(container, 'Full Script JSON')?.click()
    })
    const sourceEditor = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement
    await act(async () => {
      changeTextareaValue(sourceEditor, sourceEditor.value.replace('/login', '/login?draft=1'))
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })

    expect(apiMock.validateScript).not.toHaveBeenCalled()
    expect(apiMock.validateDraftScript).toHaveBeenCalledWith(
      expect.objectContaining({
        actions: [expect.objectContaining({ target: '/login?draft=1' })],
      }),
      'project-1',
      undefined,
      undefined,
      { fingerprint: expect.stringMatching(/^sdf1-[0-9a-f]{16}-[0-9a-f]+$/) },
    )
  })

  it('renders saved script validation issues when validation fails', async () => {
    apiMock.validateScript.mockResolvedValueOnce({
      script_id: 'script-1',
      valid: false,
      issues: ['browser action 1 is missing a selector for browser_click'],
      warnings: ['WebKit device profile requires the WebKit engine.'],
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const readinessCard = findReadinessCard(container)
    expect(readinessCard?.textContent).toContain('browser action 1 is missing a selector for browser_click')
    expect(readinessCard?.textContent).toContain('WebKit device profile requires the WebKit engine.')
    expect(container.querySelector('.editor-feedback-strip')?.textContent || '').not.toContain('browser action 1 is missing a selector')
  })

  it('clears a readiness result whose controller context changed and says why (AUTH-B)', async () => {
    const context = (secrets: string) => ({ version: 1, revision: `vctx1:${secrets}`, secret_reference_limit: 256, components: { capabilities: 'c', policy: 'p', approvals: 'a', secret_references: secrets } })
    // Each focus probe is spaced past the minimum interval.
    let clock = Date.now()
    const now = vi.spyOn(Date, 'now').mockImplementation(() => (clock += 10_000))
    apiMock.validateDraftScript.mockResolvedValueOnce({ script_id: '', valid: true, issues: [], warnings: [], validation_context: context('secrets-a') })
    apiMock.getScriptValidationContext.mockResolvedValue(context('secrets-a'))
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(findReadinessCard(container)?.textContent).toContain('Script validation passed.')

    // An unchanged context keeps the result.
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    await flushReact()
    expect(apiMock.getScriptValidationContext).toHaveBeenCalledWith(expect.objectContaining({ project_id: 'project-1', script: expect.objectContaining({ name: initialScript.name }) }))
    expect(findReadinessCard(container)?.textContent).toContain('Script validation passed.')

    // A rebound project secret makes it stale, with the reason shown.
    apiMock.getScriptValidationContext.mockResolvedValue(context('secrets-b'))
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    await flushReact()
    const card = findReadinessCard(container)?.textContent || ''
    expect(card).not.toContain('Script validation passed.')
    expect(card).toContain('Readiness results no longer apply: project secrets changed since the check. Recheck readiness.')
    now.mockRestore()
  })

  it('treats a newer stored revision as making the result stale (AUTH-B)', async () => {
    const context = { version: 1, revision: 'vctx1:stored', secret_reference_limit: 256, components: { capabilities: 'c', policy: 'p', approvals: 'a', secret_references: 's' } }
    let clock = Date.now()
    const now = vi.spyOn(Date, 'now').mockImplementation(() => (clock += 10_000))
    apiMock.validateScript.mockResolvedValueOnce({ script_id: 'script-1', valid: true, issues: [], warnings: [], validation_context: context })
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(findReadinessCard(container)?.textContent).toContain('Script validation passed.')
    apiMock.getScriptValidationContext.mockRejectedValue(new ApiError('changed', 409, { error: 'changed', code: 'validation_context_revision_changed' }))
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    await flushReact()
    expect(apiMock.getScriptValidationContext).toHaveBeenCalledWith(expect.objectContaining({ project_id: 'project-1', script_id: 'script-1' }))
    const card = findReadinessCard(container)?.textContent || ''
    expect(card).not.toContain('Script validation passed.')
    expect(card).toContain('Readiness results no longer apply: the stored script changed since the check. Recheck readiness.')
    now.mockRestore()
  })

  it('backs off a failing validation-context probe and probes the timer only with focus (AUTH-B)', async () => {
    const context = { version: 1, revision: 'vctx1:a', secret_reference_limit: 256, components: { capabilities: 'c', policy: 'p', approvals: 'a', secret_references: 's' } }
    let clock = 1_000_000
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock)
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false)
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      apiMock.validateDraftScript.mockResolvedValueOnce({ script_id: '', valid: true, issues: [], warnings: [], validation_context: context })
      await act(async () => { root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />) })
      await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushReact()
      expect(findReadinessCard(container)?.textContent).toContain('Script validation passed.')
      apiMock.getScriptValidationContext.mockReset()
      // A window without focus is not probed on the timer.
      clock += 120_000
      await act(async () => { vi.advanceTimersByTime(120_000) })
      expect(apiMock.getScriptValidationContext).not.toHaveBeenCalled()
      // A failed probe doubles the spacing before the next.
      apiMock.getScriptValidationContext.mockRejectedValue(new ApiError('unavailable', 503, { error: 'unavailable' }))
      const focus = async (advance: number) => { clock += advance; await act(async () => { window.dispatchEvent(new Event('focus')) }); await flushReact() }
      await focus(6_000)
      expect(apiMock.getScriptValidationContext).toHaveBeenCalledTimes(1)
      await focus(6_000)
      expect(apiMock.getScriptValidationContext).toHaveBeenCalledTimes(1)
      await focus(6_000)
      expect(apiMock.getScriptValidationContext).toHaveBeenCalledTimes(2)
      // A new result starts afresh: the next probe needs only the base spacing.
      apiMock.validateDraftScript.mockResolvedValueOnce({ script_id: '', valid: true, issues: [], warnings: [], validation_context: context })
      await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushReact()
      await focus(6_000)
      expect(apiMock.getScriptValidationContext).toHaveBeenCalledTimes(3)
      // A window with focus is probed on the timer once the spacing allows.
      hasFocus.mockReturnValue(true)
      apiMock.getScriptValidationContext.mockResolvedValue(context)
      clock += 60_000
      await act(async () => { vi.advanceTimersByTime(60_000) })
      await flushReact()
      expect(apiMock.getScriptValidationContext).toHaveBeenCalledTimes(4)
      expect(findReadinessCard(container)?.textContent).toContain('Script validation passed.')
    } finally {
      vi.useRealTimers()
      hasFocus.mockRestore()
      now.mockRestore()
    }
  })

  it('validates a draft script before save', async () => {
    apiMock.validateDraftScript.mockResolvedValueOnce({
      script_id: '',
      valid: true,
      issues: [],
      warnings: ['Draft browser config will use Chromium defaults.'],
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.validateDraftScript).toHaveBeenCalledWith(expect.objectContaining({
      name: initialScript.name,
      protocol: initialScript.protocol,
    }), 'project-1', undefined, undefined, { fingerprint: expect.stringMatching(/^sdf1-/) })
    const readinessCard = findReadinessCard(container)
    expect(readinessCard?.textContent).toContain('Script validation passed with warnings.')
    expect(readinessCard?.textContent).toContain('Draft browser config will use Chromium defaults.')
    expect(container.querySelector('.editor-feedback-strip')?.textContent || '').not.toContain('Draft browser config')
  })

  it('validates the resolved draft with unblurred data cells and binds the result to it', async () => {
    const pair = authoringFixture({ ...initialScript, parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }], data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' }] })
    apiMock.validateDraftScript.mockResolvedValueOnce({ script_id: '', valid: true, issues: [], warnings: ['bound warning'] })
    await act(async () => { root.render(<KeyboardShortcutProvider><ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialFocusedDataSourceName="users" projectId="project-1" /></KeyboardShortcutProvider>) })
    const cell = container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')!
    await act(async () => { cell.focus(); changeInputValue(cell, 'pending-cell') })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(apiMock.validateScript).not.toHaveBeenCalled()
    const [sent, , , , options] = apiMock.validateDraftScript.mock.calls[0]
    expect(sent.data_sources[0].inline_data).toContain('pending-cell')
    expect(options.fingerprint).toMatch(/^sdf1-/)
    expect(findReadinessCard(container)?.textContent).toContain('bound warning')
  })

  it('refuses a validation result whose echo does not name the draft it was sent', async () => {
    apiMock.validateDraftScript.mockResolvedValueOnce({ script_id: '', valid: true, issues: [], warnings: ['unbound warning'], validated_fingerprint: 'sdf1-0000000000000000-0' })
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    const card = findReadinessCard(container)?.textContent || ''
    expect(card).toContain('did not confirm which draft it validated')
    expect(card).not.toContain('unbound warning')
    expect(findButtonByTitle(container, 'Recheck script readiness')?.disabled).toBe(false)
  })

  it('refuses a stored validation that read a different revision than the editor baseline', async () => {
    apiMock.validateScript.mockResolvedValueOnce({ script_id: 'script-1', valid: true, issues: [], warnings: ['newer revision warning'], validated_content_revision: `scr-v1-${'b'.repeat(64)}` })
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(apiMock.validateScript).toHaveBeenCalledWith('script-1')
    const card = findReadinessCard(container)?.textContent || ''
    expect(card).toContain('stored script changed since this editor loaded it')
    expect(card).not.toContain('newer revision warning')
  })

  it('validates the clean baseline as a draft when the controller attests no stored revision', async () => {
    // An older controller, or a failed durable read, attests no revision.
    apiMock.validateScript.mockResolvedValueOnce({ script_id: 'script-1', valid: true, issues: [], warnings: ['unattested warning'], validated_content_revision: undefined })
    apiMock.validateDraftScript.mockImplementationOnce(async (_script: unknown, _project: unknown, _folder: unknown, _variables: unknown, options?: { fingerprint?: string }) => ({ script_id: '', valid: true, issues: [], warnings: ['draft warning'], validated_fingerprint: options?.fingerprint }))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushReact()
    expect(apiMock.validateScript).toHaveBeenCalledWith('script-1')
    expect(apiMock.validateDraftScript).toHaveBeenCalledTimes(1)
    expect(apiMock.validateDraftScript.mock.calls[0][4]).toEqual({ fingerprint: expect.stringMatching(/^sdf1-/) })
    const card = findReadinessCard(container)?.textContent || ''
    expect(card).toContain('draft warning')
    expect(card).not.toContain('unattested warning')
    expect(card).not.toContain('stored script changed')
  })

  it('ignores a validation response when the editable draft changes in flight', async () => {
    const importedScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {},
        },
      },
    }
    let resolveValidation!: (value: unknown) => void
    apiMock.validateDraftScript.mockReturnValueOnce(new Promise(resolve => {
      resolveValidation = resolve
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} projectId="project-1" />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input')
    expect(validateButton).toBeTruthy()
    expect(nameInput).toBeTruthy()
    if (!validateButton || !nameInput) return

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      changeInputValue(nameInput, 'Checkout Flow Edited While Validating')
    })

    await act(async () => {
      resolveValidation({
        script_id: '',
        valid: true,
        issues: [],
        warnings: ['stale validation warning'],
        runtime_settings_parity: [{
          id: 'logging',
          area: 'Logging',
          concept: 'Extended logging',
          status: 'partial',
          runtime_files: ['default.cfg'],
        }],
        runtime_settings_status_counts: { partial: 1 },
      })
    })
    await flushReact()

    expect(nameInput.value).toBe('Checkout Flow Edited While Validating')
    expect(findReadinessCard(container)?.textContent || '').not.toContain('stale validation warning')
    expect(findButtonByTitle(container, 'Recheck script readiness')?.disabled).toBe(false)
  })

  it('ignores a failed validation once the editable draft changed in flight', async () => {
    let fail!: (reason: unknown) => void
    apiMock.validateDraftScript.mockReturnValueOnce(new Promise((_, reject) => { fail = reject }))
    await act(async () => { root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />) })
    await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'Edited while a failing validation ran') })
    await act(async () => { fail(new Error('late validation failure')) })
    await flushReact()
    expect(findReadinessCard(container)?.textContent || '').not.toContain('late validation failure')
    expect(findButtonByTitle(container, 'Recheck script readiness')?.disabled).toBe(false)
  })

  it('surfaces validation data-source fit and AI guardrail evidence', async () => {
    apiMock.validateDraftScript.mockResolvedValueOnce({
      script_id: '',
      valid: true,
      issues: [],
      warnings: [],
      data_source_fit: {
        status: 'blocked',
        status_counts: { ready: 0, needs_review: 0, blocked: 1 },
        items: [{
          data_source: 'users',
          parameter: 'login_email',
          column: 'email',
          status: 'blocked',
          required_rows: 10,
          available_rows: 3,
          summary: 'Unique data usage requires more rows than the data source provides.',
        }],
      },
      ai_guardrails: {
        status: 'blocked',
        status_counts: { ready: 2, needs_review: 0, blocked: 2 },
        items: [
          { key: 'provenance', status: 'ready', summary: 'AI source provenance is attached.' },
          { key: 'replay_before_save', status: 'blocked', summary: 'AI-generated drafts require replay evidence before promotion.' },
        ],
      },
      authoring_health: {
        score: 58,
        status: 'blocked',
        inputs: [],
      },
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const readinessCard = findReadinessCard(container)
    expect(readinessCard?.textContent).toContain('Authoring Health')
    expect(readinessCard?.textContent).toContain('Blocked · 58')
    expect(readinessCard?.textContent).toContain('Data-Source Fit')
    expect(readinessCard?.textContent).toContain('Unique data usage requires more rows than the data source provides.')
    expect(readinessCard?.textContent).toContain('Source users · Parameter login_email · Column email · 3/10 rows')
    expect(readinessCard?.textContent).toContain('AI Draft Guardrails')
    expect(readinessCard?.textContent).toContain('AI-generated drafts require replay evidence before promotion.')
    expect(container.querySelector('.editor-feedback-strip')?.textContent || '').not.toContain('Authoring Health')
  })

  it('does not mark Approval readiness ready when the completed replay failed', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        browser: { engine: 'chromium', headless: true },
      },
      actions: [{
        name: 'Open home',
        type: 'browser_navigate',
        target: '/',
        selector: '',
        value: '',
      }],
    }
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Checkout Flow-debug',
      protocol: 'browser',
      started_at: '2026-07-23T12:00:00Z',
      completed_at: '2026-07-23T12:00:01Z',
      success: false,
      error: 'browser action failed',
      events: [{
        action_name: 'Open home',
        action_type: 'browser_navigate',
        success: false,
        error_message: 'navigation failed',
      }],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} initiallyDirty projectId="project-1" />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeDefined()
    await act(async () => {
      validateButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeDefined()
    await act(async () => {
      replayButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    await act(async () => {
      findWorkspaceTab(container, 'Author')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const approvalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(approvalItem?.textContent).toContain('needs evidence')
    expect(approvalItem?.textContent).not.toContain('ready')
    expect(approvalItem?.querySelector('button')?.disabled).toBe(true)

  })

  it('does not mark Approval readiness ready when backend validation failed', async () => {
    apiMock.validateDraftScript.mockResolvedValueOnce({
      script_id: '',
      valid: false,
      issues: ['Action 1 is invalid.'],
      warnings: [],
    })
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })

    const approvalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(approvalItem?.textContent).toContain('needs evidence')
    expect(approvalItem?.textContent).not.toContain('ready')

  })

  it('does not carry approval evidence across project scope changes', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-2" />)
    })
    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const approvalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(approvalItem?.textContent).toContain('needs evidence')
    expect(approvalItem?.textContent).not.toContain('ready')
    const debugEvidenceItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Debug Evidence'))
    expect(debugEvidenceItem?.textContent).toContain('missing')
  })

  it('requires a new replay after a configuration change even when the edited draft revalidates', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" />)
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const readyApprovalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(readyApprovalItem?.textContent).toContain('ready')
    await act(async () => {
      findCenterTab(container, 'DSL')?.click()
    })
    await act(async () => {
      findButtonByText(container, 'Full Script JSON')?.click()
    })
    const sourceEditor = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement
    // Only the configuration changes; the actions the replay ran are the same.
    await act(async () => {
      changeTextareaValue(sourceEditor, sourceEditor.value.replace('https://api.example.com', 'https://api2.example.com'))
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const approvalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(approvalItem?.textContent).toContain('needs evidence')
    const debugEvidenceItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Debug Evidence'))
    expect(debugEvidenceItem?.textContent).toContain('stale')
  })

  it('keeps an imported script\'s debug evidence when a recheck only adds derived metadata', async () => {
    const importedScript = { ...initialScript, metadata: { ...(initialScript.metadata || {}), import: { source: 'openapi' } } } as ScriptDefinition
    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} initiallyDirty projectId="project-1" />)
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const debugEvidenceItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Debug Evidence'))
    expect(debugEvidenceItem?.textContent).toContain('passed')
    expect(debugEvidenceItem?.textContent).not.toContain('stale')
  })

  it('requires a new replay after actions change even when the edited draft revalidates', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" />)
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()

    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const readyApprovalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(readyApprovalItem?.textContent).toContain('ready')
    expect(readyApprovalItem?.querySelector('button')?.disabled).toBe(false)
    await act(async () => {
      findCenterTab(container, 'DSL')?.click()
    })
    await act(async () => {
      findButtonByText(container, 'Full Script JSON')?.click()
    })
    const sourceEditor = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement
    expect(sourceEditor.value).toContain('/login')
    await act(async () => {
      changeTextareaValue(sourceEditor, sourceEditor.value.replace('/login', '/login?fresh=1'))
    })
    await act(async () => {
      findButtonByTitle(container, 'Recheck script readiness')?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })

    const approvalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(approvalItem?.textContent).toContain('needs evidence')
    expect(approvalItem?.textContent).not.toContain('ready')
    expect(approvalItem?.querySelector('button')?.disabled).toBe(true)

    await act(async () => {
      findCenterTab(container, 'DSL')?.click()
    })
    await act(async () => {
      findButtonByText(container, 'Full Script JSON')?.click()
    })
    const editedAgain = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement
    await act(async () => {
      changeTextareaValue(editedAgain, editedAgain.value.replace('/login?fresh=1', '/login?fresh=2'))
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })
    await flushReact()
    await act(async () => {
      findWorkspaceTab(container, 'Author')?.click()
    })
    await act(async () => {
      findCenterTab(container, 'Runtime settings')?.click()
    })
    const validationStaleApprovalItem = Array.from(container.querySelectorAll<HTMLElement>('.utility-checklist-item'))
      .find(item => item.textContent?.includes('Approval readiness'))
    expect(validationStaleApprovalItem?.textContent).toContain('needs evidence')
    expect(validationStaleApprovalItem?.textContent).not.toContain('ready')
    expect(validationStaleApprovalItem?.querySelector('button')?.disabled).toBe(true)
  })

  it('uses backend validation preflight for edit-page debug readiness', async () => {
    apiMock.validateDraftScript.mockResolvedValueOnce({
      script_id: '',
      valid: true,
      issues: [],
      warnings: [],
      preflight: {
        valid: false,
        action_count: 1,
        expected_action_count: 1,
        data_source_count: 0,
        parameter_count: 0,
        missing_variables: ['backend_only_account'],
        checks: [
          { id: 'variables', label: 'Variable readiness', status: 'fail', detail: 'backend_only_account' },
        ],
      },
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const configurationTab = findCenterTab(container, 'Runtime settings')
    expect(configurationTab).toBeDefined()
    await act(async () => {
      configurationTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const readinessCard = findReadinessCard(container)
    expect(readinessCard?.textContent).toContain('Variable readiness')
    expect(readinessCard?.textContent).toContain('Missing variable: backend_only_account')
  })

  it('refreshes imported runtime parity metadata from validation responses', async () => {
    const importedScript: ScriptDefinition = {
      ...initialScript,
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {
            runtime_settings_migration_readiness: {
              score_pct: 72,
              blocked: true,
              summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
              blocking_statuses: ['partial'],
              blocking_settings: [
                {
                  id: 'logging',
                  area: 'Logging',
                  concept: 'Log level, error-only, and extended logging options',
                  status: 'partial',
                  runtime_files: ['default.cfg'],
                },
              ],
            },
            runtime_settings_parity: [
              {
                id: 'logging',
                area: 'Logging',
                concept: 'Log level, error-only, and extended logging options',
                status: 'partial',
                runtime_files: ['default.cfg'],
              },
            ],
            runtime_settings_status_counts: {
              partial: 1,
            },
          },
        },
      },
    }

    apiMock.validateDraftScript.mockResolvedValueOnce({
      script_id: '',
      valid: true,
      issues: [],
      warnings: [],
      runtime_settings_parity: [
        {
          id: 'run_logic_iterations',
          area: 'Run Logic',
          concept: 'Iterations',
          status: 'executed',
          runtime_files: ['default.cfg'],
        },
        {
          id: 'logging',
          area: 'Logging',
          concept: 'Log level, error-only, and extended logging options',
          status: 'partial',
          runtime_files: ['default.cfg'],
        },
      ],
      runtime_settings_status_counts: {
        executed: 1,
        partial: 1,
      },
      migration_readiness: {
        score_pct: 80,
        blocked: false,
        summary: 'Migration readiness score 80%. No imported runtime settings matched the selected block statuses: blocked.',
        blocking_statuses: [],
        blocking_settings: [],
        policy: {
          block_statuses: ['blocked'],
        },
      },
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedScript} projectId="project-1" />)
    })

    expect(container.textContent).toContain('72%')
    expect(container.textContent).toContain('Partial: Logging')
    expect(container.textContent).not.toContain('Executed: Run Logic')

    const validateButton = findButtonByTitle(container, 'Recheck script readiness')
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('80%')
    expect(container.textContent).toContain('Executed: Run Logic')
    expect(container.textContent).toContain('Partial: Logging')
    expect(container.textContent).toContain('No imported runtime settings matched the selected block statuses: blocked.')
  })

  it('retries a create under its draft-owned key and creates another script only on an explicit Save as new (AUTH-1)', async () => {
    window.localStorage.clear()
    apiMock.createScript.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" />)
    })
    const save = () => container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')!
    await act(async () => { save().click() })
    await flushReact()
    const key = apiMock.createScriptKeyed.mock.calls[0][3]
    expect(key).toMatch(/^script-create-/)
    expect(container.textContent).not.toContain('Save as new')

    // The retry presents the same key; the controller refuses it because the
    // earlier attempt may have created a script from a different draft.
    apiMock.createScriptKeyed.mockRejectedValueOnce(new ApiError('reused', 409, { error: 'reused', code: 'idempotency_key_reused' }))
    await act(async () => { save().click() })
    await flushReact()
    expect(apiMock.createScriptKeyed.mock.calls[1][3]).toBe(key)
    expect(container.textContent).toContain('may already have created the script')
    const saveAsNew = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save as new')!
    expect(saveAsNew).toBeTruthy()

    apiMock.createScript.mockResolvedValueOnce(savedAuthoringFixture(initialScript, 'created-as-new'))
    await act(async () => { saveAsNew.click() })
    await flushReact()
    expect(apiMock.createScriptKeyed).toHaveBeenCalledTimes(3)
    expect(apiMock.createScriptKeyed.mock.calls[2][3]).not.toBe(key)
  })

  it('deduplicates rapid saves before React commits the pending state', async () => {
    let resolveSave!: (value: { id: string }) => void
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => {
      resolveSave = resolve
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" />)
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')!
    await act(async () => {
      saveButton.click()
      saveButton.click()
    })

    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    await act(async () => {
      resolveSave({ id: 'saved-once' })
      await Promise.resolve()
    })
  })

  it('does not let an older save response overwrite a newly opened project document', async () => {
    let resolveSave!: (value: { id: string }) => void
    const onSave = vi.fn()
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => {
      resolveSave = resolve
    }))
    const nextScript: ScriptDefinition = {
      ...initialScript,
      name: 'Project Two Flow',
      actions: [{ ...initialScript.actions[0], target: '/project-two' }],
    }

    await act(async () => {
      root.render(<KeyboardShortcutProvider><ScriptEditor initialScript={initialScript} initiallyDirty projectId="project-1" onSave={onSave} /></KeyboardShortcutProvider>)
    })
    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')!
    await act(async () => {
      saveButton.click()
      await Promise.resolve()
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={nextScript} initiallyDirty projectId="project-2" onSave={onSave} />)
    })
    await act(async () => {
      resolveSave({ id: 'old-project-save' })
      await Promise.resolve()
    })
    await flushReact()

    expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')?.value).toBe('Project Two Flow')
    expect(onSave).not.toHaveBeenCalled()
    expect(container.textContent).not.toContain('Script saved successfully!')
  })

  it('does not let an older replay start response attach to a newly opened project document', async () => {
    let resolveReplay!: (value: ReturnType<typeof debugSessionResponse>) => void
    apiMock.startDraftScriptDebugSession.mockReturnValueOnce(new Promise(resolve => {
      resolveReplay = resolve
    }))
    const nextScript: ScriptDefinition = {
      ...initialScript,
      name: 'Project Two Replay',
      actions: [{ ...initialScript.actions[0], target: '/project-two' }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} projectId="project-1" />)
    })
    await act(async () => {
      findOpenDebuggerButton(container)?.click()
    })
    await act(async () => {
      findDebuggerRunButton(container)?.click()
      await Promise.resolve()
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={nextScript} projectId="project-2" />)
    })
    await act(async () => {
      resolveReplay(debugSessionResponse({
        group: 'Old project replay',
        protocol: 'http',
        started_at: '2026-07-23T12:00:00Z',
        completed_at: '2026-07-23T12:00:01Z',
        success: true,
        events: [],
      }))
      await Promise.resolve()
    })
    await flushReact()

    expect(container.textContent).not.toContain('Old project replay')
    expect(container.textContent).not.toContain('Debugger completed successfully')
    await act(async () => { findWorkspaceTab(container, 'Author')?.click() })
    expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')?.value).toBe('Project Two Replay')
  })

  it('retains the selected action and undo history when save returns a normalized document', async () => {
    const savedDefinition = { ...initialScript, version: '1.0.1' }
    apiMock.updateScript.mockResolvedValueOnce(savedAuthoringFixture(savedDefinition))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} initialFocusedActionName="Login" />) })
    const name = container.querySelector<HTMLInputElement>('.side-panel-script-name input')!
    await act(async () => { changeInputValue(name, 'Edited locally') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click(); await Promise.resolve() })
    await flushReact()
    // The parent supplies the API response back as initialScript after saving.
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={savedDefinition} />) })
    expect(container.querySelector<HTMLInputElement>('.author-main-action [data-author-field="name"]')?.value).toBe('Login')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Undo document change"]')?.disabled).toBe(false)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')?.disabled).toBe(true)
  })

  it('conditions an existing save on its exact loaded baseline', async () => {
    const pair = authoringFixture(initialScript)
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />) })
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'Conditioned draft') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(apiMock.updateScript).toHaveBeenCalledWith('script-1', expect.objectContaining({ name: 'Conditioned draft' }), pair)
    expect(apiMock.getScriptAuthoring).not.toHaveBeenCalled()
  })

  it('retains structured edits made during a save and its canonical parent echo', async () => {
    const pair = authoringFixture(initialScript)
    let complete!: (saved: ReturnType<typeof savedAuthoringFixture>) => void
    apiMock.updateScript.mockReturnValueOnce(new Promise(resolve => { complete = resolve }))
    const onSave = vi.fn()
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" onSave={onSave} />) })
    const name = () => container.querySelector<HTMLInputElement>('.side-panel-script-name input')!
    await act(async () => { changeInputValue(name(), 'Sent draft') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
    await act(async () => { changeInputValue(name(), 'Edited while saving') })
    const saved = savedAuthoringFixture({ ...pair.projection.script, name: 'Sent draft' })
    await act(async () => { complete(saved) })
    await flushReact()
    expect(name().value).toBe('Edited while saving')
    expect(onSave).toHaveBeenCalledWith(saved, expect.objectContaining({ laterEdits: true, retainedDraft: expect.objectContaining({ name: 'Edited while saving' }) }))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={saved.authoring_projection!.script} initialAuthoring={{ projection: saved.authoring_projection!, etag: `"script-authoring-v1:${saved.content_revision}"` }} projectId="project-1" onSave={onSave} />) })
    expect(name().value).toBe('Edited while saving')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(false)
  })

  it.each([new ApiError('stale', 412), new ApiError('unknown outcome', 503, { code: 'script_save_outcome_unknown' }), new ApiError('audit unavailable', 503, { code: 'script_save_outcome_audit_unavailable' }), new Error('lost response')])('preserves the draft and refuses retry until explicit baseline review: %s', async cause => {
    const pair = authoringFixture(initialScript)
    apiMock.updateScript.mockRejectedValueOnce(cause)
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />) })
    const name = () => container.querySelector<HTMLInputElement>('.side-panel-script-name input')!
    await act(async () => { changeInputValue(name(), 'Retained local draft') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(name().value).toBe('Retained local draft')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
    expect(apiMock.getScriptAuthoring).not.toHaveBeenCalled()
    const newer = authoringFixture({ ...pair.projection.script, config: { ...pair.projection.script.config, base_url: '/new-server' }, folder_id: 'new-folder' }, 'script-1', 'project-1', 'c')
    apiMock.getScriptAuthoring.mockResolvedValueOnce(newer)
    await act(async () => { findButtonByText(container, 'Load current baseline')!.click() })
    await flushReact()
    expect(name().value).toBe('Retained local draft')
    expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
    await act(async () => { findButtonByText(container, 'Diff')!.click() })
    expect(container.querySelector('[aria-label="Script revision field diff"]')!.textContent).toContain('name')
    expect(container.querySelector('[aria-label="Script revision field diff"]')!.textContent).not.toContain('Retained local draft')
    await act(async () => { findButtonByText(container, 'Reapply draft')!.click() })
    expect(name().value).toBe('Retained local draft')
    expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(apiMock.updateScript).toHaveBeenLastCalledWith('script-1', expect.objectContaining({ name: 'Retained local draft', folder_id: 'new-folder', config: expect.objectContaining({ base_url: '/new-server' }) }), newer)
  })

  it('retains JSON edits after a conflict and discards only on explicit reload', async () => {
    const pair = authoringFixture(initialScript)
    apiMock.updateScript.mockRejectedValueOnce(new ApiError('stale', 412))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />) })
    await act(async () => { findCenterTab(container, 'DSL')!.click() })
    const editor = () => container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')!
    await act(async () => { changeTextareaValue(editor(), editor().value.replace('/login', '/login?local=1')) })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(editor().value).toContain('/login?local=1')
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ ...pair.projection.script, name: 'Remote revision' }, 'script-1', 'project-1', 'd'))
    await act(async () => { findButtonByText(container, 'Load current baseline')!.click() })
    await flushReact()
    expect(editor().value).toContain('/login?local=1')
    await act(async () => { changeTextareaValue(editor(), '{"name":"Incomplete conflicting draft",') })
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
    await act(async () => { findButtonByText(container, 'Reload script and discard draft')!.click() })
    expect(editor().value).not.toContain('/login?local=1')
    expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!.value).toBe('Remote revision')
  })

  it('does not admit a late baseline into a different editor project', async () => {
    let complete!: (pair: ReturnType<typeof authoringFixture>) => void
    apiMock.getScriptAuthoring.mockReturnValueOnce(new Promise(resolve => { complete = resolve }))
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} initialAuthoring={null} projectId="project-1" />) })
    const other = authoringFixture({ ...initialScript, name: 'Other project' }, 'script-2', 'project-2', 'c')
    await act(async () => { root.render(<ScriptEditor scriptId="script-2" initialScript={other.projection.script} initialAuthoring={other} projectId="project-2" />) })
    await act(async () => { complete(authoringFixture(initialScript)) })
    expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!.value).toBe('Other project')
    expect(container.textContent).not.toContain('server baseline loaded after')
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('adopts version/ref-key normalization after its own unblurred cell flush', async () => {
    const pair = authoringFixture({ ...initialScript, parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }], data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' }] })
    const onSave = vi.fn()
    apiMock.updateScript.mockImplementationOnce(async (id: string, draft: ScriptDefinition) => savedAuthoringFixture({ ...draft, version: '2.0', ref_key: 'NORMALIZED' }, id))
    await act(async () => { root.render(<KeyboardShortcutProvider><ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialFocusedDataSourceName="users" projectId="project-1" onSave={onSave} /></KeyboardShortcutProvider>) })
    const cell = container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')!
    await act(async () => { cell.focus(); changeInputValue(cell, 'flushed-value') })
    await act(async () => { cell.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true })) })
    await flushReact()
    expect(apiMock.updateScript.mock.calls[0][1].data_sources[0].inline_data).toContain('flushed-value')
    expect(onSave.mock.calls[0]).toHaveLength(1)
    expect(onSave.mock.calls[0][0].script).toMatchObject({ version: '2.0', ref_key: 'NORMALIZED' })
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
  })

  it('retains a focused cell typed during save through canonical parent echo and the next save', async () => {
    const pair = authoringFixture({ ...initialScript, parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }], data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' }] })
    let complete!: (saved: ReturnType<typeof savedAuthoringFixture>) => void
    apiMock.updateScript.mockReturnValueOnce(new Promise(resolve => { complete = resolve }))
    const onSave = vi.fn()
    const render = async (document = pair.projection.script, baseline = pair, retainedDraft?: ScriptDefinition) => { await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={document} initialAuthoring={baseline} initialRetainedDraft={retainedDraft} initialFocusedDataSourceName="users" projectId="project-1" onSave={onSave} />) }) }
    await render()
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'Sent cell draft') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    const cell = () => container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')!
    await act(async () => { cell().focus(); changeInputValue(cell(), 'late-focused-value') })
    const saved = savedAuthoringFixture({ ...pair.projection.script, name: 'Sent cell draft', version: '2.0', ref_key: 'NORMALIZED' })
    await act(async () => { complete(saved) })
    await flushReact()
    const retained = onSave.mock.calls[0][1].retainedDraft
    expect(retained.data_sources[0].inline_data).toContain('late-focused-value')
    await render(saved.authoring_projection!.script, { projection: saved.authoring_projection!, etag: `"script-authoring-v1:${saved.content_revision}"` }, retained)
    expect(cell().value).toBe('late-focused-value')
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(apiMock.updateScript.mock.calls[1][1].data_sources[0].inline_data).toContain('late-focused-value')
    expect(apiMock.updateScript.mock.calls[1][1]).toMatchObject({ version: '2.0', ref_key: 'NORMALIZED' })
  })

  it.each(['structured', 'invalid JSON'])('retains %s edits through the real create-to-edit surface remount', async mode => {
    let complete!: (saved: ReturnType<typeof savedAuthoringFixture>) => void
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => { complete = resolve }))
    function Surface() {
      const [ack, setAck] = useState<{ saved: StoredScript; options?: ScriptSaveOptions } | null>(null)
      const pair = ack ? { projection: ack.saved.authoring_projection!, etag: `"script-authoring-v1:${ack.saved.content_revision}"` } : null
      return <Suspense fallback={<div>Loading editor</div>}><ScriptsAuthoringSurface subView={ack ? 'edit' : 'create'}
        draftScript={initialScript} draftInitiallyDirty={true} draftEditorFocus={null} draftReturnTarget={null} authoringNotice={null}
        editingId={ack?.saved.id || null} editingScript={pair?.projection.script || null} editingAuthoring={pair}
        editingRetainedDraft={ack?.options?.retainedDraft} editingRetainedJsonText={ack?.options?.retainedJsonText}
        projectId="project-1" onSaved={(saved, options) => setAck({ saved, options })} onOpenLibrary={vi.fn()} onOpenCreateOptions={vi.fn()} onImported={vi.fn()} onEditDraft={vi.fn()} onReturnToDraftSource={vi.fn()} /></Suspense>
    }
    await act(async () => { root.render(<Surface />) })
    await flushReact()
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    if (mode === 'structured') {
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'Late created draft') })
    } else {
      await act(async () => { findCenterTab(container, 'DSL')!.click() })
      const text = container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')!
      await act(async () => { changeTextareaValue(text, '{"name":"Incomplete local draft",') })
    }
    await act(async () => { complete(savedAuthoringFixture(initialScript, 'created-script')) })
    await flushReact()
    if (mode === 'structured') {
      expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!.value).toBe('Late created draft')
      expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(false)
    } else {
      await act(async () => { findCenterTab(container, 'DSL')!.click() })
      expect(container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')!.value).toBe('{"name":"Incomplete local draft",')
      expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
    }
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
  })

  it('retains failed canonical-read handoff without an implicit read or write retry', async () => {
    await act(async () => { root.render(<ScriptEditor scriptId="saved-retained" initialScript={{ ...initialScript, name: 'Retained local snapshot' }} initialAuthoring={null}
      initialRetainedDraft={{ ...initialScript, name: 'Retained local snapshot' }} initialRetainedNeedsReview={true}
      initialRetainedJsonText={'{"name":"Incomplete retained JSON",'} initialRetainedCreatedSecretNames={['UNACKNOWLEDGED_ENTRY']} projectId="project-1" />) })
    await flushReact()
    expect(apiMock.getScriptAuthoring).not.toHaveBeenCalled()
    expect(apiMock.updateScript).not.toHaveBeenCalled()
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.disabled).toBe(true)
    await act(async () => { findCenterTab(container, 'DSL')!.click() })
    expect(container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')!.value).toBe('{"name":"Incomplete retained JSON",')
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ ...initialScript, name: 'Current server document' }, 'saved-retained'))
    await act(async () => { findButtonByText(container, 'Load current baseline')!.click() })
    await flushReact()
    expect(apiMock.getScriptAuthoring).toHaveBeenCalledTimes(1)
    await act(async () => { findButtonByText(container, 'Reload script and discard draft')!.click() })
    expect(container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')!.value).toContain('Current server document')
    expect(apiMock.updateScript).not.toHaveBeenCalled()
  })

  it('uses the observed application placement for editor secret review', async () => {
    const authoredDocument = { ...initialScript, actions: [{ name: 'Auth', type: 'request', method: 'GET', target: '/', headers: { Authorization: 'Bearer {{secret.APP_REFERENCE}}' } }] }
    const pair = authoringFixture(authoredDocument)
    pair.projection.library_placement.application_id = 'observed-application'
    apiMock.getScriptSecretStatus.mockResolvedValue({ required: ['APP_REFERENCE'], missing: ['APP_REFERENCE'], configured: [], bindings: [] })
    apiMock.getApplicationSecretStatuses.mockResolvedValue({ secrets: [{ name: 'APP_REFERENCE', configured: false }] })
    apiMock.listApplicationSecrets.mockResolvedValue({ secrets: [] })
    apiMock.getApplicationSecretUsage.mockResolvedValue({ name: 'APP_REFERENCE', usage_revision: 'app-usage', consumer_count: 0, reference_count: 0, consumers: null })
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />) })
    await flushReact()
    await act(async () => { findButtonByText(container, 'Configure secrets')!.click() })
    await flushReact()
    expect(apiMock.getApplicationSecretStatuses).toHaveBeenCalledWith('observed-application', ['APP_REFERENCE'])
    expect(apiMock.listApplicationSecrets).toHaveBeenCalledWith('observed-application')
    expect(apiMock.getApplicationSecretUsage).toHaveBeenCalledWith('observed-application', 'APP_REFERENCE', { limit: 50 })
    expect(document.body.textContent).toContain('Use existing application or project secret')
  })

  it('keeps created-name provenance within the actual editor resource', async () => {
    const first = authoringFixture(initialScript)
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={first.projection.script} initialAuthoring={first} initialRetainedCreatedSecretNames={['A_DEDICATED_VALUE']} projectId="project-1" />) })
    const next = authoringFixture({ ...initialScript, name: 'Other resource' }, 'script-2', 'project-2')
    await act(async () => { root.render(<ScriptEditor scriptId="script-2" initialScript={next.projection.script} initialAuthoring={next} initialRetainedCreatedSecretNames={['B_DEDICATED_VALUE']} projectId="project-2" />) })
    apiMock.updateScript.mockRejectedValueOnce(new ApiError('Definite validation rejection', 422))
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'B retained draft') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    await flushReact()
    expect(container.textContent).toContain('B_DEDICATED_VALUE was already created')
    expect(container.textContent).not.toContain('A_DEDICATED_VALUE')
  })

  it('rejects an old saved callback after secret-status refresh crosses editor scope', async () => {
    const pair = authoringFixture(initialScript)
    let complete!: (value: unknown) => void
    apiMock.getScriptSecretStatus.mockResolvedValueOnce({ required: [], missing: [], configured: [] }).mockReturnValueOnce(new Promise(resolve => { complete = resolve }))
    const onSave = vi.fn()
    await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" onSave={onSave} />) })
    await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!, 'Previous resource saved') })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click() })
    expect(apiMock.getScriptSecretStatus).toHaveBeenCalledTimes(2)
    const next = authoringFixture({ ...initialScript, name: 'New resource' }, 'script-2', 'project-2')
    await act(async () => { root.render(<ScriptEditor scriptId="script-2" initialScript={next.projection.script} initialAuthoring={next} projectId="project-2" onSave={onSave} />) })
    await act(async () => { complete({ required: [], missing: [], configured: [] }) })
    expect(onSave).not.toHaveBeenCalled()
    expect(container.querySelector<HTMLInputElement>('.side-panel-script-name input')!.value).toBe('New resource')
  })

  it('passes the stored script response through the save callback', async () => {
    const onSave = vi.fn()
    apiMock.createScript.mockResolvedValueOnce({
      id: 'script-saved-1',
      name: 'Saved Callback Flow',
      protocol: initialScript.protocol,
      version: initialScript.version,
      created_at: '2026-05-17T00:00:00Z',
      script: { ...initialScript, name: 'Saved Callback Flow' },
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} onSave={onSave} />)
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }
    // A script not yet in the library saves as it stands, and never reads as saved.
    expect(saveButton.disabled).toBe(false)
    expect((saveButton.getAttribute('data-tooltip') || saveButton.getAttribute('title'))).toBe('Save script')
    expect(container.querySelector('.script-status-chip')?.textContent).toContain('Not saved')

    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')
    expect(nameInput).toBeTruthy()
    if (!nameInput) {
      return
    }

    await act(async () => {
      changeInputValue(nameInput, 'Saved Callback Flow')
      await Promise.resolve()
    })

    expect(saveButton.disabled).toBe(false)
    expect((saveButton.getAttribute('data-tooltip') || saveButton.getAttribute('title'))).toBe('Save script')

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({
      id: 'script-saved-1',
      name: 'Saved Callback Flow',
    }), { retainedDraft: expect.objectContaining({ name: 'Saved Callback Flow', actions: initialScript.actions }) })
    expect(container.textContent).toContain('Script saved successfully!')
    // While the page opens the script just created it reads as saved, not new.
    expect(container.querySelector('.script-status-chip')?.textContent).toContain('Saved')
    expect(container.querySelector('.script-status-chip')?.textContent).not.toContain('Not saved')
  })

  it('queues a new runner-backed Java Vuser script for approval instead of creating it', async () => {
    // POST /scripts answers 409 for a java_vuser script with java_vuser_run
    // actions, so saving one from the editor was simply broken. It now creates
    // a governed authoring session; approval stays a separate, explicit act.
    const onSave = vi.fn()
    const onApprovalQueued = vi.fn()
    apiMock.createAuthoringSession.mockResolvedValueOnce({
      id: 'java-authoring-session-1',
      source: 'manual',
      name: 'Java Checkout Flow',
      status: 'reviewing',
      created_at: '2026-05-17T00:00:00Z',
      updated_at: '2026-05-17T00:00:00Z',
      last_accessed_at: '2026-05-17T00:00:00Z',
    })

    const javaScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'java_vuser',
      name: 'Java Checkout Flow',
      actions: [{ name: 'Java action', type: 'java_vuser_run', target: '', params: { method: 'action' } }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" onSave={onSave} onApprovalQueued={onApprovalQueued} />)
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButton).toBeTruthy()
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      source: 'manual',
      status: 'reviewing',
      name: 'Java Checkout Flow',
      draft: expect.objectContaining({ protocol: 'java_vuser', name: 'Java Checkout Flow' }),
      idempotency_key: expect.stringContaining('script-editor-java-vuser'),
    }))
    // No library script exists yet, so onSave must not fire and the copy must
    // not claim the script was saved.
    expect(onApprovalQueued).toHaveBeenCalledWith({ sessionId: 'java-authoring-session-1', name: 'Java Checkout Flow', projectId: 'project-1', folderId: null }, { laterEdits: false })
    expect(onSave).not.toHaveBeenCalled()
    expect(container.textContent).toContain('queued for approval')
    expect(container.textContent).not.toContain('Script saved successfully!')

    // The editor deliberately stays dirty: a queued session is not a library
    // script, so the baseline must not move and the navigation guard must stay
    // armed. Clearing it here would make the editor claim work was saved that
    // does not exist until someone approves it.
    const saveButtonAfter = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    expect(saveButtonAfter?.disabled).toBe(false)
    expect((saveButtonAfter?.getAttribute('data-tooltip') || saveButtonAfter?.getAttribute('title'))).toBe('Save script')
  })

  it('carries the editor folder onto the authoring session', async () => {
    // The whole backend folder_id path exists to receive this. Without it every
    // reviewed Java script is filed at the project root regardless of where the
    // author was working.
    apiMock.createAuthoringSession.mockResolvedValueOnce({
      id: 'java-authoring-session-folder',
      source: 'manual',
      name: 'Java Folder Flow',
      status: 'reviewing',
      created_at: '2026-05-17T00:00:00Z',
      updated_at: '2026-05-17T00:00:00Z',
      last_accessed_at: '2026-05-17T00:00:00Z',
    })

    const javaScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'java_vuser',
      name: 'Java Folder Flow',
      actions: [{ name: 'Java action', type: 'java_vuser_run', target: '', params: { method: 'action' } }],
    }

    await act(async () => {
      root.render(
        <ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" folderId="folder-7" />,
      )
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      folder_id: 'folder-7',
    }))
  })

  it('reuses one authoring session when an unchanged Java draft is saved twice', async () => {
    // The content-derived idempotency key is what stops a re-save (or a lost
    // reply) from opening a second review session for the same draft.
    apiMock.createAuthoringSession.mockResolvedValue({
      id: 'java-authoring-session-repeat',
      source: 'manual',
      name: 'Java Repeat Flow',
      status: 'reviewing',
      created_at: '2026-05-17T00:00:00Z',
      updated_at: '2026-05-17T00:00:00Z',
      last_accessed_at: '2026-05-17T00:00:00Z',
    })

    const javaScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'java_vuser',
      name: 'Java Repeat Flow',
      actions: [{ name: 'Java action', type: 'java_vuser_run', target: '', params: { method: 'action' } }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" />)
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    for (let attempt = 0; attempt < 2; attempt++) {
      await act(async () => {
        saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        await Promise.resolve()
      })
      await flushReact()
    }

    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(2)
    const [first, second] = apiMock.createAuthoringSession.mock.calls
    expect(first[0].idempotency_key).toBe(second[0].idempotency_key)
  })

  it('still creates review-only Java Vuser scripts directly', async () => {
    // The backend gate is narrower than the protocol: a Java draft with no
    // executable runner actions saves through POST /scripts as before.
    apiMock.createScript.mockResolvedValueOnce({
      id: 'java-review-only-1',
      name: 'Java Review Only',
      protocol: 'java_vuser',
      version: '1',
      created_at: '2026-05-17T00:00:01Z',
      script: { ...initialScript, protocol: 'java_vuser', name: 'Java Review Only' },
    })

    const javaScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'java_vuser',
      name: 'Java Review Only',
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" />)
    })

    const saveButton = container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.createAuthoringSession).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalled()
    expect(container.textContent).toContain('Script saved successfully!')
  })

  it('guards dirty editor close and clears the guard after a successful save', async () => {
    const onClose = vi.fn()
    apiMock.createScript.mockResolvedValueOnce({
      id: 'script-saved-guard',
      name: 'Guarded Checkout Flow',
      protocol: initialScript.protocol,
      version: initialScript.version,
      created_at: '2026-05-17T00:00:00Z',
      script: { ...initialScript, name: 'Guarded Checkout Flow' },
    })

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={initialScript} onClose={onClose} />
        </NavigationGuardProvider>,
      )
    })

    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')
    expect(nameInput).not.toBeNull()
    await act(async () => {
      changeInputValue(nameInput!, 'Guarded Checkout Flow')
      await Promise.resolve()
    })

    const closeButton = container.querySelector<HTMLButtonElement>('button[aria-label="Close script editor"]')
    expect(closeButton).not.toBeNull()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Close script editor"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(onClose).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Create script has unsaved changes')

    const saveChangesButton = findButtonByText(container, 'Save changes')
    expect(saveChangesButton).not.toBeUndefined()

    await act(async () => {
      saveChangesButton!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Guarded Checkout Flow',
    }), undefined, undefined)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Unsaved changes')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Close script editor"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('Unsaved changes')
  })

  it('returns to its source through its own guard only, keeping the open source\'s', async () => {
    // The page holds back the return that follows a save in the same turn,
    // so nothing may be awaited between onSave and the return.
    let laterTurn = false
    const returnedInLaterTurn: boolean[] = []
    const onReturn = vi.fn(() => { returnedInLaterTurn.push(laterTurn) })
    const onSave = vi.fn<(...args: unknown[]) => void>(() => { setTimeout(() => { laterTurn = true }, 0) })
    const discardReview = vi.fn()
    apiMock.createScript.mockResolvedValueOnce({
      id: 'script-saved-on-return', name: 'Edited Converted Flow', protocol: initialScript.protocol, version: initialScript.version,
      created_at: '2026-10-09T00:00:00Z', script: { ...initialScript, name: 'Edited Converted Flow' },
    })
    // The import review stays open behind the editor, holding unsaved drafts.
    function OpenReview() {
      useUnsavedWorkGuard('enterprise-archive-import', 'LoadRunner import review', true, discardReview)
      return null
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <OpenReview />
          <ScriptEditor initialScript={initialScript} onSave={onSave} returnTarget={{ label: 'Back to Converted Script', description: 'Return to the converted archive review.', retainedGuardIds: ['enterprise-archive-import'], onReturn }} />
        </NavigationGuardProvider>,
      )
    })
    expect(container.querySelector('.authoring-return-bar')?.textContent).toContain('Return to the converted archive review.')
    const backButton = findButtonByText(container, 'Back to Converted Script')!
    // An unedited draft leaves at once.
    await act(async () => { backButton.click(); await Promise.resolve() })
    expect(onReturn).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Unsaved changes')

    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')!
    await act(async () => { changeInputValue(nameInput, 'Edited Converted Flow'); await Promise.resolve() })
    await act(async () => { backButton.click(); await Promise.resolve() })
    expect(onReturn).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('Create script has unsaved changes')
    expect(container.textContent).not.toContain('LoadRunner import review')

    // Save changes saves, then the return goes ahead (the page decides where
    // a saved script opens).
    await act(async () => { findButtonByText(container, 'Save changes')!.click(); await Promise.resolve() })
    await flushReact()
    expect(onSave.mock.calls[0]?.[0]).toEqual(expect.objectContaining({ id: 'script-saved-on-return' }))
    expect(onReturn).toHaveBeenCalledTimes(2)
    expect(returnedInLaterTurn).toEqual([false, false])
    expect(container.textContent).not.toContain('Unsaved changes')
    expect(discardReview).not.toHaveBeenCalled()
  })

  it('shares a save still running when Save changes is chosen on the way back', async () => {
    let finishCreate!: () => void
    apiMock.createScript.mockImplementationOnce(() => new Promise(resolve => {
      finishCreate = () => resolve({
        id: 'script-running-save', name: 'Running Save', protocol: initialScript.protocol, version: initialScript.version,
        created_at: '2026-10-09T00:00:00Z', script: { ...initialScript, name: 'Running Save' },
      })
    }))
    const onReturn = vi.fn()
    const onSave = vi.fn()
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={initialScript} onSave={onSave} returnTarget={{ label: 'Back to Converted Script', onReturn }} />
        </NavigationGuardProvider>,
      )
    })
    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')!
    await act(async () => { changeInputValue(nameInput, 'Running Save'); await Promise.resolve() })
    const saveButton = container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')
    expect(saveButton).toBeTruthy()
    await act(async () => { saveButton!.click(); await Promise.resolve() })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)

    // Back while the save is still running, then Save changes in the prompt.
    await act(async () => { findButtonByText(container, 'Back to Converted Script')!.click(); await Promise.resolve() })
    expect(container.textContent).toContain('Create script has unsaved changes')
    await act(async () => { findButtonByText(container, 'Save changes')!.click(); await Promise.resolve() })
    await act(async () => { finishCreate(); await Promise.resolve() })
    await flushReact()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(onSave).toHaveBeenCalledTimes(1)
    expect(onReturn).toHaveBeenCalledTimes(1)
    expect(container.textContent).not.toContain('Save did not complete')
    expect(container.textContent).not.toContain('Unsaved changes')
  })

  it('keeps the prompt open when the running save it shared misses later edits', async () => {
    let finishCreate!: () => void
    apiMock.createScript.mockImplementationOnce(() => new Promise(resolve => {
      finishCreate = () => resolve({
        id: 'script-older-save', name: 'First Name', protocol: initialScript.protocol, version: initialScript.version,
        created_at: '2026-10-09T00:00:00Z', script: { ...initialScript, name: 'First Name' },
      })
    }))
    const onReturn = vi.fn()
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={initialScript} onSave={vi.fn()} returnTarget={{ label: 'Back to Converted Script', onReturn }} />
        </NavigationGuardProvider>,
      )
    })
    const nameInput = () => container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')!
    await act(async () => { changeInputValue(nameInput(), 'First Name'); await Promise.resolve() })
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!.click(); await Promise.resolve() })
    // An edit made while that save runs, then Back and Save changes.
    await act(async () => { changeInputValue(nameInput(), 'Second Name'); await Promise.resolve() })
    await act(async () => { findButtonByText(container, 'Back to Converted Script')!.click(); await Promise.resolve() })
    await act(async () => { findButtonByText(container, 'Save changes')!.click(); await Promise.resolve() })
    await act(async () => { finishCreate(); await Promise.resolve() })
    await flushReact()
    expect(onReturn).not.toHaveBeenCalled()
    expect(container.textContent).toContain('edits made since it started are not saved yet')
    expect(nameInput().value).toBe('Second Name')
  })

  it('keeps the prompt open when a running Java Vuser queue it shared misses later edits', async () => {
    let finishQueue!: () => void
    apiMock.createAuthoringSession.mockImplementationOnce(() => new Promise(resolve => {
      finishQueue = () => resolve({
        id: 'java-session-running', source: 'manual', name: 'Java Flow A', status: 'reviewing',
        created_at: '2026-10-09T00:00:00Z', updated_at: '2026-10-09T00:00:00Z', last_accessed_at: '2026-10-09T00:00:00Z',
      })
    }))
    const onReturn = vi.fn()
    const onApprovalQueued = vi.fn()
    const javaScript: ScriptDefinition = {
      ...initialScript, protocol: 'java_vuser', name: 'Java Flow A',
      actions: [{ name: 'Java action', type: 'java_vuser_run', target: '', params: { method: 'action' } }],
    }
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" onApprovalQueued={onApprovalQueued} returnTarget={{ label: 'Back to Converted Script', onReturn }} />
        </NavigationGuardProvider>,
      )
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')!.click(); await Promise.resolve() })
    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(1)
    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')!
    await act(async () => { changeInputValue(nameInput, 'Java Flow B'); await Promise.resolve() })
    await act(async () => { findButtonByText(container, 'Back to Converted Script')!.click(); await Promise.resolve() })
    await act(async () => { findButtonByText(container, 'Save changes')!.click(); await Promise.resolve() })
    await act(async () => { finishQueue(); await Promise.resolve() })
    await flushReact()
    expect(onApprovalQueued).toHaveBeenCalledWith(expect.objectContaining({ sessionId: 'java-session-running' }), { laterEdits: true })
    expect(onReturn).not.toHaveBeenCalled()
    expect(container.textContent).toContain('edits made since it started are not saved yet')
    expect(nameInput.value).toBe('Java Flow B')
  })

  it('refuses a second create while the saved script is still opening', async () => {
    apiMock.createScript.mockResolvedValueOnce({
      id: 'script-opening', name: 'Opening Flow', protocol: initialScript.protocol, version: initialScript.version,
      created_at: '2026-10-09T00:00:00Z', script: { ...initialScript, name: 'Opening Flow' },
    })
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <ScriptEditor initialScript={initialScript} initiallyDirty onSave={vi.fn()} onClose={onClose} />
        </NavigationGuardProvider>,
      )
    })
    const save = () => container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')!
    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')!
    await act(async () => { changeInputValue(nameInput, 'Opening Flow'); await Promise.resolve() })
    await act(async () => { save().click(); await Promise.resolve() })
    await flushReact()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    // The page has not opened the saved script yet: Save is off and says why.
    await act(async () => { changeInputValue(nameInput, 'Opening Flow Edited'); await Promise.resolve() })
    expect(save().disabled).toBe(true)
    expect(save().getAttribute('data-tooltip') || save().getAttribute('title')).toBe('The saved script is opening')
    // Leaving through the prompt explains it too, and creates nothing.
    await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-label="Close script editor"]')!.click(); await Promise.resolve() })
    await act(async () => { findButtonByText(container, 'Save changes')!.click(); await Promise.resolve() })
    await flushReact()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(onClose).not.toHaveBeenCalled()
    // The prompt itself gives the reason, not a validation failure.
    expect(container.querySelector('.unsaved-changes-modal [role="alert"]')?.textContent).toBe('This script was saved and is opening. Edits made after it was saved are not kept.')
    expect(container.textContent).not.toContain('Save did not complete')
  })

  it('renders the new Web HTTP/HTML runtime sections from the draft model', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Runtime settings'),
    )
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    async function clickRuntimeCategory(label: string) {
      const button = runtimeGroupPill(container, label)
      expect(button).toBeTruthy()
      if (!button) return
      await act(async () => {
        button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }

    let shownSection = 'runlogic'
    const activeRuntimeBodyText = () => runtimeSectionText(container, shownSection)

    await clickRuntimeCategory('Run logic')

    expect(activeRuntimeBodyText()).not.toContain('Block Scheduling')
    expect(activeRuntimeBodyText()).toContain('Imported source runtime settings')
    expect(activeRuntimeBodyText()).toContain('Shared iteration quota')
    expect(activeRuntimeBodyText()).toContain('Shared transaction limit')
    expect(activeRuntimeBodyText()).toContain('Workload arrival model')
    // The shared option label (runtimeSelectOptionLabel), as every other surface names it.
    expect(activeRuntimeBodyText()).toContain('Workload arrival modelClosedOpen')

    await clickRuntimeCategory('Logging')
    shownSection = 'log'

    expect(activeRuntimeBodyText()).toContain('Parameter substitution')
    expect(activeRuntimeBodyText()).not.toContain('Block Scheduling')
    expect(container.querySelector('.logging-settings-layout')).toBeTruthy()
    expect(container.querySelector('.logging-checkbox-group.runtime-checkbox-list')).toBeTruthy()
    // on_error_only + run-evidence redaction + the three extended_options toggles.
    expect(activeRuntimeBodyText()).toContain('Redact script credentials in run evidence')
    expect(container.querySelectorAll('.logging-checkbox-group .checkbox-label')).toHaveLength(5)

    await clickRuntimeCategory('Web HTTP/HTML compatibility')

    const attributesArea = Array.from(container.querySelectorAll('textarea')).find(area =>
      area.getAttribute('placeholder') === 'env=perf\nregion=east',
    ) as HTMLTextAreaElement | undefined
    const checkText = container.querySelector<HTMLInputElement>('input[aria-label="Content check 1 text"]')
    const dfeArea = Array.from(container.querySelectorAll('textarea')).find(area =>
      area.getAttribute('placeholder') === 'base64\ngzip mode=decode\njson_to_xml',
    ) as HTMLTextAreaElement | undefined

    expect(attributesArea?.value).toContain('env=perf')
    expect(checkText?.value).toBe('Access Denied')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Content check 1 scope"]')?.value).toBe('any_response')
    expect(dfeArea?.value).toContain('base64')
    expect(container.textContent).toContain('Network emulation')
    expect(container.textContent).toContain('Simulated jitter (ms)')
    expect(container.textContent).toContain('Simulated packet loss (%)')
    expect(container.textContent).toContain('Data formatting')
  })

  it('surfaces mobile browser authoring controls and forwards them to browser replay', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
          slow_mo_ms: 25,
          touch_mode: true,
          orientation: 'portrait',
          client_metrics: true,
          capture_screenshots: 'per_action',
          download_resources: 'recorded',
          viewport: { width: 393, height: 852 },
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Runtime settings'),
    )
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const httpTransportButton = runtimeGroupPill(container, 'HTTP transport') as HTMLButtonElement | undefined
    expect(httpTransportButton).toBeTruthy()
    if (!httpTransportButton) {
      return
    }

    await act(async () => {
      httpTransportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const browserEmulationTab = runtimeGroupPill(container, 'Browser (Playwright)') as HTMLButtonElement | undefined
    expect(browserEmulationTab).toBeTruthy()
    if (!browserEmulationTab) {
      return
    }

    await act(async () => {
      browserEmulationTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Each group shows the Playwright toggles the catalog files under it.
    const browserToggleRows = () => Array.from(container.querySelectorAll('.browser-emulation-checkbox-list label.checkbox-label'))
    const openGroup = async (groupId: string) => {
      await act(async () => {
        runtimeGroupPill(container, groupId)!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    expect(browserToggleRows().map(row => row.textContent)).toEqual([
      'Run browser headless',
      'Revalidate cached pages every visit',
      'New browser context each iteration',
      'Simulate a new user on each iteration',
      'Clear cache when simulating a new user',
    ])
    // The two cache switches default to on, so they are Default / Enabled / Disabled selects.
    for (const path of ['config.browser.cache_enabled', 'config.browser.cache_content_urls']) {
      expect(container.querySelector<HTMLSelectElement>(`[data-catalog-path="${path}"] select`)?.selectedOptions[0].textContent, path).toBe('Default (enabled)')
    }
    await openGroup('errors_logging_diagnostics')
    expect(browserToggleRows().map(row => row.textContent)).toEqual([
      'Collect web vitals client metrics',
      'Capture document navigation metrics',
      'Capture interaction evidence',
    ])
    await openGroup('security_proxy_auth')
    expect(browserToggleRows().map(row => row.textContent)).toEqual([
      'Allow reviewed custom JavaScript',
      'Allow review-gated browser steps',
    ])
    expect(browserToggleRows().every(row => row.querySelector('input[type="checkbox"]'))).toBe(true)

    await openGroup('target_identity')
    expect(container.textContent).toContain('Browser engine')
    expect(container.textContent).toContain('Emulated device profile')
    expect(container.textContent).toContain('Viewport width')
    expect(container.textContent).toContain('Viewport height')
    expect(browserToggleRows().map(row => row.textContent)).toEqual(['Enable touch input emulation'])

    const deviceProfileSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'iphone_15_pro')
      && Array.from(select.options).some(option => option.value === 'desktop_1080p'),
    ) as HTMLSelectElement | undefined
    expect(deviceProfileSelect).toBeTruthy()
    if (!deviceProfileSelect) {
      return
    }

    await act(async () => {
      deviceProfileSelect.value = 'iphone_15_pro'
      deviceProfileSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const engineSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'chromium')
      && Array.from(select.options).some(option => option.value === 'webkit'),
    ) as HTMLSelectElement | undefined
    expect(engineSelect?.value).toBe('webkit')
    expect(Array.from(engineSelect?.options || []).find(option => option.value === 'webkit')?.textContent).toBe('WebKit')
    expect(container.textContent).toContain('WebKit execution requires Playwright WebKit assets installed on the controller host. Run go run github.com/playwright-community/playwright-go/cmd/playwright@v0.5700.1 install webkit before running browser tests or replay sessions.')

    const scriptJsonTab = findCenterTab(container, 'DSL')
    expect(scriptJsonTab).toBeDefined()
    await act(async () => {
      scriptJsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const actionItem = container.querySelector('.action-item') as HTMLDivElement | null
    expect(actionItem).toBeTruthy()
    if (!actionItem) {
      return
    }

    await act(async () => {
      actionItem.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('browser_tap')
    expect(container.textContent).toContain('browser_long_press')
    expect(container.textContent).toContain('browser_swipe')

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledWith(expect.objectContaining({
      browser: expect.objectContaining({
        engine: 'webkit',
        headless: true,
        slow_mo_ms: 25,
        device_profile: 'iphone_15_pro',
        touch_mode: true,
        orientation: 'portrait',
        client_metrics: true,
        capture_screenshots: 'per_action',
        viewport: { width: 393, height: 852 },
      }),
      script: expect.objectContaining({
        protocol: 'browser',
        config: expect.objectContaining({
          browser: expect.objectContaining({
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            client_metrics: true,
          }),
        }),
      }),
    }))
  })

  it('runs Browser Replay with per-action screenshots and updates the cockpit from timeline selection', async () => {
    const replayReport = {
      group: 'Checkout Flow-debug',
      protocol: 'browser',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:02Z',
      success: true,
      runtime_profile: {
        browser_engine: 'chromium',
        device_profile: 'desktop_1080p',
        capture_mode: 'per_action',
        headless: true,
      },
      events: [
        {
          phase: 'action',
          action_index: 0,
          action_name: 'Open Home',
          action_type: 'browser_navigate',
          target: '/',
          success: true,
          started_at: '2026-05-14T20:00:00Z',
          completed_at: '2026-05-14T20:00:01Z',
          duration_ms: 76,
          page_url: 'https://shop.example.com/',
          page_title: 'Home',
          screenshot_base64: btoa('home-png'),
          dom_summary: { title: 'Home', ready_state: 'complete', visible_text: ['Home'] },
        },
        {
          phase: 'action',
          action_index: 1,
          action_name: 'Submit Search',
          action_type: 'browser_click',
          target: '#old-submit',
          selector: '#old-submit',
          success: true,
          started_at: '2026-05-14T20:00:01Z',
          completed_at: '2026-05-14T20:00:02Z',
          duration_ms: 91,
          page_url: 'https://shop.example.com/search?q=boots',
          page_title: 'Search Results',
          screenshot_base64: btoa('search-png'),
          console_entries: [{ level: 'info', text: 'Search completed' }],
          network_entries: [{ method: 'GET', url: 'https://shop.example.com/api/search?q=boots', status_code: 200, duration_ms: 18 }],
          dom_summary: { title: 'Search Results', ready_state: 'complete', visible_text: ['Boots'] },
        },
      ],
    }
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse(replayReport))

    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
          capture_screenshots: 'on_error',
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
        {
          name: 'Submit Search',
          type: 'browser_click',
          target: '#old-submit',
          selector: '#old-submit',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    expect(container.querySelector('.debugger-evidence-hint')).toBeNull()
    expect(container.textContent).not.toContain('About debug evidence')

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledWith(expect.objectContaining({
      browser: expect.objectContaining({
        capture_screenshots: 'per_action',
      }),
      script: expect.objectContaining({
        config: expect.objectContaining({
          browser: expect.objectContaining({
            capture_screenshots: 'on_error',
          }),
        }),
      }),
    }))
    await returnToDebugger(container)
    expect(findCenterTab(container, 'Browser Replay')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-browser-evidence')).not.toBeNull()
    expect(container.querySelector('.debugger-center [aria-label="Variable watches"]')).not.toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-center-tablist button[role="tab"]')).find(button => button.textContent?.trim() === 'Run configuration')?.click()
    })
    expect(container.querySelector('.debugger-center .debug-effective-settings')).not.toBeNull()
    expect(container.querySelector('.debug-session-disclosures .debug-effective-settings')).toBeNull()
    expect(container.querySelector('.debugger-rail > .debug-breakpoint-controls')).not.toBeNull()
    expect(container.querySelector('.selected-evidence-header')?.textContent).toContain('Search Results')

    const firstTimelineRow = debugOutlineRow(container, 'Open Home')
    expect(firstTimelineRow).toBeTruthy()
    if (!firstTimelineRow) {
      return
    }

    await act(async () => {
      firstTimelineRow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(debugOutlineRow(container, 'Open Home')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.selected-evidence-header')?.textContent).toContain('Home')
  })

  it('applies suggested browser selectors through editor history', async () => {
    const replayReport = {
      group: 'Checkout Flow-debug',
      protocol: 'browser',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:02Z',
      success: false,
      events: [
        {
          phase: 'action',
          action_index: 0,
          action_name: 'Open Home',
          action_type: 'browser_navigate',
          target: '/',
          success: true,
          started_at: '2026-05-14T20:00:00Z',
          completed_at: '2026-05-14T20:00:01Z',
          duration_ms: 76,
          page_url: 'https://shop.example.com/',
          page_title: 'Home',
          screenshot_base64: btoa('home-png'),
        },
        {
          phase: 'action',
          action_index: 1,
          action_name: 'Submit Search',
          action_type: 'browser_click',
          target: '#old-submit',
          selector: '#old-submit',
          success: false,
          error_message: 'button not found',
          started_at: '2026-05-14T20:00:01Z',
          completed_at: '2026-05-14T20:00:02Z',
          duration_ms: 91,
          page_url: 'https://shop.example.com/search',
          page_title: 'Search',
          screenshot_base64: btoa('search-png'),
          diagnosis: {
            category: 'selector',
            severity: 'error',
            cause: 'Selector did not match an element.',
            evidence: 'The DOM exposes a stable test id.',
            action: 'Use the suggested locator.',
            suggested_locator: '[data-testid="search-submit"]',
          },
        },
      ],
    }
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse(replayReport))

    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
          capture_screenshots: 'on_error',
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
        {
          name: 'Submit Search',
          type: 'browser_click',
          target: '#old-submit',
          selector: '#old-submit',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const applyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Use suggested selector'))
    expect(applyButton).toBeTruthy()
    if (!applyButton) {
      return
    }

    await act(async () => {
      applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Updated selector for Submit Search.')
    const scriptJsonTab = findCenterTab(container, 'DSL')
    expect(scriptJsonTab).toBeTruthy()
    if (!scriptJsonTab) {
      return
    }

    await act(async () => {
      scriptJsonTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const fullScriptJsonButton = findButtonByText(container, 'Full Script JSON')
    expect(fullScriptJsonButton).toBeDefined()
    await act(async () => {
      fullScriptJsonButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const activeJsonEditor = () => container.querySelector('.center-tab-panel.active textarea') as HTMLTextAreaElement | null
    const parseActiveEditorScript = () => {
      const parsed = JSON.parse(activeJsonEditor()?.value || '{}') as { script?: ScriptDefinition } & ScriptDefinition
      return parsed.script || parsed
    }
    const repairedScript = parseActiveEditorScript()
    expect(repairedScript.actions[1].selector).toBe('[data-testid="search-submit"]')

    const authorTab = findWorkspaceTab(container, 'Author')
    expect(authorTab).toBeTruthy()
    if (!authorTab) {
      return
    }

    await act(async () => {
      authorTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const undoButton = findButtonByTitle(container, 'Undo document change')
    expect(undoButton).toBeTruthy()
    if (!undoButton) {
      return
    }
    expect(undoButton.textContent?.trim()).toBe('')
    expect(undoButton.querySelector('svg')).not.toBeNull()

    await act(async () => {
      undoButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await act(async () => { findCenterTab(container, 'DSL')?.click() })
    const restoredScript = parseActiveEditorScript()
    expect(restoredScript.actions[1].selector).toBe('#old-submit')
  })

  it('renders browser_select actions with selector and value fields', async () => {
    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'chromium',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Choose Country',
          type: 'browser_select',
          target: '#country',
          selector: '#country',
          value: 'United States',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const actionItem = container.querySelector('.action-item') as HTMLDivElement | null
    expect(actionItem).toBeTruthy()
    if (!actionItem) {
      return
    }

    await act(async () => {
      actionItem.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('browser_select')
    expect(container.textContent).toContain('Selector Override')
    expect(container.textContent).toContain('Value')
  })

  it('renders replay start warnings returned by the browser replay API', async () => {
    replaySessionIdMock.mockReturnValueOnce('browser-replay-1')
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'browser-replay-1',
      warnings: ['WebKit controller host is missing the Playwright browser cache warmup.'],
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'running', '1'),
        id: 'browser-replay-1',
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        updated_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })

    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        browser: {
          engine: 'webkit',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('.editor-toast.warning')).not.toBeNull()
    expect(container.textContent).toContain('WebKit controller host is missing the Playwright browser cache warmup.')
  })

  it('renders replay preflight, pinned failure diagnosis, and variable timeline', async () => {
    replaySessionIdMock.mockReturnValueOnce('diagnostic-replay-1')
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'diagnostic-replay-1',
      debug_session_id: 'diagnostic-replay-1',
      preflight: {
        valid: false,
        action_count: 1,
        expected_action_count: 1,
        data_source_count: 0,
        parameter_count: 0,
        missing_variables: ['account_id'],
        checks: [
          { id: 'variables', label: 'Variable readiness', status: 'fail', detail: 'account_id' },
        ],
      },
      session: {
          ...unavailableRuntimeMetadata('diagnostic-replay-1', 'failed', '3'),
        id: 'diagnostic-replay-1',
        mode: 'replay',
        group: 'Checkout Flow-debug',
        protocol: 'http',
        log_level: 'debug',
        status: 'failed',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        current_event_index: 0,
        preflight: {
          valid: false,
          action_count: 1,
          expected_action_count: 1,
          data_source_count: 0,
          parameter_count: 0,
          missing_variables: ['account_id'],
          checks: [
            { id: 'variables', label: 'Variable readiness', status: 'fail', detail: 'account_id' },
          ],
        },
        report: {
          group: 'Checkout Flow-debug',
          protocol: 'http',
          started_at: '2026-05-14T20:00:00Z',
          completed_at: '2026-05-14T20:00:01Z',
          success: false,
          error: 'forbidden session expired',
          final_variables: { csrf: 'token-1' },
          diagnosis_summary: {
            failure_count: 1,
            categories: { auth_session: 1 },
            first_failure_action: 'Get Account',
            first_failure_cause: 'forbidden session expired',
          },
          artifact_manifest: {
            replay_id: 'diagnostic-replay-1',
            script_hash: 'abc123',
            network_entries: 0,
            console_entries: 0,
            screenshots: 0,
            snapshots: 0,
          },
          events: [
            {
              event_id: 'diagnostic-replay-1:action:000:000',
              phase: 'action',
              action_name: 'Get Account',
              action_type: 'GET',
              method: 'GET',
              target: '/accounts/{{var.account_id}}',
              status_code: 403,
              success: false,
              error_message: 'forbidden session expired',
              started_at: '2026-05-14T20:00:00Z',
              completed_at: '2026-05-14T20:00:01Z',
              duration_ms: 42,
              extractions: { csrf: 'token-1' },
              diagnosis: {
                category: 'auth_session',
                severity: 'error',
                cause: 'forbidden session expired',
                evidence: 'The target returned an authentication/session signal during replay.',
                action: 'Refresh login/session setup.',
              },
              repair_suggestions: [
                {
                  id: 'diagnostic-replay-1:repair-session',
                  title: 'Refresh session setup',
                  description: 'Draft a setup change for login, cookies, or CSRF extraction.',
                  draft_patch_type: 'repair_auth_session',
                },
              ],
            },
          ],
        },
        events: [],
      },
    })

    const diagnosticScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          name: 'Get Account',
          type: 'GET',
          method: 'GET',
          target: '/accounts/{{var.account_id}}',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={diagnosticScript} />)
    })

    const configurationTab = findCenterTab(container, 'Runtime settings')
    expect(configurationTab).toBeDefined()
    await act(async () => {
      configurationTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const readinessCard = Array.from(container.querySelectorAll('.utility-card'))
      .find(card => card.textContent?.includes('Ready for debug?'))
    expect(readinessCard?.textContent).toContain('Preflight')
    expect(readinessCard?.textContent).toContain('Missing variable: account_id')

    const debugTab = findOpenDebuggerButton(container)
    expect(debugTab).toBeTruthy()
    if (!debugTab) {
      return
    }
    await act(async () => {
      debugTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const settingsButton = findButtonByTitle(container, 'Session overrides')
    expect(settingsButton).toBeTruthy()
    if (!settingsButton) {
      return
    }

    await act(async () => {
      settingsButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const runtimeDocument = container.querySelector('[aria-label="Runtime settings"]')
    expect(runtimeDocument?.textContent).not.toContain('Preflight')
    expect(runtimeDocument?.textContent).not.toContain('Missing variable: account_id')

    const replayButton = findDebuggerRunButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)
    expect(container.querySelector('.replay-failure-pin')).toBeNull() // selected failure already shows the diagnosis
    expect(container.textContent).toContain('Auth Session')
    expect(container.textContent).toContain('Refresh session setup')

    // The variable timeline lives in the merged detail panel's Variables tab.
    const variablesTab = Array.from(container.querySelectorAll('.debugger-center-tablist button')).find(button => button.textContent?.trim() === 'Variables') as HTMLButtonElement | undefined
    expect(variablesTab).toBeDefined()
    await act(async () => {
      variablesTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Variable Timeline')
    expect(container.textContent).toContain('csrf')
  })

  it('exports the current browser replay session as JSON', async () => {
    replaySessionIdMock.mockReturnValueOnce('browser-replay-1')
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce({
      replay_session_id: 'browser-replay-1',
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'running', '1'),
        id: 'browser-replay-1',
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })
    apiMock.getScriptDebugSession.mockResolvedValueOnce({
      session: {
          ...unavailableRuntimeMetadata('browser-replay-1', 'running', '1'),
        id: 'browser-replay-1',
        group: 'Checkout Flow-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })

    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        browser: {
          engine: 'chromium',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()

    const exportButton = findButtonByTitle(container, 'Download Debug JSON')
    expect(exportButton).toBeTruthy()
    if (!exportButton) {
      return
    }

    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(downloadTextFileMock).toHaveBeenCalledTimes(1)
    const [content, filename] = downloadTextFileMock.mock.calls[0]
    expect(filename).toBe('checkout-flow-browser-replay-1-debug.json')
    const parsed = JSON.parse(content)
    expect(parsed.schema_version).toBe('apexload.script_debug_export.v1')
    expect(parsed.replay_session_id).toBe('browser-replay-1')
    expect(parsed.script).toMatchObject({
      name: 'Checkout Flow',
      protocol: 'browser',
    })
    expect(parsed.replay_options).toMatchObject({
      group_name: 'Checkout Flow-debug',
      ignore_think_time: true,
      start_paused: false,
      network_trace: true,
      iterations: 1,
      session_override_paths: [],
      seed_variable_names: [],
    })
    expect(parsed.session).toMatchObject({
      id: 'browser-replay-1',
      status: 'running',
    })
    expect(parsed.report).toMatchObject({
      group: 'Checkout Flow-debug',
      protocol: 'browser',
    })
    expect(container.textContent).toContain('Exported debugger session JSON.')

    downloadTextFileMock.mockResolvedValueOnce('cancelled')
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()
    expect(container.textContent).toContain('Export cancelled.')
    expect(container.textContent).not.toContain('Exported debugger session JSON.')

    downloadTextFileMock.mockRejectedValueOnce(new Error('disk is full'))
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()
    expect(container.textContent).toContain('disk is full')
    expect(container.textContent).not.toContain('Exported debugger session JSON.')

    downloadTextFileMock.mockRejectedValueOnce(new Error('This generated file is too large for the desktop save bridge (maximum 16 MiB).'))
    await act(async () => {
      exportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    await flushReact()
    expect(container.textContent).toContain('too large for the desktop save bridge')
    expect(container.textContent).not.toContain('Exported debugger session JSON.')
  })

  it('renders replay validation warnings returned on failed browser replay start', async () => {
    apiMock.startDraftScriptDebugSession.mockRejectedValueOnce(Object.assign(new Error('Replay validation failed'), {
      payload: {
        issues: ['browser engine webkit requires a reachable Playwright runtime'],
        warnings: ['Install Playwright WebKit assets on the controller host before retrying.'],
      },
    }))

    const browserScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'browser',
      config: {
        ...initialScript.config,
        browser: {
          engine: 'webkit',
          headless: true,
        },
      },
      actions: [
        {
          name: 'Open Home',
          type: 'browser_navigate',
          target: '/',
          selector: '',
          value: '',
          capture: { screenshot: false, full_page: false, html: false },
          think_time_after: true,
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={browserScript} />)
    })

    const replayButton = findDebuggerRunButton(container, 'Run Browser Replay')
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('browser engine webkit requires a reachable Playwright runtime')
    expect(container.textContent).toContain('Install Playwright WebKit assets on the controller host before retrying.')
  })

  it('round-trips DFE chain options in the compatibility editor', async () => {
    const scriptWithDFEOptions: ScriptDefinition = {
      ...initialScript,
      config: {
        ...initialScript.config,
        web_runtime: {
          ...initialScript.config.web_runtime,
          data_formatting: {
            auto_detect: true,
            chain: [{ type: 'gzip', options: { mode: 'decode' } }, { type: 'html_unescape' }],
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithDFEOptions} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Runtime settings'),
    )
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const compatibilityToggle = runtimeGroupPill(container, 'Web HTTP/HTML compatibility')
    expect(compatibilityToggle).toBeTruthy()
    if (!compatibilityToggle) {
      return
    }

    await act(async () => {
      compatibilityToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Streaming settings apply runtime pacing to media-like HTTP responses.')
    expect(container.textContent).not.toContain('Streaming settings are compatibility-only today')

    const dfeArea = Array.from(container.querySelectorAll('textarea')).find(area =>
      area.getAttribute('placeholder') === 'base64\ngzip mode=decode\njson_to_xml',
    ) as HTMLTextAreaElement | undefined

    expect(dfeArea).toBeTruthy()
    if (!dfeArea) {
      return
    }

    expect(dfeArea.value).toContain('gzip mode=decode')
    expect(dfeArea.value).toContain('html_unescape')

    const nameInput = container.querySelector<HTMLInputElement>('.side-panel-script-name input[placeholder="My_Test_Script"]')
    expect(nameInput).toBeTruthy()
    if (!nameInput) {
      return
    }

    await act(async () => {
      const valueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
      valueSetter?.call(dfeArea, 'gzip mode=decode\nhtml_unescape')
      dfeArea.dispatchEvent(new Event('input', { bubbles: true }))
      dfeArea.dispatchEvent(new Event('change', { bubbles: true }))
      changeInputValue(nameInput, 'DFE Round Trip')
    })

    expect(dfeArea.value).toBe('gzip mode=decode\nhtml_unescape')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Save Script'),
    )
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        web_runtime: expect.objectContaining({
          data_formatting: {
            auto_detect: true,
            chain: [{ type: 'gzip', options: { mode: 'decode' } }, { type: 'html_unescape' }],
          },
        }),
      }),
    }), undefined, undefined)
  })

  it('edits proxy routing from the Web HTTP/HTML RTS panel', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Runtime settings'),
    )
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const compatibilityToggle = runtimeGroupPill(container, 'Web HTTP/HTML compatibility')
    expect(compatibilityToggle).toBeTruthy()
    if (!compatibilityToggle) {
      return
    }

    await act(async () => {
      compatibilityToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Proxy routing')
    expect(container.textContent).toContain('proxy mode')
    expect(container.textContent).toContain('bypass hosts')

    // The panel names the proxy settings and opens the one editor for them.
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open proxy settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const proxyModeSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'system' && option.textContent?.includes('environment proxy')),
    ) as HTMLSelectElement | undefined
    const proxyUrlInput = Array.from(container.querySelectorAll('input')).find(input =>
      input.getAttribute('placeholder') === 'http://proxy.example.test:8080',
    ) as HTMLInputElement | undefined
    const bypassArea = Array.from(container.querySelectorAll('textarea')).find(area =>
      area.getAttribute('placeholder') === 'localhost\n*.internal.example.com',
    ) as HTMLTextAreaElement | undefined

    expect(proxyModeSelect?.value).toBe('custom')
    expect(proxyUrlInput?.value).toBe('http://proxy.example.test:8080')
    expect(bypassArea).toBeTruthy()
    expect(proxyUrlInput).toBeTruthy()
    expect(proxyModeSelect).toBeTruthy()
    if (!proxyModeSelect || !proxyUrlInput || !bypassArea) {
      return
    }

    await act(async () => {
      const valueSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      valueSetter?.call(proxyUrlInput, 'http://edge-proxy.example.test:8080')
      proxyUrlInput.dispatchEvent(new Event('input', { bubbles: true }))
      proxyUrlInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await act(async () => {
      const valueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')?.set
      valueSetter?.call(bypassArea, 'localhost\n*.internal.example.com')
      bypassArea.dispatchEvent(new Event('input', { bubbles: true }))
      bypassArea.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const saveButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Save Script'),
    )
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        http: expect.objectContaining({
          proxy_mode: 'custom',
          proxy: expect.objectContaining({
            url: 'http://edge-proxy.example.test:8080',
            no_proxy: ['localhost', '*.internal.example.com'],
          }),
        }),
      }),
    }), undefined, undefined)
  })

  it('renders the action workspace with insights in the contextual right sidebar', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const contentGrid = container.querySelector('.actions-content-grid')
    const sidebar = container.querySelector('.actions-sidebar')
    const utilitySidebar = container.querySelector('.editor-utility-sidebar')

    expect(contentGrid).not.toBeNull()
    expect(sidebar?.parentElement).toBe(contentGrid)
    expect(utilitySidebar?.parentElement).toBe(contentGrid)
    expect(container.querySelector('.action-detail')).toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')

    const firstAction = container.querySelector('.action-item')
    await act(async () => {
      firstAction?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.action-detail')).toBeNull()
    expect(container.querySelector('.editor-utility-sidebar')?.classList.contains('context-inspector')).toBe(true)
    expect(container.querySelector('.editor-utility-sidebar .side-pane-header')?.textContent).toContain('Action context')
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.editor-utility-sidebar .action-editor-panel')).toBeNull()
    expect(container.querySelector('.script-code-inline-inspector .action-editor-panel')).toBeNull()

    expect(Array.from(container.querySelectorAll('.script-json-sidebar-tab')).map(button => button.textContent?.trim())).toEqual([
      'Context',
      'Help',
      'Agent',
    ])
    expect(container.querySelector('.json-source-map')).toBeNull()
  })

  it('collapses and restores the outline side panel from the author workspace', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const contentGrid = container.querySelector('.actions-content-grid')
    const sidebar = container.querySelector('.actions-sidebar')
    expect(contentGrid).not.toBeNull()
    expect(sidebar).not.toBeNull()
    expect(sidebar?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.actions-sidebar .editor-outline-nav')?.textContent).not.toContain('Outline')

    const collapseOutlineSidebar = container.querySelector('.actions-sidebar button[aria-label="Collapse outline side panel"]') as HTMLButtonElement | null
    expect(collapseOutlineSidebar).not.toBeNull()
    await act(async () => {
      collapseOutlineSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const collapsedSidebar = container.querySelector('.actions-sidebar')
    expect(contentGrid?.classList.contains('author-outline-collapsed')).toBe(true)
    expect(collapsedSidebar?.classList.contains('collapsed')).toBe(true)
    expect(collapsedSidebar?.querySelector('.editor-outline-nav')).toBeNull()

    const expandOutlineSidebar = container.querySelector('.actions-sidebar button[aria-label="Expand outline side panel"]') as HTMLButtonElement | null
    expect(expandOutlineSidebar).not.toBeNull()
    expect(expandOutlineSidebar?.textContent).toContain('Outline')
    await act(async () => {
      expandOutlineSidebar?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(contentGrid?.classList.contains('author-outline-collapsed')).toBe(false)
    expect(container.querySelector('.actions-sidebar')?.classList.contains('collapsed')).toBe(false)
    expect(container.querySelector('.actions-sidebar .editor-outline-nav')?.textContent).not.toContain('Outline')
    expect(container.querySelector('.actions-sidebar .script-action-navigator')).not.toBeNull()
  })

  it('parameterizes selected body text from the action editor context menu', async () => {
    const scriptWithEditableBody: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          type: 'POST',
          body: '{"username":"demo"}',
        },
      ],
      parameters: [],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithEditableBody} />)
    })

    const actionItem = container.querySelector('.action-item') as HTMLDivElement | null
    expect(actionItem).toBeTruthy()
    if (!actionItem) {
      return
    }

    await act(async () => {
      actionItem.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit request body in center')?.click() })
    const textarea = container.querySelector('.author-body-document textarea[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(textarea).toBeTruthy()
    if (!textarea) {
      return
    }

    const start = textarea.value.indexOf('demo')
    const end = start + 'demo'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      textarea.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 120, clientY: 80 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Parameterize selection'),
    )
    expect(parameterizeButton).toBeTruthy()
    if (!parameterizeButton) {
      return
    }

    await act(async () => {
      parameterizeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Choose the File / Data branch of the Parameterize dialog to reach the inline-value editor.
    const fileChoice = Array.from(container.querySelectorAll('.parameterize-dialog .parameter-choice-option')).find(button =>
      button.textContent?.includes('File / data'),
    )
    expect(fileChoice).toBeDefined()
    await act(async () => {
      fileChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.parameter-data-dialog')).not.toBeNull()

    const editorInputs = Array.from(container.querySelectorAll('.parameter-draft-panel input')) as HTMLInputElement[]
    expect(editorInputs.length).toBeGreaterThanOrEqual(2)

    const saveButton = Array.from(container.querySelectorAll('.parameter-draft-panel button')).find(button =>
      button.textContent?.includes('Add parameter'),
    )
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const updatedTextarea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(updatedTextarea?.value).toContain('{{param.demo}}')
    expect(container.textContent).toContain('demo')
  })

  it('shows edit parameter action when selecting an existing parameter token', async () => {
    const scriptWithToken: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          type: 'POST',
          body: '{"username":"{{param.username}}"}',
        },
      ],
      parameters: [
        {
          name: 'username',
          type: 'list',
          update: 'each_iteration',
          values: ['demo-user'],
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithToken} />)
    })

    const actionItem = container.querySelector('.action-item') as HTMLDivElement | null
    expect(actionItem).toBeTruthy()
    if (!actionItem) {
      return
    }

    await act(async () => {
      actionItem.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit request body in center')?.click() })
    const textarea = container.querySelector('.author-body-document textarea[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(textarea).toBeTruthy()
    if (!textarea) {
      return
    }

    const token = '{{param.username}}'
    const start = textarea.value.indexOf(token)
    const end = start + token.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      textarea.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 100, clientY: 80 }))
    })

    const editButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Edit parameter'),
    )
    expect(editButton).toBeDefined()
  })

  it('parameterizes a selected string value from the Script JSON context menu', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    expect(start).toBeGreaterThan(-1)
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Create new parameter'),
    )
    expect(parameterizeButton).toBeTruthy()
    if (!parameterizeButton) {
      return
    }

    await act(async () => {
      parameterizeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Choose the File / Data branch of the Parameterize dialog to reach the inline-value editor.
    const fileChoice = Array.from(container.querySelectorAll('.parameterize-dialog .parameter-choice-option')).find(button =>
      button.textContent?.includes('File / data'),
    )
    expect(fileChoice).toBeDefined()
    await act(async () => {
      fileChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const draftPanel = container.querySelector('.parameter-draft-panel')
    expect(draftPanel).not.toBeNull()
    // It names the tab the selection came from.
    expect(draftPanel?.textContent).toContain('came from Source')

    const saveButton = Array.from(container.querySelectorAll('.parameter-draft-panel button')).find(button =>
      button.textContent?.includes('Add parameter'),
    )
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The new parameter is created and focused in Parameter Data.
    expect(container.textContent).toContain('login')

    // Switching back to the Script JSON tab confirms the value became a template reference.
    const jsonTab = findCenterTab(container, 'DSL')
    expect(jsonTab).toBeDefined()
    await act(async () => {
      jsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const refreshedTextarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(refreshedTextarea?.value).toContain('{{param.login}}')
  })

  it('creates a built-in random_number parameter from the Script JSON context menu', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Create new parameter'),
    )
    expect(parameterizeButton).toBeDefined()
    await act(async () => {
      parameterizeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Take the Built-in Function branch and pick the Random Number type.
    const builtinChoice = Array.from(container.querySelectorAll('.parameterize-dialog .parameter-choice-option')).find(button =>
      button.textContent?.includes('Built-in function'),
    )
    expect(builtinChoice).toBeDefined()
    await act(async () => {
      builtinChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const randomTypeOption = Array.from(container.querySelectorAll('.parameterize-type-grid .parameter-choice-option')).find(button =>
      button.textContent?.includes('random_number'),
    )
    expect(randomTypeOption).toBeDefined()
    await act(async () => {
      randomTypeOption?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Configure the min/max key fields inline.
    const minInput = container.querySelector('.parameterize-builtin input[aria-label="Minimum for login"]') as HTMLInputElement | null
    const maxInput = container.querySelector('.parameterize-builtin input[aria-label="Maximum for login"]') as HTMLInputElement | null
    expect(minInput).not.toBeNull()
    expect(maxInput).not.toBeNull()
    await act(async () => {
      changeInputValue(minInput!, '5')
      changeInputValue(maxInput!, '50')
    })

    const createButton = Array.from(container.querySelectorAll('.parameterize-dialog button')).find(button =>
      button.textContent?.includes('Create parameter'),
    )
    expect(createButton).toBeDefined()
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The dialog closes and the new parameter is shown in the Parameter Data tab.
    expect(container.querySelector('.parameterize-dialog')).toBeNull()
    expect(container.textContent).toContain('Random number')

    // Switching back to Script JSON confirms the token and the typed parameter definition.
    const jsonTab = findCenterTab(container, 'DSL')
    expect(jsonTab).toBeDefined()
    await act(async () => {
      jsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const refreshedTextarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(refreshedTextarea?.value).toContain('{{param.login}}')
    expect(refreshedTextarea?.value).toContain('random_number')
    expect(refreshedTextarea?.value).toMatch(/"min":\s*5/)
    expect(refreshedTextarea?.value).toMatch(/"max":\s*50/)
  })

  it('uses an existing parameter from the Script JSON context menu without creating a duplicate', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) return

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const useExistingButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Use existing parameter'),
    )
    expect(useExistingButton).toBeDefined()
    await act(async () => {
      useExistingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const existingParameterButton = Array.from(container.querySelectorAll('.parameter-existing-dialog button')).find(button =>
      button.textContent?.includes('session_id'),
    )
    expect(existingParameterButton).toBeDefined()
    await act(async () => {
      existingParameterButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const jsonTab = findCenterTab(container, 'DSL')
    await act(async () => {
      jsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const refreshedTextarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    const updatedJson = refreshedTextarea?.value || ''
    expect(updatedJson).toContain('"target": "{{param.session_id}}"')
    expect(updatedJson.match(/"name": "session_id"/g)).toHaveLength(1)
  })

  it('reviews JSON string occurrences and replaces only checked matches', async () => {
    const repeatedScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          target: '/login',
          headers: {
            'X-Return': '/login',
            'X-Skip': '/login',
          },
          body: '',
        },
      ],
      parameters: [
        {
          name: 'endpoint_path',
          type: 'list',
          update: 'each_iteration',
          values: ['/login'],
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={repeatedScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const reviewButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Review matching occurrences'),
    )
    expect(reviewButton).toBeDefined()
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const occurrenceCheckboxes = Array.from(container.querySelectorAll('.parameter-occurrence-item input')) as HTMLInputElement[]
    expect(occurrenceCheckboxes).toHaveLength(2)
    await act(async () => {
      occurrenceCheckboxes[0].dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const useExistingButton = Array.from(container.querySelectorAll('.parameter-occurrence-dialog button')).find(button =>
      button.textContent?.includes('Use existing parameter'),
    )
    expect(useExistingButton).toBeDefined()
    await act(async () => {
      useExistingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const jsonTab = findCenterTab(container, 'DSL')
    await act(async () => {
      jsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const refreshedTextarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    const updatedJson = refreshedTextarea?.value || ''
    expect(updatedJson).toContain('"target": "{{param.endpoint_path}}"')
    expect(updatedJson).toContain('"X-Return": "/login"')
    expect(updatedJson).toContain('"X-Skip": "{{param.endpoint_path}}"')
  })

  it('rejects stale reviewed JSON occurrences when the source changes before apply', async () => {
    const repeatedScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          target: '/login',
          headers: { 'X-Return': '/login' },
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={repeatedScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const reviewButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Review matching occurrences'),
    )
    await act(async () => {
      reviewButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      changeTextareaValue(textarea, textarea.value.replace('/login', '/changed'))
    })

    const useExistingButton = Array.from(container.querySelectorAll('.parameter-occurrence-dialog button')).find(button =>
      button.textContent?.includes('Use existing parameter'),
    )
    await act(async () => {
      useExistingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('The script JSON changed since this selection was made')
  })

  it('creates a date/time built-in parameter with a shared format preset from Script JSON', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('/login')
    const end = start + '/login'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Create new parameter'),
    )
    await act(async () => {
      parameterizeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const builtinChoice = Array.from(container.querySelectorAll('.parameterize-dialog .parameter-choice-option')).find(button =>
      button.textContent?.includes('Built-in function'),
    )
    await act(async () => {
      builtinChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const dateTimeOption = Array.from(container.querySelectorAll('.parameterize-type-grid .parameter-choice-option')).find(button =>
      button.textContent?.includes('Date and time'),
    )
    expect(dateTimeOption).toBeDefined()
    await act(async () => {
      dateTimeOption?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const formatSelect = container.querySelector('.parameter-format-control select') as HTMLSelectElement | null
    expect(formatSelect).toBeTruthy()
    await act(async () => {
      expect(formatSelect).toBeTruthy()
      if (!formatSelect) return
      formatSelect.value = '2006-01-02T15:04:05Z'
      formatSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const createButton = Array.from(container.querySelectorAll('.parameterize-dialog button')).find(button =>
      button.textContent?.includes('Create parameter'),
    )
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const jsonTab = findCenterTab(container, 'DSL')
    await act(async () => {
      jsonTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const refreshedTextarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(refreshedTextarea?.value).toContain('"type": "date_time"')
    expect(refreshedTextarea?.value).toContain('"format": "2006-01-02T15:04:05Z"')
    expect(refreshedTextarea?.value).toContain('"timezone": "UTC"')
  })

  it('creates a built-in current_iteration parameter from the action body context menu', async () => {
    const scriptWithEditableBody: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          type: 'POST',
          body: '{"n":"seed"}',
        },
      ],
      parameters: [],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithEditableBody} />)
    })

    const actionItem = container.querySelector('.action-item') as HTMLDivElement | null
    expect(actionItem).toBeTruthy()
    if (!actionItem) {
      return
    }
    await act(async () => {
      actionItem.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit request body in center')?.click() })
    const textarea = container.querySelector('.author-body-document textarea[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(textarea).toBeTruthy()
    if (!textarea) {
      return
    }

    const start = textarea.value.indexOf('seed')
    const end = start + 'seed'.length
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      textarea.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 120, clientY: 80 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Parameterize selection'),
    )
    expect(parameterizeButton).toBeDefined()
    await act(async () => {
      parameterizeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const builtinChoice = Array.from(container.querySelectorAll('.parameterize-dialog .parameter-choice-option')).find(button =>
      button.textContent?.includes('Built-in function'),
    )
    expect(builtinChoice).toBeDefined()
    await act(async () => {
      builtinChoice?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const iterationTypeOption = Array.from(container.querySelectorAll('.parameterize-type-grid .parameter-choice-option')).find(button =>
      button.textContent?.includes('current_iteration'),
    )
    expect(iterationTypeOption).toBeDefined()
    await act(async () => {
      iterationTypeOption?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const createButton = Array.from(container.querySelectorAll('.parameterize-dialog button')).find(button =>
      button.textContent?.includes('Create parameter'),
    )
    expect(createButton).toBeDefined()
    await act(async () => {
      createButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.parameterize-dialog')).toBeNull()
    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const updatedTextarea = container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement | null
    expect(updatedTextarea?.value).toContain('{{param.seed}}')
    expect(container.textContent).toContain('Current iteration')
    expect(container.textContent).not.toContain('Ignored settings')
  })

  it('offers Edit parameter when selecting an existing token in the Script JSON', async () => {
    const scriptWithToken: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          body: '{{param.session_id}}',
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={scriptWithToken} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const token = '{{param.session_id}}'
    const start = textarea.value.indexOf(token)
    const end = start + token.length
    expect(start).toBeGreaterThan(-1)
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const editButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Edit parameter'),
    )
    expect(editButton).toBeDefined()
  })

  it('does not offer parameterize when selecting a JSON property key', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const editorWrapper = container.querySelector('.script-code-editor') as HTMLElement | null
    const textarea = container.querySelector('[data-testid="codemirror-mock"]') as HTMLTextAreaElement | null
    expect(editorWrapper).toBeTruthy()
    expect(textarea).toBeTruthy()
    if (!editorWrapper || !textarea) {
      return
    }

    const start = textarea.value.indexOf('target')
    const end = start + 'target'.length
    expect(start).toBeGreaterThan(-1)
    textarea.focus()
    textarea.setSelectionRange(start, end)

    await act(async () => {
      editorWrapper.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 90, clientY: 60 }))
    })

    const parameterizeButton = Array.from(container.querySelectorAll('.action-parameter-menu button')).find(button =>
      button.textContent?.includes('Create new parameter'),
    )
    expect(parameterizeButton).toBeUndefined()
  })

  it('renders SOAP protocol settings and action fields for SOAP drafts', async () => {
    const soapScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'soap',
      config: {
        ...initialScript.config,
        soap: {
          version: '1.2',
          namespaces: {
            soapenv: 'http://www.w3.org/2003/05/soap-envelope',
          },
          ws_security: {
            username_token: {
              username: 'svc-user',
              password: 'svc-pass',
              password_type: 'text',
            },
            timestamp: {
              ttl_seconds: 60,
            },
          },
          fault_handling: {
            fail_on_fault: true,
          },
        },
      },
      actions: [
        {
          name: 'CreateOrder',
          type: 'POST',
          method: 'POST',
          target: '/soap/orders',
          headers: {},
          body: '<soapenv:Envelope />',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
          soap: {
            action: 'urn:CreateOrder',
            operation: 'CreateOrder',
            body_mode: 'raw_xml',
          },
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={soapScript} />)
    })

    expect(container.textContent).toContain('SOAP scripts reuse the HTTP transport model')
    expect(container.textContent).toContain('SOAPAction')
    expect(container.textContent).toContain('CreateOrder')

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const soapToggle = runtimeGroupPill(container, 'SOAP settings')
    expect(soapToggle).toBeTruthy()
    if (!soapToggle) {
      return
    }

    await act(async () => {
      soapToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Fail action on SOAP fault')
    const soapFaultCheckboxList = findRuntimeCheckboxList(container, 'Fail action on SOAP fault')
    expect(soapFaultCheckboxList).toBeTruthy()
    expect(soapFaultCheckboxList?.querySelectorAll('label.checkbox-label')).toHaveLength(1)

    // WS-Security is the SOAP section's part of Security, proxy & auth.
    await act(async () => {
      runtimeGroupPill(container, 'TLS / SSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('WS-Security UsernameToken')

    const wsSecurityCheckboxList = findRuntimeCheckboxList(container, 'Include WS-Security nonce')
    expect(wsSecurityCheckboxList).toBeTruthy()
    expect(wsSecurityCheckboxList?.textContent).toContain('Include WS-Security created timestamp')
    expect(wsSecurityCheckboxList?.querySelectorAll('label.checkbox-label')).toHaveLength(2)
  })

  it('renders native protocol editors and runtime settings without HTTP fallback panels', async () => {
    const databaseScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'database',
      config: {
        ...initialScript.config,
        database: {
          driver: 'sqlite',
          dsn: ':memory:',
          query_timeout_ms: 30000,
          max_rows: 25,
          read_only: true,
          rollback_on_teardown: true,
        },
      },
      actions: [{
        name: 'Lookup_User',
        type: 'db_query',
        target: 'select name from users where id = ?',
        params: { binds: ['{{param.user_id}}'] },
        headers: {},
        body: '',
        extractors: [{ name: 'user_name', source: 'body', type: 'jsonpath', expression: '$.rows[0].name' }],
        assertions: [{ type: 'row_count', expected: 1 }, { type: 'scalar_equals', expected: 'Ada' }],
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={databaseScript} initialFocusedActionName="Lookup_User" />)
    })

    expect(container.textContent).toContain('Database scripts model secret-backed DSNs')
    expect(container.textContent).toContain('SQL And Binds')
    expect(container.textContent).toContain('Bind Parameters')
    expect(container.textContent).toContain('First value equals …')

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) return

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const databaseToggle = runtimeGroupPill(container, 'Database runtime')
    expect(databaseToggle).toBeTruthy()
    if (!databaseToggle) return

    await act(async () => {
      databaseToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Query timeout (ms)')
    expect(container.textContent).not.toContain('HTTP transport')
    await act(async () => {
      runtimeGroupPill(container, 'protocol_behavior_session')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Read-only session mode')
    expect(container.textContent).not.toContain('HTTP transport')
  })

  it('renders network protocol controls and protocol-specific assertion choices', async () => {
    const networkScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'network',
      config: {
        ...initialScript.config,
        network: {
          subprotocol: 'tcp',
          host: 'localhost',
          port: 8080,
          timeout_ms: 30000,
          tls: false,
        },
      },
      actions: [{
        name: 'TCP_Check',
        type: 'tcp_request',
        target: 'localhost:8080',
        headers: {},
        body: 'ping',
        params: { read: true, read_bytes: 4096 },
        extractors: [{ name: 'tcp_response', source: 'response', type: 'jsonpath', expression: '$.response' }],
        assertions: [{ type: 'body_contains', value: 'pong' }],
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={networkScript} initialFocusedActionName="TCP_Check" />)
    })

    expect(container.textContent).toContain('Network scripts model DNS, TCP, UDP')
    expect(container.textContent).toContain('Protocol Controls')
    expect(container.textContent).toContain('Read response')
    expect(container.textContent).toContain('Transcript contains …')
    expect(container.textContent).not.toContain('HTTP transport')
  })

  it('updates the default SOAP envelope namespace when the version changes and saves it', async () => {
    const soapScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'soap',
      config: {
        ...initialScript.config,
        soap: {
          version: '1.1',
          namespaces: {
            soapenv: 'http://schemas.xmlsoap.org/soap/envelope/',
          },
          fault_handling: {
            fail_on_fault: true,
          },
        },
      },
      actions: [
        {
          name: 'CreateOrder',
          type: 'POST',
          method: 'POST',
          target: '/soap/orders',
          headers: {},
          body: '<CreateOrder />',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
          soap: {
            action: 'urn:CreateOrder',
            operation: 'CreateOrder',
            body_mode: 'generated',
          },
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={soapScript} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const soapToggle = runtimeGroupPill(container, 'SOAP settings')
    expect(soapToggle).toBeTruthy()
    if (!soapToggle) {
      return
    }

    await act(async () => {
      soapToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const versionSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === '1.1')
      && Array.from(select.options).some(option => option.value === '1.2'),
    ) as HTMLSelectElement | undefined
    expect(versionSelect).toBeTruthy()
    if (!versionSelect) {
      return
    }

    const namespaceInput = Array.from(container.querySelectorAll('input')).find(input =>
      input.value === 'http://schemas.xmlsoap.org/soap/envelope/',
    ) as HTMLInputElement | undefined
    expect(namespaceInput).toBeTruthy()
    if (!namespaceInput) {
      return
    }

    await act(async () => {
      const valueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
      valueSetter?.call(versionSelect, '1.2')
      versionSelect.dispatchEvent(new Event('input', { bubbles: true }))
      versionSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(versionSelect.value).toBe('1.2')
    expect(namespaceInput.value).toBe('http://www.w3.org/2003/05/soap-envelope')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        soap: expect.objectContaining({
          version: '1.2',
          namespaces: {
            soapenv: 'http://www.w3.org/2003/05/soap-envelope',
          },
        }),
      }),
    }), undefined, undefined)
  })

  it('saves SOAP WS-Security and fault-handling edits through the runtime settings form', async () => {
    const soapScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'soap',
      config: {
        ...initialScript.config,
        soap: {
          version: '1.1',
          namespaces: {
            soapenv: 'http://schemas.xmlsoap.org/soap/envelope/',
          },
          ws_security: {
            username_token: {
              username: 'svc-user',
              password: 'svc-pass',
              password_type: 'text',
              nonce: false,
              created: false,
            },
            timestamp: {
              ttl_seconds: 30,
            },
          },
          fault_handling: {
            fail_on_fault: true,
          },
        },
      },
      actions: [
        {
          name: 'CreateOrder',
          type: 'POST',
          method: 'POST',
          target: '/soap/orders',
          headers: {},
          body: '<CreateOrder />',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
          soap: {
            action: 'urn:CreateOrder',
            operation: 'CreateOrder',
            body_mode: 'generated',
          },
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={soapScript} />)
    })

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const soapToggle = runtimeGroupPill(container, 'SOAP settings')
    expect(soapToggle).toBeTruthy()
    if (!soapToggle) {
      return
    }

    await act(async () => {
      soapToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The fault policy is SOAP protocol behavior; WS-Security sits under Security, proxy & auth.
    const failOnFaultCheckbox = Array.from(container.querySelectorAll('label.checkbox-label')).find(label =>
      label.textContent?.includes('Fail action on SOAP fault'),
    )?.querySelector('input') as HTMLInputElement | null
    expect(failOnFaultCheckbox).toBeTruthy()
    if (!failOnFaultCheckbox) {
      return
    }
    await act(async () => {
      failOnFaultCheckbox.click()
    })
    expect(failOnFaultCheckbox.checked).toBe(false)
    await act(async () => {
      runtimeGroupPill(container, 'TLS / SSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const usernameInput = Array.from(container.querySelectorAll('input')).find(input => input.placeholder === 'service-user') as HTMLInputElement | undefined
    const passwordInput = container.querySelector('input[aria-label="WS-Security password"]') as HTMLInputElement | null
    const ttlInput = Array.from(container.querySelectorAll('input')).find(input => input.type === 'number' && input.value === '30') as HTMLInputElement | undefined
    const passwordTypeSelect = Array.from(container.querySelectorAll('select')).find(select =>
      Array.from(select.options).some(option => option.value === 'text')
      && Array.from(select.options).some(option => option.value === 'digest'),
    ) as HTMLSelectElement | undefined

    const nonceCheckbox = Array.from(container.querySelectorAll('label.checkbox-label')).find(label =>
      label.textContent?.includes('Include WS-Security nonce'),
    )?.querySelector('input') as HTMLInputElement | null
    const createdCheckbox = Array.from(container.querySelectorAll('label.checkbox-label')).find(label =>
      label.textContent?.includes('Include WS-Security created timestamp'),
    )?.querySelector('input') as HTMLInputElement | null

    expect(usernameInput).toBeTruthy()
    expect(passwordInput).toBeTruthy()
    expect(ttlInput).toBeTruthy()
    expect(passwordTypeSelect).toBeTruthy()
    expect(nonceCheckbox).toBeTruthy()
    expect(createdCheckbox).toBeTruthy()
    if (!usernameInput || !passwordInput || !ttlInput || !passwordTypeSelect || !nonceCheckbox || !createdCheckbox) {
      return
    }

    await act(async () => {
      const inputSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      const selectSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set

      inputSetter?.call(usernameInput, 'svc-next')
      usernameInput.dispatchEvent(new Event('input', { bubbles: true }))
      usernameInput.dispatchEvent(new Event('change', { bubbles: true }))

      inputSetter?.call(passwordInput, 'svc-secret')
      passwordInput.dispatchEvent(new Event('input', { bubbles: true }))
      passwordInput.dispatchEvent(new Event('change', { bubbles: true }))

      selectSetter?.call(passwordTypeSelect, 'digest')
      passwordTypeSelect.dispatchEvent(new Event('input', { bubbles: true }))
      passwordTypeSelect.dispatchEvent(new Event('change', { bubbles: true }))

      nonceCheckbox.click()
      createdCheckbox.click()

      inputSetter?.call(ttlInput, '90')
      ttlInput.dispatchEvent(new Event('input', { bubbles: true }))
      ttlInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(usernameInput.value).toBe('svc-next')
    expect(passwordInput.value).toBe('svc-secret')
    expect(passwordTypeSelect.value).toBe('digest')
    expect(nonceCheckbox.checked).toBe(true)
    expect(createdCheckbox.checked).toBe(true)
    expect(ttlInput.value).toBe('90')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save Script'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        soap: expect.objectContaining({
          fault_handling: {
            fail_on_fault: false,
          },
          ws_security: {
            username_token: {
              username: 'svc-next',
              password: 'svc-secret',
              password_type: 'digest',
              nonce: true,
              created: true,
            },
            timestamp: {
              ttl_seconds: 90,
            },
          },
        }),
      }),
    }), undefined, undefined)
  })

  it('shows structured SOAP fault snapshot details in replay events', async () => {
    const soapScript: ScriptDefinition = {
      ...initialScript,
      name: 'SOAP Replay',
      protocol: 'soap',
      config: {
        ...initialScript.config,
        soap: {
          version: '1.2',
          namespaces: {
            soapenv: 'http://www.w3.org/2003/05/soap-envelope',
          },
          fault_handling: {
            fail_on_fault: true,
          },
        },
      },
      actions: [
        {
          name: 'CreateOrder',
          type: 'POST',
          method: 'POST',
          target: '/soap/orders',
          headers: {
            'Content-Type': 'application/soap+xml',
          },
          body: '<CreateOrder />',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
          soap: {
            action: 'urn:CreateOrder',
            operation: 'CreateOrder',
            body_mode: 'generated',
          },
        },
      ],
    }

    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'SOAP Replay-debug',
        protocol: 'soap',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: false,
        error: 'soap fault: env:Sender: Request validation failed',
        final_variables: {
          orderId: 'A-100',
        },
        events: [
          {
            phase: 'action',
            action_name: 'CreateOrder',
            action_type: 'request',
            method: 'POST',
            target: '/soap/orders',
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:01Z',
            duration_ms: 120,
            status_code: 200,
            success: false,
            error_message: 'soap fault: env:Sender: Request validation failed',
            headers: {
              'Content-Type': 'application/soap+xml',
            },
            body: '<CreateOrder />',
            extractions: {
              confirmationId: 'CONF-42',
            },
            snapshot: {
              request_method: 'POST',
              request_url: 'https://api.example.com/soap/orders',
              request_headers: {
                'Content-Type': 'application/soap+xml',
                ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Debug-${index}`, `value-${index}`])),
              },
              request_body: '<CreateOrder />',
              response_status: 200,
              response_headers: {
                'Content-Type': 'application/soap+xml',
                ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Trace-${index}`, `trace-${index}`])),
              },
              response_body: '<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope"><env:Body><env:Fault><env:Code><env:Value>env:Sender</env:Value></env:Code><env:Reason><env:Text xml:lang="en">Request validation failed</env:Text></env:Reason></env:Fault></env:Body></env:Envelope>',
            },
          },
        ],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={soapScript} />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)
    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalled()
    // Response (the default view): the SOAP fault and the captured response.
    const responsePanel = await openInspectorTab(container, 'Response')
    expect(responsePanel.textContent).toContain('SOAP Fault')
    expect(responsePanel.textContent).toContain('SOAP 1.2')
    expect(responsePanel.textContent).toContain('Code: env:Sender')
    expect(responsePanel.textContent).toContain('Reason: Request validation failed')
    expect(responsePanel.textContent).toContain('Response')
    // Response headers: the key header first, the other twelve one toggle away.
    const responseHeaders = responsePanel.querySelector('table[aria-label="Response headers"]')
    expect(Array.from(responseHeaders?.querySelectorAll('tbody th') ?? []).map(cell => cell.textContent)).toEqual(['Content-Type'])
    expect(Array.from(responsePanel.querySelectorAll('button')).some(button => button.textContent === 'Show all 13')).toBe(true)
    expect(responsePanel.textContent).toContain('env:Body')
    expect(responsePanel.textContent).toContain('env:Fault')
    const responseBlocks = responsePanel.querySelectorAll('.snapshot-code').length
    expect(responsePanel.querySelectorAll('.snapshot-code-token-tag').length).toBeGreaterThan(0)
    const copyFaultButton = Array.from(responsePanel.querySelectorAll('button')).find(button => button.textContent?.includes('Copy fault'))
    const copyResponseButton = Array.from(responsePanel.querySelectorAll('button')).find(button => button.textContent?.includes('Copy full response'))
    expect(copyFaultButton).toBeTruthy()
    expect(copyResponseButton).toBeTruthy()
    if (!copyFaultButton || !copyResponseButton) {
      return
    }

    await act(async () => {
      copyFaultButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(formatSOAPFaultSummary({
      version: '1.2',
      code: 'env:Sender',
      reason: 'Request validation failed',
    }))

    await act(async () => {
      copyResponseButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenLastCalledWith(formatSnapshotResponseSection({
      response_status: 200,
      response_headers: {
        'Content-Type': 'application/soap+xml',
        ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Trace-${index}`, `trace-${index}`])),
      },
      response_body: '<env:Envelope xmlns:env="http://www.w3.org/2003/05/soap-envelope"><env:Body><env:Fault><env:Code><env:Value>env:Sender</env:Value></env:Code><env:Reason><env:Text xml:lang="en">Request validation failed</env:Text></env:Reason></env:Fault></env:Body></env:Envelope>',
    }, 200))

    // Request: what went on the wire by default, with the resolved request one toggle away.
    const requestPanel = await openInspectorTab(container, 'Request')
    expect(requestPanel.textContent).toContain('Request')
    const copyRequestButton = Array.from(requestPanel.querySelectorAll('button')).find(button => button.textContent?.includes('Copy full request'))
    expect(copyRequestButton).toBeTruthy()
    if (!copyRequestButton) {
      return
    }

    await act(async () => {
      copyRequestButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(writeText).toHaveBeenCalledWith(formatSnapshotRequestSection({
      request_method: 'POST',
      request_url: 'https://api.example.com/soap/orders',
      request_headers: {
        'Content-Type': 'application/soap+xml',
        ...Object.fromEntries(Array.from({ length: 12 }, (_, index) => [`X-Debug-${index}`, `value-${index}`])),
      },
      request_body: '<CreateOrder />',
    }))
    const wireBlocks = Array.from(requestPanel.querySelectorAll('.snapshot-code'))
    expect(wireBlocks.some(block => block.textContent?.includes('<CreateOrder />'))).toBe(true)
    await showRequestView(container, 'As scripted')
    const scriptedPanel = container.querySelector<HTMLElement>('.debugger-request-body [role="tabpanel"]:not([hidden])')!
    const scriptedHeaders = scriptedPanel.querySelector('table[aria-label="Request headers as scripted"]')
    const scriptedContentType = Array.from(scriptedHeaders?.querySelectorAll('tbody tr') ?? []).find(row => row.querySelector('th')?.textContent === 'Content-Type')
    expect(scriptedContentType?.textContent).toContain('application/soap+xml')
    expect(scriptedContentType?.querySelector('button')?.textContent).toBe('Copy')
    const scriptedBlocks = Array.from(scriptedPanel.querySelectorAll('.snapshot-code'))
    expect(scriptedBlocks.some(block => block.textContent?.includes('<CreateOrder />'))).toBe(true)

    // Correlation: the action's extractions, one table row each.
    const correlationPanel = await openInspectorTab(container, 'Correlation')
    const extraction = Array.from(correlationPanel.querySelectorAll('.rr-correlation-table tbody tr')).find(row => row.querySelector('th .rr-correlation-one-line')?.textContent === 'confirmationId')
    expect(extraction?.children[0]?.textContent).toBe('Extracts')
    expect(extraction?.textContent).toContain('CONF-42')
    expect(responseBlocks + wireBlocks.length + scriptedBlocks.length).toBeGreaterThanOrEqual(3)
  })

  it('renders full multi-line resolved body and request/response snapshots inside scrollable code boxes while retaining Open full body', async () => {
    const resolvedPayload = JSON.stringify(
      Object.fromEntries(Array.from({ length: 24 }, (_, index) => [`resolvedField${index}`, `resolved-val-${index}`])),
    )
    const requestPayload = JSON.stringify(
      Object.fromEntries(Array.from({ length: 24 }, (_, index) => [`requestField${index}`, `req-val-${index}`])),
    )
    const responsePayload = JSON.stringify(
      Object.fromEntries(Array.from({ length: 24 }, (_, index) => [`responseField${index}`, `res-val-${index}`])),
    )
    const manyHeaders = {
      'Content-Type': 'application/json',
      ...Object.fromEntries(Array.from({ length: 16 }, (_, index) => [`X-Custom-${index}`, `hdr-${index}`])),
    }

    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Scrollable Replay-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [
        {
          phase: 'action',
          action_index: 0,
          action_name: 'SubmitOrder',
          action_type: 'request',
          method: 'POST',
          target: '/orders',
          started_at: '2026-05-14T20:00:00Z',
          completed_at: '2026-05-14T20:00:01Z',
          duration_ms: 45,
          status_code: 200,
          success: true,
          headers: manyHeaders,
          body: resolvedPayload,
          snapshot: {
            request_method: 'POST',
            request_url: 'https://api.example.com/orders',
            request_headers: manyHeaders,
            request_body: requestPayload,
            response_status: 200,
            response_headers: manyHeaders,
            response_body: responsePayload,
          },
        },
      ],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) return

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) return

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)

    const debugDetail = container.querySelector('.debugger-request-body')
    expect(debugDetail).not.toBeNull()
    // Each view shows one part of the exchange: collect the code boxes of the
    // Response view, the wire request, and the request as scripted.
    const codeBoxes: Element[] = []
    const headerTables: Element[] = []
    const openFullBodyButtons: Element[] = []
    let highlightedTokens = 0
    const collect = async (panel: Element) => {
      codeBoxes.push(...panel.querySelectorAll('pre.snapshot-code'))
      // Headers are tables with the key headers first: Show all lists the rest.
      for (const toggle of Array.from(panel.querySelectorAll<HTMLButtonElement>('.inspector-table-toggle'))) {
        if (toggle.getAttribute('aria-expanded') === 'false') await act(async () => toggle.click())
      }
      headerTables.push(...panel.querySelectorAll('table.inspector-table'))
      openFullBodyButtons.push(...Array.from(panel.querySelectorAll('button')).filter(button => button.textContent?.includes('Open full body')))
      highlightedTokens += panel.querySelectorAll('.debug-log-token').length
    }
    await collect(await openInspectorTab(container, 'Response'))
    await collect(await openInspectorTab(container, 'Request'))
    await showRequestView(container, 'As scripted')
    await collect(container.querySelector('.debugger-request-body [role="tabpanel"]:not([hidden])')!)
    expect(highlightedTokens).toBeGreaterThan(0)

    expect(codeBoxes.some(box => box.textContent?.includes('resolved-val-23'))).toBe(true)
    expect(codeBoxes.some(box => box.textContent?.includes('req-val-23'))).toBe(true)
    expect(codeBoxes.some(box => box.textContent?.includes('res-val-23'))).toBe(true)

    expect(headerTables.length).toBeGreaterThanOrEqual(3)
    expect(headerTables.every(table => Array.from(table.querySelectorAll('tbody tr'))
      .some(row => row.querySelector('th')?.textContent === 'X-Custom-15' && row.textContent?.includes('hdr-15')))).toBe(true)

    expect(openFullBodyButtons.length).toBeGreaterThanOrEqual(3)
  })

  it('renders native protocol replay evidence blocks', async () => {
    const databaseScript: ScriptDefinition = {
      ...initialScript,
      name: 'Database Replay',
      protocol: 'database',
      config: {
        ...initialScript.config,
        database: {
          driver: 'sqlite',
          dsn: ':memory:',
          query_timeout_ms: 30000,
          max_rows: 10,
        },
      },
      actions: [{
        name: 'Lookup_User',
        type: 'db_query',
        target: 'select name from users',
        headers: {},
        body: '',
        extractors: [],
        assertions: [{ type: 'row_count', expected: 1 }],
      }],
    }

    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
      group: 'Database Replay-debug',
      protocol: 'database',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: false,
      error: 'row_count assertion failed',
      events: [{
        phase: 'action',
        action_name: 'Lookup_User',
        action_type: 'db_query',
        target: 'select name from users',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        duration_ms: 12,
        status_code: 500,
        success: false,
        error_message: 'row_count assertion failed',
        protocol_evidence: {
          protocol: 'database',
          operation: 'db_query',
          target: 'sqlite',
          status: 'failed',
          rows: {
            row_count: 0,
            rows: [],
          },
          metadata: {
            error: 'row_count assertion failed',
          },
        },
      }],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={databaseScript} />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) return

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) return

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)
    // The failure is the verdict; the raw protocol evidence is in the Raw view.
    const verdict = container.querySelector('.debugger-request-body [aria-label="Verdict"]')
    expect(verdict?.querySelector('[role="alert"]')?.textContent).toBe('row_count assertion failed')
    const rawPanel = await openInspectorTab(container, 'Raw')
    expect(rawPanel.textContent).toContain('Protocol Evidence')
    expect(rawPanel.textContent).toContain('database / db_query / failed / sqlite')
    expect(rawPanel.textContent).toContain('row_count')
    expect(rawPanel.textContent).toContain('row_count assertion failed')
  })

  it('renders browser replay DOM summary and fallback snapshot with highlighted JSON previews', async () => {
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'web_http_html',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [
          {
            phase: 'action',
            action_name: 'OpenCatalog',
            action_type: 'navigate',
            target: 'https://shop.example.com/catalog',
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:01Z',
            duration_ms: 85,
            success: true,
            headers: {
              Accept: 'text/html',
            },
            snapshot: {
              page_url: 'https://shop.example.com/catalog',
              page_title: 'Catalog',
              screenshot_base64: 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0nQAAAAASUVORK5CYII=',
              dom_summary: {
                title: 'Catalog',
                ready_state: 'complete',
                visible_text: ['Featured products', 'Search'],
              },
              console_entries: [
                ...Array.from({ length: 12 }, (_, index) => ({
                  level: index % 2 === 0 ? 'info' : 'warn',
                  text: `Catalog loaded ${index}`,
                  timestamp: `2026-05-14T20:00:${String(index).padStart(2, '0')}Z`,
                })),
              ],
              network_entries: [
                ...Array.from({ length: 12 }, (_, index) => ({
                  method: 'GET',
                  url: `https://shop.example.com/api/catalog/${index}`,
                  status_code: 200,
                  duration_ms: 20 + index,
                })),
              ],
              html: `<html><body>${Array.from({ length: 60 }, (_, index) => `<section>Catalog ${index} featured product with additional merchandising detail</section>`).join('')}</body></html>`,
            },
          },
        ],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)
    expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalled()
    // Timing & transport: the page the action ended on.
    const timingPanel = await openInspectorTab(container, 'Timing & transport')
    expect(timingPanel.textContent).toContain('Page URL')
    expect(timingPanel.textContent).toContain('https://shop.example.com/catalog')
    expect(timingPanel.textContent).toContain('Page Title')
    expect(timingPanel.textContent).toContain('Catalog')
    // Network: network entries and the page artifacts.
    const networkTab = inspectorTab(container, 'Network')
    expect(networkTab?.textContent).toBe('Network 12')
    const networkPanel = await openInspectorTab(container, 'Network')
    expect(networkPanel.querySelector('[aria-label="Page artifacts"] h4')?.textContent).toBe('Page artifacts')
    expect(networkPanel.textContent).toContain('DOM Summary')
    expect(networkPanel.textContent).toContain('Console')
    const networkTable = networkPanel.querySelector('[aria-label="Network requests"] table')
    expect(networkTable?.querySelector('caption')?.textContent).toBe('12 requests')
    expect(networkPanel.textContent).toContain('HTML')
    expect(networkPanel.textContent).toContain('View full size')
    expect(networkPanel.textContent).not.toContain('Expand artifacts')
    expect(networkPanel.textContent).not.toContain('Collapse artifacts')
    expect(networkPanel.textContent).toContain('Catalog loaded 11')
    // Same host as the action: the row shows the path, its tooltip the whole URL.
    expect(networkTable?.textContent).toContain('/api/catalog/11')
    expect(networkTable?.querySelector('button[title="https://shop.example.com/api/catalog/11"]')).not.toBeNull()
    expect(networkPanel.textContent).toContain('Catalog 59 featured product with additional merchandising detail')
    const artifactBlocks = Array.from(networkPanel.querySelectorAll('.snapshot-code'))
    expect(artifactBlocks).toHaveLength(1)
    expect(artifactBlocks[0].textContent).toContain('"ready_state": "complete"')
    expect(networkPanel.querySelectorAll('.snapshot-code-token-key').length).toBeGreaterThan(0)
    const label = (text: string) => Array.from(networkPanel.querySelectorAll('.replay-code-block .replay-detail-label')).find(node => node.textContent === text)
    expect(label('Console')?.parentElement?.textContent).toContain('Copy')
    expect(label('HTML')?.parentElement?.textContent).toContain('Copy')
    // Raw: the snapshot without request/response fields, as highlighted JSON.
    const rawPanel = await openInspectorTab(container, 'Raw')
    expect(rawPanel.textContent).toContain('Snapshot')
    const rawBlocks = Array.from(rawPanel.querySelectorAll('.snapshot-code'))
    expect(rawBlocks).toHaveLength(1)
    expect(rawBlocks[0].textContent).toContain('"page_url": "https://shop.example.com/catalog"')

    const networkPanelAgain = await openInspectorTab(container, 'Network')
    const viewScreenshotButton = Array.from(networkPanelAgain.querySelectorAll('button')).find(button => button.textContent?.includes('View full size'))
    expect(viewScreenshotButton).toBeTruthy()
    if (!viewScreenshotButton) {
      return
    }

    await act(async () => {
      viewScreenshotButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const screenshotDialog = container.querySelector('[aria-label="Replay Screenshot"]')
    expect(screenshotDialog).not.toBeNull()
    expect(screenshotDialog?.textContent).toContain('Inspect the captured browser replay screenshot at full size.')

    const closeScreenshotButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Close')
    expect(closeScreenshotButton).toBeTruthy()
    if (!closeScreenshotButton) {
      return
    }

    await act(async () => {
      closeScreenshotButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    expect(container.querySelector('[aria-label="Replay Screenshot"]')).toBeNull()
  })

  it('does not render an empty browser artifacts section for metadata-only replay events', async () => {
    apiMock.startDraftScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'web_http_html',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        success: true,
        events: [
          {
            phase: 'action',
            action_name: 'OpenCatalog',
            action_type: 'navigate',
            target: 'https://shop.example.com/catalog',
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:01Z',
            duration_ms: 85,
            success: true,
            headers: {
              Accept: 'text/html',
            },
            snapshot: {
              page_url: 'https://shop.example.com/catalog',
              page_title: 'Catalog',
            },
          },
        ],
    }))

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
    })

    const replayButton = findOpenDebuggerButton(container)
    expect(replayButton).toBeTruthy()
    if (!replayButton) {
      return
    }

    await act(async () => {
      replayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const runReplayButton = findDebuggerRunButton(container)
    expect(runReplayButton).toBeTruthy()
    if (!runReplayButton) {
      return
    }

    await act(async () => {
      runReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    await returnToDebugger(container)
    const timingPanel = await openInspectorTab(container, 'Timing & transport')
    expect(timingPanel.textContent).toContain('Page URL')
    expect(timingPanel.textContent).toContain('https://shop.example.com/catalog')
    expect(timingPanel.textContent).toContain('Page Title')
    expect(timingPanel.textContent).toContain('Catalog')
    // Without artifacts or resources there is no Network view and no empty artifacts section.
    expect(inspectorTab(container, 'Network')).toBeUndefined()
    expect(container.querySelector('[aria-label="Page artifacts"]')).toBeNull()
    expect(container.querySelector('.replay-browser-grid')).toBeNull()
    expect(container.textContent).not.toContain('View full size')
  })

  it('renders the authoring utility sidebar for imported drafts', async () => {
    const importedAuthoringScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        {
          ...initialScript.actions[0],
          name: ' Login Request ',
          body: '{"session":"{{param.session_id}}"}',
        },
        {
          ...initialScript.actions[0],
          name: 'Login Request',
          method: 'GET',
          type: 'GET',
          target: '/orders',
          body: '',
        },
      ],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {
            correlation_suggestions: [
              {
                name: 'session_id',
                source: 'response',
                expression: '$.session.id',
                found_at: 'Step 1',
                used_at: ['Step 2'],
              },
            ],
            parameter_file_sections: {
              'Users.prm': {
                LoginUser: {
                  Table: 'users.csv',
                  ColumnName: 'username',
                },
              },
            },
          },
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedAuthoringScript} />)
    })

    const dslTab = findCenterTab(container, 'DSL')
    expect(dslTab).toBeDefined()
    await act(async () => {
      dslTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const insightsCompanionTab = Array.from(
      container.querySelectorAll<HTMLButtonElement>('[aria-label="Script JSON companion panel"] button[role="tab"]'),
    ).find(tab => tab.textContent === 'Insights')
    if (insightsCompanionTab && insightsCompanionTab.getAttribute('aria-selected') !== 'true') {
      await act(async () => {
        insightsCompanionTab.click()
      })
    }

    expect(container.textContent).toContain('Ready for debug?')
    expect(container.textContent).not.toContain('Guided History')
    expect(container.textContent).not.toContain('Flow Assembly')
    expect(container.textContent).toContain('Repair Actions')
    expect(container.textContent).toContain('Migration Assistant')
    expect(container.textContent).toContain('Draft Diff Review')
    expect(container.textContent).toContain('Correlation Inspector')
    expect(container.textContent).toContain('Parameter Source Inspector')
    expect(container.textContent).toContain('0 errors • 2 warnings')

    const configurationTab = findCenterTab(container, 'Runtime settings')
    expect(configurationTab).toBeDefined()
    await act(async () => {
      configurationTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 25))
    })

    expect(container.querySelector('.actions-sidebar .editor-outline-nav')).not.toBeNull()
    expect(container.querySelector('.actions-sidebar')?.textContent).not.toContain('Starter Blocks')
    expect(container.textContent).toContain('Ready for debug?')
    expect(container.querySelector('#script-details-panel .side-pane-header')?.textContent).toContain('Help')
    expect(container.querySelector('#script-details-panel [data-testid="runtime-help-overview"]')?.textContent).toContain('Target & identity')

    // Imported parameter files are reviewed from the Parameters tab.
    await act(async () => {
      findCenterTab(container, 'Data and parameters')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Datasets'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const openMappingsButton = findButtonByText(container, 'Imported parameter files (1)')
    expect(openMappingsButton).toBeDefined()
    await act(async () => {
      openMappingsButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('Users.prm: LoginUser')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('column username')
    expect(container.querySelector('.imported-parameter-mappings-dialog')?.textContent).toContain('table users.csv')
  })

  it('applies migration assistant fixes and starter blocks from the utility sidebar', async () => {
    const importedAuthoringScript: ScriptDefinition = {
      ...initialScript,
      config: {
        ...initialScript.config,
        think_time: { type: 'fixed', mean_ms: 0, ignore: true },
        pacing: { type: 'none' },
        run_logic: { auto_transactions: 'none' },
      },
      actions: [
        {
          ...initialScript.actions[0],
          name: ' Login Request ',
        },
        {
          ...initialScript.actions[0],
          name: 'Login Request',
          target: '/profile',
          body: '',
        },
      ],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'checkout.usr',
          preserved: {},
        },
      },
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={importedAuthoringScript} />)
    })

    await act(async () => {
      findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const insightsCompanionTab = Array.from(
      container.querySelectorAll<HTMLButtonElement>('[aria-label="Script JSON companion panel"] button[role="tab"]'),
    ).find(tab => tab.textContent === 'Insights')
    if (insightsCompanionTab && insightsCompanionTab.getAttribute('aria-selected') !== 'true') {
      await act(async () => {
        insightsCompanionTab.click()
      })
    }

    const normalizeButton = Array.from(container.querySelectorAll('button')).find(button =>
      button.textContent?.includes('Normalize Names'),
    )
    expect(normalizeButton).toBeTruthy()
    if (!normalizeButton) {
      return
    }

    await act(async () => {
      normalizeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Normalized 2 imported action names')
    expect(container.textContent).toContain('Login_Request')
    expect(container.textContent).toContain('Login_Request_2')

    await act(async () => {
      findCenterTab(container, 'Action editor')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ Add Action')?.click() })
    expect(Array.from(document.querySelectorAll('button')).some(button => button.textContent?.includes('GET request'))).toBe(true)
    expect(Array.from(document.querySelectorAll('button')).some(button => button.textContent?.includes('Poll status'))).toBe(true)
    const starterButton = Array.from(document.querySelectorAll('button')).find(button =>
      button.textContent?.includes('POST JSON'),
    )
    expect(starterButton).toBeTruthy()
    if (!starterButton) {
      return
    }

    await act(async () => {
      starterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Inserted')
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(3)
  })

  it('inserts reusable authoring components and supports guided undo', async () => {
    apiMock.listAuthoringComponents.mockResolvedValueOnce({
      components: [{
        id: 'http-core-api-request-group',
        kind: 'request_group',
        name: 'Core API Request Group',
        protocols: ['http'],
        summary: 'Reusable health and lookup transaction group.',
        actions: [{
          name: 'Health Check',
          type: 'GET',
          method: 'GET',
          target: '/health',
          headers: {},
          body: '',
          assertions: [{ type: 'status_code', expected: 200 }],
        }],
        data_sources: [{
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'unique',
          delimiter: ',',
          first_row_header: true,
          columns: ['username'],
        }],
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} />)
      await Promise.resolve()
      await Promise.resolve()
    })

    const configurationTab = findCenterTab(container, 'Runtime settings')
    expect(configurationTab).toBeDefined()
    await act(async () => {
      configurationTab?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === '+ Add Action')?.click() })
    expect(document.body.textContent).toContain('Core API Request Group')

    const insertButton = Array.from(document.querySelectorAll('.reusable-blocks-panel .starter-block-card')).find(button =>
      button.textContent?.includes('Core API Request Group'),
    ) as HTMLButtonElement | undefined
    expect(insertButton).toBeTruthy()
    if (!insertButton) {
      return
    }

    await act(async () => {
      insertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Inserted Core API Request Group')
    expect(container.textContent).toContain('Health_Check')
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(initialScript.actions.length + 1)

    // Cmd+Z in a text field (an Aura Parameters textarea, say) undoes that
    // field's typing, never the document edit.
    const editorElement = container.querySelector('.script-editor')!
    const field = document.createElement('textarea')
    editorElement.appendChild(field)
    const undoKey = () => new KeyboardEvent('keydown', { key: 'z', metaKey: true, bubbles: true, cancelable: true })
    const fieldUndo = undoKey()
    await act(async () => { field.dispatchEvent(fieldUndo) })
    field.remove()
    expect(fieldUndo.defaultPrevented).toBe(false)
    expect(container.textContent).not.toContain('Undid the last document change.')
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(initialScript.actions.length + 1)
    const editorUndo = undoKey()
    await act(async () => { editorElement.dispatchEvent(editorUndo) })
    expect(editorUndo.defaultPrevented).toBe(true)
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(initialScript.actions.length)
    const editorRedo = new KeyboardEvent('keydown', { key: 'z', metaKey: true, shiftKey: true, bubbles: true, cancelable: true })
    await act(async () => { editorElement.dispatchEvent(editorRedo) })
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(initialScript.actions.length + 1)

    const undoButton = findButtonByTitle(container, 'Undo document change')
    expect(undoButton).toBeTruthy()
    if (!undoButton) {
      return
    }
    expect(undoButton.textContent?.trim()).toBe('')
    expect(undoButton.querySelector('svg')).not.toBeNull()

    await act(async () => {
      undoButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Undid the last document change.')
    expect(Array.from(container.querySelectorAll('.action-item')).length).toBe(initialScript.actions.length)
  })

  it('renders Java-over-HTTP settings for java_http drafts', async () => {
    const javaScript: ScriptDefinition = {
      ...initialScript,
      protocol: 'java_http',
      config: {
        ...initialScript.config,
        java_http: {
          codec: 'java_serialized_object_base64',
          helper_mode: 'sidecar',
          content_type: 'application/x-java-serialized-object',
          accept: 'application/x-java-serialized-object',
          body_encoding: 'base64',
          object_schema: 'com.example.AuthRequest',
          request_mapping: {
            username: 'principal.name',
          },
          response_mapping: {
            'session.token': 'session_token',
          },
          extractor_type: 'opaque',
          preserve_binary_result: true,
        },
      },
      actions: [
        {
          name: 'JavaCall',
          type: 'POST',
          method: 'POST',
          target: '/java/auth',
          headers: {},
          body: 'rO0ABXQABGRlbW8=',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 200 }],
        },
      ],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={javaScript} />)
    })

    expect(container.textContent).toContain('java_serialized_object_base64')
    expect(container.textContent).toContain('run the embedded helper')

    const runtimeToggle = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Runtime settings'))
    expect(runtimeToggle).toBeTruthy()
    if (!runtimeToggle) {
      return
    }

    await act(async () => {
      runtimeToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const javaToggle = runtimeGroupPill(container, 'Java over HTTP settings')
    expect(javaToggle).toBeTruthy()
    if (!javaToggle) {
      return
    }

    await act(async () => {
      javaToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.querySelector('[data-runtime-section="java_http"] .section-summary')?.textContent).toContain('java_serialized_object_base64 · sidecar')

    expect(container.textContent).toContain('Java payload codec')
    expect(container.textContent).toContain('Response mapping')
    // Embedded java_http rejects sidecar, request mapping, object schema and extractor type
    // (pkg/dsl/catalog_java_http_validation.go): stored values surface as removable notices.
    const helperModeSelect = Array.from(container.querySelectorAll('select')).find(select => select.value === 'sidecar')
    expect(helperModeSelect).toBeDefined()
    expect(container.textContent).toContain('sidecar (stored value, not supported here)')
    expect(container.textContent).toContain('Remove request mapping')
    expect(container.textContent).toContain('Remove object schema')
    expect(container.textContent).toContain('Remove extractor type')
    const principalInput = Array.from(container.querySelectorAll('input')).find(input => input.value === 'principal.name')
    const tokenInput = Array.from(container.querySelectorAll('input')).find(input => input.value === 'session_token')
    expect(principalInput).toBeUndefined()
    expect(tokenInput).toBeDefined()
    expect(container.textContent).toContain('Preserve binary responses as base64 text')
  })

  describe('debug start gate', () => {
    beforeEach(() => {
      window.localStorage.removeItem('scriptEditorWorkbenchMode')
    })
    const tlsGate = (index: number) => ({
      name: `web_set_sockets_option_${index}`, type: 'source_review', target: 'web_set_sockets_option',
      metadata: { execution_blocker: 'legacy_tls_replacement', source_function: 'web_set_sockets_option', source_file: 'vuser_init.c', source_line: index + 3 },
    })
    const gateMessage = (index: number) => `init[${index}] "web_set_sockets_option_${index}": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved`
    const warmUp = { name: 'Warm up', type: 'GET', method: 'GET', target: '/warm' }
    const gatedScript = { ...initialScript, init: [tlsGate(0), warmUp, tlsGate(2)] } as ScriptDefinition
    // The same steps, with the gates only the controller knows about.
    const ungatedScript = { ...initialScript, init: [{ ...tlsGate(0), metadata: {} }, warmUp, { ...tlsGate(2), metadata: {} }] } as ScriptDefinition
    const legacyRefusal = () => new ApiError(`script replay is blocked: ${gateMessage(0)}; ${gateMessage(2)}`, 400, { error: `script replay is blocked: ${gateMessage(0)}; ${gateMessage(2)}` })
    const withTopbar = (editor: ReactNode) => <TopbarContributionProvider><TopbarContributionHarness />{editor}</TopbarContributionProvider>
    // The Debug start button lives in the Debug workspace; switch there once (never back) so reads
    // do not round-trip through Author mode and mutate editor state.
    // Reads run outside act() and flush effects with it; click() already runs inside the caller's act().
    const enterDebugWorkspace = (flush: (fn: () => void) => void) => {
      if (container.querySelector('.debug-session-controls .topbar-debug-action')) return
      const debugChip = Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip'))
        .find(chip => chip.textContent?.trim() === 'Debug')
      flush(() => { debugChip?.click() })
    }
    const readDebugBtn = () => {
      enterDebugWorkspace(fn => { act(fn) })
      const btn = container.querySelector<HTMLButtonElement>('.debug-session-controls .topbar-debug-action')!
      return {
        textContent: btn.querySelector('.topbar-action-label')?.textContent ?? btn.textContent,
        disabled: btn.disabled,
        title: btn.getAttribute('data-tooltip') || btn.title,
        className: btn.className,
      }
    }
    const topbarDebug = () => ({
      get textContent() { return readDebugBtn().textContent },
      get disabled() { return readDebugBtn().disabled },
      get title() { return readDebugBtn().title },
      get classList() {
        const { className } = readDebugBtn()
        return { contains: (cls: string) => className.split(/\s+/).includes(cls) }
      },
      click: () => {
        enterDebugWorkspace(fn => { flushSync(fn) })
        const liveBtn = container.querySelector<HTMLButtonElement>('.debug-session-controls .topbar-debug-action')!
        flushSync(() => { liveBtn.click() })
        const singleIter = container.querySelector<HTMLButtonElement>('#debug-run-menu button[role="menuitem"]')
        if (singleIter) {
          flushSync(() => { singleIter.click() })
        }
      },
    })
    const issueChip = () => Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .topbar-meta-chip')).find(chip => /\d+ issues?$/.test(chip.textContent || ''))?.textContent
    const authorProblems = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!.textContent
    const openAuthorProblems = async (buttonLabel?: string) => {
      const authorChip = Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip'))
        .find(chip => chip.textContent?.trim() === 'Author')
      if (authorChip && !authorChip.classList.contains('active')) {
        await act(async () => { authorChip.click() })
      }
      await act(async () => { findButtonByText(container, buttonLabel || authorProblems() || '')!.click() })
    }
    const selectionPath = () => container.querySelector('.inspector-selection-path small')?.textContent
    const notice = () => container.querySelector('.editor-toast.blocked[role="status"]')

    it('turns Debug into "Resolve 2 blockers" that walks the gated steps and never starts', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      expect(topbarDebug().disabled).toBe(false)
      expect(topbarDebug().title).toBe('Choose supported TLS settings and 1 more. Debug and test runs refuse this script until it is resolved.')
      expect(topbarDebug().classList.contains('topbar-debug-action-blocker')).toBe(true)
      await act(async () => { topbarDebug().click() })
      await flushReact()
      expect(Array.from(container.querySelectorAll('[data-testid="topbar-contribution"] .mode-chip')).find(chip => chip.textContent?.trim() === 'Author')?.classList.contains('active')).toBe(true)
      expect(selectionPath()).toContain('init[0]')
      await act(async () => { topbarDebug().click() })
      await flushReact()
      expect(selectionPath()).toContain('init[2]')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('labels the editor\'s own Debug action the same way', async () => {
      await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />) })
      await flushReact()
      const quick = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-ide-quick-actions button')).find(button => button.textContent?.includes('Resolve 2 blockers'))
      expect(quick?.disabled).toBe(false)
      await act(async () => { quick!.click() })
      await flushReact()
      expect(selectionPath()).toContain('init[0]')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('opens an Author Problems blocker row on its step with the repair focused, as Resolve does', async () => {
      await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />) })
      await flushReact()
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      const runFrames = async () => { await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) }) }
      const blockerRow = (source: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'))
        .find(button => button.textContent?.includes('Choose supported TLS settings') && button.textContent.includes(source))
      try {
        await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!.click() })
        // The second gate, so the walk Resolve starts from is not what lands here.
        const row = blockerRow('web_set_sockets_option_2')
        expect(row).toBeTruthy()
        await act(async () => { row!.focus(); row!.click() })
        await flushReact()
        await runFrames()
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      const panel = container.querySelector<HTMLElement>('[data-blocker-repair]')
      expect(selectionPath()).toContain('init[2]')
      expect(panel?.textContent).toContain('Choose supported TLS settings')
      expect(document.activeElement).toBe(panel?.querySelector('select[aria-label="Repair operation"]'))
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('opens a blocker on F5, and keeps F10, Step and Run to selected action from starting', async () => {
      await act(async () => { root.render(<KeyboardShortcutProvider><ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" /></KeyboardShortcutProvider>) })
      await flushReact()
      await act(async () => { findOpenDebuggerButton(container)!.click() })
      const reason = 'Resolve 2 blockers before debugging.'
      const stepControls = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-ide-quick-actions button')).filter(button => (button.dataset.tooltip || button.title) === reason)
      expect(stepControls.map(button => button.querySelector('span:last-child')?.textContent)).toEqual(['Step', 'Step Over', 'Finish Loop'])
      expect(stepControls.every(button => button.disabled)).toBe(true)
      const runTo = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Run to selected action')!
      expect(runTo.disabled).toBe(true)
      expect(runTo.dataset.tooltip || runTo.title).toBe(reason)
      await act(async () => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'F10', bubbles: true })) })
      await flushReact()
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
      await act(async () => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'F5', bubbles: true })) })
      await flushReact()
      expect(container.querySelector('[aria-label="Script Debugger"]')).toBeNull()
      expect(selectionPath()).toContain('init[0]')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('starts a script whose only problems are placeholder values and authoring checks', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [
        { ...initialScript.actions[0], name: 'Store cart', method: 'POST', target: '/store/{{var.c_storeid}}/cart' },
        // An authoring check the browser runs on its own never refuses a start.
        { ...initialScript.actions[0], name: 'Unfinished', target: '' },
      ] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(authorProblems()).toBe('2 issues')
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('shows the gates a refusal names once each, with no error row, and no run', async () => {
      apiMock.startScriptDebugSession.mockRejectedValueOnce(legacyRefusal())
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      const before = Number(/^\d+/.exec(issueChip() || '0')?.[0] || 0)
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      // The two gates the controller named, and nothing for the refusal itself.
      expect(issueChip()).toBe(`${before + 2} issues`)
      expect(container.querySelector('.editor-toast.error')).toBeNull()
      expect(container.querySelector('.replay-live-badge')?.textContent).not.toBe('Running')
      expect(notice()?.textContent).toContain('Debug did not start: 2 problems block replay — Choose supported TLS settings (Init › web_set_sockets_option_0); Choose supported TLS settings (Init › web_set_sockets_option_2).')
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      // Clicking the topbar issue badge in Debug focuses the bottom Problems tab.
      await act(async () => { findButtonByText(container, authorProblems() || '')!.click() })
      expect(container.querySelector('.debugger-problems')?.textContent).toContain('Choose supported TLS settings')
      await openAuthorProblems()
      const dialogText = document.querySelector('[role="dialog"]')?.textContent || ''
      expect(dialogText).not.toContain('script replay is blocked')
      expect(dialogText.match(/Choose supported TLS settings/g)).toHaveLength(2)
      await act(async () => { topbarDebug().click() })
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('keeps the counts when the saved copy, not the edited draft, refused the start, and asks for a save', async () => {
      apiMock.startScriptDebugSession.mockRejectedValueOnce(legacyRefusal())
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Checkout Flow edited') })
      await flushReact()
      const before = issueChip()
      const problemsBefore = authorProblems()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      // The refusal's paths describe the saved copy, not this draft: nothing is added.
      expect(issueChip()).toBe(before)
      expect(authorProblems()).toBe(problemsBefore)
      expect(container.querySelector('.editor-toast.error')).toBeNull()
      expect(container.querySelector('.replay-live-badge')?.textContent).not.toBe('Running')
      expect(notice()?.textContent).toContain('Debug did not start: the saved script still has 2 problems that block replay. Save your changes, then debug.')
      expect(topbarDebug().textContent).toBe('Save and debug')
      // The run's lifecycle records why nothing ran.
      await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(tab => tab.textContent === 'Timeline')!.click() })
      expect(container.querySelector('.debugger-timeline')?.textContent).toContain('Debug did not start')
    })

    it('closes the Debug run modes menu when a blocker replaces it, so its Escape listener lets go', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      enterDebugWorkspace(fn => { act(fn) })
      await flushReact()
      const trigger = () => container.querySelector<HTMLButtonElement>('.debug-session-controls button[aria-haspopup="menu"]')
      await act(async () => { trigger()!.click() })
      await flushReact()
      expect(container.querySelector('#debug-run-menu')).not.toBeNull()
      // A blocker arrives while the menu is open: the dropdown gives way to
      // "Resolve 2 blockers" and the menu's open state goes with it.
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      expect(trigger()).toBeNull()
      // The next Escape reaches its target instead of being swallowed.
      const reached = vi.fn()
      document.body.addEventListener('keydown', reached)
      try {
        await act(async () => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })) })
      } finally { document.body.removeEventListener('keydown', reached) }
      expect(reached).toHaveBeenCalledTimes(1)
      expect((reached.mock.calls[0][0] as KeyboardEvent).defaultPrevented).toBe(false)
      // The dropdown that returns once the gate clears is closed.
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      expect(trigger()?.getAttribute('aria-expanded')).toBe('false')
      expect(container.querySelector('#debug-run-menu')).toBeNull()
    })

    it('moves focus to "Resolve N blockers" when a blocker closes the Debug menu under keyboard focus', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      enterDebugWorkspace(fn => { act(fn) })
      await flushReact()
      const trigger = container.querySelector<HTMLButtonElement>('.debug-session-controls button[aria-haspopup="menu"]')!
      trigger.focus()
      await act(async () => { trigger.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })) })
      await flushReact()
      expect(document.activeElement?.textContent).toBe('Run a single iteration')
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      const resolve = container.querySelector<HTMLButtonElement>('.debug-session-controls .topbar-debug-action')!
      expect(document.activeElement).toBe(resolve)
    })

    it('keeps focus in the session bar when a secret check disables the Debug menu under keyboard focus', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      enterDebugWorkspace(fn => { act(fn) })
      await flushReact()
      const trigger = () => container.querySelector<HTMLButtonElement>('.debug-session-controls button[aria-haspopup="menu"]')!
      trigger().focus()
      await act(async () => { trigger().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })) })
      await flushReact()
      expect(document.activeElement?.getAttribute('role')).toBe('menuitem')
      // A script that needs a project secret: the start waits on its status.
      apiMock.getProjectSecretStatuses.mockReturnValueOnce(new Promise(() => {}))
      const secretScript = { ...ungatedScript, actions: [{ ...ungatedScript.actions[0], headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] } as ScriptDefinition
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={secretScript} projectId="project-1" />)) })
      await flushReact()
      expect(trigger().disabled).toBe(true)
      expect(container.querySelector('#debug-run-menu')).toBeNull()
      const group = container.querySelector<HTMLElement>('.debug-session-controls')!
      expect(document.activeElement).not.toBe(document.body)
      expect(group.contains(document.activeElement)).toBe(true)
    })

    it('titles the Debug menu trigger neutrally, not after Step through (start paused)', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      enterDebugWorkspace(fn => { act(fn) })
      await flushReact()
      const trigger = () => container.querySelector<HTMLButtonElement>('.debug-session-controls button[aria-haspopup="menu"]')!
      expect(trigger().title).toBe('Choose how to run the debugger')
      await act(async () => { container.querySelector<HTMLButtonElement>('button[aria-controls="debug-session-options"]')!.click() })
      const stepThrough = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Step through'))!.querySelector<HTMLInputElement>('input[type="checkbox"]')!
      await act(async () => { stepThrough.click() })
      await flushReact()
      expect(stepThrough.checked).toBe(true)
      expect(trigger().title).toBe('Choose how to run the debugger')
    })

    it('counts a saved copy\'s gate with two codes as two blockers when asking for a save', async () => {
      const twoCodes = 'init[0] "web_set_sockets_option_0": execution blocker restored_body_required, request_body_xml_json_content_type_mismatch blocks replay until the imported behavior is resolved'
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError(`script replay is blocked: ${twoCodes}`, 400, { error: `script replay is blocked: ${twoCodes}` }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Checkout Flow edited') })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(notice()?.textContent).toContain('Debug did not start: the saved script still has 2 problems that block replay. Save your changes, then debug.')
      expect(topbarDebug().textContent).toBe('Save and debug')
      expect(topbarDebug().title).toBe('Your changes are not saved; the saved script still has 2 blockers. Save them, then debug.')
    })

    it('uses the saved copy\'s preflight from a structured refusal while the draft is unchanged', async () => {
      const storedPreflight = { ...buildLocalReplayPreflight(gatedScript), required_secrets: [], missing_secrets: [] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError(`script replay is blocked: ${gateMessage(0)}; ${gateMessage(2)}`, 400, {
        error: `script replay is blocked: ${gateMessage(0)}; ${gateMessage(2)}`, code: 'script_replay_blocked', gate_scope: 'stored_script', issues: [gateMessage(0), gateMessage(2)], preflight: storedPreflight,
      }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={ungatedScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      const gates = () => Array.from(findReadinessCard(container)?.querySelectorAll('.replay-preflight-gates li') || []).map(item => item.textContent)
      expect(gates()).toEqual(['Choose supported TLS settingsInit › web_set_sockets_option_0', 'Choose supported TLS settingsInit › web_set_sockets_option_2'])
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      // An edit makes it describe another document: the draft's own checks
      // return, and the saved copy still needs saving over.
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Checkout Flow edited') })
      await flushReact()
      expect(gates()).toEqual([])
      expect(topbarDebug().textContent).toBe('Save and debug')
    })

    it('keeps the counts when a started run brings the server\'s matching preflight', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Store cart', method: 'POST', target: '/store/{{var.c_storeid}}/cart' }] }
      apiMock.startScriptDebugSession.mockResolvedValueOnce({ ...debugSessionResponse({ group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', success: true, events: [] }), preflight: { ...buildLocalReplayPreflight(script), valid: true } })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      const before = issueChip()
      expect(before).toBe('1 issue')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(issueChip()).toBe(before)
    })

    it('saves a draft whose saved copy is still gated, then starts it', async () => {
      const pair = authoringFixture(gatedScript)
      const repaired = { ...pair.projection.script, init: [{ ...tlsGate(0), metadata: {} }, warmUp, { ...tlsGate(2), metadata: {} }] } as ScriptDefinition
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialRetainedDraft={repaired} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Save and debug')
      expect(topbarDebug().title).toBe('Your changes are not saved; the saved script still has 2 blockers. Save them, then debug.')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      await flushReact()
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(apiMock.updateScript.mock.invocationCallOrder[0]).toBeLessThan(apiMock.startScriptDebugSession.mock.invocationCallOrder[0])
    })

    it('saves first, rather than resolving, when the unsaved draft supplies a value a step\'s review code still names, then starts', async () => {
      const consumer = (target: string) => ({ ...initialScript.actions[0], name: 'Confirm', method: 'POST', target, metadata: { execution_blockers: ['missing_producer:sid'] } })
      const pair = authoringFixture({ ...initialScript, actions: [consumer('/confirm/{{var.sid}}'), consumer('/receipt/{{var.sid}}')] } as ScriptDefinition)
      // The draft declares sid; both steps keep the code the import stamped until a save re-evaluates it.
      const supplied = { ...pair.projection.script, parameters: [{ name: 'sid', type: 'list', values: ['s-1'], update: 'once', selection: 'sequential' }] } as ScriptDefinition
      // The server re-evaluates the codes on save, and the supplied value clears them.
      apiMock.updateScript.mockImplementationOnce(async (id: string, script: ScriptDefinition) => savedAuthoringFixture({ ...script, actions: script.actions.map(action => ({ ...action, metadata: {} })) }, id))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialRetainedDraft={supplied} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Save and debug')
      expect(topbarDebug().title).toBe('Your changes are not saved; the saved script still has 1 blocker. Save them, then debug.')
      // One row for the value, saying what clears it, not a missing value per step.
      await openAuthorProblems()
      const rows = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).map(copy => copy.textContent || '')
      expect(rows.filter(row => row.includes('sid'))).toEqual([expect.stringContaining('Save to update the import review for sid')])
      expect(rows.join(' ')).toContain('The draft now supplies sid, but 2 steps still carry the import review codes that name it missing. Saving re-evaluates their review codes.')
      expect(rows.join(' ')).not.toContain('Missing value: sid')
      await act(async () => { findButtonByText(document.body, 'Close')!.click() })
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      await flushReact()
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(apiMock.updateScript.mock.invocationCallOrder[0]).toBeLessThan(apiMock.startScriptDebugSession.mock.invocationCallOrder[0])
    })

    it('starts the saved script after the page echoes its save', async () => {
      const pair = authoringFixture(gatedScript)
      const repaired = { ...pair.projection.script, init: [{ ...tlsGate(0), metadata: {} }, warmUp, { ...tlsGate(2), metadata: {} }] } as ScriptDefinition
      // The page hands the editor the saved copy back, as a new object.
      const onSave = vi.fn((saved: StoredScript) => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={saved.authoring_projection!.script} initialAuthoring={{ projection: saved.authoring_projection!, etag: `"script-authoring-v1:${saved.content_revision}"` }} projectId="project-1" onSave={onSave} />)) })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialRetainedDraft={repaired} projectId="project-1" onSave={onSave} />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Save and debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      await flushReact()
      expect(onSave).toHaveBeenCalledTimes(1)
      // The run starts in this editor, so a page hosting it keeps it open.
      expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ id: 'script-1' }), { keepAuthoringOpen: true })
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('starts nothing when the editor moved to another script while the save ran', async () => {
      const pair = authoringFixture(gatedScript)
      const repaired = { ...pair.projection.script, init: [{ ...tlsGate(0), metadata: {} }, warmUp, { ...tlsGate(2), metadata: {} }] } as ScriptDefinition
      let finishSave!: (saved: StoredScript) => void
      apiMock.updateScript.mockReturnValueOnce(new Promise(resolve => { finishSave = resolve }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialRetainedDraft={repaired} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
      // Another script, clean and ready to debug, opens in the same editor.
      const other = { ...initialScript, id: 'script-2', name: 'Other flow' } as ScriptDefinition
      const otherPair = authoringFixture(other, 'script-2', 'project-1')
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-2" initialScript={otherPair.projection.script} initialAuthoring={otherPair} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Debug')
      await act(async () => { finishSave(savedAuthoringFixture(repaired)) })
      await flushReact()
      await flushReact()
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('starts nothing when Save and debug queues a Java Vuser draft for approval, and keeps its notice', async () => {
      const javaScript: ScriptDefinition = { ...initialScript, protocol: 'java_vuser', name: 'Java Checkout Flow', actions: [{ name: 'Java action', type: 'java_vuser_run', target: '', params: { method: 'action' } }] }
      apiMock.createAuthoringSession.mockResolvedValueOnce({
        id: 'java-authoring-session-1', source: 'manual', name: 'Java Checkout Flow', status: 'reviewing',
        created_at: '2026-05-17T00:00:00Z', updated_at: '2026-05-17T00:00:00Z', last_accessed_at: '2026-05-17T00:00:00Z',
      })
      // The controller's older refusal names the saved copy's gates, so the editor asks for a save.
      apiMock.startDraftScriptDebugSession.mockRejectedValue(legacyRefusal())
      const onApprovalQueued = vi.fn()
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={javaScript} initiallyDirty projectId="project-1" onApprovalQueued={onApprovalQueued} />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(topbarDebug().textContent).toBe('Save and debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      await flushReact()
      expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(1)
      expect(onApprovalQueued).toHaveBeenCalledTimes(1)
      // No library script exists to debug: no start the server refuses.
      expect(apiMock.startDraftScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Java Vuser draft "Java Checkout Flow" queued for approval.')
    })

    // The saved copy also sends OLD_TOKEN, which the draft no longer uses: the
    // save changes which project secrets the script needs, so the start waits
    // for their status. Each status check answers when the test says so.
    const secretHeaders = (script: ScriptDefinition, names: string[]) => ({ ...script, actions: [{ ...script.actions[0], headers: Object.fromEntries(names.map(name => [`X-${name}`, `{{secret.${name}}}`])) }] }) as ScriptDefinition
    const savedSecretStatus = (names: string[]) => ({
      script_id: 'script-1', project_id: 'project-1', required: names, configured: names, missing: [],
      secrets: names.map(name => ({ name, configured: true })),
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false },
    })
    const renderSecretChangingSave = async () => {
      const pair = authoringFixture(secretHeaders(gatedScript, ['LOGIN_TOKEN', 'OLD_TOKEN']))
      const repaired = secretHeaders({ ...pair.projection.script, init: [{ ...tlsGate(0), metadata: {} }, warmUp, { ...tlsGate(2), metadata: {} }] } as ScriptDefinition, ['LOGIN_TOKEN'])
      const answers: Array<(configured: boolean | 'unavailable') => void> = []
      apiMock.getScriptSecretStatus.mockResolvedValue(savedSecretStatus(['LOGIN_TOKEN', 'OLD_TOKEN']))
      apiMock.getProjectSecretStatuses.mockImplementation((projectId: string, names: string[]) => new Promise((resolve, reject) => {
        answers.push(configured => configured === 'unavailable'
          ? reject(new Error('Secret status is unavailable'))
          : resolve({ project_id: projectId, capabilities: savedSecretStatus([]).capabilities, secrets: names.map(name => ({ name, configured })) }))
      }))
      apiMock.updateScript.mockImplementation(async (id: string, script: ScriptDefinition) => {
        apiMock.getScriptSecretStatus.mockResolvedValue(savedSecretStatus(['LOGIN_TOKEN']))
        return savedAuthoringFixture(script, id)
      })
      const answerAll = async (configured: boolean | 'unavailable') => {
        await act(async () => { answers.splice(0).forEach(answer => answer(configured)) })
        await flushReact()
      }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} initialRetainedDraft={repaired} projectId="project-1" />)) })
      await flushReact()
      await answerAll(true)
      expect(topbarDebug().textContent).toBe('Save and debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      await flushReact()
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
      expect(apiMock.getProjectSecretStatuses).toHaveBeenLastCalledWith('project-1', ['LOGIN_TOKEN'])
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
      return answerAll
    }

    it('starts a save that changed the secrets the script needs once their status is known, once', async () => {
      const answerAll = await renderSecretChangingSave()
      await answerAll(true)
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('drops that start when the secret status cannot be checked', async () => {
      const answerAll = await renderSecretChangingSave()
      await answerAll('unavailable')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
      // The retry is the author's: its answer starts nothing by itself.
      const retry = findButtonByText(container, 'Retry credential check')
      expect(retry).toBeTruthy()
      await act(async () => { retry!.click() })
      await answerAll(true)
      expect(topbarDebug().textContent).toBe('Debug')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('drops that start when the draft is edited while the secret status is checked', async () => {
      const answerAll = await renderSecretChangingSave()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Checkout Flow edited') })
      await answerAll(true)
      expect(topbarDebug().textContent).toBe('Debug')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('waits and says why, instead of offering a save, while the editor is held for reconciliation', async () => {
      // The retained draft removed the gates; the saved copy still has them,
      // and the editor cannot save over it until its baseline is reviewed.
      await act(async () => { root.render(<KeyboardShortcutProvider>{withTopbar(<ScriptEditor scriptId="script-1" initialScript={gatedScript} initialAuthoring={null} initialRetainedDraft={ungatedScript} initialRetainedNeedsReview projectId="project-1" />)}</KeyboardShortcutProvider>) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(true)
      expect(topbarDebug().title).toBe('Load and review the current version of the script before saving and debugging.')
      await act(async () => { document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'F5', bubbles: true })) })
      await flushReact()
      expect(apiMock.updateScript).not.toHaveBeenCalled()
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    // A request that sends {{var.token}}, and the server's view of it: blocking
    // without session variables, ready with token supplied.
    const tokenScript: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Store cart', target: '/cart', headers: { Authorization: 'Bearer {{var.token}}' } }] }
    const tokenBlocked = { ...buildLocalReplayPreflight(tokenScript), valid: false, missing_variables: ['token'], blocking_variables: ['token'], placeholder_variables: [], required_secrets: [], missing_secrets: [] }
    const tokenReady = { ...buildLocalReplayPreflight(tokenScript, { token: 'abc' }), required_secrets: [], missing_secrets: [] }
    const modeChip = (label: string) => Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(chip => chip.textContent?.trim() === label)!
    const setSessionVariables = async (text: string) => {
      await act(async () => { modeChip('Debug').click() })
      const options = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('Debug options'))!
      if (options.getAttribute('aria-expanded') !== 'true') await act(async () => { options.click() })
      const editJsonButton = findButtonByText(container, 'Edit as JSON')
      if (editJsonButton) await act(async () => { editJsonButton.click() })
      await act(async () => { changeTextareaValue(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Session variables (JSON)"]')!, text) })
      await flushReact()
    }

    it('rechecks a clean saved script as a draft with its session variables, so a value they supply does not refuse Debug', async () => {
      apiMock.validateScript.mockResolvedValue({ script_id: 'script-1', valid: true, issues: [], warnings: [], preflight: tokenBlocked })
      apiMock.validateDraftScript.mockResolvedValue({ script_id: '', valid: true, issues: [], warnings: [], preflight: tokenReady })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={tokenScript} projectId="project-1" />)) })
      await flushReact()
      await setSessionVariables('{"token": "abc"}')
      await act(async () => { findButtonByTitle(container, 'Recheck script readiness')!.click(); await Promise.resolve() })
      await flushReact()
      // The stored check judges without session variables; a start would not.
      expect(apiMock.validateScript).not.toHaveBeenCalled()
      expect(apiMock.validateDraftScript).toHaveBeenCalledWith(expect.objectContaining({ name: tokenScript.name }), 'project-1', undefined, { token: 'abc' }, { fingerprint: expect.any(String) })
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
    })

    it('stops holding a refused start\'s values against the draft once the session variables supply them', async () => {
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: tokenBlocked }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={tokenScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      // The refusal was judged without token; with it, the draft starts again.
      await setSessionVariables('{"token": "abc"}')
      expect(topbarDebug().textContent).toBe('Debug')
    })

    it('stops trusting a finished run\'s preflight once an edit adds a blocker', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Store cart', target: '/cart' }] }
      const runPreflight = { ...buildLocalReplayPreflight(script), valid: true, required_secrets: [], missing_secrets: [] }
      apiMock.startScriptDebugSession.mockResolvedValueOnce({
        ...debugSessionResponse({ group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', success: true, events: [] }, { preflight: runPreflight }),
        preflight: runPreflight,
      })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(topbarDebug().textContent).toBe('Debug')
      // An undeclared {{param.*}} refuses replay; the run's preflight predates it.
      await act(async () => { modeChip('Author').click() })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Store cart"]')!.click() })
      await flushReact()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('.action-editor-panel input[data-author-field="target"]')!, '/cart/{{param.tenant}}') })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('opens a gated request inside a transaction on its own repair, from Resolve and from its row', async () => {
      const filler = (name: string) => ({ ...initialScript.actions[0], name, target: `/${name.toLowerCase()}` })
      const script: ScriptDefinition = { ...initialScript, actions: [filler('Home'), filler('Browse'), filler('Cart'), {
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/checkout',
        params: { requests: [
          { name: 'Begin', type: 'GET', method: 'GET', target: '/begin' },
          { name: 'Confirm', type: 'POST', method: 'POST', target: '/confirm/{{var.sid}}', metadata: { execution_blockers: ['missing_producer:sid'] } },
        ] },
      }] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      const runFrames = async () => { await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) }) }
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')
      try {
        await act(async () => { topbarDebug().click() })
        await flushReact()
        await runFrames()
        // The request, not the transaction wrapping it, which has no blocker.
        expect(selectionPath()).toContain('actions[3].params.requests[1]')
        expect(panel()?.querySelector('h4')?.textContent).toBe('This step blocks replay')
        // Its Author Problems row opens the same step.
        await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Home"]')!.click() })
        await flushReact()
        expect(panel()).toBeNull()
        await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^\d+ issues?$/.test(button.textContent || ''))!.click() })
        const row = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('sid'))
        expect(row).toBeTruthy()
        await act(async () => { row!.click() })
        await flushReact()
        await runFrames()
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      expect(selectionPath()).toContain('actions[3].params.requests[1]')
      expect(panel()?.querySelector('h4')?.textContent).toBe('This step blocks replay')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('sends an unsaved draft opened from the import review back there for a protected body, and a saved script to import its source again', async () => {
      const masked = { name: 'Submit', type: 'POST', method: 'POST', target: '/submit', body: '****', metadata: { execution_blockers: ['restored_body_required'] } }
      const script: ScriptDefinition = { ...initialScript, actions: [...initialScript.actions, masked] }
      const fromReview = 'A protected request body can be restored only while importing: return to the import review to supply the protected body.'
      const reimport = 'A protected request body can be restored only while importing: import the source again to restore it.'
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')
      const problemRow = async () => {
        await openAuthorProblems()
        const row = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).find(copy => copy.textContent?.includes('Restore protected request body'))?.textContent || ''
        await act(async () => { findButtonByText(document.body, 'Close')!.click() })
        return row
      }
      const openBlockedStep = async () => {
        expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
        await act(async () => { topbarDebug().click() })
        await flushReact()
        expect(selectionPath()).toContain(`actions[${script.actions.length - 1}]`)
      }

      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={script} projectId="project-1" returnTarget={{ label: 'Back to converted script', onReturn: vi.fn() }} />)) })
      await flushReact()
      const draftRow = await problemRow()
      expect(draftRow).toContain(fromReview)
      expect(draftRow).not.toContain(reimport)
      await openBlockedStep()
      expect(panel()?.querySelector('.script-blocker-repair-reasons p')?.textContent).toContain(fromReview)
      expect(panel()?.querySelector('.script-blocker-repair-note')?.textContent).toBe('Needs the body repair in the import review.')

      // Saved, it has no import review behind it.
      await act(async () => { root.unmount() })
      root = createRoot(container)
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(await problemRow()).toContain(reimport)
      await openBlockedStep()
      expect(panel()?.querySelector('.script-blocker-repair-reasons p')?.textContent).toContain(reimport)
      expect(panel()?.querySelector('.script-blocker-repair-note')?.textContent).toBe('Needs a source change or re-import.')
    })

    it('lists two alike gates in one transaction apart, and Resolve reaches each request', async () => {
      const filler = (name: string) => ({ ...initialScript.actions[0], name, target: `/${name.toLowerCase()}` })
      const masked = (name: string) => ({ name, type: 'POST', method: 'POST', target: `/${name.toLowerCase()}`, body: '****', metadata: { execution_blockers: ['restored_body_required'] } })
      const script: ScriptDefinition = { ...initialScript, actions: [filler('Home'), filler('Browse'), filler('Cart'), {
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/checkout',
        params: { requests: [masked('Begin'), masked('Confirm')] },
      }] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      // Each request is its own row, named by the request it sits on.
      await openAuthorProblems()
      const rows = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).filter(copy => copy.textContent?.includes('Restore protected request body'))
      expect(rows.map(row => row.querySelector('small')?.textContent)).toEqual(['Actions › Checkout_Txn › Begin', 'Actions › Checkout_Txn › Confirm'])
      expect(issueChip()).toBe(`${/\d+/.exec(authorProblems() || '')?.[0]} issues`)
      await act(async () => { document.querySelector<HTMLButtonElement>('[role="dialog"] .issue-details-header button')!.click() })
      await act(async () => { topbarDebug().click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[3].params.requests[0]')
      await act(async () => { topbarDebug().click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[3].params.requests[1]')
      expect(document.querySelector('[role="dialog"]')).toBeNull()
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('lists a refused start\'s static issue once, as the editor\'s own check, and Resolve opens it', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], name: 'Login', target: '' }] }
      const refused = { ...buildLocalReplayPreflight(script), valid: false, issues: ['actions[0] "Login": missing target'], required_secrets: [], missing_secrets: [] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: refused }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      const before = authorProblems()
      // Authoring checks alone never refuse a start.
      expect(topbarDebug().textContent).toBe('Debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      // The controller's words for it are the same problem as the check's.
      expect(authorProblems()).toBe(before)
      await openAuthorProblems()
      const errors = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy strong')).map(title => title.textContent)
      expect(errors.filter(title => /target/i.test(title || ''))).toEqual(['Action target is required for this protocol step.'])
      await act(async () => { document.querySelector<HTMLButtonElement>('[role="dialog"] .issue-details-header button')!.click() })
      // The server refuses it until it is fixed, so Debug says so and opens that check.
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      expect(notice()?.textContent).toContain('Debug did not start: 1 problem blocks replay — Action target is required for this protocol step (Actions › Login).')
      await act(async () => { topbarDebug().click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[0]')
      expect(document.querySelector('[role="dialog"]')).toBeNull()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('opens the step a Checks & readiness gate names, not a row for the step enclosing it', async () => {
      const filler = (name: string) => ({ ...initialScript.actions[0], name, target: `/${name.toLowerCase()}` })
      const script: ScriptDefinition = { ...initialScript, actions: [filler('Home'), filler('Browse'), filler('Cart'), {
        name: 'Checkout_Txn', type: 'http_sequence', method: 'SEQUENCE', target: '/checkout', metadata: { execution_blocker: 'import_review_required' },
        params: { requests: [
          { name: 'Begin', type: 'GET', method: 'GET', target: '/begin' },
          { name: 'Confirm', type: 'POST', method: 'POST', target: '/confirm/{{param.tenant}}', metadata: { execution_blockers: ['missing_producer:tenant'] } },
        ] },
      }] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      // The request's gate folds into the tenant row, titled as Author
      // Problems titles it; the transaction's own gate has a row whose path
      // starts the request's.
      const gate = (name: string) => Array.from(findReadinessCard(container)?.querySelectorAll<HTMLButtonElement>('.replay-preflight-gates button') || []).find(button => button.textContent?.includes(name))
      expect(gate('Review imported behavior')).toBeTruthy()
      await act(async () => { gate('Unresolved value: tenant')!.click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[3].params.requests[1]')
    })

    it('locates two alike gates on one transaction\'s requests apart in Checks & readiness, as Author Problems does', async () => {
      const request = (name: string, target: string) => ({ name, type: 'GET', method: 'GET', target, metadata: { execution_blockers: ['legacy_tls_replacement'] } })
      const script: ScriptDefinition = { ...initialScript, actions: [initialScript.actions[0], initialScript.actions[0], {
        name: 'Login', type: 'http_sequence', method: 'SEQUENCE', target: '/login',
        params: { requests: [request('Request A', '/login/a'), request('Request B', '/login/b')] },
      }] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      const gates = () => Array.from(findReadinessCard(container)?.querySelectorAll<HTMLButtonElement>('.replay-preflight-gates button') || [])
      expect(gates().map(button => [button.querySelector('strong')?.textContent, button.querySelector('small')?.textContent])).toEqual([
        ['Choose supported TLS settings', 'Actions › Login › Request A'],
        ['Choose supported TLS settings', 'Actions › Login › Request B'],
      ])
      await openAuthorProblems()
      const sources = Array.from(document.querySelectorAll('[role="dialog"] button')).map(button => button.textContent || '').filter(text => text.includes('Choose supported TLS settings'))
      expect(sources.map(text => /Actions › Login › Request [AB]/.exec(text)?.[0])).toEqual(['Actions › Login › Request A', 'Actions › Login › Request B'])
    })

    it('lists a request gated by two codes as two problems in Checks & readiness, as Debug and Author Problems count it', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [initialScript.actions[0], {
        name: 'Submit order', type: 'POST', method: 'POST', target: '/orders', body: '<order/>',
        metadata: { execution_blockers: ['request_body_xml_json_content_type_mismatch', 'restored_body_required'] },
      }] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      const gates = () => Array.from(findReadinessCard(container)?.querySelectorAll<HTMLButtonElement>('.replay-preflight-gates button') || [])
      expect(gates().map(button => button.querySelector('strong')?.textContent)).toEqual(['Body is XML but Content-Type declares JSON', 'Restore protected request body'])
      await act(async () => { gates()[1].click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[1]')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('words a value the server says configuration blocks as configuration, in the refusal and in Author Problems', async () => {
      // The draft sends {{var.host}} as placeholder text before a step sets
      // it; the controller also finds it in configuration, which no step can supply.
      const script: ScriptDefinition = { ...initialScript, actions: [
        { ...initialScript.actions[0], name: 'Store cart', target: '/cart?h={{var.host}}' },
        { name: 'Set host', type: 'source_parameter', target: '', params: { function: 'lr_save_string', args: ['shop.example.test', 'host'] } },
      ] }
      const refused = { ...buildLocalReplayPreflight(script), valid: false, blocking_variables: ['host'], placeholder_variables: [], late_produced_variables: ['host'], config_blocking_variables: ['host'], required_secrets: [], missing_secrets: [] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: refused }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      // Moving the producer cannot clear it, so it is not a producer-order problem.
      expect(notice()?.textContent).toContain('Debug did not start: 1 problem blocks replay — Replace configuration reference: host.')
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await openAuthorProblems()
      const dialogText = document.querySelector('[role="dialog"]')?.textContent || ''
      expect(dialogText).toContain('Protocol configuration references host. Configuration is applied before any step runs, so replay refuses it. Replace the reference with a literal configuration value.')
      expect(dialogText).not.toContain('Check producer order: host')
    })

    it('says why a start refused only for a project secret the controller could not resolve did not start, and keeps Debug available', async () => {
      const script: ScriptDefinition = { ...initialScript, actions: [{ ...initialScript.actions[0], headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] }
      // The project reads the secret as configured; the controller could not
      // resolve its value (its provider failed), so it refused the start.
      apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
        project_id: projectId,
        capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false },
        secrets: names.map(name => ({ name, configured: true })),
      }))
      const refused = { ...buildLocalReplayPreflight(script), valid: false, required_secrets: ['LOGIN_TOKEN'], missing_secrets: ['LOGIN_TOKEN'] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: refused }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Debug')
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(container.querySelector('.editor-toast.error')).toBeNull()
      // The editor lists no blocker for it, so the refusal's own line says
      // what refused the start; Debug stays available for a retry.
      expect(notice()?.textContent).toBe('Debug did not start: 1 problem blocks replay — Configure project secret: LOGIN_TOKEN.')
      expect(notice()?.querySelector('button')).toBeNull()
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
    })

    it('words a start refused for a Custom proxy secret the controller could not resolve as the proxy\'s blocker', async () => {
      const script: ScriptDefinition = {
        ...initialScript,
        config: { ...initialScript.config, http: { ...initialScript.config.http, proxy_mode: 'custom', proxy: { url: 'http://proxy.example.test:8080', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
      }
      // The project reads the secret as configured; the controller could not
      // resolve its value, so it refused the start.
      apiMock.getProjectSecretStatuses.mockImplementation(async (projectId: string, names: string[]) => ({
        project_id: projectId,
        capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: false },
        secrets: names.map(name => ({ name, configured: true })),
      }))
      const refused = { ...buildLocalReplayPreflight(script), valid: false, required_secrets: ['ENTERPRISE_PROXY_PASSWORD'], missing_secrets: ['ENTERPRISE_PROXY_PASSWORD'] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: refused }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
      expect(notice()?.textContent).toBe('Debug did not start: 1 problem blocks replay — Custom proxy credential not bound.')
    })

    it('opens a configuration reference where it is replaced, in Runtime Settings, not a step that uses the name', async () => {
      const script: ScriptDefinition = { ...initialScript, config: { ...initialScript.config, base_url: 'https://{{var.host}}' }, actions: [
        { ...initialScript.actions[0], name: 'Store cart', target: '/cart?h={{var.host}}' },
        { name: 'Set host', type: 'source_parameter', target: '', params: { function: 'lr_save_string', args: ['shop.example.test', 'host'] } },
      ] }
      const refused = { ...buildLocalReplayPreflight(script), valid: false, blocking_variables: ['host'], placeholder_variables: [], late_produced_variables: ['host'], config_blocking_variables: ['host'], required_secrets: [], missing_secrets: [] }
      apiMock.startScriptDebugSession.mockRejectedValueOnce(new ApiError('script replay is not ready', 400, { error: 'script replay is not ready', preflight: refused }))
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await act(async () => { modeChip('Author').click() })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Set host"]')!.click() })
      await flushReact()
      expect(selectionPath()).toContain('actions[1]')
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      try {
        await openAuthorProblems()
        const row = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Replace configuration reference: host'))
        expect(row).toBeTruthy()
        await act(async () => { row!.click() })
        await flushReact()
        await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(container.querySelector('[data-author-field="base_url"]'))
      // Not "Store cart", whose use of host is only a placeholder.
      expect(selectionPath()).toContain('actions[1]')
    })

    it('opens a configuration reference in Runtime Settings when a gated step also uses the name', async () => {
      // The step's own gate on host is evidence of the configuration
      // reference, as the importer groups it: no step repair supplies configuration.
      const script: ScriptDefinition = { ...initialScript, config: { ...initialScript.config, base_url: 'https://{{var.host}}' }, actions: [
        { ...initialScript.actions[0], name: 'Store cart', target: '/cart?h={{var.host}}', metadata: { execution_blockers: ['missing_producer:host'] } },
        { ...initialScript.actions[0], name: 'Browse', target: '/browse' },
      ] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await act(async () => { modeChip('Author').click() })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Browse"]')!.click() })
      await flushReact()
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      const runFrames = async () => { await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) }) }
      const baseUrl = () => container.querySelector('[data-author-field="base_url"]')
      try {
        await act(async () => { topbarDebug().click() })
        await flushReact()
        await runFrames()
        expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
        expect(document.activeElement).toBe(baseUrl())
        expect(container.querySelector('[data-blocker-repair]')).toBeNull()
        expect(selectionPath()).toContain('actions[1]')
        // Its Author Problems row says where it is fixed, not the step, and opens the same place.
        await act(async () => { findCenterTab(container, 'Action editor')!.click() })
        expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('false')
        await openAuthorProblems()
        const row = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(button => button.textContent?.includes('Replace configuration reference: host'))
        expect(row?.querySelector('small')?.textContent).toBe('Replay readiness')
        await act(async () => { row!.click() })
        await flushReact()
        await runFrames()
        expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
        expect(document.activeElement).toBe(baseUrl())
        // Checks & readiness lists the step's gate under the value, and opens it the same way.
        await act(async () => { findCenterTab(container, 'Action editor')!.click() })
        const gate = findReadinessCard(container)?.querySelector<HTMLButtonElement>('.replay-preflight-gates li button')
        expect(gate?.textContent).toContain('Replace configuration reference: host')
        await act(async () => { gate!.click() })
        await flushReact()
        await runFrames()
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('[data-blocker-repair]')).toBeNull()
      expect(selectionPath()).toContain('actions[1]')
    })

    it('opens a configuration reference in Runtime Settings from a gate with another code too, and the other code on its step', async () => {
      // The step's gate names host and a TLS replacement: two rows in Checks
      // & readiness, each opening its own problem, whichever code comes first.
      const script: ScriptDefinition = { ...initialScript, config: { ...initialScript.config, base_url: 'https://{{var.host}}' }, actions: [
        { ...initialScript.actions[0], name: 'Store cart', target: '/cart?h={{var.host}}', metadata: { execution_blockers: ['missing_producer:host', 'legacy_tls_replacement'] } },
        { ...initialScript.actions[0], name: 'Browse', target: '/browse' },
      ] }
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      await act(async () => { modeChip('Author').click() })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="Browse"]')!.click() })
      await flushReact()
      const gate = (title: string) => Array.from(findReadinessCard(container)?.querySelectorAll<HTMLButtonElement>('.replay-preflight-gates li button') || []).find(button => button.querySelector('strong')?.textContent === title)
      expect(gate('Replace configuration reference: host')).toBeTruthy()
      expect(gate('Choose supported TLS settings')).toBeTruthy()
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      try {
        await act(async () => { gate('Replace configuration reference: host')!.click() })
        await flushReact()
        await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(container.querySelector('[data-author-field="base_url"]'))
      expect(container.querySelector('[data-blocker-repair]')).toBeNull()
      expect(selectionPath()).toContain('actions[1]')

      // The TLS code's row opens its own step.
      await act(async () => { findCenterTab(container, 'Action editor')!.click() })
      await act(async () => { gate('Choose supported TLS settings')!.click() })
      await flushReact()
      expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('false')
      expect(selectionPath()).toContain('actions[0]')
    })

    it('never counts an import fidelity blocker from a recheck as a replay blocker', async () => {
      apiMock.validateScript.mockResolvedValueOnce({
        script_id: 'script-1', valid: false, warnings: [],
        issues: ['import fidelity blocker: Imported script is marked not promotable to executable.'],
        preflight: { ...buildLocalReplayPreflight(initialScript), required_secrets: [], missing_secrets: [] },
      })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.validateScript).toHaveBeenCalledTimes(1)
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
      const chip = Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .topbar-meta-chip')).find(item => /issues?$/.test(item.textContent || ''))
      expect(chip?.dataset.tone).toBe('warning')
      await openAuthorProblems()
      const note = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).find(copy => copy.textContent?.includes('Import review: Imported script is marked not promotable to executable.'))
      expect(note?.textContent).toContain('Promotion and load-test launch hold this imported script for review. Debug runs are not refused for it.')
    })

    it('shows a recheck that fails only for import review folds as "Needs review", and any static issue as "Checks failed"', async () => {
      const fold = 'import fidelity blocker: Imported script needs import review before promotion: conditional_producer:c_storeid.'
      const recheck = (issues: string[]) => apiMock.validateScript.mockResolvedValueOnce({
        script_id: 'script-1', valid: false, warnings: [], issues,
        preflight: { ...buildLocalReplayPreflight(initialScript), required_secrets: [], missing_secrets: [] },
      })
      const checkedChip = () => Array.from(container.querySelectorAll<HTMLElement>('.script-status-chip')).find(chip => /^(Unchecked|Recheck|Checked|Needs review|Checks failed):/.test(chip.textContent || ''))!
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)) })
      await flushReact()

      recheck([fold])
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(topbarDebug().disabled).toBe(false)
      // The readiness card lives in the Author workspace.
      await act(async () => { modeChip('Author').click() })
      expect(checkedChip().classList.contains('warn')).toBe(true)
      expect(checkedChip().classList.contains('bad')).toBe(false)
      expect(checkedChip().textContent?.startsWith('Needs review:')).toBe(true)
      expect(checkedChip().title).toBe('Validation evidence: needs import review before promotion; debug runs are not refused for it. Checks & readiness has the details.')
      expect(findReadinessCard(container)?.textContent).toContain('Validation evidence: needs import review before promotion.')

      // A static issue beside the fold is a failed check.
      recheck([fold, 'actions[0] "Login": missing target'])
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.validateScript).toHaveBeenCalledTimes(2)
      expect(checkedChip().classList.contains('bad')).toBe(true)
      expect(checkedChip().textContent?.startsWith('Checks failed:')).toBe(true)
      expect(checkedChip().title).toBe('Validation evidence: needs changes. Checks & readiness has the details.')
      expect(findReadinessCard(container)?.textContent).toContain('Validation evidence: needs changes.')
    })

    it('headlines a recheck that fails only for import review folds as a review in Checks & readiness, and any static issue as a failed check', async () => {
      const fold = 'import fidelity blocker: Imported script needs import review before promotion: conditional_producer:c_storeid.'
      const missingTarget = 'actions[0] "Login": missing target'
      const recheck = (issues: string[]) => apiMock.validateScript.mockResolvedValueOnce({
        script_id: 'script-1', valid: false, warnings: [], issues,
        preflight: { ...buildLocalReplayPreflight(initialScript), required_secrets: [], missing_secrets: [] },
      })
      const message = () => findReadinessCard(container)!.querySelector<HTMLElement>('.readiness-validation-message')!
      const listed = () => Array.from(message().querySelectorAll('li')).map(item => item.textContent)
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)) })
      await flushReact()

      recheck([fold])
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(message().classList.contains('warning')).toBe(true)
      expect(message().classList.contains('error')).toBe(false)
      expect(message().querySelector('strong')?.textContent).toBe('Needs import review before promotion. Debug runs are not refused for it.')
      expect(listed()).toEqual(['Import review: Check producer order: c_storeid'])
      expect(findReadinessCard(container)?.textContent).not.toContain('Script validation failed.')

      // A static issue beside the fold is a failed check, headlined as one.
      recheck([fold, missingTarget])
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.validateScript).toHaveBeenCalledTimes(2)
      expect(message().classList.contains('error')).toBe(true)
      expect(message().querySelector('strong')?.textContent).toBe('Script validation failed.')
      expect(listed()).toEqual([fold, missingTarget])
    })

    it('lists a gate a recheck folds into its issues once, as a blocker, and keeps other folds as import review notes', async () => {
      const trailing = 'One or more response contributors or one-shot headers occur after the final request and cannot be bound faithfully.'
      apiMock.validateScript.mockResolvedValueOnce({
        script_id: 'script-1', valid: false, warnings: [],
        issues: ['import fidelity blocker: legacy_tls_replacement at init[0]', 'import fidelity blocker: legacy_tls_replacement at init[2]', `import fidelity blocker: ${trailing}`],
        preflight: { ...buildLocalReplayPreflight(gatedScript), required_secrets: [], missing_secrets: [] },
      })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={gatedScript} projectId="project-1" />)) })
      await flushReact()
      const before = { chip: issueChip(), problems: authorProblems() }
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.validateScript).toHaveBeenCalledTimes(1)
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      // Only the trailing-contributor sentence is new: the TLS folds are the two gates.
      const count = (text?: string | null) => Number(/(\d+)/.exec(text || '')?.[1])
      expect(count(issueChip())).toBe(count(before.chip) + 1)
      expect(count(authorProblems())).toBe(count(before.problems) + 1)
      await openAuthorProblems()
      const copies = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).map(copy => copy.textContent || '')
      expect(copies.filter(copy => copy.includes('Choose supported TLS settings'))).toHaveLength(2)
      expect(copies.filter(copy => copy.includes('Import review:'))).toEqual([expect.stringContaining(`Import review: ${trailing}`)])
      expect(copies.some(copy => copy.includes('Import review: legacy_tls_replacement'))).toBe(false)
      await act(async () => { document.querySelector<HTMLButtonElement>('[role="dialog"] .issue-details-header button')!.click() })
      // The TLS folds are gates that refuse a debug run: neither the status
      // chip nor Checks & readiness says debug runs are not refused, and
      // Checks & readiness, like Author Problems, lists only the new fold.
      const checkedChip = Array.from(container.querySelectorAll<HTMLElement>('.script-status-chip')).find(chip => chip.textContent?.startsWith('Needs review:'))
      expect(checkedChip?.title).toBe('Validation evidence: needs import review before promotion. Checks & readiness has the details.')
      const message = findReadinessCard(container)!.querySelector<HTMLElement>('.readiness-validation-message')!
      expect(message.querySelector('strong')?.textContent).toBe('Needs import review before promotion.')
      expect(Array.from(message.querySelectorAll('li')).map(item => item.textContent)).toEqual([`Import review: ${trailing}`])
    })

    it('lists the review codes a held import report names once, by the codes the draft does not carry, as one review note', async () => {
      // The draft's step carries missing_producer:cart; the saved report also names a code it no longer carries.
      const reviewedScript = { ...initialScript, actions: [{ ...initialScript.actions[0], metadata: { review_reasons: ['missing_producer:cart'] } }] } as ScriptDefinition
      const recheck = (codes: string) => apiMock.validateScript.mockResolvedValueOnce({
        script_id: 'script-1', valid: false, warnings: [],
        issues: [`import fidelity blocker: Imported script needs import review before promotion: ${codes}.`],
        preflight: { ...buildLocalReplayPreflight(reviewedScript), required_secrets: [], missing_secrets: [] },
      })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={reviewedScript} projectId="project-1" />)) })
      await flushReact()
      const count = (text?: string | null) => Number(/(\d+)/.exec(text || '')?.[1] || 0)
      const before = { chip: count(issueChip()), problems: count(authorProblems()) }
      const reviewNotes = async () => {
        await openAuthorProblems()
        const copies = Array.from(document.querySelectorAll('[role="dialog"] .issue-details-copy')).map(copy => copy.textContent || '')
        await act(async () => { findButtonByText(document.body, 'Close')!.click() })
        return copies.filter(copy => copy.includes('import review') || copy.includes('Import review'))
      }

      // Every code it names is one the draft carries: nothing new is listed.
      recheck('missing_producer:cart')
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect({ chip: count(issueChip()), problems: count(authorProblems()) }).toEqual(before)
      expect(await reviewNotes()).toEqual([])

      // One code it no longer carries is one review note that names only that
      // code and says "import review" once; every count adds that one note.
      recheck('conditional_producer:store, missing_producer:cart')
      await act(async () => { findButtonByText(container, 'Recheck')!.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.validateScript).toHaveBeenCalledTimes(2)
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
      expect({ chip: count(issueChip()), problems: count(authorProblems()) }).toEqual({ chip: before.chip + 1, problems: before.problems + 1 })
      expect(await reviewNotes()).toEqual([
        'Import review: Check producer order: storePromotion and load-test launch hold this imported script for review of conditional_producer:store. Debug runs are not refused for it.Import review',
      ])
    })

    it('shows a start as starting, not running, until the controller admits a session', async () => {
      let resolveStart!: (value: unknown) => void
      apiMock.startScriptDebugSession.mockReturnValueOnce(new Promise(resolve => { resolveStart = resolve }))
      await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />) })
      await flushReact()
      await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
      expect(container.querySelector('.replay-live-badge')?.textContent).toBe('Starting')
      expect(container.querySelector('.debugger-live-strip-text strong')?.textContent).toBe('Checking replay readiness…')
      expect(findWorkspaceTab(container, 'Debug')?.dataset.debugStatus).toBe('Starting')
      expect(findButtonByTitle(container, 'Pause')).toBeUndefined()
      expect(findButtonByTitle(container, 'Step over the current block (run the rest of it, pause after)')).toBeUndefined()
      expect(findButtonByTitle(container, 'Stop debugger')).toBeDefined()
      await act(async () => { resolveStart(debugSessionResponse({ group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', success: true, events: [] })) })
      await flushReact()
      expect(container.querySelector('.replay-live-badge')?.textContent).toBe('Running')
      expect(findButtonByTitle(container, 'Pause')).toBeDefined()
    })

    it('repairs the saved copy from the blocked step and adopts it, so Debug starts again', async () => {
      const pair = authoringFixture(gatedScript, 'script-1', 'project-1')
      const repairedStep = (index: number) => ({ ...tlsGate(index), metadata: { source_function: 'web_set_sockets_option', source_file: 'vuser_init.c', source_line: index + 3, migration_change: 'legacy TLS replaced by TLS 1.2-1.3' } })
      const repairedScript = { ...pair.projection.script, config: { ...pair.projection.script.config, http: { ...pair.projection.script.config.http, tls: { min_version: '1.2', max_version: '1.3' } } }, init: [repairedStep(0), warmUp, repairedStep(2)] } as ScriptDefinition
      const stored = savedAuthoringFixture(repairedScript, 'script-1', 'project-1', 'b')
      const outcome = { script_id: 'script-1', content_revision: pair.projection.content_revision, findings: [], readiness: { replay_ready: true, promotion_ready: false }, secret_binding_requirements: [], fidelity_report: {} }
      const evaluation = { ...outcome, script: repairedScript, before: pair.projection.script }
      apiMock.previewScriptRepair.mockResolvedValueOnce(evaluation)
      // The apply receipt, like the server's, has no before/after scripts:
      // the saved copy and its validation are all the editor adopts.
      apiMock.applyScriptRepair.mockResolvedValueOnce({ ...outcome, stored, validation: {
        script_id: 'script-1', valid: true, issues: [], warnings: [], validated_content_revision: stored.content_revision,
        preflight: { ...buildLocalReplayPreflight(stored.script!), required_secrets: [], missing_secrets: [] },
      } })
      // The page hands the editor the saved copy back, as it does on the Scripts page.
      const onSave = vi.fn((saved: StoredScript) => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={saved.authoring_projection!.script} initialAuthoring={{ projection: saved.authoring_projection!, etag: `"script-authoring-v1:${saved.content_revision}"` }} projectId="project-1" onSave={onSave} />)) })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" onSave={onSave} />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      const before = Number(/^\d+/.exec(issueChip() || '0')?.[0] || 0)
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      try {
        await act(async () => { topbarDebug().click() })
        await flushReact()
        await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) })
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      // The blocked step says why and offers the import's repair, focused.
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')
      expect(selectionPath()).toContain('init[0]')
      expect(panel()?.textContent).toContain('Choose supported TLS settings')
      expect(panel()?.textContent).toContain('Source vuser_init.c:3')
      expect(document.activeElement).toBe(panel()?.querySelector('select[aria-label="Repair operation"]'))
      await act(async () => { findButtonByText(panel()!, 'Preview repair')!.click() })
      await flushReact()
      expect(apiMock.previewScriptRepair).toHaveBeenCalledWith('script-1', { finding: 'legacy_tls_replacement', action_path: 'init[0]', operation: { type: 'select_tls', tls_min: '1.2', tls_max: '1.3' } }, pair, 'project-1')
      await act(async () => { findButtonByText(panel()!, 'Apply reviewed repair')!.click() })
      await flushReact()
      expect(apiMock.applyScriptRepair).toHaveBeenCalledTimes(1)
      expect(apiMock.applyScriptRepair.mock.calls[0][2]).toEqual(pair)
      // The repaired copy is the editor's saved state: nothing to save, no gate left.
      expect(container.querySelector('.script-status-chip')?.textContent).toContain('Saved')
      expect(container.querySelector('.script-status-chip')?.textContent).not.toContain('Unsaved')
      // The apply's validation of the repaired revision is the current check,
      // and the outcome stays said, through the page's echo of the save.
      await flushReact()
      expect(onSave).toHaveBeenCalledTimes(1)
      expect(Array.from(container.querySelectorAll('.script-status-chip')).some(chip => chip.textContent?.startsWith('Checked:'))).toBe(true)
      expect(container.querySelector('.editor-toast.success')?.textContent).toBe('Repair applied and saved to the script.')
      expect(panel()).toBeNull()
      // The panel that held focus is gone: the step's heading takes it, and
      // the editor's own live region says what happened.
      expect(document.activeElement).toBe(container.querySelector('[data-inspector-focus]'))
      expect(container.querySelector('[data-repair-announcement]')?.textContent).toBe('Repair applied and saved to the script.')
      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
      expect(issueChip()).toBe(`${before - 2} issue${before - 2 === 1 ? '' : 's'}`)
      expect(container.querySelector('.editor-toast.error')).toBeNull()
      // Other blockers may remain to repair, so a page hosting the editor keeps it open.
      expect(onSave).toHaveBeenCalledWith(stored, { keepAuthoringOpen: true })
      expect(apiMock.updateScript).not.toHaveBeenCalled()
      await openAuthorProblems(`${before - 2} issue${before - 2 === 1 ? '' : 's'}`)
      expect(document.querySelector('[role="dialog"]')?.textContent || '').not.toContain('Current operation')
      // The next start runs against the repaired revision.
      // Close the Problems dialog first: while it is open it holds focus, which
      // would close the Debug menu as soon as it opens.
      await act(async () => { findButtonByText(document.querySelector<HTMLElement>('[role="dialog"]')!, 'Close')!.click() })
      expect(document.querySelector('[role="dialog"]')).toBeNull()
      await act(async () => { topbarDebug().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenCalledTimes(1)
    })

    it('moves focus to the next blocker\'s repair after a repair, and announces it in the editor\'s own live region', async () => {
      // An encrypted proxy password no longer blocks by itself, so the second blocker is a missing value.
      const proxyStep = { name: 'Proxy login', type: 'GET', method: 'GET', target: '/proxy/{{var.sid}}', metadata: { execution_blocker: 'missing_producer:sid', source_file: 'Action.c', source_line: 4 } }
      const script = { ...initialScript, init: [tlsGate(0), warmUp], actions: [...initialScript.actions, proxyStep] } as ScriptDefinition
      const pair = authoringFixture(script, 'script-1', 'project-1')
      const repairedScript = { ...pair.projection.script, config: { ...pair.projection.script.config, http: { ...pair.projection.script.config.http, tls: { min_version: '1.2', max_version: '1.3' } } }, init: [{ ...tlsGate(0), metadata: { source_function: 'web_set_sockets_option', migration_change: 'legacy TLS replaced by TLS 1.2-1.3' } }, warmUp] } as ScriptDefinition
      const stored = savedAuthoringFixture(repairedScript, 'script-1', 'project-1', 'b')
      const outcome = { script_id: 'script-1', content_revision: pair.projection.content_revision, findings: [], readiness: { replay_ready: false, promotion_ready: false }, secret_binding_requirements: [], fidelity_report: {} }
      apiMock.previewScriptRepair.mockResolvedValueOnce({ ...outcome, script: repairedScript, before: pair.projection.script })
      apiMock.applyScriptRepair.mockResolvedValueOnce({ ...outcome, stored, validation: {
        script_id: 'script-1', valid: true, issues: [], warnings: [], validated_content_revision: stored.content_revision,
        preflight: { ...buildLocalReplayPreflight(stored.script!), required_secrets: [], missing_secrets: [] },
      } })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 2 blockers')
      const announcement = () => container.querySelector('[data-repair-announcement]')
      // The region is the editor's, there before any repair.
      expect(announcement()?.getAttribute('role')).toBe('status')
      expect(announcement()?.textContent).toBe('')
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')
      const frames = new Map<number, FrameRequestCallback>()
      let nextFrame = 0
      const requestFrame = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation(callback => { const id = ++nextFrame; frames.set(id, callback); return id })
      const cancelFrame = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(id => { frames.delete(id) })
      const runFrames = async () => { await act(async () => { const callbacks = [...frames.values()]; frames.clear(); callbacks.forEach(callback => callback(1)) }) }
      try {
        await act(async () => { modeChip('Author').click() })
        await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="web_set_sockets_option_0"]')!.click() })
        await flushReact()
        expect(selectionPath()).toContain('init[0]')
        await act(async () => { findButtonByText(panel()!, 'Preview repair')!.click() })
        await flushReact()
        await act(async () => { findButtonByText(panel()!, 'Apply reviewed repair')!.click() })
        await flushReact()
        await runFrames()
      } finally { requestFrame.mockRestore(); cancelFrame.mockRestore() }
      expect(apiMock.applyScriptRepair).toHaveBeenCalledTimes(1)
      // Not left on the page: on the repair of the blocker still in the way.
      expect(selectionPath()).toContain(`actions[${script.actions.length - 1}]`)
      expect(panel()?.textContent).toContain('Bind existing value')
      expect(document.activeElement).toBe(panel()?.querySelector('select[aria-label="Repair operation"]'))
      expect(document.activeElement).not.toBe(document.body)
      expect(announcement()?.textContent).toBe('Repair applied and saved to the script.')
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
    })

    it('checks a repaired copy again with the session variables instead of adopting the apply\'s check without them', async () => {
      const pair = authoringFixture(gatedScript, 'script-1', 'project-1')
      const repairedStep = (index: number) => ({ ...tlsGate(index), metadata: { source_function: 'web_set_sockets_option', migration_change: 'legacy TLS replaced by TLS 1.2-1.3' } })
      const repairedScript = { ...pair.projection.script, init: [repairedStep(0), warmUp, repairedStep(2)] } as ScriptDefinition
      const stored = savedAuthoringFixture(repairedScript, 'script-1', 'project-1', 'b')
      const outcome = { script_id: 'script-1', content_revision: pair.projection.content_revision, findings: [], readiness: { replay_ready: true, promotion_ready: false }, secret_binding_requirements: [], fidelity_report: {} }
      const evaluation = { ...outcome, script: repairedScript, before: pair.projection.script }
      apiMock.previewScriptRepair.mockResolvedValueOnce(evaluation)
      // The apply receipt, like the server's, has no before/after scripts:
      // the saved copy and its validation are all the editor adopts.
      apiMock.applyScriptRepair.mockResolvedValueOnce({ ...outcome, stored, validation: {
        script_id: 'script-1', valid: true, issues: [], warnings: [], validated_content_revision: stored.content_revision,
        preflight: { ...buildLocalReplayPreflight(stored.script!), required_secrets: [], missing_secrets: [] },
      } })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" />)) })
      await flushReact()
      await setSessionVariables('{"token": "abc"}')
      await act(async () => { modeChip('Author').click() })
      await act(async () => { container.querySelector<HTMLElement>('[role="treeitem"][data-tooltip="web_set_sockets_option_0"]')!.click() })
      await flushReact()
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')!
      await act(async () => { findButtonByText(panel(), 'Preview repair')!.click() })
      await flushReact()
      await act(async () => { findButtonByText(panel(), 'Apply reviewed repair')!.click() })
      await flushReact()
      await flushReact()
      expect(apiMock.applyScriptRepair).toHaveBeenCalledTimes(1)
      // The repaired copy is checked as a start would judge it, with token.
      expect(apiMock.validateScript).not.toHaveBeenCalled()
      expect(apiMock.validateDraftScript).toHaveBeenCalledWith(expect.objectContaining({ init: [expect.objectContaining({ name: 'web_set_sockets_option_0' }), expect.anything(), expect.anything()] }), 'project-1', undefined, { token: 'abc' }, { fingerprint: expect.any(String) })
      // That check keeps the notice: once the step has no blocker the panel
      // is gone, and the notice is the only confirmation of the save.
      expect(container.querySelector('.editor-toast.success')?.textContent).toBe('Repair applied and saved to the script.')
    })

    it('repairs only a clean editor, and saves first when asked', async () => {
      const pair = authoringFixture(gatedScript, 'script-1', 'project-1')
      apiMock.previewScriptRepair.mockResolvedValueOnce({ script_id: 'script-1', content_revision: pair.projection.content_revision, script: pair.projection.script, before: pair.projection.script, findings: [], readiness: { replay_ready: true, promotion_ready: false }, secret_binding_requirements: [], fidelity_report: {} })
      const onSave = vi.fn()
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={pair.projection.script} initialAuthoring={pair} projectId="project-1" onSave={onSave} />)) })
      await flushReact()
      await act(async () => { topbarDebug().click() })
      await flushReact()
      const panel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')!
      await act(async () => { findButtonByText(panel(), 'Preview repair')!.click() })
      await flushReact()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Checkout Flow edited') })
      await flushReact()
      expect(panel().querySelector('[role="note"]')?.textContent).toContain('Save or discard your changes first.')
      // The saved copy is read at this editor's step path, which an edit may
      // have moved: neither a new preview nor the pending apply runs.
      expect(findButtonByText(panel(), 'Preview repair')!.disabled).toBe(true)
      expect(findButtonByText(panel(), 'Apply reviewed repair')!.disabled).toBe(true)
      await act(async () => { findButtonByText(panel(), 'Save changes')!.click() })
      await flushReact()
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)
      expect(apiMock.applyScriptRepair).not.toHaveBeenCalled()
      // The save is a step on the way to the repair, so a page hosting the
      // editor (the scenario's Review script) keeps it open.
      expect(onSave).toHaveBeenCalledTimes(1)
      expect(onSave.mock.calls[0][1]).toEqual(expect.objectContaining({ keepAuthoringOpen: true }))
    })

    it('counts run failures apart from the script\'s problems on the Problems tab', async () => {
      apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', success: false,
        events: [{ phase: 'action', action_index: 0, action_name: 'Login', action_type: 'POST', target: '/login', success: false, error_message: 'HTTP 500', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', duration_ms: 5 }],
      }))
      const script: ScriptDefinition = { ...initialScript, actions: [...initialScript.actions, { ...initialScript.actions[0], name: 'Store cart', target: '/store/{{var.c_storeid}}/cart' }] }
      await act(async () => { root.render(<ScriptEditor scriptId="script-1" initialScript={script} projectId="project-1" />) })
      await flushReact()
      await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
      await flushReact()
      const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
      expect(tab.textContent).toBe('Problems 1 · 1 failed')
      expect(tab.getAttribute('aria-label')).toBe('Problems: 1 script issue, 1 failed execution')
    })

    it('renders readiness blockers in Debugger Problems, jumps to Author, and clears unexported HAR body via Delete step', async () => {
      const blockedHarDraft: ScriptDefinition = {
        ...initialScript,
        actions: [
          { name: 'Lightning Home', type: 'GET', method: 'GET', target: '/lightning/page/home' },
          {
            name: 'Unexported Beacon',
            type: 'POST',
            method: 'POST',
            target: '/aura?r=94',
            metadata: { execution_blockers: ['har_request_body_not_exported'], review_required: true },
          },
        ],
      }
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={blockedHarDraft} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')

      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      const problemsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
      expect(problemsTab.textContent).toBe('Problems 1')
      await act(async () => { problemsTab.click() })
      await flushReact()

      const blockerGroup = container.querySelector<HTMLElement>('.debugger-problem-group')!
      expect(blockerGroup.querySelector('h4')?.textContent).toBe('Blocking replay (1)')
      expect(blockerGroup.textContent).toContain('Supply or remove unexported HAR request body')
      // The blocker is listed once, in its group.
      expect(Array.from(container.querySelectorAll('.debugger-problem-list .debugger-problem-row')).filter(row => row.textContent?.includes('Supply or remove unexported HAR request body'))).toHaveLength(1)
      await act(async () => { findButtonByText(blockerGroup, 'Select in Author')!.click() })
      await flushReact()

      const repairPanel = container.querySelector<HTMLElement>('[data-blocker-repair]')
      expect(repairPanel).toBeTruthy()
      const deleteStepBtn = findButtonByText(repairPanel!, 'Delete step')
      expect(deleteStepBtn).toBeTruthy()
      await act(async () => { deleteStepBtn!.click() })
      await flushReact()

      expect(topbarDebug().textContent).toBe('Debug')
      expect(topbarDebug().disabled).toBe(false)
    })

    it('keeps an unapplied Source JSON draft when an unexported HAR body blocker is cleared or its step deleted', async () => {
      const blockedHarDraft: ScriptDefinition = {
        ...initialScript,
        actions: [
          { name: 'Lightning Home', type: 'GET', method: 'GET', target: '/lightning/page/home' },
          { name: 'Unexported Beacon', type: 'POST', method: 'POST', target: '/aura?r=94', body: 'message=%7B%7D', metadata: { execution_blockers: ['har_request_body_not_exported'], review_required: true } },
        ],
      }
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={blockedHarDraft} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      const problemsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
      await act(async () => { problemsTab.click() })
      await flushReact()
      await act(async () => { findButtonByText(container.querySelector<HTMLElement>('.debugger-problem-group')!, 'Select in Author')!.click() })
      await flushReact()
      const repairPanel = () => container.querySelector<HTMLElement>('[data-blocker-repair]')!
      expect(findButtonByText(repairPanel(), 'Mark body supplied & clear blocker')!.disabled).toBe(false)

      // An unapplied edit in the Source JSON pane.
      await act(async () => { findCenterTab(container, 'DSL')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await act(async () => { findButtonByText(container, 'Full Script JSON')?.click() })
      await act(async () => { findButtonByText(container, 'Edit JSON')!.dispatchEvent(new MouseEvent('click', { bubbles: true })); await Promise.resolve() })
      const codeArea = () => container.querySelector('.script-code-pane textarea') as HTMLTextAreaElement
      const draftJson = JSON.stringify({ script: { ...blockedHarDraft, name: 'Pasted JSON Draft' } }, null, 2)
      await act(async () => { changeTextareaValue(codeArea(), draftJson); await Promise.resolve() })
      await flushReact()
      expect(container.querySelector('.script-code-status.dirty')?.textContent).toContain('Unsaved JSON edits')

      // The panel's direct draft actions wait for Apply or Reset.
      const clear = findButtonByText(repairPanel(), 'Mark body supplied & clear blocker')!
      expect(clear.disabled).toBe(true)
      expect(clear.title).toBe('Apply or reset your Source changes first')
      expect(findButtonByText(repairPanel(), 'Delete step')!.disabled).toBe(true)
      // Debug's Delete blocked action refuses too, keeping the draft and the step.
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      const problems = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
      await act(async () => { problems.click() })
      await flushReact()
      await act(async () => { findButtonByText(container.querySelector<HTMLElement>('.debugger-problem-group')!, 'Delete blocked action')!.click() })
      await flushReact()
      expect(document.body.textContent).toContain('Apply or reset your Source changes first, then delete the blocked step.')
      expect(debugOutlineRow(container, 'Unexported Beacon')).toBeDefined()
      await act(async () => { modeChip('Author').click() })
      await flushReact()
      expect(codeArea().value).toBe(draftJson)
      expect(container.querySelector('.script-code-status.dirty')?.textContent).toContain('Unsaved JSON edits')
    })

    it('deletes a blocked step from Debug Problems, keeping its sequence and breakpoints valid', async () => {
      const blockedSequenceDraft: ScriptDefinition = {
        ...initialScript,
        actions: [
          { name: 'Lightning Home', type: 'GET', method: 'GET', target: '/lightning/page/home' },
          {
            name: 'Concurrent requests',
            type: 'http_sequence',
            params: { requests: [
              { name: 'Beacon', type: 'POST', method: 'POST', target: '/aura?r=1', metadata: { execution_blockers: ['har_request_body_not_exported'], review_required: true } },
              { name: 'Load record', type: 'POST', method: 'POST', target: '/aura?r=2', body: 'message=%7B%7D' },
            ] },
          } as unknown as ScriptDefinition['actions'][number],
        ],
      }
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={blockedSequenceDraft} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      const problemsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
      await act(async () => { problemsTab.click() })
      await flushReact()
      const blockerGroup = container.querySelector<HTMLElement>('.debugger-problem-group')!
      expect(blockerGroup.querySelector('h4')?.textContent).toBe('Blocking replay (1)')
      // Each row's delete names the step it removes, for keyboard and screen-reader users.
      const blockerTitle = blockerGroup.querySelector('.replay-blocker strong')!.textContent!
      expect(blockerTitle).not.toBe('')
      expect(findButtonByText(blockerGroup, 'Delete blocked action')!.getAttribute('aria-label')).toBe(`Delete blocked action: ${blockerTitle}`)
      await act(async () => { findButtonByText(blockerGroup, 'Delete blocked action')!.click() })
      await flushReact()

      expect(topbarDebug().textContent).toBe('Debug')
      expect(container.querySelector('.debugger-problem-group')).toBeNull()
      // Only the blocked request went; the sequence keeps its other request.
      expect(debugOutlineRow(container, 'Concurrent requests')).toBeDefined()
      expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Removed the blocked step')
    })

    it('offers no Delete blocked action for a value gate or a code a save clears, only for a step\'s own blocker', async () => {
      const openProblems = async () => {
        await act(async () => { modeChip('Debug').click() })
        await flushReact()
        const problemsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(button => button.textContent?.startsWith('Problems'))!
        await act(async () => { problemsTab.click() })
        await flushReact()
      }
      const consumer = { name: 'Confirm', type: 'POST', method: 'POST', target: '/confirm/{{var.sid}}', metadata: { execution_blockers: ['missing_producer:sid'] } }
      // Nothing sets sid: the gate is the value's problem, located at its first use.
      const unproduced: ScriptDefinition = { ...initialScript, actions: [{ name: 'Home', type: 'GET', method: 'GET', target: '/home' }, consumer] }
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={unproduced} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await openProblems()
      expect(container.querySelector('.debugger-problem-group')).toBeNull()
      expect(findButtonByText(container, 'Delete blocked action')).toBeUndefined()
      expect(container.querySelector('.debugger-problem-list')?.textContent).toContain('sid')

      // The draft now sets sid: only a save clears the step's stale review code.
      await act(async () => { root.unmount() })
      root = createRoot(container)
      const produced: ScriptDefinition = { ...unproduced, actions: [{ ...unproduced.actions[0], extractors: [{ name: 'sid', type: 'regex', source: 'body', expression: 'sid=(\\w+)' }] }, consumer] }
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={produced} projectId="project-1" />)) })
      await flushReact()
      expect(topbarDebug().textContent).toBe('Resolve 1 blocker')
      await openProblems()
      expect(container.querySelector('.debugger-problem-group')).toBeNull()
      expect(findButtonByText(container, 'Delete blocked action')).toBeUndefined()
      expect(container.querySelector('.debugger-problem-list')?.textContent).toContain('sid')
      expect(debugOutlineRow(container, 'Confirm')).toBeDefined()
    })

    it('disables Debug and surfaces an inline alert when Session variables JSON is malformed', async () => {
      await act(async () => { root.render(withTopbar(<ScriptEditor initialScript={initialScript} projectId="project-1" />)) })
      await flushReact()
      await setSessionVariables('{malformed')
      expect(container.querySelector('#debug-variables-error')?.textContent).toBeTruthy()
      expect(topbarDebug().disabled).toBe(true)
    })

    it('supports keyboard resizing on author rail separators and F9 breakpoint toggling', async () => {
      await act(async () => { root.render(<KeyboardShortcutProvider>{withTopbar(<ScriptEditor initialScript={initialScript} projectId="project-1" />)}</KeyboardShortcutProvider>) })
      await flushReact()

      const outlineSeparator = container.querySelector<HTMLElement>('.author-rail-resize[aria-controls="script-outline-panel"]')
      expect(outlineSeparator).toBeTruthy()
      expect(outlineSeparator?.getAttribute('tabindex')).toBe('0')
      const beforeWidth = Number(outlineSeparator?.getAttribute('aria-valuenow'))
      await act(async () => {
        outlineSeparator!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }))
      })
      const afterWidth = Number(outlineSeparator?.getAttribute('aria-valuenow'))
      expect(afterWidth).toBeGreaterThan(beforeWidth)

      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      expect(debugOutlineGutter(container, initialScript.actions[0].name)?.className).toContain('none')
      await act(async () => {
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', bubbles: true, cancelable: true }))
      })
      await flushReact()
      expect(debugOutlineGutter(container, initialScript.actions[0].name)?.className).toContain('active')
    })

    it('toggles the breakpoint of the selected init step with F9 and Cmd/Ctrl+B, not the first step', async () => {
      const lifecycleScript: ScriptDefinition = {
        ...initialScript,
        init: [
          { name: 'Warmup_A', type: 'GET', method: 'GET', target: '/a' },
          { name: 'Warmup_B', type: 'GET', method: 'GET', target: '/b' },
        ],
      } as ScriptDefinition
      await act(async () => { root.render(<KeyboardShortcutProvider>{withTopbar(<ScriptEditor initialScript={lifecycleScript} projectId="project-1" />)}</KeyboardShortcutProvider>) })
      await flushReact()
      const warmupB = Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action')).find(row => row.textContent?.includes('Warmup_B'))!
      await act(async () => { warmupB.click() })
      await flushReact()
      await act(async () => { window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', bubbles: true, cancelable: true })) })
      await flushReact()
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      expect(debugOutlineGutter(container, 'Warmup_B')?.className).toContain('active')
      expect(debugOutlineGutter(container, 'Warmup_A')?.className).toContain('none')

      // In Debug, Cmd/Ctrl+B on a focused outline row toggles that row alone.
      const mainStep = debugOutlineRow(container, initialScript.actions[0].name)!
      await act(async () => { mainStep.focus(); mainStep.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', metaKey: true, bubbles: true, cancelable: true })) })
      await flushReact()
      expect(debugOutlineGutter(container, initialScript.actions[0].name)?.className).toContain('active')
      expect(debugOutlineGutter(container, 'Warmup_A')?.className).toContain('none')
      expect(debugOutlineGutter(container, 'Warmup_B')?.className).toContain('active')
    })

    it('toggles the breakpoint of the Author outline row with keyboard focus, not the selected step', async () => {
      const lifecycleScript: ScriptDefinition = {
        ...initialScript,
        init: [
          { name: 'Warmup_A', type: 'GET', method: 'GET', target: '/a' },
          { name: 'Warmup_B', type: 'GET', method: 'GET', target: '/b' },
        ],
      } as ScriptDefinition
      await act(async () => { root.render(<KeyboardShortcutProvider>{withTopbar(<ScriptEditor initialScript={lifecycleScript} projectId="project-1" />)}</KeyboardShortcutProvider>) })
      await flushReact()
      const warmupB = Array.from(container.querySelectorAll<HTMLElement>('.action-item.lifecycle-action')).find(row => row.textContent?.includes('Warmup_B'))!
      await act(async () => { warmupB.click() })
      await flushReact()
      // Arrow keys move focus without selecting: F9 and Cmd/Ctrl+B act on the focused row.
      const authorRow = (name: string) => Array.from(container.querySelectorAll<HTMLElement>('nav.script-outline-tree [role="treeitem"]')).find(row => row.getAttribute('data-tooltip') === name)!
      await act(async () => { const row = authorRow('Warmup_A'); row.focus(); row.dispatchEvent(new KeyboardEvent('keydown', { key: 'F9', bubbles: true, cancelable: true })) })
      await flushReact()
      await act(async () => { const row = authorRow(initialScript.actions[0].name); row.focus(); row.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', ctrlKey: true, bubbles: true, cancelable: true })) })
      await flushReact()
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      expect(debugOutlineGutter(container, 'Warmup_A')?.className).toContain('active')
      expect(debugOutlineGutter(container, initialScript.actions[0].name)?.className).toContain('active')
      expect(debugOutlineGutter(container, 'Warmup_B')?.className).toContain('none')
    })

    it('supports the Debug run modes dropdown and Debug options popup next to the Debug button', async () => {
      apiMock.startScriptDebugSession.mockImplementation(async (_id: string, payload: { replay_session_id?: string }) => {
        const sid = payload.replay_session_id || 'debug-session-1'
        return {
          ...debugSessionResponse({
            replay_session_id: sid, group: 'Checkout Flow-debug', protocol: 'http', started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', success: true, events: [],
          }, unavailableRuntimeMetadata(sid, 'completed', '2')),
          replay_session_id: sid,
          debug_session_id: sid,
        }
      })
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)) })
      await flushReact()
      await act(async () => { modeChip('Debug').click() })
      await flushReact()

      // Debug options and Checks & readiness buttons lead .debug-session-bar next to the Debug dropdown
      const sessionBarChildren = Array.from(container.querySelector('.debug-session-bar')?.children || [])
      expect(sessionBarChildren[0]?.classList.contains('debug-session-controls')).toBe(true)
      const debugOptionsBtn = sessionBarChildren[1] as HTMLButtonElement
      const readinessBtn = sessionBarChildren[2] as HTMLButtonElement
      expect(debugOptionsBtn?.textContent).toContain('Debug options')
      expect(debugOptionsBtn?.getAttribute('aria-expanded')).toBe('false')
      expect(readinessBtn?.textContent).toBe('Checks & readiness')
      expect(readinessBtn?.getAttribute('aria-expanded')).toBe('false')
      expect(container.querySelector('#debug-checks-readiness')?.hasAttribute('hidden')).toBe(true)
      await act(async () => { readinessBtn.click() })
      expect(readinessBtn.getAttribute('aria-expanded')).toBe('true')
      expect(container.querySelector('#debug-checks-readiness')?.hasAttribute('hidden')).toBe(false)
      await act(async () => { debugOptionsBtn.click() })
      expect(debugOptionsBtn.getAttribute('aria-expanded')).toBe('true')
      expect(readinessBtn.getAttribute('aria-expanded')).toBe('false')
      expect(container.querySelector('#debug-session-options.debugger-settings-popover')).not.toBeNull()
      expect(findInputByLabelText(container, 'Break on failure')).not.toBeNull()
      // Start paused is on: the run modes that run through still must not pause.
      const startPausedBox = findInputByLabelText(container, 'Step through (start paused)')!
      await act(async () => { startPausedBox.click() })
      expect(startPausedBox.checked).toBe(true)
      await act(async () => { window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
      expect(debugOptionsBtn.getAttribute('aria-expanded')).toBe('false')

      const debugBtn = () => container.querySelector<HTMLButtonElement>('.debug-session-controls .topbar-debug-action-run')!
      await act(async () => { debugBtn().click() })
      const menu = () => container.querySelector<HTMLElement>('#debug-run-menu')
      expect(menu()).not.toBeNull()
      const runToBreakpointBtn = () => Array.from(menu()?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]') || [])
        .find(item => item.textContent?.trim() === 'Run to breakpoint')!
      // Grayed out when no enabled breakpoint is set
      expect(runToBreakpointBtn().disabled).toBe(true)

      // Enable a breakpoint and verify Run to breakpoint
      await act(async () => { debugOutlineGutter(container, initialScript.actions[0].name)!.click() })
      await flushReact()
      expect(runToBreakpointBtn().disabled).toBe(false)

      // Run X iterations (ignores breakpoints and Start paused, so completes without pausing).
      // The count field sits inside the #debug-run-menu landmark at the bottom.
      expect(menu()!.querySelector('input')).not.toBeNull()
      const iterInput = container.querySelector<HTMLInputElement>('.debug-run-dropdown-menu input[aria-label="Iterations to run"]')!
      expect(iterInput.value).toBe('2')
      // The field can be cleared while it is edited: it does not snap back to the last count.
      await act(async () => { changeInputValue(iterInput, '') })
      expect(iterInput.value).toBe('')
      expect(iterInput.getAttribute('aria-invalid')).toBe('true')
      await act(async () => { changeInputValue(iterInput, '3') })
      expect(iterInput.getAttribute('aria-invalid')).toBeNull()
      const runXBtn = menu()!.querySelector<HTMLButtonElement>('.debug-run-dropdown-iterations-btn')!
      expect(runXBtn.textContent).toContain('Run 3 iterations')
      await act(async () => { runXBtn.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenLastCalledWith('script-1', expect.objectContaining({
        iterations: 3,
        start_paused: false,
        breakpoints: [],
      }))
      // The run records the count it asked for, shown in the effective configuration.
      await returnToDebugger(container)
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-center-tablist button[role="tab"]')).find(button => button.textContent?.trim() === 'Run configuration')?.click()
      })
      const effective = (term: string) => Array.from(container.querySelectorAll('.debugger-center .debug-effective-settings th[scope="row"]')).find(th => th.textContent === term)?.nextElementSibling?.textContent
      expect(effective('Iterations')).toBe('3')
      expect(effective('Network trace')).toBe('On')
      // The script leaves redact_run_evidence unset: script values stay visible, secret-store values never are.
      expect(effective('Redact script credentials in run evidence')).toBe('Off (script values visible; project secret-store values always hidden)')

      // Run to breakpoint (passes breakpoints and pauses)
      await act(async () => { debugBtn().click() })
      await act(async () => { runToBreakpointBtn().click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenLastCalledWith('script-1', expect.objectContaining({
        start_paused: false,
        breakpoints: [expect.objectContaining({ phase: 'action', action_index: 0 })],
      }))

      // Run a single iteration ignores Start paused too
      await act(async () => { debugBtn().click() })
      const singleBtn = Array.from(menu()?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]') || [])
        .find(item => item.textContent?.trim() === 'Run a single iteration')!
      await act(async () => { singleBtn.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenLastCalledWith('script-1', expect.objectContaining({
        start_paused: false,
        breakpoints: [],
      }))

      // Run in step mode (starts paused)
      await act(async () => { debugBtn().click() })
      const menuLabels = Array.from(menu()?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]') || []).map(item => item.textContent?.trim())
      expect(menuLabels).toEqual(['Run a single iteration', 'Run 3 iterations', 'Run to breakpoint', 'Run to selected action', 'Run in step mode'])
      const stepModeBtn = Array.from(menu()?.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]') || [])
        .find(item => item.textContent?.trim() === 'Run in step mode')!
      await act(async () => { stepModeBtn.click(); await Promise.resolve() })
      await flushReact()
      expect(apiMock.startScriptDebugSession).toHaveBeenLastCalledWith('script-1', expect.objectContaining({
        start_paused: true,
      }))
    })

    it('places Close editor and History in the topbar in both Author mode and Debug mode', async () => {
      const onClose = vi.fn()
      await act(async () => { root.render(withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" onClose={onClose} />)) })
      await flushReact()
      const stateButtons = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.script-evidence-states > button'))
        .map(btn => btn.textContent?.trim() || btn.getAttribute('aria-label'))
      const topbarButtonLabels = () => Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="topbar-contribution"] > button'))
        .map(btn => btn.textContent?.trim())
      expect(topbarButtonLabels()).toEqual(expect.arrayContaining(['History', 'Close editor', 'Save']))
      expect(stateButtons()).toEqual([])
      expect(container.querySelector('button[aria-label="More actions for script editor"]')).toBeNull()
      await act(async () => { changeInputValue(container.querySelector<HTMLInputElement>('[data-testid="topbar-contribution"] input[aria-label="Script name"]')!, 'Edited Name') })
      await flushReact()
      expect(stateButtons()).toEqual(['Review changes'])
      expect(topbarButtonLabels()).toEqual(expect.arrayContaining(['History', 'Close editor', 'Save']))
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      expect(container.querySelector('.script-evidence-states')).toBeNull()
      expect(container.querySelectorAll('.debug-session-bar > button[aria-label="Close script editor"]')).toHaveLength(0)
      expect(container.querySelector('.debug-session-bar > button.script-editor-more')).toBeNull()
      expect(topbarButtonLabels()).toEqual(expect.arrayContaining(['History', 'Close editor', 'Save']))
    })

    it('operates the Debug run modes menu from the keyboard and keeps Escape inside it', async () => {
      await act(async () => { root.render(<KeyboardShortcutProvider>{withTopbar(<ScriptEditor scriptId="script-1" initialScript={initialScript} projectId="project-1" />)}</KeyboardShortcutProvider>) })
      await flushReact()
      await act(async () => { modeChip('Debug').click() })
      await flushReact()
      const trigger = () => container.querySelector<HTMLButtonElement>('.debug-session-controls .topbar-debug-action-run')
      const menu = () => container.querySelector<HTMLElement>('#debug-run-menu')
      const focusedLabel = () => (document.activeElement as HTMLElement | null)?.textContent?.trim()
      const press = async (key: string, target: EventTarget = document.activeElement || document.body) => {
        await act(async () => { target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })) })
        await flushReact()
      }
      expect(trigger()?.getAttribute('aria-haspopup')).toBe('menu')

      // Opening focuses the first command; arrows, Home and End move between the
      // enabled commands (Run to breakpoint is disabled with no breakpoint set).
      await act(async () => { trigger()!.click() })
      await flushReact()
      expect(trigger()!.getAttribute('aria-expanded')).toBe('true')
      expect(focusedLabel()).toBe('Run a single iteration')
      await press('ArrowDown')
      expect(focusedLabel()).toBe('Run 2 iterations')
      await press('ArrowDown')
      expect(focusedLabel()).toBe('Run to selected action')
      await press('ArrowDown')
      expect(focusedLabel()).toBe('Run in step mode')
      await press('ArrowDown')
      expect(focusedLabel()).toBe('Run a single iteration')
      await press('ArrowUp')
      expect(focusedLabel()).toBe('Run in step mode')
      await press('Home')
      expect(focusedLabel()).toBe('Run a single iteration')
      await press('End')
      expect(focusedLabel()).toBe('Run in step mode')

      // Escape from a command closes the menu, returns focus to the trigger and
      // does not reach the Escape shortcut, which would leave the Debug workspace.
      await press('Escape')
      expect(menu()).toBeNull()
      expect(trigger()).not.toBeNull()
      expect(document.activeElement).toBe(trigger())

      // The same from the iteration count field.
      await act(async () => { trigger()!.click() })
      await flushReact()
      const field = container.querySelector<HTMLInputElement>('.debug-run-dropdown-menu input[aria-label="Iterations to run"]')!
      await act(async () => { field.focus() })
      await press('Escape', field)
      expect(menu()).toBeNull()
      expect(trigger()).not.toBeNull()
      expect(document.activeElement).toBe(trigger())

      // And with focus outside the menu (an Escape the window receives).
      await act(async () => { trigger()!.click() })
      await flushReact()
      await act(async () => { (document.activeElement as HTMLElement | null)?.blur() })
      await press('Escape', document.body)
      expect(menu()).toBeNull()
      expect(trigger()).not.toBeNull()

      // ArrowDown on the closed trigger opens the menu; focus leaving it (Tab past
      // the count field) closes it.
      await act(async () => { trigger()!.focus() })
      await press('ArrowDown', trigger()!)
      expect(menu()).not.toBeNull()
      expect(focusedLabel()).toBe('Run a single iteration')
      const outside = container.querySelector<HTMLButtonElement>('.debug-session-bar > button')!
      expect(outside.textContent).toContain('Debug options')
      await act(async () => { outside.focus() })
      await flushReact()
      expect(menu()).toBeNull()

      // ArrowUp on the closed trigger opens it on the last enabled command
      // (WAI-ARIA menu button pattern).
      await act(async () => { trigger()!.focus() })
      await press('ArrowUp', trigger()!)
      expect(menu()).not.toBeNull()
      expect(focusedLabel()).toBe('Run in step mode')
      await press('Escape')
      expect(menu()).toBeNull()

      // A cleared count falls back to the last good one when the field is left.
      // A click opens on the first command again.
      await act(async () => { trigger()!.click() })
      await flushReact()
      expect(focusedLabel()).toBe('Run a single iteration')
      const countField = container.querySelector<HTMLInputElement>('.debug-run-dropdown-menu input[aria-label="Iterations to run"]')!
      expect(menu()?.contains(countField)).toBe(true)
      await act(async () => { countField.focus(); changeInputValue(countField, '250') })
      expect(countField.getAttribute('aria-invalid')).toBe('true')
      // Arrow keys and Home/End inside the iterations input do not steal focus to menu items.
      await press('ArrowLeft', countField)
      await press('ArrowRight', countField)
      await press('Home', countField)
      await press('End', countField)
      expect(document.activeElement).toBe(countField)
      await act(async () => { countField.blur() })
      await flushReact()
      expect(countField.value).toBe('100')
      expect(apiMock.startScriptDebugSession).not.toHaveBeenCalled()
    })

    it('saves proxy_mode system -> none alongside synthesized source_mapping_review across consecutive and in-flight saves', async () => {
      const importedScript: ScriptDefinition = {
        ...initialScript,
        config: {
          ...initialScript.config,
          http: {
            ...initialScript.config.http,
            proxy_mode: 'system',
          },
        },
        actions: [
          {
            name: 'Login',
            type: 'POST',
            method: 'POST',
            target: '/login',
            headers: { Authorization: 'Bearer literal-imported-token' },
            body: 'username=alice&password=literal-imported-password',
          },
        ],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            preserved: {
              source_review: {
                source_files: [{ path: 'Action.c', content: 'web_submit_data("Login", "Action=https://api.example.test/login", LAST);' }],
                mappings: [
                  {
                    id: 'map-1',
                    source_file: 'Action.c',
                    start_line: 1,
                    end_line: 1,
                    target_path: 'actions[0]',
                    target_kind: 'action',
                    confidence: 1,
                    disposition: 'executed',
                  },
                ],
              },
            },
          },
        },
      }
      const pair = authoringFixture(importedScript, 'script-1', 'project-1')
      let saveAttempt = 0
      let resolvePendingSave: ((value: ReturnType<typeof savedAuthoringFixture>) => void) | null = null
      apiMock.updateScript.mockImplementation((id: string, draft: ScriptDefinition) => {
        saveAttempt += 1
        const saved = savedAuthoringFixture(draft, id, 'project-1', saveAttempt === 1 ? 'b' : 'c')
        if (saveAttempt === 1) {
          return new Promise(resolve => {
            resolvePendingSave = resolve
          })
        }
        return Promise.resolve(saved)
      })

      let latestRetainedDraft: ScriptDefinition | undefined
      function Host() {
        const [authoring, setAuthoring] = useState(pair)
        const [retainedDraft, setRetainedDraft] = useState<ScriptDefinition | undefined>(undefined)
        return (
          <ScriptEditor
            scriptId="script-1"
            initialScript={authoring.projection.script}
            initialAuthoring={authoring}
            initialRetainedDraft={retainedDraft}
            projectId="project-1"
            onSave={(saved, options) => {
              latestRetainedDraft = options?.retainedDraft
              setRetainedDraft(options?.retainedDraft)
              if (saved.authoring_projection) {
                setAuthoring({
                  projection: saved.authoring_projection,
                  etag: `"script-authoring-v1:${saved.content_revision}"`,
                })
              }
            }}
          />
        )
      }

      await act(async () => {
        root.render(<Host />)
      })
      await flushReact()

      await act(async () => {
        findCenterTab(container, 'Settings')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushReact()

      const compatibilityToggle = runtimeGroupPill(container, 'Web HTTP/HTML compatibility')
      if (compatibilityToggle) {
        await act(async () => {
          compatibilityToggle.dispatchEvent(new MouseEvent('click', { bubbles: true }))
        })
      }
      await act(async () => {
        Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open proxy settings'))?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      const proxyModeSelect = () => Array.from(container.querySelectorAll('select')).find(select =>
        Array.from(select.options).some(option => option.value === 'system' && option.textContent?.includes('environment proxy')),
      ) as HTMLSelectElement
      expect(proxyModeSelect()).toBeTruthy()
      expect(proxyModeSelect().value).toBe('system')

      await act(async () => {
        proxyModeSelect().value = 'none'
        proxyModeSelect().dispatchEvent(new Event('change', { bubbles: true }))
      })
      await flushReact()

      const saveButton = () => container.querySelector<HTMLButtonElement>('button[aria-label="Save script"]')!
      expect(saveButton().disabled).toBe(false)

      // Start Save #1 (synthesizes source_mapping_review via preserveMappingBindings),
      // then mutate proxy_mode again while Save #1 is in flight (adoptedSavedDocument === false).
      await act(async () => {
        saveButton().click()
      })
      await flushReact()
      expect(apiMock.updateScript).toHaveBeenCalledTimes(1)

      const firstSavedDraft = apiMock.updateScript.mock.calls[0][1] as ScriptDefinition
      expect(firstSavedDraft.config.http?.proxy_mode).toBe('none')
      expect(firstSavedDraft.actions[0].headers).toEqual({ Authorization: 'Bearer literal-imported-token' })
      expect(firstSavedDraft.actions[0].body).toBe('username=alice&password=literal-imported-password')
      expect((firstSavedDraft.metadata as any)?.import?.preserved?.source_mapping_review).toEqual(
        expect.objectContaining({
          bindings: expect.objectContaining({ 'map-1': expect.objectContaining({ path: 'actions[0]' }) }),
        }),
      )

      const nameInput = () => container.querySelector<HTMLInputElement>('.side-panel-script-name input')!
      await act(async () => {
        changeInputValue(nameInput(), 'Edited while saving')
      })
      await flushReact()

      await act(async () => {
        resolvePendingSave?.(savedAuthoringFixture(firstSavedDraft, 'script-1', 'project-1', 'b'))
      })
      await flushReact()
      await flushReact()

      // Both the retainedDraft emitted to onSave and Save #2 must keep the synthesized source_mapping_review.
      expect(latestRetainedDraft?.name).toBe('Edited while saving')
      expect(latestRetainedDraft?.config.http?.proxy_mode).toBe('none')
      expect((latestRetainedDraft?.metadata as any)?.import?.preserved?.source_mapping_review).toEqual(
        expect.objectContaining({
          bindings: expect.objectContaining({ 'map-1': expect.objectContaining({ path: 'actions[0]' }) }),
        }),
      )
      expect(saveButton().disabled).toBe(false)

      await act(async () => {
        saveButton().click()
      })
      await flushReact()
      await flushReact()

      expect(apiMock.updateScript).toHaveBeenCalledTimes(2)
      const secondSavedDraft = apiMock.updateScript.mock.calls[1][1] as ScriptDefinition
      expect(secondSavedDraft.name).toBe('Edited while saving')
      expect(secondSavedDraft.config.http?.proxy_mode).toBe('none')
      expect((secondSavedDraft.metadata as any)?.import?.preserved?.source_mapping_review).toEqual(
        expect.objectContaining({
          bindings: expect.objectContaining({ 'map-1': expect.objectContaining({ path: 'actions[0]' }) }),
        }),
      )
      expect(saveButton().disabled).toBe(true)
      expect(container.textContent).not.toContain('server baseline loaded after')
    })
  })

  it('preserves wider --author-utility-width for .author-right-sidebar-wide in ScriptEditor.css cascade', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const editorCss = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string

    const baseIdx = editorCss.lastIndexOf('.script-editor .actions-content-grid { --author-utility-width: minmax(220px, 24%); }')
    const wideIdx = editorCss.lastIndexOf('.script-editor .actions-content-grid.author-right-sidebar-wide { --author-utility-width: minmax(320px, 44%); }')
    const collapsedIdx = editorCss.lastIndexOf('.script-editor .actions-content-grid.author-right-sidebar-collapsed { --author-utility-width: 32px; }')

    expect(baseIdx).toBeGreaterThan(-1)
    expect(wideIdx).toBeGreaterThan(baseIdx)
    expect(collapsedIdx).toBeGreaterThan(wideIdx)
  })

  it('routes Reveal in script from Debug summary and Timeline to the editable Action editor across phases and nested steps', async () => {
    const multiPhaseScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Init auth token', type: 'request', method: 'POST', target: '/auth/init' }],
      actions: [
        {
          name: 'Checkout sequence',
          type: 'http_sequence',
          target: '',
          params: {
            requests: [
              { name: 'Load cart', type: 'request', method: 'GET', target: '/cart' },
              { name: 'Submit order', type: 'request', method: 'POST', target: '/order' },
            ],
          },
        },
      ],
      teardown: [{ name: 'Teardown session', type: 'request', method: 'POST', target: '/auth/logout' }],
    }
    const events = [
      {
        event_id: 'ev-init',
        event_index: 0,
        phase: 'init' as const,
        action_index: 0,
        action_name: 'Init auth token',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/auth/init',
        status_code: 200,
        success: true,
        duration_ms: 15,
        started_at: '2026-05-14T20:00:00.000Z',
        completed_at: '2026-05-14T20:00:00.015Z',
      },
      {
        event_id: 'ev-nested',
        event_index: 1,
        phase: 'action' as const,
        action_index: 0,
        request_index: 1,
        step_path: ['requests[1]'],
        action_name: 'Submit order',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/order',
        status_code: 500,
        error_message: 'HTTP 500 Internal Server Error',
        success: false,
        duration_ms: 42,
        started_at: '2026-05-14T20:00:00.020Z',
        completed_at: '2026-05-14T20:00:00.062Z',
      },
      {
        event_id: 'ev-teardown',
        event_index: 2,
        phase: 'teardown' as const,
        action_index: 0,
        action_name: 'Teardown session',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/auth/logout',
        status_code: 200,
        success: true,
        duration_ms: 10,
        started_at: '2026-05-14T20:00:00.070Z',
        completed_at: '2026-05-14T20:00:00.080Z',
      },
    ]
    apiMock.startScriptDebugSession.mockImplementationOnce(async (_id: unknown, payload: { replay_session_id?: string }) => {
      const sid = payload.replay_session_id || 'debug-session-reveal'
      return {
        ...debugSessionResponse(
          {
            replay_session_id: sid,
            group: 'Checkout Flow-debug',
            protocol: 'http',
            started_at: '2026-05-14T20:00:00.000Z',
            completed_at: '2026-05-14T20:00:00.080Z',
            success: false,
            error: '1 action failed',
            events,
          },
          unavailableRuntimeMetadata(sid, 'failed', '2'),
        ),
        replay_session_id: sid,
        debug_session_id: sid,
      }
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={multiPhaseScript} projectId="project-1" />)
    })
    await flushReact()

    // Toggle Overview & bulk open first so we prove Reveal in script clears authorOverview.
    const overviewBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Overview & bulk')!
    await act(async () => { overviewBtn.click() })

    await act(async () => {
      findDebuggerRunButton(container)!.click()
      await Promise.resolve()
    })
    await flushReact()

    const summary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    expect(summary).not.toBeNull()

    // Select the nested failing request row in the summary waterfall and click "Reveal in script".
    const waterfallRows = Array.from(summary.querySelectorAll<HTMLElement>('[role="row"], [data-waterfall-id], button, tr, .wf-row'))
    const nestedRow = waterfallRows.find(el => el.textContent?.includes('Submit order'))
    expect(nestedRow).toBeDefined()
    await act(async () => { nestedRow!.click() })
    await flushReact()

    const revealBtn = Array.from(summary.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Reveal in script')!
    expect(revealBtn).toBeDefined()
    expect(revealBtn.disabled).toBe(false)

    await act(async () => { revealBtn.click() })
    await flushReact()

    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    const actionEditorPanel = container.querySelector<HTMLElement>('.author-main-action .action-editor-panel')
    expect(actionEditorPanel).not.toBeNull()
    expect(actionEditorPanel?.closest('[hidden]')).toBeNull()
    expect(container.querySelector('[aria-label="Full Script JSON"]')).toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('actions[0].params.requests[1]')

    // Return to Debug -> Timeline bottom dock and reveal the teardown step too.
    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()

    const bottomTimelineTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]')).find(btn => btn.textContent?.trim() === 'Timeline')!
    await act(async () => { bottomTimelineTab.click() })
    await flushReact()

    const dockRows = Array.from(container.querySelectorAll<HTMLElement>('.debugger-timeline [role="row"], .debugger-timeline .wf-row, .debugger-timeline tr'))
    const dockTeardownRow = dockRows.find(el => el.textContent?.includes('Teardown session'))
    expect(dockTeardownRow).toBeDefined()
    await act(async () => { dockTeardownRow!.click() })
    await flushReact()

    const dockRevealBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-timeline button')).find(btn => btn.textContent?.trim() === 'Reveal in script')!
    expect(dockRevealBtn).toBeDefined()
    await act(async () => { dockRevealBtn.click() })
    await flushReact()

    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('teardown[0]')
  })

  it('opens the visual Action editor for init and teardown extractors in ScriptJsonInsightsView', async () => {
    const extractorScript: ScriptDefinition = {
      ...initialScript,
      init: [{
        name: 'Bootstrap CSRF',
        type: 'request',
        method: 'GET',
        target: '/csrf',
        extractors: [{ name: 'csrf_token', source: 'body', type: 'jsonpath', expression: '$.token' }],
      }],
      teardown: [{
        name: 'Audit logout',
        type: 'request',
        method: 'POST',
        target: '/logout',
        extractors: [{ name: 'logout_receipt', source: 'header', type: 'regex', expression: 'X-Receipt: (\\S+)' }],
      }],
    }

    await act(async () => {
      root.render(<ScriptEditor initialScript={extractorScript} />)
    })
    await flushReact()

    // Switch to DSL center tab so the right companion sidebar renders ScriptJsonInsightsView.
    const dslTab = findCenterTab(container, 'DSL')!
    expect(dslTab).toBeDefined()
    await act(async () => { dslTab.click() })
    await flushReact()

    const insightsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-json-sidebar-tab')).find(btn => btn.textContent?.trim() === 'Insights')
    if (insightsTab) {
      await act(async () => { insightsTab.click() })
      await flushReact()
    }

    const initExtractorBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.utility-link-button')).find(btn => btn.textContent?.includes('csrf_token'))!
    expect(initExtractorBtn).toBeDefined()
    await act(async () => { initExtractorBtn.click() })
    await flushReact()

    expect(container.querySelector('.center-tab-panel.active .author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('init[0]')
    const initChecksTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .action-editor-panel [role="tab"]'))
      .find(btn => btn.textContent?.includes('Correlation & checks'))!
    expect(initChecksTab.getAttribute('aria-selected')).toBe('true')
    const initChecksPanel = document.getElementById(initChecksTab.getAttribute('aria-controls')!)!
    expect(initChecksPanel.hidden).toBe(false)
    expect(Array.from(initChecksPanel.querySelectorAll('input')).some(input => input.value === 'csrf_token')).toBe(true)

    // Switch back to DSL and verify teardown extractor also opens the visual Action editor on Correlation & checks.
    await act(async () => { findCenterTab(container, 'DSL')!.click() })
    await flushReact()
    const insightsTabAgain = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-json-sidebar-tab')).find(btn => btn.textContent?.trim() === 'Insights')
    if (insightsTabAgain) {
      await act(async () => { insightsTabAgain.click() })
      await flushReact()
    }

    const teardownExtractorBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.utility-link-button')).find(btn => btn.textContent?.includes('logout_receipt'))!
    expect(teardownExtractorBtn).toBeDefined()
    await act(async () => { teardownExtractorBtn.click() })
    await flushReact()

    expect(container.querySelector('.center-tab-panel.active .author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('teardown[0]')
    const teardownChecksTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .action-editor-panel [role="tab"]'))
      .find(btn => btn.textContent?.includes('Correlation & checks'))!
    expect(teardownChecksTab.getAttribute('aria-selected')).toBe('true')
    const teardownChecksPanel = document.getElementById(teardownChecksTab.getAttribute('aria-controls')!)!
    expect(teardownChecksPanel.hidden).toBe(false)
    expect(Array.from(teardownChecksPanel.querySelectorAll('input')).some(input => input.value === 'logout_receipt')).toBe(true)
  })

  it('unifies Native browser replay completion with ScriptEditor debug evidence and summary while preserving HAR downloads', async () => {
    const browserScript: ScriptDefinition = {
      version: '1.0',
      name: 'Browser Checkout',
      protocol: 'browser',
      config: { base_url: 'https://shop.example.test' },
      actions: [
        { name: 'Open storefront', type: 'browser_goto', target: 'https://shop.example.test' },
      ],
    }
    apiMock.startBrowserReplaySession.mockResolvedValueOnce({
      replay_session_id: 'native-browser-1',
      session: {
        id: 'native-browser-1',
        group: 'Browser Checkout-browser-replay',
        protocol: 'browser',
        status: 'running',
        started_at: '2026-05-14T20:00:00Z',
        events: [],
      },
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-browser-1" initialScript={browserScript} projectId="project-1" />)
    })
    await flushReact()

    expect(container.querySelector('.script-status-chips')?.textContent).toContain('Not debugged')

    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()

    const nativeRegion = container.querySelector<HTMLElement>('[aria-label="Native browser replay"]')!
    expect(nativeRegion).not.toBeNull()
    const runNativeBtn = Array.from(nativeRegion.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Run native browser replay')!
    await act(async () => {
      runNativeBtn.click()
      await Promise.resolve()
    })
    await flushReact()

    expect(apiMock.startBrowserReplaySession).toHaveBeenCalledWith(
      'script-browser-1',
      expect.objectContaining({ record_har: true }),
    )
    expect(nativeRegion.querySelector('[data-testid="replay-progress"]')).not.toBeNull()
    // M1: While native browser replay is live, Debug session bar shows Running (never "No debug run yet") and disables Session Overrides.
    expect(container.querySelector('.debug-session-bar .debug-session-idle')).toBeNull()
    expect(container.querySelector('.debug-session-bar .replay-live-badge')?.textContent).toBe('Running')
    const debugOptionsToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-session-bar button')).find(btn => btn.textContent?.includes('Debug options'))!
    await act(async () => { debugOptionsToggle.click() })
    await flushReact()
    const overridesRegion = container.querySelector('[aria-label="Debug options"]')!
    expect(overridesRegion.querySelector<HTMLFieldSetElement>('fieldset.replay-options-grid')?.disabled).toBe(true)
    expect(Array.from(overridesRegion.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Reset all debug options')?.disabled).toBe(true)
    await act(async () => { debugOptionsToggle.click() })
    await flushReact()

    const completedBrowserEvent = {
      event_id: 'bev-1',
      event_index: 0,
      phase: 'action' as const,
      action_index: 0,
      action_name: 'Open storefront',
      action_type: 'browser_goto',
      target: 'https://shop.example.test',
      page_title: 'Storefront',
      page_url: 'https://shop.example.test/',
      extractions: { storefront_token: 'tok-99' },
      success: true,
      duration_ms: 84,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const completedBrowserReport = {
      replay_session_id: 'native-browser-1',
      group: 'Browser Checkout-browser-replay',
      protocol: 'browser',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [completedBrowserEvent],
    }

    // Collapse the right debug detail pane before completion so DebugVariableWatches is unmounted (H2 regression check).
    const collapseRightBtn = container.querySelector<HTMLButtonElement>('[aria-label="Collapse inspector"], [aria-label="Hide session details"], .debugger-detail-collapse')
    if (collapseRightBtn) {
      await act(async () => { collapseRightBtn.click() })
      await flushReact()
    }

    await act(async () => {
      Array.from(activeWebSocketSubscribers).forEach(sub => sub.onMessage?.({
        type: 'browser_replay_completed',
        replay_session_id: 'native-browser-1',
        report: completedBrowserReport,
      }))
      await Promise.resolve()
    })
    await flushReact()

    // 1. Native browser replay progress + HAR/evidence download buttons remain mounted on Browser evidence tab.
    const progressAfter = container.querySelector('[aria-label="Native browser replay"] [data-testid="replay-progress"]')!
    expect(progressAfter).not.toBeNull()
    expect(progressAfter.textContent).toContain('Verified ✓')
    expect(progressAfter.textContent).toContain('Download replay HAR')
    expect(progressAfter.textContent).toContain('Download replay evidence')

    // 2. ScriptBrowserEvidence immediately populates with the completed step, TabList, and extracted Variables.
    expect(container.querySelector('[aria-label="Selected browser action evidence"]')?.textContent).toContain('Open storefront')
    const evidenceTabList = container.querySelector('[role="tablist"][aria-label="Browser evidence views"]')!
    expect(evidenceTabList).not.toBeNull()
    const variablesTab = Array.from(evidenceTabList.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(btn => btn.textContent?.trim() === 'Variables')!
    expect(variablesTab).toBeDefined()
    await act(async () => { variablesTab.click() })
    await flushReact()
    expect(container.querySelector('[aria-label="Selected browser action evidence"] [role="tabpanel"]')?.textContent).toContain('storefront_token')
    expect(container.querySelector('[aria-label="Selected browser action evidence"] [role="tabpanel"]')?.textContent).toContain('tok-99')

    // 3. Switching to Summary center tab renders the populated DebugCompletionSummary with native Download HAR wired to /browser-replay/sessions/:id/har.
    const summaryTab = findCenterTab(container, 'Summary')
    expect(summaryTab).toBeDefined()
    await act(async () => { summaryTab!.click() })
    await flushReact()
    expect(container.querySelector('.center-tab-panel.active .debug-completion-summary')).not.toBeNull()
    expect(container.querySelector('.center-tab-panel.active')?.textContent).not.toContain('Complete a debug run to view its summary.')
    const summaryHarBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
      .find(btn => btn.textContent?.trim() === 'Download HAR')!
    expect(summaryHarBtn).toBeDefined()
    const harFetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      new Response('{"log":{"version":"1.2","entries":[]}}', {
        status: 200,
        headers: {
          'Content-Type': 'application/json',
          'Content-Disposition': 'attachment; filename="replay-native-browser-1.har"',
        },
      }),
    )
    const createObjectURLSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:mock-har')
    const revokeObjectURLSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const clickAnchorSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    try {
      await act(async () => { summaryHarBtn.click() })
      await flushReact()
      expect(harFetchSpy).toHaveBeenCalledTimes(1)
      const calledUrl = String(harFetchSpy.mock.calls[0]?.[0])
      expect(calledUrl).toContain('/browser-replay/sessions/native-browser-1/har')
    } finally {
      clickAnchorSpy.mockRestore()
      revokeObjectURLSpy.mockRestore()
      createObjectURLSpy.mockRestore()
      harFetchSpy.mockRestore()
    }

    // 4. Returning to Author workspace reflects canonical Debugged status on the status chips.
    await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
    await flushReact()
    expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debugged')
    expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Not debugged')
  })

  it('tracks Native browser replay across Author switches (stopped vs 404 failed), preserves passed runs across 404 remounts, and cleans up mid-run Close', async () => {
    vi.useFakeTimers()
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(
      JSON.stringify({ error: 'session expired' }),
      { status: 404, headers: { 'Content-Type': 'application/json' } },
    ))
    try {
      const draftBrowserScript: ScriptDefinition = {
        version: '1.0',
        name: 'Draft Browser Flow',
        protocol: 'browser',
        config: { base_url: 'https://shop.example.test' },
        actions: [
          { name: 'Open storefront', type: 'browser_goto', target: 'https://shop.example.test' },
        ],
      }
      apiMock.startDraftBrowserReplaySession
        .mockResolvedValueOnce({
          replay_session_id: 'draft-native-1',
          session: {
            id: 'draft-native-1',
            group: 'Draft Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:00:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'draft-native-2',
          session: {
            id: 'draft-native-2',
            group: 'Draft Browser Flow v2-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:01:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'draft-native-3',
          session: {
            id: 'draft-native-3',
            group: 'Draft Browser Flow v2-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:02:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'draft-native-4',
          session: {
            id: 'draft-native-4',
            group: 'Draft Browser Flow v2-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:03:00Z',
            events: [],
          },
        })

      await act(async () => {
        root.render(<ScriptEditor initialScript={draftBrowserScript} projectId="project-1" />)
      })
      await act(async () => { await Promise.resolve() })

      await act(async () => { findOpenDebuggerButton(container)!.click() })
      await act(async () => { await Promise.resolve() })

      const clickRunNative = async () => {
        const region = container.querySelector<HTMLElement>('[aria-label="Native browser replay"]')!
        const btn = Array.from(region.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Run native browser replay')!
        await act(async () => {
          btn.click()
          await Promise.resolve()
        })
        await act(async () => { await Promise.resolve() })
      }

      const sendWsToMounted = async (payload: Record<string, unknown>) => {
        await act(async () => {
          Array.from(activeWebSocketSubscribers).forEach(sub => sub.onMessage?.(payload))
          await Promise.resolve()
        })
        await act(async () => { await Promise.resolve() })
      }

      await clickRunNative()
      const mountedWhileInDebug = activeWebSocketSubscribers.size

      await sendWsToMounted({
        type: 'browser_replay_completed',
        replay_session_id: 'draft-native-1',
        report: {
          replay_session_id: 'draft-native-1',
          group: 'Draft Browser Flow-browser-replay',
          protocol: 'browser',
          started_at: '2026-05-14T20:00:00Z',
          completed_at: '2026-05-14T20:00:01Z',
          success: true,
          events: [{
            event_id: 'ev-1',
            event_index: 0,
            phase: 'action',
            action_index: 0,
            action_name: 'Open storefront',
            action_type: 'browser_goto',
            target: 'https://shop.example.test',
            success: true,
            duration_ms: 42,
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:01Z',
          }],
        },
      })

      // Switch Debug -> Author -> Debug after backend /browser-replay/sessions/draft-native-1 returns 404.
      await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
      await act(async () => { await Promise.resolve() })
      // Unmounting BrowserReplayProgress removes its WebSocket listener.
      const subscribersInAuthor = activeWebSocketSubscribers.size
      expect(subscribersInAuthor).toBeLessThan(mountedWhileInDebug)
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debugged')

      await act(async () => { findWorkspaceTab(container, 'Debug')!.click() })
      await act(async () => { await Promise.resolve() })
      // Finished native replay renders static terminal card without remounting live BrowserReplayProgress WS/polling.
      expect(activeWebSocketSubscribers.size).toBe(subscribersInAuthor)
      for (let i = 0; i < 6; i += 1) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(1600)
        })
      }
      // Retained passing report AND HAR downloads in ScriptBrowserEvidence stay intact (no 404 alert or Issues found).
      expect(container.querySelector('.debug-session-bar .replay-live-badge')?.textContent).toBe('Passed')
      expect(container.querySelector('[aria-label="Selected browser action evidence"]')?.textContent).toContain('Open storefront')
      const remountedProgress = container.querySelector<HTMLElement>('[aria-label="Native browser replay"] [data-testid="replay-progress"]')!
      expect(remountedProgress).not.toBeNull()
      expect(remountedProgress.textContent).toContain('Verified ✓')
      expect(remountedProgress.textContent).not.toContain('Issues found')
      expect(remountedProgress.textContent).toContain('Download replay HAR')
      expect(remountedProgress.textContent).toContain('Download replay evidence')
      expect(remountedProgress.querySelector('[role="alert"]')).toBeNull()

      // Switch back to Author, edit script so Run 1 becomes stale, then return to Debug and start Run 2.
      await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debugged')

      const nameInput = container.querySelector<HTMLInputElement>('input[aria-label="Script name"]')
      if (nameInput) {
        const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
        await act(async () => {
          setter?.call(nameInput, 'Draft Browser Flow v2')
          nameInput.dispatchEvent(new Event('input', { bubbles: true }))
          nameInput.dispatchEvent(new Event('change', { bubbles: true }))
        })
        await act(async () => { await Promise.resolve() })
        expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debug stale')
      }

      await act(async () => { findWorkspaceTab(container, 'Debug')!.click() })
      await act(async () => { await Promise.resolve() })
      await clickRunNative()

      // Concurrent Quick actions Debug trigger is disabled while native replay is running.
      const quickDebugBtn = container.querySelector<HTMLButtonElement>('[aria-label="Quick actions"] button')
      expect(quickDebugBtn?.disabled).toBe(true)

      // Switching to Author while Run 2 is in progress unmounts BrowserReplayProgress, shows Debugging, and ScriptEditor's persistent WS listener classifies browser_replay_stopped as Debug stopped.
      await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debugging')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debugged')

      await sendWsToMounted({
        type: 'browser_replay_stopped',
        replay_session_id: 'draft-native-2',
      })
      expect(findWorkspaceTab(container, 'Author')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debug stopped')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debug failed')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debugged')

      // Run 3: Switching to Author when WS drops and backend poll returns 404 (>4 retries) finalizes as Debug failed (never stuck Debugging).
      apiMock.getBrowserReplaySession.mockRejectedValue(new ApiError('session missing', 404))
      await act(async () => { findWorkspaceTab(container, 'Debug')!.click() })
      await act(async () => { await Promise.resolve() })
      await clickRunNative()
      await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debugging')
      for (let i = 0; i < 6; i += 1) {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(1300)
        })
      }
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debug failed')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debugging')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debugged')
      await act(async () => { findWorkspaceTab(container, 'Debug')!.click() })
      await act(async () => { await Promise.resolve() })
      await act(async () => { findCenterTab(container, 'Summary')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(
        Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
          .find(btn => btn.textContent?.trim() === 'Download HAR'),
      ).toBeUndefined()
      await act(async () => { findCenterTab(container, 'Browser Replay')!.click() })
      await act(async () => { await Promise.resolve() })

      // Run 4: Mid-run Close (onDismissNativeReplay) stops session and clears uncompleted state so Author does not stay stuck at Debugging.
      apiMock.getBrowserReplaySession.mockImplementation(async (sessionId: string) => ({
        session: { id: sessionId, group: 'Draft Browser Flow v2-browser-replay', protocol: 'browser', status: 'running', current_event_index: 0, started_at: '2026-05-14T20:03:00Z', events: [] },
      }))
      await clickRunNative()
      const closeBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="replay-progress"] button')).find(btn => btn.textContent?.trim() === 'Close')!
      await act(async () => { closeBtn.click() })
      await act(async () => { await Promise.resolve() })
      expect(apiMock.stopBrowserReplaySession).toHaveBeenCalledWith('draft-native-4')
      await act(async () => { findWorkspaceTab(container, 'Author')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Not debugged')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debugging')
    } finally {
      fetchSpy.mockRestore()
      vi.useRealTimers()
    }
  })

  it('enables debugger Stop during live Native browser replay and classifies stopped sessions as Stopped when BrowserReplayProgress poll finishes first without report.stopped', async () => {
    vi.useFakeTimers()
    let currentStoppedPayload: Record<string, unknown> | null = null
    let activeMockSessionId = 'native-stop-1'
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
      if (!url.includes('/browser-replay/sessions/')) {
        return new Response(JSON.stringify({ error: 'not mocked' }), {
          status: 404,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      if (currentStoppedPayload) {
        return new Response(JSON.stringify({ session: currentStoppedPayload }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        })
      }
      return new Response(JSON.stringify({
        session: {
          id: activeMockSessionId,
          group: 'Stop Browser Flow-browser-replay',
          protocol: 'browser',
          status: 'running',
          started_at: '2026-05-14T20:10:00Z',
          events: [],
        },
      }), { status: 200, headers: { 'Content-Type': 'application/json' } })
    })
    try {
      const draftBrowserScript: ScriptDefinition = {
        version: '1.0',
        name: 'Stop Browser Flow',
        protocol: 'browser',
        config: { base_url: 'https://shop.example.test' },
        actions: [
          { name: 'Open storefront', type: 'browser_goto', target: 'https://shop.example.test' },
        ],
      }
      apiMock.startDraftBrowserReplaySession
        .mockResolvedValueOnce({
          replay_session_id: 'native-stop-1',
          session: {
            id: 'native-stop-1',
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:10:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'native-stop-zero',
          session: {
            id: 'native-stop-zero',
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:11:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'native-fail-reportless',
          session: {
            id: 'native-fail-reportless',
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:12:00Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'native-fail-webkit',
          session: {
            id: 'native-fail-webkit',
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:12:30Z',
            events: [],
          },
        })
        .mockResolvedValueOnce({
          replay_session_id: 'native-fail-404',
          session: {
            id: 'native-fail-404',
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser',
            status: 'running',
            started_at: '2026-05-14T20:13:00Z',
            events: [],
          },
        })
      apiMock.getBrowserReplaySession.mockImplementation(async (sessionId: string) => ({
        session: currentStoppedPayload && currentStoppedPayload.id === sessionId
          ? currentStoppedPayload as never
          : {
              id: sessionId,
              group: 'Stop Browser Flow-browser-replay',
              protocol: 'browser',
              status: 'running' as const,
              current_event_index: 0,
              started_at: '2026-05-14T20:10:00Z',
              events: [],
            },
      }))

      await act(async () => {
        root.render(
          <TopbarContributionProvider>
            <TopbarContributionHarness />
            <ScriptEditor initialScript={draftBrowserScript} projectId="project-1" />
          </TopbarContributionProvider>,
        )
      })
      await act(async () => { await Promise.resolve() })

      const clickMode = (label: 'Author' | 'Debug') =>
        Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip'))
          .find(chip => chip.textContent?.trim() === label)!

      await act(async () => { clickMode('Debug').click() })
      await act(async () => { await Promise.resolve() })

      const clickRunNative = async () => {
        const region = container.querySelector<HTMLElement>('[aria-label="Native browser replay"]')!
        const btn = Array.from(region.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Run native browser replay')!
        await act(async () => {
          btn.click()
          await Promise.resolve()
        })
        await act(async () => { await Promise.resolve() })
      }

      await clickRunNative()

      // Debugger Stop control in .debug-session-controls is visible & enabled while native browser replay is running, and stops the native session.
      const stopBtn = container.querySelector<HTMLButtonElement>('.topbar-debug-action-stop')!
      expect(stopBtn).not.toBeNull()
      expect(stopBtn.hidden).toBe(false)
      expect(stopBtn.disabled).toBe(false)
      await act(async () => { stopBtn.click() })
      await act(async () => { await Promise.resolve() })
      expect(apiMock.stopBrowserReplaySession).toHaveBeenCalledWith('native-stop-1')

      // Advance past ScriptEditor's 1200ms tick while still running, then mark stopped (with no session.report and an earlier failed action) before BrowserReplayProgress's 1500ms tick!
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1250)
      })
      currentStoppedPayload = {
        id: 'native-stop-1',
        group: 'Stop Browser Flow-browser-replay',
        protocol: 'browser',
        status: 'stopped',
        started_at: '2026-05-14T20:10:00Z',
        completed_at: '2026-05-14T20:10:01Z',
        events: [{
          event_id: 'ev-stop-1',
          event_index: 0,
          phase: 'action',
          action_index: 0,
          action_name: 'Open storefront',
          action_type: 'browser_goto',
          target: 'https://shop.example.test',
          success: false,
          error_message: 'Navigation interrupted before stop',
          duration_ms: 35,
          started_at: '2026-05-14T20:10:00Z',
          completed_at: '2026-05-14T20:10:01Z',
        }],
      }
      // BrowserReplayProgress's 1500ms poll fires at +300ms (t=1550ms), well before ScriptEditor's next 1200ms poll at t=2400ms.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(350)
      })
      await act(async () => { await Promise.resolve() })

      expect(container.querySelector('.debug-session-bar .replay-live-badge')?.textContent).toBe('Stopped')
      const stopCard1 = container.querySelector<HTMLElement>('[data-testid="replay-progress"]')!
      expect(stopCard1.querySelector('.brp-status')?.textContent).toBe('Stopped')
      expect(stopCard1.textContent).not.toContain('Download replay HAR')
      expect(stopCard1.textContent).not.toContain('Download replay evidence')
      expect(stopCard1.textContent).not.toContain('Verified output and scope')
      await act(async () => { findCenterTab(container, 'Summary')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(
        Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
          .find(btn => btn.textContent?.trim() === 'Download HAR'),
      ).toBeUndefined()
      await act(async () => { clickMode('Author').click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debug stopped')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debug failed')

      // Sub-case 2: 0-event stopped session where BrowserReplayProgress calls onComplete(null, []) at t=1500ms before ScriptEditor's t=2400ms poll.
      currentStoppedPayload = null
      activeMockSessionId = 'native-stop-zero'
      await act(async () => { clickMode('Debug').click() })
      await act(async () => { await Promise.resolve() })
      await act(async () => { findCenterTab(container, 'Browser Replay')!.click() })
      await act(async () => { await Promise.resolve() })

      await clickRunNative()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1250)
      })
      currentStoppedPayload = {
        id: 'native-stop-zero',
        group: 'Stop Browser Flow-browser-replay',
        protocol: 'browser',
        status: 'stopped',
        started_at: '2026-05-14T20:11:00Z',
        completed_at: '2026-05-14T20:11:01Z',
        events: [],
      }
      await act(async () => {
        await vi.advanceTimersByTimeAsync(350)
      })
      await act(async () => { await Promise.resolve() })

      expect(container.querySelector('.debug-session-bar .replay-live-badge')?.textContent).toBe('Stopped')
      const stopCardZero = container.querySelector<HTMLElement>('[data-testid="replay-progress"]')!
      expect(stopCardZero.querySelector('.brp-status')?.textContent).toBe('Stopped')
      expect(stopCardZero.textContent).not.toContain('Download replay HAR')
      expect(stopCardZero.textContent).not.toContain('Download replay evidence')
      expect(stopCardZero.textContent).not.toContain('Verified output and scope')
      await act(async () => { findCenterTab(container, 'Summary')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(
        Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
          .find(btn => btn.textContent?.trim() === 'Download HAR'),
      ).toBeUndefined()
      await act(async () => { clickMode('Author').click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.script-status-chips')?.textContent).toContain('Debug stopped')
      expect(container.querySelector('.script-status-chips')?.textContent).not.toContain('Debug failed')

      // Sub-case 3: Reportless failed session where BrowserReplayProgress's 1500ms poll synthesizes a fallback report first;
      // onCompleteNativeReplay must preserve sessionReport === null (hiding HAR/evidence downloads & synthetic Verified output).
      currentStoppedPayload = null
      activeMockSessionId = 'native-fail-reportless'
      await act(async () => { clickMode('Debug').click() })
      await act(async () => { await Promise.resolve() })
      await act(async () => { findCenterTab(container, 'Browser Replay')!.click() })
      await act(async () => { await Promise.resolve() })

      await clickRunNative()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1250)
      })
      currentStoppedPayload = {
        id: 'native-fail-reportless',
        group: 'Stop Browser Flow-browser-replay',
        protocol: 'browser',
        status: 'failed',
        error: 'Chromium launch failed before replay started',
        started_at: '2026-05-14T20:12:00Z',
        completed_at: '2026-05-14T20:12:01Z',
        events: [],
      }
      await act(async () => {
        await vi.advanceTimersByTimeAsync(350)
      })
      await act(async () => { await Promise.resolve() })

      expect(container.querySelector('.debug-session-bar .replay-live-badge')?.textContent).toBe('Failed')
      const reportlessFailCard = container.querySelector<HTMLElement>('[data-testid="replay-progress"]')!
      expect(reportlessFailCard.querySelector('.brp-status')?.textContent).toBe('Issues found')
      expect(reportlessFailCard.textContent).not.toContain('Download replay HAR')
      expect(reportlessFailCard.textContent).not.toContain('Download replay evidence')
      expect(reportlessFailCard.textContent).not.toContain('Verified output and scope')
      expect(reportlessFailCard.querySelector('[role="alert"]')).toBeNull()
      await act(async () => { findCenterTab(container, 'Summary')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.center-tab-panel.active')?.textContent).toContain('Chromium launch failed before replay started')
      expect(container.querySelector('.center-tab-panel.active')?.textContent).not.toContain('Replay verification')
      expect(
        Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
          .find(btn => btn.textContent?.trim() === 'Download HAR'),
      ).toBeUndefined()

      // Sub-case 3b: a WebKit replay without the WebKit browser installed. The
      // session (as the controller returns it) fails before any step with the
      // Playwright launch error, and its preflight warns that the runtime is
      // unavailable; the finished card names that warning, not an empty tally.
      const webkitWarning = 'Playwright webkit runtime is unavailable: stat /cache/ms-playwright/webkit-2311/pw_run.sh: no such file or directory. Run `npx playwright install webkit` before replaying this browser script.'
      currentStoppedPayload = null
      activeMockSessionId = 'native-fail-webkit'
      await act(async () => { findCenterTab(container, 'Browser Replay')!.click() })
      await act(async () => { await Promise.resolve() })
      await clickRunNative()
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1250)
      })
      currentStoppedPayload = {
        id: 'native-fail-webkit',
        mode: 'browser_replay',
        group: 'Stop Browser Flow-browser-replay',
        protocol: 'browser',
        status: 'failed',
        runtime_profile: { name: 'browser canary', browser_engine: 'webkit', headless: true },
        preflight: { valid: true, browser_required: true, warnings: [webkitWarning] },
        error: "protocol init: playwright: Executable doesn't exist at /cache/ms-playwright/webkit-2311/pw_run.sh",
        started_at: '2026-05-14T20:12:30Z',
        completed_at: '2026-05-14T20:12:31Z',
        current_event_index: -1,
        events: [],
      }
      await act(async () => {
        await vi.advanceTimersByTimeAsync(350)
      })
      await act(async () => { await Promise.resolve() })
      const runtimeCard = container.querySelector<HTMLElement>('[data-testid="replay-progress"]')!
      expect(runtimeCard.querySelector('.brp-status')?.textContent).toBe('Browser runtime unavailable')
      expect(runtimeCard.querySelector('[role="alert"]')?.textContent).toBe(webkitWarning)
      expect(runtimeCard.textContent).not.toContain('0 passed · 0 failed')

      // Sub-case 4: When BrowserReplayProgress completes via WS with a client-synthesized report while getBrowserReplaySession returns 404,
      // onCompleteNativeReplay marks the session unavailable and hides HAR/evidence downloads instead of trusting the synthesized report.
      currentStoppedPayload = null
      activeMockSessionId = 'native-fail-404'
      apiMock.getBrowserReplaySession.mockImplementation(async (sessionId: string) => {
        if (sessionId === 'native-fail-404' && currentStoppedPayload?.status === '404') {
          throw new ApiError('session retired', 404)
        }
        return {
          session: {
            id: sessionId,
            group: 'Stop Browser Flow-browser-replay',
            protocol: 'browser' as const,
            status: 'running' as const,
            current_event_index: 0,
            started_at: '2026-05-14T20:13:00Z',
            events: [],
          },
        }
      })
      await act(async () => { findCenterTab(container, 'Browser Replay')!.click() })
      await act(async () => { await Promise.resolve() })

      const subsBeforeRun4 = new Set(activeWebSocketSubscribers)
      await clickRunNative()
      const progressOnlySubs = Array.from(activeWebSocketSubscribers).filter(sub => !subsBeforeRun4.has(sub))
      expect(progressOnlySubs.length).toBeGreaterThan(0)
      currentStoppedPayload = { status: '404' }
      await act(async () => {
        progressOnlySubs.forEach(sub => sub.onMessage?.({
          type: 'browser_replay_failed',
          replay_session_id: 'native-fail-404',
        }))
        await Promise.resolve()
      })
      await act(async () => { await Promise.resolve() })

      const unconfirmedCard = container.querySelector<HTMLElement>('[data-testid="replay-progress"]')!
      expect(unconfirmedCard.querySelector('.brp-status')?.textContent).toBe('Issues found')
      expect(unconfirmedCard.querySelector('[role="alert"]')?.textContent).toContain('Replay session could not be confirmed.')
      expect(unconfirmedCard.textContent).not.toContain('Download replay HAR')
      expect(unconfirmedCard.textContent).not.toContain('Download replay evidence')
      expect(unconfirmedCard.textContent).not.toContain('Verified output and scope')
      await act(async () => { findCenterTab(container, 'Summary')!.click() })
      await act(async () => { await Promise.resolve() })
      expect(container.querySelector('.center-tab-panel.active')?.textContent).not.toContain('Replay verification')
      expect(
        Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-panel.active .debug-summary-actions button'))
          .find(btn => btn.textContent?.trim() === 'Download HAR'),
      ).toBeUndefined()
    } finally {
      fetchSpy.mockRestore()
      vi.useRealTimers()
    }
  })

  it('opens Author -> Action editor from Edit CTAs in DebugCompletionSummary (Errors and warnings & Transactions drawer) and dock Timeline waterfall drawer', async () => {
    const multiPhaseScript: ScriptDefinition = {
      ...initialScript,
      init: [{ name: 'Init auth token', type: 'request', method: 'POST', target: '/auth/init' }],
      actions: [
        {
          name: 'Checkout sequence',
          type: 'http_sequence',
          target: '',
          params: {
            requests: [
              { name: 'Load cart', type: 'request', method: 'GET', target: '/cart' },
              {
                name: 'Submit order',
                type: 'request',
                method: 'POST',
                target: '/order',
                assertions: [{ type: 'status_code', expected: 201 }],
              },
            ],
          },
        },
      ],
      teardown: [{ name: 'Teardown session', type: 'request', method: 'POST', target: '/auth/logout' }],
    }
    const events = [
      {
        event_id: 'ev-init-edit',
        event_index: 0,
        phase: 'init' as const,
        action_index: 0,
        action_name: 'Init auth token',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/auth/init',
        status_code: 200,
        success: true,
        duration_ms: 15,
        started_at: '2026-05-14T20:00:00.000Z',
        completed_at: '2026-05-14T20:00:00.015Z',
      },
      {
        event_id: 'ev-nested-edit',
        event_index: 1,
        phase: 'action' as const,
        action_index: 0,
        request_index: 1,
        step_path: ['requests[1]'],
        action_name: 'Submit order',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/order',
        status_code: 500,
        error_message: 'expected status 201, got 500',
        success: false,
        duration_ms: 42,
        started_at: '2026-05-14T20:00:00.020Z',
        completed_at: '2026-05-14T20:00:00.062Z',
      },
      {
        event_id: 'ev-teardown-edit',
        event_index: 2,
        phase: 'teardown' as const,
        action_index: 0,
        action_name: 'Teardown session',
        action_type: 'request',
        method: 'POST',
        target: 'https://shop.example.test/auth/logout',
        status_code: 200,
        success: true,
        duration_ms: 10,
        started_at: '2026-05-14T20:00:00.070Z',
        completed_at: '2026-05-14T20:00:00.080Z',
      },
    ]
    apiMock.startScriptDebugSession.mockImplementationOnce(async (_id: unknown, payload: { replay_session_id?: string }) => {
      const sid = payload.replay_session_id || 'debug-session-edit'
      return {
        ...debugSessionResponse(
          {
            replay_session_id: sid,
            group: 'Checkout Flow-debug',
            protocol: 'http',
            started_at: '2026-05-14T20:00:00.000Z',
            completed_at: '2026-05-14T20:00:00.080Z',
            success: false,
            error: 'expected status 201, got 500',
            events,
          },
          unavailableRuntimeMetadata(sid, 'failed', '2'),
        ),
        replay_session_id: sid,
        debug_session_id: sid,
      }
    })

    await act(async () => {
      root.render(<ScriptEditor scriptId="script-1" initialScript={multiPhaseScript} projectId="project-1" />)
    })
    await flushReact()

    const overviewBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent?.trim() === 'Overview & bulk')!
    await act(async () => { overviewBtn.click() })

    await act(async () => {
      findDebuggerRunButton(container)!.click()
      await Promise.resolve()
    })
    await flushReact()

    // 1. DebugCompletionSummary -> Errors and warnings table -> Edit Submit order
    const summary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    expect(summary).not.toBeNull()
    await act(async () => {
      summary.querySelector<HTMLButtonElement>('#debug-summary-tab-issues')!.click()
    })
    await flushReact()

    const issueEditBtn = summary.querySelector<HTMLButtonElement>('#debug-summary-panel-issues button[aria-label="Edit Submit order"]')!
    expect(issueEditBtn).not.toBeNull()
    expect(issueEditBtn.textContent?.trim()).toBe('Edit')
    expect(issueEditBtn.disabled).toBe(false)

    await act(async () => { issueEditBtn.click() })
    await flushReact()

    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    const actionEditorPanel = container.querySelector<HTMLElement>('.author-main-action .action-editor-panel')
    expect(actionEditorPanel).not.toBeNull()
    expect(actionEditorPanel?.closest('[hidden]')).toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('actions[0].params.requests[1]')
    const checksTab = Array.from(actionEditorPanel!.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(btn => btn.textContent?.includes('Correlation & checks'))!
    expect(checksTab.getAttribute('aria-selected')).toBe('true')

    // 2. DebugCompletionSummary -> Transactions waterfall drawer -> Edit Init auth token
    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()
    await act(async () => { findCenterTab(container, 'Summary')!.click() })
    await flushReact()

    const summaryAgain = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    await act(async () => {
      summaryAgain.querySelector<HTMLButtonElement>('#debug-summary-tab-transactions')!.click()
    })
    await flushReact()

    const waterfallInitRow = Array.from(summaryAgain.querySelectorAll<HTMLElement>('[role="row"], .wf-row'))
      .find(el => el.textContent?.includes('Init auth token'))!
    expect(waterfallInitRow).toBeDefined()
    await act(async () => { waterfallInitRow.click() })
    await flushReact()

    const txDrawerEditBtn = summaryAgain.querySelector<HTMLButtonElement>('#debug-summary-panel-transactions button[aria-label="Edit Init auth token"]')!
    expect(txDrawerEditBtn).not.toBeNull()
    expect(txDrawerEditBtn.textContent?.trim()).toBe('Edit')
    expect(txDrawerEditBtn.disabled).toBe(false)
    await act(async () => { txDrawerEditBtn.click() })
    await flushReact()

    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('init[0]')

    // 3. Dock Timeline waterfall drawer -> Edit Teardown session
    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()
    const bottomTimelineTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]'))
      .find(btn => btn.textContent?.trim() === 'Timeline')!
    await act(async () => { bottomTimelineTab.click() })
    await flushReact()

    const dockTeardownRow = Array.from(container.querySelectorAll<HTMLElement>('.debugger-timeline [role="row"], .debugger-timeline .wf-row'))
      .find(el => el.textContent?.includes('Teardown session'))!
    expect(dockTeardownRow).toBeDefined()
    await act(async () => { dockTeardownRow.click() })
    await flushReact()

    const dockEditBtn = container.querySelector<HTMLButtonElement>('.debugger-timeline button[aria-label="Edit Teardown session"]')!
    expect(dockEditBtn).not.toBeNull()
    expect(dockEditBtn.textContent?.trim()).toBe('Edit')
    expect(dockEditBtn.disabled).toBe(false)
    await act(async () => { dockEditBtn.click() })
    await flushReact()

    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    expect(container.querySelector('.author-main-action .action-editor-panel')).not.toBeNull()
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('teardown[0]')

    // 4. Editing the action's target mutates currentEditableActionsKey, disabling Edit on stale evidence in both Summary and Dock.
    const targetInput = Array.from(container.querySelectorAll<HTMLInputElement>('.author-main-action .action-editor-panel input'))
      .find(input => input.value === '/auth/logout')!
    expect(targetInput).toBeDefined()
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(targetInput, '/auth/logout-v2')
      targetInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await flushReact()

    await act(async () => { findOpenDebuggerButton(container)!.click() })
    await flushReact()
    expect(container.querySelector<HTMLButtonElement>('.debugger-timeline button[aria-label="Edit Teardown session"]')?.disabled).toBe(true)

    await act(async () => { findCenterTab(container, 'Summary')!.click() })
    await flushReact()
    const staleSummary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    expect(staleSummary.querySelector<HTMLButtonElement>('#debug-summary-panel-transactions button[aria-label="Edit Submit order"]')?.disabled).toBe(true)
    await act(async () => { staleSummary.querySelector<HTMLButtonElement>('#debug-summary-tab-issues')!.click() })
    await flushReact()
    expect(staleSummary.querySelector<HTMLButtonElement>('#debug-summary-panel-issues button[aria-label="Edit Submit order"]')?.disabled).toBe(true)
    // While Summary is the active center tab, the bottom dock Timeline panel does not mount a second DebugWaterfallPanel.
    expect(container.querySelector('.debugger-timeline .debug-execution-timeline')).toBeNull()
    expect(container.querySelector('[data-testid="debugger-timeline-summary-active"]')).not.toBeNull()
  })

  it('adds extractors to nested http_sequence child requests and init/teardown steps via RequestResponseInspector', async () => {
    const nestedExtractorScript: ScriptDefinition = {
      version: '1.0',
      name: 'Nested_Extractor_Script',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      init: [
        { name: 'Init auth', type: 'request', method: 'POST', target: '/auth/init' },
      ],
      actions: [
        {
          name: 'Order sequence',
          type: 'http_sequence',
          target: '',
          params: {
            requests: [
              { name: 'Create draft', type: 'request', method: 'POST', target: '/orders/draft' },
              { name: 'Confirm draft', type: 'request', method: 'POST', target: '/orders/confirm' },
            ],
          },
        },
      ],
    }
    const events = [
      {
        phase: 'init',
        action_index: 0,
        action_name: 'Init auth',
        action_type: 'request',
        method: 'POST',
        target: 'https://api.example.test/auth/init',
        status_code: 200,
        success: true,
        duration_ms: 10,
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        snapshot: { response_body: '{"token":"tok-init-1"}', response_headers: { 'Content-Type': 'application/json' } },
      },
      {
        phase: 'action',
        action_index: 0,
        request_index: 1,
        step_path: ['requests[1]'],
        parent_action_name: 'Order sequence',
        action_name: 'Confirm draft',
        action_type: 'request',
        method: 'POST',
        target: 'https://api.example.test/orders/confirm',
        status_code: 200,
        success: true,
        duration_ms: 14,
        started_at: '2026-05-14T20:00:01Z',
        completed_at: '2026-05-14T20:00:02Z',
        snapshot: { response_body: '{"orderId":"ord-900"}', response_headers: { 'Content-Type': 'application/json' } },
      },
    ]
    apiMock.startDraftScriptDebugSession.mockImplementationOnce(async (payload: { replay_session_id?: string }) => {
      const sid = payload.replay_session_id || 'debug-nested-ext'
      return {
        ...debugSessionResponse(
          {
            replay_session_id: sid,
            group: 'Nested_Extractor_Script-debug',
            protocol: 'http',
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:02Z',
            success: true,
            events,
          },
          unavailableRuntimeMetadata(sid, 'completed', '2'),
        ),
        replay_session_id: sid,
        debug_session_id: sid,
      }
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={nestedExtractorScript} projectId="project-1" />)
    })
    await flushReact()

    await act(async () => {
      findDebuggerRunButton(container)!.click()
      await Promise.resolve()
    })
    await flushReact()

    // In Summary -> Recording diff, verify 3-phase and nested step badges render and navigate to Author -> Action editor
    const summary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    expect(summary).not.toBeNull()
    await act(async () => {
      summary.querySelector<HTMLButtonElement>('#debug-summary-tab-recording-diff')!.click()
    })
    await flushReact()

    const diffStepBadges = Array.from(summary.querySelectorAll<HTMLButtonElement>('[aria-label="Recording diff steps"] .correlation-step-badge'))
    expect(diffStepBadges.map(btn => btn.textContent?.trim())).toEqual(['Init #1', '#1 · Request 2'])
    await act(async () => {
      diffStepBadges[1]!.click()
    })
    await flushReact()
    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('actions[0].params.requests[1]')

    // Return to Debug -> Summary -> Transactions waterfall, select Confirm draft (requests[1]) and click Inspect to open RequestResponseInspector on event 1
    await act(async () => {
      findOpenDebuggerButton(container)!.click()
    })
    await flushReact()
    await act(async () => {
      findCenterTab(container, 'Summary')!.click()
    })
    await flushReact()

    const summaryAfterNav = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    expect(summaryAfterNav).not.toBeNull()
    await act(async () => {
      summaryAfterNav.querySelector<HTMLButtonElement>('#debug-summary-tab-transactions')!.click()
    })
    await flushReact()

    const waterfallConfirmRow = Array.from(summaryAfterNav.querySelectorAll<HTMLElement>('[role="row"], .wf-row'))
      .find(el => el.textContent?.includes('Confirm draft'))!
    expect(waterfallConfirmRow).toBeDefined()
    await act(async () => { waterfallConfirmRow.click() })
    await flushReact()

    const inspectConfirmBtn = summaryAfterNav.querySelector<HTMLButtonElement>('#debug-summary-panel-transactions button[aria-label="Inspect Confirm draft"]')!
    expect(inspectConfirmBtn).not.toBeNull()
    await act(async () => { inspectConfirmBtn.click() })
    await flushReact()

    // Switch RequestResponseInspector to the Correlation sub-tab where ExtractorTester is rendered
    await vi.waitFor(() => {
      expect(inspectorTab(container, 'Correlation')).toBeDefined()
    })
    await openInspectorTab(container, 'Correlation')
    await flushReact()

    // Use ExtractorTester inside RequestResponseInspector to add an extractor to Confirm draft (requests[1])
    const expInput = container.querySelector<HTMLInputElement>('.extractor-tester .extractor-tester-expression')!
    expect(expInput).not.toBeNull()
    await act(async () => {
      changeInputValue(expInput, '"orderId":"([^"]+)"')
    })
    await flushReact()

    const varNameInput = container.querySelector<HTMLInputElement>('.extractor-tester input[placeholder="extracted_value"]')!
    expect(varNameInput).not.toBeNull()
    await act(async () => {
      changeInputValue(varNameInput, 'order_id')
    })
    await flushReact()

    const addExtBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.extractor-tester button'))
      .find(btn => btn.textContent?.includes('Add as extractor'))!
    expect(addExtBtn).toBeDefined()
    expect(addExtBtn.disabled).toBe(false)
    await act(async () => {
      addExtBtn.click()
    })
    await flushReact()

    expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Added extractor "order_id" on Confirm draft.')

    await act(async () => {
      addExtBtn.click()
    })
    await flushReact()

    expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Kept existing extractor "order_id" on Confirm draft.')
  })

  it('normalizes transaction steps[i] and control_try try[i]/catch[i] paths when navigating and adding extractors from RecordingDiffPanel', async () => {
    const txnTryScript: ScriptDefinition = {
      name: 'Txn_Try_Script',
      version: '1.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [
        {
          name: 'Checkout Transaction',
          type: 'transaction',
          target: '',
          control: {
            steps: [
              { name: 'Issue csrf', type: 'request', method: 'GET', target: '/csrf' },
            ],
          },
        },
        {
          name: 'Try Submit',
          type: 'control_try',
          target: '',
          control: {
            steps: [
              { name: 'Submit order', type: 'request', method: 'POST', target: '/submit', headers: { 'X-Csrf': '{{var.csrf_token}}' } },
            ],
            catch: [
              { name: 'Fallback token', type: 'request', method: 'GET', target: '/fallback' },
            ],
          } as unknown as ScriptDefinition['actions'][number]['control'],
        },
      ],
    }
    const events = [
      {
        phase: 'action',
        action_index: 0,
        step_path: ['steps[0]'],
        action_name: 'Issue csrf',
        action_type: 'request',
        method: 'GET',
        target: 'https://api.example.test/csrf',
        status_code: 200,
        success: true,
        duration_ms: 8,
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:01Z',
        snapshot: { request_url: 'https://api.example.test/csrf', response_status: 200, response_body: '{"csrf_token":"csrf-xyz"}' },
      },
      {
        phase: 'action',
        action_index: 1,
        step_path: ['try[0]'],
        action_name: 'Submit order',
        action_type: 'request',
        method: 'POST',
        target: 'https://api.example.test/submit',
        status_code: 403,
        success: false,
        duration_ms: 9,
        started_at: '2026-05-14T20:00:01Z',
        completed_at: '2026-05-14T20:00:02Z',
        snapshot: { request_url: 'https://api.example.test/submit', request_headers: { 'X-Csrf': 'csrf-xyz' }, response_status: 403 },
      },
      {
        phase: 'action',
        action_index: 1,
        step_path: ['catch[0]'],
        action_name: 'Fallback token',
        action_type: 'request',
        method: 'GET',
        target: 'https://api.example.test/fallback',
        status_code: 200,
        success: true,
        duration_ms: 7,
        started_at: '2026-05-14T20:00:02Z',
        completed_at: '2026-05-14T20:00:03Z',
        snapshot: { request_url: 'https://api.example.test/fallback', response_status: 200, response_body: '{"fallback_token":"fb-1"}' },
      },
    ]
    apiMock.startDraftScriptDebugSession.mockImplementationOnce(async (payload: { replay_session_id?: string }) => {
      const sid = payload.replay_session_id || 'debug-txn-try'
      return {
        ...debugSessionResponse(
          {
            replay_session_id: sid,
            group: 'Txn_Try_Script-debug',
            protocol: 'http',
            started_at: '2026-05-14T20:00:00Z',
            completed_at: '2026-05-14T20:00:03Z',
            success: false,
            events,
          },
          unavailableRuntimeMetadata(sid, 'failed', '3'),
        ),
        replay_session_id: sid,
        debug_session_id: sid,
      }
    })

    await act(async () => {
      root.render(<ScriptEditor initialScript={txnTryScript} projectId="project-1" />)
    })
    await flushReact()

    await act(async () => {
      findDebuggerRunButton(container)!.click()
      await Promise.resolve()
    })
    await flushReact()

    await act(async () => {
      findCenterTab(container, 'Summary')!.click()
    })
    await flushReact()

    const summary = container.querySelector<HTMLElement>('.center-tab-panel.active .debug-completion-summary')!
    await act(async () => {
      summary.querySelector<HTMLButtonElement>('#debug-summary-tab-recording-diff')!.click()
    })
    await flushReact()

    // Click "Add as extractor" on the local diff suggestion targeting #1 · Steps #1
    const addFixBtn = Array.from(summary.querySelectorAll<HTMLButtonElement>('[aria-label="Recording diff steps"] button'))
      .find(btn => btn.textContent === 'Add as extractor')!
    expect(addFixBtn).toBeDefined()
    await act(async () => {
      addFixBtn.click()
    })
    await flushReact()
    expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Added extractor "csrf_token" on Issue csrf.')

    // Click the #1 · Steps #1 step badge and verify it selects the nested step inside the transaction
    const txnStepBadge = Array.from(summary.querySelectorAll<HTMLButtonElement>('[aria-label="Recording diff steps"] .correlation-step-badge'))
      .find(btn => btn.textContent?.trim() === '#1 · Steps #1')!
    expect(txnStepBadge).toBeDefined()
    await act(async () => {
      txnStepBadge.click()
    })
    await flushReact()
    expect(container.querySelector('.editor-body')?.classList.contains('workspace-author')).toBe(true)
    expect(container.querySelector('.inspector-selection-path')?.textContent).toContain('actions[0].control.steps[0]')
  })

  it('undoes a parameter field edit from the Parameters toolbar', async () => {
    const paramScript: ScriptDefinition = {
      ...initialScript,
      parameters: [{ name: 'region', type: 'list', values: ['east'], update: 'each_iteration' }],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={paramScript} initialFocusedSection="parameter-data" />)
    })
    await flushReact()

    const undoButton = findButtonByText(container, 'Undo structural edit')
    expect(undoButton?.disabled).toBe(true)

    const cadenceSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Update cadence for region"]')!
    const selectValueSetter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      selectValueSetter?.call(cadenceSelect, 'once')
      cadenceSelect.dispatchEvent(new Event('input', { bubbles: true }))
      cadenceSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushReact()

    expect(cadenceSelect.value).toBe('once')
    expect(findButtonByText(container, 'Undo structural edit')?.disabled).toBe(false)

    await act(async () => {
      findButtonByText(container, 'Undo structural edit')?.click()
    })
    await flushReact()
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Update cadence for region"]')?.value).toBe('each_iteration')
  })

  it('deletes an unreferenced parameter and restores it with undo', async () => {
    const paramScript: ScriptDefinition = {
      ...initialScript,
      parameters: [
        { name: 'spare', type: 'uuid' },
        { name: 'keep', type: 'uuid' },
      ],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={paramScript} initialFocusedSection="parameter-data" />)
    })
    await flushReact()

    await act(async () => {
      findButtonByText(container, 'Delete parameter')?.click()
    })
    await flushReact()

    expect(document.body.querySelector('[role="alertdialog"]')).toBeNull()
    expect(container.querySelector('.parameter-workspace-nav')?.textContent).not.toContain('spare')
    expect(container.querySelector('.editor-toast.success')?.textContent).toContain('Deleted parameter spare.')

    await act(async () => {
      findButtonByText(container, 'Undo structural edit')?.click()
    })
    await flushReact()
    expect(container.querySelector('.parameter-workspace-nav')?.textContent).toContain('spare')
  })

  it('asks before deleting a referenced parameter', async () => {
    const paramScript: ScriptDefinition = {
      ...initialScript,
      actions: [{ ...initialScript.actions[0], target: '/x?u={{param.user}}' }],
      parameters: [{ name: 'user', type: 'list', values: ['a'] }],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={paramScript} initialFocusedSection="parameter-data" />)
    })
    await flushReact()

    await act(async () => {
      findButtonByText(container, 'Delete parameter')?.click()
    })
    await flushReact()

    const alertDialog = document.body.querySelector('[role="alertdialog"]')!
    expect(alertDialog.textContent).toContain('Delete parameter?')
    expect(alertDialog.textContent).toContain('step field')
    expect(alertDialog.textContent).toContain('actions[0].target')

    await act(async () => {
      findButtonByText(alertDialog, 'Cancel')?.click()
    })
    await flushReact()
    expect(container.querySelector('.parameter-workspace-nav')?.textContent).toContain('user')

    await act(async () => {
      findButtonByText(container, 'Delete parameter')?.click()
    })
    await flushReact()
    const confirmDialog = document.body.querySelector('[role="alertdialog"]')!
    await act(async () => {
      findButtonByText(confirmDialog, 'Delete parameter')?.click()
    })
    await flushReact()
    expect(container.querySelector('.parameter-workspace-nav')?.textContent).not.toContain('user')
  })

  it('deletes a dataset from the Datasets view', async () => {
    const datasetScript: ScriptDefinition = {
      ...initialScript,
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, inline_data: 'name\na' },
      ],
      parameters: [{ name: 'user', type: 'file', data_source: 'users', column: 'name' }],
    }
    await act(async () => {
      root.render(<ScriptEditor initialScript={datasetScript} initialFocusedSection="parameter-data" />)
    })
    await flushReact()

    await act(async () => {
      container.querySelector<HTMLButtonElement>('nav[aria-label="Dataset selection"] button')?.click()
    })
    await flushReact()

    await act(async () => {
      findButtonByText(container, 'Delete dataset')?.click()
    })
    await flushReact()

    const confirmDialog = document.body.querySelector('[role="alertdialog"]')!
    expect(confirmDialog.textContent).toContain('1 parameter (user)')
    await act(async () => {
      findButtonByText(confirmDialog, 'Delete dataset')?.click()
    })
    await flushReact()

    expect(container.querySelectorAll('nav[aria-label="Dataset selection"] button')).toHaveLength(0)
    expect(container.textContent).toContain('No datasets yet.')
  })

  it('labels Runtime Settings as author settings in Author', async () => {
    await act(async () => {
      root.render(<ScriptEditor initialScript={initialScript} initialWorkspace="author" />)
    })
    await flushReact()
    expect(container.querySelector('[data-testid="runtime-settings-editor"]')?.getAttribute('data-runtime-editor-mode')).toBe('author')
    expect(container.querySelector('select[aria-label="Runtime preview context"]')).toBeNull()
  })

  it('labels Runtime settings as read-only script defaults with debug context in Debug', async () => {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} projectId="project-1" initialWorkspace="debug" />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()
    expect(container.querySelector('[data-testid="debug-runtime-workspace"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="debug-runtime-view-effective"]')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('[data-testid="debug-single-vuser-contract"]')?.textContent).toContain('1 VUser')
  })

  it('opens a parameter in Author from the Debug outline', async () => {
    const parameterizedScript: ScriptDefinition = {
      ...initialScript,
      actions: [{ ...initialScript.actions[0], body: '{"username":"{{param.session_id}}","session":"{{param.session_id}}"}' }],
    }
    await act(async () => { root.render(<ScriptEditor initialScript={parameterizedScript} />) })
    await act(async () => {
      findOpenDebuggerButton(container)?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })

    const debugRail = container.querySelector('.debugger-rail')!
    const parameters = debugRail.querySelector('details.debug-outline-parameters')!
    const sessionId = Array.from(parameters.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('session_id'))!
    await act(async () => { sessionId.click() })

    const editButton = Array.from(parameters.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Edit in Author')!
    await act(async () => { editButton.click() })
    await flushReact()

    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.parameter-data-dialog nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('session_id')
    expect((container.querySelector('.parameter-data-dialog input[aria-label="Parameter name"]') as HTMLInputElement | null)?.value).toBe('session_id')
  })

  it('opens a dataset from an imported source review in the Datasets section', async () => {
    await act(async () => {
      root.render(
        <ScriptEditor
          initialScript={{
            ...initialScript,
            data_sources: [
              { name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'id,username\n1,ada\n', first_row_header: true },
            ],
          }}
          initialFocusedDataSourceName="users"
        />,
      )
    })
    await flushReact()

    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('nav[aria-label="Dataset selection"] button[aria-current="true"]')?.textContent).toContain('users')
    expect(container.querySelector('section[aria-label="Dataset users"]')).not.toBeNull()
  })

  it('makes the DSL tab read-only in Debug and returns to it in Author', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await act(async () => { findCenterTab(container, 'DSL')?.click() })
    await flushReact()

    expect(container.querySelector('.center-tab-panel.active .debug-readonly-banner')).not.toBeNull()
    expect(findButtonByText(container, 'Edit JSON')).toBeUndefined()

    const banner = container.querySelector('.center-tab-panel.active .debug-readonly-banner')!
    await act(async () => { findButtonByText(banner, 'Edit in Author')?.click() })
    await flushReact()

    expect(modeChip('Author').classList.contains('active')).toBe(true)
    expect(findCenterTab(container, 'DSL')?.getAttribute('aria-selected')).toBe('true')
    expect(findButtonByText(container, 'Edit JSON')).toBeDefined()
  })

  it('keeps the saved draft unchanged from the Data and parameters tab in Debug', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor
            initialScript={{
              ...initialScript,
              data_sources: [
                { name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'username\nalice\n', first_row_header: true },
              ],
            }}
          />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
    await flushReact()

    expect(container.querySelector('.center-tab-panel.active .debug-readonly-banner')).toBeNull()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('nav[aria-label="Dataset selection"] button')?.click()
    })
    await flushReact()

    const datasetTable = () => container.querySelector('section[aria-label="Dataset users"] table tbody')
    expect(datasetTable()?.querySelector('input.data-grid-input')).toBeNull()
    expect(datasetTable()?.textContent).toContain('alice')

    const toolbar = container.querySelector('.center-tab-panel.active .parameter-workspace-toolbar')!
    await act(async () => { findButtonByText(toolbar, 'Edit in Author')?.click() })
    await flushReact()

    expect(modeChip('Author').classList.contains('active')).toBe(true)
    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('nav[aria-label="Dataset selection"] button[aria-current="true"]')?.textContent).toContain('users')
    expect(datasetTable()?.querySelector('input.data-grid-input')).not.toBeNull()
  })

  it('shows Runtime settings read-only in Debug with a way back to Author', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await act(async () => { findCenterTab(container, 'Runtime settings')?.click() })
    await flushReact()

    expect(container.querySelector('.center-tab-panel.active [data-testid="debug-runtime-workspace"]')).not.toBeNull()
    await act(async () => { container.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-view-defaults"]')?.click() })
    await flushReact()
    expect(container.querySelector<HTMLElement>('.runtime-settings-detail fieldset.runtime-readonly-fieldset')).not.toBeNull()
    const baseUrlInput = container.querySelector<HTMLInputElement>('.runtime-settings-detail input')
    expect(baseUrlInput?.matches(':disabled')).toBe(true)

    const editInAuthorBtn = container.querySelector<HTMLButtonElement>('[data-testid="debug-runtime-edit-author"]')!
    await act(async () => { editInAuthorBtn.click() })
    await flushReact()

    expect(modeChip('Author').classList.contains('active')).toBe(true)
    expect(findCenterTab(container, 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.runtime-settings-detail fieldset.runtime-readonly-fieldset')).toBeNull()
    expect(container.querySelector('[data-testid="runtime-settings-canonical-group-target_identity"]')?.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('[data-active-canonical-group="target_identity"]')).not.toBeNull()
  })

  it('keeps Debug on its current document when a parameter is chosen in the outline', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    const parameterizedScript: ScriptDefinition = {
      ...initialScript,
      actions: [{ ...initialScript.actions[0], body: '{"session":"{{param.session_id}}"}' }],
    }
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={parameterizedScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await flushReact()

    const activeTabBefore = Array.from(container.querySelectorAll<HTMLButtonElement>('.center-tab-button'))
      .find(tab => tab.getAttribute('aria-selected') === 'true')?.textContent?.trim()
    expect(activeTabBefore).toBeTruthy()

    const sessionId = Array.from(container.querySelectorAll<HTMLButtonElement>('.debug-outline-parameters button'))
      .find(button => button.textContent?.startsWith('session_id'))!
    await act(async () => { sessionId.click() })
    await flushReact()

    expect(findCenterTab(container, activeTabBefore!)?.getAttribute('aria-selected')).toBe('true')
    const inspector = container.querySelector<HTMLElement>('section[aria-label="Debug parameter session_id"]')!
    expect(inspector).not.toBeNull()

    await act(async () => { findButtonByText(inspector, 'Edit definition in Author')!.click() })
    await flushReact()

    expect(modeChip('Author').classList.contains('active')).toBe(true)
    expect(findCenterTab(container, 'Data and parameters')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('nav[aria-label="Parameter selection"] button[aria-current="true"]')?.textContent).toContain('session_id')
  })

  it('omits the redundant debug read-only banner above Data and parameters while keeping toolbar Edit in Author and session-bar Debug options', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={initialScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
    await flushReact()

    const activePanel = container.querySelector('.center-tab-panel.active')!
    expect(activePanel.querySelector('.debug-readonly-banner')).toBeNull()
    expect(activePanel.textContent).not.toContain('Editing is off while debugging. Switch to Author to change the script.')
    expect(activePanel.textContent).not.toContain('Parameters cannot be overridden for a session')
    expect(activePanel.textContent).not.toContain('Open Debug options')
    expect(findButtonByText(activePanel.querySelector('.parameter-workspace-toolbar')!, 'Edit in Author')).toBeDefined()

    const debugOptionsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.startsWith('Debug options'),
    )!
    await act(async () => { debugOptionsBtn.click() })
    await flushReact()

    expect(debugOptionsBtn.getAttribute('aria-expanded')).toBe('true')
    const heading = Array.from(container.querySelectorAll('h3')).find(h => h.textContent === 'Session variables')
    expect(heading).toBeDefined()
  })

  it('pastes a block into a dataset as one undoable change', async () => {
    const pastedScript: ScriptDefinition = {
      ...initialScript,
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          strategy: 'sequential',
          first_row_header: true,
          inline_data: 'username,role\nalice,viewer\nbob,editor',
        },
      ],
    }
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={pastedScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
    await flushReact()
    await act(async () => {
      container.querySelector<HTMLButtonElement>('nav[aria-label="Dataset selection"] button')?.click()
    })
    await flushReact()

    const firstCell = container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')!
    expect(firstCell.value).toBe('alice')

    const pasteEvent = new Event('paste', { bubbles: true, cancelable: true }) as Event & {
      clipboardData: { getData: (type: string) => string }
    }
    pasteEvent.clipboardData = {
      getData: type => (type === 'text/plain' || type === 'text' ? 'carol\tadmin\ndave\toperator\neve\tguest' : ''),
    }
    await act(async () => {
      firstCell.dispatchEvent(pasteEvent)
    })
    await flushReact()

    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')?.value).toBe('carol')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, role for users"]')?.value).toBe('admin')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 3, username for users"]')?.value).toBe('eve')

    const undoButton = findButtonByText(container.querySelector('section[aria-label="Dataset users"]') || container, 'Undo')!
    await act(async () => { undoButton.click() })
    await flushReact()

    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 1, username for users"]')?.value).toBe('alice')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Row 2, role for users"]')?.value).toBe('editor')
    expect(container.querySelector('input[aria-label="Row 3, username for users"]')).toBeNull()
  })

  it('preserves unreviewed raw dataset drafts and parameter detail sub-tab across Author and Debug switches', async () => {
    const modeChip = (label: string) =>
      Array.from(container.querySelectorAll<HTMLElement>('[data-testid="topbar-contribution"] .mode-chip')).find(
        chip => chip.textContent?.trim() === label,
      )!
    const draftScript: ScriptDefinition = {
      ...initialScript,
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' },
      ],
      parameters: [
        { name: 'user', type: 'file', data_source: 'users', column: 'username' },
      ],
    }
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptEditor initialScript={draftScript} />
        </TopbarContributionProvider>,
      )
    })
    await flushReact()

    await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
    await flushReact()

    const dataSubTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent?.trim() === 'Data',
    )!
    await act(async () => { dataSubTab.click() })
    await flushReact()

    const rawToggle = findButtonByText(container.querySelector('.center-tab-panel.active') || container, 'Raw mode')!
    await act(async () => { rawToggle.click() })
    await flushReact()

    const rawTextarea = container.querySelector<HTMLTextAreaElement>('.center-tab-panel.active textarea[aria-label="Raw data for users"]')!
    await act(async () => {
      changeTextareaValue(rawTextarea, 'username\nalice\nbob')
    })
    await flushReact()

    await act(async () => { modeChip('Debug').click() })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    await act(async () => { modeChip('Author').click() })
    await act(async () => {
      await vi.dynamicImportSettled()
      await Promise.resolve()
      await new Promise(resolve => setTimeout(resolve, 0))
    })

    const activePanel = container.querySelector('.center-tab-panel.active')!
    const restoredTab = Array.from(activePanel.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(
      tab => tab.textContent?.trim() === 'Data',
    )
    expect(restoredTab?.getAttribute('aria-selected')).toBe('true')
    expect(activePanel.querySelector<HTMLTextAreaElement>('textarea[aria-label="Raw data for users"]')?.value).toBe('username\nalice\nbob')
  })

  it('adds Help and Agent companion tabs across Author Action editor, DSL, and Data and parameters while preserving readiness proxy and shared chat', async () => {
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'GET',
          protocols: ['http'],
          summary: 'Sends an HTTP GET request to a target endpoint.',
          fields: [{ name: 'target', label: 'Target URL', required: true, kind: 'string', doc: 'Destination URL path or full URI.' }],
        },
        {
          type: 'POST',
          protocols: ['http'],
          summary: 'Sends an HTTP POST request with a payload body.',
          fields: [
            { name: 'target', label: 'Target URL', required: true, kind: 'string', doc: 'Destination endpoint.' },
            { name: 'body', label: 'Request body', kind: 'string', doc: 'Serialized payload text or template.' },
          ],
        },
      ],
    })

    const multiTabScript: ScriptDefinition = {
      ...initialScript,
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, columns: ['username'], inline_data: 'username\nalice' },
      ],
      parameters: [
        { name: 'session_id', type: 'file', data_source: 'users', column: 'username', update: 'each_occurrence', selection: 'unique' },
      ],
      actions: [
        {
          name: 'SubmitOrder',
          type: 'http_request',
          method: 'POST',
          target: 'https://checkout.internal/api/orders',
          headers: { 'Content-Type': 'application/json' },
          body: '{"id":"{{param.session_id}}"}',
          extractors: [],
          assertions: [{ type: 'status_code', expected: 201 }],
        },
      ],
    }

    try {
      // Unselected Action editor (`actions: []`) shows Insights | Help | Agent and keeps readiness proxy mounted.
      await act(async () => {
        root.render(<ScriptEditor scriptId="script-e2-empty" projectId="project-1" initialScript={{ ...multiTabScript, actions: [] }} />)
      })
      await flushReact()
      expect(
        Array.from(container.querySelectorAll('#script-details-panel .side-pane-header [role="tab"]')).map(tab => tab.textContent?.trim()),
      ).toEqual(['Insights', 'Help', 'Agent'])
      const emptyHelpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
        .find(tab => tab.textContent?.trim() === 'Help')!
      await act(async () => { emptyHelpTab.click() })
      await act(async () => {
        await vi.dynamicImportSettled()
        await Promise.resolve()
      })
      expect(container.querySelector('.script-readiness-proxy')).not.toBeNull()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('Action editor')

      // Script with an action auto-selects step 0: Context | Help | Agent and resolves HTTP method catalog fallback.
      await act(async () => {
        root.render(<ScriptEditor scriptId="script-e2" projectId="project-1" initialScript={multiTabScript} />)
      })
      await flushReact()

      expect(
        Array.from(container.querySelectorAll('#script-details-panel .side-pane-header [role="tab"]')).map(tab => tab.textContent?.trim()),
      ).toEqual(['Context', 'Help', 'Agent'])

      const helpTab = Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
        .find(tab => tab.textContent?.trim() === 'Help')!
      await act(async () => { helpTab.click() })
      await act(async () => {
        await vi.dynamicImportSettled()
        await Promise.resolve()
      })

      expect(container.querySelector('.script-readiness-proxy')).not.toBeNull()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('Sends an HTTP POST request with a payload body.')

      // Switch to DSL: header appends Help | Agent and outline step selection preserves Help instead of snapping to Details.
      await act(async () => { findCenterTab(container, 'DSL')?.click() })
      await flushReact()
      const dslTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel .side-pane-header [role="tab"]'))
      expect(dslTabs.map(tab => tab.textContent?.trim())).toEqual(['Insights', 'Parameters', 'Details', 'Help', 'Agent'])

      await act(async () => {
        dslTabs.find(tab => tab.textContent?.trim() === 'Help')?.click()
      })
      await flushReact()
      await act(async () => {
        container.querySelector<HTMLElement>('.action-item')?.click()
      })
      await flushReact()
      const dslTabsAfterStep = Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel .side-pane-header [role="tab"]'))
      expect(dslTabsAfterStep.find(tab => tab.textContent?.trim() === 'Help')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('.script-readiness-proxy')).not.toBeNull()

      // Switch to Data and parameters: right rail stays open with selected parameter cadence help and Ask agent handoff.
      await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
      await flushReact()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
          .find(tab => tab.textContent?.trim() === 'Help')?.click()
      })
      await flushReact()

      // Select the parameter in the Data workspace parameter navigator or right rail Parameters first, then inspect Help.
      const paramButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.parameter-workspace-nav button'))
      const sessionParamBtn = paramButtons.find(button => button.textContent?.includes('session_id'))
      await act(async () => { sessionParamBtn?.click() })
      await flushReact()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('Every template reference')

      // Click Ask agent -> switches to Agent tab with seeded prompt and sends non-runtime Author page_context.
      aiAgentApiMock.sendAIAgentChat.mockResolvedValueOnce({
        reply: 'Use each_occurrence when every template read needs a new token.',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
        usage: { total_tokens: 72 },
      })
      await act(async () => {
        container.querySelector<HTMLButtonElement>('[data-testid="contextual-help-ask-agent"]')?.click()
      })
      await act(async () => {
        await vi.dynamicImportSettled()
        await Promise.resolve()
      })
      const composer = container.querySelector<HTMLTextAreaElement>('#script-details-panel textarea[aria-label="Ask the AI agent"]')!
      expect(composer).toBeTruthy()
      expect(composer.value).toContain('session_id')
      expect(container.querySelector('#script-details-panel')?.textContent).toContain('Script structure & selected item · credentials and hostnames removed')

      await act(async () => {
        container.querySelector<HTMLFormElement>('#script-details-panel form.runtime-agent-composer')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      await flushReact()

      expect(aiAgentApiMock.sendAIAgentChat).toHaveBeenCalledTimes(1)
      expect(aiAgentApiMock.sendAIAgentChat.mock.calls[0][0].page_context).toMatchObject({
        workspace: 'author',
        active_tab: 'parameter-data',
        selected_parameter: 'session_id',
        data_section: 'parameters',
      })
      expect(container.querySelector('[data-testid="runtime-agent-transcript"]')?.textContent).toContain(
        'Use each_occurrence when every template read needs a new token.',
      )

      // Switching to Datasets in Data and parameters updates Help from Parameter to Dataset instead of showing stale parameter help.
      const datasetsSectionBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Datasets'))
      await act(async () => { datasetsSectionBtn?.click() })
      await flushReact()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
          .find(tab => tab.textContent?.trim() === 'Help')?.click()
      })
      await flushReact()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('users')
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).not.toContain('Every template reference')

      // Switching to Action editor -> Agent preserves the shared conversation across Author tabs.
      await act(async () => { findCenterTab(container, 'Action editor')?.click() })
      await flushReact()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
          .find(tab => tab.textContent?.trim() === 'Agent')?.click()
      })
      await flushReact()
      expect(container.querySelector('[data-testid="runtime-agent-transcript"]')?.textContent).toContain(
        'Use each_occurrence when every template read needs a new token.',
      )

      // Dirty raw DSL edits block Apply to draft on proposals so raw JSON edits and config changes never diverge silently.
      await act(async () => { findCenterTab(container, 'DSL')?.click() })
      await flushReact()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
          .find(tab => tab.textContent?.trim() === 'Agent')?.click()
      })
      await flushReact()
      aiAgentApiMock.sendAIAgentChat.mockResolvedValueOnce({
        reply: 'Propose minimum TLS 1.3.',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
        proposals: [
          {
            path: 'config.http.tls.min_version',
            label: 'Minimum TLS version',
            baseline_value: '1.2',
            proposed_value: '1.3',
            reason: 'Prefer TLS 1.3.',
          },
        ],
      })
      const editFullJsonBtn = findButtonByText(container, 'Edit in Full Script JSON')
      await act(async () => { editFullJsonBtn?.click() })
      await flushReact()
      const dslTextarea = container.querySelector<HTMLTextAreaElement>('[data-testid="codemirror-mock"]')
      const dslAgentComposer = container.querySelector<HTMLTextAreaElement>('#script-details-panel textarea[aria-label="Ask the AI agent"]')!
      await act(async () => {
        changeTextareaValue(dslAgentComposer, 'Check TLS')
      })
      await act(async () => {
        container.querySelector<HTMLFormElement>('#script-details-panel form.runtime-agent-composer')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      await flushReact()
      expect(dslTextarea).toBeTruthy()
      await act(async () => {
        changeTextareaValue(dslTextarea!, `${dslTextarea!.value} `)
      })
      await flushReact()
      expect(container.querySelector('[data-testid="runtime-agent-proposal-blocked"]')?.textContent).toContain(
        'Apply or reset your DSL changes',
      )

      // Parameterless script with dataset respects explicit Parameters (0) click and keeps dataset toolbar actions aligned when auto-resolved to datasets.
      const datasetOnlyScript: ScriptDefinition = {
        ...initialScript,
        parameters: [],
        data_sources: [
          { name: 'accounts', type: 'csv', strategy: 'sequential', first_row_header: true, columns: [], inline_data: 'email\na@b.com' },
        ],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            source_script_name: 'accounts.usr',
            preserved: {
              parameter_files: ['Accounts.prm'],
              parameter_file_sections: {
                'Accounts.prm': {
                  AccountEmail: {
                    Type: 'File',
                    Table: 'accounts.csv',
                    ColumnName: 'email',
                  },
                },
              },
            },
          },
        },
      }
      await act(async () => {
        root.render(<ScriptEditor scriptId="script-dataset-only" projectId="project-1" initialScript={datasetOnlyScript} />)
      })
      await flushReact()
      await act(async () => { findCenterTab(container, 'Data and parameters')?.click() })
      await flushReact()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
          .find(tab => tab.textContent?.trim() === 'Help')?.click()
      })
      await flushReact()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('accounts')
      expect(findButtonByText(container, 'Imported parameter files (1)')).toBeTruthy()

      const paramsZeroBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Data workspace section"] button'))
        .find(button => button.textContent?.startsWith('Parameters (0)'))
      await act(async () => { paramsZeroBtn?.click() })
      await flushReact()
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).toContain('Data and parameters')
      expect(container.querySelector('[data-testid="contextual-help-card"]')?.textContent).not.toContain('{{data.accounts.<column>}}')
    } finally {
      setCachedDslActionCatalog(null)
    }
  })

  it('wires Debug Help | Agent companion tabs, replay diagnosis help, shared Author->Debug chat, and Apply to session without dirtying draft', async () => {
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'GET',
          protocols: ['http'],
          summary: 'Sends an HTTP GET request to a target endpoint.',
          fields: [{ name: 'target', label: 'Target URL', required: true, kind: 'string', doc: 'Destination URL path or full URI.' }],
        },
      ],
    })

    const debugScript: ScriptDefinition = {
      ...initialScript,
      actions: [
        { name: 'Login', type: 'GET', target: '/login' },
        { name: 'Get Products', type: 'GET', target: '/api/products' },
      ],
    }

    const okStep = {
      phase: 'action',
      action_index: 0,
      action_name: 'Login',
      action_type: 'GET',
      method: 'GET',
      target: '/login',
      status_code: 200,
      success: true,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      duration_ms: 4,
      snapshot: { request_url: '/login', response_status: 200, response_body: '{"ok":true}' },
    }
    const failedStep = {
      phase: 'action',
      action_index: 1,
      action_name: 'Get Products',
      action_type: 'GET',
      method: 'GET',
      target: '/api/products',
      status_code: 403,
      success: false,
      error_message: 'CSRF token rejected',
      started_at: '2026-05-14T20:00:01Z',
      completed_at: '2026-05-14T20:00:02Z',
      duration_ms: 12.7,
      diagnosis: {
        category: 'correlation',
        severity: 'error',
        cause: 'A rotated token was replayed.',
        evidence: 'csrf differs from the recording',
        action: 'Add an extractor.',
        unresolved_variables: ['csrf_token'],
      },
      snapshot: { request_url: '/api/products', response_status: 403, response_body: '{"error":"csrf"}' },
    }

    aiAgentApiMock.sendAIAgentChat
      .mockResolvedValueOnce({
        reply: 'Check CSRF extractor and TLS minimum version.',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
        proposals: [
          {
            path: 'config.http.tls.min_version',
            label: 'Minimum TLS version',
            baseline_value: '1.2',
            proposed_value: '1.3',
            reason: 'Enforce TLS 1.3.',
          },
        ],
      })
      .mockResolvedValueOnce({
        reply: 'Unresolved csrf_token caused the 403 response.',
        provider: 'openai_compatible',
        model: 'gpt-4o-mini',
        proposals: [],
      })

    try {
      const flushLazyModules = async () => {
        await act(async () => {
          await vi.dynamicImportSettled()
        })
        await flushReact()
      }

      await act(async () => {
        root.render(<ScriptEditor scriptId="script-1" projectId="project-1" initialScript={debugScript} />)
      })
      await flushReact()

      // Switch to Author, send an Agent message, verify shared history persists into Debug.
      const authorModeBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Script workspace"] button'))
        .find(button => button.textContent?.trim() === 'Author')!
      await act(async () => { authorModeBtn.click() })
      await flushLazyModules()
      const authorAgentTab = Array.from(container.querySelectorAll<HTMLButtonElement>('#script-details-panel [role="tab"]'))
        .find(tab => tab.textContent?.trim() === 'Agent')!
      await act(async () => { authorAgentTab.click() })
      await flushLazyModules()

      const authorComposer = container.querySelector<HTMLTextAreaElement>('#script-details-panel textarea[aria-label="Ask the AI agent"]')!
      await act(async () => { changeTextareaValue(authorComposer, 'Check Author setup') })
      await act(async () => {
        container.querySelector<HTMLFormElement>('#script-details-panel form.runtime-agent-composer')
          ?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      await flushReact()
      expect(container.querySelector('#script-details-panel [data-testid="runtime-agent-transcript"]')?.textContent).toContain(
        'Check CSRF extractor and TLS minimum version.',
      )

      // Enter Debug: check pre-replay Help shows selected step catalog doc, then run replay with correlation failure on step 1.
      apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'http',
        started_at: '2026-05-14T20:00:00Z',
        completed_at: '2026-05-14T20:00:02Z',
        success: false,
        error: 'CSRF token rejected',
        events: [okStep, failedStep],
      }))
      await act(async () => { findOpenDebuggerButton(container)?.click() })
      await flushLazyModules()

      const debugRailTabs = Array.from(container.querySelectorAll('.debugger-center-tablist [role="tab"]')).map(tab => tab.textContent?.trim())
      expect(debugRailTabs).toEqual(['Variables', 'Run configuration', 'Help', 'Agent'])

      const debugHelpTab = container.querySelector<HTMLButtonElement>('#debug-companion-tab-help')!
      await act(async () => { debugHelpTab.click() })
      await flushLazyModules()
      const debugPanel = container.querySelector('#debug-detail-panel')!
      expect(debugPanel.textContent).toContain('Sends an HTTP GET request to a target endpoint.')

      await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
      await flushReact()
      await returnToDebugger(container)
      await act(async () => { debugOutlineRow(container, 'Get Products')!.click() })
      await flushReact()

      expect(debugPanel.querySelector('[data-testid="contextual-help-diagnosis"]')?.textContent).toContain('A rotated token was replayed.')
      expect(debugPanel.querySelector('[data-testid="contextual-help-diagnosis"]')?.textContent).toContain('{{var.csrf_token}}')

      // Switching replay step preserves active Help tab instead of snapping back to Variables.
      await act(async () => { debugOutlineRow(container, 'Login')!.click() })
      await flushReact()
      expect(container.querySelector('#debug-companion-tab-help')?.getAttribute('aria-selected')).toBe('true')
      expect(debugPanel.textContent).toContain('Sends an HTTP GET request to a target endpoint.')

      // Return to failing step, hand off via Ask agent -> shared Author conversation + Debug context sent.
      await act(async () => { debugOutlineRow(container, 'Get Products')!.click() })
      await flushReact()
      const askAgentBtn = debugPanel.querySelector<HTMLButtonElement>('[data-testid="contextual-help-ask-agent"]')!
      await act(async () => { askAgentBtn.click() })
      await flushLazyModules()

      expect(container.querySelector('#debug-companion-tab-agent')?.getAttribute('aria-selected')).toBe('true')
      expect(debugPanel.querySelector('[data-testid="runtime-agent-transcript"]')?.textContent).toContain(
        'Check CSRF extractor and TLS minimum version.',
      )
      await act(async () => {
        debugPanel.querySelector<HTMLFormElement>('form.runtime-agent-composer')
          ?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      })
      await flushReact()

      expect(aiAgentApiMock.sendAIAgentChat).toHaveBeenCalledTimes(2)
      expect(aiAgentApiMock.sendAIAgentChat.mock.calls[1][0].page_context).toMatchObject({
        workspace: 'debug',
        debug_context: {
          diagnosis_category: 'correlation',
          duration_ms: 13,
          unresolved_variables: ['csrf_token'],
        },
      })

      // Apply to session updates session overrides cleanly without dirtying the script draft.
      const tlsProposalCard = debugPanel.querySelector('[data-proposal-path="config.http.tls.min_version"]')!
      const applySessionBtn = Array.from(tlsProposalCard.querySelectorAll('button')).find(b => b.textContent === 'Apply to session')!
      await act(async () => { applySessionBtn.click() })
      await flushReact()
      expect(tlsProposalCard.querySelector('[data-testid="runtime-agent-proposal-applied"]')?.textContent).toBe('Applied to session')

      // Next debug run carries the applied session override and omits script body because draft remained clean.
      apiMock.startScriptDebugSession.mockResolvedValueOnce(debugSessionResponse({
        group: 'Checkout Flow-debug',
        protocol: 'http',
        started_at: '2026-05-14T20:00:05Z',
        completed_at: '2026-05-14T20:00:06Z',
        success: true,
        events: [okStep],
      }))
      await act(async () => { findDebuggerRunButton(container)!.click(); await Promise.resolve() })
      await flushReact()
      const nextDebugReq = apiMock.startScriptDebugSession.mock.calls[1][1]
      expect(nextDebugReq).not.toHaveProperty('script')
      expect(nextDebugReq.runtime_overrides?.http?.tls?.min_version).toBe('1.3')

      // Switch to Debug -> Runtime settings: Run configuration hides, Variables | Help | Agent remain, field selection shows provenance.
      await returnToDebugger(container)
      await act(async () => { findCenterTab(container, 'Runtime settings')?.click() })
      await flushLazyModules()
      const debugRuntimeTabs = Array.from(container.querySelectorAll('.debugger-center-tablist [role="tab"]')).map(tab => tab.textContent?.trim())
      expect(debugRuntimeTabs).toEqual([expect.stringMatching(/Variables$/), 'Help', 'Agent'])
      expect(debugPanel.textContent).toContain('Group: Target & identity')
      expect(debugPanel.textContent).not.toContain('Group: undefined')
      expect(debugPanel.textContent).not.toContain('Group: target_identity')

      await act(async () => { container.querySelector<HTMLButtonElement>('#debug-companion-tab-help')?.click() })
      await flushLazyModules()
      const effectiveRow = container.querySelector<HTMLElement>('[data-testid="effective-override-row-http.tls.min_version"]')!
      await act(async () => { effectiveRow.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
      await flushLazyModules()
      expect(debugPanel.querySelector('[data-testid="runtime-help-provenance-chip"]')?.textContent).toBe('Session override')
      expect(debugPanel.querySelector('[data-testid="runtime-help-current-value"]')?.textContent).toBe('1.3')

      await act(async () => { container.querySelector<HTMLButtonElement>('#debug-companion-tab-agent')?.click() })
      await flushLazyModules()
      expect(debugPanel.textContent).toContain('Focus: Minimum TLS version (config.http.tls.min_version)')

      // Returning to Author confirms the script draft itself stayed unedited (Save remains disabled).
      const backToAuthorBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[aria-label="Script workspace"] button'))
        .find(button => button.textContent?.trim() === 'Author')!
      await act(async () => { backToAuthorBtn.click() })
      await flushReact()
      expect(container.querySelector<HTMLButtonElement>('.actions-sidebar button[aria-label="Save script"]')?.disabled).toBe(true)
    } finally {
      setCachedDslActionCatalog(null)
    }
  })
})
