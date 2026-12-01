import { useEffect, useId, useMemo } from 'react'
import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { DATA_ROW_STRATEGY_HELP, STRATEGY_OPTION_LABELS } from './scriptEditorParameterDataModel'
import { scriptDataUsage, type DataAliasUsage } from './scriptDataUsageModel'
import { parameterReadsDataset } from './dslParameterCatalog'
import { normalizeParameterDataLookup } from './scriptEditorImportModel'
import { useAnchoredPopover } from './ux/useAnchoredPopover'
import { parameterOptionLabel } from './parameterChoiceCopy'
import './ux/ux.css'

type ScriptParameter = NonNullable<ScriptDefinition['parameters']>[number]

function describeParameterRule(parameter: ScriptParameter): string {
  if (parameter.same_line_as) {
    return `Same row as ${parameter.same_line_as}`
  }
  const selection = parameterOptionLabel('selection', parameter.selection || 'sequential')
  const update = parameter.update === 'once'
    ? 'Once per VUser'
    : parameter.update === 'each_occurrence'
      ? 'Every reference'
      : 'Each iteration'
  return `${selection}, ${update}`
}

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
      else?: ScriptActionDefinition[]
      else_steps?: ScriptActionDefinition[]
      default?: ScriptActionDefinition[]
      cases?: Array<{ steps?: ScriptActionDefinition[] }>
      branches?: Array<{ steps?: ScriptActionDefinition[] }>
    } | undefined
    if (step.type === 'control_loop' && normalizeParameterDataLookup(control?.for_each?.source) === sourceKey) {
      out.push({
        name: step.name || 'For-each loop',
        rowVar: (control?.for_each?.var || 'row').trim() || 'row',
      })
    }
    collectForEachLoops(control?.steps, sourceKey, out)
    collectForEachLoops(control?.else, sourceKey, out)
    collectForEachLoops(control?.else_steps, sourceKey, out)
    collectForEachLoops(control?.default, sourceKey, out)
    for (const item of control?.cases || []) {
      collectForEachLoops(item.steps, sourceKey, out)
    }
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
  /** Omit the outer region landmark and heading when rendered inside an explicit dialog wrapper. */
  hideHeading?: boolean
}

export default function DatasetReadExplainer({
  script,
  source,
  dataUsage,
  onShowParameter,
  hideHeading = false,
}: DatasetReadExplainerProps) {
  const sourceKey = normalizeParameterDataLookup(source.name)
  const mappedParameters = useMemo(
    () =>
      (script.parameters || [])
        .map((parameter, index) => ({ parameter, index }))
        .filter(({ parameter }) => parameterReadsDataset(parameter) && normalizeParameterDataLookup(parameter.data_source) === sourceKey),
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
  const strategyLabel = STRATEGY_OPTION_LABELS[strategy] || strategy
  const strategyHelp = DATA_ROW_STRATEGY_HELP[strategy] || ''
  const hasAnyConsumer = mappedParameters.length > 0 || Boolean(directUsage) || forEachLoops.length > 0

  const fileBody = (
    <p>Steps read this file&apos;s content as <code>{`{{file.${source.name}}}`}</code>. It has no rows.</p>
  )

  if (sourceType === 'file') {
    if (hideHeading) {
      return <div className="dataset-read-explainer">{fileBody}</div>
    }
    return (
      <section className="dataset-read-explainer" aria-label={`How ${source.name} is read`}>
        <h4>How this data is read</h4>
        {fileBody}
      </section>
    )
  }

  const datasetBody = (
    <>
      {!hasAnyConsumer && (
        <p className="parameter-info-help">Nothing in this script reads this dataset yet.</p>
      )}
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
                  <code>{parameter.name}</code> → {parameter.column || 'default column'} ({describeParameterRule(parameter)})
                </button>
              ))}
            </div>
          ) : (
            <span className="parameter-info-help">No parameters are mapped to this dataset yet.</span>
          )}
          <span className="parameter-info-help">Each mapped parameter uses its own selection and update cadence unless linked with Same row as.</span>
        </div>

        <div className="dataset-read-channel">
          <strong>Direct references</strong>
          {directUsage ? (
            <span>
              Reads <code>{`{{data.${directUsage.alias}.${directUsage.columns[0] || '<column>'}}}`}</code>
              {directUsage.columns.length > 1 ? ` (+${directUsage.columns.length - 1} more columns)` : ''} using{' '}
              <strong>{strategyLabel}</strong> (<code>{strategy}</code>).{' '}
              {strategyHelp}
            </span>
          ) : (
            <span className="parameter-info-help">
              No direct <code>{`{{data.${source.name}.<column>}}`}</code> references yet. Direct references use{' '}
              <strong>{strategyLabel}</strong> (<code>{strategy}</code>){strategyHelp ? `: ${strategyHelp}` : '.'}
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
              . Walks every row in order without changing the dataset&apos;s shared row position.
            </span>
          ) : (
            <span className="parameter-info-help">
              No <code>for_each</code> loop iterates this dataset (loops walk every row in order without changing the dataset&apos;s shared row position).
            </span>
          )}
        </div>
      </div>
      <p className="parameter-info-help">
        At the start of each iteration, one row is loaded for direct <code>{`{{data.${source.name}.<column>}}`}</code> references from this dataset&apos;s shared position (every <code>{`{{data.${source.name}.*}}`}</code> reference in that iteration sees the same row). Mapped parameters track their own positions independently unless linked with Same row as.
      </p>
      <p className="parameter-info-help">
        A scenario data binding with the alias <code>{source.name}</code> replaces this dataset for that scenario&apos;s runs.
      </p>
    </>
  )

  if (hideHeading) {
    return <div className="dataset-read-explainer">{datasetBody}</div>
  }

  return (
    <section className="dataset-read-explainer" aria-label={`How ${source.name} is read`}>
      <h4>How this data is read</h4>
      {datasetBody}
    </section>
  )
}

/**
 * Anchored non-blocking dialog trigger showing how parameters, direct data
 * references, and for-each loops consume the active dataset.
 */
export function DatasetReadPopover({
  script,
  source,
  dataUsage,
  onShowParameter,
}: Omit<DatasetReadExplainerProps, 'hideHeading'>) {
  const { open, position, toggle, close, containerRef, triggerRef, panelRef } = useAnchoredPopover({ align: 'end' })
  const panelId = useId()
  const titleId = useId()

  useEffect(() => {
    if (open) panelRef.current?.focus()
  }, [open, panelRef])

  return (
    <div ref={element => { containerRef.current = element }} className="ux-info-popover dataset-read-popover">
      <button
        ref={triggerRef}
        type="button"
        className="btn btn-sm btn-secondary"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        onClick={toggle}
      >
        How this data is read
      </button>
      {open && (
        <div
          ref={panelRef}
          id={panelId}
          className="ux-info-popover-panel dataset-read-popover-panel"
          role="dialog"
          aria-labelledby={titleId}
          tabIndex={-1}
          style={position || undefined}
        >
          <div className="dataset-read-popover-header">
            <h4 id={titleId} className="ux-info-popover-title">How this data is read</h4>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => close(true)}>Close</button>
          </div>
          <DatasetReadExplainer
            script={script}
            source={source}
            dataUsage={dataUsage}
            hideHeading
            onShowParameter={index => {
              close(false)
              onShowParameter(index)
            }}
          />
        </div>
      )}
    </div>
  )
}
