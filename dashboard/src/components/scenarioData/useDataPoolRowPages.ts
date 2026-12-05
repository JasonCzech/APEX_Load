// Pages a data pool's rows for the scenario Data step, with search and sort
// run on the server (GET /data-pools/{id}: search, sort, order, revision).
import { useCallback, useEffect, useRef, useState } from 'react'
import { useScriptApi } from '../../hooks/api/useScriptApi'
import { useMaybeApi } from '../../hooks/useMaybeApi'
import type { SharedDataPoolRow } from '../../types/dataPools'
import { getErrorMessage } from '../../utils/errorUtils'

export interface DataPoolRowSort {
  column: string
  order: 'asc' | 'desc'
}

export interface DataPoolRowPages {
  rows: SharedDataPoolRow[]
  /** Rows the search matches (every row without one); null before the first page. */
  total: number | null
  /** The data pool's row count, whatever the search. */
  unfilteredTotal: number | null
  loading: boolean
  loadingMore: boolean
  error: string
  forbidden: boolean
  /** Set when sorted paging stopped at the server's sorted window. */
  notice: string
  hasMore: boolean
  search: string
  setSearch: (value: string) => void
  sort: DataPoolRowSort | null
  setSort: (value: DataPoolRowSort | null) => void
  loadMore: () => void
  retry: () => void
}

export const DATA_POOL_ROW_SEARCH_LIMIT = 200
const SEARCH_DEBOUNCE_MS = 300
const BUSY_RETRY_MS = 1000
const MAX_PAGE_SIZE = 100

const CHANGED_MESSAGE = 'This data pool changed while loading. Refresh to read it again.'
const WINDOW_NOTICE = 'Sorted rows are shown up to row 10,000. Narrow the search to see more.'

function statusOf(error: unknown): number | undefined {
  const status = (error as { status?: unknown } | null)?.status
  return typeof status === 'number' ? status : undefined
}

function messageOf(error: unknown): string {
  return getErrorMessage(error, 'Unable to load rows.')
}

/**
 * Requests nothing until `enabled`. A change of search, sort or refreshKey
 * starts again at the first page; responses that a later request replaced
 * are ignored.
 */
