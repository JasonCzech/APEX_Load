// @vitest-environment jsdom

import { act, Suspense, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ScriptsAuthoringSurface from './ScriptsAuthoringSurface'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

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
  default: (props: { folderId?: string | null; onFolderChange?: (folderId: string) => void }) => (
    <div data-testid="bruno-import">
      <span data-testid="bruno-folder-value">{props.folderId || 'project-root'}</span>
      <button onClick={() => props.onFolderChange?.('folder-from-bruno')}>Choose Bruno folder</button>
    </div>
  ),
}))

// Like the real importer, the mock offers the surface's destination at its
// save step.
vi.mock('./JMeterImport', async () => {
  const { useImportDestination, useSuggestImportFolderName } = await import('./importDestinationContext')
  return {
    default: function MockJMeterImport(props: { onOperationBusyChange?: (busy: boolean) => void }) {
      const destination = useImportDestination()
      useSuggestImportFolderName('checkout_plan.jmx')
      return (
        <div data-testid="jmeter-import">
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

const editorSuspenseMock = vi.hoisted(() => ({
  promise: null as Promise<void> | null,
  resolve: null as (() => void) | null,
}))

vi.mock('./ScriptEditor', () => ({
  default: (props: { returnTarget?: { label?: string; onReturn?: () => void }; onClose?: () => void; onSave?: (s: { id: string; name: string; version: string; protocol: string; config: { base_url: string }; actions: unknown[] }) => void }) => {
    if (editorSuspenseMock.promise) throw editorSuspenseMock.promise
    return (
      <div data-testid="mock-script-editor" data-return-label={props.returnTarget?.label || ''}>
        <button onClick={() => props.returnTarget?.onReturn?.()}>mock-return-to-source</button>
        <button onClick={() => props.onClose?.()}>mock-close-editor</button>
      </div>
    )
  },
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
})
