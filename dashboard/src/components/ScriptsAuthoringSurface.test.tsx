// @vitest-environment jsdom

import { act, Suspense, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ScriptsAuthoringSurface from './ScriptsAuthoringSurface'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMocks = vi.hoisted(() => ({
  listScripts: vi.fn().mockResolvedValue({ scripts: [] }),
  getOpenAPISupportMatrix: vi.fn().mockResolvedValue({ support_matrix: [], notes: [] }),
  importOpenAPI: vi.fn(),
  importSample: vi.fn(),
  uploadImportAsset: vi.fn(),
  createScript: vi.fn(),
  createScriptKeyed: vi.fn(),
  commitGenericImportBatch: vi.fn(),
  applySecretBindings: vi.fn(),
  discardImportSecretSession: vi.fn(),
}))

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMocks,
}))

vi.mock('./ScriptEditor', () => ({
  default: (props: {
    returnTarget?: { label?: string }
    onSave?: (saved: {
      id: string
      name: string
      version: string
      protocol: 'http'
      created_at: string
      script: { name: string; version: string; protocol: 'http'; config: Record<string, unknown>; actions: never[] }
    }) => void
  }) => (
    <>
      <div data-testid="script-editor" data-return-label={props.returnTarget?.label || ''}>mock-script-editor</div>
      {props.returnTarget && (
        <button
          type="button"
          onClick={() => props.onSave?.({
            id: 'saved-yaml-1',
            name: 'Ambiguous YAML API',
            version: '1.0.0',
            protocol: 'http',
            created_at: '2026-11-21T00:00:00Z',
            script: { name: 'Ambiguous YAML API', version: '1.0.0', protocol: 'http', config: {}, actions: [] },
          })}
        >
          Save mock editor draft
        </button>
      )}
    </>
  ),
}))

// The destination's folder-create busy callback, driven by the tests: the
// control renders inside the import gate it locks.
const destinationBusy = vi.hoisted(() => ({ change: null as ((busy: boolean) => void) | null }))

vi.mock('./ImportDestinationFolder', () => ({
  default: ({ disabled, onOperationBusyChange, suggestedName }: { disabled?: boolean; onOperationBusyChange?: (busy: boolean) => void; suggestedName?: string }) => {
    destinationBusy.change = onOperationBusyChange || null
    return (
      <div data-testid="outer-destination-folder">
        <select aria-label="Mock destination folder" disabled={disabled}><option>Outer destination</option></select>
        <span data-testid="suggested-folder">{suggestedName || ''}</span>
      </div>
    )
  },
}))

vi.mock('./BrunoImport', () => ({
  default: (props: { folderId?: string | null; onFolderChange?: (folderId: string) => void; onClose?: () => void }) => (
    <div data-testid="bruno-import">
      <span data-testid="bruno-folder-value">{props.folderId || 'project-root'}</span>
      <button onClick={() => props.onFolderChange?.('folder-from-bruno')}>Choose Bruno folder</button>
      <button onClick={props.onClose}>Back from Bruno</button>
    </div>
  ),
}))

// Like the real importer, the mock offers the surface's destination at its
// save step.
vi.mock('./JMeterImport', async () => {
  const { useImportDestination, useSuggestImportFolderName } = await import('./importDestinationContext')
  return {
    default: function MockJMeterImport(props: { initialFile?: File | null; onOperationBusyChange?: (busy: boolean) => void }) {
      const destination = useImportDestination()
      useSuggestImportFolderName('checkout_plan.jmx')
      return (
        <div data-testid="jmeter-import">
          <span data-testid="jmeter-initial-file">{props.initialFile?.name || ''}</span>
          {destination}
          <button onClick={() => props.onOperationBusyChange?.(true)}>Start deferred save</button>
          <button onClick={() => props.onOperationBusyChange?.(false)}>Finish deferred save</button>
        </div>
      )
    },
  }
})

vi.mock('./RecordingStudio', () => ({
  default: (props: { destinationControl?: ReactNode; onEdit?: (script: { name: string }) => void; onImported?: (result: { scripts: { id: string }[] }) => void }) => (
    <>
      {props.destinationControl}
      <button onClick={() => props.onEdit?.({ name: 'Recorded checkout' })}>Open recording in editor</button>
      <button onClick={() => props.onImported?.({ scripts: [{ id: 'saved-recording' }] })}>Save recording</button>
    </>
  ),
}))

