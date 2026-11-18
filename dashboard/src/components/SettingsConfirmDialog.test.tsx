// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import SettingsConfirmDialog from './SettingsConfirmDialog'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('SettingsConfirmDialog', () => {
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

  it('focuses the Cancel button first rather than the header Close button when opened', async () => {
    const onCancel = vi.fn()
    const onConfirm = vi.fn()
    await act(async () => {
      root.render(
        <SettingsConfirmDialog
          open
          title="Delete Domain"
          confirmLabel="Delete Domain"
          onCancel={onCancel}
          onConfirm={onConfirm}
        >
          <p>Delete domain confirmation.</p>
        </SettingsConfirmDialog>,
      )
    })
    await act(async () => {
      await new Promise(resolve => window.setTimeout(resolve, 0))
    })

    const dialog = document.body.querySelector('[role="dialog"]')!
    const cancelButton = Array.from(dialog.querySelectorAll('button')).find(button => button.textContent === 'Cancel')
    expect(cancelButton).toBeTruthy()
    expect(document.activeElement).toBe(cancelButton)

    await act(async () => {
      dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(onCancel).toHaveBeenCalledTimes(1)
  })
})
