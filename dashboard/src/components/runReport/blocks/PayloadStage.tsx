import PayloadCard from '../charts/PayloadCard'
import type { PayloadBlockView } from './payload'
import type { BlockContext } from './types'

/** The Message size card as the page draws it, at the stage width (it has no view). */
export default function PayloadStage({ ctx }: { ctx: BlockContext; view: PayloadBlockView }) {
  return <PayloadCard timeline={ctx.report?.soap_payload_timeline} runStartMs={ctx.runStartMs} />
}
