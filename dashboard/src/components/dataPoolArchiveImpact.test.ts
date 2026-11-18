import { describe, expect, it, vi } from 'vitest'

import type { SharedAssetUsage } from '../types/sharedAssets'
import { dataPoolArchiveWarning, scriptsStoppedByArchivingDataPools } from './dataPoolArchiveImpact'

describe('scriptsStoppedByArchivingDataPools', () => {
  it('counts each active script that links a selected data pool once, across projects', async () => {
    const getUsage = vi.fn(async (projectId: string): Promise<SharedAssetUsage> => ({
      project_id: projectId,
      data_pool_scripts: projectId === 'p1'
        ? { a: [{ id: 's1', name: 'One', dataset: 'x' }, { id: 's1', name: 'One', dataset: 'y' }, { id: 's2', name: 'Two', dataset: 'x', archived: true }], other: [{ id: 's9', name: 'Nine', dataset: 'x' }] }
        : { b: [{ id: 's3', name: 'Three', dataset: 'x' }] },
    }))
    await expect(scriptsStoppedByArchivingDataPools([{ id: 'a', projectId: 'p1' }, { id: 'b', projectId: 'p2' }], getUsage)).resolves.toBe(2)
    expect(getUsage).toHaveBeenCalledTimes(2)
  })

  it('does not wait past its timeout, or once the caller gives up', async () => {
    const never = () => new Promise<SharedAssetUsage>(() => undefined)
    await expect(scriptsStoppedByArchivingDataPools([{ id: 'a', projectId: 'p1' }], never, { timeoutMs: 5 })).resolves.toBeNull()
    const caller = new AbortController()
    const pending = scriptsStoppedByArchivingDataPools([{ id: 'a', projectId: 'p1' }], never, { signal: caller.signal })
    caller.abort()
    await expect(pending).resolves.toBeNull()
  })

  it('does not know the count when a usage read fails', async () => {
    await expect(scriptsStoppedByArchivingDataPools([{ id: 'a', projectId: 'p1' }], () => Promise.reject(new Error('down')))).resolves.toBeNull()
  })
})

describe('dataPoolArchiveWarning', () => {
  it('names how many scripts stop running, with thousands separators', () => {
    expect(dataPoolArchiveWarning(0, 1)).toBe('')
    expect(dataPoolArchiveWarning(5, 0)).toBe('')
    expect(dataPoolArchiveWarning(1, 1)).toBe(' 1 script that links this data pool stops running until it is restored or it links another data pool.')
    expect(dataPoolArchiveWarning(1204, 2)).toBe(' 1,204 scripts that link these data pools stop running until they are restored or they link another data pool.')
    expect(dataPoolArchiveWarning(null, 1)).toBe(' Scripts that link this data pool stop running until it is restored or the scripts link another data pool; how many could not be read.')
    expect(dataPoolArchiveWarning(null, 2)).toContain('these data pools stop running until they are restored')
  })
})
