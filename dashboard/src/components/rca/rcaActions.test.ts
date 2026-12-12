import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { ReportAnnotations, ReportFinding } from '../../types'
import { ZERO_VERDICT_REVISION } from '../runReport/verdictRevision'
import { appendReportFinding, REPORT_ARCHIVE_UNAVAILABLE_MESSAGE } from './rcaActions'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../../hooks/apiClient', () => ({ request: mocks.request }))

const finding: ReportFinding = { id: '', title: 'Resource pressure', severity: 'minor', observed: 'Resource pressure explains Checkout p95 latency.', root_cause: 'Generated hypothesis #1 of root-cause analysis rca-1 (revision 2).' }
const annotations = (findings: ReportFinding[], updatedAt = '2026-10-09T12:00:00Z'): { annotations: ReportAnnotations; sections: [] } => ({
  annotations: { test_id: 'run-1', profile: 'engineer', title: '', prepared_by: '', executive_narrative: '', section_comments: {}, findings, updated_at: updatedAt, updated_by: 'pat' },
  sections: [],
})
const conflict = () => Object.assign(new Error('conflict'), { status: 409 })

describe('appendReportFinding', () => {
  beforeEach(() => mocks.request.mockReset())

  it('appends the finding to what is saved and retries a concurrent save', async () => {
    const other: ReportFinding = { id: 'f-1', title: 'Slow login', severity: 'major', observed: 'Login p95 rose.' }
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(conflict())
      .mockResolvedValueOnce(annotations([other], '2026-10-09T12:01:00Z'))
      .mockResolvedValueOnce(annotations([other, finding], '2026-10-09T12:02:00Z'))
    const saved = await appendReportFinding('run-1', 'engineer', finding)
    expect(saved.findings).toEqual([other, finding])
    const last = JSON.parse(mocks.request.mock.calls[3][1].body)
    expect(last.findings).toEqual([other, finding])
    expect(last.expected_updated_at).toBe('2026-10-09T12:01:00Z')
  })

  it('sends back the generated basis of each read, and none when the server gave none', async () => {
    const basis = { title: 'a'.repeat(64), section_comments: { sla: 'b'.repeat(64) } }
    const retryBasis = { executive_narrative: { population: 'action', digest: 'c'.repeat(64) } }
    mocks.request
      .mockResolvedValueOnce({ ...annotations([]), generated_basis: basis })
      .mockRejectedValueOnce(conflict())
      .mockResolvedValueOnce({ ...annotations([], '2026-10-09T12:01:00Z'), generated_basis: retryBasis })
      .mockResolvedValueOnce(annotations([finding], '2026-10-09T12:02:00Z'))
    await appendReportFinding('run-1', 'engineer', finding)
    expect(JSON.parse(mocks.request.mock.calls[1][1].body).generated_basis).toEqual(basis)
    expect(JSON.parse(mocks.request.mock.calls[3][1].body).generated_basis).toEqual(retryBasis)

    mocks.request.mockReset()
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockResolvedValueOnce(annotations([finding]))
    await appendReportFinding('run-1', 'engineer', finding)
    expect(JSON.parse(mocks.request.mock.calls[1][1].body)).not.toHaveProperty('generated_basis')
  })

  it('says the finding was not added, with the server\'s reason, when the run\'s archive could not be read just now (503), without retrying', async () => {
    const reason = 'the run\'s archived report could not be read to check the commentary against its generated text; nothing was saved, try again shortly. If the archive keeps failing, saves are no longer refused once 2 more failed attempts have been refused (counted by this controller): the commentary is then saved as sent, without this check, as for a run without an archive'
    const unavailable = Object.assign(new Error(reason), { status: 503, code: 'report_archive_unavailable' })
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(unavailable)
    await expect(appendReportFinding('run-1', 'engineer', finding)).rejects.toThrow(`The finding was not added: ${reason}.`)
    expect(mocks.request).toHaveBeenCalledTimes(2)
    // The error says nothing was saved, so callers do not treat it as an ambiguous failure.
    mocks.request.mockReset()
    mocks.request.mockResolvedValueOnce(annotations([])).mockRejectedValueOnce(unavailable)
    await expect(appendReportFinding('run-1', 'engineer', finding)).rejects.toMatchObject({ status: 503, code: 'report_archive_unavailable' })
  })

  it('falls back to a fixed message for a 503 without the archive code', async () => {
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(Object.assign(new Error('Service Unavailable'), { status: 503 }))
    await expect(appendReportFinding('run-1', 'engineer', finding)).rejects.toThrow(REPORT_ARCHIVE_UNAVAILABLE_MESSAGE)
  })

  it('does not add the finding twice when a refused save had kept it', async () => {
    // The commentary was saved, then the verdict check refused the request.
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(conflict())
      .mockResolvedValueOnce(annotations([finding], '2026-10-09T12:01:00Z'))
    const saved = await appendReportFinding('run-1', 'engineer', finding)
    expect(saved.findings).toEqual([finding])
    expect(mocks.request).toHaveBeenCalledTimes(3)
  })

  it('with checkExisting, returns a finding the server already holds without a second save (a retry after a lost answer)', async () => {
    mocks.request.mockResolvedValueOnce(annotations([finding], '2026-10-09T12:01:00Z'))
    const saved = await appendReportFinding('run-1', 'engineer', finding, undefined, { checkExisting: true })
    expect(saved.findings).toEqual([finding])
    expect(mocks.request).toHaveBeenCalledTimes(1)

    mocks.request.mockReset()
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockResolvedValueOnce(annotations([finding]))
    await appendReportFinding('run-1', 'engineer', finding, undefined, { checkExisting: true })
    expect(mocks.request).toHaveBeenCalledTimes(2)
  })

  it('expects the zero verdict revision when none was read, so a first sign-off saved meanwhile is not reverted', async () => {
    const verdictConflict = Object.assign(new Error('the analyst verdict changed'), { status: 409, code: 'verdict_conflict' })
    const signedOff = annotations([])
    signedOff.annotations = { ...signedOff.annotations, verdict_override: 'Pass', verdict_explanation: 'signed off', verdict_updated_at: '2026-10-09T12:00:30Z' }
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(verdictConflict)
      .mockResolvedValueOnce(signedOff)
      .mockResolvedValueOnce(annotations([finding], '2026-10-09T12:01:00Z'))
    await appendReportFinding('run-1', 'engineer', finding)
    const first = JSON.parse(mocks.request.mock.calls[1][1].body)
    expect(first.verdict_override).toBe('')
    expect(first.expected_verdict_updated_at).toBe(ZERO_VERDICT_REVISION)
    const retried = JSON.parse(mocks.request.mock.calls[3][1].body)
    expect(retried.verdict_override).toBe('Pass')
    expect(retried.verdict_explanation).toBe('signed off')
    expect(retried.expected_verdict_updated_at).toBe('2026-10-09T12:00:30Z')
  })

  it('does not collide on 409 when two analyst card findings share the same card title without root_cause', async () => {
    const firstTimelineFinding: ReportFinding = {
      id: '',
      title: 'Synchronized timeline',
      severity: 'minor',
      observed: 'Opening 2s ramp showed steady VUsers.',
      evidence: 'Captured from Synchronized timeline (Window 0:00:00–0:00:02 elapsed).',
    }
    const secondTimelineFinding: ReportFinding = {
      id: '',
      title: 'Synchronized timeline',
      severity: 'major',
      observed: 'Closing 10s window showed throughput drop.',
      evidence: 'Captured from Synchronized timeline (Window 0:01:50–0:02:00 elapsed).',
    }
    mocks.request
      .mockResolvedValueOnce(annotations([]))
      .mockRejectedValueOnce(conflict())
      .mockResolvedValueOnce(annotations([{ ...firstTimelineFinding, id: 'F-01' }], '2026-10-09T12:01:00Z'))
      .mockResolvedValueOnce(annotations([{ ...firstTimelineFinding, id: 'F-01' }, { ...secondTimelineFinding, id: 'F-02' }], '2026-10-09T12:02:00Z'))

    const saved = await appendReportFinding('run-1', 'engineer', secondTimelineFinding)
    expect(mocks.request).toHaveBeenCalledTimes(4)
    expect(saved.findings).toHaveLength(2)
    expect(JSON.parse(mocks.request.mock.calls[3][1].body).findings).toEqual([
      { ...firstTimelineFinding, id: 'F-01' },
      secondTimelineFinding,
    ])
  })
})
