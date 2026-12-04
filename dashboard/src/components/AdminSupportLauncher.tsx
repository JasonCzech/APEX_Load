import { useMemo } from 'react'
import { useAdminSupport } from '../hooks/AdminSupportContext'
import { useKeyboardShortcuts } from '../hooks/KeyboardShortcutProvider'
import { settingsHref } from './settingsNavigation'
import './AdminSupport.css'

export interface AdminSupportLauncherProps {
  canManageSystem: boolean
  isDevUserPreview?: boolean
  currentHash?: string
  viewingAdminSupportSetting?: boolean
}

export default function AdminSupportLauncher({
  canManageSystem,
  isDevUserPreview = false,
  currentHash = '',
  viewingAdminSupportSetting = false,
}: AdminSupportLauncherProps) {
  const { supportStatus, loadingStatus, suspended, openSupportDialog } = useAdminSupport()
  const ready = Boolean(supportStatus?.enabled && supportStatus?.configured)
  const effectiveAdmin = canManageSystem && !isDevUserPreview

  const shortcuts = useMemo(() => [
    {
      id: 'global.ask-administrator',
      label: 'Ask administrator / Report a bug',
      description: 'Send an assistance request or bug report to the administrator Microsoft Teams channel',
      keys: 'mod+shift+h',
      group: 'Global' as const,
      disabled: suspended || !ready,
      hidden: suspended || !ready,
      onTrigger: () => openSupportDialog({ source: 'operator_ui' }),
    },
  ], [openSupportDialog, ready, suspended])

  useKeyboardShortcuts(shortcuts)

  if (suspended || (loadingStatus && !supportStatus)) {
    return null
  }

  if (ready) {
    return (
      <aside className="admin-support-launcher-region" aria-label="Administrator support">
        <button
          type="button"
          className="admin-support-launcher"
          data-testid="admin-support-launcher"
          aria-label="Ask admin or report a bug"
          onClick={() => openSupportDialog({ source: 'operator_ui' })}
        >
          <svg className="admin-support-launcher-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
            <path
              d="M4 4.5h12a1.5 1.5 0 0 1 1.5 1.5v7a1.5 1.5 0 0 1-1.5 1.5H8.2L4.5 17.2v-2.7H4A1.5 1.5 0 0 1 2.5 13V6A1.5 1.5 0 0 1 4 4.5Z"
              stroke="currentColor"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
            <path d="M10 7.5v3.2M10 12.6h.01" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
          </svg>
          <span className="admin-support-launcher-label">Ask admin</span>
        </button>
      </aside>
    )
  }

  if (effectiveAdmin && !viewingAdminSupportSetting) {
    const setupHref = settingsHref('admin-support', currentHash)
    return (
      <aside className="admin-support-launcher-region" aria-label="Administrator support">
        <a
          href={setupHref}
          className="admin-support-launcher admin-support-launcher--setup"
          data-testid="admin-support-setup-link"
          aria-label="Set up admin support channel"
        >
          <svg className="admin-support-launcher-icon" viewBox="0 0 20 20" fill="none" aria-hidden="true">
            <path
              d="M4 4.5h12a1.5 1.5 0 0 1 1.5 1.5v7a1.5 1.5 0 0 1-1.5 1.5H8.2L4.5 17.2v-2.7H4A1.5 1.5 0 0 1 2.5 13V6A1.5 1.5 0 0 1 4 4.5Z"
              stroke="currentColor"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
            <path d="M10 7.2v5.6M7.2 10h5.6" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
          </svg>
          <span className="admin-support-launcher-label">Set up admin support</span>
        </a>
      </aside>
    )
  }

  return null
}
