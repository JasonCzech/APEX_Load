import { describe, expect, it } from 'vitest'
import { RUNTIME_WORKSPACE_CATEGORIES, effectiveThinkTimeLabel, runtimeStopConditions, runtimeTimingIssueEntries } from './runtimeWorkspaceModel'
import { HTTP_TRANSPORT_PANEL_HEADINGS, HTTP_TRANSPORT_TAB_OPTIONS } from './scriptEditorRuntimeSettingsModel'
import type { ScriptConfig } from '../types/scripts'

/** The timing issue messages the Author view lists for a config. */
const runtimeTimingIssues = (config: ScriptConfig): string[] => runtimeTimingIssueEntries(config).map(issue => issue.message)

describe('effective runtime workspace', () => {
  it('lists all stop conditions and preserves zero as an absent cap', () => {
    expect(runtimeStopConditions({ base_url: '', run_logic: { iterations: 2, global_iterations: 100, max_transactions: 30 } })).toEqual(['2 iterations per VUser', '100 shared iterations', '30 transactions', 'Duration set by the scenario or run'])
    expect(runtimeStopConditions({ base_url: '', run_logic: { iterations: 0 } })).toEqual(['Duration set by the scenario or run'])
  })
  it.each([0, -1, Infinity, NaN])('rejects invalid open arrival target %s', tps => {
    expect(runtimeTimingIssues({ base_url: '', run_logic: { workload_model: 'open' }, pacing: { type: 'tps', tps } })).toHaveLength(1)
  })
  it('accepts positive arrival rate and explains inactive think-time settings', () => {
    expect(runtimeTimingIssues({ base_url: '', run_logic: { workload_model: 'open' }, pacing: { type: 'tps', tps: 5 } })).toEqual([])
    expect(effectiveThinkTimeLabel({ base_url: '', think_time: { type: 'fixed', ignore: true, mean_ms: 5000 } })).toBe('No think-time delay')
    expect(effectiveThinkTimeLabel({ base_url: '', think_time: { type: 'recorded', multiplier: 0.5, limit_ms: 3000 } })).toBe('Recorded action delays × 0.5, capped at 3000 ms (3 s)')
  })
})

// Product names and acronyms keep their capitals inside a sentence-case label.
const PROPER_WORDS = new Set(['Event', 'Hubs', 'Kafka', 'WebSocket', 'Appium', 'Java', 'Web', 'Playwright'])

function isSentenceCase(label: string): boolean {
  const [first, ...rest] = label.split(/\s+/)
  return /^[A-Z0-9a-z]/.test(first) && rest.every(word => !/^[A-Z][a-z]/.test(word) || PROPER_WORDS.has(word.replace(/[(),]/g, '')))
}

describe('runtime section labels', () => {
  it('reads in sentence case on every Author section and HTTP transport panel', () => {
    const labels = [
      ...RUNTIME_WORKSPACE_CATEGORIES.map(category => category.label),
      ...HTTP_TRANSPORT_TAB_OPTIONS.map(option => option.label),
      ...Object.values(HTTP_TRANSPORT_PANEL_HEADINGS),
    ]
    expect(labels.filter(label => !isSentenceCase(label))).toEqual([])
    expect(isSentenceCase('Iteration Pacing')).toBe(false)
  })
})

