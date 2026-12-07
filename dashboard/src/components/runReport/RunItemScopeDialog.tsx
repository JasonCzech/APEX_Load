import { useEffect, useId, useMemo, useRef, useState } from 'react'

import ModalDialog from '../ux/ModalDialog'
import type { MetricPopulation } from './reportPresentation'
import { formatMsValue } from './runReportModel'
import type { FilterCatalogItem } from './runReportScopeModel'

export interface RunItemScopeDialogProps {
  open: boolean
  items: readonly FilterCatalogItem[]
  selectedNames: readonly string[]
  population: MetricPopulation
  onApply: (nextNames: string[]) => void
  onClose: () => void
}

type FacetKey = 'all' | 'failed' | 'selected' | 'script' | 'automatic_request'
type SortKey = 'default' | 'name' | 'group' | 'count' | 'avgMs' | 'p95Ms' | 'errorPct'
type SortDir = 'asc' | 'desc'

const DEFAULT_DIR_FOR_KEY: Record<SortKey, SortDir> = {
  default: 'desc',
  name: 'asc',
  group: 'asc',
  count: 'desc',
  avgMs: 'desc',
  p95Ms: 'desc',
  errorPct: 'desc',
}

function dialogTitleForPopulation(population: MetricPopulation): string {
  if (population === 'action') return 'Select requests & actions'
  if (population === 'unknown') return 'Select legacy records'
  return 'Select transactions & actions'
}

function compareCatalogItems(left: FilterCatalogItem, right: FilterCatalogItem, key: Exclude<SortKey, 'default'>, dir: SortDir): number {
  let delta = 0
  if (key === 'name') {
    delta = left.displayName.localeCompare(right.displayName)
  } else if (key === 'group') {
    delta = left.groups.join(', ').localeCompare(right.groups.join(', '))
  } else {
    delta = (Number.isFinite(left[key]) ? left[key] : -Infinity) - (Number.isFinite(right[key]) ? right[key] : -Infinity)
  }
  if (delta === 0) {
    delta = left.displayName.localeCompare(right.displayName)
  }
  return dir === 'asc' ? delta : -delta
}

