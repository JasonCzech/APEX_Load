import { useEffect, useId, useMemo, useRef, useState } from 'react'
import type { BrowserReplayReport, ScriptDebugSavedRunHeader } from '../types/replay'
import { formatDateTime } from '../utils/dateTime'
import type { DebugRunRecord } from './debuggerExperience'
import { formatSavedRunKindLabel, formatSavedRunOutcomeLabel } from './savedDebugRunModel'
import { buildMultiVUserRunDiff } from './debugConcurrencySummaryModel'
import { formatMsValue, formatNumber } from './runReport/runReportModel'
import PercentileQualityMark from './PercentileQualityMark'
import { Waterfall } from './waterfall/Waterfall'
import { findNode } from './waterfall/analysis'
import { buildDebugRunDiffTree, buildRunDiffOptions, formatDeltaMs, runTransactionRows, type RunDiffEntry, type RunDiffRecordMetadata } from './waterfall/debugRunDiff'
import type { DebugWaterfallNode } from './waterfall/debugTree'
import { TIMING_SOURCE_LABELS, WATERFALL_PHASES, formatWaterfallMs } from './waterfall/phases'
import './DebugRunDiffPanel.css'

function PhaseComparison({ entry }: { entry: RunDiffEntry }) {
  const base = entry.base
  const current = entry.current
  const totals = (row?: RunDiffEntry['base']) => {
    const m = new Map<string, number>()
    for (const s of row?.segments ?? []) m.set(s.key, (m.get(s.key) ?? 0) + s.durationMs)
    return m
  }
  const bt = totals(base)
  const ct = totals(current)
  // Without comparable phases only the total is a real change; per-phase rows
  // show each side's own breakdown with no change column.
  const comparable = entry.phasesComparable
  const keys = WATERFALL_PHASES.filter(p => (bt.get(p.key) ?? 0) > 0 || (ct.get(p.key) ?? 0) > 0)
  const sum = (m: Map<string, number>) => [...m].filter(([k]) => k !== 'total').reduce((s, [, v]) => s + v, 0)
  const bOut = base && comparable ? Math.max(0, base.durationMs - sum(bt)) : 0
  const cOut = current && comparable ? Math.max(0, current.durationMs - sum(ct)) : 0
  return (
    <table className="wf-headers wf-compare-table">
      <caption className="sr-only">Phase comparison</caption>
      <thead>
        <tr><th scope="col">Phase</th><th scope="col">Baseline</th><th scope="col">This run</th><th scope="col">Change</th></tr>
      </thead>
      <tbody>
        {keys.map(p => {
          const b = bt.get(p.key) ?? 0
          const c = ct.get(p.key) ?? 0
          return (
            <tr key={p.key}>
              <th scope="row"><i className={`wf-swatch phase-${p.key}`} aria-hidden="true" /> {p.label}</th>
              <td>{base ? formatWaterfallMs(b) : '—'}</td>
              <td>{current ? formatWaterfallMs(c) : '—'}</td>
              <td>{comparable ? formatDeltaMs(c - b) : '—'}</td>
            </tr>
          )
        })}
        {(bOut >= 0.5 || cOut >= 0.5) && (
          <tr>
            <th scope="row">Outside measured phases</th>
            <td>{formatWaterfallMs(bOut)}</td>
            <td>{formatWaterfallMs(cOut)}</td>
            <td>{formatDeltaMs(cOut - bOut)}</td>
          </tr>
        )}
        <tr>
          <th scope="row">Total</th>
          <td>{base ? formatWaterfallMs(base.durationMs) : '—'}</td>
          <td>{current ? formatWaterfallMs(current.durationMs) : '—'}</td>
          <td>{base && current ? formatDeltaMs(entry.deltaMs) : '—'}</td>
        </tr>
      </tbody>
    </table>
  )
}

const sourceLabel = (row?: RunDiffEntry['base']) => (row ? TIMING_SOURCE_LABELS[row.timingSource].label : '—')
/** Only rows that measured network phases say anything about connection reuse. */
const connectionOf = (row?: RunDiffEntry['base']) => (!row ? '—' : row.timingSource === 'duration' ? 'not observed' : row.connectionReused ? 'reused' : 'new')

