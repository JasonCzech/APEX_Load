// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TimeslotsPanel from './TimeslotsPanel'
import { zonedLocalToISO } from './timeslotTimezoneModel'
import { CapacityTimeslot } from '../types'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

// The panel renders instants with the shared formatDateTime (zone-labelled, no seconds).
const displayFormat: Intl.DateTimeFormatOptions = { year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', timeZoneName: 'short' }

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const capacityApiMock = {
  listTimeslots: vi.fn(),
  getTimeslot: vi.fn(),
  createTimeslot: vi.fn(),
  updateTimeslot: vi.fn(),
  deleteTimeslot: vi.fn(),
  checkTimeslotAvailability: vi.fn(),
  approveTimeslot: vi.fn(),
  rejectTimeslot: vi.fn(),
  bindTimeslot: vi.fn(),
}

vi.mock('../hooks/api/useCapacityApi', () => ({
  useCapacityApi: () => capacityApiMock,
}))

const fleetApiMock = {
  listFleetPools: vi.fn().mockResolvedValue({ fleet_pools: [{ id: 'pool-1', name: 'East Pool', status: 'active' }], count: 1 }),
}

vi.mock('../hooks/api/useFleetApi', () => ({
  useFleetApi: () => fleetApiMock,
}))

let container: HTMLElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  vi.clearAllMocks()
})

async function flush() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function setNativeInput(element: HTMLInputElement | null | undefined, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(element, value)
  element?.dispatchEvent(new Event('input', { bubbles: true }))
}

