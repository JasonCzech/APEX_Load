// @vitest-environment jsdom

import { act, useState, type ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ImportRightRail from './ImportRightRail'
import { ImportCoverageContext, type ImportCoverageData } from './importRightRailState'
import JMeterImport from './JMeterImport'
import { ApiError } from '../hooks/apiClient'

function JMeterCoverageHarness({ children }: { children: ReactNode }) {
  const [coverage, setCoverage] = useState<ImportCoverageData | null>(null)
  const [activeTab, setActiveTab] = useState<'review' | 'help' | 'coverage'>('help')
  return (
    <ImportCoverageContext.Provider value={setCoverage}>
      <div className="scripts-import-layout">
        <div className="scripts-import-main">{children}</div>
        <ImportRightRail
          sourceKey="jmeter"
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          activeTab={activeTab}
          onSelectTab={setActiveTab}
          coverage={coverage}
        />
      </div>
    </ImportCoverageContext.Provider>
  )
}

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  getJMeterSupportMatrix: vi.fn(),
  validateJMeterImport: vi.fn(),
  importJMeter: vi.fn(),
  saveJMeterImport: vi.fn(),
  applySecretBindings: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  createProjectSecrets: vi.fn(),
  migrateImportSecrets: vi.fn(),
  discardImportSecretSession: vi.fn(),
  applyImportParameterization: vi.fn(),
  uploadImportAsset: vi.fn(),
  createScenarioDraft: vi.fn(),
  repairJMeterBatch: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

const clientMocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => {
  const original = await importOriginal<typeof import('../hooks/apiClient')>()
  clientMocks.request.mockImplementation(original.request)
  return { ...original, request: clientMocks.request }
})

vi.mock('./LinkedCodePane', () => ({
  default: ({ value, ariaLabel }: { value: string; ariaLabel?: string }) => (
    <pre aria-label={ariaLabel}>{value}</pre>
  ),
}))

