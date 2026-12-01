// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SegmentedControl from './SegmentedControl'

describe('SegmentedControl', () => {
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

  it('renders accessible pressed states and triggers change on unselected options', async () => {
    const onChange = vi.fn()
    await act(async () => {
      root.render(
        <SegmentedControl
          ariaLabel="Report lens"
          value="engineer"
          options={[
            { value: 'executive', label: 'Executive', badge: 2 },
            { value: 'engineer', label: 'Engineer' },
            { value: 'raw', label: 'Raw', disabled: true },
          ]}
          onChange={onChange}
        />,
      )
    })

    const group = host.querySelector('[role="group"]')
    expect(group?.getAttribute('aria-label')).toBe('Report lens')
    const buttons = Array.from(host.querySelectorAll<HTMLButtonElement>('button'))
    expect(buttons.map(btn => btn.getAttribute('aria-pressed'))).toEqual(['false', 'true', 'false'])
    expect(buttons[0].querySelector('.ux-segmented-badge')?.textContent).toBe('2')

    await act(async () => buttons[1].click())
    expect(onChange).not.toHaveBeenCalled()

    await act(async () => buttons[2].click())
    expect(onChange).not.toHaveBeenCalled()

    await act(async () => buttons[0].click())
    expect(onChange).toHaveBeenCalledWith('executive')
  })
})
