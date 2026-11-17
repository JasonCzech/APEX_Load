// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import { useScriptDataPoolLinking, type ScriptDataPoolLinkingOptions } from './useScriptDataPoolLinking'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const script: ScriptDefinition = {
  name: 's', version: '1', protocol: 'http', config: { base_url: 'https://example.test' } as ScriptDefinition['config'], actions: [],
  data_sources: [{ name: 'rows', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'id\n1\n' }],
}

let latest: ReturnType<typeof useScriptDataPoolLinking>
function Harness(props: ScriptDataPoolLinkingOptions) {
  latest = useScriptDataPoolLinking(props)
  return null
}

describe('useScriptDataPoolLinking', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
  })

  const render = async (patch: Partial<ScriptDataPoolLinkingOptions> = {}) => {
    const options: ScriptDataPoolLinkingOptions = { projectId: 'p1', readOnly: false, script, replaceScript: vi.fn(), onLinked: vi.fn(), openDataPool: vi.fn(), ...patch }
    await act(async () => root.render(<Harness {...options} />))
    return options
  }

  it('appends a new link through undo history and reports its index', async () => {
    const options = await render()
    await act(async () => { latest.linking!.onLinkNew!() })
    expect(latest.dialog?.mode).toEqual({ kind: 'add' })
    const link = linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])
    await act(async () => { latest.dialog!.onLink(link) })
    expect(options.replaceScript).toHaveBeenCalledWith({ ...script, data_sources: [...script.data_sources!, link] }, script)
    expect(options.onLinked).toHaveBeenCalledWith(1, link)
    expect(latest.dialog).toBeNull()
  })

  it('opens the dialog for a name the script reads, and updates a link in place', async () => {
    const options = await render({ script: { ...script, data_sources: [linkedDatasetFor({ id: 'pool-1', name: 'Customers' }, 'customers', ['id'])] } })
    await act(async () => { latest.linking!.onLinkAlias!('users') })
    expect(latest.dialog?.mode).toEqual({ kind: 'alias', alias: 'users' })
    await act(async () => { latest.linking!.onUpdateLink!(0, { strategy: 'random' }) })
    expect(options.replaceScript).toHaveBeenCalledWith(expect.objectContaining({ data_sources: [expect.objectContaining({ name: 'customers', strategy: 'random' })] }), options.script)
  })

  it('offers nothing to change in a read-only view, and nothing without a project', async () => {
    await render({ readOnly: true })
    expect(latest.linking?.onLinkNew).toBeUndefined()
    expect(latest.linking?.onUpdateLink).toBeUndefined()
    expect(latest.linking?.onOpenDataPool).toBeDefined()
    await render({ projectId: null })
    expect(latest.linking).toBeUndefined()
  })
})
