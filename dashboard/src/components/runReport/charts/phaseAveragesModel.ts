import type { RunArchiveTimeAnatomy } from '../../../types/timeAnatomy'

/**
 * A request phase's average over every request the time anatomy tracked,
 * weighted by each request's samples: the run figure for the phases the
 * report-level network summary does not carry (download, unsplit). Undefined
 * without anatomy samples.
 */
export function anatomyPhaseAverage(anatomy: RunArchiveTimeAnatomy | null | undefined, phase: 'download' | 'unsplit'): number | undefined {
  let weighted = 0
  let samples = 0
  for (const transaction of anatomy?.transactions ?? []) {
    for (const request of transaction.requests ?? []) {
      const avg = request.phases?.[phase]?.avg_ms
      if (typeof avg !== 'number' || !Number.isFinite(avg) || !(request.samples > 0)) continue
      weighted += avg * request.samples
      samples += request.samples
    }
  }
  return samples > 0 ? weighted / samples : undefined
}
