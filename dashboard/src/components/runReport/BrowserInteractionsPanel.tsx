import { useEffect, useMemo, useRef, useState } from 'react'

import { getErrorMessage } from '../../utils/errorUtils'
import { INTERACTION_CAPTURE_SETTING_HINT } from '../browserCaptureSettings'
import Notice from '../ux/Notice'
import { BROWSER_INTERACTION_PATTERN_LABELS as PATTERN_LABELS, browserInteractionsApi, interactionLabel as label, interactionScrollRange as scrollRange, type BrowserInteractionAnalysis, type BrowserInteractionHeatmap } from './browserInteractionsModel'

// Browser interaction patterns and heatmaps (E4) from a run's archived
// interaction evidence: measured patterns with their thresholds, and an
// abstract dispatch grid per compatible layout.

export type { BrowserInteractionAnalysis, BrowserInteractionHeatmap, BrowserInteractionPattern } from './browserInteractionsModel'

const BROWSER_INTERACTIONS_POLL_MS = 3000

// HeatmapGrid draws the occupied cells of one map on its abstract grid; the
// cell's opacity follows its share of the busiest cell.
export function HeatmapGrid({ map }: { map: BrowserInteractionHeatmap }) {
  const max = useMemo(() => map.cells.reduce((value, cell) => Math.max(value, cell[2]), 0), [map.cells])
  const aspect = map.viewport_height / Math.max(1, map.viewport_width)
  const width = 256
  const height = Math.round(width * aspect)
  return (
    <svg role="img" aria-label={`Dispatch grid for ${map.route || 'unknown route'}: ${map.points} gestures in ${map.cells.length} cells`} width={width} height={height}
      viewBox={`0 0 ${map.columns} ${map.rows}`} preserveAspectRatio="none" className="interaction-heatmap">
      <rect x={0} y={0} width={map.columns} height={map.rows} fill="var(--bg-elevated, transparent)" stroke="var(--border, currentColor)" strokeWidth={0.2} />
      {map.cells.map(([row, column, count]) => (
        <rect key={`${row}-${column}`} data-cell={`${row},${column}`} x={column} y={row} width={1} height={1} fill="var(--accent, #2563eb)" fillOpacity={0.2 + 0.8 * (count / Math.max(1, max))}>
          <title>{`${count} gesture${count === 1 ? '' : 's'}`}</title>
        </rect>
      ))}
    </svg>
  )
}

