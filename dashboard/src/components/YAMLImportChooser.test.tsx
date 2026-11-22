// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import YAMLImportChooser from './YAMLImportChooser'
import { type StoredScript } from '../types'
import { type ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const openApiMockDraftSaved = vi.hoisted(() => vi.fn())

vi.mock('./BrunoImport', () => ({
  default: (props: {
    folderId?: string | null
    onFolderChange?: (folderId: string) => void
    destinationFolderManagedExternally?: boolean
    onImported?: (result: { scripts: Array<{ name: string; folder_id?: string | null }> }) => void
    onEdit?: (script: ScriptDefinition) => void
    onClose?: () => void
  }) => (
    <div>
      Bruno importer selected
      <span data-testid="bruno-folder">{props.folderId || 'project-root'}</span>
      <span data-testid="bruno-destination-owner">{props.destinationFolderManagedExternally ? 'external' : 'internal'}</span>
      <button onClick={() => props.onFolderChange?.('folder-from-bruno')}>Choose shared folder from Bruno</button>
      <button onClick={() => props.onImported?.({ scripts: [{ name: 'Bruno saved', folder_id: props.folderId }] })}>Save Bruno mock</button>
      {props.onEdit && (
        <button onClick={() => props.onEdit?.({ name: 'Bruno draft', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.test' }, actions: [] })}>Edit Bruno mock</button>
      )}
      <button onClick={props.onClose}>Back from Bruno</button>
    </div>
  ),
}))
vi.mock('./ProtocolAssetImport', () => ({
  default: (props: {
    initialFile?: File | null
    folderId?: string | null
    onImported?: (result: { scripts: Array<{ name: string; folder_id?: string | null }> }) => void
    onEdit?: (script: ScriptDefinition, focus?: unknown, onDraftSaved?: (saved: StoredScript) => void) => void
    onClose?: () => void
  }) => (
    <div>
      OpenAPI importer selected
      <span data-testid="openapi-folder">{props.folderId || 'project-root'}</span>
      <span data-testid="openapi-initial-file">{props.initialFile?.name || ''}</span>
      <button onClick={() => props.onImported?.({ scripts: [{ name: 'OpenAPI saved', folder_id: props.folderId }] })}>Save OpenAPI mock</button>
      <button onClick={() => props.onEdit?.({ name: 'OpenAPI draft', version: '1.0.0', protocol: 'http', config: { base_url: 'https://api.example.test' }, actions: [] }, undefined, openApiMockDraftSaved)}>Edit OpenAPI mock</button>
      <button onClick={props.onClose}>Back from OpenAPI</button>
    </div>
  ),
}))

describe('YAMLImportChooser', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  it.each([
    ['Use Bruno importer', 'Bruno importer selected'],
    ['Use OpenAPI importer', 'OpenAPI importer selected'],
  ])('routes %s explicitly', (buttonLabel, expected) => {
    act(() => root.render(<YAMLImportChooser />))
    const button = [...container.querySelectorAll('button')].find((candidate) => candidate.textContent === buttonLabel)
    expect(button).toBeTruthy()
    act(() => button?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(container.textContent).toContain(expected)
  })

  it('returns to the chooser when a different file selection arrives', () => {
    const first = [new File(['title: First'], 'first.yml')]
    const second = [new File(['title: Second'], 'second.yml')]
    act(() => root.render(<YAMLImportChooser initialFiles={first} />))
    const brunoButton = [...container.querySelectorAll('button')].find((candidate) => candidate.textContent === 'Use Bruno importer')
    act(() => brunoButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    expect(container.textContent).toContain('Bruno importer selected')

    act(() => root.render(<YAMLImportChooser initialFiles={second} />))

    expect(container.textContent).toContain('Choose an importer')
    expect(container.textContent).not.toContain('Bruno importer selected')
    expect(container.textContent).not.toContain('OpenAPI importer selected')
  })

  it('keeps one shared destination authoritative across OpenAPI and Bruno saves', () => {
    const onImported = vi.fn()
    function Harness() {
      const [folderId, setFolderId] = useState('folder-shared')
      return (
        <YAMLImportChooser
          folderId={folderId}
          onFolderChange={setFolderId}
          onImported={onImported}
        />
      )
    }
    act(() => root.render(<Harness />))

    const click = (label: string) => act(() => {
      [...container.querySelectorAll<HTMLButtonElement>('button')]
        .find(button => button.textContent === label)
        ?.click()
    })

    click('Use OpenAPI importer')
    expect(container.querySelector('[data-testid="openapi-folder"]')?.textContent).toBe('folder-shared')
    click('Save OpenAPI mock')
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [{ name: 'OpenAPI saved', folder_id: 'folder-shared' }],
    })
    click('Back from OpenAPI')

    click('Use Bruno importer')
    expect(container.querySelector('[data-testid="bruno-folder"]')?.textContent).toBe('folder-shared')
    expect(container.querySelector('[data-testid="bruno-destination-owner"]')?.textContent).toBe('external')
    click('Choose shared folder from Bruno')
    expect(container.querySelector('[data-testid="bruno-folder"]')?.textContent).toBe('folder-from-bruno')
    click('Save Bruno mock')
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [{ name: 'Bruno saved', folder_id: 'folder-from-bruno' }],
    })
    click('Back from Bruno')

    click('Use OpenAPI importer')
    expect(container.querySelector('[data-testid="openapi-folder"]')?.textContent).toBe('folder-from-bruno')
  })

  it('reports choice transitions and resets cleanly via onChoiceChange', () => {
    const onChoiceChange = vi.fn()
    const first = [new File(['title: First'], 'first.yml')]
    const second = [new File(['title: Second'], 'second.yml')]

    act(() => root.render(<YAMLImportChooser initialFiles={first} onChoiceChange={onChoiceChange} />))
    const click = (label: string) => act(() => {
      [...container.querySelectorAll<HTMLButtonElement>('button')]
        .find(button => button.textContent === label)
        ?.click()
    })

    click('Use Bruno importer')
    expect(onChoiceChange).toHaveBeenLastCalledWith('bruno')
    click('Back from Bruno')
    expect(onChoiceChange).toHaveBeenLastCalledWith(null)
    click('Use OpenAPI importer')
    expect(onChoiceChange).toHaveBeenLastCalledWith('openapi')

    act(() => root.render(<YAMLImportChooser initialFiles={second} onChoiceChange={onChoiceChange} />))
    expect(onChoiceChange).toHaveBeenLastCalledWith(null)
  })

  it('skips leading OS junk and plain .txt notes when selecting the OpenAPI file', () => {
    const dsStore = new File(['meta'], '.DS_Store', { type: 'application/octet-stream' })
    const iconCr = new File(['icon'], 'Icon\r', { type: 'application/octet-stream' })
    const readme = new File(['notes'], 'readme.txt', { type: 'text/plain' })
    const yamlFile = new File(['title: Ambig'], 'example.yml', { type: 'text/yaml' })

    act(() => root.render(<YAMLImportChooser initialFiles={[dsStore, iconCr, readme, yamlFile]} />))
    const openApiBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Use OpenAPI importer')
    act(() => openApiBtn?.click())

    expect(container.querySelector('[data-testid="openapi-initial-file"]')?.textContent).toBe('example.yml')
  })

  it('forwards OpenAPI onEdit calls including the 3-arg onDraftSaved callback', () => {
    const onEdit = vi.fn()
    const yamlFile = new File(['openapi: "3.0.3"'], 'example.yml', { type: 'text/yaml' })

    act(() => root.render(<YAMLImportChooser initialFiles={[yamlFile]} onEdit={onEdit} />))
    const openApiBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Use OpenAPI importer')
    act(() => openApiBtn?.click())
    const editBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Edit OpenAPI mock')
    act(() => editBtn?.click())

    expect(onEdit).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(
      expect.objectContaining({ name: 'OpenAPI draft' }),
      undefined,
      openApiMockDraftSaved,
    )
  })

  it('preserves chosen importer when initialFiles clears on draft return, resetting only on new non-empty files', () => {
    const onChoiceChange = vi.fn()
    const first = [new File(['title: First'], 'first.yml')]
    const second = [new File(['title: Second'], 'second.yml')]

    act(() => root.render(<YAMLImportChooser initialFiles={first} onChoiceChange={onChoiceChange} />))
    const openApiBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Use OpenAPI importer')
    act(() => openApiBtn?.click())
    expect(container.textContent).toContain('OpenAPI importer selected')
    expect(container.querySelector('[data-testid="openapi-initial-file"]')?.textContent).toBe('first.yml')

    onChoiceChange.mockClear()
    act(() => root.render(<YAMLImportChooser initialFiles={undefined} onChoiceChange={onChoiceChange} />))
    expect(container.textContent).toContain('OpenAPI importer selected')
    expect(container.querySelector('[data-testid="openapi-initial-file"]')?.textContent).toBe('first.yml')
    expect(onChoiceChange).not.toHaveBeenCalled()

    act(() => root.render(<YAMLImportChooser initialFiles={second} onChoiceChange={onChoiceChange} />))
    expect(container.textContent).toContain('Choose an importer')
    expect(onChoiceChange).toHaveBeenLastCalledWith(null)
  })

  it('forwards onEdit to BrunoImport when Bruno is chosen from ambiguous YAML', () => {
    const onEdit = vi.fn()
    const yamlFile = new File(['title: Bruno-like'], 'ambiguous.yml', { type: 'text/yaml' })

    act(() => root.render(<YAMLImportChooser initialFiles={[yamlFile]} onEdit={onEdit} />))
    const brunoBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Use Bruno importer')
    act(() => brunoBtn?.click())
    const editBtn = [...container.querySelectorAll<HTMLButtonElement>('button')]
      .find(button => button.textContent === 'Edit Bruno mock')
    act(() => editBtn?.click())

    expect(onEdit).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Bruno draft' }))
  })
})
