import { describe, expect, it } from 'vitest'
import type { MetricSLA } from '../types/metricSla'
import {
  applyMetricSlaOverride,
  describeMetricSla,
  metricSlaApplicability,
  metricSlaDefaultLimitText,
  metricSlaDefaultsSummary,
  metricSlaOverrideChoice,
  metricSlaOverrideForChoice,
  metricSlaScenarioSummary,
  newMetricSla,
  newMetricSlaId,
  normalizeMetricSlaConfig,
  sameMetricSlaConfig,
  validateMetricSlaConfig,
  validateMetricSlaDefaults,
  validateMetricSlas,
} from './metricSlaModel'
import { buildGoalConfigPayload } from './scenarioPayloadUtils'
import { validateGoalConfig } from './goalConfigValidation'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings, validateSettingsDetailed } from './settingsPageModel'
import { SETTINGS_DESTINATIONS } from './settingsNavigation'
import { destinationForValidationIssue, matchesSettingsSearch } from './settingsPageNavigation'
import { changedSettingsFields } from './settingsChangeSummary'

const latency = (patch: Partial<MetricSLA> = {}): MetricSLA => ({ ...newMetricSla('route-latency'), ...patch })
const cpu = (patch: Partial<MetricSLA> = {}): MetricSLA => ({ id: 'cpu', family: 'monitor', metric: 'cpu_usage', unit: 'percent', statistic: 'max', comparator: 'lt', threshold: 80, severity: 'fail', enabled: true, ...patch })
const messages = (slas: MetricSLA[], scope: 'default' | 'scenario' = 'default') => validateMetricSlas(slas, { prefix: 'metric_slas.defaults', limit: 64, scope }).map(issue => `${issue.field} ${issue.message}`)

