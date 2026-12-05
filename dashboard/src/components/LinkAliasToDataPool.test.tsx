// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import LinkAliasToDataPool from './LinkAliasToDataPool'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import type { DataAliasUsage } from './scriptDataUsageModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
})

const usage = (operations: string[]): DataAliasUsage => ({ alias: 'work', columns: [], operations, nativeOperations: [], mutates: false, kinds: [], readsEachIteration: true, suppliedByScript: false, steps: [] })
const buttons = () => Array.from(container.querySelectorAll('button')).map(button => button.textContent)

it('offers a live table for a name table steps use', async () => {
  const onLinkLiveTableAlias = vi.fn()
  const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onLinkAlias: vi.fn(), onLinkLiveTableAlias } as DataPoolLinking
  await act(async () => root.render(<LinkAliasToDataPool item={usage(['pop'])} linking={linking} />))
  expect(buttons()).toEqual(['Link a live table'])
  await act(async () => (container.querySelector('button') as HTMLButtonElement).click())
  expect(onLinkLiveTableAlias).toHaveBeenCalledWith('work')
})

it('offers a data pool or a live table for a name steps only read', async () => {
  const linking = { projectId: 'p', onOpenDataPool: vi.fn(), onLinkAlias: vi.fn(), onLinkLiveTableAlias: vi.fn() } as DataPoolLinking
  await act(async () => root.render(<LinkAliasToDataPool item={usage([])} linking={linking} />))
  expect(buttons()).toEqual(['Link a data pool', 'Link a live table'])
  expect(container.textContent).toContain('A plan entry or run can still supply its own.')
})

it('offers nothing when read-only', async () => {
  await act(async () => root.render(<LinkAliasToDataPool item={usage(['pop'])} linking={{ projectId: 'p', onOpenDataPool: vi.fn() } as DataPoolLinking} />))
  expect(container.textContent).toBe('')
})
