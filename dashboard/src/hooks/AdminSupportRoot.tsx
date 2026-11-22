import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import type { AdminSupportDialogPrefill, SupportStatusResponse } from '../types/support'
import {
  ADMIN_SUPPORT_STATUS_CHANGED_EVENT,
  AdminSupportContext,
  type AdminSupportContextValue,
} from './AdminSupportContext'
import { request } from './apiClient'

export function AdminSupportProvider({
  children,
  refreshKey,
  suspended = false,
}: {
  children: ReactNode
  refreshKey?: string
  suspended?: boolean
}) {
  const [supportStatus, setSupportStatus] = useState<SupportStatusResponse | null>(null)
  const [loadingStatus, setLoadingStatus] = useState(true)
  const [dialogOpen, setDialogOpen] = useState(false)
  const [dialogPrefill, setDialogPrefill] = useState<AdminSupportDialogPrefill | null>(null)
  const [activeReplaySessionId, setActiveReplaySessionId] = useState<string | undefined>(undefined)

  const refreshSupportStatus = useCallback(async () => {
    setLoadingStatus(true)
    try {
      const next = await request<SupportStatusResponse>('/support/status', { silent: true })
      setSupportStatus(next)
    } catch {
      setSupportStatus(null)
    } finally {
      setLoadingStatus(false)
    }
  }, [])

  useEffect(() => {
    if (suspended) return undefined
    void refreshSupportStatus()
    if (typeof window === 'undefined') return undefined
    const handleChanged = () => { void refreshSupportStatus() }
    window.addEventListener(ADMIN_SUPPORT_STATUS_CHANGED_EVENT, handleChanged)
    return () => window.removeEventListener(ADMIN_SUPPORT_STATUS_CHANGED_EVENT, handleChanged)
  }, [refreshKey, refreshSupportStatus, suspended])

  const openSupportDialog = useCallback((prefill?: AdminSupportDialogPrefill) => {
    setDialogPrefill(prefill ?? null)
    setDialogOpen(true)
  }, [])

  const closeSupportDialog = useCallback(() => {
    setDialogOpen(false)
    setDialogPrefill(null)
  }, [])

  const value = useMemo<AdminSupportContextValue>(() => ({
    supportStatus,
    loadingStatus,
    suspended,
    dialogOpen,
    dialogPrefill,
    activeReplaySessionId,
    setActiveReplaySessionId,
    openSupportDialog,
    closeSupportDialog,
    refreshSupportStatus,
  }), [activeReplaySessionId, closeSupportDialog, dialogOpen, dialogPrefill, loadingStatus, openSupportDialog, refreshSupportStatus, supportStatus, suspended])

  return (
    <AdminSupportContext.Provider value={value}>
      {children}
    </AdminSupportContext.Provider>
  )
}
