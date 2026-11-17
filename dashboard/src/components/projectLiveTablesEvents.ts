// Pages that list a project's live tables (the Data step, the inputs panel,
// the script's data usage) each load their own copy. Shared assets › Test data
// can create a table or change its state while one of those pages is open
// underneath its dialog, so it announces the change and every copy reloads.

const PROJECT_LIVE_TABLES_CHANGED = 'apexload:project-live-tables-changed'

/** Tells every open list of the project's live tables to reload. */
export function announceProjectLiveTablesChanged(projectId: string): void {
  if (typeof window === 'undefined' || !projectId) return
  window.dispatchEvent(new CustomEvent(PROJECT_LIVE_TABLES_CHANGED, { detail: { projectId } }))
}

/** Calls listener with the project whose live tables changed; returns the unsubscribe. */
export function onProjectLiveTablesChanged(listener: (projectId: string) => void): () => void {
  if (typeof window === 'undefined') return () => undefined
  const handle = (event: Event) => {
    const projectId = (event as CustomEvent<{ projectId?: string }>).detail?.projectId
    if (projectId) listener(projectId)
  }
  window.addEventListener(PROJECT_LIVE_TABLES_CHANGED, handle)
  return () => window.removeEventListener(PROJECT_LIVE_TABLES_CHANGED, handle)
}
