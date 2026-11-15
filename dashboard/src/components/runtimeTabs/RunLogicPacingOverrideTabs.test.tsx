// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import { PacingOverrideTab, RunLogicOverrideTab } from './RunLogicPacingOverrideTabs'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

describe('PacingOverrideTab', () => {
  it('clears leftover open-workload settings with an explicit empty where a lower layer supplies them', () => {
    const layer = overrideTabContext()
    harness.render(<PacingOverrideTab ctx={layer.ctx} effective={{ type: 'fixed_delay', arrival_process: 'poisson' }} inherited={{ type: 'fixed_delay', arrival_process: 'poisson' }} openWorkload={false} usesLLMActions={false} />)
    const clear = Array.from(harness.container.querySelectorAll('button')).find(button => button.textContent === 'Clear open-workload settings')!
    act(() => clear.click())
    const next = layer.lastCommit()!
    expect(next.override_fields).toContain('pacing.arrival_process')
    expect(next.override_fields).not.toContain('pacing.burstiness')
  })

  it('offers the LLM quota only where a member script runs LLM actions or a layer sets it', () => {
    const quotaFields = () => harness.container.querySelectorAll('[data-override-path^="pacing.quota"]').length
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'none' }} inherited={{}} openWorkload={false} usesLLMActions={false} />)
    expect(quotaFields()).toBe(0)
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'none' }} inherited={{}} openWorkload={false} usesLLMActions />)
    expect(quotaFields()).toBeGreaterThan(0)
  })
})

describe('RunLogicOverrideTab', () => {
  it('overrides pacing to TPS when the workload model becomes open', () => {
    const layer = overrideTabContext()
    harness.render(<RunLogicOverrideTab ctx={layer.ctx} effective={{}} inherited={{}} effectivePacing={{ type: 'fixed_delay' }} effectiveAt={() => undefined} javaVuserApplicable={false} openWorkload={false} />)
    changeValue(control('run_logic.workload_model', 'select'), 'open')
    const next = layer.lastCommit()!
    expect(next.run_logic).toMatchObject({ workload_model: 'open' })
    expect(next.pacing).toMatchObject({ type: 'tps', tps: 1 })
  })
})
