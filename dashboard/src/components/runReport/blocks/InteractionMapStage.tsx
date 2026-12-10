import { useEffect, useState } from 'react'

import { HeatmapGrid } from '../BrowserInteractionsPanel'
import type { BrowserInteractionHeatmap } from '../browserInteractionsModel'
import { drawnHeatmaps, loadInteractionAnalysis, type InteractionMapBlockView } from './interactionMap'
import type { BlockContext } from './types'

/**
 * The interaction heatmaps as the Browser area draws them (the panel's own
 * HeatmapGrid), one per map with pointer gestures, for card.interaction_map.
 * The analysis is the one the snapshot reads (one request per capture).
 */
export default function InteractionMapStage({ ctx }: { ctx: BlockContext; view: InteractionMapBlockView }) {
  const [maps, setMaps] = useState<BrowserInteractionHeatmap[] | null>(null)
  useEffect(() => {
    let live = true
    loadInteractionAnalysis(ctx).then(analysis => {
      if (live) setMaps(drawnHeatmaps(analysis))
    }, () => {
      // The snapshot reports the failure; the stage has nothing to draw.
      if (live) setMaps([])
    })
    return () => {
      live = false
    }
  }, [ctx])
  if (maps === null) return <p role="status">Loading interaction patterns…</p>
  if (!maps.length) return <p data-interaction-stage-empty="">No heatmap to draw.</p>
  return (
    <div className="interaction-heatmaps">
      {maps.map(map => <figure key={map.key} data-heatmap={map.key}><HeatmapGrid map={map} /></figure>)}
    </div>
  )
}
