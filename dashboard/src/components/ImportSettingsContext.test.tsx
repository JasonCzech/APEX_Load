// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ImportRuntimeSettingsTable from './ImportRuntimeSettingsTable'
import { ImportSettingsProvider } from './ImportSettingsContext'

// Opens a canonical group of the import review's runtime table.
const openGroup = (container: HTMLElement, name: string) => act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith(name))!.click())

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => ({
  ...await importOriginal<typeof import('../hooks/apiClient')>(),
  request: mocks.request,
}))

// The table also loads the served field list (GET); these tests count the apply POSTs.
const postCalls = () => mocks.request.mock.calls.filter(call => call[0] === '/scripts/import/settings')

describe('ImportSettingsContext out-of-catalog (imported) select handling', () => {
  it('labels an imported database driver the build cannot run with the shared not-supported wording', async () => {
    const draft: ScriptDefinition = {
      name: 'Imported ODBC draft',
      version: '1.0',
      protocol: 'database',
      config: { base_url: '', database: { driver: 'odbc', dsn: '{{secret.database_dsn}}' } },
      actions: [],
    }
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={vi.fn()} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })
      await openGroup(container, 'Target & identity')
      const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Edit Target & identity')!
      expect(editButton).toBeTruthy()
      await act(async () => editButton.click())
      const driverSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Database: Database driver"]')!
      expect(driverSelect).toBeTruthy()
      expect(driverSelect.value).toBe('odbc')
      const labels = Array.from(driverSelect.options).map(option => option.textContent)
      expect(labels).toContain('odbc (stored value, not supported here)')
      expect(labels).not.toContain('odbc (imported)')
    } finally {
      await act(async () => root.unmount())
      container.remove()
    }
  })

  it('keeps an out-of-catalog (imported) option selectable and drops it from staged changes when re-selected', async () => {
    const draft: ScriptDefinition = {
      name: 'Legacy HTTP version draft',
      version: '1.0',
      protocol: 'http',
      config: {
        base_url: 'https://example.test',
        http: {
          version: '1.0',
          request_timeout_ms: 3000,
        },
      },
      actions: [],
    }
    const onApplied = vi.fn()
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={onApplied} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })

      await openGroup(container, 'Transport & connections')
      const editHttpButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Edit Transport & connections')!
      await act(async () => editHttpButton.click())

      const versionSelect = container.querySelector<HTMLSelectElement>('select[aria-label="HTTP: HTTP version"]')!
      expect(versionSelect).toBeTruthy()
      expect(versionSelect.value).toBe('1.0')
      expect(Array.from(versionSelect.options).map(option => option.textContent)).toContain('1.0 (imported)')

      // Switch to a valid catalog option ('1.1'); the '1.0 (imported)' option remains available.
      await act(async () => {
        versionSelect.value = '1.1'
        versionSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(versionSelect.value).toBe('1.1')
      expect(Array.from(versionSelect.options).map(option => option.textContent)).toContain('1.0 (imported)')

      // Re-select '1.0 (imported)' while also changing timeout; 'config.http.version' must be removed from changes
      // so /scripts/import/settings is not sent the out-of-catalog '1.0' value (which would fail with HTTP 422).
      await act(async () => {
        versionSelect.value = '1.0'
        versionSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(versionSelect.value).toBe('1.0')

      const timeoutInput = container.querySelector<HTMLInputElement>('input[aria-label="HTTP: Request timeout (ms)"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(timeoutInput, '4500')
        timeoutInput.dispatchEvent(new Event('input', { bubbles: true }))
      })

      mocks.request.mockResolvedValueOnce({
        script: {
          ...draft,
          config: {
            ...draft.config,
            http: { ...draft.config.http, request_timeout_ms: 4500 },
          },
        },
        findings: [],
        readiness: {},
        secret_binding_requirements: [],
      })

      const applyHttpButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Apply Transport & connections')!
      await act(async () => applyHttpButton.click())

      expect(postCalls()).toHaveLength(1)
      const requestBody = JSON.parse(postCalls()[0][1].body as string) as {
        changes: Array<{ path: string, value: unknown }>
      }
      expect(requestBody.changes).toEqual([
        { path: 'config.http.request_timeout_ms', value: 4500 },
      ])
      expect(onApplied).toHaveBeenCalledOnce()
    } finally {
      await act(async () => root.unmount())
      container.remove()
      mocks.request.mockReset()
    }
  })

  it('normalizes canonical Target & identity edits to category target_identity for POST /scripts/import/settings', async () => {
    const draft: ScriptDefinition = {
      name: 'Base URL edit draft',
      version: '1.0',
      protocol: 'http',
      config: {
        base_url: 'https://old.example.test',
      },
      actions: [],
    }
    const onApplied = vi.fn()
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={onApplied} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })

      const targetGroupButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button'))
        .find(button => button.textContent?.startsWith('Target & identity'))!
      await act(async () => targetGroupButton.click())

      const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Edit Target & identity')!
      await act(async () => editButton.click())

      const baseUrlInput = container.querySelector<HTMLInputElement>('input[aria-label="Target & identity: Base URL"]')!
      expect(baseUrlInput).toBeTruthy()
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(baseUrlInput, 'https://new.example.test')
        baseUrlInput.dispatchEvent(new Event('input', { bubbles: true }))
      })

      mocks.request.mockResolvedValueOnce({
        script: {
          ...draft,
          config: { ...draft.config, base_url: 'https://new.example.test' },
        },
        findings: [],
        readiness: { replay_ready: true, promotion_ready: true },
        secret_binding_requirements: [],
      })

      const applyButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent === 'Apply Target & identity')!
      await act(async () => applyButton.click())

      expect(postCalls()).toHaveLength(1)
      const requestBody = JSON.parse(postCalls()[0][1].body as string) as {
        category: string
        changes: Array<{ path: string; value: unknown }>
      }
      expect(requestBody.category).toBe('target_identity')
      expect(requestBody.changes).toEqual([{ path: 'config.base_url', value: 'https://new.example.test' }])
      expect(onApplied).toHaveBeenCalledOnce()
    } finally {
      await act(async () => root.unmount())
      container.remove()
      mocks.request.mockReset()
    }
  })
})

