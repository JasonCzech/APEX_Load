import { createContext, useContext } from 'react'
import type { AdminSupportDialogPrefill, SupportStatusResponse } from '../types/support'

export const ADMIN_SUPPORT_STATUS_CHANGED_EVENT = 'apexload:admin-support-status-changed'

export function notifyAdminSupportStatusChanged(): void {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(ADMIN_SUPPORT_STATUS_CHANGED_EVENT))
  }
}

export interface AdminSupportContextValue {
  supportStatus: SupportStatusResponse | null
  loadingStatus: boolean
  suspended: boolean
  dialogOpen: boolean
  dialogPrefill: AdminSupportDialogPrefill | null
  activeReplaySessionId?: string
  setActiveReplaySessionId: (sessionId?: string) => void
  openSupportDialog: (prefill?: AdminSupportDialogPrefill) => void
  closeSupportDialog: () => void
  refreshSupportStatus: () => Promise<void>
}

export const AdminSupportContext = createContext<AdminSupportContextValue>({
  supportStatus: null,
  loadingStatus: false,
  suspended: false,
  dialogOpen: false,
  dialogPrefill: null,
  activeReplaySessionId: undefined,
  setActiveReplaySessionId: () => undefined,
  openSupportDialog: () => undefined,
  closeSupportDialog: () => undefined,
  refreshSupportStatus: async () => undefined,
})

export function useAdminSupport(): AdminSupportContextValue {
  return useContext(AdminSupportContext)
}
