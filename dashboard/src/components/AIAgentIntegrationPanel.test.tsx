// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DashboardAIAgentSettings } from '../types/settings'
import AIAgentIntegrationPanel from './AIAgentIntegrationPanel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mocks = vi.hoisted(() => ({
  testAIAgentConnection: vi.fn(),
  putAIAgentCredentials: vi.fn(),
  deleteAIAgentCredentials: vi.fn(),
}))

vi.mock('../hooks/api/useAIAgentApi', () => ({
  useAIAgentApi: () => mocks,
}))

const baseSettings: DashboardAIAgentSettings = {
  enabled: true,
  provider: 'openai_compatible',
  base_url: 'https://llm.example.test/v1',
  model: 'gpt-4o-mini',
  timeout_seconds: 30,
  max_tokens: 2048,
  has_stored_api_key: false,
  key_storage_available: true,
}

describe('AIAgentIntegrationPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    mocks.testAIAgentConnection.mockReset()
    mocks.putAIAgentCredentials.mockReset()
    mocks.deleteAIAgentCredentials.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('edits fields through onChange including temperature 0 and cleared optional numbers', async () => {
    const onChange = vi.fn()
    await act(async () => {
      root.render(<AIAgentIntegrationPanel value={baseSettings} onChange={onChange} />)
    })

    const modelInput = container.querySelector('input[aria-label="AI agent model"]') as HTMLInputElement
    const tempInput = container.querySelector('input[aria-label="AI agent temperature"]') as HTMLInputElement
    const timeoutInput = container.querySelector('input[aria-label="AI agent timeout seconds"]') as HTMLInputElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set

    await act(async () => {
      nativeSetter?.call(modelInput, 'gpt-4.1-mini')
      modelInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ model: 'gpt-4.1-mini' }))

    await act(async () => {
      nativeSetter?.call(tempInput, '0')
      tempInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ temperature: 0 }))

    await act(async () => {
      nativeSetter?.call(timeoutInput, '')
      timeoutInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ timeout_seconds: undefined }))
  })

  it('saves and deletes the write-only API key without echoing it back', async () => {
    mocks.putAIAgentCredentials.mockResolvedValue({ ok: true, has_stored_api_key: true })
    mocks.deleteAIAgentCredentials.mockResolvedValue({ ok: true, has_stored_api_key: false })
    const onCredentialsChanged = vi.fn()

    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={baseSettings}
          onChange={vi.fn()}
          onCredentialsChanged={onCredentialsChanged}
        />,
      )
    })

    const keyInput = container.querySelector('input[aria-label="AI agent stored API key"]') as HTMLInputElement
    const nativeSetter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
    await act(async () => {
      nativeSetter?.call(keyInput, 'sk-secret-value')
      keyInput.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const saveBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Save API key')) as HTMLButtonElement
    await act(async () => {
      saveBtn.click()
    })

    expect(mocks.putAIAgentCredentials).toHaveBeenCalledWith('sk-secret-value')
    expect(onCredentialsChanged).toHaveBeenCalledWith(true)
    expect(keyInput.value).toBe('')

    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={{ ...baseSettings, has_stored_api_key: true }}
          onChange={vi.fn()}
          onCredentialsChanged={onCredentialsChanged}
        />,
      )
    })

    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
    const removeBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Remove key')) as HTMLButtonElement
    await act(async () => {
      removeBtn.click()
    })
    expect(confirmSpy).toHaveBeenCalledTimes(1)
    expect(mocks.deleteAIAgentCredentials).not.toHaveBeenCalled()

    await act(async () => {
      removeBtn.click()
    })
    confirmSpy.mockRestore()
    expect(mocks.deleteAIAgentCredentials).toHaveBeenCalledTimes(1)
    expect(onCredentialsChanged).toHaveBeenCalledWith(false)
  })

  it('disables key storage when controller key wrapping is unavailable or settings have unsaved changes', async () => {
    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={{ ...baseSettings, key_storage_available: false }}
          onChange={vi.fn()}
        />,
      )
    })
    const keyInput = container.querySelector('input[aria-label="AI agent stored API key"]') as HTMLInputElement
    expect(keyInput.disabled).toBe(true)
    expect(container.textContent).toContain('Key storage unavailable on controller')

    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={baseSettings}
          onChange={vi.fn()}
          hasUnsavedChanges
        />,
      )
    })
    const saveBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Save API key')) as HTMLButtonElement
    const testBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Test connection')) as HTMLButtonElement
    expect(saveBtn.disabled).toBe(true)
    expect(testBtn.disabled).toBe(true)
  })

  it('runs Test connection and displays OK and failure results', async () => {
    mocks.testAIAgentConnection.mockResolvedValueOnce({
      ok: true,
      provider: 'openai_compatible',
      model: 'gpt-4o-mini',
      latency_ms: 42,
    })

    await act(async () => {
      root.render(<AIAgentIntegrationPanel value={baseSettings} onChange={vi.fn()} />)
    })

    const testBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent?.includes('Test connection')) as HTMLButtonElement
    await act(async () => {
      testBtn.click()
    })

    expect(mocks.testAIAgentConnection).toHaveBeenCalledTimes(1)
    const okNode = container.querySelector('[data-testid="ai-agent-test-result"]')
    expect(okNode?.textContent).toContain('Connection OK')
    expect(okNode?.textContent).toContain('42 ms')

    mocks.testAIAgentConnection.mockResolvedValueOnce({
      ok: false,
      error: 'AI provider rejected the configured credentials (HTTP 401)',
    })
    await act(async () => {
      testBtn.click()
    })
    const failNode = container.querySelector('[data-testid="ai-agent-test-result"]')
    expect(failNode?.textContent).toContain('Connection failed')
    expect(failNode?.textContent).toContain('HTTP 401')
  })

  it('supports switching providers, auto-updating default base URLs while preserving custom endpoints, and caps Anthropic temperature at 1', async () => {
    const onChange = vi.fn()
    const onFieldBlur = vi.fn()
    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={{ ...baseSettings, base_url: 'https://api.openai.com/v1', temperature: 1.5 }}
          onChange={onChange}
          onFieldBlur={onFieldBlur}
        />,
      )
    })

    const providerSelect = container.querySelector('select[aria-label="AI agent provider"]') as HTMLSelectElement
    const options = Array.from(providerSelect.options).map(o => o.value)
    expect(options).toEqual(['openai_compatible', 'anthropic', 'gemini'])
    expect(container.textContent).toContain('Author and Debug surfaces')
    expect(container.textContent).toContain('parameter and dataset schema names')
    expect(container.textContent).toContain('Never sent: literal URLs or paths, request/response bodies, headers, cookies, dataset rows, parameter values')

    const nativeSelectSetter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')?.set
    await act(async () => {
      nativeSelectSetter?.call(providerSelect, 'anthropic')
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onFieldBlur).toHaveBeenCalledWith('ai_agent.temperature')
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
      provider: 'anthropic',
      base_url: 'https://api.anthropic.com/v1',
    }))

    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={{ ...baseSettings, provider: 'anthropic', base_url: 'https://proxy.corp.internal/ai' }}
          onChange={onChange}
        />,
      )
    })
    const tempInput = container.querySelector('input[aria-label="AI agent temperature"]') as HTMLInputElement
    expect(tempInput.max).toBe('1')
    await act(async () => {
      nativeSelectSetter?.call(providerSelect, 'gemini')
      providerSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({
      provider: 'gemini',
      base_url: 'https://proxy.corp.internal/ai',
    }))
  })

  it('wires htmlFor labels, fallback aria-describedby descriptions, error alerts, and onFieldBlur', async () => {
    const onFieldBlur = vi.fn()
    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={baseSettings}
          onChange={vi.fn()}
          onFieldBlur={onFieldBlur}
          fieldIssues={() => []}
        />,
      )
    })

    const modelLabel = Array.from(container.querySelectorAll('label.setting-label')).find(l => l.textContent === 'Model') as HTMLLabelElement
    const modelInput = container.querySelector('input[aria-label="AI agent model"]') as HTMLInputElement
    expect(modelLabel.htmlFor).toBe(modelInput.id)
    const defaultDescId = modelInput.getAttribute('aria-describedby')
    expect(defaultDescId).toBeTruthy()
    expect(document.getElementById(defaultDescId!)?.textContent).toContain('Model identifier forwarded')

    await act(async () => {
      modelInput.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(onFieldBlur).toHaveBeenCalledWith('ai_agent.model')

    await act(async () => {
      root.render(
        <AIAgentIntegrationPanel
          value={{ ...baseSettings, model: '' }}
          onChange={vi.fn()}
          onFieldBlur={onFieldBlur}
          fieldIssues={field => (field === 'ai_agent.model' ? ['Model name is required when AI agent is enabled.'] : [])}
        />,
      )
    })
    const updatedModelInput = container.querySelector('input[aria-label="AI agent model"]') as HTMLInputElement
    expect(updatedModelInput.getAttribute('aria-invalid')).toBe('true')
    expect(updatedModelInput.getAttribute('aria-describedby')).toBe('settings-issue-ai_agent.model')
    expect(document.getElementById('settings-issue-ai_agent.model')?.textContent).toContain('Model name is required')
  })
})