describe('ImportRuntimeSettingsTable pending edits', () => {
  it('copies only the draft settings, not its steps, to show a pending edit', async () => {
    const draft: ScriptDefinition = {
      name: 'Large draft',
      version: '1.0',
      protocol: 'http',
      config: { base_url: 'https://old.example.test' },
      actions: Array.from({ length: 50 }, (_, index) => ({ name: `Step ${index}`, type: 'GET', target: `/item/${index}` })),
    }
    const clone = vi.spyOn(globalThis, 'structuredClone')
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={vi.fn()} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })
      const targetGroupButton = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button'))
        .find(button => button.textContent?.startsWith('Target & identity'))!
      await act(async () => targetGroupButton.click())
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit Target & identity')!.click())
      const baseUrlInput = container.querySelector<HTMLInputElement>('input[aria-label="Target & identity: Base URL"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(baseUrlInput, 'https://new.example.test')
        baseUrlInput.dispatchEvent(new Event('input', { bubbles: true }))
      })
      expect(container.querySelector<HTMLInputElement>('input[aria-label="Target & identity: Base URL"]')!.value).toBe('https://new.example.test')
      expect(clone).toHaveBeenCalled()
      expect(clone.mock.calls.filter(([value]) => value === draft || (value as { actions?: unknown })?.actions === draft.actions)).toEqual([])
      expect(draft.config.base_url).toBe('https://old.example.test')
    } finally {
      clone.mockRestore()
      await act(async () => root.unmount())
      container.remove()
      mocks.request.mockReset()
    }
  })
})

