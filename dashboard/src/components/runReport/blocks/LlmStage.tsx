import CapacitySweepPanel from '../../CapacitySweepPanel'
import { llmReport, type LlmBlockView } from './llm'
import type { BlockContext } from './types'

/**
 * The LLM panel's one chart, the capacity sweep's latency against offered
 * load, as RunReportLLMPanel draws it (CapacitySweepPanel), at the stage
 * width for capture. A run without a sweep draws nothing; its block is all
 * facts and tables.
 */
export default function LlmStage({ ctx }: { ctx: BlockContext; view: LlmBlockView }) {
  return <CapacitySweepPanel sweep={llmReport(ctx.report)?.capacity_sweep} />
}
