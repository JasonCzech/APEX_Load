import { useMemo } from 'react'

import SynchronizedTimeline from '../SynchronizedTimeline'
import { serverBreachWindows } from '../runReportModel'
import { resolveBlockSlaSources } from './latencyDistribution'
import { timelineBlockFilter } from './timeline'
import { resolveTimelineView, type TimelineBlockView } from './timelineView'
import type { BlockContext } from './types'

/**
 * The synchronized timeline as a report block draws it: the page's own
 * component, controlled by the block's view (PT1.13's view state), so the
 * lanes, transaction scope and zoom window are the ones the reader chose,
 * with a line per item or group in the Filters rail as the page draws them,
 * on the page's time axis (elapsed or clock) and with the page's marks.
 */
export default function TimelineStage({ ctx, view }: { ctx: BlockContext; view: TimelineBlockView }) {
  const resolved = useMemo(() => resolveTimelineView(view, ctx.history, ctx.startedAt).view, [ctx.history, ctx.startedAt, view])
  const { filter } = useMemo(() => timelineBlockFilter(ctx, resolved, 'view'), [ctx, resolved])
  const slaSources = useMemo(() => resolveBlockSlaSources(ctx, Boolean(filter?.filterIsSubset)), [ctx, filter?.filterIsSubset])
  const slaGroupsOf = useMemo(
    () => (ctx.filters ? (name: string) => ctx.filters!.groupsOf([name]) : undefined),
    [ctx.filters],
  )
  return (
    <SynchronizedTimeline
      data={ctx.history}
      annotations={ctx.timelineAnnotations}
      runId={ctx.testId}
      startedAt={ctx.startedAt}
      goalConfig={slaSources.effectiveGoalConfig}
      slaPoliciesByGroup={slaSources.effectivePolicies}
      slaResults={slaSources.effectiveSlaResults}
      slaGroupsOf={slaGroupsOf}
      slaIsAutoRequest={slaSources.isAutoRequest}
      slaRows={slaSources.slaRows}
      showBaseline={ctx.showBaseline}
      baselineId={ctx.baselineId}
      viewState={resolved}
      countBasis={ctx.timelineBasis}
      breachWindows={serverBreachWindows(ctx.report, ctx.timelineBasis ?? 'recorded')?.raw}
      filterTransactions={filter?.filterTransactions}
      filterGroups={filter?.filterGroups}
      filterIsSubset={filter?.filterIsSubset}
      timeAxis={ctx.timeAxis}
      syncId="report-block-stage"
      hideDataTable
    />
  )
}
