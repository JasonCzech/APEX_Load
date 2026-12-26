import { useState } from 'react'

import { deviceArtifactCrossOrigin } from '../deviceExperience/deviceExperienceApi'
import { useDeviceArtifactSource } from '../deviceExperience/useDeviceArtifactSource'
import type { RcaAnalysisResponse, RcaAssessment, RcaDeviceExcerpt, RcaDeviceMedia } from '../../types/rca'
import { formatRcaClock, formatRcaTime, RCA_THROUGHOUT_TEXT, rcaChangedThroughout, rcaSymptomLabel } from './rcaModel'

const pad = (n: number) => String(n).padStart(2, '0')

function offsetText(ms: number): string {
  const s = Math.floor(ms / 1000)
  return `${Math.floor(s / 60)}:${pad(s % 60)}`
}

// RcaMedia is a video opened at the onset, or a screenshot near it, loaded only
// when asked for. The file expires before the analysis does.
function RcaMedia({ testId, media, expired, restricted }: { testId: string; media: RcaDeviceMedia; expired: boolean; restricted: boolean }) {
  const [open, setOpen] = useState(false)
  const [failed, setFailed] = useState(false)
  const source = useDeviceArtifactSource(testId, media.artifact, open && !expired && !restricted)
  const video = media.kind === 'device_video'
  const from = (media.offset_ms ?? 0) / 1000
  const what = video
    ? `Video from ${offsetText(media.offset_ms ?? 0)}, ${formatRcaClock(media.at)}${media.approximate ? ' (where it began is estimated)' : ''}`
    : `Screenshot at ${formatRcaClock(media.at)}`
  const error = source.error || (failed ? 'It could not be shown: the file is gone, past its retention or not playable here.' : '')
  return (
    <li>
      {what}{media.action ? `, ${media.action}` : ''}{' '}
      {expired ? <span className="run-report-muted">expired</span>
        : restricted ? <span className="run-report-muted">needs editor access</span>
          : <button type="button" className="btn btn-sm btn-ghost" aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} ${what}${media.action ? `, ${media.action}` : ''}`} onClick={() => { setOpen(!open); setFailed(false) }}>{open ? 'Hide' : 'Show'}</button>}
      {source.loading && <span role="status"> Loading…</span>}
      {open && error && <p className="run-report-error" role="alert">{error}</p>}
      {open && source.src && !error && (video
        ? <video className="rca-device-media" src={source.src} crossOrigin={deviceArtifactCrossOrigin()} controls muted playsInline preload="metadata" aria-label={what} // Screen recordings have no sound to caption.
          onLoadedMetadata={event => { event.currentTarget.currentTime = from }} onError={() => setFailed(true)} />
        : <img className="rca-device-media" src={source.src} crossOrigin={deviceArtifactCrossOrigin()} alt={what} onError={() => setFailed(true)} />)}
    </li>
  )
}

function RcaDeviceLog({ excerpt }: { excerpt: RcaDeviceExcerpt }) {
  const omitted = excerpt.omitted_lines ?? 0
  return (
    <div>
      <p className="run-report-muted">
        Device log, {formatRcaClock(excerpt.from)} to {formatRcaClock(excerpt.to)}{excerpt.clock_error_ms > 0 ? `, times to within ${excerpt.clock_error_ms} ms` : ''}.
        {omitted > 0 && ` ${omitted} more ${omitted === 1 ? 'line is' : 'lines are'} not shown; crashes and errors come first.`}
        {excerpt.incomplete && ' The log does not hold every line of this time, so a crash or an error may be missing.'}
      </p>
      {excerpt.lines.length === 0
        ? <p>{omitted > 0 ? 'None of its lines are shown: another log of this device had more to tell.' : excerpt.incomplete ? 'It holds no line of this time.' : 'The device logged nothing in this time.'}</p>
        : <div className="rca-device-log" role="region" tabIndex={0} aria-label="Device log lines"><pre>{excerpt.lines.map(line => `${line.at ? formatRcaClock(line.at) : '-'}  ${line.crash ? '[crash] ' : ''}${line.text}`).join('\n')}</pre></div>}
    </div>
  )
}

// One virtual user can drive several devices, one after another or side by side,
// so its session key alone does not name one.
const momentKey = (x: RcaDeviceExcerpt | RcaDeviceMedia) => JSON.stringify([x.session_key, x.device, x.anomaly_id])

// RcaDevices shows what the mobile devices logged and showed around the
// symptoms' onsets. It illustrates the analysis and is no evidence for it.
export default function RcaDevices({ testId, response, assessment }: { testId: string; response: RcaAnalysisResponse; assessment: RcaAssessment }) {
  const excerpts = response.device_excerpts || []
  const media = response.device_media || []
  const restricted = response.device_evidence_restricted === true
  const devices = new Map([...excerpts, ...media].map(x => [momentKey(x), x]))
  if (devices.size === 0 && !restricted) return null
  return (
    <details data-report-focus="rca-devices">
      <summary>Devices at the symptom{devices.size > 0 ? ` (${devices.size})` : ''}</summary>
      <p className="run-report-muted">What the devices logged and showed around the onset. It is here to read: no hypothesis rests on it.</p>
      {restricted && <p role="note">Device logs, video and screenshots need editor access to this project.</p>}
      {[...devices.entries()].map(([key, device]) => {
        const anomaly = assessment.anomalies.find(a => a.id === device.anomaly_id)
        const shown = media.filter(m => momentKey(m) === key)
        return (
          <div key={key}>
            <p><strong>{device.device}</strong> (virtual user {device.vuser_id}{device.group ? `, ${device.group}` : ''}){anomaly ? `, at ${rcaSymptomLabel(assessment, anomaly.id)}${rcaChangedThroughout(assessment, anomaly) ? `, which ${RCA_THROUGHOUT_TEXT}` : ' from'} ${formatRcaTime(anomaly.onset)}` : ''}</p>
            {shown.length > 0 && <ul>{shown.map(m => <RcaMedia key={m.artifact} testId={testId} media={m} expired={response.device_media_expired === true} restricted={restricted} />)}</ul>}
            {excerpts.filter(e => momentKey(e) === key).map(e => <RcaDeviceLog key={e.log} excerpt={e} />)}
          </div>
        )
      })}
    </details>
  )
}
