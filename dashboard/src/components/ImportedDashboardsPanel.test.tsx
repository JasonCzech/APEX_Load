// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ImportedDashboard, ImportedDashboardImportReview, Project } from '../types'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const listImportedDashboards = vi.fn()
const importGrafanaDashboard = vi.fn()
const importGrafanaDashboardByUID = vi.fn()
const commitGrafanaDashboardImport = vi.fn()
const previewGrafanaDashboardImport = vi.fn()
const resolveGrafanaImportLabelValues = vi.fn()
const getImportedDashboardPanels = vi.fn()
const deleteImportedDashboard = vi.fn()
const patchImportedDashboard = vi.fn()

const projectA: Project = { id: 'project-a', name: 'A', created_at: '', updated_at: '' }
const projectB: Project = { id: 'project-b', name: 'B', created_at: '', updated_at: '' }

function dashboard(id: string, projectId: string): ImportedDashboard {
  return { id, project_id: projectId, name: id, enabled: true, panels: [] }
}

vi.mock('../hooks/api/useSystemApi', () => ({
  useSystemApi: () => ({
    listImportedDashboards,
    importGrafanaDashboard,
    importGrafanaDashboardByUID,
    commitGrafanaDashboardImport,
    previewGrafanaDashboardImport,
    resolveGrafanaImportLabelValues,
    getImportedDashboardPanels,
    deleteImportedDashboard,
    patchImportedDashboard,
  }),
}))

vi.mock('./ImportDropzone', () => ({
  default: ({ onFile, workingLabel }: { onFile: (file: File) => void; workingLabel?: string }) => (
    <>
      <button type="button" onClick={() => onFile(new File(['{}'], 'infra.json', { type: 'application/json' }))}>Choose fixture</button>
      <span data-testid="dropzone-working">{workingLabel}</span>
    </>
  ),
}))

import ImportedDashboardsPanel from './ImportedDashboardsPanel'

function review(): ImportedDashboardImportReview {
  return {
    import_session_id: 'session-1',
    expires_at: new Date(Date.now() + 60_000).toISOString(),
    dashboard: { source_title: 'Infra', panels: [{ panel_id: 1, title: 'CPU', kind: 'line', targets: [{ ref_id: 'A', expr: 'cpu{project_id="$project_id"}' }] }] },
    stats: { panels_seen: 1, panels_converted: 1, line_charts: 1, single_value_tiles: 0, targets: 1, rows_expanded: 0, variables_resolved: 0, variables_requiring_binding: 0 },
    required_bindings: [],
    has_blockers: false,
  }
}

