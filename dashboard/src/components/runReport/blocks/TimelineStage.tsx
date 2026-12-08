import { useMemo } from 'react'

import SynchronizedTimeline from '../SynchronizedTimeline'
import { serverBreachWindows } from '../runReportModel'
import { resolveTimelineView, type TimelineBlockView } from './timelineView'
import type { BlockContext } from './types'

/**
 * The synchronized timeline as a report block draws it: the page's own
 * component, controlled by the block's view (PT1.13's view state), so the
 * lanes, transaction scope and zoom window are the ones the reader chose.
 */
export default function TimelineStage({ ctx, view }: { ctx: BlockContext; view: TimelineBlockView }) {
  const resolved = useMemo(() => resolveTimelineView(view, ctx.history, ctx.startedAt).view, [ctx.history, ctx.startedAt, view])
  return (
    <SynchronizedTimeline
      data={ctx.history}
      runId={ctx.testId}
      startedAt={ctx.startedAt}
      goalConfig={ctx.goalConfig}
      slaPoliciesByGroup={ctx.slaPoliciesByGroup}
      slaResults={ctx.slaResults}
      showBaseline={ctx.showBaseline}
      baselineId={ctx.baselineId}
      viewState={resolved}
      countBasis={ctx.timelineBasis}
      breachWindows={serverBreachWindows(ctx.report, ctx.timelineBasis ?? 'recorded')?.raw}
      syncId="report-block-stage"
    />
  )
}
