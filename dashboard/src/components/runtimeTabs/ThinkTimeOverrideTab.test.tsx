// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { runtimeDraftFromOverride } from '../runtimeSettingsModel'
import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import ThinkTimeOverrideTab from './ThinkTimeOverrideTab'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

describe('ThinkTimeOverrideTab', () => {
  it('lists only the leaves a type change moves, pairing exponential with its distribution', () => {
    const layer = overrideTabContext()
    harness.render(<ThinkTimeOverrideTab ctx={layer.ctx} effective={{ type: 'fixed', mean_ms: 1000, multiplier: 2 }} inherited={{ type: 'fixed', mean_ms: 1000, multiplier: 2 }} draftScope="test" />)
    changeValue(control('think_time.type', 'select'), 'exponential')
    const next = layer.lastCommit()!
    expect(next.think_time).toMatchObject({ type: 'exponential', distribution: 'exponential' })
    expect(next.override_fields).not.toContain('think_time.multiplier')
  })

  it('returns every type leaf to inherited on Inherit', () => {
    const layer = overrideTabContext()
    harness.render(<ThinkTimeOverrideTab ctx={layer.ctx} effective={{ type: 'gaussian' }} inherited={{}} draftScope="test" />)
    changeValue(control('think_time.type', 'select'), '')
    expect(layer.resetPaths).toHaveBeenCalledWith('think_time.type', 'think_time.mean_ms', 'think_time.std_ms', 'think_time.min_ms', 'think_time.max_ms', 'think_time.min_percent', 'think_time.max_percent')
  })

  it('offers one think time type control, with no separate random distribution select', () => {
    harness.render(<ThinkTimeOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'gaussian', mean_ms: 1000 }} inherited={{ type: 'gaussian', mean_ms: 1000 }} draftScope="test" />)
    expect(harness.container.querySelector('[data-override-path="think_time.distribution"]')).toBeNull()
    expect(Array.from(harness.container.querySelectorAll('label span')).map(span => span.textContent)).not.toContain('Random distribution')
  })

  it('shows a stored exponential distribution as the exponential type, with the floor and cap base and no std dev', () => {
    const row = runtimeDraftFromOverride({
      think_time: { type: 'gaussian', distribution: 'exponential', mean_ms: 3000, std_ms: 500 },
      override_fields: ['think_time.type', 'think_time.distribution', 'think_time.mean_ms', 'think_time.std_ms'],
    })
    const layer = overrideTabContext(row)
    harness.render(<ThinkTimeOverrideTab ctx={layer.ctx} effective={{ type: 'gaussian', distribution: 'exponential', mean_ms: 3000, std_ms: 500, max_ms: 2000 }} inherited={{ type: 'fixed', max_ms: 2000 }} draftScope="test" />)
    expect(control('think_time.type', 'select').value).toBe('exponential')
    expect(harness.container.querySelector('[data-override-path="think_time.std_ms"]')).toBeNull()
    expect(control('think_time.min_ms', 'input')).not.toBeNull()
    expect(harness.container.querySelector('[data-override-path="think_time.max_ms"] label span')?.textContent).toBe('Cap base (ms)')
    expect(harness.container.querySelector('[data-testid="think-time-exponential-cap-help"]')?.textContent).toContain('8000 ms')
  })

  it('names the mode the engine samples in the Inherit option and shows its fields', () => {
    harness.render(<ThinkTimeOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'gaussian', distribution: 'exponential', mean_ms: 3000, min_ms: 500 }} inherited={{ type: 'gaussian', distribution: 'exponential', mean_ms: 3000, min_ms: 500 }} draftScope="test" />)
    const select = control('think_time.type', 'select')
    expect(select.value).toBe('')
    expect(select.options[0].textContent).toBe('Inherit (Exponential)')
    expect(harness.container.querySelector('[data-override-path="think_time.std_ms"]')).toBeNull()
    expect(control('think_time.min_ms', 'input').placeholder).toBe('Inherit (500)')
  })

  it('says an inherited exponential distribution wins over this layer\'s type and offers to sample the type', () => {
    const row = runtimeDraftFromOverride({ think_time: { type: 'gaussian', mean_ms: 3000, std_ms: 500 }, override_fields: ['think_time.type', 'think_time.mean_ms', 'think_time.std_ms'] })
    const layer = overrideTabContext(row)
    harness.render(<ThinkTimeOverrideTab ctx={layer.ctx} effective={{ type: 'gaussian', distribution: 'exponential', mean_ms: 3000, std_ms: 500 }} inherited={{ type: 'fixed', distribution: 'exponential' }} draftScope="test" />)
    expect(control('think_time.type', 'select').value).toBe('exponential')
    const note = harness.container.querySelector('[data-testid="think-time-distribution-conflict"]')!
    expect(note.textContent).toContain('Gaussian')
    act(() => note.querySelector('button')!.click())
    const next = layer.lastCommit()!
    expect(next.override_fields).toContain('think_time.distribution')
    expect(next.think_time?.distribution ?? '').toBe('')
    expect(next.think_time?.type).toBe('gaussian')
  })

  it('offers to reset a stored random distribution the type ignores', () => {
    const row = runtimeDraftFromOverride({ think_time: { type: 'exponential', distribution: 'uniform', mean_ms: 1000 }, override_fields: ['think_time.type', 'think_time.distribution', 'think_time.mean_ms'] })
    const layer = overrideTabContext(row)
    harness.render(<ThinkTimeOverrideTab ctx={layer.ctx} effective={{ type: 'exponential', distribution: 'uniform', mean_ms: 1000 }} inherited={{}} draftScope="test" />)
    expect(control('think_time.type', 'select').value).toBe('exponential')
    const note = harness.container.querySelector('[data-testid="think-time-distribution-leftover"]')!
    expect(note.textContent).toContain('uniform')
    act(() => note.querySelector('button')!.click())
    expect(layer.resetPaths).toHaveBeenCalledWith('think_time.distribution')
  })

  it('renders the panel list after its fields', () => {
    harness.render(<ThinkTimeOverrideTab ctx={overrideTabContext().ctx} effective={{}} inherited={{}} draftScope="test"><p data-testid="panel-overrides">rest</p></ThinkTimeOverrideTab>)
    expect(harness.container.lastElementChild?.getAttribute('data-testid')).toBe('panel-overrides')
  })
})
