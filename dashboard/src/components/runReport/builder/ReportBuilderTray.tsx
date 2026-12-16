import { useEffect, useRef, useState, type DragEvent, type ReactNode } from 'react'

import type { DraftBlock } from '../blocks/draftStore'
import { blockLabel } from '../blocks/registry'
import { REPORT_LIMITS } from '../blocks/types'
import { blockIsCaptured, blockTakesText, draftBlockName } from './builderModel'

interface Props {
  blocks: readonly DraftBlock[]
  /** Blocks whose capture failed, with why: they fall back to their server section. */
  flags: ReadonlyMap<string, string>
  /** Cards of an applied template the run has no data for. */
  unavailable?: ReadonlySet<string>
  /** An Audit report takes no captured blocks. */
  audit: boolean
  disabled?: boolean
  onMove: (id: string, toIndex: number) => void
  onUpdate: (id: string, patch: Partial<Omit<DraftBlock, 'id'>>) => void
  onRemove: (id: string) => void
  /** What else is edited beside a block: the commentary its server section prints (EX6.2). */
  renderBlockExtra?: (block: DraftBlock) => ReactNode
}

function kindLabel(block: DraftBlock, audit: boolean): string {
  if (!block.block.startsWith('card.')) return 'Server section'
  if (audit) return 'Card · from its server section (Audit)'
  return blockIsCaptured(block.block) ? 'Card · captured from the page' : 'Card · from its server section'
}

/**
 * The report as an outline (EX3.6): drag a block, or use Move up / Move down,
 * to reorder it; show or hide it; give a card a title and a note. A block
 * whose capture failed is flagged: the report uses its server section.
 */
