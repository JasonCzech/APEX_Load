import { useMemo } from 'react'

import RunShapeStrip from '../charts/RunShapeStrip'
import { runShapeInputs, type RunShapeBlockView } from './runShape'
import type { BlockContext } from './types'

/** The run-shape strip as a report block draws it: the page's card over the block's window, with no click target. */
export default function RunShapeStage({ ctx, view }: { ctx: BlockContext; view: RunShapeBlockView }) {
  const inputs = useMemo(() => runShapeInputs(ctx, view), [ctx, view])
  return (
    <RunShapeStrip
      history={inputs.history}
      slaMs={ctx.goalConfig?.p95_latency_ms}
      errorLimitPct={ctx.goalConfig?.max_error_pct}
      runStartMs={ctx.runStartMs}
      sustainedWindows={inputs.bands}
    />
  )
}