export default function RunItemScopeDialog({
  open,
  items,
  selectedNames,
  population,
  onApply,
  onClose,
}: RunItemScopeDialogProps) {
  const searchInputId = useId()
  const groupSelectId = useId()
  const sortSelectId = useId()
  const searchInputRef = useRef<HTMLInputElement | null>(null)
  const wasOpenRef = useRef(false)

  const [draftSelected, setDraftSelected] = useState<Set<string>>(() => new Set())
  const [searchQuery, setSearchQuery] = useState('')
  const [facet, setFacet] = useState<FacetKey>('all')
  const [groupFilter, setGroupFilter] = useState('')
  const [sortKey, setSortKey] = useState<SortKey>('default')
  const [sortDir, setSortDir] = useState<SortDir>('desc')

  useEffect(() => {
    const opening = open && !wasOpenRef.current
    wasOpenRef.current = open
    if (!opening) return
    const valid = new Set(items.map(item => item.name))
    setDraftSelected(new Set(selectedNames.filter(name => valid.has(name))))
    setSearchQuery('')
    setFacet('all')
    setGroupFilter('')
    setSortKey('default')
    setSortDir('desc')
  }, [items, open, selectedNames])

  const allGroups = useMemo(() => {
    const seen = new Set<string>()
    for (const item of items) {
      for (const group of item.groups) seen.add(group)
    }
    return Array.from(seen).sort((a, b) => a.localeCompare(b))
  }, [items])

  const counts = useMemo(() => {
    let failed = 0
    let script = 0
    let autoRequest = 0
    for (const item of items) {
      if (item.slaStatus === 'fail' || item.errors > 0) failed += 1
      if (item.origin === 'script') script += 1
      if (item.origin === 'automatic_request') autoRequest += 1
    }
    return { failed, script, autoRequest }
  }, [items])

  const hasMixedOrigins = population === 'transaction' && counts.script > 0 && counts.autoRequest > 0

  const draftGroupCount = useMemo(() => {
    if (allGroups.length === 0) return 0
    if (draftSelected.size === 0) return allGroups.length
    const groups = new Set<string>()
    for (const item of items) {
      if (!draftSelected.has(item.name)) continue
      for (const group of item.groups) groups.add(group)
    }
    return groups.size
  }, [allGroups.length, draftSelected, items])

  const visibleItems = useMemo(() => {
    const query = searchQuery.trim().toLowerCase()
    const filtered = items.filter(item => {
      if (facet === 'failed' && !(item.slaStatus === 'fail' || item.errors > 0)) return false
      if (facet === 'selected' && !draftSelected.has(item.name)) return false
      if (facet === 'script' && item.origin !== 'script') return false
      if (facet === 'automatic_request' && item.origin !== 'automatic_request') return false
      if (groupFilter && !item.groups.includes(groupFilter)) return false
      if (query) {
        const matched =
          item.displayName.toLowerCase().includes(query) ||
          item.name.toLowerCase().includes(query) ||
          item.groups.some(group => group.toLowerCase().includes(query))
        if (!matched) return false
      }
      return true
    })

    if (sortKey === 'default') {
      return sortDir === 'asc' ? [...filtered].reverse() : filtered
    }
    return [...filtered].sort((left, right) => compareCatalogItems(left, right, sortKey, sortDir))
  }, [draftSelected, facet, groupFilter, items, searchQuery, sortDir, sortKey])

  const allVisibleSelected =
    visibleItems.length > 0 && visibleItems.every(item => draftSelected.has(item.name))
  const someVisibleSelected =
    visibleItems.some(item => draftSelected.has(item.name))

  const toggleItem = (name: string) => {
    setDraftSelected(prev => {
      const next = new Set(prev)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })
  }

  const toggleAllVisible = () => {
    setDraftSelected(prev => {
      const next = new Set(prev)
      if (allVisibleSelected) {
        for (const item of visibleItems) next.delete(item.name)
      } else {
        for (const item of visibleItems) next.add(item.name)
      }
      return next
    })
  }

  const toggleColumnSort = (key: Exclude<SortKey, 'default'>) => {
    if (sortKey === key) {
      setSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))
    } else {
      setSortKey(key)
      setSortDir(DEFAULT_DIR_FOR_KEY[key])
    }
  }

  const sortIndicator = (key: Exclude<SortKey, 'default'>) => {
    if (sortKey !== key) return '↕'
    return sortDir === 'asc' ? '↑' : '↓'
  }

  const ariaSortFor = (key: Exclude<SortKey, 'default'>): 'ascending' | 'descending' | 'none' => {
    if (sortKey !== key) return 'none'
    return sortDir === 'asc' ? 'ascending' : 'descending'
  }

  const handleApply = () => {
    const ordered = items
      .filter(item => draftSelected.has(item.name))
      .map(item => item.name)
    onApply(ordered)
    onClose()
  }

  const subtitle = draftSelected.size === 0
    ? `All ${items.length.toLocaleString()} items in scope${allGroups.length > 0 ? ` · ${allGroups.length} scenario group${allGroups.length === 1 ? '' : 's'}` : ''}`
    : `${draftSelected.size.toLocaleString()} of ${items.length.toLocaleString()} selected${allGroups.length > 0 ? ` · ${draftGroupCount} of ${allGroups.length} scenario group${allGroups.length === 1 ? '' : 's'}` : ''}`

  if (!open) return null

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title={dialogTitleForPopulation(population)}
      subtitle={subtitle}
      size="lg"
      className="run-item-scope-dialog"
      dataTestId="run-item-scope-dialog"
      initialFocusRef={searchInputRef}
      footer={
        <div className="run-item-dialog-footer">
          <div className="run-item-dialog-footer-meta">
            <span>
              {draftSelected.size === 0
                ? `All ${items.length.toLocaleString()} items included (unfiltered)`
                : `${draftSelected.size.toLocaleString()} item${draftSelected.size === 1 ? '' : 's'} selected`}
            </span>
            {draftSelected.size > 0 ? (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => setDraftSelected(new Set())}
              >
                Clear all
              </button>
            ) : null}
          </div>
          <div className="run-item-dialog-footer-actions">
            <button type="button" className="btn btn-secondary" onClick={onClose}>
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-primary"
              data-testid="apply-item-scope-dialog"
              onClick={handleApply}
            >
              Apply selection
            </button>
          </div>
        </div>
      }
    >
      <div className="run-item-dialog-controls">
        <div className="run-item-dialog-toolbar">
          <div role="search" className="run-item-dialog-search">
            <label htmlFor={searchInputId} className="sr-only">
              Filter items by name or group
            </label>
            <input
              ref={searchInputRef}
              id={searchInputId}
              type="search"
              autoComplete="off"
              placeholder="Filter by name, path, or scenario group..."
              value={searchQuery}
              onChange={event => setSearchQuery(event.target.value)}
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
          </div>

          {allGroups.length > 1 ? (
            <label htmlFor={groupSelectId} className="run-item-dialog-select-label">
              <span>Scenario group</span>
              <select
                id={groupSelectId}
                aria-label="Filter by scenario group"
                value={groupFilter}
                onChange={event => setGroupFilter(event.target.value)}
              >
                <option value="">All groups ({allGroups.length})</option>
                {allGroups.map(group => (
                  <option key={group} value={group}>
                    {group}
                  </option>
                ))}
              </select>
            </label>
          ) : null}

          <div className="run-item-dialog-sort-group">
            <label htmlFor={sortSelectId} className="run-item-dialog-select-label">
              <span>Sort</span>
              <select
                id={sortSelectId}
                aria-label="Sort items by"
                value={sortKey}
                onChange={event => {
                  const nextKey = event.target.value as SortKey
                  setSortKey(nextKey)
                  setSortDir(DEFAULT_DIR_FOR_KEY[nextKey])
                }}
              >
                <option value="default">Default order</option>
                <option value="name">Name</option>
                {allGroups.length > 0 ? <option value="group">Group</option> : null}
                <option value="count">Observed count</option>
                <option value="avgMs">Avg response time (ms)</option>
                <option value="p95Ms">P95 (ms)</option>
                <option value="errorPct">Error rate (%)</option>
              </select>
            </label>
            <button
              type="button"
              className="btn btn-sm btn-secondary run-item-dialog-sort-dir"
              aria-label={`Sort direction: ${sortDir === 'asc' ? 'Ascending' : 'Descending'}`}
              title={sortDir === 'asc' ? 'Ascending (click to reverse)' : 'Descending (click to reverse)'}
              onClick={() => setSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))}
            >
              {sortDir === 'asc' ? '↑ Asc' : '↓ Desc'}
            </button>
          </div>
        </div>

        <div className="run-item-dialog-facets-row">
          <div className="run-filter-preset-row" role="group" aria-label="Filter presets">
            <button
              type="button"
              className={`run-filter-preset-chip ${facet === 'all' ? 'active' : ''}`}
              onClick={() => setFacet('all')}
            >
              All ({items.length})
            </button>
            {counts.failed > 0 ? (
              <button
                type="button"
                className={`run-filter-preset-chip breach ${facet === 'failed' ? 'active' : ''}`}
                onClick={() => setFacet('failed')}
              >
                Failed / breached ({counts.failed})
              </button>
            ) : null}
            <button
              type="button"
              className={`run-filter-preset-chip ${facet === 'selected' ? 'active' : ''}`}
              onClick={() => setFacet('selected')}
            >
              Selected ({draftSelected.size})
            </button>
            {hasMixedOrigins ? (
              <>
                <button
                  type="button"
                  className={`run-filter-preset-chip ${facet === 'script' ? 'active' : ''}`}
                  onClick={() => setFacet('script')}
                >
                  Script ({counts.script})
                </button>
                <button
                  type="button"
                  className={`run-filter-preset-chip ${facet === 'automatic_request' ? 'active' : ''}`}
                  onClick={() => setFacet('automatic_request')}
                >
                  Requests ({counts.autoRequest})
                </button>
              </>
            ) : null}
          </div>

          <div className="run-item-dialog-bulk-actions">
            <span className="run-item-dialog-visible-count">
              Showing {visibleItems.length.toLocaleString()} of {items.length.toLocaleString()}
            </span>
            {visibleItems.length > 0 ? (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={toggleAllVisible}
              >
                {allVisibleSelected
                  ? `Deselect visible (${visibleItems.length})`
                  : `Select visible (${visibleItems.length})`}
              </button>
            ) : null}
            {counts.failed > 0 && counts.failed < items.length ? (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() =>
                  setDraftSelected(
                    new Set(
                      items
                        .filter(item => item.slaStatus === 'fail' || item.errors > 0)
                        .map(item => item.name),
                    ),
                  )
                }
              >
                Select failed ({counts.failed})
              </button>
            ) : null}
          </div>
        </div>
      </div>

      <div className="run-item-dialog-table-wrap">
        {visibleItems.length === 0 ? (
          <p className="run-item-dialog-empty">No items match the current search and filter criteria.</p>
        ) : (
          <table className="run-item-dialog-table">
            <thead>
              <tr>
                <th className="run-item-dialog-col-check">
                  <input
                    type="checkbox"
                    aria-label="Select all visible items"
                    checked={allVisibleSelected}
                    ref={el => {
                      if (el) el.indeterminate = someVisibleSelected && !allVisibleSelected
                    }}
                    onChange={toggleAllVisible}
                  />
                </th>
                <th aria-sort={ariaSortFor('name')}>
                  <button type="button" className="run-item-dialog-th-sort" onClick={() => toggleColumnSort('name')}>
                    <span>Name</span>
                    <span aria-hidden="true">{sortIndicator('name')}</span>
                  </button>
                </th>
                {allGroups.length > 0 ? (
                  <th aria-sort={ariaSortFor('group')}>
                    <button type="button" className="run-item-dialog-th-sort" onClick={() => toggleColumnSort('group')}>
                      <span>Group</span>
                      <span aria-hidden="true">{sortIndicator('group')}</span>
                    </button>
                  </th>
                ) : null}
                <th className="numeric" aria-sort={ariaSortFor('count')}>
                  <button type="button" className="run-item-dialog-th-sort numeric" onClick={() => toggleColumnSort('count')}>
                    <span>Observed</span>
                    <span aria-hidden="true">{sortIndicator('count')}</span>
                  </button>
                </th>
                <th className="numeric" aria-sort={ariaSortFor('avgMs')}>
                  <button type="button" className="run-item-dialog-th-sort numeric" onClick={() => toggleColumnSort('avgMs')}>
                    <span>Avg response time (ms)</span>
                    <span aria-hidden="true">{sortIndicator('avgMs')}</span>
                  </button>
                </th>
                <th className="numeric" aria-sort={ariaSortFor('p95Ms')}>
                  <button type="button" className="run-item-dialog-th-sort numeric" onClick={() => toggleColumnSort('p95Ms')}>
                    <span>P95 (ms)</span>
                    <span aria-hidden="true">{sortIndicator('p95Ms')}</span>
                  </button>
                </th>
                <th className="numeric" aria-sort={ariaSortFor('errorPct')}>
                  <button type="button" className="run-item-dialog-th-sort numeric" onClick={() => toggleColumnSort('errorPct')}>
                    <span>Error rate (%)</span>
                    <span aria-hidden="true">{sortIndicator('errorPct')}</span>
                  </button>
                </th>
              </tr>
            </thead>
            <tbody>
              {visibleItems.map(item => {
                const checked = draftSelected.has(item.name)
                const hasIssue = item.slaStatus === 'fail' || item.errors > 0
                return (
                  <tr
                    key={item.name}
                    className={`run-item-dialog-row ${checked ? 'checked' : ''}`}
                    onClick={() => toggleItem(item.name)}
                  >
                    <td className="run-item-dialog-col-check">
                      <input
                        type="checkbox"
                        checked={checked}
                        aria-label={`Select ${item.displayName}`}
                        onClick={event => event.stopPropagation()}
                        onChange={() => toggleItem(item.name)}
                      />
                    </td>
                    <td>
                      <div className="run-item-dialog-name-cell">
                        <span className="run-item-dialog-name-main">
                          {hasIssue ? <span className="run-filter-item-dot issue" aria-hidden="true" /> : null}
                          <span title={item.name}>{item.displayName}</span>
                          {hasMixedOrigins ? (
                            <span className="run-item-dialog-origin-pill">
                              {item.origin === 'automatic_request' ? 'Request' : 'Script'}
                            </span>
                          ) : null}
                        </span>
                        {item.displayName !== item.name ? (
                          <span className="run-item-dialog-raw-name" title={item.name}>
                            {item.name}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    {allGroups.length > 0 ? (
                      <td>
                        <div className="run-item-dialog-group-pills">
                          {item.groups.length > 0
                            ? item.groups.map(group => (
                                <span key={group} className="run-filter-scope-pill">
                                  {group}
                                </span>
                              ))
                            : <span className="run-filter-empty-note">—</span>}
                        </div>
                      </td>
                    ) : null}
                    <td className="numeric">{Number.isFinite(item.count) ? item.count.toLocaleString() : '—'}</td>
                    <td className="numeric">{Number.isFinite(item.avgMs) ? `${formatMsValue(item.avgMs)} ms` : '—'}</td>
                    <td className="numeric">{Number.isFinite(item.p95Ms) ? `${formatMsValue(item.p95Ms)} ms` : '—'}</td>
                    <td className={`numeric ${hasIssue ? 'issue' : ''}`}>
                      {Number.isFinite(item.errorPct) ? `${item.errorPct.toFixed(2)}%` : '—'}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </div>
    </ModalDialog>
  )
}