describe('ImportedDashboardsPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    listImportedDashboards.mockReset().mockResolvedValue({ dashboards: [], count: 0 })
    importGrafanaDashboard.mockReset()
    importGrafanaDashboardByUID.mockReset()
    commitGrafanaDashboardImport.mockReset()
    previewGrafanaDashboardImport.mockReset().mockResolvedValue({ enabled: true, configured: true, generated_at: new Date().toISOString(), dashboards: [] })
    resolveGrafanaImportLabelValues.mockReset().mockResolvedValue({ variable: 'env', options: [] })
    getImportedDashboardPanels.mockReset().mockResolvedValue({ enabled: true, configured: true, generated_at: new Date().toISOString(), dashboards: [] })
    deleteImportedDashboard.mockReset()
    patchImportedDashboard.mockReset()
		vi.stubGlobal('confirm', vi.fn(() => true))
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
		vi.unstubAllGlobals()
  })

  it('serializes upload and commit operations and locks project selection', async () => {
    let resolveImport!: (value: ImportedDashboardImportReview) => void
    importGrafanaDashboard.mockImplementation(() => new Promise(resolve => { resolveImport = resolve }))
    await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
      await Promise.resolve()
    })

    const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
    await act(async () => {
      choose.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      choose.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(importGrafanaDashboard).toHaveBeenCalledTimes(1)
    expect((container.querySelector('[aria-label="Dashboard import project"]') as HTMLSelectElement).disabled).toBe(true)

    await act(async () => { resolveImport(review()); await Promise.resolve() })
    let resolveCommit!: (value: unknown) => void
    commitGrafanaDashboardImport.mockImplementation(() => new Promise(resolve => { resolveCommit = resolve }))
    const commit = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Import dashboard')!
    await act(async () => {
      commit.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      commit.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(commitGrafanaDashboardImport).toHaveBeenCalledTimes(1)
    expect((container.querySelector('[aria-label="Dashboard import project"]') as HTMLSelectElement).disabled).toBe(true)
    await act(async () => { resolveCommit({}); await Promise.resolve() })
  })

  it('tells the dropzone which export is being parsed, and only while it is', async () => {
    let resolveImport!: (value: ImportedDashboardImportReview) => void
    importGrafanaDashboard.mockImplementation(() => new Promise(resolve => { resolveImport = resolve }))
    await act(async () => {
      root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
      await Promise.resolve()
    })
    const working = () => container.querySelector('[data-testid="dropzone-working"]')?.textContent
    expect(working()).toBe('')

    const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
    await act(async () => { choose.click(); await Promise.resolve() })
    // The dropzone never holds this file (the export is parsed at once), so the
    // panel names it; the extension is part of the name the operator dropped.
    expect(working()).toBe('Parsing infra.json…')

    await act(async () => { resolveImport(review()); await Promise.resolve() })
    // The review replaces the list, and with it the dropzone.
    expect(container.querySelector('[data-testid="dropzone-working"]')).toBeNull()

    // Back to the list, the dropzone must not come back still claiming to parse.
    const cancel = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Cancel')!
    await act(async () => { cancel.click(); await Promise.resolve() })
    expect(container.querySelector('[data-testid="dropzone-working"]')?.textContent).toBe('')
  })

  it('stops saying a file is being parsed when the parse fails', async () => {
    importGrafanaDashboard.mockRejectedValueOnce(new Error('not a Grafana export'))
    await act(async () => {
      root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
      await Promise.resolve()
    })
    const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
    await act(async () => { choose.click(); await Promise.resolve(); await Promise.resolve() })

    expect(container.textContent).toContain('not a Grafana export')
    expect(container.querySelector('[data-testid="dropzone-working"]')?.textContent).toBe('')
  })

  it('does not call a live Grafana UID import a file being parsed', async () => {
    let resolveByUID!: (value: ImportedDashboardImportReview) => void
    importGrafanaDashboardByUID.mockImplementation(() => new Promise(resolve => { resolveByUID = resolve }))
    await act(async () => {
      root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
      await Promise.resolve()
    })
    const uid = container.querySelector<HTMLInputElement>('[aria-label="Grafana dashboard UID"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(uid, 'abc123')
      uid.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const fetchByUID = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Fetch')!
    await act(async () => { fetchByUID.click(); await Promise.resolve() })

    expect(importGrafanaDashboardByUID).toHaveBeenCalledTimes(1)
    // The panel is busy, but no dropped file is being read.
    expect(container.querySelector('[data-testid="dropzone-working"]')?.textContent).toBe('')
    await act(async () => { resolveByUID(review()); await Promise.resolve() })
  })

	it('selects a project loaded after mount and ignores stale project-list responses', async () => {
		let resolveA!: (value: { dashboards: ImportedDashboard[]; count: number }) => void
		let resolveB!: (value: { dashboards: ImportedDashboard[]; count: number }) => void
		listImportedDashboards.mockImplementation(({ project_id }: { project_id: string }) => new Promise(resolve => {
			if (project_id === projectA.id) resolveA = resolve
			else resolveB = resolve
		}))

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[]} prometheusConfigured />)
			await Promise.resolve()
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId={projectA.id} prometheusConfigured />)
			await Promise.resolve()
		})
		const select = container.querySelector('[aria-label="Dashboard import project"]') as HTMLSelectElement
		expect(select.value).toBe(projectA.id)

		await act(async () => {
			select.value = projectB.id
			select.dispatchEvent(new Event('change', { bubbles: true }))
			await Promise.resolve()
			resolveB({ dashboards: [dashboard('dash-b', projectB.id)], count: 1 })
			await Promise.resolve()
		})
		expect(container.textContent).toContain('dash-b')

		await act(async () => {
			resolveA({ dashboards: [dashboard('dash-a', projectA.id)], count: 1 })
			await Promise.resolve()
		})
		expect(container.textContent).toContain('dash-b')
		expect(container.textContent).not.toContain('dash-a')
	})

  it('requires confirmation before deleting an imported dashboard', async () => {
		listImportedDashboards.mockResolvedValue({ dashboards: [dashboard('dash-a', projectA.id)], count: 1 })
		vi.mocked(window.confirm).mockReturnValue(false)
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
			await Promise.resolve()
		})
		const remove = container.querySelector('[aria-label="Delete dash-a"]') as HTMLButtonElement
		await act(async () => remove.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(deleteImportedDashboard).not.toHaveBeenCalled()
  })

	it('renders a blocked review defensively when a legacy API returns null panels', async () => {
		const blocked = review()
		blocked.has_blockers = true
		blocked.dashboard.panels = null as unknown as ImportedDashboardImportReview['dashboard']['panels']
		importGrafanaDashboard.mockResolvedValue(blocked)
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
			await Promise.resolve()
		})
		const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
		await act(async () => {
			choose.dispatchEvent(new MouseEvent('click', { bubbles: true }))
			await Promise.resolve()
		})
		expect(container.textContent).toContain('blocking issues')
	})

	it('requires and forwards a run ID for test-scoped live previews', async () => {
		const testScoped = review()
		testScoped.dashboard.panels[0].targets = [{ ref_id: 'A', expr: 'cpu{test_id="$test_id"}' }]
		importGrafanaDashboard.mockResolvedValue(testScoped)
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
			await Promise.resolve()
		})
		const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
		await act(async () => {
			choose.dispatchEvent(new MouseEvent('click', { bubbles: true }))
			await Promise.resolve()
		})
		expect(previewGrafanaDashboardImport).not.toHaveBeenCalled()
		const runID = container.querySelector('[aria-label="Preview run ID"]') as HTMLInputElement
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(runID, 'run-123')
			runID.dispatchEvent(new Event('input', { bubbles: true }))
		})
		await act(async () => { await new Promise(resolve => setTimeout(resolve, 550)) })
		expect(previewGrafanaDashboardImport).toHaveBeenCalledWith(expect.objectContaining({ test_id: 'run-123' }))
	})

	it('prompts inline for and forwards a run ID when testing a committed test-scoped dashboard', async () => {
		const saved = dashboard('dash-test-scoped', projectA.id)
		saved.panels = [{ panel_id: 1, title: 'CPU', kind: 'line', targets: [{ expr: 'cpu{test_id="$test_id"}' }] }]
		listImportedDashboards.mockResolvedValue({ dashboards: [saved], count: 1 })
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
			await Promise.resolve()
		})
		const testNow = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Test now')!
		await act(async () => {
			testNow.dispatchEvent(new MouseEvent('click', { bubbles: true }))
			await Promise.resolve()
		})
		const runIdInput = container.querySelector('input[aria-label="Test run ID"]') as HTMLInputElement
		expect(runIdInput).toBeTruthy()
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(runIdInput, 'run-456')
			runIdInput.dispatchEvent(new Event('input', { bubbles: true }))
		})
		const runTestBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Run test')!
		await act(async () => {
			runTestBtn.click()
			await Promise.resolve()
		})
		expect(getImportedDashboardPanels).toHaveBeenCalledWith('dash-test-scoped', expect.objectContaining({ test_id: 'run-456' }))
	})

	it('explains when runtime credentials make an import preview unavailable', async () => {
		importGrafanaDashboard.mockResolvedValue(review())
		previewGrafanaDashboardImport.mockResolvedValue({ enabled: true, configured: false, generated_at: new Date().toISOString(), dashboards: [] })
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />)
			await Promise.resolve()
		})
		const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
		await act(async () => {
			choose.dispatchEvent(new MouseEvent('click', { bubbles: true }))
			await Promise.resolve()
		})
		await act(async () => { await new Promise(resolve => setTimeout(resolve, 550)) })
		expect(container.textContent).toContain('credential environment variable is not set')
	})

	it('ignores an import review that resolves after the active project changes', async () => {
		let resolveImport!: (value: ImportedDashboardImportReview) => void
		importGrafanaDashboard.mockImplementation(() => new Promise(resolve => { resolveImport = resolve }))
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId={projectA.id} prometheusConfigured />)
			await Promise.resolve()
		})
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')?.click()
			await Promise.resolve()
		})

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId={projectB.id} prometheusConfigured />)
			await Promise.resolve()
			await Promise.resolve()
		})
		await act(async () => {
			resolveImport(review())
			await Promise.resolve()
		})

		expect((container.querySelector('[aria-label="Dashboard import project"]') as HTMLSelectElement).value).toBe(projectB.id)
		expect(container.textContent).not.toContain('Review import')
		expect(commitGrafanaDashboardImport).not.toHaveBeenCalled()
	})

	it('guards a parsed import review before switching its project scope', async () => {
		importGrafanaDashboard.mockResolvedValue(review())
		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId={projectA.id} prometheusConfigured />
				</NavigationGuardProvider>,
			)
			await Promise.resolve()
		})
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')?.click()
			await Promise.resolve()
		})
		expect(container.textContent).toContain('Review import: Infra')

		const select = container.querySelector('[aria-label="Dashboard import project"]') as HTMLSelectElement
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set?.call(select, projectB.id)
			select.dispatchEvent(new Event('change', { bubbles: true }))
		})
		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()
		expect(select.value).toBe(projectA.id)

		const discard = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')
		await act(async () => discard?.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeFalsy()
		expect(select.value).toBe(projectB.id)
		expect(container.textContent).not.toContain('Review import')
	})

	it('guards dirty inline binding edits and clears stale errors on discard', async () => {
		const saved = { ...dashboard('dash-bindings', projectA.id), bindings: { env: 'prod' } }
		listImportedDashboards.mockResolvedValue({ dashboards: [saved], count: 1 })
		patchImportedDashboard.mockRejectedValueOnce(new Error('save failed'))

		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />
				</NavigationGuardProvider>,
			)
			await Promise.resolve()
		})

		const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit bindings')!
		await act(async () => editBtn.click())

		const bindingInput = container.querySelector<HTMLInputElement>('input[aria-label="Binding env"]')!
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(bindingInput, 'staging')
			bindingInput.dispatchEvent(new Event('input', { bubbles: true }))
		})

		const saveBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save bindings')!
		await act(async () => {
			saveBtn.click()
			await Promise.resolve()
		})
		expect(container.querySelector('[role="alert"]')?.textContent).toContain('save failed')

		const cancelBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('form button')).find(button => button.textContent === 'Cancel')!
		await act(async () => cancelBtn.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()

		const discardBtn = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')!
		await act(async () => {
			discardBtn.click()
			await Promise.resolve()
		})
		expect(container.querySelector('input[aria-label="Binding env"]')).toBeNull()
		expect(container.querySelector('[role="alert"]')).toBeNull()
	})

	it('guards starting an import while inline bindings are dirty and avoids stale self-reopen', async () => {
		const dashA = { ...dashboard('dash-a', projectA.id), bindings: { env: 'prod' } }
		listImportedDashboards.mockResolvedValue({ dashboards: [dashA], count: 1 })
		patchImportedDashboard.mockResolvedValue({ ...dashA, bindings: { env: 'staging' } })
		importGrafanaDashboard.mockResolvedValue(review())

		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />
				</NavigationGuardProvider>,
			)
			await Promise.resolve()
		})

		const editBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit bindings')!
		await act(async () => editBtn.click())

		const bindingInput = container.querySelector<HTMLInputElement>('input[aria-label="Binding env"]')!
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(bindingInput, 'staging')
			bindingInput.dispatchEvent(new Event('input', { bubbles: true }))
		})

		// Clicking Edit bindings on the same open dashboard must not prompt or reset the active draft.
		await act(async () => editBtn.click())
		expect(document.querySelector('.unsaved-changes-modal')).toBeNull()
		expect(bindingInput.value).toBe('staging')

		// Starting an import while bindings are dirty must guard first, then save & enter review cleanly.
		const choose = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose fixture')!
		await act(async () => choose.click())
		expect(importGrafanaDashboard).not.toHaveBeenCalled()
		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()

		const saveBtn = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Save changes')!
		await act(async () => {
			saveBtn.click()
			await Promise.resolve()
			await Promise.resolve()
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(patchImportedDashboard).toHaveBeenCalledWith('dash-a', { bindings: { env: 'staging' } })
		expect(importGrafanaDashboard).toHaveBeenCalledTimes(1)
		expect(container.textContent).toContain('Review import: Infra')
	})

	it('hides import and edit controls for read-only viewers while keeping Test now interactive', async () => {
		listImportedDashboards.mockResolvedValue({
			dashboards: [{ ...dashboard('dash-a', 'project-a'), bindings: { env: 'prod' } }],
			count: 1,
		})

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} defaultProjectId="project-a" prometheusConfigured canEdit={false} />)
			await Promise.resolve()
			await Promise.resolve()
		})

		expect(container.textContent).toContain('Your role in this project can view and test imported dashboards, but cannot import or change them.')
		const buttonLabels = Array.from(container.querySelectorAll('button')).map(button => button.textContent?.trim())
		expect(buttonLabels).not.toContain('Choose fixture')
		expect(buttonLabels).not.toContain('Fetch')
		expect(buttonLabels).not.toContain('Edit bindings')
		expect(buttonLabels).not.toContain('Delete')
		expect(buttonLabels).not.toContain('Create Prometheus monitor source')
		expect(buttonLabels).toContain('Test now')

		const enabledCheckbox = container.querySelector<HTMLInputElement>('input[type="checkbox"]')!
		expect(enabledCheckbox.disabled).toBe(true)

		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Test now')?.click()
			await Promise.resolve()
		})
		expect(getImportedDashboardPanels).toHaveBeenCalledWith('dash-a', expect.objectContaining({ step_seconds: 15 }))
	})

	it('tracks testing busy state and drops stale Test now, toggle, and bindings completions after project switch', async () => {
		listImportedDashboards.mockImplementation(async (params: { project_id: string }) => ({
			dashboards: params.project_id === 'project-a'
				? [{ ...dashboard('dash-a', 'project-a'), bindings: { env: 'prod' } }]
				: [dashboard('dash-b', 'project-b')],
			count: 1,
		}))

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId="project-a" prometheusConfigured />)
			await Promise.resolve()
			await Promise.resolve()
		})

		// 1. Test now sets Testing… / controlsBusy and ignores resolution after switching to project-b.
		let resolveTest!: (value: unknown) => void
		getImportedDashboardPanels.mockImplementationOnce(() => new Promise(resolve => { resolveTest = resolve }))
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Test now')?.click()
			await Promise.resolve()
		})
		expect(container.textContent).toContain('Testing dashboard…')
		expect(container.textContent).toContain('Testing…')
		expect(container.querySelector<HTMLSelectElement>('select[aria-label="Dashboard import project"]')?.disabled).toBe(true)

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId="project-b" prometheusConfigured />)
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(container.querySelector<HTMLSelectElement>('select[aria-label="Dashboard import project"]')?.disabled).toBe(false)

		await act(async () => {
			resolveTest({ enabled: false, configured: false, generated_at: new Date().toISOString(), dashboards: [] })
			await Promise.resolve()
		})
		expect(container.textContent).not.toContain('The dashboard datasource is disabled')

		// 2. Toggle completion in project-b ignored after switching back to project-a (does not refresh project-b).
		listImportedDashboards.mockClear()
		let resolvePatch!: (value: ImportedDashboard) => void
		patchImportedDashboard.mockImplementationOnce(() => new Promise(resolve => { resolvePatch = resolve }))
		await act(async () => {
			container.querySelector<HTMLInputElement>('input[type="checkbox"]')?.click()
			await Promise.resolve()
		})
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId="project-a" prometheusConfigured />)
			await Promise.resolve()
			await Promise.resolve()
		})
		const listCallsBeforeResolve = listImportedDashboards.mock.calls.length
		await act(async () => {
			resolvePatch({ ...dashboard('dash-b', 'project-b'), enabled: false })
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(listImportedDashboards).toHaveBeenCalledTimes(listCallsBeforeResolve)
		expect(container.textContent).toContain('dash-a')
		expect(container.textContent).not.toContain('dash-b')

		// 3. submitBindings completion in project-a ignored after switching to project-b.
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit bindings')?.click()
		})
		let resolveBindings!: (value: ImportedDashboard) => void
		patchImportedDashboard.mockImplementationOnce(() => new Promise(resolve => { resolveBindings = resolve }))
		await act(async () => {
			container.querySelector('form[aria-label="Edit bindings for dash-a"]')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
			await Promise.resolve()
		})
		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA, projectB]} defaultProjectId="project-b" prometheusConfigured />)
			await Promise.resolve()
			await Promise.resolve()
		})
		const listCallsBeforeBindingsResolve = listImportedDashboards.mock.calls.length
		await act(async () => {
			resolveBindings({ ...dashboard('dash-a', 'project-a'), bindings: { env: 'staging' } })
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(listImportedDashboards).toHaveBeenCalledTimes(listCallsBeforeBindingsResolve)
		expect(container.textContent).not.toContain('Dashboard bindings updated.')
	})

	it('guards Delete while bindingsDraft is dirty and clears clean open bindings when deleted', async () => {
		listImportedDashboards.mockResolvedValue({
			dashboards: [{ ...dashboard('dash-a', 'project-a'), bindings: { env: 'prod' } }],
			count: 1,
		})
		deleteImportedDashboard.mockResolvedValue({})

		await act(async () => {
			root.render(
				<NavigationGuardProvider>
					<ImportedDashboardsPanel projects={[projectA]} prometheusConfigured />
				</NavigationGuardProvider>,
			)
			await Promise.resolve()
			await Promise.resolve()
		})

		// Dirty bindings draft: Delete opens UnsavedChangesModal before deleting.
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit bindings')?.click()
		})
		const bindingInput = container.querySelector<HTMLInputElement>('input[aria-label="Binding env"]')!
		await act(async () => {
			Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set?.call(bindingInput, 'staging')
			bindingInput.dispatchEvent(new Event('input', { bubbles: true }))
		})

		await act(async () => {
			container.querySelector<HTMLButtonElement>('button[aria-label="Delete dash-a"]')?.click()
		})
		expect(deleteImportedDashboard).not.toHaveBeenCalled()
		expect(document.querySelector('.unsaved-changes-modal')).toBeTruthy()

		const discardBtn = Array.from(document.querySelectorAll<HTMLButtonElement>('.unsaved-changes-modal button'))
			.find(button => button.textContent === 'Discard changes')!
		await act(async () => {
			discardBtn.click()
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(deleteImportedDashboard).toHaveBeenCalledWith('dash-a')

		// Clean open bindings form closes cleanly if its dashboard is deleted.
		deleteImportedDashboard.mockClear()
		await act(async () => {
			Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit bindings')?.click()
		})
		expect(container.querySelector('form[aria-label="Edit bindings for dash-a"]')).toBeTruthy()
		await act(async () => {
			container.querySelector<HTMLButtonElement>('button[aria-label="Delete dash-a"]')?.click()
			await Promise.resolve()
			await Promise.resolve()
		})
		expect(deleteImportedDashboard).toHaveBeenCalledWith('dash-a')
		expect(container.querySelector('form[aria-label="Edit bindings for dash-a"]')).toBeNull()
	})

	it('allows dashboard management while hiding monitor-source adoption when canAdoptMonitorSource is false', async () => {
		listImportedDashboards.mockResolvedValue({
			dashboards: [{ ...dashboard('dash-a', 'project-a'), bindings: { env: 'prod' } }],
			count: 1,
		})

		await act(async () => {
			root.render(<ImportedDashboardsPanel projects={[projectA]} defaultProjectId="project-a" prometheusConfigured canEdit canAdoptMonitorSource={false} />)
			await Promise.resolve()
			await Promise.resolve()
		})

		const buttonLabels = Array.from(container.querySelectorAll('button')).map(button => button.textContent?.trim())
		expect(buttonLabels).toContain('Choose fixture')
		expect(buttonLabels).toContain('Fetch')
		expect(buttonLabels).toContain('Edit bindings')
		expect(buttonLabels).toContain('Delete')
		expect(buttonLabels).toContain('Test now')
		expect(buttonLabels).not.toContain('Create Prometheus monitor source')
		expect(container.querySelector<HTMLInputElement>('input[type="checkbox"]')?.disabled).toBe(false)
	})
})
