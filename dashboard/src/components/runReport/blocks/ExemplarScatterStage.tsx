import { useMemo } from 'react'

import ExemplarScatter from '../charts/ExemplarScatter'
import { exemplarScatterQuery, type ExemplarScatterBlockView } from './exemplarScatter'
import type { BlockContext } from './types'

const inspectNothing = () => {}

/**
 * The exemplar scatter as the page draws it, at the stage width: the same
 * population, items, window, VUsers range, groups, limit and run start the
 * page hands it, from the block's view. It loads its samples through the
 * page's API.
 */
export default function ExemplarScatterStage({ ctx, view }: { ctx: BlockContext; view: ExemplarScatterBlockView }) {
  const query = useMemo(() => exemplarScatterQuery(ctx, view), [ctx, view])
  return (
    <ExemplarScatter
      testId={ctx.testId}
      population={ctx.population}
      name={query.name}
      names={query.names}
      from={query.from}
      to={query.to}
      vusersMin={query.vusersMin}
      vusersMax={query.vusersMax}
      vuserGroups={query.vuserGroups}
      slaMs={ctx.goalConfig?.p95_latency_ms}
      runStartMs={query.origin}
      onInspect={inspectNothing}
    />
  )
}
