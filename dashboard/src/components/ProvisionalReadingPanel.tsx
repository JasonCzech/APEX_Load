import { useId } from 'react'

import type { ProvisionalReading } from '../types/provisionalReading'
import { formatTimeOfDay } from '../utils/dateTime'
import { provisionalReadingKey } from './provisionalReadingModel'
import { formatRcaDuration, rcaMovedVerb, rcaServerText } from './rca/rcaModel'
import './ProvisionalReadingPanel.css'

const serverText = (text: string) => rcaServerText(text, formatTimeOfDay)
// About the level only: a run is judged valid or not from its archive.
const LOAD_CARRIED: Record<string, string> = {
  valid: 'The load generators could carry this level',
  suspect: 'It is in doubt whether this level carried its load',
  invalid: 'This level did not carry its load',
}

const levelText = ({ level }: ProvisionalReading) => `${level.label || 'Load level'}, ${formatTimeOfDay(level.start)} to ${formatTimeOfDay(level.end)}`

function summaryText(reading: ProvisionalReading): string {
  if (reading.state === 'skipped') return 'not read'
  if (reading.changes.length === 0) return 'no change found'
  const changes = reading.changes.length + (reading.more_changes ?? 0)
  return `${changes} ${changes === 1 ? 'change' : 'changes'}`
}

function Reading({ reading }: { reading: ProvisionalReading }) {
  if (reading.state === 'skipped') {
    return <p className="provisional-reading-quiet">Level not read. {reading.skipped_reason}</p>
  }
  return (
    <>
      {reading.validity && (
        <p>
          <strong>{LOAD_CARRIED[reading.validity.verdict] ?? 'It is not known whether the load generators could carry this level'}</strong>
          {reading.validity.reasons.length > 0 && `: ${reading.validity.reasons.map(serverText).join('; ')}`}
        </p>
      )}
      {reading.level.read_from && (
        <p>Only the level since {formatTimeOfDay(reading.level.read_from)} was read: the controller no longer holds its first part, where something may have changed earlier.</p>
      )}
      {reading.changes.length === 0 ? (
        <p>No change was found within this level. That does not mean the run is healthy: a change that came with the load step is not looked for.</p>
      ) : (
        <div>
          <h4>{reading.order_unclear || reading.level.read_from ? 'What moved' : 'What moved first'}</h4>
          {reading.order_unclear && <p>Which of these moved first cannot be told: their start times are too close for how exactly they are known.</p>}
          <ul>
            {reading.changes.map((change, index) => (
              <li key={index}>
                <strong>{change.title}</strong> {rcaMovedVerb(change.direction, change.pattern)} at {formatTimeOfDay(change.onset)}
                {Boolean(change.onset_uncertainty_ms) && ` ± ${formatRcaDuration((change.onset_uncertainty_ms ?? 0) * 1e6)}`} ({change.amount})
                {reading.order_unclear && change.may_be_first && ', may have been first'}
              </li>
            ))}
          </ul>
          {Boolean(reading.more_changes) && <p>{reading.more_changes} more {reading.more_changes === 1 ? 'change is' : 'changes are'} not listed.</p>}
        </div>
      )}
      {reading.possible_explanations.length > 0 && (
        <div>
          <h4>Possible explanations</h4>
          <ul>
            {reading.possible_explanations.map((explanation, index) => (
              <li key={index}>
                <strong>{explanation.title}</strong> · Low confidence
                {explanation.evidence.length > 0 && <span className="provisional-reading-note">Based on {explanation.evidence.map(serverText).join('; ')}</span>}
                {explanation.reasons.map(reason => <span key={reason} className="provisional-reading-note">{serverText(reason)}</span>)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {reading.missing_evidence.length > 0 && (
        <div>
          <h4>Still missing</h4>
          <ul>
            {reading.missing_evidence.map(missing => <li key={missing}>{serverText(missing)}</li>)}
          </ul>
        </div>
      )}
    </>
  )
}

/**
 * What a run in progress showed within each load level that ended. It is a
 * display aid: nothing on the page decides on it, and the analysis of the
 * finished run replaces it.
 */
export default function ProvisionalReadingPanel({ readings, ended }: { readings: readonly ProvisionalReading[]; ended: boolean }) {
  const headingId = useId()
  const [latest, ...earlier] = readings
  if (!latest) return null
  return (
    <section className="command-panel provisional-reading" aria-labelledby={headingId}>
      <div className="provisional-reading-heading">
        <h3 id={headingId}>Load level reading <span className="provisional-reading-pill">Provisional</span></h3>
        <span aria-live="polite">{levelText(latest)}: {summaryText(latest)}</span>
      </div>
      <Reading reading={latest} />
      {earlier.length > 0 && (
        <details>
          <summary>Earlier levels ({earlier.length})</summary>
          {earlier.map(reading => (
            <section key={provisionalReadingKey(reading)} aria-label={levelText(reading)}>
              <h4>{levelText(reading)}: {summaryText(reading)}</h4>
              <Reading reading={reading} />
            </section>
          ))}
        </details>
      )}
      <p className="provisional-reading-quiet">
        {ended
          ? 'The run has ended. If the whole run is analyzed, that analysis replaces this when it completes. A project that does not analyze its runs automatically needs someone to request it.'
          : 'An early look at each load level as it ends. It does not affect SLAs, stop rules or results.'}
      </p>
    </section>
  )
}
