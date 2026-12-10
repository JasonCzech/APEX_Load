import { useState } from 'react'

import type { RedactionRule } from '../../types/runtimeSettings'
import { useRuntimeCompanionRail } from '../runtime-settings/RuntimeCompanionRailContext'

export interface RedactionRulesOverrideEditorProps {
  /** The rules this layer runs with, and whether the layers below set any. */
  effective: readonly RedactionRule[]
  inheritsRules: boolean
  /**
   * Writes this layer's whole list (redaction_rules is one override path).
   * An empty list over inherited rules is an explicit clear; with nothing
   * inherited, `onReset` returns the path to inherited instead.
   */
  onRules: (rules: RedactionRule[]) => void
  onReset: () => void
  /** Suppresses the duplicate inline caption when rendered inside a subsection that already has a Redaction rules heading. */
  hideHeadingLabel?: boolean
}

/**
 * Why a rule cannot run: the engine refuses an empty pattern (pkg/engine
 * NewRedactionConfig). The RE2 syntax itself is checked by the server, since
 * a browser regular expression accepts and refuses different patterns.
 */
function patternIssue(pattern: string): string | undefined {
  return pattern.trim() ? undefined : 'Enter a pattern.'
}

/**
 * The scenario and group redaction rules: each pattern's matches in run
 * evidence are replaced, on top of the project's rules. A layer's list
 * replaces the list a lower layer sets, so an edit writes the whole list.
 */
export default function RedactionRulesOverrideEditor({ effective, inheritsRules, onRules, onReset, hideHeadingLabel = false }: RedactionRulesOverrideEditorProps) {
  const companionRail = useRuntimeCompanionRail()
  const [name, setName] = useState('')
  const [pattern, setPattern] = useState('')
  const [replacement, setReplacement] = useState('')
  // The rows on screen: a rule whose pattern was cleared stays here with its
  // error, but only the rules that can run are written to the layer.
  const effectiveKey = JSON.stringify(effective)
  const [rows, setRows] = useState<RedactionRule[]>(() => effective.map(rule => ({ ...rule })))
  const [syncedKey, setSyncedKey] = useState(effectiveKey)
  if (effectiveKey !== syncedKey) {
    // The list changed outside this editor (a reset, another group): show it.
    setSyncedKey(effectiveKey)
    setRows(effective.map(rule => ({ ...rule })))
  }
  const write = (next: RedactionRule[]) => {
    setRows(next)
    const runnable = next.filter(rule => !patternIssue(rule.pattern ?? ''))
    const runnableKey = JSON.stringify(runnable)
    setSyncedKey(runnableKey)
    if (runnableKey === effectiveKey) return
    if (runnable.length === 0 && !inheritsRules) onReset()
    else onRules(runnable)
  }
  const patch = (index: number, next: Partial<RedactionRule>) => write(rows.map((rule, position) => {
    if (position !== index) return { ...rule }
    const merged: RedactionRule = { ...rule, ...next }
    if (!merged.name) delete merged.name
    if (!merged.replacement) delete merged.replacement
    return merged
  }))
  return (
    <div className="runtime-override-kv-table" role="group" aria-label="Redaction rules" data-testid="redaction-rules-editor">
      {!hideHeadingLabel && <span>Redaction rules</span>}
      {!companionRail && <p className="form-hint">Each pattern is a regular expression (RE2 syntax). Its matches in run evidence are replaced with the rule's replacement, or [REDACTED] when it has none. These rules apply on top of the project's redaction rules.</p>}
      {rows.length === 0 && <p className="form-hint">{inheritsRules ? 'No rules (overrides inherited).' : 'No rules.'}</p>}
      {rows.map((rule, index) => {
        const issue = patternIssue(rule.pattern ?? '')
        return (
          <div key={index} className="runtime-override-kv-row" data-testid="redaction-rule-row">
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} name`} placeholder="Name (optional)" value={rule.name ?? ''} onChange={event => patch(index, { name: event.target.value })} />
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} pattern`} aria-invalid={issue ? true : undefined} placeholder="Pattern" value={rule.pattern ?? ''} onChange={event => patch(index, { pattern: event.target.value })} />
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} replacement`} placeholder="[REDACTED]" value={rule.replacement ?? ''} onChange={event => patch(index, { replacement: event.target.value })} />
            <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove redaction rule ${index + 1}`} onClick={() => write(rows.filter((_, position) => position !== index))}>Remove</button>
            {issue && <p className="form-error" role="alert">{issue}</p>}
          </div>
        )
      })}
      <div className="runtime-override-kv-row">
        <input className="settings-input" aria-label="New redaction rule name" placeholder="Name (optional)" value={name} onChange={event => setName(event.target.value)} />
        <input className="settings-input" aria-label="New redaction rule pattern" placeholder="Pattern" value={pattern} onChange={event => setPattern(event.target.value)} />
        <input className="settings-input" aria-label="New redaction rule replacement" placeholder="[REDACTED]" value={replacement} onChange={event => setReplacement(event.target.value)} />
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          disabled={!pattern.trim()}
          onClick={() => {
            const rule: RedactionRule = { pattern }
            if (name.trim()) rule.name = name.trim()
            if (replacement) rule.replacement = replacement
            write([...rows.map(existing => ({ ...existing })), rule])
            setName('')
            setPattern('')
            setReplacement('')
          }}
        >
          Add rule
        </button>
      </div>
    </div>
  )
}
