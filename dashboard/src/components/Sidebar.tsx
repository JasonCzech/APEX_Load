import TooltipButton from './ux/TooltipButton'
import { type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { type WebSocketConnectionState } from '../hooks/useWebSocket'
import { useAuthApi } from '../hooks/api/useAuthApi'
import { resolveApiResourceUrl } from '../hooks/apiClient'
import { useDevView } from '../hooks/useDevView'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { Application, ApplicationRepository, DashboardAuthStatus, Domain, Project, Release } from '../types'
import BuildBadge from './BuildBadge'
import Logo from './Logo'
import { clearPoolSessionNotes } from './poolSessionOwner'
import ProjectModal from './ProjectModal'
import './Sidebar.css'

export type NavPage = 'dashboard' | 'command-center' | 'repository' | 'tests' | 'new-test' | 'scripts' | 'shared-assets' | 'results' | 'activity' | 'monitoring' | 'fleet' | 'schedules' | 'docs' | 'access' | 'settings'

interface Props {
  active: NavPage
  onNavigate: (page: NavPage) => void
  connectionState: WebSocketConnectionState
  authStatus?: DashboardAuthStatus
  projects?: Project[]
  activeProject?: Project | null
  onProjectChange?: (project: Project) => void
  onCreateProject?: (name: string) => Promise<Project>
  domains?: Domain[]
  activeDomain?: Domain | null
  applicationRepository?: ApplicationRepository | null
  onDomainChange?: (domain: Domain) => void
  applications?: Application[]
  releases?: Release[]
  activeApplication?: Application | null
  activeRelease?: Release | null
  onApplicationChange?: (application: Application) => void
  onReleaseChange?: (release: Release) => void
  onCreateApplication?: (name: string) => Promise<Application>
  onCreateRelease?: (name: string) => Promise<Release | null>
  canCreateProjects?: boolean
  canCreateReleases?: boolean
  showAccess?: boolean
  onDevPreviewLogout?: () => void
}

type NavItem = { id: NavPage; label: string; icon: ReactNode; requiresAccess?: boolean }

const NAV_ITEMS: NavItem[] = [
  {
    id: 'activity',
    label: 'Activity',
    icon: (
      <svg data-nav-icon="activity-history" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <path d="M3 12a9 9 0 1 0 3-6.7L3 8" />
        <path d="M3 3v5h5" />
        <path d="M12 7v5l3 2" />
      </svg>
    ),
  },
  {
    id: 'dashboard',
    label: 'Dashboard',
    icon: (
      <svg data-nav-icon="dashboard-grid" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <rect x="3" y="3" width="7" height="7" rx="1" />
        <rect x="14" y="3" width="7" height="7" rx="1" />
        <rect x="3" y="14" width="7" height="7" rx="1" />
        <rect x="14" y="14" width="7" height="7" rx="1" />
      </svg>
    ),
  },
  {
    id: 'new-test',
    label: 'New run',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="10" />
        <polygon points="10 8 16 12 10 16 10 8" />
      </svg>
    ),
  },
  {
    id: 'command-center',
    label: 'Command Center',
    icon: (
      <svg data-nav-icon="command-center-signal" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <path d="M4.5 6.5a10 10 0 0 1 15 0" />
        <path d="M7.5 9.5a6 6 0 0 1 9 0" />
        <circle cx="12" cy="12" r="2" />
        <path d="M12 14v6" />
        <path d="M8 20h8" />
      </svg>
    ),
  },
  {
    id: 'results',
    label: 'Results',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <line x1="18" y1="20" x2="18" y2="10" />
        <line x1="12" y1="20" x2="12" y2="4" />
        <line x1="6" y1="20" x2="6" y2="14" />
      </svg>
    ),
  },
  {
    id: 'scripts',
    label: 'Scripts',
    icon: (
      <svg data-nav-icon="scripts-code" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <polyline points="16 18 22 12 16 6" />
        <polyline points="8 6 2 12 8 18" />
        <line x1="14.5" y1="4" x2="9.5" y2="20" />
      </svg>
    ),
  },
  {
    id: 'tests',
    label: 'Scenarios',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
      </svg>
    ),
  },
  {
    id: 'shared-assets',
    label: 'Shared assets',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polygon points="12 2 2 7 12 12 22 7 12 2" />
        <polyline points="2 17 12 22 22 17" />
        <polyline points="2 12 12 17 22 12" />
      </svg>
    ),
  },
  {
    id: 'repository',
    label: 'Repository',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M3 7h7l2 2h9v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
        <path d="M3 7V5a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v2" />
      </svg>
    ),
  },
  {
    id: 'monitoring',
    label: 'Monitoring',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />
      </svg>
    ),
  },
  {
    id: 'docs',
    label: 'Help & documentation',
    icon: (
      <svg data-nav-icon="docs-open-book" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
        <path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z" />
        <path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z" />
      </svg>
    ),
  },
  {
    id: 'access',
    label: 'Access',
    requiresAccess: true,
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.78 7.78 5.5 5.5 0 0 1 7.78-7.78z" />
        <path d="M14.5 9.5L21 3" />
        <path d="M17 6l2 2" />
      </svg>
    ),
  },
  {
    id: 'settings',
    label: 'Settings',
    icon: (
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="3" />
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
      </svg>
    ),
  },
]

const NAV_GROUPS: { label: string; itemIds: NavPage[] }[] = [
  { label: 'Operate', itemIds: ['dashboard', 'command-center', 'results', 'monitoring', 'activity'] },
  { label: 'Build', itemIds: ['scripts', 'tests', 'shared-assets'] },
  { label: 'Administer', itemIds: ['repository', 'access', 'settings'] },
  { label: 'Support', itemIds: ['docs'] },
]

