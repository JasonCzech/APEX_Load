import { useId, useState } from 'react'
import FieldHelpTip from './ux/FieldHelpTip'

export function RuntimeCountLimit({ label, value, onChange, help, catalogPath }: { label: string; value?: number; onChange: (value: number) => void; help: string; catalogPath?: string }) {
  const inputId = useId()
  const [lastCap, setLastCap] = useState(value && value > 0 ? value : 1)
  const noCap = !value
  return (
    <div className="runtime-count-limit" data-catalog-path={catalogPath}>
      <div className="field-label-with-help">
        <label htmlFor={inputId}>{label}</label>
        <FieldHelpTip label={`About ${label}`}>{help}</FieldHelpTip>
      </div>
      <div className="runtime-count-limit-controls">
        <input
          id={inputId}
          aria-label={label}
          className="compact-fit-number"
          type="number"
          min="0"
          step="1"
          disabled={noCap}
          value={noCap ? '' : value}
          placeholder="Unlimited"
          onChange={event => {
            const next = Number(event.target.value)
            if (next > 0) setLastCap(next)
            onChange(next)
          }}
        />
        <label className="checkbox-label">
          <input
            type="checkbox"
            aria-label={`No cap for ${label}`}
            checked={noCap}
            onChange={event => {
              if (value && value > 0) setLastCap(value)
              onChange(event.target.checked ? 0 : lastCap)
            }}
          />
          <span>No cap</span>
        </label>
      </div>
    </div>
  )
}
