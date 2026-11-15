import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import DialogLayer from './ux/DialogLayer'
import LoadingState from './ux/LoadingState'
import Notice from './ux/Notice'
import ParameterForm from './ParameterForm'
import { useDslParameterCatalog } from './dslParameterCatalog'
import { useModalDialog } from '../hooks/useModalDialog'
import type { InputLayer, ParameterPatch } from '../types/inputs'
import type { ScriptDataSource, ScriptParameterDefinition } from '../types/scripts'
import { applyParameterPatch, hasParameterPatch, LAYER_LABELS, mergePatch } from './inputsModel'
import './ScriptEditor.css'
import './GroupRunSettingsDialog.css'
import './InputsPanel.css'

export interface ParameterOverrideDataSource {
  name: string
  columns?: string[]
}

export interface ParameterOverrideDialogProps {
  groupName: string
  layer: InputLayer
  /** The parameter as the lower layers leave it. */
  inherited: ScriptParameterDefinition
  /** This layer's current patch. */
  patch?: ParameterPatch
  dataSources: ParameterOverrideDataSource[]
  parameterNames: string[]
  readOnlyFields?: string[]
  onApply: (patch: ParameterPatch | undefined) => void
  onClose: () => void
  returnFocusSelector: string
}

export default function ParameterOverrideDialog({
  groupName,
  layer,
  inherited,
  patch,
  dataSources,
  parameterNames,
  readOnlyFields,
  onApply,
  onClose,
  returnFocusSelector,
}: ParameterOverrideDialogProps) {
  const titleId = useId()
  const dialogRef = useRef<HTMLDivElement>(null)
  const closeButtonRef = useRef<HTMLButtonElement>(null)
  const [draft, setDraft] = useState<ParameterPatch>(() => mergePatch(undefined, patch || {}))

  useEffect(() => {
    setDraft(mergePatch(undefined, patch || {}))
  }, [groupName, inherited.name, patch])

  useModalDialog({
    dialogRef,
    initialFocusRef: closeButtonRef,
    onClose,
    returnFocusSelector,
  })

  const { catalog, status: catalogStatus, retry: retryCatalog } = useDslParameterCatalog()

  const adaptedSources = useMemo<ScriptDataSource[]>(
    () => dataSources.map(source => ({
      name: source.name,
      type: 'csv',
      strategy: 'sequential',
      first_row_header: true,
      columns: source.columns || [],
    })),
    [dataSources],
  )

  const otherParameterNames = useMemo(
    () => parameterNames.filter(name => name.trim().toLowerCase() !== inherited.name.trim().toLowerCase()),
    [inherited.name, parameterNames],
  )

  const hasDraft = hasParameterPatch(draft)

  return createPortal(
    <DialogLayer>
      <div className="editor-dialog-backdrop group-run-settings-overlay inputs-override-overlay" role="presentation">
        <div
          ref={dialogRef}
          className="editor-dialog group-run-settings-dialog inputs-override-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
        >
          <header className="editor-dialog-header group-run-settings-header">
            <div>
              <h2 id={titleId} className="panel-title">{inherited.name} — {groupName}</h2>
              <p className="editor-dialog-subtitle">
                {LAYER_LABELS[layer]} override. Fields you do not change keep the value shown as inherited.
              </p>
            </div>
            <button
              ref={closeButtonRef}
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={onClose}
            >
              Close
            </button>
          </header>

          <div className="editor-dialog-body group-run-settings-body">
            {catalogStatus === 'loading' && <LoadingState what="parameter fields" inline />}
            {catalogStatus === 'failed' && (
              <Notice
                tone="error"
                action={<button type="button" className="btn btn-secondary btn-sm" onClick={retryCatalog}>Retry</button>}
              >
                Unable to load parameter fields.
              </Notice>
            )}
            {catalogStatus === 'ready' && (
              <ParameterForm
                mode="override"
                catalog={catalog}
                parameter={applyParameterPatch(inherited, draft)}
                inherited={inherited}
                dataSources={adaptedSources}
                columnsForSource={source => source.columns || []}
                parameterNames={otherParameterNames}
                readOnlyFields={readOnlyFields}
                onChange={delta => setDraft(current => mergePatch(current, delta))}
              />
            )}
          </div>

          <footer className="settings-status-header group-run-settings-footer">
            <button
              type="button"
              className="btn btn-ghost"
              disabled={!hasDraft}
              onClick={() => setDraft({})}
            >
              Reset to inherited
            </button>
            <div className="action-parameter-editor-actions group-run-settings-actions">
              <button type="button" className="btn" onClick={onClose}>
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => {
                  onApply(hasDraft ? draft : undefined)
                  onClose()
                }}
              >
                Apply
              </button>
            </div>
          </footer>
        </div>
      </div>
    </DialogLayer>,
    document.body,
  )
}
