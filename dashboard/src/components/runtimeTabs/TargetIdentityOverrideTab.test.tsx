// @vitest-environment jsdom
import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'
import TargetIdentityOverrideTab from './TargetIdentityOverrideTab'

const harness = createTabHarness()
beforeEach(() => harness.setup())
afterEach(() => harness.teardown())
const control = (path: string, selector = 'input, select') => harness.container.querySelector<HTMLInputElement & HTMLSelectElement>(`[data-override-path="${path}"] ${selector}`)!

describe('TargetIdentityOverrideTab', () => {
  it('overrides the base URL and returns an emptied one to inherited', () => {
    const layer = overrideTabContext()
    harness.render(<TargetIdentityOverrideTab ctx={layer.ctx} baseURLApplicable baseUrlLabel="Base URL" inheritedBaseURL="https://script.example.test" browserEmulationApplicable={false} />)
    expect(control('base_url').placeholder).toContain('https://script.example.test')
    changeValue(control('base_url'), 'https://group.example.test ')
    expect(layer.lastCommit()).toMatchObject({ base_url: 'https://group.example.test' })

    const overriding = overrideTabContext(layer.lastCommit())
    harness.render(<TargetIdentityOverrideTab ctx={overriding.ctx} baseURLApplicable baseUrlLabel="Base URL" inheritedBaseURL="https://script.example.test" browserEmulationApplicable={false} />)
    expect(control('base_url').value).toBe('https://group.example.test')
    changeValue(control('base_url'), '')
    expect(overriding.resetPaths).toHaveBeenCalledWith('base_url')
  })

  it('hides the base URL a protocol never reads unless this layer still sets it', () => {
    harness.render(<TargetIdentityOverrideTab ctx={overrideTabContext().ctx} baseURLApplicable={false} baseUrlLabel="Base URL" inheritedBaseURL="" browserEmulationApplicable={false} />)
    expect(harness.container.querySelector('[data-override-path="base_url"]')).toBeNull()
    harness.render(<TargetIdentityOverrideTab ctx={overrideTabContext({ ...overrideTabContext().ctx.draft, base_url: 'https://stale.example.test' }).ctx} baseURLApplicable={false} baseUrlLabel="Base URL" inheritedBaseURL="" browserEmulationApplicable={false} />)
    expect(harness.container.textContent).toContain('the run ignores this override')
  })

  it('adds an environment variable as its own override path and keeps case-variant names apart', () => {
    const layer = overrideTabContext()
    harness.render(<TargetIdentityOverrideTab ctx={layer.ctx} baseURLApplicable baseUrlLabel="Base URL" inheritedBaseURL="" browserEmulationApplicable={false} env={{ effective: { region: 'us' }, inherited: { region: 'us' } }} />)
    const editor = harness.container.querySelector('[data-testid="scenario-env-overrides"]')!
    changeValue(editor.querySelector<HTMLInputElement>('input[aria-label="New Environment variables key"]')!, 'REGION')
    changeValue(editor.querySelector<HTMLInputElement>('input[aria-label="New Environment variables value"]')!, 'eu')
    const add = Array.from(editor.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Add entry')!
    expect(add.disabled).toBe(false)
    act(() => add.click())
    const row = layer.lastCommit()!
    expect(row.override_fields).toEqual(['env.REGION'])
    expect(row.env).toEqual({ REGION: 'eu' })
  })

  it('shows no environment variable editor for a host that cannot save them', () => {
    harness.render(<TargetIdentityOverrideTab ctx={overrideTabContext().ctx} baseURLApplicable baseUrlLabel="Base URL" inheritedBaseURL="" browserEmulationApplicable={false} />)
    expect(harness.container.querySelector('[data-testid="scenario-env-overrides"]')).toBeNull()
  })
})
