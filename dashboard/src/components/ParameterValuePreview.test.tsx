// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ParameterValuePreview } from './ParameterValuePreview'
import type { ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mockRequest = vi.fn()
vi.mock('../hooks/apiClient', () => ({
  request: (...args: unknown[]) => mockRequest(...args),
}))

const sampleScript: ScriptDefinition = {
  name: 'Preview script',
  version: '1.0',
  protocol: 'http',
  config: { base_url: 'https://example.test' },
  parameters: [{ name: 'account_id', type: 'list', values: ['acct-100'] }],
  actions: [],
}

describe('ParameterValuePreview', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    mockRequest.mockReset()
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('keeps single-line aligned controls and masks values until explicitly revealed', async () => {
    mockRequest.mockResolvedValueOnce({
      value: 'acct-100',
      resolved: true,
      masked: false,
      note: 'Resolved row 1.',
    })

    await act(async () => {
      root.render(<ParameterValuePreview script={sampleScript} name="account_id" />)
    })

    const vuserInput = host.querySelector<HTMLInputElement>('input[aria-label="Preview virtual user"]')!
    expect(vuserInput.value).toBe('1')
    expect(host.querySelector('.parameter-value-preview-row')).toBeTruthy()
    expect(host.querySelector('output')).toBeNull()

    const previewBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Preview value',
    )!
    await act(async () => {
      previewBtn.click()
      await Promise.resolve()
    })

    const output = host.querySelector('output')!
    expect(output.textContent).toBe('••••••••')

    const revealBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Reveal value',
    )!
    expect(revealBtn.getAttribute('aria-pressed')).toBe('false')
    await act(async () => {
      revealBtn.click()
    })
    expect(host.querySelector('output')?.textContent).toBe('acct-100')
    expect(revealBtn.getAttribute('aria-pressed')).toBe('true')
    expect(revealBtn.textContent?.trim()).toBe('Hide value')
  })

  it('never exposes a reveal toggle when the backend marks a credential preview masked', async () => {
    mockRequest.mockResolvedValueOnce({
      value: '',
      resolved: true,
      masked: true,
      note: 'Sealed credential.',
    })

    await act(async () => {
      root.render(<ParameterValuePreview script={sampleScript} name="api_token" />)
    })

    const previewBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.trim() === 'Preview value',
    )!
    await act(async () => {
      previewBtn.click()
      await Promise.resolve()
    })

    expect(host.querySelector('output')?.textContent).toBe('••••••••')
    expect(host.textContent).toContain('Credential-like values stay redacted.')
    const revealBtn = Array.from(host.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.textContent?.includes('Reveal'),
    )
    expect(revealBtn).toBeUndefined()
  })
})
