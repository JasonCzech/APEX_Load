import { isDesktopSurface } from '../../desktop/desktopBridge'
import { API_ORIGIN, apiFetch, hasDesktopApiCapability, request, resolveApiResourceUrl } from '../../hooks/apiClient'
import type { DeviceEvidenceList, DeviceSessionLog, DeviceSessionSteps } from '../../types'

// The Device area's reads: the archive's device sessions with their video,
// screenshots and device logs (view access lists them, editor access
// downloads and reads them), one session's steps, and a page of one
// session's device log.

export const deviceExperienceApi = {
  sessions: (testId: string, signal?: AbortSignal) =>
    request<DeviceEvidenceList>(`/tests/${encodeURIComponent(testId)}/archive/device/sessions`, { signal }),
  steps: (testId: string, sessionKey: string, signal?: AbortSignal) =>
    request<DeviceSessionSteps>(`/tests/${encodeURIComponent(testId)}/archive/device/sessions/${encodeURIComponent(sessionKey)}/steps`, { signal }),
  /** A page of the session's device log (editor access); query is deviceLogQueryString's. */
  log: (testId: string, sessionKey: string, query: string, signal?: AbortSignal) =>
    request<DeviceSessionLog>(`/tests/${encodeURIComponent(testId)}/archive/device/sessions/${encodeURIComponent(sessionKey)}/log${query ? `?${query}` : ''}`, { signal }),
}

/** The editor-only route that serves one device artifact (with range support for video). */
export function deviceArtifactPath(testId: string, artifact: string): string {
  return `/api/v1/tests/${encodeURIComponent(testId)}/archive/device/artifacts/${encodeURIComponent(artifact)}`
}

/**
 * A desktop app sends its API capability in a header, which a media
 * element's own request cannot carry: there the artifact is fetched and
 * shown from memory. A browser points the element at the route, so a video
 * streams and seeks by range.
 */
export function deviceArtifactNeedsFetch(): boolean {
  return isDesktopSurface() || hasDesktopApiCapability()
}

export function deviceArtifactUrl(testId: string, artifact: string): string {
  return resolveApiResourceUrl(deviceArtifactPath(testId, artifact))
}

/** The element's crossOrigin when the API is on another origin (its cookies must go along). */
export function deviceArtifactCrossOrigin(): 'use-credentials' | undefined {
  if (typeof window === 'undefined') return undefined
  try {
    return new URL(API_ORIGIN).origin === window.location.origin ? undefined : 'use-credentials'
  } catch {
    return undefined
  }
}

export async function fetchDeviceArtifactBlob(testId: string, artifact: string, signal?: AbortSignal): Promise<Blob> {
  const response = await apiFetch(deviceArtifactPath(testId, artifact), { signal })
  if (!response.ok) throw new Error(response.status === 403 ? 'Device video and screenshots need editor access.' : response.status === 410 ? 'This device evidence is past its retention.' : `The device artifact could not be loaded (${response.status}).`)
  return response.blob()
}
