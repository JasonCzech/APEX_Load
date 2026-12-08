import { useMemo } from 'react'

import SynchronizedTimeline from '../SynchronizedTimeline'
import { SECTION_TIMELINE_LANES, type SectionTimelineSection } from './sectionTimelines'
import { resolveTimelineView, type TimelineBlockView } from './timelineView'
import type { BlockContext } from './types'

/**
 * A section's timeline as a report block draws it: the page's
 * SynchronizedTimeline on the section's own lanes (SectionTimeline), with the
 * block's window, transaction scope and (Infrastructure only) lanes.
 */
export default function SectionTimelineStageBody({ ctx, view, section }: { ctx: BlockContext; view: TimelineBlockView; section: SectionTimelineSection }) {
  const resolved = useMemo(() => resolveTimelineView(view, ctx.history, ctx.startedAt).view, [ctx.history, ctx.startedAt, view])
  const errors = section === 'errors'
  return (
    <div className="run-report-section-timeline" data-timeline={section}>
      <SynchronizedTimeline
        data={ctx.history}
        runId={ctx.testId}
        startedAt={ctx.startedAt}
        defaultGraphs={SECTION_TIMELINE_LANES[section]}
        goalConfig={errors ? ctx.goalConfig : undefined}
        countBasis={errors ? ctx.timelineBasis : undefined}
        viewState={resolved}
        syncId={`report-block-stage-${section}`}
      />
    </div>
  )
}
