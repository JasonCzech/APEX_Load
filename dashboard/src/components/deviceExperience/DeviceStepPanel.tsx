import { useEffect, useRef } from 'react'

import type { DeviceStepRow } from '../../types'
import { reportTime } from '../runReport/metricVocabulary'
import DeviceArtifactDownload from './DeviceArtifactDownload'
import { deviceEvidenceExpiryText, outcomeText, stepCrashKind, stepStartedAt, type PlacedStep, type VideoSeek } from './deviceLaneModel'
import { useDeviceArtifactSource } from './useDeviceArtifactSource'

interface Props {
  testId: string
  laneLabel: string
  step: PlacedStep
  origin?: number
  /** Times read as clock times (the timeline's clock axis). */
  clock?: boolean
  canDownload: boolean
  expired?: boolean
  /** When the screenshot stops being shown and is deleted (the list's expires_at). */
  expiresAt?: string
  /** The device evidence list could not be read: what video and screenshots exist, and whether they may be shown, is unknown. */
  evidenceUnavailable?: boolean
  /** The device evidence list is still loading: what video and screenshots exist is not known yet. */
  evidenceLoading?: boolean
  seek?: VideoSeek
  onPlayFromHere?: (seek: VideoSeek) => void
  onClose: () => void
  /**
   * Changes each time the reader selects this step: the panel is then scrolled
   * into view and its heading takes the focus. Absent when the step was shown
   * for another reason (a log line's time), which must not move the page.
   */
  focusRequest?: number
}

const SETTLE_TEXT: Record<string, string> = {
  ready: 'The next screen’s element showed',
  stable: 'The screen stopped changing',
  none: 'The command answered; no screen was waited for',
}

const CRASH_KIND_TEXT: Record<string, string> = {
  app_crash: 'App crash',
  app_not_responding: 'App not responding',
}

