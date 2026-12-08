import SectionTimelineStageBody from './SectionTimelineStageBody'
import type { TimelineBlockView } from './timelineView'
import type { BlockContext } from './types'

export default function InfrastructureTimelineStage({ ctx, view }: { ctx: BlockContext; view: TimelineBlockView }) {
  return <SectionTimelineStageBody ctx={ctx} view={view} section="infrastructure" />
}
