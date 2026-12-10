// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { BrowserReplayEvent, BrowserReplayReport, ScriptDebugSession } from '../types/replay'
import type { ScriptConfig, ScriptDefinition } from '../types/scripts'
import { DEFAULT_REPLAY_OPTIONS, type ReplayOptionsState } from './scriptEditorState'
import type { DebugRunRecord } from './debuggerExperience'
import { debugOverrideCount, hasActiveLiveTableSandboxSeeds } from './scriptSidebarModel'
import { buildOutlineModel } from './scriptOutlineModel'
import { buildScriptPhaseActionRows } from './scriptEditorWorkbench'
import { useScriptReplayDebuggerController } from './useScriptReplayDebuggerController'

const { inspectorLoadState, engineDefaultsState } = vi.hoisted(() => ({
  inspectorLoadState: { failNext: false, importCount: 0 },
  // What GET /api/v1/dsl/config-defaults answers (dsl.DefaultScriptConfig).
  engineDefaultsState: { config: { base_url: '', http: { request_timeout_ms: 60000, connect_timeout_ms: 30000, tls_timeout_ms: 10000, max_conns_per_host: 100, max_redirects: 10, keep_alive: true, cookies_enabled: true, tls: { min_version: '1.2' } } } },
}))

vi.mock('./debugEngineDefaults', async importOriginal => ({
  ...(await importOriginal<typeof import('./debugEngineDefaults')>()),
  useEngineConfigDefaults: () => engineDefaultsState.config,
}))

vi.mock('./RequestResponseInspector', () => {
  inspectorLoadState.importCount += 1
  return {
    default: ({ event, onOpenDebugOptions }: { event: BrowserReplayEvent; onOpenDebugOptions?: () => void }) => {
      if (inspectorLoadState.failNext) {
        throw new Error('Failed to fetch dynamically imported module: RequestResponseInspector.js')
      }
      return (
        <div data-testid="mock-request-response-inspector">
          Loaded inspector for {event.action_name}
          {onOpenDebugOptions && (
            <button type="button" data-testid="mock-open-debug-options" onClick={onOpenDebugOptions}>
              Open debug options
            </button>
          )}
        </div>
      )
    },
  }
})

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

import { DebugNextRequest, ScriptReplayDebuggerView } from './ScriptReplayDebuggerView'

const SAMPLE_SCRIPT: ScriptDefinition = {
  version: '1.0',
  name: 'Checkout_Debug_Test',
  protocol: 'http',
  config: { base_url: 'https://api.example.test' },
  actions: [
    { name: 'Load catalog', type: 'request', method: 'GET', target: '/catalog' },
  ],
}

function Harness({
  detailHost,
  report,
  session,
  initialExpandedEvent = 0,
  canEditAction = () => true,
  onEditAction = () => {},
  canRevealInScript,
  onRevealInScript,
  activeWorkspace,
  onOpenRequestResponse,
  onOpenRuntimeSettings,
  script = SAMPLE_SCRIPT,
  onReplayOptions,
  onPromoteSessionOverrides,
  replayFailingEvent = null,
  replayFailingEventIndex = -1,
  replayVariableTimeline = [],
  selectedOutlineParameterName = null,
  selectOutlineParameter = () => {},
  onSelectDebugParameter = () => {},
  onEditParameterDefinition = () => {},
  initialReplayOptions,
  runRecord = null,
  debugVUserFilterOverride,
  initialOptions,
  readinessTone,
  readinessSummary,
}: {
  script?: ScriptDefinition
  onReplayOptions?: (options: ReplayOptionsState) => void
  onPromoteSessionOverrides?: (update: (config: ScriptConfig) => ScriptConfig) => void
  replayFailingEvent?: BrowserReplayEvent | null
  replayFailingEventIndex?: number
  replayVariableTimeline?: Array<{ key: string; name: string; action: string; index: number; previous?: string; next: string }>
  selectedOutlineParameterName?: string | null
  selectOutlineParameter?: (parameterName: string) => void
  onSelectDebugParameter?: (parameterName: string) => void
  onEditParameterDefinition?: (name: string) => void
  initialReplayOptions?: ReplayOptionsState
  runRecord?: DebugRunRecord | null
  debugVUserFilterOverride?: number | 'all' | readonly number[]
  initialOptions?: ReplayOptionsState
  readinessTone?: 'ok' | 'warn' | 'bad'
  readinessSummary?: string
  detailHost: HTMLDivElement
  report: BrowserReplayReport | null
  session: ScriptDebugSession | null
  initialExpandedEvent?: number | null
  canEditAction?: (event: BrowserReplayEvent) => boolean
  onEditAction?: (event: BrowserReplayEvent) => void
  canRevealInScript?: (event: BrowserReplayEvent) => boolean
  onRevealInScript?: (event: BrowserReplayEvent) => void
  activeWorkspace?: string
  onOpenRequestResponse?: () => void
  onOpenRuntimeSettings?: () => void
}) {
  const [expandedEvent, setExpandedEvent] = useState<number | null>(initialExpandedEvent)
  const [replayOptions, setReplayOptions] = useState<ReplayOptionsState>(initialReplayOptions ?? initialOptions ?? DEFAULT_REPLAY_OPTIONS)
  onReplayOptions?.(replayOptions)
  const [followExecution, setFollowExecution] = useState(true)
  const rows = buildScriptPhaseActionRows(script)
  const outline = buildOutlineModel(rows)
  const controller = useScriptReplayDebuggerController({
    browserReplaySession: session,
    debugActionRows: rows,
    expandedReplayEvent: expandedEvent,
    replayReport: report,
    replaying: false,
    scriptId: 'script-1',
  })
  const resolvedController = debugVUserFilterOverride !== undefined
    ? { ...controller, debugVUserFilter: debugVUserFilterOverride }
    : controller

  return (
    <ScriptReplayDebuggerView
      sessionControls={<div data-testid="session-controls">Session controls intact</div>}
      readinessPopover={<div data-testid="readiness-popover-body">Readiness details</div>}
      readinessTone={readinessTone}
      readinessSummary={readinessSummary}
      runHistory={[]}
      runRecord={runRecord}
      seedVariables={{}}
      followExecution={followExecution}
      onFollowExecution={setFollowExecution}
      onUpdateBreakpoints={async () => {}}
      actionProblemRows={[]}
      addExtractorDefinition={() => ({ status: 'applied', actionName: 'Load catalog', extractorAdded: true, extractorAvailable: true, requestRepaired: false })}
      activeWorkspace={activeWorkspace}
      onOpenRequestResponse={onOpenRequestResponse}
      onOpenRuntimeSettings={onOpenRuntimeSettings}
      replaceExtractorDefinition={() => true}
      applyReplaySuggestedLocator={() => {}}
      breakpointSummary="0 breakpoints"
      browserReplaySession={session}
      clearDebugBreakpoints={async () => {}}
      controller={resolvedController}
      copiedReplaySnapshotSection={null}
      debugActionRows={rows}
      debugOutline={outline}
      outlineSelection={null}
      outlineResetKey="script-1"
      outlineHasIssue={() => false}
      outlineShowMarkers={false}
      onOutlineShowMarkersChange={() => {}}
      debugBreakpointKeys={new Set()}
      outlineBreakpointKeys={new Set()}
      debugDetailHost={detailHost}
      debuggerWorkbench={<div data-testid="center-workbench" />}
      error=""
      expandedReplayBrowserArtifacts={{}}
      expandedReplayEvent={expandedEvent}
      exportGeneratedTextFile={async () => {}}
      handleCopyReplaySnapshotSection={async () => {}}
      handleValidateScript={async () => {}}
      isBrowserScript={false}
      jsonParseMessage=""
      canEditAction={canEditAction}
      onEditAction={onEditAction}
      canRevealInScript={canRevealInScript}
      onRevealInScript={onRevealInScript}
      onEditReplayAction={() => {}}
      onEditParameterDefinition={onEditParameterDefinition}
      onActivateDebug={() => {}}
      onSelectProblemAction={() => {}}
      problemCount={0}
      projectId="project-1"
      replayActivity={[]}
      replayFailingEvent={replayFailingEvent}
      replayFailingEventIndex={replayFailingEventIndex}
      replaying={false}
      replayOptions={replayOptions}
      replayReport={report}
      replayEditableActionsKey="key-1"
      currentEditableActionsKey="key-1"
      replayVariableDiffs={[{}]}
      replayVariableInspector={{}}
      currentRuntimeSnapshot={null}
      currentRuntimeReason=""
      canInspectRuntimeFrame={() => true}
      onInspectRuntimeFrame={() => {}}
      runtimeInspectionMode="retained"
      onRuntimeInspectionMode={() => {}}
      replayVariableTimeline={replayVariableTimeline}
      saving={false}
      script={script}
      scriptId="script-1"
      scriptLevelIssues={[]}
      selectedOutlineParameterName={selectedOutlineParameterName}
      selectOutlineParameter={selectOutlineParameter}
      onSelectDebugParameter={onSelectDebugParameter}
      parameterReferenceCounts={new Map()}
      onSelectDebugItem={() => {}}
      setBreakOnFailure={async () => {}}
      setExpandedReplayEvent={setExpandedEvent}
      setReplayOptions={setReplayOptions}
      setReplayScreenshotSelection={() => {}}
      setSequenceChildBreakpoints={async () => {}}
      toggleDebugBreakpoint={async () => {}}
      toggleReplayBrowserArtifact={() => {}}
      toggleStepPathBreakpoint={async () => {}}
      validating={false}
      warnings={[]}
      scriptHasUnsavedEdits={false}
      onPromoteSessionOverrides={onPromoteSessionOverrides}
    />
  )
}

