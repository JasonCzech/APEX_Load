// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import ScriptOutlineTree, { type OutlineDebug, type OutlineMultiSelect, type ScriptOutlineSelection } from './ScriptOutlineTree'
import { buildScriptPhaseActionRows, type DebugRailRenderRow } from './scriptEditorWorkbench'
import { buildOutlineModel, isHttpOutlineAction } from './scriptOutlineModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

type Raw = Record<string, unknown>
const step = (name: string): Raw => ({ name, type: 'request', method: 'GET', target: `/${name}` })
const marker = (role: 'start' | 'end', name: string): Raw => ({ name: `${role} ${name}`, type: 'source_transaction', params: { function: `lr_${role}_transaction`, args: [name] } })
const SCRIPT = {
  name: 'tree', protocol: 'http',
  actions: [step('home'), step('login'), marker('start', 'Browse'), step('list'), marker('end', 'Browse'), step('logout')],
} as unknown as ScriptDefinition
const MODEL = buildOutlineModel(buildScriptPhaseActionRows(SCRIPT))

interface Spies {
  onSelect: (item: DebugRailRenderRow, options?: { fromMenu?: boolean }) => void
  onContextMenu: OutlineMultiSelect['onContextMenu']
  onWrap: OutlineMultiSelect['onWrap']
}

function Harness({ spies, debug, wrapUnavailable = '' }: { spies: Spies; debug?: OutlineDebug; wrapUnavailable?: string }) {
  const [keys, setKeys] = useState<Set<string>>(new Set())
  const [selection, setSelection] = useState<ScriptOutlineSelection | null>(null)
  return (
    <>
      <output data-testid="keys">{[...keys].join(',')}</output>
      {/* A selection made elsewhere (Problems, the action list). */}
      <button type="button" data-testid="select-logout" onClick={() => setSelection({ phase: 'action', actionIndex: 5 })}>elsewhere</button>
      <ScriptOutlineTree
        model={MODEL}
        resetKey="tree"
        query=""
        expandedContainers={new Set()}
        onToggleContainer={() => undefined}
        selection={selection}
        onSelect={(item, options) => { spies.onSelect(item, options); setSelection({ phase: item.row.phase, actionIndex: item.row.actionIndex }) }}
        hasBreakpoint={() => false}
        hasIssue={() => false}
        showMarkers={false}
        onShowMarkersChange={() => undefined}
        debug={debug}
        multiSelect={{
          keys,
          onChange: next => setKeys(new Set(next)),
          onContextMenu: spies.onContextMenu,
          onWrap: spies.onWrap,
          wrapUnavailable,
        }}
      />
    </>
  )
}

const rowNamed = (label: string) => Array.from(document.querySelectorAll<HTMLElement>('[role="treeitem"]')).find(row => row.getAttribute('aria-label')?.startsWith(`${label} `) || row.getAttribute('aria-label') === label)!
const selectedKeys = () => document.querySelector('[data-testid="keys"]')!.textContent
const click = (row: HTMLElement, init: MouseEventInit = {}) => act(() => { row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...init })) })
const key = (row: HTMLElement, name: string, init: KeyboardEventInit = {}) => act(() => { row.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...init })) })