function DiffDrawer({ node, entry }: { node: DebugWaterfallNode; entry?: RunDiffEntry }) {
  const base = entry?.base
  const current = entry?.current
  const urlChanged = base && current && base.target !== current.target
  const showConnection = (base && base.timingSource !== 'duration') || (current && current.timingSource !== 'duration')
  return (
    <div className="wf-drawer-inner">
      <header className="wf-drawer-header">
        <div>
          <strong>{node.label}</strong>
          <small>{node.delta?.label ?? 'No comparison for this row'}</small>
        </div>
        <code>{node.delta && node.delta.outcome !== 'added' && node.delta.outcome !== 'removed' ? formatDeltaMs(node.delta.ms) : '—'}</code>
      </header>
      <div className="wf-drawer-panel">
        {entry ? (
          <>
            <dl className="wf-kv">
              <dt>Outcome</dt>
              <dd>{base ? (base.success ? 'Passed' : 'Failed') : 'Not executed'} → {current ? (current.success ? 'Passed' : 'Failed') : 'Not executed'}</dd>
              {(base?.statusCode != null || current?.statusCode != null) && <><dt>HTTP status</dt><dd>{base?.statusCode ?? '—'} → {current?.statusCode ?? '—'}</dd></>}
              <dt>Timing source</dt><dd>{sourceLabel(base)} → {sourceLabel(current)}</dd>
              {showConnection && <><dt>Connection</dt><dd>{connectionOf(base)} → {connectionOf(current)}</dd></>}
              {urlChanged && <><dt>Target</dt><dd>{base!.target} → {current!.target}</dd></>}
            </dl>
            <h5>Phase comparison</h5>
            <PhaseComparison entry={entry} />
            {entry.phasesReason === 'timing sources differ' && (
              <p className="wf-drawer-status">The two runs measured this execution differently ({sourceLabel(base)} vs {sourceLabel(current)}), so only the total is compared.</p>
            )}
            {entry.phasesReason === 'total only' && (
              <p className="wf-drawer-status">One of the runs retained only the total time for this execution, so the change cannot be split into phases.</p>
            )}
          </>
        ) : (
          <p className="wf-drawer-status">
            {node.children.length ? 'The change is this row’s own measured time. Select a request to see its phases side by side.' : 'This row has no counterpart in the other run.'}
          </p>
        )}
      </div>
    </div>
  )
}

/**
 * Debug-run diff (plan D7): overlay two retained runs aligned by action, with
 * a baseline ghost bar, a per-row change bar and a phase-level explanation.
 */
interface SelectableRunOption {
  id: string
  label: string
  savedRunId?: string
  report?: BrowserReplayReport
  record?: RunDiffRecordMetadata
}

