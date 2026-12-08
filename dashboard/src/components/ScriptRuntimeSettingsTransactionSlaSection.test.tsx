// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { TransactionSlaRuntimeSection } from './ScriptRuntimeSettingsTransactionSlaSection'
import { ScriptRuntimeSettingsView } from './ScriptRuntimeSettingsView'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function setInputValue(input: HTMLInputElement, value: string) {
  const descriptor = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')
  descriptor?.set?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

const sampleScript: ScriptDefinition = {
  version: '1.0',
  name: 'CheckoutFlow',
  protocol: 'http',
  config: {
    base_url: 'https://shop.example.test',
    transaction_sla: {
      default_threshold_ms: 2000,
      default_required_met_pct: 95,
      transactions: {
        Login: { threshold_ms: 500, required_met_pct: 99 },
        RemovedTxn: { threshold_ms: 900 },
      },
    },
  },
  actions: [
    { name: 'Start Login', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Login'] } } as unknown as ScriptDefinition['actions'][number],
    { name: 'POST /login', type: 'POST', target: '/login' },
    { name: 'End Login', type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Login', 'LR_AUTO'] } } as unknown as ScriptDefinition['actions'][number],
    { name: 'Start Pay', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Pay'] } } as unknown as ScriptDefinition['actions'][number],
    { name: 'POST /pay', type: 'POST', target: '/pay' },
    { name: 'End Pay', type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Pay', 'LR_AUTO'] } } as unknown as ScriptDefinition['actions'][number],
    { name: 'Tagged step', type: 'GET', target: '/ping', metadata: { source_transaction: 'GroupedOnly' } },
  ],
}

describe('ScriptRuntimeSettingsTransactionSlaSection', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.append(host)
    root = createRoot(host)
  })

  afterEach(() => {
    act(() => root.unmount())
    host.remove()
  })

  it('renders defaults, emitting transactions, stale entries, and disabled grouped tags', () => {
    const onUpdateField = vi.fn()
    act(() => {
      root.render(
        <TransactionSlaRuntimeSection
          script={sampleScript}
          sectionIsActive={section => section === 'transaction_sla'}
          onSelectSection={vi.fn()}
          onUpdateField={onUpdateField}
        />,
      )
    })

    expect(host.querySelector('.section-summary')?.textContent).toBe('2 of 2 transactions')

    const rows = Array.from(host.querySelectorAll<HTMLTableRowElement>('tbody tr'))
    expect(rows.map(row => `${row.dataset.slaRow}:${row.dataset.slaRowKind}`)).toEqual([
      'Login:emitting',
      'Pay:emitting',
      'RemovedTxn:not_in_script',
      'GroupedOnly:grouped_tag',
    ])

    const groupedInput = host.querySelector<HTMLInputElement>('input[aria-label="Response-time SLA (s) for GroupedOnly"]')!
    expect(groupedInput.disabled).toBe(true)
    expect(host.querySelector('tr[data-sla-row="GroupedOnly"]')?.textContent).toContain('Grouped steps report under the script’s iteration transaction')

    const payThreshold = host.querySelector<HTMLInputElement>('input[aria-label="Response-time SLA (s) for Pay"]')!
    act(() => { payThreshold.focus() })
    act(() => setInputValue(payThreshold, '1.'))
    expect(payThreshold.value).toBe('1.')
    act(() => setInputValue(payThreshold, '1.0'))
    expect(payThreshold.value).toBe('1.0')
    act(() => setInputValue(payThreshold, '1.05'))
    expect(payThreshold.value).toBe('1.05')
    expect(onUpdateField).not.toHaveBeenCalled()
    act(() => { payThreshold.blur() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      transactions: expect.objectContaining({
        Pay: { threshold_ms: 1050 },
      }),
    }))

    const excludePay = host.querySelector<HTMLInputElement>('input[aria-label="Exclude Pay from default SLA"]')!
    act(() => { excludePay.click() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      transactions: expect.objectContaining({
        Pay: { disabled: true },
      }),
    }))

    const staleRemove = Array.from(host.querySelectorAll<HTMLButtonElement>('tr[data-sla-row="RemovedTxn"] button'))
      .find(btn => btn.textContent === 'Remove')!
    act(() => { staleRemove.click() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
    }))
  })

  it('validates invalid default inputs inline without committing and enforces custom name limits', () => {
    const onUpdateField = vi.fn()
    act(() => {
      root.render(
        <TransactionSlaRuntimeSection
          script={sampleScript}
          sectionIsActive={section => section === 'transaction_sla'}
          onSelectSection={vi.fn()}
          onUpdateField={onUpdateField}
        />,
      )
    })

    const defaultInput = host.querySelector<HTMLInputElement>('[data-catalog-path="config.transaction_sla.default_threshold_ms"]')!
    expect(defaultInput.closest('label')?.querySelector('span')?.textContent).toContain('(ms)')
    expect(defaultInput.value).toBe('2000')
    expect(defaultInput.closest('label')?.querySelector('[data-duration-hint]')?.textContent).toBe('2 s')
    act(() => { defaultInput.focus() })
    act(() => setInputValue(defaultInput, '-5'))
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('greater than 0 ms')
    act(() => { defaultInput.blur() })
    expect(onUpdateField).not.toHaveBeenCalled()

    act(() => { defaultInput.focus() })
    act(() => setInputValue(defaultInput, '1500'))
    act(() => { defaultInput.blur() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      default_threshold_ms: 1500,
    }))

    // Fractional Must meet (%) in (0, 0.1) is valid per Go/TS bounds.
    const defaultPctInput = host.querySelector<HTMLInputElement>('[data-catalog-path="config.transaction_sla.default_required_met_pct"]')!
    act(() => { defaultPctInput.focus() })
    act(() => setInputValue(defaultPctInput, '0.05'))
    act(() => { defaultPctInput.blur() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      default_required_met_pct: 0.05,
    }))

    const addInput = host.querySelector<HTMLInputElement>('.runtime-sla-add-row input')!
    const addBtn = host.querySelector<HTMLButtonElement>('.runtime-sla-add-row button')!
    act(() => setInputValue(addInput, 'a'.repeat(257)))
    act(() => { addBtn.click() })
    expect(host.querySelector('.runtime-sla-add-row + [role="alert"]')?.textContent).toContain('at most 256 bytes')

    act(() => setInputValue(addInput, 'DynamicStep'))
    act(() => { addBtn.click() })
    expect(onUpdateField).toHaveBeenLastCalledWith('config.transaction_sla', expect.objectContaining({
      transactions: expect.objectContaining({
        DynamicStep: { threshold_ms: 2000 },
      }),
    }))
  })

  it('tracks modified transaction_sla state inside ScriptRuntimeSettingsView', () => {
    const baselineConfig = { ...sampleScript.config }
    const modifiedScript: ScriptDefinition = {
      ...sampleScript,
      config: {
        ...sampleScript.config,
        transaction_sla: {
          ...sampleScript.config.transaction_sla,
          default_threshold_ms: 3000,
        },
      },
    }

    act(() => {
      root.render(
        <ScriptRuntimeSettingsView
          script={modifiedScript}
          baselineConfig={baselineConfig}
          activeSection="transaction_sla"
          activeHTTPTransportTab="request_defaults"
          onSelectSection={vi.fn()}
          onSelectHTTPTransportTab={vi.fn()}
          onUpdateField={vi.fn()}
        />,
      )
    })

    const statusBadge = host.querySelector('[data-testid="runtime-subsection-status-transaction_sla"]')
    expect(statusBadge?.textContent).toBe('Modified')
  })
})
