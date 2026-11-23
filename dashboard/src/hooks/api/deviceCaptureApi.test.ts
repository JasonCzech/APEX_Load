// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from 'vitest'

import type { BrowserRecorderBridgeConnection } from './browserRecorderBridge'
import { deviceCaptureApi } from './deviceCaptureApi'

const connection: BrowserRecorderBridgeConnection = {
  origin: 'http://127.0.0.1:49152',
  token: 'tok-1',
  session_id: 'session-1',
  paired_at: '2026-11-22T00:00:00Z',
}

describe('deviceCaptureApi.previewConversion', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('accepts either a legacy script name string or structured conversion options', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      new Response(JSON.stringify({ scripts: [], warnings: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    const api = deviceCaptureApi(connection)
    await api.previewConversion('cap-1', 'Legacy Name')
    await api.previewConversion('cap-2', {
      name: 'Structured Name',
      parameterize: true,
      http_version_mode: 'exact',
    })
    await api.previewConversion('cap-3')

    expect(fetchMock).toHaveBeenCalledTimes(3)
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({ name: 'Legacy Name' })
    expect(JSON.parse(String(fetchMock.mock.calls[1][1]?.body))).toEqual({
      name: 'Structured Name',
      parameterize: true,
      http_version_mode: 'exact',
    })
    expect(JSON.parse(String(fetchMock.mock.calls[2][1]?.body))).toEqual({})
  })
})
