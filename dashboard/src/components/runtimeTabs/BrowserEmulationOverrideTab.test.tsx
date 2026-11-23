// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import { FALLBACK_BROWSER_EMULATION_CATALOG } from '../scriptEditorRuntimeSettingsModel'
import BrowserEmulationOverrideTab from './BrowserEmulationOverrideTab'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

describe('BrowserEmulationOverrideTab', () => {
  it('pins the whole inherited identity when one leaf is edited, so it stays a valid pairing', () => {
    const layer = overrideTabContext()
    const browser = FALLBACK_BROWSER_EMULATION_CATALOG.browsers[0]
    const identity = { mode: 'specific' as const, browser_type: browser.type, browser_version: browser.versions?.[0] ?? '', platform: browser.platforms?.[0] ?? '' }
    harness.render(<BrowserEmulationOverrideTab ctx={layer.ctx} catalog={FALLBACK_BROWSER_EMULATION_CATALOG} effective={identity} inherited={identity} httpSettingsValue={{}} onClearOverride={() => {}} onOpenSessionCache={() => {}} />)
    const version = browser.versions?.[1]
    if (!version) throw new Error('fallback catalog needs two versions of its first browser')
    changeValue(control('browser_emulation.browser_version', 'select'), version)
    const next = layer.lastCommit()!
    expect(next.browser_emulation).toMatchObject({ mode: 'specific', browser_type: browser.type, browser_version: version })
  })

  it('names the inherited emulation mode by its option label', () => {
    const render = (inherited: Parameters<typeof BrowserEmulationOverrideTab>[0]['inherited']) => {
      harness.render(<BrowserEmulationOverrideTab ctx={overrideTabContext().ctx} catalog={FALLBACK_BROWSER_EMULATION_CATALOG} effective={inherited} inherited={inherited} httpSettingsValue={{}} onClearOverride={() => {}} onOpenSessionCache={() => {}} />)
      return control('browser_emulation.mode', 'select').querySelector('option[value=""]')?.textContent
    }
    expect(render({ mode: 'custom', custom_user_agent: 'Agent/1.0' })).toBe('Inherit (Custom browser)')
    expect(render({})).toBe('Inherit (not set)')
  })

  it('opens Session & cache from the cache note', () => {
    const onOpenSessionCache = vi.fn()
    harness.render(<BrowserEmulationOverrideTab ctx={overrideTabContext().ctx} catalog={FALLBACK_BROWSER_EMULATION_CATALOG} effective={{}} inherited={{}} httpSettingsValue={{}} onClearOverride={() => {}} onOpenSessionCache={onOpenSessionCache} />)
    const link = Array.from(harness.container.querySelectorAll('button')).find(button => button.textContent === 'Open Session & cache')!
    expect(link.classList.contains('link-button')).toBe(true)
    expect(link.classList.contains('runtime-override-action-link')).toBe(true)
    act(() => link.click())
    expect(onOpenSessionCache).toHaveBeenCalled()
  })
})
