import './EffectiveRuntimeSettingsView.css'
import { createElement, useId, useState, type ReactNode } from 'react'
import { formatScriptProtocolLabel } from '../runtimeProtocolCapabilities'
import { RUNTIME_CONFIG_FIELDS, runtimeConfigGroupLabel } from '../../types/generated/runtimeConfigCatalog'
import { effectiveRuntimeValue, prepareRuntimeRows, resolveRuntimeRowsValue } from '../runtimeSettingsModel'
import { CANONICAL_RUNTIME_GROUP_IDS, catalogProtocolName, type CanonicalRuntimeGroupId } from './canonicalRuntimeTaxonomy'
import {
  effectiveRuntimeFieldLabel,
  effectiveRuntimeSummaryFor,
  formatEffectiveRuntimeValue,
  type EffectiveRuntimeCategory,
  type EffectiveRuntimeEntry,
  type EffectiveRuntimeGroupSource,
  type EffectiveRuntimeSummary,
  type StoredRuntimeRow,
} from './effectiveRuntimeSummaryModel'
import { RUNTIME_VALUE_PROVENANCE_LABELS, type RuntimeValueProvenance } from './runtimeValueProvenance'

// The one read-only view of the runtime settings each group runs with, shared
// by the queued scenario preview, the test manifest, the run report and the
// archive. Values come from the API's masked rows; see effectiveRuntimeSummaryModel.

type HeadingLevel = 2 | 3 | 4 | 5

export interface EffectiveRuntimeSettingsViewProps {
  groups: readonly EffectiveRuntimeGroupSource[]
  /** The scenario (run-level) override row every group inherits. */
  scenarioRow?: StoredRuntimeRow
  /**
   * The name of that row's layer on its badges and headings: a run surface's
   * row is the run's own (RUN_DEFAULT_LABEL), which may be a launch's row
   * rather than the saved scenario's. Defaults to "Scenario default".
   */
  scenarioRowLabel?: string
  /** Show each group's name above its settings (off for a single group shown in its own row). */
  showGroupNames?: boolean
  /**
   * The block heading. Defaults to "Effective runtime settings" when every group's script is
   * known (the queued preview, or a run whose manifest recorded the script config), and to
   * "Runtime overrides" otherwise: an older run recorded its overrides, not its script values.
   */
  title?: string
  /** The title's heading level (default 4); group and category headings follow it. */
  headingLevel?: HeadingLevel
  /** Omits the outer heading when an enclosing disclosure summary already names the block. */
  hideTitle?: boolean
  /**
   * Paths a surface already shows beside the view (the queued preview's cards); their
   * entries are left out so each setting reads once.
   */
  omitPaths?: readonly string[]
  /**
   * Offers a toggle listing every setting the group's protocol has, not only the overridden
   * ones. With the script's values (the queued preview's library script, or the script config
   * a run manifest recorded) each row names its source ("Show all effective settings");
   * without them (a run recorded before manifests carried the script config) a setting no
   * override covers reads "Not recorded for this run" with its engine default and no source
   * badge ("Show every setting").
   */
  showAllToggle?: boolean
}

function Heading({ level, id, className, children }: { level: number; id?: string; className?: string; children: ReactNode }) {
  return createElement(`h${Math.min(6, Math.max(2, level))}`, { id, className }, children)
}

function EntryValue({ entry }: { entry: EffectiveRuntimeEntry }) {
  if (entry.kind === 'secret_reference') {
    return <span className="effective-runtime-value secret-reference">{entry.text} <code>{`{{secret.${entry.secretName}}}`}</code></span>
  }
  return <span className={`effective-runtime-value kind-${entry.kind}`}>{entry.text}</span>
}

function ProvenanceBadge({ provenance, label }: { provenance: RuntimeValueProvenance; label?: string }) {
  return (
    <span className={`repository-status-pill runtime-field-provenance provenance-${provenance}`} data-provenance={provenance}>
      {label ?? RUNTIME_VALUE_PROVENANCE_LABELS[provenance]}
    </span>
  )
}

