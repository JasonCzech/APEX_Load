import { useSyncExternalStore } from 'react'

export const HELP_HASH_SYNC_EVENT = 'apexload:help-hash-sync'

export function notifyHelpHashSync() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(HELP_HASH_SYNC_EVENT))
  }
}

function subscribeHash(listener: () => void) {
  window.addEventListener('hashchange', listener)
  window.addEventListener('popstate', listener)
  window.addEventListener(HELP_HASH_SYNC_EVENT, listener)
  return () => {
    window.removeEventListener('hashchange', listener)
    window.removeEventListener('popstate', listener)
    window.removeEventListener(HELP_HASH_SYNC_EVENT, listener)
  }
}

export function useHelpHash() {
  return useSyncExternalStore(subscribeHash, () => window.location.hash, () => '')
}