function slot(overrides: Partial<CapacityTimeslot>): CapacityTimeslot {
  return {
    id: 'slot-1',
    project_id: 'proj-a',
    start_at: '2026-07-01T10:00:00Z',
    end_at: '2026-07-01T12:00:00Z',
    timezone: 'UTC',
    approval_state: 'pending',
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

describe('TimeslotsPanel', () => {
  it('interprets reservation wall-clock input in the selected timezone', () => {
    expect(zonedLocalToISO('2026-08-04T09:30', 'UTC')).toBe('2026-08-04T09:30:00.000Z')
    expect(zonedLocalToISO('2026-08-04T09:30', 'America/New_York')).toBe('2026-08-04T13:30:00.000Z')
    expect(zonedLocalToISO('2026-03-08T02:30', 'America/New_York')).toBe('')
    expect(zonedLocalToISO('2026-11-01T01:30', 'America/New_York')).toBe('2026-11-01T05:30:00.000Z')
  })
  // Pick a zone whose wall-clock differs from the runner's local zone so the
  // assertions below stay meaningful wherever the suite runs.
  function foreignZone(instant: string): string {
    const local = new Date(instant).toLocaleString()
    return ['Asia/Tokyo', 'America/Los_Angeles']
      .find(candidate => new Date(instant).toLocaleString(undefined, { timeZone: candidate }) !== local) as string
  }

  it('renders the reservation window in the slot timezone, not the browser zone', async () => {
    const startAt = '2026-07-01T13:00:00Z'
    const endAt = '2026-07-01T17:00:00Z'
    const zone = foreignZone(startAt)
    const inZone = (value: string) => new Date(value).toLocaleString(undefined, { ...displayFormat, timeZone: zone })
    capacityApiMock.listTimeslots.mockResolvedValue({
      timeslots: [slot({ timezone: zone, start_at: startAt, end_at: endAt })],
      count: 1,
    })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const title = container.querySelector('.pp-row-title')?.textContent || ''
    expect(title).toContain(inZone(startAt))
    expect(title).toContain(inZone(endAt))
    expect(title).not.toContain(new Date(startAt).toLocaleString(undefined, displayFormat))
    expect(container.querySelector('.pp-row-meta')?.textContent).toContain(zone)
  })

  it('confirms deletion against the reservation window in its own timezone', async () => {
    const startAt = '2026-07-01T13:00:00Z'
    const endAt = '2026-07-01T17:00:00Z'
    const zone = foreignZone(startAt)
    const inZone = (value: string) => new Date(value).toLocaleString(undefined, { ...displayFormat, timeZone: zone })
    capacityApiMock.listTimeslots.mockResolvedValue({
      timeslots: [slot({ approval_state: 'approved', timezone: zone, start_at: startAt, end_at: endAt })],
      count: 1,
    })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Delete')?.click()
    })
    const description = String(confirm.mock.calls[0]?.[0] || '')
    confirm.mockRestore()
    expect(capacityApiMock.deleteTimeslot).not.toHaveBeenCalled()
    expect(description).toContain(inZone(startAt))
    expect(description).toContain(inZone(endAt))
    expect(description).toContain(zone)
    expect(description).not.toContain(new Date(startAt).toLocaleString(undefined, displayFormat))
  })

  it('asks only administrators for fleet pools, which only they may read', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" />)
    })
    await flush()
    expect(fleetApiMock.listFleetPools).not.toHaveBeenCalled()
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(fleetApiMock.listFleetPools).toHaveBeenCalled()
  })

  it('prompts to select a project when none is active and does not fetch', async () => {
    await act(async () => {
      root.render(<TimeslotsPanel canManage />)
    })
    await flush()
    expect(capacityApiMock.listTimeslots).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Select a project')
  })

  it('shows the empty state and New booking action for an active project', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(capacityApiMock.listTimeslots).toHaveBeenCalledWith({ project_id: 'proj-a', limit: 100, offset: 0 })
    expect(container.textContent).toContain('No capacity reservations')
    expect(container.textContent).toContain('New booking')
  })

  it('renders a pending timeslot with approve/reject actions', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(container.querySelector('.pp-pill-warning')).toBeTruthy()
    expect(container.textContent).toContain('Approve')
    expect(container.textContent).toContain('Reject')
    const approveBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Approve reservation "]')
    const rejectBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Reject reservation "]')
    const deleteBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Delete reservation "]')
    expect(approveBtn?.textContent).toBe('Approve')
    expect(rejectBtn?.textContent).toBe('Reject')
    expect(deleteBtn?.textContent).toBe('Delete')
  })

  it('offers Bind test for an approved, unbound timeslot', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'approved' })], count: 1 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(container.querySelector('.pp-pill-success')).toBeTruthy()
    expect(container.textContent).toContain('Bind test')
    expect(container.querySelector<HTMLButtonElement>('button[aria-label^="Bind test to reservation "]')?.textContent).toBe('Bind test')
    expect(container.textContent).not.toContain('Approve')
  })

  it('approves a timeslot and reloads', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
    capacityApiMock.approveTimeslot.mockResolvedValue(slot({ approval_state: 'approved' }))
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const approveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Approve')
    await act(async () => {
      approveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()
    expect(capacityApiMock.approveTimeslot).toHaveBeenCalledWith('slot-1')
    expect(capacityApiMock.listTimeslots).toHaveBeenCalledTimes(2)
  })

  it('retries approval with an accessible in-app conflict override modal when requested by the server', async () => {
    const promptSpy = vi.spyOn(window, 'prompt')
    try {
      capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
      let rejectSecondOverride!: (err: unknown) => void
      capacityApiMock.approveTimeslot
        .mockRejectedValueOnce(new ApiError('overbooked; pass conflict_override with a reason to approve anyway', 409))
        .mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectSecondOverride = reject }))
      await act(async () => {
        root.render(<TimeslotsPanel projectId="proj-a" canManage />)
      })
      await flush()
      const approveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Approve')
      await act(async () => {
        approveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flush()
      await flushFocus()
      expect(promptSpy).not.toHaveBeenCalled()
      expect(capacityApiMock.approveTimeslot).toHaveBeenNthCalledWith(1, 'slot-1')

      const dialog = container.querySelector<HTMLElement>('[role="dialog"]')!
      expect(dialog).not.toBeNull()
      expect(dialog.textContent).toContain('Approve overlapping reservation')
      const reasonInput = dialog.querySelector<HTMLTextAreaElement>('textarea')!
      expect(document.activeElement).toBe(reasonInput)

      // Untouched blur does not flash validation error before typing
      await act(async () => {
        reasonInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
      })
      expect(dialog.querySelector('.pp-field-error')).toBeNull()

      // Submitting empty via button click shows inline validation, focuses textarea, and skips API
      const overrideSubmitBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Override & approve')!
      await act(async () => { overrideSubmitBtn.click() })
      expect(reasonInput.getAttribute('aria-invalid')).toBe('true')
      expect(dialog.querySelector('.pp-field-error[role="alert"]')?.textContent).toBe('Enter an override reason.')
      expect(document.activeElement).toBe(reasonInput)
      expect(capacityApiMock.approveTimeslot).toHaveBeenCalledTimes(1)

      await act(async () => {
        Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set?.call(reasonInput, 'approved maintenance window')
        reasonInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      // In-flight submission locks Cancel/Close/Escape; failure shows modal alert
      await act(async () => { overrideSubmitBtn.click() })
      const cancelBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')!
      expect(cancelBtn.disabled).toBe(true)
      await act(async () => {
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })
      expect(container.querySelector('[role="dialog"]')).not.toBeNull()

      await act(async () => {
        rejectSecondOverride(new ApiError('override window still denied by policy', 409))
      })
      await flush()
      expect(container.querySelector('[role="dialog"] .pp-error[role="alert"]')?.textContent).toContain('override window still denied by policy')

      // Editing clears stale submission error; Escape dismisses once idle; reopen & succeed
      await act(async () => {
        Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set?.call(reasonInput, 'approved maintenance window v2')
        reasonInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(container.querySelector('[role="dialog"] .pp-error')).toBeNull()

      await act(async () => {
        document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      })
      expect(container.querySelector('[role="dialog"]')).toBeNull()

      capacityApiMock.approveTimeslot
        .mockRejectedValueOnce(new ApiError('overbooked; pass conflict_override with a reason to approve anyway', 409))
        .mockResolvedValueOnce(slot({ approval_state: 'approved' }))
      await act(async () => { approveButton?.click() })
      await flush()
      const reopenedDialog = container.querySelector<HTMLElement>('[role="dialog"]')!
      const reopenedReason = reopenedDialog.querySelector<HTMLTextAreaElement>('textarea')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set?.call(reopenedReason, 'approved maintenance window v2')
        reopenedReason.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => {
        Array.from(reopenedDialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Override & approve')!.click()
      })
      await flush()
      expect(container.querySelector('[role="dialog"]')).toBeNull()
      expect(capacityApiMock.approveTimeslot).toHaveBeenLastCalledWith('slot-1', {
        conflict_override: true,
        reason: 'approved maintenance window v2',
      })
      expect(capacityApiMock.listTimeslots).toHaveBeenCalledTimes(2)

      // Switching projects closes any open conflictOverride dialog
      capacityApiMock.approveTimeslot.mockRejectedValueOnce(new ApiError('overbooked; pass conflict_override with a reason to approve anyway', 409))
      capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
      await act(async () => { root.render(<TimeslotsPanel projectId="proj-b" canManage />) })
      await flush()
      const approveAgain = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Approve')
      await act(async () => { approveAgain?.click() })
      await flush()
      expect(container.querySelector('[role="dialog"]')).not.toBeNull()
      await act(async () => { root.render(<TimeslotsPanel projectId="proj-c" canManage />) })
      expect(container.querySelector('[role="dialog"]')).toBeNull()
    } finally {
      promptSpy.mockRestore()
    }
  })

  it('scopes a created reservation to the selected fleet pool', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    capacityApiMock.createTimeslot.mockResolvedValue(slot({}))
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')
    await act(async () => {
      newButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()
    const setInput = (el: Element | null, value: string) => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(el, value)
      el?.dispatchEvent(new Event('input', { bubbles: true }))
    }
    const dt = container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    await act(async () => {
      setInput(dt[0], '2026-07-01T10:00')
      setInput(dt[1], '2026-07-01T12:00')
    })
    await flush()
    const poolSelect = Array.from(container.querySelectorAll<HTMLSelectElement>('select')).find(select => select.textContent?.includes('East Pool'))
    expect(poolSelect?.textContent).toContain('East Pool')
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
      setter?.call(poolSelect, 'pool-1')
      poolSelect?.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flush()
    const reserveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Reserve')
    await act(async () => {
      reserveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flush()
    expect(capacityApiMock.createTimeslot).toHaveBeenCalledTimes(1)
    const payload = capacityApiMock.createTimeslot.mock.calls[0][0] as { requested_capacity?: { pool_id?: string } }
    expect(payload.requested_capacity?.pool_id).toBe('pool-1')
  })

  it('explains an inverted window and an invalid generator count instead of only disabling Reserve', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const newButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')
    await act(async () => newButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flush()
    const setInput = (el: Element | null, value: string) => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(el, value)
      el?.dispatchEvent(new Event('input', { bubbles: true }))
    }
    const dt = container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    await act(async () => {
      setInput(dt[0], '2026-07-01T12:00')
      setInput(dt[1], '2026-07-01T10:00')
    })
    expect(container.querySelector('#timeslot-range-error')?.textContent).toBe('End must be after Start.')
    expect(dt[1].getAttribute('aria-invalid')).toBe('true')
    await act(async () => setInput(dt[1], '2026-07-01T14:00'))
    expect(container.querySelector('#timeslot-range-error')).toBeNull()
    const generators = container.querySelector<HTMLInputElement>('[aria-describedby="timeslot-generators-note"]')!
    await act(async () => setInput(generators, '0'))
    expect(container.querySelector('#timeslot-generators-note')?.textContent).toContain('1 or more')
    const reserveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Reserve')!
    expect(reserveButton.disabled).toBe(false)
    await act(async () => { reserveButton.click() })
    expect(document.activeElement).toBe(generators)
    expect(capacityApiMock.createTimeslot).not.toHaveBeenCalled()
    // The time zone is found in a list of every zone, never free text.
    const timeZoneInput = container.querySelector<HTMLInputElement>('input[aria-label="Time zone"]')!
    expect(timeZoneInput.getAttribute('list')).toBeNull()
    await act(async () => { timeZoneInput.focus() })
    expect(timeZoneInput.getAttribute('list')).toBeTruthy()
  })

  it('opens a labelled reservation dialog, focuses the start field, and restores focus on Escape', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()

    const trigger = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')
    trigger?.focus()
    await act(async () => {
      trigger?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushFocus()

    const dialog = container.querySelector<HTMLElement>('[role="dialog"]')
    const start = container.querySelector<HTMLInputElement>('input[type="datetime-local"]')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')
    expect(document.getElementById(dialog?.getAttribute('aria-labelledby') || '')?.textContent).toBe('New scheduled booking')
    expect(document.activeElement).toBe(start)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it('announces asynchronous loading errors', async () => {
    capacityApiMock.listTimeslots.mockRejectedValue(new ApiError('reservation service unavailable', 503))
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('reservation service unavailable')
  })

  it('announces availability-check failures from inside the reservation dialog', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    capacityApiMock.checkTimeslotAvailability.mockRejectedValueOnce(new ApiError('capacity check unavailable', 503))
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage />)
    })
    await flush()
    const trigger = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')
    await act(async () => {
      trigger?.click()
    })
    const setInput = (element: HTMLInputElement | undefined, value: string) => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(element, value)
      element?.dispatchEvent(new Event('input', { bubbles: true }))
    }
    const fields = container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    await act(async () => {
      setInput(fields[0], '2026-07-01T10:00')
      setInput(fields[1], '2026-07-01T12:00')
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Check availability')?.click()
    })
    await flush()
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('capacity check unavailable')
  })

  it('disables reservation creation and hides row management actions without permission', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
    await act(async () => {
      root.render(<TimeslotsPanel projectId="proj-a" canManage={false} />)
    })
    await flush()
    const newButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')
    expect(newButton).toBeTruthy()
    expect(newButton?.disabled).toBe(true)
    expect(container.textContent).not.toContain('Approve')
    expect(container.textContent).not.toContain('Delete')
  })

  it('ignores a late timeslot response from the previous project', async () => {
    let resolveProjectA: ((value: { timeslots: CapacityTimeslot[]; count: number }) => void) | undefined
    capacityApiMock.listTimeslots.mockImplementation(({ project_id }: { project_id: string }) => {
      if (project_id === 'proj-a') return new Promise(resolve => { resolveProjectA = resolve })
      return Promise.resolve({ timeslots: [slot({ id: 'slot-b', project_id: 'proj-b', scenario_id: 'project-b-scenario' })], count: 1 })
    })
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-b" canManage />) })
    await flush()
    expect(container.textContent).toContain('project-b-scenario')

    await act(async () => {
      resolveProjectA?.({ timeslots: [slot({ scenario_id: 'stale-project-a-scenario' })], count: 1 })
    })
    await flush()
    expect(container.textContent).toContain('project-b-scenario')
    expect(container.textContent).not.toContain('stale-project-a-scenario')
  })

  it('closes and clears a reservation draft when the project changes', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New booking')?.click()
    })
    const dateFields = container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
    await act(async () => setNativeInput(dateFields[0], '2026-07-01T10:00'))

    await act(async () => { root.render(<TimeslotsPanel projectId="proj-b" canManage />) })
    await flush()
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New booking')?.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[type="datetime-local"]')?.value).toBe('')
  })

  it('keeps the last good timeslot list when a same-project refresh fails', async () => {
    capacityApiMock.listTimeslots.mockResolvedValueOnce({ timeslots: [slot({ approval_state: 'pending', scenario_id: 'retained-scenario' })], count: 1 })
    capacityApiMock.approveTimeslot.mockResolvedValue(slot({ approval_state: 'approved' }))
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
    await flush()
    capacityApiMock.listTimeslots.mockRejectedValueOnce(new ApiError('timeslot refresh unavailable', 503))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Approve')?.click()
    })
    await flush()
    expect(container.textContent).toContain('retained-scenario')
    expect(container.textContent).toContain('timeslot refresh unavailable')
  })

  it('keeps the bind draft open when binding fails so it can be retried', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'approved' })], count: 1 })
    capacityApiMock.bindTimeslot.mockRejectedValue(new ApiError('bind failed', 409))
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Bind test')?.click()
    })
    const testInput = container.querySelector<HTMLInputElement>('input[placeholder="test id to bind"]')
    await act(async () => setNativeInput(testInput, 'test-1'))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Bind')?.click()
    })
    await flush()
    expect(container.querySelector<HTMLInputElement>('input[placeholder="test id to bind"]')?.value).toBe('test-1')
    expect(container.textContent).toContain('bind failed')
  })

  it('confirms a reservation delete by its window and reports a failed delete', async () => {
    capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'approved' })], count: 1 })
    capacityApiMock.deleteTimeslot.mockRejectedValue(new ApiError('delete failed', 503))
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Delete')?.click()
    })
    await flush()
    // The window identifies the reservation; no internal id has to be retyped.
    expect(confirm.mock.calls[0]?.[0]).toMatch(/^Permanently delete the capacity reservation for .+ → .+\?$/)
    expect(container.querySelector('[role="dialog"] input')).toBeNull()
    expect(capacityApiMock.deleteTimeslot).toHaveBeenCalledWith('slot-1')
    expect(container.textContent).toContain('delete failed')
    confirm.mockRestore()
  })

	it('guards a dirty reservation draft before closing the editor', async () => {
		capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<TimeslotsPanel projectId="proj-a" canManage />
				</NavigationGuardProvider>,
			)
		})
		await flush()
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'New booking')?.click()
		})
		const start = container.querySelector<HTMLInputElement>('input[type="datetime-local"]')
		await act(async () => setNativeInput(start, '2026-07-01T10:00'))
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(button => button.textContent === 'Cancel')?.click()
		})

		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
		expect(container.querySelector<HTMLInputElement>('input[type="datetime-local"]')?.value).toBe('2026-07-01T10:00')
		const discard = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')
		await act(async () => discard?.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
		expect(container.querySelector('input[type="datetime-local"]')).toBeNull()
	})

	it('emits initial loading, settled counts, noProject, and list errors via onSummaryChange without refresh flicker', async () => {
		const onSummaryChange = vi.fn()
		await act(async () => {
			root.render(<TimeslotsPanel canManage onSummaryChange={onSummaryChange} />)
		})
		expect(onSummaryChange).toHaveBeenLastCalledWith({
			total: 0,
			approved: 0,
			pending: 0,
			loading: false,
			error: '',
			noProject: true,
		})

		onSummaryChange.mockClear()
		let resolveFirst!: (val: { timeslots: ReturnType<typeof slot>[]; count: number }) => void
		capacityApiMock.listTimeslots.mockReturnValueOnce(new Promise(resolve => { resolveFirst = resolve }))
		await act(async () => {
			root.render(<TimeslotsPanel projectId="proj-a" canManage onSummaryChange={onSummaryChange} />)
		})
		expect(onSummaryChange).toHaveBeenCalledWith(expect.objectContaining({ loading: true, noProject: false }))

		await act(async () => {
			resolveFirst({
				timeslots: [
					slot({ id: 'slot-1', approval_state: 'approved' }),
					slot({ id: 'slot-2', approval_state: 'pending' }),
				],
				count: 2,
			})
		})
		await flush()
		expect(onSummaryChange).toHaveBeenLastCalledWith({
			total: 2,
			approved: 1,
			pending: 1,
			loading: false,
			error: '',
			noProject: false,
		})

		// Error on subsequent failure surfaces error while staying non-loading
		onSummaryChange.mockClear()
		capacityApiMock.listTimeslots.mockRejectedValueOnce(new ApiError('timeslots backend unavailable', 503))
		await act(async () => {
			root.render(<TimeslotsPanel projectId="proj-b" canManage onSummaryChange={onSummaryChange} />)
		})
		await flush()
		expect(onSummaryChange).toHaveBeenLastCalledWith({
			total: 0,
			approved: 0,
			pending: 0,
			loading: false,
			error: 'timeslots backend unavailable',
			noProject: false,
		})
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('timeslots backend unavailable')

		// Opening & canceling New booking does not erase the inline listTimeslots error banner
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')?.click()
		})
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(b => b.textContent === 'Cancel')?.click()
		})
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('timeslots backend unavailable')
	})

	it('validates booking and bind modals only after interaction or button submit and focuses invalid inputs', async () => {
		capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ id: 'slot-1', approval_state: 'approved' })], count: 1 })
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<TimeslotsPanel projectId="proj-a" canManage />
				</NavigationGuardProvider>,
			)
		})
		await flush()

		// Reservation modal: blurring untouched empty Start/End does not flash errors; clicking Reserve reveals errors & focuses Start
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'New booking')?.click()
		})
		await flushFocus()
		const dt = container.querySelectorAll<HTMLInputElement>('input[type="datetime-local"]')
		await act(async () => {
			dt[0].dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
			dt[1].dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
		})
		expect(container.querySelector('#timeslot-start-error')).toBeNull()
		expect(container.querySelector('#timeslot-end-error')).toBeNull()

		const bookingForm = container.querySelector<HTMLFormElement>('[role="dialog"] form')
		expect(bookingForm?.noValidate).toBe(true)
		const reserveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Reserve')!
		await act(async () => { reserveBtn.click() })
		expect(container.querySelector('#timeslot-start-error')?.textContent).toBe('Start is required.')
		expect(container.querySelector('#timeslot-end-error')?.textContent).toBe('End is required.')
		expect(document.activeElement).toBe(dt[0])
		expect(capacityApiMock.createTimeslot).not.toHaveBeenCalled()

		// Dirtying then clearing End + blur reveals End required; NavigationGuard Save changes also validates instead of posting incomplete payload
		await act(async () => {
			setNativeInput(dt[0], '2026-07-01T10:00')
			setNativeInput(dt[1], '2026-07-01T12:00')
			setNativeInput(dt[1], '')
		})
		await act(async () => { dt[1].dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
		expect(container.querySelector('#timeslot-end-error')?.textContent).toBe('End is required.')

		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(b => b.textContent === 'Cancel')?.click()
		})
		await act(async () => {
			Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button')).find(b => b.textContent === 'Save changes')?.click()
		})
		expect(capacityApiMock.createTimeslot).not.toHaveBeenCalled()
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-actions button')).find(b => b.textContent === 'Cancel')?.click()
		})
		await act(async () => {
			Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button')).find(b => b.textContent === 'Discard changes')?.click()
		})

		// Bind modal: empty blur untouched does not flash error; clicking Bind focuses Test id & prevents API; dirty/clear + blur shows error
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Bind test')?.click()
		})
		await flushFocus()
		const bindInput = container.querySelector<HTMLInputElement>('input[placeholder="test id to bind"]')!
		await act(async () => { bindInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
		expect(container.querySelector('.pp-field-error')).toBeNull()

		await act(async () => {
			setNativeInput(bindInput, 'test-1')
			setNativeInput(bindInput, '   ')
		})
		await act(async () => { bindInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
		expect(container.querySelector('.pp-field-error[role="alert"]')?.textContent).toBe('Enter a test id.')

		await act(async () => { setNativeInput(bindInput, '') })
		const bindForm = container.querySelector<HTMLFormElement>('[role="dialog"] form')
		expect(bindForm?.noValidate).toBe(true)
		const bindBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Bind')!
		await act(async () => { bindBtn.click() })
		expect(container.querySelector('.pp-field-error[role="alert"]')?.textContent).toBe('Enter a test id.')
		expect(bindInput.getAttribute('aria-invalid')).toBe('true')
		expect(document.activeElement).toBe(bindInput)
		expect(capacityApiMock.bindTimeslot).not.toHaveBeenCalled()
	})

	it('qualifies duplicate reservation windows across pools and ids in row action aria-labels', async () => {
		capacityApiMock.listTimeslots.mockResolvedValue({
			timeslots: [
				slot({ id: 'slot-a', approval_state: 'pending', requested_capacity: { pool_id: 'pool-1', generators: 2 } }),
				slot({ id: 'slot-b', approval_state: 'pending', requested_capacity: { pool_id: 'pool-1', generators: 3 } }),
				slot({ id: 'slot-c', approval_state: 'approved', requested_capacity: { pool_id: 'pool-2', generators: 1 } }),
			],
			count: 3,
		})
		await act(async () => { root.render(<TimeslotsPanel projectId="proj-a" canManage />) })
		await flush()

		const deleteLabels = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
			.filter(b => b.textContent === 'Delete')
			.map(b => b.getAttribute('aria-label') || '')
		expect(deleteLabels).toHaveLength(3)
		expect(new Set(deleteLabels).size).toBe(3)
		expect(deleteLabels[0]).toContain('(East Pool) (slot-a)')
		expect(deleteLabels[1]).toContain('(East Pool) (slot-b)')
		expect(deleteLabels[2]).toContain('(pool-2)')

		const approveLabels = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
			.filter(b => b.textContent === 'Approve')
			.map(b => b.getAttribute('aria-label') || '')
		expect(new Set(approveLabels).size).toBe(2)
		expect(approveLabels[0]).toContain('(slot-a)')
		expect(approveLabels[1]).toContain('(slot-b)')
	})

	it('renders schedule configuration links with related-link styling and no middle-dot separators', async () => {
		capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [], count: 0 })
		await act(async () => {
			root.render(<TimeslotsPanel projectId="proj-a" canManage />)
		})
		await flush()
		const nav = container.querySelector('nav[aria-label="Schedule configuration"]')
		expect(nav?.classList.contains('settings-inline-actions')).toBe(true)
		expect(nav?.textContent).not.toContain('·')
		const links = Array.from(nav?.querySelectorAll<HTMLAnchorElement>('a') ?? [])
		expect(links).toHaveLength(2)
		expect(links.every(link => link.classList.contains('related-link'))).toBe(true)
	})

	it('renders reservations inside a keyboard-scrollable region', async () => {
		capacityApiMock.listTimeslots.mockResolvedValue({ timeslots: [slot({ approval_state: 'pending' })], count: 1 })
		await act(async () => {
			root.render(<TimeslotsPanel projectId="proj-a" canManage />)
		})
		await flush()
		expect(container.querySelector('.pp-list[role="region"][tabindex="0"][aria-label="Capacity reservations"]')).not.toBeNull()
	})
})

async function flushFocus() {
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 0))
  })
}
