// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { StoredScenario } from '../types'
import type { ScenarioFormState } from '../types/scenarioAuthoring'
import ScenarioRuntimeRepairNotice from './ScenarioRuntimeRepairNotice'
import { scenarioDraftFromForm, scenarioUpsertPayload } from './scenarioAssembly'
import { scenarioFormStateFromStoredScenario, storedRuntimeRowIssues } from './scenarioFormModel'

// A scenario as GET returns it when both stored runtime rows are unusable:
// each reads as null and runtime_settings_issues names its owner.
const unusable: StoredScenario = {
  id: 'scn-1', name: 'Checkout', duration: '1m', scenario_mode: 'vuser_driven', created_at: '', updated_at: '', script_count: 2,
  runtime_settings_issues: [
    'scenario runtime settings could not be read: json: cannot unmarshal string into Go struct field RuntimeSettingsOverride.iterations of type int',
    'group[1] runtime settings: unknown runtime override field "kafka.future_field"',
  ],
  scripts: [
    { order: 0, name: 'Browse', script_id: 'script-a', vusers: 1 },
    { order: 1, name: 'Buy', script_id: 'script-b', vusers: 2 },
  ],
} as StoredScenario

function savePayload(form: ScenarioFormState) {
  return scenarioUpsertPayload(scenarioDraftFromForm(form), { projectId: 'proj' })
}

describe('discarding unusable stored runtime settings', () => {
  it('maps each runtime_settings_issues entry to its row', () => {
    const issues = storedRuntimeRowIssues(unusable.runtime_settings_issues)
    expect(issues.scenario).toContain('could not be read')
    expect([...issues.groups.keys()]).toEqual([1])
    const form = scenarioFormStateFromStoredScenario(unusable, 'script-a')
    expect(form.stored_runtime_issue).toContain('could not be read')
    expect(form.groups[0].storedRuntimeIssue).toBeUndefined()
    expect(form.groups[1].storedRuntimeIssue).toContain('kafka.future_field')
  })

  it('sends an explicit empty row only for a discarded row', () => {
    const form = scenarioFormStateFromStoredScenario(unusable, 'script-a')
    // A save that discards nothing sends no row, which keeps the stored rows.
    const untouched = savePayload(form)
    expect(untouched).not.toHaveProperty('runtime_settings')
    expect(untouched.groups.map(group => group.runtime_settings)).toEqual([undefined, undefined])

    const discarded = savePayload({ ...form, discard_stored_runtime: true, groups: form.groups.map((group, index) => index === 1 ? { ...group, discardStoredRuntime: true } : group) })
    expect(discarded.runtime_settings).toEqual({})
    expect(discarded.groups.map(group => group.runtime_settings)).toEqual([undefined, {}])
    expect(JSON.stringify(discarded)).not.toContain('discard')
    expect(JSON.stringify(discarded)).not.toContain('stored_runtime_issue')
  })

  it('keeps new runtime settings authored for a discarded row', () => {
    const form = scenarioFormStateFromStoredScenario(unusable, 'script-a')
    const payload = savePayload({ ...form, discard_stored_runtime: true, runtime_settings: { log: { level: 'debug' } } })
    expect(payload.runtime_settings).toEqual({ log: { level: 'debug' } })
  })
})

describe('ScenarioRuntimeRepairNotice', () => {
  let container: HTMLDivElement
  let root: Root
  let latest: ScenarioFormState | null
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    latest = null
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  function Harness({ initial }: { initial: ScenarioFormState }) {
    const [form, setForm] = useState(initial)
    return <ScenarioRuntimeRepairNotice form={form} onFormChange={next => { latest = next; setForm(next) }} />
  }
  const buttons = (label: string) => [...document.body.querySelectorAll<HTMLButtonElement>('button')].filter(button => button.textContent === label)

  it('renders nothing for a scenario whose runtime settings are usable', async () => {
    await act(async () => root.render(<Harness initial={scenarioFormStateFromStoredScenario({ ...unusable, runtime_settings_issues: undefined }, 'script-a')} />))
    expect(container.querySelector('[data-testid="scenario-runtime-repair"]')).toBeNull()
  })

  it('discards a row after a confirmation naming it, and can keep it again', async () => {
    await act(async () => root.render(<Harness initial={scenarioFormStateFromStoredScenario(unusable, 'script-a')} />))
    expect(container.querySelector('[data-testid="scenario-runtime-repair-scenario"]')?.textContent).toContain('the scenario-wide runtime defaults')
    expect(container.querySelector('[data-testid="scenario-runtime-repair-group-1"]')?.textContent).toContain('group "Buy"')
    expect(container.querySelector('[data-testid="scenario-runtime-repair-group-0"]')).toBeNull()

    const groupRow = container.querySelector('[data-testid="scenario-runtime-repair-group-1"]')!
    await act(async () => groupRow.querySelector<HTMLButtonElement>('button')!.click())
    const dialog = document.body.querySelector('[role="dialog"]')!
    expect(dialog.textContent).toContain('Discard the stored runtime settings of group "Buy"?')
    expect(dialog.textContent).toContain('including any this controller cannot read')
    expect(latest).toBeNull()

    await act(async () => buttons('Discard stored runtime settings').find(button => dialog.contains(button))!.click())
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(latest!.groups[1].discardStoredRuntime).toBe(true)
    expect(latest!.discard_stored_runtime).toBeUndefined()
    expect(savePayload(latest!).groups[1].runtime_settings).toEqual({})
    expect(container.querySelector('[data-testid="scenario-runtime-repair-group-1"]')?.textContent).toContain('Discarded when you save.')

    await act(async () => buttons('Keep stored runtime settings')[0].click())
    expect(latest!.groups[1].discardStoredRuntime).toBeUndefined()
    expect(savePayload(latest!).groups[1].runtime_settings).toBeUndefined()
  })

  it('cancelling the confirmation discards nothing', async () => {
    await act(async () => root.render(<Harness initial={scenarioFormStateFromStoredScenario(unusable, 'script-a')} />))
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="scenario-runtime-repair-scenario"] button')!.click())
    await act(async () => buttons('Cancel')[0].click())
    expect(latest).toBeNull()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })
})
