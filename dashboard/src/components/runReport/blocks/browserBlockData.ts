import { throwIfAborted } from './stageWait'
import type { BlockContext } from './types'

/**
 * Whether the run has a Browser area, as the page decides it
 * (runHasBrowserArea): browser groups, document evidence, a legacy browser
 * summary, or a pinned browser policy.
 */
export function blockRunHasBrowserArea(ctx: BlockContext): boolean {
  if (ctx.hasBrowserEvidence !== undefined) return ctx.hasBrowserEvidence
  const report = ctx.report
  return Boolean(ctx.test?.groups?.some(group => group.protocol === 'browser') || report?.browser_documents || report?.browser_document_evidence !== undefined || report?.overview?.browser
    || report?.manifest?.provenance?.policy_pins?.some(pin => pin.kind === 'browser_policy'))
}

// A Browser block whose card fetches its data asks once per capture: the
// Stage (drawing the card's charts) and the snapshot (building its tables)
// share one request through the capture's context object, which the builder
// hands to both. A new capture is a new context, so nothing goes stale.

const loads = new WeakMap<object, Map<string, Promise<unknown>>>()

/** The data `load` fetches, requested at most once per context and key. */
export function sharedBlockLoad<T>(ctx: object, key: string, load: () => Promise<T>): Promise<T> {
  let byKey = loads.get(ctx)
  if (!byKey) {
    byKey = new Map()
    loads.set(ctx, byKey)
  }
  let pending = byKey.get(key) as Promise<T> | undefined
  if (!pending) {
    pending = load()
    byKey.set(key, pending)
  }
  return pending
}

/** Resolves with `promise`, or rejects as cancelled once `signal` aborts. */
export function abortable<T>(promise: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return promise
  throwIfAborted(signal)
  return new Promise<T>((resolve, reject) => {
    const abort = () => {
      try {
        throwIfAborted(signal)
      } catch (error) {
        reject(error)
      }
    }
    signal.addEventListener('abort', abort, { once: true })
    promise.then(value => {
      signal.removeEventListener('abort', abort)
      resolve(value)
    }, error => {
      signal.removeEventListener('abort', abort)
      reject(error)
    })
  })
}

/** A CSS colour as the stage resolves it: `var(--name, fallback)` read from the host. */
export function resolveStageColor(host: HTMLElement, value: string | null | undefined): string | undefined {
  if (!value) return undefined
  const match = /^var\(\s*(--[\w-]+)\s*(?:,\s*([^)]+))?\)$/.exec(value.trim())
  if (!match) return value
  const resolved = window.getComputedStyle(host).getPropertyValue(match[1]).trim() || host.style.getPropertyValue(match[1]).trim()
  return resolved || match[2]?.trim() || undefined
}
