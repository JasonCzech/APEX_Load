export type HostedSessionSurface = 'debug' | 'browser_replay' | 'browser_recording'

const DEFAULT_HOST_LOST_MESSAGES: Record<HostedSessionSurface, string> = {
  debug: 'Session host controller was lost; start a new debug session.',
  browser_replay: 'Session host controller was lost; start a new browser replay session.',
  browser_recording: 'Recording session host controller was lost; start a new recording.',
}

interface HttpStatusErrorLike {
  status?: unknown
  code?: unknown
  message?: unknown
}

function asHttpStatusError(err: unknown): HttpStatusErrorLike | null {
  if (!err || typeof err !== 'object') return null
  return err as HttpStatusErrorLike
}

export function isSessionHostLostError(err: unknown): boolean {
  const candidate = asHttpStatusError(err)
  if (!candidate) return false
  return candidate.status === 410 || candidate.code === 'session_host_lost'
}

export function formatSessionHostLostMessage(err: unknown, surface: HostedSessionSurface): string {
  const candidate = asHttpStatusError(err)
  if (candidate && typeof candidate.message === 'string' && candidate.message.trim()) {
    return candidate.message.trim()
  }
  return DEFAULT_HOST_LOST_MESSAGES[surface]
}
