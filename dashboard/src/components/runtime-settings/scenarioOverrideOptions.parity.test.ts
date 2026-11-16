import { describe, expect, it } from 'vitest'
import validateSource from '../../../../pkg/dsl/validate.go?raw'
import { runtimeConfigField } from '../../types/generated/runtimeConfigCatalog'
import dslTypesSource from '../../../../pkg/dsl/types.go?raw'
import httpLimitsSource from '../../../../pkg/protocol/httpcontract/limits.go?raw'
import { MAX_THINK_TIME_MULTIPLIER } from '../thinkTimeConfig'
import groupEditorSource from '../RuntimeSettingsGroupEditor.tsx?raw'
import httpSoapSpecControlSource from '../runtimeTabs/HttpSoapSpecOverrideFields.tsx?raw'
import { HTTP_VERSION_OPTIONS } from '../httpVersionModel'
import * as overrideOptions from './scenarioOverrideOptions'
import {
  LOG_MAX_RESPONSE_BYTES,
  MAX_ARRIVAL_BURSTINESS,
  MAX_ERROR_RETRIES,
  MAX_HTTP_CONNS_PER_HOST,
  MAX_HTTP_REDIRECTS,
  MAX_HTTP_TIMEOUT_MS,
  MAX_PROTOCOL_TIMEOUT_MS,
  MAX_THINK_TIME_PERCENT,
  RETRY_ON_OPTIONS,
  SCENARIO_OVERRIDE_SELECT_OPTIONS,
} from './scenarioOverrideOptions'

// The group editor and the tabs split out of it (one file per canonical group).
const groupEditorTabSources = Object.values(import.meta.glob<string>([
  '../runtimeTabs/TargetIdentityOverrideTab.tsx',
  '../runtimeTabs/ThinkTimeOverrideTab.tsx',
  '../runtimeTabs/RunLogicPacingOverrideTabs.tsx',
  '../runtimeTabs/ErrorsLoggingOverrideTab.tsx',
  '../runtimeTabs/HttpTransportOverrideTab.tsx',
  '../runtimeTabs/BrowserEmulationOverrideTab.tsx',
], { query: '?raw', import: 'default', eager: true }))
const groupEditorSources = [groupEditorSource, ...groupEditorTabSources].join('\n')

// The scenario/group override editor's select values must be the ones the
// backend accepts: the Go catalog's Options (guarded against the validators by
// TestConfigCatalogOptionsMatchValidators) and, for retry_on (a string list
// the catalog leaves open), the validator message itself.

function catalogOptions(path: string): readonly string[] | undefined {
  return runtimeConfigField(path)?.options
}

// Accepted spellings the editor does not offer: the legacy alias for gaussian,
// and the empty "default" the editor writes as Inherit.
const NOT_OFFERED: Record<string, string[]> = {
  'config.think_time.type': ['normal'],
  'config.run_logic.termination_mode': [''],
  // The empty proxy mode and auth scheme are the editors' Inherit / explicit None.
  'config.http.proxy_mode': [''],
  'config.http.auth.type': [''],
  // An empty device profile or orientation is the editor's Inherit.
  'config.browser.device_profile': [''],
  'config.browser.orientation': [''],
  'config.browser_emulation.mode': [''],
}

