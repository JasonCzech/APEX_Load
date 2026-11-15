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

  it('heads the rate stage table with visible column labels and writes a ticked warm-up on that stage only', () => {
    const stages = [{ duration_seconds: 30, target_tps: 5 }, { duration_seconds: 60, target_tps: 10, end_tps: 20 }]
    const layer = overrideTabContext()
    harness.render(<PacingOverrideTab ctx={layer.ctx} effective={{ type: 'tps', tps: 5, rate_stages: stages }} inherited={{ type: 'tps', tps: 5, rate_stages: stages }} openWorkload usesLLMActions={false} />)
    const columns = harness.container.querySelector('[data-testid="pacing-rate-stage-columns"]')!
    expect(Array.from(columns.children).map(cell => cell.textContent)).toEqual(['Duration (s)', 'Target TPS', 'End TPS', 'Warm-up'])
    const warmup = harness.container.querySelector<HTMLInputElement>('input[aria-label="Rate stage 2 warm-up"]')!
    expect(warmup.checked).toBe(false)
    act(() => warmup.click())
    const next = layer.lastCommit()!
    expect(next.override_fields).toContain('pacing.rate_stages')
    expect(next.pacing?.rate_stages).toEqual([{ duration_seconds: 30, target_tps: 5 }, { duration_seconds: 60, target_tps: 10, end_tps: 20, warmup: true }])
  })

  it('shows the delay of an inherited pacing type, and editing it overrides only the delay', () => {
    const layer = overrideTabContext()
    harness.render(<PacingOverrideTab ctx={layer.ctx} effective={{ type: 'fixed_delay', delay_ms: 5000 }} inherited={{ type: 'fixed_delay', delay_ms: 5000 }} openWorkload={false} usesLLMActions={false} />)
    expect(control('pacing.type', 'select').value).toBe('')
    const delay = control('pacing.delay_ms', 'input')
    expect(delay.placeholder).toBe('Inherit (5000)')
    changeValue(delay, '2000')
    const next = layer.lastCommit()!
    expect(next.override_fields).toEqual(['pacing.delay_ms'])
    expect(next.pacing).toEqual({ delay_ms: 2000 })
  })

  it('shows the bounds of an inherited random interval and of an inherited random delay', () => {
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'random_interval', min_interval_ms: 1000, max_interval_ms: 3000 }} inherited={{ type: 'random_interval', min_interval_ms: 1000, max_interval_ms: 3000 }} openWorkload={false} usesLLMActions={false} />)
    expect(control('pacing.min_interval_ms', 'input').placeholder).toBe('Inherit (1000)')
    expect(control('pacing.max_interval_ms', 'input').placeholder).toBe('Inherit (3000)')
    expect(harness.container.querySelector('[data-override-path="pacing.delay_ms"]')).toBeNull()
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'Random_Delay', min_delay_ms: 100, max_delay_ms: 300 }} inherited={{ type: 'Random_Delay', min_delay_ms: 100, max_delay_ms: 300 }} openWorkload={false} usesLLMActions={false} />)
    expect(control('pacing.min_delay_ms', 'input')).not.toBeNull()
    expect(control('pacing.max_delay_ms', 'input')).not.toBeNull()
  })

  it('offers the quota-only pacing mode where the LLM quota applies', () => {
    const offersQuota = () => Array.from(control('pacing.type', 'select').options).some(option => option.value === 'quota')
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'none' }} inherited={{}} openWorkload={false} usesLLMActions={false} />)
    expect(offersQuota()).toBe(false)
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'none' }} inherited={{}} openWorkload={false} usesLLMActions />)
    expect(offersQuota()).toBe(true)
    harness.render(<PacingOverrideTab ctx={overrideTabContext().ctx} effective={{ type: 'none', quota: { tpm: 1000 } }} inherited={{ quota: { tpm: 1000 } }} openWorkload={false} usesLLMActions={false} />)
    expect(offersQuota()).toBe(true)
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
