import { useEffect, useRef, useState } from 'react'

import type { DeviceEvidenceArtifactEntry } from '../../types'
import DeviceArtifactDownload from './DeviceArtifactDownload'
import { deviceArtifactCrossOrigin, deviceArtifactNeedsFetch } from './deviceExperienceApi'
import { deviceEvidenceExpiryText } from './deviceLaneModel'
import { useDeviceArtifactSource } from './useDeviceArtifactSource'

/** A request to show a segment from an offset; nonce makes a repeat request seek again. */
export interface DeviceVideoRequest {
  artifact: string
  offsetSeconds: number
  nonce: number
}

interface Props {
  testId: string
  laneLabel: string
  segments: DeviceEvidenceArtifactEntry[]
  canDownload: boolean
  expired?: boolean
  /** When the video stops being shown and is deleted (the list's expires_at). */
  expiresAt?: string
  /** The device evidence list could not be read: what video exists is unknown. */
  evidenceUnavailable?: boolean
  /** The device evidence list is still loading: what video exists is not known yet. */
  evidenceLoading?: boolean
  request?: DeviceVideoRequest
}

function clock(seconds: number): string {
  const whole = Math.max(0, Math.floor(seconds))
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, '0')}`
}

function segmentText(segment: DeviceEvidenceArtifactEntry, index: number): string {
  const from = Date.parse(segment.started_at ?? '')
  const to = Date.parse(segment.ended_at ?? '')
  const length = Number.isFinite(from) && Number.isFinite(to) && to > from ? ` (${clock((to - from) / 1000)})` : ''
  return `Segment ${index + 1}${length}${segment.partial ? ', cut short' : ''}`
}

/**
 * The session's screen recording: a standard video element on the
 * editor-only artifact route, opened at a step's offset by "Play from
 * here". A viewer sees why it is not shown. The desktop app fetches a whole
 * segment into memory before it can show it, so there a segment loads only
 * when asked ("Play from here" or "Load video"), never by opening the area
 * or choosing another lane or segment.
 */
export default function DeviceVideoPlayer({ testId, laneLabel, segments, canDownload, expired = false, expiresAt, evidenceUnavailable = false, evidenceLoading = false, request }: Props) {
  const [chosen, setChosen] = useState<string | undefined>(undefined)
  // The segment the user asked to load (desktop app only).
  const [asked, setAsked] = useState<string | undefined>(undefined)
  const artifact = chosen ?? request?.artifact ?? segments[0]?.name
  const available = canDownload && !expired && segments.length > 0
  const fetchFirst = deviceArtifactNeedsFetch()
  const source = useDeviceArtifactSource(testId, artifact, available && (!fetchFirst || asked === artifact))
  const video = useRef<HTMLVideoElement | null>(null)
  const pending = useRef<number | undefined>(undefined)
  // The segment the player gave an error for: it could not be loaded, or not be played.
  const [unplayable, setUnplayable] = useState<string | undefined>(undefined)
  // Play from here on a segment whose fetch failed fetches it again.
  const failedFetch = useRef<string | undefined>(undefined)
  failedFetch.current = source.error ? artifact : undefined
  const retryFetch = source.retry

  // A request seeks once its segment's metadata is in (now, when it already is).
  useEffect(() => {
    if (!request) return
    setChosen(request.artifact)
    setAsked(request.artifact)
    if (failedFetch.current === request.artifact) retryFetch()
    pending.current = request.offsetSeconds
    const element = video.current
    if (element && element.readyState >= 1 && element.dataset.artifact === request.artifact) {
      element.currentTime = request.offsetSeconds
      pending.current = undefined
      void element.play?.()?.catch(() => undefined)
    }
  }, [request, retryFetch])

  if (evidenceLoading) {
    return <p className="device-video-note" role="note">Loading the video list…</p>
  }
  if (evidenceUnavailable) {
    return <p className="device-video-note" role="note">The device video list could not be loaded, so the screen video of {laneLabel} cannot be shown.</p>
  }
  if (segments.length === 0) {
    return <p className="device-video-note" role="note">No screen video was kept for {laneLabel}.</p>
  }
  if (expired) {
    return <p className="device-video-note" role="note">The screen video of {laneLabel} is past its retention and is no longer served.</p>
  }
  if (!canDownload) {
    return <p className="device-video-note" role="note">Screen video needs editor access to this project. You can still read the steps and their timings.</p>
  }
  const expiryNote = deviceEvidenceExpiryText('The video', expiresAt)
  return (
    <div className="device-video" data-testid="device-video">
      <div className="device-video-toolbar">
        <label>
          Video segment
          <select value={artifact} onChange={event => { pending.current = undefined; setChosen(event.target.value) }}>
            {segments.map((segment, index) => <option key={segment.name} value={segment.name}>{segmentText(segment, index)}</option>)}
          </select>
        </label>
        {artifact && <DeviceArtifactDownload key={artifact} testId={testId} name={artifact} what="video" label="Download segment" />}
      </div>
      {expiryNote && <p className="device-video-note" role="note" data-testid="device-video-expiry">{expiryNote}</p>}
      {fetchFirst && asked !== artifact && (
        <p className="device-video-note">
          <button type="button" className="btn btn-sm btn-secondary" onClick={() => setAsked(artifact)}>Load video</button>
          {' '}A segment loads when you ask for it or play a step from it.
        </p>
      )}
      {source.error && (
        <p className="device-video-note" role="alert">
          {source.error}{' '}
          <button type="button" className="btn btn-sm btn-ghost" onClick={source.retry}>Retry</button>
        </p>
      )}
      {source.loading && <p className="device-video-note">Loading the video…</p>}
      {source.src && unplayable === artifact && (
        <p className="device-video-note" role="alert">
          The video could not be loaded or played here. Use Download segment and open the file in a video player. If the download fails too, reload the page.
        </p>
      )}
      {source.src && (
        <video
          ref={video}
          key={artifact}
          data-artifact={artifact}
          className="device-video-player"
          src={source.src}
          // A clip fetched into memory (blob:) needs no cookies.
          crossOrigin={fetchFirst ? undefined : deviceArtifactCrossOrigin()}
          controls
          // Screen recordings have no sound, so there is nothing to caption.
          muted
          preload="metadata"
          playsInline
          aria-label={`Screen video of ${laneLabel}`}
          onError={() => setUnplayable(artifact)}
          onLoadedMetadata={event => {
            setUnplayable(undefined)
            if (pending.current === undefined) return
            event.currentTarget.currentTime = pending.current
            pending.current = undefined
            void event.currentTarget.play?.()?.catch(() => undefined)
          }}
        />
      )}
    </div>
  )
}