describe('ImportSettingsContext list (lines) settings', () => {
  it('trims lines, drops blank ones and sends a cleared list as unset', async () => {
    const draft: ScriptDefinition = {
      name: 'Kafka draft',
      version: '1.0',
      protocol: 'kafka',
      config: { base_url: '', kafka: { brokers: ['broker-1.example.test:9092'], topic: 'orders' } },
      actions: [],
    }
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    const typeInto = async (textarea: HTMLTextAreaElement, value: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, value)
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const apply = async () => {
      mocks.request.mockResolvedValueOnce({ script: draft, findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] })
      const applyButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply Target & identity')!
      await act(async () => applyButton.click())
      const calls = postCalls()
      return (JSON.parse(calls[calls.length - 1][1].body as string) as { changes: Array<{ path: string; value: unknown }> }).changes
    }
    const openEditor = async () => {
      await openGroup(container, 'Target & identity')
      const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit Target & identity')!
      await act(async () => editButton.click())
      const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Kafka: Brokers (one per line)"]')!
      expect(textarea).toBeTruthy()
      return textarea
    }
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={vi.fn()} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })
      let textarea = await openEditor()
      await typeInto(textarea, 'broker-1.example.test:9092\n')
      // The raw text (with the new line) stays while typing.
      expect(textarea.value).toBe('broker-1.example.test:9092\n')
      await typeInto(textarea, '  broker-1.example.test:9092 \n\nbroker-2.example.test:9092\n')
      expect(await apply()).toEqual([{ path: 'config.kafka.brokers', value: ['broker-1.example.test:9092', 'broker-2.example.test:9092'] }])

      textarea = await openEditor()
      await typeInto(textarea, '\n  \n')
      expect(await apply()).toEqual([{ path: 'config.kafka.brokers', value: null }])
    } finally {
      await act(async () => root.unmount())
      container.remove()
      mocks.request.mockReset()
    }
  })
})

describe('ImportSettingsContext clear-only settings', () => {
  it('shows java_http.object_schema as a stored value with a remove action and no free-text entry', async () => {
    const draft: ScriptDefinition = {
      name: 'Java HTTP draft',
      version: '1.0',
      protocol: 'java_http',
      config: { base_url: 'https://example.test', java_http: { codec: 'java_serialized_object_base64', object_schema: 'com.example.Order' } },
      actions: [],
    }
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    try {
      await act(async () => {
        root.render(
          <ImportSettingsProvider script={draft} disabled={false} onApplied={vi.fn()} onBusyChange={vi.fn()}>
            <ImportRuntimeSettingsTable script={draft} />
          </ImportSettingsProvider>,
        )
      })
      await openGroup(container, 'Protocol behavior & session')
      const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit Protocol behavior & session')!
      await act(async () => editButton.click())
      const label = 'Java HTTP: Java object class or schema'
      expect(container.querySelector(`input[aria-label="${label}"], textarea[aria-label="${label}"], select[aria-label="${label}"]`)).toBeNull()
      const remove = container.querySelector<HTMLButtonElement>(`button[aria-label="Remove value: ${label}"]`)!
      expect(remove).toBeTruthy()
      expect(remove.closest('label')?.textContent).toContain('com.example.Order')
      await act(async () => remove.click())
      // Removed, the field still offers no entry to type a value back.
      expect(container.querySelector(`input[aria-label="${label}"], textarea[aria-label="${label}"]`)).toBeNull()
      mocks.request.mockResolvedValueOnce({ script: draft, findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] })
      const applyButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply Protocol behavior & session')!
      await act(async () => applyButton.click())
      const calls = postCalls()
      expect((JSON.parse(calls[calls.length - 1][1].body as string) as { changes: unknown[] }).changes).toEqual([{ path: 'config.java_http.object_schema', value: null }])
    } finally {
      await act(async () => root.unmount())
      container.remove()
      mocks.request.mockReset()
    }
  })
})
