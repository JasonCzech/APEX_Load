// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { NavigationGuardRegisterContext, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { ScriptDefinition } from '../types/scripts'
import { formatScriptJson } from './scriptEditorJsonModel'
import { useScriptAuthoringSession } from './useScriptAuthoringSession'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const document_: ScriptDefinition = { name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [] }

function Harness({ leaveNote, dirty = true, holdsSharedChanges = false }: { leaveNote: string; dirty?: boolean; holdsSharedChanges?: boolean }) {
  useScriptAuthoringSession({
    initialScript: document_,
    initiallyDirty: dirty,
    resolveCurrentScript: () => document_,
    flushPendingEdits: script => ({ script, editGeneration: 0 }),
    documentKey: formatScriptJson(document_),
    context: '[]',
    navigation: { id: 'script-editor-s1', label: 'Edit script', save: async () => true, leaveNote, holdsSharedChanges },
  })
  return null
}

describe('the script editor leave prompt', () => {
  let container: HTMLDivElement
  let root: Root
  let registered: NavigationGuard | null
  let registeredDirty = false
  const register = vi.fn((guard: NavigationGuard, dirty: boolean) => { registered = guard; registeredDirty = dirty; return () => undefined })
  beforeEach(() => {
    registered = null
    container = document.createElement('div')
    root = createRoot(container)
  })
  afterEach(() => { act(() => root.unmount()) })
  const draw = async (leaveNote: string, extra: { dirty?: boolean; holdsSharedChanges?: boolean } = {}) => {
    await act(async () => root.render(<NavigationGuardRegisterContext.Provider value={register}><Harness leaveNote={leaveNote} {...extra} /></NavigationGuardRegisterContext.Provider>))
  }

  it('adds the note about shared data this edit changed, and keeps the default sentence otherwise', async () => {
    await draw('')
    expect(registered?.description).toBeUndefined()
    await draw('The data pool Users you created stays in Test data either way.')
    expect(registered?.description).toBe('Edit script has unsaved changes. Save them before leaving, discard them, or keep editing. The data pool Users you created stays in Test data either way.')
  })

  it('asks before leaving a saved script that left an unused data pool behind, with nothing to save', async () => {
    await draw('', { dirty: false })
    expect(registeredDirty).toBe(false)
    await draw('The data pool Users you created is no longer used by this script and stays in Test data.', { dirty: false, holdsSharedChanges: true })
    expect(registeredDirty).toBe(true)
    expect(registered?.isDirty()).toBe(true)
    expect(registered?.canSave).toBe(false)
    expect(registered?.description).toBe('Edit script has no unsaved changes, but this edit left shared data behind. The data pool Users you created is no longer used by this script and stays in Test data.')
  })
})