describe('metric SLA authoring model', () => {
  it('describes a row and says what is missing instead of printing a broken sentence', () => {
    expect(describeMetricSla(latency())).toBe('Average route latency at most 100 ms')
    expect(describeMetricSla(cpu({ metric: '' }))).toBe('Choose a metric')
    expect(describeMetricSla(latency({ threshold: Number.NaN }))).toBe('Average route latency: enter a limit')
  })

  it('validates each rule with a field path and a row-named message', () => {
    expect(messages([latency(), cpu()])).toEqual([])
    expect(messages([cpu({ metric: ' ' })])).toContain('metric_slas.defaults.0.metric Metric SLA 1: choose a metric.')
    expect(messages([latency({ threshold: Number.NaN })])).toContain('metric_slas.defaults.0.threshold Metric SLA 1: enter a limit.')
    expect(messages([latency({ min_coverage_pct: 0.5 })])).toContain('metric_slas.defaults.0.min_coverage_pct Metric SLA 1: minimum coverage must be between 1 and 100%.')
    expect(messages([latency({ min_coverage_pct: 101 })])[0]).toContain('minimum coverage')
    expect(messages([latency({ start_offset_seconds: 60, end_offset_seconds: 30 })])).toContain('metric_slas.defaults.0.end_offset_seconds Metric SLA 1: end offset must be after the start offset.')
    expect(messages([latency({ start_offset_seconds: -1 })])[0]).toContain('start offset')
    expect(messages([latency({ metric: 'made_up' })])[0]).toContain('choose a route latency metric')
    expect(messages([latency({ unit: 's' })])[0]).toContain('measured in ms')
    expect(messages([latency({ statistic: 'p99' as never })])[0]).toContain('average, minimum or maximum')
    expect(messages([cpu({ source_id: 'prom' })])[0]).toContain('cannot pin a monitor source')
    expect(messages([cpu({ source_id: 'prom' })], 'scenario')).toEqual([])
    // A monitored metric may have no unit; a blank min coverage (0 or undefined) means the default.
    expect(messages([cpu({ unit: '', min_coverage_pct: 0 })])).toEqual([])
  })

  it('reports duplicates and the list limit on rows that are always visible', () => {
    expect(messages([latency(), latency({ id: 'second' })])).toEqual(['metric_slas.defaults Metric SLA 2: another metric SLA already judges this metric the same way.'])
    expect(messages([latency(), latency({ threshold: 200 })])).toContain('metric_slas.defaults.1.id Metric SLA 2: uses the same id as metric sla 1.')
    const many = Array.from({ length: 65 }, (_, index) => latency({ id: `d-${index}`, threshold: index }))
    expect(validateMetricSlaDefaults(many)[0]).toEqual({ field: 'metric_slas.defaults', message: 'Metric SLAs are limited to 64.' })
    // New rows have no id yet (the server mints one): never a duplicate.
    expect(messages([latency({ id: '' }), latency({ id: '', threshold: 5 })])).toEqual([])
  })

  it('summarises defaults and a scenario layer', () => {
    expect(metricSlaDefaultsSummary([])).toBe('')
    expect(metricSlaDefaultsSummary([latency(), cpu({ enabled: false }), cpu({ id: 'b' })])).toBe('3 defaults, 1 off')
    expect(metricSlaDefaultsSummary([latency()])).toBe('1 default')
    const defaults = [latency(), cpu(), cpu({ id: 'mem', metric: 'mem' }), cpu({ id: 'off', enabled: false })]
    expect(metricSlaScenarioSummary(defaults, { overrides: { 'route-latency': { threshold: 250 }, cpu: { disabled: true } }, additional: [cpu({ id: 'own' }), cpu({ id: 'own2' })] }))
      .toBe('3 defaults (1 overridden, 1 off) · 2 scenario SLAs')
    expect(metricSlaScenarioSummary(undefined, { additional: [cpu({ id: 'own' })] }, 2)).toBe('1 scenario SLA · 2 provider-pinned')
    expect(metricSlaScenarioSummary(undefined, undefined)).toBe('')
  })

  it('maps the three override choices to the stored shape', () => {
    const base = latency()
    expect(metricSlaOverrideChoice(undefined)).toBe('default')
    expect(metricSlaOverrideChoice({ disabled: true })).toBe('off')
    expect(metricSlaOverrideChoice({ threshold: 250 })).toBe('override')
    expect(metricSlaOverrideChoice({})).toBe('default')
    expect(metricSlaOverrideForChoice('default', base)).toBeUndefined()
    expect(metricSlaOverrideForChoice('off', base)).toEqual({ disabled: true })
    // Override starts from the default's own limit, and keeps what was already overridden.
    expect(metricSlaOverrideForChoice('override', base)).toEqual({ comparator: 'lte', threshold: 100, severity: 'fail' })
    expect(metricSlaOverrideForChoice('override', base, { threshold: 250 })).toEqual({ comparator: 'lte', threshold: 250, severity: 'fail' })
    expect(applyMetricSlaOverride(base, { threshold: 250, severity: 'warning' })).toMatchObject({ threshold: 250, severity: 'warning', comparator: 'lte', metric: 'latency_ms' })
    expect(applyMetricSlaOverride(base, { disabled: true })).toBe(base)
    expect(metricSlaDefaultLimitText(base)).toBe('at most 100 ms, fail the run')
  })

  it('checks the server limits the client used to miss and saves text trimmed', () => {
    expect(messages([latency({ start_offset_seconds: 604801 })])[0]).toContain('start offset cannot exceed 7 days')
    expect(messages([latency({ end_offset_seconds: 604801 })])[0]).toContain('end offset cannot exceed 7 days')
    // The server counts bytes: 100 three-byte characters are over a 256-byte limit.
    expect(messages([cpu({ metric: '測'.repeat(100) })])[0]).toContain('too long (256 bytes at most)')
    expect(messages([cpu({ metric: 'm'.repeat(256) })])).toEqual([])
    // The duplicate is also reported on the list itself, which is always visible.
    expect(validateMetricSlaDefaults([latency(), latency({ id: 'second' })]).map(issue => issue.field)).toEqual(['metric_slas.defaults'])
    const saved = normalizeMetricSlaConfig({ additional: [cpu({ id: 'own', metric: ' cpu_usage ', unit: ' percent', name: '  ', dimensions: { host: ' a ' } })] })!
    expect(saved.additional![0]).toMatchObject({ metric: 'cpu_usage', unit: 'percent', dimensions: { host: ' a ' } })
    expect(saved.additional![0].name).toBeUndefined()
    // Empty containers and key order do not make two layers different.
    expect(sameMetricSlaConfig({ overrides: {}, additional: [] }, undefined)).toBe(true)
    expect(sameMetricSlaConfig({ overrides: { a: { threshold: 1, comparator: 'lte', severity: 'fail' } } }, { overrides: { a: { severity: 'fail', comparator: 'lte', threshold: 1 } } })).toBe(true)
    expect(sameMetricSlaConfig({ overrides: { a: { threshold: 1 } } }, { overrides: { a: { threshold: 2 } } })).toBe(false)
  })

  it('accepts a stored provider-pinned rule without a minimum coverage (the server omits 0)', () => {
    const rule = { source_id: 'prom', metric: 'cpu', unit: 'percent', statistic: 'max' as const, comparator: 'lte' as const, threshold: 80, severity: 'fail' as const, start_offset_seconds: 0 }
    expect(validateGoalConfig({ monitor_rules: [rule as never] })).toBeNull()
  })

  it('drops empty containers so an untouched scenario saves what it saved before', () => {
    expect(normalizeMetricSlaConfig(undefined)).toBeUndefined()
    expect(normalizeMetricSlaConfig({})).toBeUndefined()
    expect(normalizeMetricSlaConfig({ overrides: {}, additional: [] })).toBeUndefined()
    expect(normalizeMetricSlaConfig({ overrides: { gone: {} }, additional: [] })).toBeUndefined()
    expect(normalizeMetricSlaConfig({ overrides: { a: { disabled: true } }, additional: [] })).toEqual({ overrides: { a: { disabled: true } } })
    const config = { additional: [cpu({ dimensions: { host: 'a' } })] }
    const normalized = normalizeMetricSlaConfig(config)!
    expect(normalized).toEqual(config)
    expect(normalized.additional![0].dimensions).not.toBe(config.additional[0].dimensions)
  })

  it('keeps metric SLAs in the save payload and leaves an untouched scenario byte-identical', () => {
    for (const mode of ['vuser_driven', 'goal_oriented'] as const) {
      expect(buildGoalConfigPayload(mode, {})).toBeUndefined()
      expect(buildGoalConfigPayload(mode, { metric_slas: { overrides: {}, additional: [] } })).toBeUndefined()
      expect(JSON.stringify(buildGoalConfigPayload(mode, { p95_latency_ms: 500, metric_slas: {} }))).toBe(JSON.stringify(buildGoalConfigPayload(mode, { p95_latency_ms: 500 })))
      const layer = { overrides: { 'route-latency': { threshold: 250 } }, additional: [cpu({ id: 'own' })] }
      expect(buildGoalConfigPayload(mode, { metric_slas: layer })).toEqual({ metric_slas: layer })
    }
  })

  it('validates the scenario layer through validateGoalConfig', () => {
    expect(validateGoalConfig({ metric_slas: { additional: [cpu({ id: 'own' })] } })).toBeNull()
    expect(validateMetricSlaConfig(undefined)).toBeNull()
    expect(validateGoalConfig({ metric_slas: { additional: [cpu({ id: 'own' }), cpu({ id: 'two', metric: '' })] } })).toBe('Metric SLA 2: choose a metric.')
    expect(validateGoalConfig({ metric_slas: { additional: [cpu({ id: 'own', threshold: Number.NaN })] } })).toBe('Metric SLA 1: enter a limit.')
    expect(validateGoalConfig({ metric_slas: { additional: [cpu({ id: 'own', min_coverage_pct: 500 })] } })).toBe('Metric SLA 1: minimum coverage must be between 1 and 100%.')
    expect(validateGoalConfig({ metric_slas: { additional: [cpu({ id: 'own', start_offset_seconds: 10, end_offset_seconds: 5 })] } })).toBe('Metric SLA 1: end offset must be after the start offset.')
    expect(validateGoalConfig({ metric_slas: { overrides: { 'route-latency': { threshold: Number.NaN } } } })).toBe('Metric SLA override: enter a limit, or choose Use default.')
    // An override whose default no longer exists is not an error.
    expect(validateGoalConfig({ metric_slas: { overrides: { removed: { disabled: true } } } })).toBeNull()
    expect(newMetricSlaId()).toMatch(/^sla-[0-9a-f]{12}$/)
  })

  it('hints where an SLA applies without ever blocking', () => {
    const sources = [
      { id: 'prom', name: 'Checkout Prometheus', pack: 'prometheus-query', dynamic: false, metrics: [{ metric: 'cpu_usage', unit: 'percent' }] },
      { id: 'hosts', name: 'Linux hosts', pack: 'linux-hosts', dynamic: false, metrics: [{ metric: 'cpu_usage', unit: 'percent' }, { metric: 'mem_total_mb', unit: 'bytes' }] },
      { id: 'jvm', name: 'JVM', pack: 'jmx', dynamic: true, metrics: [] },
    ]
    const context = (attachedSourceIds: string[] | undefined, monitoringEnabled = true) => ({ sources, attachedSourceIds, monitoringEnabled, subject: 'this scenario' })
    expect(metricSlaApplicability(latency(), context(undefined)).text).toBe('Applies to every endpoint the controller probes. Distributed runs are not probed yet.')
    expect(metricSlaApplicability(cpu(), context(['prom', 'hosts']))).toEqual({ state: 'applies', text: 'Reported by Checkout Prometheus, Linux hosts' })
    expect(metricSlaApplicability(cpu({ metric: 'load' }), context(['prom']))).toEqual({ state: 'not_applicable', text: 'Not applicable to this scenario: no attached monitor reports load (%)' })
    expect(metricSlaApplicability(cpu({ metric: 'mem_total_mb', unit: 'percent' }), context(['hosts']))).toEqual({ state: 'unit_mismatch', text: 'Not applicable: attached monitors report this metric in bytes, not %' })
    expect(metricSlaApplicability(cpu(), context(['prom'], false))).toEqual({ state: 'not_applicable', text: 'Not applicable: run monitoring is off for this project' })
    // Unknown: bindings not known, monitors not loaded yet, or a dynamic pack that names its metrics only when it runs
    // (even when another attached monitor reports the metric in a different unit).
    for (const unknown of [metricSlaApplicability(cpu(), context(undefined)), metricSlaApplicability(cpu(), { ...context(['prom']), sourcesLoaded: false }), metricSlaApplicability(cpu({ metric: 'heap' }), context(['jvm'])), metricSlaApplicability(cpu({ metric: 'mem_total_mb', unit: 'percent' }), context(['hosts', 'jvm']))]) {
      expect(unknown).toEqual({ state: 'unknown', text: 'Applicability is checked when the run starts' })
    }
    // An SLA the scenario authored expects evidence: the same gaps leave it unjudged or stop the run from starting.
    const owned = (attached: string[] | undefined, monitoringEnabled = true) => ({ ...context(attached, monitoringEnabled), owner: 'scenario' as const })
    expect(metricSlaApplicability(cpu({ metric: 'load' }), owned(['prom']))).toEqual({ state: 'not_evaluated', text: 'No evidence expected: no attached monitor reports load (%). It would not be evaluated, which makes the run inconclusive when a breach is set to fail the run.' })
    expect(metricSlaApplicability(cpu({ metric: 'mem_total_mb', unit: 'percent' }), owned(['hosts'])).state).toBe('not_evaluated')
    expect(metricSlaApplicability(cpu({ source_id: 'hosts' }), owned(['prom']))).toEqual({ state: 'blocks_start', text: 'A run cannot start with this SLA: Linux hosts is not attached to this scenario' })
    expect(metricSlaApplicability(cpu(), owned(['prom'], false))).toEqual({ state: 'blocks_start', text: 'A run cannot start with this SLA: run monitoring is off for this project' })
    expect(metricSlaApplicability(cpu(), owned(['prom'])).state).toBe('applies')
    // Switched off, it is not part of a run: nothing to block. A disabled monitor reports nothing.
    expect(metricSlaApplicability(cpu({ source_id: 'hosts', enabled: false }), owned(['prom']))).toEqual({ state: 'unknown', text: 'Off: not judged' })
    expect(metricSlaApplicability(cpu(), { ...owned(['prom']), sources: sources.map(source => ({ ...source, enabled: false })) }).state).toBe('not_evaluated')
    // A stored filter with an empty value is valid on the server, so it does not block a save.
    expect(messages([cpu({ dimensions: { host: '' } })])).toEqual([])
    // A pin or pack filter narrows which attached monitors count.
    expect(metricSlaApplicability(cpu({ source_id: 'hosts' }), context(['prom', 'hosts'])).text).toBe('Reported by Linux hosts')
    expect(metricSlaApplicability(cpu({ pack: 'linux-hosts' }), context(['prom'])).state).toBe('not_applicable')
  })
})

