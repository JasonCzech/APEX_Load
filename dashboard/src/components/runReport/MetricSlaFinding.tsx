import { countMetricSlaResults, metricSlaFindingSentence } from '../metricSlaModel'
import type { MetricSLAResult } from '../../types/metricSla'

/**
 * The Run Report findings line for metric SLAs: one sentence when any failed,
 * breached a warning limit or could not be evaluated, with a jump to the
 * scoreboard. Renders nothing otherwise.
 */
export default function MetricSlaFinding({ results, onReview }: { results: readonly MetricSLAResult[]; onReview: () => void }) {
  const sentence = metricSlaFindingSentence(countMetricSlaResults(results))
  if (!sentence) return null
  return (
    <p>
      {sentence}{' '}
      <button type="button" className="btn btn-secondary btn-sm" onClick={onReview}>
        Review metric SLAs
      </button>
    </p>
  )
}
