import { describe, expect, it } from 'vitest'
import headerFixtureRaw from '../../../pkg/api/testdata/saved_debug_run_header_fixture.json?raw'
import type { DashboardAuthStatus } from '../types/auth'
import type { BrowserReplayReport, ScriptDebugSavedRunEvidenceResponse, ScriptDebugSavedRunMeta, ScriptDebugSession } from '../types/replay'
import { debugSummaryModel } from './debugCompletionModel'
import {
  buildSavedRunClientContext,
  canEditProjectDebugRuns,
  classifySavedRunRevision,
  CONCURRENCY_SAVE_DISCLOSURE,
  DEFAULT_SAVED_RUN_FILTER,
  extractConcurrencyHeader,
  filterAndSortSavedRuns,
  formatConcurrencyTrimmedEvidenceCounts,
  formatConcurrencyTrimmedEvidenceNotice,
  formatSavedRunBytes,
  formatSavedRunDefaultName,
  formatSavedRunDuration,
  formatSavedRunExpiry,
  formatSavedRunKindLabel,
  formatSavedRunMetricsSummary,
  formatSavedRunRevisionLabel,
  formatTrimmedEvidenceCounts,
  formatTrimmedEvidenceNotice,
  reconstructConcurrencySavedRun,
  reconstructSavedDebugRun,
  reconstructSingleUserSavedRun,
  savedRunDurationMs,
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

  it('extracts concurrency header, formats trimmed counts, and reconstructs saved multi-VUser runs', () => {
    expect(CONCURRENCY_SAVE_DISCLOSURE).toContain('re-scrubbed for secrets')
    const detail: ScriptDebugSavedRunMeta = {
      id: 'saved-conc-1',
      project_id: 'proj-1',
      script_id: 'script-1',
      source_session_id: 'sess-conc-1',
      name: 'Race baseline',
      note: 'Saw contention under 4 VUsers',
      mode: 'concurrency',
      outcome: 'failed',
      protocol: 'http',
      script_content_revision: 'rev-9',
      script_content_hash: 'sha256:conc',
      vusers: 4,
      stop_mode: 'iterations',
      iterations: 8,
      duration_ms: 2100,
      started_at: '2026-06-02T10:00:00Z',
      completed_at: '2026-06-02T10:00:02.1Z',
      header: {
        outcome: 'failed',
        protocol: 'http',
        vusers: 4,
        stop_mode: 'iterations',
        target_iterations: 2,
        iterations: 8,
        error_rate: 0.25,
        elapsed_ms: 2100,
        started_at: '2026-06-02T10:00:00Z',
        completed_at: '2026-06-02T10:00:02.1Z',
        evidence_trimmed: true,
        trimmed_counts: {
          dropped_sampled_success_events: 3,
          dropped_info_debug_logs: 1,
        },
      },
      evidence_bytes: 4096,
      created_by: 'editor@example.com',
      created_at: '2026-06-02T10:00:03Z',
      expires_at: '2026-08-31T10:00:03Z',
      config: {
        log_level: 'info',
        concurrency: {
          vusers: 4,
          capture: { sampled_vusers: 2 },
          think_time: 'script',
          stop: { mode: 'iterations', iterations_per_vuser: 2 },
        },
      },
      summary: {
        schema: 'apexload.script_debug_concurrency_summary.v1',
        script_name: 'Checkout race',
        outcome: 'failed',
        started_at: '2026-06-02T10:00:00Z',
        completed_at: '2026-06-02T10:00:02.1Z',
        elapsed_ms: 2100,
        ramp_up_ms: 0,
        steady_state_ms: 2100,
        config: {
          vusers: 4,
          capture: { sampled_vusers: 2 },
          think_time: 'script',
          stop: { mode: 'iterations', iterations_per_vuser: 2 },
        },
        vusers: { planned: 4, started: 4, peak_active: 4, init_failures: 0 },
        iterations: { expected: 8, started: 8, completed: 8, passed: 6, failed: 2, interrupted: 0 },
        totals: { requests: 16, request_failures: 2, request_interrupted: 0, transactions: 8, transaction_failures: 2, transaction_interrupted: 0, error_rate: 0.125, bytes_sent: 0, bytes_received: 0, throughput_rps: 7.6, steady_state_rps: 7.6 },
        transactions: [],
        requests: [],
        vuser_rows: [],
        error_groups: [],
        timeline: [],
        reconciliation: {
          status: 'consistent',
          sink_transactions: 8,
          engine_transactions: 8,
          sink_transaction_failures: 2,
          engine_transaction_errors: 2,
          sink_iterations_completed: 8,
          engine_iterations_completed: 8,
          engine_dropped_results: 0,
        },
        evidence: {
          events_retained: 2,
          events_dropped: 0,
          failure_events_retained: 1,
          failure_events_dropped: 0,
          logs_retained: 1,
          logs_dropped: 0,
          sampled_vuser_ids: [0, 1],
        },
      },
    }

    const evidenceResp: ScriptDebugSavedRunEvidenceResponse = {
      run_id: 'saved-conc-1',
      script_id: 'script-1',
      project_id: 'proj-1',
      mode: 'concurrency',
      header: detail.header,
      evidence: {
        session: {
          id: 'sess-conc-1',
          mode: 'concurrency',
          status: 'failed',
          group: 'Race-debug',
          protocol: 'http',
          log_level: 'info',
          current_event_index: 1,
        },
        events: [
          {
            event_id: 'ev-c-1',
            event_index: 0,
            action_index: 0,
            phase: 'action',
            action_name: 'Submit',
            action_type: 'request',
            target: '/submit',
            started_at: '2026-06-02T10:00:00Z',
            completed_at: '2026-06-02T10:00:00.5Z',
            duration_ms: 500,
            status_code: 500,
            success: false,
            vuser_id: 1,
            run_iteration: 1,
          },
        ],
        logs: [
          { id: 'log-c-1', timestamp: '2026-06-02T10:00:00.5Z', level: 'error', category: 'action', message: 'race failed [REDACTED]', vuser_id: 1 },
        ],
      },
      client_context: {
        script_name: 'Checkout race',
        target: 'https://shop.example.test',
        failure_policy: 'Continue on error',
        iterations: 2,
      },
    }

    const reconstructed = reconstructSavedDebugRun(detail, evidenceResp)
    expect(reconstructed.mode).toBe('concurrency')
    if (reconstructed.mode !== 'concurrency') throw new Error('Expected concurrency mode')
    expect(reconstructed.snapshot.key).toBe('saved:saved-conc-1')
    expect(reconstructed.session.events).toHaveLength(1)
    expect(reconstructed.session.logs).toHaveLength(1)
    expect(reconstructed.record.concurrency?.vusers).toBe(4)
    expect(reconstructed.record.options.ignoreThinkTime).toBe(false)

    const ignoreThinkDetail: ScriptDebugSavedRunMeta = {
      ...detail,
      summary: {
        ...detail.summary!,
        config: { ...detail.summary!.config, think_time: 'ignore' },
      },
    }
    expect(reconstructConcurrencySavedRun(ignoreThinkDetail, evidenceResp).record.options.ignoreThinkTime).toBe(true)
    expect(extractConcurrencyHeader(detail.header)?.vusers).toBe(4)
    expect(formatConcurrencyTrimmedEvidenceCounts(reconstructed.concurrencyHeader?.trimmed_counts)).toBe(
      '3 sampled passing events, 1 info/debug log',
    )
    expect(formatConcurrencyTrimmedEvidenceNotice(reconstructed.concurrencyHeader?.trimmed_counts)).toBe(
      'Some evidence was trimmed when this run was saved (3 sampled passing events, 1 info/debug log).',
    )

    const withoutSummary = { ...detail, summary: undefined }
    expect(() => reconstructConcurrencySavedRun(withoutSummary, evidenceResp)).toThrow('missing its summary')

    const concCtx = buildSavedRunClientContext({
      scriptName: 'Pacing Multi',
      multiVUser: true,
      options: {
        ...DEFAULT_REPLAY_OPTIONS,
        runtimeOverrides: {
          log_level: '',
          auto_transactions: '',
          override_fields: ['pacing.delay_ms', 'http.timeout'],
        },
      },
    })
    expect(concCtx.runtime_override_paths).toEqual(['pacing.delay_ms', 'http.timeout'])

    const singleCtx = buildSavedRunClientContext({
      scriptName: 'Pacing Single',
      multiVUser: false,
      options: {
        ...DEFAULT_REPLAY_OPTIONS,
        runtimeOverrides: {
          log_level: '',
          auto_transactions: '',
          override_fields: ['pacing.delay_ms', 'http.timeout'],
        },
      },
    })
    expect(singleCtx.runtime_override_paths).toEqual(['http.timeout'])
  })

  it('classifies revision alignment, formats metrics/durations/bytes/expiry, and filters/sorts runs', () => {
    const now = new Date('2026-06-10T12:00:00Z')
    const baseRun = {
      project_id: 'p1',
      script_id: 's1',
      source_session_id: 'sess-a',
      note: '',
      protocol: 'http',
      script_content_hash: 'sha256:a',
      stop_mode: '',
      evidence_bytes: 1024,
      created_by: 'alice@example.test',
      expires_at: '2026-09-08T12:00:00Z',
    }
    const r1 = {
      ...baseRun,
      id: 'r1',
      name: 'Alpha baseline',
      mode: 'script_debug' as const,
      outcome: 'passed',
      script_content_revision: 'rev-2',
      vusers: 1,
      iterations: 1,
      duration_ms: 420,
      started_at: '2026-06-08T10:00:00Z',
      completed_at: '2026-06-08T10:00:00.42Z',
      created_at: '2026-06-08T10:01:00Z',
      header: {
        outcome: 'passed',
        protocol: 'http',
        iterations: 1,
        passed_actions: 5,
        failed_actions: 0,
        elapsed_ms: 420,
        started_at: '2026-06-08T10:00:00Z',
        completed_at: '2026-06-08T10:00:00.42Z',
        evidence_trimmed: false,
      },
    }
    const r2 = {
      ...baseRun,
      id: 'r2',
      name: 'Load check 10',
      note: 'Saw timeout spikes',
      mode: 'concurrency' as const,
      outcome: 'failed',
      script_content_revision: 'rev-1',
      vusers: 10,
      iterations: 20,
      duration_ms: 3500,
      started_at: '2026-06-09T10:00:00Z',
      completed_at: '2026-06-09T10:00:03.5Z',
      created_at: '2026-06-09T10:02:00Z',
      created_by: 'bob@example.test',
      header: {
        outcome: 'failed',
        protocol: 'http',
        vusers: 10,
        stop_mode: 'iterations',
        iterations: 20,
        error_rate: 0.05,
        elapsed_ms: 3500,
        started_at: '2026-06-09T10:00:00Z',
        completed_at: '2026-06-09T10:00:03.5Z',
        evidence_trimmed: true,
      },
    }
    const r3 = {
      ...baseRun,
      id: 'r3',
      name: 'Load check 2',
      mode: 'script_debug' as const,
      outcome: 'stopped',
      script_content_revision: '',
      vusers: 1,
      iterations: 2,
      duration_ms: 65_200,
      started_at: '2026-06-10T09:00:00Z',
      completed_at: '2026-06-10T09:01:05.2Z',
      created_at: '2026-06-10T09:02:00Z',
      header: {},
    }

    expect(classifySavedRunRevision(r1, { baselineRevision: 'rev-2', scriptDirty: false })).toBe('current')
    expect(classifySavedRunRevision(r1, { baselineRevision: 'rev-2', scriptDirty: true })).toBe('modified')
    expect(classifySavedRunRevision(r2, { baselineRevision: 'rev-2', scriptDirty: false })).toBe('older')
    expect(classifySavedRunRevision(r3, { baselineRevision: 'rev-2', scriptDirty: false })).toBe('unknown')
    expect(formatSavedRunRevisionLabel('current')).toBe('Matches current script')
    expect(formatSavedRunRevisionLabel('modified')).toBe('Script has unsaved edits')
    expect(formatSavedRunRevisionLabel('older')).toBe('Earlier script revision')
    expect(formatSavedRunRevisionLabel('unknown')).toBe('Revision unavailable')

    expect(formatSavedRunMetricsSummary(r1)).toBe('5 passed, 0 failed')
    expect(formatSavedRunMetricsSummary(r2)).toBe('20 iterations, 5.0% errors')
    expect(formatSavedRunMetricsSummary(r3)).toBe('2 iterations')
    expect(savedRunDurationMs(r1)).toBe(420)
    expect(formatSavedRunDuration(0)).toBe('0 ms')
    expect(formatSavedRunDuration(420)).toBe('420 ms')
    expect(formatSavedRunDuration(3500)).toBe('3.50 s')
    expect(formatSavedRunDuration(65_200)).toBe('1m 5.2s')
    expect(formatSavedRunBytes(512)).toBe('512 B')
    expect(formatSavedRunBytes(2048)).toBe('2.0 KiB')
    expect(formatSavedRunBytes(2 * 1024 * 1024)).toBe('2.00 MiB')
    expect(formatSavedRunExpiry('2026-06-10T10:00:00Z', now)).toBe('Expired')
    expect(formatSavedRunExpiry('2026-06-10T22:00:00Z', now)).toBe('Expires today')
    expect(formatSavedRunExpiry('2026-06-11T15:00:00Z', now)).toBe('1 day left')
    expect(formatSavedRunExpiry('2026-09-08T12:00:00Z', now)).toBe('90 days left')
    expect(formatSavedRunExpiry('not-a-date', now)).toBe('')

    const runs = [r1, r2, r3]
    expect(
      filterAndSortSavedRuns(runs, DEFAULT_SAVED_RUN_FILTER, { field: 'created_at', direction: 'desc' }).map(r => r.id),
    ).toEqual(['r3', 'r2', 'r1'])
    expect(
      filterAndSortSavedRuns(runs, DEFAULT_SAVED_RUN_FILTER, { field: 'name', direction: 'asc' }).map(r => r.id),
    ).toEqual(['r1', 'r3', 'r2']) // numeric collation: Load check 2 before Load check 10
    expect(
      filterAndSortSavedRuns(runs, DEFAULT_SAVED_RUN_FILTER, { field: 'duration', direction: 'asc' }).map(r => r.id),
    ).toEqual(['r1', 'r2', 'r3'])
    expect(
      filterAndSortSavedRuns(runs, DEFAULT_SAVED_RUN_FILTER, { field: 'outcome', direction: 'asc' }).map(r => r.id),
    ).toEqual(['r2', 'r3', 'r1']) // failed, stopped, passed
    expect(
      filterAndSortSavedRuns(runs, DEFAULT_SAVED_RUN_FILTER, { field: 'mode', direction: 'desc' }).map(r => r.id),
    ).toEqual(['r2', 'r3', 'r1'])
    expect(
      filterAndSortSavedRuns(
        runs,
        { query: 'timeout', outcome: 'failed', mode: 'concurrency', revision: 'all' },
        { field: 'created_at', direction: 'desc' },
      ).map(r => r.id),
    ).toEqual(['r2'])
    expect(
      filterAndSortSavedRuns(
        runs,
        { ...DEFAULT_SAVED_RUN_FILTER, revision: 'current' },
        { field: 'created_at', direction: 'desc' },
        { baselineRevision: 'rev-2', scriptDirty: false },
      ).map(r => r.id),
    ).toEqual(['r1'])

    const malformedSingle = {
      ...r1,
      id: 'r-malformed-single',
      mode: 'script_debug' as const,
      vusers: undefined as unknown as number,
      iterations: undefined as unknown as number,
      header: { outcome: 'passed', protocol: 'http' },
    }
    const malformedMulti = {
      ...r2,
      id: 'r-malformed-multi',
      mode: 'concurrency' as const,
      vusers: Number.NaN,
      iterations: Number.NaN,
      header: { vusers: Number.NaN, iterations: 10, error_rate: 0.1 },
    }
    expect(formatSavedRunKindLabel(malformedSingle)).toBe('1 VUser')
    expect(formatSavedRunKindLabel(malformedMulti)).toBe('Multi-VUser')
    expect(formatSavedRunMetricsSummary(malformedSingle)).toBe('1 iteration')
    expect(formatSavedRunMetricsSummary(malformedMulti)).toBe('0 iterations')
    expect(savedRunDurationMs({
      ...r1,
      duration_ms: 420,
      header: { ...r1.header, elapsed_ms: Number.NaN },
    })).toBe(420)
    expect(savedRunDurationMs({
      ...r1,
      duration_ms: 420,
      header: { ...r1.header, elapsed_ms: -5 },
    })).toBe(420)
    expect(savedRunDurationMs({
      ...r2,
      duration_ms: 910,
      header: { outcome: 'passed', protocol: 'http', vusers: 4, stop_mode: 'iterations', iterations: 8, error_rate: 0, elapsed_ms: Number.NaN },
    })).toBe(910)
    expect(() =>
      filterAndSortSavedRuns(
        [malformedMulti, malformedSingle],
        DEFAULT_SAVED_RUN_FILTER,
        { field: 'mode', direction: 'asc' },
      ),
    ).not.toThrow()
  })
})
