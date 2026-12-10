import ScalabilityCurve from '../charts/ScalabilityCurve'
import { reportScalability } from '../charts/scalabilityCurveModel'
import type { ScalabilityBlockView } from './scalability'
import type { BlockContext } from './types'

/** The scalability curve as a report block draws it: the page's card in the block's mode, without the page's "View as table" link. */
export default function ScalabilityStage({ ctx, view }: { ctx: BlockContext; view: ScalabilityBlockView }) {
  return <ScalabilityCurve scalability={reportScalability(ctx.report)} mode={view.mode ?? 'chart'} />
}