describe('Settings › Metric SLAs registries', () => {
  it('has its own destination in the existing Alerts & Scheduling group, right after the alert policies', () => {
    const ids = SETTINGS_DESTINATIONS.map(item => item.id)
    expect(ids.indexOf('metric-slas')).toBe(ids.indexOf('thresholds') + 1)
    expect(SETTINGS_DESTINATIONS.find(item => item.id === 'metric-slas')).toMatchObject({ group: 'Alerts & Scheduling', title: 'Metric SLAs', section: 'metric-slas', scope: 'deployment' })
    expect(new Set(SETTINGS_DESTINATIONS.map(item => item.group)).size).toBe(new Set(SETTINGS_DESTINATIONS.filter(item => item.id !== 'metric-slas').map(item => item.group)).size)
  })

  it('is found by "sla" alongside the alert policies, and by what it judges', () => {
    const find = (query: string) => SETTINGS_DESTINATIONS.filter(item => matchesSettingsSearch(item, query)).map(item => item.id)
    expect(find('sla')).toEqual(expect.arrayContaining(['thresholds', 'metric-slas']))
    for (const query of ['route latency', 'prometheus', 'pass fail', 'jitter']) expect(find(query)).toContain('metric-slas')
  })

  it('routes its validation issues to its own destination, not the alert policies', () => {
    expect(destinationForValidationIssue({ section: 'metric-slas', field: 'metric_slas.defaults.0.threshold' }).id).toBe('metric-slas')
    expect(destinationForValidationIssue({ section: 'thresholds', field: 'thresholds.max_p99_latency_ms' }).id).toBe('thresholds')
  })

  it('keeps the section through load, validates it, and clears it on reset', () => {
    expect(DEFAULT_SETTINGS.metric_slas).toEqual({ defaults: [] })
    const stored = { ...DEFAULT_SETTINGS, metric_slas: { defaults: [cpu({ dimensions: { host: 'a' } })] } }
    const loaded = normalizeDashboardSystemSettings(stored)
    expect(loaded.metric_slas.defaults).toEqual(stored.metric_slas.defaults)
    expect(loaded.metric_slas.defaults[0]).not.toBe(stored.metric_slas.defaults[0])
    // A payload from a controller that predates the section loads with an empty list.
    const legacy = { ...DEFAULT_SETTINGS } as Partial<typeof DEFAULT_SETTINGS>
    delete legacy.metric_slas
    expect(normalizeDashboardSystemSettings(legacy as typeof DEFAULT_SETTINGS).metric_slas).toEqual({ defaults: [] })
    const invalid = { ...DEFAULT_SETTINGS, metric_slas: { defaults: [latency({ threshold: Number.NaN })] } }
    expect(validateSettingsDetailed(invalid).filter(issue => issue.section === 'metric-slas')).toEqual([
      { section: 'metric-slas', subsection: undefined, field: 'metric_slas.defaults.0.threshold', message: 'Metric SLA 1: enter a limit.' },
    ])
    expect(validateSettingsDetailed({ ...DEFAULT_SETTINGS, metric_slas: { defaults: [latency()] } }).filter(issue => issue.section === 'metric-slas')).toEqual([])
    expect(normalizeDashboardSystemSettings(DEFAULT_SETTINGS).metric_slas.defaults).toEqual([])
  })

  it('names the section in the pending change summary', () => {
    expect(changedSettingsFields({ metric_slas: { defaults: [] } }, { metric_slas: { defaults: [latency()] } })).toEqual(['Metric SLAs › defaults'])
  })
})