describe('ScriptOutlineTree multi-select', () => {
  let host: HTMLDivElement
  let root: Root
  let spies: { onSelect: ReturnType<typeof vi.fn>; onContextMenu: ReturnType<typeof vi.fn>; onWrap: ReturnType<typeof vi.fn> }
  const platform = (value: string) => Object.defineProperty(navigator, 'platform', { configurable: true, value })
  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
    spies = { onSelect: vi.fn(), onContextMenu: vi.fn(), onWrap: vi.fn() }
    platform('MacIntel')
  })
  afterEach(() => { act(() => root.unmount()); host.remove() })
  const render = (props: { debug?: OutlineDebug; wrapUnavailable?: string } = {}) => act(() => root.render(<Harness spies={spies as unknown as Spies} {...props} />))

  it('adds rows with Cmd-click on macOS, starting from the selected row, and toggles them off', () => {
    render()
    expect(document.querySelector('[role="tree"]')?.getAttribute('aria-multiselectable')).toBe('true')
    click(rowNamed('home'))
    expect(spies.onSelect).toHaveBeenCalledTimes(1)
    click(rowNamed('login'), { metaKey: true })
    expect(selectedKeys()).toBe('action:0,action:1')
    expect(spies.onSelect).toHaveBeenCalledTimes(1)
    expect(rowNamed('login').getAttribute('aria-selected')).toBe('true')
    expect(rowNamed('login').className).toContain('multi-selected')
    click(rowNamed('home'), { metaKey: true })
    expect(selectedKeys()).toBe('action:1')
    // Ctrl-click on macOS is the context menu, not a toggle.
    click(rowNamed('logout'), { ctrlKey: true })
    expect(selectedKeys()).toBe('action:1')
  })

  it('uses Ctrl off macOS', () => {
    platform('Win32')
    render()
    click(rowNamed('home'))
    click(rowNamed('logout'), { ctrlKey: true })
    expect(selectedKeys()).toBe('action:0,action:5')
    click(rowNamed('login'), { metaKey: true })
    expect(selectedKeys()).toBe('')
  })

  it('selects a range with Shift-click and Shift+arrows, and a plain click starts over', () => {
    render()
    click(rowNamed('home'))
    click(rowNamed('Browse'), { shiftKey: true })
    const browse = MODEL.rowKeyByAction.get('action:2')!
    expect(selectedKeys()).toBe(`action:0,action:1,${browse}`)
    key(rowNamed('Browse'), 'ArrowDown', { shiftKey: true })
    expect(selectedKeys()).toBe(`action:0,action:1,${browse},action:3`)
    click(rowNamed('logout'))
    expect(selectedKeys()).toBe('')
    expect(spies.onSelect).toHaveBeenLastCalledWith(expect.objectContaining({ key: 'action:5' }), undefined)
  })

  it('selects the rows of one level with Cmd+A and clears with Escape', () => {
    render()
    click(rowNamed('home'))
    key(rowNamed('home'), 'a', { metaKey: true })
    expect(selectedKeys()).toBe(`action:0,action:1,${MODEL.rowKeyByAction.get('action:2')},action:5`)
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    act(() => { rowNamed('home').dispatchEvent(escape) })
    expect(selectedKeys()).toBe('')
    expect(escape.defaultPrevented).toBe(true)
  })

  it('opens the menu for the selection, or for an unselected row on its own', () => {
    render()
    click(rowNamed('home'))
    click(rowNamed('login'), { metaKey: true })
    act(() => { rowNamed('login').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 30, clientY: 40 })) })
    expect(spies.onContextMenu).toHaveBeenLastCalledWith(expect.objectContaining({ key: 'action:1' }), { x: 30, y: 40 }, ['action:0', 'action:1'])
    act(() => { rowNamed('logout').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 6 })) })
    expect(spies.onContextMenu).toHaveBeenLastCalledWith(expect.objectContaining({ key: 'action:5' }), { x: 5, y: 6 }, ['action:5'])
    expect(selectedKeys()).toBe('')
    expect(spies.onSelect).toHaveBeenLastCalledWith(expect.objectContaining({ key: 'action:5' }), { fromMenu: true })
  })

  it('starts over on Enter as on a plain click, and ranges from a selection made elsewhere', () => {
    render()
    click(rowNamed('home'))
    key(rowNamed('home'), 'ArrowDown', { shiftKey: true })
    expect(selectedKeys()).toBe('action:0,action:1')
    key(rowNamed('list'), 'Enter')
    expect(selectedKeys()).toBe('')
    expect(spies.onSelect).toHaveBeenLastCalledWith(expect.objectContaining({ key: 'action:3' }), undefined)
    act(() => document.querySelector<HTMLButtonElement>('[data-testid="select-logout"]')!.click())
    click(rowNamed('Browse'), { shiftKey: true })
    expect(selectedKeys()).toBe(`${MODEL.rowKeyByAction.get('action:2')},action:3,action:5`)
  })

  it('opens the menu from the keyboard (Shift+F10, the menu key) but not on a phase', () => {
    render()
    key(rowNamed('home'), 'F10', { shiftKey: true })
    expect(spies.onContextMenu).toHaveBeenCalledTimes(1)
    key(rowNamed('home'), 'ContextMenu')
    expect(spies.onContextMenu).toHaveBeenCalledTimes(2)
    key(rowNamed('Actions'), 'ContextMenu')
    expect(spies.onContextMenu).toHaveBeenCalledTimes(2)
    // F10 alone is the debugger's Step Over: not handled here.
    const f10 = new KeyboardEvent('keydown', { key: 'F10', bubbles: true, cancelable: true })
    act(() => { rowNamed('home').dispatchEvent(f10) })
    expect(f10.defaultPrevented).toBe(false)
  })

  it('shows a selection bar for two or more rows, with the wrap command', () => {
    render({ wrapUnavailable: '' })
    expect(document.querySelector('.script-outline-selection')).toBeNull()
    click(rowNamed('home'))
    click(rowNamed('login'), { metaKey: true })
    const bar = document.querySelector('.script-outline-selection')!
    expect(bar.textContent).toContain('2 selected')
    const wrap = Array.from(bar.querySelectorAll('button')).find(button => button.textContent === 'Wrap in transaction…')!
    act(() => wrap.click())
    expect(spies.onWrap).toHaveBeenCalledWith(expect.objectContaining({ x: expect.any(Number), y: expect.any(Number) }))
    act(() => Array.from(bar.querySelectorAll('button')).find(button => button.textContent === 'Clear')!.click())
    expect(selectedKeys()).toBe('')
    // The bar goes; focus stays in the tree.
    expect(document.activeElement?.getAttribute('role')).toBe('treeitem')
    expect(document.querySelector('.sr-only[aria-live="polite"]')?.textContent).toBe('')
  })

  it('disables the bar’s wrap command with the reason', () => {
    render({ wrapUnavailable: 'Select steps at the same level to wrap them together.' })
    click(rowNamed('home'))
    click(rowNamed('login'), { metaKey: true })
    const wrap = Array.from(document.querySelectorAll<HTMLButtonElement>('.script-outline-selection button')).find(button => button.textContent === 'Wrap in transaction…')!
    expect(wrap.disabled).toBe(true)
    expect(wrap.getAttribute('data-tooltip')).toContain('same level')
  })

  it('keeps Debug to one selection and no menu', () => {
    const debug: OutlineDebug = { breakpoint: () => null, onToggleBreakpoint: () => undefined, status: () => null }
    render({ debug })
    expect(document.querySelector('[role="tree"]')?.getAttribute('aria-multiselectable')).toBeNull()
    click(rowNamed('home'))
    click(rowNamed('login'), { metaKey: true })
    expect(selectedKeys()).toBe('')
    expect(spies.onSelect).toHaveBeenCalledTimes(2)
    const menu = new MouseEvent('contextmenu', { bubbles: true, cancelable: true })
    act(() => { rowNamed('login').dispatchEvent(menu) })
    expect(spies.onContextMenu).not.toHaveBeenCalled()
    expect(menu.defaultPrevented).toBe(false)
  })
})

