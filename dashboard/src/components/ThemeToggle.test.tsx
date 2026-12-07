// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ThemeToggle from './ThemeToggle'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('ThemeToggle', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  it('renders a radiogroup of circle color swatches and requests theme changes', async () => {
    const onThemeChange = vi.fn()

    await act(async () => {
      root.render(<ThemeToggle theme="solarized-dark" onThemeChange={onThemeChange} />)
    })

    const group = container.querySelector('[role="radiogroup"][aria-label="Dashboard color theme"]')
    expect(group).toBeTruthy()
    expect(container.querySelector('select')).toBeNull()

    const radios = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="radio"]'))
    expect(radios).toHaveLength(6)
    expect(radios.map(el => el.getAttribute('data-theme-option'))).toEqual([
      'system',
      'dark',
      'light',
      'solarized-dark',
      'solarized-light',
      'monokai-dimmed',
    ])

    for (const radio of radios) {
      expect(radio.querySelector('svg.theme-swatch-icon')).toBeTruthy()
      expect(radio.hasAttribute('title')).toBe(false)
      const active = radio.getAttribute('data-theme-option') === 'solarized-dark'
      expect(radio.getAttribute('aria-checked')).toBe(String(active))
      expect(radio.tabIndex).toBe(active ? 0 : -1)
    }

    const lightRadio = container.querySelector<HTMLButtonElement>('[data-theme-option="light"]')
    expect(lightRadio).toBeTruthy()
    await act(async () => {
      lightRadio?.click()
    })
    expect(onThemeChange).toHaveBeenCalledWith('light')
  })

  it('supports arrow/home/end keyboard navigation and accessible tooltips', async () => {
    const onThemeChange = vi.fn()

    await act(async () => {
      root.render(<ThemeToggle theme="dark" onThemeChange={onThemeChange} />)
    })

    const darkRadio = container.querySelector<HTMLButtonElement>('[data-theme-option="dark"]')!
    await act(async () => {
      darkRadio.focus()
    })
    const tooltip = container.querySelector('[role="tooltip"]')
    expect(tooltip?.textContent).toBe('Dark Theme')
    expect(tooltip?.id).toBeTruthy()
    expect(darkRadio.getAttribute('aria-describedby')).toBe(tooltip?.id)

    await act(async () => {
      darkRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(onThemeChange).toHaveBeenCalledWith('light')
    expect(document.activeElement?.getAttribute('data-theme-option')).toBe('light')

    const lightRadio = container.querySelector<HTMLButtonElement>('[data-theme-option="light"]')!
    await act(async () => {
      lightRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    })
    expect(onThemeChange).toHaveBeenLastCalledWith('dark')
    expect(document.activeElement?.getAttribute('data-theme-option')).toBe('dark')

    await act(async () => {
      darkRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }))
    })
    expect(onThemeChange).toHaveBeenLastCalledWith('monokai-dimmed')
    expect(document.activeElement?.getAttribute('data-theme-option')).toBe('monokai-dimmed')

    const lastRadio = container.querySelector<HTMLButtonElement>('[data-theme-option="monokai-dimmed"]')!
    await act(async () => {
      lastRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
    })
    expect(onThemeChange).toHaveBeenLastCalledWith('system')
    expect(document.activeElement?.getAttribute('data-theme-option')).toBe('system')

    const systemRadio = container.querySelector<HTMLButtonElement>('[data-theme-option="system"]')!
    await act(async () => {
      systemRadio.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    })
    expect(container.querySelector('[role="tooltip"]')).toBeNull()
  })
})