describe('ScriptsAuthoringSurface Bruno destination integration', () => {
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
    vi.clearAllMocks()
  })

  it('uses the Bruno destination control as the single folder source', async () => {
    await act(async () => {
      root.render(
        <ScriptsAuthoringSurface
          subView="bruno-import"
          importLauncher="bruno"
          importMode="native_requests"
          draftScript={null}
          draftInitiallyDirty={false}
          draftEditorFocus={null}
          draftReturnTarget={null}
          authoringNotice={null}
          editingId={null}
          editingScript={null}
          projectId="project-1"
          folderId="folder-seeded"
          activeProject={null}
          onSaved={vi.fn()}
          onOpenLibrary={vi.fn()}
          onOpenCreateOptions={vi.fn()}
          onImported={vi.fn()}
          onEditDraft={vi.fn()}
          onReturnToDraftSource={vi.fn()}
        />,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.querySelector('[data-testid="outer-destination-folder"]')).toBeNull()
    expect(container.querySelector('[data-testid="bruno-folder-value"]')?.textContent).toBe('folder-seeded')

    const chooseFolder = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Choose Bruno folder')
    await act(async () => chooseFolder?.click())
    expect(container.querySelector('[data-testid="bruno-folder-value"]')?.textContent).toBe('folder-from-bruno')
  })

  it('offers the active importer\'s source name for a new folder, and none on the recorder', async () => {
    await import('./JMeterImport')
    await import('./RecordingStudio')
    const surface = (subView: 'jmeter-import' | 'recorder') => (
      <Suspense fallback={<div>Loading importer</div>}>
        <ScriptsAuthoringSurface
          subView={subView}
          draftScript={null}
          draftInitiallyDirty={false}
          draftEditorFocus={null}
          draftReturnTarget={null}
          authoringNotice={null}
          editingId={null}
          editingScript={null}
          projectId="project-1"
          folderId={null}
          activeProject={null}
          onSaved={vi.fn()}
          onOpenLibrary={vi.fn()}
          onOpenCreateOptions={vi.fn()}
          onImported={vi.fn()}
          onEditDraft={vi.fn()}
          onReturnToDraftSource={vi.fn()}
        />
      </Suspense>
    )
    await act(async () => {
      root.render(surface('jmeter-import'))
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.querySelector('[data-testid="suggested-folder"]')?.textContent).toBe('checkout plan')

    await act(async () => {
      root.render(surface('recorder'))
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.querySelector('[data-testid="suggested-folder"]')?.textContent).toBe('')
  })

  it('locks the visible shared destination for the lifetime of a child save', async () => {
    // Resolve the lazy module before the synchronous root render; this test is
    // about the busy handshake, not the lazy-loading fallback.
    await import('./JMeterImport')
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading importer</div>}>
          <ScriptsAuthoringSurface
            subView="jmeter-import"
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            folderId="folder-seeded"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const destination = container.querySelector<HTMLSelectElement>('[aria-label="Mock destination folder"]')!
    expect(destination.disabled).toBe(false)
    const buttons = Array.from(container.querySelectorAll<HTMLButtonElement>('#root button, button'))
    await act(async () => buttons.find(button => button.textContent === 'Start deferred save')?.click())
    expect(destination.disabled).toBe(true)
    await act(async () => buttons.find(button => button.textContent === 'Finish deferred save')?.click())
    expect(destination.disabled).toBe(false)
  })

  it('fences child save controls for the lifetime of a deferred destination create', async () => {
    await import('./JMeterImport')
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading importer</div>}>
          <ScriptsAuthoringSurface
            subView="jmeter-import"
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            folderId="folder-seeded"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const startSave = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Start deferred save')!
    expect(destinationBusy.change).toBeTruthy()

    await act(async () => destinationBusy.change?.(true))
    expect(startSave.closest('fieldset')?.disabled).toBe(true)
    expect(startSave.matches(':disabled')).toBe(true)

    await act(async () => destinationBusy.change?.(false))
    expect(startSave.closest('fieldset')?.disabled).toBe(false)
    expect(startSave.matches(':disabled')).toBe(false)
  })

  it('opens a recording in the editor unsaved, returning to Recording Studio', async () => {
    await import('./RecordingStudio')
    const onEditDraft = vi.fn()
    const onImported = vi.fn()
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading recorder</div>}>
          <ScriptsAuthoringSurface
            subView="recorder"
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={onImported}
            onEditDraft={onEditDraft}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    const open = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Open recording in editor')
    await act(async () => open?.click())
    expect(onEditDraft).toHaveBeenCalledWith(
      { name: 'Recorded checkout' },
      undefined,
      { subView: 'recorder', label: 'Back to Recording Studio' },
      { initiallyDirty: true },
    )
    // Saved instead, its editor still closes back to the studio.
    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save recording')
    await act(async () => save?.click())
    expect(onImported).toHaveBeenCalledWith({ scripts: [{ id: 'saved-recording' }], returnTarget: { subView: 'recorder', label: 'Back to Recording Studio' } })
  })

  it('preserves mounted SampleScriptImport state across Visual Editor round-trips when draftReturnTarget carries the return route', async () => {
    await import('./SampleScriptImport')
    await import('./ScriptEditor')
    const baseProps = {
      draftInitiallyDirty: false,
      draftEditorFocus: null,
      authoringNotice: null,
      editingId: null,
      editingScript: null,
      projectId: 'project-1',
      activeProject: null,
      onSaved: vi.fn(),
      onOpenLibrary: vi.fn(),
      onOpenCreateOptions: vi.fn(),
      onImported: vi.fn(),
      onEditDraft: vi.fn(),
      onReturnToDraftSource: vi.fn(),
    }

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading sample</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="sample"
            importLauncher="sample"
            importMode="sample"
            draftScript={null}
            draftReturnTarget={null}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const textarea = container.querySelector<HTMLTextAreaElement>('textarea')!
    expect(textarea).not.toBeNull()
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
      setter?.call(textarea, 'GET https://api.example.com/retained HTTP/1.1')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading editor</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="create"
            importLauncher={null}
            importMode={null}
            draftScript={{ name: 'Sample Draft', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.com' }, actions: [] }}
            draftReturnTarget={{
              subView: 'sample',
              label: 'Back to sample import',
              importLauncher: 'sample',
              importMode: 'sample',
            }}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading sample</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="sample"
            importLauncher="sample"
            importMode="sample"
            draftScript={null}
            draftReturnTarget={null}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const restoredTextarea = container.querySelector<HTMLTextAreaElement>('textarea')
    expect(restoredTextarea).toBe(textarea)
    expect(restoredTextarea?.value).toBe('GET https://api.example.com/retained HTTP/1.1')
  })

  it('strips OS junk and unsupported companion files when forwarding importFiles to SampleScriptImport and JMeterImport', async () => {
    await import('./SampleScriptImport')
    await import('./JMeterImport')
    const dsStore = new File(['junk'], '.DS_Store', { type: 'application/octet-stream' })
    const readme = new File(['notes'], 'readme.txt', { type: 'text/plain' })
    const jmx = new File(['<jmeterTestPlan/>'], 'Checkout.jmx', { type: 'application/xml' })
    const curl = new File(['curl https://example.test/orders'], 'orders.curl', { type: 'text/plain' })
    const baseProps = {
      draftScript: null,
      draftInitiallyDirty: false,
      draftEditorFocus: null,
      draftReturnTarget: null,
      authoringNotice: null,
      editingId: null,
      editingScript: null,
      projectId: 'project-1',
      activeProject: null,
      onSaved: vi.fn(),
      onOpenLibrary: vi.fn(),
      onOpenCreateOptions: vi.fn(),
      onImported: vi.fn(),
      onEditDraft: vi.fn(),
      onReturnToDraftSource: vi.fn(),
    }

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading sample</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="sample"
            importLauncher="sample"
            importMode="sample"
            importFiles={[dsStore, jmx, readme, curl]}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      expect(container.textContent).toContain('orders.curl')
    })
    expect(container.textContent).not.toContain('.DS_Store')
    expect(container.textContent).not.toContain('Checkout.jmx')

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading jmeter</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="jmeter-import"
            importLauncher="jmeter"
            importFiles={[dsStore, readme, jmx]}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.querySelector('[data-testid="jmeter-initial-file"]')?.textContent).toBe('Checkout.jmx')
  })

  it('forwards zipped HAR captures in order while stripping incidental .txt and OS junk for traffic_har', async () => {
    await import('./ProtocolAssetImport')
    const dsStore = new File(['junk'], '.DS_Store', { type: 'application/octet-stream' })
    const readme = new File(['notes'], 'readme.txt', { type: 'text/plain' })
    const zip1 = new File(['zip1'], 'login-1.har.zip', { type: 'application/zip' })
    const zip2 = new File(['zip2'], 'login-2.zip', { type: 'application/zip' })

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading HAR</div>}>
          <ScriptsAuthoringSurface
            subView="protocol-import"
            importLauncher="traffic_har"
            importMode="auto_detect"
            importFiles={[dsStore, readme, zip1, zip2]}
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      expect(container.querySelector('[aria-label="Selected file login-1.har.zip"]')).not.toBeNull()
    })
    expect(container.querySelector('[aria-label="Selected file login-2.zip"]')).not.toBeNull()
    const selectedNames = Array.from(container.querySelectorAll('.import-dropzone-name')).map(el => el.textContent)
    expect(selectedNames).toEqual(['login-1.har.zip', 'login-2.zip'])
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('preserves SampleScriptImport edits and in-flight conversions across parent re-renders when importFiles is set', async () => {
    await import('./SampleScriptImport')
    await import('./ImportRightRail')

    let resolveConversion!: (value: unknown) => void
    apiMocks.importSample.mockReset()
    apiMocks.importSample.mockImplementationOnce(
      () => new Promise(resolve => { resolveConversion = resolve }),
    )

    const curlFile = new File(['curl https://example.test/initial'], 'orders.curl', { type: 'text/plain' })
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading sample</div>}>
          <ScriptsAuthoringSurface
            subView="sample"
            importLauncher="sample"
            importMode="sample"
            importFiles={[curlFile]}
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const textarea = container.querySelector<HTMLTextAreaElement>('textarea')!
    await vi.waitFor(() => {
      expect(textarea.value).toBe('curl https://example.test/initial')
    })

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')?.set
      setter?.call(textarea, 'curl https://example.test/edited')
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })

    const coverageBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail-tabs button'))
      .find(btn => btn.textContent?.includes('Coverage'))!
    await act(async () => { coverageBtn.click() })
    expect(textarea.value).toBe('curl https://example.test/edited')

    const inspectBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent === 'Inspect & review')!
    await act(async () => { inspectBtn.click() })
    expect(apiMocks.importSample).toHaveBeenCalledTimes(1)
    expect(apiMocks.importSample.mock.calls[0][0].content).toBe('curl https://example.test/edited')

    const helpBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.settings-right-rail-tabs button'))
      .find(btn => btn.textContent?.trim() === 'Help')!
    await act(async () => { helpBtn.click() })

    await act(async () => {
      resolveConversion({
        script: {
          name: 'Orders Edited',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://example.test' },
          actions: [{ type: 'http_request', name: 'Orders', method: 'GET', url: '/edited' }],
        },
        warnings: [],
        correlations: [],
        stats: {
          format: 'curl',
          total_requests: 1,
          converted_actions: 1,
          assertions: 0,
          extractors: 0,
          correlations_detected: 0,
        },
      })
      await Promise.resolve()
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      expect(container.textContent).toContain('Open draft in Visual Editor')
    })
    expect(apiMocks.importSample).toHaveBeenCalledTimes(1)
  })

  it('updates ImportRightRail between OpenAPI / Swagger and Bruno Collection when switching inside YAMLImportChooser', async () => {
    await import('./YAMLImportChooser')
    await import('./ImportRightRail')

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading YAML chooser</div>}>
          <ScriptsAuthoringSurface
            subView="protocol-import"
            importLauncher="yaml_chooser"
            importFiles={[new File(['name: ambig'], 'ambig.yaml', { type: 'text/yaml' })]}
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const rail = () => container.querySelector('#scripts-import-right-rail')
    await vi.waitFor(() => {
      expect(rail()?.textContent).toContain('OpenAPI / Swagger')
    })

    const clickLabel = async (label: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === label)!
      await act(async () => { btn.click() })
    }

    await clickLabel('Use Bruno importer')
    expect(rail()?.textContent).toContain('Bruno Collection')
    expect(rail()?.textContent).toContain('64.0 MB')

    await clickLabel('Coverage & limits')
    expect(rail()?.textContent).toContain('64.0 MB')

    await clickLabel('Back from Bruno')
    expect(rail()?.textContent).toContain('OpenAPI / Swagger')
    expect(rail()?.textContent).toContain('20.0 MB')
  })

  it('filters leading OS junk and prioritizes YAML over readme.txt when opening OpenAPI from YAMLImportChooser', async () => {
    await import('./YAMLImportChooser')
    await import('./ProtocolAssetImport')
    const dsStore = new File(['junk'], '.DS_Store', { type: 'application/octet-stream' })
    const readme = new File(['notes'], 'readme.txt', { type: 'text/plain' })
    const ambigYaml = new File(['name: ambig'], 'example.yml', { type: 'text/yaml' })

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading YAML chooser</div>}>
          <ScriptsAuthoringSurface
            subView="protocol-import"
            importLauncher="yaml_chooser"
            importFiles={[dsStore, readme, ambigYaml]}
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={vi.fn()}
            onOpenCreateOptions={vi.fn()}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={vi.fn()}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const openApiBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(el => el.textContent?.trim() === 'Use OpenAPI importer')!
    await act(async () => { openApiBtn.click() })

    await vi.waitFor(() => {
      expect(container.querySelector('[aria-label="Selected file example.yml"]')).not.toBeNull()
    })
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('routes OpenAPI drafts from YAMLImportChooser with an AuthoringReturnTarget and preserves review after editor save', async () => {
    await import('./YAMLImportChooser')
    await import('./ProtocolAssetImport')
    const ambigYaml = new File(['openapi: "3.0.3"'], 'example.yml', { type: 'text/yaml' })
    const initialFiles = [ambigYaml]
    apiMocks.importOpenAPI.mockResolvedValueOnce({
      import_session_id: 'openapi-yaml-1',
      expires_at: '2099-07-26T12:30:00Z',
      scripts: [],
      script: {
        name: 'Ambiguous YAML API',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'Get Status', type: 'request', method: 'GET', target: '/status' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      correlations: [],
      stats: {
        format: 'openapi',
        total_paths: 1,
        total_operations: 1,
        converted_actions: 1,
        request_bodies: 0,
        assertions: 0,
        extractors: 0,
        correlations: 0,
        parameters_detected: 0,
      },
      summary: {
        title: 'Ambiguous YAML API',
        operation_names: ['Get Status'],
      },
    })
    const onEditDraft = vi.fn()
    const onSaved = vi.fn()
    const onReturnToDraftSource = vi.fn()

    const renderSurface = (props: Partial<Parameters<typeof ScriptsAuthoringSurface>[0]>) => (
      <Suspense fallback={<div>Loading YAML chooser</div>}>
        <ScriptsAuthoringSurface
          subView="protocol-import"
          importLauncher="yaml_chooser"
          importFiles={initialFiles}
          draftScript={null}
          draftInitiallyDirty={false}
          draftEditorFocus={null}
          draftReturnTarget={null}
          authoringNotice={null}
          editingId={null}
          editingScript={null}
          projectId="project-1"
          activeProject={null}
          onSaved={onSaved}
          onOpenLibrary={vi.fn()}
          onOpenCreateOptions={vi.fn()}
          onImported={vi.fn()}
          onEditDraft={onEditDraft}
          onReturnToDraftSource={onReturnToDraftSource}
          {...props}
        />
      </Suspense>
    )

    await act(async () => {
      root.render(renderSurface({}))
      await Promise.resolve()
      await Promise.resolve()
    })

    const openApiBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(el => el.textContent?.trim() === 'Use OpenAPI importer')!
    await act(async () => { openApiBtn.click() })

    const inspectBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(el => el.textContent?.trim() === 'Inspect & review')!
    await act(async () => {
      inspectBtn.click()
      await Promise.resolve()
    })

    const openInEditorBtn = await vi.waitFor(() => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.includes('Open draft in Visual Editor'))
      expect(btn).toBeDefined()
      return btn!
    })
    await act(async () => { openInEditorBtn.click() })

    expect(onEditDraft).toHaveBeenCalledTimes(1)
    const [editedScript, editedFocus, returnTarget] = onEditDraft.mock.calls[0]
    expect(typeof returnTarget).not.toBe('function')
    expect(returnTarget).toMatchObject({
      subView: 'protocol-import',
      importLauncher: 'yaml_chooser',
      label: 'Back to import review',
      retainedGuardIds: ['ProtocolAssetImport'],
    })
    expect(editedFocus).toBeUndefined()

    await act(async () => {
      root.render(renderSurface({
        subView: 'create',
        importLauncher: null,
        importFiles: null,
        draftScript: editedScript,
        draftReturnTarget: returnTarget,
      }))
      await Promise.resolve()
    })

    const editor = container.querySelector('[data-testid="script-editor"]')
    expect(editor?.getAttribute('data-return-label')).toBe('Back to import review')
    const saveMockBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(el => el.textContent === 'Save mock editor draft')!
    await act(async () => { saveMockBtn.click() })
    expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-yaml-1' }), undefined)

    await act(async () => {
      root.render(renderSurface({
        subView: 'protocol-import',
        importLauncher: 'yaml_chooser',
        importFiles: null,
        draftReturnTarget: null,
      }))
      await Promise.resolve()
    })

    expect(container.textContent).toContain('Saved to the script library')
    expect(container.textContent).not.toContain('Choose an importer')
  })
})
