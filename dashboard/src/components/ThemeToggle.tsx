import { useId, useRef, useState, type KeyboardEvent } from 'react'
import { THEME_OPTIONS, type DashboardThemePreference } from '../hooks/useDashboardTheme'

interface ThemeToggleProps {
  theme: DashboardThemePreference
  onThemeChange: (theme: DashboardThemePreference) => void
}

const THEME_SWATCHES: Record<DashboardThemePreference, readonly [string, string]> = {
  system: ['#ffffff', '#0b0c10'],
  dark: ['#0b0c10', '#8b5cf6'],
  light: ['#ffffff', '#00388f'],
  'solarized-dark': ['#002b36', '#67b7e1'],
  'solarized-light': ['#fdf6e3', '#536100'],
  'monokai-dimmed': ['#272822', '#ff6188'],
}

const KEY_STEP: Record<string, number> = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }

export default function ThemeToggle({ theme, onThemeChange }: ThemeToggleProps) {
  const baseId = useId().replace(/:/g, '')
  const buttonRefs = useRef<Array<HTMLButtonElement | null>>([])
  const [activeTooltip, setActiveTooltip] = useState<DashboardThemePreference | null>(null)
  const activeIndex = THEME_OPTIONS.findIndex(option => option.value === theme)

  const selectByIndex = (nextIndex: number) => {
    const nextOption = THEME_OPTIONS[nextIndex]
    if (!nextOption) return
    onThemeChange(nextOption.value)
    setActiveTooltip(nextOption.value)
    buttonRefs.current[nextIndex]?.focus()
  }

  const handleKeyDown = (index: number, event: KeyboardEvent<HTMLButtonElement>) => {
    const count = THEME_OPTIONS.length
    const step = KEY_STEP[event.key]
    if (step !== undefined) {
      event.preventDefault()
      selectByIndex((index + step + count) % count)
    } else if (event.key === 'Home') {
      event.preventDefault()
      selectByIndex(0)
    } else if (event.key === 'End') {
      event.preventDefault()
      selectByIndex(count - 1)
    } else if (event.key === 'Escape') {
      setActiveTooltip(null)
    }
  }

  return (
    <div className="theme-toggle" role="radiogroup" aria-label="Dashboard color theme">
      {THEME_OPTIONS.map((option, index) => {
        const [bg, accent] = THEME_SWATCHES[option.value]
        const isActive = option.value === theme
        const tooltipId = activeTooltip === option.value ? `${baseId}-${option.value}-tip` : undefined
        const tabIndex = isActive || (activeIndex === -1 && index === 0) ? 0 : -1

        return (
          <span key={option.value} className="theme-swatch-item">
            <button
              ref={el => { buttonRefs.current[index] = el }}
              type="button"
              role="radio"
              aria-checked={isActive}
              aria-label={option.label}
              aria-describedby={tooltipId}
              data-theme-option={option.value}
              tabIndex={tabIndex}
              className={isActive ? 'theme-swatch-btn is-active' : 'theme-swatch-btn'}
              onClick={() => onThemeChange(option.value)}
              onKeyDown={event => handleKeyDown(index, event)}
              onMouseEnter={() => setActiveTooltip(option.value)}
              onMouseLeave={() => setActiveTooltip(prev => (prev === option.value ? null : prev))}
              onFocus={() => setActiveTooltip(option.value)}
              onBlur={() => setActiveTooltip(prev => (prev === option.value ? null : prev))}
            >
              <svg className="theme-swatch-icon" viewBox="0 0 20 20" aria-hidden="true">
                {option.value === 'system' ? (
                  <>
                    <circle cx="10" cy="10" r="8.5" fill={bg} />
                    <path d="M10,1.5 A8.5,8.5 0 0,1 10,18.5 Z" fill={accent} />
                    <path d="M10,6.8 A3.2,3.2 0 0,0 10,13.2 Z" fill={accent} />
                    <path d="M10,6.8 A3.2,3.2 0 0,1 10,13.2 Z" fill={bg} />
                  </>
                ) : (
                  <>
                    <circle cx="10" cy="10" r="8.5" fill={bg} />
                    <path d="M16.01,3.99 A8.5,8.5 0 0,1 3.99,16.01 Z" fill={accent} />
                  </>
                )}
                <circle cx="10" cy="10" r="8.5" fill="none" stroke="currentColor" strokeOpacity="0.24" strokeWidth="1" />
              </svg>
            </button>
            {tooltipId && (
              <span id={tooltipId} role="tooltip" className="theme-swatch-tooltip">
                {option.label}
              </span>
            )}
          </span>
        )
      })}
    </div>
  )
}