// Anything a click on the sidebar should leave to its own handler
// rather than treating as "empty space".
const RAIL_CONTROL_SELECTOR =
  'a, button, input, select, textarea, label, summary, [role="button"], [role="link"], [role="menuitem"], [role="option"], [role="dialog"], [tabindex]:not([tabindex="-1"])'

type SidebarMode = 'collapsed' | 'hover' | 'manual' | 'account' | 'pinned'

const SIDEBAR_KEEP_VISIBLE_STORAGE_KEY = 'apexload.sidebarKeepVisible'

function readSidebarKeepVisible(): boolean {
  try {
    return typeof window !== 'undefined' && window.localStorage.getItem(SIDEBAR_KEEP_VISIBLE_STORAGE_KEY) === 'true'
  } catch {
    return false
  }
}

function writeSidebarKeepVisible(value: boolean) {
  try {
    if (typeof window === 'undefined') return
    if (value) window.localStorage.setItem(SIDEBAR_KEEP_VISIBLE_STORAGE_KEY, 'true')
    else window.localStorage.removeItem(SIDEBAR_KEEP_VISIBLE_STORAGE_KEY)
  } catch {
    /* Storage may be unavailable in restricted contexts. */
  }
}

export default function Sidebar({
  active,
  onNavigate,
  connectionState,
  authStatus,
  projects = [],
  activeProject,
  onProjectChange,
  onCreateProject,
  domains = [],
  activeDomain,
  applicationRepository,
  onDomainChange,
  applications = [],
  releases = [],
  activeApplication,
  activeRelease,
  onApplicationChange,
  onReleaseChange,
  onCreateApplication,
  onCreateRelease,
  canCreateProjects = false,
  canCreateReleases = false,
  showAccess = false,
  onDevPreviewLogout,
}: Props) {
  const [mode, setMode] = useState<SidebarMode>(() => readSidebarKeepVisible() ? 'pinned' : 'collapsed')
  const [hovering, setHovering] = useState(false)
  const collapsed = mode === 'collapsed'
  const keepVisible = mode === 'pinned'
  const expandForControl = () => {
    if (collapsed) setMode('manual')
  }
  const asideRef = useRef<HTMLElement | null>(null)
  const focusAccountOnExpand = useRef<'card' | 'action' | null>(null)
  const focusAvatarOnCollapse = useRef(false)
  const focusedRailControl = useRef<'avatar' | 'expand' | null>(null)
  const focusedAccount = useRef(false)
  const [workspaceOpen, setWorkspaceOpen] = useState(false)
  const [domainOpen, setDomainOpen] = useState(false)
  const [projectOpen, setProjectOpen] = useState(false)
  const [applicationOpen, setApplicationOpen] = useState(false)
  const [releaseOpen, setReleaseOpen] = useState(false)
  const workspaceRef = useRef<HTMLDivElement | null>(null)
  const workspaceSummaryRef = useRef<HTMLButtonElement | null>(null)
  const domainSelectorRef = useRef<HTMLDivElement | null>(null)
  const projectSelectorRef = useRef<HTMLDivElement | null>(null)
  const applicationSelectorRef = useRef<HTMLDivElement | null>(null)
  const releaseSelectorRef = useRef<HTMLDivElement | null>(null)
  const [showProjectModal, setShowProjectModal] = useState(false)
  const [showApplicationModal, setShowApplicationModal] = useState(false)
  const [showReleaseModal, setShowReleaseModal] = useState(false)
  const [devViewOpen, setDevViewOpen] = useState(false)
  const [logoutPending, setLogoutPending] = useState(false)
  const [logoutError, setLogoutError] = useState('')
  const { logout } = useAuthApi()
  const { runGuarded } = useNavigationGuardRunner()
  const { mode: devViewMode, setMode: setDevViewMode } = useDevView()
  const isDevDashboard = authStatus?.mode === 'dev'
  const isDevUserPreview = isDevDashboard && devViewMode === 'user'
  const groupedProjects = authStatus?.provider === 'entra'
  // A project can be switched to only once its domain is known (the workspace
  // scope is domain + project), so projects whose domain has not loaded are
  // listed but disabled rather than silently doing nothing on click.
  const renderProjectOption = (project: Project, unavailable = false) => (
    <button
      key={project.id}
      className={`project-menu-item ${activeProject?.id === project.id ? 'active' : ''}`}
      aria-current={activeProject?.id === project.id ? 'true' : undefined}
      disabled={unavailable}
      title={unavailable ? 'This project’s domain details are not available yet.' : undefined}
      onClick={() => {
        onProjectChange?.(project)
        setProjectOpen(false)
      }}
    >
      {project.name}
    </button>
  )
  const visibleNavItems = NAV_ITEMS.filter(item => {
    if (item.requiresAccess && !showAccess) {
      return false
    }
    return true
  })
  const visibleNavItemsById = useMemo(
    () => new Map(visibleNavItems.map(item => [item.id, item])),
    [visibleNavItems],
  )
  const workspaceLabel = [
    activeDomain?.name || 'Domain',
    activeProject?.name || 'Project',
    activeApplication?.name || 'Application',
    activeRelease?.name || 'Release',
  ].join(' / ')
  const connectionClass = connectionState === 'connected' ? 'connected' : connectionState === 'connecting' ? 'connecting' : 'disconnected'
  const connectionLabel = connectionState === 'connected' ? 'Live' : connectionState === 'connecting' ? 'Connecting' : 'Disconnected'
  const identityName = formatIdentityName(authStatus)
  const identityInitials = formatIdentityInitials(identityName)
  const identityMeta = formatIdentityMeta(authStatus, {
    domainId: activeDomain?.id,
    applicationRepositoryId: applicationRepository?.id,
    projectId: activeProject?.id,
  })
  const identityTitle = formatIdentityTitle(authStatus, identityMeta)
  // A preview-mode change can precede the refreshed auth response. Do not
  // expose or focus the previous simulated identity while that response is in flight.
  const showIdentity = Boolean(authStatus?.authenticated && authStatus.user && identityName &&
    !(isDevDashboard && authStatus.simulated && authStatus.dev_view_mode !== devViewMode))
  const previousShowIdentity = useRef(showIdentity)
  const rawLogoutURL = authStatus?.authenticated ? authStatus.logout_url?.trim() || '' : ''
  const logoutURL = rawLogoutURL ? resolveApiResourceUrl(rawLogoutURL) : ''
  const canPostLogout = authStatus?.authenticated && (authStatus.mode === 'oidc' || authStatus.mode === 'local') && Boolean(authStatus.logout_csrf_token?.trim())
  const sessionDeadline = useMemo(
    () => resolveSessionDeadline(authStatus),
    [authStatus],
  )
  const [sessionClock, setSessionClock] = useState(() => Date.now())
  useEffect(() => {
    if (sessionDeadline === undefined) return undefined

    let activationTimer: number | undefined
    let countdownTimer: number | undefined
    const updateClock = () => setSessionClock(Date.now())
    const startCountdown = () => {
      updateClock()
      countdownTimer = window.setInterval(updateClock, 30_000)
    }
    const untilNoticeWindow = sessionDeadline - Date.now() - 15 * 60 * 1000
    if (untilNoticeWindow > 0) {
      activationTimer = window.setTimeout(startCountdown, untilNoticeWindow)
    } else {
      startCountdown()
    }

    return () => {
      if (activationTimer !== undefined) window.clearTimeout(activationTimer)
      if (countdownTimer !== undefined) window.clearInterval(countdownTimer)
    }
  }, [sessionDeadline])
  const sessionExpiryNotice = formatSessionExpiryNotice(authStatus, sessionDeadline, sessionClock)
  useLayoutEffect(() => {
    const changed = previousShowIdentity.current !== showIdentity
    previousShowIdentity.current = showIdentity
    if (!changed) return
    const focusWasRemoved = document.activeElement === document.body || document.activeElement === document.documentElement
    if (!collapsed) {
      if (!showIdentity && focusedAccount.current && focusWasRemoved) {
        asideRef.current?.querySelector<HTMLButtonElement>('.sidebar-keep-visible-btn')?.focus()
      }
      if (!showIdentity) focusedAccount.current = false
      return
    }
    const avatar = asideRef.current?.querySelector<HTMLButtonElement>('.sidebar-rail-avatar')
    const expand = asideRef.current?.querySelector<HTMLButtonElement>('.sidebar-keep-visible-btn')
    if (showIdentity && window.innerWidth <= 768 && focusedRailControl.current === 'expand' && document.activeElement === expand) {
      avatar?.focus()
    } else if (!showIdentity && focusedRailControl.current === 'avatar' && focusWasRemoved) {
      expand?.focus()
    }
  }, [collapsed, showIdentity])
  useEffect(() => {
    if (!collapsed && focusAccountOnExpand.current) {
      const card = asideRef.current?.querySelector<HTMLElement>('#sidebar-identity')
      const action = card?.querySelector<HTMLElement>('.sidebar-identity-action:not(:disabled)')
      const target = focusAccountOnExpand.current === 'action' ? action || card : card
      focusAccountOnExpand.current = null
      target?.focus()
    } else if (collapsed && focusAvatarOnCollapse.current) {
      focusAvatarOnCollapse.current = false
      const avatar = asideRef.current?.querySelector<HTMLElement>('.sidebar-rail-avatar')
      const brand = asideRef.current?.querySelector<HTMLElement>('.sidebar-brand')
      const target = avatar || brand
      target?.focus()
    }
  }, [collapsed])
  const closeWorkspaceMenus = useCallback(() => {
    setWorkspaceOpen(false)
    setDomainOpen(false)
    setProjectOpen(false)
    setApplicationOpen(false)
    setReleaseOpen(false)
  }, [])

  useEffect(() => {
    if (!workspaceOpen && !domainOpen && !projectOpen && !applicationOpen && !releaseOpen) {
      return undefined
    }

    const isInsideOpenMenu = (target: Node) => (
      (domainOpen && Boolean(domainSelectorRef.current?.contains(target))) ||
      (projectOpen && Boolean(projectSelectorRef.current?.contains(target))) ||
      (applicationOpen && Boolean(applicationSelectorRef.current?.contains(target))) ||
      (releaseOpen && Boolean(releaseSelectorRef.current?.contains(target))) ||
      (workspaceOpen && Boolean(workspaceRef.current?.contains(target)))
    )

    const handlePointerDown = (event: PointerEvent) => {
      const target = event.target
      if (!(target instanceof Node) || isInsideOpenMenu(target)) {
        return
      }
      closeWorkspaceMenus()
    }

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        const active = document.activeElement
        const restoreWorkspaceFocus = workspaceOpen && active instanceof Node && Boolean(workspaceRef.current?.contains(active))
        closeWorkspaceMenus()
        if (restoreWorkspaceFocus) {
          workspaceSummaryRef.current?.focus()
        }
      }
    }

    document.addEventListener('pointerdown', handlePointerDown, true)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown, true)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [applicationOpen, closeWorkspaceMenus, domainOpen, projectOpen, releaseOpen, workspaceOpen])

  const dialogOpen = showProjectModal || showApplicationModal || showReleaseModal

  // Measure hover at the physical rail. React enter/leave also includes
  // tooltips and dialogs rendered in portals outside the sidebar.
  useEffect(() => {
    const aside = asideRef.current
    if (!aside) return
    const enter = (event: PointerEvent) => {
      if (event.pointerType === 'mouse' && !event.buttons && window.innerWidth > 768) setHovering(true)
    }
    const leave = (event: PointerEvent) => {
      if (event.pointerType === 'mouse') setHovering(false)
    }
    const handleResize = () => {
      if (window.innerWidth <= 768) setHovering(false)
    }
    aside.addEventListener('pointerenter', enter)
    aside.addEventListener('pointerleave', leave)
    window.addEventListener('resize', handleResize)
    return () => {
      aside.removeEventListener('pointerenter', enter)
      aside.removeEventListener('pointerleave', leave)
      window.removeEventListener('resize', handleResize)
    }
  }, [])

  // Only a fresh pointer entry starts a preview. Explicit actions (especially
  // Hide) cancel the current entry even when the cursor stays over the rail.
  useEffect(() => {
    const aside = asideRef.current
    if (!aside || dialogOpen) return
    if (collapsed && hovering) {
      const timer = window.setTimeout(() => {
        // A shorter footer would clamp scrollTop when the nav is scrolled
        // to the end, moving the last destination out from under the cursor.
        const footer = aside.querySelector<HTMLElement>('.sidebar-footer')
        if (footer) footer.style.setProperty('--rail-footer-height', `${footer.offsetHeight}px`)
        // Preserve focus when replacing the avatar, without selecting Sign out.
        if (aside.querySelector('.sidebar-rail-avatar:focus')) focusAccountOnExpand.current = 'card'
        setMode('hover')
      }, 100)
      return () => window.clearTimeout(timer)
    }
    if (mode !== 'hover' || hovering) return

    let timer: number
    const scheduleClose = () => {
      window.clearTimeout(timer)
      timer = window.setTimeout(() => {
        // Keep keyboard users on controls that disappear or become disabled.
        // The next focus change retries the close after focus has settled.
        const active = document.activeElement
        if (aside.contains(active) && active?.matches(':focus-visible') &&
          active.closest('.workspace-context, .sidebar-identity-action, .dev-view-control')) return
        focusAvatarOnCollapse.current = !!aside.querySelector('.sidebar-identity:focus')
        closeWorkspaceMenus()
        setDevViewOpen(false)
        setMode('collapsed')
      }, 150)
    }
    scheduleClose()
    aside.addEventListener('focusout', scheduleClose)
    return () => {
      window.clearTimeout(timer)
      aside.removeEventListener('focusout', scheduleClose)
    }
  }, [closeWorkspaceMenus, collapsed, dialogOpen, hovering, mode])

  useEffect(() => {
    // Let the workspace menu, build details or a dialog handle Escape first.
    const aside = asideRef.current
    if (!aside || mode !== 'hover' || dialogOpen || workspaceOpen) return
    const dismissPreview = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || aside.querySelector('.build-badge-popover')) return
      if (devViewOpen) {
        setDevViewOpen(false)
        if (aside.querySelector('.dev-view-panel:focus-within')) {
          aside.querySelector<HTMLButtonElement>('.dev-view-toggle')?.focus()
        }
        return
      }
      if (aside.querySelector('.dev-view-toggle:focus')) {
        aside.querySelector<HTMLButtonElement>('.sidebar-keep-visible-btn')?.focus()
      }
      focusAvatarOnCollapse.current = !!aside.querySelector('.sidebar-identity:focus-within')
      setHovering(false)
      setMode('collapsed')
    }
    document.addEventListener('keydown', dismissPreview)
    return () => document.removeEventListener('keydown', dismissPreview)
  }, [devViewOpen, dialogOpen, mode, workspaceOpen])

  // Empty rail space toggles the sidebar without interfering with controls.
  useEffect(() => {
    const aside = asideRef.current
    if (!aside) return undefined
    const toggleFromEmptySpace = (event: MouseEvent) => {
      if (event.button !== 0 || !(event.target instanceof Element) || event.target.closest(RAIL_CONTROL_SELECTOR)) return
      if (!event.target.matches('.sidebar, .sidebar-nav, .sidebar-nav-group, .sidebar-footer, .sidebar-footer-meta, .sidebar-footer-row')) return
      closeWorkspaceMenus()
      setDevViewOpen(false)
      setHovering(false)
      setMode(current => current === 'pinned' ? current : current === 'collapsed' ? 'manual' : 'collapsed')
    }
    aside.addEventListener('click', toggleFromEmptySpace)
    return () => aside.removeEventListener('click', toggleFromEmptySpace)
  }, [closeWorkspaceMenus])

  const navigateTo = (page: NavPage) => {
    onNavigate(page)
    closeWorkspaceMenus()
    setHovering(false)
    if (!keepVisible) {
      setDevViewOpen(false)
      setMode('collapsed')
    }
  }

  const willCollapse = keepVisible || mode === 'account'

  const toggleKeepVisible = () => {
    setHovering(false)
    writeSidebarKeepVisible(!willCollapse)
    if (willCollapse) {
      closeWorkspaceMenus()
      setDevViewOpen(false)
      focusAvatarOnCollapse.current = true
    }
    setMode(willCollapse ? 'collapsed' : 'pinned')
  }

  const toggleWorkspace = () => {
    setWorkspaceOpen(open => (collapsed ? true : !open))
    setDomainOpen(false)
    setProjectOpen(false)
    setApplicationOpen(false)
    setReleaseOpen(false)
    expandForControl()
  }

  // The menus only render expanded, so a click while collapsed has to open the
  // rail as well or it silently does nothing.
  const toggleDomainMenu = () => {
    setWorkspaceOpen(true)
    setDomainOpen(open => (collapsed ? true : !open))
    setProjectOpen(false)
    setApplicationOpen(false)
    setReleaseOpen(false)
    expandForControl()
  }

  const toggleProjectMenu = () => {
    setWorkspaceOpen(true)
    setDomainOpen(false)
    setProjectOpen(open => (collapsed ? true : !open))
    setApplicationOpen(false)
    setReleaseOpen(false)
    expandForControl()
  }

  // The 'user' preview emulates an editor, so it is named for that role.
  const devViewModeLabel = devViewMode === 'user' ? 'Editor' : 'Admin'

  const toggleApplicationMenu = () => {
    setWorkspaceOpen(true)
    setDomainOpen(false)
    setProjectOpen(false)
    setApplicationOpen(open => (collapsed ? true : !open))
    setReleaseOpen(false)
    expandForControl()
  }

  const toggleReleaseMenu = () => {
    setWorkspaceOpen(true)
    setDomainOpen(false)
    setProjectOpen(false)
    setApplicationOpen(false)
    setReleaseOpen(open => (collapsed ? true : !open))
    expandForControl()
  }

  const handleNewProject = async (name: string) => {
    if (!onCreateProject) return
    await onCreateProject(name)
    setProjectOpen(false)
  }

  const handleNewApplication = async (name: string) => {
    if (!onCreateApplication) return
    await onCreateApplication(name)
    setApplicationOpen(false)
  }

  const handleNewRelease = async (name: string) => {
    if (!onCreateRelease) return
    await onCreateRelease(name)
    setReleaseOpen(false)
  }

  const handleLogout = async () => {
    if (!authStatus?.logout_csrf_token || !logoutURL || logoutPending) {
      return
    }
    setLogoutPending(true)
    setLogoutError('')
    try {
      const res = await logout(authStatus.logout_csrf_token)
      if (typeof window !== 'undefined') {
        if (authStatus.mode === 'local') {
          window.location.reload()
        } else {
          window.location.assign(res.redirect_url ? resolveApiResourceUrl(res.redirect_url) : logoutURL)
        }
      }
    } catch (error) {
      setLogoutError(error instanceof Error ? error.message : 'Unable to sign out.')
      setLogoutPending(false)
    }
  }

  const handleDevPreviewLogout = () => {
    if (onDevPreviewLogout) {
      onDevPreviewLogout()
      return
    }
    setDevViewMode('admin')
  }

  return (
    <div className={`sidebar-shell ${collapsed || mode === 'hover' ? '' : 'overlay-open'}`}>
    <aside
      ref={asideRef}
      className={`sidebar ${collapsed ? 'collapsed' : mode === 'hover' ? 'hover-open' : ''}`}
      onPointerDownCapture={() => { if (collapsed) setHovering(false) }}
    >
      <button type="button" className="sidebar-brand" onClick={() => navigateTo('dashboard')} aria-label="APEX Load dashboard">
        <Logo size={28} className="brand-icon" title="APEX Load" />
        {!collapsed && <span className="brand-name">APEX Load</span>}
      </button>

      <div className={`sidebar-workspace ${workspaceOpen ? 'open' : ''}`} ref={workspaceRef}>
        <TooltipButton
          ref={workspaceSummaryRef}
          type="button"
          className="workspace-summary"
          onClick={toggleWorkspace}
          aria-label={`Workspace context. ${workspaceLabel}`}
          title={collapsed ? workspaceLabel : undefined}
          tooltipPlacement="right"
          aria-expanded={workspaceOpen && !collapsed}
          aria-controls="sidebar-workspace-context"
        >
          <span className="workspace-summary-icon" aria-hidden="true">◈</span>
          {!collapsed && (
            <span className="workspace-summary-copy">
              <span className="workspace-summary-kicker">Workspace</span>
              <span className="workspace-summary-label">{workspaceLabel}</span>
            </span>
          )}
          {!collapsed && <span className="project-chevron" aria-hidden="true">⌄</span>}
        </TooltipButton>
        <div
          className="workspace-context"
          id="sidebar-workspace-context"
          aria-label="Workspace context selectors"
          aria-hidden={!workspaceOpen || collapsed}
        >
            <p className="workspace-context-heading">Change workspace</p>
      <div className="sidebar-project" ref={domainSelectorRef}>
        <TooltipButton
          className="project-selector"
          onClick={toggleDomainMenu}
          title={collapsed ? activeDomain?.name || 'Domain' : undefined}
          tooltipPlacement="right"
          aria-label={`Select domain. Current domain: ${activeDomain?.name || 'none'}`}
          aria-expanded={domainOpen && !collapsed}
          aria-controls="sidebar-domain-options"
        >
          <span className="project-icon">◇</span>
          {!collapsed && (
            <>
              <span className="project-name">{activeDomain?.name || 'Domain'}</span>
              <span className="project-chevron">⌄</span>
            </>
          )}
        </TooltipButton>
        {domainOpen && !collapsed && (
          <div className="project-menu" id="sidebar-domain-options" aria-label="Domain options">
            <div className="project-menu-list">
              {domains.map(domain => (
                <button
                  key={domain.id}
                  className={`project-menu-item ${activeDomain?.id === domain.id ? 'active' : ''}`}
                  aria-current={activeDomain?.id === domain.id ? 'true' : undefined}
                  onClick={() => {
                    onDomainChange?.(domain)
                    setDomainOpen(false)
                  }}
                >
                  {domain.name}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>

      <div className="sidebar-project" ref={projectSelectorRef}>
        <TooltipButton
          className="project-selector"
          onClick={toggleProjectMenu}
          title={collapsed ? activeProject?.name || 'Project' : undefined}
          tooltipPlacement="right"
          aria-label={`Select project. Current project: ${activeProject?.name || 'none'}`}
          aria-expanded={projectOpen && !collapsed}
          aria-controls="sidebar-project-options"
        >
          <span className="project-icon">◫</span>
          {!collapsed && (
            <>
              <span className="project-name">{activeProject?.name || 'Project'}</span>
              <span className="project-chevron">⌄</span>
            </>
          )}
        </TooltipButton>
        {projectOpen && !collapsed && (
          <div className="project-menu" id="sidebar-project-options" aria-label="Project options">
            <div className="project-menu-list">
              {projects.length === 0 ? (
                <p className="project-menu-empty">
                  {groupedProjects ? 'No projects available.' : `No projects in ${activeDomain?.name || 'this domain'}`}
                </p>
              ) : groupedProjects ? (() => {
                  // Projects whose domain is not (yet) in the domain list — while
                  // domains load, or when the domain list could not be refreshed —
                  // are still listed, under a neutral heading, instead of vanishing.
                  const knownDomainIDs = new Set(domains.map(domain => domain.id))
                  const ungrouped = projects.filter(project => !knownDomainIDs.has(project.domain_id || 'default'))
                  return <>
                    {domains.map(domain => {
                      const matches = projects.filter(project => (project.domain_id || 'default') === domain.id)
                      if (matches.length === 0) return null
                      return <div key={domain.id} role="group" aria-label={domain.name}>
                        <p className="project-menu-empty" aria-hidden="true">{domain.name}</p>
                        {matches.map(project => renderProjectOption(project))}
                      </div>
                    })}
                    {ungrouped.length > 0 && <div key="__ungrouped" role="group" aria-label="Other projects">
                      <p className="project-menu-empty">Other projects (domain details unavailable)</p>
                      {ungrouped.map(project => renderProjectOption(project, true))}
                    </div>}
                  </>
                })() : projects.map(project => renderProjectOption(project))}
            </div>
            {canCreateProjects && !isDevUserPreview && onCreateProject && (
              <button
                className="project-menu-action"
                onClick={() => {
                  setProjectOpen(false)
                  // Creating a project switches the workspace scope on save, so
                  // resolve unsaved-changes guards before opening the form.
                  runGuarded(() => setShowProjectModal(true))
                }}
              >
                New project
              </button>
            )}
          </div>
        )}
      </div>

      <div className="sidebar-project" ref={applicationSelectorRef}>
        <TooltipButton
          className="project-selector"
          onClick={toggleApplicationMenu}
          title={collapsed ? activeApplication?.name || 'Application' : undefined}
          tooltipPlacement="right"
          aria-label={`Select application. Current application: ${activeApplication?.name || 'none'}`}
          aria-expanded={applicationOpen && !collapsed}
          aria-controls="sidebar-application-options"
        >
          <span className="project-icon">▣</span>
          {!collapsed && (
            <>
              <span className="project-name">{activeApplication?.name || 'Application'}</span>
              <span className="project-chevron">⌄</span>
            </>
          )}
        </TooltipButton>
        {applicationOpen && !collapsed && (
          <div className="project-menu" id="sidebar-application-options" aria-label="Application options">
            <div className="project-menu-list">
              {applications.length === 0 ? (
                <p className="project-menu-empty">
                  {activeProject
                    ? `No applications in ${activeProject.name}`
                    : 'Select a project first'}
                </p>
              ) : applications.map(application => (
                <button
                  key={application.id}
                  className={`project-menu-item ${activeApplication?.id === application.id ? 'active' : ''}`}
                  aria-current={activeApplication?.id === application.id ? 'true' : undefined}
                  onClick={() => {
                    onApplicationChange?.(application)
                    setApplicationOpen(false)
                  }}
                >
                  {application.name}
                </button>
              ))}
            </div>
            {/* Not gated on canCreateProjects: application creation is a wider
                permission than project management on the server (global
                editors qualify), and the Settings create row matches. A
                denied create surfaces its error in the dialog. */}
            {activeProject && !isDevUserPreview && onCreateApplication && (
              <button
                className="project-menu-action"
                onClick={() => {
                  setApplicationOpen(false)
                  runGuarded(() => setShowApplicationModal(true))
                }}
              >
                New application
              </button>
            )}
          </div>
        )}
      </div>

      <div className="sidebar-project" ref={releaseSelectorRef}>
        <TooltipButton
          className="project-selector"
          onClick={toggleReleaseMenu}
          title={collapsed ? activeRelease?.name || 'Release' : undefined}
          tooltipPlacement="right"
          aria-label={`Select release. Current release: ${activeRelease?.name || 'none'}`}
          aria-expanded={releaseOpen && !collapsed}
          aria-controls="sidebar-release-options"
        >
          <span className="project-icon">◆</span>
          {!collapsed && (
            <>
              <span className="project-name">{activeRelease?.name || 'Release'}</span>
              <span className="project-chevron">⌄</span>
            </>
          )}
        </TooltipButton>
        {releaseOpen && !collapsed && (
          <div className="project-menu" id="sidebar-release-options" aria-label="Release options">
            <div className="project-menu-list">
              {!activeApplication ? (
                <p className="project-menu-empty">Select an application first</p>
              ) : releases.length === 0 ? (
                <p className="project-menu-empty">No releases in {activeApplication.name}</p>
              ) : releases.map(release => (
                <button
                  key={release.id}
                  className={`project-menu-item ${activeRelease?.id === release.id ? 'active' : ''}`}
                  aria-current={activeRelease?.id === release.id ? 'true' : undefined}
                  onClick={() => {
                    onReleaseChange?.(release)
                    setReleaseOpen(false)
                  }}
                >
                  {release.name}
                </button>
              ))}
            </div>
            {activeProject && activeApplication && onCreateRelease && canCreateReleases && (
              <button
                className="project-menu-action"
                onClick={() => {
                  setReleaseOpen(false)
                  runGuarded(() => setShowReleaseModal(true))
                }}
              >
                New release
              </button>
            )}
          </div>
        )}
      </div>
          </div>
      </div>

      <nav className="sidebar-nav" aria-label="Primary navigation">
        {visibleNavItemsById.get('new-test') && (
          <TooltipButton
            className={`nav-item nav-item-primary ${active === 'new-test' ? 'active' : ''}`}
            onClick={() => navigateTo('new-test')}
            aria-label="New run"
            title={collapsed ? 'New run' : undefined}
            tooltipPlacement="right"
            aria-current={active === 'new-test' ? 'page' : undefined}
            data-nav-label="New run"
          >
            <span className="nav-icon">{visibleNavItemsById.get('new-test')?.icon}</span>
            {!collapsed && <span className="nav-label">New run</span>}
          </TooltipButton>
        )}
        {NAV_GROUPS.map(group => {
          const items = group.itemIds
            .map(itemId => visibleNavItemsById.get(itemId))
            .filter((item): item is NavItem => Boolean(item))
          if (items.length === 0) return null
          return (
            <div className="sidebar-nav-group" key={group.label}>
              {!collapsed && <p className="sidebar-nav-group-label">{group.label}</p>}
              {items.map(item => (
                <TooltipButton
                  key={item.id}
                  className={`nav-item ${active === item.id ? 'active' : ''}`}
                  onClick={() => navigateTo(item.id)}
                  aria-label={item.label}
                  title={collapsed ? item.label : undefined}
                  tooltipPlacement="right"
                  aria-current={active === item.id ? 'page' : undefined}
                  data-nav-label={item.label}
                >
                  <span className="nav-icon">{item.icon}</span>
                  {!collapsed && <span className="nav-label">{item.label}</span>}
                </TooltipButton>
              ))}
            </div>
          )
        })}
      </nav>

      <div className="sidebar-footer">
        <div className="sidebar-footer-meta">
          {collapsed && showIdentity && (
            // The avatar opens the account card even on narrow screens where
            // the separate sidebar expansion control is not shown.
            <TooltipButton
              type="button"
              className={`sidebar-rail-avatar ${sessionExpiryNotice ? (sessionExpiryNotice === 'Session expired' ? 'session-expired' : 'session-warning') : ''}`}
              aria-label={`Open account controls for ${[identityName, identityMeta, sessionExpiryNotice].filter(Boolean).join('. ')}`}
              title={`Open account controls · ${[identityName, identityMeta, sessionExpiryNotice].filter(Boolean).join(' · ')}`}
              tooltipPlacement="right"
              aria-expanded={false}
              aria-controls="sidebar-identity"
              onFocus={() => { focusedRailControl.current = 'avatar' }}
              onBlur={event => {
                if (event.relatedTarget || event.currentTarget.isConnected) focusedRailControl.current = null
              }}
              onClick={() => {
                focusAccountOnExpand.current = 'action'
                setMode('account')
              }}
            >
              <span aria-hidden="true">{identityInitials}</span>
              {sessionExpiryNotice && <span className="sidebar-rail-avatar-alert" aria-hidden="true">!</span>}
            </TooltipButton>
          )}
          {!collapsed && showIdentity && (
            <div className="sidebar-identity" id="sidebar-identity" tabIndex={-1} title={identityTitle}
              onFocusCapture={() => { focusedAccount.current = true }}
              onBlurCapture={event => {
                if (event.relatedTarget && event.currentTarget.contains(event.relatedTarget as Node)) return
                if (event.relatedTarget || event.currentTarget.isConnected) focusedAccount.current = false
              }}>
              <div className="sidebar-identity-avatar" aria-hidden="true">{identityInitials}</div>
              <div className="sidebar-identity-copy">
                <span className="sidebar-identity-name">{identityName}</span>
                {identityMeta && <span className="sidebar-identity-meta">{identityMeta}</span>}
                {sessionExpiryNotice && <span className="sidebar-identity-session">{sessionExpiryNotice}</span>}
                {logoutURL && (canPostLogout ? (
                  <button
                    type="button"
                    className="sidebar-identity-action sidebar-identity-action-button"
                    onClick={handleLogout}
                    disabled={logoutPending}
                  >
                    {logoutPending ? 'Signing out…' : 'Sign out'}
                  </button>
                ) : (
                  <a className="sidebar-identity-action" href={logoutURL} onClick={event => { if (event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) clearPoolSessionNotes() }}>Sign out</a>
                ))}
                {logoutError && <span className="sidebar-identity-meta" role="alert">{logoutError}</span>}
              </div>
            </div>
          )}
          {isDevDashboard && (
            <div className="dev-view-control">
              <TooltipButton
                type="button"
                className="dev-view-toggle"
                disabled={collapsed}
                aria-label={`Preview permissions. Current mode: ${devViewModeLabel}`}
                title={collapsed ? `Preview permissions (${devViewModeLabel})` : undefined}
                tooltipPlacement="right"
                aria-expanded={devViewOpen && !collapsed}
                aria-controls="sidebar-dev-view-panel"
                onClick={() => {
                  setDevViewOpen(open => (collapsed ? true : !open))
                  expandForControl()
                }}
              >
                <span className="dev-view-toggle-badge" aria-hidden="true" />
                {!collapsed && <span>Preview permissions</span>}
              </TooltipButton>
              {devViewOpen && !collapsed && (
                <div className="dev-view-panel" id="sidebar-dev-view-panel" aria-label="Development preview mode">
              <div className="dev-view-label-row">
                <span>Dev View</span>
                {isDevUserPreview && <span className="dev-view-badge">Editor preview</span>}
              </div>
              <div className="dev-view-segmented" role="group" aria-label="Development dashboard view">
                <button
                  type="button"
                  className={devViewMode === 'admin' ? 'active' : ''}
                  aria-pressed={devViewMode === 'admin'}
                  onClick={() => setDevViewMode('admin')}
                >
                  Admin
                </button>
                <button
                  type="button"
                  className={devViewMode === 'user' ? 'active' : ''}
                  aria-pressed={devViewMode === 'user'}
                  onClick={() => setDevViewMode('user')}
                >
                  Editor
                </button>
              </div>
              <button
                type="button"
                className="sidebar-identity-action sidebar-identity-action-button"
                onClick={handleDevPreviewLogout}
              >
                Sign out
              </button>
                </div>
              )}
            </div>
          )}
          <div className="sidebar-footer-row">
            <div className={`sidebar-status ${connectionClass}`} title={collapsed ? `Live connection: ${connectionLabel}` : undefined} role="status" aria-live="polite">
              <span className="status-dot" aria-hidden="true" />
              {/* Visually hidden in the collapsed rail, but still announced. */}
              <span className="status-text"><span className="sr-only">Live connection: </span>{connectionLabel}</span>
            </div>
            <BuildBadge placement="up" />
          </div>
          <TooltipButton
            type="button"
            className={`sidebar-keep-visible-btn ${keepVisible ? 'active' : ''}`}
            onClick={toggleKeepVisible}
            aria-pressed={keepVisible}
            aria-label={willCollapse ? 'Hide' : 'Keep visible'}
            title={collapsed ? 'Keep sidebar visible' : undefined}
            tooltipPlacement="right"
            onFocus={() => { if (collapsed) focusedRailControl.current = 'expand' }}
            onBlur={event => {
              if (event.relatedTarget || event.currentTarget.isConnected) focusedRailControl.current = null
            }}
          >
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              {willCollapse ? (
                <>
                  <path d="M9.88 9.88a3 3 0 1 0 4.24 4.24" />
                  <path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68" />
                  <path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61" />
                  <line x1="2" y1="2" x2="22" y2="22" />
                </>
              ) : (
                <>
                  <path d="M12 17v5" />
                  <path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z" />
                </>
              )}
            </svg>
            {!collapsed && <span>{willCollapse ? 'Hide' : 'Keep visible'}</span>}
          </TooltipButton>
        </div>
      </div>
      {showProjectModal && (
        <ProjectModal
          title="New project"
          returnFocusSelector='[aria-controls="sidebar-project-options"]'
          onClose={() => setShowProjectModal(false)}
          onSubmit={handleNewProject}
        />
      )}
      {showApplicationModal && (
        <ProjectModal
          title="New application"
          returnFocusSelector='[aria-controls="sidebar-application-options"]'
          onClose={() => setShowApplicationModal(false)}
          onSubmit={handleNewApplication}
        />
      )}
      {showReleaseModal && (
        <ProjectModal
          title="New release"
          returnFocusSelector='[aria-controls="sidebar-release-options"]'
          namePlaceholder="Release name"
          onClose={() => setShowReleaseModal(false)}
          onSubmit={handleNewRelease}
        />
      )}
    </aside>
    </div>
  )
}

const ROLE_LABELS: Record<string, string> = {
  system_admin: 'System Admin',
  project_admin: 'Project Admin',
  editor: 'Editor',
  viewer: 'Viewer',
}

const ROLE_PRIORITY: Record<string, number> = {
  system_admin: 4,
  project_admin: 3,
  editor: 2,
  viewer: 1,
}

interface IdentityScope {
  domainId?: string
  applicationRepositoryId?: string
  projectId?: string
}

function formatIdentityName(authStatus?: DashboardAuthStatus): string {
  const user = authStatus?.user
  return user?.display_name || user?.subject || 'User'
}

function formatIdentityInitials(identityName: string): string {
  return identityName
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() || '')
    .join('') || 'SR'
}

function formatIdentityMeta(authStatus?: DashboardAuthStatus, scope: IdentityScope = {}): string {
  const user = authStatus?.user
  if (!user) {
    return ''
  }

  const relevantRoles = [
    ...(user.global_roles || []),
    ...(scope.domainId ? user.domain_roles?.[scope.domainId] || [] : []),
    ...(scope.applicationRepositoryId
      ? user.application_repository_roles?.[scope.applicationRepositoryId] || []
      : []),
    ...(scope.projectId ? user.project_roles?.[scope.projectId] || [] : []),
  ]
  const highestRole = relevantRoles.reduce<string | undefined>((highest, role) => {
    if (!highest || (ROLE_PRIORITY[role] || 0) > (ROLE_PRIORITY[highest] || 0)) {
      return role
    }
    return highest
  }, undefined)
  if (highestRole) {
    return ROLE_LABELS[highestRole] || highestRole
  }

  return user.email || user.subject
}

function formatIdentityTitle(authStatus?: DashboardAuthStatus, identityMeta?: string): string {
  const user = authStatus?.user
  if (!user) {
    return ''
  }

  const parts = [user.display_name || user.subject]
  if (user.email) {
    parts.push(user.email)
  }
  if (identityMeta && identityMeta !== user.email && identityMeta !== user.subject) {
    parts.push(identityMeta)
  }
  return parts.join(' • ')
}

function resolveSessionDeadline(authStatus?: DashboardAuthStatus): number | undefined {
  if (!authStatus?.authenticated || (authStatus.mode !== 'oidc' && authStatus.mode !== 'local')) {
    return undefined
  }
  const expiresAt = Date.parse(authStatus.session_expires_at || '')
  if (Number.isFinite(expiresAt)) {
    return expiresAt
  }
  const ttl = authStatus.session_ttl_seconds
  if (typeof ttl !== 'number' || !Number.isFinite(ttl) || ttl <= 0) {
    return undefined
  }
  return Date.now() + ttl * 1000
}

function formatSessionExpiryNotice(
  authStatus: DashboardAuthStatus | undefined,
  sessionDeadline: number | undefined,
  now: number,
): string {
  if (
    !authStatus?.authenticated
    || (authStatus.mode !== 'oidc' && authStatus.mode !== 'local')
    || sessionDeadline === undefined
  ) {
    return ''
  }
  const remainingSeconds = Math.ceil((sessionDeadline - now) / 1000)
  if (remainingSeconds <= 0) return 'Session expired'
  if (remainingSeconds > 15 * 60) return ''
  const minutes = Math.max(1, Math.ceil(remainingSeconds / 60))
  return `Session expires in ${minutes} min`
}
