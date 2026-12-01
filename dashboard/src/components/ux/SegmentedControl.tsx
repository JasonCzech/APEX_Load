import { type ReactNode } from 'react'

export interface SegmentedOption<T extends string = string> {
  value: T
  label: ReactNode
  badge?: string | number
  disabled?: boolean
  title?: string
}

export interface SegmentedControlProps<T extends string = string> {
  ariaLabel: string
  value: T
  options: readonly SegmentedOption<T>[]
  onChange: (value: T) => void
  className?: string
  itemClassName?: string
}

/** Shared mode/view toggle built on `.ux-segmented-control` / `.ux-segmented-item`. */
export default function SegmentedControl<T extends string = string>({
  ariaLabel,
  value,
  options,
  onChange,
  className = '',
  itemClassName = '',
}: SegmentedControlProps<T>) {
  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className={`ux-segmented-control${className ? ` ${className}` : ''}`}
    >
      {options.map(option => {
        const selected = option.value === value
        return (
          <button
            key={option.value}
            type="button"
            className={`ux-segmented-item${selected ? ' active' : ''}${itemClassName ? ` ${itemClassName}` : ''}`}
            aria-pressed={selected}
            disabled={option.disabled}
            title={option.title}
            onClick={() => {
              if (!selected && !option.disabled) onChange(option.value)
            }}
          >
            <span>{option.label}</span>
            {option.badge !== undefined && option.badge !== '' && (
              <span className="ux-segmented-badge">{option.badge}</span>
            )}
          </button>
        )
      })}
    </div>
  )
}
