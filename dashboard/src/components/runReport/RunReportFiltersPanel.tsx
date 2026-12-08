import type { MetricsHistoryPoint } from '../../types'
import type { MetricPopulation } from './reportPresentation'
import type { TimelineBreachWindow } from './runReportModel'
import type {
  CompactVUserHeatmapModel,
  FilterCatalogItem,
  SelectionGroupResolution,
} from './runReportScopeModel'
import RunItemScopeFilter from './RunItemScopeFilter'
import RunTimeWindowFilter from './RunTimeWindowFilter'
import RunVUsersLoadFilter from './RunVUsersLoadFilter'

export interface PopulationFilterOption {
  value: string
  label: string
  description: string
  count?: number
  disabled?: boolean
}

export interface RunReportFiltersPanelProps {
  population?: string
  itemPopulation?: MetricPopulation
  populationOptions: readonly PopulationFilterOption[]
  onPopulationChange?: (next: string) => void
  catalogItems: readonly FilterCatalogItem[]
  selectedNames: readonly string[]
  onSelectedNamesChange: (nextNames: string[]) => void
  timelineData: readonly MetricsHistoryPoint[]
  startedAt?: string
  startIndex: number
  endIndex: number
  onTimeWindowChange: (startIndex: number, endIndex: number) => void
  breachWindows?: readonly TimelineBreachWindow<number>[]
  timeFormat?: 'elapsed' | 'clock'
  onTimeFormatChange?: (next: 'elapsed' | 'clock') => void
  vuserHeatmap: CompactVUserHeatmapModel
  vusersMin?: number
  vusersMax?: number
  selectionGroups: SelectionGroupResolution
  onVUsersChange: (nextMin: number | undefined, nextMax: number | undefined) => void
  activeFilterCount: number
  onResetAll: () => void
  scopedLoading?: boolean
}

export default function RunReportFiltersPanel({
  population = 'transaction',
  itemPopulation = 'transaction',
  populationOptions,
  onPopulationChange,
  catalogItems,
  selectedNames,
  onSelectedNamesChange,
  timelineData,
  startedAt,
  startIndex,
  endIndex,
  onTimeWindowChange,
  breachWindows,
  timeFormat = 'elapsed',
  onTimeFormatChange,
  vuserHeatmap,
  vusersMin,
  vusersMax,
  selectionGroups,
  onVUsersChange,
  activeFilterCount,
  onResetAll,
  scopedLoading = false,
}: RunReportFiltersPanelProps) {
  return (
    <div className="run-filters-panel">
      <div className="run-filters-panel-banner">
        <div>
          <span className="run-filters-panel-status">
            {activeFilterCount === 0
              ? 'Whole run in view'
              : `${activeFilterCount} global filter${activeFilterCount === 1 ? '' : 's'} active`}
          </span>
          {scopedLoading ? <span className="run-filters-panel-syncing">Updating…</span> : null}
        </div>
        {activeFilterCount > 0 ? (
          <button type="button" className="run-filter-reset-link" onClick={onResetAll}>
            Reset all
          </button>
        ) : null}
      </div>

      {populationOptions.length > 0 && onPopulationChange ? (
        <section className="run-filter-section" aria-label="Metric population" data-help-topic="population">
          <div className="run-filter-section-head">
            <span className="run-filter-section-title">Metric population</span>
          </div>
          <div className="run-filter-population-list" role="radiogroup" aria-label="Metric population">
            {populationOptions.map(option => {
              const active = population === option.value
              return (
                <label
                  key={option.value}
                  className={`run-filter-population-option ${active ? 'active' : ''} ${option.disabled ? 'disabled' : ''}`}
                >
                  <input
                    type="radio"
                    name="run-report-population"
                    value={option.value}
                    checked={active}
                    disabled={option.disabled}
                    onChange={() => onPopulationChange(option.value)}
                  />
                  <span className="run-filter-population-body">
                    <span className="run-filter-population-top">
                      <span>{option.label}</span>
                      {option.count !== undefined ? (
                        <span className="run-filter-count-badge">{option.count.toLocaleString()}</span>
                      ) : null}
                    </span>
                    <span className="run-filter-population-desc">{option.description}</span>
                  </span>
                </label>
              )
            })}
          </div>
        </section>
      ) : null}

      <RunItemScopeFilter
        items={catalogItems}
        selectedNames={selectedNames}
        population={itemPopulation}
        onChange={onSelectedNamesChange}
      />

      <RunTimeWindowFilter
        data={timelineData}
        startedAt={startedAt}
        startIndex={startIndex}
        endIndex={endIndex}
        onRangeChange={onTimeWindowChange}
        breachWindows={breachWindows}
        timeFormat={timeFormat}
        onTimeFormatChange={onTimeFormatChange}
      />

      <RunVUsersLoadFilter
        heatmapModel={vuserHeatmap}
        vusersMin={vusersMin}
        vusersMax={vusersMax}
        selectionGroups={selectionGroups}
        onChange={onVUsersChange}
      />
    </div>
  )
}
