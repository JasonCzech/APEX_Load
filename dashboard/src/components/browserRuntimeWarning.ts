import type { BrowserReplaySession } from '../types'

// The controller's replay preflight warns "Playwright <engine> runtime is
// unavailable ... Run `npx playwright install <engine>`" when the selected
// engine is not installed (pkg/protocol/browser/pool.go). Such a replay fails
// before any step, so that warning, not an empty tally, explains the outcome.
const RUNTIME_UNAVAILABLE = /runtime is unavailable/i

/** The preflight runtime-unavailable warning carried by a replay session, if any. */
export function browserRuntimeWarning(session: unknown): string | null {
  if (typeof session !== 'object' || session === null) return null
  const warnings = (session as BrowserReplaySession).preflight?.warnings
  if (!Array.isArray(warnings)) return null
  return warnings.find(warning => typeof warning === 'string' && RUNTIME_UNAVAILABLE.test(warning)) ?? null
}

/** Whether a replay error is that runtime-unavailable warning. */
export function isBrowserRuntimeUnavailableError(error: unknown): error is string {
  return typeof error === 'string' && RUNTIME_UNAVAILABLE.test(error)
}

/**
 * The message that explains a finished replay session's failure: its
 * runtime-unavailable preflight warning when no step ran, else its error.
 */
export function replaySessionFailureMessage(
  session: Pick<BrowserReplaySession, 'error' | 'preflight'> | null | undefined,
  events: ReadonlyArray<unknown> | null | undefined,
): string | undefined {
  if (!session) return undefined
  if (!(events ?? []).some(Boolean)) {
    const warning = browserRuntimeWarning(session)
    if (warning) return warning
  }
  return session.error || undefined
}
