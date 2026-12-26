// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { RcaAnalysisResponse } from '../../types/rca'
import RcaDevices from './RcaDevices'
import { rcaTestResponse } from './rcaTestFixture'

const base = rcaTestResponse()
const moment = { device: 'Pixel 8', group: 'app', vuser_id: 1, session_key: 'app-1', recording: 'a'.repeat(32), anomaly_id: base.assessment!.anomalies[0].id }
const video = { ...moment, kind: 'device_video', artifact: 'video.mp4', at: '2026-10-05T12:03:40Z', offset_ms: 65_000, action: 'Open search' }
const screenshot = { ...moment, kind: 'device_screenshot', artifact: 'shot.png', at: '2026-10-05T12:03:41Z' }
const excerpt = {
  ...moment, log: 'log.txt', from: '2026-10-05T12:03:10Z', to: '2026-10-05T12:04:10Z', clock_error_ms: 20, omitted_lines: 12, digest: 'd',
  lines: [{ line: 9, at: '2026-10-05T12:03:40Z', level: 'E', text: 'FATAL EXCEPTION: main', crash: true }],
}

describe('RcaDevices', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  const render = async (overrides: Partial<RcaAnalysisResponse>) => {
    const response = rcaTestResponse(overrides)
    await act(async () => root.render(<RcaDevices testId="run-1" response={response} assessment={response.assessment!} />))
  }

  it('is absent without device evidence', async () => {
    await render({})
    expect(container.textContent).toBe('')
  })

  it('shows the lines, and opens the media only when asked', async () => {
    await render({ device_excerpts: [excerpt], device_media: [video, screenshot] })
    expect(container.textContent).toContain('Devices at the symptom (1)')
    expect(container.querySelector('pre')!.textContent).toContain('[crash] FATAL EXCEPTION: main')
    const log = container.querySelector<HTMLElement>('[role="region"][aria-label="Device log lines"]')!
    expect(log.tabIndex).toBe(0)
    expect(log.contains(container.querySelector('pre'))).toBe(true)
    expect(container.textContent).toContain('12 more lines are not shown')
    expect(container.textContent).toContain('Video from 1:05')
    expect(container.querySelector('video, img')).toBeNull()
    const [showVideo, showImage] = [...container.querySelectorAll('button')]
    // Each says which one it shows.
    expect(showVideo.getAttribute('aria-label')).toMatch(/^Show Video from 1:05, .+, Open search$/)
    expect(showImage.getAttribute('aria-label')).toMatch(/^Show Screenshot at /)
    await act(async () => { showVideo.click(); showImage.click() })
    const element = container.querySelector('video')!
    expect(element.src).toContain('/api/v1/tests/run-1/archive/device/artifacts/video.mp4')
    expect(element.muted).toBe(true)
    await act(async () => { element.dispatchEvent(new Event('loadedmetadata')) })
    expect(element.currentTime).toBe(65)
    await act(async () => { container.querySelector('img')!.dispatchEvent(new Event('error')) })
    expect(container.querySelector('[role="alert"]')!.textContent).toContain('could not be shown')
  })

  it('says that an incomplete log without lines does not mean nothing went wrong', async () => {
    await render({ device_excerpts: [{ ...excerpt, lines: [], omitted_lines: 0, incomplete: true }] })
    expect(container.textContent).toContain('a crash or an error may be missing')
    expect(container.textContent).not.toContain('logged nothing')
  })

  it('does not say that a log was empty when its lines gave way to another', async () => {
    await render({ device_excerpts: [{ ...excerpt, lines: [], omitted_lines: 300 }] })
    expect(container.textContent).toContain('300 more lines are not shown')
    expect(container.textContent).not.toContain('logged nothing')
  })

  it('keeps two devices of one virtual user apart', async () => {
    const galaxy = { ...moment, device: 'Galaxy S24', recording: 'b'.repeat(32) }
    await render({
      device_excerpts: [excerpt, { ...excerpt, ...galaxy, log: 'other.txt', lines: [{ line: 1, text: 'all is well' }] }],
      device_media: [video, { ...screenshot, ...galaxy }],
    })
    expect(container.textContent).toContain('Devices at the symptom (2)')
    const [pixel, other] = [...container.querySelectorAll('details > div')]
    expect(pixel.textContent).toContain('Pixel 8')
    expect(pixel.textContent).toContain('FATAL EXCEPTION')
    expect(pixel.textContent).not.toContain('Screenshot')
    expect(other.textContent).toContain('Galaxy S24')
    expect(other.textContent).toContain('all is well')
    expect(other.textContent).not.toContain('FATAL EXCEPTION')
    expect(other.textContent).not.toContain('Video')
  })

  it('names expired media without a way to open it, and keeps the lines', async () => {
    await render({ device_excerpts: [excerpt], device_media: [video], device_media_expired: true })
    expect(container.querySelector('li')!.textContent).toContain('expired')
    expect(container.querySelector('button')).toBeNull()
    expect(container.querySelector('pre')).not.toBeNull()
  })

  it('tells a viewer that access is needed', async () => {
    await render({ device_media: [video], device_evidence_restricted: true })
    expect(container.textContent).toContain('need editor access')
    expect(container.querySelector('button, pre')).toBeNull()
  })
})
