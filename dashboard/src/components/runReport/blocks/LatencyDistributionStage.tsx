import { useMemo } from 'react'

import LatencyDistribution from '../charts/LatencyDistribution'
import { latencyDistributionScope, type LatencyDistributionBlockView } from './latencyDistribution'
import type { BlockContext } from './types'

/**
 * The latency distribution as a report block draws it: the page's card for
 * the block's scope and window, in the block's view. The card asks for its
 * data itself (useApi: the stage is drawn inside the page's providers).
 */
export default function LatencyDistributionStage({ ctx, view }: { ctx: BlockContext; view: LatencyDistributionBlockView }) {
  const scope = useMemo(() => latencyDistributionScope(ctx, view), [ctx, view])
  return (
    <LatencyDistribution
      testId={ctx.testId}
      population={scope.population}
      name={scope.name}
      from={scope.from}
      to={scope.to}
      slaMs={ctx.goalConfig?.p95_latency_ms}
      runStartMs={ctx.runStartMs}
      mode={view.mode ?? 'histogram'}
    />
  )
}
