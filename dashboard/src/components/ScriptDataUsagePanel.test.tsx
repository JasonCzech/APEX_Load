// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ScriptDataAliasDetail } from './ScriptDataUsagePanel'
import type { DataAliasUsage } from './scriptDataUsageModel'

let container: HTMLDivElement
let root: Root
beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
afterEach(async () => { await act(async () => root.unmount()); container.remove() })

const usage: DataAliasUsage[] = [
  { alias: 'jobs', columns: ['id'], operations: ['lease', 'ack'], nativeOperations: [], mutates: true, kinds: ['native_queue'], readsEachIteration: false, suppliedByScript: false, steps: [{ position: { phase: 'action', actionIndex: 0 }, name: 'Lease a row', operation: 'lease' }] },
  { alias: 'users', columns: ['email'], operations: [], nativeOperations: [], mutates: false, kinds: [], readsEachIteration: true, suppliedByScript: false, steps: [] },
]

it('lists each alias’s columns and steps, and selects a step', async () => {
  const onSelectStep = vi.fn()
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved onSelectStep={onSelectStep} />))
  expect(container.textContent).toContain('id')
  await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Lease a row')!.click())
  expect(onSelectStep).toHaveBeenCalledWith(usage[0].steps[0])

  await act(async () => root.render(<ScriptDataAliasDetail item={usage[1]} saved onSelectStep={onSelectStep} />))
  expect(container.textContent).toContain('Expects a row from the binding')
})

it('says how the name is supplied, saved or not, and lists no scenario bindings (retired)', async () => {
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved onSelectStep={() => undefined} />))
  expect(container.textContent).toContain('Link a data pool or a live table for this name here, or let a plan entry or run supply it.')
  expect(container.textContent).not.toContain('Bound in')
  expect(container.textContent).not.toContain('Bind in a scenario')
  await act(async () => root.render(<ScriptDataAliasDetail item={usage[0]} saved={false} onSelectStep={() => undefined} />))
  expect(container.textContent).toContain('Save the script, then link this name here')
})

it('renders a single alias detail card with an optional children slot', async () => {
  await act(async () => root.render(
    <ScriptDataAliasDetail item={usage[0]} saved onSelectStep={() => undefined}>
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
    <ScriptDataAliasDetail item={usage[0]} saved onSelectStep={() => undefined} alsoDataset />,
  ))
  expect(container.textContent).toContain('This script also has a dataset named jobs. A plan entry or run that supplies this name replaces that dataset for its runs.')
})