function ms(value: number | undefined): string {
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })} ms` : '—'
}

function timings(row: DeviceStepRow): Array<[string, string]> {
  const rows: Array<[string, string]> = [
    ['UI time', row.ready_before_tap ? 'Not timed: its screen was already there' : row.transition === 'not_timed' ? 'Not timed: when its screen came is not known' : ms(row.ui_ms)],
    ['Command time', ms(row.command_ms)],
    ['Network time to the Appium server', ms(row.hub_rtt_ms)],
    ['UI time may be high by up to', ms(row.resolution_ms)],
    ['Step time in the results', ms(row.duration_ms)],
  ]
  if (typeof row.sent_offset_ms === 'number') rows.push(['Time before the command was sent', ms(row.sent_offset_ms)])
  if (row.settle && !row.ready_before_tap && row.transition !== 'not_timed') rows.push(['Timing ended when', SETTLE_TEXT[row.settle] ?? row.settle])
  if (row.screen_read === 'full') rows.push(['Screen read', 'Whole screen (the server refused the quicker read)'])
  if (row.app_state) rows.push(['After the step', row.app_state.charAt(0).toUpperCase() + row.app_state.slice(1)])
  if (row.transition && row.transition !== 'not_timed') rows.push(['Screen changes', row.transition === 'multiple' ? 'Several' : 'One'])
  if (row.network_profile) rows.push(['Network profile', row.network_profile])
  if (row.launch) {
    const mode = row.launch.counted_as || row.launch.mode || 'launch'
    rows.push(['Launch', `${mode}${typeof row.launch.launch_ms === 'number' ? `, ${ms(row.launch.launch_ms)}` : ', not measured'}`])
  }
  return rows
}

/** What limits the step's times, in plain words. */
function timingNotes(row: DeviceStepRow): string[] {
  const notes: string[] = []
  if (row.ready_before_tap) notes.push('The element the step waits for was on the screen before the command, so there was no change to time. The step is judged against no target. In Next screen’s element (params.ready), name one that only the next screen has.')
  if (row.ready_at_first_look) notes.push('The first look after the command already found the screen. It may have come sooner than the UI time says.')
  if (row.idle_wait_included) notes.push('These times may include the driver’s wait for the app to be still. It can add many seconds while something on the screen moves.')
  return notes
}

function StepScreenshot({ testId, artifact, canDownload, expired, expiresAt, evidenceUnavailable, evidenceLoading }: { testId: string; artifact: string; canDownload: boolean; expired: boolean; expiresAt?: string; evidenceUnavailable: boolean; evidenceLoading: boolean }) {
  const source = useDeviceArtifactSource(testId, artifact, canDownload && !expired && !evidenceUnavailable && !evidenceLoading)
  if (evidenceLoading) return <p className="device-video-note">Loading the device evidence list…</p>
  if (evidenceUnavailable) return <p className="device-video-note">The step kept a screenshot, but the device evidence list could not be loaded, so it cannot be shown.</p>
  if (expired) return <p className="device-video-note">The step&apos;s screenshot is past its retention.</p>
  if (!canDownload) return <p className="device-video-note">The step kept a screenshot; viewing it needs editor access.</p>
  if (source.error) {
    return (
      <p className="device-video-note" role="alert">
        {source.error}{' '}
        <button type="button" className="btn btn-sm btn-ghost" onClick={source.retry}>Retry</button>
      </p>
    )
  }
  if (!source.src) return <p className="device-video-note">Loading the screenshot…</p>
  const expiryNote = deviceEvidenceExpiryText('The screenshot', expiresAt)
  return (
    <>
      <img className="device-step-screenshot" src={source.src} alt="Device screen after the step" />
      <p className="device-video-note">{expiryNote && `${expiryNote} `}<DeviceArtifactDownload testId={testId} name={artifact} what="screenshot" label="Download screenshot" /></p>
    </>
  )
}

/**
 * A selected step: its timings, its screenshot and crash excerpt when it has
 * them, and "Play from here", which opens the session's video at the step.
 */
function seekNote(seek: VideoSeek): string {
  const where = seek.byTime ? 'Placed by the step’s start time' : `At ${seek.offsetSeconds.toFixed(1)} s in its video segment`
  const error = Math.max(seek.errorMs ?? 0, seek.byTime ? 1000 : 0)
  if (error > 0) return `${where} (within about ${error.toLocaleString()} ms)`
  return seek.approximate ? `${where} (approximate)` : where
}

export default function DeviceStepPanel({ testId, laneLabel, step, origin, clock = false, canDownload, expired = false, expiresAt, evidenceUnavailable = false, evidenceLoading = false, seek, onPlayFromHere, onClose, focusRequest }: Props) {
  const panel = useRef<HTMLElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const opener = useRef<HTMLElement | null>(null)
  useEffect(() => {
    if (focusRequest === undefined) return
    const active = document.activeElement
    if (active instanceof HTMLElement && active !== document.body && !panel.current?.contains(active)) opener.current = active
    heading.current?.focus({ preventScroll: true })
    panel.current?.scrollIntoView?.({ block: 'nearest' })
  }, [focusRequest])
  const close = () => {
    // Back to what opened the panel; a browser that does not focus a clicked
    // button (Safari) leaves only the step's own bar, still marked selected.
    const target = opener.current?.isConnected ? opener.current : panel.current?.closest('.device-experience')?.querySelector<HTMLElement>('.device-step.is-selected')
    onClose()
    // A panel a log line showed did not move the page, and closing it must not either.
    target?.focus(focusRequest === undefined ? { preventScroll: true } : undefined)
  }
  const { row } = step
  const crash = row.crash
  const outcome = outcomeText(step)
  const playable = Boolean(seek && canDownload && !expired && !evidenceUnavailable && !evidenceLoading)
  return (
    <aside ref={panel} className="device-step-panel run-report-panel" aria-label={`Step ${row.name}`} data-testid="device-step-panel">
      <div className="device-step-panel-header">
        <div>
          <h3 ref={heading} tabIndex={-1}>{row.name || 'Step'}</h3>
          <p className="run-report-muted">
            {laneLabel}
            {row.iteration ? ` · Iteration ${row.iteration}` : ''}
            {` · Started ${reportTime(stepStartedAt(row) ?? step.start, 'hover', { origin, clock })}`}
          </p>
        </div>
        <button type="button" className="btn btn-sm btn-ghost" onClick={close}>Close</button>
      </div>
      <p className={`device-step-outcome device-step-outcome-${step.outcome}`}>{outcome.charAt(0).toUpperCase() + outcome.slice(1)}{row.error ? `: ${row.error}` : ''}</p>
      <dl className="device-step-timings">
        {timings(row).map(([label, value]) => (
          <div key={label}><dt>{label}</dt><dd>{value}</dd></div>
        ))}
      </dl>
      {timingNotes(row).map(note => <p key={note} className="device-video-note" data-testid="device-step-timing-note">{note}</p>)}
      <div className="device-step-actions">
        <button type="button" className="btn btn-sm btn-secondary" disabled={!playable} onClick={() => seek && onPlayFromHere?.(seek)}>Play from here</button>
        {seek && playable && <span className="run-report-muted">{seekNote(seek)}</span>}
        {evidenceLoading && <span className="run-report-muted">Loading the video list…</span>}
        {evidenceUnavailable && <span className="run-report-muted">The device video list could not be loaded.</span>}
        {!evidenceUnavailable && !evidenceLoading && !seek && <span className="run-report-muted">No screen video covers this step.</span>}
        {!evidenceUnavailable && !evidenceLoading && seek && !playable && <span className="run-report-muted">{expired ? 'The video is past its retention.' : 'Video needs editor access.'}</span>}
      </div>
      {row.screenshot && (
        <section className="device-step-section">
          <h4>Screenshot</h4>
          <StepScreenshot testId={testId} artifact={row.screenshot} canDownload={canDownload} expired={expired} expiresAt={expiresAt} evidenceUnavailable={evidenceUnavailable} evidenceLoading={evidenceLoading} />
        </section>
      )}
      {(crash || row.has_crash || row.background_crash) && (
        <section className="device-step-section" aria-label="Crash excerpt">
          <h4>{crash?.closed_from_outside ? 'App closed' : CRASH_KIND_TEXT[stepCrashKind(row) ?? 'app_crash'] ?? 'App crash'}{row.background_crash && !row.has_crash ? ' in a background app' : ''}</h4>
          {crash ? (
            <>
              <dl className="device-step-timings">
                {crash.app && <div><dt>App</dt><dd>{crash.app}</dd></div>}
                {crash.process && crash.process !== crash.app && <div><dt>Process</dt><dd>{crash.process}</dd></div>}
                {crash.exception && <div><dt>Exception</dt><dd className="cell-mono">{crash.exception}</dd></div>}
                {(crash.message || crash.reason) && <div><dt>Message</dt><dd>{crash.message || crash.reason}</dd></div>}
                {crash.note && <div><dt>Note</dt><dd>{crash.note}</dd></div>}
                {crash.timestamp && crash.source === 'app_state' && <div><dt>Found at</dt><dd>{crash.timestamp} (the generator&apos;s clock)</dd></div>}
                {crash.timestamp && crash.source !== 'app_state' && <div><dt>Device log time</dt><dd>{crash.timestamp} (the device&apos;s clock; the lane&apos;s device log, when kept, maps it onto the generator clock)</dd></div>}
                {crash.detected_before_step && <div><dt>Found</dt><dd>Before the step began</dd></div>}
                {crash.events && crash.events > 1 && <div><dt>Events</dt><dd>{crash.events} in this step</dd></div>}
              </dl>
              {(crash.frames?.length || crash.lines?.length) ? (
                <pre className="device-crash-excerpt">{[...(crash.frames ?? []), ...(crash.frames?.length && crash.lines?.length ? [''] : []), ...(crash.lines ?? [])].join('\n')}</pre>
              ) : null}
            </>
          ) : (
            <p className="run-report-muted">{row.has_crash ? 'The excerpt was left out: this response already carries the most crash excerpts it holds.' : 'The step continued; a watched app behind the one in front crashed.'}</p>
          )}
        </section>
      )}
    </aside>
  )
}
