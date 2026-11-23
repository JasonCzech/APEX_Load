// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import MonitoringRightRail, {
  MONITORING_RIGHT_RAIL_TAB_KEY,
} from './MonitoringRightRail'
import type { MonitoringConfiguredSummaryInput } from './monitoringConfiguredSummaryModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeSummaryInput(): MonitoringConfiguredSummaryInput {
  return {
    projectId: 'project-1',
    projectName: 'Checkout',
    canManageSystem: true,
    canManageProjects: true,
    connectionState: 'connected',
    health: { status: 'ok', version: '2.0.0', ws_clients: 1, test_count: 0 },
    inventory: {
      execution_mode: 'distributed',
      controller: { id: 'ctrl-1', status: 'healthy', address: ':8080', version: '2.0.0', execution_mode: 'distributed' },
      data_platform: { metadata_store: 'sqlite', archive_backend: 'local', cache_backend: 'memory', metrics_retention: '30d' },
      generators: [],
    },
    readiness: { status: 'ready', generated_at: '2026-11-20T00:00:00Z', checks: [{ name: 'db', status: 'ready', message: 'ok' }] },
    readinessFetchState: 'loaded',
    servicesCount: 1,
    runningServicesCount: 1,
    nativeAnalysisAvailable: false,
    fleetCapacity: null,
    fleetAlerts: [],
    fleetAuditEvents: [],
    fleetConfiguration: null,
    restartEnabled: false,
    apmProfiles: null,
    monitorPacks: null,
    telemetryDiagnostics: [],
    incidentHealth: { label: 'Clear', severity: 'healthy', summary: 'No active breaches.' },
    scheduleHealth: { total: 3, enabled: 2, due: 1, blocked: 0, failed: 0, pending_approval: 0, is_leader: true },
    scheduleHealthForbidden: false,
    runCalendar: null,
    calendarView: 'week',
    calendarFilter: 'all',
    overallLabel: 'All systems operational',
    overallAttention: false,
    childSummaries: {},
  }
}

