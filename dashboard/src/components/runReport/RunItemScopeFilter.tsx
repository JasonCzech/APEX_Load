import { useMemo, useState } from 'react'

import type { MetricPopulation } from './reportPresentation'
import { formatMsValue } from './runReportModel'
import type { FilterCatalogItem } from './runReportScopeModel'
import RunItemScopeDialog from './RunItemScopeDialog'

export interface RunItemScopeFilterProps {
  items: readonly FilterCatalogItem[]
  selectedNames: readonly string[]
  population: MetricPopulation
  onChange: (nextNames: string[]) => void
}

function sectionTitleForPopulation(population: MetricPopulation): string {
  if (population === 'action') return 'Requests & actions'
  if (population === 'unknown') return 'Legacy records'
  return 'Transactions & actions'
}

export default function RunItemScopeFilter({
  items,
  selectedNames,
  population,
  onChange,
}: RunItemScopeFilterProps) {
  const [dialogOpen, setDialogOpen] = useState(false)

  const selectedSet = useMemo(() => new Set(selectedNames), [selectedNames])
  const selectedItems = useMemo(
    () => items.filter(item => selectedSet.has(item.name)),
    [items, selectedSet],
  )

  const isFiltered = selectedItems.length > 0
  const displayedItems = isFiltered ? selectedItems : items
  const noun = population === 'action' ? 'requests' : 'transactions'

  const removeSelected = (name: string) => {
    onChange(selectedNames.filter(existing => existing !== name))
  }

  return (
    <section
      className="run-filter-section"
      aria-label={sectionTitleForPopulation(population)}
      data-testid="run-item-scope-filter"
    >
      <div className="run-filter-section-head">
        <span className="run-filter-section-title">{sectionTitleForPopulation(population)}</span>
        <span className="run-filter-count-badge">
          {isFiltered ? `${selectedItems.length} of ${items.length}` : `All (${items.length})`}
        </span>
      </div>

      {items.length === 0 ? (
        <p className="run-filter-empty-note">No items recorded in this metric population.</p>
      ) : (
        <>
          <div className="run-filter-sidebar-actions">
            <button
              type="button"
              className="btn btn-sm btn-secondary run-filter-open-dialog-btn"
              data-testid="open-item-scope-dialog"
              aria-haspopup="dialog"
              aria-expanded={dialogOpen}
              onClick={() => setDialogOpen(true)}
            >
              {isFiltered
                ? `Filter & sort (${selectedItems.length})…`
                : `Select ${noun}…`}
            </button>
            {isFiltered ? (
              <button
                type="button"
                className="run-filter-reset-link"
                onClick={() => onChange([])}
              >
                Show all ({items.length})
              </button>
            ) : null}
          </div>

          <div
            className="run-filter-sidebar-window"
            data-testid="run-item-sidebar-window"
            role="list"
            aria-label={isFiltered ? 'Selected items in filter' : 'Items in scope'}
          >
            {displayedItems.map(item => {
              const hasIssue = item.slaStatus === 'fail' || item.errors > 0
              return (
                <div
                  key={item.name}
                  role="listitem"
                  className={`run-filter-sidebar-item ${isFiltered ? 'selected' : ''}`}
                  title={item.groups.length > 0 ? `${item.name} (${item.groups.join(', ')})` : item.name}
                >
                  <span className="run-filter-item-main">
                    <span className="run-filter-item-name">
                      {hasIssue ? <span className="run-filter-item-dot issue" aria-hidden="true" /> : null}
                      <span>{item.displayName}</span>
                    </span>
                    <span className="run-filter-item-meta">
                      {Number.isFinite(item.count) ? item.count.toLocaleString() : '—'} · P95 {Number.isFinite(item.p95Ms) ? `${formatMsValue(item.p95Ms)} ms` : '—'}
                      {item.groups.length > 0 ? ` · ${item.groups.join(', ')}` : ''}
                    </span>
                  </span>
                  {isFiltered ? (
                    <button
                      type="button"
                      className="run-filter-sidebar-remove"
                      aria-label={`Remove ${item.displayName}`}
                      title={`Remove ${item.displayName}`}
                      onClick={() => removeSelected(item.name)}
                    >
                      ×
                    </button>
                  ) : null}
                </div>
              )
            })}
          </div>

          {displayedItems.length > 3 ? (
            <span className="run-filter-sidebar-scroll-hint">
              3 visible · scroll for all {displayedItems.length.toLocaleString()}
            </span>
          ) : null}

          <RunItemScopeDialog
            open={dialogOpen}
            items={items}
            selectedNames={selectedNames}
            population={population}
            onApply={onChange}
            onClose={() => setDialogOpen(false)}
          />
        </>
      )}
    </section>
  )
}