describe('JMeterImport', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    apiMock.getJMeterSupportMatrix.mockResolvedValue({
      support_matrix: {
        supported: ['Thread Group', 'Regex Extractor', 'JSON Extractor'],
        partial: ['Variable substitution across URLs, headers, and bodies'],
        unsupported: ['JSR223 / BeanShell / Groovy scripting'],
        notes: ['Phase 1 targets HTTP-oriented JMX plans.'],
      },
    })
    apiMock.validateJMeterImport.mockResolvedValue({
      scripts: [
        {
          name: 'Auth_Users',
          actions: [
            {
              name: 'Create_Session',
              extractors: [
                { name: 'session_token', type: 'regex', expression: 'token=([^&]+)' },
                { name: 'access_token', type: 'jsonpath', expression: '$.access_token' },
              ],
            },
          ],
          data_sources: [],
        },
      ],
      warnings: [],
      unsupported_elements: [],
      assumptions: ['Flattened safely'],
      review_sections: [],
      repair_suggestions: [],
      source_review: {
        source_files: [{ path: 'extractors.jmx', language: 'xml', content: '<HTTPSamplerProxy testname="Create Session" />' }],
        mappings: [{ id: 'sampler', source_file: 'extractors.jmx', start_line: 1, function: 'HTTPSamplerProxy', target_path: 'actions[0]', target_name: 'Create_Session', target_kind: 'action', status: 'converted' }],
      },
      stats: {
        thread_groups: 1,
        samplers: 1,
        total_samplers: 2,
        skipped_samplers: 1,
        converted_actions: 1,
        headers: 0,
        variables: 0,
        csv_sources: 0,
        assertions: 0,
        timers: 0,
        unsupported: 0,
      },
      summary: { file_name: 'extractors.jmx' },
    })
    apiMock.importJMeter.mockReset()
    apiMock.saveJMeterImport.mockReset()
    apiMock.getProjectSecretStatuses.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
      secrets: [],
    })
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.migrateImportSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.discardImportSecretSession.mockResolvedValue(undefined)
    apiMock.uploadImportAsset.mockResolvedValue({
      import_id: 'jmeter-import',
      name: 'upload_doc',
      file_name: 'payload.bin',
      content_type: 'application/octet-stream',
      size_bytes: 3,
      sha256: 'abc123',
      storage_ref: 'file:///tmp/payload.bin',
      data_source: {
        name: 'upload_doc',
        type: 'file',
        file_name: 'payload.bin',
        content_type: 'application/octet-stream',
        storage_ref: 'file:///tmp/payload.bin',
        strategy: 'sequential',
      },
      uploaded_at: '2026-06-22T00:00:00Z',
    })
    apiMock.applyImportParameterization.mockImplementation(async ({ script }: { script: { actions?: Array<{ target?: string }> } }) => ({
      script: { ...script, actions: (script.actions || []).map(action => ({ ...action, target: `${action.target}?parameterized=true` })) },
      diffs: [],
      applied_count: 1,
    }))
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('retains the source and prevents upload when no project is selected', async () => {
    await act(async () => root.render(<JMeterImport initialFile={new File(['<jmeterTestPlan/>'], 'retained.jmx')} />))
    const inspect = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Inspect & review')!
    await act(async () => inspect.click())
    expect(apiMock.importJMeter).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Select a project in the workspace selector')
    expect(container.textContent).toContain('retained.jmx')
  })

  it('ignores a conversion response after an import option changes', async () => {
    let resolveImport: ((value: unknown) => void) | undefined
    apiMock.importJMeter.mockImplementationOnce(() => new Promise(resolve => { resolveImport = resolve }))
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'race.jmx')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const convert = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Inspect & review'))
    await act(async () => {
      convert?.click()
      await Promise.resolve()
    })
    const includeAssertions = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))[0]
    await act(async () => includeAssertions?.click())
    await act(async () => {
      resolveImport?.({
        scripts: [{ name: 'Stale JMeter result', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [], data_sources: [] }],
        source_secret_session_id: 'stale-jmeter-session',
        warnings: [],
        unsupported_elements: [],
        assumptions: [],
        review_sections: [],
        repair_suggestions: [],
        stats: { thread_groups: 1, samplers: 0, total_samplers: 0, skipped_samplers: 0, converted_actions: 0, headers: 0, variables: 0, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 },
        summary: { file_name: 'race.jmx' },
      })
      await Promise.resolve()
    })

    expect(container.textContent).not.toContain('Stale JMeter result')
    expect(container.textContent).not.toContain('Review Converted Scripts')
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'stale-jmeter-session',
    })
  })

  it('locks source options until a deferred JMeter batch save settles', async () => {
    const onImported = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.saveJMeterImport.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onImported={onImported} />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'save-race.jmx')],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Validate Only'))?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => /^Save \d+ drafts?/.test(button.textContent || ''))?.click()
    })
    const includeAssertions = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))[0]
    expect(includeAssertions.disabled).toBe(true)
    const reviewedOption = includeAssertions.checked
    await act(async () => {
      includeAssertions?.click()
    })
    expect(includeAssertions.checked).toBe(reviewedOption)
    await act(async () => {
      resolveSave({
        count: 1,
        scripts: [{
          id: 'jmeter-saved-after-change',
          name: 'Auth_Users',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        }],
      })
      await Promise.resolve()
    })

    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'jmeter-saved-after-change' })],
    }))
    expect(onImported.mock.calls[0]?.[0]).toHaveProperty('stayInImportReview', true)
  })

  it('leads a save to one scenario of the saved scripts, or to the scenario the save made', async () => {
    const saveAndConfirm = async (response: unknown) => {
      apiMock.saveJMeterImport.mockResolvedValueOnce(response)
      await act(async () => {
        root.render(<JMeterImport projectId="project-1" onImported={vi.fn()} />)
      })
      await flushPromises()
      const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
      await act(async () => {
        Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'checkout.jmx')] })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate Only'))?.click()
      })
      await flushPromises()
      await act(async () => {
        Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))?.click()
      })
      await flushPromises()
    }
    const saved = { id: 'jmeter-saved', name: 'Auth_Users', protocol: 'http', version: '1.0.0', created_at: '2026-05-17T00:00:00Z' }
    apiMock.createScenarioDraft.mockResolvedValueOnce({ id: 'draft-9' })
    window.location.hash = '#/scripts'
    await saveAndConfirm({ count: 1, scripts: [saved] })
    const create = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Create a scenario from this script')
    expect(create).toBeDefined()
    await act(async () => { create!.click() })
    await flushPromises()
    expect(apiMock.createScenarioDraft).toHaveBeenCalledWith('project-1', expect.objectContaining({ name: 'checkout' }))
    expect(window.location.hash).toContain('draftId=draft-9')

    await act(async () => { root.unmount() })
    root = createRoot(container)
    // A save that also made a scenario from the thread groups opens that one.
    await saveAndConfirm({ count: 1, scripts: [saved], scenario: { id: 'scenario-3', name: 'Checkout load', project_id: 'project-1' } })
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Create a scenario from this script')).toBe(false)
    expect(Array.from(container.querySelectorAll('a')).some(link => link.textContent === 'Open scenario Checkout load' && link.getAttribute('href')?.includes('scenarioId=scenario-3'))).toBe(true)
  })

  it('reports a deferred batch save as busy until its persistence response settles', async () => {
    const onOperationBusyChange = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.saveJMeterImport.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onOperationBusyChange={onOperationBusyChange} />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'deferred-save.jmx')],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Validate Only'))?.click()
    })
    await flushPromises()
    onOperationBusyChange.mockClear()

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => /^Save \d+ drafts?/.test(button.textContent || ''))?.click()
      await Promise.resolve()
    })
    expect(onOperationBusyChange).toHaveBeenLastCalledWith(true)

    await act(async () => {
      resolveSave({
        count: 1,
        scripts: [{
          id: 'jmeter-deferred-save',
          name: 'Auth_Users',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        }],
      })
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(onOperationBusyChange).toHaveBeenLastCalledWith(false)
  })

  it('publishes a batch save completed after Back without navigating away from the next review', async () => {
    const onClose = vi.fn()
    const onImported = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.saveJMeterImport.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onClose={onClose} onImported={onImported} />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'save-back-race.jmx')],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Validate Only'))?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => /^Save \d+ drafts?/.test(button.textContent || ''))?.click()
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.trim() === 'Back')?.click()
    })
    await act(async () => {
      resolveSave({
        count: 1,
        scripts: [{
          id: 'jmeter-saved-after-back',
          name: 'Auth_Users',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        }],
      })
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'jmeter-saved-after-back' })],
      stayInImportReview: true,
    }))
  })

  it('renders the import close action as a Back button', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onClose={onClose} />)
    })

    const closeButtons = Array.from(container.querySelectorAll('button'))
      .filter(button => button.textContent?.trim() === 'Back')
    expect(closeButtons).toHaveLength(1)

    await act(async () => {
      closeButtons[0]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('opens the file picker from the button inside the dropzone without nested interactive controls', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })

    const dropzone = container.querySelector<HTMLElement>('.lr-dropzone')
    const trigger = container.querySelector<HTMLButtonElement>('.lr-dropzone-empty-trigger')
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')
    expect(dropzone?.getAttribute('role')).toBeNull()
    expect(trigger?.getAttribute('aria-label')).toBeNull()
    expect(trigger?.textContent).toContain('Drop a JMeter')
    const clickSpy = fileInput ? vi.spyOn(fileInput, 'click') : null

    await act(async () => {
      trigger?.click()
    })

    expect(clickSpy).toHaveBeenCalledTimes(1)
  })

  it('renders right-rail coverage details and captured variables after validation', async () => {
    await act(async () => {
      root.render(
        <JMeterCoverageHarness>
          <JMeterImport projectId="project-1" />
        </JMeterCoverageHarness>,
      )
    })

    await flushPromises()

    expect(container.textContent).toContain('HTTP plans convert most completely')
    expect(container.textContent).toContain('native database/network scripts')
    expect(container.textContent).toContain('JMS')

    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Import Coverage')).toBe(false)
    const coverageTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-coverage')!
    expect(coverageTab).toBeTruthy()
    await act(async () => {
      coverageTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const coveragePanel = container.querySelector<HTMLElement>('#import-right-rail-panel-coverage')!
    expect(coveragePanel.hidden).toBe(false)
    expect(coveragePanel.textContent).toContain('Coverage details')

    const coverageDetails = coveragePanel.querySelector('details') as HTMLDetailsElement | null
    expect(coverageDetails).toBeTruthy()
    if (!coverageDetails) {
      return
    }

    coverageDetails.open = true
    coverageDetails.dispatchEvent(new Event('toggle'))

    expect(coveragePanel.textContent).toContain('Regex Extractor')
    expect(coveragePanel.textContent).toContain('JSON Extractor')

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.validateJMeterImport).toHaveBeenCalledTimes(1)
    expect(apiMock.validateJMeterImport).toHaveBeenCalledWith(file, expect.objectContaining({ project_id: 'project-1' }))
    expect(container.textContent).toContain('Captured Variables (2)')
    expect(container.textContent).toContain('session_token')
    expect(container.textContent).toContain('access_token')
    expect(container.textContent).toContain('1 actions / 0 data sources / 2 extractors')
    expect(container.textContent).toContain('Validation Review')
    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="Source Mapping"]')?.click() })
    expect(container.textContent).toContain('Source Comparison')
    expect(container.textContent).toContain('HTTPSamplerProxy')
    expect(container.textContent).toContain('actions[0]')
    expect(container.textContent).toContain('Save 1 draft')
    const stats = Array.from(container.querySelectorAll('.import-evidence-facts > div')).map(item => item.textContent)
    expect(stats).toContain('Converted Samplers1')
    expect(stats).toContain('Total Samplers2')
    expect(stats).toContain('Skipped Samplers1')
  })

  it('renders structured coverage categories including adapter_required', async () => {
    apiMock.getJMeterSupportMatrix.mockResolvedValueOnce({
      support_matrix: {
        supported: ['HTTP Request samplers'],
        partial: [],
        unsupported: ['JMS Publisher / Subscriber / point-to-point samplers'],
      },
      support_matrix_entries: [
        { id: 'jmeter-http-sampler', area: 'Samplers', construct: 'HTTP Request samplers', status: 'supported', execution_status: 'executable' },
        { id: 'jmeter-jsr223', area: 'Scripting', construct: 'JSR223 / BeanShell / Groovy scripting', status: 'partial', execution_status: 'review_required', review_required: true },
        { id: 'jmeter-jdbc', area: 'Samplers', construct: 'JDBC Request samplers', status: 'supported', execution_status: 'executable' },
        { id: 'jmeter-jms', area: 'Samplers', construct: 'JMS Publisher / Subscriber / point-to-point samplers', status: 'review_only', execution_status: 'adapter_required', review_required: true, notes: 'Requires selecting a JMS provider before running.' },
      ],
      notes: ['adapter_required marks constructs that need an operator-supplied adapter or provider.'],
    })

    await act(async () => {
      root.render(
        <JMeterCoverageHarness>
          <JMeterImport projectId="project-1" />
        </JMeterCoverageHarness>,
      )
    })

    await flushPromises()

    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Import Coverage')).toBe(false)
    const coverageTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-coverage')!
    expect(coverageTab).toBeTruthy()
    await act(async () => {
      coverageTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const coveragePanel = container.querySelector<HTMLElement>('#import-right-rail-panel-coverage')!
    expect(coveragePanel.textContent).toContain('Mapped')
    expect(coveragePanel.textContent).toContain('Review required')
    expect(coveragePanel.textContent).toContain('Adapter required')

    const adapterDetails = coveragePanel.querySelector('details[data-coverage="adapter_required"]') as HTMLDetailsElement | null
    expect(adapterDetails).not.toBeNull()
    expect(adapterDetails?.textContent).toContain('JMS Publisher / Subscriber / point-to-point samplers')
    expect(adapterDetails?.textContent).toContain('Requires selecting a JMS provider before running')
    // adapter_required must be a distinct category from generic review.
    expect(coveragePanel.querySelector('details[data-coverage="mapped"]')).not.toBeNull()
    expect(coveragePanel.querySelector('[data-coverage-summary="adapter_required"]')).not.toBeNull()
  })

  it('routes the reviewed script through the shared edit handoff', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open draft in Visual Editor'))
    expect(editButton).toBeTruthy()
    if (!editButton) {
      return
    }

    await act(async () => {
      editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Auth_Users',
      actions: expect.any(Array),
    }))
  })

  it('saves credential-preserving JMeter scripts before opening the persisted editor', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const importedScript = {
      name: 'Credentialed JMeter Login',
      version: '1.0.0',
      protocol: 'http',
      metadata: {
        import: {
          source: 'jmeter',
          preserved: {
            server_import_attestation_v1: 'protected:jmeter-login',
          },
        },
      },
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=imported-runtime-password',
      }],
      data_sources: [],
    }
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [importedScript],
      script: importedScript,
      import_draft_expires_at: '2099-07-26T12:30:00Z',
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: {
        thread_groups: 1,
        samplers: 1,
        total_samplers: 1,
        skipped_samplers: 0,
        converted_actions: 1,
        headers: 0,
        variables: 0,
        csv_sources: 0,
        assertions: 0,
        timers: 0,
        unsupported: 0,
      },
      summary: { file_name: 'credentialed.jmx' },
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        script_index: 0,
        script_name: importedScript.name,
        destination_value_preserved: true,
      }],
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 1,
      scripts: [{
        id: 'jmeter-credentialed',
        name: importedScript.name,
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-17T00:00:00Z',
      }],
    })

    await act(async () => root.render(
      <JMeterImport projectId="project-1" onImported={onImported} onEdit={onEdit} />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'credentialed.jmx', { type: 'application/xml' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validateButton.click())
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Save and open in Visual Editor')
    expect(editButton).toBeDefined()
    await act(async () => editButton?.click())
    await flushPromises()

    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        actions: [expect.objectContaining({ body: 'password=imported-runtime-password' })],
      })],
    }))
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'jmeter-credentialed' })],
    }))
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('renders ImportFileAssets for single-script JMeter imports with missing file sources and hides it for batch drafts', async () => {
    const fileScript = {
      name: 'JMeter_Upload',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Upload',
        type: 'request',
        method: 'POST',
        target: '/upload',
        body: '{{file.upload_doc}}',
      }],
      data_sources: [{
        name: 'upload_doc',
        type: 'file',
        file_name: 'payload.bin',
        content_type: 'application/octet-stream',
        inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]',
        encoding: 'text',
        strategy: 'sequential',
      }],
    }
    const baseStats = {
      thread_groups: 1,
      samplers: 1,
      total_samplers: 1,
      skipped_samplers: 0,
      converted_actions: 1,
      headers: 0,
      variables: 0,
      csv_sources: 0,
      assertions: 0,
      timers: 0,
      unsupported: 0,
    }

    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [fileScript],
      script: fileScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: baseStats,
      summary: { file_name: 'upload.jmx' },
      secret_binding_requirements: [],
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 1,
      scripts: [{
        id: 'jmeter-upload-saved',
        name: fileScript.name,
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-17T00:00:00Z',
      }],
    })

    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    await flushPromises()
    const jmxInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(jmxInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'upload.jmx', { type: 'application/xml' })],
      })
      jmxInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validateButton.click())
    await flushPromises()

    const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Data'))
    if (dataTab) {
      await act(async () => dataTab.click())
    }
    const assetInput = container.querySelector<HTMLInputElement>('input[aria-label="Upload asset for upload_doc"]')
    expect(assetInput).toBeTruthy()
    const payloadFile = new File(['abc'], 'payload.bin', { type: 'application/octet-stream' })
    Object.defineProperty(assetInput!, 'files', { configurable: true, value: [payloadFile] })
    await act(async () => {
      assetInput!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.uploadImportAsset).toHaveBeenCalledWith(expect.any(String), payloadFile, expect.objectContaining({
      project_id: 'project-1',
      name: 'upload_doc',
      content_type: 'application/octet-stream',
    }))
    expect(container.textContent).toContain('1/1 ready')
    expect(container.textContent).toContain('file:///tmp/payload.bin')

    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save 1 draft'))!
    await act(async () => saveButton.click())
    await flushPromises()

    expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        data_sources: [expect.objectContaining({
          name: 'upload_doc',
          storage_ref: 'file:///tmp/payload.bin',
        })],
      })],
    }))
    expect(container.querySelector('.sample-import-assets')).toBeNull()

    // Batch JMeter drafts omit client-side ImportFileAssets uploads.
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      batch: { id: 'batch-1', revision: 'rev-1' },
      scripts: [fileScript],
      script: fileScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: baseStats,
      summary: { file_name: 'batch-upload.jmx' },
      secret_binding_requirements: [],
    })
    await act(async () => root.unmount())
    root = createRoot(container)
    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    await flushPromises()
    const batchJmxInput = container.querySelector<HTMLInputElement>('input[type="file"]')
    expect(batchJmxInput).not.toBeNull()
    await act(async () => {
      Object.defineProperty(batchJmxInput!, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'batch-upload.jmx', { type: 'application/xml' })],
      })
      batchJmxInput!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const reValidateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => reValidateButton.click())
    await flushPromises()
    expect(container.querySelector('input[aria-label="Upload asset for upload_doc"]')).toBeNull()
  })

  it('resolves a redacted credential on the correct script before saving a multi-script import', async () => {
    const firstScript = {
      name: 'Orders HTTP',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'List Orders', type: 'request', method: 'GET', target: '/orders' }],
    }
    const redactedSecondScript = {
      name: 'Orders Database',
      version: '1.0.0',
      protocol: 'database',
      config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Select Orders', type: 'db_query', target: 'SELECT * FROM orders' }],
    }
    const resolvedSecondScript = {
      ...redactedSecondScript,
      config: { base_url: '', database: { dsn: '{{secret.ORDERS_DSN}}' } },
    }
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [firstScript, redactedSecondScript],
      script: firstScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: {
        thread_groups: 2,
        samplers: 2,
        total_samplers: 2,
        skipped_samplers: 0,
        converted_actions: 2,
        headers: 0,
        variables: 0,
        csv_sources: 0,
        assertions: 0,
        timers: 0,
        unsupported: 0,
      },
      summary: { file_name: 'orders.jmx' },
      secret_binding_requirements: [{
        id: 'database-dsn',
        path: '/config/database/dsn',
        label: 'Orders Database — DSN',
        context: 'Database connection credential',
        suggested_name: 'ORDERS_DSN',
        script_index: 1,
        script_name: 'Orders Database',
      }],
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedSecondScript,
      secret_binding_requirements: [],
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 2,
      scripts: [
        { id: 'saved-http', name: 'Orders HTTP', protocol: 'http', version: '1.0.0', created_at: '2026-01-01T00:00:00Z' },
        { id: 'saved-db', name: 'Orders Database', protocol: 'database', version: '1.0.0', created_at: '2026-01-01T00:00:00Z' },
      ],
    })

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')
    expect(fileInput).not.toBeNull()
    const file = new File(['<jmeterTestPlan />'], 'orders.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput!, 'files', { configurable: true, value: [file] })
      fileInput!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate Only'))
    await act(async () => validateButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))
    expect(saveButton?.disabled).toBe(false)
    await act(async () => saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: redactedSecondScript,
      script_index: 1,
      bindings: [{ requirement_id: 'database-dsn', secret_name: 'ORDERS_DSN' }],
    })
    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="DSL Preview"]')?.click() })
    expect(container.textContent).toContain('{{secret.ORDERS_DSN}}')
    expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [
        expect.objectContaining({ name: 'Orders HTTP' }),
        expect.objectContaining({
          name: 'Orders Database',
          config: expect.objectContaining({ database: { dsn: '{{secret.ORDERS_DSN}}' } }),
        }),
      ],
    }))
  })

  it('preserves second script secret_binding_requirements script_index when uploading a file asset on script 0', async () => {
    const firstScript = {
      name: 'Upload HTTP',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Upload',
        type: 'request',
        method: 'POST',
        target: '/upload',
        body: '{{file.upload_doc}}',
      }],
      data_sources: [{
        name: 'upload_doc',
        type: 'file',
        file_name: 'payload.bin',
        content_type: 'application/octet-stream',
        inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]',
        encoding: 'text',
        strategy: 'sequential',
      }],
    }
    const redactedSecondScript = {
      name: 'Orders Database',
      version: '1.0.0',
      protocol: 'database',
      config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Select Orders', type: 'db_query', target: 'SELECT * FROM orders' }],
    }
    const resolvedSecondScript = {
      ...redactedSecondScript,
      config: { base_url: '', database: { dsn: '{{secret.ORDERS_DSN}}' } },
    }
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [firstScript, redactedSecondScript],
      script: firstScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: {
        thread_groups: 2,
        samplers: 2,
        total_samplers: 2,
        skipped_samplers: 0,
        converted_actions: 2,
        headers: 0,
        variables: 0,
        csv_sources: 0,
        assertions: 0,
        timers: 0,
        unsupported: 0,
      },
      summary: { file_name: 'upload-and-db.jmx' },
      secret_binding_requirements: [{
        id: 'database-dsn',
        path: '/config/database/dsn',
        label: 'Orders Database — DSN',
        context: 'Database connection credential',
        suggested_name: 'ORDERS_DSN',
        script_index: 1,
        script_name: 'Orders Database',
      }],
    })
    apiMock.uploadImportAsset.mockResolvedValueOnce({
      asset_id: 'asset-2',
      name: 'upload_doc',
      file_name: 'payload.bin',
      content_type: 'application/octet-stream',
      size_bytes: 3,
      sha256: 'deadbeef',
      storage_ref: 'file:///tmp/payload.bin',
      data_source: {
        name: 'upload_doc',
        type: 'file',
        file_name: 'payload.bin',
        content_type: 'application/octet-stream',
        storage_ref: 'file:///tmp/payload.bin',
        strategy: 'sequential',
      },
      uploaded_at: '2026-06-22T00:00:00Z',
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedSecondScript,
      secret_binding_requirements: [],
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 2,
      scripts: [
        { id: 'saved-upload', name: 'Upload HTTP', protocol: 'http', version: '1.0.0', created_at: '2026-01-01T00:00:00Z' },
        { id: 'saved-db', name: 'Orders Database', protocol: 'database', version: '1.0.0', created_at: '2026-01-01T00:00:00Z' },
      ],
    })

    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const file = new File(['<jmeterTestPlan />'], 'upload-and-db.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validateButton.click())
    await flushPromises()

    const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Data'))
    if (dataTab) {
      await act(async () => dataTab.click())
    }
    const assetInput = container.querySelector<HTMLInputElement>('input[aria-label="Upload asset for upload_doc"]')!
    const payloadFile = new File(['abc'], 'payload.bin', { type: 'application/octet-stream' })
    Object.defineProperty(assetInput, 'files', { configurable: true, value: [payloadFile] })
    await act(async () => {
      assetInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))!
    await act(async () => saveButton.click())
    await flushPromises()
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: redactedSecondScript,
      script_index: 1,
      bindings: [{ requirement_id: 'database-dsn', secret_name: 'ORDERS_DSN' }],
    })
  })

  it('reuses a configured project secret when an atomic JMeter script save is retried', async () => {
    const redactedScript = {
      name: 'JMeter Credential Retry',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'List Orders',
        type: 'request',
        method: 'GET',
        target: '/orders',
        headers: { Authorization: '[REDACTED]' },
      }],
    }
    const resolvedScript = {
      ...redactedScript,
      actions: [{
        ...redactedScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.JMETER_API_TOKEN}}' },
      }],
    }
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [redactedScript],
      script: redactedScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      stats: {
        thread_groups: 1,
        samplers: 1,
        total_samplers: 1,
        skipped_samplers: 0,
        converted_actions: 1,
        headers: 1,
        variables: 0,
        csv_sources: 0,
        assertions: 0,
        timers: 0,
        unsupported: 0,
      },
      summary: { file_name: 'credential-retry.jmx' },
      secret_binding_requirements: [{
        id: 'jmeter-api-token',
        path: '/actions/0/headers/Authorization',
        label: 'List Orders — Authorization header',
        context: 'Bearer credential used by the imported JMeter request.',
        suggested_name: 'JMETER_API_TOKEN',
        script_index: 0,
        script_name: redactedScript.name,
      }],
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedScript,
      secret_binding_requirements: [],
    })
    apiMock.saveJMeterImport
      .mockRejectedValueOnce(new Error('atomic JMeter script save unavailable'))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{
          id: 'saved-jmeter-retry',
          name: resolvedScript.name,
          protocol: resolvedScript.protocol,
          version: resolvedScript.version,
          created_at: '2026-01-01T00:00:00Z',
          script: resolvedScript,
        }],
      })

    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['<jmeterTestPlan />'], 'credential-retry.jmx', { type: 'application/xml' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validate = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validate.click())
    await flushPromises()

    const valueInput = container.querySelector<HTMLInputElement>('input[aria-label="Secret value for JMETER_API_TOKEN"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(valueInput, 'write-only-jmeter-token')
      valueInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const save = container.querySelector<HTMLButtonElement>('.script-import-review-actions .btn-primary')!
    await act(async () => save.click())
    await flushPromises()
    await flushPromises()

    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
    expect(apiMock.saveJMeterImport).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('atomic JMeter script save unavailable')
    expect(container.textContent).toContain('remain in Project Secrets independently of script saving')
    expect(container.textContent).toContain('retrying this save reuses those configured values')
    expect(container.textContent).not.toContain('write-only-jmeter-token')

    const retry = container.querySelector<HTMLButtonElement>('.script-import-review-actions .btn-primary')!
    await act(async () => retry.click())
    await flushPromises()

    expect(apiMock.saveJMeterImport).toHaveBeenCalledTimes(2)
    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
  })

  it('uses script indexes for duplicate legacy names when parameterizing a multi-script review', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const first = { name: 'Shared Override', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'First', type: 'request', method: 'GET', target: '/first' }] }
    const second = { name: 'Shared Override', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Second', type: 'request', method: 'GET', target: '/second' }] }
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      stats: { thread_groups: 2, samplers: 2, total_samplers: 2, skipped_samplers: 0, converted_actions: 2, headers: 0, variables: 0, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 },
      summary: { file_name: 'duplicates.jmx' },
      parameterization: { suggestions: [{
        id: 'shared-param', kind: 'data_param', confidence: 0.9, reason: 'Repeated value',
        script_name: 'Shared Override', variable_name: 'customer', literal_value: '42', sample_value: '42',
        replacement: '{{var.customer}}', locations: ['/actions/0/target'], auto_apply: true,
      }] },
      secret_binding_requirements: [],
    })
    apiMock.saveJMeterImport.mockResolvedValue({ count: 2, scripts: [] })

    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan/>'], 'duplicates.jmx')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validate = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validate.click())
    await flushPromises()

    const applyButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).filter(button => button.textContent?.includes('Apply selected'))
    expect(applyButtons).toHaveLength(1)
    const nextScript = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Next script'))!
    await act(async () => nextScript.click())
    const secondApply = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Apply selected'))!
    await act(async () => secondApply.click())
    await flushPromises()
    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))!
    await act(async () => save.click())
    await flushPromises()

    expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [
        expect.objectContaining({ actions: [expect.objectContaining({ target: '/first' })] }),
        expect.objectContaining({ actions: [expect.objectContaining({ target: '/second?parameterized=true' })] }),
      ],
    }))
    expect(consoleError.mock.calls.some(call => String(call[0]).includes('same key'))).toBe(false)
    consoleError.mockRestore()
  })

  it('ignores a late credential result after a newer JMeter review', async () => {
    const buildResult = (name: string, requirements: unknown[]) => ({
      scripts: [{ name, version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'GET /', type: 'request', method: 'GET', target: '/' }] }],
      script: { name, version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'GET /', type: 'request', method: 'GET', target: '/' }] },
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      stats: { thread_groups: 1, samplers: 1, total_samplers: 1, skipped_samplers: 0, converted_actions: 1, headers: 0, variables: 0, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 },
      summary: { file_name: 'race.jmx' },
      secret_binding_requirements: requirements,
    })
    const requirement = { id: 'auth', path: '/actions/0/headers/Authorization', label: 'Authorization', context: 'Bearer credential', suggested_name: 'API_TOKEN', script_index: 0 }
    apiMock.validateJMeterImport
      .mockResolvedValueOnce(buildResult('Generation A', [requirement]))
      .mockResolvedValueOnce(buildResult('Generation B', []))
    let resolveApply: ((value: unknown) => void) | undefined
    apiMock.applySecretBindings.mockReturnValueOnce(new Promise(resolve => { resolveApply = resolve }))

    await act(async () => root.render(<JMeterImport projectId="project-1" />))
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'race.jmx')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validateButton.click())
    await flushPromises()
    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Save 1 draft'))!
    act(() => saveButton.click())
    await flushPromises()
    await act(async () => validateButton.click())
    await flushPromises()
    await act(async () => {
      resolveApply?.({ script: buildResult('Resolved A', []).script, secret_binding_requirements: [] })
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Generation B')
    expect(container.textContent).not.toContain('Resolved A')
    expect(apiMock.saveJMeterImport).not.toHaveBeenCalled()
  })

  it('updates the scripts a re-import matches without saving another scenario', async () => {
    const base = await apiMock.validateJMeterImport.getMockImplementation()!()
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      ...base,
      scenario_draft: { name: 'Checkout plan', duration: '1m', scenario_mode: 'vuser_driven', groups: [{ name: '', script_name: base.scripts[0].name, vusers: 1 }] },
      existing_scripts: base.scripts.map((_script: unknown, index: number) => ({
        script_id: `earlier-${index}`,
        name: `Earlier ${index}`,
        updated_at: '2026-10-15T10:00:00Z',
        content_digest: `digest-${index}`,
        matches: 1,
        same_source: true,
        edited_since_import: false,
      })),
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({ count: base.scripts.length, scripts: [] })

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    await flushPromises()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(container.textContent).toContain('Not saved: every script updates one imported before')

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const request = apiMock.saveJMeterImport.mock.calls[0][0]
    expect(request.update_targets).toEqual(base.scripts.map((_script: unknown, index: number) => ({
      script_id: `earlier-${index}`,
      expected_updated_at: '2026-10-15T10:00:00Z',
      expected_content_digest: `digest-${index}`,
    })))
    expect(request).not.toHaveProperty('scenario_draft')
    expect(container.textContent).toContain('No new scenario was created: every script updated one imported before.')
  })

  it('offers to save the scripts without a scenario draft the save refused', async () => {
    const base = await apiMock.validateJMeterImport.getMockImplementation()!()
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      ...base,
      scenario_draft: { name: 'Checkout plan', duration: '1m', scenario_mode: 'vuser_driven', groups: [{ name: '', script_name: base.scripts[0].name, vusers: 1 }] },
    })
    apiMock.saveJMeterImport
      .mockRejectedValueOnce(new ApiError('the scenario draft uses a script that still needs review before it can run', 422, {
        error: 'the scenario draft uses a script that still needs review before it can run',
        code: 'import_scenario_scripts_blocked',
      }))
      .mockResolvedValueOnce({ count: base.scripts.length, scripts: [] })

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    await flushPromises()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))
        ?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.saveJMeterImport.mock.calls[0][0]).toHaveProperty('scenario_draft')

    const withoutScenario = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Save the scripts without the scenario')
    expect(withoutScenario).toBeDefined()
    await act(async () => withoutScenario?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.saveJMeterImport).toHaveBeenCalledTimes(2)
    expect(apiMock.saveJMeterImport.mock.calls[1][0]).not.toHaveProperty('scenario_draft')
    expect(container.textContent).toContain('The scenario draft was not saved: create the scenario from these scripts once they are resolved.')
  })

  it('adds the active project and selected destination folder when saving reviewed scripts', async () => {
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 1,
      scripts: [
        {
          id: 'jmeter-script-1',
          name: 'Auth_Users',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        },
      ],
    })

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" folderId="folder-load-tests" />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ project_id: 'project-1', folder_id: 'folder-load-tests' })],
    }))
  })

  it('accepts a multi-plan JMeter ZIP archive', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    await flushPromises()

    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    expect(fileInput.accept).toContain('.zip')
    const archive = new File(['PK\u0003\u0004'], 'plans.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [archive] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).toContain('plans.zip')

    const validateButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Validate Only'))!
    await act(async () => validateButton.click())
    await flushPromises()

    expect(apiMock.validateJMeterImport).toHaveBeenCalledWith(
      archive,
      expect.objectContaining({ project_id: 'project-1' }),
    )
  })

  it('accepts a LoadRunner Enterprise JMeter USZ', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    await flushPromises()

    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    expect(fileInput.accept).toContain('.usz')
    const archive = new File(['PK\u0003\u0004'], 'LoadPlan.usz')
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [archive] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).toContain('LoadPlan.usz')
    expect(container.textContent).not.toContain('Please upload a JMeter')
  })

  it('returns the first persisted script through the import save handoff', async () => {
    const onImported = vi.fn()
    apiMock.saveJMeterImport.mockResolvedValueOnce({
      count: 1,
      scripts: [
        {
          id: 'jmeter-script-1',
          name: 'Auth_Users',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        },
      ],
    })

    await act(async () => {
      root.render(<JMeterImport projectId="project-1" onImported={onImported} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => /^Save \d+ drafts?/.test(button.textContent || ''))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        id: 'jmeter-script-1',
        name: 'Auth_Users',
        protocol: 'http',
        script: expect.objectContaining({
          name: 'Auth_Users',
          actions: expect.arrayContaining([
            expect.objectContaining({
              name: 'Create_Session',
            }),
          ]),
        }),
      })],
    }))
  })

  it('passes the active project id into JMeter preview conversion', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['<jmeterTestPlan />'], 'extractors.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Only'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.validateJMeterImport).toHaveBeenCalledWith(file, expect.objectContaining({ project_id: 'project-1' }))
  })

  describe('drop zone progress', () => {
    const zone = () => container.querySelector<HTMLElement>('.lr-dropzone')!
    const zoneStatus = () => container.querySelector('[data-testid="drop-ingest-overlay"]')?.textContent ?? ''
    const clickButton = async (label: string) => {
      const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent?.includes(label))!
      await act(async () => { button.click() })
    }

    it('shows the validation in the drop zone while the plan is validated, with the plan still in view', async () => {
      const review = await apiMock.validateJMeterImport.getMockImplementation()!()
      let resolveValidate!: (value: unknown) => void
      apiMock.validateJMeterImport.mockImplementationOnce(() => new Promise(resolve => { resolveValidate = resolve }))
      await act(async () => root.render(<JMeterImport projectId="project-1" initialFile={new File(['<jmeterTestPlan />'], 'plan.jmx')} />))
      await flushPromises()
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')

      await clickButton('Validate Only')
      expect(zone().className).toContain('is-working')
      expect(zoneStatus()).toBe('Validating plan.jmx…')
      expect(zone().querySelector('.lr-filename')?.textContent).toBe('plan.jmx')
      expect(container.querySelector('.drop-ingest-live')?.textContent).toBe('Validating plan.jmx…')

      await act(async () => { resolveValidate(review); await Promise.resolve() })
      await flushPromises()
      expect(container.textContent).toContain('Validation Review')
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')
    })

    it('words the work like the button that started it when the plan is converted', async () => {
      const review = await apiMock.validateJMeterImport.getMockImplementation()!()
      let resolveImport!: (value: unknown) => void
      apiMock.importJMeter.mockImplementationOnce(() => new Promise(resolve => { resolveImport = resolve }))
      await act(async () => root.render(<JMeterImport projectId="project-1" initialFile={new File(['<jmeterTestPlan />'], 'plan.jmx')} />))
      await flushPromises()

      await clickButton('Inspect & review')
      expect(zone().className).toContain('is-working')
      expect(zoneStatus()).toBe('Converting plan.jmx…')

      await act(async () => { resolveImport(review); await Promise.resolve() })
      await flushPromises()
      expect(zone().className).not.toContain('is-working')
    })

    it('stops showing work when the request fails, and when the plan is changed mid-request', async () => {
      let rejectValidate!: (reason: Error) => void
      apiMock.validateJMeterImport.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectValidate = reject }))
      await act(async () => root.render(<JMeterImport projectId="project-1" initialFile={new File(['<jmeterTestPlan />'], 'plan.jmx')} />))
      await flushPromises()

      await clickButton('Validate Only')
      expect(zoneStatus()).toBe('Validating plan.jmx…')
      await act(async () => { rejectValidate(new Error('Validation exploded')); await Promise.resolve() })
      await flushPromises()
      expect(container.textContent).toContain('Validation exploded')
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')

      // Changing the plan abandons the request in flight; the zone must not keep
      // claiming it is still validating the plan that was removed.
      apiMock.validateJMeterImport.mockImplementationOnce(() => new Promise(() => undefined))
      await clickButton('Validate Only')
      expect(zoneStatus()).toBe('Validating plan.jmx…')
      await clickButton('Change')
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')
    })
  })
})

