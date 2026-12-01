import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import PersonalSettings, { type PersonalSection, type PersonalSettingsProps } from './PersonalSettings'
import SettingsRightRail from './SettingsRightRail'
import { type ConfiguredSettingEntry } from './settingsConfiguredSummaryModel'
import { type SelectedSettingTarget } from './settingsHelpCatalog'
import { useSettingFieldSelection } from './useSettingFieldSelection'
import { useTopbarContribution } from '../hooks/TopbarContributionProvider'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { sanitizeReturnToOrigin } from './sharedAssetsNavigation'
import ReturnBanner from './ux/ReturnBanner'
import { useSectionListKeys } from './ux/useSectionListKeys'

const RIGHT_RAIL_COLLAPSED_STORAGE_KEY = 'apexload.settings.rightRailCollapsed'

const PERSONAL_SECTIONS: { id: PersonalSection; title: string }[] = [
  { id: 'appearance', title: 'Appearance' },
  { id: 'workspace', title: 'Tables & editor' },
  { id: 'notifications', title: 'Notifications' },
  { id: 'account', title: 'Account' },
]

type Props = PersonalSettingsProps & {
  destinationId?: string
  returnTo?: string
  onDestinationChange: (id: string) => void
}

export default function UserSettingsPage({ destinationId, returnTo: requestedReturn, onDestinationChange, ...props }: Props) {
  const headingRef = useRef<HTMLHeadingElement>(null)
  const navRef = useSectionListKeys()
  const requested = destinationId?.replace(/^personal-/, '')
  const administrativeDestination = !!destinationId && !destinationId.startsWith('personal-') && destinationId !== 'preferences'
  const returnTo = sanitizeReturnToOrigin(requestedReturn ?? '', 'settings')
  const destination = PERSONAL_SECTIONS.find(item => item.id === requested) || PERSONAL_SECTIONS[0]
  const [rightRailCollapsed, setRightRailCollapsed] = useState(
    () => readStoredString(RIGHT_RAIL_COLLAPSED_STORAGE_KEY) === 'true',
  )
  const [selectedFieldTarget, setSelectedFieldTarget] = useState<SelectedSettingTarget | null>(null)
  const pendingJumpRef = useRef<{
    destinationId: string
    selectedField: SelectedSettingTarget
    domSelector?: string
  } | null>(null)

  useEffect(() => {
    const jump = pendingJumpRef.current
    const currentId = `personal-${destination.id}`
    if (jump && jump.destinationId === currentId) {
      setSelectedFieldTarget(jump.selectedField)
      const frame = requestAnimationFrame(() => {
        if (pendingJumpRef.current === jump) {
          pendingJumpRef.current = null
        }
        if (jump.domSelector) {
          const el = document.querySelector<HTMLElement>(`.personal-settings-page .settings-main ${jump.domSelector}`)
          el?.focus({ preventScroll: true })
          el?.scrollIntoView?.({ block: 'center' })
        }
      })
      return () => cancelAnimationFrame(frame)
    }
    pendingJumpRef.current = null
    setSelectedFieldTarget(null)
    return undefined
  }, [destination.id])

  const toggleRightRail = () => {
    setRightRailCollapsed(prev => {
      const next = !prev
      writeStoredString(RIGHT_RAIL_COLLAPSED_STORAGE_KEY, next ? 'true' : 'false')
      return next
    })
  }

  const handleSelectSettingField = useCallback((resolved: SelectedSettingTarget) => {
    setSelectedFieldTarget(prev => (
      prev?.key === resolved.key && prev?.rowIndex === resolved.rowIndex ? prev : resolved
    ))
  }, [])

  const { callbackRef: settingsMainCallbackRef } = useSettingFieldSelection(handleSelectSettingField)

  const handleJumpToSetting = (entry: ConfiguredSettingEntry) => {
    const target: SelectedSettingTarget = { key: entry.key, rowIndex: entry.rowIndex }
    pendingJumpRef.current = {
      destinationId: entry.destinationId,
      selectedField: target,
      domSelector: entry.domSelector,
    }
    if (entry.destinationId === `personal-${destination.id}`) {
      pendingJumpRef.current = null
      setSelectedFieldTarget(target)
      requestAnimationFrame(() => {
        if (entry.domSelector) {
          const el = document.querySelector<HTMLElement>(`.personal-settings-page .settings-main ${entry.domSelector}`)
          el?.focus({ preventScroll: true })
          el?.scrollIntoView?.({ block: 'center' })
        }
      })
      return
    }
    onDestinationChange(entry.destinationId)
  }

  const contribution = useMemo(() => ({
    id: 'personal-settings',
    title: 'Settings',
    controls: <span className="ux-save-status">Applies immediately</span>,
    priority: 10,
  }), [])
  useTopbarContribution(contribution)

  return <div className="page settings-page personal-settings-page">
    {administrativeDestination && <section className="settings-subsection" role="note"><h2>Administrator settings</h2><p>Your account can manage personal preferences here. The requested setting requires administrator access.</p><ReturnBanner returnTo={returnTo} owner="settings" /></section>}
    {!administrativeDestination && <ReturnBanner returnTo={returnTo} owner="settings" />}
    {/* Personal sections share the responsive .section-nav rail layout used across Access and Shared assets. */}
    <div className={`settings-tabbed-layout has-settings-right-rail${rightRailCollapsed ? ' right-rail-collapsed' : ''}`}>
      <nav ref={navRef} id="personal-settings-navigation" className="section-nav personal-settings-navigation" aria-label="Personal settings sections">
        <div>
          <h3>Personal</h3>
          {PERSONAL_SECTIONS.map(item => <button
            key={item.id}
            type="button"
            className={destination.id === item.id ? 'active' : ''}
            aria-current={destination.id === item.id ? 'page' : undefined}
            onClick={() => {
              pendingJumpRef.current = null
              onDestinationChange('personal-' + item.id)
              // Stacked layouts put the section below the list; move focus to it.
              if (window.innerWidth <= 1100) headingRef.current?.focus()
            }}
          >{item.title}</button>)}
        </div>
      </nav>
      <div ref={settingsMainCallbackRef} className="settings-main">
        <header className="settings-task-heading">
          <p>Personal</p>
          <h2 ref={headingRef} tabIndex={-1}>{destination.title}</h2>
          <p>Applies to: This browser only</p>
          <p className="setting-desc">Preferences apply immediately and are remembered in this browser when local storage is available. They do not change team or deployment settings.</p>
        </header>
        <PersonalSettings {...props} section={destination.id} />
      </div>
      <SettingsRightRail
        mode="personal"
        destinationId={`personal-${destination.id}`}
        scopeLabel="This browser only"
        persistenceText="Saves in this browser"
        accessText={destination.id === 'account' ? 'Read-only session details' : 'Editable in this browser'}
        selectedField={selectedFieldTarget}
        onClearSelection={() => setSelectedFieldTarget(null)}
        onJumpToSetting={handleJumpToSetting}
        collapsed={rightRailCollapsed}
        onToggleCollapsed={toggleRightRail}
        theme={props.theme}
        authStatus={props.authStatus}
      />
    </div>
  </div>
}