describe('scenario override options parity with pkg/dsl', () => {
  it('offers exactly the catalog options for every select', () => {
    const problems: string[] = []
    for (const [path, options] of Object.entries(SCENARIO_OVERRIDE_SELECT_OPTIONS)) {
      if (path === 'config.error_handling.retry_on') continue
      const accepted = catalogOptions(path)
      if (!accepted) { // reported through problems, so the expect below fails
        problems.push(`${path}: no catalog Options`)
        continue
      }
      const offered = options.map(option => option.value)
      const rejected = offered.filter(value => !accepted.includes(value))
      const missing = accepted.filter(value => !offered.includes(value) && !(NOT_OFFERED[path] ?? []).includes(value))
      if (rejected.length) problems.push(`${path}: offers ${rejected.join(', ')} the catalog rejects`)
      if (missing.length) problems.push(`${path}: misses ${missing.join(', ')}`)
      if (offered.includes('')) problems.push(`${path}: offers a blank option (Inherit is the editor's own)`)
    }
    expect(problems).toEqual([])
  })

  it('offers exactly the retry_on conditions validation accepts', () => {
    const match = validateSource.match(/retry_on\[%d\] must be ([^"]+)"/)
    expect(match).toBeTruthy()
    const accepted = (match?.[1] ?? '').replace(/, or /, ', ').split(',').map(value => value.trim()).filter(Boolean)
    expect(RETRY_ON_OPTIONS.map(option => option.value).sort()).toEqual([...accepted].sort())
  })

  it('bounds numeric overrides as validation does', () => {
    expect(validateSource).toContain(`config.log.max_response_bytes must be between 0 and ${LOG_MAX_RESPONSE_BYTES}`)
    expect(validateSource).toMatch(new RegExp(`pacing\\.Burstiness > ${MAX_ARRIVAL_BURSTINESS}\\b`))
  })

  it('bounds HTTP, think-time and retry overrides by the Go limits', () => {
    const goInt = (source: string, name: string) => {
      const match = source.match(new RegExp(`\\b${name}\\s*=\\s*([0-9_]+)`))
      return match ? Number(match[1].replace(/_/g, '')) : undefined
    }
    expect(httpLimitsSource).toMatch(/\bMaxConfiguredTimeout\s*=\s*time\.Hour\b/)
    expect(MAX_HTTP_TIMEOUT_MS).toBe(60 * 60 * 1000)
    expect(goInt(httpLimitsSource, 'MaxConfiguredConnsPerHost')).toBe(MAX_HTTP_CONNS_PER_HOST)
    expect(goInt(httpLimitsSource, 'MaxConfiguredRedirects')).toBe(MAX_HTTP_REDIRECTS)
    expect(goInt(dslTypesSource, 'MaxConfiguredProtocolTimeoutMS')).toBe(MAX_PROTOCOL_TIMEOUT_MS)
    expect(goInt(dslTypesSource, 'MaxErrorRetries')).toBe(MAX_ERROR_RETRIES)
    expect(goInt(dslTypesSource, 'MaxThinkTimeMultiplier')).toBe(MAX_THINK_TIME_MULTIPLIER)
    expect(validateSource).toContain('max: 100 * MaxThinkTimeMultiplier')
    expect(MAX_THINK_TIME_PERCENT).toBe(100 * MAX_THINK_TIME_MULTIPLIER)
  })

  it('reads the bounds the catalog carries from it and keeps the rest bound to their Go source', () => {
    expect(LOG_MAX_RESPONSE_BYTES).toBe(runtimeConfigField('config.log.max_response_bytes')?.max)
    expect(MAX_ERROR_RETRIES).toBe(runtimeConfigField('config.error_handling.max_retries')?.max)
    for (const path of ['config.think_time.mean_ms', 'config.think_time.std_ms', 'config.think_time.min_ms', 'config.think_time.max_ms', 'config.think_time.limit_ms', 'config.error_handling.retry_delay_ms']) {
      expect([path, runtimeConfigField(path)?.max]).toEqual([path, MAX_PROTOCOL_TIMEOUT_MS])
    }
    for (const path of ['config.think_time.min_percent', 'config.think_time.max_percent']) {
      expect([path, runtimeConfigField(path)?.max]).toEqual([path, MAX_THINK_TIME_PERCENT])
    }
    // No catalog maximum yet: once the catalog states one, derive the constant from it.
    for (const path of ['config.http.connect_timeout_ms', 'config.http.request_timeout_ms', 'config.http.tls_timeout_ms', 'config.http.idle_timeout_ms', 'config.http.max_conns_per_host', 'config.http.max_redirects', 'config.pacing.burstiness']) {
      expect([path, runtimeConfigField(path)?.max]).toEqual([path, undefined])
    }
  })

  it('offers the catalog HTTP versions, the empty one as its Auto-negotiate entry', () => {
    expect(HTTP_VERSION_OPTIONS.map(option => option.value)).toEqual(catalogOptions('config.http.version'))
  })

  // A select whose options the group editor writes out by hand escapes the
  // checks above; every option list it maps must be one they cover.
  it('builds every group editor select from a list the parity checks cover', () => {
    // Tri-state booleans (Inherit, true, false) are not enum-backed.
    // The shared HTTP/SOAP control takes its options from the field specs (httpSoapOverrideFieldSpecs.parity.test.ts).
    expect(groupEditorTabSources).toHaveLength(6)
    const editorSources = groupEditorSources
    const literalValues = [...`${editorSources}\n${httpSoapSpecControlSource}`.matchAll(/<option\s+value="([^"]+)"/g)].map(match => match[1])
      .filter(value => value !== 'true' && value !== 'false')
    expect(literalValues).toEqual([])
    const covered = new Set<unknown>([...Object.values(SCENARIO_OVERRIDE_SELECT_OPTIONS), HTTP_VERSION_OPTIONS])
    const lists = new Set([...editorSources.matchAll(/\b([A-Z][A-Z0-9_]*_OPTIONS)\b/g)].map(match => match[1]))
    expect(lists.size).toBeGreaterThan(0)
    const uncovered = [...lists].filter(name => {
      const list = name === 'HTTP_VERSION_OPTIONS' ? HTTP_VERSION_OPTIONS : (overrideOptions as Record<string, unknown>)[name]
      return !covered.has(list)
    })
    expect(uncovered).toEqual([])
  })
})