describe('ScriptOutlineTree expansion across edits', () => {
  let host: HTMLDivElement
  let root: Root
  beforeEach(() => { host = document.createElement('div'); document.body.append(host); root = createRoot(host) })
  afterEach(() => { act(() => root.unmount()); host.remove() })
  const modelOf = (actions: Raw[]) => buildOutlineModel(buildScriptPhaseActionRows({ name: 'x', protocol: 'http', actions } as unknown as ScriptDefinition))
  const render = (model: ReturnType<typeof buildOutlineModel>) => act(() => root.render(
    <ScriptOutlineTree model={model} resetKey="x" query="" expandedContainers={new Set()} onToggleContainer={() => undefined} selection={null}
      onSelect={() => undefined} hasBreakpoint={() => false} hasIssue={() => false} showMarkers={false} onShowMarkersChange={() => undefined} />,
  ))
  const expanded = (label: string) => rowNamed(label)?.getAttribute('aria-expanded')
  const collapse = (label: string) => act(() => rowNamed(label).querySelector<HTMLElement>('.script-outline-toggle')!.click())
  const A = [marker('start', 'A'), step('a1'), marker('end', 'A')]
  const B = [marker('start', 'B'), step('b1'), marker('end', 'B')]

  it('keeps a renamed group closed', () => {
    render(modelOf([...A, ...B]))
    collapse('A')
    expect(expanded('A')).toBe('false')
    render(modelOf([marker('start', 'Renamed'), step('a1'), marker('end', 'Renamed'), ...B]))
    expect(expanded('Renamed')).toBe('false')
    expect(expanded('B')).toBe('true')
  })

  it('opens the group it is asked to reveal and hands the request back', () => {
    const many = Array.from({ length: 70 }, (_, index) => [marker('start', `T${index}`), step(`s${index}a`), step(`s${index}b`), step(`s${index}c`), marker('end', `T${index}`)]).flat()
    const tagged = Array.from({ length: 3 }, (_, index) => ({ ...step(`g${index}`), metadata: { source_transaction: 'Grouped' } }))
    const model = modelOf([...many, ...tagged])
    const onRevealed = vi.fn()
    const renderWith = (reveal: { phase: string; actionIndex: number } | null) => act(() => root.render(
      <ScriptOutlineTree model={model} resetKey="x" query="" expandedContainers={new Set()} onToggleContainer={() => undefined} selection={null}
        onSelect={() => undefined} hasBreakpoint={() => false} hasIssue={() => false} showMarkers={false} onShowMarkersChange={() => undefined} revealGroup={reveal} onRevealed={onRevealed} />,
    ))
    renderWith(null)
    // A long script's groups start closed.
    expect(expanded('T0')).toBe('false')
    renderWith({ phase: 'action', actionIndex: 0 })
    expect(expanded('T0')).toBe('true')
    expect(onRevealed).toHaveBeenCalledTimes(1)
    collapse('T0')
    renderWith(null)
    expect(expanded('T0')).toBe('false')
    // A tagged run (a Grouped wrap) opens from its first step.
    expect(expanded('Grouped')).toBe('false')
    renderWith({ phase: 'action', actionIndex: many.length })
    expect(expanded('Grouped')).toBe('true')
    expect(onRevealed).toHaveBeenCalledTimes(2)
  })

  it('does not pass a deleted group’s state to the group that moves into its place', () => {
    render(modelOf([...A, ...B]))
    collapse('A')
    render(modelOf(B))
    expect(expanded('B')).toBe('true')
  })

  it('keeps full non-Aura labels in DOM, uses Aura short method names when narrow, and gates tooltips on DOM overflow', () => {
    const longUszName = `T01_${'CheckoutStepZeroSpaceIdentifier'.repeat(8)}`
    expect(longUszName.length).toBeGreaterThan(248)
    const auraRawName = 'aura://RecordUiController/ACTION$getRecordWithFields'
    const fitStepName = 'MediumStepLabelForWidthCheck'
    let observedCallback: ((entries: Array<{ contentRect: { width: number } }>) => void) | null = null
    const originalResizeObserver = globalThis.ResizeObserver
    globalThis.ResizeObserver = class MockResizeObserver {
      constructor(cb: (entries: Array<{ contentRect: { width: number } }>) => void) {
        observedCallback = cb
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver

    try {
      const narrowModel = modelOf([step(longUszName), step(auraRawName), step(fitStepName)])
      render(narrowModel)

      act(() => {
        observedCallback?.([{ contentRect: { width: 140 } }])
      })

      const tree = document.querySelector<HTMLElement>('[role="tree"]')!
      const names = Array.from(tree.querySelectorAll<HTMLElement>('[role="treeitem"] .script-outline-name')).map(el => el.textContent)
      // Full 248-char .usz label remains unsliced in DOM; Aura row switches to short method name when narrow.
      expect(names).toContain(longUszName)
      expect(names).toContain('getRecordWithFields')
      // Full Aura Controller.method name stays in the treeitem's accessible name.
      const auraRow = rowNamed('RecordUiController.getRecordWithFields')
      expect(auraRow).toBeDefined()

      // When wide, Aura row displays the full Controller.method label.
      act(() => {
        observedCallback?.([{ contentRect: { width: 520 } }])
      })
      expect(auraRow.querySelector('.script-outline-name')?.textContent).toBe('RecordUiController.getRecordWithFields')

      // Narrow again: CSS-overflowing .usz row shows tooltip, while unclipped row (scrollWidth <= clientWidth) does not, even if canvas width was tiny.
      act(() => {
        observedCallback?.([{ contentRect: { width: 70 } }])
      })
      const longRow = rowNamed(longUszName)
      const longNameEl = longRow.querySelector<HTMLElement>('.script-outline-name')!
      Object.defineProperty(longNameEl, 'clientWidth', { configurable: true, value: 50 })
      Object.defineProperty(longNameEl, 'scrollWidth', { configurable: true, value: 960 })

      act(() => {
        longRow.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
        longRow.focus()
      })
      const tipId = longRow.getAttribute('aria-describedby')
      expect(tipId).toBeTruthy()
      expect(document.getElementById(tipId!)?.textContent).toBe(longUszName)

      key(longRow, 'Escape')
      expect(longRow.getAttribute('aria-describedby')).toBeNull()

      const unclippedRow = rowNamed(fitStepName)
      const unclippedNameEl = unclippedRow.querySelector<HTMLElement>('.script-outline-name')!
      Object.defineProperty(unclippedNameEl, 'clientWidth', { configurable: true, value: 220 })
      Object.defineProperty(unclippedNameEl, 'scrollWidth', { configurable: true, value: 120 })
      act(() => {
        unclippedRow.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
        unclippedRow.focus()
      })
      expect(unclippedRow.getAttribute('aria-describedby')).toBeNull()
    } finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })
})

describe('ScriptOutlineTree HTTP requests only filter & container-aware Expand/Collapse all', () => {
  let host: HTMLDivElement
  let root: Root
  beforeEach(() => { host = document.createElement('div'); document.body.append(host); root = createRoot(host) })
  afterEach(() => { act(() => root.unmount()); host.remove() })

  const modelOf = (actions: Raw[], options: { showMarkers?: boolean } = {}) =>
    buildOutlineModel(buildScriptPhaseActionRows({ name: 'http-filter', protocol: 'http', actions } as unknown as ScriptDefinition), options)

  function StatefulOutline({ actions, initialShowMarkers = false, resetKey = 'http-filter' }: { actions: Raw[]; initialShowMarkers?: boolean; resetKey?: string }) {
    const [showMarkers, setShowMarkers] = useState(initialShowMarkers)
    const [expandedContainers, setExpandedContainers] = useState<Set<string>>(() => new Set())
    const model = modelOf(actions, { showMarkers })
    return (
      <ScriptOutlineTree
        model={model}
        resetKey={resetKey}
        query=""
        expandedContainers={expandedContainers}
        onToggleContainer={containerKey => {
          setExpandedContainers(prev => {
            const next = new Set(prev)
            if (next.has(containerKey)) next.delete(containerKey)
            else next.add(containerKey)
            return next
          })
        }}
        selection={null}
        onSelect={() => undefined}
        hasBreakpoint={() => false}
        hasIssue={() => false}
        showMarkers={showMarkers}
        onShowMarkersChange={setShowMarkers}
      />
    )
  }

  const rowLabels = () => Array.from(document.querySelectorAll<HTMLElement>('[role="treeitem"] .script-outline-name')).map(el => el.textContent)
  const toggleHttpOnly = () => act(() => { document.querySelector<HTMLInputElement>('[data-testid="script-outline-http-only"]')!.click() })
  const toolButton = (name: string) => Array.from(document.querySelectorAll<HTMLButtonElement>('.script-outline-tools button')).find(btn => btn.textContent === name)!

  it('classifies HTTP steps and HTTP-wrapping containers with isHttpOutlineAction', () => {
    expect(isHttpOutlineAction({ name: 'req', type: 'request', method: 'GET', target: '/api' } as ScriptActionDefinition)).toBe(true)
    expect(isHttpOutlineAction({ name: 'web', type: 'web_custom_request', target: '/custom' } as ScriptActionDefinition)).toBe(true)
    expect(isHttpOutlineAction({ name: 'url', type: 'custom', target: 'https://example.test/v1' } as ScriptActionDefinition)).toBe(true)
    expect(isHttpOutlineAction({ name: 'seq', type: 'http_sequence', params: { requests: [] } } as unknown as ScriptActionDefinition)).toBe(true)
    expect(isHttpOutlineAction({ name: 'think', type: 'think_time' } as ScriptActionDefinition)).toBe(false)
    expect(isHttpOutlineAction({ name: 'log', type: 'log' } as ScriptActionDefinition)).toBe(false)
    expect(isHttpOutlineAction({ name: 'var', type: 'set_var' } as ScriptActionDefinition)).toBe(false)
    expect(isHttpOutlineAction({
      name: 'if-http',
      type: 'control_if',
      control: { condition: 'true', steps: [{ name: 'nested-get', type: 'request', method: 'GET', target: '/ok' }] },
    } as unknown as ScriptActionDefinition)).toBe(true)
    expect(isHttpOutlineAction({
      name: 'if-non-http',
      type: 'control_if',
      control: { condition: 'true', steps: [{ name: 'nested-think', type: 'think_time' }] },
    } as unknown as ScriptActionDefinition)).toBe(false)
  })

  it('hides non-HTTP steps, markers, and non-HTTP transaction groups while preserving HTTP requests, sequences, and HTTP containers', () => {
    const mixedActions: Raw[] = [
      step('fetch_home'),
      { name: 'pause_1', type: 'think_time' },
      { name: 'debug_log', type: 'log' },
      { name: 'init_var', type: 'set_var' },
      marker('start', 'EmptyTxn'),
      { name: 'pause_in_txn', type: 'think_time' },
      marker('end', 'EmptyTxn'),
      marker('start', 'CheckoutTxn'),
      { name: 'log_in_checkout', type: 'log' },
      step('submit_order'),
      marker('end', 'CheckoutTxn'),
      {
        name: 'batch_seq',
        type: 'http_sequence',
        params: {
          requests: [
            { name: 'seq_one', method: 'GET', target: '/one' },
            { name: 'seq_two', method: 'POST', target: '/two' },
          ],
        },
      },
      {
        name: 'conditional_http',
        type: 'control_if',
        control: {
          condition: '{{var.ok}}',
          steps: [
            { name: 'inner_think', type: 'think_time' },
            { name: 'inner_request', type: 'request', method: 'POST', target: '/inner' },
            {
              name: 'empty_inner_loop',
              type: 'control_loop',
              control: { count: 2, steps: [{ name: 'inner_log', type: 'log' }] },
            },
          ],
        },
      },
      {
        name: 'conditional_non_http',
        type: 'control_if',
        control: {
          condition: '{{var.skip}}',
          steps: [{ name: 'only_think', type: 'think_time' }],
        },
      },
      marker('end', 'UnpairedMarker'),
    ]

    act(() => root.render(<StatefulOutline actions={mixedActions} initialShowMarkers={true} />))

    // Verify .script-outline-tools button lock: only Expand all and Collapse all are buttons.
    expect(Array.from(document.querySelectorAll('.script-outline-tools button')).map(btn => btn.textContent)).toEqual([
      'Expand all',
      'Collapse all',
    ])

    // Before toggling HTTP requests only, non-HTTP steps, markers, and EmptyTxn are visible.
    expect(rowLabels()).toContain('pause_1')
    expect(rowLabels()).toContain('debug_log')
    expect(rowLabels()).toContain('init_var')
    expect(rowLabels()).toContain('EmptyTxn')
    expect(rowLabels()).toContain('End UnpairedMarker')

    // Toggle HTTP requests only ON.
    toggleHttpOnly()
    expect(document.querySelector<HTMLInputElement>('[data-testid="script-outline-http-only"]')?.checked).toBe(true)
    expect(rowLabels()).toEqual([
      'Actions',
      'fetch_home',
      'CheckoutTxn',
      'submit_order',
      'batch_seq',
      'conditional_http',
    ])

    // Expand all opens containers as well as transactions, and filters out non-HTTP nested leaves/containers.
    act(() => { toolButton('Expand all').click() })
    expect(rowLabels()).toEqual([
      'Actions',
      'fetch_home',
      'CheckoutTxn',
      'submit_order',
      'batch_seq',
      'seq_one',
      'seq_two',
      'conditional_http',
      'inner_request',
    ])

    // Collapse all collapses both transactions and containers.
    act(() => { toolButton('Collapse all').click() })
    expect(rowLabels()).toEqual([
      'Actions',
      'fetch_home',
      'CheckoutTxn',
      'batch_seq',
      'conditional_http',
    ])
  })

  it('renders No matching steps when HTTP requests only filters out every step in a non-HTTP script', () => {
    const nonHttpActions: Raw[] = [
      { name: 'wait_1', type: 'think_time' },
      { name: 'log_1', type: 'log' },
      { name: 'set_1', type: 'set_var' },
    ]
    act(() => root.render(<StatefulOutline actions={nonHttpActions} />))
    expect(rowLabels()).toEqual(['Actions', 'wait_1', 'log_1', 'set_1'])
    expect(document.querySelector('.script-outline-empty')).toBeNull()

    toggleHttpOnly()
    expect(rowLabels()).toEqual([])
    expect(document.querySelector('.script-outline-empty')?.textContent).toBe('No matching steps')

    // Resetting the script key resets the HTTP filter.
    act(() => root.render(<StatefulOutline actions={nonHttpActions} resetKey="another-script" />))
    expect(document.querySelector<HTMLInputElement>('[data-testid="script-outline-http-only"]')?.checked).toBe(false)
    expect(rowLabels()).toEqual(['Actions', 'wait_1', 'log_1', 'set_1'])
  })

  it('renders SLA badges on outline transaction rows without losing step counts', () => {
    const model = buildOutlineModel(
      buildScriptPhaseActionRows({
        version: '1.0',
        name: 'Shop',
        protocol: 'http',
        config: { base_url: '' },
        actions: [
          marker('start', 'Checkout'),
          step('pay'),
          marker('end', 'Checkout'),
        ] as unknown as ScriptDefinition['actions'],
      }),
      {
        transactionSla: {
          transactions: { Checkout: { threshold_ms: 500 } },
        },
      },
    )
    act(() => root.render(
      <ScriptOutlineTree model={model} resetKey="sla" query="" expandedContainers={new Set()} onToggleContainer={() => undefined} selection={null}
        onSelect={() => undefined} hasBreakpoint={() => false} hasIssue={() => false} showMarkers={false} onShowMarkersChange={() => undefined} />,
    ))
    const row = rowNamed('Checkout')
    expect(row.querySelector('.script-outline-sla-badge')?.textContent).toBe('≤ 500 ms')
    expect(row.textContent).toContain('1 step')
    expect(row.getAttribute('aria-label')).toContain('Transaction SLA ≤ 500 ms')
  })

  it('does not flag unbreakable ws_on_message callback rows or sibling nested rows with false breakpoint announcements', () => {
    const wsScript = {
      version: '1.0',
      name: 'WS',
      protocol: 'websocket',
      config: { base_url: '' },
      actions: [
        {
          name: 'Top handler',
          type: 'ws_on_message',
          control: { steps: [{ name: 'Top ack', type: 'ws_send', target: 'ping' }] },
        },
        {
          name: 'Maybe handler',
          type: 'control_if',
          control: {
            condition: { op: 'exists', left: '{{var.ok}}' },
            steps: [
              {
                name: 'Nested handler',
                type: 'ws_on_message',
                control: { steps: [{ name: 'Nested ack', type: 'ws_send', target: 'pong' }] },
              },
              { name: 'Sibling send', type: 'ws_send', target: 'other' },
            ],
          },
        },
      ] as unknown as ScriptDefinition['actions'],
    } as unknown as ScriptDefinition
    const model = buildOutlineModel(buildScriptPhaseActionRows(wsScript))
    // Simulate ScriptEditor.tsx outlineBreakpointKeys: includes root action keys whenever a nested breakpoint exists.
    const outlineKeys = new Set(['action:0', 'action:1', 'action:1#then[0]'])
    act(() => root.render(
      <ScriptOutlineTree
        model={model}
        resetKey="ws-bp"
        query=""
        expandedContainers={new Set(['action:0', 'action:1', 'action:1|then[0]'])}
        onToggleContainer={() => undefined}
        selection={null}
        onSelect={() => undefined}
        hasBreakpoint={key => outlineKeys.has(key)}
        hasIssue={() => false}
        showMarkers={false}
        onShowMarkersChange={() => undefined}
      />,
    ))

    const topHandler = rowNamed('Top handler')
    const topAck = rowNamed('Top ack')
    const nestedHandler = rowNamed('Nested handler')
    const nestedAck = rowNamed('Nested ack')
    const sibling = rowNamed('Sibling send')

    expect(topHandler.querySelector('.script-outline-flag.breakpoint')).not.toBeNull()
    expect(topHandler.getAttribute('aria-label')).toContain('Breakpoint')
    expect(nestedHandler.querySelector('.script-outline-flag.breakpoint')).not.toBeNull()
    expect(nestedHandler.getAttribute('aria-label')).toContain('Breakpoint')

    // Callback steps and sibling nested steps must NOT inherit the root action breakpoint flag.
    expect(topAck.querySelector('.script-outline-flag.breakpoint')).toBeNull()
    expect(topAck.getAttribute('aria-label')).not.toContain('Breakpoint')
    expect(nestedAck.querySelector('.script-outline-flag.breakpoint')).toBeNull()
    expect(nestedAck.getAttribute('aria-label')).not.toContain('Breakpoint')
    expect(sibling.querySelector('.script-outline-flag.breakpoint')).toBeNull()
    expect(sibling.getAttribute('aria-label')).not.toContain('Breakpoint')

    // Nested non-ws_on_message containers must NOT show a breakpoint flag even if a stale step_path key exists.
    const nestedContainerScript = {
      version: '1.0',
      name: 'NestedIf',
      protocol: 'http',
      config: { base_url: '' },
      actions: [
        {
          name: 'Outer',
          type: 'control_if',
          control: {
            condition: { op: 'exists', left: '{{var.a}}' },
            steps: [
              { name: 'Inner if', type: 'control_if', control: { condition: { op: 'exists', left: '{{var.b}}' }, steps: [step('Leaf')] } },
            ],
          },
        },
        {
          name: 'Seq',
          type: 'http_sequence',
          params: { requests: [step('Req 1'), step('Req 2')] },
        },
      ] as unknown as ScriptDefinition['actions'],
    } as unknown as ScriptDefinition
    const nestedModel = buildOutlineModel(buildScriptPhaseActionRows(nestedContainerScript))
    const staleAndSeqKeys = new Set(['action:0', 'action:0#then[0]', 'action:1', 'action:1:0'])
    act(() => root.render(
      <ScriptOutlineTree
        model={nestedModel}
        resetKey="nested-container-bp"
        query=""
        expandedContainers={new Set(['action:0', 'action:1'])}
        onToggleContainer={() => undefined}
        selection={null}
        onSelect={() => undefined}
        hasBreakpoint={key => staleAndSeqKeys.has(key)}
        hasIssue={() => false}
        showMarkers={false}
        onShowMarkersChange={() => undefined}
      />,
    ))
    expect(rowNamed('Inner if').querySelector('.script-outline-flag.breakpoint')).toBeNull()
    expect(rowNamed('Inner if').getAttribute('aria-label')).not.toContain('Breakpoint')
    expect(rowNamed('Req 1').querySelector('.script-outline-flag.breakpoint')).not.toBeNull()
    expect(rowNamed('Req 2').querySelector('.script-outline-flag.breakpoint')).toBeNull()

    // Debug 'All requests' row (nested with item.kind === 'action') and nested ws_on_message inside ws_on_message must not show a breakpoint flag.
    const nestedWsInWsScript = {
      version: '1.0',
      name: 'WsInWs',
      protocol: 'websocket',
      config: { base_url: '' },
      actions: [
        {
          name: 'Outer handler',
          type: 'ws_on_message',
          control: {
            steps: [
              {
                name: 'Inner handler',
                type: 'ws_on_message',
                control: { steps: [{ name: 'Inner send', type: 'ws_send', target: 'x' }] },
              },
            ],
          },
        },
        {
          name: 'Seq',
          type: 'http_sequence',
          params: { requests: [step('Req 1')] },
        },
      ] as unknown as ScriptDefinition['actions'],
    } as unknown as ScriptDefinition
    const nestedWsModel = buildOutlineModel(buildScriptPhaseActionRows(nestedWsInWsScript))
    act(() => root.render(
      <ScriptOutlineTree
        model={nestedWsModel}
        resetKey="ws-in-ws"
        query=""
        expandedContainers={new Set(['action:0', 'action:0|then[0]', 'action:1'])}
        onToggleContainer={() => undefined}
        selection={null}
        onSelect={() => undefined}
        hasBreakpoint={() => true}
        hasIssue={() => false}
        showMarkers={false}
        onShowMarkersChange={() => undefined}
      />,
    ))
    expect(rowNamed('Inner handler').querySelector('.script-outline-flag.breakpoint')).toBeNull()
    expect(rowNamed('Inner send').querySelector('.script-outline-flag.breakpoint')).toBeNull()
  })
})
