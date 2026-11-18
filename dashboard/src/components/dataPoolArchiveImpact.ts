import type { SharedAssetUsage, SharedAssetUsageKind } from '../types/sharedAssets'
import { groupThousands } from '../utils/numberFormat'

type GetSharedAssetUsage = (projectId: string, include: SharedAssetUsageKind[], options?: { signal?: AbortSignal }) => Promise<SharedAssetUsage>

/** How long an archive confirmation waits for the usage reads before it says the count is unknown. */
export const ARCHIVE_USAGE_TIMEOUT_MS = 8000

/** A data pool about to be archived, and the project it is in. */
export interface ArchivedDataPoolRef {
  id: string
  projectId: string
}

/**
 * How many scripts stop running when these data pools are archived: the
 * active scripts whose datasets link one of them, counted once each, read
 * from each project's shared asset usage. null when a usage read failed, so
 * the count is not known.
 */
export async function scriptsStoppedByArchivingDataPools(
  pools: ArchivedDataPoolRef[],
  getUsage: GetSharedAssetUsage,
  { signal, timeoutMs = ARCHIVE_USAGE_TIMEOUT_MS }: { signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<number | null> {
  const byProject = new Map<string, Set<string>>()
  for (const pool of pools) {
    const projectId = pool.projectId.trim()
    if (!projectId) continue
    if (!byProject.has(projectId)) byProject.set(projectId, new Set())
    byProject.get(projectId)!.add(pool.id)
  }
  const scripts = new Set<string>()
  // The reads are bounded: past the timeout, or once the caller gives up,
  // the count is unknown rather than awaited.
  const abort = new AbortController()
  const stop = () => abort.abort()
  signal?.addEventListener('abort', stop)
  let timer: ReturnType<typeof setTimeout> | undefined
  const expired = new Promise<never>((_, reject) => {
    timer = setTimeout(() => { stop(); reject(new Error('timed out')) }, timeoutMs)
    abort.signal.addEventListener('abort', () => reject(new Error('aborted')))
  })
  try {
    if (signal?.aborted) return null
    const usages = await Promise.race([
      Promise.all([...byProject.keys()].map(projectId => getUsage(projectId, ['data_pools'], { signal: abort.signal }))),
      expired,
    ])
    usages.forEach((usage, index) => {
      const poolIds = byProject.get([...byProject.keys()][index])!
      for (const [poolId, uses] of Object.entries(usage.data_pool_scripts || {})) {
        if (!poolIds.has(poolId)) continue
        for (const use of uses) if (!use.archived) scripts.add(use.id)
      }
    })
  } catch {
    return null
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', stop)
    expired.catch(() => undefined)
  }
  return scripts.size
}

/**
 * The sentence an archive confirmation adds for selected data pools: how many
 * scripts stop running until the data pool is restored or they link another.
 * Empty when no script links them.
 */
export function dataPoolArchiveWarning(stoppedScripts: number | null, dataPoolCount: number): string {
  if (dataPoolCount === 0 || stoppedScripts === 0) return ''
  const these = dataPoolCount === 1 ? 'this data pool' : 'these data pools'
  if (stoppedScripts === null) {
    return ` Scripts that link ${these} stop running until ${dataPoolCount === 1 ? 'it is' : 'they are'} restored or the scripts link another data pool; how many could not be read.`
  }
  const scripts = `${groupThousands(stoppedScripts)} script${stoppedScripts === 1 ? '' : 's'}`
  return ` ${scripts} that ${stoppedScripts === 1 ? 'links' : 'link'} ${these} ${stoppedScripts === 1 ? 'stops' : 'stop'} running until ${dataPoolCount === 1 ? 'it is' : 'they are'} restored or ${stoppedScripts === 1 ? 'it links' : 'they link'} another data pool.`
}
