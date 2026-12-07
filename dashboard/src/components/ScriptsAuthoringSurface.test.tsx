// @vitest-environment jsdom

import { act, Suspense, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ScriptsAuthoringSurface from './ScriptsAuthoringSurface'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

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

const editorSuspenseMock = vi.hoisted(() => ({
  promise: null as Promise<void> | null,
  resolve: null as (() => void) | null,
}))

vi.mock('./ScriptEditor', () => ({
  default: (props: {
    initialFocusedDataSourceName?: string | null
    initialFocusedParameterName?: string | null
    returnTarget?: { label?: string; onReturn?: () => void }
    onReturnToScenario?: () => void
    onClose?: () => void
    onSave?: (saved: {
      id: string
      name: string
      version: string
      protocol: 'http'
      created_at: string
      script: { name: string; version: string; protocol: 'http'; config: Record<string, unknown>; actions: never[] }
    }) => void
  }) => {
    if (editorSuspenseMock.promise) throw editorSuspenseMock.promise
    return (
      <div data-testid="mock-script-editor" data-return-label={props.returnTarget?.label || ''} data-focus={`${props.initialFocusedDataSourceName || ''}|${props.initialFocusedParameterName || ''}`}>
        <div data-testid="script-editor" data-return-label={props.returnTarget?.label || ''}>mock-script-editor</div>
        <button type="button" onClick={() => props.returnTarget?.onReturn?.()}>mock-return-to-source</button>
        {props.onReturnToScenario && <button type="button" onClick={() => props.onReturnToScenario?.()}>mock-return-to-scenario</button>}
        {props.onClose && <button type="button" onClick={() => props.onClose?.()}>mock-close-editor</button>}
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
      </div>
    )
  },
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
  default: (props: { initialFiles?: File[] | null; folderId?: string | null; onFolderChange?: (folderId: string) => void; onEdit?: (script: { name: string; version: string; protocol: string; config: Record<string, unknown>; actions: never[] }) => void; onClose?: () => void }) => (
    <div data-testid="bruno-import">
      <span data-testid="bruno-folder-value">{props.folderId || 'project-root'}</span>
      <span data-testid="bruno-initial-files">{(props.initialFiles || []).map(file => file.name).join(',')}</span>
      <button onClick={() => props.onFolderChange?.('folder-from-bruno')}>Choose Bruno folder</button>
      {props.onEdit && (
        <button onClick={() => props.onEdit?.({ name: 'Bruno Login API', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.test' }, actions: [] })}>
          Open Bruno in Visual Editor
        </button>
      )}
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

const studioPropsMock = vi.hoisted(() => ({
  mounts: 0,
  unmounts: 0,
  layoutRuns: 0,
  layoutCleanups: 0,
  lastProps: null as Record<string, unknown> | null,
}))

vi.mock('./RecordingStudio', async () => {
  const { useEffect, useLayoutEffect, useState } = await import('react')
  return {
    default: function MockRecordingStudio(props: { hidden?: boolean; sessionId?: string | null; onSessionChange?: (id: string | null) => void; destinationControl?: ReactNode; onEdit?: (script: { name: string }) => void; onImported?: (result: { scripts: { id: string }[] }) => void }) {
      const [localDraft, setLocalDraft] = useState('')
      studioPropsMock.lastProps = props as unknown as Record<string, unknown>
      useLayoutEffect(() => {
        studioPropsMock.layoutRuns += 1
        return () => {
          studioPropsMock.layoutCleanups += 1
        }
      }, [])
      useEffect(() => {
        studioPropsMock.mounts += 1
        return () => {
          studioPropsMock.unmounts += 1
        }
      }, [])
      return (
        <div data-testid="mock-recording-studio" data-hidden={String(Boolean(props.hidden))} data-session-id={props.sessionId || ''}>
          {props.destinationControl}
          <input aria-label="mock-recording-studio-local-state" value={localDraft} onChange={e => setLocalDraft(e.target.value)} />
          <button onClick={() => props.onSessionChange?.('brec-live-1')}>Pick studio session</button>
          <button onClick={() => props.onEdit?.({ name: 'Recorded checkout' })}>Open recording in editor</button>
          <button onClick={() => props.onImported?.({ scripts: [{ id: 'saved-recording' }] })}>Save recording</button>
        </div>
      )
    },
  }
})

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
    studioPropsMock.mounts = 0
    studioPropsMock.unmounts = 0
    studioPropsMock.layoutRuns = 0
    studioPropsMock.layoutCleanups = 0
    studioPropsMock.lastProps = null
    editorSuspenseMock.promise = null
    editorSuspenseMock.resolve = null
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
      {
        subView: 'recorder',
        label: 'Back to recording review',
        description: 'Return to the recording review without losing captured items, secrets, or verification.',
        retainedGuardIds: ['RecordingStudio', 'BrowserRecorderControlPanel', 'DeviceCapturePanel', 'recording-profiles'],
      },
      { initiallyDirty: true },
    )
    // Saved instead, its editor still closes back to the studio.
    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Save recording')
    await act(async () => save?.click())
    expect(onImported).toHaveBeenCalledWith({
      scripts: [{ id: 'saved-recording' }],
      returnTarget: {
        subView: 'recorder',
        label: 'Back to recording review',
        description: 'Return to the recording review without losing captured items, secrets, or verification.',
        retainedGuardIds: ['RecordingStudio', 'BrowserRecorderControlPanel', 'DeviceCapturePanel', 'recording-profiles'],
      },
    })
  })

  it('retains RecordingStudio with hidden={true} behind ScriptEditor across create and edit and forwards recordSession', async () => {
    await import('./RecordingStudio')
    await import('./ScriptEditor')
    const onRecordSessionChange = vi.fn()
    const onReturnToDraftSource = vi.fn()
    const returnTarget = {
      subView: 'recorder' as const,
      label: 'Back to recording review',
      description: 'Return to the recording review without losing captured items, secrets, or verification.',
      retainedGuardIds: ['RecordingStudio', 'BrowserRecorderControlPanel', 'DeviceCapturePanel', 'recording-profiles'],
    }
    const baseProps = {
      draftScript: { name: 'Recorded checkout', version: '1.0', protocol: 'http', config: { base_url: 'https://shop.example' }, actions: [] },
      draftInitiallyDirty: true,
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
      onReturnToDraftSource,
      recordMethod: 'device' as const,
      recordSession: 'brec-42',
      onRecordSessionChange,
    }
    const renderSurface = async (subView: 'recorder' | 'create' | 'edit', target: typeof returnTarget | null) => {
      await act(async () => {
        root.render(
          <Suspense fallback={<div>Loading</div>}>
            <ScriptsAuthoringSurface
              {...baseProps}
              subView={subView}
              draftReturnTarget={target}
              editingId={subView === 'edit' ? 'saved-1' : null}
              editingScript={subView === 'edit' ? baseProps.draftScript : null}
            />
          </Suspense>,
        )
        await Promise.resolve()
        await Promise.resolve()
      })
    }

    await renderSurface('recorder', null)
    const studioPage = () => container.querySelector<HTMLElement>('.scripts-authoring-stack > .page')!
    const studioMock = () => container.querySelector<HTMLElement>('[data-testid="mock-recording-studio"]')!
    expect(studioPage().hidden).toBe(false)
    expect(studioMock().getAttribute('data-hidden')).toBe('false')
    expect(studioMock().getAttribute('data-session-id')).toBe('brec-42')
    const input = container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-local-state"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'preserved-review-state')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Pick studio session')?.click())
    expect(onRecordSessionChange).toHaveBeenCalledWith('brec-live-1')

    // Transition to create (unsaved draft from studio) -> studio stays mounted and hidden
    await renderSurface('create', returnTarget)
    expect(studioPropsMock.mounts).toBe(1)
    expect(studioPropsMock.unmounts).toBe(0)
    expect(studioPage().hidden).toBe(true)
    expect(studioMock().getAttribute('data-hidden')).toBe('true')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-local-state"]')?.value).toBe('preserved-review-state')
    expect(container.querySelector('[data-testid="mock-script-editor"]')?.getAttribute('data-return-label')).toBe('Back to recording review')

    // Transition create -> edit (after save) -> studio stays mounted and hidden
    await renderSurface('edit', returnTarget)
    expect(studioPropsMock.mounts).toBe(1)
    expect(studioPropsMock.unmounts).toBe(0)
    expect(studioPage().hidden).toBe(true)
    expect(container.querySelector('[data-testid="mock-script-editor"]')?.getAttribute('data-return-label')).toBe('Back to recording review')

    await act(async () => Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'mock-return-to-source')?.click())
    expect(onReturnToDraftSource).toHaveBeenCalledTimes(1)
  })

  it('isolates ScriptEditor Suspense so retained RecordingStudio keeps layout effects mounted while loading', async () => {
    await import('./RecordingStudio')
    await import('./ScriptEditor')
    const returnTarget = {
      subView: 'recorder' as const,
      label: 'Back to recording review',
      description: 'Return to the recording review without losing captured items, secrets, or verification.',
      retainedGuardIds: ['RecordingStudio', 'BrowserRecorderControlPanel', 'DeviceCapturePanel', 'recording-profiles'],
    }
    let guardRunner!: ReturnType<typeof useNavigationGuardRunner>
    function CaptureRunner() {
      guardRunner = useNavigationGuardRunner()
      return null
    }
    const baseProps = {
      draftScript: { name: 'Wikipedia Flow', version: '1.0', protocol: 'browser', config: { base_url: 'https://en.wikipedia.org' }, actions: [] },
      draftInitiallyDirty: true,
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
      recordMethod: 'browser' as const,
      recordSession: 'e2e-wiki-session',
      onRecordSessionChange: vi.fn(),
    }
    const renderSurface = async (subView: 'recorder' | 'create', target: typeof returnTarget | null) => {
      await act(async () => {
        root.render(
          <NavigationGuardProvider>
            <CaptureRunner />
            <Suspense fallback={<div data-testid="outer-fallback">Outer suspending</div>}>
              <ScriptsAuthoringSurface
                {...baseProps}
                subView={subView}
                draftReturnTarget={target}
              />
            </Suspense>
          </NavigationGuardProvider>,
        )
        await Promise.resolve()
        await Promise.resolve()
      })
    }

    await renderSurface('recorder', null)
    const input = container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-local-state"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, 'review-in-progress')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(studioPropsMock.layoutRuns).toBe(1)
    expect(studioPropsMock.layoutCleanups).toBe(0)

    let resolveEditor!: () => void
    editorSuspenseMock.promise = new Promise<void>(resolve => { resolveEditor = resolve })
    editorSuspenseMock.resolve = resolveEditor

    await renderSurface('create', returnTarget)
    expect(container.querySelector('[data-testid="outer-fallback"]')).toBeNull()
    expect(container.textContent).toContain('Loading authoring tools')
    expect(studioPropsMock.layoutRuns).toBe(1)
    expect(studioPropsMock.layoutCleanups).toBe(0)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-local-state"]')?.value).toBe('review-in-progress')

    const leave = vi.fn()
    await act(async () => { guardRunner.runGuarded(leave, returnTarget.retainedGuardIds) })
    expect(leave).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Wikipedia Flow')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')?.click()
    })

    editorSuspenseMock.promise = null
    await act(async () => {
      editorSuspenseMock.resolve?.()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(container.querySelector('[data-testid="mock-script-editor"]')?.getAttribute('data-return-label')).toBe('Back to recording review')
    expect(studioPropsMock.layoutRuns).toBe(1)
    expect(studioPropsMock.layoutCleanups).toBe(0)
    expect(studioPropsMock.mounts).toBe(1)
    expect(studioPropsMock.unmounts).toBe(0)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-local-state"]')?.value).toBe('review-in-progress')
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
      importFiles: [new File(['version: 1'], 'opencollection.yml')],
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
      .find(btn => btn.textContent?.toLowerCase().includes('coverage'))!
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
      expect(rail()?.textContent).toContain('YAML Contract or Collection')
    })

    const clickLabel = async (label: string) => {
      const btn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(el => el.textContent?.trim() === label)!
      await act(async () => { btn.click() })
    }

    await clickLabel('Use Bruno importer')
    expect(rail()?.textContent).toContain('Bruno Collection')
    expect(rail()?.textContent).toContain('64.0 MB')

    await clickLabel('Import coverage')
    expect(rail()?.textContent).toContain('64.0 MB')

    await clickLabel('Back from Bruno')
    expect(rail()?.textContent).toContain('YAML Contract or Collection')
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

  it('keeps BrunoImport mounted hidden when opening a reviewed script in Visual Editor and returns cleanly (R-08)', async () => {
    const onEditDraft = vi.fn()
    const onReturnToDraftSource = vi.fn()
    const baseProps = {
      subView: 'bruno-import' as const,
      importLauncher: 'bruno' as const,
      importMode: 'native_requests' as const,
      draftScript: null,
      draftInitiallyDirty: false,
      draftEditorFocus: null,
      draftReturnTarget: null,
      authoringNotice: null,
      importFiles: [new File(['version: 1'], 'opencollection.yml')],
      editingId: null,
      editingScript: null,
      projectId: 'project-1',
      activeProject: null,
      onSaved: vi.fn(),
      onOpenLibrary: vi.fn(),
      onOpenCreateOptions: vi.fn(),
      onImported: vi.fn(),
      onEditDraft,
      onReturnToDraftSource,
    }
    await act(async () => {
      root.render(<ScriptsAuthoringSurface {...baseProps} />)
    })

    const openBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent === 'Open Bruno in Visual Editor')!
    await act(async () => { openBtn.click() })

    expect(onEditDraft).toHaveBeenCalledTimes(1)
    const [editedScript, , returnTarget] = onEditDraft.mock.calls[0]
    expect(returnTarget).toMatchObject({
      subView: 'bruno-import',
      importLauncher: 'bruno',
      importMode: 'native_requests',
      label: 'Back to Bruno import',
      retainedGuardIds: ['bruno-import'],
    })

    await act(async () => {
      root.render(
        <ScriptsAuthoringSurface
          {...baseProps}
          subView="create"
          importLauncher={null}
          importMode={null}
          draftScript={editedScript}
          draftReturnTarget={returnTarget}
        />,
      )
    })

    expect(container.querySelector('[data-testid="bruno-import"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="bruno-initial-files"]')?.textContent).toBe('opencollection.yml')
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-return-label')).toBe('Back to Bruno import')
  })

  it('forwards Visual Editor return target with bruno-import guard when Bruno is chosen inside YAMLImportChooser', async () => {
    const onEditDraft = vi.fn()
    const initialFiles = [new File(['title: Ambiguous YAML'], 'ambiguous.yml', { type: 'text/yaml' })]
    const baseProps = {
      subView: 'protocol-import' as const,
      importLauncher: 'yaml_chooser',
      importFiles: initialFiles,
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
      onEditDraft,
      onReturnToDraftSource: vi.fn(),
    }

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading YAML chooser</div>}>
          <ScriptsAuthoringSurface {...baseProps} />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const brunoChoiceBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent?.trim() === 'Use Bruno importer')!
    await act(async () => { brunoChoiceBtn.click() })

    const openBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(btn => btn.textContent === 'Open Bruno in Visual Editor')!
    await act(async () => { openBtn.click() })

    expect(onEditDraft).toHaveBeenCalledTimes(1)
    const [editedScript, , returnTarget] = onEditDraft.mock.calls[0]
    expect(returnTarget).toMatchObject({
      subView: 'protocol-import',
      importLauncher: 'yaml_chooser',
      label: 'Back to Bruno import',
      retainedGuardIds: ['bruno-import'],
    })

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading YAML chooser</div>}>
          <ScriptsAuthoringSurface
            {...baseProps}
            subView="create"
            importLauncher={null}
            importFiles={null}
            draftScript={editedScript}
            draftReturnTarget={returnTarget}
          />
        </Suspense>,
      )
      await Promise.resolve()
    })

    expect(container.querySelector('[data-testid="bruno-import"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="bruno-initial-files"]')?.textContent).toBe('ambiguous.yml')
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-return-label')).toBe('Back to Bruno import')
  })

  it('wires Close to draft source when a create-options detour exists and omits redundant Close on direct scenario review', async () => {
    const onOpenLibrary = vi.fn()
    const onReturnToScenario = vi.fn()
    const onReturnToDraftSource = vi.fn()

    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading editor</div>}>
          <ScriptsAuthoringSurface
            subView="edit"
            importLauncher={null}
            draftScript={null}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={null}
            authoringNotice={null}
            editingId="script-1"
            editingScript={{ id: 'script-1', name: 'Checkout', version: '1.0.0', protocol: 'http', config: {}, actions: [] } as unknown as Parameters<typeof ScriptsAuthoringSurface>[0]['editingScript']}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={onOpenLibrary}
            onOpenCreateOptions={vi.fn()}
            onReturnToScenario={onReturnToScenario}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={onReturnToDraftSource}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const returnScenarioBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'mock-return-to-scenario')
    const missingCloseBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'mock-close-editor')
    expect(returnScenarioBtn).toBeTruthy()
    expect(missingCloseBtn).toBeUndefined()
    await act(async () => { returnScenarioBtn?.click() })
    expect(onReturnToScenario).toHaveBeenCalledTimes(1)
    expect(onOpenLibrary).not.toHaveBeenCalled()

    // Inside Create prerequisite script -> protocol editor, draftReturnTarget is Script builder: Close returns to ScriptCreateOptions.
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading editor</div>}>
          <ScriptsAuthoringSurface
            subView="create"
            importLauncher={null}
            draftScript={{ name: 'Draft API', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.test' }, actions: [] }}
            draftInitiallyDirty={false}
            draftEditorFocus={null}
            draftReturnTarget={{ subView: 'create-options', label: 'Back to Script builder', description: 'Pick another template or editor.' }}
            authoringNotice={null}
            editingId={null}
            editingScript={null}
            projectId="project-1"
            activeProject={null}
            onSaved={vi.fn()}
            onOpenLibrary={onOpenLibrary}
            onOpenCreateOptions={vi.fn()}
            onReturnToScenario={onReturnToScenario}
            onImported={vi.fn()}
            onEditDraft={vi.fn()}
            onReturnToDraftSource={onReturnToDraftSource}
          />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const closeCreateBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'mock-close-editor')
    const returnFromCreateBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'mock-return-to-scenario')
    expect(closeCreateBtn).toBeTruthy()
    expect(returnFromCreateBtn).toBeTruthy()
    await act(async () => { closeCreateBtn?.click() })
    await act(async () => { returnFromCreateBtn?.click() })
    expect(onReturnToDraftSource).toHaveBeenCalledTimes(1)
    expect(onReturnToScenario).toHaveBeenCalledTimes(2)
  })

  it('passes focus names only to the saved-script editor', async () => {
    const common = {
      importLauncher: null, draftInitiallyDirty: false, draftEditorFocus: null, draftReturnTarget: null, authoringNotice: null,
      projectId: 'project-1', activeProject: null, onSaved: vi.fn(), onOpenLibrary: vi.fn(), onOpenCreateOptions: vi.fn(),
      onImported: vi.fn(), onEditDraft: vi.fn(), onReturnToDraftSource: vi.fn(),
      initialFocusedDataSourceName: 'orders', initialFocusedParameterName: 'order_id',
    } as const
    const focus = () => container.querySelector('[data-testid="mock-script-editor"]')?.getAttribute('data-focus')
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading editor</div>}>
          <ScriptsAuthoringSurface {...common} subView="edit" draftScript={null} editingId="script-1"
            editingScript={{ id: 'script-1', name: 'Checkout', version: '1.0.0', protocol: 'http', config: {}, actions: [] } as unknown as Parameters<typeof ScriptsAuthoringSurface>[0]['editingScript']} />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(focus()).toBe('orders|order_id')
    await act(async () => {
      root.render(
        <Suspense fallback={<div>Loading editor</div>}>
          <ScriptsAuthoringSurface {...common} subView="create" editingId={null} editingScript={null}
            draftScript={{ name: 'Draft API', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.test' }, actions: [] }} />
        </Suspense>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(focus()).toBe('|')
  })

  it('preserves right-rail Review & save state and Save target across Visual Editor round-trips', async () => {
    await import('./ProtocolAssetImport')
    await import('./ImportRightRail')
    await import('./ImportReviewRailPanel')
    apiMocks.importOpenAPI.mockResolvedValueOnce({
      script: {
        name: 'Orders Contract',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'List orders', type: 'request', method: 'GET', target: '/orders' }],
      },
      scripts: [{
        name: 'Orders Contract',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'List orders', type: 'request', method: 'GET', target: '/orders' }],
      }],
      warnings: [],
      diagnostics: [],
      stats: { operations: 1, converted_actions: 1, skipped_operations: 0, auth_schemes: 0 },
    })

    const specFile = new File([JSON.stringify({ openapi: '3.0.3', info: { title: 'Orders', version: '1.0' }, paths: {} })], 'orders.json', { type: 'application/json' })
    const returnTarget = {
      subView: 'protocol-import' as const,
      importLauncher: 'openapi',
      label: 'Back to OpenAPI import',
      description: 'Return to the OpenAPI import review.',
      retainedGuardIds: ['ProtocolAssetImport:openapi'],
    }
    const baseProps = {
      importLauncher: 'openapi',
      importFiles: [specFile],
      draftScript: { name: 'Orders Contract', version: '1.0.0', protocol: 'http' as const, config: { base_url: 'https://api.example.test' }, actions: [] },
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
        <NavigationGuardProvider>
          <Suspense fallback={<div>Loading</div>}>
            <ScriptsAuthoringSurface {...baseProps} subView="protocol-import" draftReturnTarget={null} />
          </Suspense>
        </NavigationGuardProvider>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    const inspectBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.trim() === 'Inspect & review')!
    expect(inspectBtn).toBeTruthy()
    await act(async () => {
      inspectBtn.click()
      await Promise.resolve()
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      expect(container.querySelector('#import-right-rail-tab-review')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('#import-right-rail-panel-review')?.textContent).toContain('Save target')
    })

    // Round-trip into Visual Editor (subView = 'create') and back to 'protocol-import'
    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <Suspense fallback={<div>Loading</div>}>
            <ScriptsAuthoringSurface {...baseProps} subView="create" draftReturnTarget={returnTarget} />
          </Suspense>
        </NavigationGuardProvider>,
      )
      await Promise.resolve()
    })
    expect(container.querySelector('[data-testid="mock-script-editor"]')).not.toBeNull()

    await act(async () => {
      root.render(
        <NavigationGuardProvider>
          <Suspense fallback={<div>Loading</div>}>
            <ScriptsAuthoringSurface {...baseProps} subView="protocol-import" draftReturnTarget={null} />
          </Suspense>
        </NavigationGuardProvider>,
      )
      await Promise.resolve()
      await Promise.resolve()
    })

    await vi.waitFor(() => {
      expect(container.querySelector('#import-right-rail-tab-review')?.getAttribute('aria-selected')).toBe('true')
      expect(container.querySelector('#import-right-rail-panel-review')?.textContent).toContain('Save target')
      expect(container.querySelector('#import-right-rail-panel-review [data-testid="outer-destination-folder"]')).not.toBeNull()
    })
  })
})
