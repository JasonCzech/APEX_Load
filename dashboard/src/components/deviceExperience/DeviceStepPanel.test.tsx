// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { DeviceStepRow } from '../../types'
import DeviceStepPanel from './DeviceStepPanel'
import { placeSteps } from './deviceLaneModel'

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const step = (extra: Partial<DeviceStepRow>): DeviceStepRow => ({ event_id: 'e1', name: 'Open list', started_at: '2026-12-23T10:00:00Z', duration_ms: 410, success: true, ...extra })

describe('DeviceStepPanel timing notes', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.body.appendChild(document.createElement('div'))
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })
  const text = async (extra: Partial<DeviceStepRow>) => {
    await act(async () => root.render(<DeviceStepPanel testId="run-1" laneLabel="iPad" step={placeSteps([step(extra)])[0]} canDownload={false} onClose={() => undefined} />))
    return container.textContent ?? ''
  }

  it('says a step whose screen was already there was not timed', async () => {
    const shown = await text({ settle: 'ready', command_ms: 410, ready_before_tap: true, transition: 'not_timed' })
    expect(shown).toContain('UI timeNot timed: its screen was already there')
    expect(shown).toContain('judged against no target')
    expect(shown).not.toContain('screen change')
  })

  it('says a step whose screen came at an unknown time was not timed', async () => {
    const shown = await text({ settle: 'ready', command_ms: 350, transition: 'not_timed' })
    expect(shown).toContain('UI timeNot timed: when its screen came is not known')
    expect(shown).not.toContain('already there')
    expect(shown).not.toContain('Timing ended when')
  })

  it('explains a first look that found the screen, an included wait and a whole-screen read', async () => {
    const shown = await text({ ui_ms: 900, ready_at_first_look: true, idle_wait_included: true, screen_read: 'full', transition: 'true' })
    expect(shown).toContain('UI time900 ms')
    expect(shown).toContain('The first look after the command already found the screen.')
    expect(shown).toContain('wait for the app to be still')
    expect(shown).toContain('the server refused the quicker read')
    expect(shown).toContain('Screen changesOne')
  })

  it('says where the app was when it was not in front, and why a stop has no reason', async () => {
    expect(await text({ ui_ms: 900, app_state: 'the app left the front' })).toContain('After the stepThe app left the front')
    const shown = await text({ success: false, has_crash: true, crash: { kind: 'app_crash', source: 'app_state', app: 'com.example.shop', timestamp: '2026-12-23T10:00:01Z', note: 'iOS gives no reason for the stop' } })
    expect(shown).toContain('NoteiOS gives no reason for the stop')
    expect(shown).toContain('Found at2026-12-23T10:00:01Z (the generator')
    expect(shown).not.toContain('Device log time')
    expect(shown).not.toContain('After the step')
  })

  it('calls a step that met a frozen app not responding, not crashed', async () => {
    const outcome = async (extra: Partial<DeviceStepRow>) => {
      await text({ success: false, has_crash: true, ...extra })
      return container.querySelector('.device-step-outcome')?.textContent
    }
    const heading = () => container.querySelector('[aria-label="Crash excerpt"] h4')?.textContent
    const error = 'app_not_responding: com.example.shop stopped responding'
    expect(await outcome({ error, crash: { kind: 'app_not_responding', source: 'app_state' } })).toBe(`Not responding: ${error}`)
    // The response left the excerpt out.
    expect(await outcome({ error })).toBe(`Not responding: ${error}`)
    expect(heading()).toBe('App not responding')
    expect(await outcome({ error: 'app_crash: com.example.shop crashed', crash: { kind: 'app_crash' } })).toBe('Crashed: app_crash: com.example.shop crashed')
    expect(heading()).toBe('App crash')
    await outcome({ error: 'app_crash: com.example.shop crashed' })
    expect(heading()).toBe('App crash')
    expect(await outcome({ has_crash: false, error: 'timeout' })).toBe('Failed: timeout')
  })

  it('closes without scrolling when a log line, not the reader, showed the panel', async () => {
    const bar = container.appendChild(document.createElement('div'))
    bar.className = 'device-experience'
    const selected = bar.appendChild(document.createElement('button'))
    selected.className = 'device-step is-selected'
    const host = bar.appendChild(document.createElement('div'))
    const panelRoot = createRoot(host)
    const focus = vi.spyOn(selected, 'focus')
    const close = async (focusRequest?: number) => {
      await act(async () => panelRoot.render(<DeviceStepPanel testId="run-1" laneLabel="iPad" step={placeSteps([step({})])[0]} canDownload={false} focusRequest={focusRequest} onClose={() => undefined} />))
      await act(async () => Array.from(host.querySelectorAll('button')).find(button => button.textContent === 'Close')!.click())
    }
    await close()
    expect(focus).toHaveBeenLastCalledWith({ preventScroll: true })
    await close(1)
    expect(focus).toHaveBeenLastCalledWith(undefined)
    await act(async () => panelRoot.unmount())
  })

  it('adds no note to an ordinary step', async () => {
    await text({ ui_ms: 900 })
    expect(container.querySelectorAll('[data-testid="device-step-timing-note"]')).toHaveLength(0)
  })
})
