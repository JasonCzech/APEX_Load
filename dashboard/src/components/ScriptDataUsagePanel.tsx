import type { ReactNode } from 'react'

import { useDslActionCatalog } from './dslActionCatalog'
import type { DataAliasStep, DataAliasUsage } from './scriptDataUsageModel'
import './ScriptDataUsagePanel.css'

export interface ScriptDataAliasDetailProps {
  item: DataAliasUsage
  saved: boolean
  onSelectStep: (step: DataAliasStep) => void
  /** The script also holds a dataset with this name. */
  alsoDataset?: boolean
  children?: ReactNode
}

function ScriptDataUsageStatus({ saved }: { saved: boolean }) {
  return (
    <p role="status">
      {saved
        ? 'Link a data pool or a live table for this name here, or let a plan entry or run supply it.'
        : 'Save the script, then link this name here or let a plan entry or run supply it.'}
    </p>
  )
}

function ScriptDataAliasBody({
  item,
  onSelectStep,
  operationLabel,
  showAliasHeading = true,
  children,
}: ScriptDataAliasDetailProps & { operationLabel: (value: string) => string; showAliasHeading?: boolean }) {
  return (
    <>
      {showAliasHeading && <h4><code>{item.alias}</code></h4>}
      <dl>
        <dt>Columns</dt>
        <dd>{item.columns.length ? item.columns.join(', ') : 'None named yet'}</dd>
        <dt>Table steps</dt>
        <dd>{item.steps.length || item.nativeOperations.length ? <ul className="script-data-steps">
          {item.steps.map((step, at) => <li key={at}><button type="button" className="link-button" onClick={() => onSelectStep(step)}>{step.name}</button> <small>{operationLabel(step.operation)}</small></li>)}
          {item.nativeOperations.length > 0 && <li>Native code: {item.nativeOperations.map(operationLabel).join(', ')}</li>}
        </ul> : 'None'}</dd>
        <dt>Each iteration</dt>
        <dd>{item.readsEachIteration ? <>Expects a row from the binding (<code>{`{{data.${item.alias}.…}}`}</code>)</> : 'Expects no row from the binding'}</dd>
      </dl>
      {children}
    </>
  )
}

export function ScriptDataAliasDetail({
  item,
  saved,
  onSelectStep,
  alsoDataset = false,
  children,
}: ScriptDataAliasDetailProps) {
  const { catalog } = useDslActionCatalog()
  const variants = catalog?.actions.find(action => action.type === 'live_table')?.variants || []
  const operationLabel = (value: string) => variants.find(variant => variant.value === value)?.label || value
  return <section className="script-data-usage" aria-label="Data supplied at run time">
    <h3><code>{item.alias}</code></h3>
    <p>Most scripts need no table steps: a live table link can read, remove or lease a row every iteration, and steps read it as <code>{'{{data.alias.column}}'}</code>.</p>
    <ScriptDataUsageStatus saved={saved} />
    {alsoDataset && (
      <p role="status">
        This script also has a dataset named <code>{item.alias}</code>. A plan entry or run that supplies this name replaces that dataset for its runs.
      </p>
    )}
    <div className="script-data-alias">
      <ScriptDataAliasBody
        item={item}
        saved={saved}
        onSelectStep={onSelectStep}
        operationLabel={operationLabel}
        showAliasHeading={false}
      >
        {children}
      </ScriptDataAliasBody>
    </div>
  </section>
}
