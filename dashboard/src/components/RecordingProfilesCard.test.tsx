// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RecordingProfilesCard from './RecordingProfilesCard'
import { NavigationGuardRegisterContext, type NavigationGuard } from '../hooks/NavigationGuardProvider'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  getRecordingProfiles: vi.fn(),
  saveRecordingProfiles: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))

const rules = [
  { id: 'json.csrf_token', family: 'json', title: 'CSRF token', description: '', base_confidence: 0.9 },
  { id: 'cookie.session', family: 'cookie', title: 'Session cookie', description: '', base_confidence: 0.8 },
]

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function setValue(element: HTMLInputElement | HTMLSelectElement, value: string) {
  const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
  element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
}

function button(container: HTMLElement, text: string) {
  return Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent?.trim() === text)!
}

describe('RecordingProfilesCard', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getRecordingProfiles.mockReset()
    apiMock.saveRecordingProfiles.mockReset()
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('renders nothing without a project', async () => {
    await act(async () => root.render(<RecordingProfilesCard selectedId="" onSelect={vi.fn()} />))
    expect(container.innerHTML).toBe('')
    expect(apiMock.getRecordingProfiles).not.toHaveBeenCalled()
  })

  it('creates a profile grouped like VuGen and saves it with the optimistic token', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({ profiles, rules, updated_at: '2026-10-09T02:00:00Z' }))
    const onSelect = vi.fn()
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={onSelect} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'New profile').click())
    const legends = Array.from(container.querySelectorAll('legend')).map(legend => legend.textContent)
    expect(legends).toEqual(['General', 'Code generation', 'HTTP properties: headers', 'Recording filters', 'Correlations: configuration', 'Correlations: project rules'])

    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Checkout'))
    await act(async () => setValue(container.querySelector('select[aria-label="Profile HTTP script level"]')!, 'html'))
    await act(async () => setValue(container.querySelector('input[aria-label="Think-time threshold (ms)"]')!, '1500'))
    await act(async () => setValue(container.querySelector('input[aria-label="Never record headers"]')!, 'X-Debug, X-Trace'))
    await act(async () => setValue(container.querySelector('input[aria-label="Exclude content types"]')!, 'image/*'))
    await act(async () => setValue(container.querySelector('input[aria-label="Exclude Aura actions"]')!, 'ComponentLogger.saveComponentLogEntries'))
    const cookieFamily = Array.from(container.querySelectorAll('[aria-label="Automatic rule families"] label')).find(label => label.textContent === 'cookie')!.querySelector('input')!
    await act(async () => cookieFamily.click())
    await act(async () => button(container, 'Add rule').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Rule 1 parameter name"]')!, 'OrderID'))
    await act(async () => setValue(container.querySelector('input[aria-label="Rule 1 left boundary"]')!, 'order='))
    await act(async () => setValue(container.querySelector('input[aria-label="Rule 1 right boundary"]')!, '&'))
    await act(async () => button(container, 'Save profiles').click())
    await flush()

    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledWith('proj-1', [{
      id: 'profile-1',
      name: 'Checkout',
      http_script_level: 'html',
      think_time_threshold_ms: 1500,
      drop_headers: ['X-Debug', 'X-Trace'],
      exclude_content_types: ['image/*'],
      excluded_aura_descriptors: ['ComponentLogger.saveComponentLogEntries'],
      correlation: { disabled_rules: ['cookie'], user_rules: [{ name: 'OrderID', type: 'boundary', left: 'order=', right: '&' }] },
    }], '2026-10-09T01:00:00Z')
    expect(container.querySelector('[data-testid="recording-profile-editor"]')).toBeNull()
    expect((container.querySelector('select[aria-label="Recording profile"]') as HTMLSelectElement).textContent).toContain('Checkout')
  })

  it('sets the background request paths, or keeps every request in line', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({ profiles, rules, updated_at: '2026-10-09T02:00:00Z' }))
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />))
    await flush()
    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'New profile').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Mobile'))

    const paths = container.querySelector('input[aria-label="Background request paths"]') as HTMLInputElement
    expect(paths.placeholder).toContain('nebulaLogger')
    await act(async () => setValue(paths, 'telemetry/events, nebulaLogger'))
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(apiMock.saveRecordingProfiles.mock.calls[0][1][0].background_requests).toEqual(['telemetry/events', 'nebulaLogger'])

    await act(async () => button(container, 'Manage profiles').click())
    const toggle = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('as background requests'))!.querySelector('input') as HTMLInputElement
    expect(toggle.checked).toBe(true)
    await act(async () => toggle.click())
    expect(container.querySelector('input[aria-label="Background request paths"]')).toBeNull()
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(apiMock.saveRecordingProfiles.mock.calls[1][1][0].background_requests).toEqual([])
  })

  it('selects a profile and shows a rejected save', async () => {
    const profile = { id: 'default', name: 'Default', http_script_level: 'url' as const }
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [profile], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockRejectedValue(new Error('recording_profiles[0].name must be 1-128 characters'))
    const onSelect = vi.fn()
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={onSelect} />))
    await flush()
    await act(async () => setValue(container.querySelector('select[aria-label="Recording profile"]')!, 'default'))
    expect(onSelect).toHaveBeenLastCalledWith('default', profile)

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, ''))
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('name must be')
    expect(container.querySelector('[data-testid="recording-profile-editor"]')).not.toBeNull()
  })

  it('asks before leaving unsaved profile edits, and can save them from the prompt', async () => {
    const profile = { id: 'default', name: 'Default' }
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [profile, { id: 'api', name: 'API' }], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({ profiles, rules, updated_at: '2026-10-09T02:00:00Z' }))
    const registrations: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    const register = (guard: NavigationGuard, dirty: boolean) => {
      registrations.push({ guard, dirty })
      return () => undefined
    }
    await act(async () => root.render(
      <NavigationGuardRegisterContext.Provider value={register}>
        <RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />
      </NavigationGuardRegisterContext.Provider>,
    ))
    await flush()
    await act(async () => button(container, 'Manage profiles').click())
    // Opening the editor changes nothing yet.
    expect(registrations[registrations.length - 1]?.dirty).toBe(false)
    // The profiles are a segmented control; the selected one is pressed.
    const tabs = container.querySelector('[role="group"][aria-label="Recording profiles"]')!
    expect(Array.from(tabs.querySelectorAll('button')).map(tab => [tab.textContent, tab.getAttribute('aria-pressed')])).toEqual([['Default', 'true'], ['API', 'false']])

    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Checkout'))
    const latest = registrations[registrations.length - 1]!
    expect(latest.dirty).toBe(true)
    expect(latest.guard.isDirty()).toBe(true)
    let saved = false
    await act(async () => { saved = await latest.guard.save() })
    expect(saved).toBe(true)
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledWith('proj-1', [{ id: 'default', name: 'Checkout' }, { id: 'api', name: 'API' }], '2026-10-09T01:00:00Z')
    expect(registrations[registrations.length - 1]?.dirty).toBe(false)
  })

  it('clears a selection the project no longer has', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [], rules, updated_at: '' })
    const onSelect = vi.fn()
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="gone" onSelect={onSelect} />))
    await flush()
    expect(onSelect).toHaveBeenCalledWith('', undefined)
  })

  it('propagates onSelect when the currently selected profile is edited and saved, without firing on load or unrelated profile saves', async () => {
    const existing = { id: 'scrubbed', name: 'Scrubbed', scrub_sensitive: true }
    const other = { id: 'other', name: 'Other profile', scrub_sensitive: false }
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [existing, other], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({
      profiles,
      rules,
      updated_at: '2026-10-09T02:00:00Z',
    }))
    const onSelect = vi.fn()

    // 1) Initial load with selectedId="" and with existing selectedId="scrubbed" must never call onSelect.
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={onSelect} />))
    await flush()
    expect(onSelect).not.toHaveBeenCalled()

    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="scrubbed" onSelect={onSelect} />))
    await flush()
    expect(onSelect).not.toHaveBeenCalled()

    // 2) Saving with no changes to "scrubbed" or editing a different profile ("other") must NOT call onSelect.
    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(onSelect).not.toHaveBeenCalled()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'Other profile').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Other renamed'))
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(onSelect).not.toHaveBeenCalled()

    // 3) Editing and saving the currently selected profile ("scrubbed") propagates the updated profile to parent!
    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Scrubbed updated'))
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(onSelect).toHaveBeenCalledTimes(1)
    expect(onSelect).toHaveBeenCalledWith('scrubbed', expect.objectContaining({
      id: 'scrubbed',
      name: 'Scrubbed updated',
      scrub_sensitive: true,
    }))
    onSelect.mockClear()

    // 4) Deleting the currently selected profile and saving clears the vanished selection once.
    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'Delete').click())
    await act(async () => button(container, 'Save profiles').click())
    await flush()
    expect(onSelect).toHaveBeenCalledTimes(1)
    expect(onSelect).toHaveBeenCalledWith('', undefined)
  })

  it('keeps scrub_sensitive unchecked by default and persists explicit opt-in and opt-out', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({ profiles: [], rules, updated_at: '2026-10-09T01:00:00Z' })
    apiMock.saveRecordingProfiles.mockImplementation(async (_project: string, profiles: unknown[]) => ({ profiles, rules, updated_at: '2026-10-09T02:00:00Z' }))
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'New profile').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Scrubbed capture'))

    const scrubToggle = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Scrub sensitive credentials and headers in recorded script'))
      ?.querySelector('input') as HTMLInputElement
    expect(scrubToggle).toBeTruthy()
    expect(scrubToggle.checked).toBe(false)

    await act(async () => scrubToggle.click())
    expect(scrubToggle.checked).toBe(true)
    await act(async () => button(container, 'Save profiles').click())
    await flush()

    expect(apiMock.saveRecordingProfiles.mock.calls[0][1][0]).toEqual(expect.objectContaining({
      name: 'Scrubbed capture',
      scrub_sensitive: true,
    }))

    await act(async () => button(container, 'Manage profiles').click())
    const scrubToggleReloaded = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Scrub sensitive credentials and headers in recorded script'))
      ?.querySelector('input') as HTMLInputElement
    expect(scrubToggleReloaded.checked).toBe(true)
    await act(async () => scrubToggleReloaded.click())
    await act(async () => button(container, 'Save profiles').click())
    await flush()

    expect(apiMock.saveRecordingProfiles.mock.calls[1][1][0].scrub_sensitive).toBeUndefined()
  })

  it('ignores late saveRecordingProfiles responses when projectId changes while save is in flight (Round 3 Low #1)', async () => {
    let resolveProj1Save!: (value: unknown) => void
    apiMock.getRecordingProfiles.mockImplementation(async (project: string) => {
      if (project === 'proj-1') {
        return { profiles: [{ id: 'p1', name: 'Proj 1 Profile' }], rules, updated_at: '2026-10-09T01:00:00Z' }
      }
      return { profiles: [{ id: 'p2', name: 'Proj 2 Profile' }], rules, updated_at: '2026-10-09T02:00:00Z' }
    })
    apiMock.saveRecordingProfiles.mockImplementationOnce(
      () => new Promise(resolve => { resolveProj1Save = resolve }),
    )
    const onSelect = vi.fn()

    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={onSelect} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Proj 1 Edited'))
    await act(async () => button(container, 'Save profiles').click())
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(1)

    // Switch to proj-2 (with selectedId="p2") BEFORE proj-1's save resolves!
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-2" selectedId="p2" onSelect={onSelect} />))
    await flush()

    const selectEl = () => container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!
    expect(Array.from(selectEl().options).map(o => o.textContent)).toEqual([
      'None (recorder defaults)',
      'Proj 2 Profile',
    ])

    // Now resolve proj-1's stale save -> must NOT overwrite proj-2's profiles or clear selectedId="p2"!
    await act(async () => {
      resolveProj1Save({
        profiles: [{ id: 'p1', name: 'Proj 1 Edited' }],
        rules,
        updated_at: '2026-10-09T03:00:00Z',
      })
      await Promise.resolve()
    })
    await flush()

    expect(Array.from(selectEl().options).map(o => o.textContent)).toEqual([
      'None (recorder defaults)',
      'Proj 2 Profile',
    ])
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('ignores in-flight save settlement after same-project Discard changes or proj-1 -> proj-2 -> proj-1 round-trip (Round 4 Low #1)', async () => {
    // Part A: Same-project Discard changes while saveRecordingProfiles is in flight, then reopen editor!
    let resolveInFlightSave!: (value: unknown) => void
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Original Profile' }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    apiMock.saveRecordingProfiles.mockImplementationOnce(
      () => new Promise(resolve => { resolveInFlightSave = resolve }),
    )
    const registrations: Array<{ guard: NavigationGuard; dirty: boolean }> = []

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => { registrations.push({ guard, dirty }); return () => {} }}>
          <RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Discarded Save Name'))
    let savePromise!: Promise<boolean>
    await act(async () => {
      savePromise = Promise.resolve(registrations[registrations.length - 1]!.guard.save!())
    })
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(1)

    // Discard via guard while save is in flight, then reopen editor and make a new edit
    await act(async () => {
      registrations[registrations.length - 1]!.guard.discard()
    })
    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => setValue(container.querySelector('input[aria-label="Profile name"]')!, 'Fresh Reopened Edit'))

    // Now settle the discarded save -> returns false, does NOT close reopened draft or overwrite profiles!
    let saveOutcome = true
    await act(async () => {
      resolveInFlightSave({
        profiles: [{ id: 'p1', name: 'Discarded Save Name' }],
        rules,
        updated_at: '2026-10-09T02:00:00Z',
      })
      saveOutcome = await savePromise
    })
    await flush()

    expect(saveOutcome).toBe(false)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Profile name"]')?.value).toBe('Fresh Reopened Edit')
    const selectEl = () => container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!
    expect(Array.from(selectEl().options).map(o => o.textContent)).toEqual([
      'None (recorder defaults)',
      'Original Profile',
    ])

    // Part B: proj-1 -> proj-2 -> proj-1 round-trip while proj-1's first save is in flight!
    let resolveRoundTripSave!: (value: unknown) => void
    apiMock.getRecordingProfiles.mockImplementation(async (project: string) => {
      if (project === 'proj-1') {
        return { profiles: [{ id: 'p1', name: 'Reloaded Proj 1' }], rules, updated_at: '2026-10-09T04:00:00Z' }
      }
      return { profiles: [{ id: 'p2', name: 'Proj 2' }], rules, updated_at: '2026-10-09T03:00:00Z' }
    })
    apiMock.saveRecordingProfiles.mockImplementationOnce(
      () => new Promise(resolve => { resolveRoundTripSave = resolve }),
    )

    await act(async () => button(container, 'Save profiles').click())
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(2)

    // Switch proj-1 -> proj-2 -> proj-1 before that save resolves
    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => { registrations.push({ guard, dirty }); return () => {} }}>
          <RecordingProfilesCard projectId="proj-2" selectedId="" onSelect={vi.fn()} />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flush()
    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => { registrations.push({ guard, dirty }); return () => {} }}>
          <RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flush()
    expect(Array.from(selectEl().options).map(o => o.textContent)).toEqual([
      'None (recorder defaults)',
      'Reloaded Proj 1',
    ])

    await act(async () => {
      resolveRoundTripSave({
        profiles: [{ id: 'p1', name: 'Stale First Proj 1 Save' }],
        rules,
        updated_at: '2026-10-09T05:00:00Z',
      })
      await Promise.resolve()
    })
    await flush()

    expect(Array.from(selectEl().options).map(o => o.textContent)).toEqual([
      'None (recorder defaults)',
      'Reloaded Proj 1',
    ])
  })

  it('labels UserRulesEditor fields with htmlFor and gives Remove buttons accessible rule numbers (R-18)', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Rule Profile' }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    await act(async () => button(container, 'Add rule').click())
    await act(async () => button(container, 'Add rule').click())

    const rulesBox = container.querySelector('[data-testid="recording-profile-user-rules"]')!
    const ruleRows = rulesBox.querySelectorAll('.rec-profile-rule')
    expect(ruleRows).toHaveLength(2)

    const firstRow = ruleRows[0]!
    const labelFor = (text: string) =>
      Array.from(firstRow.querySelectorAll('label')).find(label => label.textContent?.trim() === text)!
    for (const labelText of ['Parameter name', 'Match type', 'Left boundary', 'Right boundary', 'Hosts']) {
      const label = labelFor(labelText)
      expect(label, labelText).toBeDefined()
      const controlId = label.getAttribute('for')
      expect(controlId, labelText).toBeTruthy()
      const control = firstRow.querySelector<HTMLInputElement | HTMLSelectElement>(`#${CSS.escape(controlId!)}`)
      expect(control, labelText).not.toBeNull()
      expect(control!.labels?.[0]).toBe(label)
    }

    // Switching Match type to regex exposes a labeled Regex input
    const typeSelect = firstRow.querySelector<HTMLSelectElement>('select')!
    await act(async () => setValue(typeSelect, 'regex'))
    const regexLabel = labelFor('Regex')
    expect(regexLabel).toBeDefined()
    const regexInput = firstRow.querySelector<HTMLInputElement>(`#${CSS.escape(regexLabel.getAttribute('for')!)}`)
    expect(regexInput).not.toBeNull()
    expect(regexInput!.labels?.[0]).toBe(regexLabel)

    // Remove buttons satisfy WCAG 2.5.3 while distinguishing each rule
    const removeButtons = Array.from(rulesBox.querySelectorAll<HTMLButtonElement>('button')).filter(
      b => b.textContent?.trim() === 'Remove',
    )
    expect(removeButtons.map(b => b.getAttribute('aria-label'))).toEqual(['Remove rule 1', 'Remove rule 2'])
  })

  it('opens Manage profiles inside an accessible modal dialog with profile summary and dirty-close confirmation', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{
        id: 'p1',
        name: 'API capture',
        http_script_level: 'url',
        include_hosts: ['api.example.com'],
        correlation: { user_rules: [{ name: 'csrf', type: 'boundary', left: 'a', right: 'b' }] },
      }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} />))
    await flush()

    expect(container.querySelector('[data-testid="recording-profile-summary"]')?.textContent).toBe(
      'URL requests only · 1 included host · 1 project correlation rules',
    )

    const manageBtn = button(container, 'Manage profiles')
    manageBtn.focus()
    await act(async () => manageBtn.click())
    const dialog = container.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    expect(dialog).not.toBeNull()
    expect(dialog.textContent).toContain('Recording profiles')

    // Closing clean via Cancel skips window.confirm and restores focus to opener.
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(false)
    await act(async () => button(dialog, 'Cancel').click())
    expect(confirmSpy).not.toHaveBeenCalled()
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(manageBtn)

    // Reopen, edit profile name so draft becomes dirty, cancel confirm -> stays open, confirm -> closes.
    await act(async () => manageBtn.click())
    const reopenedDialog = container.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    const nameInput = reopenedDialog.querySelector<HTMLInputElement>('input.rec-input')!
    await act(async () => setValue(nameInput, 'API capture edited'))

    await act(async () => button(reopenedDialog, 'Cancel').click())
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[role="dialog"]')).not.toBeNull()

    confirmSpy.mockReturnValue(true)
    await act(async () => reopenedDialog.querySelector<HTMLButtonElement>('[aria-label="Close recording profiles dialog"]')!.click())
    expect(confirmSpy).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(manageBtn)
    confirmSpy.mockRestore()
  })

  it('hides the portaled profile dialog when hidden becomes true and restores it with draft edits when hidden returns false', async () => {
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Original profile' }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} hidden={false} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    expect(dialog).not.toBeNull()
    const nameInput = dialog.querySelector<HTMLInputElement>('input.rec-input')!
    await act(async () => setValue(nameInput, 'Edited while open'))
    expect(nameInput.value).toBe('Edited while open')

    // When hidden becomes true (e.g. stage flips to capture or studio parked behind ScriptEditor),
    // the portaled dialog unmounts cleanly instead of staying visibly stuck without Escape isolation.
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} hidden={true} />))
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(container.querySelector<HTMLElement>('[data-testid="recording-profiles-card"]')!.hidden).toBe(true)

    // Returning hidden to false brings back the dialog with the unsaved draft preserved.
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} hidden={false} />))
    const restoredDialog = document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    expect(restoredDialog).not.toBeNull()
    expect(restoredDialog.querySelector<HTMLInputElement>('input.rec-input')!.value).toBe('Edited while open')
  })

  it('disables profile tabs, New profile, Duplicate, and Delete while saveRecordingProfiles is pending', async () => {
    let resolveSave!: (value: unknown) => void
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [
        { id: 'p1', name: 'Profile One' },
        { id: 'p2', name: 'Profile Two' },
      ],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    apiMock.saveRecordingProfiles.mockImplementationOnce(
      () => new Promise(resolve => { resolveSave = resolve }),
    )
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} />))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    const nameInput = () => dialog().querySelector<HTMLInputElement>('input[aria-label="Profile name"]')!
    await act(async () => setValue(nameInput(), 'Profile One Edited'))

    await act(async () => button(dialog(), 'Save profiles').click())
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(1)

    const findDialogBtn = (label: string) =>
      Array.from(dialog().querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === label)!
    const tabTwoBtn = findDialogBtn('Profile Two')
    const newBtn = findDialogBtn('New profile')
    const dupBtn = findDialogBtn('Duplicate')
    const delBtn = findDialogBtn('Delete')

    expect(tabTwoBtn.disabled).toBe(true)
    expect(newBtn.disabled).toBe(true)
    expect(dupBtn.disabled).toBe(true)
    expect(delBtn.disabled).toBe(true)

    await act(async () => {
      tabTwoBtn.click()
      newBtn.click()
      dupBtn.click()
      delBtn.click()
    })
    expect(nameInput().value).toBe('Profile One Edited')
    expect(dialog().querySelectorAll('[aria-label="Recording profiles"] button')).toHaveLength(2)

    await act(async () => {
      resolveSave({
        profiles: [
          { id: 'p1', name: 'Profile One Edited' },
          { id: 'p2', name: 'Profile Two' },
        ],
        rules,
        updated_at: '2026-10-09T02:00:00Z',
      })
      await Promise.resolve()
    })
    await flush()
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('deduplicates concurrent save() invocations from Save profiles and NavigationGuard (Round 5 #2)', async () => {
    let resolveSave!: (value: unknown) => void
    const registrations: Array<{ guard: NavigationGuard; dirty: boolean }> = []
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Profile One' }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    apiMock.saveRecordingProfiles.mockImplementationOnce(
      () => new Promise(resolve => { resolveSave = resolve }),
    )

    await act(async () => {
      root.render(
        <NavigationGuardRegisterContext.Provider value={(guard, dirty) => { registrations.push({ guard, dirty }); return () => {} }}>
          <RecordingProfilesCard projectId="proj-1" selectedId="p1" onSelect={vi.fn()} />
        </NavigationGuardRegisterContext.Provider>,
      )
    })
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    await act(async () => setValue(dialog.querySelector<HTMLInputElement>('input[aria-label="Profile name"]')!, 'Updated Profile'))

    let guardSavePromise!: Promise<boolean>
    await act(async () => {
      // Trigger Save profiles and concurrent NavigationGuard save() before React commits disabled={saving}
      button(dialog, 'Save profiles').click()
      button(dialog, 'Save profiles').click()
      guardSavePromise = Promise.resolve(registrations[registrations.length - 1]!.guard.save!())
    })
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(1)

    let guardOutcome = false
    await act(async () => {
      resolveSave({
        profiles: [{ id: 'p1', name: 'Updated Profile' }],
        rules,
        updated_at: '2026-10-09T02:00:00Z',
      })
      guardOutcome = await guardSavePromise
    })
    await flush()
    expect(guardOutcome).toBe(true)
    expect(apiMock.saveRecordingProfiles).toHaveBeenCalledTimes(1)
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('renders sibling help popovers on complex profile fields and notifies onSelectHelpField without nesting inside labels', async () => {
    const onSelectHelpField = vi.fn()
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Profile One' }],
      rules,
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(
      <RecordingProfilesCard
        projectId="proj-1"
        selectedId="p1"
        onSelect={vi.fn()}
        onSelectHelpField={onSelectHelpField}
      />,
    ))
    await flush()

    await act(async () => button(container, 'Manage profiles').click())
    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')!
    expect(dialog).not.toBeNull()

    const cases: Array<[string, 'http_script_level' | 'resource_mode' | 'scrub_sensitive']> = [
      ['About HTTP script level', 'http_script_level'],
      ['About non-HTML resources', 'resource_mode'],
      ['About scrub sensitive credentials and headers', 'scrub_sensitive'],
    ]
    for (const [label, fieldId] of cases) {
      const trigger = dialog.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)
      expect(trigger, label).not.toBeNull()
      expect(trigger!.closest('label')).toBeNull()
      await act(async () => {
        trigger!.click()
      })
      expect(onSelectHelpField).toHaveBeenLastCalledWith(fieldId)
      const popoverPanel = document.body.querySelector<HTMLElement>('.ux-info-popover-panel')
      expect(popoverPanel).not.toBeNull()
      expect(popoverPanel!.textContent).not.toBe('')
    }
  })

  it('lets read-only users select and inspect profiles while disabling Manage profiles', async () => {
    const onSelect = vi.fn()
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [{ id: 'p1', name: 'Read-only profile', http_script_level: 'url' }],
      rules: [],
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(
      <RecordingProfilesCard
        projectId="proj-1"
        selectedId="p1"
        onSelect={onSelect}
        canManage={false}
      />,
    ))
    await flush()

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Recording profile"]')!
    expect(select.disabled).toBe(false)
    expect(select.value).toBe('p1')
    expect(container.querySelector('[data-testid="recording-profile-summary"]')?.textContent).toContain('URL requests only')
    expect(button(container, 'Manage profiles').disabled).toBe(true)

    await act(async () => {
      select.value = ''
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onSelect).toHaveBeenCalledWith('', undefined)
    await act(async () => button(container, 'Manage profiles').click())
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
  })

  it('renders an inline profile list for Shared assets inspection and targeted editing', async () => {
    const onSelect = vi.fn()
    apiMock.getRecordingProfiles.mockResolvedValue({
      profiles: [
        { id: 'p1', name: 'Profile One', http_script_level: 'html' },
        { id: 'p2', name: 'Profile Two', http_script_level: 'url' },
      ],
      rules: [],
      updated_at: '2026-10-09T01:00:00Z',
    })
    await act(async () => root.render(
      <RecordingProfilesCard
        projectId="proj-1"
        selectedId="p1"
        onSelect={onSelect}
        canManage={false}
        showProfileList
      />,
    ))
    await flush()

    const list = container.querySelector('ul[aria-label="Saved recording profiles"]')!
    expect(list).not.toBeNull()
    expect(list.querySelectorAll('li')).toHaveLength(2)
    expect(list.textContent).toContain('Profile One')
    expect(list.textContent).toContain('Profile Two')
    expect(list.querySelectorAll('button').length).toBe(2)

    await act(async () => button(container, 'Inspect').click())
    expect(onSelect).toHaveBeenCalledWith('p2', expect.objectContaining({ id: 'p2', name: 'Profile Two' }))

    await act(async () => root.render(
      <RecordingProfilesCard
        projectId="proj-1"
        selectedId="p1"
        onSelect={onSelect}
        canManage
        showProfileList
      />,
    ))
    await flush()

    const editButtons = Array.from(list.querySelectorAll('button')).filter(b => b.textContent === 'Edit')
    expect(editButtons).toHaveLength(2)
    await act(async () => editButtons[1]!.click())
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull()
  })

  it('keeps Manage profiles disabled while loading or after load failure, and clears prior updated_at on project switch', async () => {
    let resolvePending: (value: { profiles: Array<{ id: string; name: string }>; rules: typeof rules; updated_at: string }) => void = () => undefined
    apiMock.getRecordingProfiles.mockImplementationOnce(() => new Promise(resolve => { resolvePending = resolve }))

    await act(async () => root.render(<RecordingProfilesCard projectId="proj-1" selectedId="" onSelect={vi.fn()} />))
    expect(button(container, 'Manage profiles').disabled).toBe(true)
    await act(async () => button(container, 'Manage profiles').click())
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()

    await act(async () => {
      resolvePending({ profiles: [{ id: 'p1', name: 'Existing' }], rules, updated_at: '2026-10-09T01:00:00Z' })
    })
    await flush()
    expect(button(container, 'Manage profiles').disabled).toBe(false)

    // Switch projects to one whose GET rejects: error displays, updatedAt is cleared, and Manage profiles stays disabled.
    apiMock.getRecordingProfiles.mockRejectedValueOnce(new Error('network error'))
    await act(async () => root.render(<RecordingProfilesCard projectId="proj-2" selectedId="" onSelect={vi.fn()} />))
    expect(button(container, 'Manage profiles').disabled).toBe(true)
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('network error')
    expect(button(container, 'Manage profiles').disabled).toBe(true)
    await act(async () => button(container, 'Manage profiles').click())
    expect(document.body.querySelector('[role="dialog"]')).toBeNull()
    expect(apiMock.saveRecordingProfiles).not.toHaveBeenCalled()
  })
})
