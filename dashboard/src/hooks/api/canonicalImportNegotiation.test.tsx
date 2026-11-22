// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { requestMock, bridgeRequestMock } = vi.hoisted(() => ({
  requestMock: vi.fn(),
  bridgeRequestMock: vi.fn(),
}))

vi.mock('../apiClient', () => ({
  API_ORIGIN: 'http://localhost:8080',
  BASE: '/api/v1',
  apiFetch: vi.fn(),
  request: requestMock,
  trimTrailingSlash: (value: string) => value.replace(/\/+$/, ''),
}))

vi.mock('./browserRecorderBridge', () => ({
  bridgeFetch: vi.fn(),
  bridgeRequest: bridgeRequestMock,
  clearBrowserRecorderBridge: vi.fn(),
  clearBrowserRecorderBridgeSession: vi.fn(),
  pairBrowserRecorderBridge: vi.fn(),
  readBrowserRecorderBridge: () => null,
  subscribeBrowserRecorderBridgeChanges: () => () => {},
  verifyBrowserRecorderBridgeAgent: vi.fn(),
}))

import { useGitHubApi } from './useGitHubApi'
import { useBrowserRecorderApi } from './useBrowserRecorderApi'
import { attestDeviceCaptureImport, deviceCaptureApi } from './deviceCaptureApi'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function canonicalPayload(name: string) {
  const draft = { name, protocol: 'http', version: '1', config: {}, actions: [] }
  return {
    draft,
    wire: {
      response_format: 'canonical-v1',
      scripts: [draft],
      primary_script_index: 0,
      unsupported_from_diagnostics: true,
      diagnostics: [{ element: 'Header', severity: 'info', detail: 'redacted' }],
    },
  }
}

describe('canonical-v1 negotiation on GitHub, Browser Recorder, and Device Capture APIs', () => {
  let githubApi!: ReturnType<typeof useGitHubApi>
  let browserApi!: ReturnType<typeof useBrowserRecorderApi>
  let container: HTMLDivElement
  let root: Root

  function Harness() {
    githubApi = useGitHubApi()
    browserApi = useBrowserRecorderApi()
    return null
  }

  beforeEach(async () => {
    requestMock.mockReset()
    bridgeRequestMock.mockReset()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    await act(async () => {
      root.render(<Harness />)
    })
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  it('requests canonical-v1 and restores aliases for useGitHubApi.importScript', async () => {
    const { draft, wire } = canonicalPayload('GitHub Draft')
    requestMock.mockResolvedValueOnce(wire)
    const result = await githubApi.importScript({
      owner: 'acme',
      repo: 'app',
      path: 'test.jmx',
      ref: 'main',
      project_id: 'project-1',
    })
    expect(requestMock).toHaveBeenCalledWith(
      '/scripts/import/github?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(result.script).toBe(draft)
    expect(result.unsupported_elements).toEqual(['Header [info]: redacted'])
  })

  it('requests canonical-v1 and restores aliases on useBrowserRecorderApi convert, preview, and attest', async () => {
    const previewCase = canonicalPayload('Browser Preview')
    requestMock.mockResolvedValueOnce(previewCase.wire)
    const preview = await browserApi.previewBrowserRecordingConversion('sess-1', { name: 'Browser Preview' })
    expect(requestMock).toHaveBeenLastCalledWith(
      '/browser-recorder/sessions/sess-1/convert/preview?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(preview.script).toBe(previewCase.draft)
    expect(preview.unsupported_elements).toEqual(['Header [info]: redacted'])

    const convertCase = canonicalPayload('Browser Convert')
    requestMock.mockResolvedValueOnce(convertCase.wire)
    const converted = await browserApi.convertBrowserRecording('sess-1', { name: 'Browser Convert' })
    expect(requestMock).toHaveBeenLastCalledWith(
      '/browser-recorder/sessions/sess-1/convert?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(converted.script).toBe(convertCase.draft)

    const attestCase = canonicalPayload('Attested Browser')
    requestMock.mockResolvedValueOnce(attestCase.wire)
    const attested = await browserApi.attestBridgedBrowserRecordingImport([attestCase.draft as never], 'project-1')
    expect(requestMock).toHaveBeenLastCalledWith(
      '/scripts/import/browser-recorder/attest?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(attested.script).toBe(attestCase.draft)
    expect(attested.unsupported_elements).toEqual(['Header [info]: redacted'])
  })

  it('requests canonical-v1 and restores aliases on deviceCaptureApi previewConversion and attestDeviceCaptureImport', async () => {
    const connection = { origin: 'http://127.0.0.1:9229', token: 'tok', session_id: 'bridge-1', paired_at: '2026-11-22T00:00:00Z' }
    const deviceApi = deviceCaptureApi(connection)

    const previewCase = canonicalPayload('Device Preview')
    bridgeRequestMock.mockResolvedValueOnce(previewCase.wire)
    const preview = await deviceApi.previewConversion('cap/1', 'iPhone')
    expect(bridgeRequestMock).toHaveBeenLastCalledWith(
      connection,
      '/recorder/cap%2F1/convert/preview?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(preview.script).toBe(previewCase.draft)
    expect(preview.unsupported_elements).toEqual(['Header [info]: redacted'])

    // Legacy non-canonical agent responses pass through unchanged.
    const legacy = { script: { name: 'Legacy Device' }, scripts: [], warnings: [], stats: {} }
    bridgeRequestMock.mockResolvedValueOnce(legacy)
    expect(await deviceApi.previewConversion('cap-legacy', 'Legacy')).toBe(legacy)

    const attestCase = canonicalPayload('Device Attest')
    requestMock.mockResolvedValueOnce(attestCase.wire)
    const attested = await attestDeviceCaptureImport([attestCase.draft as never], 'project-1')
    expect(requestMock).toHaveBeenLastCalledWith(
      '/scripts/import/browser-recorder/attest?response_format=canonical-v1',
      expect.objectContaining({ method: 'POST' }),
    )
    expect(attested.script).toBe(attestCase.draft)
  })
})
