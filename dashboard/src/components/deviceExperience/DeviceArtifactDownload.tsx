import { useState } from 'react'

import DesktopApiResourceLink from '../DesktopApiResourceLink'
import { deviceArtifactCrossOrigin, deviceArtifactNeedsFetch, deviceArtifactPath, deviceArtifactUrl } from './deviceExperienceApi'

/** A failed download's text, naming the file as what. */
function downloadError(message: string, what: string): string {
  // The status as the fetch fallback ("(403 …)") or the native save
  // ("returned 403 …") words it.
  if (/\b403\b/.test(message)) return `The ${what} needs editor access.`
  if (/\b410\b/.test(message)) return `This ${what} is past its retention.`
  return message
}

interface Props {
  testId: string
  name: string
  /** The file in words, for its errors: "device log", "video". */
  what: string
  label: string
}

/**
 * A device file from the editor-only artifact route: a download
 * link in a browser (opened in a new tab when the API is on another origin,
 * where a browser ignores download); on the desktop app (whose API
 * capability a link cannot carry) the shared desktop resource link saves it
 * through the native bridge.
 */
export default function DeviceArtifactDownload({ testId, name, what, label }: Props) {
  const [error, setError] = useState('')
  if (deviceArtifactNeedsFetch()) {
    return (
      <>
        {/* Each try starts without the last one's error. */}
        <span onClickCapture={() => setError('')}>
          <DesktopApiResourceLink className="btn btn-sm btn-ghost" href={deviceArtifactPath(testId, name)} filename={name} mode="download" onError={message => setError(downloadError(message, what))}>{label}</DesktopApiResourceLink>
        </span>
        {error && <span className="device-log-note" role="alert">{error}</span>}
      </>
    )
  }
  const otherOrigin = deviceArtifactCrossOrigin() !== undefined
  return (
    <a className="btn btn-sm btn-ghost" href={deviceArtifactUrl(testId, name)} download={name} target={otherOrigin ? '_blank' : undefined} rel={otherOrigin ? 'noopener noreferrer' : undefined}>
      {label}
    </a>
  )
}
