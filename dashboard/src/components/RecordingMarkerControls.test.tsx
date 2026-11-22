// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import RecordingMarkerControls from './RecordingMarkerControls'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('RecordingMarkerControls', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it('waits for a marker request before taking another click', async () => {
    let finish: () => void = () => {}
    const onEndTransaction = vi.fn(() => new Promise<void>(resolve => { finish = resolve }))
    await act(async () => root.render(
      <RecordingMarkerControls
        openTransactions={['Login']}
        onStartTransaction={vi.fn(async () => true)}
        onEndTransaction={onEndTransaction}
        onAddNote={vi.fn(async () => true)}
        onInvalid={vi.fn()}
      />,
    ))
    const end = container.querySelector('button[aria-label="End transaction Login"]') as HTMLButtonElement
    await act(async () => {
      end.click()
      end.click()
    })
    expect(onEndTransaction).toHaveBeenCalledTimes(1)
    expect(end.disabled).toBe(true)
    expect((Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add note') as HTMLButtonElement).disabled).toBe(true)
    await act(async () => finish())
    expect(end.disabled).toBe(false)
  })

  it('submits transaction start and note add via form submit (Enter) and validates empty inputs via onInvalid', async () => {
    const onStartTransaction = vi.fn(async () => true)
    const onAddNote = vi.fn(async () => true)
    const onInvalid = vi.fn()
    await act(async () => root.render(
      <RecordingMarkerControls
        openTransactions={[]}
        onStartTransaction={onStartTransaction}
        onEndTransaction={vi.fn()}
        onAddNote={onAddNote}
        onInvalid={onInvalid}
      />,
    ))

    const txnInput = container.querySelector('input[aria-label="Transaction name"]') as HTMLInputElement
    const noteInput = container.querySelector('input[aria-label="Note"]') as HTMLInputElement
    const txnForm = txnInput.closest('form') as HTMLFormElement
    const noteForm = noteInput.closest('form') as HTMLFormElement
    expect(txnForm).not.toBeNull()
    expect(noteForm).not.toBeNull()
    expect((txnForm.querySelector('button[type="submit"]') as HTMLButtonElement).textContent).toBe('Start transaction')
    expect((noteForm.querySelector('button[type="submit"]') as HTMLButtonElement).textContent).toBe('Add note')

    const setValue = (input: HTMLInputElement, value: string) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
      input.dispatchEvent(new Event('input', { bubbles: true }))
    }

    // Empty form submission triggers onInvalid without calling handlers
    await act(async () => {
      txnForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onInvalid).toHaveBeenCalledWith('Enter a transaction name')
    expect(onStartTransaction).not.toHaveBeenCalled()

    await act(async () => {
      noteForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onInvalid).toHaveBeenCalledWith('Enter a note')
    expect(onAddNote).not.toHaveBeenCalled()

    // Non-empty form submission trims, invokes handler, and clears input
    await act(async () => setValue(txnInput, '  Checkout  '))
    await act(async () => {
      txnForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onStartTransaction).toHaveBeenCalledWith('Checkout')
    expect(txnInput.value).toBe('')

    await act(async () => setValue(noteInput, '  Verify receipt  '))
    await act(async () => {
      noteForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onAddNote).toHaveBeenCalledWith('Verify receipt')
    expect(noteInput.value).toBe('')
  })

  it('ignores repeated form submits while a marker request is in flight', async () => {
    let finish!: (ok: boolean) => void
    const onStartTransaction = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    const onInvalid = vi.fn()
    await act(async () => root.render(
      <RecordingMarkerControls
        openTransactions={[]}
        onStartTransaction={onStartTransaction}
        onEndTransaction={vi.fn()}
        onAddNote={vi.fn(async () => true)}
        onInvalid={onInvalid}
      />,
    ))

    const txnInput = container.querySelector('input[aria-label="Transaction name"]') as HTMLInputElement
    const noteInput = container.querySelector('input[aria-label="Note"]') as HTMLInputElement
    const txnForm = txnInput.closest('form') as HTMLFormElement
    const noteForm = noteInput.closest('form') as HTMLFormElement

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(txnInput, 'Login')
      txnInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      txnForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      txnForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
      noteForm.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
    })
    expect(onStartTransaction).toHaveBeenCalledTimes(1)
    expect(onInvalid).not.toHaveBeenCalled()

    await act(async () => finish(true))
    expect(txnInput.value).toBe('')
  })
})
