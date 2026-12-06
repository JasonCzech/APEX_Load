// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import {
  METRIC_SLA_EMPTY_FINAL_RETRIES,
  METRIC_SLA_LIVE_POLL_MS,
  METRIC_SLA_MAX_BACKOFF_MS,
  METRIC_SLA_PENDING_LIMIT_MS,
  METRIC_SLA_PENDING_RETRY_MS,
  METRIC_SLA_TERMINAL_FAILURE_RETRIES,
  METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES,
  METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS,
  METRIC_SLA_UNFROZEN_SLOW_POLL_MS,
  hasMetricSlaStatus,
  judgedMetricSlas,
  useMetricSlaLiveStatus,
  type MetricSlaLiveStatus,
} from './useMetricSlaLiveStatus'

const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLElement; let root: Root
let state: MetricSlaLiveStatus
let hidden = false
const sla = { id: 'lat', family: 'network_latency', metric: 'latency_ms', unit: 'ms', statistic: 'avg', comparator: 'lte', threshold: 100, severity: 'fail', enabled: true, provenance: 'system_default' }
const live = (status = 'pass') => ({ metric_slas: [sla], metric_slas_frozen: true, metric_sla_results: [{ sla, status }], metric_sla_provisional: { evaluated_through: '2026-12-05T10:00:00Z', complete: true } })
const final = (status = 'pass') => ({ metric_slas: [sla], metric_slas_frozen: true, metric_sla_results: [{ sla, status }] })
const failure = (status: number, code?: string) => Object.assign(new Error(`HTTP ${status}`), { status, code })

function Probe({ testId, status }: { testId?: string; status?: string }) { state = useMetricSlaLiveStatus(testId, status); return null }
const render = (testId: string | undefined, status: string | undefined) => act(async () => root.render(<Probe testId={testId} status={status} />))
const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
const setHidden = async (value: boolean) => { hidden = value; await act(async () => { document.dispatchEvent(new Event('visibilitychange')) }) }

beforeEach(() => {
  vi.useFakeTimers()
  request.mockReset()
  hidden = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  container = document.createElement('div'); root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  vi.useRealTimers()
  delete (document as unknown as { hidden?: boolean }).hidden
})

it('asks for nothing without a run', async () => {
  await render(undefined, 'RUNNING')
  expect(request).not.toHaveBeenCalled()
  expect(state).toMatchObject({ slas: [], results: [], loaded: false, final: false })
})

it('polls every 15 seconds while the run is active', async () => {
  request.mockResolvedValue(live())
  await render('run 1', 'RUNNING')
  expect(request).toHaveBeenCalledTimes(1)
  expect(request).toHaveBeenCalledWith('/tests/run%201/sla-status', expect.objectContaining({ signal: expect.any(AbortSignal) }))
  expect(state).toMatchObject({ frozen: true, final: false, preparing: false, loaded: true, provisional: { complete: true } })
  expect(state.results).toHaveLength(1)
  await advance(METRIC_SLA_LIVE_POLL_MS - 1)
  expect(request).toHaveBeenCalledTimes(1)
  await advance(1)
  expect(request).toHaveBeenCalledTimes(2)
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(3)
})

it('stops polling a started run that has no metric SLAs', async () => {
  request.mockResolvedValue({ metric_slas: [], metric_slas_frozen: true })
  await render('run-1', 'RUNNING')
  await advance(METRIC_SLA_LIVE_POLL_MS * 4)
  expect(request).toHaveBeenCalledTimes(1)
})

it('pauses while the tab is hidden and resumes when it is shown', async () => {
  request.mockResolvedValue(live())
  await render('run-1', 'RUNNING')
  await setHidden(true)
  await advance(METRIC_SLA_LIVE_POLL_MS * 3)
  expect(request).toHaveBeenCalledTimes(1)
  await setHidden(false)
  expect(request).toHaveBeenCalledTimes(2)
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(3)
})

it('fetches once more when the run ends and then stops', async () => {
  request.mockResolvedValueOnce(live()).mockResolvedValueOnce({ metric_slas: [sla], metric_slas_frozen: true, metric_sla_results: [{ sla, status: 'fail' }] })
  await render('run-1', 'RUNNING')
  expect(state.final).toBe(false)
  await render('run-1', 'COMPLETE')
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ final: true, preparing: false, provisional: undefined })
  expect(state.results[0].status).toBe('fail')
  await advance(METRIC_SLA_LIVE_POLL_MS * 4)
  expect(request).toHaveBeenCalledTimes(2)
})

