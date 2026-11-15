// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { RUN_EVIDENCE_REDACTION_LABEL } from './runEvidenceRedactionCopy'
import { ErrorHandlingRuntimeSection, LoggingRuntimeSection } from './ScriptRuntimeSettingsErrorsLoggingSections'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function script(protocol: string, config: Partial<ScriptDefinition['config']> = {}, extra: Partial<ScriptDefinition> = {}): ScriptDefinition {
  return { name: 'Section', version: '1.0', protocol, config: { base_url: '', ...config }, actions: [], ...extra }
}

function change(element: HTMLInputElement | HTMLSelectElement, value: string) {
  act(() => {
    const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

function mountErrors(value: ScriptDefinition) {
  const onUpdateField = vi.fn()
  act(() => root.render(
    <ErrorHandlingRuntimeSection script={value} sectionIsActive={section => section === 'errors'} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
  ))
  return onUpdateField
}

function button(text: string): HTMLButtonElement {
  const match = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(candidate => candidate.textContent?.includes(text))
  if (!match) throw new Error(`no button: ${text}`)
  return match
}

describe('ErrorHandlingRuntimeSection', () => {
  it('adds a transaction SLA rule to the goal config, keeping its other settings', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <ErrorHandlingRuntimeSection
        script={script('http', {}, { goal_config: { transaction_response_time_sla_ms: 800 } })}
        sectionIsActive={section => section === 'errors'}
        onSelectSection={() => {}}
        onUpdateField={onUpdateField}
      />,
    ))
    act(() => button('Add transaction SLA rule').click())
    expect(onUpdateField).toHaveBeenCalledWith('goal_config', expect.objectContaining({
      transaction_response_time_sla_ms: 800,
      transaction_rules: [expect.objectContaining({ metric: 'p95_duration_ms', comparator: 'lte' })],
    }))
  })
})

describe('ErrorHandlingRuntimeSection result diagnostics', () => {
  const mixInput = (key: string) => container.querySelector<HTMLInputElement>(`[data-catalog-path="config.results.protocol_mix.${key}"] input`)

  it('edits the HTTP/3 protocol-mix thresholds of an HTTP script in config.results', () => {
    const onUpdateField = mountErrors(script('http/3', { results: { message_detail: { mode: 'errors' }, protocol_mix: { max_fallback_ratio: 0.1 } } }))
    expect(mixInput('max_fallback_ratio')?.value).toBe('0.1')
    expect(mixInput('max_quic_failure_ratio')?.value).toBe('')
    expect(mixInput('min_samples')?.placeholder).toBe('20 by default')
    change(mixInput('min_samples')!, '50')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.results', { message_detail: { mode: 'errors' }, protocol_mix: { max_fallback_ratio: 0.1, min_samples: 50 } })
    // Emptying the last threshold drops the protocol mix block.
    change(mixInput('max_fallback_ratio')!, '')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.results', { message_detail: { mode: 'errors' } })
  })

  it('offers the protocol mix to SOAP and Java HTTP scripts but not to messaging scripts', () => {
    mountErrors(script('soap'))
    expect(mixInput('min_samples')).toBeTruthy()
    mountErrors(script('java_http'))
    expect(mixInput('min_samples')).toBeTruthy()
    mountErrors(script('kafka'))
    expect(mixInput('min_samples')).toBeNull()
  })

  it.each(['kafka', 'jms-solace', 'eventhubs'])('edits the messaging trace carrier of a %s script', protocol => {
    const onUpdateField = mountErrors(script(protocol))
    const select = container.querySelector<HTMLSelectElement>('[data-catalog-path="config.observability.trace_carrier"] select')!
    expect(select.value).toBe('')
    change(select, 'w3c')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.observability', { trace_carrier: 'w3c' })
  })

  it('returns the trace carrier to the default by removing it', () => {
    const onUpdateField = mountErrors(script('kafka', { observability: { trace_carrier: 'w3c', external_metrics: [{ name: 'broker', url: 'https://metrics.test' }] } }))
    change(container.querySelector<HTMLSelectElement>('[data-catalog-path="config.observability.trace_carrier"] select')!, '')
    expect(onUpdateField).toHaveBeenLastCalledWith('config.observability', { external_metrics: [{ name: 'broker', url: 'https://metrics.test' }] })
  })

  it('shows no trace carrier for an HTTP script', () => {
    mountErrors(script('http'))
    expect(container.querySelector('[data-catalog-path="config.observability.trace_carrier"]')).toBeNull()
  })

  it('lists external metric targets and CSV exports read-only', () => {
    mountErrors(script('http', {
      observability: { external_metrics: [{ name: 'node_cpu', url: 'https://prom.test/metrics', metric_name: 'node_cpu_seconds_total' }] },
      results: { csv_exports: [{ id: 'trace', file_name: 'trace.csv', action_name: 'Checkout', columns: [{ name: 'latency', metric: 'latency_ms' }] }] },
    }))
    const metrics = container.querySelector('[data-testid="script-external-metrics-readonly"]')!
    expect(metrics.textContent).toContain('node_cpu')
    expect(metrics.textContent).toContain('https://prom.test/metrics')
    expect(metrics.querySelector('input, select, textarea')).toBeNull()
    const exportsRow = container.querySelector('[data-testid="script-csv-exports-readonly"]')!
    expect(exportsRow.textContent).toContain('trace.csv')
    expect(exportsRow.textContent).toContain('Checkout')
    expect(exportsRow.querySelector('input, select, textarea')).toBeNull()
  })
})

describe('LoggingRuntimeSection', () => {
  it('turns on run evidence redaction without touching the rest of the log block', () => {
    const onUpdateField = vi.fn()
    act(() => root.render(
      <LoggingRuntimeSection script={script('http', { log: { level: 'extended' } })} sectionIsActive={section => section === 'log'} onSelectSection={() => {}} onUpdateField={onUpdateField} />,
    ))
    const toggle = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.closest('label')?.textContent === RUN_EVIDENCE_REDACTION_LABEL)!
    act(() => toggle.click())
    expect(onUpdateField).toHaveBeenCalledWith('config.log', { level: 'extended', redact_run_evidence: true })
  })
})
