import { describe, expect, it } from 'vitest'

import { ApiError } from '../hooks/apiClient'
import { formatSessionHostLostMessage, isSessionHostLostError } from './sessionErrors'

describe('sessionErrors', () => {
  it('identifies HTTP 410 and session_host_lost ApiError instances', () => {
    expect(isSessionHostLostError(new ApiError('gone', 410))).toBe(true)
    expect(isSessionHostLostError(new ApiError('lost', 409, { code: 'session_host_lost' }))).toBe(true)
    expect(isSessionHostLostError(new ApiError('missing', 404))).toBe(false)
    expect(isSessionHostLostError(new Error('HTTP 410'))).toBe(false)
  })

  it('formats explicit server detail or a surface-specific fallback message', () => {
    const detailed = new ApiError('session host controller was lost; start a new session', 410, {
      code: 'session_host_lost',
    })
    expect(formatSessionHostLostMessage(detailed, 'debug')).toBe('session host controller was lost; start a new session')

    const empty = new ApiError('', 410)
    expect(formatSessionHostLostMessage(empty, 'debug')).toContain('debug session')
    expect(formatSessionHostLostMessage(empty, 'browser_replay')).toContain('browser replay session')
    expect(formatSessionHostLostMessage(empty, 'browser_recording')).toContain('Recording session host controller was lost')
  })
})
