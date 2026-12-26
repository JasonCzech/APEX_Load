// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { RcaAssessment, RcaChartSeries, RcaHypothesisChart } from '../../types/rca'
import RcaEvidenceChart from './RcaEvidenceChart'
import RcaTimeline from './RcaTimeline'
import { rcaHypothesisAnnotation, rcaHypothesisNoteDraft } from './rcaActions'
import { formatRcaTime, normalizeRcaAssessment, rcaHypothesisAnomalies, rcaOnsetText, rcaTimelineOverlays } from './rcaModel'
import { rcaTestAssessment } from './rcaTestFixture'

// throughout is the fixture's assessment with a latency that differed from the
// baseline run from the first moment its load level was judged.
function throughout(): RcaAssessment {
  const a = rcaTestAssessment()
  const symptom = a.anomalies[1]
  return normalizeRcaAssessment({
    ...a, anomalies: a.anomalies.map(item => item === symptom ? { ...item, scope: 'load' as const } : item),
    detection: { ...a.detection, params: { ...a.detection?.params, level_settle_ns: 30e9 }, levels: [{ start: symptom.onset, end: symptom.end }] } as unknown as RcaAssessment['detection'],
  })
}
const THROUGHOUT = 'already differed from the baseline run when first judged, at'

describe('the charts of a hypothesis', () => {
  let container: HTMLDivElement
  let root: Root
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })
  const items = () => Array.from(container.querySelectorAll('.rca-timeline-markers li')).map(li => li.textContent)

  it('says that a change was there throughout, wherever its onset would be told', () => {
    const a = throughout()
    const symptom = a.anomalies[1]
    act(() => root.render(<RcaTimeline assessment={a} history={[]} anomalies={rcaHypothesisAnomalies(a.hypotheses[0], a.anomalies)} phases={[]} validity={[]} window={null} />))
    const [told, cause] = items()
    expect(told).toContain(`; it ${THROUGHOUT} ${formatRcaTime(symptom.onset)}`)
    expect(cause).toContain(` from ${formatRcaTime(a.anomalies[0].onset)}`)
    const mark = rcaTimelineOverlays(a).find(o => o.id === `anomaly-${symptom.id}`)!
    expect(mark.label).toContain(`+300 ms, ${THROUGHOUT}`)
    expect(rcaTimelineOverlays(a).find(o => o.id === `anomaly-${a.anomalies[0].id}`)!.label).not.toContain(THROUGHOUT)
    const note = rcaHypothesisNoteDraft(a.hypotheses[0], a, 'link')
    expect(note).toContain(`+300 ms, ${THROUGHOUT} ${formatRcaTime(symptom.onset)}`)
    expect(note).toContain(` from ${formatRcaTime(a.anomalies[0].onset)}`)
    expect(rcaHypothesisAnnotation(a.hypotheses[0], a)!.text).toContain('It did not begin here: Checkout · p95 latency already differed from the baseline run when first judged.')
    expect(rcaHypothesisAnnotation(a.hypotheses[0], rcaTestAssessment())!.text).not.toContain('did not begin')
    expect(rcaOnsetText(a, symptom, formatRcaTime)).toBe(`Already${THROUGHOUT.slice('already'.length)} ${formatRcaTime(symptom.onset)} ± 10 s`)
  })

  it('says which span the evidence chart draws, and which axis does not start at zero', () => {
    const series = (title: string, values: number[], extra: Partial<RcaChartSeries> = {}): RcaChartSeries => ({ role: 'cause', series: title, role_title: 'Cause', title, unit: 'ms', values, ...extra })
    const chart: RcaHypothesisChart = {
      hypothesis_id: 'h', start: '2026-10-05T12:00:00Z', step_ms: 10_000,
      series: [
        series('narrow', [500, 540], { onset: '2026-10-05T12:00:10Z' }), series('wide', [100, 540], { onset: '2026-10-05T12:00:10Z' }),
        series('steady', [500, 540]), series('below', [-540, -500], { onset: '2026-10-05T12:00:10Z', changed_throughout: true }),
      ],
    }
    act(() => root.render(<RcaEvidenceChart chart={chart} />))
    const titles = Array.from(container.querySelectorAll('.rca-timeline-axis')).map(p => p.textContent)
    expect(titles).toEqual(['Cause: narrow (ms); the axis starts at 490, not at 0', 'Cause: wide (ms)', 'Cause: steady (ms)', 'Cause: below (ms)'])
    expect(items().map(text => text!.includes('the axis starts at 490, not at 0'))).toEqual([true, false, false, false])
    expect(items()[0]).toContain('it began to change at')
    expect(items()[3]).toContain(THROUGHOUT)
    expect(container.textContent).toContain(`Always drawn from ${formatRcaTime('2026-10-05T12:00:00Z')} to ${formatRcaTime('2026-10-05T12:00:10Z')}, whatever time window is chosen above.`)
  })
})
