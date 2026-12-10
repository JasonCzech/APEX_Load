import { useEffect, useRef, useState } from 'react'
import type { BrowserResourcePage, BrowserResourcePageQuery } from '../types/browserResourcePage'
import { decodeBrowserResourcePage } from './browserResourcePageModel'
import { browserResourceRowKey } from './browserResourceEvidenceModel'

export type BrowserResourcePageLoader = (testID: string, projectID: string, query: BrowserResourcePageQuery, signal: AbortSignal) => Promise<unknown>
interface Props { testID: string; projectID: string; sourceIdentity: string; query: BrowserResourcePageQuery; loadPage: BrowserResourcePageLoader; refreshRevision?: number }
interface State { generation: number; baseScope: string; page: BrowserResourcePage | null; loading: boolean; error: string }

/** Ownership changes retire the response synchronously, including A→B→A
 * navigation. Cancellation is an additional transport safeguard, not proof
 * that an old promise cannot resolve. StrictMode may restart the same request. */
export function useBrowserResourcePage({ testID, projectID, sourceIdentity, query, loadPage, refreshRevision = 0 }: Props) {
  const { cursor, ...baseQuery } = query
  const queryIdentity = JSON.stringify(query)
  const baseScope = JSON.stringify([testID, projectID, sourceIdentity, baseQuery, refreshRevision])
  const scope = JSON.stringify([testID, projectID, sourceIdentity, queryIdentity, refreshRevision])
  const owner = useRef({ scope, baseScope, generation: 1 })
  if (owner.current.scope !== scope) owner.current = { scope, baseScope, generation: owner.current.generation + 1 }
  const generation = owner.current.generation
  const [state, setState] = useState<State>({ generation: 0, baseScope: '', page: null, loading: false, error: '' })
  useEffect(() => {
    if (!testID || !projectID || !sourceIdentity) return
    const abort = new AbortController()
    let live = true
    const current = () => live && !abort.signal.aborted && owner.current.generation === generation
    setState(prev => ({
      generation,
      baseScope,
      page: cursor && prev.baseScope === baseScope ? prev.page : null,
      loading: true,
      error: '',
    }))
    void (async () => {
      try {
        const raw = await loadPage(testID, projectID, JSON.parse(queryIdentity) as BrowserResourcePageQuery, abort.signal)
        if (!current()) return
        const page = decodeBrowserResourcePage(raw, { testID, projectID })
        // The canonical request remains private even if a custom loader mutates its copy.
        const requested = JSON.parse(queryIdentity) as BrowserResourcePageQuery
        if (page.items.length > requested.limit) throw new Error('Archive resource page exceeds requested size')
        if (current()) {
          setState(prev => {
            if (cursor && prev.baseScope === baseScope && prev.page) {
              const seen = new Set(prev.page.items.map(row => browserResourceRowKey(JSON.stringify(row.locator), row.browser_evidence)))
              const merged = [...prev.page.items]
              for (const row of page.items) {
                const key = browserResourceRowKey(JSON.stringify(row.locator), row.browser_evidence)
                if (!seen.has(key)) {
                  seen.add(key)
                  merged.push(row)
                }
              }
              return { generation, baseScope, page: { ...page, items: merged }, loading: false, error: '' }
            }
            return { generation, baseScope, page, loading: false, error: '' }
          })
        }
      } catch {
        if (current()) setState({ generation, baseScope, page: null, loading: false,
          error: 'Unable to load retained archive resources. The archive may have changed, expired, or exceeded its read limits. Try reloading.' })
      }
    })()
    return () => { live = false; abort.abort() }
  }, [baseScope, cursor, generation, loadPage, projectID, queryIdentity, refreshRevision, sourceIdentity, testID])
  if (!testID || !projectID || !sourceIdentity) {
    return { generation, page: null, loading: false, error: '' }
  }
  if (state.generation === generation) {
    return { generation: state.generation, page: state.page, loading: state.loading, error: state.error }
  }
  return {
    generation,
    page: cursor && state.baseScope === baseScope ? state.page : null,
    loading: true,
    error: '',
  }
}
