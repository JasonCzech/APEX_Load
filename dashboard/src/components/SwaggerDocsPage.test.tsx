// @vitest-environment jsdom

import { act, type ComponentProps } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import endpointCatalogRaw from '../../../docs/api-endpoint-catalog.json?raw'
import swaggerYamlFixture from '../../../docs/swagger.yaml?raw'

import { canSaveApiResourceViaBridge, saveApiResourceViaBridge } from '../desktop/desktopFiles'
import { downloadTextFile } from '../utils/fileUtils'
import { loadApiEndpointCatalog, loadSwaggerYaml } from '../apiDocsClient'
import { parseEndpointCatalog } from '../apiEndpointCatalog'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import SwaggerDocsPage from './SwaggerDocsPage'
import { parseSwaggerDocument } from './swaggerDocsParser'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('../apiDocsClient', () => ({
  loadApiEndpointCatalog: vi.fn(),
  loadSwaggerYaml: vi.fn(),
}))

vi.mock('../desktop/desktopFiles', () => ({ canSaveApiResourceViaBridge: vi.fn(), saveApiResourceViaBridge: vi.fn() }))
vi.mock('../utils/fileUtils', () => ({ downloadTextFile: vi.fn() }))

const endpointCatalogFixture = parseEndpointCatalog(endpointCatalogRaw)
const loadApiEndpointCatalogMock = vi.mocked(loadApiEndpointCatalog)
const loadSwaggerYamlMock = vi.mocked(loadSwaggerYaml)

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function accessResources(operationIDs: string[]) {
  return [{
    id: 'test',
    name: 'Test',
    description: 'Test operations',
    operations: operationIDs.map(id => ({ id, label: id, allowed: true })),
  }]
}

function TopbarContributionHarness() {
  const contribution = useActiveTopbarContribution()
  return (
    <div data-testid="topbar-contribution" data-document-title={contribution?.documentTitle || ''}>
      {contribution?.titleNode || contribution?.title}
      {contribution?.controls}
    </div>
  )
}

