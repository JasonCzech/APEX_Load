// @vitest-environment jsdom

import { act, StrictMode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  acknowledgeThresholdAlert,
  resolveThresholdAlertsBefore,
  thresholdAlertFromMessage,
  upsertThresholdAlert,
  type ThresholdAlertEntry,
} from '../thresholdAlerts'
import type { TestNote, TestRunManifest, TestSummary, WSMessage } from '../types'
import RunEventStreamPanel from './RunEventStreamPanel'
import {
  advanceRunEventStreamAccumulator,
  appendOptimisticRunChange,
  buildRunEventStream,
  createEmptyRunEventStreamAccumulator,
} from './runEventStreamModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const baseTest: TestSummary = {
  id: 'run-stream-1',
  name: 'Checkout Load',
  status: 'RUNNING',
  duration: '15m',
  total_vusers: 50,
  created_at: '2026-07-30T11:59:00Z',
  started_at: '2026-07-30T12:00:00Z',
  groups: [{ name: 'Buyers', protocol: 'http', script_id: 's-buyers', script_name: 'Buyers', vusers: 50 }],
}

function breach(overrides: Record<string, unknown> = {}): ThresholdAlertEntry {
  return thresholdAlertFromMessage({
    type: 'threshold_alert',
    test_id: 'run-stream-1',
    timestamp: '2026-07-30T12:01:00Z',
    metric: 'p99_ms',
    value: 1850,
    threshold: 1500,
    ...overrides,
  } as unknown as WSMessage)!
}

