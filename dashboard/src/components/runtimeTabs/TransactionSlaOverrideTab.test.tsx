// @vitest-environment jsdom

import { act } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { setOverrideField } from '../runtimeSettingsModel'
import TransactionSlaOverrideTab, { TransactionSlaOverrideTable } from './TransactionSlaOverrideTab'
import { changeValue, createTabHarness, overrideTabContext } from './overrideTabTestHarness'

describe('TransactionSlaOverrideTab', () => {
  const harness = createTabHarness()

  beforeEach(() => harness.setup())
  afterEach(() => harness.teardown())

  it('renders script SLAs, edits defaults and per-transaction overrides preserving partial paths, and resets', () => {
    const { ctx, resetPaths } = overrideTabContext(undefined)
    const onSaveTransaction = vi.fn()
    const onResetTransaction = vi.fn()
    const onSetDefaultThresholdMs = vi.fn()
    const onSetDefaultRequiredMetPct = vi.fn()

    harness.render(
      <TransactionSlaOverrideTab
        ctx={ctx}
        draftScope="proj:0:script-1"
        scriptConfig={{
          base_url: '',
          transaction_sla: {
            default_threshold_ms: 2000,
            default_required_met_pct: 95,
            transactions: {
              Login: { threshold_ms: 500, required_met_pct: 99 },
            },
          },
        }}
        emittingTransactionNames={['Login', 'Browse']}
        onSaveTransaction={onSaveTransaction}
        onResetTransaction={onResetTransaction}
        onSetDefaultThresholdMs={onSetDefaultThresholdMs}
        onSetDefaultRequiredMetPct={onSetDefaultRequiredMetPct}
      />,
    )

    const loginRow = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!
    expect(loginRow.textContent).toContain('≤ 500 ms')
    expect(loginRow.textContent).toContain('99%')
    expect(loginRow.textContent).toContain('Script value')

    const browseRow = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Browse"]')!
    expect(browseRow.textContent).toContain('Inherits script default (2 s)')
    expect(browseRow.textContent).toContain('≤ 2 s · 95%')

    const thresholdInput = loginRow.querySelector<HTMLInputElement>('input[aria-label="Override target (s) for Login"]')!
    act(() => {
      thresholdInput.focus()
      changeValue(thresholdInput, '0.4')
      thresholdInput.blur()
    })
    expect(onSaveTransaction).toHaveBeenCalledWith('Login', { threshold_ms: 400 }, undefined)

    const defaultThreshold = harness.container.querySelector<HTMLInputElement>(
      'input[aria-label="Default transaction response-time SLA (seconds)"]',
    )!
    act(() => {
      defaultThreshold.focus()
      changeValue(defaultThreshold, '1.5')
      defaultThreshold.blur()
    })
    expect(onSetDefaultThresholdMs).toHaveBeenCalledWith(1500)

    const excludeBrowse = browseRow.querySelector<HTMLInputElement>('input[aria-label="Exclude Browse from SLA"]')!
    act(() => {
      excludeBrowse.click()
    })
    expect(onSaveTransaction).toHaveBeenCalledWith('Browse', { disabled: true }, undefined)

    // With an active group override on Login, Reset invokes onResetTransaction.
    const rowWithOverride = setOverrideField(undefined, 'transaction_sla.transactions.Login', { threshold_ms: 400 })
    const { ctx: overriddenCtx } = overrideTabContext(rowWithOverride)
    harness.render(
      <TransactionSlaOverrideTab
        ctx={overriddenCtx}
        draftScope="proj:0:script-1"
        scriptConfig={{
          base_url: '',
          transaction_sla: {
            transactions: { Login: { threshold_ms: 500, required_met_pct: 99 } },
          },
        }}
        emittingTransactionNames={['Login', 'Browse']}
        groupRow={rowWithOverride}
        onSaveTransaction={onSaveTransaction}
        onResetTransaction={onResetTransaction}
        onSetDefaultThresholdMs={onSetDefaultThresholdMs}
        onSetDefaultRequiredMetPct={onSetDefaultRequiredMetPct}
      />,
    )
    const updatedLoginRow = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!
    expect(updatedLoginRow.textContent).toContain('≤ 400 ms · 99%')
    expect(updatedLoginRow.textContent).toContain('Group override')

    const resetBtn = updatedLoginRow.querySelector<HTMLButtonElement>('button[aria-label="Reset Login SLA override"]')!
    expect(resetBtn.disabled).toBe(false)
    act(() => resetBtn.click())
    expect(onResetTransaction).toHaveBeenCalledWith('Login', 'Login')
    expect(resetPaths).not.toHaveBeenCalled()
  })

  it('flags non-emitting transaction names and supports multi-group usage counts and free-typed additions', () => {
    const onSave = vi.fn()
    const row = setOverrideField(undefined, 'transaction_sla.transactions.GhostStep', { threshold_ms: 750 })
    harness.render(
      <TransactionSlaOverrideTable
        draftScope="proj:0:script-1"
        layerRow={row}
        scriptConfig={{}}
        emittingTransactionNames={['Login']}
        onSaveTransaction={onSave}
        onResetTransaction={vi.fn()}
      />,
    )
    const ghostRow = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="GhostStep"]')!
    expect(ghostRow.textContent).toContain('Not in script')

    // Multi-group scenario-defaults mode computes "Used by N of M groups" and adds custom rows.
    harness.render(
      <TransactionSlaOverrideTable
        draftScope="scenario-defaults"
        editingScenarioRow
        memberGroups={[
          { emittingTransactionNames: ['Login', 'Checkout'], scriptConfig: { base_url: '' } },
          { emittingTransactionNames: ['Login'], scriptConfig: { base_url: '' } },
        ]}
        onSaveTransaction={onSave}
        onResetTransaction={vi.fn()}
      />,
    )
    const loginMulti = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Login"]')!
    expect(loginMulti.textContent).toContain('Used by 2 of 2 groups')
    const checkoutMulti = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Checkout"]')!
    expect(checkoutMulti.textContent).toContain('Used by 1 of 2 groups')

    const addInput = harness.container.querySelector<HTMLInputElement>('input[aria-label="Add transaction override"]')!
    changeValue(addInput, 'Checkout||Pay')
    const addButton = Array.from(harness.container.querySelectorAll('button')).find(b => b.textContent === 'Add transaction override')!
    act(() => addButton.click())

    const addedRow = harness.container.querySelector<HTMLTableRowElement>('tr[data-sla-override-row="Checkout||Pay"]')!
    expect(addedRow).not.toBeNull()
    expect(addedRow.textContent).toContain('Used by 0 of 2 groups')

    // Switching draftScope clears pending added rows and any validation error.
    harness.render(
      <TransactionSlaOverrideTable
        draftScope="proj:1:script-2"
        scriptConfig={{
          transaction_sla: {
            transactions: { Search: { threshold_ms: 600 } },
          },
        }}
        onSaveTransaction={onSave}
        onResetTransaction={vi.fn()}
      />,
    )
    expect(harness.container.querySelector('tr[data-sla-override-row="Checkout||Pay"]')).toBeNull()
    expect(harness.container.querySelector('tr[data-sla-override-row="Search"]')?.textContent).not.toContain('Not in script')
  })
})
