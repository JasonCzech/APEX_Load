import type { ScriptParameterDefinition } from '../types/scripts'
import { formatDataSelectionStrategy } from './dataSelectionStrategy'
import { canonicalParameterType, parameterReadsDataset, parameterUsesInlineValues } from './dslParameterCatalog'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { sharedAssetsHrefWithReturn } from './sharedAssetsNavigation'
import './parityPanels.css'
import './RunReportDisclosures.css'

/** What this view reads of the "Effective inputs" contract. Kept structural so the manifest's own type is assignable. */
export interface RunInputsDataNeed {
  alias: string
  columns?: string[]
  /** script | data_pool | live_table | project_table | missing */
  source: string
  /** The data pool's ID, when bound. */
  pool_id?: string
  /** The data pool's name, when the snapshot has one. */
  pool_name?: string
  /** The project live table's ID or name, when the snapshot has one. */
  project_table_id?: string
  strategy?: string
  replaces_script_source?: boolean
  /** The DSL type of the script dataset the binding replaces ("data_pool" for a link). */
  replaced_source_type?: string
}

export interface RunInputsParameter {
  name: string
  /** The effective definition, after every override layer. */
  effective?: Partial<ScriptParameterDefinition>
  /** Each overridden field and the layer that set it: scenario | plan_entry | run. */
  overridden_fields?: Record<string, string>
}

export interface RunInputsGroup {
  name: string
  group_index?: number
  script_id?: string
  data?: RunInputsDataNeed[]
  parameters?: RunInputsParameter[]
}

export interface RunInputsSnapshot {
  captured_at?: string
  groups?: RunInputsGroup[]
  truncated?: boolean
}

const SOURCE_LABELS: Record<string, string> = {
  script: 'Script data source',
  data_pool: 'Data pool',
  live_table: 'Live table for this run',
  project_table: 'Project live table',
  missing: 'Not supplied',
}

const LAYER_LABELS: Record<string, string> = {
  scenario: 'scenario',
  plan_entry: 'execution plan',
  run: 'this run',
}

function sourceText(need: RunInputsDataNeed): string {
  const kind = SOURCE_LABELS[need.source] ?? need.source
  const sourceName = need.pool_name || need.project_table_id
  const named = sourceName && need.source !== 'script' && need.source !== 'missing' ? `${kind} ${sourceName}` : kind
  if (!need.replaces_script_source) return named
  return need.replaced_source_type === 'data_pool' ? `${named} · replaces the script's data pool` : `${named} · replaces the script's data source`
}

// Counts, never values: a manifest is shared more widely than the data it describes.
function parameterSource(definition?: Partial<ScriptParameterDefinition>): string {
  if (parameterUsesInlineValues(definition)) {
    const count = canonicalParameterType(definition?.type) === 'host' ? 1 : (definition?.values?.length ?? 0)
    return `${count} inline ${count === 1 ? 'value' : 'values'}`
  }
  if (parameterReadsDataset(definition) && definition?.data_source) {
    return definition.column ? `${definition.data_source} → ${definition.column}` : definition.data_source
  }
  return 'Generated at runtime'
}

function overridesText(overrides?: Record<string, string>): string {
  const entries = Object.entries(overrides || {})
  return entries.length
    ? entries.map(([field, layer]) => `${field.replace(/_/g, ' ')} (${LAYER_LABELS[layer] ?? layer})`).join(', ')
    : 'None'
}

interface Props {
  /** The manifest's inputs snapshot; null or undefined when the manifest has none. */
  inputs?: RunInputsSnapshot | null
  /** The manifest is still loading. */
  loading?: boolean
  /** The section heading's level; group names use the next level. */
  headingLevel?: 2 | 3 | 4
  className?: string
  currentHash?: string
}

/** A run's inputs as its manifest recorded them: per group, the data each alias read and the parameters with their overrides. */
export default function RunInputsSummary({ inputs, loading = false, headingLevel = 2, className = 'run-report-panel', currentHash }: Props) {
  const Heading = `h${headingLevel}` as 'h2' | 'h3' | 'h4'
  const GroupHeading = `h${headingLevel + 1}` as 'h3' | 'h4' | 'h5'
  const groups = (inputs?.groups || []).filter(group => (group.data?.length || 0) + (group.parameters?.length || 0) > 0)

  return (
    <section className={className} aria-label="Run inputs">
      <Heading>Inputs</Heading>
      {!inputs ? loading
        ? <LoadingState what="inputs" inline />
        : <EmptyState compact title="No inputs recorded." hint="This run's manifest has no inputs snapshot. Runs created before the snapshot existed do not carry one." />
        : groups.length === 0
          ? <EmptyState compact title="No inputs." hint="No group of this run reads a data source, data pool, live table or parameter." />
          : (
            <>
              <p>The data and parameters each group ran with, recorded when the run was created. Row values and parameter values are not shown.</p>
              {groups.map((group, index) => (
                <div key={`${group.group_index ?? index}-${group.name}`}>
                  <GroupHeading>{group.name}</GroupHeading>
                  {!!group.data?.length && (
                    <div className="run-report-table-wrap">
                      <table className="run-report-table" data-table-pagination="off">
                        <caption className="sr-only">Data for {group.name}</caption>
                        <thead>
                          <tr>
                            <th scope="col">Alias</th>
                            <th scope="col">Source</th>
                            <th scope="col">Columns</th>
                            <th scope="col">Row selection</th>
                          </tr>
                        </thead>
                        <tbody>
                          {group.data.map(need => (
                            <tr key={need.alias}>
                              <th scope="row"><code>{need.alias}</code></th>
                              <td>
                                {(() => {
                                  const label = sourceText(need)
                                  const hash = currentHash || (typeof window !== 'undefined' ? window.location.hash : '#/results') || '#/results'
                                  if (need.source === 'data_pool' && need.pool_id) {
                                    return <a href={sharedAssetsHrefWithReturn('test-data', hash, need.pool_id, 'snapshot')}>{label}</a>
                                  }
                                  if ((need.source === 'project_table' || need.source === 'live_table') && need.project_table_id) {
                                    return <a href={sharedAssetsHrefWithReturn('test-data', hash, need.project_table_id, 'live')}>{label}</a>
                                  }
                                  return label
                                })()}
                              </td>
                              <td>{need.columns?.length ? need.columns.join(', ') : '—'}</td>
                              <td>{formatDataSelectionStrategy(need.strategy, need.source)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                  {!!group.parameters?.length && (
                    <div className="run-report-table-wrap">
                      <table className="run-report-table" data-table-pagination="off">
                        <caption className="sr-only">Parameters for {group.name}</caption>
                        <thead>
                          <tr>
                            <th scope="col">Parameter</th>
                            <th scope="col">Type</th>
                            <th scope="col">Source</th>
                            <th scope="col">Overrides</th>
                          </tr>
                        </thead>
                        <tbody>
                          {group.parameters.map(parameter => (
                            <tr key={parameter.name}>
                              <th scope="row"><code>{parameter.name}</code></th>
                              <td>{parameter.effective?.type || '—'}</td>
                              <td>{parameterSource(parameter.effective)}</td>
                              <td>{overridesText(parameter.overridden_fields)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              ))}
              {inputs.truncated && (
                <p className="run-report-muted">Additional inputs were omitted from this bounded manifest snapshot.</p>
              )}
            </>
          )}
    </section>
  )
}