describe('RunEventStreamPanel & model', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('pins active breaches with WCAG 2.5.3 Ack buttons, supports Ack all, and preserves resolved breaches with peak & duration', async () => {
    const p99 = breach({ timestamp: '2026-07-30T12:01:00Z', value: 1850 })
    const p99Peak = breach({ timestamp: '2026-07-30T12:01:05Z', value: 2420 })
    const err = breach({ metric: 'error_pct', value: 7.2, threshold: 5, action: 'stop_requested', timestamp: '2026-07-30T12:01:08Z' })
    const anomaly = breach({
      metric: 'anomaly/p95_ms',
      value: 3.8,
      threshold: 3,
      action: 'advisory',
      explanation: 'p95_ms differs from 10 comparable buckets by 3.80 standard deviations; association only',
      timestamp: '2026-07-30T12:01:12Z',
    })

    let alerts = upsertThresholdAlert([], p99)
    alerts = upsertThresholdAlert(alerts, p99Peak)
    alerts = upsertThresholdAlert(alerts, err)
    alerts = upsertThresholdAlert(alerts, anomaly)
    // Resolve p99 at 12:01:45 (45s duration, peak 2420 ms)
    alerts = resolveThresholdAlertsBefore(alerts, 'run-stream-1', '2026-07-30T12:01:45Z')
    // Re-trigger err so it stays active alongside anomaly
    alerts = upsertThresholdAlert(alerts, err)
    alerts = upsertThresholdAlert(alerts, anomaly)

    const onAck = vi.fn()
    const onAckAll = vi.fn()

    const stream = buildRunEventStream({
      accumulator: createEmptyRunEventStreamAccumulator('run-stream-1'),
      test: baseTest,
      thresholdAlerts: alerts,
    })

    await act(async () => {
      root.render(
        <RunEventStreamPanel
          stream={stream}
          onAcknowledgeAlert={onAck}
          onAcknowledgeAllAlerts={onAckAll}
        />,
      )
    })

    expect(container.textContent).toContain('2 active threshold alerts awaiting acknowledgement.')
    expect(container.textContent).toContain('Resolved after 45s · peak 2420 ms')
    expect(container.textContent).toContain('Statistical anomaly · P95 latency')
    expect(container.textContent).toContain('peak 3.80σ')

    const ackAllBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Ack all')!
    await act(async () => { ackAllBtn.click() })
    expect(onAckAll).toHaveBeenCalledTimes(1)

    const pinnedAck = container.querySelector<HTMLButtonElement>('button[aria-label="Ack Error rate alert"]')!
    expect(pinnedAck.textContent).toBe('Ack')
    await act(async () => { pinnedAck.click() })
    expect(onAck).toHaveBeenCalledWith('run-stream-1:error_pct:')

    const acknowledgedAlerts = acknowledgeThresholdAlert(alerts, 'run-stream-1:error_pct:')
    const afterAckStream = buildRunEventStream({
      accumulator: createEmptyRunEventStreamAccumulator('run-stream-1'),
      test: baseTest,
      thresholdAlerts: acknowledgedAlerts,
    })
    await act(async () => {
      root.render(<RunEventStreamPanel stream={afterAckStream} onAcknowledgeAlert={onAck} />)
    })
    expect(container.querySelector('button[aria-label="Ack Error rate alert"]')).toBeNull()
  })

  it('captures error onsets, generator saturation transitions, manifest changes, and notes with category filtering', async () => {
    let acc = createEmptyRunEventStreamAccumulator('run-stream-1')
    acc = advanceRunEventStreamAccumulator(acc, {
      test: baseTest,
      runStatus: 'RUNNING',
      groups: [],
      metrics: {
        timestamp: '2026-07-30T12:02:00Z',
        active_vusers: 50,
        tps: 20,
        avg_response_ms: 120,
        error_pct: 2,
        total_transactions: 100,
        total_errors: 2,
        p50_ms: 80,
        p90_ms: 160,
        p95_ms: 210,
        p99_ms: 350,
        generator_resources: {
          'gen-1': {
            generator_id: 'gen-1',
            target: 'gen-1:9090',
            active_vusers: 50,
            saturation_state: 'warning',
            impact_reasons: ['CPU 91%'],
            timestamp: '2026-07-30T12:02:00Z',
          },
        },
      },
      errorPatterns: [{
        id: 'err-1',
        signature: 'HTTP 503',
        title: 'expected status 200, got 503',
        group: 'Buyers',
        transaction: 'checkout',
        count: 1,
        rate: 100,
        firstSeen: '2026-07-30T12:01:55Z',
        latestSeen: '2026-07-30T12:02:00Z',
        severity: 'danger',
        statusCode: 503,
      }],
      liveStreamState: 'connected',
      observationState: 'current',
      nowMs: Date.parse('2026-07-30T12:02:00Z'),
    })
    acc = appendOptimisticRunChange(acc, baseTest, 'Buyers scaled to 75 VUsers', undefined, Date.parse('2026-07-30T12:02:05Z'))

    const manifest = {
      runtime_changes: [{
        id: 'mc-1',
        action: 'scale_vusers',
        label: 'Scaled Buyers to 75 VUsers',
        actor_display_name: 'Alice',
        created_at: '2026-07-30T12:02:10Z',
      }],
    } as unknown as TestRunManifest
    const notes: TestNote[] = [{
      id: 'note-1',
      test_id: 'run-stream-1',
      body: 'DB connection pool bumped to 200',
      created_at: '2026-07-30T12:02:15Z',
      updated_at: '2026-07-30T12:02:15Z',
      created_by: 'Alice',
    }]

    const stream = buildRunEventStream({
      accumulator: acc,
      test: baseTest,
      thresholdAlerts: [],
      manifest,
      notes,
    })

    const onInspectError = vi.fn()
    const onViewInfra = vi.fn()
    const onOpenNotes = vi.fn()

    await act(async () => {
      root.render(
        <RunEventStreamPanel
          stream={stream}
          onInspectError={onInspectError}
          onViewInfrastructure={onViewInfra}
          onOpenTestNotes={onOpenNotes}
        />,
      )
    })

    expect(container.textContent).toContain('New error signature: expected status 200, got 503')
    expect(container.textContent).toContain('Generator gen-1 reporting resource pressure')
    expect(container.textContent).toContain('Scaled Buyers to 75 VUsers')
    expect(container.textContent).toContain('DB connection pool bumped to 200')
    // Optimistic change inside 30s of manifest change is deduplicated.
    expect(container.textContent).not.toContain('Buyers scaled to 75 VUsers')

    const inspectBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Inspect evidence')!
    await act(async () => { inspectBtn.click() })
    expect(onInspectError).toHaveBeenCalledWith('err-1')

    const infraTab = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.startsWith('Infra'))!
    await act(async () => { infraTab.click() })
    expect(container.textContent).toContain('Generator gen-1 reporting resource pressure')
    expect(container.textContent).not.toContain('Scaled Buyers to 75 VUsers')

    const viewInfraBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'View infrastructure')!
    await act(async () => { viewInfraBtn.click() })
    expect(onViewInfra).toHaveBeenCalledTimes(1)
  })

  it('does not increment unseenCount on filter toggle while scrolled, splits guardrail/live-table transitions, and preserves distinct concurrent optimistic changes', async () => {
    const goalMetrics = {
      timestamp: '2026-07-30T12:01:00Z',
      goal_status: { max_vusers: 50 },
    } as NonNullable<Parameters<typeof advanceRunEventStreamAccumulator>[1]['metrics']>
    const goalGroup = {
      key: 'Buyers',
      name: 'Buyers',
      protocol: 'http',
      current: 50,
      target: 50,
      targetVusers: 50,
      targetMode: 'tps' as const,
      tps: 40,
      rate: 40,
      art: 10,
      p95: 20,
      errorPct: 0,
      p99: 30,
      attempts: 100,
      errors: 0,
      color: '#2563eb',
      throughputTargetMissed: true,
    }
    let acc = createEmptyRunEventStreamAccumulator('run-stream-1')
    acc = advanceRunEventStreamAccumulator(acc, {
      test: { ...baseTest, scenario_mode: 'goal_oriented', goal_config: { target_average_tps: 100, max_vusers: 50 } },
      runStatus: 'RUNNING',
      metrics: goalMetrics,
      groups: [goalGroup],
      errorPatterns: [{ id: 'err-1', signature: 'sig-1', title: '503 Service Unavailable', group: 'Buyers', transaction: 'Checkout', count: 5, rate: 1, firstSeen: '12:01:00', latestSeen: '12:01:00', severity: 'danger', statusCode: 503 }],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    expect(acc.events.filter(event => event.id.startsWith('goal-guardrail:'))).toHaveLength(1)

    // Subsequent live_table_note update must not emit a duplicate guardrail event.
    acc = advanceRunEventStreamAccumulator(acc, {
      test: { ...baseTest, scenario_mode: 'goal_oriented', goal_config: { target_average_tps: 100, max_vusers: 50 } },
      runStatus: 'RUNNING',
      metrics: {
        ...goalMetrics,
        timestamp: '2026-07-30T12:01:10Z',
        goal_status: { max_vusers: 50, live_table_note: 'Queue pool buyers_pool low' },
      } as NonNullable<Parameters<typeof advanceRunEventStreamAccumulator>[1]['metrics']>,
      groups: [goalGroup],
      errorPatterns: [],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    expect(acc.events.filter(event => event.id.startsWith('goal-guardrail:'))).toHaveLength(1)
    expect(acc.events.filter(event => event.id.startsWith('goal-livetable:'))).toHaveLength(1)

    // Two distinct optimistic changes within 30s stay visible until their own manifest entry lands.
    const t0 = Date.parse('2026-07-30T12:02:00Z')
    acc = appendOptimisticRunChange(acc, baseTest, 'Runtime settings updated for Buyers', 'think_time.min_ms', t0)
    acc = appendOptimisticRunChange(acc, baseTest, 'Adjusted run to 20m', 'Peak 60 VUsers · Buyers: 60 VU', t0 + 4000)

    const manifestWithOneChange = {
      test_id: 'run-stream-1',
      runtime_changes: [
        { id: 'mc-1', action: 'runtime_settings', label: 'Runtime settings updated for Buyers', created_at: '2026-07-30T12:02:01Z', details: { group: 'Buyers' } },
      ],
    } as unknown as TestRunManifest

    const stream = buildRunEventStream({
      accumulator: acc,
      test: baseTest,
      thresholdAlerts: [],
      manifest: manifestWithOneChange,
    })
    expect(stream.items.some(item => item.title === 'Adjusted run to 20m')).toBe(true)

    await act(async () => { root.render(<RunEventStreamPanel stream={stream} />) })
    const feed = container.querySelector('.command-event-stream-feed') as HTMLDivElement
    Object.defineProperty(feed, 'scrollTop', { value: 60, writable: true, configurable: true })
    await act(async () => { feed.dispatchEvent(new Event('scroll', { bubbles: true })) })

    const errorsChip = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.startsWith('Errors'))!
    await act(async () => { errorsChip.click() })
    expect(container.textContent).not.toContain('Jump to latest')

    // Switching filters while scrolled resets userScrolled so a subsequent arrival does not show Jump to latest.
    const nextAcc = advanceRunEventStreamAccumulator(acc, {
      test: baseTest,
      runStatus: 'RUNNING',
      metrics: { ...goalMetrics, timestamp: '2026-07-30T12:02:10Z' },
      groups: [goalGroup],
      errorPatterns: [{ id: 'err-2', signature: 'sig-2', title: '504 Gateway Timeout', group: 'Buyers', transaction: 'Checkout', count: 2, rate: 1, firstSeen: '12:02:10', latestSeen: '12:02:10', severity: 'danger', statusCode: 504 }],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    const nextStream = buildRunEventStream({ accumulator: nextAcc, test: baseTest, thresholdAlerts: [], manifest: manifestWithOneChange })
    await act(async () => { root.render(<RunEventStreamPanel stream={nextStream} />) })
    expect(container.textContent).toContain('504 Gateway Timeout')
    expect(container.textContent).not.toContain('Jump to latest')

    // Changing runId resets filter back to 'all', clears userScrolled/unseenCount, and resets scrollTop.
    await act(async () => { errorsChip.click() })
    expect(errorsChip.getAttribute('aria-pressed')).toBe('true')
    Object.defineProperty(feed, 'scrollTop', { value: 90, writable: true, configurable: true })
    await act(async () => { feed.dispatchEvent(new Event('scroll', { bubbles: true })) })

    const run2Test: TestSummary = { ...baseTest, id: 'run-stream-2', name: 'Run Two' }
    const run2Acc = advanceRunEventStreamAccumulator(createEmptyRunEventStreamAccumulator('run-stream-2'), {
      test: run2Test,
      runStatus: 'RUNNING',
      metrics: { ...goalMetrics, timestamp: '2026-07-30T12:03:00Z' },
      groups: [goalGroup],
      errorPatterns: [],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    const run2Stream = buildRunEventStream({ accumulator: run2Acc, test: run2Test, thresholdAlerts: [] })
    await act(async () => { root.render(<RunEventStreamPanel runId="run-stream-2" stream={run2Stream} />) })

    const allChip = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.startsWith('All'))!
    expect(allChip.getAttribute('aria-pressed')).toBe('true')
    expect(feed.scrollTop).toBe(0)
    expect(container.textContent).not.toContain('Jump to latest')

    // Under StrictMode, effect-based liveAnnouncement never drops newly pinned alert announcements.
    const alert = breach({ test_id: 'run-stream-strict', value: 810, threshold: 500 })
    const strictTest: TestSummary = { ...baseTest, id: 'run-stream-strict' }
    const strictAcc = createEmptyRunEventStreamAccumulator('run-stream-strict')
    const strictStream = buildRunEventStream({ accumulator: strictAcc, test: strictTest, thresholdAlerts: [alert] })
    await act(async () => {
      root.render(
        <StrictMode>
          <RunEventStreamPanel runId="run-stream-strict" stream={strictStream} />
        </StrictMode>,
      )
    })
    const statusRegion = container.querySelector('[role="status"].sr-only')
    expect(statusRegion?.textContent).toContain('P99 latency 810 ms exceeded threshold 500 ms')

    // firstSeenIso preserves true onset time even when firstSeen is a locale clock string.
    const isoAcc = advanceRunEventStreamAccumulator(createEmptyRunEventStreamAccumulator('run-stream-iso'), {
      test: { ...baseTest, id: 'run-stream-iso', started_at: '2026-07-30T12:00:00Z' },
      runStatus: 'RUNNING',
      metrics: { ...goalMetrics, timestamp: '2026-07-30T12:05:00Z' },
      groups: [goalGroup],
      errorPatterns: [{
        id: 'err-iso',
        signature: 'sig-iso',
        title: '502 Bad Gateway',
        group: 'Buyers',
        transaction: 'Checkout',
        count: 3,
        rate: 1,
        firstSeen: '7:02:15 PM',
        firstSeenIso: '2026-07-30T12:02:15Z',
        latestSeen: '7:05:00 PM',
        severity: 'danger',
        statusCode: 502,
      }],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    expect(isoAcc.events[0]?.timestampMs).toBe(Date.parse('2026-07-30T12:02:15Z'))
    expect(isoAcc.events[0]?.elapsedLabel).toBe('+2m 15s')

    // Re-breaching alert with incremented occurrences re-announces in role="status", and multi-item batch adds exact delta to unseenCount.
    const repeatAlert = { ...alert, value: 930, peakValue: 930, occurrences: 2 }
    const repeatStream = buildRunEventStream({ accumulator: strictAcc, test: strictTest, thresholdAlerts: [repeatAlert] })
    await act(async () => {
      root.render(
        <StrictMode>
          <RunEventStreamPanel runId="run-stream-strict" stream={repeatStream} />
        </StrictMode>,
      )
    })
    expect(container.querySelector('[role="status"].sr-only')?.textContent).toContain('P99 latency 930 ms exceeded threshold 500 ms')

    const batchAcc0 = advanceRunEventStreamAccumulator(createEmptyRunEventStreamAccumulator('run-stream-batch'), {
      test: { ...baseTest, id: 'run-stream-batch' },
      runStatus: 'RUNNING',
      metrics: { ...goalMetrics, timestamp: '2026-07-30T12:01:00Z' },
      groups: [goalGroup],
      errorPatterns: [{ id: 'e1', signature: 's1', title: '500 E1', group: 'Buyers', transaction: 'Checkout', count: 1, rate: 1, firstSeen: '12:01:00', latestSeen: '12:01:00', severity: 'danger', statusCode: 500 }],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    const batchStream0 = buildRunEventStream({ accumulator: batchAcc0, test: { ...baseTest, id: 'run-stream-batch' }, thresholdAlerts: [] })
    await act(async () => { root.render(<RunEventStreamPanel runId="run-stream-batch" stream={batchStream0} />) })
    const batchFeed = container.querySelector('.command-event-stream-feed') as HTMLDivElement
    Object.defineProperty(batchFeed, 'scrollTop', { value: 80, writable: true, configurable: true })
    await act(async () => { batchFeed.dispatchEvent(new Event('scroll', { bubbles: true })) })

    const batchAcc1 = advanceRunEventStreamAccumulator(batchAcc0, {
      test: { ...baseTest, id: 'run-stream-batch' },
      runStatus: 'RUNNING',
      metrics: { ...goalMetrics, timestamp: '2026-07-30T12:01:15Z' },
      groups: [goalGroup],
      errorPatterns: [
        { id: 'e2', signature: 's2', title: '502 E2', group: 'Buyers', transaction: 'Checkout', count: 2, rate: 1, firstSeen: '12:01:10', latestSeen: '12:01:10', severity: 'danger', statusCode: 502 },
        { id: 'e3', signature: 's3', title: '503 E3', group: 'Buyers', transaction: 'Checkout', count: 2, rate: 1, firstSeen: '12:01:15', latestSeen: '12:01:15', severity: 'danger', statusCode: 503 },
      ],
      liveStreamState: 'connected',
      observationState: 'current',
    })
    const batchStream1 = buildRunEventStream({ accumulator: batchAcc1, test: { ...baseTest, id: 'run-stream-batch' }, thresholdAlerts: [] })
    await act(async () => { root.render(<RunEventStreamPanel runId="run-stream-batch" stream={batchStream1} />) })
    expect(container.textContent).toContain('Jump to latest (2)')

    // Prepending telemetryDiagnostics preserves existing diag: IDs instead of re-indexing them.
    const diagAcc = createEmptyRunEventStreamAccumulator('run-diag')
    const diagTest: TestSummary = { ...baseTest, id: 'run-diag' }
    const diag1 = {
      test_id: 'run-diag',
      test_name: 'Checkout Load',
      timestamp: '2026-07-30T12:01:00Z',
      diagnostic: { severity: 'warning' as const, summary: 'Sampler delayed', conditions: ['stale_sample'] },
    }
    const diag2 = {
      test_id: 'run-diag',
      test_name: 'Checkout Load',
      timestamp: '2026-07-30T12:02:00Z',
      diagnostic: { severity: 'danger' as const, summary: 'Telemetry dropped', conditions: ['dropped'] },
    }
    const streamBefore = buildRunEventStream({ accumulator: diagAcc, test: diagTest, thresholdAlerts: [], telemetryDiagnostics: [diag1] })
    const streamAfter = buildRunEventStream({ accumulator: diagAcc, test: diagTest, thresholdAlerts: [], telemetryDiagnostics: [diag2, diag1] })
    const id1Before = streamBefore.items.find(item => item.title === 'Sampler delayed')?.id
    const id1After = streamAfter.items.find(item => item.title === 'Sampler delayed')?.id
    expect(id1Before).toBeTruthy()
    expect(id1After).toBe(id1Before)
  })
})
