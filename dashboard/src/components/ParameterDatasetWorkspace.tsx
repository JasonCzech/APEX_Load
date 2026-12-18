import { useId, useRef } from 'react'
import { DatasetReadPopover } from './DatasetReadExplainer'
import DatasetSettings from './DatasetSettings'
import LinkedDatasetWorkspace from './LinkedDatasetWorkspace'
import LiveTableDatasetWorkspaceMount from './LiveTableDatasetWorkspaceMount'
import { isLiveTableDataset } from './liveTableDatasetLabels'
import { isLinkedDataset } from './linkedDatasetModel'
import { DATASET_POOL_MOVE_ACCESS_FAILED } from './datasetPoolMoveModel'
import type { DataAliasUsage } from './scriptDataUsageModel'
import type { ParameterDataDialogProps } from './ScriptEditorParameterDataDialog'
import { ParameterDataEditor, type DatasetRawDraft } from './ScriptEditorParameterDataSources'
import { rawDraftKey } from './scriptEditorParameterDataModel'
import { isDelimitedDataSource } from './inlineDataCodec'
import { parameterReadsDataset } from './dslParameterCatalog'
import { datasetRemovalImpact } from './parameterIntegrity'
import { parseInlineData, summarizeInlineData, validateInlineData } from './scriptEditorUtils'
import { confirmAction } from './ux/confirmAction'

