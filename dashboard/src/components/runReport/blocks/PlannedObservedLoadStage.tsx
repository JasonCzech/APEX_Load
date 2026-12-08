import { useMemo } from 'react'

import LoadPlanChart from '../../LoadPlanChart'
import { plannedObservedLoadModel, type PlannedObservedLoadBlockView } from './plannedObservedLoad'
import type { BlockContext } from './types'

/**
 * The "Planned and observed load" chart as RunExecutionDetails draws it (the
 * page's LoadPlanChart, same plan, groups and observed samples) at the stage
 * width, for capture.
 */
export default function PlannedObservedLoadStage({ ctx }: { ctx: BlockContext; view: PlannedObservedLoadBlockView }) {
  const model = useMemo(() => (ctx.test ? plannedObservedLoadModel(ctx) : null), [ctx])
  if (!model || (model.plan.points.length === 0 && model.observed.length === 0)) return <p data-load-stage-empty="">No planned or observed load to draw.</p>
  return (
    <LoadPlanChart
      label="Planned and observed load"
      points={model.plan.points}
      totalSeconds={model.plan.totalSeconds}
      groups={model.groups}
      phases={model.plan}
      observed={model.observed}
      height={240}
    />
  )
}
