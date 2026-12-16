import { useMemo, useState } from 'react'

import { REPORT_BLOCK_CATALOG, type ReportBlockCatalogEntry } from '../../../types/generated/reportBlockCatalog'
import { registeredBlock } from '../blocks/registry'
import type { BlockContext } from '../blocks/types'
import type { DraftBlock } from '../blocks/draftStore'

type KindFilter = 'all' | 'card' | 'section'

interface Props {
  blocks: readonly DraftBlock[]
  blockLimit: number
  disabled?: boolean
  audit?: boolean
  getContext: () => BlockContext
  onAdd: (blockId: string) => { ok: boolean; reason?: string }
}

export default function ReportBlockPicker({ blocks, blockLimit, disabled, audit, getContext, onAdd }: Props) {
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [kindFilter, setKindFilter] = useState<KindFilter>('all')
  const [announcement, setAnnouncement] = useState('')

  const atLimit = blocks.length >= blockLimit
  const counts = useMemo(() => {
    const map = new Map<string, number>()
    for (const block of blocks) map.set(block.block, (map.get(block.block) ?? 0) + 1)
    return map
  }, [blocks])

  const unavailableIds = useMemo(() => {
    if (!open) return new Set<string>()
    const ctx = getContext()
    const missing = new Set<string>()
    for (const entry of REPORT_BLOCK_CATALOG) {
      if (entry.kind !== 'card') continue
      const reg = registeredBlock(entry.id)
      if (reg && !reg.available(ctx)) missing.add(entry.id)
    }
    return missing
  }, [getContext, open])

  const filtered = useMemo(() => {
    const query = search.trim().toLocaleLowerCase()
    const list = REPORT_BLOCK_CATALOG.filter((entry: ReportBlockCatalogEntry) => {
      if (kindFilter !== 'all' && entry.kind !== kindFilter) return false
      if (!query) return true
      return (
        entry.label.toLocaleLowerCase().includes(query)
        || entry.id.toLocaleLowerCase().includes(query)
        || entry.kind.toLocaleLowerCase().includes(query)
      )
    })
    return [...list].sort((left, right) => {
      if (left.kind !== right.kind) return left.kind === 'card' ? -1 : 1
      const leftMissing = unavailableIds.has(left.id) ? 1 : 0
      const rightMissing = unavailableIds.has(right.id) ? 1 : 0
      if (leftMissing !== rightMissing) return leftMissing - rightMissing
      return left.label.localeCompare(right.label)
    })
  }, [kindFilter, search, unavailableIds])

  const handleAdd = (entry: ReportBlockCatalogEntry) => {
    const result = onAdd(entry.id)
    if (result.ok) {
      setAnnouncement(`Added ${entry.label} to report.`)
    } else if (result.reason) {
      setAnnouncement(result.reason)
    }
  }

  return (
    <div className="rb-block-picker-wrap">
      <div className="rb-block-picker-trigger">
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          data-testid="report-add-block-toggle"
          aria-expanded={open}
          disabled={disabled}
          onClick={() => setOpen(current => !current)}
        >
          {open ? 'Hide block catalog' : '+ Add block'}
        </button>
        {atLimit && <span className="rb-muted">At {blockLimit}-block limit</span>}
      </div>
      <p className="sr-only" data-testid="report-block-picker-status" aria-live="polite">{announcement}</p>
      {open && (
        <div className="rb-block-picker" data-testid="report-block-picker" role="region" aria-label="Add report block">
          <div className="rb-block-picker-controls">
            <input
              type="search"
              autoComplete="off"
              aria-label="Search report blocks"
              placeholder="Search cards or sections"
              value={search}
              onChange={event => setSearch(event.currentTarget.value)}
            />
            <div className="rb-block-picker-tabs" role="group" aria-label="Filter block kinds">
              {([
                { id: 'all', label: 'All' },
                { id: 'card', label: 'Cards' },
                { id: 'section', label: 'Sections' },
              ] as const).map(tab => (
                <button
                  key={tab.id}
                  type="button"
                  aria-pressed={kindFilter === tab.id}
                  className={`btn btn-sm ${kindFilter === tab.id ? 'btn-secondary' : 'btn-ghost'}`}
                  onClick={() => setKindFilter(tab.id)}
                >
                  {tab.label}
                </button>
              ))}
            </div>
          </div>
          <ul className="rb-block-picker-list" aria-label="Available report blocks">
            {filtered.length === 0 ? (
              <li className="rb-muted">No blocks match your search.</li>
            ) : filtered.map(entry => {
              const count = counts.get(entry.id) ?? 0
              const noData = unavailableIds.has(entry.id)
              const singleInstanceBlocked = count > 0 && (entry.kind === 'section' || Boolean(audit) || noData)
              return (
                <li key={entry.id} className="rb-block-picker-item" data-block-id={entry.id}>
                  <div className="rb-block-picker-info">
                    <strong>{entry.label}</strong>
                    <small>
                      {entry.kind === 'card' ? 'Dashboard card' : 'Server section'}
                      {count > 0 && ` · In report${count > 1 ? ` (${count})` : ''}`}
                      {noData && ' · No data in this run'}
                    </small>
                  </div>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    aria-label={singleInstanceBlocked ? `${entry.label} is already in report` : `Add ${entry.label} to report`}
                    disabled={disabled || atLimit || singleInstanceBlocked}
                    onClick={() => handleAdd(entry)}
                  >
                    {singleInstanceBlocked ? 'Added' : 'Add'}
                  </button>
                </li>
              )
            })}
          </ul>
        </div>
      )}
    </div>
  )
}
