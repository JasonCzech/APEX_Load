import { useMemo, useState } from 'react'
import type { StoredScenario, StoredScript } from '../types'
import { pageTimingCoverage, type BrowserSettingsSource } from './browserCaptureSettings'
import { hasParameterPatch } from './parameterPatch'
import { targetOrigin } from './newTestPresentation'
import { useScenarioScriptDetails } from './useScenarioScriptDetails'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'

// assertionCount is undefined when the script's assertions were not verified.
// documentCapture is the script's own page-timing setting, which a group's or
// the scenario's browser runtime section replaces.
type ScriptReview = { id: string; name: string; target: string; assertions: string; assertionCount?: number; protocol?: string; documentCapture?: boolean }
type ReviewedScenario = Omit<Pick<StoredScenario, 'id' | 'updated_at' | 'scripts' | 'data_pools' | 'runtime_settings'>, 'scripts'> & {
  scripts: Array<StoredScenario['scripts'][number] & { script_version?: string }>
}
type ReviewedGroup = ReviewedScenario['scripts'][number]

const groupLabel = (group: ReviewedGroup) => group.name || group.script_name || group.script_id || `Group ${group.order + 1}`

// Where to turn page timings on for groups whose browser settings come from each level.
const PAGE_TIMING_ADVICE: Record<BrowserSettingsSource, string> = {
  script: "in the script's Runtime settings › Errors, logging & diagnostics",
  scenario: "in the scenario's runtime defaults, whose browser settings replace the scripts'",
  group: "in the group's runtime settings, whose browser settings replace the script's",
}

function pageTimingAdvice(without: { group: ReviewedGroup; source: BrowserSettingsSource }[]): string {
  const sources = (['script', 'scenario', 'group'] as const).filter(source => without.some(item => item.source === source))
  if (sources.length === 1) return `Turn them on ${PAGE_TIMING_ADVICE[sources[0]]}.`
  return `Turn them on ${sources.map(source => `${PAGE_TIMING_ADVICE[source]} (${without.filter(item => item.source === source).map(item => groupLabel(item.group)).join(', ')})`).join('; ')}.`
}

/**
 * The readiness review of a scenario's scripts, response-time acceptance,
 * data and monitoring. The scenario builder shows it in full; New Test shows
 * it once more as a one-line summary that opens to the same review.
 */
