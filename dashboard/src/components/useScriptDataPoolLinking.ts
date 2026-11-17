import { useMemo, useState } from 'react'

import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import type { LinkDataPoolMode } from './LinkDataPoolDialog'
import type { LinkDataPoolDialogMountProps } from './LinkDataPoolDialogMount'
import type { DataPoolLinking } from './LinkedDatasetWorkspace'
import type { LinkedColumns } from './referenceScopeModel'
import { useLinkedDataPools } from './useLinkedDataPools'

export interface ScriptDataPoolLinkingOptions {
  projectId: string | null | undefined
  /** Debug and other read-only views can open a data pool but not link one. */
  readOnly: boolean
  script: ScriptDefinition
  /** Applies a structural edit with undo history. */
  replaceScript: (next: ScriptDefinition) => void
  /** The new link was added at index; show it. */
  onLinked: (index: number, source: ScriptDataSource) => void
  openDataPool: (poolId: string) => void
  /** Changes when a data pool may have changed; linked views read again. */
  refreshKey?: number
  /** Opens Test data to create a data pool, for viewers who may. */
  createDataPool?: () => void
}

/** The editor's linking of datasets to project data pools: what the data dialog offers, and the dialog itself. */
export function useScriptDataPoolLinking({
  projectId,
  readOnly,
  script,
  replaceScript,
  onLinked,
  openDataPool,
  refreshKey = 0,
  createDataPool,
}: ScriptDataPoolLinkingOptions): { linking: DataPoolLinking | undefined; dialog: LinkDataPoolDialogMountProps | null; linkedColumns: LinkedColumns } {
  const [mode, setMode] = useState<LinkDataPoolMode | null>(null)
  // What steps can read from each link's data pool now, for autocomplete and checks.
  const linkedColumns = useLinkedDataPools(projectId, script.data_sources, refreshKey)

  const linking = useMemo<DataPoolLinking | undefined>(() => {
    if (!projectId) return undefined
    return {
      projectId,
      refreshKey,
      linkedColumns,
      onLinkNew: readOnly ? undefined : () => setMode({ kind: 'add' }),
      onLinkAlias: readOnly ? undefined : alias => setMode({ kind: 'alias', alias }),
      onOpenDataPool: openDataPool,
      onUpdateLink: readOnly ? undefined : (index, patch) => {
        const sources = script.data_sources || []
        if (!sources[index]) return
        replaceScript({ ...script, data_sources: sources.map((source, at) => (at === index ? { ...source, ...patch } : source)) })
      },
    }
  }, [linkedColumns, openDataPool, projectId, readOnly, refreshKey, replaceScript, script])

  const dialog: LinkDataPoolDialogMountProps | null = mode && projectId ? {
    projectId,
    script,
    mode,
    refreshKey,
    onClose: () => setMode(null),
    onCreateDataPool: createDataPool ? () => { setMode(null); createDataPool() } : undefined,
    onLink: source => {
      const sources = script.data_sources || []
      replaceScript({ ...script, data_sources: [...sources, source] })
      setMode(null)
      onLinked(sources.length, source)
    },
  } : null

  return { linking, dialog, linkedColumns }
}
