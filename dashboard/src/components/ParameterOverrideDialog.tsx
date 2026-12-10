import { useEffect, useMemo, useState } from 'react'
import ModalDialog from './ux/ModalDialog'
import LoadingState from './ux/LoadingState'
import Notice from './ux/Notice'
import ParameterForm from './ParameterForm'
import { useDslParameterCatalog } from './dslParameterCatalog'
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
  const [draft, setDraft] = useState<ParameterPatch>(() => mergePatch(undefined, patch || {}))

  useEffect(() => {
    setDraft(mergePatch(undefined, patch || {}))
  }, [groupName, inherited.name, patch])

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

  return (
    <ModalDialog
      open
      title={`${inherited.name} — ${groupName}`}
      subtitle={`${LAYER_LABELS[layer]} override. Fields you do not change keep the value shown as inherited.`}
      headerTag="h2"
      size="md"
      className="group-run-settings-dialog inputs-override-dialog"
      bodyClassName="group-run-settings-body"
      returnFocusSelector={returnFocusSelector}
      onClose={onClose}
      footer={(
        <>
          <button
            type="button"
            className="btn btn-ghost"
            disabled={!hasDraft}
            onClick={() => setDraft({})}
          >
            Reset to inherited
          </button>
          <div className="action-parameter-editor-actions group-run-settings-actions">
            <button type="button" className="btn btn-secondary" onClick={onClose}>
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
        </>
      )}
    >
      {catalogStatus === 'loading' && <LoadingState what="parameter fields" inline />}
      {catalogStatus === 'failed' && (
        <Notice
          tone="error"
          action={<button type="button" className="btn btn-secondary btn-sm" onClick={retryCatalog}>Retry</button>}
        >
          Unable to load parameter fields from the controller; using built-in field definitions.
        </Notice>
      )}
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
    </ModalDialog>
  )
}
