import { useState } from 'react'

import type { ScenarioFormState } from '../types/scenarioAuthoring'
import SettingsConfirmDialog from './SettingsConfirmDialog'

// A stored runtime row the server cannot use reads as no runtime settings, and
// a save that sends no row for it keeps it as stored, so the scenario cannot
// run. This offers the documented repair: discard the row, which the save
// sends as an explicit empty row that replaces it.

type RowTarget = { kind: 'scenario' } | { kind: 'group'; index: number }

function rowLabel(form: ScenarioFormState, target: RowTarget) {
  if (target.kind === 'scenario') return 'the scenario-wide runtime defaults'
  const name = form.groups[target.index]?.name.trim()
  return name ? `group "${name}"` : `group ${target.index + 1}`
}

function withDiscard(form: ScenarioFormState, target: RowTarget, discard: boolean): ScenarioFormState {
  if (target.kind === 'scenario') return { ...form, discard_stored_runtime: discard || undefined }
  return { ...form, groups: form.groups.map((group, index) => index === target.index ? { ...group, discardStoredRuntime: discard || undefined } : group) }
}

export interface ScenarioRuntimeRepairNoticeProps {
  form: ScenarioFormState
  onFormChange: (next: ScenarioFormState) => void
  disabled?: boolean
}

export default function ScenarioRuntimeRepairNotice({ form, onFormChange, disabled = false }: ScenarioRuntimeRepairNoticeProps) {
  const [confirming, setConfirming] = useState<RowTarget | null>(null)
  const rows: Array<{ target: RowTarget; issue: string; discarded: boolean }> = []
  if (form.stored_runtime_issue) rows.push({ target: { kind: 'scenario' }, issue: form.stored_runtime_issue, discarded: Boolean(form.discard_stored_runtime) })
  form.groups.forEach((group, index) => {
    if (group.storedRuntimeIssue) rows.push({ target: { kind: 'group', index }, issue: group.storedRuntimeIssue, discarded: Boolean(group.discardStoredRuntime) })
  })
  if (rows.length === 0) return null
  const key = (target: RowTarget) => target.kind === 'scenario' ? 'scenario' : `group-${target.index}`
  return (
    <div className="scenario-source-pending" role="status" data-testid="scenario-runtime-repair">
      <strong>Runtime settings need repair</strong>
      <p>This controller cannot use the stored runtime settings below, so the scenario cannot run. Saving keeps them as stored until you discard them or save new runtime settings for that row.</p>
      {rows.map(({ target, issue, discarded }) => (
        <p key={key(target)} data-testid={`scenario-runtime-repair-${key(target)}`}>
          <span>{rowLabel(form, target)}: {issue}</span>{' '}
          {discarded
            ? <><em>Discarded when you save.</em>{' '}<button type="button" className="btn btn-sm btn-secondary" disabled={disabled} onClick={() => onFormChange(withDiscard(form, target, false))}>Keep stored runtime settings</button></>
            : <button type="button" className="btn btn-sm btn-secondary" disabled={disabled} onClick={() => setConfirming(target)}>Discard stored runtime settings</button>}
        </p>
      ))}
      <SettingsConfirmDialog
        open={confirming !== null}
        title="Discard stored runtime settings"
        confirmLabel="Discard stored runtime settings"
        onCancel={() => setConfirming(null)}
        onConfirm={() => {
          if (confirming) onFormChange(withDiscard(form, confirming, true))
          setConfirming(null)
        }}
      >
        {confirming && <>
          <p>Discard the stored runtime settings of {rowLabel(form, confirming)}?</p>
          <p>When you save, that row is replaced by an empty one: every value it holds is removed, including any this controller cannot read. The runtime settings it inherits apply until you set new ones.</p>
        </>}
      </SettingsConfirmDialog>
    </div>
  )
}
