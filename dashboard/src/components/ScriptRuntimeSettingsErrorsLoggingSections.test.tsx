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
