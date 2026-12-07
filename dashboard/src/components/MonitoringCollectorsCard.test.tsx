// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import MonitoringCollectorsCard from './MonitoringCollectorsCard'
import { MonitoringCollector } from '../types'
import { ApiError } from '../hooks/apiClient'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const collectorsApiMock = {
  listCollectors: vi.fn(),
  getCollector: vi.fn(),
  createCollector: vi.fn(),
  patchCollector: vi.fn(),
  deleteCollector: vi.fn(),
  rotateCollectorToken: vi.fn(),
  getCollectorMetrics: vi.fn(),
}

vi.mock('../hooks/api/useMonitoringCollectorsApi', () => ({
  useMonitoringCollectorsApi: () => collectorsApiMock,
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

function collector(overrides: Partial<MonitoringCollector>): MonitoringCollector {
  return {
    id: 'c1',
    project_id: 'proj-a',
    name: 'edge-eu',
    health: 'healthy',
    allowed_metric_packs: ['oracle-db'],
    created_at: '',
    updated_at: '',
    ...overrides,
  }
}

describe('MonitoringCollectorsCard', () => {
  it('shows the empty state and Register action for an active project', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [], count: 0 })
    await act(async () => {
      root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />)
    })
    await flush()
		expect(collectorsApiMock.listCollectors).toHaveBeenCalledWith({ project_id: 'proj-a', limit: 100, offset: 0 })
    expect(container.textContent).toContain('No monitoring collectors yet')
    expect(container.textContent).toContain('Register Collector')
  })

  it('exposes the register form as a labelled modal and closes it with Escape', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [], count: 0 })
    await act(async () => {
      root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />)
    })
    await flush()
    const registerButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Register Collector')
    await act(async () => registerButton?.click())

    const dialog = container.querySelector<HTMLElement>('[role="dialog"]')
    expect(dialog?.getAttribute('aria-labelledby')).toBe('collector-create-dialog-title')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')

    await act(async () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })))
    expect(container.querySelector('[role="dialog"]')).toBeNull()
  })

  it('prompts to select a project when none is active and does not fetch', async () => {
    await act(async () => {
      root.render(<MonitoringCollectorsCard canManage />)
    })
    await flush()
    expect(collectorsApiMock.listCollectors).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Select a project')
  })

  it('renders collectors with health pills and hides management when not permitted', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({
      collectors: [collector({ name: 'edge-eu', health: 'healthy', last_seen_at: '2026-10-08T10:00:00Z' }), collector({ id: 'new', name: 'fresh', health: 'unreachable' })],
      count: 2,
    })
    await act(async () => {
      root.render(<MonitoringCollectorsCard projectId="proj-a" canManage={false} />)
    })
    await flush()
    expect(container.textContent).toContain('edge-eu')
    expect(container.querySelector('.pp-pill-success')).toBeTruthy()
    // Never heard from: new, not "unreachable".
    expect(container.textContent).toContain('awaiting first heartbeat')
    expect(container.textContent).not.toContain('unreachable')
    expect(container.textContent).not.toContain('Register Collector')
    expect(container.textContent).not.toContain('Rotate token')
  })

  it('shows the live metrics snapshot when Metrics is clicked (read-only, no manage role)', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({
      collectors: [collector({ id: 'c1', name: 'edge-eu', health: 'healthy' })],
      count: 1,
    })
    collectorsApiMock.getCollectorMetrics.mockResolvedValue({
      collector_id: 'c1',
      health: 'healthy',
      received_at: '2026-07-02T10:30:00Z',
      age_seconds: 3,
      stale: false,
      packs: [{ pack: 'linux-hosts', timestamp: '2026-07-02T10:30:00Z', samples: { cpu_pct: 12.5, load_avg_1m: 0.4 } }],
    })
    await act(async () => {
      root.render(<MonitoringCollectorsCard projectId="proj-a" canManage={false} />)
    })
    await flush()
    const metricsBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Metrics')
    expect(metricsBtn).toBeTruthy()
    expect(metricsBtn?.getAttribute('aria-label')).toBe('Metrics for collector edge-eu')
    await act(async () => {
      ;(metricsBtn as HTMLElement).click()
    })
    await flush()
    expect(collectorsApiMock.getCollectorMetrics).toHaveBeenCalledWith('c1')
    expect(container.textContent).toContain('online')
    expect(container.textContent).toContain('linux-hosts')
    expect(container.textContent).toContain('cpu_pct')
  })

  it('maps unreachable health to the muted pill', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({
      collectors: [collector({ health: 'unreachable' })],
      count: 1,
    })
    await act(async () => {
      root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />)
    })
    await flush()
    expect(container.querySelector('.pp-pill-muted')).toBeTruthy()
    expect(container.querySelector('.pp-pill-success')).toBeFalsy()
  })

  it('ignores a late collector response from the previous project', async () => {
    let resolveProjectA: ((value: { collectors: MonitoringCollector[]; count: number }) => void) | undefined
    collectorsApiMock.listCollectors.mockImplementation(({ project_id }: { project_id: string }) => {
      if (project_id === 'proj-a') {
        return new Promise(resolve => { resolveProjectA = resolve })
      }
      return Promise.resolve({ collectors: [collector({ id: 'c-b', project_id: 'proj-b', name: 'project-b-collector' })], count: 1 })
    })

    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-b" canManage />) })
    await flush()
    expect(container.textContent).toContain('project-b-collector')

    await act(async () => {
      resolveProjectA?.({ collectors: [collector({ name: 'stale-project-a-collector' })], count: 1 })
    })
    await flush()
    expect(container.textContent).toContain('project-b-collector')
    expect(container.textContent).not.toContain('stale-project-a-collector')
  })

  it('closes and clears a registration draft when the project changes', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [], count: 0 })
    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Register Collector')?.click()
    })
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(nameInput, 'project-a-draft')
      nameInput?.dispatchEvent(new Event('input', { bubbles: true }))
    })

    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-b" canManage />) })
    await flush()
    expect(container.querySelector('[role="dialog"]')).toBeNull()

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Register Collector')?.click()
    })
    expect(container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')?.value).toBe('')
  })

  it('keeps the last good collector list when a same-project refresh fails', async () => {
    collectorsApiMock.listCollectors.mockResolvedValueOnce({ collectors: [collector({ name: 'edge-eu' })], count: 1 })
    collectorsApiMock.rotateCollectorToken.mockResolvedValue({ token: 'rotated-token' })
    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
    await flush()
    collectorsApiMock.listCollectors.mockRejectedValueOnce(new ApiError('collector refresh unavailable', 503))

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rotate token')?.click()
    })
    await flush()
    expect(container.textContent).toContain('edge-eu')
    expect(container.textContent).toContain('collector refresh unavailable')
  })

  it('keeps a one-time token visible and explains how to copy it when clipboard access fails', async () => {
    collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [collector({ name: 'edge-eu' })], count: 1 })
    collectorsApiMock.rotateCollectorToken.mockResolvedValue({ token: 'rotated-token' })
    Object.defineProperty(document, 'execCommand', { configurable: true, value: vi.fn(() => false) })
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
    })
    await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
    await flush()

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rotate token')?.click()
    })
    await flush()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Copy')?.click()
    })
    await flush()

    expect(container.textContent).toContain('rotated-token')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Select the token and copy it manually')
  })

	it('guards a dirty collector registration before closing the editor', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [], count: 0 })
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<MonitoringCollectorsCard projectId="proj-a" canManage />
				</NavigationGuardProvider>,
			)
		})
		await flush()
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Register Collector')?.click()
		})
		const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(nameInput, 'edge-draft')
			nameInput?.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Cancel')?.click()
		})

		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
		expect(container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')?.value).toBe('edge-draft')
		const discard = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')
		await act(async () => discard?.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
		expect(container.querySelector('input[placeholder="e.g. edge-eu-collector"]')).toBeNull()
	})

	it('reports noProject when no project is selected, awaiting-heartbeat collectors as pending, avoids loading flicker on reload, and reports errors via onSummaryChange', async () => {
		vi.useFakeTimers()
		try {
			const onSummaryChange = vi.fn()
			await act(async () => {
				root.render(<MonitoringCollectorsCard canManage onSummaryChange={onSummaryChange} />)
			})
			expect(onSummaryChange).toHaveBeenLastCalledWith(expect.objectContaining({
				loading: false,
				noProject: true,
			}))

			onSummaryChange.mockClear()
			let resolveCollectors!: (value: { collectors: ReturnType<typeof collector>[]; count: number }) => void
			collectorsApiMock.listCollectors.mockReturnValueOnce(new Promise(resolve => { resolveCollectors = resolve }))
			await act(async () => {
				root.render(<MonitoringCollectorsCard projectId="proj-a" canManage onSummaryChange={onSummaryChange} />)
			})
			expect(onSummaryChange).toHaveBeenCalledTimes(1)
			expect(onSummaryChange).toHaveBeenLastCalledWith(expect.objectContaining({
				loading: true,
				noProject: false,
			}))

			await act(async () => {
				resolveCollectors({
					collectors: [collector({ id: 'col-pending', name: 'pending-collector', health: 'unknown', last_seen_at: undefined })],
					count: 1,
				})
			})
			await flush()

			expect(onSummaryChange).toHaveBeenLastCalledWith({
				total: 1,
				online: 0,
				stale: 0,
				offline: 0,
				pending: 1,
				loading: false,
				error: '',
				noProject: false,
			})

			// Action errors (e.g. getCollectorMetrics) show alert without altering listError / summary availability,
			// and background polls do not wipe active action errors.
			onSummaryChange.mockClear()
			collectorsApiMock.getCollectorMetrics.mockRejectedValueOnce(new ApiError('metrics timeout', 504))
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Metrics')?.click()
			})
			await flush()
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('metrics timeout')
			expect(container.querySelector('[role="alert"]')?.textContent).not.toContain('Previously loaded collector data may be stale.')
			expect(onSummaryChange).not.toHaveBeenCalled()

			collectorsApiMock.listCollectors.mockResolvedValueOnce({
				collectors: [collector({ id: 'col-pending', name: 'pending-collector', health: 'unknown', last_seen_at: undefined })],
				count: 1,
			})
			await act(async () => {
				vi.advanceTimersByTime(5000)
			})
			await flush()
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('metrics timeout')

			// Clear action error before testing failed poll stale-data warning
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Register Collector')?.click()
			})
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')?.click()
			})

			// Subsequent failed poll retains last count while reporting error & stale notice immediately
			collectorsApiMock.listCollectors.mockRejectedValueOnce(new ApiError('collector poll failed', 503))
			await act(async () => {
				vi.advanceTimersByTime(5000)
			})
			await flush()
			expect(onSummaryChange).toHaveBeenLastCalledWith(expect.objectContaining({
				total: 1,
				pending: 1,
				loading: false,
				error: 'collector poll failed',
				noProject: false,
			}))
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('collector poll failed')
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('Previously loaded collector data may be stale.')

			// Opening & canceling Register modal does not wipe an underlying listError
			onSummaryChange.mockClear()
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Register Collector')?.click()
			})
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')?.click()
			})
			expect(onSummaryChange).not.toHaveBeenCalled()
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('collector poll failed')

			// Subsequent background retry polls preserve listError while in flight instead of flickering Attention off/on
			let resolveRetry!: (val: { collectors: ReturnType<typeof collector>[]; count: number }) => void
			collectorsApiMock.listCollectors.mockImplementationOnce(() => new Promise(resolve => { resolveRetry = resolve }))
			onSummaryChange.mockClear()
			await act(async () => {
				vi.advanceTimersByTime(5000)
			})
			expect(container.querySelector('[role="alert"]')?.textContent).toContain('collector poll failed')
			expect(onSummaryChange).not.toHaveBeenCalledWith(expect.objectContaining({ error: '' }))

			await act(async () => {
				resolveRetry({ collectors: [collector({ id: 'col-pending', name: 'pending-collector', health: 'healthy', last_seen_at: '2026-11-20T00:00:00Z' })], count: 1 })
			})
			await flush()
			expect(onSummaryChange).toHaveBeenLastCalledWith(expect.objectContaining({ error: '', online: 1, total: 1 }))
		} finally {
			vi.useRealTimers()
		}
	})

	it('autofocuses Copy, guards uncopied dismissal, preserves focus transitions, and closes cleanly once copied', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [collector({ name: 'edge-eu' })], count: 1 })
		collectorsApiMock.rotateCollectorToken.mockResolvedValue({ token: 'secret-once-token' })
		const writeText = vi.fn().mockRejectedValueOnce(new Error('denied')).mockResolvedValue(undefined)
		Object.defineProperty(navigator, 'clipboard', {
			configurable: true,
			value: { writeText },
		})
		Object.defineProperty(document, 'execCommand', { configurable: true, value: vi.fn(() => false) })

		await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
		await flush()

		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Rotate token')?.click()
		})
		await flush()
		await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 0)) })

		const dialog = container.querySelector<HTMLElement>('[role="dialog"]')!
		expect(dialog).not.toBeNull()
		const copyBtn = Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Copy')
		expect(document.activeElement).toBe(copyBtn)

		// Failed copy still keeps uncopied dismissal guard active
		await act(async () => { copyBtn?.click() })
		await flush()
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('Select the token and copy it manually')

		// Header Close, backdrop click, and Escape all guard uncopied dismissal and move focus to Keep open
		const backdrop = container.querySelector<HTMLElement>('.pp-modal-overlay')!
		await act(async () => {
			backdrop.dispatchEvent(new Event('pointerdown', { bubbles: true }))
			backdrop.dispatchEvent(new MouseEvent('click', { bubbles: true }))
		})
		expect(container.querySelector('[role="dialog"]')).not.toBeNull()
		const keepOpenAfterBackdrop = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Keep open')
		expect(keepOpenAfterBackdrop).toBeDefined()
		expect(document.activeElement).toBe(keepOpenAfterBackdrop)
		expect(container.textContent).toContain("You haven't copied this token yet. It cannot be retrieved after closing.")

		// Keep open returns focus to Done (not document.body)
		await act(async () => { keepOpenAfterBackdrop?.click() })
		const doneBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Done')
		expect(document.activeElement).toBe(doneBtn)

		// Header Close also guards uncopied token -> Escape still blocked until Close without copying
		const headerCloseBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.pp-modal-header button')).find(b => b.textContent === 'Close')
		await act(async () => { headerCloseBtn?.click() })
		await act(async () => {
			document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
		})
		expect(container.querySelector('[role="dialog"]')).not.toBeNull()
		const closeUncopiedBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Close without copying')
		await act(async () => { closeUncopiedBtn?.click() })
		expect(container.querySelector('[role="dialog"]')).toBeNull()

		// Open again, copy succeeds, advance fake timer past 1500ms label reset, then Done closes cleanly
		collectorsApiMock.rotateCollectorToken.mockResolvedValue({ token: 'secret-second-token' })
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Rotate token')?.click()
		})
		await flush()
		vi.useFakeTimers()
		try {
			await act(async () => {
				Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Copy')?.click()
				await Promise.resolve()
			})
			expect(writeText).toHaveBeenLastCalledWith('secret-second-token')
			await act(async () => {
				vi.advanceTimersByTime(1550)
			})
			const doneAfterCopy = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Done')
			expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Copy')).toBeDefined()
			await act(async () => { doneAfterCopy?.click() })
			expect(container.querySelector('[role="dialog"]')).toBeNull()
		} finally {
			vi.useRealTimers()
		}
	})

	it('validates Register and Edit collector forms only after interaction/submit, focuses invalid field, and gives Edit MetricPackPicker full width', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({
			collectors: [collector({ id: 'c1', name: 'edge-eu', allowed_metric_packs: ['linux-hosts'] })],
			count: 1,
		})
		collectorsApiMock.createCollector.mockResolvedValue({ collector: collector({ id: 'c2', name: 'edge-us' }), token: 'new-tok' })
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<MonitoringCollectorsCard projectId="proj-a" canManage />
				</NavigationGuardProvider>,
			)
		})
		await flush()

		// Blurring autofocused untouched empty Name does not flash an error on Cancel
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Register Collector')?.click()
		})
		await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 0)) })
		const createNameInput = container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')!
		await act(async () => {
			createNameInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
		})
		expect(container.querySelector('#collector-create-name-error')).toBeNull()

		// Dirtying then clearing Name and blurring shows inline validation
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(createNameInput, 'x')
			createNameInput.dispatchEvent(new Event('input', { bubbles: true }))
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(createNameInput, '')
			createNameInput.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => {
			createNameInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
		})
		expect(container.querySelector('#collector-create-name-error')?.textContent).toBe('Collector name is required.')

		// Cancel -> Re-open -> Click Register empty focuses Name input and skips API
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')?.click()
		})
		await act(async () => {
			Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button')).find(b => b.textContent === 'Discard changes')?.click()
		})
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Register Collector')?.click()
		})
		const freshCreateInput = container.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')!
		const registerSubmitBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(b => b.textContent === 'Register')!
		expect(container.querySelector<HTMLFormElement>('[role="dialog"] form')?.noValidate).toBe(true)
		await act(async () => { registerSubmitBtn.click() })
		expect(container.querySelector('#collector-create-name-error')?.textContent).toBe('Collector name is required.')
		expect(freshCreateInput.getAttribute('aria-invalid')).toBe('true')
		expect(document.activeElement).toBe(freshCreateInput)
		expect(collectorsApiMock.createCollector).not.toHaveBeenCalled()

		// Entering valid name and submitting succeeds
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(freshCreateInput, 'edge-us')
			freshCreateInput.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => { registerSubmitBtn.click() })
		await flush()
		expect(collectorsApiMock.createCollector).toHaveBeenCalledTimes(1)
		// Dismiss newly opened one-time token modal
		const closeTokenFirst = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Done')
		await act(async () => { closeTokenFirst?.click() })
		const discardTok = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Close without copying')
		await act(async () => { discardTok?.click() })

		// Edit modal: MetricPackPicker sits outside .pp-field-row, clearing name + blur/Save shows validation
		await act(async () => {
			Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Edit')?.click()
		})
		const editDialog = container.querySelector<HTMLElement>('[role="dialog"]')!
		const packPicker = editDialog.querySelector('.monitor-pack-picker')
		expect(packPicker).not.toBeNull()
		expect(packPicker?.closest('.pp-field-row')).toBeNull()

		const editNameInput = editDialog.querySelector<HTMLInputElement>('.pp-modal-form input')!
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(editNameInput, '   ')
			editNameInput.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => {
			editNameInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
		})
		expect(container.querySelector('#collector-edit-name-error')?.textContent).toBe('Collector name is required.')
		expect(editNameInput.getAttribute('aria-invalid')).toBe('true')
		expect(collectorsApiMock.patchCollector).not.toHaveBeenCalled()

		// NavigationGuard "Save changes" with blank edited name blocks PATCH and preserves validation
		await act(async () => {
			Array.from(editDialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')?.click()
		})
		await act(async () => {
			Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button')).find(b => b.textContent === 'Save changes')?.click()
		})
		expect(collectorsApiMock.patchCollector).not.toHaveBeenCalled()
		expect(container.querySelector('#collector-edit-name-error')?.textContent).toBe('Collector name is required.')
	})

	it('disambiguates row action button aria-labels per collector across multiple rows', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({
			collectors: [collector({ id: 'c1', name: 'edge-eu' }), collector({ id: 'c2', name: 'edge-us' })],
			count: 2,
		})
		await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
		await flush()

		for (const name of ['edge-eu', 'edge-us']) {
			const metricsBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.getAttribute('aria-label') === `Metrics for collector ${name}`)
			const editBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.getAttribute('aria-label') === `Edit collector ${name}`)
			const rotateBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.getAttribute('aria-label') === `Rotate token for collector ${name}`)
			const deleteBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.getAttribute('aria-label') === `Delete collector ${name}`)
			expect(metricsBtn?.textContent).toBe('Metrics')
			expect(editBtn?.textContent).toBe('Edit')
			expect(rotateBtn?.textContent).toBe('Rotate token')
			expect(deleteBtn?.textContent).toBe('Delete')
		}
	})

	it('qualifies duplicate and blank collector names with collector ID in row action aria-labels', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({
			collectors: [
				collector({ id: 'c1', name: 'shared-edge' }),
				collector({ id: 'c2', name: 'shared-edge' }),
				collector({ id: 'c3', name: '   ' }),
				collector({ id: 'c4', name: 'constructor' }),
				collector({ id: 'c5', name: 'constructor' }),
			],
			count: 5,
		})
		await act(async () => { root.render(<MonitoringCollectorsCard projectId="proj-a" canManage />) })
		await flush()

		for (const label of ['shared-edge (c1)', 'shared-edge (c2)', 'c3', 'constructor (c4)', 'constructor (c5)']) {
			expect(container.querySelector(`button[aria-label="Metrics for collector ${label}"]`)).toBeTruthy()
			expect(container.querySelector(`button[aria-label="Edit collector ${label}"]`)).toBeTruthy()
			expect(container.querySelector(`button[aria-label="Rotate token for collector ${label}"]`)).toBeTruthy()
			expect(container.querySelector(`button[aria-label="Delete collector ${label}"]`)).toBeTruthy()
		}
		expect(container.querySelector('.pp-list[role="region"][tabindex="0"][aria-label="Registered monitoring collectors"]')).toBeTruthy()
	})

	it('renders without inline accordions, pre-selects requestedCreatePack, and includes env setup block in token reveal', async () => {
		collectorsApiMock.listCollectors.mockResolvedValue({ collectors: [], count: 0 })
		collectorsApiMock.createCollector.mockResolvedValue({
			collector: collector({ id: 'col-cw', name: 'cw-collector', allowed_metric_packs: ['cloudwatch'] }),
			token: 'secret-token-123',
		})

		await act(async () => {
			root.render(
				<MonitoringCollectorsCard
					projectId="proj-a"
					canManage
					requestedCreatePack={{ pack: 'cloudwatch', nonce: 1 }}
				/>,
			)
		})
		await flush()

		expect(container.querySelectorAll('details')).toHaveLength(0)
		const dialog = container.querySelector<HTMLElement>('[role="dialog"][aria-labelledby="collector-create-dialog-title"]')
		expect(dialog).not.toBeNull()
		expect(dialog?.querySelector<HTMLInputElement>('input[placeholder="linux-hosts"]')?.value).toBe('cloudwatch')

		const nameInput = dialog?.querySelector<HTMLInputElement>('input[placeholder="e.g. edge-eu-collector"]')
		await act(async () => {
			Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(nameInput, 'cw-collector')
			nameInput?.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => {
			dialog?.querySelector<HTMLButtonElement>('button[type="submit"]')?.click()
		})
		await flush()

		const tokenEnv = container.querySelector('.pp-token-env')?.textContent
		expect(tokenEnv).toContain('APEXLOAD_COLLECTOR_ID=col-cw')
		expect(tokenEnv).toContain('APEXLOAD_COLLECTOR_TOKEN=secret-token-123')
		expect(tokenEnv).toContain('APEXLOAD_COLLECTOR_PACKS=cloudwatch')
	})
})