describe('SwaggerDocsPage', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.history.replaceState(null, '', '/')
    loadApiEndpointCatalogMock.mockReset()
    loadSwaggerYamlMock.mockReset()
    vi.mocked(canSaveApiResourceViaBridge).mockReturnValue(false)
    vi.mocked(saveApiResourceViaBridge).mockReset()
    vi.mocked(downloadTextFile).mockReset()
    loadApiEndpointCatalogMock.mockResolvedValue(endpointCatalogFixture)
    loadSwaggerYamlMock.mockResolvedValue(swaggerYamlFixture)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  async function renderSwaggerDocsPage(props: ComponentProps<typeof SwaggerDocsPage> = {}) {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <SwaggerDocsPage {...props} />
        </TopbarContributionProvider>,
      )
    })
    await act(async () => {})
  }

  function topbarEl() {
    return container.querySelector('[data-testid="topbar-contribution"]')
  }

  function topbarText() {
    return topbarEl()?.textContent || ''
  }



  it('parses operation details from generated OpenAPI YAML', () => {
    const parsed = parseSwaggerDocument(`openapi: 3.0.3
info:
  title: Example API
  description: 'Example API reference.'
  version: 1.2.3
servers:
  - url: http://localhost:8080
paths:
  /api/v1/widgets/{id}:
    get:
      summary: Get Widget
      description: '**Handler:** \`handleGetWidget\`


        **Access Control:** Requires widget viewer'
      operationId: handleGetWidget
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
                payload:
                  type: string
                  format: binary
                metadata:
                  type: object
                  properties:
                    nested:
                      type: string
      responses:
        '200':
          description: Successful operation
          content:
            application/json:
              schema:
                type: object
                properties:
                  result:
                    type: string
      x-roles: Requires widget viewer
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: string
      tags:
        - Widgets
`)

    expect(parsed.title).toBe('Example API')
    expect(parsed.version).toBe('1.2.3')
    expect(parsed.serverUrl).toBe('http://localhost:8080')
    expect(parsed.operations).toHaveLength(1)
    expect(parsed.operations[0]).toMatchObject({
      method: 'GET',
      path: '/api/v1/widgets/{id}',
      category: 'Widgets',
      summary: 'Get Widget',
      operationId: 'handleGetWidget',
      roles: 'Requires widget viewer',
      tags: ['Widgets'],
      parameters: [{ name: 'id', location: 'path', required: true, type: 'string' }],
      requestBody: {
        required: true,
        media: [{
          mediaType: 'application/json',
          schemaType: 'object',
          fields: [
            { name: 'name', type: 'string', format: '' },
            { name: 'payload', type: 'string', format: 'binary' },
            { name: 'metadata', type: 'object', format: '' },
          ],
        }],
      },
      responses: [{ status: '200', description: 'Successful operation' }],
    })
  })

  it('adds broad categories even when an operation has no OpenAPI tags', () => {
    const parsed = parseSwaggerDocument(`openapi: 3.0.3
info:
  title: Example API
  description: |-
    Example API reference.
  version: 1.2.3
servers:
  - url: http://localhost:8080
paths:
  /api/v1/scripts/import/openapi:
    post:
      summary: Import OpenAPI
      operationId: handleImportOpenAPI
      responses:
        "200":
          description: Successful operation
  /api/v1/tests/{id}/start:
    post:
      summary: Start Test
      operationId: handleStartTest
      responses:
        "200":
          description: Successful operation
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: string
  /metrics:
    get:
      summary: Prometheus Metrics
      operationId: getMetrics
      responses:
        "200":
          description: Successful operation
`)

    expect(parsed.description).toBe('Example API reference.')
    expect(parsed.operations.map(operation => operation.category)).toEqual([
      'Script Authoring',
      'Test Execution',
      'Operations & Observability',
    ])
    expect(parsed.operations[1].parameters).toEqual([{ name: 'id', location: 'path', required: true, type: 'string' }])
  })

  it('maps analytics, LLM performance, CI well-known, and generator-gateway path segments cleanly', () => {
    const parsed = parseSwaggerDocument(`openapi: 3.0.3
info:
  title: Example API
  version: 1.0.0
paths:
  /api/v1/analysis/compare:
    post:
      summary: Compare runs
      responses:
        "200":
          description: OK
  /api/v1/llm/capacity-plan:
    post:
      summary: Plan LLM capacity
      responses:
        "200":
          description: OK
  /.well-known/apexload-ci:
    get:
      summary: CI well-known metadata
      responses:
        "200":
          description: OK
  /api/v1/generator-gateway/connect:
    get:
      summary: Generator gateway websocket
      responses:
        "101":
          description: Switching Protocols
  /api/v1/bridge/status:
    get:
      summary: Bridge status
      responses:
        "200":
          description: OK
`)
    expect(parsed.operations.map(op => op.category)).toEqual([
      'Analytics & Root Cause',
      'LLM Performance',
      'CI/CD',
      'Operations & Observability',
      'Recording & Replay',
    ])
  })

  it('renders a searchable API list with endpoint details', async () => {
    await renderSwaggerDocsPage()

    expect(container.textContent).toContain('API Reference (OpenAPI)')
    expect(topbarText()).toContain('Help & documentation')
    expect(topbarText()).toContain('API & Automation')
    expect(topbarText()).not.toContain('Repo Guide')
    expect(container.querySelector('nav[aria-label="Help areas"] a[aria-current="page"]')?.textContent).toBe('API & Automation')
    expect(container.textContent).toContain('APEX Load API')
    expect(container.textContent).toContain('API Reference')
    expect(container.textContent).toContain('Categories')
    expect(container.textContent).toContain('Script Authoring')
    expect(container.textContent).toContain('Test Execution')
    expect(container.textContent).toContain('System & Distribution')
    expect(container.textContent).toContain('Create Domain')
    expect(container.textContent).toContain('/api/v1/domains')
    expect(container.textContent).toContain('Not in my access')
    expect(container.textContent).toContain('Public')
    expect(container.textContent).toContain('Conditional auth')

    const firstDetails = container.querySelector('.swagger-operation-card') as HTMLDetailsElement | null
    expect(firstDetails).toBeTruthy()
    await act(async () => {
      expect(firstDetails).toBeTruthy()
      if (!firstDetails) return
      firstDetails.open = true
      firstDetails.dispatchEvent(new Event('toggle', { bubbles: true }))
    })
    expect(container.textContent).toContain('Operation ID')
    expect(container.textContent).toContain('Access control')
    expect(container.textContent).toContain('OpenAPI tags')

    const ciRunSummary = Array.from(container.querySelectorAll('.swagger-operation-card summary'))
      .find(summary => summary.textContent?.includes('/api/v1/ci/runs') && summary.textContent?.includes('POST'))
    expect(ciRunSummary).toBeDefined()
    await act(async () => {
      const details = ciRunSummary?.closest('details') as HTMLDetailsElement | null
      expect(details).toBeTruthy()
      if (!details) return
      details.open = true
      details.dispatchEvent(new Event('toggle', { bubbles: true }))
    })
    expect(container.textContent).toContain('Request body (required)')
    expect(container.textContent).toContain('project_id')

    const categorySelect = container.querySelector('.swagger-docs-controls select') as HTMLSelectElement | null
    expect(categorySelect).toBeTruthy()
    expect(Array.from(categorySelect?.options || []).map(option => option.textContent)).toContain('Script Authoring')
    expect(Array.from(container.querySelectorAll('.swagger-docs-tag-group h4')).map(heading => heading.textContent)).not.toContain('Other')

    const searchInput = container.querySelector('input[placeholder^="Search method"]') as HTMLInputElement | null
    expect(searchInput).toBeTruthy()
    await act(async () => {
      expect(searchInput).toBeTruthy()
      if (!searchInput) return
      setInputValue(searchInput, 'health')
    })

    expect(container.textContent).toContain('/api/v1/system/health')
    expect(container.textContent).not.toContain('Create Domain')

    await act(async () => {
      expect(categorySelect).toBeTruthy()
      if (!categorySelect) return
      setInputValue(searchInput as HTMLInputElement, '')
      categorySelect.value = 'Test Execution'
      categorySelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('/api/v1/tests')
    expect(container.textContent).not.toContain('/api/v1/scripts/import/openapi')

    const authLink = Array.from(container.querySelectorAll('a')).find(link => link.getAttribute('href') === '#/docs?guide=general&article=authentication')
    expect(authLink?.textContent, Array.from(container.querySelectorAll('a')).map(a => a.getAttribute('href')).join(' | ')).toBe('API authentication')

    // Exercise the entire generated catalog and its filters without making
    // concurrent full-suite scheduling part of the rendering contract.
  }, 30_000)

  it('shows catalog-backed access badges and filters to current access on demand', async () => {
    await renderSwaggerDocsPage({ effectiveAccessResources: accessResources(['view_scripts']) })

    expect(container.textContent).toContain('My access')
    expect(container.textContent).toContain('Not in my access')

    const accessCheckbox = container.querySelector('.swagger-docs-access-filter input[type="checkbox"]') as HTMLInputElement | null
    expect(accessCheckbox).toBeTruthy()
    await act(async () => {
      expect(accessCheckbox).toBeTruthy()
      if (!accessCheckbox) return
      accessCheckbox.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const codeValues = Array.from(container.querySelectorAll('.swagger-operation-card summary code')).map(code => code.textContent || '')
    expect(codeValues).toContain('/api/v1/scripts')
    expect(codeValues).toContain('/api/v1/system/health')
    expect(codeValues).not.toContain('/api/v1/projects')
    const scriptRows = Array.from(container.querySelectorAll('.swagger-operation-card summary')).map(summary => summary.textContent || '')
    expect(scriptRows.some(row => row.includes('GET') && row.includes('/api/v1/scripts'))).toBe(true)
    expect(scriptRows.some(row => row.includes('POST') && row.includes('/api/v1/scripts') && row.includes('Create Script'))).toBe(false)
  }, 10_000)

  it('streams the full generated OpenAPI document through the native bridge beyond the blob-save limit', async () => {
    expect(new Blob([swaggerYamlFixture]).size).toBeGreaterThan(16 * 1024 * 1024)
    vi.mocked(canSaveApiResourceViaBridge).mockReturnValue(true)
    vi.mocked(saveApiResourceViaBridge).mockResolvedValue('saved')
    await renderSwaggerDocsPage()
    const button = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Download OpenAPI')!
    await act(async () => button.click())
    expect(saveApiResourceViaBridge).toHaveBeenCalledWith('/api/v1/docs/swagger.yaml', 'apexload-openapi.yaml')
    expect(downloadTextFile).not.toHaveBeenCalled()
    expect(container.textContent).toContain('OpenAPI document saved.')
    vi.mocked(saveApiResourceViaBridge).mockResolvedValueOnce('cancelled')
    await act(async () => button.click())
    expect(container.textContent).toContain('Download cancelled.')
    vi.mocked(saveApiResourceViaBridge).mockRejectedValueOnce(new Error('Disk full'))
    await act(async () => button.click())
    expect(container.textContent).toContain('Disk full')
    expect(downloadTextFile).not.toHaveBeenCalled()
  })

  it('downloads the authenticated in-memory spec in browsers', async () => {
    vi.mocked(downloadTextFile).mockResolvedValue('browser_started')
    await renderSwaggerDocsPage()
    const button = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Download OpenAPI')!
    await act(async () => button.click())
    expect(downloadTextFile).toHaveBeenCalledWith(swaggerYamlFixture, 'apexload-openapi.yaml', 'application/yaml')
    expect(container.textContent).toContain('OpenAPI download started.')
  })

  it('shows a controller docs error when the OpenAPI document cannot be loaded', async () => {
    loadSwaggerYamlMock.mockRejectedValueOnce(new Error('swagger route unavailable'))

    await renderSwaggerDocsPage()

    expect(container.textContent).toContain('API docs unavailable')
    expect(container.textContent).toContain('swagger route unavailable')
    expect(container.querySelector('.swagger-docs-results')).toBeNull()
    expect(container.querySelector('.swagger-docs-controls')).toBeNull()
  })

  it('links API workflow examples directly, isolates live status, and sets an API-specific documentTitle', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    const duplicateLineSpec = `openapi: 3.0.3
info:
  title: APEX Load API
  version: 1.0.0
paths:
  /api/v1/analysis/compare:
    post:
      summary: Compare runs
      description: |-
        Repeated line
        Repeated line
      operationId: compareRuns
      responses:
        "200":
          description: OK
`
    loadSwaggerYamlMock.mockResolvedValueOnce(duplicateLineSpec)
    try {
      await renderSwaggerDocsPage()

      expect(topbarEl()?.getAttribute('data-document-title')).toBe('API Reference (OpenAPI) — Help & documentation')
      const workflowLink = Array.from(container.querySelectorAll('a')).find(link => link.textContent === 'API workflow examples')
      expect(workflowLink?.getAttribute('href')).toBe('#/docs?guide=general&article=api-workflows')

      const results = container.querySelector('.swagger-docs-results')
      expect(results?.hasAttribute('aria-live')).toBe(false)
      expect(results?.querySelector('[role="status"]')?.textContent).toBe('1 endpoint shown.')

      const summary = container.querySelector('.swagger-operation-card summary') as HTMLElement
      await act(async () => summary.click())
      expect(container.textContent).toContain('Repeated line')
      expect(Array.from(container.querySelectorAll('.swagger-operation-detail dl > div')).find(div => div.querySelector('dt')?.textContent === 'Category')?.querySelector('dd')?.textContent).toBe('Analytics & Root Cause')
      expect(consoleError).not.toHaveBeenCalledWith(expect.stringContaining('same key'), expect.anything())
    } finally {
      consoleError.mockRestore()
    }
  })

  it('resets active category filter when an incoming #/swagger?search= hash navigates cleanly', async () => {
    await renderSwaggerDocsPage()
    const categorySelect = container.querySelector('.swagger-docs-controls select') as HTMLSelectElement
    await act(async () => {
      categorySelect.value = 'Test Execution'
      categorySelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).not.toContain('/api/v1/system/health')

    await act(async () => {
      window.location.hash = '#/swagger?search=/api/v1/system/health'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    expect(categorySelect.value).toBe('all')
    expect(container.textContent).toContain('/api/v1/system/health')
  })

  it('preserves Swagger search, category filter, and scroll position across workspace scope canonicalization', async () => {
    const mainContent = document.createElement('div')
    mainContent.className = 'main-content'
    const scrollToSpy = vi.fn()
    Object.assign(mainContent, { scrollTo: scrollToSpy })
    document.body.appendChild(mainContent)
    try {
      window.location.hash = '#/swagger?projectId=p1'
      await renderSwaggerDocsPage()
      scrollToSpy.mockClear()
      const searchInput = container.querySelector('input[placeholder^="Search method"]') as HTMLInputElement
      const categorySelect = container.querySelector('.swagger-docs-controls select') as HTMLSelectElement
      await act(async () => {
        setInputValue(searchInput, '/api/v1/tests')
        categorySelect.value = 'Test Execution'
        categorySelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(searchInput.value).toBe('/api/v1/tests')
      expect(categorySelect.value).toBe('Test Execution')
      expect(window.location.hash).toBe('#/swagger?search=%2Fapi%2Fv1%2Ftests&category=Test+Execution&projectId=p1')
      expect(scrollToSpy).not.toHaveBeenCalled()

      await act(async () => {
        window.location.hash = '#/swagger?search=%2Fapi%2Fv1%2Ftests&category=Test+Execution&projectId=p1&applicationId=app1&releaseId=rel1'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      expect(searchInput.value).toBe('/api/v1/tests')
      expect(categorySelect.value).toBe('Test Execution')
      expect(scrollToSpy).not.toHaveBeenCalled()

      await act(async () => {
        window.location.hash = '#/swagger?search=%2Fapi%2Fv1%2Ftests&category=Test+Execution&projectId=p1&applicationId=app2&releaseId=rel2'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      expect(searchInput.value).toBe('/api/v1/tests')
      expect(categorySelect.value).toBe('Test Execution')
      expect(scrollToSpy).not.toHaveBeenCalled()

      await act(async () => {
        window.location.hash = '#/swagger?search=/api/v1/system/health&projectId=p1&applicationId=app2'
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      })
      expect(categorySelect.value).toBe('all')
      expect(searchInput.value).toBe('/api/v1/system/health')
      expect(scrollToSpy).toHaveBeenCalledWith({ top: 0, behavior: 'instant' })
    } finally {
      mainContent.remove()
    }
  })

  it('supports method pills, URL filter sync, Clear filters, Expand visible/Collapse all, collapsed Help search, and HelpRightRail category jumps', async () => {
    window.localStorage.removeItem('apexload.help.rightRailCollapsed')
    window.localStorage.removeItem('apexload.help.rightRailTab')
    await import('./HelpRightRail')
    const onReplaceRoute = vi.fn()
    await renderSwaggerDocsPage({
      onReplaceRoute,
      effectiveAccessResources: accessResources(['view_scripts']),
    })

    // Global Help search starts collapsed on #/swagger and toggles cleanly
    expect(container.querySelector('#help-search')).toBeNull()
    const toggleHelpSearchBtn = container.querySelector<HTMLButtonElement>('.help-search-disclosure button')!
    expect(toggleHelpSearchBtn.getAttribute('aria-expanded')).toBe('false')
    await act(async () => { toggleHelpSearchBtn.click() })
    expect(toggleHelpSearchBtn.getAttribute('aria-expanded')).toBe('true')
    expect(container.querySelector('#help-search')).not.toBeNull()
    await act(async () => { toggleHelpSearchBtn.click() })
    expect(container.querySelector('#help-search')).toBeNull()

    // Method pills + expand guard when > 50 routes match
    const expandBtn = () => container.querySelector<HTMLButtonElement>('.swagger-toolbar-actions button[aria-expanded]')!
    expect(expandBtn().disabled).toBe(true)
    expect(container.textContent).toContain('Narrow to 50 or fewer routes to expand all.')

    const postPill = Array.from(container.querySelectorAll<HTMLButtonElement>('.swagger-method-pill')).find(b => b.textContent === 'POST')!
    await act(async () => { postPill.click() })
    expect(postPill.getAttribute('aria-pressed')).toBe('true')
    expect(onReplaceRoute).toHaveBeenLastCalledWith('#/swagger?method=POST')

    // Select category via HelpRightRail and expand visible <= 50
    const railCategoryBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('[data-testid="help-right-rail"] .help-rail-category-btn'))
      .find(b => b.textContent?.includes('Analytics & Root Cause'))!
    await act(async () => { railCategoryBtn.click() })
    expect(onReplaceRoute).toHaveBeenLastCalledWith('#/swagger?category=Analytics+%26+Root+Cause&method=POST')

    const cards = () => Array.from(container.querySelectorAll<HTMLDetailsElement>('.swagger-operation-card'))
    expect(cards().length).toBeGreaterThan(0)
    expect(cards().length).toBeLessThanOrEqual(50)
    await act(async () => { expandBtn().click() })
    expect(cards().every(card => card.open)).toBe(true)
    expect(expandBtn().textContent).toBe('Collapse all')
    await act(async () => { expandBtn().click() })
    expect(cards().every(card => !card.open)).toBe(true)

    const clearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.swagger-toolbar-actions button'))
      .find(b => b.textContent === 'Clear filters')!
    await act(async () => { clearBtn.click() })
    expect(onReplaceRoute).toHaveBeenLastCalledWith('#/swagger')
  }, 15_000)

  it('truncates oversized search filters consistently and clears stale pending route keys on immediate revert', async () => {
    const onReplaceRoute = vi.fn()
    await renderSwaggerDocsPage({
      onReplaceRoute,
      effectiveAccessResources: accessResources(['view_scripts']),
    })

    const searchInput = container.querySelector('input[placeholder^="Search method"]') as HTMLInputElement
    const oversized = 'x'.repeat(260)
    await act(async () => {
      setInputValue(searchInput, oversized)
    })
    expect(searchInput.value).toHaveLength(240)
    expect(onReplaceRoute).toHaveBeenLastCalledWith(`#/swagger?search=${'x'.repeat(240)}`)

    // Reverting to the committed route before the parent updates location.hash must clear queued local keys
    // so a subsequent external hash navigation to that intermediate route still applies.
    window.location.hash = '#/swagger'
    await renderSwaggerDocsPage({
      onReplaceRoute,
      effectiveAccessResources: accessResources(['view_scripts']),
    })
    const freshInput = container.querySelector('input[placeholder^="Search method"]') as HTMLInputElement
    await act(async () => {
      setInputValue(freshInput, 'tests')
    })
    const clearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.swagger-toolbar-actions button'))
      .find(b => b.textContent === 'Clear filters')!
    await act(async () => { clearBtn.click() })
    expect(freshInput.value).toBe('')

    await act(async () => {
      window.location.hash = '#/swagger?search=tests'
      window.dispatchEvent(new HashChangeEvent('hashchange'))
    })
    expect(freshInput.value).toBe('tests')

    // Access heading and checkbox label are decoupled for exact accessible naming, and controls have htmlFor/id links
    const checkboxLabel = container.querySelector<HTMLLabelElement>('label.swagger-docs-checkbox')!
    const checkboxInput = checkboxLabel.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    expect(checkboxLabel.textContent?.trim()).toBe('My access only')
    expect(checkboxInput.id).toBeTruthy()
    expect(checkboxLabel.htmlFor).toBe(checkboxInput.id)
    const selectControl = container.querySelector<HTMLSelectElement>('.swagger-docs-controls select')!
    expect(selectControl.id).toBeTruthy()
    expect(selectControl.closest('label')?.htmlFor).toBe(selectControl.id)
  }, 15_000)
})