export default function NewTestReadiness({ scenario, projectId, scripts: storedScripts, compact = false, summary = false, inputsStepLabel = 'Inputs', headingLevel = 'h3' }: {
  scenario: ReviewedScenario; projectId: string; scripts?: StoredScript[]; compact?: boolean; summary?: boolean; inputsStepLabel?: string; headingLevel?: 'h3' | 'h4'
}) {
  const TitleHeading = headingLevel
  const SubHeading = summary ? headingLevel : headingLevel === 'h4' ? 'h5' : 'h4'
  const [refresh, setRefresh] = useState(0)
  const uniqueGroups = useMemo(
    () => [...new Map(scenario.scripts.filter(group => group.script_id).map(group => [group.script_id, group])).values()],
    [scenario.scripts],
  )
  const scriptDetails = useScenarioScriptDetails(
    uniqueGroups.map(group => {
      const stored = storedScripts?.find(script => script.id === group.script_id)
      return {
        id: group.script_id,
        version: group.script_version || stored?.version,
        stored,
      }
    }),
    { projectId, refresh },
  )
  const scripts = useMemo<ScriptReview[] | null>(() => {
    if (scriptDetails.loading) return null
    return uniqueGroups.map(group => {
      const stored = scriptDetails.scriptsById.get(group.script_id)
      const definition = stored?.script
      if (!definition) {
        return {
          id: group.script_id,
          name: group.script_name || group.name || group.script_id,
          target: 'Target unavailable — review script access/configuration',
          assertions: 'Script assertions not verified',
        }
      }
      const targets = new Set<string>()
      const base = targetOrigin(definition.config?.base_url)
      if (base) targets.add(base)
      // Nested action structures vary by protocol; walk the action document
      // iteratively and only expose safe target origins and assertion counts.
      let assertions = 0
      const stack: unknown[] = [definition.init, definition.actions, definition.teardown]
      let visited = 0
      while (stack.length && visited++ < 10000) {
        const value = stack.pop()
        if (Array.isArray(value)) { stack.push(...value); continue }
        if (!value || typeof value !== 'object') continue
        for (const [name, child] of Object.entries(value)) {
          if ((name === 'url' || name === 'target') && typeof child === 'string') {
            const origin = targetOrigin(child)
            if (origin) targets.add(origin)
          } else if (name === 'assertions' && Array.isArray(child)) assertions += child.length
          else if (child && typeof child === 'object') stack.push(child)
        }
      }
      return {
        id: group.script_id,
        name: group.script_name || group.name || group.script_id,
        target: targets.size ? [...targets].join(', ') : 'Target not exposed by this script — review configuration',
        assertions: stack.length ? 'Assertion inventory incomplete — review script' : assertions ? `${assertions} script assertions configured` : 'No script assertions configured',
        assertionCount: stack.length ? undefined : assertions,
        protocol: definition.protocol,
        documentCapture: definition.config?.browser?.capture_document_metrics === true,
      }
    })
  }, [scriptDetails.loading, scriptDetails.scriptsById, uniqueGroups])
  const pageTimings = scripts ? pageTimingCoverage(scenario, scripts) : { browserGroups: [], without: [] }
  const withoutPageTimings = pageTimings.without
  const parameterOverridesCount = scenario.scripts.reduce(
    (count, group) => count + Object.values(group.parameter_overrides || {}).filter(hasParameterPatch).length,
    0,
  )
  const refreshButton = <button type="button" className="btn btn-secondary btn-sm" onClick={() => setRefresh(value => value + 1)}>Refresh review</button>
  const body = (
    <div className="new-test-readiness-body">
      {!scripts ? <LoadingState what="script targets and assertions" inline /> : scripts.length === 0 ? <EmptyState compact title="No scripts assigned yet." hint="Assign scripts before reviewing targets and assertions." /> : <ul>{scripts.map(script => <li key={script.id}><a href={preserveWorkspaceScopeHref(`#/scripts?mode=edit&scriptId=${encodeURIComponent(script.id)}`, typeof window !== 'undefined' ? window.location.hash : '')}><strong>{script.name}</strong></a><p>{script.target}</p><p>{script.assertions}</p></li>)}</ul>}
      <SubHeading>Response-time acceptance</SubHeading>
      <ul>{scenario.scripts.map(group => <li key={`${group.order}:${group.script_id}`}>{groupLabel(group)}: {group.transaction_response_time_sla_ms && group.transaction_response_time_sla_ms > 0 ? `transaction response-time SLA ${group.transaction_response_time_sla_ms} ms` : 'No group response-time SLA configured'}</li>)}</ul>
      <SubHeading>Data requirements</SubHeading>
      <p>{scenario.data_pools?.length ? `${scenario.data_pools.map(pool => pool.alias || pool.pool_name || pool.pool_id).join(', ')} — bound. Open ${inputsStepLabel} to see what each group reads and whether a binding overrides script data.` : `No data bindings. Scripts read their own data sources; open ${inputsStepLabel} to see them.`}</p>
      {parameterOverridesCount > 0 && <p>{`${parameterOverridesCount} parameter override${parameterOverridesCount === 1 ? '' : 's'} applied on top of the scripts.`}</p>}
      {pageTimings.browserGroups.length > 0 && <>
        <SubHeading>Browser evidence</SubHeading>
        <p>{withoutPageTimings.length === 0
          ? 'Page timings and Web Vitals are captured for every browser group.'
          : `${withoutPageTimings.map(item => groupLabel(item.group)).join(', ')} ${withoutPageTimings.length === 1 ? 'captures' : 'capture'} no page timings or Web Vitals, so Command Center and the report's Browser tab will show no LCP, FCP, INP or CLS for ${withoutPageTimings.length === 1 ? 'it' : 'them'}. ${pageTimingAdvice(withoutPageTimings)}`}</p>
      </>}
      <SubHeading>Monitoring</SubHeading><p>Target monitoring coverage is not verified by launch preflight. Check connections, collectors and metric coverage in Monitoring.</p>
      {!compact && <div className="inline-create-row"><a className="btn btn-secondary" href="#/tests?view=library">Review scenarios</a><a className="btn btn-secondary" href="#/scripts">Review scripts</a><a className="btn btn-secondary" href="#/monitoring">Review monitoring</a></div>}
    </div>
  )
  if (summary) {
    const groups = scenario.scripts.length
    const slaGroups = scenario.scripts.filter(group => (group.transaction_response_time_sla_ms ?? 0) > 0).length
    const pools = scenario.data_pools?.length ?? 0
    const withoutAssertions = scripts?.filter(script => script.assertionCount === 0).length ?? 0
    const unverified = scripts?.filter(script => script.assertionCount === undefined).length ?? 0
    const line = !scripts ? 'Loading script targets and assertions…' : [
      `${scripts.length} script${scripts.length === 1 ? '' : 's'}`,
      withoutAssertions ? `${withoutAssertions} without assertions` : '',
      unverified ? `${unverified} not verified` : '',
      slaGroups ? `${slaGroups} of ${groups} group${groups === 1 ? '' : 's'} with a response-time SLA` : 'no response-time SLA',
      pools ? `${pools} data binding${pools === 1 ? '' : 's'}` : 'no data bindings',
      withoutPageTimings.length ? `${withoutPageTimings.length} browser group${withoutPageTimings.length === 1 ? '' : 's'} without page timings` : '',
    ].filter(Boolean).join(' · ')
    return <details className="new-test-step new-test-readiness new-test-readiness-summary" aria-label="Run readiness review">
      <summary><span>Run readiness</span><small>{line}</small></summary>
      <div className="new-test-readiness-summary-actions"><p>Review targets and acceptance before execution. Unknown information is not a readiness pass.</p>{refreshButton}</div>
      {body}
    </details>
  }
  return <section className="new-test-step new-test-readiness" aria-label="Run readiness review">
    <div className="new-test-step-header"><div><TitleHeading>Run readiness review</TitleHeading><p>Review targets and acceptance before execution. Unknown information is not a readiness pass.</p></div>
      {refreshButton}
    </div>
    {body}
  </section>
}
