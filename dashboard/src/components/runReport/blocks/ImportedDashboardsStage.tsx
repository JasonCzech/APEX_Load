import { useEffect, useState } from 'react'

import PrometheusPanelCard from '../../PrometheusPanelCard'
import { drawnImportedPanels, loadImportedDashboards, type DrawnPanel, type ImportedDashboardsBlockView } from './importedDashboards'
import type { BlockContext } from './types'

/**
 * The imported dashboards' time-series panels as the Infrastructure section
 * draws them (the page's own PrometheusPanelCard, baseline overlaid), one
 * per panel at the stage width, for card.imported_dashboards. The panels are
 * the ones the snapshot reads (one request per capture).
 */
export default function ImportedDashboardsStage({ ctx }: { ctx: BlockContext; view: ImportedDashboardsBlockView }) {
  const [panels, setPanels] = useState<DrawnPanel[] | null>(null)
  useEffect(() => {
    let live = true
    loadImportedDashboards(ctx).then(data => {
      if (live) setPanels(drawnImportedPanels(data))
    }, () => {
      // The snapshot reports the failure; the stage has nothing to draw.
      if (live) setPanels([])
    })
    return () => {
      live = false
    }
  }, [ctx])
  if (panels === null) return <p role="status">Loading imported dashboards…</p>
  if (!panels.length) return <p data-imported-stage-empty="">No time-series panel to draw.</p>
  return (
    <div className="imported-dashboards-report">
      {panels.map(({ key, panel, baseline }) => (
        <div key={key} data-imported-panel={key}>
          <PrometheusPanelCard
            title={panel.title}
            unit={panel.unit}
            kind={panel.kind}
            series={panel.series}
            value={panel.value}
            error={panel.error}
            thresholds={panel.thresholds}
            baselineSeries={baseline?.series}
            baselineValue={baseline?.value}
            height={Math.max(140, Math.min(460, (panel.grid_pos?.h ?? 8) * 22))}
          />
        </div>
      ))}
    </div>
  )
}
