// @vitest-environment jsdom
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import DebugSessionVariables from './DebugSessionVariables'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
import { sessionVariablesError } from './scriptSidebarModel'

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

const BASE_SCRIPT: ScriptDefinition = {
  name: 'Checkout',
  version: '1.0',
  protocol: 'http',
  config: { base_url: 'https://example.test' },
  actions: [],
}

function setControlValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
  Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, value)
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
}

function Controlled({
  initialValue = DEFAULT_REPLAY_OPTIONS.variablesText,
  script = BASE_SCRIPT,
  onChange,
}: {
  initialValue?: string
  script?: ScriptDefinition
  onChange: (next: string) => void
}) {
  const [value, setValue] = useState(initialValue)
  return (
    <DebugSessionVariables
      value={value}
      error={sessionVariablesError(value)}
      script={script}
      usage={[]}
      onChange={next => {
        setValue(next)
        onChange(next)
      }}
    />
  )
}

describe('DebugSessionVariables', () => {
  it('adds, edits and removes variables and emits the JSON object', async () => {
    const onChange = vi.fn()
    await act(async () => root.render(<Controlled onChange={onChange} />))

    await act(async () => {
      Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add variable')!.click()
    })
    await act(async () => {
      setControlValue(container.querySelector<HTMLInputElement>('input[aria-label="Name of variable 1"]')!, 'token')
    })
    await act(async () => {
      setControlValue(container.querySelector<HTMLInputElement>('input[aria-label="Value of token"]')!, 'abc')
    })
    expect(JSON.parse(onChange.mock.lastCall![0])).toEqual({ token: 'abc' })

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Remove token"]')!.click()
    })
    expect(onChange.mock.lastCall![0]).toBe(DEFAULT_REPLAY_OPTIONS.variablesText)
  })

  it('masks secret-looking values until shown', async () => {
    const onChange = vi.fn()
    await act(async () => root.render(<Controlled initialValue='{"password":"secret"}' onChange={onChange} />))

    const valueInput = () => container.querySelector<HTMLInputElement>('input[aria-label="Value of password"]')!
    expect(valueInput().type).toBe('password')

    await act(async () => {
      container.querySelector<HTMLButtonElement>('button[aria-label="Show password value"]')!.click()
    })
    expect(valueInput().type).toBe('text')
  })

  it('explains a data override for both data.X.Y and X.Y', async () => {
    const onChange = vi.fn()
    const script: ScriptDefinition = {
      ...BASE_SCRIPT,
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'email\na@b.c\n', first_row_header: true },
      ],
    }
    await act(async () => root.render(<Controlled script={script} onChange={onChange} />))

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Add data override"]')!
    await act(async () => {
      setControlValue(select, 'data.users.email')
    })
    expect(container.textContent).toContain('{{data.users.email}}')
    expect(container.textContent).toContain('whole debug session')
    expect(container.textContent).not.toContain('Rename to')

    await act(async () => {
      setControlValue(container.querySelector<HTMLInputElement>('input[aria-label="Name of variable 1"]')!, 'users.email')
    })
    expect(container.textContent).toContain('{{data.users.email}}')
    expect(container.textContent).not.toContain('Rename to')
  })

  it('keeps invalid text editable as JSON only', async () => {
    const onChange = vi.fn()
    await act(async () => root.render(
      <DebugSessionVariables
        value="{bad"
        error="Unexpected token"
        script={BASE_SCRIPT}
        usage={[]}
        onChange={onChange}
      />,
    ))

    expect(container.querySelector('textarea[aria-label="Session variables (JSON)"]')).not.toBeNull()
    const editAsTable = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Edit as table')!
    expect(editAsTable.disabled).toBe(true)
    expect(container.querySelector('#debug-variables-error')?.textContent).toContain('Unexpected token')
  })

  it('uses distinct accessible button labels, warns on plain-text JSON with masked values, notes empty data overrides, and resets via resetVersion', async () => {
    let resetVersion = 0
    const onChangeSpy = vi.fn()
    function Harness() {
      const [value, setValue] = useState('{"token":"s3cr3t","users.email":""}')
      const [version, setVersion] = useState(resetVersion)
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              resetVersion += 1
              setVersion(resetVersion)
              setValue('')
            }}
          >
            Trigger reset
          </button>
          <DebugSessionVariables
            value={value}
            error={sessionVariablesError(value)}
            script={{
              ...BASE_SCRIPT,
              data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', inline_data: 'email\na@b.c\n', first_row_header: true }],
            }}
            usage={[]}
            resetVersion={version}
            onChange={next => {
              onChangeSpy(next)
              setValue(next)
            }}
          />
        </div>
      )
    }

    await act(async () => root.render(<Harness />))
    const editJsonBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Edit session variables as JSON"]')!
    expect(editJsonBtn).not.toBeNull()
    expect(container.textContent).toContain('with an empty value')

    await act(async () => { editJsonBtn.click() })
    expect(container.querySelector('button[aria-label="Edit session variables as table"]')).not.toBeNull()
    expect(container.textContent).toContain('JSON view shows values in plain text.')

    // Add an unsent unnamed row while value stays valid or clear back to table and verify resetVersion clears both view and unsent rows.
    const triggerReset = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Trigger reset')!
    await act(async () => { triggerReset.click() })
    expect(container.textContent).toContain('No session variables yet.')
    expect(container.querySelector('textarea[aria-label="Session variables (JSON)"]')).toBeNull()

    // Also verify resetVersion clears an unsent unnamed row when value stayed "".
    const addBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Add variable')!
    await act(async () => { addBtn.click() })
    const valInput = container.querySelector<HTMLInputElement>('table.replay-variables-table tbody tr td:nth-child(2) input')!
    await act(async () => { setControlValue(valInput, 'unsent-val') })
    expect(container.textContent).toContain('Name this variable')
    await act(async () => { triggerReset.click() })
    expect(container.textContent).toContain('No session variables yet.')
  })
})
