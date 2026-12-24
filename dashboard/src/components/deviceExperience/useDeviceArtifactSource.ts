import { useCallback, useEffect, useState } from 'react'

import { getErrorMessage } from '../../utils/errorUtils'
import { deviceArtifactNeedsFetch, deviceArtifactUrl, fetchDeviceArtifactBlob } from './deviceExperienceApi'

/**
 * The address a media element shows a device artifact from: the editor-only
 * route itself in a browser, or the artifact fetched into memory on the
 * desktop app (whose API capability a media request cannot carry). The
 * in-memory copy is released when the artifact changes or the element goes.
 * retry fetches it again after a failure.
 */
export function useDeviceArtifactSource(testId: string, artifact: string | undefined, enabled: boolean): { src?: string; error?: string; loading: boolean; retry: () => void } {
  const fetchFirst = deviceArtifactNeedsFetch()
  const [fetched, setFetched] = useState<{ artifact: string; src?: string; error?: string } | null>(null)
  const [attempt, setAttempt] = useState(0)
  const retry = useCallback(() => {
    setFetched(null)
    setAttempt(current => current + 1)
  }, [])
  useEffect(() => {
    if (!enabled || !artifact || !fetchFirst) return
    const controller = new AbortController()
    let objectURL = ''
    fetchDeviceArtifactBlob(testId, artifact, controller.signal).then(blob => {
      // A fetch that finished after its cleanup ran keeps no copy.
      if (controller.signal.aborted) return
      objectURL = URL.createObjectURL(blob)
      setFetched({ artifact, src: objectURL })
    }).catch(error => {
      if (!controller.signal.aborted) setFetched({ artifact, error: getErrorMessage(error, 'The device artifact could not be loaded.') })
    })
    return () => {
      controller.abort()
      if (objectURL) {
        URL.revokeObjectURL(objectURL)
        // A revoked copy is never shown again: the artifact is fetched anew.
        const revoked = objectURL
        setFetched(current => (current?.src === revoked ? null : current))
      }
    }
  }, [artifact, enabled, fetchFirst, testId, attempt])
  if (!enabled || !artifact) return { loading: false, retry }
  if (!fetchFirst) return { src: deviceArtifactUrl(testId, artifact), loading: false, retry }
  if (fetched?.artifact !== artifact) return { loading: true, retry }
  return { src: fetched.src, error: fetched.error, loading: false, retry }
}
