// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import SampleScriptImport from './SampleScriptImport'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  importSample: vi.fn(),
  uploadImportAsset: vi.fn(),
  createScript: vi.fn(),
  // Keyed creates reach the createScript mock; intent tests assert the key.
  createScriptKeyed: vi.fn(async (...args: [script: unknown, projectId?: string, folderId?: string | null, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScript(args[0], args[1], args[2]) })),
  commitGenericImportBatch: vi.fn(),
  applySecretBindings: vi.fn(),
  discardImportSecretSession: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

const clientMocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async importOriginal => {
  const original = await importOriginal<typeof import('../hooks/apiClient')>()
  clientMocks.request.mockImplementation(original.request)
  return { ...original, request: clientMocks.request }
})

vi.mock('./LinkedCodePane', () => ({
  default: ({ value, ariaLabel }: { value: string; ariaLabel?: string }) => (
    <pre aria-label={ariaLabel}>{value}</pre>
  ),
}))

describe('SampleScriptImport', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    apiMock.importSample.mockResolvedValue({
      script: {
        name: 'POST_v1_session',
        protocol: 'http',
        config: {
          base_url: 'https://api.example.com',
        },
        actions: [
          {
            name: '01 - POST v1 session',
            extractors: [],
          },
        ],
      },
      warnings: ['no reusable correlation values were detected across the provided samples'],
      correlations: [
        {
          name: 'session_id',
          source: 'response',
          expression: '$.sessionId',
          sample_value: 'session-12345',
          found_in_step: 1,
          used_in_steps: [2],
        },
      ],
      stats: {
        format: 'rest_json',
        total_requests: 1,
        converted_actions: 1,
        assertions: 1,
        extractors: 1,
        correlations_detected: 1,
      },
      source_review: {
        source_files: [{ path: 'sample.json', language: 'json', content: '{"requests":[]}' }],
        mappings: [{ id: 'sample-request', source_file: 'sample.json', start_line: 1, function: 'rest_json_request', target_path: 'actions[0]', target_name: '01 - POST v1 session', target_kind: 'action', status: 'converted' }],
      },
    })
    apiMock.createScript.mockImplementation(async (script: { name?: string; protocol?: string; version?: string }) => ({
      id: 'script-1',
      name: script.name || 'Saved Script',
      protocol: script.protocol || 'http',
      version: script.version || '1.0.0',
      created_at: '2026-05-17T00:00:00Z',
    }))
    apiMock.commitGenericImportBatch.mockImplementation(async (payload: {
      scripts: Array<{ name?: string; protocol?: string; version?: string; project_id?: string }>
      folder_id?: string | null
    }) => ({
      scripts: [await apiMock.createScript(payload.scripts[0], payload.scripts[0]?.project_id, payload.folder_id ?? null)],
      count: 1,
    }))
    apiMock.uploadImportAsset.mockResolvedValue({
      import_id: 'sample-import',
      name: 'upload_bin',
      file_name: 'upload.bin',
      content_type: 'application/octet-stream',
      size_bytes: 3,
      sha256: 'abc123',
      storage_ref: 'file:///tmp/upload.bin',
      data_source: {
        name: 'upload_bin',
        type: 'file',
        file_name: 'upload.bin',
        content_type: 'application/octet-stream',
        storage_ref: 'file:///tmp/upload.bin',
        strategy: 'sequential',
      },
      uploaded_at: '2026-06-22T00:00:00Z',
    })
    apiMock.discardImportSecretSession.mockResolvedValue(undefined)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('renders the sample import close action as a Back button', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(<SampleScriptImport onClose={onClose} />)
    })

    const closeButtons = Array.from(container.querySelectorAll('button'))
      .filter(button => button.textContent?.trim() === 'Back')
    expect(closeButtons).toHaveLength(1)

    await act(async () => {
      closeButtons[0]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('ignores a conversion that finishes after a source option changes', async () => {
    let resolveImport: ((value: unknown) => void) | undefined
    apiMock.importSample.mockImplementationOnce(() => new Promise(resolve => { resolveImport = resolve }))
    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" />)
    })

    const convert = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Inspect & review'))
    await act(async () => {
      convert?.click()
      await Promise.resolve()
    })
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Order Flow Sample"]')
    await act(async () => {
      if (nameInput) setControlValue(nameInput, 'Changed while converting')
    })
    await act(async () => {
      resolveImport?.({
        script: { name: 'Stale result', protocol: 'http', config: { base_url: 'https://stale.test' }, actions: [] },
        source_secret_session_id: 'stale-sample-session',
        warnings: [],
        correlations: [],
        stats: { format: 'rest_json', total_requests: 1, converted_actions: 0, assertions: 0, extractors: 0, correlations_detected: 0 },
      })
      await Promise.resolve()
    })

    expect(container.textContent).not.toContain('3. Review Generated Script')
    expect(container.textContent).not.toContain('Stale result')
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'stale-sample-session',
    })
  })

  it('publishes a completed save even when the sample review changes in flight', async () => {
    const onImported = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))
    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" onImported={onImported} />)
    })

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Inspect & review'))?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Save draft'))?.click()
    })
    const nameInput = container.querySelector<HTMLInputElement>('input[placeholder="Order Flow Sample"]')
    await act(async () => {
      if (nameInput) setControlValue(nameInput, 'Changed after save started')
    })
    await act(async () => {
      resolveSave({
        id: 'saved-after-change',
        name: 'POST_v1_session',
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-17T00:00:00Z',
      })
      await Promise.resolve()
    })

    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'saved-after-change' })],
      stayInImportReview: true,
    }))
  })

  it('publishes a save completed after Back without navigating away from the next review', async () => {
    const onClose = vi.fn()
    const onImported = vi.fn()
    let resolveSave!: (value: unknown) => void
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))
    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" onClose={onClose} onImported={onImported} />)
    })

    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Inspect & review'))?.click()
    })
    await flushPromises()
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Save draft'))?.click()
    })
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.trim() === 'Back')?.click()
    })
    await act(async () => {
      resolveSave({
        id: 'saved-after-back',
        name: 'POST_v1_session',
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-17T00:00:00Z',
      })
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'saved-after-back' })],
      stayInImportReview: true,
    }))
  })

  it('updates the script an earlier import of the same source saved, or saves a copy', async () => {
    const response = await apiMock.importSample()
    apiMock.importSample.mockResolvedValue({
      ...response,
      existing_scripts: [{
        script_id: 'earlier-script',
        name: 'Session flow',
        ref_key: 'LOC-SCR-0007-v3',
        updated_at: '2026-10-15T10:00:00Z',
        matches: 1,
        same_source: true,
        edited_since_import: false,
      }],
    })
    await act(async () => root.render(<SampleScriptImport projectId="project-1" />))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Inspect & review'))?.click()
    })
    await flushPromises()
    expect(container.textContent).toContain('Imported before as Session flow (LOC-SCR-0007-v3)')
    const save = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save draft'))
    await act(async () => save()?.click())
    await flushPromises()
    expect(apiMock.commitGenericImportBatch.mock.calls[0][0]).toEqual(expect.objectContaining({
      update_targets: [{ script_id: 'earlier-script', expected_updated_at: '2026-10-15T10:00:00Z' }],
    }))
  })

  it('saves a copy when the operator chooses to keep the earlier script', async () => {
    const response = await apiMock.importSample()
    apiMock.importSample.mockResolvedValue({
      ...response,
      existing_scripts: [{
        script_id: 'earlier-script',
        name: 'Session flow',
        updated_at: '2026-10-15T10:00:00Z',
        matches: 1,
        same_source: true,
        edited_since_import: false,
      }],
    })
    await act(async () => root.render(<SampleScriptImport projectId="project-1" />))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Inspect & review'))?.click()
    })
    await flushPromises()
    const choice = container.querySelector<HTMLSelectElement>('.import-existing-scripts select')!
    await act(async () => {
      choice.value = 'copy'
      choice.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save draft'))?.click())
    await flushPromises()
    expect(apiMock.commitGenericImportBatch.mock.calls[0][0].update_targets).toBeUndefined()
  })

  it('reuses one atomic operation id after a sample save loses its response', async () => {
    apiMock.commitGenericImportBatch
      .mockRejectedValueOnce(new Error('sample batch response lost'))
      .mockResolvedValueOnce({
        scripts: [{ id: 'sample-reconciled', name: 'POST_v1_session', protocol: 'http', version: '1.0.0' }],
        count: 1,
      })
    await act(async () => root.render(<SampleScriptImport projectId="project-1" />))
    await act(async () => {
      Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Inspect & review'))?.click()
    })
    await flushPromises()

    const save = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Save draft'))
    await act(async () => save()?.click())
    await flushPromises()
    expect(container.textContent).toContain('sample batch response lost')
    await act(async () => save()?.click())
    await flushPromises()

    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledTimes(2)
    expect(apiMock.commitGenericImportBatch.mock.calls[0][0]).toEqual(expect.objectContaining({
      source_profile: 'sample',
      operation_id: expect.any(String),
    }))
    expect(apiMock.commitGenericImportBatch.mock.calls[1][0].operation_id)
      .toBe(apiMock.commitGenericImportBatch.mock.calls[0][0].operation_id)
  })

  it('renders the Java over HTTP sample close action as a Back button', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(<SampleScriptImport preset="java-http" onClose={onClose} />)
    })

    expect(container.textContent).toContain('Import Java over HTTP samples')
    const closeButtons = Array.from(container.querySelectorAll('button'))
      .filter(button => button.textContent?.trim() === 'Back')
    expect(closeButtons).toHaveLength(1)

    await act(async () => {
      closeButtons[0]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('converts a sample response and saves the generated script', async () => {
    const onImported = vi.fn()

    await act(async () => {
      root.render(<SampleScriptImport onImported={onImported} />)
    })

    expect(container.textContent).toContain('SOAP-shaped raw HTTP, curl, REST JSON, and HAR request samples can now be promoted into SOAP scripts')
    expect(container.textContent).toContain('Mixed sample sets still stay on the HTTP protocol surface')
    const pacingSelect = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Pacing'))
      ?.querySelector('select')
    const pacingDelay = Array.from(container.querySelectorAll('label'))
      .find(label => label.textContent?.includes('Pacing delay (ms)'))
      ?.querySelector('input')
    expect(pacingSelect).toBeTruthy()
    expect(pacingDelay).toBeTruthy()
    if (!pacingSelect || !pacingDelay) return
    await act(async () => {
      setControlValue(pacingSelect, 'fixed_delay')
      setControlValue(pacingDelay, '2500')
    })
    expect(pacingDelay.value).toBe('2500')
    expect(pacingDelay.closest('label')?.querySelector('[data-duration-hint]')?.textContent).toBe('2.5 s')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalledWith(expect.objectContaining({
      project_id: undefined,
      format: 'rest_json',
      options: expect.objectContaining({
        include_assertions: true,
        infer_extractors: true,
      }),
    }))
    expect(container.textContent).toContain('Review Generated Script')
    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="DSL Preview"]')?.click() })
    expect(container.textContent).toContain('POST_v1_session')
    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="Source Mapping"]')?.click() })
    expect(container.textContent).toContain('Source Comparison')
    expect(container.textContent).toContain('rest_json_request')
    expect(container.textContent).toContain('actions[0]')
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 40)) })
    expect(container.textContent).toContain('session_id')
    expect(container.querySelector('.shared-import-issue-workspace')).not.toBeNull()
    expect(container.querySelector('.shared-import-issue-detail')?.textContent)
      .toContain('no reusable correlation values were detected across the provided samples')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'POST_v1_session',
      protocol: 'http',
      metadata: expect.objectContaining({
        import: expect.objectContaining({
          source: 'sample-import',
          preserved: expect.objectContaining({
            correlation_suggestions: [expect.objectContaining({
              name: 'session_id',
              found_at: 'Step 1',
              used_at: ['Step 2'],
            })],
          }),
        }),
      }),
      config: expect.objectContaining({
        base_url: 'https://api.example.com',
        pacing: { type: 'fixed_delay', delay_ms: 2500 },
      }),
    }), undefined, null)
    expect(apiMock.commitGenericImportBatch).toHaveBeenCalledWith(expect.objectContaining({
      source_profile: 'sample',
      operation_id: expect.any(String),
      scripts: [expect.objectContaining({ name: 'POST_v1_session' })],
    }))
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        id: 'script-1',
        name: 'POST_v1_session',
        protocol: 'http',
        script: expect.objectContaining({
          metadata: expect.objectContaining({
            import: expect.objectContaining({
              source: 'sample-import',
            }),
          }),
        }),
      })],
    }))
  })

  it('saves a credential-preserving sample before opening the persisted editor', async () => {
    const onImported = vi.fn()
    const onEdit = vi.fn()
    const importedScript = {
      name: 'Imported Login Sample',
      version: '1.0.0',
      protocol: 'http',
      metadata: {
        import: {
          source: 'sample-import',
          preserved: {
            server_import_attestation_v1: 'protected:sample-login',
          },
        },
      },
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=imported-runtime-password',
      }],
    }
    apiMock.importSample.mockResolvedValueOnce({
      scripts: [importedScript],
      script: importedScript,
      import_draft_expires_at: '2099-07-26T12:30:00Z',
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {
        format: 'rest_json',
        total_requests: 1,
        converted_actions: 1,
        assertions: 0,
        extractors: 0,
        correlations_detected: 0,
      },
      summary: {},
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        destination_value_preserved: true,
      }],
    })

    await act(async () => root.render(
      <SampleScriptImport onImported={onImported} onEdit={onEdit} />,
    ))
    const convertButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => convertButton.click())
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Save and open in Visual Editor')
    expect(editButton).toBeDefined()
    await act(async () => editButton?.click())
    await flushPromises()

    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ body: 'password=imported-runtime-password' })],
    }), undefined, null)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'script-1' })],
    }))
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('applies a prefilled secret reference from the primary save action', async () => {
    const redactedScript = {
      name: 'Imported Login',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        headers: { Authorization: 'Bearer [REDACTED]' },
      }],
    }
    const resolvedScript = {
      ...redactedScript,
      actions: [{
        ...redactedScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.importSample.mockResolvedValueOnce({
      script: redactedScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
      secret_binding_requirements: [{
        id: 'login-auth',
        path: '/actions/0/headers/Authorization',
        label: 'Login — Authorization header',
        context: 'Bearer credential',
        suggested_name: 'LOGIN_TOKEN',
      }],
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedScript,
      secret_binding_requirements: [],
    })

    await act(async () => {
      root.render(<SampleScriptImport />)
    })
    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeDefined()
    await act(async () => convertButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Save draft'))
    expect(save?.disabled).toBe(false)
    await act(async () => save?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith(expect.objectContaining({
      bindings: [{ requirement_id: 'login-auth', secret_name: 'LOGIN_TOKEN' }],
    }))
    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="DSL Preview"]')?.click() })
    expect(container.textContent).toContain('{{secret.LOGIN_TOKEN}}')
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      })],
    }), undefined, null)
  })

  it('keeps a newer conversion when an older credential application resolves late', async () => {
    const result = (name: string, requirements: unknown[]) => ({
      script: { name, version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'GET /', type: 'request', method: 'GET', target: '/' }] },
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [], correlations: [],
      stats: { format: 'raw_http', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
      secret_binding_requirements: requirements,
    })
    const requirement = { id: 'auth', path: '/actions/0/headers/Authorization', label: 'Authorization', context: 'Bearer credential', suggested_name: 'API_TOKEN' }
    apiMock.importSample
      .mockResolvedValueOnce(result('Generation A', [requirement]))
      .mockResolvedValueOnce(result('Generation B', []))
    let resolveApply: ((value: unknown) => void) | undefined
    apiMock.applySecretBindings.mockReturnValueOnce(new Promise(resolve => { resolveApply = resolve }))

    await act(async () => root.render(<SampleScriptImport />))
    const convertButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => convertButton.click())
    await flushPromises()
    const saveButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Save draft'))!
    act(() => saveButton.click())
    await flushPromises()
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)

    await act(async () => convertButton.click())
    await flushPromises()
    await act(async () => {
      resolveApply?.({ script: result('Resolved A', []).script, secret_binding_requirements: [] })
      await Promise.resolve()
      await Promise.resolve()
    })

    await act(async () => { container.querySelector<HTMLButtonElement>('[role=tab][aria-label="DSL Preview"]')?.click() })
    expect(container.textContent).toContain('Generation B')
    expect(container.textContent).not.toContain('Resolved A')
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('preserves literal sample authentication passwords and also supports explicit {{secret.NAME}} references', async () => {
    await act(async () => {
      root.render(<SampleScriptImport />)
    })
    const authentication = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Authentication')
      ?.querySelector('select')
    expect(authentication).not.toBeNull()
    await act(async () => setControlValue(authentication!, 'basic'))

    const passwordInput = Array.from(container.querySelectorAll('label'))
      .find(label => label.querySelector('span')?.textContent === 'Auth password')
      ?.querySelector('input')
    expect(passwordInput).not.toBeNull()
    await act(async () => setControlValue(passwordInput!, 'literal-login-password'))

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    await act(async () => convertButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    await act(async () => saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        http: expect.objectContaining({
          auth: expect.objectContaining({ password: 'literal-login-password' }),
        }),
      }),
    }), undefined, null)

    apiMock.createScript.mockClear()
    await act(async () => setControlValue(passwordInput!, '{{secret.SAMPLE_LOGIN_PASSWORD}}'))
    await act(async () => convertButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    const secondSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    await act(async () => secondSaveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        http: expect.objectContaining({
          auth: expect.objectContaining({ password: '{{secret.SAMPLE_LOGIN_PASSWORD}}' }),
        }),
      }),
    }), undefined, null)
  })

  it('preserves literal credentials in sensitive default headers without blocking conversion', async () => {
    await act(async () => {
      root.render(<SampleScriptImport />)
    })
    const headersInput = container.querySelector<HTMLTextAreaElement>('textarea[placeholder*=x-tenant-id]')
    expect(headersInput).not.toBeNull()
    await act(async () => setControlValue(headersInput!, '{"Authorization":"Bearer pasted-token"}'))

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    await act(async () => convertButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalled()
    expect(container.textContent).not.toContain('Default header Authorization is sensitive')
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    await act(async () => saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        http: expect.objectContaining({
          default_headers: { Authorization: 'Bearer pasted-token' },
        }),
      }),
    }), undefined, null)
  })

  it('sends the HAR static asset option and surfaces filtered asset counts', async () => {
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'Imported_HAR_Script',
        protocol: 'http',
        config: { base_url: 'https://shop.example.com' },
        actions: [{ name: 'GET api orders', type: 'request', method: 'GET', target: '/api/orders' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {
        format: 'har',
        total_requests: 3,
        converted_actions: 1,
        filtered_assets: 2,
        assertions: 1,
        extractors: 0,
        correlations_detected: 0,
      },
    })

    await act(async () => {
      root.render(<SampleScriptImport />)
    })

    const formatSelect = container.querySelector('select') as HTMLSelectElement | null
    expect(formatSelect).toBeTruthy()
    if (!formatSelect) return

    await act(async () => {
      formatSelect.value = 'har'
      formatSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const includeStatic = Array.from(container.querySelectorAll('input[type="checkbox"]')).find(input => input.parentElement?.textContent?.includes('Include static assets')) as HTMLInputElement | undefined
    expect(includeStatic).toBeTruthy()
    if (!includeStatic) return

    await act(async () => {
      includeStatic.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const versionMode = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('HTTP version in generated script'))?.querySelector('select') as HTMLSelectElement | undefined
    expect(versionMode).toBeTruthy()
    expect(versionMode?.value).toBe('upgrade')
    if (!versionMode) return
    await act(async () => {
      versionMode.value = 'exact'
      versionMode.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(versionMode.closest('label')?.textContent).toContain('fail rather than fall back')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalledWith(expect.objectContaining({
      format: 'har',
      options: expect.objectContaining({
        include_static_assets: true,
        http_version_mode: 'exact',
      }),
    }))
    expect(container.textContent).toContain('Filtered assets')
    expect(container.textContent).toContain('2')
  })

  it('uploads missing imported file assets before saving the generated script', async () => {
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'Multipart Upload',
        protocol: 'http',
        config: { base_url: 'https://api.example.com' },
        actions: [{ name: 'POST upload', type: 'request', method: 'POST', target: '/upload', body: '{{file.upload_bin}}' }],
        data_sources: [{
          name: 'upload_bin',
          type: 'file',
          file_name: 'upload.bin',
          content_type: 'application/octet-stream',
          strategy: 'sequential',
        }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {
        format: 'har',
        total_requests: 1,
        converted_actions: 1,
        assertions: 0,
        extractors: 0,
        correlations_detected: 0,
      },
      preflight: {
        valid: false,
        action_count: 1,
        expected_action_count: 1,
        data_source_count: 1,
        parameter_count: 0,
        warnings: ['Data source upload_bin needs an uploaded governed asset.'],
        checks: [{
          id: 'data_sources',
          label: 'Data source readiness',
          status: 'fail',
          detail: 'Data source upload_bin needs an uploaded governed asset.',
        }],
      },
    })

    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" />)
    })

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('Import assets')
    expect(container.textContent).toContain('Missing asset')
    expect(container.textContent).toContain('0/1 ready')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft')) as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(true)

    const uploadInput = container.querySelector('input[aria-label="Upload asset for upload_bin"]') as HTMLInputElement | null
    expect(uploadInput).toBeTruthy()
    if (!uploadInput) return
    const runtimeTab = container.querySelector<HTMLButtonElement>('[role="tab"][id$="-runtime"]') || Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.includes('Runtime settings'))!
    await act(async () => runtimeTab.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith('Transport & connections'))!.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit Transport & connections')!.click())
    expect(uploadInput.disabled).toBe(true)
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Cancel')!.click())
    expect(uploadInput.disabled).toBe(false)

    const file = new File(['abc'], 'upload.bin', { type: 'application/octet-stream' })
    Object.defineProperty(uploadInput, 'files', {
      configurable: true,
      value: [file],
    })
    await act(async () => {
      uploadInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.uploadImportAsset).toHaveBeenCalledWith('Multipart Upload', file, expect.objectContaining({
      project_id: 'project-1',
      name: 'upload_bin',
      content_type: 'application/octet-stream',
    }))
    expect(container.textContent).toContain('1/1 ready')
    expect(container.textContent).toContain('file:///tmp/upload.bin')
    expect(saveButton?.disabled).toBe(false)
  })

  it('a placeholder asset offers upload and does not block saving', async () => {
    apiMock.uploadImportAsset.mockResolvedValue({
      data_source: {
        name: 'upload_bin',
        type: 'file',
        file_name: 'upload.bin',
        content_type: 'application/octet-stream',
        strategy: 'sequential',
        storage_ref: 'file:///tmp/upload.bin',
      },
    })
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'Placeholder Upload',
        protocol: 'http',
        config: { base_url: 'https://api.example.com' },
        actions: [{ name: 'POST upload', type: 'request', method: 'POST', target: '/upload', body: '{{file.upload_bin}}' }],
        data_sources: [{
          name: 'upload_bin',
          type: 'file',
          file_name: 'upload.bin',
          content_type: 'application/octet-stream',
          strategy: 'sequential',
          inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]',
          encoding: 'text',
        }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {
        format: 'har',
        total_requests: 1,
        converted_actions: 1,
        assertions: 0,
        extractors: 0,
        correlations_detected: 0,
      },
    })

    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" />)
    })

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('Import assets')
    expect(container.textContent).toContain('Missing asset')
    expect(container.textContent).toContain('0/1 ready')

    const uploadInput = container.querySelector('input[aria-label="Upload asset for upload_bin"]') as HTMLInputElement | null
    expect(uploadInput).toBeTruthy()
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft')) as HTMLButtonElement | undefined
    expect(saveButton?.disabled).toBe(false)

    const file = new File(['abc'], 'upload.bin', { type: 'application/octet-stream' })
    Object.defineProperty(uploadInput!, 'files', {
      configurable: true,
      value: [file],
    })
    await act(async () => {
      uploadInput!.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('1/1 ready')
    expect(container.textContent).toContain('Ready')
  })

  it('shows the server replay preflight after a runtime settings apply', async () => {
    const draft = { name: 'Token draft', protocol: 'http', version: '1.0', config: { base_url: 'https://api.example.com', http: { request_timeout_ms: 3000 } }, actions: [{ name: 'Call', type: 'GET', method: 'GET', target: '/' }] }
    apiMock.importSample.mockResolvedValue({ script: draft, warnings: [], correlations: [], stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 } })
    const original = clientMocks.request.getMockImplementation()
    clientMocks.request.mockImplementation(async (endpoint: string, init?: RequestInit) => {
      if (endpoint !== '/scripts/import/settings') return original?.(endpoint, init)
      const posted = JSON.parse(String(init?.body)).script
      return {
        script: { ...posted, config: { ...posted.config, http: { request_timeout_ms: 4500 } }, metadata: { import: { preserved: { replay_preflight: {
          valid: false, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0, required_secrets: ['SAMPLE_TOKEN'], missing_secrets: ['SAMPLE_TOKEN'],
          checks: [{ id: 'secrets', label: 'Secret bindings', status: 'fail', detail: 'Project secret SAMPLE_TOKEN is not configured.' }],
        } } } } },
        validation_issues: [], findings: [], readiness: { replay_ready: false, promotion_ready: false }, secret_binding_requirements: [],
      }
    })
    try {
      await act(async () => { root.render(<SampleScriptImport projectId="project-1" />) })
      await act(async () => Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!.dispatchEvent(new MouseEvent('click', { bubbles: true })))
      await flushPromises()
      expect(container.textContent).not.toContain('Project secret SAMPLE_TOKEN is not configured.')
      const runtimeTab = container.querySelector<HTMLButtonElement>('[role="tab"][id$="-runtime"]') || Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(tab => tab.textContent?.includes('Runtime settings'))!
      await act(async () => runtimeTab.click())
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('.import-canonical-group-nav button')).find(item => item.textContent?.startsWith('Transport & connections'))!.click())
    await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit Transport & connections')!.click())
      const timeout = container.querySelector<HTMLInputElement>('[aria-label="HTTP: Request timeout (ms)"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(timeout, '4500')
        timeout.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await act(async () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Apply Transport & connections')!.click())
      await flushPromises()
      expect(container.textContent).toContain('Project secret SAMPLE_TOKEN is not configured.')
    } finally {
      clientMocks.request.mockImplementation(original!)
    }
  })

  it('promotes Java-over-HTTP sample imports into java_http drafts with bounded warnings', async () => {
    const onImported = vi.fn()

    await act(async () => {
      root.render(<SampleScriptImport preset="java-http" onImported={onImported} />)
    })

    expect(container.textContent).toContain('Import Java over HTTP samples')
    expect(container.textContent).toContain('base64-encoded serialized Java payloads')
    expect(container.textContent).not.toContain('REST JSON')
    // HAR is now an accepted Java-over-HTTP source format.
    expect(container.textContent).toContain('HAR / HAR Entry')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalledWith(expect.objectContaining({
      project_id: undefined,
      format: 'raw_http',
    }))
    expect(container.querySelector('.shared-import-issue-workspace')).not.toBeNull()
    const javaWarning = Array.from(container.querySelectorAll<HTMLButtonElement>('.shared-import-issue-row'))
      .find(button => button.textContent?.includes('Warnings'))!
    await act(async () => javaWarning.click())
    expect(container.querySelector('.shared-import-issue-detail')?.textContent)
      .toContain('Java-over-HTTP imports assume request and response payloads are already base64-encoded serialized Java bytes')

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      protocol: 'java_http',
      config: expect.objectContaining({
        java_http: expect.objectContaining({
          codec: 'java_serialized_object_base64',
          body_encoding: 'base64',
        }),
      }),
    }), undefined, null)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        protocol: 'java_http',
      })],
    }))
  })

  it('switches the payload profile to Java over HTTP in-component and promotes the saved draft', async () => {
    const onImported = vi.fn()

    await act(async () => {
      root.render(<SampleScriptImport onImported={onImported} />)
    })

    const profileSelect = Array.from(container.querySelectorAll('select')).find(select => select.getAttribute('aria-label') === 'Payload profile') as HTMLSelectElement | undefined
    const formatSelect = Array.from(container.querySelectorAll('select')).find(select => select.getAttribute('aria-label') === 'Sample format') as HTMLSelectElement | undefined
    expect(profileSelect).toBeTruthy()
    expect(formatSelect).toBeTruthy()
    if (!profileSelect || !formatSelect) return

    // The Standard API profile offers REST JSON.
    expect(profileSelect.value).toBe('default')
    expect(Array.from(formatSelect.options).map(option => option.textContent)).toContain('REST JSON')

    // Switch the payload profile in-component (the merged Java-over-HTTP entry point).
    await act(async () => {
      profileSelect.value = 'java-http'
      profileSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })

    // The format set narrows (no REST JSON), defaults to raw HTTP, and the notice explains java_http promotion.
    expect(Array.from(formatSelect.options).map(option => option.textContent)).not.toContain('REST JSON')
    expect(formatSelect.value).toBe('raw_http')
    expect(container.textContent).toContain('promoted to the `java_http` protocol')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalledWith(expect.objectContaining({ format: 'raw_http' }))

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save draft'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) return
    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    // Saving promotes the draft to the java_http protocol even though the profile was switched at runtime.
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      protocol: 'java_http',
      config: expect.objectContaining({
        java_http: expect.objectContaining({ codec: 'java_serialized_object_base64' }),
      }),
    }), undefined, null)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ protocol: 'java_http' })],
    }))
  })

  it('warns when a Java-over-HTTP body is base64 but not a serialized object stream', async () => {
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'java_call',
        protocol: 'http',
        config: { base_url: 'https://api.example.com' },
        actions: [
          // Valid base64, but decodes to "hello world!" — not a Java serialized stream.
          { name: '01 - POST java session', body: 'aGVsbG8gd29ybGQh', extractors: [] },
        ],
      },
      warnings: [],
      correlations: [],
      stats: { format: 'raw_http', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
    })

    await act(async () => {
      root.render(<SampleScriptImport preset="java-http" />)
    })

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.querySelector('.shared-import-issue-workspace')).not.toBeNull()
    expect(container.querySelector('.shared-import-issue-detail')?.textContent)
      .toContain('do not decode to a Java serialized object stream')
  })

  it('passes the active project id into sample conversion previews', async () => {
    await act(async () => {
      root.render(<SampleScriptImport projectId="project-1" />)
    })

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.importSample).toHaveBeenCalledWith(expect.objectContaining({ project_id: 'project-1' }))
  })

  it('clears the drop animation when the dropped file read is superseded', async () => {
    await act(async () => {
      root.render(<SampleScriptImport />)
    })

    // Hold the read open so the supersede lands while it is still in flight.
    let releaseRead: (text: string) => void = () => {}
    const pendingText = new Promise<string>(resolve => { releaseRead = resolve })
    const file = new File(['{}'], 'sample.json')
    Object.defineProperty(file, 'text', { value: () => pendingText })

    const field = container.querySelector<HTMLElement>('.sample-import-field')
    const drop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(drop, 'dataTransfer', { value: { files: [file], types: ['Files'] } })

    await act(async () => {
      field?.dispatchEvent(drop)
    })
    expect(container.querySelector('[data-testid="drop-ingest-overlay"]')?.textContent).toContain('Reading file')

    // Typing in the sample textarea invalidates the in-flight read. The dropped
    // content never lands, so the spinner must clear rather than run forever.
    const textarea = container.querySelector('textarea')
    await act(async () => {
      if (textarea) setControlValue(textarea, 'edited by hand')
    })

    await act(async () => {
      releaseRead('{}')
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="drop-ingest-overlay"]')).toBeNull()
  })
})

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function setControlValue(control: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement, value: string) {
  const prototype = control instanceof HTMLSelectElement
    ? window.HTMLSelectElement.prototype
    : control instanceof HTMLTextAreaElement
      ? window.HTMLTextAreaElement.prototype
      : window.HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(control, value)
  control.dispatchEvent(new Event(control instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
}

it('follows a pasted raw HTTP sample instead of parsing it as JSON', async () => {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  try {
    await act(async () => root.render(<SampleScriptImport projectId="project-1" />))
    const format = container.querySelector<HTMLSelectElement>('select[aria-label="Sample format"]')!
    expect(format.value).toBe('rest_json')
    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Primary sample"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, 'POST /api/orders HTTP/1.1\nHost: shop.example\n\n{"sku":"A1"}')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(format.value).toBe('raw_http')
    // The pasted text is kept, and the switch is announced.
    expect(textarea.value).toContain('POST /api/orders')
    expect(container.querySelector('.sample-import-format-notice')?.textContent).toContain('Raw HTTP')
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})

it('keeps HAR selected for a single pasted HAR entry', async () => {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  try {
    await act(async () => root.render(<SampleScriptImport projectId="project-1" />))
    const format = container.querySelector<HTMLSelectElement>('select[aria-label="Sample format"]')!
    await act(async () => setControlValue(format, 'har'))
    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Primary sample"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(textarea, '{"request":{"method":"GET","url":"https://shop.example/"},"response":{"status":200}}')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(format.value).toBe('har')
    expect(container.querySelector('.sample-import-format-notice')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})

it('preserves converter-authored think_time, pacing, max_retries, request_timeout_ms, and continue_on_error until overridden', async () => {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  const onEdit = vi.fn()
  try {
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'Converter Authored Script',
        protocol: 'http',
        config: {
          base_url: 'https://converter.example.test',
          think_time: { type: 'recorded', mean_ms: 2500 },
          pacing: { type: 'fixed_interval', interval_ms: 5000 },
          error_handling: { max_retries: 3 },
          http: { request_timeout_ms: 15000 },
        },
        actions: [{ name: 'GET /items', type: 'http_request', method: 'GET', target: '/items' }],
      },
      warnings: [],
      correlations: [],
      stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 1, extractors: 0, correlations_detected: 0 },
    })

    await act(async () => root.render(<SampleScriptImport onEdit={onEdit} />))

    const continueCheckbox = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
      .find(input => input.closest('label')?.textContent?.includes('Continue on error'))!
    expect(continueCheckbox.checked).toBe(true)

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open draft in Visual Editor'))!
    await act(async () => {
      editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        think_time: { type: 'recorded', mean_ms: 2500 },
        pacing: { type: 'fixed_interval', interval_ms: 5000 },
        error_handling: { max_retries: 3 },
        http: { request_timeout_ms: 15000 },
      }),
    }))
    const untouchedDraft = onEdit.mock.calls[0][0]
    expect(untouchedDraft.config.error_handling.continue_on_error).toBeUndefined()

    // Now touch the override inputs and verify user edits take effect.
    onEdit.mockClear()
    apiMock.importSample.mockResolvedValueOnce({
      script: {
        name: 'Converter Authored Script',
        protocol: 'http',
        config: {
          base_url: 'https://converter.example.test',
          think_time: { type: 'recorded', mean_ms: 2500 },
          pacing: { type: 'fixed_interval', interval_ms: 5000 },
          error_handling: { max_retries: 3, continue_on_error: true },
          http: { request_timeout_ms: 15000 },
        },
        actions: [{ name: 'GET /items', type: 'http_request', method: 'GET', target: '/items' }],
      },
      warnings: [],
      correlations: [],
      stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 1, extractors: 0, correlations_detected: 0 },
    })

    const fieldInput = (labelText: string) => {
      const control = Array.from(container.querySelectorAll<HTMLLabelElement>('label.sample-import-field'))
        .find(label => label.querySelector('span')?.textContent === labelText)
        ?.querySelector<HTMLInputElement | HTMLSelectElement>('input, select')
      if (!control) throw new Error(`missing sample import field: ${labelText}`)
      return control
    }

    await act(async () => {
      setControlValue(fieldInput('Think time (ms)'), '400')
      setControlValue(fieldInput('Pacing'), 'fixed_delay')
      setControlValue(fieldInput('Max retries'), '2')
      setControlValue(fieldInput('Request timeout (ms)'), '9000')
      continueCheckbox.click()
    })

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const editButtonAfterOverride = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open draft in Visual Editor'))!
    await act(async () => {
      editButtonAfterOverride.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      config: expect.objectContaining({
        think_time: { type: 'fixed', mean_ms: 400 },
        pacing: { type: 'fixed_delay', delay_ms: 0 },
        error_handling: { max_retries: 2, continue_on_error: false },
        http: { request_timeout_ms: 9000 },
      }),
    }))
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})