export function ParameterDatasetWorkspace(props: ParameterDataDialogProps & {
  index?: number
  dataUsage?: DataAliasUsage[]
  rawDrafts?: Record<string, DatasetRawDraft>
  onRawDraftChange?: (sourceName: string, draft: DatasetRawDraft | null) => void
  onShowParameter: (index: number) => void
}) {
  const latestProps = useRef(props)
  latestProps.current = props
  const sources = props.script.data_sources || []
  const index = props.index !== undefined && sources[props.index] ? props.index : 0
  const source = sources[index]
  const parameters = props.script.parameters?.filter(parameter => parameterReadsDataset(parameter) && parameter.data_source?.trim().toLowerCase() === source?.name.trim().toLowerCase()) || []
  const blocker = !props.readOnly && props.onMoveDatasetToPool && source ? (props.moveDatasetBlocker?.(index) || '') : ''
  const moveReasonId = `${useId()}-move-reason`
  const requestRemoveDataSource = async (name: string) => {
    const impact = datasetRemovalImpact(props.script, name)
    if (impact.parameters.length > 0 || impact.stepPaths.length > 0) {
      const hasParamRef = impact.stepPaths.some(path => path.startsWith('parameters['))
      const refLabel = hasParamRef ? 'script field' : 'step field'
      const used = [
        impact.parameters.length ? `${impact.parameters.length} parameter${impact.parameters.length === 1 ? '' : 's'} (${impact.parameters.slice(0, 3).join(', ')}${impact.parameters.length > 3 ? ', …' : ''})` : '',
        impact.stepPaths.length ? `${impact.stepPaths.length} ${refLabel}${impact.stepPaths.length === 1 ? '' : 's'}` : '',
      ].filter(Boolean).join(' and ')
      const accepted = await confirmAction(`"${name}" is used by ${used}. They will stop resolving until you fix them. Undo structural edit restores the dataset.`, { title: 'Delete dataset?', confirmLabel: 'Delete dataset', destructive: true })
      if (!accepted) return
    }
    latestProps.current.onRemoveDataSource?.(name)
  }
  if (!source) return null
  if (isLiveTableDataset(source)) {
    return <LiveTableDatasetWorkspaceMount
      key={`${index}:live:${source.name}`}
      script={props.script}
      index={index}
      source={source}
      linking={props.dataPoolLinking}
      readOnly={Boolean(props.readOnly)}
      dataUsage={props.dataUsage}
      onRequestRemove={props.onRemoveDataSource ? name => void requestRemoveDataSource(name) : undefined}
      onShowParameter={props.onShowParameter}
    />
  }
  if (isLinkedDataset(source)) {
    return <LinkedDatasetWorkspace
      key={`${index}:${source.pool_id || ''}`}
      script={props.script}
      index={index}
      source={source}
      linking={props.dataPoolLinking}
      readOnly={props.readOnly}
      dataUsage={props.dataUsage}
      onRequestRemove={props.onRemoveDataSource ? name => void requestRemoveDataSource(name) : undefined}
      onShowParameter={props.onShowParameter}
    />
  }
  return <section className="dataset-workspace" aria-label={`Dataset ${source.name}`}>
    <>
      <div className="dataset-workspace-header">
        <div className="dataset-workspace-title-group">
          <h3>{source.name}</h3>
          <p className="dataset-workspace-subtitle">
            Dataset · {parameters.length} parameter {parameters.length === 1 ? 'mapping' : 'mappings'}. Changes to rows and file structure apply to every mapping.
          </p>
        </div>
        <div className="parameter-workspace-actions">
          <DatasetReadPopover script={props.script} source={source} dataUsage={props.dataUsage} onShowParameter={props.onShowParameter} />
          {!props.readOnly && props.onMoveDatasetToPool && (
            <button
              type="button"
              className="btn btn-sm btn-secondary"
              disabled={Boolean(blocker)}
              title={blocker || undefined}
              aria-describedby={blocker ? moveReasonId : undefined}
              onClick={() => props.onMoveDatasetToPool!(index)}
            >
              Move rows to a data pool
            </button>
          )}
          {!props.readOnly && props.dataPoolLinking?.onReplaceWithDataPool && (source.type || 'csv').trim().toLowerCase() !== 'file' && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={() => props.dataPoolLinking!.onReplaceWithDataPool!(index)}>
              Use a data pool instead
            </button>
          )}
          {!props.readOnly && props.onRemoveDataSource && (
            <button type="button" className="btn btn-sm btn-danger" onClick={() => void requestRemoveDataSource(source.name)}>
              Delete dataset
            </button>
          )}
        </div>
      </div>
      {blocker && (
        <p id={moveReasonId} className="new-test-inline-note" tabIndex={-1}>
          <span role="status">{blocker}</span>
          {/* The button goes while the check runs: focus stays on the note, which says so. */}
          {blocker === DATASET_POOL_MOVE_ACCESS_FAILED && props.dataPoolLinking?.retryManageAccess && <>{' '}<button type="button" className="btn btn-sm btn-ghost" onClick={() => { document.getElementById(moveReasonId)?.focus(); props.dataPoolLinking!.retryManageAccess!() }}>Try again</button></>}
        </p>
      )}
      <DatasetSettings index={index} source={source} readOnly={props.readOnly} onUpdateDataSource={props.onUpdateDataSource} />
      {!isDelimitedDataSource(source) ? <p role="status">{source.type.toUpperCase()} data is read-only here. Edit this data source in the DSL tab.</p> : !source.inline_data?.trim() && (source.path || source.storage_ref || source.staged_asset) ? <p role="status">External source: <code>{source.path || source.storage_ref || source.staged_asset}</code>. Contents are not loaded here. Attach an inline copy to inspect it; generator availability is checked by execution preflight.<label className="btn btn-secondary file-btn">Attach inline copy<input type="file" accept=".csv,.dat,.txt" disabled={props.readOnly} onChange={event => { props.onImportDataSourceFile(index, event.target.files?.[0] || null); event.currentTarget.value = '' }} /></label></p> : <ParameterDataEditor
        {...props}
        showHeaderTitle={false}
        key={`${index}:${source.name}`}
        index={index}
        source={source}
        dataEditorMode={props.dataEditorMode[index] || 'grid'}
        history={props.dataSourceHistory[index]}
        rawDraft={props.rawDrafts?.[rawDraftKey(source.name)] ?? null}
        onRawDraftChange={next => props.onRawDraftChange?.(source.name, next)}
        parsed={parseInlineData(source)}
        summary={summarizeInlineData(source)}
        warnings={validateInlineData(source)}
      />}
    </>
  </section>
}
