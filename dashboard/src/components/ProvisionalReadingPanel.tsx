import { useId } from 'react'

import type { ProvisionalReading } from '../types/provisionalReading'
import { formatTimeOfDay } from '../utils/dateTime'
import { provisionalReadingKey } from './provisionalReadingModel'
import { rcaServerText } from './rca/rcaModel'
import './ProvisionalReadingPanel.css'

const serverText = (text: string) => rcaServerText(text, formatTimeOfDay)
// About the level only: a run is judged valid or not from its archive.
const LOAD_CARRIED: Record<string, string> = {
  valid: 'The load generators could carry this level',
  suspect: 'It is in doubt whether this level carried its load',
  invalid: 'This level did not carry its load',
}
const MOVED: Record<string, string> = { increase: 'rose', decrease: 'fell' }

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
      {reading.changes.length === 0 ? (
        <p>No change was found within this level. That does not mean the run is healthy.</p>
      ) : (
        <div>
          <h4>What moved first</h4>
          <ol>
            {reading.changes.map((change, index) => (
              <li key={index}>
                <strong>{change.title}</strong> {MOVED[change.direction] ?? 'changed'} at {formatTimeOfDay(change.onset)} ({change.amount})
              </li>
            ))}
          </ol>
          {Boolean(reading.more_changes) && <p>{reading.more_changes} more moved later.</p>}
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
          ? 'The run has ended. The full analysis replaces this when it completes.'
          : 'An early look at each load level as it ends. It does not affect SLAs, stop rules or results.'}
      </p>
    </section>
  )
}
