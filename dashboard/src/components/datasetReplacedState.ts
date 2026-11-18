import type { ScriptDataSource } from '../types/scripts'
import { rawDraftKey } from './scriptEditorParameterDataModel'

/** The editor state that belongs to one dataset's kind (rows or a link). */
export interface DatasetEditingState<History, Draft> {
  clearPendingCellEditsFor: (index: number) => void
  setDataSourceHistory: (update: (history: Record<number, History>) => Record<number, History>) => void
  setDataEditorMode: (update: (modes: Record<number, 'grid' | 'raw'>) => Record<number, 'grid' | 'raw'>) => void
  setDatasetChange: (change: null) => void
  setParameterRawDrafts: (update: (drafts: Record<string, Draft>) => Record<string, Draft>) => void
  showDataset: (index: number) => void
  notify: (message: string) => void
}

function without<K extends number | string, V>(record: Record<K, V>, key: K): Record<K, V> {
  if (!(key in record)) return record
  const next = { ...record }
  delete next[key]
  return next
}

/**
 * What the editor does when a dataset is swapped for another kind (a link for
 * rows, or rows for a link): its history, editor mode, staged cells, pending
 * review and raw draft belonged to the old kind and go. `navigate` is false
 * for a copy that finished in the background: the author may be elsewhere.
 */
export function datasetReplacedHandler<History, Draft>(state: DatasetEditingState<History, Draft>) {
  return (index: number, source: ScriptDataSource, message: string, navigate: boolean) => {
    state.clearPendingCellEditsFor(index)
    state.setDataSourceHistory(history => without(history, index))
    state.setDataEditorMode(modes => without(modes, index))
    state.setParameterRawDrafts(current => without(current, rawDraftKey(source.name)))
    if (navigate) {
      state.setDatasetChange(null)
      state.showDataset(index)
    }
    state.notify(message)
  }
}
