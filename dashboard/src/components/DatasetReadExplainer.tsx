import { useMemo } from 'react'
import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { scriptDataUsage, type DataAliasUsage } from './scriptDataUsageModel'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'

interface ForEachLoopUse {
  name: string
  rowVar: string
}

function collectForEachLoops(
  steps: ScriptActionDefinition[] | undefined,
  sourceKey: string,
  out: ForEachLoopUse[],
) {
  for (const step of steps || []) {
    const control = step.control as {
      for_each?: { source?: string; var?: string }
      steps?: ScriptActionDefinition[]
      else_steps?: ScriptActionDefinition[]
      branches?: Array<{ steps?: ScriptActionDefinition[] }>
    } | undefined
    if (step.type === 'control_loop' && normalizeParameterDataLookup(control?.for_each?.source) === sourceKey) {
      out.push({
        name: step.name || 'For-each loop',
        rowVar: (control?.for_each?.var || 'row').trim() || 'row',
      })
    }
    collectForEachLoops(control?.steps, sourceKey, out)
    collectForEachLoops(control?.else_steps, sourceKey, out)
    for (const branch of control?.branches || []) {
      collectForEachLoops(branch.steps, sourceKey, out)
    }
  }
}

export interface DatasetReadExplainerProps {
  script: ScriptDefinition
  source: ScriptDataSource
  dataUsage?: DataAliasUsage[]
  onShowParameter: (index: number) => void
}

export default function DatasetReadExplainer({
  script,
  source,
  dataUsage,
  onShowParameter,
}: DatasetReadExplainerProps) {
  const sourceKey = normalizeParameterDataLookup(source.name)
  const mappedParameters = useMemo(
    () =>
      (script.parameters || [])
        .map((parameter, index) => ({ parameter, index }))
        .filter(({ parameter }) => normalizeParameterDataLookup(parameter.data_source) === sourceKey),
    [script.parameters, sourceKey],
  )
  const resolvedUsage = useMemo(() => dataUsage ?? scriptDataUsage(script), [dataUsage, script])
  const directUsage = useMemo(
    () => resolvedUsage.find(item => normalizeParameterDataLookup(item.alias) === sourceKey && item.readsEachIteration) || null,
    [resolvedUsage, sourceKey],
  )
  const forEachLoops = useMemo(() => {
    const loops: ForEachLoopUse[] = []
    if (!sourceKey) return loops
    collectForEachLoops(script.init, sourceKey, loops)
    collectForEachLoops(script.actions, sourceKey, loops)
    collectForEachLoops(script.teardown, sourceKey, loops)
    return loops
  }, [script.actions, script.init, script.teardown, sourceKey])

  const sourceType = (source.type || 'csv').trim().toLowerCase() || 'csv'
  const strategy = (source.strategy || 'sequential').trim().toLowerCase() || 'sequential'

  if (sourceType === 'file') {
    return (
      <section className="dataset-read-explainer" aria-label={`How ${source.name} is read`}>
        <h4>How this data is read</h4>
        <p>Steps read this file&apos;s content as <code>{`{{file.${source.name}}}`}</code>. It has no rows.</p>
      </section>
    )
  }

  return (
    <section className="dataset-read-explainer" aria-label={`How ${source.name} is read`}>
      <h4>How this data is read</h4>
      <p>
        Changes to rows and file structure apply to every consumer of <strong>{source.name}</strong>.
      </p>
      <div className="dataset-usage" aria-label="Dataset parameter mappings">
        <div className="dataset-read-channel">
          <strong>Parameters ({mappedParameters.length})</strong>
          {mappedParameters.length > 0 ? (
            <div className="dataset-read-links">
              {mappedParameters.map(({ parameter, index }) => (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  key={`${parameter.name}-${index}`}
                  onClick={() => onShowParameter(index)}
                >
                  <code>{parameter.name}</code> → {parameter.column || 'default column'}
                </button>
              ))}
            </div>
          ) : (
            <span className="parameter-info-help">No parameters are mapped to this dataset yet.</span>
          )}
          <span className="parameter-info-help">Each mapped parameter chooses its own selection and update rules.</span>
        </div>

        <div className="dataset-read-channel">
          <strong>Direct references</strong>
          {directUsage ? (
            <span>
              Reads <code>{`{{data.${directUsage.alias}.${directUsage.columns[0] || '<column>'}}}`}</code>
              {directUsage.columns.length > 1 ? ` (+${directUsage.columns.length - 1} more columns)` : ''} using the{' '}
              <code>{strategy}</code> row strategy.
            </span>
          ) : (
            <span className="parameter-info-help">
              No direct <code>{`{{data.${source.name}.<column>}}`}</code> references yet (uses row strategy{' '}
              <code>{strategy}</code>).
            </span>
          )}
        </div>

        <div className="dataset-read-channel">
          <strong>For-each loops ({forEachLoops.length})</strong>
          {forEachLoops.length > 0 ? (
            <span>
              {forEachLoops.map((loop, idx) => (
                <span key={`${loop.name}-${idx}`}>
                  {idx > 0 ? ', ' : ''}
                  {loop.name} (<code>{`{{var.${loop.rowVar}.<column>}}`}</code>)
                </span>
              ))}
              . Walks every row in order without advancing the per-VUser cursor.
            </span>
          ) : (
            <span className="parameter-info-help">
              No <code>for_each</code> loop iterates this dataset (loops walk every row in order without advancing the per-VUser cursor).
            </span>
          )}
        </div>
      </div>
      <p className="parameter-info-help">
        Each mapped parameter and each direct <code>{`{{data.${source.name}.<column>}}`}</code> reference keeps its own cursor. To keep values from one row together, read them with <code>{`{{data.${source.name}.<column>}}`}</code> or link parameters with Same line as.
      </p>
      <p className="parameter-info-help">
        A scenario data binding with the alias <code>{source.name}</code> replaces this dataset for that scenario&apos;s runs.
      </p>
    </section>
  )
}
