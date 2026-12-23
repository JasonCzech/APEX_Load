import { useEffect, useId, useRef, useState } from 'react'
import { MAX_METRIC_SLA_DIMENSIONS } from './metricSlaModel'

interface Props {
  /** Complete pairs only; rows still being typed stay inside the component. */
  value: Record<string, string> | undefined
  onChange: (value: Record<string, string> | undefined) => void
  /** Filter names the chosen source or catalogue declares; free text when empty. */
  knownKeys?: readonly string[]
  /** Names the SLA in each control's accessible name ("Metric SLA 2"). */
  name: string
  disabled?: boolean
  /** The longest value of a filter by its name; 128 when not given. */
  valueLimit?: (key: string) => number
}

/**
 * Key/value filter rows for a metric SLA ("host = web-1"). An SLA with filters
 * judges only the series that carry every one of them.
 */
// A pair is written once it has a name and a value. A stored pair with an empty value is kept as it is
// (the server accepts one), so editing another filter never drops it.
const completePairs = (rows: ReadonlyArray<readonly [string, string]>, stored: Record<string, string> | undefined) => rows.filter(([key, text]) => key.trim() !== '' && (text !== '' || stored?.[key] === ''))
const serialize = (value: Record<string, string> | undefined) => JSON.stringify(Object.entries(value ?? {}))

export default function MetricSlaDimensionFields({ value, onChange, knownKeys = [], name, disabled = false, valueLimit = () => 128 }: Props) {
  const listId = useId()
  // Rows being typed (a name without a value yet) live here; only complete pairs are written to the SLA.
  const [pairs, setPairs] = useState<Array<[string, string]>>(() => Object.entries(value ?? {}))
  const written = useRef(serialize(value))
  useEffect(() => {
    // The SLA changed from outside (a reset, another row removed): show what it holds now.
    if (serialize(value) !== written.current) {
      written.current = serialize(value)
      setPairs(Object.entries(value ?? {}))
    }
  }, [value])
  const commit = (next: Array<[string, string]>) => {
    setPairs(next)
    const complete = completePairs(next, value)
    const result = complete.length ? Object.fromEntries(complete.map(([key, text]) => [key.trim(), text])) : undefined
    if (serialize(result) !== written.current) {
      written.current = serialize(result)
      onChange(result)
    }
  }
  const update = (index: number, key: string, text: string) => commit(pairs.map((pair, i): [string, string] => (i === index ? [key, text] : pair)))
  const add = () => commit([...pairs, ['', '']])
  // Two rows with one name would save as one filter: say so instead of dropping one silently.
  const names = pairs.map(([key]) => key.trim()).filter(Boolean)
  const duplicate = names.find((key, index) => names.indexOf(key) !== index)
  return (
    <div className="metric-sla-dimensions">
      <span className="metric-sla-field-label">Filters</span>
      {pairs.length === 0 && <p className="setting-desc">No filters: every series of the metric is judged.</p>}
      {knownKeys.length > 0 && <datalist id={listId}>{knownKeys.map(key => <option key={key} value={key}>{key}</option>)}</datalist>}
      {pairs.map(([key, text], index) => (
        <div className="metric-sla-dimension-row" key={index}>
          <input
            className="settings-input"
            aria-label={`${name} filter ${index + 1} name`}
            list={knownKeys.length > 0 ? listId : undefined}
            value={key}
            disabled={disabled}
            maxLength={128}
            onChange={event => update(index, event.target.value, text)}
          />
          <span aria-hidden="true">=</span>
          <input
            className="settings-input"
            aria-label={`${name} filter ${index + 1} value`}
            value={text}
            disabled={disabled}
            maxLength={valueLimit(key)}
            onChange={event => update(index, key, event.target.value)}
          />
          <button type="button" className="btn btn-ghost btn-sm" disabled={disabled} aria-label={`Remove ${name.toLowerCase()} filter ${index + 1}`} onClick={() => commit(pairs.filter((_, i) => i !== index))}>Remove</button>
        </div>
      ))}
      {duplicate && <span role="alert" className="field-error">{name}: the filter name {duplicate} is used twice; only the last one is kept.</span>}
      <button type="button" className="btn btn-secondary btn-sm" disabled={disabled || pairs.length >= MAX_METRIC_SLA_DIMENSIONS} onClick={add}>Add filter</button>
    </div>
  )
}
