import { useCallback, useEffect, useRef, type UIEvent } from 'react'

export function isScrolledNearBottom(el: HTMLElement, thresholdPx = 120): boolean {
  if (el.scrollHeight <= 0) return false
  return el.scrollTop + el.clientHeight >= el.scrollHeight - thresholdPx
}

interface UseInfiniteScrollTriggerOptions {
  hasMore: boolean
  loading: boolean
  onLoadMore: () => void
  thresholdPx?: number
  contentCount?: number
}

export function useInfiniteScrollTrigger<T extends HTMLElement = HTMLDivElement>({
  hasMore,
  loading,
  onLoadMore,
  thresholdPx = 120,
  contentCount,
}: UseInfiniteScrollTriggerOptions) {
  const scrollRef = useRef<T | null>(null)

  const handleScroll = useCallback(
    (event: UIEvent<T>) => {
      if (!hasMore || loading) return
      if (isScrolledNearBottom(event.currentTarget, thresholdPx)) {
        onLoadMore()
      }
    },
    [hasMore, loading, onLoadMore, thresholdPx],
  )

  useEffect(() => {
    const el = scrollRef.current
    if (!el || !hasMore || loading) return
    // Guard against zero-height JSDOM elements so tests never enter an unbounded mount fetch loop.
    if (el.clientHeight <= 0 || el.scrollHeight <= 0) return
    if (el.scrollHeight <= el.clientHeight) {
      onLoadMore()
    }
  }, [contentCount, hasMore, loading, onLoadMore])

  return { scrollRef, handleScroll }
}
