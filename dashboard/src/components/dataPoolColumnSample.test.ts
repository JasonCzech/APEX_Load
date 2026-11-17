import { describe, expect, it, vi } from 'vitest'

import { sampleDataPoolColumns } from './dataPoolColumnSample'

const pool = { id: 'p', name: 'P', columns: ['id'], created_at: '', updated_at: '' }
const page = (rows: Array<{ data: Record<string, string>; status?: string }>, next?: string) => ({
  data_pool: pool,
  rows: rows.map((row, at) => ({ id: `r${at}`, pool_id: 'p', ...row })),
  has_more: Boolean(next),
  next_cursor: next,
})

describe('sampleDataPoolColumns', () => {
  it('reads on past inactive rows until the wanted column shows up', async () => {
    const getDataPool = vi.fn()
      .mockResolvedValueOnce(page([{ data: { id: '1', Email: 'x' }, status: 'consumed' }], 'c2'))
      .mockResolvedValueOnce(page([{ data: { id: '2', email: 'a' } }], 'c3'))
    const sample = await sampleDataPoolColumns(getDataPool, 'p', ['EMAIL'])
    expect(getDataPool).toHaveBeenNthCalledWith(2, 'p', { limit: 100, cursor: 'c2' })
    expect(sample).toMatchObject({ columns: ['id', 'email'], complete: false, rowsRead: 2 })
  })

  it('is complete when the rows end, and stops after ten pages', async () => {
    const ended = vi.fn().mockResolvedValueOnce(page([{ data: { id: '1' } }]))
    expect(await sampleDataPoolColumns(ended, 'p', ['tier'])).toMatchObject({ columns: ['id'], complete: true })
    const endless = vi.fn().mockImplementation(() => Promise.resolve(page([{ data: { id: '1' } }], 'more')))
    expect(await sampleDataPoolColumns(endless, 'p', ['tier'])).toMatchObject({ complete: false, rowsRead: 10 })
    expect(endless).toHaveBeenCalledTimes(10)
  })
})
