// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DebugReadOnlyBanner from './DebugReadOnlyBanner'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('DebugReadOnlyBanner', () => {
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

  it('says editing is off and offers Author', async () => {
    const onEditInAuthor = vi.fn()
    await act(async () => {
      root.render(<DebugReadOnlyBanner onEditInAuthor={onEditInAuthor} />)
    })

    const banner = container.querySelector('[role="status"]')!
    expect(banner.textContent).toContain('Editing is off while debugging. Switch to Author to change the script.')
    expect(banner.querySelector('.debug-readonly-note')).toBeNull()

    const button = Array.from(banner.querySelectorAll<HTMLButtonElement>('button')).find(
      item => item.textContent?.trim() === 'Edit in Author',
    )!
    await act(async () => {
      button.click()
    })
    expect(onEditInAuthor).toHaveBeenCalledTimes(1)

    await act(async () => {
      root.render(<DebugReadOnlyBanner onEditInAuthor={onEditInAuthor} note="n" />)
    })
    expect(container.querySelector('.debug-readonly-note')?.textContent).toBe('n')
  })
})
