// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import DatasetReadExplainer from './DatasetReadExplainer'
import type { ScriptDefinition } from '../types/scripts'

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

describe('DatasetReadExplainer', () => {
  it('shows parameter mappings, direct {{data.*}} reads, and for_each loops for a dataset', async () => {
    const script: ScriptDefinition = {
      name: 'explainer-test',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'Users', type: 'csv', strategy: 'unique', first_row_header: true, inline_data: 'username,role\nalice,admin' },
      ],
      parameters: [
        { name: 'login_user', type: 'file', data_source: 'users', column: 'username' },
      ],
      actions: [
        { name: 'DirectRead', type: 'http', target: '/profile/{{data.users.role}}' },
        {
          name: 'EachUser',
          type: 'control_loop',
          target: '',
          control: { for_each: { source: 'USERS', var: 'item' }, steps: [] },
        },
      ],
    }
    const onShowParameter = vi.fn()
    await act(async () => root.render(
      <DatasetReadExplainer script={script} source={script.data_sources![0]} onShowParameter={onShowParameter} />,
    ))

    expect(container.textContent).toContain('Parameters (1)')
    expect(container.textContent).toContain('login_user → username')
    expect(container.textContent).toContain('{{data.users.role}}')
    expect(container.textContent).toContain('unique row strategy')
    expect(container.textContent).toContain('For-each loops (1)')
    expect(container.textContent).toContain('EachUser ({{var.item.<column>}})')
    expect(container.textContent).toContain('without advancing the per-VUser cursor')

    const paramBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('login_user')) as HTMLButtonElement
    await act(async () => paramBtn.click())
    expect(onShowParameter).toHaveBeenCalledWith(0)
  })

  it('explains file datasets have no rows and are referenced via {{file.<name>}}', async () => {
    const script: ScriptDefinition = {
      name: 'file-test',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [{ name: 'logo', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: 'abc' }],
      actions: [],
    }
    await act(async () => root.render(
      <DatasetReadExplainer script={script} source={script.data_sources![0]} onShowParameter={vi.fn()} />,
    ))
    expect(container.textContent).toContain("Steps read this file's content as {{file.logo}}. It has no rows.")
    expect(container.textContent).not.toContain('Parameters (')
  })
})