export default function BrowserInteractionsPanel({ testId }: { testId: string }) {
  const [analysis, setAnalysis] = useState<BrowserInteractionAnalysis | null>(null)
  const [error, setError] = useState<{ state: 'missing' | 'not_finalized' | 'error'; detail: string } | null>(null)
  const [loading, setLoading] = useState(true)
  const [attempt, setAttempt] = useState(0)
  const loadedRunIdRef = useRef<string | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    if (loadedRunIdRef.current !== testId) {
      setAnalysis(null)
      setLoading(true)
    }
    setError(null)
    browserInteractionsApi.get(testId, controller.signal)
      .then(next => {
        if (!controller.signal.aborted) {
          loadedRunIdRef.current = testId
          setAnalysis(next)
        }
      })
      .catch(err => {
        if (controller.signal.aborted) return
        loadedRunIdRef.current = null
        setAnalysis(null)
        // A run without a finalized archive is a state, said plainly; the
        // server's text for anything else stays behind the notice's details.
        const status = (err as { status?: unknown } | null)?.status
        const detail = getErrorMessage(err, 'Unable to load interaction patterns')
        setError({ state: status === 404 && /archive not found/i.test(detail) ? 'missing' : status === 409 ? 'not_finalized' : 'error', detail })
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [testId, attempt])

  const isProvisional = Boolean(analysis?.provisional)
  useEffect(() => {
    if (!isProvisional) return
    const timer = window.setTimeout(() => setAttempt(value => value + 1), BROWSER_INTERACTIONS_POLL_MS)
    return () => window.clearTimeout(timer)
  }, [isProvisional, analysis])

  if (loading && !analysis) return <p role="status">Loading interaction patterns…</p>
  if (error?.state === 'missing') return <section className="run-report-panel" aria-label="Interaction patterns"><h2>Interaction patterns</h2><p role="note">This run's saved archive is not available yet (it may still be publishing), so no interaction patterns can be shown. <button type="button" className="btn btn-secondary" onClick={() => setAttempt(value => value + 1)}>Check again</button></p></section>
  if (error?.state === 'not_finalized') return <section className="run-report-panel" aria-label="Interaction patterns"><h2>Interaction patterns</h2><p role="note">Interaction patterns appear once the run's archive is finalized. <button type="button" className="btn btn-secondary" onClick={() => setAttempt(value => value + 1)}>Check again</button></p></section>
  if (error) return <Notice tone="error" title="Interaction patterns could not be loaded" details={error.detail} action={<button type="button" className="btn btn-secondary" onClick={() => setAttempt(value => value + 1)}>Retry interaction patterns</button>} />
  if (!analysis || analysis.status === 'not_captured') return <section className="run-report-panel" aria-label="Interaction patterns" data-provisional={isProvisional ? 'true' : undefined}><h2>Interaction patterns</h2>{isProvisional && <p role="note" className="run-report-provisional-notice">Provisional live interaction patterns and heatmaps (non-verdict) — updated during the run and replaced when the archive is finalized.{analysis?.live_truncated ? ' Live interaction evidence reached its in-memory bound (live_truncated).' : ''}</p>}<p>This run recorded no interaction evidence. {INTERACTION_CAPTURE_SETTING_HINT}</p></section>
  if (analysis.status === 'unavailable') return <section className="run-report-panel" aria-label="Interaction patterns" data-provisional={isProvisional ? 'true' : undefined}><h2>Interaction patterns</h2>{isProvisional && <p role="note" className="run-report-provisional-notice">Provisional live interaction patterns and heatmaps (non-verdict) — updated during the run and replaced when the archive is finalized.{analysis.live_truncated ? ' Live interaction evidence reached its in-memory bound (live_truncated).' : ''}</p>}<p role="note">The run captured interaction evidence, but none reached its archive{analysis.coverage?.dropped ? ` (${analysis.coverage.dropped} gestures lost)` : ''}, so no pattern or heatmap can be shown.</p></section>
  // A response without its coverage or thresholds is not an analysis this
  // panel can show; say so rather than fail the report around it.
  if (!analysis.coverage || !analysis.thresholds) return <p className="run-report-error" role="alert">The interaction analysis could not be read.</p>
  const { coverage, thresholds } = analysis
  // A list a server leaves out is empty, never a crash.
  const patterns = analysis.patterns ?? []
  const heatmaps = analysis.heatmaps ?? []
  const excluded = Object.entries(coverage.excluded || {})
  const qualified = analysis.version === 'browser_interaction_patterns.v3' || analysis.version === 'browser_interaction_patterns.v4'
  const patternExcluded = Object.entries(coverage.pattern_excluded || {})
  return (
    <section className="run-report-panel" aria-label="Interaction patterns" data-provisional={isProvisional ? 'true' : undefined}>
      <h2>Interaction patterns</h2>
      {isProvisional && <p role="note" className="run-report-provisional-notice">Provisional live interaction patterns and heatmaps (non-verdict) — updated during the run and replaced when the archive is finalized.{analysis.live_truncated ? ' Live interaction evidence reached its in-memory bound (live_truncated).' : ''}</p>}
      <p className="run-report-muted">
        {coverage.interactions} recorded gestures ({Object.entries(coverage.by_provenance).map(([provenance, count]) => `${count} ${provenance}`).join(', ') || 'none'}); {coverage.mapped} mapped{(coverage.mapped_via_transform ?? 0) > 0 ? ` (${coverage.mapped_via_transform} via child-frame transform)` : ''}.
        {coverage.dropped > 0 ? ` ${coverage.dropped} gestures were dropped by capture bounds or lost before the archive.` : ''}{coverage.incomplete ? ' Some interaction evidence is incomplete.' : ''}
        {!qualified && <>{' '}A repeat is at least {thresholds.repeat_min_gestures} click, tap or check gestures within {thresholds.repeat_window_ms} ms and {thresholds.repeat_radius_px} CSS px (or with one action name, gesture kind and target when no point was dispatched).</>}
      </p>
      {qualified && <p className="run-report-muted">{coverage.pattern_eligible ?? 0} {(coverage.pattern_eligible ?? 0) === 1 ? 'gesture qualifies' : 'gestures qualify'} for patterns. Repeats require the same authored step within {thresholds.repeat_window_ms} ms of native dispatch and {thresholds.repeat_radius_px} CSS px, with compatible geometry. Engine retries are separate.</p>}
      {(coverage.pattern_truncated ?? 0) > 0 && <p className="run-report-muted">Pattern sample retained {coverage.pattern_retained ?? 0} of {coverage.streamed_interactions ?? coverage.interactions} streamed interactions ({coverage.pattern_truncated} beyond pattern sample).</p>}
      {patternExcluded.length > 0 && <p className="run-report-muted">Excluded from patterns: {patternExcluded.map(([reason, count]) => `${count} ${label(reason)}`).join(', ')}.</p>}
      {patterns.length === 0 ? <p>{qualified && !coverage.pattern_eligible ? 'No gestures qualified for pattern analysis.' : 'No pattern was found.'}</p> : (
        <div className="run-report-table-wrap">
          <table className="run-report-table" data-table-pagination="off" aria-label="Interaction patterns found">
            <thead><tr><th scope="col">Pattern</th><th scope="col">Provenance</th><th scope="col">Route</th><th scope="col">Action</th><th scope="col">Gestures</th><th scope="col">Detail</th></tr></thead>
            <tbody>{patterns.map(pattern => <tr key={pattern.id} data-pattern={pattern.kind}>
              <th scope="row">{PATTERN_LABELS[pattern.kind] || label(pattern.kind)}</th><td>{pattern.provenance}</td><td>{pattern.route || '—'}</td>
              <td>{pattern.action_name || '—'}{pattern.authored_step && <><br /><small>Step <code>{pattern.authored_step.step_path}</code></small></>}</td><td>{pattern.count}{pattern.members_truncated && <><br /><small>{pattern.interactions.length} of {pattern.count} IDs listed</small></>}</td><td>{pattern.detail}{pattern.outcome_kind && <><br /><small>Outcome <code>{pattern.outcome_kind}[{pattern.outcome_index ?? 0}]</code></small></>}</td>
            </tr>)}</tbody>
          </table>
        </div>
      )}
      {heatmaps.length > 0 && <div className="interaction-heatmaps">
        {heatmaps.map(map => {
          const keyboardGestures = (map.targets ?? []).reduce((sum, target) => sum + target.count, 0)
          return <figure key={map.key} data-heatmap={map.key}>
          {map.points > 0 && <HeatmapGrid map={map} />}
          <figcaption>
            {map.route || 'Unknown route'} · {map.viewport_width}×{map.viewport_height} {map.orientation}{map.device_scale_factor ? ` @${map.device_scale_factor}x` : ''} · {map.engine} / {map.device_profile || 'default'} · layout {map.layout_revision || 'unknown'} · {map.points} pointer gestures{keyboardGestures > 0 ? ` · ${keyboardGestures} keyboard gestures (${map.points + keyboardGestures} total)` : ''}
            {map.scroll && <span className="run-report-muted"> · recorded scroll offsets {scrollRange(map.scroll)}</span>}
            {map.observation && <span className="run-report-muted"> · {map.observation === 'native_dispatch' ? 'native dispatch geometry' : map.observation === 'post_action' ? 'historical post-action geometry' : 'geometry observation unavailable'}</span>}
            {map.notes?.map(note => <span key={note} className="run-report-muted"> · {note}</span>)}
          </figcaption>
          {(map.targets?.length ?? 0) > 0 && <div className="run-report-table-wrap"><table className="run-report-table" data-table-pagination="off" aria-label="Keyboard targets"><thead><tr><th scope="col">Target role</th><th scope="col">Label (hashed)</th><th scope="col">Gestures</th></tr></thead>
            <tbody>{map.targets!.map(target => <tr key={`${target.role}-${target.label_sha256 || ''}`}><td>{target.role}</td><td><code>{target.label_sha256 ? target.label_sha256.slice(0, 12) : '—'}</code></td><td>{target.count}</td></tr>)}</tbody></table></div>}
        </figure>
        })}
      </div>}
      {excluded.length > 0 && <p className="run-report-muted">Not mapped: {excluded.map(([reason, count]) => `${count} ${label(reason)}`).join(', ')}.</p>}
      {analysis.limitations?.map(limitation => <p key={limitation} className="run-report-muted" role="note">{label(limitation)}</p>)}
      <ul className="run-report-muted">{(analysis.notes ?? []).map(note => <li key={note}>{note}</li>)}</ul>
    </section>
  )
}
