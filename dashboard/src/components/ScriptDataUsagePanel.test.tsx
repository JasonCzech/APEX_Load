// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ScriptDataAliasDetail } from './ScriptDataUsagePanel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import type { ScriptScenarioBindings } from './useScriptScenarioBindings'

let container: HTMLDivElement
let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const usage: DataAliasUsage[] = [
  { alias: 'jobs', columns: ['id'], operations: ['lease', 'ack'], nativeOperations: [], mutates: true, kinds: ['native_queue'], readsEachIteration: false, suppliedByScript: false, steps: [{ position: { phase: 'action', actionIndex: 0 }, name: 'Lease a row', operation: 'lease' }] },
  { alias: 'users', columns: ['email'], operations: [], nativeOperations: [], mutates: false, kinds: [], readsEachIteration: true, suppliedByScript: false, steps: [] },
]
const bindings = (overrides: Partial<ScriptScenarioBindings> = {}): ScriptScenarioBindings => ({
  status: 'ready', scenarios: 1, retry: vi.fn(),
  byAlias: new Map([['jobs', [{ scenarioId: 's', scenarioName: 'Checkout', binding: { alias: 'jobs', pool_id: 'p', access_mode: 'read_only', selection_strategy: 'sequential' }, choice: 'snapshot' }]]]),
  ...overrides,
})

it('lists each alias’s columns, steps and bindings, and flags what a binding cannot run', async () => {
  const onSelectStep = vi.fn()
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved bindings={bindings()} onSelectStep={onSelectStep} />))
  expect(container.textContent).toContain('Checkout: read-only snapshot')
  expect(container.querySelector('.script-data-mismatch')!.textContent).toBe('In Checkout: This script changes rows in jobs with table steps, which a read-only snapshot cannot run. Choose a live table.')
  await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Lease a row')!.click())
  expect(onSelectStep).toHaveBeenCalledWith(usage[0].steps[0])

  await act(async () => root.render(<ScriptDataAliasDetail item={usage[1]} saved bindings={bindings()} onSelectStep={onSelectStep} />))
  expect(container.textContent).toContain('Bind in a scenario before running')
  expect(container.textContent).toContain('Expects a row from the binding')
})

it('opens the pool or project live table a scenario binds, and nothing for a table of the run alone', async () => {
  const onOpenTable = vi.fn()
  const project = { alias: 'jobs', pool_id: '', scope: 'project' as const, project_table_id: 'table-1', access_mode: 'live' as const, selection_strategy: 'manual' as const }
  // A run table that starts empty does not read the pool it once named.
  const runTable = { alias: 'jobs', pool_id: 'p', access_mode: 'live' as const, selection_strategy: 'manual' as const, live_options: { seed_policy: 'empty' as const } }
  const byAlias = new Map([['jobs', [
    { scenarioId: 'a', scenarioName: 'Checkout', binding: { alias: 'jobs', pool_id: 'p', access_mode: 'read_only' as const, selection_strategy: 'sequential' as const }, choice: 'snapshot' as const },
    { scenarioId: 'b', scenarioName: 'Fulfilment', binding: project, choice: 'project' as const },
    { scenarioId: 'c', scenarioName: 'Returns', binding: runTable, choice: 'run' as const },
  ]]])
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved bindings={bindings({ byAlias })} onSelectStep={() => undefined} onOpenTable={onOpenTable} />))
  const open = [...container.querySelectorAll<HTMLButtonElement>('button')].filter(button => button.textContent?.startsWith('Open '))
  expect(open.map(button => [button.textContent, button.getAttribute('aria-label')])).toEqual([
    ['Open data pool', 'Open the data pool Checkout binds as jobs'],
    ['Open live table', 'Open the live table Fulfilment binds as jobs'],
  ])
  await act(async () => open[1].click())
  expect(onOpenTable).toHaveBeenCalledWith('test-data', 'table-1')
})

it('matches scenario bindings case-insensitively by alias', async () => {
  await act(async () => root.render(
    <ScriptDataAliasDetail item={{ ...usage[0], alias: 'Jobs' }} saved bindings={bindings()} onSelectStep={() => undefined} />,
  ))
  expect(container.textContent).toContain('Checkout: read-only snapshot')
  expect(container.querySelector('.script-data-mismatch')?.textContent).toContain('Checkout')
})

it('says when it cannot tell, and checks again on request', async () => {
  const retry = vi.fn()
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved bindings={bindings({ status: 'failed', byAlias: new Map(), retry })} onSelectStep={() => undefined} />))
  expect(container.textContent).toContain('Not known yet')
  await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Check again')!.click())
  expect(retry).toHaveBeenCalled()
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved={false} bindings={bindings({ status: 'idle', byAlias: new Map() })} onSelectStep={() => undefined} />))
  expect(container.textContent).toContain('Save the script, then bind these aliases')
})

it('renders a single alias detail card with an optional children slot', async () => {
  await act(async () => root.render(
    <ScriptDataAliasDetail item={usage[0]} saved bindings={bindings()} onSelectStep={() => undefined}>
      <div data-testid="native-slot">Native declaration block</div>
    </ScriptDataAliasDetail>,
  ))
  const region = container.querySelector('section[aria-label="Data supplied at run time"]') as HTMLElement
  expect(region.querySelector('h3')?.textContent).toBe('jobs')
  expect(container.querySelectorAll('.script-data-alias')).toHaveLength(1)
  expect(container.querySelector('[data-testid="native-slot"]')?.textContent).toBe('Native declaration block')
})

it('says a same-named dataset is replaced by a run-time binding', async () => {
  await act(async () => root.render(
    <ScriptDataAliasDetail item={usage[0]} saved bindings={bindings()} onSelectStep={() => undefined} alsoDataset />,
  ))
  expect(container.textContent).toContain('This script also has a dataset named jobs. A plan entry or run that supplies this name replaces that dataset for its runs.')
})
