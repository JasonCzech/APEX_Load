// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DeviceEvidenceArtifactEntry } from '../../types'

// The desktop app: a media request cannot carry its API capability, so a
// segment is fetched into memory before it is shown.
const api = vi.hoisted(() => ({ fetchBlob: vi.fn() }))
vi.mock('./deviceExperienceApi', () => ({
  deviceArtifactNeedsFetch: () => true,
  deviceArtifactUrl: () => 'http://api.test/never-used',
  deviceArtifactCrossOrigin: () => undefined,
  fetchDeviceArtifactBlob: api.fetchBlob,
}))

import DeviceVideoPlayer from './DeviceVideoPlayer'

const segments: DeviceEvidenceArtifactEntry[] = [
  { name: 'seg-1.mp4', kind: 'device_video', sequence: 1, bytes: 10 },
  { name: 'seg-2.mp4', kind: 'device_video', sequence: 2, bytes: 10 },
]

describe('DeviceVideoPlayer on the desktop app', () => {
  let container: HTMLDivElement
  let root: Root
  let created: number
  const createObjectURL = vi.fn(() => `blob:segment-${++created}`)
  const revokeObjectURL = vi.fn()

  beforeEach(() => {
    created = 0
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    Object.assign(URL, { createObjectURL, revokeObjectURL })
    api.fetchBlob.mockResolvedValue(new Blob(['video']))
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label)
  const render = (request?: { artifact: string; offsetSeconds: number; nonce: number }) => act(async () => {
    root.render(<DeviceVideoPlayer testId="run-1" laneLabel="Pixel 8" segments={segments} canDownload request={request} />)
  })

  it('loads a segment only when asked, never by showing it or choosing another, and releases it', async () => {
    await render()
    expect(api.fetchBlob).not.toHaveBeenCalled()
    expect(container.querySelector('video')).toBeNull()
    await act(async () => button('Load video')!.click())
    expect(api.fetchBlob).toHaveBeenCalledTimes(1)
    expect(api.fetchBlob).toHaveBeenCalledWith('run-1', 'seg-1.mp4', expect.any(AbortSignal))
    expect(container.querySelector('video')?.getAttribute('src')).toBe('blob:segment-1')

    // Another segment is not fetched until asked; the one shown is released.
    const select = container.querySelector('select')!
    await act(async () => {
      select.value = 'seg-2.mp4'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(api.fetchBlob).toHaveBeenCalledTimes(1)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:segment-1')
    expect(button('Load video')).toBeTruthy()

    await act(async () => button('Load video')!.click())
    expect(api.fetchBlob).toHaveBeenLastCalledWith('run-1', 'seg-2.mp4', expect.any(AbortSignal))
    act(() => root.unmount())
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:segment-2')
    root = createRoot(container)
  })

  it('says when the browser cannot play a segment, and offers it as a download', async () => {
    await render({ artifact: 'seg-1.mp4', offsetSeconds: 0, nonce: 1 })
    expect(container.querySelector('[role="alert"]')).toBeNull()
    await act(async () => { container.querySelector('video')!.dispatchEvent(new Event('error')) })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('This browser could not play the video.')
    expect(container.querySelector('a[download="seg-1.mp4"]')?.getAttribute('href')).toBe('blob:segment-1')
  })

  it('loads the segment "Play from here" asks for', async () => {
    await render({ artifact: 'seg-2.mp4', offsetSeconds: 3, nonce: 1 })
    expect(api.fetchBlob).toHaveBeenCalledWith('run-1', 'seg-2.mp4', expect.any(AbortSignal))
    expect(container.querySelector('video')?.dataset.artifact).toBe('seg-2.mp4')
  })

  it('keeps no copy of a segment whose fetch finished after it was left', async () => {
    let finish: (blob: Blob) => void = () => undefined
    api.fetchBlob.mockImplementation(() => new Promise<Blob>(resolve => { finish = resolve }))
    await render()
    await act(async () => button('Load video')!.click())
    act(() => root.unmount())
    await act(async () => { finish(new Blob(['late'])) })
    expect(createObjectURL).not.toHaveBeenCalled()
    expect(revokeObjectURL).not.toHaveBeenCalled()
    root = createRoot(container)
  })

  it('fetches a segment again after a failure, from Retry or from Play from here', async () => {
    api.fetchBlob.mockRejectedValueOnce(new Error('The device artifact could not be loaded (503).')).mockRejectedValueOnce(new Error('The device artifact could not be loaded (503).'))
    await render()
    await act(async () => button('Load video')!.click())
    expect(container.textContent).toContain('The device artifact could not be loaded (503).')
    await act(async () => button('Retry')!.click())
    expect(api.fetchBlob).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('The device artifact could not be loaded (503).')
    await render({ artifact: 'seg-1.mp4', offsetSeconds: 2, nonce: 1 })
    expect(api.fetchBlob).toHaveBeenCalledTimes(3)
    expect(container.querySelector('video')?.getAttribute('src')).toBe('blob:segment-1')
  })
})