describe('MonitoringRightRail', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    window.localStorage.clear()
  })

  it('renders category guide by default, switches to card help when selected, and returns via Show category guide', async () => {
    const onClearSelection = vi.fn()
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="telemetry"
          currentHash="#/monitoring?category=telemetry&projectId=project-1"
          hasDetailsTab={false}
          selectedHelpTarget={null}
          onClearSelection={onClearSelection}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={makeSummaryInput()}
        />,
      )
    })

    expect(container.querySelector('[data-testid="monitoring-category-help"]')?.textContent).toContain('Telemetry')
    expect(container.querySelectorAll('[role="tab"]').length).toBe(2)

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="telemetry"
          currentHash="#/monitoring?category=telemetry&projectId=project-1"
          hasDetailsTab={false}
          selectedHelpTarget={{ key: 'collectors' }}
          helpFocusTrigger={1}
          onClearSelection={onClearSelection}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={makeSummaryInput()}
        />,
      )
    })

    const cardHelp = container.querySelector('[data-testid="monitoring-card-help"]')
    expect(cardHelp?.textContent).toContain('Monitoring Collectors')
    const resetBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Show category guide')
    await act(async () => {
      resetBtn?.click()
    })
    expect(onClearSelection).toHaveBeenCalledTimes(1)
  })

  it('supports Details tab on Schedules, Configured filtering, jump callbacks, and collapse toggle', async () => {
    const onJumpToEntry = vi.fn()
    const onToggleCollapsed = vi.fn()

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="schedules"
          hasDetailsTab={true}
          detailsSlot={<div data-testid="custom-event-detail">Nightly Smoke</div>}
          detailsFocusTrigger={1}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={onJumpToEntry}
          collapsed={false}
          onToggleCollapsed={onToggleCollapsed}
          summaryInput={makeSummaryInput()}
        />,
      )
    })

    expect(container.querySelector('[data-testid="custom-event-detail"]')?.textContent).toBe('Nightly Smoke')

    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(b => b.textContent?.startsWith('Configured'))
    await act(async () => {
      configuredTab?.click()
    })
    expect(window.localStorage.getItem(MONITORING_RIGHT_RAIL_TAB_KEY)).toBe('configured')
    expect(container.querySelector('[data-testid="monitoring-configured-panel"]')?.textContent).toContain('Schedules enabled')

    const jumpBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-configured-jump')).find(b => b.textContent === 'Schedules enabled')
    await act(async () => {
      jumpBtn?.click()
    })
    expect(onJumpToEntry).toHaveBeenCalledWith(expect.objectContaining({ categoryId: 'schedules', cardId: 'run-calendar' }))

    const collapseBtn = container.querySelector<HTMLButtonElement>('.ux-panel-toggle')
    await act(async () => {
      collapseBtn?.click()
    })
    expect(onToggleCollapsed).toHaveBeenCalledTimes(1)

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="schedules"
          hasDetailsTab={true}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={onJumpToEntry}
          collapsed={true}
          onToggleCollapsed={onToggleCollapsed}
          summaryInput={makeSummaryInput()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="monitoring-right-rail"]')).toBeNull()
    expect(container.textContent).toContain('Details, help & configured')
    const restoreToggle = container.querySelector<HTMLButtonElement>('.ux-panel-toggle.ux-panel-rail')
    expect(restoreToggle).not.toBeNull()

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="overview"
          hasDetailsTab={false}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={onJumpToEntry}
          collapsed={true}
          onToggleCollapsed={onToggleCollapsed}
          summaryInput={makeSummaryInput()}
        />,
      )
    })
    expect(container.textContent).toContain('Help & configured')
  })

  it('supports TabList arrow/Home/End navigation, falls back from details when hasDetailsTab is false, resets attention filter, and picks matching card chip', async () => {
    window.localStorage.setItem(MONITORING_RIGHT_RAIL_TAB_KEY, 'details')

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="overview"
          hasDetailsTab={false}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={makeSummaryInput()}
        />,
      )
    })

    // Stored 'details' falls back cleanly to 'help' when Details tab is unavailable.
    const tabsNoDetails = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    expect(tabsNoDetails.map(t => t.textContent)).toEqual(['Help', expect.stringContaining('Configured')])
    expect(tabsNoDetails[0].getAttribute('aria-selected')).toBe('true')

    // Enable Details tab and test ArrowRight / Home / End keyboard navigation via TabList
    const attentionInput = makeSummaryInput()
    attentionInput.childSummaries = {
      timeslots: { total: 1, approved: 0, pending: 1, loading: false, error: '', noProject: false },
    }
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="schedules"
          hasDetailsTab={true}
          selectedHelpTarget={{ key: 'monitoring.timeslots' }}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={attentionInput}
        />,
      )
    })

    // Switch to Help tab (helpFocusTrigger bumps it out of Details) and verify multi-entry chip preference
    const tabList = container.querySelector<HTMLElement>('[role="tablist"]')!
    const tabsWithDetails = Array.from(tabList.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
    await act(async () => {
      tabsWithDetails[1].click()
    })

    // Multi-entry card chip prefers matching key/attention entry ('0 approved · 1 pending (1 total)')
    expect(container.querySelector('[data-testid="monitoring-card-help"]')?.textContent).toContain('0 approved · 1 pending (1 total)')

    tabsWithDetails[0].focus()
    await act(async () => {
      tabsWithDetails[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabsWithDetails[1])
    await act(async () => {
      tabsWithDetails[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabsWithDetails[2])
    await act(async () => {
      tabsWithDetails[2].dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(document.activeElement).toBe(tabsWithDetails[0])

    // Filter to Attention, then re-render with 0 attention items -> auto-resets back to All
    await act(async () => {
      tabsWithDetails[2].click()
    })
    const attentionBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('Attention ('))
    expect(attentionBtn).toBeDefined()
    await act(async () => {
      attentionBtn?.click()
    })
    expect(attentionBtn?.getAttribute('aria-pressed')).toBe('true')

    const healthyInput = makeSummaryInput()
    healthyInput.scheduleHealth = { total: 2, enabled: 2, due: 0, blocked: 0, failed: 0, pending_approval: 0, is_leader: true, sweeps: { scenario: { last_sweep_at: new Date().toISOString() } } }
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="schedules"
          hasDetailsTab={true}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={healthyInput}
        />,
      )
    })
    const allBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('All items'))
    expect(allBtn?.getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelectorAll('.settings-configured-jump').length).toBeGreaterThan(1)
    // Verify filter stays reset even when attention items return
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="schedules"
          hasDetailsTab={true}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={attentionInput}
        />,
      )
    })
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.startsWith('All items'))?.getAttribute('aria-pressed')).toBe('true')
  })

  it('gates Related settings links by system and project management permissions', async () => {
    // Plain operator without manage_system or manage_projects sees no gated settings links
    const viewerSummary = { ...makeSummaryInput(), canManageSystem: false, canManageProjects: false }
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="overview"
          hasDetailsTab={false}
          helpFocusTrigger={1}
          selectedHelpTarget={null}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={viewerSummary}
        />,
      )
    })
    expect(container.querySelector('[data-testid="monitoring-category-help"]')?.textContent).not.toContain('Related settings')
    expect(container.querySelector('[href*="?setting=platform"]')).toBeNull()

    // Project manager without system admin sees project-scoped settings on Run monitor sources,
    // while deployment-scoped settings on Telemetry Diagnostics stay hidden.
    const projectAdminSummary = { ...makeSummaryInput(), canManageSystem: false, canManageProjects: true }
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="telemetry"
          hasDetailsTab={false}
          helpFocusTrigger={2}
          selectedHelpTarget={{ key: 'run-monitor-sources' }}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={projectAdminSummary}
        />,
      )
    })
    expect(container.querySelector('[data-testid="monitoring-card-help"]')?.textContent).toContain('Prometheus test monitoring settings')

    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="telemetry"
          hasDetailsTab={false}
          helpFocusTrigger={3}
          selectedHelpTarget={{ key: 'telemetry-diagnostics' }}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={projectAdminSummary}
        />,
      )
    })
    expect(container.querySelector('[data-testid="monitoring-card-help"]')?.textContent).not.toContain('Related settings')
    expect(container.querySelector('[href*="?setting=prometheus&"], [href$="?setting=prometheus"]')).toBeNull()
  })

  it('keeps Readiness & Services status chip isolated from cross-system alerts-overall advisories', async () => {
    const summaryWithOtherAdvisory = {
      ...makeSummaryInput(),
      overallLabel: '1 advisory warning',
      overallAttention: true,
    }
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="overview"
          hasDetailsTab={false}
          helpFocusTrigger={1}
          selectedHelpTarget={{ key: 'production-readiness' }}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={summaryWithOtherAdvisory}
        />,
      )
    })

    const cardHelpText = container.querySelector('[data-testid="monitoring-card-help"]')?.textContent ?? ''
    expect(cardHelpText).toContain('ready (1/1 ready)')
    expect(cardHelpText).not.toContain('1 advisory warning')

    // Selecting production-readiness highlights ctrl-readiness/ctrl-services in Configured without selecting alerts-overall
    const configuredTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(b => b.textContent?.startsWith('Configured'))
    await act(async () => {
      configuredTab?.click()
    })
    expect(container.querySelector('[data-monitoring-entry="ctrl-readiness"]')?.classList.contains('selected')).toBe(true)
    expect(container.querySelector('[data-monitoring-entry="ctrl-services"]')?.classList.contains('selected')).toBe(true)
    expect(container.querySelector('[data-monitoring-entry="alerts-overall"]')?.classList.contains('selected')).toBe(false)
  })

  it('does not attach unrelated Control Plane status chips to monitoring.refresh Help card', async () => {
    await act(async () => {
      root.render(
        <MonitoringRightRail
          activeCategoryId="overview"
          hasDetailsTab={false}
          helpFocusTrigger={1}
          selectedHelpTarget={{ key: 'monitoring.refresh' }}
          onClearSelection={vi.fn()}
          onJumpToEntry={vi.fn()}
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          summaryInput={makeSummaryInput()}
        />,
      )
    })

    const badgesText = container.querySelector('.settings-companion-badges')?.textContent ?? ''
    expect(container.querySelector('[data-testid="monitoring-card-help"]')?.textContent).toContain('Manual Refresh')
    expect(badgesText).toBe('Active monitoring category')
  })
})