describe('ScriptReplayDebuggerView', () => {
  let host: HTMLDivElement
  let portalHost: HTMLDivElement
  let root: Root
  const suppressChunkError = (event: ErrorEvent) => {
    if (event.error instanceof Error && event.error.message.includes('RequestResponseInspector.js')) {
      event.preventDefault()
    }
  }

  beforeEach(() => {
    inspectorLoadState.failNext = false
    host = document.createElement('div')
    portalHost = document.createElement('div')
    portalHost.setAttribute('data-testid', 'debug-detail-portal-host')
    document.body.append(host, portalHost)
    root = createRoot(host)
    window.addEventListener('error', suppressChunkError)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    window.removeEventListener('error', suppressChunkError)
    host.remove()
    portalHost.remove()
  })

  it('contains RequestResponseInspector chunk failures in LazyLoadBoundary inside createPortal and recovers on retry', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    inspectorLoadState.failNext = true

    const event: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Load catalog',
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 200,
      success: true,
      duration_ms: 18,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-1',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [event],
    }
    const session: ScriptDebugSession = {
      id: 'debug-1',
      group: report.group,
      protocol: 'http',
      status: 'completed',
      log_level: 'info',
      current_event_index: 1,
      started_at: report.started_at,
      completed_at: report.completed_at,
      events: [event],
      report,
    }

    try {
      await act(async () => {
        root.render(<Harness detailHost={portalHost} report={report} session={session} />)
      })
      for (let attempt = 0; attempt < 10 && portalHost.textContent?.includes('Loading request and response'); attempt += 1) {
        await act(async () => {
          await new Promise(resolve => setTimeout(resolve, 10))
        })
      }

      expect(inspectorLoadState.importCount).toBeGreaterThan(0)
      expect(portalHost.textContent).toContain('Request and response inspector could not be loaded.')
      expect(host.querySelector('[data-testid="session-controls"]')?.textContent).toBe('Session controls intact')
      expect(host.querySelector('.debug-session-row')).not.toBeNull()

      inspectorLoadState.failNext = false
      const retryButton = Array.from(portalHost.querySelectorAll<HTMLButtonElement>('button')).find(btn => btn.textContent === 'Reload and retry')!
      expect(retryButton).toBeDefined()
      await act(async () => {
        retryButton.click()
      })
      for (let attempt = 0; attempt < 5 && !portalHost.querySelector('[data-testid="mock-request-response-inspector"]'); attempt += 1) {
        await act(async () => {
          await new Promise(resolve => setTimeout(resolve, 10))
        })
      }
      expect(portalHost.querySelector('[data-testid="mock-request-response-inspector"]')?.textContent).toContain('Loaded inspector for Load catalog')
    } finally {
      consoleError.mockRestore()
    }
  })

  it('retains 248-char zero-space .usz identifiers in .debug-session-row DOM while CSS enforces single-line ellipsis', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const editorCss = readFileSync(`${cwd}/src/components/ScriptEditor.css`, 'utf8') as string

    expect(editorCss).toContain('.debug-session-row { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 16px; flex-shrink: 0; min-inline-size: 0; max-inline-size: 100%; overflow-x: hidden; }')
    expect(editorCss).toContain('.debug-session-row > .debug-selection-status { flex: 1 1 460px; flex-wrap: nowrap; min-inline-size: 0; max-inline-size: 100%; }')
    expect(editorCss).toContain('.debug-selection-status > span:first-child { flex: 0 1 auto; min-inline-size: 0; max-inline-size: 100%; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }')
    expect(editorCss).toContain('@container (max-width: 640px) { .debug-session-row > .debug-selection-status { flex-basis: 100%; flex-wrap: wrap; } .debug-selection-status > span:first-child { flex-basis: 100%; } }')

    const zeroSpaceUszName = `USZ_${'ZeroSpaceTransactionIdentifierSegment'.repeat(7)}`
    expect(zeroSpaceUszName.length).toBeGreaterThan(248)

    const event: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: zeroSpaceUszName,
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 200,
      success: true,
      duration_ms: 12,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-usz',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [event],
    }

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={{
            id: 'debug-usz',
            group: report.group,
            protocol: 'http',
            status: 'completed',
            log_level: 'info',
            current_event_index: 1,
            started_at: report.started_at,
            completed_at: report.completed_at,
            events: [event],
            report,
          }}
        />,
      )
    })

    const statusSpan = host.querySelector<HTMLSpanElement>('.debug-session-row .debug-selection-status > span:first-child')!
    expect(statusSpan).not.toBeNull()
    expect(statusSpan.textContent).toContain(zeroSpaceUszName)
    expect(statusSpan.getAttribute('title')).toContain(zeroSpaceUszName)
  })

  it('prefers inline values and generator types over residual data_source in DebugParameterInspector and Effective parameter inputs', async () => {
    const scriptWithResidualDataSources: ScriptDefinition = {
      ...SAMPLE_SCRIPT,
      parameters: [
        { name: 'inline_file_param', type: 'file', data_source: 'stale_users', column: 'email', values: ['a@example.test'] },
        { name: 'gen_param', type: 'random_string', data_source: 'stale_users', column: 'token', values: ['ignored_stale_val'], length: 8 },
        { name: 'blank_host_param', type: 'host', values: ['', '   '] },
        { name: 'override_host_param', type: 'host', values: ['  ', 'edge.example.test'] },
        { name: 'dataset_param', type: 'file', data_source: 'active_users', column: 'email' },
      ],
      data_sources: [
        { name: 'active_users', type: 'csv', path: '', strategy: 'sequential', inline_data: 'email\nb@example.test\n', first_row_header: true },
      ],
    }

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={scriptWithResidualDataSources}
          selectedOutlineParameterName="inline_file_param"
        />,
      )
    })

    expect(host.querySelector('[aria-label="Debug parameter inline_file_param"]')?.textContent).toContain('Source: Inline values')
    expect(host.querySelector('[aria-label="Debug parameter inline_file_param"]')?.textContent).not.toContain('stale_users')

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={scriptWithResidualDataSources}
          selectedOutlineParameterName="gen_param"
        />,
      )
    })
    expect(host.querySelector('[aria-label="Debug parameter gen_param"]')?.textContent).toContain('Source: Generated')
    expect(host.querySelector('[aria-label="Debug parameter gen_param"]')?.textContent).not.toContain('stale_users')
    expect(host.querySelector('[aria-label="Debug parameter gen_param"]')?.textContent).not.toContain('Inline values')
    expect(host.querySelector('[aria-label="Variable watches"]')?.textContent).not.toContain('ignored_stale_val')
    expect(host.querySelector('[aria-label="Variable watches"]')?.textContent).toContain('edge.example.test')

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={scriptWithResidualDataSources}
          selectedOutlineParameterName="blank_host_param"
        />,
      )
    })
    expect(host.querySelector('[aria-label="Debug parameter blank_host_param"]')?.textContent).toContain('Source: Generated')

    const runConfigTab = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(tab => tab.textContent === 'Run configuration')!
    expect(runConfigTab).toBeTruthy()
    await act(async () => { runConfigTab.click() })
    const inputsTable = host.querySelector<HTMLTableElement>('[aria-label="Effective parameter inputs"]')
    expect(inputsTable).not.toBeNull()
    const rows = Array.from(inputsTable!.querySelectorAll('tbody tr')).map(tr => {
      const cells = tr.querySelectorAll('td')
      return {
        name: tr.querySelector('th')?.textContent?.trim(),
        source: cells[0]?.textContent?.trim(),
        selection: cells[1]?.textContent?.trim(),
      }
    })
    expect(rows).toEqual([
      { name: 'inline_file_param', source: 'Inline values', selection: 'Sequential' },
      { name: 'gen_param', source: 'Random string', selection: 'Sequential' },
      { name: 'blank_host_param', source: 'Host', selection: 'Sequential' },
      { name: 'override_host_param', source: 'Inline values', selection: 'Sequential' },
      { name: 'dataset_param', source: 'active_users', selection: 'Sequential' },
    ])
  })

  it('forwards canEditAction and onEditAction into the dock Timeline waterfall drawer', async () => {
    const event: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Load catalog',
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 500,
      success: false,
      error_message: 'HTTP 500',
      duration_ms: 24,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-dock-edit',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: false,
      events: [event],
    }
    const session: ScriptDebugSession = {
      id: 'debug-dock-edit',
      group: report.group,
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      current_event_index: 1,
      started_at: report.started_at,
      completed_at: report.completed_at,
      events: [event],
      report,
    }
    const onEditAction = vi.fn()

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          canEditAction={() => true}
          onEditAction={onEditAction}
        />,
      )
    })

    const timelineTab = Array.from(host.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]'))
      .find(btn => btn.textContent?.trim() === 'Timeline')!
    expect(timelineTab).toBeDefined()
    await act(async () => {
      timelineTab.click()
    })

    const editBtn = host.querySelector<HTMLButtonElement>('.debugger-timeline button[aria-label="Edit Load catalog"]')!
    expect(editBtn).not.toBeNull()
    expect(editBtn.textContent?.trim()).toBe('Edit')
    expect(editBtn.disabled).toBe(false)
    await act(async () => {
      editBtn.click()
    })
    expect(onEditAction).toHaveBeenCalledTimes(1)
    expect(onEditAction).toHaveBeenCalledWith(expect.objectContaining({ action_name: 'Load catalog', action_index: 0 }))

    // Re-render with canEditAction returning false (e.g. live replay or stale draft) and verify Edit disables cleanly.
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          canEditAction={() => false}
          onEditAction={onEditAction}
        />,
      )
    })
    const disabledEditBtn = host.querySelector<HTMLButtonElement>('.debugger-timeline button[aria-label="Edit Load catalog"]')!
    expect(disabledEditBtn.disabled).toBe(true)
  })

  it('suppresses duplicate DebugWaterfallPanel in the bottom dock when activeWorkspace is debug-summary', async () => {
    const event: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Load catalog',
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 200,
      success: true,
      duration_ms: 19,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-summary-dup',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [event],
    }
    const session: ScriptDebugSession = {
      id: 'debug-summary-dup',
      group: report.group,
      protocol: 'http',
      status: 'completed',
      log_level: 'info',
      current_event_index: 1,
      started_at: report.started_at,
      completed_at: report.completed_at,
      events: [event],
      report,
    }
    const onOpenRequestResponse = vi.fn()

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          activeWorkspace="action-list"
          onOpenRequestResponse={onOpenRequestResponse}
        />,
      )
    })

    const timelineTab = Array.from(host.querySelectorAll<HTMLButtonElement>('.debugger-bottom-tabs [role="tab"]'))
      .find(btn => btn.textContent?.trim() === 'Timeline')!
    await act(async () => {
      timelineTab.click()
    })
    expect(host.querySelector('.debugger-shell')?.classList.contains('debug-dock-collapsed')).toBe(false)
    expect(host.querySelector('.debugger-timeline .debug-execution-timeline')).not.toBeNull()

    // Switch activeWorkspace to 'debug-summary': dock auto-collapses and Timeline replaces the duplicate waterfall with a compact notice.
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          activeWorkspace="debug-summary"
          onOpenRequestResponse={onOpenRequestResponse}
        />,
      )
    })
    expect(host.querySelector('.debugger-shell')?.classList.contains('debug-dock-collapsed')).toBe(true)
    expect(host.querySelector('.debugger-timeline .debug-execution-timeline')).toBeNull()
    const summaryNotice = host.querySelector<HTMLElement>('[data-testid="debugger-timeline-summary-active"]')!
    expect(summaryNotice).not.toBeNull()
    expect(summaryNotice.textContent).toContain('Transaction waterfall is shown in the Summary workspace above.')
    const inspectBtn = summaryNotice.querySelector<HTMLButtonElement>('button')!
    expect(inspectBtn).not.toBeNull()
    await act(async () => {
      inspectBtn.click()
    })
    expect(onOpenRequestResponse).toHaveBeenCalledTimes(1)
  })

  it('masks sensitive headers, query params, and body fields in DebugNextRequest by default and reveals on toggle', async () => {
    const sensitiveScript: ScriptDefinition = {
      version: '1.0',
      name: 'Auth_Debug_Test',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [
        {
          name: 'Authenticate user',
          type: 'request',
          method: 'POST',
          target: 'https://api.example.test/login?api_key=PlainQueryKey99&session={{var.auth_token}}&mode=standard',
          headers: {
            Authorization: 'Bearer {{var.jwt_secret}}',
            Origin: 'https://shop.example.test',
          },
          body: '{"username":"alice","password":"SuperSecretPassword!","token":"{{var.auth_token}}"}',
        },
        {
          name: 'Refresh token',
          type: 'request',
          method: 'POST',
          target: 'https://api.example.test/refresh?api_key=SecondStepKey88&session={{var.auth_token}}',
          headers: {
            Authorization: 'Bearer {{var.jwt_secret}}',
          },
        },
      ],
    }

    await act(async () => {
      root.render(
        <DebugNextRequest
          script={sensitiveScript}
          action={{ event_index: 0, phase: 'action', action_index: 0, action_name: 'Authenticate user', action_type: 'request', method: 'POST' }}
          values={{ 'var.jwt_secret': 'eyJhbGciOiJIUzI1NiJ9.secret', 'var.auth_token': 'tok-live-777' }}
          runId="debug-run-42"
        />,
      )
    })

    const nextReq = host.querySelector<HTMLElement>('.debugger-next-request')!
    expect(nextReq).not.toBeNull()
    // Non-sensitive values are visible immediately.
    expect(nextReq.textContent).toContain('https://shop.example.test')
    expect(nextReq.textContent).toContain('mode=standard')
    expect(nextReq.textContent).toContain('alice')
    // Sensitive header, query params, and body fields are masked by default.
    expect(nextReq.textContent).not.toContain('eyJhbGciOiJIUzI1NiJ9.secret')
    expect(nextReq.textContent).not.toContain('PlainQueryKey99')
    expect(nextReq.textContent).not.toContain('SuperSecretPassword!')
    expect(nextReq.textContent).not.toContain('tok-live-777')
    expect(nextReq.textContent).toContain('••••••••')

    // Reveal header via InspectorHeaderTable's Show value button.
    const showAuthHeaderBtn = nextReq.querySelector<HTMLButtonElement>('button[aria-label="Show Authorization value"]')!
    expect(showAuthHeaderBtn).not.toBeNull()
    await act(async () => {
      showAuthHeaderBtn.click()
    })
    expect(nextReq.textContent).toContain('Bearer eyJhbGciOiJIUzI1NiJ9.secret')

    // Reveal URL/body sensitive values via DebugNextRequest's Show value button.
    const showReqValuesBtn = nextReq.querySelector<HTMLButtonElement>('button[aria-label="Show sensitive request values"]')!
    expect(showReqValuesBtn).not.toBeNull()
    await act(async () => {
      showReqValuesBtn.click()
    })
    expect(nextReq.textContent).toContain('PlainQueryKey99')
    expect(nextReq.textContent).toContain('SuperSecretPassword!')
    expect(nextReq.textContent).toContain('tok-live-777')

    // Per-header Hide button can still hide Authorization while top-level Show sensitive request values is active.
    const hideAuthHeaderBtn = nextReq.querySelector<HTMLButtonElement>('button[aria-label="Hide Authorization value"]')!
    expect(hideAuthHeaderBtn).not.toBeNull()
    await act(async () => {
      hideAuthHeaderBtn.click()
    })
    expect(nextReq.textContent).not.toContain('eyJhbGciOiJIUzI1NiJ9.secret')

    // Hide them again.
    const hideReqValuesBtn = nextReq.querySelector<HTMLButtonElement>('button[aria-label="Hide sensitive request values"]')!
    await act(async () => {
      hideReqValuesBtn.click()
    })
    expect(nextReq.textContent).not.toContain('SuperSecretPassword!')

    // Re-reveal and then step to action_index 1: revealed state resets automatically on step transition.
    await act(async () => {
      nextReq.querySelector<HTMLButtonElement>('button[aria-label="Show sensitive request values"]')!.click()
    })
    expect(nextReq.textContent).toContain('PlainQueryKey99')
    await act(async () => {
      root.render(
        <DebugNextRequest
          script={{
            ...sensitiveScript,
            actions: [
              sensitiveScript.actions[0],
              {
                ...sensitiveScript.actions[1],
                headers: {
                  Authorization: 'Bearer {{secret.API_KEY}}',
                },
              },
            ],
          }}
          action={{ event_index: 1, phase: 'action', action_index: 1, action_name: 'Refresh token', action_type: 'request', method: 'POST' }}
          values={null}
          runId="debug-run-42"
        />,
      )
    })
    expect(nextReq.textContent).not.toContain('SecondStepKey88')
    expect(nextReq.textContent).not.toContain('eyJhbGciOiJIUzI1NiJ9.secret')
    expect(nextReq.textContent).toContain('{{var.auth_token}}')
    // Secret-sourced header is masked by InspectorHeaderTable without rendering a no-op reveal toggle.
    expect(nextReq.querySelector('button[aria-label="Show Authorization value"]')).toBeNull()
  })
  describe('session runtime overrides and run configuration', () => {
    const buttonByText = (text: string | RegExp) => [...host.querySelectorAll('button')].find(button => typeof text === 'string' ? button.textContent === text : text.test(button.textContent || ''))
    const runConfigRow = (label: string) => [...host.querySelectorAll('table[aria-label="Effective run configuration"] tr')].find(row => row.querySelector('th')?.textContent === label)?.querySelector('td')?.textContent

    async function openRunConfiguration() {
      const tab = buttonByText('Run configuration')
      expect(tab).toBeTruthy()
      await act(async () => { tab!.click() })
    }

    async function openSessionOverrides() {
      const options = buttonByText(/^Debug options/)
      expect(options).toBeTruthy()
      await act(async () => { options!.click() })
      const section = host.querySelector<HTMLDetailsElement>('[data-testid="debug-section-session-overrides"]')
      expect(section).toBeTruthy()
      if (!section!.open) {
        await act(async () => { section!.querySelector('summary')!.click() })
      }
      await vi.waitFor(() => expect(host.querySelector('[data-testid="debug-session-runtime-overrides"]')).toBeTruthy())
    }

    async function typeBaseURL(value: string) {
      const input = host.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')
      expect(input).toBeTruthy()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
        input!.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }

    it('consolidates session overrides into Debug options without a duplicate session-bar button, auto-opening when active and omitting live tables when unused', async () => {
      await act(async () => { root.render(<Harness detailHost={portalHost} report={null} session={null} />) })
      expect(host.querySelector('[data-testid="debug-runtime-overrides-entry"]')).toBeNull()
      expect(host.querySelector('#debug-session-options')).toBeNull()
      const optionsBtn = buttonByText(/^Debug options/)!
      await act(async () => { optionsBtn.click() })
      const popover = host.querySelector('[role="region"][aria-label="Debug options"]')
      expect(popover).not.toBeNull()
      expect(popover?.querySelector('.debugger-settings-head strong')?.textContent).toBe('Debug options')
      const headActions = popover?.querySelector('.debugger-settings-head-actions')
      expect(Array.from(headActions?.querySelectorAll('button') || []).map(b => b.textContent?.trim())).toEqual(['Reset all debug options', 'Done'])
      expect(popover?.textContent).not.toContain('Session Overrides')
      // Non-live-table scripts omit the Isolated live tables section.
      expect(popover?.querySelector('[data-testid="debug-section-live-tables"]')).toBeNull()
      const overridesDisclosure = popover!.querySelector<HTMLDetailsElement>('[data-testid="debug-section-session-overrides"]')!
      expect(overridesDisclosure.open).toBe(false)
      expect(overridesDisclosure.querySelector('summary')?.textContent).toContain('None')
      await act(async () => { overridesDisclosure.querySelector('summary')!.click() })
      expect(overridesDisclosure.open).toBe(true)
      await vi.waitFor(() => expect(host.querySelector('[data-testid="debug-session-runtime-overrides"]')).toBeTruthy())
      expect(popover?.querySelector('[aria-label="Session overrides"] .debugger-settings-head')).toBeNull()
      const resetAll = Array.from(popover!.querySelectorAll('button')).find(button => button.textContent === 'Reset all debug options')
      expect(resetAll?.title).toContain('including the session overrides')
      expect(Array.from(popover!.querySelectorAll('button')).some(button => button.textContent?.trim() === 'Clear session overrides')).toBe(true)
      await typeBaseURL('https://staging.example.test')
      expect(optionsBtn.textContent).toContain('Debug options (1)')
      expect(overridesDisclosure.querySelector('summary')?.textContent).toContain('1 active')
      // Closing and reopening Debug options auto-expands Session overrides while active.
      await act(async () => { optionsBtn.click() })
      expect(host.querySelector('#debug-session-options')).toBeNull()
      await act(async () => { optionsBtn.click() })
      expect(host.querySelector<HTMLDetailsElement>('[data-testid="debug-section-session-overrides"]')?.open).toBe(true)
    })

    it('shows the engine defaults for unset HTTP settings and marks pacing as skipped', async () => {
      await act(async () => { root.render(<Harness detailHost={portalHost} report={null} session={null} />) })
      await openRunConfiguration()
      expect(runConfigRow('Timeouts')).toBe('Request timeout: 60000 ms (60 s) · Connect timeout: 30000 ms (30 s) · TLS handshake timeout: 10000 ms (10 s)')
      expect(runConfigRow('Connections & redirects')).toBe('Keep connections alive: on · Maximum redirects: 10 · Maximum connections per host: 100')
      expect(runConfigRow('Pacing')).toBe('Skipped in single-VUser debug replay')
      expect(runConfigRow('Session overrides')).toBe('None')
    })

    it('keeps session overrides out of the script and shows them in the run configuration', async () => {
      let options: ReplayOptionsState = DEFAULT_REPLAY_OPTIONS
      const script: ScriptDefinition = { ...SAMPLE_SCRIPT, config: { ...SAMPLE_SCRIPT.config } }
      const before = structuredClone(script)
      await act(async () => { root.render(<Harness detailHost={portalHost} report={null} session={null} script={script} onReplayOptions={next => { options = next }} />) })
      await openSessionOverrides()
      expect(host.querySelector('[data-testid="debug-session-overrides-source"]')?.textContent).toContain('The script itself is not sent')
      await typeBaseURL('https://staging.example.test')
      expect(options.runtimeOverrides?.override_fields).toEqual(['base_url'])
      expect(script).toEqual(before)
      const debugOptionsButton = buttonByText(/^Debug options/)
      expect(debugOptionsButton?.getAttribute('aria-label')).toBe('Debug options (1)')
      expect(debugOptionsButton?.textContent).toContain('Debug options (1)')
      expect(host.querySelector('.debug-session-summary')?.textContent).toContain('1 session override')
      await openRunConfiguration()
      expect(runConfigRow('Session overrides')).toBe('1 setting')
      expect(runConfigRow('Source')).toBe('Script settings + 1 session override')
      await vi.waitFor(() => expect(host.querySelector('[data-session-override-path="base_url"] td')?.textContent).toBe('https://staging.example.test (session override)'))
      expect(runConfigRow('Base URL (relative targets)')).toContain('https://staging.example.test (session override)')
      const reset = buttonByText('Reset all debug options')
      expect(reset).toBeTruthy()
      await act(async () => { reset!.click() })
      expect(options.runtimeOverrides).toBeUndefined()
    })

    it('promotes session overrides through the Author edit path and clears them', async () => {
      let options: ReplayOptionsState = DEFAULT_REPLAY_OPTIONS
      const promote = vi.fn<(update: (config: ScriptConfig) => ScriptConfig) => void>()
      await act(async () => { root.render(<Harness detailHost={portalHost} report={null} session={null} onReplayOptions={next => { options = next }} onPromoteSessionOverrides={promote} />) })
      await openSessionOverrides()
      await typeBaseURL('https://staging.example.test')
      const button = buttonByText('Promote session overrides to script')
      expect(button).toBeTruthy()
      await act(async () => { button!.click() })
      expect(promote).not.toHaveBeenCalled()
      await act(async () => { buttonByText('Promote 1 setting')!.click() })
      expect(promote).toHaveBeenCalledTimes(1)
      const update = promote.mock.calls[0][0]
      expect(update(SAMPLE_SCRIPT.config)).toEqual({ base_url: 'https://staging.example.test' })
      expect(options.runtimeOverrides).toBeUndefined()
      expect(host.querySelector('[data-testid="debug-session-runtime-overrides"] [role="status"]')?.textContent).toContain('Promoted 1 setting')
    })
  })

  it('opens the parameter inspector from the outline without leaving the debugger', async () => {
    const onSelectDebugParameter = vi.fn()
    const selectOutlineParameter = vi.fn()
    const onEditParameterDefinition = vi.fn()
    const parameterizedScript: ScriptDefinition = {
      ...SAMPLE_SCRIPT,
      parameters: [{ name: 'account', type: 'list', values: ['acct-1'] }],
    }
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={parameterizedScript}
          onSelectDebugParameter={onSelectDebugParameter}
          selectOutlineParameter={selectOutlineParameter}
          onEditParameterDefinition={onEditParameterDefinition}
        />,
      )
    })

    const accountBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('.debug-outline-parameters button')).find(
      button => button.textContent?.startsWith('account'),
    )!
    await act(async () => { accountBtn.click() })
    expect(onSelectDebugParameter).toHaveBeenCalledWith('account')
    expect(selectOutlineParameter).not.toHaveBeenCalled()

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={parameterizedScript}
          selectedOutlineParameterName="account"
          onSelectDebugParameter={onSelectDebugParameter}
          selectOutlineParameter={selectOutlineParameter}
          onEditParameterDefinition={onEditParameterDefinition}
        />,
      )
    })
    const varsTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug detail views"] [role="tab"]'))
      .find(button => button.textContent?.includes('Variables'))!
    await act(async () => { varsTab.click() })

    const inspector = host.querySelector<HTMLElement>('section[aria-label="Debug parameter account"]')!
    expect(inspector).not.toBeNull()
    const watchList = host.querySelector<HTMLElement>('section[aria-label="Variable watches"]')!
    expect(watchList).not.toBeNull()
    expect(Boolean(inspector.compareDocumentPosition(watchList) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)

    await act(async () => {
      Array.from(inspector.querySelectorAll('button')).find(b => b.textContent === 'Edit definition in Author')!.click()
    })
    expect(onEditParameterDefinition).toHaveBeenCalledWith('account')

    await act(async () => {
      Array.from(inspector.querySelectorAll('button')).find(b => b.textContent === 'Find usages in source')!.click()
    })
    expect(selectOutlineParameter).toHaveBeenCalledWith('account')

    await act(async () => {
      host.querySelector<HTMLButtonElement>('button[aria-label="Collapse debug detail panel"]')!.click()
    })
    expect(host.querySelector('button[aria-label="Expand debug detail panel"]')).not.toBeNull()
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(true)

    await act(async () => { accountBtn.click() })
    expect(host.querySelector('button[aria-label="Expand debug detail panel"]')).toBeNull()
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(false)
    expect(host.querySelector('section[aria-label="Debug parameter account"]')).not.toBeNull()
  })

  it('uses a section landmark for #debug-detail-panel, defaults right rail to Variables, pairs tablists, and offers full-override handoff in Debug options', async () => {
    const onOpenRuntimeSettings = vi.fn()
    await act(async () => {
      root.render(<Harness detailHost={portalHost} report={null} session={null} onOpenRuntimeSettings={onOpenRuntimeSettings} />)
    })

    const detailSection = host.querySelector('section#debug-detail-panel[aria-label="Debug detail"]')
    expect(detailSection).toBeTruthy()
    const railTabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug detail views"] [role="tab"]'))
    expect(railTabs.find(tab => tab.textContent?.includes('Variables'))?.getAttribute('aria-selected')).toBe('true')
    // Active tab sets aria-controls to the mounted tabpanel; inactive unmounted tabs omit dangling IDREFs.
    for (const tab of railTabs) {
      if (tab.getAttribute('aria-selected') === 'true') {
        const panelId = tab.getAttribute('aria-controls')
        expect(panelId).toBeTruthy()
        const controlled = document.getElementById(panelId!)
        expect(controlled?.getAttribute('role')).toBe('tabpanel')
        expect(controlled?.getAttribute('aria-labelledby')).toBe(tab.id)
      } else {
        expect(tab.hasAttribute('aria-controls')).toBe(false)
      }
    }

    const bottomTabs = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug logs and problems"] [role="tab"]'))
    expect(bottomTabs.length).toBe(3)
    for (const tab of bottomTabs) {
      if (tab.getAttribute('aria-selected') === 'true') {
        const panelId = tab.getAttribute('aria-controls')
        expect(panelId).toBeTruthy()
        expect(document.getElementById(panelId!)?.getAttribute('role')).toBe('tabpanel')
      } else {
        expect(tab.hasAttribute('aria-controls')).toBe(false)
      }
    }
    const problemsTab = bottomTabs.find(tab => tab.textContent?.includes('Problems'))!
    await act(async () => { problemsTab.click() })
    expect(problemsTab.getAttribute('aria-controls')).toBe('debug-bottom-panel-problems')
    expect(host.querySelector('#debug-bottom-panel-problems')?.getAttribute('aria-labelledby')).toBe('debug-bottom-tab-problems')

    const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!
    expect(optionsBtn.hasAttribute('aria-controls')).toBe(false)
    await act(async () => { optionsBtn.click() })
    expect(optionsBtn.getAttribute('aria-controls')).toBe('debug-session-options')
    expect(document.activeElement).toBe(host.querySelector('#debug-session-options input'))
    await act(async () => {
      host.querySelector<HTMLElement>('[data-testid="debug-section-session-overrides"] > summary')!.click()
    })
    await vi.waitFor(() => expect(host.querySelector('#debug-session-options [data-testid="debug-open-all-session-overrides"]')).toBeTruthy())
    expect(host.querySelector('#debug-session-options [data-testid="runtime-settings-canonical-groups"]')).toBeNull()
    await act(async () => {
      host.querySelector<HTMLButtonElement>('#debug-session-options [data-testid="debug-open-all-session-overrides"]')!.click()
    })
    expect(onOpenRuntimeSettings).toHaveBeenCalledTimes(1)
    expect(optionsBtn.hasAttribute('aria-controls')).toBe(false)
  })

  it('treats empty JSON array sandbox seeds identically in badge count and section visibility', async () => {
    expect(hasActiveLiveTableSandboxSeeds('')).toBe(false)
    expect(hasActiveLiveTableSandboxSeeds('[]')).toBe(false)
    expect(hasActiveLiveTableSandboxSeeds('[ ]')).toBe(false)
    expect(hasActiveLiveTableSandboxSeeds('{')).toBe(true)
    expect(hasActiveLiveTableSandboxSeeds('[{"alias":"work","columns":["id"],"rows":[]}]')).toBe(true)
    expect(debugOverrideCount({ ...DEFAULT_REPLAY_OPTIONS, liveTableSeedsText: '[ ]' })).toBe(0)
    expect(debugOverrideCount({ ...DEFAULT_REPLAY_OPTIONS, liveTableSeedsText: '{' })).toBe(1)

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          initialOptions={{ ...DEFAULT_REPLAY_OPTIONS, liveTableSeedsText: '[ ]' }}
        />,
      )
    })
    const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!
    expect(optionsBtn.textContent).toBe('Debug options (0)')
    await act(async () => { optionsBtn.click() })
    expect(host.querySelector('[data-testid="debug-section-live-tables"]')).toBeNull()
  })

  it('exposes readinessSummary via aria-describedby without altering Checks & readiness button text, and closes Checks & readiness when RequestResponseInspector opens Debug options', async () => {
    const sampleReport: BrowserReplayReport = {
      replay_session_id: 'rep-overlap-1',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [{ phase: 'action', action_index: 0, action_name: 'Load catalog', action_type: 'request', method: 'GET', target: '/catalog', status_code: 200, duration_ms: 12, started_at: '2026-05-14T20:00:00Z', completed_at: '2026-05-14T20:00:01Z', success: true }],
    }
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={sampleReport}
          session={null}
          readinessTone="warn"
          readinessSummary="Validation evidence stale; recheck this draft"
        />,
      )
    })
    const readinessBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Checks & readiness')!
    expect(readinessBtn).toBeTruthy()
    expect(readinessBtn.classList.contains('readiness-warn')).toBe(true)
    const describedById = readinessBtn.getAttribute('aria-describedby')
    expect(describedById).toBeTruthy()
    expect(document.getElementById(describedById!)?.textContent).toBe('Validation evidence stale; recheck this draft')

    await act(async () => { readinessBtn.click() })
    const readinessPopover = host.querySelector<HTMLElement>('#debug-checks-readiness')!
    expect(readinessPopover.hidden).toBe(false)

    await vi.waitFor(() => expect(portalHost.querySelector('[data-testid="mock-open-debug-options"]')).toBeTruthy())
    await act(async () => {
      portalHost.querySelector<HTMLButtonElement>('[data-testid="mock-open-debug-options"]')!.click()
    })
    expect(readinessPopover.hidden).toBe(true)
    expect(readinessBtn.getAttribute('aria-expanded')).toBe('false')
    expect(host.querySelector('#debug-session-options')).not.toBeNull()
  })

  it('clears pending promote confirmation in Session overrides when Reset all debug options is clicked', async () => {
    const promote = vi.fn<(update: (config: ScriptConfig) => ScriptConfig) => void>()
    await act(async () => {
      root.render(<Harness detailHost={portalHost} report={null} session={null} onPromoteSessionOverrides={promote} />)
    })
    const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!
    await act(async () => { optionsBtn.click() })
    await act(async () => {
      host.querySelector<HTMLElement>('[data-testid="debug-section-session-overrides"] > summary')!.click()
    })
    await vi.waitFor(() => expect(host.querySelector('[data-testid="debug-session-runtime-overrides"]')).toBeTruthy())
    const setBase = async (url: string) => {
      const baseInput = host.querySelector<HTMLInputElement>('[data-testid="debug-session-runtime-overrides"] [data-override-path="base_url"] input')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(baseInput, url)
        baseInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    await setBase('https://staging.example.test')
    const promoteBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Promote session overrides to script')!
    await act(async () => { promoteBtn.click() })
    expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent === 'Promote 1 setting')).toBe(true)

    const resetAllBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Reset all debug options')!
    await act(async () => { resetAllBtn.click() })
    expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent === 'Promote 1 setting')).toBe(false)

    // Re-opening Session overrides and entering a new value starts fresh without stale confirmation UI.
    await act(async () => {
      host.querySelector<HTMLElement>('[data-testid="debug-section-session-overrides"] > summary')!.click()
    })
    await setBase('https://canary.example.test')
    expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent === 'Promote 1 setting')).toBe(false)
    expect(Array.from(host.querySelectorAll('button')).some(b => b.textContent === 'Promote session overrides to script')).toBe(true)
  })

  it('right-pins the popover when wide content would overflow the shell and bounds maxHeight below wrapped session bars', async () => {
    await act(async () => {
      root.render(<Harness detailHost={portalHost} report={null} session={null} />)
    })
    const shell = host.querySelector<HTMLDivElement>('.script-ide-debugger')!
    const bar = host.querySelector<HTMLDivElement>('.debug-session-bar')!
    const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!

    vi.spyOn(shell, 'getBoundingClientRect').mockReturnValue({ x: 0, y: 40, top: 40, left: 0, right: 720, bottom: 540, width: 720, height: 500, toJSON: () => ({}) })
    vi.spyOn(bar, 'getBoundingClientRect').mockReturnValue({ x: 0, y: 40, top: 40, left: 0, right: 720, bottom: 150, width: 720, height: 110, toJSON: () => ({}) })
    vi.spyOn(optionsBtn, 'getBoundingClientRect').mockReturnValue({ x: 320, y: 80, top: 80, left: 320, right: 450, bottom: 112, width: 130, height: 32, toJSON: () => ({}) })

    await act(async () => { optionsBtn.click() })
    const popover = host.querySelector<HTMLDivElement>('#debug-session-options')!
    Object.defineProperty(popover, 'offsetWidth', { configurable: true, value: 460 })
    await act(async () => { window.dispatchEvent(new Event('resize')) })

    // 320 + 460 + 12 = 792 > 720 -> right-pins cleanly; top = 150 - 40 + 6 = 116; maxHeight <= 500 - 116 - 12 = 372
    expect(popover.style.left).toBe('auto')
    expect(popover.style.right).toBe('12px')
    expect(popover.style.top).toBe('116px')
    expect(Number.parseInt(popover.style.maxHeight, 10)).toBeLessThanOrEqual(372)

    // Switching directly from right-pinned Debug options to Checks & readiness does not leak wasRightPinned hysteresis:
    // readiness button at x=280 with width 420 -> 280 + 420 + 12 = 712 <= 720 (inside the 20px hysteresis band 712 + 20 = 732 > 720)
    const readinessBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Checks & readiness')!
    const readinessPopover = host.querySelector<HTMLDivElement>('#debug-checks-readiness')!
    vi.spyOn(readinessBtn, 'getBoundingClientRect').mockReturnValue({ x: 280, y: 80, top: 80, left: 280, right: 410, bottom: 112, width: 130, height: 32, toJSON: () => ({}) })
    Object.defineProperty(readinessPopover, 'offsetWidth', { configurable: true, value: 420 })
    await act(async () => { readinessBtn.click() })
    expect(readinessPopover.style.left).toBe('280px')
    expect(readinessPopover.style.right).toBe('auto')
  })

  it('compensates popover anchor position and maxHeight for --dashboard-zoom and updates when zoom changes', async () => {
    const originalInnerHeight = window.innerHeight
    try {
      document.documentElement.style.setProperty('--dashboard-zoom', '1.5')
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: 900 })

      await act(async () => {
        root.render(<Harness detailHost={portalHost} report={null} session={null} />)
      })
      const shell = host.querySelector<HTMLDivElement>('.script-ide-debugger')!
      const bar = host.querySelector<HTMLDivElement>('.debug-session-bar')!
      const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!

      Object.defineProperty(shell, 'clientWidth', { configurable: true, value: 720 })
      Object.defineProperty(shell, 'clientHeight', { configurable: true, value: 500 })
      vi.spyOn(shell, 'getBoundingClientRect').mockReturnValue({ x: 0, y: 60, top: 60, left: 0, right: 1080, bottom: 810, width: 1080, height: 750, toJSON: () => ({}) })
      vi.spyOn(bar, 'getBoundingClientRect').mockReturnValue({ x: 0, y: 60, top: 60, left: 0, right: 1080, bottom: 225, width: 1080, height: 165, toJSON: () => ({}) })
      vi.spyOn(optionsBtn, 'getBoundingClientRect').mockReturnValue({ x: 420, y: 120, top: 120, left: 420, right: 615, bottom: 168, width: 195, height: 48, toJSON: () => ({}) })

      await act(async () => {
        await import('./DebugSessionOverridesPanel')
        optionsBtn.click()
        await new Promise(resolve => setTimeout(resolve, 0))
      })
      const popover = host.querySelector<HTMLDivElement>('#debug-session-options')!
      Object.defineProperty(popover, 'offsetWidth', { configurable: true, value: 400 })
      await act(async () => {
        window.dispatchEvent(new Event('resize'))
        await Promise.resolve()
      })

      // In local CSS px under zoom=1.5: left=(420-0)/1.5=280 (280+400+12=692 <= 720, not right-pinned),
      // top=(225-60)/1.5+6=116, maxHeight=min(500-116-12=372, (900-60)/1.5-116-12=432, floor(600*0.76)=456)=372.
      expect(popover.style.left).toBe('280px')
      expect(popover.style.right).toBe('auto')
      expect(popover.style.top).toBe('116px')
      expect(popover.style.maxHeight).toBe('372px')

      // Changing --dashboard-zoom on document.documentElement triggers MutationObserver re-anchoring.
      await act(async () => {
        document.documentElement.style.setProperty('--dashboard-zoom', '2')
        await Promise.resolve()
        await new Promise(resolve => setTimeout(resolve, 0))
      })
      // At zoom=2 with the same mocked visual rects: top=(225-60)/2+6=89, left=210,
      // availableInViewport=(900-60)/2-89-12=319 (< floor(450*0.76)=342 and < shell 399).
      expect(popover.style.left).toBe('210px')
      expect(popover.style.right).toBe('auto')
      expect(popover.style.top).toBe('89px')
      expect(popover.style.maxHeight).toBe('319px')
    } finally {
      await act(async () => {
        root.unmount()
      })
      document.documentElement.style.removeProperty('--dashboard-zoom')
      Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
    }
  })

  it('jumps from a concurrency log entry to its retained event by event_index and inspects error group samples', async () => {
    const onOpenRequestResponse = vi.fn()
    const concurrencyReport: BrowserReplayReport = {
      replay_session_id: 'conc-jump-1',
      group: 'Checkout-debug',
      protocol: 'http',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:05Z',
      success: false,
      events: [
        {
          event_id: 'ev-v0-0',
          event_index: 10,
          phase: 'action',
          action_index: 0,
          action_name: 'First event action',
          action_type: 'request',
          target: '/first',
          started_at: '2026-11-24T00:00:01Z',
          completed_at: '2026-11-24T00:00:02Z',
          duration_ms: 100,
          success: true,
          vuser_id: 0,
          run_iteration: 1,
        },
        {
          event_id: 'ev-v2-42',
          event_index: 42,
          phase: 'action',
          action_index: 0,
          action_name: 'Targeted VUser 2 event',
          action_type: 'request',
          target: '/second',
          started_at: '2026-11-24T00:00:03Z',
          completed_at: '2026-11-24T00:00:04Z',
          duration_ms: 120,
          success: false,
          error_message: 'HTTP 503 overloaded',
          vuser_id: 2,
          run_iteration: 3,
        },
      ],
    }
    const concurrencySession: ScriptDebugSession = {
      id: 'conc-jump-1',
      mode: 'concurrency',
      group: 'Checkout-debug',
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:05Z',
      current_event_index: 42,
      break_on_failure: false,
      events: concurrencyReport.events,
      report: concurrencyReport,
      logs: [
        {
          id: 'log-42',
          seq: 5,
          timestamp: '2026-11-24T00:00:04Z',
          level: 'error',
          category: 'action',
          message: 'VU 2 iter 3 failed with HTTP 503',
          phase: 'action',
          action_index: 0,
          event_index: 42,
          vuser_id: 2,
          run_iteration: 3,
        },
        {
          id: 'log-unsampled-9',
          seq: 6,
          timestamp: '2026-11-24T00:00:04.500Z',
          level: 'info',
          category: 'action',
          message: 'VU 9 unsampled step',
          phase: 'action',
          action_index: 0,
          vuser_id: 9,
          run_iteration: 1,
        },
        {
          id: 'log-evicted-999',
          seq: 7,
          timestamp: '2026-11-24T00:00:04.600Z',
          level: 'info',
          category: 'action',
          message: 'VU 2 evicted explicit index',
          phase: 'action',
          action_index: 0,
          event_index: 999,
          vuser_id: 2,
          run_iteration: 3,
        },
      ],
      concurrency: {
        config: { vusers: 3, stop: { mode: 'iterations', iterations_per_vuser: 3 }, ramp_up_seconds: 0, think_time: 'script', capture: { sampled_vusers: 3 } },
        summary: {
          schema: 'apexload.script_debug_concurrency_summary.v1',
          outcome: 'failed',
          config: { vusers: 3, stop: { mode: 'iterations', iterations_per_vuser: 3 }, ramp_up_seconds: 0, think_time: 'script', capture: { sampled_vusers: 3 } },
          elapsed_ms: 5000,
          vusers: { planned: 3, started: 3, peak_active: 3, init_failures: 0 },
          iterations: { expected: 9, started: 9, completed: 8, passed: 7, failed: 1, interrupted: 0 },
          totals: {
            requests: 9,
            request_failures: 1,
            request_interrupted: 0,
            transactions: 8,
            transaction_failures: 0,
            transaction_interrupted: 0,
            throughput_rps: 1.8,
            steady_state_rps: 1.8,
            error_rate: 0.111,
            bytes_sent: 0,
            bytes_received: 0,
          },
          error_groups: [
            {
              class: 'http_5xx',
              message: 'HTTP 503 overloaded',
              action: 'Targeted VUser 2 event',
              count: 1,
              vusers_affected: [2],
              first_seen_offset_ms: 4000,
              last_seen_offset_ms: 4000,
              sample_event_ids: ['ev-v2-42'],
            },
          ],
          evidence: {
            sampled_vuser_ids: [0, 1, 2],
            events_retained: 2,
            events_dropped: 0,
            failure_events_retained: 1,
            failure_events_dropped: 0,
            logs_retained: 1,
            logs_dropped: 0,
          },
          reconciliation: {
            status: 'consistent',
            sink_transactions: 8,
            engine_transactions: 8,
            sink_transaction_failures: 0,
            engine_transaction_errors: 0,
            sink_iterations_completed: 8,
            engine_iterations_completed: 8,
            engine_dropped_results: 0,
          },
        },
      },
    }
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={concurrencyReport}
          session={concurrencySession}
          initialExpandedEvent={0}
          onOpenRequestResponse={onOpenRequestResponse}
        />,
      )
    })

    const logBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button.debug-log-line'))
      .find(btn => btn.textContent?.includes('VU 2 iter 3 failed with HTTP 503'))
    expect(logBtn).toBeTruthy()
    expect(logBtn!.textContent).toContain('[VUser 2]')
    expect(logBtn!.disabled).toBe(false)
    const unsampledLogBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button.debug-log-line'))
      .find(btn => btn.textContent?.includes('VU 9 unsampled step'))
    expect(unsampledLogBtn).toBeTruthy()
    expect(unsampledLogBtn!.disabled).toBe(true)
    const evictedLogBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button.debug-log-line'))
      .find(btn => btn.textContent?.includes('VU 2 evicted explicit index'))
    expect(evictedLogBtn).toBeTruthy()
    expect(evictedLogBtn!.disabled).toBe(true)
    await act(async () => { logBtn!.click() })
    expect(onOpenRequestResponse).toHaveBeenCalled()
    await vi.waitFor(() => {
      expect(portalHost.querySelector('[data-testid="mock-request-response-inspector"]')?.textContent).toContain('Targeted VUser 2 event')
    })

    const problemsTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug logs and problems"] [role="tab"]'))
      .find(tab => tab.textContent?.includes('Problems'))!
    await act(async () => { problemsTab.click() })
    expect(host.querySelector('.concurrency-problems-groups')?.textContent).toContain('VUsers: VUser 2')
    const sampleBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('.concurrency-problems-groups button'))
      .find(btn => btn.textContent?.trim() === 'Inspect sample')!
    expect(sampleBtn).toBeTruthy()
    await act(async () => { sampleBtn.click() })
    expect(portalHost.querySelector('[data-testid="mock-request-response-inspector"]')?.textContent).toContain('Targeted VUser 2 event')
  })

  it('excludes configured multi-VUser pacing overrides from single-VUser run configuration', async () => {
    const { setSessionOverride } = await import('./debugSessionOverrides')
    const singleReport: BrowserReplayReport = {
      replay_session_id: 'single-1',
      group: 'Checkout-debug',
      protocol: 'http',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:01Z',
      success: true,
      events: [],
    }
    const singleSession: ScriptDebugSession = {
      id: 'single-1',
      group: 'Checkout-debug',
      protocol: 'http',
      status: 'completed',
      log_level: 'info',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:01Z',
      current_event_index: 0,
      break_on_failure: false,
      events: [],
      report: singleReport,
    }
    const runtimeOverrides = setSessionOverride(setSessionOverride(undefined, 'pacing.type', 'fixed_delay', true), 'pacing.delay_ms', 500, true)
    const initialOptions: ReplayOptionsState = { ...DEFAULT_REPLAY_OPTIONS, runtimeOverrides }

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={singleReport}
          session={singleSession}
          initialExpandedEvent={null}
          initialReplayOptions={initialOptions}
          runRecord={{
            id: 'single-1',
            breakpoints: [],
            target: 'https://api.example.test',
            draft: false,
            iterations: 1,
            failurePolicy: 'Continue on error',
            options: initialOptions,
            report: singleReport,
          }}
        />,
      )
    })
    const runConfigTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(b => b.textContent?.includes('Run configuration'))!
    await act(async () => { runConfigTab.click() })
    const summaryText = host.querySelector('table[aria-label="Effective run configuration"]')?.textContent || ''
    expect(summaryText).toContain('None')
    expect(summaryText).not.toContain('pacing.type')
    expect(summaryText).toContain('Skipped in single-VUser debug replay')
  })

  it('keeps an option entry when numeric debugVUserFilter has zero retained events', async () => {
    const concSession: ScriptDebugSession = {
      id: 'conc-zero-ret',
      mode: 'concurrency',
      group: 'Checkout-debug',
      protocol: 'http',
      status: 'completed',
      log_level: 'info',
      started_at: '2026-11-24T00:00:00Z',
      completed_at: '2026-11-24T00:00:01Z',
      current_event_index: 0,
      break_on_failure: false,
      events: [],
      logs: [],
      concurrency: {
        config: { vusers: 10, stop: { mode: 'iterations', iterations_per_vuser: 1 }, ramp_up_seconds: 0, think_time: 'script', capture: { sampled_vusers: 2 } },
      },
    }
    await act(async () => {
      root.render(<Harness detailHost={portalHost} report={null} session={concSession} debugVUserFilterOverride={7} />)
    })
    const logSelect = host.querySelector<HTMLSelectElement>('select[aria-label="Filter logs by VUser"]')!
    expect(logSelect.value).toBe('7')
    expect(logSelect.selectedOptions[0]?.textContent).toBe('VUser 7')

    const timelineTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug logs and problems"] [role="tab"]'))
      .find(tab => tab.textContent?.includes('Timeline'))!
    await act(async () => { timelineTab.click() })
    const timelineSelect = host.querySelector<HTMLSelectElement>('select[aria-label="Filter timeline by VUser"]')!
    expect(timelineSelect.value).toBe('7')
    expect(timelineSelect.selectedOptions[0]?.textContent).toBe('VUser 7')
  })

  it('switches narrowPane to editor and expands debug detail when Inspect is clicked from First failing action', async () => {
    const onOpenRequestResponse = vi.fn()
    const passEvent: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Load catalog',
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 200,
      success: true,
      duration_ms: 12,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const failEvent: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Checkout',
      action_type: 'request',
      method: 'POST',
      target: 'https://api.example.test/checkout',
      status_code: 500,
      success: false,
      error_message: 'Internal server error',
      duration_ms: 25,
      started_at: '2026-05-14T20:00:01Z',
      completed_at: '2026-05-14T20:00:02Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-fail-1',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:02Z',
      success: false,
      events: [passEvent, failEvent],
    }
    const session: ScriptDebugSession = {
      id: 'debug-fail-1',
      group: report.group,
      protocol: 'http',
      status: 'failed',
      log_level: 'info',
      current_event_index: 2,
      started_at: report.started_at,
      completed_at: report.completed_at,
      events: [passEvent, failEvent],
      report,
    }

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          initialExpandedEvent={0}
          replayFailingEvent={failEvent}
          replayFailingEventIndex={1}
          onOpenRequestResponse={onOpenRequestResponse}
        />,
      )
    })

    const paneGroup = host.querySelector('[role="group"][aria-label="Debug panes"]')!
    const collapseBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Collapse debug detail panel"]')!
    await act(async () => { collapseBtn.click() })
    await act(async () => {
      Array.from(paneGroup.querySelectorAll('button')).find(btn => btn.textContent === 'Outline')!.click()
    })
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('outline')
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(true)

    const inspectBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('.debugger-failure-pin button')).find(btn => btn.textContent === 'Inspect')!
    await act(async () => { inspectBtn.click() })

    expect(onOpenRequestResponse).toHaveBeenCalledTimes(1)
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('editor')
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(false)
  })

  it('switches narrowPane to editor from Variable Timeline, Engine logs jump links, and Debug options settings link', async () => {
    const onOpenRequestResponse = vi.fn()
    const onOpenRuntimeSettings = vi.fn()
    const event: BrowserReplayEvent = {
      phase: 'action',
      action_index: 0,
      action_name: 'Load catalog',
      action_type: 'request',
      method: 'GET',
      target: 'https://api.example.test/catalog',
      status_code: 200,
      success: true,
      duration_ms: 12,
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
    }
    const report: BrowserReplayReport = {
      replay_session_id: 'debug-nav-1',
      group: 'Checkout_Debug_Test-debug',
      protocol: 'http',
      started_at: '2026-05-14T20:00:00Z',
      completed_at: '2026-05-14T20:00:01Z',
      success: true,
      events: [event],
    }
    const session: ScriptDebugSession = {
      id: 'debug-nav-1',
      group: report.group,
      protocol: 'http',
      status: 'completed',
      log_level: 'info',
      current_event_index: 1,
      started_at: report.started_at,
      completed_at: report.completed_at,
      events: [event],
      logs: [
        {
          id: 'log-1',
          timestamp: '2026-05-14T20:00:00Z',
          level: 'info',
          category: 'action',
          message: 'Catalog request completed',
          phase: 'action',
          action_index: 0,
        },
      ],
      report,
    }

    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={report}
          session={session}
          initialExpandedEvent={0}
          replayVariableTimeline={[{ key: 'vt-0', name: 'token', action: 'Load catalog', index: 0, next: 'abc' }]}
          onOpenRequestResponse={onOpenRequestResponse}
          onOpenRuntimeSettings={onOpenRuntimeSettings}
        />,
      )
    })

    const paneGroup = host.querySelector('[role="group"][aria-label="Debug panes"]')!
    const clickPane = async (label: string) => {
      await act(async () => {
        Array.from(paneGroup.querySelectorAll('button')).find(btn => btn.textContent === label)!.click()
      })
    }

    // 1. Variable Timeline row while in Inspector switches narrowPane back to 'editor'.
    await clickPane('Inspector')
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('inspector')
    const timelineRow = host.querySelector<HTMLButtonElement>('.replay-variable-timeline-row')!
    await act(async () => { timelineRow.click() })
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('editor')
    expect(onOpenRequestResponse).toHaveBeenCalledTimes(1)

    // 2. Jumpable Engine log line while on Outline & detail collapsed expands detail and switches to 'editor'.
    await act(async () => {
      host.querySelector<HTMLButtonElement>('button[aria-label="Collapse debug detail panel"]')!.click()
    })
    await clickPane('Outline')
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('outline')
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(true)
    const logLine = host.querySelector<HTMLButtonElement>('.debug-log-line.jumpable')!
    await act(async () => { logLine.click() })
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('editor')
    expect(host.querySelector('section#debug-detail-panel')?.classList.contains('collapsed')).toBe(false)
    expect(onOpenRequestResponse).toHaveBeenCalledTimes(2)

    // 3. Debug options -> Open all session overrides while on Outline switches narrowPane to 'editor'.
    await clickPane('Outline')
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('outline')
    const optionsBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Debug options'))!
    await act(async () => { optionsBtn.click() })
    const overridesSection = host.querySelector<HTMLDetailsElement>('[data-testid="debug-section-session-overrides"]')!
    expect(overridesSection).toBeTruthy()
    if (!overridesSection.open) {
      await act(async () => { overridesSection.querySelector('summary')!.click() })
    }
    await vi.waitFor(() => expect(host.querySelector('#debug-session-options [data-testid="debug-open-all-session-overrides"]')).toBeTruthy())
    await act(async () => {
      host.querySelector<HTMLButtonElement>('#debug-session-options [data-testid="debug-open-all-session-overrides"]')!.click()
    })
    expect(onOpenRuntimeSettings).toHaveBeenCalledTimes(1)
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('editor')
  })

  it('switches narrowPane to editor when Find usages in source is clicked from DebugParameterInspector', async () => {
    const selectOutlineParameter = vi.fn()
    const parameterizedScript: ScriptDefinition = {
      ...SAMPLE_SCRIPT,
      parameters: [{ name: 'account', type: 'list', values: ['acct-1'] }],
    }
    await act(async () => {
      root.render(
        <Harness
          detailHost={portalHost}
          report={null}
          session={null}
          script={parameterizedScript}
          selectedOutlineParameterName="account"
          selectOutlineParameter={selectOutlineParameter}
        />,
      )
    })

    const paneGroup = host.querySelector('[role="group"][aria-label="Debug panes"]')!
    await act(async () => {
      Array.from(paneGroup.querySelectorAll('button')).find(btn => btn.textContent === 'Inspector')!.click()
    })
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('inspector')

    const varsTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Debug detail views"] [role="tab"]'))
      .find(button => button.textContent?.includes('Variables'))!
    await act(async () => { varsTab.click() })

    const inspector = host.querySelector<HTMLElement>('section[aria-label="Debug parameter account"]')!
    expect(inspector).not.toBeNull()
    await act(async () => {
      Array.from(inspector.querySelectorAll('button')).find(b => b.textContent === 'Find usages in source')!.click()
    })
    expect(selectOutlineParameter).toHaveBeenCalledWith('account')
    expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('editor')
  })

  it('uncollapses the outline rail when clicking narrow Outline and recomputes detail max width on collapse toggle', async () => {
    const mockResizeObserver = class {
      observe = vi.fn()
      unobserve = vi.fn()
      disconnect = vi.fn()
    }
    vi.stubGlobal('ResizeObserver', mockResizeObserver)
    try {
      await act(async () => {
        root.render(<Harness detailHost={portalHost} report={null} session={null} />)
      })

      const outlineRail = host.querySelector('#debugger-outline-panel')!
      const collapseOutline = host.querySelector<HTMLButtonElement>('button[aria-controls="debugger-outline-panel"][aria-expanded="true"]')!
      const varsResizer = () => host.querySelector<HTMLElement>('[role="separator"][aria-controls="debug-detail-panel"]')
      const initialMax = Number(varsResizer()?.getAttribute('aria-valuemax'))

      await act(async () => { collapseOutline.click() })
      expect(outlineRail.classList.contains('collapsed')).toBe(true)
      const expandedMax = Number(varsResizer()?.getAttribute('aria-valuemax'))
      expect(expandedMax).toBeGreaterThanOrEqual(initialMax)

      const outlineBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="group"][aria-label="Debug panes"] button'))
        .find(b => b.textContent === 'Outline')!
      await act(async () => { outlineBtn.click() })
      expect(host.querySelector('.debugger-shell')?.getAttribute('data-narrow-pane')).toBe('outline')
      expect(outlineRail.classList.contains('collapsed')).toBe(false)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
