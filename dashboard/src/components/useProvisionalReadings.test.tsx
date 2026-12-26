// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ProvisionalReading, ProvisionalReadingsResponse } from '../types/provisionalReading'
import { provisionalReadingFixture as reading } from './provisionalReadingFixture'
import { PROVISIONAL_KEPT_MS, PROVISIONAL_MAX_RETRY_MS, PROVISIONAL_RETRY_MS, useProvisionalReadings, type ProvisionalReadings } from './useProvisionalReadings'

const fetchMock = vi.hoisted(() => vi.fn())
vi.mock('../hooks/api/useProvisionalReadingApi', () => ({ fetchProvisionalReadings: fetchMock }))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const answer = (reason: ProvisionalReadingsResponse['reason'], readings: ProvisionalReading[] = []): ProvisionalReadingsResponse =>
  ({ schema_version: 'apexload.root_cause_provisional.v1', available: readings.length > 0, reason, readings })
const second = reading({ sequence: 2, level: { ...reading().level, start: '2026-12-20T10:05:00Z', end: '2026-12-20T10:08:00Z' }, computed_at: '2026-12-20T10:08:02Z' })

type Props = Parameters<typeof useProvisionalReadings>[0]

describe('useProvisionalReadings', () => {
  let container: HTMLDivElement
  let root: Root
  let latest: ProvisionalReadings
  function Harness(props: Props) {
    latest = useProvisionalReadings(props)
    return null
  }
  const base: Props = { testId: 'run-1', status: 'RUNNING', startedAt: '2026-12-20T10:00:00Z' }
  const render = (props: Partial<Props> = {}) => act(async () => { root.render(<Harness {...base} {...props} />) })
  const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  const sequences = () => latest.readings.map(item => item.sequence)

  beforeEach(() => {
    vi.useFakeTimers()
    fetchMock.mockReset().mockResolvedValue(answer('none_yet'))
    container = document.createElement('div')
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => { root.unmount() })
    vi.useRealTimers()
  })

  it('asks nothing of a run that has not started', async () => {
    await render({ status: 'QUEUED' })
    await render({ testId: undefined })
    expect(fetchMock).not.toHaveBeenCalled()
    expect(latest).toEqual({ readings: [], ended: false, replaced: false })
  })

  it('adds streamed readings to those the controller holds', async () => {
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render()
    expect(sequences()).toEqual([1])
    await render({ streamed: second })
    expect(sequences()).toEqual([2, 1])
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('keeps a reading that arrives while an older answer is on its way', async () => {
    let resolve!: (value: ProvisionalReadingsResponse) => void
    fetchMock.mockReturnValue(new Promise(done => { resolve = done }))
    await render()
    await render({ streamed: second })
    await act(async () => { resolve(answer(undefined, [reading()])) })
    expect(sequences()).toEqual([2, 1])
  })

  it('reads again when the stream opens or loses events, and drops what a disabled project held', async () => {
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render()
    fetchMock.mockResolvedValue(answer('disabled'))
    await render({ streamEpoch: 1 })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(latest).toEqual({ readings: [], ended: false, replaced: false })
  })

  it('keeps what a controller that restarted no longer holds, while the run goes on', async () => {
    await render()
    expect(latest.waiting).toBe('none_yet')
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render({ streamEpoch: 1 })
    expect(latest.waiting).toBeUndefined()
    fetchMock.mockResolvedValue(answer('none_yet'))
    await render({ streamEpoch: 2 })
    expect(sequences()).toEqual([1])
    expect(latest.waiting).toBeUndefined()
    fetchMock.mockResolvedValue(answer(undefined, [second]))
    await render({ streamEpoch: 3 })
    expect(sequences()).toEqual([2, 1])
  })

  it('keeps what was read before another controller took the run over, also once the run has ended', async () => {
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render()
    const adopted = reading({ ...second, generation: 2, sequence: 1 })
    await render({ streamed: adopted })
    expect(latest.readings.map(item => item.generation)).toEqual([2, 1])
    // The new controller holds only its own, and then none.
    fetchMock.mockResolvedValue(answer('ended', [adopted]))
    await render({ streamed: adopted, status: 'COMPLETE' })
    expect(latest.readings.map(item => item.generation)).toEqual([2, 1])
    fetchMock.mockResolvedValue(answer('ended'))
    await wait(PROVISIONAL_RETRY_MS)
    expect(latest.readings).toEqual([])
  })

  it('keeps an ended run\'s readings when the controller that ended it had read none', async () => {
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render()
    fetchMock.mockResolvedValue(answer('ended'))
    await render({ status: 'COMPLETE' })
    expect(sequences()).toEqual([1])
    fetchMock.mockResolvedValue(answer('replaced'))
    await wait(PROVISIONAL_RETRY_MS)
    expect(latest).toEqual({ readings: [], ended: true, replaced: true })
  })

  it('reads again when the page gets focus, not at every focus event', async () => {
    await render()
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await wait(6_000)
    await act(async () => {
      window.dispatchEvent(new Event('focus'))
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('keeps streamed readings on a page whose controller does not drive the run', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading() })
    expect(sequences()).toEqual([1])
  })

  it('shows an ended run\'s readings until its own analysis replaces them, then asks no more', async () => {
    fetchMock.mockResolvedValue(answer('ended', [reading()]))
    await render()
    await render({ status: 'COMPLETE' })
    expect(latest).toMatchObject({ ended: true, replaced: false })
    expect(sequences()).toEqual([1])
    fetchMock.mockResolvedValue(answer('replaced'))
    await wait(PROVISIONAL_RETRY_MS)
    expect(latest).toEqual({ readings: [], ended: true, replaced: true })
    const asked = fetchMock.mock.calls.length
    await wait(600_000)
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(fetchMock).toHaveBeenCalledTimes(asked)
  })

  it('keeps an ended run\'s readings on a page whose controller did not drive it, and still sees them replaced', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading() })
    await render({ streamed: reading(), status: 'COMPLETE' })
    await wait(PROVISIONAL_RETRY_MS)
    expect(sequences()).toEqual([1])
    fetchMock.mockResolvedValue(answer('replaced'))
    await wait(PROVISIONAL_MAX_RETRY_MS)
    expect(latest).toEqual({ readings: [], ended: true, replaced: true })
  })

  it('stops asking such a controller once nobody keeps the readings, or when there is nothing to keep', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ status: 'COMPLETE' })
    await wait(600_000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await render({ streamed: reading() })
    await render({ streamed: reading(), status: 'COMPLETE' })
    await wait(PROVISIONAL_KEPT_MS + PROVISIONAL_MAX_RETRY_MS)
    expect(latest).toEqual({ readings: [], ended: true, replaced: false })
    const asked = fetchMock.mock.calls.length
    await wait(600_000)
    expect(fetchMock).toHaveBeenCalledTimes(asked)
  })

  it('counts that time from the end of the run, however often the stream reconnects', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading() })
    await render({ streamed: reading(), status: 'COMPLETE' })
    await wait(PROVISIONAL_KEPT_MS / 2)
    await render({ streamed: reading(), status: 'COMPLETE', streamEpoch: 1 })
    expect(sequences()).toEqual([1])
    await wait(PROVISIONAL_KEPT_MS / 2 + PROVISIONAL_MAX_RETRY_MS)
    expect(latest.readings).toEqual([])
  })

  it('knows that a run that ended long ago has none', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading(), status: 'COMPLETE', endedAt: new Date(Date.now() - PROVISIONAL_KEPT_MS).toISOString() })
    expect(latest.readings).toEqual([])
    // Nor has one that ended while this page slept.
    await render({ streamed: reading(), startedAt: '2026-12-20T09:59:00Z' })
    await wait(2 * PROVISIONAL_KEPT_MS)
    await render({ streamed: reading(), startedAt: '2026-12-20T09:59:00Z', status: 'COMPLETE', endedAt: new Date(Date.now() - PROVISIONAL_KEPT_MS).toISOString() })
    expect(latest.readings).toEqual([])
  })

  it('does not take a status from before the page slept for news of the run', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    const [metrics, streamed] = [{}, reading()]
    await render({ streamed, heard: metrics })
    await wait(2 * PROVISIONAL_KEPT_MS)
    // The stream reopens before anything tells that the run has ended.
    await render({ streamed, heard: metrics, streamEpoch: 1 })
    const endedAt = new Date(Date.now() - PROVISIONAL_KEPT_MS).toISOString()
    await render({ streamed, heard: metrics, streamEpoch: 1, status: 'COMPLETE', endedAt })
    expect(latest.readings).toEqual([])
  })

  it('counts from the last it heard of a run under way', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading(), heard: {} })
    await wait(2 * PROVISIONAL_KEPT_MS)
    await render({ streamed: reading(), heard: {} })
    // The controller's clock is far behind this one.
    await render({ streamed: reading(), status: 'COMPLETE', endedAt: new Date(Date.now() - 2 * PROVISIONAL_KEPT_MS).toISOString() })
    expect(sequences()).toEqual([1])
  })

  it('keeps the readings of a run it saw end, though its clock is ahead of the controller\'s', async () => {
    fetchMock.mockResolvedValue(answer('not_held_here'))
    await render({ streamed: reading() })
    await render({ streamed: reading(), status: 'COMPLETE', endedAt: new Date(Date.now() - 2 * PROVISIONAL_KEPT_MS).toISOString() })
    await wait(PROVISIONAL_KEPT_MS / 2)
    expect(sequences()).toEqual([1])
    await wait(PROVISIONAL_KEPT_MS / 2 + PROVISIONAL_MAX_RETRY_MS)
    expect(latest.readings).toEqual([])
  })

  it('does not call an analysis that was already there a replacement', async () => {
    fetchMock.mockResolvedValue(answer('replaced'))
    await render({ status: 'COMPLETE' })
    expect(latest).toEqual({ readings: [], ended: true, replaced: false })
  })

  it('starts with nothing when the run is started again', async () => {
    fetchMock.mockResolvedValue(answer(undefined, [reading()]))
    await render({ streamed: second })
    fetchMock.mockReturnValue(new Promise(() => undefined))
    await render({ streamed: second, startedAt: '2026-12-20T11:00:00Z' })
    expect(latest.readings).toEqual([])
  })

  it('tries again after a failure and stops at a refusal', async () => {
    fetchMock.mockRejectedValue(Object.assign(new Error('unavailable'), { status: 503 }))
    await render({ streamed: reading() })
    expect(sequences()).toEqual([1])
    fetchMock.mockRejectedValue(Object.assign(new Error('denied'), { status: 403 }))
    await wait(PROVISIONAL_RETRY_MS)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(latest.readings).toEqual([])
    await wait(600_000)
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})
