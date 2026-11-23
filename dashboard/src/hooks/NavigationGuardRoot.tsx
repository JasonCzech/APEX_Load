import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'

import UnsavedChangesModal from '../components/UnsavedChangesModal'
import { useDesktopCloseGuard } from '../desktop/useDesktopCloseGuard'
import {
  NavigationGuardRegisterContext,
  NavigationGuardRunnerContext,
  firstDirtyGuard,
  type NavigationGuardRegistrar,
  type NavigationGuardRunner,
  type PendingNavigation,
  type RegisteredNavigationGuard,
} from './NavigationGuardProvider'

// Set inside every provider, so a nested one (a dialog's own) knows it is not
// the app's. Only the outermost provider answers a desktop quit: it sees all of
// the page's work, a dialog's included, and the shell keeps one registration.
const NestedNavigationGuardContext = createContext(false)

export function NavigationGuardProvider({ children }: { children: ReactNode }) {
  const nested = useContext(NestedNavigationGuardContext)
  const guardsRef = useRef<Map<string, RegisteredNavigationGuard>>(new Map())
  const sequenceRef = useRef(0)
  const [version, setVersion] = useState(0)
  const [pending, setPending] = useState<PendingNavigation | null>(null)
  const pendingRef = useRef<PendingNavigation | null>(null)
  const promptMountedRef = useRef(false)
  if (pending) promptMountedRef.current = true
  const pendingAfterSaveRef = useRef<(() => void)[]>([])
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const bumpVersion = useCallback(() => setVersion(current => current + 1), [])
  const registerGuard = useMemo<NavigationGuardRegistrar>(() => ((guard, dirty) => {
    const existing = guardsRef.current.get(guard.id)
    guardsRef.current.set(guard.id, { ...guard, dirty, sequence: existing?.sequence ?? ++sequenceRef.current })
    bumpVersion()
    return () => {
      const existingGuard = guardsRef.current.get(guard.id)
      if (existingGuard?.id !== guard.id) return
      guardsRef.current.delete(guard.id)
      bumpVersion()
    }
  }), [bumpVersion])
  const hasDirtyGuard = useCallback(() => Boolean(firstDirtyGuard(guardsRef.current)), [])
  const runGuarded = useCallback((proceed: () => void, retainedGuardIds: readonly string[] = []) => {
    if (pendingRef.current) return
    const guard = firstDirtyGuard(guardsRef.current, retainedGuardIds)
    if (!guard) { proceed(); return }
    setError(null)
    const next = { guard, proceed, retainedGuardIds }
    promptMountedRef.current = true
    pendingRef.current = next
    setPending(next)
  }, [])
  useEffect(() => {
    if (!hasDirtyGuard()) return undefined
    const handleBeforeUnload = (event: BeforeUnloadEvent) => {
      if (!hasDirtyGuard()) return
      event.preventDefault()
      event.returnValue = 'unsaved changes'
    }
    window.addEventListener('beforeunload', handleBeforeUnload)
    return () => window.removeEventListener('beforeunload', handleBeforeUnload)
  }, [hasDirtyGuard, version])
  const markClean = useCallback((guardId: string) => {
    const guard = guardsRef.current.get(guardId)
    if (guard) guardsRef.current.set(guardId, { ...guard, dirty: false })
  }, [])
  const isPromptOpen = useCallback(() => Boolean(pendingRef.current), [])
  const afterPromptClose = useCallback((callback: () => void) => {
    if (!pendingRef.current && !promptMountedRef.current) {
      callback()
      return
    }
    pendingAfterSaveRef.current.push(callback)
  }, [])
  const runner = useMemo<NavigationGuardRunner>(() => ({
    hasDirtyGuard,
    runGuarded,
    markClean,
    isPromptOpen,
    afterPromptClose,
  }), [afterPromptClose, hasDirtyGuard, isPromptOpen, markClean, runGuarded])
  // A native quit or reload in the desktop app goes through the same prompt.
  // It supersedes a leave already being asked about: that prompt stays open
  // and, once resolved, quits or reloads (checking every guard) instead of
  // navigating.
  const runGuardedShellAction = useCallback((action: () => void) => {
    const current = pendingRef.current
    if (!current) {
      runGuarded(action)
      return
    }
    const next = { ...current, proceed: action, retainedGuardIds: [] }
    promptMountedRef.current = true
    pendingRef.current = next
    setPending(next)
  }, [runGuarded])
  useDesktopCloseGuard(runGuardedShellAction, !nested)
  const handleCancel = useCallback(() => {
    if (!saving) {
      pendingRef.current = null
      setPending(null)
      setError(null)
    }
  }, [saving])
  const continueAfterResolvedGuard = useCallback((answered: PendingNavigation, options?: { holdNavigation?: boolean }) => {
    // A desktop quit or reload can take this prompt over while its save is in
    // flight; what follows is then that action, not the leave first asked about.
    const resolved = pendingRef.current?.guard.id === answered.guard.id ? pendingRef.current : answered
    // A single page can publish multiple independent editors. Remove the guard
    // just resolved before inspecting the rest; its React dirty prop is updated
    // on the next render, and leaving the stale registration in the map would
    // either prompt twice or let another dirty editor be skipped.
    guardsRef.current.delete(resolved.guard.id)
    const holdNavigation = Boolean(options?.holdNavigation)
    if (!holdNavigation) {
      const nextGuard = firstDirtyGuard(guardsRef.current, resolved.retainedGuardIds)
      if (nextGuard) {
        const next = { guard: nextGuard, proceed: resolved.proceed, retainedGuardIds: resolved.retainedGuardIds }
        promptMountedRef.current = true
        pendingRef.current = next
        setPending(next)
        setError(null)
        bumpVersion()
        return
      }
    }
    pendingRef.current = null
    setPending(null)
    setError(null)
    bumpVersion()
    if (!holdNavigation) {
      resolved.proceed()
    }
  }, [bumpVersion])
  const handleDiscard = useCallback(() => {
    if (!pending || saving) return
    pending.guard.discard()
    continueAfterResolvedGuard(pending)
  }, [continueAfterResolvedGuard, pending, saving])
  const handleSave = useCallback(async () => {
    if (!pending || saving) return
    // A save already in flight when the prompt opened may have landed, or
    // the guarded editor closed/cleaned while save() awaited settlement: with
    // nothing left to save, navigation goes ahead without raising a false
    // save error unless post-save state must remain on the current page.
    const resolveIfClean = () => {
      const current = guardsRef.current.get(pending.guard.id)
      if (current && (current.dirty || current.isDirty())) return false
      const resolved = pendingRef.current?.guard.id === pending.guard.id ? pendingRef.current : pending
      const hasPendingPostSave = Boolean(resolved.guard.hasPendingPostSave?.())
      if (hasPendingPostSave && resolved.guard.afterSave) {
        pendingAfterSaveRef.current.push(resolved.guard.afterSave)
      }
      const holdNavigation = Boolean(
        resolved.guard.postSaveGuardId
        && hasPendingPostSave
        && !resolved.retainedGuardIds?.includes(resolved.guard.postSaveGuardId),
      )
      continueAfterResolvedGuard(pending, { holdNavigation })
      return true
    }
    if (resolveIfClean()) return
    setSaving(true); setError(null)
    try {
      const outcome = await pending.guard.save()
      if (!outcome) {
        if (resolveIfClean()) return
        setError('Save did not complete. Fix validation errors, then try again.')
        return
      }
      const resolved = pendingRef.current?.guard.id === pending.guard.id ? pendingRef.current : pending
      if (resolved.guard.afterSave) {
        pendingAfterSaveRef.current.push(resolved.guard.afterSave)
      }
      const holdNavigation = Boolean(
        resolved.guard.postSaveGuardId && !resolved.retainedGuardIds?.includes(resolved.guard.postSaveGuardId),
      )
      continueAfterResolvedGuard(pending, { holdNavigation })
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : 'Unable to save changes.')
    } finally { setSaving(false) }
  }, [continueAfterResolvedGuard, pending, saving])
  useEffect(() => {
    if (pending) return
    promptMountedRef.current = false
    if (pendingAfterSaveRef.current.length === 0) return
    const callbacks = pendingAfterSaveRef.current.splice(0)
    callbacks.forEach(callback => callback())
  }, [pending])
  return (
    <NestedNavigationGuardContext.Provider value>
      <NavigationGuardRegisterContext.Provider value={registerGuard}>
        <NavigationGuardRunnerContext.Provider value={runner}>
          {children}
          {pending && <UnsavedChangesModal label={pending.guard.label} canSave={pending.guard.canSave !== false} description={pending.guard.description} saving={saving} error={error} onSave={() => { void handleSave() }} onDiscard={handleDiscard} onCancel={handleCancel} />}
        </NavigationGuardRunnerContext.Provider>
      </NavigationGuardRegisterContext.Provider>
    </NestedNavigationGuardContext.Provider>
  )
}