function Categories({ categories, groupName, level, scenarioRowLabel }: { categories: readonly EffectiveRuntimeCategory[]; groupName?: string; level: number; scenarioRowLabel: string }) {
  const id = useId()
  return categories.map(category => (
    <div
      key={category.id}
      role="group"
      className="effective-runtime-category"
      data-canonical-group={category.id}
      aria-labelledby={`${id}-${category.id}`}
    >
      <Heading level={level} id={`${id}-${category.id}`}>
        {category.label}
        {groupName && <span className="sr-only">{` (${groupName})`}</span>}
      </Heading>
      <dl>
        {category.entries.map(entry => (
          <div key={entry.path} className="effective-runtime-entry" data-runtime-path={entry.path} data-provenance={entry.provenance}>
            <dt>{entry.label}</dt>
            <dd>
              <EntryValue entry={entry} />
              {entry.provenance && (
                <ProvenanceBadge
                  provenance={entry.provenance}
                  label={entry.provenanceLabel ?? (entry.provenance === 'scenario_default' ? scenarioRowLabel : undefined)}
                />
              )}
            </dd>
          </div>
        ))}
      </dl>
    </div>
  ))
}

function entryKey(entry: EffectiveRuntimeEntry): string {
  return `${entry.path}\u0000${entry.kind}\u0000${entry.text}\u0000${entry.secretName ?? ''}`
}

/** The summary without the scenario-default entries the shared block above already lists. */
function withoutShared(summary: EffectiveRuntimeSummary, shared: ReadonlySet<string>): EffectiveRuntimeCategory[] {
  return summary.categories
    .map(category => ({ ...category, entries: category.entries.filter(entry => !(entry.provenance === 'scenario_default' && shared.has(entryKey(entry)))) }))
    .filter(category => category.entries.length > 0)
}

/** The summary without the entries the surface shows elsewhere. */
function withoutOmitted(summary: EffectiveRuntimeSummary, omit: ReadonlySet<string>): EffectiveRuntimeSummary {
  if (omit.size === 0) return summary
  const categories = summary.categories
    .map(category => ({ ...category, entries: category.entries.filter(entry => !omit.has(entry.path)) }))
    .filter(category => category.entries.length > 0)
  return { ...summary, categories }
}

function groupOverrideCount(summary: EffectiveRuntimeSummary): number {
  return summary.categories.reduce((count, category) => count + category.entries.filter(entry => entry.provenance === 'group_override').length, 0)
}

function GroupHeading({ group }: { group: EffectiveRuntimeGroupSource }) {
  return <>{group.name}{group.protocol ? ` · ${formatScriptProtocolLabel(group.protocol)}` : ''}</>
}

const NO_OVERRIDES = "No group or scenario runtime overrides. This group runs with its script's runtime settings."

const ROW_PROVENANCE: readonly RuntimeValueProvenance[] = ['group_override', 'scenario_default']

/**
 * The value a setting the summary does not list runs with. A row that covers
 * it (a section the group or run row replaces whole, leaving it unset) decides
 * it first, so the script's value, which did not apply, is never shown; else
 * the script's when the surface has it, else the catalog default.
 */
function unlistedEntry(path: string, group: EffectiveRuntimeGroupSource, scenarioRow?: StoredRuntimeRow): EffectiveRuntimeEntry {
  const label = effectiveRuntimeFieldLabel(path)
  const fromRows = resolveRuntimeRowsValue(path, prepareRuntimeRows([group.row ?? undefined, scenarioRow ?? undefined]), group.scriptConfig)
  if (fromRows.index >= 0) {
    const provenance = ROW_PROVENANCE[fromRows.index]
    if (fromRows.value !== undefined && fromRows.value !== null && fromRows.value !== '') {
      return { path, label, kind: 'value', text: formatEffectiveRuntimeValue(path, fromRows.value), provenance }
    }
    const fallback = engineDefault(path)
    return { path, label, kind: 'value', text: fallback === undefined ? 'Not set' : `Not set; engine default ${formatEffectiveRuntimeValue(path, fallback)}`, provenance }
  }
  if (group.scriptConfig) {
    const script = effectiveRuntimeValue(path, { script: group.scriptConfig })
    if (script.value !== undefined && script.value !== null && script.value !== '') {
      return { path, label, kind: 'value', text: formatEffectiveRuntimeValue(path, script.value), provenance: 'script' }
    }
    const fallback = engineDefault(path)
    return { path, label, kind: 'value', text: fallback === undefined ? 'Not set' : formatEffectiveRuntimeValue(path, fallback), provenance: 'engine_default' }
  }
  // A finished run records its overrides, not the script values it ran with, so
  // the source is unknown: no badge, and the engine default the setting falls
  // back to when the script sets none.
  const fallback = engineDefault(path)
  return { path, label, kind: 'value', text: fallback === undefined ? 'Not recorded for this run' : `Not recorded for this run; engine default ${formatEffectiveRuntimeValue(path, fallback)}` }
}