it('waits out a final verdict that is still being prepared, backing off from five seconds', async () => {
  const pending = failure(503, 'sla_status_pending')
  request.mockRejectedValueOnce(pending).mockRejectedValueOnce(pending).mockResolvedValueOnce(final())
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ preparing: true, final: false, ended: true, unavailable: false, error: '' })
  await advance(METRIC_SLA_PENDING_RETRY_MS - 1)
  expect(request).toHaveBeenCalledTimes(1)
  await advance(1)
  expect(request).toHaveBeenCalledTimes(2)
  expect(state.preparing).toBe(true)
  await advance(METRIC_SLA_PENDING_RETRY_MS)
  expect(request).toHaveBeenCalledTimes(2)
  await advance(METRIC_SLA_PENDING_RETRY_MS)
  expect(request).toHaveBeenCalledTimes(3)
  expect(state).toMatchObject({ preparing: false, final: true, ended: true })
})

it('does not read another 503 on a finished run as a verdict being prepared', async () => {
  request.mockRejectedValueOnce(failure(503)).mockResolvedValueOnce(final())
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ preparing: false, final: false, ended: true })
  expect(state.error).toContain('503')
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(state).toMatchObject({ final: true, error: '' })
})

it('asks a finished run again when it answers with its SLAs but no results, then says none are available', async () => {
  request.mockResolvedValue({ metric_slas: [sla], metric_slas_frozen: true })
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: false, preparing: true, unavailable: false, ended: true })
  expect(state.slas).toHaveLength(1)
  await advance(METRIC_SLA_MAX_BACKOFF_MS * METRIC_SLA_EMPTY_FINAL_RETRIES)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_EMPTY_FINAL_RETRIES + 1)
  expect(state).toMatchObject({ final: false, preparing: false, unavailable: true, ended: true })
  expect(hasMetricSlaStatus(state)).toBe(true)
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_EMPTY_FINAL_RETRIES + 1)
})

it('takes late final results after an empty answer', async () => {
  request.mockResolvedValueOnce({ metric_slas: [sla], metric_slas_frozen: true }).mockResolvedValueOnce(final('fail'))
  await render('run-1', 'COMPLETE')
  await advance(METRIC_SLA_PENDING_RETRY_MS)
  expect(state).toMatchObject({ final: true, preparing: false, unavailable: false })
  expect(state.results[0].status).toBe('fail')
})

it('a finished run with no metric SLAs is final at once', async () => {
  request.mockResolvedValue({ metric_slas: [], metric_slas_frozen: true })
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: true, unavailable: false })
  expect(hasMetricSlaStatus(state)).toBe(false)
  await advance(METRIC_SLA_MAX_BACKOFF_MS)
  expect(request).toHaveBeenCalledTimes(1)
})

it('gives up on a finished run after a bounded number of failed refreshes', async () => {
  request.mockResolvedValueOnce(live())
  await render('run-1', 'RUNNING')
  request.mockRejectedValue(new Error('network down'))
  await render('run-1', 'COMPLETE')
  // The provisional rows are kept, but a finished run never reports them as provisional or final.
  expect(state).toMatchObject({ final: false, ended: true, preparing: false, provisional: undefined })
  expect(state.results).toHaveLength(1)
  expect(state.error).toContain('network down')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * (METRIC_SLA_TERMINAL_FAILURE_RETRIES + 2))
  expect(request).toHaveBeenCalledTimes(1 + METRIC_SLA_TERMINAL_FAILURE_RETRIES + 1)
  expect(state).toMatchObject({ final: false, unavailable: true })
  expect(state.error).toContain('network down')
})

it('gives up sooner when the server fails a finished run, which may be for good', async () => {
  request.mockRejectedValue(failure(500))
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: false, ended: true, preparing: false, unavailable: false })
  expect(state.error).toContain('500')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 4)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES)
  expect(state).toMatchObject({ final: false, preparing: false, unavailable: true })
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 4)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES)
})

