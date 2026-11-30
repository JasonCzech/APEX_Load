// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import TransactionResponseTimeSLASettings from './TransactionResponseTimeSLASettings'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('TransactionResponseTimeSLASettings', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it.each([0.001, 1250, 1500])('keeps admitted %sms native controls valid without an artificial step or one-millisecond floor', async milliseconds => {
    await act(async () => root.render(<TransactionResponseTimeSLASettings defaultMs={milliseconds} groups={[{ name: 'Buyers', overrideMs: milliseconds }]} onDefaultChange={vi.fn()} onGroupOverrideChange={vi.fn()} />))
    for (const input of container.querySelectorAll<HTMLInputElement>('input')) {
      expect(input.value).toBe(String(milliseconds / 1000))
      expect(input.checkValidity()).toBe(true)
    }
  })

  it('shows inheritance and emits default and group override values in milliseconds', async () => {
    const onDefaultChange = vi.fn()
    const onGroupOverrideChange = vi.fn()
    await act(async () => root.render(
      <TransactionResponseTimeSLASettings
        defaultMs={3000}
        groups={[{ name: 'Buyers' }, { name: 'Sellers', overrideMs: 1500 }]}
        onDefaultChange={onDefaultChange}
        onGroupOverrideChange={onGroupOverrideChange}
      />,
    ))
    expect(container.textContent).toContain('2 of 2 groups covered')
    expect(container.textContent).toContain('Inherits 3s')
    expect(container.textContent).toContain('95% of successful named business transactions')

    const defaultInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(defaultInput, '2.25')
      defaultInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onDefaultChange).toHaveBeenCalledWith(2250)

		const selectors = container.querySelectorAll<HTMLSelectElement>('select')
		await act(async () => {
			selectors[0].value = 'override'
			selectors[0].dispatchEvent(new Event('change', { bubbles: true }))
		})
    expect(onGroupOverrideChange).toHaveBeenCalledWith(0, 3000)
		await act(async () => {
			selectors[1].value = 'default'
			selectors[1].dispatchEvent(new Event('change', { bubbles: true }))
		})
    expect(onGroupOverrideChange).toHaveBeenCalledWith(1, undefined)
  })

  it('keeps the override select and input mounted while clearing digits until blur', async () => {
    const onGroupOverrideChange = vi.fn()
    let currentOverride: number | undefined = 3000
    const renderView = async (overrideMs?: number) => {
      await act(async () => root.render(
        <TransactionResponseTimeSLASettings
          defaultMs={2000}
          groups={[{ name: 'Buyers', overrideMs }]}
          onDefaultChange={vi.fn()}
          onGroupOverrideChange={(_, next) => {
            currentOverride = next
            onGroupOverrideChange(next)
            void renderView(next)
          }}
        />,
      ))
    }
    await renderView(currentOverride)

    const input = container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')!
    expect(input.value).toBe('3')

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onGroupOverrideChange).toHaveBeenLastCalledWith(undefined)
    expect(container.querySelector<HTMLSelectElement>('select')!.value).toBe('override')
    const stayedMounted = container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')
    expect(stayedMounted).toBe(input)
    expect(stayedMounted?.getAttribute('aria-invalid')).toBe('true')

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, '1.5')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onGroupOverrideChange).toHaveBeenLastCalledWith(1500)
    expect(container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')?.value).toBe('1.5')
    expect(container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')?.getAttribute('aria-invalid')).toBeNull()

    // Clearing to empty and blurring falls back cleanly to default inheritance.
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, '')
      input.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      input.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(container.querySelector<HTMLSelectElement>('select')!.value).toBe('default')
    expect(container.textContent).toContain('Inherits 2s')
  })

  it('reports validation errors for zero/negative values and drops stale drafts on external reset or group deletion', async () => {
    const onValidationChange = vi.fn()
    const onDefaultChange = vi.fn()
    const onGroupOverrideChange = vi.fn()
    const renderGroups = async (
      groups: Array<{ name: string; scriptName?: string; overrideMs?: number }>,
      defaultMs: number | undefined = 2000,
    ) => {
      await act(async () => root.render(
        <TransactionResponseTimeSLASettings
          defaultMs={defaultMs}
          groups={groups}
          onDefaultChange={onDefaultChange}
          onGroupOverrideChange={onGroupOverrideChange}
          onValidationChange={onValidationChange}
        />,
      ))
    }

    await renderGroups([
      { name: 'Buyers', scriptName: 'Checkout', overrideMs: 3000 },
      { name: 'Sellers', scriptName: 'Browse', overrideMs: 1500 },
    ])
    expect(onValidationChange).toHaveBeenLastCalledWith(null)

    // Typing "0" or "-5" into an override emits a blocking validation message even though overrideMs prop receives undefined.
    const buyersInput = () => container.querySelectorAll<HTMLInputElement>('.transaction-sla-override-input input')[0]
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(buyersInput(), '0')
      buyersInput().dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onGroupOverrideChange).toHaveBeenLastCalledWith(0, undefined)
    expect(buyersInput().getAttribute('aria-invalid')).toBe('true')
    expect(onValidationChange).toHaveBeenLastCalledWith('Buyers transaction response-time SLA must be a finite duration greater than 0 seconds.')

    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(buyersInput(), '-5')
      buyersInput().dispatchEvent(new Event('input', { bubbles: true }))
    })
    await act(async () => {
      buyersInput().dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(buyersInput().value).toBe('-5')
    expect(onValidationChange).toHaveBeenLastCalledWith('Buyers transaction response-time SLA must be a finite duration greater than 0 seconds.')

    // Deleting Buyers shrinks unkeyed groups; Sellers shifts to index 0 and must not inherit Buyers' invalid "-5" draft.
    await renderGroups([{ name: 'Sellers', scriptName: 'Browse', overrideMs: 1500 }])
    const sellersInput = container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')!
    expect(sellersInput.value).toBe('1.5')
    expect(sellersInput.getAttribute('aria-invalid')).toBeNull()
    expect(onValidationChange).toHaveBeenLastCalledWith(null)

    // Typing invalid default and then externally resetting defaultMs clears default draft.
    const defaultInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA in seconds"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(defaultInput, '-1')
      defaultInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(defaultInput.getAttribute('aria-invalid')).toBe('true')
    expect(onValidationChange).toHaveBeenLastCalledWith('Default transaction response-time SLA must be a finite duration greater than 0 seconds.')
    await renderGroups([{ name: 'Sellers', scriptName: 'Browse', overrideMs: 1500 }], 4000)
    expect(defaultInput.value).toBe('4')
    expect(onValidationChange).toHaveBeenLastCalledWith(null)

    // Finite-in-seconds values that overflow milliseconds to Infinity are rejected safely.
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(defaultInput, '1e307')
      defaultInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onDefaultChange).toHaveBeenLastCalledWith(undefined)
    expect(defaultInput.getAttribute('aria-invalid')).toBe('true')
    expect(onValidationChange).toHaveBeenLastCalledWith('Default transaction response-time SLA must be a finite duration greater than 0 seconds.')
  })

  it('preserves keyed group override drafts across rename, script swap, and trailing deletion while dropping removed groups', async () => {
    const onValidationChange = vi.fn()
    const onGroupOverrideChange = vi.fn()
    const renderGroups = async (groups: Array<{ id: string; name: string; scriptName?: string; overrideMs?: number }>) => {
      await act(async () => root.render(
        <TransactionResponseTimeSLASettings
          defaultMs={2000}
          groups={groups}
          onDefaultChange={vi.fn()}
          onGroupOverrideChange={onGroupOverrideChange}
          onValidationChange={onValidationChange}
        />,
      ))
    }

    await renderGroups([
      { id: 'group-1', name: 'Buyers', scriptName: 'Checkout', overrideMs: 3000 },
      { id: 'group-2', name: 'Sellers', scriptName: 'Browse', overrideMs: 1500 },
    ])

    const buyersInput = () => container.querySelectorAll<HTMLInputElement>('.transaction-sla-override-input input')[0]
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(buyersInput(), '0')
      buyersInput().dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onGroupOverrideChange).toHaveBeenLastCalledWith(0, undefined)

    // Renaming Group 1, swapping its script, and deleting Group 2 keep Group 1's in-progress override draft.
    await renderGroups([
      { id: 'group-1', name: 'Buyers v2', scriptName: 'Cart', overrideMs: undefined },
    ])
    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Buyers v2 SLA source"]')
    expect(select?.value).toBe('override')
    expect(buyersInput().value).toBe('0')
    expect(buyersInput().getAttribute('aria-invalid')).toBe('true')
    expect(onValidationChange).toHaveBeenLastCalledWith('Buyers v2 transaction response-time SLA must be a finite duration greater than 0 seconds.')

    // Removing the keyed group drops its stale draft without polluting a remaining group.
    await renderGroups([
      { id: 'group-2', name: 'Sellers', scriptName: 'Browse', overrideMs: 1500 },
    ])
    expect(container.querySelector<HTMLInputElement>('.transaction-sla-override-input input')?.value).toBe('1.5')
    expect(onValidationChange).toHaveBeenLastCalledWith(null)
  })

  it('edits scenario pass share and per-transaction overrides via expandable group panel', async () => {
    let scenarioRuntime: Record<string, unknown> | undefined
    let groupRuntime: Record<string, unknown> | undefined = undefined

    const renderInline = async () => {
      await act(async () => root.render(
        <TransactionResponseTimeSLASettings
          defaultMs={3000}
          draftScope="test:inline"
          scenarioRuntimeSettings={scenarioRuntime as never}
          onScenarioRuntimeSettingsChange={next => {
            scenarioRuntime = next as unknown as Record<string, unknown>
            void renderInline()
          }}
          onGroupRuntimeSettingsChange={(_, next) => {
            groupRuntime = next as unknown as Record<string, unknown>
            void renderInline()
          }}
          groups={[{
            id: 'g1',
            name: 'Buyers',
            scriptName: 'Checkout',
            emittingTransactionNames: ['Login', 'Checkout'],
            scriptConfig: {
              base_url: '',
              transaction_sla: {
                transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
              },
            },
            runtimeSettings: groupRuntime as never,
          }]}
          onDefaultChange={vi.fn()}
          onGroupOverrideChange={vi.fn()}
        />,
      ))
    }

    await renderInline()
    expect(container.querySelector('[data-testid="sla-group-coverage-0"]')?.textContent).toBe('1 script SLA · 0 overrides')

    // Update scenario-level Must meet (%)
    const scenarioPct = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA must meet (%)"]')!
    await act(async () => {
      scenarioPct.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(scenarioPct, '98')
      scenarioPct.dispatchEvent(new Event('input', { bubbles: true }))
      scenarioPct.blur()
    })
    expect((scenarioRuntime as { override_fields?: string[] } | undefined)?.override_fields).toContain('transaction_sla.default_required_met_pct')
    expect((scenarioRuntime as { transaction_sla?: { default_required_met_pct?: number } } | undefined)?.transaction_sla?.default_required_met_pct).toBe(98)

    // Expand group per-transaction overrides and override Login target only (keeps 99% from script)
    const toggle = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Per-transaction SLAs')!
    await act(async () => toggle.click())
    const loginTarget = container.querySelector<HTMLInputElement>('input[aria-label="Override target (s) for Login"]')!
    await act(async () => {
      loginTarget.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(loginTarget, '0.4')
      loginTarget.dispatchEvent(new Event('input', { bubbles: true }))
      loginTarget.blur()
    })
    expect((groupRuntime as { override_fields?: string[] } | undefined)?.override_fields).toContain('transaction_sla.transactions.Login')
    expect((groupRuntime as { transaction_sla?: { transactions?: Record<string, { threshold_ms?: number }> } } | undefined)?.transaction_sla?.transactions?.Login).toEqual({ threshold_ms: 400 })
    expect(container.querySelector('[data-testid="sla-group-coverage-0"]')?.textContent).toBe('1 script SLA · 1 override')
    const loginRow = container.querySelector('tr[data-sla-override-row="Login"]')!
    expect(loginRow.textContent).toContain('≤ 400 ms · 99%')

    // Invalid scenario Must meet (%) renders visible alert message and reports error to onValidationChange
    const onValidation = vi.fn()
    await act(async () => root.render(
      <TransactionResponseTimeSLASettings
        defaultMs={3000}
        draftScope="test:inline-invalid"
        scenarioRuntimeSettings={scenarioRuntime as never}
        onScenarioRuntimeSettingsChange={vi.fn()}
        onGroupRuntimeSettingsChange={vi.fn()}
        onValidationChange={onValidation}
        groups={[{ id: 'g1', name: 'Buyers', scriptName: 'Checkout' }]}
        onDefaultChange={vi.fn()}
        onGroupOverrideChange={vi.fn()}
      />,
    ))
    const pctInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA must meet (%)"]')!
    await act(async () => {
      pctInput.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(pctInput, '101')
      pctInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const errEl = container.querySelector('[data-testid="sla-default-pct-error"]')
    expect(errEl?.textContent).toContain('100')
    expect(onValidation).toHaveBeenLastCalledWith(errEl?.textContent)
  })

  it('prevents form submission on Enter and propagates per-transaction table validation errors', async () => {
    const onFormSubmit = vi.fn((e: Event) => e.preventDefault())
    const onScenarioChange = vi.fn()
    const onValidation = vi.fn()
    await act(async () => root.render(
      <form onSubmit={e => { e.preventDefault(); onFormSubmit(e.nativeEvent) }}>
        <TransactionResponseTimeSLASettings
          defaultMs={3000}
          draftScope="form:sla"
          onScenarioRuntimeSettingsChange={onScenarioChange}
          onGroupRuntimeSettingsChange={vi.fn()}
          onValidationChange={onValidation}
          groups={[{
            id: 'g1',
            name: 'Buyers',
            scriptName: 'Checkout',
            emittingTransactionNames: ['Login'],
            scriptConfig: { base_url: '', transaction_sla: { transactions: { Login: { threshold_ms: 500 } } } },
          }]}
          onDefaultChange={vi.fn()}
          onGroupOverrideChange={vi.fn()}
        />
      </form>,
    ))

    const pctInput = container.querySelector<HTMLInputElement>('input[aria-label="Default transaction SLA must meet (%)"]')!
    await act(async () => {
      pctInput.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(pctInput, '98')
      pctInput.dispatchEvent(new Event('input', { bubbles: true }))
      pctInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    })
    expect(onFormSubmit).not.toHaveBeenCalled()
    expect(onScenarioChange).toHaveBeenCalledTimes(1)

    const toggle = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Per-transaction SLAs')!
    await act(async () => toggle.click())
    const loginTarget = container.querySelector<HTMLInputElement>('input[aria-label="Override target (s) for Login"]')!
    await act(async () => {
      loginTarget.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(loginTarget, '0')
      loginTarget.dispatchEvent(new Event('input', { bubbles: true }))
    })
    expect(onValidation).toHaveBeenLastCalledWith(expect.stringMatching(/greater than 0|positive|minimum/i))

    // Collapsing the expanded table clears the table validation error
    const hideBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Hide per-transaction SLAs')!
    await act(async () => hideBtn.click())
    expect(onValidation).toHaveBeenLastCalledWith(null)
  })

  it('tracks script default threshold coverage and respects cleared scenario default overrides', async () => {
    await act(async () => root.render(
      <TransactionResponseTimeSLASettings
        defaultMs={undefined}
        groups={[{
          id: 'g1',
          name: 'Buyers',
          scriptName: 'Checkout',
          scriptConfig: { base_url: '', transaction_sla: { default_threshold_ms: 2000 } },
        }]}
        onDefaultChange={vi.fn()}
        onGroupOverrideChange={vi.fn()}
      />,
    ))
    expect(container.querySelector('.transaction-sla-coverage')?.textContent).toBe('1 of 1 groups covered · 0 overrides')
    expect(container.querySelector('.transaction-sla-effective')?.textContent).toBe('Script default 2s')

    await act(async () => root.render(
      <TransactionResponseTimeSLASettings
        defaultMs={undefined}
        scenarioRuntimeSettings={{ override_fields: ['transaction_sla.default_threshold_ms'] } as never}
        onScenarioRuntimeSettingsChange={vi.fn()}
        groups={[{
          id: 'g1',
          name: 'Buyers',
          scriptName: 'Checkout',
          scriptConfig: { base_url: '', transaction_sla: { default_threshold_ms: 2000 } },
        }]}
        onDefaultChange={vi.fn()}
        onGroupOverrideChange={vi.fn()}
      />,
    ))
    expect(container.querySelector('.transaction-sla-coverage')?.textContent).toBe('0 of 1 groups covered · 0 overrides')
    expect(container.querySelector('.transaction-sla-effective')?.textContent).toBe('No SLA')
  })
})
