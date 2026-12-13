import { useId, useState, type ReactNode } from 'react'
import TabList from '../ux/TabList'
import './TimelineHeatmapCard.css'

export type TimelineHeatmapTab = 'timeline' | 'heatmap'

interface Props {
  tab: TimelineHeatmapTab
  onTabChange: (tab: TimelineHeatmapTab) => void
  /** The synchronized timeline. */
  timeline: ReactNode
  /** The load impact heatmap (drawn the first time its tab opens, then kept so its selection survives a visit to the timeline). */
  heatmap: ReactNode
  /** Said above the heatmap while one of its boxes narrows another card. */
  heatmapNote?: string
}

const TABS: ReadonlyArray<{ id: TimelineHeatmapTab; label: string }> = [
  { id: 'timeline', label: 'Synchronized timeline' },
  { id: 'heatmap', label: 'Load impact heatmap' },
]

/**
 * One card for the run's two views over time and load: the synchronized
 * timeline and the load impact heatmap. The heatmap is not drawn until its tab
 * is first opened.
 */
export default function TimelineHeatmapCard({ tab, onTabChange, timeline, heatmap, heatmapNote }: Props) {
  const baseId = useId()
  const [heatmapOpened, setHeatmapOpened] = useState(tab === 'heatmap')
  if (tab === 'heatmap' && !heatmapOpened) setHeatmapOpened(true)
  const tabId = (id: TimelineHeatmapTab) => `${baseId}-tab-${id}`
  const panelId = (id: TimelineHeatmapTab) => `${baseId}-panel-${id}`
  return (
    <div className="run-report-timeline-tabs" data-testid="timeline-heatmap-card">
      <TabList className="ux-underline-tabs" aria-label="Timeline views">
        {TABS.map(({ id, label }) => (
          <button
            key={id}
            type="button"
            role="tab"
            id={tabId(id)}
            className={`ux-underline-tab${tab === id ? ' active' : ''}`}
            aria-selected={tab === id}
            aria-controls={panelId(id)}
            tabIndex={tab === id ? 0 : -1}
            onClick={() => onTabChange(id)}
          >
            {label}
          </button>
        ))}
      </TabList>
      <div role="tabpanel" id={panelId('timeline')} aria-labelledby={tabId('timeline')} hidden={tab !== 'timeline'}>
        {timeline}
      </div>
      <div role="tabpanel" id={panelId('heatmap')} aria-labelledby={tabId('heatmap')} hidden={tab !== 'heatmap'} data-report-focus="load-impact" data-help-topic="load-impact">
        {heatmapOpened && (
          <>
            {heatmapNote && <p className="run-report-muted run-report-timeline-tabs-note" role="status">{heatmapNote}</p>}
            {heatmap}
          </>
        )}
      </div>
    </div>
  )
}