it.each([502, 503, 504])('retries a %i from a proxy on a finished run like a lost connection', async status => {
  request.mockRejectedValue(failure(status))
  await render('run-1', 'COMPLETE')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES)
  expect(request.mock.calls.length).toBeGreaterThan(METRIC_SLA_TERMINAL_SERVER_ERROR_TRIES)
  expect(state).toMatchObject({ final: false, preparing: false, unavailable: false })
  expect(state.error).toContain(String(status))
  await advance(METRIC_SLA_MAX_BACKOFF_MS * (METRIC_SLA_TERMINAL_FAILURE_RETRIES + 2))
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_TERMINAL_FAILURE_RETRIES + 1)
  expect(state).toMatchObject({ final: false, unavailable: true })
})

it('waits out "being prepared" for about 40 minutes, then says the final results are not available', async () => {
  request.mockRejectedValue(failure(503, 'sla_status_pending'))
  await render('run-1', 'COMPLETE')
  await advance(39 * 60_000)
  expect(state).toMatchObject({ preparing: true, unavailable: false })
  await advance(METRIC_SLA_PENDING_LIMIT_MS - 39 * 60_000 + METRIC_SLA_MAX_BACKOFF_MS * 2)
  expect(state).toMatchObject({ preparing: false, unavailable: true, final: false, error: '' })
  const calls = request.mock.calls.length
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 4)
  expect(request).toHaveBeenCalledTimes(calls)
})

it('does not carry a failure from while the run ran over to the finished run before it answers', async () => {
  request.mockRejectedValueOnce(new Error('boom'))
  await render('run-1', 'RUNNING')
  expect(state.error).toContain('boom')
  request.mockReturnValueOnce(new Promise(() => {}))
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ ended: true, final: false, preparing: false, unavailable: false, error: '' })
})

it.each([401, 403, 404])('stops asking after a %i refusal', async status => {
  request.mockRejectedValue(failure(status))
  await render('run-1', 'RUNNING')
  expect(state.error).toContain(String(status))
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(1)
  await render('run-1', 'COMPLETE')
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ unavailable: true, final: false })
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(2)
})

it('keeps asking after a rate limit, and caps the back-off at two minutes while the run is active', async () => {
  request.mockRejectedValue(failure(429))
  await render('run-1', 'RUNNING')
  for (let attempt = 0; attempt < 8; attempt += 1) await advance(METRIC_SLA_MAX_BACKOFF_MS)
  const calls = request.mock.calls.length
  expect(calls).toBeGreaterThan(8)
  // Once capped, exactly one more attempt per two minutes.
  await advance(METRIC_SLA_MAX_BACKOFF_MS)
  expect(request).toHaveBeenCalledTimes(calls + 1)
  await advance(METRIC_SLA_MAX_BACKOFF_MS)
  expect(request).toHaveBeenCalledTimes(calls + 2)
})

it('discards an in-progress answer that arrives after the run has ended', async () => {
  let resolveLive!: (value: unknown) => void
  request.mockResolvedValueOnce(live()).mockReturnValueOnce(new Promise(resolve => { resolveLive = resolve })).mockResolvedValueOnce(final('fail'))
  await render('run-1', 'RUNNING')
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(2)
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: true, ended: true })
  await act(async () => { resolveLive(live('pass')) })
  expect(state).toMatchObject({ final: true, provisional: undefined })
  expect(state.results[0].status).toBe('fail')
  await advance(METRIC_SLA_LIVE_POLL_MS * 4)
  expect(request).toHaveBeenCalledTimes(3)
})

it('waits for the tab to be shown when it mounts hidden', async () => {
  request.mockResolvedValue(live())
  hidden = true
  await render('run-1', 'RUNNING')
  await advance(METRIC_SLA_LIVE_POLL_MS * 2)
  expect(request).not.toHaveBeenCalled()
  await setHidden(false)
  expect(request).toHaveBeenCalledTimes(1)
})

it('keeps polling a run whose set is frozen whatever its status is called', async () => {
  request.mockResolvedValue(live())
  await render('run-1', 'SHAKEOUT')
  expect(state).toMatchObject({ frozen: true, provisional: { complete: true } })
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(2)
})

it('keeps polling a frozen run that has not been called started after a failed refresh', async () => {
  request.mockResolvedValueOnce(live()).mockRejectedValueOnce(new Error('boom')).mockResolvedValue(live('fail'))
  await render('run-1', 'SHAKEOUT_REVIEW')
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(2)
  expect(state.error).toContain('boom')
  expect(state.results).toHaveLength(1)
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(3)
  expect(state).toMatchObject({ error: '', frozen: true })
  expect(state.results[0].status).toBe('fail')
})

