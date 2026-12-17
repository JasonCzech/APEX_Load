import { useState } from 'react'

import type { SharedAssetDataPoolScriptUse, SharedAssetScenarioUse, SharedAssetScriptUse } from '../types/sharedAssets'
import { scenarioDataStepHref, scenarioLibraryHref, scriptEditorHref } from './assetLinks'
import './SharedAssetUsedBy.css'

/** How many users a row lists before "Show all". */
const SHOWN = 5

type Props = {
  projectId: string
  /** What the list is, e.g. "Used by" or "Applied to". */
  label?: string
  /** Shown when nothing uses the asset. */
  none: string
} & (
  | { kind: 'scenario'; uses: SharedAssetScenarioUse[] }
  | { kind: 'script'; uses: Array<SharedAssetScriptUse | SharedAssetDataPoolScriptUse> }
)

/**
 * What uses a shared asset: each scenario or script a link to where it is
 * changed. Scenarios open at their Data step and name the alias they bind; an
 * archived one cannot be edited until it is restored, so it points there.
 */
export default function SharedAssetUsedBy(props: Props) {
  const { projectId, label = 'Used by', none } = props
  const [expanded, setExpanded] = useState(false)
  if (props.uses.length === 0) return <p className="shared-asset-used-by is-empty">{none}</p>
  // One entry per scenario: a scenario can bind the same asset under several
  // aliases, and it still counts once, with all its aliases.
  const items = props.kind === 'scenario'
    ? scenarioEntries(props.uses).map(use => ({ key: use.id, href: use.archived ? '' : scenarioDataStepHref(use.id, projectId), name: use.name, detail: [`as ${use.aliases.join(', ')}`, use.archived ? 'archived' : ''], readColumns: [] as string[] }))
    : scriptEntries(props.uses).map(use => ({ key: use.id, href: scriptEditorHref(use.id, projectId), name: use.name, detail: [use.datasets.length ? `as ${use.datasets.join(', ')}` : '', use.archived ? 'archived' : ''], readColumns: use.readColumns }))
  const total = items.length
  const noun = props.kind === 'scenario' ? (total === 1 ? 'scenario' : 'scenarios') : (total === 1 ? 'script' : 'scripts')
  const archivedScenario = props.kind === 'scenario' && props.uses.some(use => use.archived)
  const detailOf = (parts: string[]) => parts.filter(Boolean).join(', ')
  const shown = expanded ? items : items.slice(0, SHOWN)
  return <div className="shared-asset-used-by">
    <span className="shared-asset-used-by-label">{`${label} ${total} ${noun}`}</span>
    <ul aria-label={`${label} ${total} ${noun}`}>
      {shown.map(item => <li key={item.key}>
        {item.href ? <a href={item.href}>{item.name}</a> : <span>{item.name}</span>}
        {detailOf(item.detail) && <span className="shared-asset-used-by-detail">({detailOf(item.detail)})</span>}
        {item.readColumns.length > 0 && <span className="shared-asset-used-by-detail">{`reads ${item.readColumns.join(', ')}`}</span>}
      </li>)}
    </ul>
    {archivedScenario && <span>Restore an archived scenario from the <a href={scenarioLibraryHref(projectId)}>Scenario library</a> to change it.</span>}
    {total > SHOWN && <button type="button" className="btn btn-ghost btn-sm" aria-expanded={expanded} onClick={() => setExpanded(current => !current)}>{expanded ? 'Show fewer' : `Show all ${total}`}</button>}
  </div>
}

/** The scenarios in uses, in first-seen order, each with every alias it binds the asset under. */
function scenarioEntries(uses: SharedAssetScenarioUse[]): { id: string; name: string; archived?: boolean; aliases: string[] }[] {
  const byId = new Map<string, { id: string; name: string; archived?: boolean; aliases: string[] }>()
  for (const use of uses) {
    const entry = byId.get(use.id)
    if (entry) {
      if (!entry.aliases.includes(use.alias)) entry.aliases.push(use.alias)
    } else byId.set(use.id, { id: use.id, name: use.name, archived: use.archived, aliases: [use.alias] })
  }
  return [...byId.values()]
}


/** The scripts in uses, in first-seen order, each with every dataset and read column that links the asset. */
function scriptEntries(uses: Array<SharedAssetScriptUse | SharedAssetDataPoolScriptUse>): { id: string; name: string; archived?: boolean; datasets: string[]; readColumns: string[] }[] {
  const byId = new Map<string, { id: string; name: string; archived?: boolean; datasets: string[]; readColumns: string[] }>()
  for (const use of uses) {
    const dataset = 'dataset' in use ? use.dataset : ''
    const cols = 'read_columns' in use && Array.isArray(use.read_columns) ? use.read_columns : []
    const entry = byId.get(use.id)
    if (entry) {
      if (dataset && !entry.datasets.includes(dataset)) entry.datasets.push(dataset)
      for (const col of cols) {
        if (col && !entry.readColumns.includes(col)) entry.readColumns.push(col)
      }
    } else {
      byId.set(use.id, { id: use.id, name: use.name, archived: use.archived, datasets: dataset ? [dataset] : [], readColumns: [...cols] })
    }
  }
  return [...byId.values()]
}
