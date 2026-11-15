import { useState } from 'react'

import type { RedactionRule } from '../../types/runtimeSettings'

export interface RedactionRulesOverrideEditorProps {
  /** This layer's rules, or undefined while it inherits. */
  rules: readonly RedactionRule[] | undefined
  /** How many rules the layers below supply (this layer's list replaces them). */
  inheritedCount: number
  /** undefined returns the list to inherited. */
  onChange: (next: RedactionRule[] | undefined) => void
}

/** Why a pattern cannot be saved, or '' when it compiles. */
function patternIssue(pattern: string): string {
  if (pattern.trim() === '') return 'Enter a pattern.'
  try {
    new RegExp(pattern)
    return ''
  } catch {
    return 'Enter a valid regular expression.'
  }
}

/**
 * The run's redaction rules on this layer: each rule replaces text matching
 * its pattern in run evidence. A layer's list replaces the list the layers
 * below supply; the project's own rules always apply as well. Removing the
 * last rule returns the list to inherited.
 */
export default function RedactionRulesOverrideEditor({ rules, inheritedCount, onChange }: RedactionRulesOverrideEditorProps) {
  const [newName, setNewName] = useState('')
  const [newPattern, setNewPattern] = useState('')
  const [newReplacement, setNewReplacement] = useState('')
  const own = rules ?? []
  const write = (next: RedactionRule[]) => onChange(next.length > 0 ? next : undefined)
  const update = (index: number, patch: Partial<RedactionRule>) => {
    write(own.map((rule, ruleIndex) => {
      if (ruleIndex !== index) return { ...rule }
      const next: RedactionRule = { ...rule, ...patch }
      if (!next.name) delete next.name
      if (!next.replacement) delete next.replacement
      return next
    }))
  }
  const newIssue = newPattern === '' ? '' : patternIssue(newPattern)
  return (
    <div className="runtime-override-kv-table" role="group" aria-label="Redaction rules" data-override-path="redaction_rules">
      <span>Redaction rules</span>
      <p className="form-hint">
        {rules === undefined
          ? inheritedCount > 0
            ? `Inherits ${inheritedCount} ${inheritedCount === 1 ? 'rule' : 'rules'} from the layers below. Adding a rule here replaces them for this layer.`
            : 'No rules on this layer. The project redaction rules always apply.'
          : 'This list replaces the rules of the layers below. The project redaction rules always apply.'}
      </p>
      {own.map((rule, index) => {
        const issue = patternIssue(rule.pattern)
        return (
          <div key={index} className="runtime-override-kv-row">
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} name`} placeholder="Name (optional)" value={rule.name ?? ''} onChange={event => update(index, { name: event.target.value })} />
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} pattern`} aria-invalid={issue ? true : undefined} placeholder="Pattern (regular expression)" value={rule.pattern} onChange={event => update(index, { pattern: event.target.value })} />
            <input className="settings-input" aria-label={`Redaction rule ${index + 1} replacement`} placeholder="Replacement (default [REDACTED])" value={rule.replacement ?? ''} onChange={event => update(index, { replacement: event.target.value })} />
            <button type="button" className="btn btn-sm btn-ghost" aria-label={`Remove redaction rule ${index + 1}`} onClick={() => write(own.filter((_, ruleIndex) => ruleIndex !== index))}>
              Remove
            </button>
            {issue && <small className="form-error" role="alert">{issue}</small>}
          </div>
        )
      })}
      <div className="runtime-override-kv-row">
        <input className="settings-input" aria-label="New redaction rule name" placeholder="Name (optional)" value={newName} onChange={event => setNewName(event.target.value)} />
        <input className="settings-input" aria-label="New redaction rule pattern" aria-invalid={newIssue ? true : undefined} placeholder="Pattern (regular expression)" value={newPattern} onChange={event => setNewPattern(event.target.value)} />
        <input className="settings-input" aria-label="New redaction rule replacement" placeholder="Replacement (default [REDACTED])" value={newReplacement} onChange={event => setNewReplacement(event.target.value)} />
        <button
          type="button"
          className="btn btn-sm btn-secondary"
          disabled={patternIssue(newPattern) !== ''}
          onClick={() => {
            const rule: RedactionRule = { pattern: newPattern }
            if (newName.trim()) rule.name = newName.trim()
            if (newReplacement) rule.replacement = newReplacement
            write([...own.map(existing => ({ ...existing })), rule])
            setNewName('')
            setNewPattern('')
            setNewReplacement('')
          }}
        >
          Add rule
        </button>
        {newIssue && <small className="form-error" role="alert">{newIssue}</small>}
      </div>
    </div>
  )
}
