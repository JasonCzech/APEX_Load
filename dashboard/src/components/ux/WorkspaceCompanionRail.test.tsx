// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import WorkspaceCompanionRail, { type WorkspaceHelpTopic } from './WorkspaceCompanionRail'
import {
  resolveHelpTopicFromEventTarget,
  useWorkspaceCompanionRailState,
} from './workspaceCompanionRailState'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const DEFAULT_TOPIC: WorkspaceHelpTopic = {
  id: 'overview',
  eyebrow: 'Script library',
  title: 'Reusable scripts',
  summary: 'Manage project scripts here.',
  points: ['Single-click selects a row into Details.'],
  relatedLinks: [
    { label: 'Public guide', href: '#/docs?article=authoring', allowed: true },
    { label: 'Admin only', href: '#/settings?setting=platform', allowed: false },
  ],
  docsHref: '#/docs?guide=user-guide&article=authoring',
}

const FILTER_TOPIC: WorkspaceHelpTopic = {
  id: 'filter',
  eyebrow: 'Toolbar filter',
  title: 'Folder filter',
  summary: 'Narrow scripts by hierarchical folder.',
}

function Harness() {
  const rail = useWorkspaceCompanionRailState('apexload.testCompanion')
  const [selected, setSelected] = useState('')
  const [topic, setTopic] = useState<WorkspaceHelpTopic | null>(null)
  return (
    <div>
      <button type="button" onClick={() => { setSelected('Checkout'); rail.openDetails() }}>Select Checkout</button>
      <button type="button" data-help-topic="folder" onClick={() => { setTopic(FILTER_TOPIC); rail.openHelp() }}>Help Folder</button>
      <WorkspaceCompanionRail
        storagePrefix="apexload.testCompanion"
        ariaLabel="Catalog companion"
        detailsSlot={selected ? <div>Inspecting {selected}</div> : null}
        detailsFocusTrigger={rail.detailsFocusTrigger}
        helpFocusTrigger={rail.helpFocusTrigger}
        collapsed={rail.collapsed}
        onToggleCollapsed={rail.toggleCollapsed}
        defaultHelpTopic={DEFAULT_TOPIC}
        activeHelpTopic={topic}
        onClearHelpTopic={() => setTopic(null)}
        currentHash="#/scripts?projectId=p-1&applicationId=app-2"
      />
    </div>
  )
}

describe('WorkspaceCompanionRail', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    window.localStorage.clear()
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
    vi.restoreAllMocks()
  })

  it('switches between Details and Contextual help, expands when collapsed, and filters links with scope', async () => {
    await act(async () => {
      root.render(<Harness />)
    })

    const rail = () => host.querySelector('[data-testid="workspace-companion-rail"]')!
    expect(rail().textContent).toContain('No item selected')

    const helpTab = Array.from(rail().querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent === 'Contextual help')!
    await act(async () => { helpTab.click() })
    expect(helpTab.getAttribute('aria-selected')).toBe('true')
    expect(rail().textContent).toContain('Reusable scripts')
    expect(rail().textContent).toContain('Public guide')
    expect(rail().textContent).not.toContain('Admin only')

    const docsLink = Array.from(rail().querySelectorAll('a')).find(a => a.textContent === 'Open documentation')
    expect(docsLink?.getAttribute('href')).toContain('projectId=p-1')
    expect(docsLink?.getAttribute('href')).toContain('applicationId=app-2')

    // Collapse rail, then trigger openDetails -> expands and switches to Details tab.
    const collapseBtn = rail().querySelector<HTMLButtonElement>('button[aria-expanded="true"]')!
    await act(async () => { collapseBtn.click() })
    expect(host.querySelector('[data-testid="workspace-companion-rail"]')).toBeNull()

    const selectBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent === 'Select Checkout')!
    await act(async () => { selectBtn.click() })
    expect(host.querySelector('[data-testid="workspace-companion-rail-details"]')?.textContent).toContain('Inspecting Checkout')
    expect(window.localStorage.getItem('apexload.testCompanion.rightRailCollapsed')).toBe('false')
    expect(window.localStorage.getItem('apexload.testCompanion.rightRailTab')).toBe('details')

    // Open Contextual help topic and clear back to overview guide.
    const helpTriggerBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent === 'Help Folder')!
    expect(resolveHelpTopicFromEventTarget(helpTriggerBtn)).toEqual({ key: 'folder' })
    await act(async () => { helpTriggerBtn.click() })
    expect(host.querySelector('[data-testid="workspace-companion-rail-help"]')?.textContent).toContain('Folder filter')

    const clearBtn = Array.from(host.querySelectorAll('button')).find(btn => btn.textContent === 'Show overview guide')!
    await act(async () => { clearBtn.click() })
    expect(host.querySelector('[data-testid="workspace-companion-rail-help"]')?.textContent).toContain('Reusable scripts')
  })

  it('notifies controlled onTabChange from focus triggers in an effect without render-phase setState warnings', async () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    function ControlledHarness() {
      const rail = useWorkspaceCompanionRailState('apexload.testControlled')
      const [tab, setTab] = useState<'details' | 'help'>('help')
      return (
        <div>
          <button type="button" onClick={rail.openDetails}>Focus details</button>
          <button type="button" onClick={rail.openHelp}>Focus help</button>
          <WorkspaceCompanionRail
            storagePrefix="apexload.testControlled"
            ariaLabel="Controlled companion"
            activeTab={tab}
            onTabChange={next => setTab(next as 'details' | 'help')}
            detailsSlot={<div>Row detail</div>}
            detailsFocusTrigger={rail.detailsFocusTrigger}
            helpFocusTrigger={rail.helpFocusTrigger}
            collapsed={rail.collapsed}
            onToggleCollapsed={rail.toggleCollapsed}
            defaultHelpTopic={DEFAULT_TOPIC}
          />
        </div>
      )
    }

    await act(async () => { root.render(<ControlledHarness />) })
    const detailsTab = () => Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent === 'Details')!
    const helpTab = () => Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent === 'Contextual help')!
    expect(helpTab().getAttribute('aria-selected')).toBe('true')

    await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Focus details')!.click() })
    expect(detailsTab().getAttribute('aria-selected')).toBe('true')

    await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Focus help')!.click() })
    expect(helpTab().getAttribute('aria-selected')).toBe('true')
    expect(errorSpy).not.toHaveBeenCalled()

    // Uncontrolled rail with an onTabChange spy also receives post-commit notifications.
    const uncontrolledSpy = vi.fn()
    function UncontrolledSpyHarness() {
      const rail = useWorkspaceCompanionRailState('apexload.testUncontrolledSpy')
      return (
        <div>
          <button type="button" onClick={rail.openDetails}>Open details</button>
          <WorkspaceCompanionRail
            storagePrefix="apexload.testUncontrolledSpy"
            ariaLabel="Uncontrolled spy companion"
            defaultTab="help"
            onTabChange={uncontrolledSpy}
            detailsSlot={<div>Detail item</div>}
            detailsFocusTrigger={rail.detailsFocusTrigger}
            helpFocusTrigger={rail.helpFocusTrigger}
            collapsed={rail.collapsed}
            onToggleCollapsed={rail.toggleCollapsed}
            defaultHelpTopic={DEFAULT_TOPIC}
          />
        </div>
      )
    }

    await act(async () => { root.render(<UncontrolledSpyHarness />) })
    await act(async () => { Array.from(host.querySelectorAll('button')).find(b => b.textContent === 'Open details')!.click() })
    expect(uncontrolledSpy).toHaveBeenCalledWith('details')
    expect(errorSpy).not.toHaveBeenCalled()
  })
})
