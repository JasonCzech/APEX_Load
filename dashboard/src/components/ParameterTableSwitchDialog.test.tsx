// @vitest-environment jsdom
import { act } from 'react'
import { flushSync } from 'react-dom'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { linkedDatasetFor } from './linkedDatasetModel'
import { analyzeParameterTableSwitch } from './parameterTableSwitchModel'
import ParameterTableSwitchDialog from './ParameterTableSwitchDialog'
import { EMPTY_SCRIPT } from './scriptEditorUtils'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function makeScript(patch: Partial<ScriptDefinition> = {}): ScriptDefinition {
  return {
    ...EMPTY_SCRIPT,
    name: 'switch_test',
    data_sources: [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
      linkedDatasetFor({ id: 'pool-1', name: 'Shared credentials' }, 'shared_creds', ['username', 'password']),
    ],
    parameters: [
      { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
      { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
    ],
    actions: [{ name: 'Call', type: 'request', method: 'GET', target: '/?u={{param.username}}&p={{param.password}}' }],
    ...patch,
  }
}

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

const button = (label: string) =>
  Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(
    candidate => candidate.textContent?.trim() === label,
  )

describe('ParameterTableSwitchDialog', () => {
  it('defaults to switching all sibling parameters with unused dataset removal and warns on single-parameter split', async () => {
    const script = makeScript()
    const plan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'password'])
    const onConfirm = vi.fn()
    const onCancel = vi.fn()

    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={plan} onCancel={onCancel} onConfirm={onConfirm} />)
    })

    const radios = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
    const removeCheckbox = document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!
    expect(radios[0].checked).toBe(true)
    expect(removeCheckbox.checked).toBe(true)

    await act(async () => {
      radios[1].click()
    })
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain(
      'resets Same row as to Sequential on password',
    )
    // With sibling `password` remaining on `users`, unused dataset cleanup is no longer shown.
    expect(document.body.querySelector('[role="dialog"] input[type="checkbox"]')).toBeNull()

    await act(async () => {
      radios[0].click()
    })
    await act(async () => {
      button('Switch all parameters')?.click()
    })
    expect(onConfirm).toHaveBeenCalledWith({ scope: 'all', removeUnusedSource: true })
  })

  it('disables unused-dataset removal when pending edits block removal and synchronizes defaults synchronously on open', async () => {
    const singleScript = makeScript({
      parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' }],
    })
    const siblingScript = makeScript()
    const singlePlan = analyzeParameterTableSwitch(singleScript, 0, 'shared_creds', ['username', 'password'])
    const siblingPlan = analyzeParameterTableSwitch(siblingScript, 0, 'shared_creds', ['username', 'password'])

    await act(async () => {
      root.render(
        <ParameterTableSwitchDialog
          open
          plan={singlePlan}
          fromSourceBlocker="Apply or discard pending edits first."
          onCancel={vi.fn()}
          onConfirm={vi.fn()}
        />,
      )
    })
    const disabledCheck = document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!
    expect(disabledCheck.disabled).toBe(true)
    expect(disabledCheck.checked).toBe(false)

    await act(async () => {
      flushSync(() => {
        root.render(<ParameterTableSwitchDialog open={false} plan={siblingPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={vi.fn()} />)
      })
      flushSync(() => {
        root.render(<ParameterTableSwitchDialog open plan={siblingPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={vi.fn()} />)
      })
      const radios = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
      expect(radios[0].checked).toBe(true)
      expect(document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')?.checked).toBe(true)
    })
  })

  it('preserves user-selected single scope across async plan refreshes and shows fallback, cross-table, and step notes', async () => {
    const script = makeScript({
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        { name: 'other', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'token\ntok\n' },
        linkedDatasetFor({ id: 'pool-1', name: 'Shared credentials' }, 'shared_creds', ['username']),
      ],
      parameters: [
        { name: 'username', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'username' },
        { name: 'token', type: 'file', data_source: 'other', column: 'token', same_line_as: 'username' },
      ],
      actions: [{ name: 'Call', type: 'live_table', target: '', params: { alias: 'users', operation: 'read' } }],
    })
    const initialPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username'])
    const refreshedPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'extra'])
    const onConfirm = vi.fn()

    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={initialPlan} onCancel={vi.fn()} onConfirm={onConfirm} />)
    })

    // Cross-table follower `token` warns on all-switch, fallback is flagged, and live_table step note renders.
    expect(document.body.querySelector('[role="dialog"] [role="alert"]')?.textContent).toContain('resets Same row as to Sequential on token')
    expect(document.body.textContent).toContain('password → username (fallback — column not found)')
    expect(document.body.querySelector('[role="dialog"] [role="status"]')?.textContent).toContain('users')

    const radios = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
    await act(async () => {
      radios[1].click()
    })
    expect(radios[1].checked).toBe(true)

    // Async column refresh changes `plan` object reference for the same switch session: user's 'single' choice stays intact.
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={refreshedPlan} onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    const radiosAfterRefresh = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
    expect(radiosAfterRefresh[1].checked).toBe(true)

    await act(async () => {
      button('Switch parameter')?.click()
    })
    expect(onConfirm).toHaveBeenCalledWith({ scope: 'single', removeUnusedSource: false })
  })

  it('preserves unchecked cleanup checkbox across async plan column refreshes when removal is eligible', async () => {
    const script = makeScript()
    const initialPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'password'])
    const refreshedPlan = analyzeParameterTableSwitch(script, 0, 'shared_creds', ['username', 'password', 'tier'])
    const onConfirm = vi.fn()

    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={initialPlan} onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    const checkbox = document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!
    expect(checkbox.checked).toBe(true)

    await act(async () => {
      checkbox.click()
    })
    expect(checkbox.checked).toBe(false)

    // Refreshed `plan` for the same switch session keeps user's unchecked removal state.
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={refreshedPlan} onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    expect(document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')?.checked).toBe(false)

    await act(async () => {
      button('Switch all parameters')?.click()
    })
    expect(onConfirm).toHaveBeenCalledWith({ scope: 'all', removeUnusedSource: false })

    // Mid-session blocker appearing disables and unchecks cleanup while preserving `scope`.
    await act(async () => {
      root.render(
        <ParameterTableSwitchDialog
          open
          plan={refreshedPlan}
          fromSourceBlocker="Apply or discard pending edits first."
          onCancel={vi.fn()}
          onConfirm={onConfirm}
        />,
      )
    })
    const blockedBox = document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')!
    expect(blockedBox.disabled).toBe(true)
    expect(blockedBox.checked).toBe(false)

    // Switching directly to a different switch target (new `switchKey`) resets defaults even while staying open.
    const otherTargetScript = makeScript({
      data_sources: [
        { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,secret\n' },
        linkedDatasetFor({ id: 'pool-2', name: 'Other creds' }, 'other_creds', ['username', 'password']),
      ],
    })
    const otherPlan = analyzeParameterTableSwitch(otherTargetScript, 0, 'other_creds', ['username', 'password'])
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={otherPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    expect(document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')?.checked).toBe(true)

    // Singular script-reference note grammar (`1 script reference reads it directly`).
    const stepRefScript = makeScript({
      actions: [{ name: 'Call', type: 'request', method: 'GET', target: '/users/{{data.users.username}}' }],
    })
    const stepRefPlan = analyzeParameterTableSwitch(stepRefScript, 0, 'shared_creds', ['username', 'password'])
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={stepRefPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    expect(document.body.querySelector('[role="dialog"] [role="status"]')?.textContent).toContain('1 script reference reads it directly')

    // Changing selectedParameter.name at the same parameterIndex resets both scope and removeUnused while open.
    const renamedScript = makeScript({
      data_sources: otherTargetScript.data_sources,
      parameters: [
        { name: 'renamed_user', type: 'file', data_source: 'users', column: 'username', selection: 'sequential' },
        { name: 'password', type: 'file', data_source: 'users', column: 'password', same_line_as: 'renamed_user' },
      ],
    })
    const renamedPlan = analyzeParameterTableSwitch(renamedScript, 0, 'other_creds', ['username', 'password'])
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={otherPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    const removeCheckboxBeforeReset = document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')
    expect(removeCheckboxBeforeReset?.checked).toBe(true)
    await act(async () => {
      removeCheckboxBeforeReset?.click()
    })
    expect(document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')?.checked).toBe(false)
    const renameRadios = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
    await act(async () => {
      renameRadios[1].click()
    })
    expect(renameRadios[1].checked).toBe(true)
    await act(async () => {
      root.render(<ParameterTableSwitchDialog open plan={renamedPlan} fromSourceBlocker="" onCancel={vi.fn()} onConfirm={onConfirm} />)
    })
    const resetRadios = Array.from(document.body.querySelectorAll<HTMLInputElement>('[role="dialog"] input[type="radio"]'))
    expect(resetRadios[0].checked).toBe(true)
    expect(document.body.querySelector<HTMLInputElement>('[role="dialog"] input[type="checkbox"]')?.checked).toBe(true)
  })
})
