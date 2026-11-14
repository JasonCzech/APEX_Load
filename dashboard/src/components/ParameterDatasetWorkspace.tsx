import { useEffect, useRef, useState } from 'react'
import type { ParameterDataDialogProps } from './ScriptEditorParameterFeatures'
import { ParameterDataEditor } from './ScriptEditorParameterDataSources'
import { isDelimitedDataSource } from './inlineDataCodec'
import { datasetRemovalImpact } from './parameterIntegrity'
import { parseInlineData, summarizeInlineData, validateInlineData } from './scriptEditorUtils'
import { confirmAction } from './ux/confirmAction'

export function ParameterDatasetWorkspace(props: ParameterDataDialogProps & { onShowParameter: (index: number) => void }) {
  const [selectedIndex, setSelectedIndex] = useState(props.openDataEditor ?? 0)
  useEffect(() => { if (props.openDataEditor !== null) setSelectedIndex(props.openDataEditor) }, [props.openDataEditor])
  const latestProps = useRef(props)
  latestProps.current = props
  const sources = props.script.data_sources || []
  const index = sources[selectedIndex] ? selectedIndex : 0
  const source = sources[index]
  const parameters = props.script.parameters?.filter(parameter => parameter.data_source?.trim().toLowerCase() === source?.name.trim().toLowerCase()) || []
  const requestRemoveDataSource = async (name: string) => {
    const impact = datasetRemovalImpact(props.script, name)
    if (impact.parameters.length > 0 || impact.stepPaths.length > 0) {
      const used = [
        impact.parameters.length ? `${impact.parameters.length} parameter${impact.parameters.length === 1 ? '' : 's'} (${impact.parameters.slice(0, 3).join(', ')}${impact.parameters.length > 3 ? ', …' : ''})` : '',
        impact.stepPaths.length ? `${impact.stepPaths.length} step field${impact.stepPaths.length === 1 ? '' : 's'}` : '',
      ].filter(Boolean).join(' and ')
      const accepted = await confirmAction(`"${name}" is used by ${used}. They will stop resolving until you fix them. Undo structural edit restores the dataset.`, { title: 'Delete dataset?', confirmLabel: 'Delete dataset', destructive: true })
      if (!accepted) return
    }
    latestProps.current.onRemoveDataSource?.(name)
  }
  return <section className="dataset-workspace" aria-label="Shared datasets">
    <div className="parameter-workspace-actions">
      <label>Dataset<select aria-label="Dataset" value={index} onChange={event => setSelectedIndex(Number(event.target.value))}>{sources.map((item, position) => <option key={position} value={position}>{item.name}</option>)}</select></label>
      {props.onAddDataset && <button type="button" className="btn btn-sm btn-secondary" onClick={props.onAddDataset}>+ Dataset</button>}
      {props.onMergeSources && <button type="button" className="btn btn-sm btn-secondary" disabled={!props.mergeSummary?.canMerge} onClick={props.onMergeSources}>Merge compatible sources</button>}
      {props.onRemoveDataSource && source && <button type="button" className="btn btn-sm btn-danger" onClick={() => void requestRemoveDataSource(source.name)}>Delete dataset</button>}
    </div>
    {!source ? <p>No shared datasets. Add a file parameter or import a script with parameter data.</p> : <>
      <p>Shared dataset · {parameters.length} parameter mappings. Changes to rows and file structure apply to every mapping.</p>
      <div className="dataset-usage" aria-label="Dataset parameter mappings">{parameters.map(parameter => <button type="button" className="btn btn-sm btn-ghost" key={parameter.name} onClick={() => props.onShowParameter(props.script.parameters!.indexOf(parameter))}><code>{parameter.name}</code> → {parameter.column || 'default column'}</button>)}</div>
      {!isDelimitedDataSource(source) ? <p role="status">{source.type.toUpperCase()} data is read-only here. Edit this data source in the DSL tab.</p> : !source.inline_data?.trim() && (source.path || source.storage_ref || source.staged_asset) ? <p role="status">External source: <code>{source.path || source.storage_ref || source.staged_asset}</code>. Contents are not loaded here. Attach an inline copy to inspect it; generator availability is checked by execution preflight.<label className="btn btn-secondary file-btn">Attach inline copy<input type="file" accept=".csv,.dat,.txt" onChange={event => { props.onImportDataSourceFile(index, event.target.files?.[0] || null); event.currentTarget.value = '' }} /></label></p> : <ParameterDataEditor
        {...props}
        key={`${index}:${source.name}`}
        index={index}
        source={source}
        dataEditorMode={props.dataEditorMode[index] || 'grid'}
        history={props.dataSourceHistory[index]}
        parsed={parseInlineData(source)}
        summary={summarizeInlineData(source)}
        warnings={validateInlineData(source)}
      />}
    </>}
  </section>
}