export function useDataPoolRowPages(
  poolId: string | undefined,
  options: { enabled: boolean; refreshKey?: number | string; pageSize?: number },
): DataPoolRowPages {
  const api = useMaybeApi()
  const { getDataPool: scriptGetDataPool } = useScriptApi()
  const getDataPool = api?.getDataPool ?? scriptGetDataPool
  const getDataPoolRef = useRef(getDataPool)
  getDataPoolRef.current = getDataPool
  const pageSize = Math.max(1, Math.min(MAX_PAGE_SIZE, options.pageSize ?? MAX_PAGE_SIZE))

  const [searchInput, setSearchInput] = useState('')
  const [search, setDebouncedSearch] = useState('')
  const [sort, setSortState] = useState<DataPoolRowSort | null>(null)
  const [retryToken, setRetryToken] = useState(0)
  const [rows, setRows] = useState<SharedDataPoolRow[]>([])
  const [total, setTotal] = useState<number | null>(null)
  const [unfilteredTotal, setUnfilteredTotal] = useState<number | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [error, setError] = useState('')
  const [forbidden, setForbidden] = useState(false)
  const [notice, setNotice] = useState('')
  const [hasMore, setHasMore] = useState(false)

  const sequenceRef = useRef(0)
  const revisionRef = useRef('')
  const rowsRef = useRef<SharedDataPoolRow[]>([])
  const busyRef = useRef(false)
  const hasMoreRef = useRef(false)
  const restartedRef = useRef(false)
  const timersRef = useRef<number[]>([])

  useEffect(() => {
    const timer = window.setTimeout(() => setDebouncedSearch(searchInput.trim()), SEARCH_DEBOUNCE_MS)
    return () => window.clearTimeout(timer)
  }, [searchInput])

  useEffect(() => () => {
    sequenceRef.current += 1
    for (const timer of timersRef.current) window.clearTimeout(timer)
  }, [])

  const fetchPage = useCallback((offset: number, sequence: number, attempt: { busyRetried: boolean }) => {
    if (!poolId) return
    const first = offset === 0
    const query = {
      limit: pageSize,
      offset,
      ...(search ? { search } : {}),
      ...(sort ? { sort: sort.column, order: sort.order } : {}),
      ...(!first && revisionRef.current ? { revision: revisionRef.current } : {}),
    }
    busyRef.current = true
    if (first) setLoading(true)
    else setLoadingMore(true)
    getDataPoolRef.current(poolId, query).then(response => {
      if (sequence !== sequenceRef.current) return
      const page = response.rows || []
      const next = first ? page : [...rowsRef.current, ...page]
      rowsRef.current = next
      if (first) revisionRef.current = response.revision || ''
      const matched = typeof response.total === 'number' ? response.total : next.length
      const more = typeof response.has_more === 'boolean' ? response.has_more : offset + page.length < matched
      hasMoreRef.current = more
      setRows(next)
      setTotal(matched)
      setUnfilteredTotal(typeof response.unfiltered_total === 'number' ? response.unfiltered_total : matched)
      setHasMore(more)
      setError('')
      setForbidden(false)
      busyRef.current = false
      setLoading(false)
      setLoadingMore(false)
    }).catch((cause: unknown) => {
      if (sequence !== sequenceRef.current) return
      const status = statusOf(cause)
      const message = messageOf(cause)
      if (status === 409 && !restartedRef.current) {
        // The rows changed between pages: start again once from the first page.
        restartedRef.current = true
        rowsRef.current = []
        revisionRef.current = ''
        fetchPage(0, sequence, attempt)
        return
      }
      if (status === 503 && !attempt.busyRetried) {
        // Still busy until the retry settles, so no load-more doubles a page.
        const timer = window.setTimeout(() => {
          if (sequence === sequenceRef.current) fetchPage(offset, sequence, { busyRetried: true })
        }, BUSY_RETRY_MS)
        timersRef.current.push(timer)
        return
      }
      busyRef.current = false
      setLoading(false)
      setLoadingMore(false)
      // A failed page stops paging until Retry, rather than re-requesting on every scroll.
      hasMoreRef.current = false
      setHasMore(false)
      if (status === 400 && sort && /unknown sort column/i.test(message)) {
        setSortState(null)
        return
      }
      if (status === 400 && /sorted rows can be paged up to row/i.test(message)) {
        hasMoreRef.current = false
        setHasMore(false)
        setNotice(WINDOW_NOTICE)
        return
      }
      if (status === 403) {
        setForbidden(true)
        setError('')
        return
      }
      setError(status === 409 ? CHANGED_MESSAGE : message)
    })
  }, [pageSize, poolId, search, sort])

  // Search, sort, refresh or retry start again at the first page.
  useEffect(() => {
    sequenceRef.current += 1
    const sequence = sequenceRef.current
    rowsRef.current = []
    revisionRef.current = ''
    restartedRef.current = false
    hasMoreRef.current = false
    busyRef.current = false
    setRows([])
    setTotal(null)
    setUnfilteredTotal(null)
    setHasMore(false)
    setNotice('')
    setError('')
    setLoadingMore(false)
    if (!options.enabled || !poolId) {
      setLoading(false)
      return
    }
    fetchPage(0, sequence, { busyRetried: false })
  }, [fetchPage, options.enabled, options.refreshKey, poolId, retryToken])

  const loadMore = useCallback(() => {
    if (!options.enabled || busyRef.current || !hasMoreRef.current) return
    fetchPage(rowsRef.current.length, sequenceRef.current, { busyRetried: false })
  }, [fetchPage, options.enabled])

  const setSearch = useCallback((value: string) => setSearchInput(value.slice(0, DATA_POOL_ROW_SEARCH_LIMIT)), [])
  const setSort = useCallback((value: DataPoolRowSort | null) => setSortState(value), [])
  const retry = useCallback(() => setRetryToken(token => token + 1), [])

  return {
    rows,
    total,
    unfilteredTotal,
    loading,
    loadingMore,
    error,
    forbidden,
    notice,
    hasMore,
    search: searchInput,
    setSearch,
    sort,
    setSort,
    loadMore,
    retry,
  }
}