it('tracks operationBusy during asset upload, hides ImportFileAssets after save, and drops stale session uploads', async () => {
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  const onBusy = vi.fn()
  const baseFileScript: ScriptDefinition = {
    name: 'Sample Upload Draft',
    version: '1.0.0',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    actions: [{
      name: 'Upload',
      type: 'request',
      method: 'POST',
      target: '/upload',
      body: '{{file.upload_doc}}',
    }],
    data_sources: [{
      name: 'upload_doc',
      type: 'file',
      file_name: 'payload.pdf',
      content_type: 'application/pdf',
      inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]',
      encoding: 'text',
      first_row_header: false,
      strategy: 'sequential',
    }],
  }
  try {
    let resolveUpload!: (res: {
      asset_id: string
      name: string
      file_name: string
      content_type: string
      size_bytes: number
      sha256: string
      storage_ref: string
      data_source: ScriptDataSource
      uploaded_at: string
    }) => void
    apiMock.importSample.mockResolvedValueOnce({
      script: baseFileScript,
      warnings: [],
      correlations: [],
      stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
    })
    apiMock.uploadImportAsset.mockImplementationOnce(() => new Promise(resolve => {
      resolveUpload = resolve
    }))

    await act(async () => root.render(<SampleScriptImport projectId="project-1" onOperationBusyChange={onBusy} />))
    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const dataTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Data'))
    if (dataTab) {
      await act(async () => dataTab.click())
    }
    const assetInput = container.querySelector<HTMLInputElement>('input[aria-label="Upload asset for upload_doc"]')!
    expect(assetInput).toBeTruthy()
    const payloadFile = new File(['%PDF'], 'payload.pdf', { type: 'application/pdf' })
    Object.defineProperty(assetInput, 'files', { configurable: true, value: [payloadFile] })
    await act(async () => {
      assetInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onBusy).toHaveBeenCalledWith(true)

    // Switch project while upload is in flight so the session is invalidated.
    await act(async () => root.render(<SampleScriptImport projectId="project-2" onOperationBusyChange={onBusy} />))
    await act(async () => {
      resolveUpload({
        asset_id: 'asset-stale',
        name: 'upload_doc',
        file_name: 'payload.pdf',
        content_type: 'application/pdf',
        size_bytes: 4,
        sha256: 'deadbeef',
        storage_ref: 'file:///tmp/stale.pdf',
        data_source: {
          name: 'upload_doc',
          type: 'file',
          file_name: 'payload.pdf',
          content_type: 'application/pdf',
          first_row_header: false,
          storage_ref: 'file:///tmp/stale.pdf',
          strategy: 'sequential',
        },
        uploaded_at: '2026-06-22T00:00:00Z',
      })
    })
    await flushPromises()
    expect(container.textContent).not.toContain('file:///tmp/stale.pdf')

    // Now complete upload and save cleanly in project-2, verifying ImportFileAssets hides after save.
    apiMock.importSample.mockResolvedValueOnce({
      script: baseFileScript,
      warnings: [],
      correlations: [],
      stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
    })
    apiMock.uploadImportAsset.mockResolvedValueOnce({
      asset_id: 'asset-2',
      name: 'upload_doc',
      file_name: 'payload.pdf',
      content_type: 'application/pdf',
      size_bytes: 4,
      sha256: 'deadbeef',
      storage_ref: 'file:///tmp/payload.pdf',
      data_source: {
        name: 'upload_doc',
        type: 'file',
        file_name: 'payload.pdf',
        content_type: 'application/pdf',
        first_row_header: false,
        storage_ref: 'file:///tmp/payload.pdf',
        strategy: 'sequential',
      },
      uploaded_at: '2026-06-22T00:00:00Z',
    })
    apiMock.createScript.mockResolvedValueOnce({
      id: 'saved-sample-upload',
      name: baseFileScript.name,
      protocol: 'http',
      version: '1.0.0',
      project_id: 'project-2',
      created_at: '2026-06-22T00:00:00Z',
    })
    const convertBtn2 = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!
    await act(async () => {
      convertBtn2.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const dataTab2 = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(tab => tab.textContent?.includes('Data'))
    if (dataTab2) {
      await act(async () => dataTab2.click())
    }
    const assetInput2 = container.querySelector<HTMLInputElement>('input[aria-label="Upload asset for upload_doc"]')!
    Object.defineProperty(assetInput2, 'files', { configurable: true, value: [payloadFile] })
    await act(async () => {
      assetInput2.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()
    expect(container.textContent).toContain('file:///tmp/payload.pdf')

    const saveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Save draft')!
    await act(async () => {
      saveBtn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(container.querySelector('.sample-import-assets')).toBeNull()
  } finally {
    await act(async () => root.unmount())
    container.remove()
  }
})

describe('SampleScriptImport typed timeout and default headers', () => {
  beforeEach(() => {
    apiMock.importSample.mockReset()
  })

  const converterResult = () => ({
    script: {
      name: 'Converter Headers Script',
      protocol: 'http',
      config: {
        base_url: 'https://converter.example.test',
        http: { request_timeout_ms: 15000, default_headers: { Accept: 'application/json', 'X-Trace': 'converter' } },
      },
      actions: [{ name: 'GET /items', type: 'http_request', method: 'GET', target: '/items' }],
    },
    warnings: [],
    correlations: [],
    stats: { format: 'rest_json', total_requests: 1, converted_actions: 1, assertions: 0, extractors: 0, correlations_detected: 0 },
  })

  const renderImport = async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    const onEdit = vi.fn()
    await act(async () => root.render(<SampleScriptImport onEdit={onEdit} />))
    const field = (labelText: string) => {
      const control = Array.from(container.querySelectorAll<HTMLLabelElement>('label.sample-import-field'))
        .find(label => label.querySelector('span')?.textContent === labelText)
        ?.querySelector<HTMLInputElement | HTMLTextAreaElement>('input, textarea')
      if (!control) throw new Error(`missing sample import field: ${labelText}`)
      return control
    }
    const convert = async () => {
      const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Inspect & review'))!
      await act(async () => {
        convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
      await flushPromises()
    }
    const openDraft = async () => {
      const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open draft in Visual Editor'))!
      await act(async () => {
        editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })
    }
    const cleanup = async () => {
      await act(async () => root.unmount())
      container.remove()
    }
    return { container, onEdit, field, convert, openDraft, cleanup }
  }

  it('merges typed default headers over the converter headers by name', async () => {
    const view = await renderImport()
    try {
      apiMock.importSample.mockResolvedValueOnce(converterResult())
      await act(async () => {
        setControlValue(view.field('Default headers (JSON object, optional)'), '{"X-A":"1","x-trace":"typed"}')
      })
      await view.convert()
      await view.openDraft()

      const draft = view.onEdit.mock.calls[0][0]
      expect(draft.config.http.default_headers).toEqual({ Accept: 'application/json', 'X-A': '1', 'x-trace': 'typed' })
    } finally {
      await view.cleanup()
    }
  })

  it('refuses a typed request timeout of 0 instead of saving 60000', async () => {
    const view = await renderImport()
    try {
      await act(async () => {
        setControlValue(view.field('Request timeout (ms)'), '0')
      })
      await view.convert()

      expect(apiMock.importSample).not.toHaveBeenCalled()
      expect(view.container.querySelector('[role="alert"]')?.textContent).toBe('Request timeout must be a whole number of milliseconds greater than 0.')
      expect(view.onEdit).not.toHaveBeenCalled()
    } finally {
      await view.cleanup()
    }
  })

  it('rejects sample files exceeding 5 MiB before reading file text', async () => {
    const view = await renderImport()
    try {
      const input = view.container.querySelector<HTMLInputElement>('input[type="file"]')!
      const hugeSample = new File(['curl https://example.test'], 'huge.curl', { type: 'text/plain' })
      Object.defineProperty(hugeSample, 'size', { configurable: true, value: 5 * 1024 * 1024 + 1 })
      const textSpy = vi.fn(async () => 'never-read')
      Object.defineProperty(hugeSample, 'text', { configurable: true, value: textSpy })

      await act(async () => {
        Object.defineProperty(input, 'files', { configurable: true, value: [hugeSample] })
        input.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(textSpy).not.toHaveBeenCalled()
      expect(apiMock.importSample).not.toHaveBeenCalled()
      expect(view.container.querySelector('[role="alert"]')?.textContent).toContain('5.0 MB')
    } finally {
      await view.cleanup()
    }
  })

  it('rejects primary plus secondary sample uploads whose combined size exceeds 5 MiB before reading file text', async () => {
    const view = await renderImport()
    try {
      const formatSelect = view.container.querySelector<HTMLSelectElement>('select[aria-label="Sample format"]')!
      await act(async () => {
        formatSelect.value = 'raw_http'
        formatSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })

      const textareas = Array.from(view.container.querySelectorAll<HTMLTextAreaElement>('textarea'))
      expect(textareas.length).toBeGreaterThanOrEqual(2)
      const existingText = 'A'.repeat(3 * 1024 * 1024)
      await act(async () => {
        setControlValue(textareas[0], existingText)
      })

      const fileInputs = Array.from(view.container.querySelectorAll<HTMLInputElement>('input[type="file"]'))
      expect(fileInputs.length).toBeGreaterThanOrEqual(2)
      const secondaryFile = new File(['HTTP/1.1 200 OK'], 'response.txt', { type: 'text/plain' })
      Object.defineProperty(secondaryFile, 'size', { configurable: true, value: 2.5 * 1024 * 1024 })
      const textSpy = vi.fn(async () => 'never-read')
      Object.defineProperty(secondaryFile, 'text', { configurable: true, value: textSpy })

      await act(async () => {
        Object.defineProperty(fileInputs[1], 'files', { configurable: true, value: [secondaryFile] })
        fileInputs[1].dispatchEvent(new Event('change', { bubbles: true }))
      })

      expect(textSpy).not.toHaveBeenCalled()
      expect(apiMock.importSample).not.toHaveBeenCalled()
      expect(view.container.querySelector('[role="alert"]')?.textContent).toContain('5.0 MB')
    } finally {
      await view.cleanup()
    }
  })

  it('wires every data-dsl-field attribute to a valid RUNTIME_CONFIG_FIELDS path', async () => {
    const { RUNTIME_CONFIG_FIELDS } = await import('../types/generated/runtimeConfigCatalog')
    const validPaths = new Set(RUNTIME_CONFIG_FIELDS.map(entry => entry.path))
    const view = await renderImport()
    try {
      const annotated = Array.from(view.container.querySelectorAll<HTMLElement>('[data-dsl-field]'))
      const paths = annotated.map(el => el.getAttribute('data-dsl-field') || '')
      expect(paths).toEqual([
        'config.base_url',
        'config.http.request_timeout_ms',
        'config.think_time.mean_ms',
        'config.http.user_agent',
        'config.error_handling.max_retries',
        'config.http.default_headers',
      ])
      for (const path of paths) {
        expect(validPaths.has(path)).toBe(true)
      }
    } finally {
      await view.cleanup()
    }
  })

  it('preserves converted draft state when a file under 5 MiB raw exceeds 5 MiB after JSON encoding', async () => {
    const view = await renderImport()
    try {
      apiMock.importSample.mockResolvedValueOnce(converterResult())
      await view.convert()
      expect(view.container.textContent).toContain('Open draft in Visual Editor')
      const originalTextareaValue = view.container.querySelector<HTMLTextAreaElement>('textarea')?.value

      const expandedInput = `{"requests":[{"request":{"method":"GET","url":"https://example.test","body":"${'\\\\'.repeat(1_450_000)}"}}]}`
      const escapingFile = new File([expandedInput], 'escaped.json', { type: 'application/json' })
      Object.defineProperty(escapingFile, 'text', { configurable: true, value: async () => expandedInput })

      const input = view.container.querySelector<HTMLInputElement>('input[type="file"]')!
      await act(async () => {
        Object.defineProperty(input, 'files', { configurable: true, value: [escapingFile] })
        input.dispatchEvent(new Event('change', { bubbles: true }))
        await Promise.resolve()
        await Promise.resolve()
      })

      expect(view.container.querySelector('[role="alert"]')?.textContent).toContain('5.0 MB')
      expect(view.container.textContent).toContain('Open draft in Visual Editor')
      expect(view.container.querySelector<HTMLTextAreaElement>('textarea')?.value).toBe(originalTextareaValue)
    } finally {
      await view.cleanup()
    }
  })

  it('associates Primary sample and Sample response labels solely with their textareas inside named groups', async () => {
    const view = await renderImport()
    try {
      const formatSelect = view.container.querySelector<HTMLSelectElement>('select[aria-label="Sample format"]')!
      await act(async () => {
        formatSelect.value = 'raw_http'
        formatSelect.dispatchEvent(new Event('change', { bubbles: true }))
      })
      const primaryLabel = Array.from(view.container.querySelectorAll('label')).find(el => el.textContent?.trim() === 'Primary sample')
      const secondaryLabel = Array.from(view.container.querySelectorAll('label')).find(el => el.textContent?.trim() === 'Sample response (optional)')
      expect(primaryLabel).toBeTruthy()
      expect(secondaryLabel).toBeTruthy()
      expect(primaryLabel!.querySelector('button, input, textarea')).toBeNull()
      expect(secondaryLabel!.querySelector('button, input, textarea')).toBeNull()
      expect(document.getElementById(primaryLabel!.getAttribute('for') || '')?.tagName).toBe('TEXTAREA')
      expect(document.getElementById(secondaryLabel!.getAttribute('for') || '')?.tagName).toBe('TEXTAREA')
      expect(primaryLabel!.closest('[role="group"]')?.getAttribute('aria-labelledby')).toBe(primaryLabel!.id)
      expect(secondaryLabel!.closest('[role="group"]')?.getAttribute('aria-labelledby')).toBe(secondaryLabel!.id)
    } finally {
      await view.cleanup()
    }
  })

  it('keeps existing converted review intact when advanced options change post-conversion and offers Re-convert sample (R-11)', async () => {
    apiMock.importSample.mockResolvedValue(converterResult())
    const view = await renderImport()
    try {
      await view.convert()
      expect(view.container.textContent).toContain('Open draft in Visual Editor')

      await act(async () => { setControlValue(view.field('Base URL override'), 'https://updated.example.test') })
      expect(view.container.textContent).toContain('Open draft in Visual Editor')
      expect(view.container.textContent).toContain('Conversion options changed since this review was generated.')
      const reconvertBtn = Array.from(view.container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.trim() === 'Re-convert sample')!
      expect(reconvertBtn).toBeTruthy()
      await act(async () => { reconvertBtn.click() })
      await flushPromises()
      expect(apiMock.importSample).toHaveBeenCalledTimes(2)
      expect(view.container.textContent).not.toContain('Conversion options changed since this review was generated.')
    } finally {
      await view.cleanup()
    }
  })
})
