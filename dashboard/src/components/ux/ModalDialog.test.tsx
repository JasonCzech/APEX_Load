// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ModalDialog from './ModalDialog'

vi.unmock('./DialogLayer')
vi.unmock('./confirmAction')

describe('ModalDialog', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('renders size tiers inside DialogLayer and closes on Escape and backdrop click', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <ModalDialog open title="Scenario group" size="xl" onClose={onClose} footer={<button type="button">Cancel</button>}>
          <p>Modal content</p>
        </ModalDialog>,
      )
    })

    const layer = document.body.querySelector('.ux-dialog-layer')
    const dialog = layer?.querySelector('.ux-modal-dialog.ux-modal-dialog--xl')
    expect(dialog).not.toBeNull()
    expect(dialog?.getAttribute('role')).toBe('dialog')
    expect(dialog?.getAttribute('aria-modal')).toBe('true')
    expect(dialog?.querySelector('.ux-modal-title')?.textContent).toBe('Scenario group')
    expect(dialog?.querySelector('.ux-modal-footer button')?.textContent).toBe('Cancel')

    const backdrop = layer?.querySelector('.ux-modal-backdrop') as HTMLElement
    await act(async () => {
      backdrop.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(1)

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onClose).toHaveBeenCalledTimes(2)
  })

  it('does not render when closed', async () => {
    await act(async () => {
      root.render(
        <ModalDialog open={false} title="Hidden" onClose={vi.fn()}>
          <p>Hidden</p>
        </ModalDialog>,
      )
    })
    expect(document.body.querySelector('.ux-modal-dialog')).toBeNull()
  })

  it('ignores discard confirmation if the dialog closes or becomes busy before confirmAction settles', async () => {
    const onClose = vi.fn()
    await act(async () => {
      root.render(
        <ModalDialog open hasUnsavedChanges title="Guarded" onClose={onClose}>
          <p>Body</p>
        </ModalDialog>,
      )
    })

    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await Promise.resolve()
    })
    const discardBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.ux-confirmation button'))
      .find(b => b.textContent === 'Discard')!
    expect(discardBtn).toBeTruthy()

    await act(async () => {
      root.render(
        <ModalDialog open busy hasUnsavedChanges title="Guarded" onClose={onClose}>
          <p>Body</p>
        </ModalDialog>,
      )
    })
    await act(async () => {
      discardBtn.click()
    })
    expect(onClose).not.toHaveBeenCalled()
  })

  it('keeps the dialog root stable and retains Tab focus trapping when onSubmit toggles off', async () => {
    await act(async () => {
      root.render(
        <ModalDialog
          open
          title="Multi-step"
          onClose={vi.fn()}
          onSubmit={event => event.preventDefault()}
          footer={<button type="submit">Continue</button>}
        >
          <p>Step 1</p>
        </ModalDialog>,
      )
    })
    const initialDialog = document.body.querySelector<HTMLElement>('.ux-modal-dialog')!
    expect(initialDialog.tagName).toBe('DIV')
    expect(initialDialog.getAttribute('tabindex')).toBe('-1')
    expect(initialDialog.querySelector('form.ux-modal-form')).toBeTruthy()
    // Let the opening focus timer finish before replacing the form and testing Tab.
    await vi.waitFor(() => {
      expect(document.activeElement).toBe(initialDialog.querySelector('button[aria-label="Close"]'))
    })

    await act(async () => {
      root.render(
        <ModalDialog
          open
          title="Confirm step"
          onClose={vi.fn()}
          footer={<button type="button">Confirm</button>}
        >
          <p>Step 2</p>
        </ModalDialog>,
      )
    })
    const nextDialog = document.body.querySelector<HTMLElement>('.ux-modal-dialog')!
    expect(nextDialog).toBe(initialDialog)
    expect(nextDialog.getAttribute('tabindex')).toBe('-1')
    expect(nextDialog.querySelector('form.ux-modal-form')).toBeNull()

    const closeBtn = Array.from(nextDialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Close')!
    const confirmBtn = Array.from(nextDialog.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Confirm')!
    closeBtn.focus()
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(confirmBtn)
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    })
    expect(document.activeElement).toBe(closeBtn)
  })
})