it('retries a frozen run whose first answer after a status change fails', async () => {
  request.mockResolvedValueOnce(live())
  await render('run-1', 'SHAKEOUT')
  request.mockRejectedValueOnce(new Error('boom')).mockResolvedValue(live())
  await render('run-1', 'PENDING')
  expect(request).toHaveBeenCalledTimes(2)
  expect(state.error).toContain('boom')
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(3)
  expect(state.error).toBe('')
})

it('slows to a two-minute poll for an active run whose set has not frozen after a bounded number of answers', async () => {
  request.mockResolvedValue({ metric_slas: [sla], metric_slas_frozen: false })
  await render('run-1', 'RUNNING')
  await advance(METRIC_SLA_LIVE_POLL_MS * (METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS + 4))
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS)
  // Never stops while the run is active: one ask per two minutes.
  await advance(METRIC_SLA_UNFROZEN_SLOW_POLL_MS)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS + 1)
  await advance(METRIC_SLA_UNFROZEN_SLOW_POLL_MS)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS + 2)
})

it('restarts the normal poll of a set that has not frozen when the run\'s status changes', async () => {
  request.mockResolvedValue({ metric_slas: [sla], metric_slas_frozen: false })
  await render('run-1', 'RUNNING')
  await advance(METRIC_SLA_LIVE_POLL_MS * METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS)
  const calls = request.mock.calls.length
  expect(calls).toBe(METRIC_SLA_UNFROZEN_ACTIVE_ANSWERS)
  await render('run-1', 'STOPPING')
  expect(request).toHaveBeenCalledTimes(calls + 1)
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(request).toHaveBeenCalledTimes(calls + 2)
  request.mockResolvedValue(live())
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(state).toMatchObject({ frozen: true, final: false })
})

it('does not take an answer that still reads as running as a finished run\'s final verdict', async () => {
  request.mockResolvedValueOnce(live('pass')).mockResolvedValueOnce({ ...final('pass'), status: 'RUNNING' }).mockResolvedValueOnce(final('fail'))
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: false, ended: true, preparing: false, unavailable: false, provisional: undefined, error: '' })
  expect(state.results).toEqual([])
  expect(hasMetricSlaStatus(state)).toBe(true)
  await advance(METRIC_SLA_PENDING_RETRY_MS - 1)
  expect(request).toHaveBeenCalledTimes(1)
  await advance(1)
  expect(request).toHaveBeenCalledTimes(2)
  expect(state.final).toBe(false)
  await advance(METRIC_SLA_PENDING_RETRY_MS * 2)
  expect(request).toHaveBeenCalledTimes(3)
  expect(state).toMatchObject({ final: true, ended: true })
  expect(state.results[0].status).toBe('fail')
})

it('says a finished run\'s final results are not available when it keeps answering as running', async () => {
  request.mockResolvedValue(live())
  await render('run-1', 'COMPLETE')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * METRIC_SLA_EMPTY_FINAL_RETRIES)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_EMPTY_FINAL_RETRIES + 1)
  expect(state).toMatchObject({ final: false, preparing: false, unavailable: true, ended: true })
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(METRIC_SLA_EMPTY_FINAL_RETRIES + 1)
})

it('keeps final results already shown when a later answer still reads as running', async () => {
  request.mockResolvedValueOnce({ ...final('fail'), status: 'COMPLETE' }).mockResolvedValue(live('pass'))
  await render('run-1', 'RUNNING')
  expect(state).toMatchObject({ final: true, ended: true })
  await render('run-1', 'COMPLETE')
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ final: true, ended: true, unavailable: false })
  expect(state.results[0].status).toBe('fail')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(2)
})

it('keeps final results already shown when a later answer has the set but no results', async () => {
  request.mockResolvedValueOnce({ ...final('fail'), status: 'COMPLETE' }).mockResolvedValue({ metric_slas: [sla], metric_slas_frozen: true, status: 'COMPLETE' })
  await render('run-1', 'RUNNING')
  expect(state).toMatchObject({ final: true, ended: true })
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: true, ended: true, unavailable: false, preparing: false })
  expect(state.results[0].status).toBe('fail')
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ final: true, unavailable: false })
})

