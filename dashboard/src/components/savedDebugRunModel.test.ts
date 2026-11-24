import { describe, expect, it } from 'vitest'
import headerFixtureRaw from '../../../pkg/api/testdata/saved_debug_run_header_fixture.json?raw'
import type { DashboardAuthStatus } from '../types/auth'
import type { BrowserReplayReport, ScriptDebugSavedRunEvidenceResponse, ScriptDebugSavedRunMeta, ScriptDebugSession } from '../types/replay'
import { debugSummaryModel } from './debugCompletionModel'
import {
  buildSavedRunClientContext,
  canEditProjectDebugRuns,
  formatSavedRunDefaultName,
  formatSavedRunKindLabel,
  formatTrimmedEvidenceCounts,
  formatTrimmedEvidenceNotice,
  reconstructSingleUserSavedRun,
  utf8ByteLength,
} from './savedDebugRunModel'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'

describe('savedDebugRunModel', () => {
  it('matches Go ComputeSingleUserSavedRunHeader on the shared header fixture', () => {
    const fixture = JSON.parse(headerFixtureRaw) as {
      expected: {
        outcome: string
        passed_actions: number
        failed_actions: number
        elapsed_ms: number
      }
      session: ScriptDebugSession
      report: BrowserReplayReport
    }

    const model = debugSummaryModel({
      key: 'parity-1',
      scriptName: 'Checkout',
      draft: false,
      session: {
        ...fixture.session,
        current_event_index: 0,
        report: fixture.report,
      },
      report: fixture.report,
    })

    expect(model.outcome.toLowerCase()).toBe(fixture.expected.outcome.toLowerCase())
    expect(model.passed).toBe(fixture.expected.passed_actions)
    expect(model.failed).toBe(fixture.expected.failed_actions)
    expect(model.elapsedMs).toBe(fixture.expected.elapsed_ms)
  })

  it('builds a scrubbed client context containing only seed variable names and override paths', () => {
    const context = buildSavedRunClientContext({
      scriptName: 'Checkout\x01Flow',
      target: 'https://shop.example.test',
      failurePolicy: 'Pause on failure',
      iterations: 2,
      dataSourceCount: 1,
      options: {
        ...DEFAULT_REPLAY_OPTIONS,
        capture: 'diagnostic',
        networkTrace: true,
        ignoreThinkTime: false,
        afterFailure: 'continue',
        variablesText: '{"api_key":"super-secret-value"}',
        runtimeOverrides: {
          log_level: '',
          auto_transactions: '',
          override_fields: ['http.request_timeout_ms', 'http.auth.password'],
          http: {
            request_timeout_ms: 45000,
            auth: { password: 'literal-secret-password' },
          },
        },
      },
      seedVariableNames: ['api_key', 'tenant\x00id', 'api_key'],
      transactions: [{
        key: 'tx-1',
        name: 'Checkout',
        kind: 'transaction',
        mode: 'span',
        phase: 'action',
        loopDepth: 0,
        location: { phase: 'action', actionIndex: 0, path: [] },
        children: [],
      }],
      inputs: [{ name: 'users', source: 'users.csv', selection: 'sequential', startRow: 3 }],
    })

    const serialized = JSON.stringify(context)
    expect(serialized).not.toContain('super-secret-value')
    expect(serialized).not.toContain('literal-secret-password')
    expect(context).not.toHaveProperty('variables')
    expect(context).not.toHaveProperty('breakpoints')
    expect(context).not.toHaveProperty('runtime_overrides')
    expect(context.script_name).toBe('CheckoutFlow')
    expect(context.seed_variable_names).toEqual(['api_key', 'tenantid'])
    expect(context.runtime_override_paths).toEqual(['http.request_timeout_ms', 'http.auth.password'])
    expect(context.inputs).toEqual([{ name: 'users', source: 'users.csv', selection: 'sequential', startRow: 3 }])
  })

  it('reconstructs a read-only single-user snapshot, session, and diff record from saved evidence', () => {
    const detail: ScriptDebugSavedRunMeta = {
      id: 'saved-1',
      project_id: 'project-1',
      script_id: 'script-1',
      source_session_id: 'sess-1',
      name: 'Checkout · baseline',
      note: 'Captured before retry change',
      mode: 'script_debug',
      outcome: 'failed',
      protocol: 'http',
      script_content_revision: 'scr-v1-abc',
      script_content_hash: 'sha256:deadbeef',
      vusers: 1,
      stop_mode: '',
      iterations: 2,
      duration_ms: 1450,
      started_at: '2026-06-01T10:00:00Z',
      completed_at: '2026-06-01T10:00:01.45Z',
      header: {
        outcome: 'failed',
        protocol: 'http',
        iterations: 2,
        passed_actions: 1,
        failed_actions: 1,
        elapsed_ms: 1450,
        started_at: '2026-06-01T10:00:00Z',
        completed_at: '2026-06-01T10:00:01.45Z',
        evidence_trimmed: true,
        trimmed_counts: { screenshots: 1, compacted_events: 2 },
      },
      evidence_bytes: 2048,
      created_by: 'editor@example.test',
      created_at: '2026-06-01T10:05:00Z',
      expires_at: '2026-08-30T10:05:00Z',
      config: {
        group: 'checkout',
        protocol: 'http',
        iterations: 2,
        log_level: 'info',
        continue_on_error: true,
      },
    }
    const evidenceResp: ScriptDebugSavedRunEvidenceResponse = {
      run_id: 'saved-1',
      script_id: 'script-1',
      project_id: 'project-1',
      mode: 'script_debug',
      header: detail.header,
      evidence: {
        session: {
          id: 'sess-1',
          script_id: 'script-1',
          project_id: 'project-1',
          mode: 'script_debug',
          status: 'failed',
          group: 'checkout',
          protocol: 'http',
          log_level: 'info',
          current_event_index: 2,
          started_at: '2026-06-01T10:00:00Z',
          completed_at: '2026-06-01T10:00:01.45Z',
          report: {
            replay_session_id: 'sess-1',
            group: 'checkout',
            protocol: 'http',
            started_at: '2026-06-01T10:00:00Z',
            completed_at: '2026-06-01T10:00:01.45Z',
            success: false,
            stopped: false,
            events: [
              {
                event_id: 'ev-1',
                action_index: 0,
                event_index: 0,
                phase: 'action',
                action_name: 'Get Cart',
                action_type: 'request',
                target: '/cart',
                started_at: '2026-06-01T10:00:00Z',
                completed_at: '2026-06-01T10:00:00.2Z',
                duration_ms: 200,
                status_code: 200,
                success: true,
              },
              {
                event_id: 'ev-2',
                action_index: 1,
                event_index: 1,
                phase: 'action',
                action_name: 'Submit Order',
                action_type: 'request',
                target: '/order',
                started_at: '2026-06-01T10:00:00.25Z',
                completed_at: '2026-06-01T10:00:01.45Z',
                duration_ms: 1200,
                status_code: 500,
                success: false,
                error_message: 'HTTP 500',
              },
            ],
          },
        },
      },
      client_context: {
        script_name: 'Checkout script',
        target: 'https://shop.example.test',
        failure_policy: 'Continue on error',
        iterations: 2,
        data_source_count: 1,
        capture: 'diagnostic',
        network_trace: true,
        ignore_think_time: false,
        after_failure: 'continue',
        transactions: [{
          key: 'tx-1',
          name: 'Order',
          kind: 'transaction',
          mode: 'span',
          phase: 'action',
          loopDepth: 0,
          children: [],
        }],
      },
    }

    const reconstructed = reconstructSingleUserSavedRun(detail, evidenceResp)
    expect(reconstructed.snapshot.key).toBe('saved:saved-1')
    expect(reconstructed.snapshot.draft).toBe(false)
    expect(reconstructed.snapshot.scriptName).toBe('Checkout script')
    expect(reconstructed.snapshot.transactions).toHaveLength(1)
    expect(reconstructed.record.id).toBe('saved:saved-1')
    expect(reconstructed.record.contentHash).toBe('sha256:deadbeef')
    expect(reconstructed.record.iterations).toBe(2)
    expect(reconstructed.record.options.ignoreThinkTime).toBe(false)
    expect(reconstructed.record.options.variablesText).toBe('{\n  \n}')
    expect(reconstructed.singleHeader?.evidence_trimmed).toBe(true)
    expect(formatTrimmedEvidenceNotice(reconstructed.singleHeader?.trimmed_counts)).toBe(
      'Some evidence was trimmed when this run was saved (1 screenshot, 2 compacted events).',
    )
    expect(formatTrimmedEvidenceNotice({ screenshots: 1, snapshots: 2 })).toBe(
      'Some evidence was trimmed when this run was saved (1 screenshot, 2 snapshots).',
    )
    expect(formatTrimmedEvidenceCounts({ snapshots: 1 })).toBe('1 snapshot')
  })

  it('evaluates viewer vs editor access for saved debug runs and formats labels/names', () => {
    const viewerOnly: DashboardAuthStatus = {
      enabled: true,
      mode: 'local',
      authenticated: true,
      user: { subject: 'viewer-1', global_roles: ['viewer'], project_roles: { p1: ['viewer'] } },
    }
    const projectEditor: DashboardAuthStatus = {
      enabled: true,
      mode: 'local',
      authenticated: true,
      user: { subject: 'editor-1', global_roles: ['viewer'], project_roles: { p1: ['editor'] } },
    }
    const globalAdmin: DashboardAuthStatus = {
      enabled: true,
      mode: 'oidc',
      authenticated: true,
      user: { subject: 'admin-1', global_roles: ['system_admin'] },
    }

    expect(canEditProjectDebugRuns(undefined, 'p1')).toBe(true)
    expect(canEditProjectDebugRuns({ enabled: false, mode: 'disabled', authenticated: false }, 'p1')).toBe(true)
    expect(canEditProjectDebugRuns({ enabled: true, mode: 'local', authenticated: false }, 'p1')).toBe(false)
    expect(canEditProjectDebugRuns(viewerOnly, 'p1')).toBe(false)
    expect(canEditProjectDebugRuns(projectEditor, 'p1')).toBe(true)
    expect(canEditProjectDebugRuns(projectEditor, 'other')).toBe(false)
    expect(canEditProjectDebugRuns(globalAdmin, 'other')).toBe(true)

    expect(formatSavedRunKindLabel({ mode: 'script_debug', vusers: 1 })).toBe('1 VUser')
    expect(formatSavedRunKindLabel({ mode: 'concurrency', vusers: 20 })).toBe('20 VUsers')
    expect(formatSavedRunDefaultName('Checkout Flow', new Date(2026, 5, 1, 9, 5))).toBe(
      'Checkout Flow · 2026-06-01 09:05',
    )

    const longCjkName = '日本語テスト'.repeat(30) // 150 UTF-16 chars, 450 UTF-8 bytes
    const defaultCjk = formatSavedRunDefaultName(longCjkName, new Date(2026, 5, 1, 9, 5))
    expect(utf8ByteLength(defaultCjk)).toBeLessThanOrEqual(256)
    expect(defaultCjk.length).toBeGreaterThan(0)
    // Round-trip through encode/decode without producing U+FFFD replacement char from split surrogates
    expect(new TextDecoder('utf-8').decode(new TextEncoder().encode(defaultCjk))).toBe(defaultCjk)

    const ctx = buildSavedRunClientContext({
      scriptName: longCjkName,
      target: 'https://example.test/' + 'é'.repeat(2000),
      failurePolicy: '🚀'.repeat(40),
      seedVariableNames: ['🔑'.repeat(80)],
      options: {
        ...DEFAULT_REPLAY_OPTIONS,
        runtimeOverrides: {
          log_level: '',
          auto_transactions: '',
          override_fields: ['http.' + 'ü'.repeat(200)],
        },
      },
    })
    expect(utf8ByteLength(ctx.script_name || '')).toBeLessThanOrEqual(256)
    expect(utf8ByteLength(ctx.target || '')).toBeLessThanOrEqual(2048)
    expect(utf8ByteLength(ctx.failure_policy || '')).toBeLessThanOrEqual(128)
    expect(utf8ByteLength(ctx.seed_variable_names?.[0] || '')).toBeLessThanOrEqual(256)
    expect(utf8ByteLength(ctx.runtime_override_paths?.[0] || '')).toBeLessThanOrEqual(256)
  })
})