export function DebugRunDiffPanel({
  runs,
  current,
  currentRecord,
  savedRuns,
  savedRunRecords,
  loadingSavedRunId,
  savedRunLoadError,
  onLoadSavedRun,
}: {
  runs: readonly DebugRunRecord[]
  current?: BrowserReplayReport | null
  currentRecord?: RunDiffRecordMetadata | null
  savedRuns?: readonly ScriptDebugSavedRunHeader[]
  savedRunRecords?: Readonly<Record<string, DebugRunRecord>>
  loadingSavedRunId?: string | null
  savedRunLoadError?: string
  onLoadSavedRun?: (runId: string) => Promise<void> | void
}) {
  const baseId = useId()
  const requestedSavedIdsRef = useRef<Set<string>>(new Set())
  const options = useMemo<SelectableRunOption[]>(() => {
    const inMem: SelectableRunOption[] = buildRunDiffOptions(runs, current, currentRecord)
    const knownSessionIds = new Set<string>()
    if (current?.replay_session_id) knownSessionIds.add(current.replay_session_id)
    for (const run of runs) {
      knownSessionIds.add(run.id)
      if (run.report.replay_session_id) knownSessionIds.add(run.report.replay_session_id)
    }
    const existingIds = new Set(inMem.map(option => option.id))
    const savedOpts: SelectableRunOption[] = []
    for (const saved of savedRuns || []) {
      if (saved.mode !== 'script_debug') continue
      const optId = `saved:${saved.id}`
      if (existingIds.has(optId)) continue
      if (saved.source_session_id && knownSessionIds.has(saved.source_session_id)) continue
      const loaded = savedRunRecords?.[saved.id]
      const outcomeLabel = formatSavedRunOutcomeLabel(saved.outcome)
      savedOpts.push({
        id: optId,
        savedRunId: saved.id,
        label: `Saved · ${saved.name} · ${formatDateTime(saved.started_at, { milliseconds: false })} · ${formatSavedRunKindLabel(saved)} · ${outcomeLabel}`,
        report: loaded?.report,
        record: loaded,
      })
    }
    return [...inMem, ...savedOpts]
  }, [runs, current, currentRecord, savedRuns, savedRunRecords])
  const [baselineId, setBaselineId] = useState<string | null>(null)
  const [compareId, setCompareId] = useState<string | null>(null)
  const compare = options.find(o => o.id === compareId) ?? options[0]
  const baseline = options.find(o => o.id === baselineId && o.id !== compare?.id) ?? options.find(o => o.id !== compare?.id)
  const [selectedId, setSelectedId] = useState<string | null>(null)

  useEffect(() => {
    if (!onLoadSavedRun) return
    const pending = [compare, baseline].find(opt => opt?.savedRunId && !opt.report)
    if (
      pending?.savedRunId &&
      loadingSavedRunId !== pending.savedRunId &&
      !requestedSavedIdsRef.current.has(pending.savedRunId)
    ) {
      requestedSavedIdsRef.current.add(pending.savedRunId)
      void onLoadSavedRun(pending.savedRunId)
    }
  }, [baseline, compare, loadingSavedRunId, onLoadSavedRun])

  // Keyed on the reports themselves: a streaming current run must not rebuild
  // a comparison between two retained runs.
  const baseReport = baseline?.report
  const compareReport = compare?.report
  const baseRecord = baseline?.record
  const compareRecord = compare?.record
  const diffTree = useMemo(() => {
    if (!baseReport || !compareReport) return null
    return buildDebugRunDiffTree(
      { events: baseReport.events, transactions: runTransactionRows(baseReport, baseRecord), stopped: baseReport.stopped },
      { events: compareReport.events, transactions: runTransactionRows(compareReport, compareRecord), stopped: compareReport.stopped },
    )
  }, [baseReport, compareReport, baseRecord, compareRecord])

  const entryByNodeId = useMemo(() => {
    const map = new Map<string, RunDiffEntry>()
    if (!diffTree) return map
    for (const [p, id] of diffTree.nodeIdByCurrentPosition) {
      const entry = diffTree.diff.byCurrentPosition.get(p)
      if (entry) map.set(id, entry)
    }
    for (const e of diffTree.diff.onlyInBaseline) map.set(`baseline-only:${e.key}`, e)
    return map
  }, [diffTree])

  const multiVUserDeltas = useMemo(() => {
    if (!baseRecord?.concurrencySummary || !compareRecord?.concurrencySummary) return []
    return buildMultiVUserRunDiff(baseRecord.concurrencySummary, compareRecord.concurrencySummary)
  }, [baseRecord?.concurrencySummary, compareRecord?.concurrencySummary])

  if (options.length < 2 || !baseline || !compare) {
    return <p className="wf-empty">Run the script again to compare timing between two runs. The editor keeps the last 5 runs.</p>
  }

  const formatSignedCount = (delta: number) => (delta > 0 ? `+${formatNumber(delta)}` : formatNumber(delta))
  const selected = selectedId && diffTree ? findNode(diffTree.roots, selectedId) : null
  const pendingSavedId =
    (baseline.savedRunId && !baseline.report ? baseline.savedRunId : null) ||
    (compare.savedRunId && !compare.report ? compare.savedRunId : null)
  return (
    <div className="debug-run-diff">
      {/* Outside the keyed waterfall: changing runs must not drop keyboard focus. */}
      <div className="wf-toolbar debug-run-diff-controls" role="group" aria-label="Runs to compare">
        <div className="wf-toolbar-group wf-toolbar-caller">
          <label htmlFor={`${baseId}-baseline`}>Baseline</label>
          <select
            id={`${baseId}-baseline`}
            value={baseline.id}
            title={baseline.label}
            onChange={e => {
              const nextId = e.target.value
              if (nextId.startsWith('saved:')) {
                requestedSavedIdsRef.current.delete(nextId.slice('saved:'.length))
              }
              setBaselineId(nextId)
            }}
          >
            {options.filter(o => o.id !== compare.id).map(o => <option key={o.id} value={o.id}>{o.label}</option>)}
          </select>
          <label htmlFor={`${baseId}-compare`}>Compared with</label>
          <select
            id={`${baseId}-compare`}
            value={compare.id}
            title={compare.label}
            onChange={e => {
              const nextId = e.target.value
              if (nextId.startsWith('saved:')) {
                requestedSavedIdsRef.current.delete(nextId.slice('saved:'.length))
              }
              setCompareId(nextId)
            }}
          >
            {options.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}
          </select>
          <button type="button" className="wf-text-btn" onClick={() => { setBaselineId(compare.id); setCompareId(baseline.id) }}>Swap</button>
        </div>
      </div>
      {!diffTree ? (
        <div className="wf-empty">
          {pendingSavedId && loadingSavedRunId === pendingSavedId && (
            <p role="status">Loading saved run for comparison…</p>
          )}
          {savedRunLoadError && (
            <p role="alert" className="error-message">{savedRunLoadError}</p>
          )}
          {!loadingSavedRunId && !savedRunLoadError && (
            <p>Select two runs with retained executions to compare timing.</p>
          )}
        </div>
      ) : (
        <>
      {multiVUserDeltas.length > 0 && (
        <div className="run-report-table-wrap" role="region" tabIndex={0} aria-label="Multi-VUser metric comparison">
          <table className="run-report-table">
            <caption className="sr-only">Per-row count, failure, and P95 latency deltas across two multi-VUser runs</caption>
            <thead>
              <tr>
                <th scope="col">Kind</th>
                <th scope="col">Phase</th>
                <th scope="col">Name</th>
                <th scope="col">Count (Δ)</th>
                <th scope="col">Failures (Δ)</th>
                <th scope="col">P95 ms (Δ)</th>
              </tr>
            </thead>
            <tbody>
              {multiVUserDeltas.map(row => (
                <tr key={row.key}>
                  <td>{row.kind}</td>
                  <td>{row.phase}</td>
                  <td>{row.name}</td>
                  <td>{formatNumber(row.baselineCount)} → {formatNumber(row.currentCount)} ({formatSignedCount(row.countDelta)})</td>
                  <td>{formatNumber(row.baselineFailures)} → {formatNumber(row.currentFailures)} ({formatSignedCount(row.failuresDelta)})</td>
                  <td>
                    <PercentileQualityMark quality={row.baselineQuality} value={row.baselineP95Ms} />
                    {formatMsValue(row.baselineP95Ms)} → <PercentileQualityMark quality={row.currentQuality} value={row.currentP95Ms} />
                    {formatMsValue(row.currentP95Ms)} ({formatDeltaMs(row.p95DeltaMs)})
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Waterfall<DebugWaterfallNode['payload']>
        key={`${baseline.id}|${compare.id}`}
        roots={diffTree.roots}
        spanMs={diffTree.spanMs}
        ariaLabel="Run comparison"
        selectedId={selectedId}
        onSelect={n => setSelectedId(n.id)}
        sinks={diffTree.sinks}
        sinksLabel="Comparison highlights"
        initialSortMode="chronological"
        drawer={selected ? <DiffDrawer key={selected.id} node={selected as DebugWaterfallNode} entry={entryByNodeId.get(selected.id)} /> : (
          <p className="wf-drawer-status" style={{ padding: 12 }}>Select a row to compare its phases between the two runs. Dashed outlines are the baseline; amber marks extra time, green time saved.</p>
        )}
        emptyMessage="Neither run retained executions to compare."
      />
        </>
      )}
    </div>
  )
}

export default DebugRunDiffPanel