it('reads an archived status whatever its case, and never ends a run the server says is running', async () => {
  request.mockResolvedValue({ ...final('pass'), status: ' complete ' })
  await render('run-1', 'COMPLETE')
  expect(state).toMatchObject({ final: true, ended: true, unavailable: false })
  request.mockReset()
  request.mockResolvedValue({ ...final('pass'), status: 'RUNNING' })
  await render('run-2', 'RUNNING')
  expect(state).toMatchObject({ final: false, ended: false })
})

it('says final results are not available after a refusal once the server has said the run ended', async () => {
  request.mockResolvedValueOnce({ metric_slas: [sla], metric_slas_frozen: true, status: 'COMPLETE' }).mockRejectedValue(failure(404))
  await render('run-1', 'RUNNING')
  expect(state).toMatchObject({ ended: true, preparing: true, unavailable: false })
  await advance(METRIC_SLA_PENDING_RETRY_MS)
  expect(request).toHaveBeenCalledTimes(2)
  expect(state).toMatchObject({ ended: true, final: false, preparing: false, unavailable: true })
  await advance(METRIC_SLA_MAX_BACKOFF_MS * 3)
  expect(request).toHaveBeenCalledTimes(2)
})

it('takes an answer the server gives for a run that has ended as final while the page still says it runs', async () => {
  request.mockResolvedValue({ ...final('fail'), status: 'COMPLETE' })
  await render('run-1', 'RUNNING')
  expect(state).toMatchObject({ final: true, ended: true, provisional: undefined })
  expect(state.results[0].status).toBe('fail')
  await advance(METRIC_SLA_LIVE_POLL_MS * 3)
  expect(request).toHaveBeenCalledTimes(1)
})

it('takes frozen results with no provisional extent as final', async () => {
  request.mockResolvedValue(final('pass'))
  await render('run-1', 'STOPPING')
  expect(state).toMatchObject({ final: true, ended: true })
  await advance(METRIC_SLA_LIVE_POLL_MS * 3)
  expect(request).toHaveBeenCalledTimes(1)
})

it('names the SLAs that judge a run, less defaults that did not apply', () => {
  const other = { ...sla, id: 'other' }
  const base = { slas: [sla, other], frozen: true, final: false, results: [{ sla: other, status: 'not_applicable' }] } as unknown as MetricSlaLiveStatus
  expect(judgedMetricSlas(base).map(item => item.id)).toEqual(['lat'])
  expect(judgedMetricSlas({ ...base, frozen: false })).toEqual([])
  expect(judgedMetricSlas({ ...base, slas: [], frozen: false, final: true, results: [{ sla, status: 'pass' }] } as unknown as MetricSlaLiveStatus).map(item => item.id)).toEqual(['lat'])
})

it('reports another failure as an error and keeps trying while the run is active', async () => {
  request.mockRejectedValueOnce(new Error('boom')).mockResolvedValueOnce(live())
  await render('run-1', 'RUNNING')
  expect(state.error).toContain('boom')
  await advance(METRIC_SLA_LIVE_POLL_MS)
  expect(state).toMatchObject({ error: '', loaded: true })
})

it('reads a run that has not started once, as an unfrozen preview', async () => {
  request.mockResolvedValue({ metric_slas: [sla], metric_slas_frozen: false })
  await render('run-1', 'QUEUED')
  await advance(METRIC_SLA_LIVE_POLL_MS * 3)
  expect(request).toHaveBeenCalledTimes(1)
  expect(state).toMatchObject({ frozen: false, final: false })
  expect(state.slas).toHaveLength(1)
})

it('aborts on unmount and discards another run\'s answer', async () => {
  let resolveFirst!: (value: unknown) => void
  request.mockReturnValueOnce(new Promise(resolve => { resolveFirst = resolve })).mockResolvedValueOnce({ metric_slas: [], metric_slas_frozen: true })
  await render('run-1', 'RUNNING')
  const signal = request.mock.calls[0][1].signal as AbortSignal
  await render('run-2', 'RUNNING')
  expect(signal.aborted).toBe(true)
  await act(async () => { resolveFirst(live()) })
  expect(state.slas).toEqual([])
  const second = request.mock.calls[1][1].signal as AbortSignal
  await act(async () => root.unmount())
  expect(second.aborted).toBe(true)
  root = createRoot(container)
})
