import './EffectiveRuntimeSettingsView.css'
import { createElement, useId, type ReactNode } from 'react'
import { RuntimeFieldProvenanceBadge } from './ScenarioOverrideFields'
import { formatScriptProtocolLabel } from '../scriptEditorRuntimeSettingsModel'
import {
  effectiveRuntimeSummaryFor,
  type EffectiveRuntimeCategory,
  type EffectiveRuntimeEntry,
  type EffectiveRuntimeGroupSource,
  type EffectiveRuntimeSummary,
  type StoredRuntimeRow,
} from './effectiveRuntimeSummaryModel'
import { RUNTIME_VALUE_PROVENANCE_LABELS } from './runtimeValueProvenance'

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
   * known (the queued preview), and to "Runtime overrides" otherwise: a finished run records
   * its overrides, not the script values it ran with.
   */
  title?: string
  /** The title's heading level (default 4); group and category headings follow it. */
  headingLevel?: HeadingLevel
  /**
   * Paths a surface already shows beside the view (the queued preview's cards); their
   * entries are left out so each setting reads once.
   */
  omitPaths?: readonly string[]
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
                <RuntimeFieldProvenanceBadge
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

export function EffectiveRuntimeSettingsView({ groups, scenarioRow, scenarioRowLabel = RUNTIME_VALUE_PROVENANCE_LABELS.scenario_default, showGroupNames = true, title, headingLevel = 4, omitPaths }: EffectiveRuntimeSettingsViewProps) {
  // Reused across renders while the stored rows are the same objects (effectiveRuntimeSummaryFor).
  const omit = new Set(omitPaths ?? [])
  const fullSummaries = groups.map(group => effectiveRuntimeSummaryFor(group, scenarioRow))
  const summaries = fullSummaries.map(summary => withoutOmitted(summary, omit))
  const scriptKnown = groups.length > 0 && groups.every(group => Boolean(group.scriptConfig))
  const heading = title ?? (scriptKnown ? 'Effective runtime settings' : 'Runtime overrides')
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
      <Heading level={headingLevel}>{heading}</Heading>
      {groups.length === 0 && <p className="empty-hint">No groups were recorded.</p>}
      {shared && shared.categories.length > 0 && (
        <div className="effective-runtime-group effective-runtime-shared" data-testid="effective-runtime-shared">
          <Heading level={groupLevel} className="effective-runtime-group-name">{scenarioRowLabel}s for every group</Heading>
          <Categories categories={shared.categories} groupName="every group" level={categoryLevel} scenarioRowLabel={scenarioRowLabel} />
        </div>
      )}
      {groups.map((group, index) => {
        const summary = summaries[index]
        const categories = shared ? withoutShared(summary, shared.keys) : summary.categories
        const body = (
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
              <p className="effective-runtime-note">Settings not listed here run with the script&apos;s own values.</p>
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
