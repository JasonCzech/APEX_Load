import { describe, expect, it } from 'vitest'

import { provisionalReadingFixture as reading } from './provisionalReadingFixture'
import { parseProvisionalReading, provisionalReadingFromMessage, withProvisionalReading } from './provisionalReadingModel'

// Every source file but tests and generated ones, to see who names a reading.
const sources = import.meta.glob<string>(['../**/*.{ts,tsx}', '!../**/*.test.{ts,tsx}', '!../types/generated/**'], { query: '?raw', import: 'default', eager: true })

describe('provisional readings', () => {
  it('takes only a reading of the run the page shows', () => {
    const data = reading()
    expect(provisionalReadingFromMessage({ type: 'rca_provisional', data }, 'run-1')?.sequence).toBe(1)
    expect(provisionalReadingFromMessage({ type: 'metrics_update', data }, 'run-1')).toBeUndefined()
    expect(provisionalReadingFromMessage({ type: 'rca_provisional', data }, 'run-2')).toBeUndefined()
    for (const broken of [undefined, 'text', {}, { ...data, schema_version: 'apexload.root_cause.v2' }, { ...data, state: 'verdict' }, { ...data, generation: '1' }, { ...data, level: undefined }, { ...data, level: { ...data.level, end: 'soon' } }]) {
      expect(parseProvisionalReading(broken, 'run-1')).toBeUndefined()
    }
  })

  it('shows no explanation that claims more than low confidence, and fills absent lists', () => {
    const claimed = reading({ possible_explanations: [{ title: 'Sure', confidence: 'high', reasons: [], evidence: [] }] })
    expect(parseProvisionalReading(claimed, 'run-1')?.possible_explanations).toEqual([])
    const bare = { ...reading(), changes: null, possible_explanations: null, missing_evidence: null, validity: null }
    expect(parseProvisionalReading(bare, 'run-1')).toMatchObject({ changes: [], possible_explanations: [], missing_evidence: [], validity: undefined })
  })

  it('orders readings by level, also when sequences start again, and holds at most five', () => {
    const level = (minute: number) => ({ ...reading().level, end: `2026-12-20T10:${minute}:00Z` })
    let held = withProvisionalReading([], reading({ sequence: 4, level: level(10) }))
    held = withProvisionalReading(held, reading({ sequence: 4, level: level(10) }))
    expect(held).toHaveLength(1)
    held = withProvisionalReading(held, reading({ sequence: 1, level: level(20) }))
    expect(held.map(item => item.sequence)).toEqual([1, 4])
    for (let i = 2; i < 8; i += 1) held = withProvisionalReading(held, reading({ sequence: i, level: level(20 + i) }))
    expect(held.map(item => item.sequence)).toEqual([7, 6, 5, 4, 3])
    // A controller that takes the run over raises the generation; what was read before stays.
    const adopted = withProvisionalReading(held, reading({ generation: 2, sequence: 1, level: level(40) }))
    expect(adopted.map(item => `${item.generation}:${item.sequence}`)).toEqual(['2:1', '1:7', '1:6', '1:5', '1:4'])
  })

  // Nothing provisional may reach SLAs, alerts, reports, exports or history.
  it('is named only by the code that receives and shows it', () => {
    const naming = Object.entries(sources)
      .filter(([, text]) => /provisional-?_?(reading|analysis)|rca_provisional|RCAProvisional|root_cause_provisional/i.test(text))
      .map(([path]) => path.replace(/^.*\//, ''))
      .sort()
    expect(naming).toEqual([
      'CommandCenterPrototype.tsx',
      'ProvisionalReadingPanel.tsx',
      'provisionalReading.ts',
      'provisionalReadingFixture.ts',
      'provisionalReadingModel.ts',
      'useExecutionMetricsStream.ts',
      'useProvisionalReadingApi.ts',
      'useProvisionalReadings.ts',
    ])
    const page = Object.entries(sources).find(([path]) => path.endsWith('/CommandCenterPrototype.tsx'))?.[1] ?? ''
    const uses = page.split('\n').filter(line => /\bprovisional\.|\bprovisionalReading\b/.test(line)).map(line => line.trim())
    expect(uses).toEqual([
      expect.stringContaining('= useExecutionMetricsStream('),
      expect.stringContaining('const provisional = useProvisionalReadings('),
      'analysisArrived={provisional.replaced}',
      '{liveMode && <span className="sr-only" aria-live="polite">{provisionalAnnouncement(provisional.readings[0])}</span>}',
      '{liveMode && provisional.waiting && <p className="command-control-readonly">{PROVISIONAL_WAITING[provisional.waiting]}</p>}',
      '{liveMode && provisional.readings.length > 0 && (',
      '<ProvisionalReadingPanel readings={provisional.readings} ended={provisional.ended} />',
    ])
  })
})
