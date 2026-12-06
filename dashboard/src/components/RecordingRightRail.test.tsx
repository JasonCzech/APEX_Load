// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { articleForSection, helpArticles, loadHelpSource } from '../helpContent'
import RecordingHelpPopover from './RecordingHelpPopover'
import RecordingRightRail, {
  RECORDING_RIGHT_RAIL_COLLAPSED_KEY,
  RECORDING_RIGHT_RAIL_TAB_KEY,
  type RecordingRightRailProps,
} from './RecordingRightRail'
import {
  getRecordingStageHelp,
  RECORDING_FIELD_HELP,
  RECORDING_HELP_DOCS_LINKS,
  type RecordingStage,
} from './recordingHelpCatalog'
import type { SelectedRecordingStepSummary } from './BrowserRecorderControlPanel'
import type { RecordingProfile } from '../types/recordingProfiles'
import type { RecorderRequestRecord as RecordedRequest } from '../hooks/api/useRecorderApi'

function parseDocsHash(href: string): { guide: string; article: string; section?: string } {
  const query = href.split('?')[1] ?? ''
  const params = new URLSearchParams(query)
  return {
    guide: params.get('guide') ?? '',
    article: params.get('article') ?? '',
    section: params.get('section') ?? undefined,
  }
}

function makeProps(overrides: Partial<RecordingRightRailProps> = {}): RecordingRightRailProps {
  return {
    recordingMode: 'browser',
    stage: 'setup',
    detailsItem: null,
    selectedHelpField: null,
    onClearHelpField: vi.fn(),
    detailsFocusTrigger: 0,
    helpFocusTrigger: 0,
    collapsed: false,
    onToggleCollapsed: vi.fn(),
    recordingProfile: null,
    profileIncludeHosts: [],
    profileExcludeHosts: [],
    formIncludeHosts: [],
    formExcludeHosts: [],
    browserAlsoCreateHTTP: false,
    browserHTTPScriptLevel: 'url',
    scrubSensitive: false,
    captureCookies: false,
    browserDisableQUIC: false,
    targetFolderName: 'Project root',
    ...overrides,
  }
}

