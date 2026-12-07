/** How long a stage may take to draw before its capture fails. */
export const STAGE_TIMEOUT_MS = 10_000
const POLL_MS = 60

export class CaptureCancelledError extends Error {
  constructor() {
    super('Capture cancelled.')
    this.name = 'AbortError'
  }
}

export function throwIfAborted(signal?: AbortSignal) {
  if (signal?.aborted) throw new CaptureCancelledError()
}

/**
 * Resolves with the stage's settled state once `read` returns the same
 * non-null signature on two polls in a row (charts redraw once after they
 * measure their width, and a zoomed timeline once more after its window is
 * placed). Rejects on timeout or abort.
 */
export function waitForStableStage<T extends string>(read: () => T | null, options: { signal?: AbortSignal; timeoutMs?: number } = {}): Promise<T> {
  const timeoutMs = options.timeoutMs ?? STAGE_TIMEOUT_MS
  return new Promise<T>((resolve, reject) => {
    const started = Date.now()
    let previous: T | null = null
    let timer = 0
    const finish = () => {
      window.clearTimeout(timer)
      options.signal?.removeEventListener('abort', abort)
    }
    const abort = () => {
      finish()
      reject(new CaptureCancelledError())
    }
    if (options.signal?.aborted) {
      reject(new CaptureCancelledError())
      return
    }
    options.signal?.addEventListener('abort', abort, { once: true })
    const poll = () => {
      const current = read()
      if (current !== null && current === previous) {
        finish()
        resolve(current)
        return
      }
      previous = current
      if (Date.now() - started > timeoutMs) {
        finish()
        reject(new Error('The card did not finish drawing in time.'))
        return
      }
      timer = window.setTimeout(poll, POLL_MS)
    }
    poll()
  })
}
