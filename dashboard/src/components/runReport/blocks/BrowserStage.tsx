import { useMemo } from 'react'

import BrowserBreakdownChart from '../../BrowserBreakdownChart'
import { buildArchiveBrowserBreakdownSeries, getBrowserBreakdownChartCopy, getBrowserBreakdownSegmentLabel, getBrowserBreakdownTitle } from '../../browserBreakdownModel'
import { BROWSER_BLOCK_BREAKDOWN, browserBlockBreakdownData, type BrowserBlockView } from './browser'
import type { BlockContext } from './types'

/**
 * The browser summary's breakdown chart as the Time section draws it (the
 * page's own BrowserBreakdownChart, Device breakdown), for card.browser.
 */
export default function BrowserStage({ ctx }: { ctx: BlockContext; view: BrowserBlockView }) {
  const data = useMemo(() => browserBlockBreakdownData(ctx.report), [ctx.report])
  const series = useMemo(() => buildArchiveBrowserBreakdownSeries(), [])
  if (!data.length) return <p data-browser-stage-empty="">No browser breakdown to draw.</p>
  return (
    <BrowserBreakdownChart
      title={getBrowserBreakdownTitle(BROWSER_BLOCK_BREAKDOWN, 'Breakdown', 'LCP / INP / CLS')}
      copy={getBrowserBreakdownChartCopy(series)}
      data={data}
      series={series}
      segmentLabel={getBrowserBreakdownSegmentLabel(BROWSER_BLOCK_BREAKDOWN)}
    />
  )
}