function engineDefault(path: string): unknown {
  return RUNTIME_CONFIG_FIELDS.find(field => field.path === `config.${path}`)?.default
}

const UNRECORDED_SCRIPT_NOTE = "This run recorded its overrides, not its script's values. A setting without an override ran with the script's value, or with the engine default when the script sets none."


/**
 * The shown categories with every other setting of the group's protocol
 * added, each under its canonical group with its source. `full` is the
 * group's whole summary: a setting it lists that the block does not show
 * (one the shared block or the surface shows) is not added again.
 */
function withEverySetting(shown: readonly EffectiveRuntimeCategory[], full: EffectiveRuntimeSummary, group: EffectiveRuntimeGroupSource, scenarioRow?: StoredRuntimeRow): EffectiveRuntimeCategory[] {
  const listed = new Set(full.categories.flatMap(category => category.entries.map(entry => entry.path)))
  // Catalog rows name the protocol family (http/2, https and HTTP read http rows).
  const protocol = group.protocol?.trim() ? catalogProtocolName(group.protocol) : undefined
  const categories = new Map<string, EffectiveRuntimeCategory>(shown.map(category => [category.id, { ...category, entries: [...category.entries] }]))
  for (const field of RUNTIME_CONFIG_FIELDS) {
    if (!field.scopes.includes('scenario') || field.secret) continue
    if (protocol && !field.protocols.includes('*') && !field.protocols.includes(protocol)) continue
    const path = field.path.replace(/^config\./, '')
    if (listed.has(path)) continue
    const id = field.group as CanonicalRuntimeGroupId
    const category = categories.get(id) ?? { id, label: runtimeConfigGroupLabel(id), entries: [] }
    category.entries.push(unlistedEntry(path, group, scenarioRow))
    categories.set(id, category)
  }
  const order = [...CANONICAL_RUNTIME_GROUP_IDS, 'other']
  return [...categories.values()].sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id))
}

