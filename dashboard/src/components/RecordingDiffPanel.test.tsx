// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RecordingDiffPanel from './RecordingDiffPanel'
import type { BrowserReplayReport, ScriptDebugSession } from '../types/replay'
import type { ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RecordingDiffPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => { root.unmount() })
    container.remove()
    vi.clearAllMocks()
  })

  const baseScript: Pick<ScriptDefinition, 'init' | 'actions' | 'teardown'> = {
    init: [{ name: 'GetCsrf', type: 'GET', method: 'GET', target: '/csrf' }],
    actions: [{ name: 'Submit', type: 'POST', method: 'POST', target: '/submit', body: 'csrf=tok_abc123' }],
    teardown: [],
  }

  const baseReport: BrowserReplayReport = {
    replay_session_id: 'sess-1',
    group: 'g1',
    protocol: 'http',
    started_at: '2026-11-24T12:00:00Z',
    completed_at: '2026-11-24T12:00:02Z',
    success: true,
    events: [
      {
        phase: 'init',
        action_index: 0,
        action_name: 'GetCsrf',
        action_type: 'GET',
        target: '/csrf',
        started_at: '',
        completed_at: '',
        duration_ms: 5,
        status_code: 200,
        success: true,
        snapshot: { request_url: '/csrf', response_status: 200, response_body: '{"csrf":"tok_abc123"}' },
      },
      {
        phase: 'action',
        action_index: 0,
        action_name: 'Submit',
        action_type: 'POST',
        target: '/submit',
        started_at: '',
        completed_at: '',
        duration_ms: 6,
        status_code: 200,
        success: true,
        snapshot: { request_url: '/submit', request_body: 'csrf=tok_abc123', response_status: 200 },
      },
    ],
  }

  const baseSession: ScriptDebugSession = {
    id: 'sess-1',
    status: 'completed',
    group: 'g1',
    protocol: 'http',
    log_level: 'info',
    started_at: '2026-11-24T12:00:00Z',
    completed_at: '2026-11-24T12:00:02Z',
    current_event_index: 2,
    events: baseReport.events,
    logs: [],
    raw_output: [],
  }

  it('skips correlation diagnosis for multi-VUser concurrency debug sessions and resets badge count', async () => {
    const onSummaryCountChange = vi.fn()
    const concurrencySession = { ...baseSession, mode: 'concurrency' } as unknown as ScriptDebugSession

    await act(async () => {
      root.render(
        <RecordingDiffPanel
          script={baseScript}
          scriptId="s1"
          report={baseReport}
          activeReplaySessionId="sess-1"
          session={concurrencySession}
          replaying={false}
          replayEditableActionsKey="k1"
          currentEditableActionsKey="k1"
          recordingStatus={{ exists: true, request_count: 2 }}
          recordingStatusState="ready"
          onRetryRecordingStatus={vi.fn()}
          actionCount={2}
          api={{ diagnoseScriptReplay: vi.fn(), diagnoseCorrelations: vi.fn() }}
          onAddExtractor={vi.fn()}
          onSummaryCountChange={onSummaryCountChange}
        />,
      )
    })

    expect(container.textContent).toContain('available for single-VUser debug runs only')
    expect(onSummaryCountChange).toHaveBeenCalledWith(0)
  })

  it('reports summary counts and forwards review/inspect callbacks for single-user runs', async () => {
    const onSummaryCountChange = vi.fn()
    const onReviewCorrelation = vi.fn()

    await act(async () => {
      root.render(
        <RecordingDiffPanel
          script={baseScript}
          scriptId="s1"
          report={baseReport}
          activeReplaySessionId="sess-1"
          session={baseSession}
          replaying={false}
          replayEditableActionsKey="k1"
          currentEditableActionsKey="k1"
          recordingStatus={{ exists: true, request_count: 2 }}
          recordingStatusState="ready"
          onRetryRecordingStatus={vi.fn()}
          actionCount={2}
          api={{ diagnoseScriptReplay: vi.fn(), diagnoseCorrelations: vi.fn() }}
          onAddExtractor={vi.fn()}
          onReviewCorrelation={onReviewCorrelation}
          onSummaryCountChange={onSummaryCountChange}
        />,
      )
    })

    expect(onSummaryCountChange).toHaveBeenCalledWith(1)
    const reviewBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Review & correlate…')!
    await act(async () => { reviewBtn.click() })
    expect(onReviewCorrelation).toHaveBeenCalledWith(expect.objectContaining({
      suggestedName: 'csrf',
      value: 'tok_abc123',
      producerSurfaceLabel: 'JSON $.csrf',
    }))
  })
})
