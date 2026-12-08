import { useEffect, useMemo, useState } from 'react'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'

import { type StoredScript } from '../types'
import { type ScriptDefinition } from '../types/scripts'
import { type DraftEditorFocus, type ImportedSaveResult } from './useScriptsAuthoringState'
import { importJunkReason } from '../utils/importJunkFiles'
import BrunoImport from './BrunoImport'
import ProtocolAssetImport from './ProtocolAssetImport'

interface Props {
  initialFiles?: File[] | null
  projectId?: string
  folderId?: string | null
  onFolderChange?: (folderId: string) => void
  onImported?: (result: ImportedSaveResult) => void
  onEdit?: (script: ScriptDefinition, focus?: DraftEditorFocus, onDraftSaved?: (saved: StoredScript) => void) => void
  onClose?: () => void
  onOperationBusyChange?: (busy: boolean) => void
  onChoiceChange?: (choice: 'bruno' | 'openapi' | null) => void
}

export default function YAMLImportChooser({ initialFiles, projectId, folderId, onFolderChange, onImported, onEdit, onClose, onOperationBusyChange, onChoiceChange }: Props) {
  const hasTopbar = useHasTopbarContributionProvider()
  const [selection, setSelection] = useState<{
    source: File[] | null | undefined
    retainedFiles: File[]
    choice: 'bruno' | 'openapi' | null
  }>(() => ({
    source: initialFiles,
    retainedFiles: initialFiles && initialFiles.length > 0 ? initialFiles : [],
    choice: null,
  }))
  const hasIncomingFiles = Boolean(initialFiles && initialFiles.length > 0)
  const resetForNewFiles = hasIncomingFiles && selection.source !== initialFiles
  const choice = resetForNewFiles ? null : selection.choice
  const activeFiles = useMemo(
    () => (initialFiles && initialFiles.length > 0 ? initialFiles : selection.retainedFiles),
    [initialFiles, selection.retainedFiles],
  )
  const setChoice = (nextChoice: 'bruno' | 'openapi' | null) => {
    setSelection({ source: initialFiles, retainedFiles: activeFiles, choice: nextChoice })
    onChoiceChange?.(nextChoice)
  }
  useEffect(() => {
    if (selection.source === initialFiles) return
    if (initialFiles && initialFiles.length > 0) {
      setSelection({ source: initialFiles, retainedFiles: initialFiles, choice: null })
      onChoiceChange?.(null)
      return
    }
    setSelection(previous => ({ ...previous, source: initialFiles }))
  }, [initialFiles, onChoiceChange, selection.source])
  const cleanFiles = useMemo(
    () => activeFiles.filter(file => Boolean(file) && !importJunkReason(file.webkitRelativePath || file.name)),
    [activeFiles],
  )
  const openAPIInitialFile = useMemo(
    () => cleanFiles.find(file => /\.(?:openapi\.(?:ya?ml|json)|ya?ml|json)$/i.test(file.name)) || cleanFiles[0] || null,
    [cleanFiles],
  )
  if (choice === 'bruno') {
    return <BrunoImport initialFiles={cleanFiles.length > 0 ? cleanFiles : undefined} projectId={projectId} folderId={folderId} onFolderChange={onFolderChange} destinationFolderManagedExternally onImported={onImported} onEdit={onEdit} onClose={() => setChoice(null)} onOperationBusyChange={onOperationBusyChange} />
  }
  if (choice === 'openapi') {
    return <ProtocolAssetImport kind="openapi" initialFile={openAPIInitialFile} projectId={projectId} folderId={folderId} onImported={onImported} onEdit={onEdit} onClose={() => setChoice(null)} onOperationBusyChange={onOperationBusyChange} />
  }
  return (
    <div className="bruno-import">
      <header className="bruno-import-header">
        <div>
          <span className="bruno-kicker">Ambiguous YAML source</span>
          <h2 className={hasTopbar ? 'sr-only' : undefined}>Choose an importer</h2>
          <p>The file does not contain a definitive Bruno or OpenAPI marker. Choose the source format; neither importer will silently reinterpret unsupported content.</p>
        </div>
        {onClose && <button className="btn btn-secondary" onClick={onClose}>Back</button>}
      </header>
      <section className="bruno-summary-grid">
        <article className="bruno-card">
          <span className="bruno-kicker">Native HTTP conversion</span>
          <h3>Bruno collection or request</h3>
          <p>Convert supported Bruno HTTP requests into native APEX scripts and review conversion requirements before replay.</p>
          <button className="btn btn-primary" data-help-topic="import.yaml_choice" onClick={() => setChoice('bruno')}>Use Bruno importer</button>
        </article>
        <article className="bruno-card">
          <span className="bruno-kicker">Native HTTP generation</span>
          <h3>OpenAPI / Swagger contract</h3>
          <p>Generate a native APEX HTTP draft from an OpenAPI contract with operations, examples, authentication placeholders, and schema review.</p>
          <button className="btn btn-secondary" data-help-topic="import.yaml_choice" onClick={() => setChoice('openapi')}>Use OpenAPI importer</button>
        </article>
      </section>
    </div>
  )
}