describe('RecordingRightRail', () => {
  let container: HTMLDivElement
  let root: Root | null = null

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
  })

  afterEach(async () => {
    await act(async () => {
      root?.unmount()
    })
    root = null
    container.remove()
    vi.restoreAllMocks()
  })

  async function renderRail(props: RecordingRightRailProps) {
    if (!root) root = createRoot(container)
    await act(async () => {
      root!.render(<RecordingRightRail {...props} />)
    })
  }

  function clickTab(name: 'Details' | 'Help' | 'Configured') {
    const tab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(button => button.textContent?.includes(name))
    expect(tab, `tab "${name}"`).toBeDefined()
    return act(async () => {
      tab!.click()
    })
  }

  it('defaults to the Help tab, persists tab switches, and supports collapsing and restoring', async () => {
    const onToggleCollapsed = vi.fn()
    await renderRail(makeProps({ onToggleCollapsed }))

    const rail = container.querySelector<HTMLElement>('[data-testid="recording-right-rail"]')
    expect(rail).not.toBeNull()
    const tabLabels = Array.from(rail!.querySelectorAll<HTMLButtonElement>('[role="tab"]')).map(button => button.textContent?.trim())
    expect(tabLabels).toContain('Help')
    expect(tabLabels).not.toContain('Contextual help')
    expect(container.querySelector('[data-testid="recording-panel-help"]')).not.toBeNull()

    await clickTab('Configured')
    expect(window.localStorage.getItem(RECORDING_RIGHT_RAIL_TAB_KEY)).toBe('configured')
    expect(container.querySelector('[data-testid="recording-configured-panel"]')).not.toBeNull()

    await clickTab('Details')
    expect(window.localStorage.getItem(RECORDING_RIGHT_RAIL_TAB_KEY)).toBe('details')
    expect(container.querySelector('[data-testid="recording-panel-details"]')).not.toBeNull()

    const collapseBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Collapse recording companion panel"]')
    expect(collapseBtn).not.toBeNull()
    await act(async () => {
      collapseBtn!.click()
    })
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)

    await renderRail(makeProps({ collapsed: true, onToggleCollapsed }))
    expect(container.querySelector('[data-testid="recording-right-rail"]')).toBeNull()
    expect(container.querySelector('.settings-right-rail-restore')).not.toBeNull()
    const restoreBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Expand recording companion panel"]')
    expect(restoreBtn).not.toBeNull()
    await act(async () => {
      restoreBtn!.click()
    })
    expect(onToggleCollapsed).toHaveBeenCalledTimes(2)
    expect(RECORDING_RIGHT_RAIL_COLLAPSED_KEY).toBe('apexload.recording.rightRailCollapsed')
  })

  it('renders an EmptyState in Details when nothing is selected, then inspects a browser step with masked secrets and candidates', async () => {
    const step: SelectedRecordingStepSummary = {
      seq: 3,
      kind: 'fill',
      actionType: 'fill',
      labelOrTarget: '#password',
      value: 'super-secret-value',
      masked: true,
      url: 'https://app.example.com/login',
      title: 'Sign in',
      section: 'init',
      transaction: 'Login',
      frameSelector: 'iframe[name="auth"]',
      excluded: false,
      candidates: [
        { kind: 'css', value: '#password', confidence: 98, reason: 'Stable id attribute' },
        { kind: 'role', value: 'textbox[name="Password"]', confidence: 88 },
      ],
      verificationStatus: 'warning',
      verificationNote: 'Matched fallback selector after timeout.',
      annotations: [{ kind: 'console.warn', text: 'CSRF token rotated' }],
    }

    await renderRail(makeProps({ detailsFocusTrigger: 0 }))
    await clickTab('Details')
    expect(container.textContent).toContain('No step or request selected')

    await renderRail(makeProps({ detailsItem: { kind: 'step', step }, detailsFocusTrigger: 1 }))
    const detailsPanel = container.querySelector('[data-testid="recording-panel-details"]')!
    expect(detailsPanel.textContent).toContain('Step #3')
    expect(detailsPanel.textContent).toContain('fill')
    expect(detailsPanel.textContent).toContain('#password')
    expect(detailsPanel.textContent).toContain('•••••• (masked)')
    expect(detailsPanel.textContent).not.toContain('super-secret-value')
    expect(detailsPanel.textContent).toContain('Sign in')
    expect(detailsPanel.textContent).toContain('Login')
    expect(detailsPanel.textContent).toContain('iframe[name="auth"]')
    expect(detailsPanel.textContent).toContain('98%')
    expect(detailsPanel.textContent).toContain('Stable id attribute')
    expect(detailsPanel.textContent).toContain('Matched fallback selector after timeout.')
    expect(detailsPanel.textContent).toContain('CSRF token rotated')
  })

  it('inspects a captured proxy request read-only in Details', async () => {
    const request: RecordedRequest = {
      seq: 7,
      method: 'POST',
      url: 'https://api.example.com/v1/checkout?step=confirm',
      host: 'api.example.com',
      path: '/v1/checkout',
      status_code: 201,
      response_time_ms: 42,
      think_time_ms: 1500,
      transaction_name: 'Checkout',
      excluded: true,
      content_type: 'application/json; charset=utf-8',
      note: 'Captured from proxy',
    } as RecordedRequest

    await renderRail(makeProps({
      recordingMode: 'proxy',
      stage: 'review',
      detailsItem: { kind: 'request', request },
      detailsFocusTrigger: 1,
    }))
    const detailsPanel = container.querySelector('[data-testid="recording-panel-details"]')!
    expect(detailsPanel.textContent).toContain('Proxy request')
    expect(detailsPanel.textContent).toContain('#7 · POST 201')
    expect(detailsPanel.textContent).toContain('Excluded')
    expect(detailsPanel.textContent).toContain('https://api.example.com/v1/checkout?step=confirm')
    expect(detailsPanel.textContent).toContain('Checkout')
    expect(detailsPanel.textContent).toContain('Yes (left out of script)')
    expect(detailsPanel.textContent).toContain('1500 ms')
    expect(detailsPanel.textContent).toContain('42 ms')
    expect(detailsPanel.textContent).toContain('Captured from proxy')
  })

  it('switches to Help when helpFocusTrigger increments, shows field guidance without stealing focus outside triggers, and returns to stage overview', async () => {
    const onClearHelpField = vi.fn()
    await renderRail(makeProps({
      selectedHelpField: null,
      helpFocusTrigger: 0,
      onClearHelpField,
    }))
    await clickTab('Details')
    expect(container.querySelector('[data-testid="recording-panel-details"]')).not.toBeNull()

    await renderRail(makeProps({
      selectedHelpField: 'http_script_level',
      helpFocusTrigger: 1,
      onClearHelpField,
    }))
    const fieldHelp = container.querySelector('[data-testid="recording-field-help"]')
    expect(fieldHelp).not.toBeNull()
    expect(fieldHelp!.textContent).toContain('HTTP script level')
    expect(fieldHelp!.textContent).toContain('URL-based')

    const overviewBtn = Array.from(fieldHelp!.querySelectorAll('button'))
      .find(button => button.textContent?.includes('Show stage overview'))
    expect(overviewBtn).toBeDefined()
    await act(async () => {
      overviewBtn!.click()
    })
    expect(onClearHelpField).toHaveBeenCalledTimes(1)
  })

  it('keeps Details/Configured view stable while selecting stage/mode overviews and verifies every Help Center link against bundled articles', async () => {
    const modes: Array<'browser' | 'proxy' | 'device'> = ['browser', 'proxy', 'device']
    const stages: RecordingStage[] = ['setup', 'capture', 'review']
    for (const mode of modes) {
      for (const stage of stages) {
        const overview = getRecordingStageHelp(stage, mode)
        expect(overview.summary.length).toBeGreaterThan(20)
        expect(overview.guidance.length).toBeGreaterThan(20)
        expect(overview.docsLinks.length).toBeGreaterThanOrEqual(1)
      }
    }

    for (const link of RECORDING_HELP_DOCS_LINKS) {
      const { guide, article: articleId, section } = parseDocsHash(link.href)
      const article = helpArticles.find(candidate => candidate.id === articleId && candidate.area === guide)
      expect(article, link.href).toBeDefined()
      if (section) {
        const markdown = await loadHelpSource(article!)
        expect(articleForSection(article!.path, section, markdown), link.href).toBeDefined()
      }
    }

    for (const detail of Object.values(RECORDING_FIELD_HELP)) {
      expect(detail.docsLinks.length).toBeGreaterThan(0)
      for (const link of detail.docsLinks) {
        const { guide, article: articleId } = parseDocsHash(link.href)
        expect(helpArticles.some(candidate => candidate.id === articleId && candidate.area === guide)).toBe(true)
      }
    }
  })

  it('summarizes active Recording Profile, merged host filters, storage state name (never path), and target folder in Configured', async () => {
    const profile: RecordingProfile & { excluded_aura_descriptors?: string[] } = {
      id: 'prof-1',
      name: 'Salesforce Checkout Profile',
      http_script_level: 'html',
      resource_mode: 'in_step',
      scrub_sensitive: true,
      capture_cookies: true,
      include_hosts: ['app.example.com', 'auth.example.com'],
      exclude_hosts: ['analytics.example.com'],
      excluded_aura_descriptors: ['ComponentLogger.saveComponentLogEntries'],
      background_requests: ['/telemetry', '/beacon'],
      correlation: {
        user_rules: [
          { name: 'csrf', type: 'boundary', left: 'csrf=', right: '&' },
        ],
      },
    }

    await renderRail(makeProps({
      recordingMode: 'browser',
      stage: 'setup',
      recordingProfile: profile,
      profileIncludeHosts: ['app.example.com', 'auth.example.com'],
      profileExcludeHosts: ['analytics.example.com'],
      formIncludeHosts: ['app.example.com', 'checkout.example.com'],
      formExcludeHosts: ['ads.example.com'],
      browserAlsoCreateHTTP: true,
      browserHTTPScriptLevel: 'url',
      scrubSensitive: true,
      captureCookies: true,
      browserDisableQUIC: true,
      browserStorageStateName: 'QA admin login',
      targetFolderName: 'Checkout Journeys',
    }))

    await clickTab('Configured')
    const panel = container.querySelector('[data-testid="recording-configured-panel"]')!
    expect(panel.textContent).toContain('Salesforce Checkout Profile')
    expect(panel.textContent).toContain('Checkout Journeys')
    expect(panel.textContent).toContain('app.example.com (profile + form)')
    expect(panel.textContent).toContain('auth.example.com (profile)')
    expect(panel.textContent).toContain('checkout.example.com (form)')
    expect(panel.textContent).toContain('analytics.example.com (profile)')
    expect(panel.textContent).toContain('ads.example.com (form)')
    expect(panel.textContent).toContain('URL-based (HTTP companion)')
    expect(panel.textContent).toContain('In the page step (EXTRARES)')
    expect(panel.textContent).toContain('QA admin login')
    expect(panel.textContent).toContain('On (HTTP/1.1 or HTTP/2)')
    expect(panel.textContent).not.toContain('/path/to/')
  })

  it('shows Scrub sensitive as Off (literal values) when explicitly unchecked against a scrub_sensitive profile', async () => {
    await renderRail(makeProps({
      recordingMode: 'browser',
      stage: 'setup',
      recordingProfile: {
        id: 'prof-scrub',
        name: 'Scrubbing profile',
        scrub_sensitive: true,
      },
      scrubSensitive: false,
    }))

    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(button => button.textContent?.includes('Configured'))!
    expect(configuredTab.textContent).toContain('1')
    await act(async () => {
      configuredTab.click()
    })
    const panel = container.querySelector('[data-testid="recording-configured-panel"]')!
    expect(panel.textContent).toContain('Scrub sensitive')
    expect(panel.textContent).toContain('Off (literal values)')
    expect(panel.textContent).not.toContain('On (from profile)')
    expect(panel.textContent).not.toContain('Record Cookie headers')
    const optionsGroup = Array.from(panel.querySelectorAll('.settings-configured-group'))
      .find(group => group.textContent?.includes('Capture & conversion options'))!
    expect(optionsGroup.querySelector('.settings-right-rail-count')?.textContent).toBe('5')
  })

  it('scopes Record Cookie headers to proxy and device modes instead of browser mode', async () => {
    await renderRail(makeProps({
      recordingMode: 'proxy',
      stage: 'setup',
      captureCookies: true,
      recordingProfile: null,
    }))
    const clickConfigured = async () => {
      const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
        .find(button => button.textContent?.includes('Configured'))!
      await act(async () => {
        configuredTab.click()
      })
      return container.querySelector('[data-testid="recording-configured-panel"]')!
    }

    const proxyPanel = await clickConfigured()
    expect(proxyPanel.textContent).toContain('Record Cookie headers')
    expect(proxyPanel.textContent).toContain('On')
    const proxyGroup = Array.from(proxyPanel.querySelectorAll('.settings-configured-group'))
      .find(group => group.textContent?.includes('Capture & conversion options'))!
    expect(proxyGroup.querySelector('.settings-right-rail-count')?.textContent).toBe('4')

    await renderRail(makeProps({
      recordingMode: 'device',
      stage: 'setup',
      captureCookies: true,
      recordingProfile: {
        id: 'prof-cookie',
        name: 'Device Cookie Profile',
        capture_cookies: true,
      },
    }))
    const deviceFromProfilePanel = await clickConfigured()
    expect(deviceFromProfilePanel.textContent).toContain('Record Cookie headers')
    expect(deviceFromProfilePanel.textContent).toContain('On (from profile)')

    await renderRail(makeProps({
      recordingMode: 'device',
      stage: 'setup',
      captureCookies: false,
      recordingProfile: null,
    }))
    const deviceOffPanel = await clickConfigured()
    expect(deviceOffPanel.textContent).toContain('Off (cookie jar)')

    await renderRail(makeProps({
      recordingMode: 'browser',
      stage: 'setup',
      captureCookies: true,
      recordingProfile: null,
    }))
    const browserPanel = await clickConfigured()
    expect(browserPanel.textContent).not.toContain('Record Cookie headers')
    const browserTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(button => button.textContent?.includes('Configured'))!
    expect(browserTab.textContent).toContain('0')
  })

  it('notifies onSelectHelpField when opening RecordingHelpPopover without stealing focus from the popover dialog', async () => {
    const onSelectHelpField = vi.fn()
    if (!root) root = createRoot(container)
    await act(async () => {
      root!.render(
        <div>
          <RecordingHelpPopover fieldId="disable_quic" onSelectHelpField={onSelectHelpField} />
        </div>,
      )
    })

    const trigger = container.querySelector<HTMLButtonElement>('button[aria-label*="About disable HTTP/3"]')
    expect(trigger).not.toBeNull()
    await act(async () => {
      trigger!.click()
    })
    expect(onSelectHelpField).toHaveBeenCalledWith('disable_quic')
    const popoverDialog = document.querySelector<HTMLElement>('.ux-info-popover-panel')
    expect(popoverDialog).not.toBeNull()
    expect(document.activeElement).toBe(popoverDialog)
  })
})
