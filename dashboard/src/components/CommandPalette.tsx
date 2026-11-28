import DialogLayer from './ux/DialogLayer'
import { useEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { useModalDialog } from '../hooks/useModalDialog'
import { formatShortcutDisplay, isShortcutDisabled, type RegisteredKeyboardShortcut } from '../hooks/KeyboardShortcutProvider'
import { dialogBackdropProps } from './dialogBackdropProps'
import './CommandPalette.css'

interface CommandPaletteProps {
  shortcuts: RegisteredKeyboardShortcut[]
  onClose: () => void
}

// Commands are surfaced from the keyboard-shortcut registry so every registered
// verb (Run, Step, navigation, authoring) is reachable from one keyboard-first
// search. Results are sorted by stable label — not fuzzy rank — so positions stay
// learnable across sessions (matching VS Code's command-palette behaviour).
export function CommandPalette({ shortcuts, onClose }: CommandPaletteProps) {
  const dialogRef = useRef<HTMLDivElement | null>(null)
  const inputRef = useRef<HTMLInputElement | null>(null)
  useModalDialog({ dialogRef, onClose })
  const [query, setQuery] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)

  const needle = query.trim().toLowerCase()
  const available = shortcuts
    .filter(shortcut => !shortcut.hidden && !isShortcutDisabled(shortcut) && shortcut.id !== 'global.command-palette')
    .sort((left, right) => left.label.localeCompare(right.label))
  const commands = needle
    ? available.filter(shortcut => [shortcut.label, shortcut.group, shortcut.description].some(text => text?.toLowerCase().includes(needle)))
    : available
  const selectedIndex = commands[activeIndex] ? activeIndex : 0

  useEffect(() => { setActiveIndex(0) }, [query])
  useEffect(() => { inputRef.current?.focus() }, [])
  const triggeredRef = useRef(false)

  const runCommand = (command?: RegisteredKeyboardShortcut) => {
    if (triggeredRef.current || !command || isShortcutDisabled(command)) return
    triggeredRef.current = true
    onClose()
    // Defer so the palette unmounts before the action runs — the action may open
    // another dialog or move focus, which should not fight the closing palette.
    window.setTimeout(() => {
      if (!isShortcutDisabled(command)) command.onTrigger()
    }, 0)
  }

  const handleKeyDown = (event: ReactKeyboardEvent) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      setActiveIndex(commands.length === 0 ? 0 : Math.min(selectedIndex + 1, commands.length - 1))
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      setActiveIndex(Math.max(selectedIndex - 1, 0))
    } else if (event.key === 'Enter') {
      event.preventDefault()
      runCommand(commands[selectedIndex])
    }
  }

  return (
    <DialogLayer><div className="command-palette-backdrop" {...dialogBackdropProps(onClose)}>
      <div
        ref={dialogRef}
        className="command-palette"
        role="dialog"
        aria-modal="true"
        aria-label="Command palette"
      >
        <input
          ref={inputRef}
          className="command-palette-input"
          type="text"
          placeholder="Type a command…"
          value={query}
          onChange={event => setQuery(event.target.value)}
          onKeyDown={handleKeyDown}
          role="combobox"
          aria-autocomplete="list"
          aria-expanded="true"
          aria-label="Command search"
          aria-controls="command-palette-list"
          aria-activedescendant={commands[selectedIndex] ? `command-palette-option-${selectedIndex}` : undefined}
        />
        <ul className="command-palette-list" id="command-palette-list" role="listbox">
          {commands.length === 0 ? (
            <li className="command-palette-empty" role="presentation"><span role="status">No matching commands.</span></li>
          ) : (
            commands.map((command, index) => (
              <li
                key={`${command.id}-${command.sequence}`}
                id={`command-palette-option-${index}`}
                role="option"
                aria-selected={index === selectedIndex}
                className={`command-palette-item ${index === selectedIndex ? 'active' : ''}`}
                onMouseEnter={() => setActiveIndex(index)}
                onMouseDown={event => { event.preventDefault(); runCommand(command) }}
              >
                <span className="command-palette-item-main">
                  <span className="command-palette-item-label">{command.label}</span>
                  {command.group && <span className="command-palette-item-group">{command.group}</span>}
                </span>
                {command.keys && <kbd>{formatShortcutDisplay(command.keys)}</kbd>}
              </li>
            ))
          )}
        </ul>
        <div className="command-palette-footer">
          <span>Enter runs · Esc closes</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>Close</button>
        </div>
      </div>
    </div></DialogLayer>
  )
}