export default function ReportBuilderTray({ blocks, flags, unavailable, audit, disabled, onMove, onUpdate, onRemove, renderBlockExtra }: Props) {
  const [dragging, setDragging] = useState<string | null>(null)
  const [over, setOver] = useState<string | null>(null)
  const [announcement, setAnnouncement] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  /** Where focus goes after a move or a removal re-renders the list. */
  const focusRequest = useRef<{ id: string; prefer: 'up' | 'down' | 'any' } | 'empty' | null>(null)
  useEffect(() => {
    const request = focusRequest.current
    if (!request || !rootRef.current) return
    focusRequest.current = null
    if (request === 'empty') {
      rootRef.current.querySelector<HTMLElement>('.rb-tray-empty')?.focus()
      return
    }
    const item = [...rootRef.current.querySelectorAll<HTMLLIElement>('li[data-block-id]')].find(li => li.dataset.blockId === request.id)
    if (!item) return
    const enabled = (selector: string) => {
      const button = item.querySelector<HTMLButtonElement>(selector)
      return button && !button.disabled ? button : null
    }
    const up = enabled('button[data-action="up"]')
    const down = enabled('button[data-action="down"]')
    // At the top or bottom the pressed button is disabled: the other one keeps focus in the block.
    const target = request.prefer === 'up' ? up ?? down : request.prefer === 'down' ? down ?? up : null
    ;(target ?? enabled('button[data-action="remove"]'))?.focus()
  })
  const move = (id: string, toIndex: number, prefer: 'up' | 'down' | 'any') => {
    const block = blocks.find(item => item.id === id)
    if (!block) return
    const position = Math.max(0, Math.min(blocks.length - 1, toIndex))
    onMove(id, position)
    focusRequest.current = { id, prefer }
    setAnnouncement(`${draftBlockName(block)} moved to position ${position + 1} of ${blocks.length}.`)
  }
  const remove = (index: number) => {
    const block = blocks[index]
    onRemove(block.id)
    const next = blocks[index + 1] ?? blocks[index - 1]
    focusRequest.current = next ? { id: next.id, prefer: 'any' } : 'empty'
    setAnnouncement(`${draftBlockName(block)} removed. ${blocks.length - 1} ${blocks.length - 1 === 1 ? 'block' : 'blocks'} left.`)
  }
  const drop = (event: DragEvent<HTMLLIElement>, index: number) => {
    event.preventDefault()
    const id = dragging ?? event.dataTransfer.getData('text/plain')
    setDragging(null)
    setOver(null)
    if (id) move(id, index, 'any')
  }
  return (
    <div ref={rootRef}>
      <p className="sr-only" role="status" aria-live="polite">{announcement}</p>
      {blocks.length === 0 ? (
        <p className="rb-tray-empty" tabIndex={-1}>No blocks yet. Use “+ Add block” above, “Add to report” on a card, or choose where to start from.</p>
      ) : (
    <ol className="rb-tray" aria-label="Report blocks">
      {blocks.map((block, index) => {
        const name = draftBlockName(block)
        const flag = flags.get(block.id)
        const noData = unavailable?.has(block.id) ?? false
        const takesText = blockTakesText(block.block)
        return (
          <li
            key={block.id}
            className={`rb-tray-item${block.hidden ? ' rb-tray-item--hidden' : ''}${over === block.id ? ' rb-tray-item--over' : ''}`}
            data-block-id={block.id}
            onDragOver={event => {
              if (!dragging || disabled) return
              event.preventDefault()
              event.dataTransfer.dropEffect = 'move'
              setOver(block.id)
            }}
            onDrop={event => drop(event, index)}
          >
            <div className="rb-tray-head">
              <span
                className="rb-tray-grip"
                draggable={!disabled}
                aria-hidden="true"
                title="Drag to reorder"
                onDragStart={event => {
                  event.dataTransfer.effectAllowed = 'move'
                  event.dataTransfer.setData('text/plain', block.id)
                  setDragging(block.id)
                }}
                onDragEnd={() => {
                  setDragging(null)
                  setOver(null)
                }}
              >
                ⋮⋮
              </span>
              <span className="rb-tray-name">
                <strong>{name}</strong>
                <small>{kindLabel(block, audit)}{block.title?.trim() && block.title.trim() !== blockLabel(block.block) ? ` · ${blockLabel(block.block)}` : ''}</small>
              </span>
              <span className="rb-tray-actions">
                <button type="button" className="btn btn-ghost btn-sm" data-action="up" aria-label={`Move ${name} up`} disabled={disabled || index === 0} onClick={() => move(block.id, index - 1, 'up')}>↑</button>
                <button type="button" className="btn btn-ghost btn-sm" data-action="down" aria-label={`Move ${name} down`} disabled={disabled || index === blocks.length - 1} onClick={() => move(block.id, index + 1, 'down')}>↓</button>
                <label className="rb-tray-show">
                  <input type="checkbox" checked={!block.hidden} disabled={disabled} onChange={event => onUpdate(block.id, { hidden: event.currentTarget.checked ? undefined : true })} />
                  Show
                </label>
                <button type="button" className="btn btn-ghost btn-sm" data-action="remove" aria-label={`Remove ${name}`} disabled={disabled} onClick={() => remove(index)}>Remove</button>
              </span>
            </div>
            {noData && <p className="rb-tray-flag" role="note">No data in this run. The report uses the block's server section, or names it under “Not captured”.</p>}
            {flag && !noData && <p className="rb-tray-flag" role="note">Not captured: {flag}. The report uses its server section.</p>}
            {block.block === 'card.kpi_scorecard' && (
              <label className="rb-tray-mode">
                Breakdown
                <select
                  aria-label={`${name} breakdown`}
                  value={(() => {
                    const mode = (block.view as { mode?: string } | undefined)?.mode
                    return mode === 'group' || mode === 'transaction' ? mode : 'overall'
                  })()}
                  disabled={disabled}
                  onChange={event => {
                    const next = event.currentTarget.value
                    onUpdate(block.id, { view: next === 'group' || next === 'transaction' ? { mode: next } : undefined })
                  }}
                >
                  <option value="overall">Overall</option>
                  <option value="group">By group</option>
                  <option value="transaction">By transaction</option>
                </select>
              </label>
            )}
            {takesText ? (
              <details className="rb-tray-text">
                <summary>Title and note</summary>
                <label>
                  Title
                  <input
                    type="text"
                    value={block.title ?? ''}
                    maxLength={REPORT_LIMITS.titleBytes}
                    placeholder={blockLabel(block.block)}
                    disabled={disabled}
                    onChange={event => onUpdate(block.id, { title: event.currentTarget.value || undefined })}
                  />
                </label>
                <label>
                  Note
                  <textarea
                    value={block.note ?? ''}
                    maxLength={REPORT_LIMITS.blockNoteBytes}
                    rows={3}
                    disabled={disabled}
                    placeholder="Printed under the block"
                    onChange={event => onUpdate(block.id, { note: event.currentTarget.value || undefined })}
                  />
                </label>
              </details>
            ) : (
              <p className="rb-tray-fixed">Renders from the archive as recorded; it takes no title or note.</p>
            )}
            {renderBlockExtra?.(block)}
          </li>
        )
      })}
    </ol>
      )}
    </div>
  )
}
