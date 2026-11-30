// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TransactionRemoveDialog from './TransactionRemoveDialog'
import type { RemoveSubTransactionsMode } from './outlineTransactionEdits'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('TransactionRemoveDialog', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
  })

  it('defaults to keeping sub-transactions, reassures actions stay, and submits the chosen mode', () => {
    const onConfirm = vi.fn<(mode: RemoveSubTransactionsMode) => void>()
    const onCancel = vi.fn<(returnFocus: boolean) => void>()
    act(() => {
      root.render(
        <TransactionRemoveDialog
          kind="transaction"
          label="Checkout"
          point={{ x: 60, y: 80 }}
          subTransactions={2}
          nestedTransactions={0}
          onConfirm={onConfirm}
          onCancel={onCancel}
        />,
      )
    })

    const dialog = document.querySelector<HTMLFormElement>('form[role="dialog"]')!
    expect(dialog.querySelector('h3')?.textContent).toBe('Remove transaction')
    expect(dialog.textContent).toContain('Remove “Checkout”? Actions inside are kept.')

    const radios = Array.from(dialog.querySelectorAll<HTMLInputElement>('input[type="radio"]'))
    expect(radios).toHaveLength(2)
    expect(radios[0].checked).toBe(true)
    expect(document.activeElement).toBe(radios[0])
    expect(dialog.textContent).toContain('Remove transaction only')
    expect(dialog.textContent).toContain('Remove transaction and sub-transactions')

    act(() => { dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!.click() })
    expect(onConfirm).toHaveBeenCalledWith('keep')

    act(() => { radios[1].click() })
    expect(radios[1].checked).toBe(true)
    act(() => { dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!.click() })
    expect(onConfirm).toHaveBeenLastCalledWith('remove')
  })

  it('cancels with returnFocus on Cancel or Escape and without on outside pointerdown', () => {
    const onConfirm = vi.fn<(mode: RemoveSubTransactionsMode) => void>()
    const onCancel = vi.fn<(returnFocus: boolean) => void>()
    act(() => {
      root.render(
        <TransactionRemoveDialog
          kind="subtransaction"
          label="Submit"
          point={{ x: 60, y: 80 }}
          subTransactions={1}
          nestedTransactions={1}
          onConfirm={onConfirm}
          onCancel={onCancel}
        />,
      )
    })

    const dialog = document.querySelector<HTMLFormElement>('form[role="dialog"]')!
    expect(dialog.querySelector('h3')?.textContent).toBe('Remove sub-transaction')
    expect(dialog.textContent).toContain('Remove sub-transaction only')
    expect(dialog.textContent).toContain('Remove sub-transaction and all sub-transactions')

    act(() => {
      dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    })
    expect(onCancel).toHaveBeenCalledWith(true)

    act(() => {
      Array.from(dialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Cancel')!.click()
    })
    expect(onCancel).toHaveBeenCalledTimes(2)
    expect(onCancel).toHaveBeenLastCalledWith(true)

    act(() => {
      document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    })
    expect(onCancel).toHaveBeenLastCalledWith(false)
  })
})
