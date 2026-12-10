// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from 'vitest'

import type { RunArchiveSOAPPayloadTimelineBucket } from '../../../types'
import { mount, unmountAll } from '../charts/__fixtures__/mount'
import type { CapturedFigure, FigureMeta } from './captureFigure'
import { payloadBlock, snapshotPayload } from './payload'
import PayloadStage from './PayloadStage'
import { context, RUN_START } from './timeErrorsTestFixtures'

afterEach(unmountAll)

const bucket = (minute: number, request: number, response: number, overhead = 0.42): RunArchiveSOAPPayloadTimelineBucket => ({
  timestamp: new Date(RUN_START + minute * 60_000).toISOString(), samples: 100, avg_request_payload_kb: request, avg_response_payload_kb: response, avg_envelope_overhead_kb: overhead,
})

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const fakeCapture = vi.fn(async (svg: SVGSVGElement, meta?: FigureMeta): Promise<CapturedFigure> => ({
  svg_b64: '', png_b64: 'iVBORw0KGgo=', width: 640, height: 160, pngWidth: 1280, pngHeight: 320,
}))

describe('payload block', () => {
  it('captures the varying payload chart from the stage with its alt text and a summary table', async () => {
    const ctx = context({ soap_payload_timeline: [bucket(0, 1.7, 1.01), bucket(1, 2.4, 1.3), bucket(2, 3.1, 1.5)] })
    const host = await mount(<PayloadStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotPayload(ctx, host, { capture: fakeCapture })
    expect(snapshot.figures).toHaveLength(1)
    expect(snapshot.figures?.[0].title).toBe('Message size')
    expect(snapshot.figures?.[0].alt).toContain('Request 2.40 KB, response 1.27 KB on average')
    expect(fakeCapture.mock.calls[0][1]?.legend?.map(item => item.label)).toEqual(['Request', 'Response', 'Envelope overhead'])
    const table = snapshot.tables?.[0]
    expect(table?.columns.map(column => column.label)).toEqual(['Series', 'Average', 'Least', 'Most', 'Intervals'])
    expect(table?.rows[0]).toEqual(['Request', '2.40 KB', '1.70 KB', '3.10 KB', '3'])
    expect(snapshot.scope).toBe('Whole run · SOAP messages')
  })

  it('states a constant payload as the card\'s one sentence, with no figure', async () => {
    const ctx = context({ soap_payload_timeline: [bucket(0, 1.7, 1.01), bucket(1, 1.7, 1.01)] })
    const host = await mount(<PayloadStage ctx={ctx} view={{}} />)
    const snapshot = await snapshotPayload(ctx, host, { capture: fakeCapture })
    expect(snapshot.facts).toEqual([{ label: 'Message size', value: 'Request 1.70 KB, response 1.01 KB, envelope overhead 0.42 KB, constant.', tone: 'neutral' }])
    expect(snapshot.figures).toEqual([])
    expect(snapshot.tables).toEqual([])
  })

  it('is unavailable without a SOAP payload timeline', () => {
    expect(payloadBlock.available(context({}))).toBe(false)
    expect(payloadBlock.available(context(null))).toBe(false)
    expect(payloadBlock.toDefinitionView({})).toBeUndefined()
  })
})
