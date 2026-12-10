// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'

import type { RunArchiveSOAPPayloadTimelineBucket } from '../../../types'
import { mount, unmountAll } from './__fixtures__/mount'
import { payloadSummary } from './connectionPayloadModel'
import PayloadCard from './PayloadCard'

afterEach(unmountAll)

function bucket(minute: number, request: number | undefined, response: number | undefined, overhead: number | null = 0.42): RunArchiveSOAPPayloadTimelineBucket {
  return { timestamp: new Date(Date.UTC(2026, 10, 2, 15, minute)).toISOString(), samples: 100, avg_request_payload_kb: request, avg_response_payload_kb: response, avg_envelope_overhead_kb: overhead ?? undefined }
}

describe('payloadSummary', () => {
  it('finds a constant payload within half a hundredth of a KB', () => {
    // 1.704 and 1.706 round to different hundredths but differ by 0.002 KB.
    expect(payloadSummary([bucket(0, 1.704, 1.01), bucket(1, 1.706, 1.0102)]).constant).toBe(true)
    expect(payloadSummary([bucket(0, 1.7, 1.01), bucket(1, 1.71, 1.01)]).constant).toBe(false)
    expect(payloadSummary(undefined).points).toEqual([])
  })

  it('does not call a payload constant while its envelope overhead varies', () => {
    expect(payloadSummary([bucket(0, 1.7, 1.01, 0.4), bucket(1, 1.7, 1.01, 0.9)]).constant).toBe(false)
    expect(payloadSummary([bucket(0, 1.7, 1.01, null), bucket(1, 1.7, 1.01, null)]).constant).toBe(true)
  })
})

describe('PayloadCard', () => {
  it('collapses a constant payload to one sentence', async () => {
    const container = await mount(<PayloadCard timeline={[bucket(0, 1.7, 1.01, null), bucket(1, 1.7, 1.01, null), bucket(2, 1.7, 1.01, null)]} />)
    expect(container.querySelector('.rr-payload-constant')?.textContent).toBe('Request 1.70 KB, response 1.01 KB, constant.')
    expect(container.querySelector('svg')).toBeNull()
  })

  it('names a constant envelope overhead in the sentence', async () => {
    const container = await mount(<PayloadCard timeline={[bucket(0, 1.7, 1.01), bucket(1, 1.7, 1.01)]} />)
    expect(container.querySelector('.rr-payload-constant')?.textContent).toBe('Request 1.70 KB, response 1.01 KB, envelope overhead 0.42 KB, constant.')
  })

  it('draws request, response and envelope overhead when the size changes', async () => {
    const container = await mount(<PayloadCard timeline={[bucket(0, 1.7, 1.01), bucket(1, 2.4, 1.3), bucket(2, 3.1, 1.5)]} />)
    expect(container.querySelectorAll('path.rr-payload-line')).toHaveLength(3)
    expect(container.querySelector('path.rr-payload-overhead')?.getAttribute('stroke-dasharray')).toBe('5 3')
    expect(container.querySelector('svg')?.getAttribute('aria-label')).toContain('Request 2.40 KB, response 1.27 KB on average')
  })

  it('draws a value between two gaps as a dot', async () => {
    const container = await mount(<PayloadCard timeline={[bucket(0, 1.7, 1.01), bucket(1, undefined, 1.3), bucket(2, 2.6, 1.5), bucket(3, undefined, 1.6)]} />)
    expect(container.querySelectorAll('circle.rr-payload-request')).toHaveLength(2)
    expect(container.querySelectorAll('circle.rr-payload-response')).toHaveLength(0)
  })

  it('is omitted without a SOAP payload timeline', async () => {
    const container = await mount(<PayloadCard timeline={[]} />)
    expect(container.innerHTML).toBe('')
  })
})
