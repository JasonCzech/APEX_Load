import { useMemo } from 'react'

import LoadImpactHeatmap from '../../LoadImpactHeatmap'
import { LOAD_IMPACT_EMPTY, LOAD_IMPACT_SUBTITLE, LOAD_IMPACT_TITLE, loadImpactPoints, type LoadImpactBlockView } from './loadImpact'
import type { BlockContext } from './types'

/**
 * Load impact as a report block draws it: the 2D heatmap TestExecutionArchive
 * mounts on the page, over the block's window. It opens in 2D, so the 3D
 * view is never loaded; the capture reads its 2D summary SVG.
 */
export default function LoadImpactStage({ ctx, view }: { ctx: BlockContext; view: LoadImpactBlockView }) {
  const points = useMemo(() => loadImpactPoints(ctx, view).points, [ctx, view])
  return (
    <LoadImpactHeatmap
      runId={ctx.testId}
      points={points}
      title={LOAD_IMPACT_TITLE}
      subtitle={LOAD_IMPACT_SUBTITLE}
      emptyMessage={LOAD_IMPACT_EMPTY}
    />
  )
}