export function EffectiveRuntimeSettingsView({ groups, scenarioRow, scenarioRowLabel = RUNTIME_VALUE_PROVENANCE_LABELS.scenario_default, showGroupNames = true, title, hideTitle = false, headingLevel = 4, omitPaths, showAllToggle = false }: EffectiveRuntimeSettingsViewProps) {
  const [showAll, setShowAll] = useState(false)
  // Reused across renders while the stored rows are the same objects (effectiveRuntimeSummaryFor).
  const omit = new Set(omitPaths ?? [])
  const fullSummaries = groups.map(group => effectiveRuntimeSummaryFor(group, scenarioRow))
  const summaries = fullSummaries.map(summary => withoutOmitted(summary, omit))
  const scriptKnown = groups.length > 0 && groups.every(group => Boolean(group.scriptConfig))
  const heading = title ?? (scriptKnown ? 'Effective runtime settings' : 'Runtime overrides')
  // Without the script's values the full list names every setting but cannot say what each ran with.
  const showAllLabel = scriptKnown ? 'Show all effective settings' : 'Show every setting'
  // With several named groups, the scenario defaults every group shares read once above them.
  const sharedMode = showGroupNames && groups.length > 1
  const shared = (() => {
    if (!sharedMode) return undefined
    const keysPerGroup = summaries.map(summary => new Set(summary.categories.flatMap(category => category.entries.filter(entry => entry.provenance === 'scenario_default').map(entryKey))))
    const common = new Set([...keysPerGroup[0]].filter(key => keysPerGroup.every(keys => keys.has(key))))
    const categories = summaries[0].categories
      .map(category => ({ ...category, entries: category.entries.filter(entry => entry.provenance === 'scenario_default' && common.has(entryKey(entry))) }))
      .filter(category => category.entries.length > 0)
    return { keys: common, categories }
  })()
  const groupLevel = headingLevel + 1
  const categoryLevel = showGroupNames ? headingLevel + 2 : headingLevel + 1

  return (
    <div className="effective-runtime-settings" data-testid="effective-runtime-settings">
      {!hideTitle && <Heading level={headingLevel}>{heading}</Heading>}
      {showAllToggle && groups.length > 0 && (
        <label className="checkbox-label effective-runtime-show-all">
          <input type="checkbox" checked={showAll} onChange={event => setShowAll(event.target.checked)} data-testid="effective-runtime-show-all" />
          {showAllLabel}
        </label>
      )}
      {showAll && !scriptKnown && <p className="effective-runtime-note" data-testid="effective-runtime-unrecorded-note">{UNRECORDED_SCRIPT_NOTE}</p>}
      {groups.length === 0 && <p className="empty-hint">No groups were recorded.</p>}
      {shared && shared.categories.length > 0 && (
        <div className="effective-runtime-group effective-runtime-shared" data-testid="effective-runtime-shared">
          <Heading level={groupLevel} className="effective-runtime-group-name">{scenarioRowLabel}s for every group</Heading>
          <Categories categories={shared.categories} groupName="every group" level={categoryLevel} scenarioRowLabel={scenarioRowLabel} />
        </div>
      )}
      {groups.map((group, index) => {
        const summary = summaries[index]
        const listed = shared ? withoutShared(summary, shared.keys) : summary.categories
        const categories = showAll ? withEverySetting(listed, fullSummaries[index], group, scenarioRow) : listed
        const body = showAll ? (
          <Categories categories={categories} groupName={group.name || undefined} level={categoryLevel} scenarioRowLabel={scenarioRowLabel} />
        ) : (
          <>
            {fullSummaries[index].categories.length === 0 ? (
              <p className="empty-hint">{NO_OVERRIDES}</p>
            ) : summary.categories.length === 0 ? (
              <p className="empty-hint">No runtime settings beyond the ones above.</p>
            ) : categories.length === 0 ? (
              <p className="empty-hint">Only the {scenarioRowLabel.toLowerCase()}s above apply to this group.</p>
            ) : (
              <Categories categories={categories} groupName={group.name || undefined} level={categoryLevel} scenarioRowLabel={scenarioRowLabel} />
            )}
            {summary.categories.length > 0 && !summary.scriptKnown && (
              <p className="effective-runtime-note">Settings not listed here run with the script&apos;s own values{showAllToggle ? `; choose ${showAllLabel} to list the rest` : ''}.</p>
            )}
          </>
        )
        if (shared) {
          const own = groupOverrideCount(summary)
          return (
            <details key={`${group.name}-${index}`} className="effective-runtime-group" data-testid="effective-runtime-group" data-group-name={group.name} open={own > 0}>
              <summary>
                <Heading level={groupLevel} className="effective-runtime-group-name"><GroupHeading group={group} /></Heading>
                <span className="effective-runtime-override-count" data-testid="effective-runtime-override-count">
                  {own === 1 ? '1 group override' : `${own} group overrides`}
                </span>
              </summary>
              {body}
            </details>
          )
        }
        return (
          <div key={`${group.name}-${index}`} className="effective-runtime-group" data-testid="effective-runtime-group" data-group-name={group.name}>
            {showGroupNames && <Heading level={groupLevel} className="effective-runtime-group-name"><GroupHeading group={group} /></Heading>}
            {body}
          </div>
        )
      })}
    </div>
  )
}
