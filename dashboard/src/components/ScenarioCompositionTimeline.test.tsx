// @vitest-environment jsdom

import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { ScenarioCompositionTimeline } from './ScenarioCompositionTimeline'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ScenarioCompositionTimeline', () => {
  it('selects a group from its timeline row and keeps the editor inside the same control', async () => {
    const onGroupSelect = vi.fn()
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<ScenarioCompositionTimeline duration="3m" groups={[
        { name: 'Immediate', script_id: 'checkout', vusers: 10 },
        { name: 'Later', script_id: 'search', vusers: 5 },
      ]} onOffsetChange={vi.fn()} selectedGroupIndex={1} onGroupSelect={onGroupSelect}>
        <label>VUsers<input type="number" defaultValue={5} /></label>
      </ScenarioCompositionTimeline>)
    })
    const rows = container.querySelectorAll('.composition-track-label')
    expect(rows[1].getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('.composition-group-editor input')).toBeTruthy()
    await act(async () => { rows[0].dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(onGroupSelect).toHaveBeenCalledWith(0)
    await act(async () => root.unmount())
    container.remove()
  })

  it('round-trips a dragged offset through the canonical duration field', async () => {
    const onOffsetChange = vi.fn()
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(<ScenarioCompositionTimeline
        duration="3m"
        groups={[
          { name: 'Immediate', script_id: 'checkout', start_offset: '', vusers: 10 },
          { name: 'Later', script_id: 'search', start_offset: '1m', vusers: 5 },
        ]}
        onOffsetChange={onOffsetChange}
      />)
    })
    const slider = container.querySelector('[aria-label="Start offset for Later"]') as HTMLInputElement
	expect(slider.value).toBe('60')
	await act(async () => {
		Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(slider, '120')
		slider.dispatchEvent(new Event('input', { bubbles: true }))
	})
    expect(onOffsetChange).toHaveBeenCalledWith(1, '2m')
    await act(async () => root.unmount())
    container.remove()
  })

  it('places the active group editor above the timeline ruler and tracks', async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <ScenarioCompositionTimeline
          duration="3m"
          groups={[{ name: 'Checkout', script_id: 'checkout', vusers: 10 }]}
          onOffsetChange={vi.fn()}
          selectedGroupIndex={0}
        >
          <div data-testid="editor-slot">Editor</div>
        </ScenarioCompositionTimeline>,
      )
    })
    const editor = container.querySelector('#scenario-active-group-panel') as HTMLElement
    const ruler = container.querySelector('.composition-timeline-ruler') as HTMLElement
    const tracks = container.querySelector('.composition-tracks') as HTMLElement
    expect(editor).toBeTruthy()
    expect(ruler).toBeTruthy()
    expect(tracks).toBeTruthy()
    expect(editor.compareDocumentPosition(ruler) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(editor.compareDocumentPosition(tracks) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await act(async () => root.unmount())
    container.remove()
  })

  it('filters groups above 10 while preserving true group indices on select and offset edit', async () => {
    const onGroupSelect = vi.fn()
    const onOffsetChange = vi.fn()
    const manyGroups = Array.from({ length: 12 }, (_, idx) => ({
      name: `Group ${idx + 1}`,
      script_id: `script-${idx + 1}`,
      scriptName: idx === 11 ? 'SpecialBillingScript' : `Script${idx + 1}`,
      vusers: 10,
      start_offset: idx === 11 ? '1m' : '',
    }))
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => {
      root.render(
        <ScenarioCompositionTimeline
          duration="10m"
          groups={manyGroups}
          selectedGroupIndex={11}
          onGroupSelect={onGroupSelect}
          onOffsetChange={onOffsetChange}
        />,
      )
    })
    const filterInput = container.querySelector('input[aria-label="Filter groups"]') as HTMLInputElement
    expect(filterInput).toBeTruthy()
    expect(container.querySelector('.composition-filter-meta')?.textContent).toContain('Showing 12 of 12 groups')

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
      setter?.call(filterInput, 'SpecialBilling')
      filterInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const rows = container.querySelectorAll('.composition-track-label')
    expect(rows).toHaveLength(1)
    expect(rows[0].getAttribute('aria-pressed')).toBe('true')
    expect(rows[0].textContent).toContain('Group 12')
    expect(container.querySelector('.composition-filter-meta')?.textContent).toContain('Showing 1 of 12 groups')

    await act(async () => { rows[0].dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(onGroupSelect).toHaveBeenCalledWith(11)

    const slider = container.querySelector('[aria-label="Start offset for Group 12"]') as HTMLInputElement
    expect(slider.getAttribute('aria-valuetext')).toBe('1m')
    await act(async () => {
      slider.dispatchEvent(new KeyboardEvent('keydown', { key: 'PageUp', bubbles: true, cancelable: true }))
    })
    // 10m = 600s -> page step = 10s -> 60s + 10s = 70s = 1m10s
    expect(onGroupSelect).toHaveBeenLastCalledWith(11)
    expect(onOffsetChange).toHaveBeenLastCalledWith(11, '70s')

    // Arrow key events do not trigger the custom PageUp/PageDown jump handler
    await act(async () => {
      slider.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true, cancelable: true }))
    })
    expect(onOffsetChange).toHaveBeenCalledTimes(1)

    await act(async () => root.unmount())
    container.remove()
  })
})