describe('JMeterImport fidelity review routing', () => {
  let container: HTMLDivElement
  let root: Root
  const buttons = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
  const button = (name: string | RegExp) => buttons().find(item => typeof name === 'string' ? item.textContent === name : name.test(item.textContent || ''))
  const baseResult = {
    warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
    stats: { thread_groups: 1, samplers: 1, converted_actions: 1, headers: 0, variables: 2, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 },
    summary: { file_name: 'plan.jmx' },
  }
  const review = async (response: Record<string, unknown>, props: Record<string, unknown> = {}) => {
    apiMock.validateJMeterImport.mockResolvedValueOnce({ ...baseResult, ...response })
    await act(async () => root.render(<JMeterImport projectId="project-1" onImported={vi.fn()} {...props} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'plan.jmx')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => button('Validate Only')!.click())
    await flushPromises()
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getJMeterSupportMatrix.mockResolvedValue({})
    apiMock.getProjectSecretStatuses.mockResolvedValue({ project_id: 'project-1', capabilities: { provider: 'database', writable: true, create_supported: true, replace_supported: true }, secrets: [] })
    apiMock.discardImportSecretSession.mockResolvedValue(undefined)
    apiMock.saveJMeterImport.mockReset()
    apiMock.createScenarioDraft.mockReset()
    apiMock.repairJMeterBatch.mockReset()
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('opens the timestamp policy option for the timestamp blocker and says a new inspection is needed', async () => {
    await review({
      scripts: [{ name: 'Balance', protocol: 'http', config: {}, actions: [{ name: 'Balance', type: 'http' }] }],
      review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 },
      diagnostics: [{ code: 'jmeter_timestamp_timezone_required', severity: 'blocker', element: 'Balance', source_ref: 'plan.jmx:7', location: 'actions[0]', detail: 'Select a timestamp policy: UTC normalization or a source timezone and acknowledge the literal Z suffix.' }],
    })
    const details = container.querySelector<HTMLDetailsElement>('details.import-source-setup')!
    expect(details.open).toBe(false)
    expect(button('Review runtime settings')).toBeUndefined()
    expect(container.querySelector('.shared-import-issue-resolution')?.textContent).toContain('Inspect & review again')
    await act(async () => button('Choose a timestamp policy')!.click())
    expect(details.open).toBe(true)
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Timestamp policy"]')!
    expect(document.activeElement).toBe(select)
    expect(container.querySelector('#jmeter-timestamp-policy-hint')?.textContent).toContain('Inspect & review again')
    await act(async () => {
      select.value = 'utc'
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('#jmeter-timestamp-policy-hint')?.textContent).toBe('Select Inspect & review to apply this timestamp policy.')
  })

  it('routes batch credential blockers to the batch repairs and has no empty Credentials tab', async () => {
    await review({
      batch: { id: 'batch-1', revision: 'rev-1' },
      scripts: [
        { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [{ name: 'Send', type: 'kafka_produce' }] },
        { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' }, eventhubs: { event_hub: 'hub-east' } }, actions: [{ name: 'Send', type: 'eventhubs_send' }] },
      ],
      stats: { ...baseResult.stats, enabled_workload_samplers: 2, converted_workload_samplers: 2, blocked_workload_samplers: 2, disabled_workload_samplers: 1 },
      review_summary: { blocking_behaviors: 2, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 },
      diagnostics: [
        { code: 'jmeter_eventhubs_credentials_required', severity: 'blocker', element: 'Hub east', source_ref: 'plan.jmx#scripts[1].actions[0]#Hub east', location: 'scripts[1].actions[0]', detail: 'Resolve imported behavior before replay: jmeter_eventhubs_credentials_required' },
        { code: 'jmeter_messaging_compatibility_unverified', severity: 'blocker', element: 'Hub east', source_ref: 'plan.jmx#scripts[1].actions[0]#Hub east', location: 'scripts[1].actions[0]', detail: 'Resolve imported behavior before replay: jmeter_messaging_compatibility_unverified' },
      ],
      secret_binding_requirements: [{ id: 'req-1', script_index: 1, script_name: 'Hub east', path: '/config/eventhubs/connection_string', label: 'Event Hubs connection', suggested_name: 'HUB_EAST_CONNECTION', replacement: '{{secret.HUB_EAST_CONNECTION}}' }],
    })
    const tabs = Array.from(container.querySelectorAll('[role="tab"]')).map(tab => tab.textContent)
    expect(tabs.some(tab => tab?.startsWith('Credentials'))).toBe(false)
    expect(container.textContent).toContain('2 of 2 enabled workload samplers have a converted draft; 2 of 2 are blocked from replay.')
    expect(container.textContent).toContain('JMeter messaging replay is not available yet')

    const row = Array.from(container.querySelectorAll<HTMLButtonElement>('.shared-import-issue-row')).find(item => item.textContent?.includes('Bind the Event Hubs connection string'))!
    await act(async () => row.click())
    expect(button('Review credentials')).toBeUndefined()
    await act(async () => button('Bind Event Hubs connection string')!.click())
    const form = container.querySelector('[aria-label="Reviewed JMeter batch repairs"]')!
    const [repairSelect, groupSelect] = Array.from(form.querySelectorAll('select'))
    expect(repairSelect.value).toBe('bind_eventhubs_credentials')
    expect(groupSelect.value).toBe('1')
    expect(form.querySelector<HTMLInputElement>('input:not([type])')!.value).toBe('HUB_EAST_CONNECTION')
    expect(form.textContent).toContain('Endpoint=sb://<namespace>/')

    // The readiness link for credential setup goes to the same repair.
    await act(async () => {
      repairSelect.value = 'confirm_reference_context'
      repairSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(form.querySelectorAll('select')[0].value).toBe('confirm_reference_context')
    await act(async () => button(/credential binding to configure/)!.click())
    expect(form.querySelectorAll('select')[0].value).toBe('bind_eventhubs_credentials')
  })

  it('offers no Credentials tab button for a saved batch review\'s credential blocker', async () => {
    const scripts = [
      { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [{ name: 'Send', type: 'kafka_produce' }] },
      { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' }, eventhubs: { event_hub: 'hub-east' } }, actions: [{ name: 'Send', type: 'eventhubs_send' }] },
    ]
    await review({
      batch: { id: 'batch-1', revision: 'rev-1' },
      scripts,
      review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 },
      diagnostics: [
        { code: 'jmeter_eventhubs_credentials_required', severity: 'blocker', element: 'Hub east', source_ref: 'plan.jmx#scripts[1].actions[0]#Hub east', location: 'scripts[1].actions[0]', detail: 'Resolve imported behavior before replay: jmeter_eventhubs_credentials_required' },
      ],
    })
    apiMock.saveJMeterImport.mockResolvedValueOnce({ count: 2, scripts: scripts.map((script, index) => ({ ...script, id: `saved-${index}`, version: '1.0.0', created_at: '2026-11-05T00:00:00Z' })) })
    await act(async () => button(/^Save \d+ drafts?/)!.click())
    await flushPromises()
    expect(button('Saved to script library')).toBeDefined()
    const row = Array.from(container.querySelectorAll<HTMLButtonElement>('.shared-import-issue-row')).find(item => item.textContent?.includes('Bind the Event Hubs connection string'))!
    await act(async () => row.click())
    // The Credentials tab is hidden and the batch repairs are locked: the
    // resolution names the Visual Editor, and no button opens a hidden tab.
    expect(container.querySelector('.shared-import-issue-resolution')!.textContent).toContain('already saved')
    expect(button('Review credentials')).toBeUndefined()
    expect(container.querySelector('.shared-import-issue-actions .btn-primary')).toBeNull()
  })

  it('shows the disjoint workload sampler counts, generated parameters and the source comments', async () => {
    await review({
      scripts: [
        { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [{ name: 'Send', type: 'kafka_produce' }], metadata: { import: { source: 'jmeter', preserved: { source_comments: 'Billing System = TLG' } } } },
        { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' } }, actions: [{ name: 'Send', type: 'eventhubs_send' }] },
      ],
      stats: { ...baseResult.stats, variables: 5, generated_parameters: 2, enabled_workload_samplers: 4, converted_workload_samplers: 3, blocked_workload_samplers: 3, replay_ready_workload_samplers: 1, review_gated_workload_samplers: 2, unconverted_workload_samplers: 1, disabled_workload_samplers: 1 },
      scenario_draft: { name: 'Billing load plan', duration: '1m', scenario_mode: 'vuser_driven', groups: [{ name: 'Kafka', script_name: 'Kafka', vusers: 1 }, { name: 'Hub east', script_name: 'Hub east', vusers: 1 }], metadata: { source_comments: 'Owned by the billing team' } },
    })
    const status = container.querySelector('[aria-label="Workload sampler status"]')!
    expect(Array.from(status.querySelectorAll('li')).map(item => item.textContent)).toEqual(['1 ready to replay', '2 converted, held for review', '1 not converted'])
    expect(container.textContent).toContain('Of 4 enabled workload samplers:')
    expect(container.textContent).not.toContain('have a converted draft')
    // variables now counts the generated parameters too.
    const facts = container.querySelector('.import-conversion-details')!.textContent || ''
    expect(facts).toContain('Declared variables3')
    expect(facts).toContain('Generated parameters2')
    const cards = Array.from(container.querySelectorAll('.lr-preserved-card'))
    expect(cards[0].querySelector('[role="note"]')?.textContent).toBe('Source comments: Billing System = TLG')
    expect(cards[1].querySelector('[role="note"]')).toBeNull()
    const scenario = cards.find(card => card.textContent?.startsWith('Scenario draft'))!
    expect(scenario.querySelector('strong')?.textContent).toBe('Billing load plan')
    expect(scenario.querySelector('[role="note"]')?.textContent).toBe('Test Plan comments: Owned by the billing team')
  })

  it('creates the fallback scenario from the thread-group load when the save left the draft out', async () => {
    await review({
      scripts: [{ name: 'Balance', protocol: 'http', config: {}, actions: [{ name: 'Balance', type: 'http' }], parameters: [{ name: 'stamp', type: 'date_time' }, { name: 'n', type: 'counter' }] }],
      scenario_draft: { name: 'Plan', duration: '', termination_mode: 'iterations', scenario_mode: 'vuser_driven', groups: [{ name: 'Balance', script_name: 'Balance', vusers: 50, ramp_up: '1s', iterations: 200, initialization: 'at_runtime' }] },
    })
    // Conversion counts say which variables they cover.
    const facts = container.querySelector('.import-conversion-details')!.textContent || ''
    expect(facts).toContain('Declared variables2')
    expect(facts).toContain('Generated parameters2')

    const saved = { id: 'saved-1', name: 'Balance', protocol: 'http', version: '1.0.0', created_at: '2026-11-05T00:00:00Z' }
    apiMock.saveJMeterImport
      .mockRejectedValueOnce(new ApiError('blocked', 422, { error: 'blocked', code: 'import_scenario_scripts_blocked' }))
      .mockResolvedValueOnce({ count: 1, scripts: [saved] })
    apiMock.createScenarioDraft.mockResolvedValueOnce({ id: 'draft-7' })
    await act(async () => button(/^Save \d+ drafts?/)!.click())
    await flushPromises()
    await act(async () => button('Save the scripts without the scenario')!.click())
    await flushPromises()
    await act(async () => button('Create a scenario from this script')!.click())
    await flushPromises()
    const document = apiMock.createScenarioDraft.mock.calls[0][1].document
    expect(document.form.termination_mode).toBe('iterations')
    expect(document.form.groups[0]).toMatchObject({ script_id: 'saved-1', vusers: 50, ramp_up: '1s', iterations: 200 })
  })

  it('renders repair suggestions, opening the ones the importer can act on', async () => {
    // The API's suggestion shape: action is resolution text; the routing
    // fields are reinspect_options, batch_operation/source_group_id and clearable.
    await review({
      scripts: [{ name: 'Balance', protocol: 'http', config: {}, actions: [{ name: 'Balance', type: 'http' }] }],
      repair_suggestions: [
        { id: 'jmeter:jmeter_timestamp_timezone_required', code: 'jmeter_timestamp_timezone_required', category: 'review_gate', severity: 'blocker', title: 'Choose how JMeter timestamps are evaluated', description: 'The plan labels local time as UTC.', action: 'Convert the plan again with a timestamp policy.', clearable: true, reinspect_options: [{ field: 'time_mode', values: ['utc', 'source'] }, { field: 'timezone', description: 'IANA timezone' }] },
        { id: 'new', category: 'jmeter', severity: 'warning', title: 'A future kind', description: 'Not known to this page.', action: 'some_future_repair' },
      ],
    })
    const list = container.querySelector('[aria-label="Suggested repairs"]')!
    expect(list.textContent).toContain('A future kind')
    expect(list.textContent).toContain('Suggested action: Some future repair')
    expect(list.textContent).toContain('To clear it: Convert the plan again with a timestamp policy.')
    await act(async () => Array.from(list.querySelectorAll('button')).find(item => item.textContent === 'Choose a timestamp policy')!.click())
    expect(container.querySelector<HTMLDetailsElement>('details.import-source-setup')!.open).toBe(true)
  })

  it('opens a suggestion\'s batch operation on its source group and words each gate\'s resolution by the form\'s labels', async () => {
    const ehDetail = 'The Event Hubs sampler authenticates with a shared access key.'
    const ehResolution = 'Create a project secret that holds the full connection string, then apply the bind_eventhubs_credentials repair with its name.'
    const compatResolution = 'Nothing in the plan or the import can clear this gate in this release.'
    await review({
      batch: { id: 'batch-1', revision: 'rev-1' },
      scripts: [
        { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [{ name: 'Send', type: 'kafka_produce' }] },
        { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' } }, actions: [{ name: 'Publish', type: 'eventhubs_send' }] },
      ],
      review_summary: { blocking_behaviors: 2, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 },
      diagnostics: [
        // The API writes "<Detail> <Resolution>" for the gates it explains.
        { code: 'jmeter_eventhubs_credentials_required', severity: 'blocker', element: 'Hub east', location: 'scripts[1].actions[0]', detail: `${ehDetail} ${ehResolution}` },
        { code: 'jmeter_messaging_compatibility_unverified', severity: 'blocker', element: 'Hub east', location: 'scripts[1].actions[0]', detail: `Not verified against a live broker. ${compatResolution}` },
      ],
      repair_suggestions: [
        { id: 'jmeter:jmeter_eventhubs_credentials_required:g1', code: 'jmeter_eventhubs_credentials_required', category: 'review_gate', severity: 'blocker', title: 'Bind the Event Hubs connection string', description: ehDetail, action: ehResolution, target_action: 'Publish', clearable: true, batch_operation: 'bind_eventhubs_credentials', source_group_id: 'g1' },
        { id: 'jmeter:jmeter_messaging_compatibility_unverified', code: 'jmeter_messaging_compatibility_unverified', category: 'review_gate', severity: 'blocker', title: 'JMeter messaging replay is not available yet', description: 'Not verified against a live broker.', action: compatResolution, clearable: false },
      ],
    })
    const list = container.querySelector('[aria-label="Suggested repairs"]')!
    const items = Array.from(list.querySelectorAll('li'))
    expect(items[0].textContent).toContain('Hub east · first held step: Publish')
    // The API's resolution names the operation; the list names the form's repair.
    expect(items[0].textContent).toContain('To clear it: Create a project secret whose value is the connection string')
    expect(items[0].textContent).toContain('apply the repair "Bind Event Hubs credential reference" for this group in Reviewed repairs for all scripts')
    expect(items[0].textContent).not.toContain('bind_eventhubs_credentials')
    expect(items[1].textContent).toContain('Cannot be cleared yet.')
    expect(items[1].querySelector('button')).toBeNull()

    // The issue shows the server's explanation once, and the resolution in
    // the form's words.
    const row = (text: string) => Array.from(container.querySelectorAll<HTMLButtonElement>('.shared-import-issue-row')).find(item => item.textContent?.includes(text))!
    await act(async () => row('Bind the Event Hubs connection string').click())
    expect(container.querySelector('.shared-import-issue-impact')!.textContent).toContain(ehDetail)
    expect(container.querySelector('.shared-import-issue-impact')!.textContent).not.toContain(ehResolution)
    expect(container.querySelector('.shared-import-issue-resolution')!.textContent).toContain('apply the repair "Bind Event Hubs credential reference" for this group in Reviewed repairs for all scripts')
    expect(container.querySelector('.shared-import-issue-resolution')!.textContent).not.toContain('bind_eventhubs_credentials')
    await act(async () => row('JMeter messaging replay is not available yet').click())
    expect(container.querySelector('.shared-import-issue-actions')!.textContent).toContain('Cannot be cleared yet')
    expect(container.querySelector('.shared-import-issue-resolution')!.textContent).toContain(compatResolution)

    await act(async () => items[0].querySelector('button')!.click())
    const form = container.querySelector('[aria-label="Reviewed JMeter batch repairs"]')!
    const [repairSelect, groupSelect] = Array.from(form.querySelectorAll('select'))
    expect(repairSelect.value).toBe('bind_eventhubs_credentials')
    expect(groupSelect.value).toBe('1')

    // The applied revision's suggestions replace the earlier ones.
    const scripts = [
      { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [] },
      { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' } }, actions: [] },
    ]
    const repaired = { batch: { id: 'batch-1', revision: 'rev-2' }, preview_digest: 'digest', scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, repair_suggestions: [{ id: 'jmeter:jmeter_messaging_compatibility_unverified', code: 'jmeter_messaging_compatibility_unverified', category: 'review_gate', severity: 'blocker', title: 'JMeter messaging replay is not available yet', description: 'Not verified.', action: compatResolution, clearable: false }] }
    apiMock.repairJMeterBatch.mockResolvedValue(repaired)
    await act(async () => button('Preview batch repair')!.click())
    await flushPromises()
    await act(async () => button('Apply reviewed batch repair')!.click())
    await flushPromises()
    expect(container.querySelector('[aria-label="Suggested repairs"]')!.textContent).toContain('Suggested repairs (1)')
    // The applied revision remounts the form, which does not reopen the
    // repair the suggestion opened on the earlier revision.
    const remounted = container.querySelector('[aria-label="Reviewed JMeter batch repairs"]')!.querySelectorAll('select')[0]
    expect(remounted.value).toBe('confirm_reference_context')
    expect(document.activeElement).not.toBe(remounted)
  })

  describe('batch source-secret migration', () => {
    const scripts = [
      { name: 'Kafka', protocol: 'kafka', config: { jmeter: { source_group_id: 'g0' } }, actions: [{ name: 'Send', type: 'kafka_produce' }] },
      { name: 'Hub east', protocol: 'eventhubs', config: { jmeter: { source_group_id: 'g1' }, eventhubs: { event_hub: 'hub-east' } }, actions: [{ name: 'Send', type: 'eventhubs_send' }] },
    ]
    const requirement = (id: string, available = true) => ({ id, script_index: 1, script_name: 'Hub east', path: '/config/eventhubs/connection_string', label: 'Event Hubs connection', context: '', suggested_name: 'HUB_EAST_CONNECTION', replacement: '{{secret.HUB_EAST_CONNECTION}}', ...(available ? { source_value_available: true } : {}) })
    const batchReview = (extra: Record<string, unknown> = {}) => review({
      batch: { id: 'batch-1', revision: 'rev-1' },
      scripts,
      review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 },
      diagnostics: [{ code: 'jmeter_eventhubs_credentials_required', severity: 'blocker', element: 'Hub east', location: 'scripts[1].actions[0]', detail: 'Bind the connection string.' }],
      secret_binding_requirements: [requirement('req-1')],
      source_secret_session_id: 'session-1',
      source_secret_session_expires_at: '2999-01-01T00:00:00Z',
      source_secret_migration_allowed: true,
      ...extra,
    })
    const migration = () => container.querySelector('[aria-label="Recorded credential migration"]')
    const repairForm = () => container.querySelector('[aria-label="Reviewed JMeter batch repairs"]')!
    const setInput = async (input: HTMLInputElement, value: string) => {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
    }
    const discardedSessions = () => apiMock.discardImportSecretSession.mock.calls.map(([payload]) => (payload as { source_secret_session_id: string }).source_secret_session_id)

    it('migrates a batch review\'s recorded values into Project Secrets and fills the migrated name into the bind repair', async () => {
      apiMock.migrateImportSecrets.mockResolvedValueOnce({ project_id: 'project-1', secrets: [], count: 1 })
      await batchReview()
      // The Credentials tab stays hidden: the migration is its own step.
      expect(Array.from(container.querySelectorAll('[role="tab"]')).some(tab => tab.textContent?.startsWith('Credentials'))).toBe(false)
      const section = migration()!
      expect(section).not.toBeNull()
      const nameInput = Array.from(section.querySelectorAll<HTMLInputElement>('input')).find(input => input.type !== 'checkbox')!
      expect(nameInput.value).toBe('HUB_EAST_CONNECTION')
      await setInput(nameInput, 'HUB_EAST_MIGRATED')
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['HUB_EAST_MIGRATED'])
      expect(apiMock.migrateImportSecrets).toHaveBeenCalledWith({ project_id: 'project-1', source_secret_session_id: 'session-1', secrets: [{ requirement_id: 'req-1', secret_name: 'HUB_EAST_MIGRATED' }] })
      expect(container.textContent).toContain('Migrated the recorded value into Project Secrets as HUB_EAST_MIGRATED.')
      // The offer is used up: no second migration, and the consumed session
      // is settled without a discard call.
      expect(button(/^Migrate \d+ values? into Project Secrets$/)).toBeUndefined()
      expect(discardedSessions()).not.toContain('session-1')

      // The bind repair opens on the script and fills in the migrated name.
      await act(async () => migration()!.querySelector<HTMLButtonElement>('button')!.click())
      const [repairSelect, groupSelect] = Array.from(repairForm().querySelectorAll('select'))
      expect(repairSelect.value).toBe('bind_eventhubs_credentials')
      expect(groupSelect.value).toBe('1')
      expect(repairForm().querySelector<HTMLInputElement>('input:not([type])')!.value).toBe('HUB_EAST_MIGRATED')
    })

    it('checks the names first and sends nothing while a project secret of that name exists', async () => {
      // The hidden binding card probes the names as well, so every probe answers.
      apiMock.getProjectSecretStatuses.mockResolvedValue({ project_id: 'project-1', capabilities: { provider: 'database', writable: true, create_supported: true, replace_supported: true, source_secret_migration_policy_enabled: true }, secrets: [{ name: 'HUB_EAST_CONNECTION', configured: true }] })
      await batchReview()
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(apiMock.migrateImportSecrets).not.toHaveBeenCalled()
      expect(migration()!.querySelector('[role="alert"]')!.textContent).toContain('HUB_EAST_CONNECTION already exists in Project Secrets. Nothing was migrated')
      // The offer is kept for another name.
      expect(button('Migrate 1 value into Project Secrets')).toBeDefined()
      expect(discardedSessions()).not.toContain('session-1')
    })

    it('drops the offer when a failed migration used up the session', async () => {
      apiMock.migrateImportSecrets.mockRejectedValueOnce(new ApiError('failed', 409, { error: 'project secret exists', source_secret_session_consumed: true, remaining_names: ['HUB_EAST_CONNECTION'] }))
      await batchReview()
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(migration()).toBeNull()
      expect(container.textContent).toContain('The protected source session cannot be retried')
      expect(discardedSessions()).not.toContain('session-1')
    })

    it('lists the secrets a partial migration created and fills their names into the bind repair', async () => {
      apiMock.migrateImportSecrets.mockRejectedValueOnce(new ApiError('failed', 503, { error: 'source credential migration failed', partial: true, source_secret_session_consumed: true, migrated: [{ name: 'HUB_EAST_MIGRATED', provider: 'database' }], remaining_names: ['HUB_WEST_CONNECTION'] }))
      await batchReview()
      const nameInput = Array.from(migration()!.querySelectorAll<HTMLInputElement>('input')).find(input => input.type !== 'checkbox')!
      await setInput(nameInput, 'HUB_EAST_MIGRATED')
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(container.textContent).toContain('The protected source session cannot be retried')
      expect(container.querySelector('[aria-label="Migrated secrets to bind"]')!.textContent).toContain('HUB_EAST_MIGRATED')
      expect(discardedSessions()).not.toContain('session-1')
      await act(async () => migration()!.querySelector<HTMLButtonElement>('button')!.click())
      expect(repairForm().querySelector<HTMLInputElement>('input:not([type])')!.value).toBe('HUB_EAST_MIGRATED')
    })

    it('adopts the replacement session an applied batch repair returns', async () => {
      await batchReview()
      const repaired = (revision: string, extra: Record<string, unknown>) => ({ batch: { id: 'batch-1', revision }, preview_digest: `digest-${revision}`, scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, secret_binding_requirements: [requirement(`req-${revision}`)], ...extra })
      const apply = async (response: Record<string, unknown>) => {
        apiMock.repairJMeterBatch.mockResolvedValue(response)
        await act(async () => button('Preview batch repair')!.click())
        await flushPromises()
        await act(async () => button('Apply reviewed batch repair')!.click())
        await flushPromises()
      }
      await apply(repaired('rev-2', { source_secret_session_id: 'session-2', source_secret_session_expires_at: '2999-01-01T00:00:00Z', source_secret_migration_allowed: true }))
      // The apply consumed session-1: it is settled, not discarded.
      expect(discardedSessions()).not.toContain('session-1')
      apiMock.migrateImportSecrets.mockResolvedValueOnce({ project_id: 'project-1', secrets: [], count: 1 })
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(apiMock.migrateImportSecrets).toHaveBeenLastCalledWith({ project_id: 'project-1', source_secret_session_id: 'session-2', secrets: [{ requirement_id: 'req-rev-2', secret_name: 'HUB_EAST_CONNECTION' }] })
    })

    it('discards a stale apply\'s replacement session and keeps the newer review it finishes after', async () => {
      await batchReview()
      let resolveApply: (value: unknown) => void = () => undefined
      apiMock.repairJMeterBatch.mockResolvedValueOnce({ batch: { id: 'batch-1', revision: 'rev-2' }, preview_digest: 'digest', scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 } })
      await act(async () => button('Preview batch repair')!.click())
      await flushPromises()
      apiMock.repairJMeterBatch.mockImplementationOnce(() => new Promise(resolve => { resolveApply = resolve }))
      await act(async () => button('Apply reviewed batch repair')!.click())
      // A new inspection lands while the apply is still in flight.
      apiMock.validateJMeterImport.mockResolvedValueOnce({ warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [], stats: { thread_groups: 1, samplers: 1, converted_actions: 1, headers: 0, variables: 2, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 }, summary: { file_name: 'plan.jmx' }, batch: { id: 'batch-2', revision: 'rev-1' }, scripts, review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, diagnostics: [], secret_binding_requirements: [requirement('req-new')], source_secret_session_id: 'session-new', source_secret_session_expires_at: '2999-01-01T00:00:00Z', source_secret_migration_allowed: true })
      await act(async () => button('Validate Only')!.click())
      await flushPromises()
      await act(async () => { resolveApply({ batch: { id: 'batch-1', revision: 'rev-2' }, preview_digest: 'digest', scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, secret_binding_requirements: [requirement('req-stale')], source_secret_session_id: 'session-stale', source_secret_session_expires_at: '2999-01-01T00:00:00Z', source_secret_migration_allowed: true }) })
      await flushPromises()
      await flushPromises()
      // The stale replacement is discarded; the newer review keeps its offer.
      expect(discardedSessions()).toContain('session-stale')
      expect(discardedSessions()).not.toContain('session-new')
      apiMock.migrateImportSecrets.mockResolvedValueOnce({ project_id: 'project-1', secrets: [], count: 1 })
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(apiMock.migrateImportSecrets).toHaveBeenLastCalledWith({ project_id: 'project-1', source_secret_session_id: 'session-new', secrets: [{ requirement_id: 'req-new', secret_name: 'HUB_EAST_CONNECTION' }] })
    })

    it('keeps a newer review locked while its migration runs when a stale apply settles', async () => {
      await batchReview()
      const repaired = { batch: { id: 'batch-1', revision: 'rev-2' }, preview_digest: 'digest', scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 } }
      apiMock.repairJMeterBatch.mockResolvedValueOnce(repaired)
      await act(async () => button('Preview batch repair')!.click())
      await flushPromises()
      let resolveApply: (value: unknown) => void = () => undefined
      apiMock.repairJMeterBatch.mockImplementationOnce(() => new Promise(resolve => { resolveApply = resolve }))
      await act(async () => button('Apply reviewed batch repair')!.click())
      // An option edit resets the review while the apply is in flight, and a
      // new inspection replaces it.
      await act(async () => container.querySelector<HTMLInputElement>('details.import-source-setup input[type="checkbox"]')!.click())
      apiMock.validateJMeterImport.mockResolvedValueOnce({ warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [], stats: { thread_groups: 1, samplers: 1, converted_actions: 1, headers: 0, variables: 2, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 }, summary: { file_name: 'plan.jmx' }, batch: { id: 'batch-2', revision: 'rev-1' }, scripts, review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, diagnostics: [], secret_binding_requirements: [requirement('req-new')], source_secret_session_id: 'session-new', source_secret_session_expires_at: '2999-01-01T00:00:00Z', source_secret_migration_allowed: true })
      await act(async () => button('Validate Only')!.click())
      await flushPromises()
      expect(repairForm().querySelector('fieldset')!.disabled).toBe(false)
      // The newer review starts a migration on its session.
      let resolveMigration: (value: unknown) => void = () => undefined
      apiMock.migrateImportSecrets.mockImplementationOnce(() => new Promise(resolve => { resolveMigration = resolve }))
      await act(async () => button('Migrate 1 value into Project Secrets')!.click())
      await flushPromises()
      expect(apiMock.migrateImportSecrets).toHaveBeenCalled()
      expect(repairForm().querySelector('fieldset')!.disabled).toBe(true)
      // The stale apply settling does not unlock the batch repairs mid-migration.
      await act(async () => { resolveApply(repaired) })
      await flushPromises()
      expect(repairForm().querySelector('fieldset')!.disabled).toBe(true)
      await act(async () => { resolveMigration({ project_id: 'project-1', secrets: [], count: 1 }) })
      await flushPromises()
      expect(repairForm().querySelector('fieldset')!.disabled).toBe(false)
    })

    it('stops offering migration when an applied repair reports the offer gone', async () => {
      await batchReview()
      apiMock.repairJMeterBatch.mockResolvedValue({ batch: { id: 'batch-1', revision: 'rev-2' }, preview_digest: 'digest', scripts, before: scripts, readiness: {}, findings: {}, diagnostics: [], review_summary: { blocking_behaviors: 1, review_behaviors: 0, unsupported_behaviors: 0, warnings: 0, informational: 0 }, secret_binding_requirements: [requirement('req-2')], source_secret_session_id: '' })
      await act(async () => button('Preview batch repair')!.click())
      await flushPromises()
      await act(async () => button('Apply reviewed batch repair')!.click())
      await flushPromises()
      expect(migration()).toBeNull()
      expect(discardedSessions()).not.toContain('session-1')
    })
  })
})

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
  })
}

