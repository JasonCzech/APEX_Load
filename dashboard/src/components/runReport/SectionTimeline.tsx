import { useCallback, useEffect, useMemo, useRef, useState, type ComponentProps } from 'react'
import SynchronizedTimeline from './SynchronizedTimeline'
import type { ReportViewState } from './reportViewState'

type TimelineProps = ComponentProps<typeof SynchronizedTimeline>

interface Props extends Omit<TimelineProps, 'viewState' | 'onViewStateChange' | 'defaultGraphs' | 'syncId'> {
  /** Which section's lanes these are: the wrapper's name for tests and styles. */
  section: 'time' | 'errors' | 'infrastructure' | 'device'
  /** The lanes this section opens with (graph ids from timelineGraphModel). */
  lanes: readonly string[]
  /** The report's view state: the zoom window and transaction scope are shared with Performance. */
  viewState: ReportViewState
  onViewStateChange: (change: ReportViewState) => void
  /** Told the lanes a reader picks on this section (undefined: its defaults), so the page can add the card with them. */
  onGraphsChange?: (graphs: string[] | undefined) => void
}

/**
 * A second timeline on another section (PT2.10, PT2.13, PT2.14): the same
 * time axis, zoom window and transaction scope as Performance's, through the
 * report's view state, and the same hover (the default 'metrics' sync id,
 * matched by time, not by sample index), but its own default lanes. The page's
 * `graphs` choice is Performance's and is not passed here; lanes a reader
 * adds or removes on this section stay on it and out of the address.
 */
export default function SectionTimeline({ section, lanes, viewState, onViewStateChange, onGraphsChange, runId, ...timeline }: Props) {
  const [graphs, setGraphs] = useState<string[] | undefined>(undefined)
  useEffect(() => setGraphs(undefined), [runId])
  const reportGraphs = useRef(onGraphsChange)
  useEffect(() => {
    reportGraphs.current = onGraphsChange
  })
  useEffect(() => reportGraphs.current?.(graphs), [graphs])
  const sectionView = useMemo<ReportViewState>(() => {
    const { graphs: _performanceGraphs, ...shared } = viewState
    void _performanceGraphs
    return graphs ? { ...shared, graphs } : shared
  }, [viewState, graphs])
  const changeView = useCallback((change: ReportViewState) => {
    const { graphs: picked, ...shared } = change
    if ('graphs' in change) setGraphs(picked)
    if (Object.keys(shared).length > 0) onViewStateChange(shared)
  }, [onViewStateChange])
  return (
    <div className="run-report-section-timeline" data-timeline={section}>
      <SynchronizedTimeline {...timeline} runId={runId} defaultGraphs={lanes} pickerSection={section} viewState={sectionView} onViewStateChange={changeView} />
    </div>
  )
}
