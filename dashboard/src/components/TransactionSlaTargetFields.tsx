import {
  useEffect,
  useId,
  useRef,
  useState,
  type InputHTMLAttributes,
} from 'react'

import {
  BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT,
  formatTransactionSlaSecondsInput,
  parseTransactionSlaRequiredMetPct,
  parseTransactionSlaThresholdSeconds,
} from './scriptTransactionSlaModel'

type DecimalInputProps = Omit<
  InputHTMLAttributes<HTMLInputElement>,
  'defaultValue' | 'onChange' | 'type' | 'value'
> & {
  /** Committed numeric string (re-synced when not focused or when draftScope changes). */
  value: string
  /** Resource/row key; switching scope discards any un-blurred local text. */
  draftScope?: string | number
  onCommit: (rawValue: string) => void
  onDraftValidityChange?: (error: string) => void
  validateRaw: (rawValue: string) => { valid: true } | { valid: false; error: string }
}

/**
 * Decimal numeric input backed by a string draft so intermediate keystrokes
 * (such as "1.", "1.0", or "0.05") are never stripped or overwritten mid-edit,
 * committing cleanly on blur or Enter.
 */
export function TransactionSlaDecimalInput({
  value,
  draftScope,
  onCommit,
  onDraftValidityChange,
  validateRaw,
  onFocus,
  onBlur,
  onKeyDown,
  ...rest
}: DecimalInputProps) {
  const [draft, setDraft] = useState(value)
  const editingRef = useRef(false)
  const dirtyRef = useRef(false)
  const prevScopeRef = useRef(draftScope)
  const prevDisabledRef = useRef(rest.disabled)

  useEffect(() => {
    const scopeChanged = prevScopeRef.current !== draftScope
    const disabledChanged = prevDisabledRef.current !== rest.disabled
    prevScopeRef.current = draftScope
    prevDisabledRef.current = rest.disabled
    if (!editingRef.current || scopeChanged || disabledChanged) {
      setDraft(value)
      dirtyRef.current = false
      onDraftValidityChange?.('')
    }
  }, [draftScope, onDraftValidityChange, rest.disabled, value])

  const validation = validateRaw(draft)
  const error = validation.valid ? '' : validation.error

  const tryCommit = (candidate: string) => {
    const result = validateRaw(candidate)
    if (!result.valid) {
      onDraftValidityChange?.(result.error)
      return false
    }
    onDraftValidityChange?.('')
    if (dirtyRef.current || candidate !== value) {
      onCommit(candidate)
      dirtyRef.current = false
    }
    return true
  }

  return (
    <input
      {...rest}
      type="text"
      inputMode="decimal"
      value={draft}
      aria-invalid={Boolean(error)}
      onFocus={event => {
        editingRef.current = true
        onFocus?.(event)
      }}
      onChange={event => {
        const next = event.target.value
        setDraft(next)
        dirtyRef.current = true
        const nextCheck = validateRaw(next)
        onDraftValidityChange?.(nextCheck.valid ? '' : nextCheck.error)
      }}
      onKeyDown={event => {
        if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
          event.preventDefault()
          tryCommit(draft)
          onKeyDown?.(event)
          return
        }
        onKeyDown?.(event)
      }}
      onBlur={event => {
        editingRef.current = false
        if (dirtyRef.current) {
          const check = validateRaw(draft)
          if (check.valid) {
            onCommit(draft)
            dirtyRef.current = false
          } else {
            onDraftValidityChange?.(check.error)
          }
        }
        onBlur?.(event)
      }}
    />
  )
}

export interface TransactionSlaTargetFieldsProps {
  thresholdInput: string
  requiredPctInput: string
  excluded: boolean
  hasDefault: boolean
  defaultThresholdMs?: number
  defaultRequiredMetPct?: number
  nonEmitting?: boolean
  disabledReason?: string
  showProblem?: boolean
  onThresholdChange: (next: string) => void
  onRequiredPctChange: (next: string) => void
  onExcludedChange: (next: boolean) => void
  gridClassName?: string
  excludeClassName?: string
}

/**
 * Shared Response-time SLA (s), Must meet (%), conditional Exclude checkbox,
 * and inline error/disabled messaging reused across TransactionNameDialog and
 * outline inspector cards.
 */
export function TransactionSlaTargetFields({
  thresholdInput,
  requiredPctInput,
  excluded,
  hasDefault,
  defaultThresholdMs,
  defaultRequiredMetPct,
  nonEmitting = false,
  disabledReason,
  showProblem = true,
  onThresholdChange,
  onRequiredPctChange,
  onExcludedChange,
  gridClassName = 'outline-measure-sla-grid',
  excludeClassName = 'outline-measure-sla-exclude',
}: TransactionSlaTargetFieldsProps) {
  const id = useId()
  const slaInputsDisabled = nonEmitting || (hasDefault && excluded)
  const parsedThreshold = parseTransactionSlaThresholdSeconds(thresholdInput)
  const parsedPct = parseTransactionSlaRequiredMetPct(requiredPctInput)
  const problem = !slaInputsDisabled
    ? (!parsedThreshold.valid ? parsedThreshold.error : !parsedPct.valid ? parsedPct.error : '')
    : ''
  const visibleProblem = showProblem ? problem : ''
  const defaultPlaceholderThreshold = hasDefault && defaultThresholdMs
    ? `Inherit default (${formatTransactionSlaSecondsInput(defaultThresholdMs)} s)`
    : 'None'
  const defaultPlaceholderPct = String(defaultRequiredMetPct ?? BUILTIN_TRANSACTION_SLA_REQUIRED_MET_PCT)

  return (
    <>
      <div className={gridClassName}>
        <label className="txn-name-field">
          <span>Response-time SLA (s)</span>
          <input
            type="text"
            inputMode="decimal"
            value={thresholdInput}
            disabled={slaInputsDisabled}
            placeholder={defaultPlaceholderThreshold}
            aria-invalid={!slaInputsDisabled && !parsedThreshold.valid}
            aria-describedby={visibleProblem && !parsedThreshold.valid ? `${id}-sla-problem` : undefined}
            onChange={event => onThresholdChange(event.target.value)}
          />
        </label>
        <label className="txn-name-field">
          <span>Must meet (%)</span>
          <input
            type="text"
            inputMode="decimal"
            value={requiredPctInput}
            disabled={slaInputsDisabled}
            placeholder={defaultPlaceholderPct}
            aria-invalid={!slaInputsDisabled && parsedThreshold.valid && !parsedPct.valid}
            aria-describedby={visibleProblem && parsedThreshold.valid && !parsedPct.valid ? `${id}-sla-problem` : undefined}
            onChange={event => onRequiredPctChange(event.target.value)}
          />
        </label>
      </div>
      {hasDefault && !nonEmitting && (
        <label className={excludeClassName}>
          <input
            type="checkbox"
            checked={excluded}
            onChange={event => onExcludedChange(event.target.checked)}
          />
          <span>Exclude from default SLA</span>
        </label>
      )}
      {nonEmitting && disabledReason && (
        <small className="txn-name-summary" data-testid="txn-name-sla-disabled-reason">
          {disabledReason}
        </small>
      )}
      {visibleProblem && (
        <small id={`${id}-sla-problem`} className="txn-name-problem" role="alert">
          {visibleProblem}
        </small>
      )}
    </>
  )
}
