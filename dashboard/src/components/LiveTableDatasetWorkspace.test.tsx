// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import LiveTableDatasetWorkspace from './LiveTableDatasetWorkspace'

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

const source: ScriptDataSource = { name: 'orders', type: 'live_table', strategy: '', first_row_header: false, pool_id: 'p1', pool_name: 'Work queue seed', live_table: { selection: 'pop', empty_policy: 'wait', wait_ms: 2000 } }
const script = { name: 'S', version: '1', protocol: 'http', actions: [], data_sources: [source] } as unknown as ScriptDefinition
const linking = () => ({ projectId: 'p', onOpenDataPool: vi.fn(), onChangeLiveTable: vi.fn() }) as unknown as DataPoolLinking
const render = (props: { source?: ScriptDataSource; readOnly?: boolean; linking?: DataPoolLinking }) => act(async () => root.render(
  <LiveTableDatasetWorkspace script={script} index={0} source={props.source || source} linking={props.linking} readOnly={Boolean(props.readOnly)} onRequestRemove={vi.fn()} onShowParameter={vi.fn()} />,
))
const buttons = () => Array.from(container.querySelectorAll('button')).map(button => button.textContent)

it('summarizes the declaration in words', async () => {
  await render({ linking: linking() })
  expect(container.textContent).toContain('Remove the next row')
  expect(container.textContent).toContain('Wait up to 2000 ms, then error')
  expect(container.textContent).toContain('Data pool Work queue seed')
  expect(buttons()).toEqual(['Change table…', 'Open data pool', 'Remove link'])
})

it('offers no edits when read-only', async () => {
  await render({ linking: linking(), readOnly: true })
  expect(buttons()).toEqual(['Open data pool'])
})

it('warns when the starting data pool must be chosen again', async () => {
  const relink = linking()
  await render({ source: { ...source, pool_id: '' }, linking: relink })
  expect(container.textContent).toContain('Its starting data pool is not chosen in this project yet.')
  expect(container.textContent).toContain('seed data pool Work queue seed to choose again')
  await act(async () => (Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Choose again') as HTMLButtonElement).click())
  expect(relink.onChangeLiveTable).toHaveBeenCalledWith(0)
})
