// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import DatasetReadExplainer, { DatasetReadPopover } from './DatasetReadExplainer'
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
    expect(container.textContent).toContain('login_user → username (Sequential, Each iteration)')
    expect(container.textContent).toContain('{{data.users.role}}')
    expect(container.textContent).toContain('Unique (unique)')
    expect(container.textContent).toContain('For-each loops (1)')
    expect(container.textContent).toContain('EachUser ({{var.item.<column>}})')
    expect(container.textContent).toContain('without changing the dataset\'s shared row position')
    expect(container.textContent).not.toContain('per-VUser cursor')

    const paramBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('login_user')) as HTMLButtonElement
    await act(async () => paramBtn.click())
    expect(onShowParameter).toHaveBeenCalledWith(0)
  })

  it('finds for_each loops in else, switch cases, and default branches, and shows same_line_as + zero consumers', async () => {
    const nestedScript: ScriptDefinition = {
      name: 'nested-loops',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,role\nalice,admin' },
      ],
      parameters: [
        { name: 'u_name', type: 'file', data_source: 'users', column: 'username', selection: 'unique', update: 'once' },
        { name: 'u_role', type: 'file', data_source: 'users', column: 'role', same_line_as: 'u_name' },
      ],
      actions: [
        {
          name: 'Branch',
          type: 'control_if',
          target: '',
          control: {
            steps: [],
            else: [{ name: 'ElseLoop', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'else_row' }, steps: [] } }],
          },
        },
        {
          name: 'Switch',
          type: 'control_switch',
          target: '',
          control: {
            cases: [{ condition: { expr: 'true' }, steps: [{ name: 'CaseLoop', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'case_row' }, steps: [] } }] }],
            default: [{ name: 'DefaultLoop', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'def_row' }, steps: [] } }],
          },
        },
      ],
    }
    await act(async () => root.render(
      <DatasetReadExplainer script={nestedScript} source={nestedScript.data_sources![0]} onShowParameter={vi.fn()} />,
    ))
    expect(container.textContent).toContain('u_name → username (Unique, Once per VUser)')
    expect(container.textContent).toContain('u_role → role (Same row as u_name)')
    expect(container.textContent).toContain('For-each loops (3)')
    expect(container.textContent).toContain('ElseLoop ({{var.else_row.<column>}})')
    expect(container.textContent).toContain('CaseLoop ({{var.case_row.<column>}})')
    expect(container.textContent).toContain('DefaultLoop ({{var.def_row.<column>}})')

    const emptyConsumerScript: ScriptDefinition = {
      name: 'empty-consumers',
      version: '1',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      data_sources: [{ name: 'unused', type: 'csv', strategy: 'pop', first_row_header: true, inline_data: 'id\n1' }],
      actions: [],
    }
    await act(async () => root.render(
      <DatasetReadExplainer script={emptyConsumerScript} source={emptyConsumerScript.data_sources![0]} onShowParameter={vi.fn()} />,
    ))
    expect(container.textContent).toContain('Nothing in this script reads this dataset yet.')
    expect(container.textContent).toContain('Take once (pop)')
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

describe('DatasetReadPopover', () => {
  const sampleScript: ScriptDefinition = {
    name: 'popover-test',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username\nalice' },
    ],
    parameters: [
      { name: 'login_user', type: 'file', data_source: 'users', column: 'username' },
    ],
    actions: [],
  }

  it('opens an anchored non-blocking dialog on demand, restores focus on Escape, and closes on parameter navigation', async () => {
    const onShowParameter = vi.fn()
    await act(async () => root.render(
      <DatasetReadPopover script={sampleScript} source={sampleScript.data_sources![0]} onShowParameter={onShowParameter} />,
    ))

    const trigger = container.querySelector('button') as HTMLButtonElement
    expect(trigger.textContent?.trim()).toBe('How this data is read')
    expect(trigger.getAttribute('aria-haspopup')).toBe('dialog')
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('[role="dialog"]')).toBeNull()

    await act(async () => trigger.click())
    const dialog = container.querySelector('[role="dialog"]') as HTMLDivElement
    expect(dialog).not.toBeNull()
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    expect(trigger.getAttribute('aria-controls')).toBe(dialog.id)
    expect(document.activeElement).toBe(dialog)
    expect(dialog.querySelectorAll('h4')).toHaveLength(1)
    expect(dialog.textContent).toContain('Parameters (1)')

    await act(async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('[role="dialog"]')).toBeNull()
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(trigger)

    await act(async () => trigger.click())
    const paramButton = Array.from(container.querySelectorAll('[role="dialog"] button')).find(button =>
      button.textContent?.includes('login_user'),
    ) as HTMLButtonElement
    await act(async () => paramButton.click())
    expect(onShowParameter).toHaveBeenCalledWith(0)
    expect(container.querySelector('[role="dialog"]')).toBeNull()
  })
})
