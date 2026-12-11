import { useCallback, useEffect, useRef } from 'react'
import type { WSMessage } from '../types'
import { useWebSocket } from './useWebSocket'

type ResyncingWebSocketOptions = NonNullable<Parameters<typeof useWebSocket>[0]> & {
  // Fired (after a 0-2 s jitter) when the server sends `resync`: live events
  // relayed from another controller were lost while this socket stayed open
  // (scale-out fan-out gap). Refetch the data the socket keeps current.
  // Without it, onOpen is used.
  onResync?: () => void
}

// Spread the refetches that one controller's resync message starts on every
// dashboard it serves.
const RESYNC_JITTER_MS = 2000

// useResyncingWebSocket is useWebSocket plus the scale-out `resync` signal.
// It is kept out of useWebSocket so the initial shell does not carry it: the
// shell's own socket ignores `resync`, and its run lists poll.
export function useResyncingWebSocket({ onMessage, onOpen, onResync, ...options }: ResyncingWebSocketOptions = {}) {
  const handlersRef = useRef({ onMessage, onOpen, onResync })
  handlersRef.current = { onMessage, onOpen, onResync }
  const connectedRef = useRef(false)
  // A resync the socket's close or reconnect cut short. The consumer's onOpen
  // may backfill only after its last live event, which can lie past the lost
  // window, so onResync still runs after the next onOpen.
  const resyncOwedRef = useRef(false)
  const resyncTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const cancelResync = useCallback(() => {
    clearTimeout(resyncTimer.current)
    resyncTimer.current = undefined
  }, [])
  useEffect(() => cancelResync, [cancelResync])

  // A consumer without onOpen keeps a pending resync: nothing else would
  // refetch. With onOpen, the reconnect backfills first and an owed resync
  // follows (onOpen alone covers a consumer without onResync).
  const handleOpen = useCallback(() => {
    const handlers = handlersRef.current
    if (!handlers.onOpen) return
    if (resyncTimer.current !== undefined) resyncOwedRef.current = true
    cancelResync()
    handlers.onOpen()
    if (!resyncOwedRef.current) return
    resyncOwedRef.current = false
    handlers.onResync?.()
  }, [cancelResync])
  const handleMessage = useCallback((msg: WSMessage) => {
    if (msg.type !== 'resync') {
      handlersRef.current.onMessage?.(msg)
      return
    }
    // One jittered refetch per burst of resync messages. One due while the
    // socket is down waits for the reconnect when the consumer has onOpen;
    // without onOpen it runs now.
    resyncTimer.current ??= setTimeout(() => {
      resyncTimer.current = undefined
      const handlers = handlersRef.current
      if (handlers.onOpen && !connectedRef.current) {
        resyncOwedRef.current = true
        return
      }
      const refetch = handlers.onResync ?? handlers.onOpen
      refetch?.()
    }, Math.random() * RESYNC_JITTER_MS)
  }, [])

  const socket = useWebSocket({ ...options, onMessage: handleMessage, onOpen: handleOpen })
  connectedRef.current = socket.connected
  return socket
}