describe('JMeterImport runtime settings for each generated script', () => {
  let container: HTMLDivElement
  let root: Root
  const buttons = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
  const button = (name: string | RegExp) => buttons().find(item => typeof name === 'string' ? item.textContent === name : name.test(item.textContent || ''))
  const generated = (name: string) => ({ name, version: '1.0.0', protocol: 'http', config: { base_url: 'https://shop.example.test', http: { request_timeout_ms: 1000 } }, actions: [{ name: `${name} home`, type: 'request', method: 'GET', target: '/' }] })
  const review = async (response: Record<string, unknown>) => {
    apiMock.validateJMeterImport.mockResolvedValueOnce({
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [], secret_binding_requirements: [],
      stats: { thread_groups: 3, samplers: 3, converted_actions: 3, headers: 0, variables: 0, csv_sources: 0, assertions: 0, timers: 0, unsupported: 0 },
      summary: { file_name: 'plan.jmx' },
      ...response,
    })
    await act(async () => root.render(<JMeterImport projectId="project-1" onImported={vi.fn()} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['<jmeterTestPlan />'], 'plan.jmx')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => button('Validate Only')!.click())
    await flushPromises()
    const runtimeTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.includes('Runtime settings'))!
    await act(async () => runtimeTab.click())
  }
  const heading = () => Array.from(container.querySelectorAll('.import-runtime-workspace h2, .import-runtime-workspace h3, .import-runtime-workspace h4')).map(item => item.textContent).find(text => text?.startsWith('Runtime settings')) || ''

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    apiMock.getJMeterSupportMatrix.mockResolvedValue({})
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    vi.clearAllMocks()
  })

  it('shows the runtime settings table with the canonical groups for a single script and applies an edit to it', async () => {
    const original = clientMocks.request.getMockImplementation()
    clientMocks.request.mockImplementation(async (endpoint: string, init?: RequestInit) => {
      if (endpoint !== '/scripts/import/settings') return original?.(endpoint, init)
      const { script, changes } = JSON.parse(String(init?.body))
      const updated = structuredClone(script)
      for (const change of changes) updated.config.http[change.path.split('.').at(-1)] = change.value
      return { script: updated, validation_issues: [], findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] }
    })
    apiMock.saveJMeterImport.mockResolvedValue({ count: 1, scripts: [] })
    try {
      const only = generated('Browse')
      await review({ scripts: [only], script: only })
      const groups = container.querySelector('nav[aria-label="Imported runtime settings sections"]')
      expect(groups).not.toBeNull()
      expect(Array.from(groups!.querySelectorAll('button')).map(item => item.firstChild?.textContent)).toEqual(expect.arrayContaining(['All sections', 'Target & identity', 'Run logic & pacing', 'Transport & connections']))
      // The seven groups are the only navigation.
      expect(container.querySelector('nav[aria-label="Runtime categories"]')).toBeNull()

      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith('Transport & connections'))!.click())
      await act(async () => button('Edit Transport & connections')!.click())
      const timeout = container.querySelector<HTMLInputElement>('[aria-label="HTTP: Request timeout (ms)"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(timeout, '4500')
        timeout.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => button('Apply Transport & connections')!.click())
      await flushPromises()
      await act(async () => button(/^Save( \d+)? drafts?/)!.click())
      await flushPromises()
      expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
        scripts: [expect.objectContaining({ name: 'Browse', config: expect.objectContaining({ http: { request_timeout_ms: 4500 } }) })],
      }))
    } finally {
      clientMocks.request.mockImplementation(original!)
    }
  })

  it('edits the runtime settings of the selected script only and names it', async () => {
    const original = clientMocks.request.getMockImplementation()
    clientMocks.request.mockImplementation(async (endpoint: string, init?: RequestInit) => {
      if (endpoint !== '/scripts/import/settings') return original?.(endpoint, init)
      const { script, changes } = JSON.parse(String(init?.body))
      const updated = structuredClone(script)
      for (const change of changes) updated.config.http[change.path.split('.').at(-1)] = change.value
      return { script: updated, validation_issues: [], findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] }
    })
    apiMock.saveJMeterImport.mockResolvedValue({ count: 3, scripts: [] })
    try {
      const scripts = [generated('Browse'), generated('Search'), generated('Checkout')]
      await review({ scripts, script: scripts[0] })
      expect(heading()).toBe('Runtime settings for script 1 of 3: Browse')
      await act(async () => button('Show next script')!.click())
      expect(heading()).toBe('Runtime settings for script 2 of 3: Search')

      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith('Transport & connections'))!.click())
      await act(async () => button('Edit Transport & connections')!.click())
      expect(button('Show previous script')!.disabled).toBe(true)
      const timeout = container.querySelector<HTMLInputElement>('[aria-label="HTTP: Request timeout (ms)"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(timeout, '4500')
        timeout.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => button('Apply Transport & connections')!.click())
      await flushPromises()
      const posted = clientMocks.request.mock.calls.filter(call => call[0] === '/scripts/import/settings').map(call => JSON.parse(String(call[1]?.body)))
      expect(posted.map(body => body.script.name)).toEqual(['Search'])

      await act(async () => button(/^Save \d+ drafts?/)!.click())
      await flushPromises()
      expect(apiMock.saveJMeterImport).toHaveBeenCalledWith(expect.objectContaining({
        scripts: [
          expect.objectContaining({ name: 'Browse', config: expect.objectContaining({ http: { request_timeout_ms: 1000 } }) }),
          expect.objectContaining({ name: 'Search', config: expect.objectContaining({ http: { request_timeout_ms: 4500 } }) }),
          expect.objectContaining({ name: 'Checkout', config: expect.objectContaining({ http: { request_timeout_ms: 1000 } }) }),
        ],
      }))
    } finally {
      clientMocks.request.mockImplementation(original!)
    }
  })

  it('keeps a Data tab parameter apply on the first script while another script is selected for runtime settings', async () => {
    const original = clientMocks.request.getMockImplementation()
    clientMocks.request.mockImplementation(async (endpoint: string, init?: RequestInit) => {
      if (endpoint !== '/scripts/import/settings') return original?.(endpoint, init)
      const { script, changes } = JSON.parse(String(init?.body))
      const updated = structuredClone(script)
      for (const change of changes) {
        if (change.parameter) { const p = updated.parameters.find((item: { name: string }) => item.name === change.parameter); p[change.path] = change.value }
      }
      return { script: updated, validation_issues: [], findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] }
    })
    apiMock.saveJMeterImport.mockResolvedValue({ count: 3, scripts: [] })
    try {
      const withParam = (name: string) => ({ ...generated(name), parameters: [{ name: `${name}_n`, type: 'random_number', min: 1, max: 5 }] })
      const scripts = [withParam('Browse'), withParam('Search'), withParam('Checkout')]
      await review({ scripts, script: scripts[0] })
      await act(async () => button('Show next script')!.click())
      expect(heading()).toBe('Runtime settings for script 2 of 3: Search')
      const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.includes('Data & parameters'))!
      await act(async () => dataTab.click())
      const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-parameter-inventory button')).find(item => item.textContent === 'Edit')!
      expect(editButton).toBeTruthy()
      await act(async () => editButton.click())
      const max = container.querySelector<HTMLInputElement>('[aria-label="Maximum for Browse_n"]')!
      expect(max).toBeTruthy()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(max, '9')
        max.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => button('Apply random_number')!.click())
      await flushPromises()
      const posted = clientMocks.request.mock.calls.filter(call => call[0] === '/scripts/import/settings').map(call => JSON.parse(String(call[1]?.body)))
      expect(posted.map(body => body.script.name)).toEqual(['Browse'])
      await act(async () => button(/^Save \d+ drafts?/)!.click())
      await flushPromises()
    const saved = apiMock.saveJMeterImport.mock.calls[0][0].scripts.map((s: { name: string; parameters: Array<{ max: number }> }) => `${s.name}:${s.parameters[0].max}`)
    expect(saved).toEqual(['Browse:9', 'Search:5', 'Checkout:5'])
    } finally {
      clientMocks.request.mockImplementation(original!)
    }
  })

  it('says why a batch import does not edit runtime settings', async () => {
    const scripts = [generated('Browse'), generated('Search')]
    await review({ batch: { id: 'batch-1', revision: 'rev-1' }, scripts })
    expect(container.textContent).toContain('A batch import keeps its generated scripts on the server, so runtime settings are not edited here.')
    expect(heading()).toBe('Runtime settings for script 1 of 2: Browse')
  })

  it('accepts a JMeter <jmeterTestPlan> .xml file and rejects non-JMeter .xml files', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    const input = container.querySelector<HTMLInputElement>('input[type="file"]')!
    expect(input.getAttribute('accept')).toContain('.xml')

    const badXml = new File(['<configuration><appSettings /></configuration>'], 'config.xml', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [badXml] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).toContain('That XML file is not a JMeter <jmeterTestPlan> test plan.')

    const jmeterXml = new File(['<?xml version="1.0" encoding="UTF-8"?>\n<jmeterTestPlan version="1.2"><hashTree /></jmeterTestPlan>'], 'testplan.xml', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [jmeterXml] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
      await Promise.resolve()
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).toContain('testplan.xml')
    expect(container.querySelector('.drop-ingest-accepted')).toBeNull()
  })

  it('cancels an in-flight .xml header read when Change clears the selection', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    const input = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const seedJmx = new File(['<jmeterTestPlan/>'], 'seed.jmx', { type: 'application/xml' })
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [seedJmx] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).toContain('seed.jmx')

    const textDeferred: { resolve?: (v: string) => void } = {}
    const slowXml = new File(['placeholder'], 'slow.xml', { type: 'application/xml' })
    Object.defineProperty(slowXml, 'slice', {
      value: () => ({
        text: () => new Promise<string>(resolve => {
          textDeferred.resolve = resolve
        }),
      }),
    })
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [slowXml] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const changeBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Change')!
    await act(async () => {
      changeBtn.click()
    })
    expect(container.textContent).not.toContain('seed.jmx')

    await act(async () => {
      textDeferred.resolve?.('<jmeterTestPlan version="1.2"><hashTree /></jmeterTestPlan>')
      await Promise.resolve()
    })
    await flushPromises()
    expect(container.textContent).not.toContain('slow.xml')
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('rejects JMeter files exceeding 50 MiB before validating or uploading', async () => {
    await act(async () => {
      root.render(<JMeterImport projectId="project-1" />)
    })
    const input = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const hugeJmx = new File(['<jmeterTestPlan/>'], 'huge.jmx', { type: 'application/xml' })
    Object.defineProperty(hugeJmx, 'size', { configurable: true, value: 50 * 1024 * 1024 + 1 })

    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [hugeJmx] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('50.0 MB')
    expect(apiMock.importJMeter).not.toHaveBeenCalled()
    expect(apiMock.validateJMeterImport).not.toHaveBeenCalled()
  })
})
