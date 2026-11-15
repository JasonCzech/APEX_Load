// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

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

  it('renders the panel list after its fields', () => {
    harness.render(<ThinkTimeOverrideTab ctx={overrideTabContext().ctx} effective={{}} inherited={{}} draftScope="test"><p data-testid="panel-overrides">rest</p></ThinkTimeOverrideTab>)
    expect(harness.container.lastElementChild?.getAttribute('data-testid')).toBe('panel-overrides')
  })
})
