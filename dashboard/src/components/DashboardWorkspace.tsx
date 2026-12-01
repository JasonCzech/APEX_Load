import TabList from './ux/TabList'
import PanelToggle from './ux/PanelToggle'
import { handleTabKey } from './tabKeyboard'
import { settingsHref } from './settingsNavigation'
import { useEffect, useId, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent } from 'react'
import {
  CARD_WIDTH_SEQUENCE,
  normalizeProfile,
  normalizeWorkspaceProfiles,
  slugifyWorkspaceId,
  uniqueId,
  type DashboardWorkspaceCard,
  type DashboardWorkspaceCardWidth,
  type DashboardWorkspaceContext,
  type DashboardWorkspaceDefaultCardInsertion,
  type DashboardWorkspaceProfile,
  type DashboardWorkspaceTab,
} from './dashboardWorkspaceModel'
import { readStoredJSON, writeStoredJSON } from '../utils/browserStorage'
import { useKeyboardShortcuts } from '../hooks/KeyboardShortcutProvider'
export type {
  DashboardWorkspaceCard,
  DashboardWorkspaceCardWidth,
  DashboardWorkspaceContext,
  DashboardWorkspaceDefaultCardInsertion,
  DashboardWorkspaceProfile,
  DashboardWorkspaceTab,
} from './dashboardWorkspaceModel'

export type DashboardWorkspaceTabChangeSource = 'sync' | 'user'

interface DashboardWorkspaceProps {
  /** Read-only views should not expose dashboard-builder controls. */
  allowCustomization?: boolean
  activeStorageKey: string
  ariaLabel: string
  cardLibraryStorageKey: string
  cards: DashboardWorkspaceCard[]
  context?: DashboardWorkspaceContext
  defaultCardInsertions?: DashboardWorkspaceDefaultCardInsertion[]
  defaultProfile: DashboardWorkspaceProfile
  initialActiveTabId?: string
  onActiveTabChange?: (tabId: string, source: DashboardWorkspaceTabChangeSource) => void
  storageKey: string
  onSaveToProject?: (profile: DashboardWorkspaceProfile, mode: 'save' | 'import') => Promise<void>
  projectProfiles?: DashboardWorkspaceProfile[]
}

interface WorkspaceActiveState {
  autoApply: boolean
  profileId: string
}

interface TabContextMenuState {
  tabId: string
  x: number
  y: number
}

type DragPayload =
  | { type: 'tab'; id: string }
  | { type: 'card'; id: string; sourceTabId: string }
  | { type: 'library-card'; id: string }

const DEFAULT_ACTIVE_STATE: WorkspaceActiveState = {
  autoApply: true,
  profileId: 'default',
}

function moveId(ids: string[], draggedId: string, targetId: string) {
  if (draggedId === targetId) return ids
  const next = ids.filter(id => id !== draggedId)
  const targetIndex = next.indexOf(targetId)
  if (targetIndex === -1) return ids
  next.splice(targetIndex, 0, draggedId)
  return next
}

function moveIdByOffset(ids: string[], id: string, offset: number) {
  const index = ids.indexOf(id)
  if (index < 0) return ids
  const targetIndex = Math.max(0, Math.min(ids.length - 1, index + offset))
  if (targetIndex === index) return ids
  const next = ids.filter(item => item !== id)
  next.splice(targetIndex, 0, id)
  return next
}

function moveIdToEdge(ids: string[], id: string, edge: 'start' | 'end') {
  if (!ids.includes(id)) return ids
  const next = ids.filter(item => item !== id)
  if (edge === 'start') return [id, ...next]
  return [...next, id]
}

function insertCardId(cardIds: string[], cardId: string, beforeCardId?: string) {
  if (cardIds.includes(cardId)) return cardIds
  if (!beforeCardId) return [...cardIds, cardId]
  const targetIndex = cardIds.indexOf(beforeCardId)
  if (targetIndex === -1) return [...cardIds, cardId]
  const next = [...cardIds]
  next.splice(targetIndex, 0, cardId)
  return next
}

function insertCardIdAfter(cardIds: string[], cardId: string, afterCardId?: string) {
  if (cardIds.includes(cardId)) return cardIds
  if (!afterCardId) return [...cardIds, cardId]
  const targetIndex = cardIds.indexOf(afterCardId)
  if (targetIndex === -1) return [...cardIds, cardId]
  const next = [...cardIds]
  next.splice(targetIndex + 1, 0, cardId)
  return next
}

function removeCardFromTab(tabs: DashboardWorkspaceTab[], cardId: string, sourceTabId: string) {
  return tabs.map(tab => (tab.id === sourceTabId ? { ...tab, cardIds: tab.cardIds.filter(id => id !== cardId) } : tab))
}

function profileContainsCard(profile: DashboardWorkspaceProfile, cardId: string) {
  if (profile.unassignedCardIds.includes(cardId)) return true
  return profile.tabs.some(tab => tab.cardIds.includes(cardId))
}

function applyDefaultCardInsertions(
  profiles: DashboardWorkspaceProfile[],
  insertions?: DashboardWorkspaceDefaultCardInsertion[],
): DashboardWorkspaceProfile[] {
  if (!insertions || insertions.length === 0 || typeof window === 'undefined') return profiles
  let nextProfiles = profiles
  for (const insertion of insertions) {
    if (!insertion.key || readStoredJSON<boolean>(insertion.key, false)) {
      continue
    }
    nextProfiles = nextProfiles.map(profile => {
      if (profile.id !== insertion.profileId || profileContainsCard(profile, insertion.cardId)) {
        return profile
      }
      return {
        ...profile,
        tabs: profile.tabs.map(tab => (
          tab.id === insertion.tabId
            ? { ...tab, cardIds: insertCardIdAfter(tab.cardIds, insertion.cardId, insertion.afterCardId) }
            : tab
        )),
      }
    })
    writeStoredJSON(insertion.key, true)
  }
  return nextProfiles
}

function createProfileCopy(profile: DashboardWorkspaceProfile, existingIds: string[], name: string): DashboardWorkspaceProfile {
  return {
    ...profile,
    id: uniqueId(name, existingIds),
    name,
    tabs: profile.tabs.map(tab => ({ ...tab, cardIds: [...tab.cardIds], cardWidths: tab.cardWidths ? { ...tab.cardWidths } : undefined })),
    unassignedCardIds: [...profile.unassignedCardIds],
  }
}

function defaultCardWidth(card: DashboardWorkspaceCard): DashboardWorkspaceCardWidth {
  return card.defaultWidth || 'full'
}

function resolvedCardWidth(tab: DashboardWorkspaceTab, card: DashboardWorkspaceCard): DashboardWorkspaceCardWidth {
  return tab.cardWidths?.[card.id] || defaultCardWidth(card)
}

function cardWidthLabel(width: DashboardWorkspaceCardWidth) {
  if (width === 'natural') return 'Natural'
  if (width === 'half') return 'Half'
  return 'Full'
}

function nextCardWidth(width: DashboardWorkspaceCardWidth): DashboardWorkspaceCardWidth {
  const index = CARD_WIDTH_SEQUENCE.indexOf(width)
  return CARD_WIDTH_SEQUENCE[(index + 1) % CARD_WIDTH_SEQUENCE.length]
}

function withoutCardWidth(cardWidths: DashboardWorkspaceTab['cardWidths'], cardId: string) {
  if (!cardWidths) return undefined
  const next = { ...cardWidths }
  delete next[cardId]
  return Object.keys(next).length > 0 ? next : undefined
}

function contextText(context?: DashboardWorkspaceContext) {
  return (context?.tokens || []).filter(Boolean).join(' ').toLowerCase()
}

function matchesProfile(profile: DashboardWorkspaceProfile, context?: DashboardWorkspaceContext) {
  const pattern = profile.matchText?.trim().toLowerCase()
  if (!profile.matchEnabled || !pattern) return false
  const haystack = contextText(context)
  if (!haystack) return false
  return pattern
    .split(',')
    .map(group => group.trim())
    .filter(Boolean)
    .some(group => group.split(/\s+/).every(term => haystack.includes(term)))
}

function chooseAutoProfile(profiles: DashboardWorkspaceProfile[], context?: DashboardWorkspaceContext) {
  return profiles
    .filter(profile => matchesProfile(profile, context))
    .sort((left, right) => (right.priority || 0) - (left.priority || 0))[0]
}

function parseDragPayload(value: string): DragPayload | null {
  try {
    const payload = JSON.parse(value) as DragPayload
    if (payload?.type === 'tab' || payload?.type === 'card' || payload?.type === 'library-card') return payload
  } catch {
    return null
  }
  return null
}

export default function DashboardWorkspace({
  allowCustomization = true,
  activeStorageKey,
  ariaLabel,
  cardLibraryStorageKey,
  cards,
  context,
  defaultCardInsertions,
  defaultProfile,
  initialActiveTabId,
  onActiveTabChange,
  storageKey,
  onSaveToProject,
  projectProfiles = [],
}: DashboardWorkspaceProps) {
  const workspaceShortcuts = useMemo(() => [
    {
      id: `${storageKey}.workspace-tabs`,
      label: 'Move between workspace tabs',
      keys: ['ArrowLeft', 'ArrowRight', 'Home', 'End'],
      group: 'Workspace',
      preventDefault: false,
      priority: 40,
      onTrigger: () => undefined,
    },
    {
      id: `${storageKey}.workspace-reorder`,
      label: 'Reorder focused tab or card',
      keys: ['Shift+ArrowLeft', 'Shift+ArrowRight', 'Shift+ArrowUp', 'Shift+ArrowDown'],
      group: 'Workspace',
      preventDefault: false,
      priority: 40,
      onTrigger: () => undefined,
    },
  ], [storageKey])
  useKeyboardShortcuts(workspaceShortcuts)
  const cardIdSignature = useMemo(() => cards.map(card => card.id).join('|'), [cards])
  const cardIds = useMemo(() => cardIdSignature ? cardIdSignature.split('|') : [], [cardIdSignature])
  const defaultCardInsertionSignature = useMemo(
    () => (defaultCardInsertions || []).map(insertion => `${insertion.key}:${insertion.profileId}:${insertion.tabId}:${insertion.cardId}:${insertion.afterCardId || ''}`).join('|'),
    [defaultCardInsertions],
  )
  const cardMap = useMemo(() => new Map(cards.map(card => [card.id, card])), [cards])
  const [profiles, setProfiles] = useState<DashboardWorkspaceProfile[]>(() => allowCustomization
    ? applyDefaultCardInsertions(
      normalizeWorkspaceProfiles(readStoredJSON<DashboardWorkspaceProfile[]>(storageKey, [defaultProfile]), defaultProfile, cardIds),
      defaultCardInsertions,
    )
    : [defaultProfile],
  )
  const [activeState, setActiveState] = useState<WorkspaceActiveState>(() => {
    if (!allowCustomization) return { autoApply: false, profileId: defaultProfile.id }
    const stored = readStoredJSON<WorkspaceActiveState>(activeStorageKey, DEFAULT_ACTIVE_STATE)
    return {
      autoApply: stored.autoApply ?? true,
      profileId: stored.profileId || defaultProfile.id,
    }
  })
  const [draggedTabId, setDraggedTabId] = useState<string | null>(null)
  const [draggedCardId, setDraggedCardId] = useState<string | null>(null)
  const [cardLibraryCollapsed, setCardLibraryCollapsed] = useState(() => readStoredJSON<boolean>(cardLibraryStorageKey, false))
  const cardLibraryPanelId = useId()
  const [activeTabOverride, setActiveTabOverride] = useState<string | null>(() => initialActiveTabId || null)
  const [collapsedLibraryCategories, setCollapsedLibraryCategories] = useState<Record<string, boolean>>({})
  const [customizing, setCustomizing] = useState(false)
  const [newTabName, setNewTabName] = useState('')
	const [projectSaveState, setProjectSaveState] = useState<'idle' | 'saving' | 'saved' | 'error'>('idle')
	const [selectedProjectProfileId, setSelectedProjectProfileId] = useState('')
  const [tabContextMenu, setTabContextMenu] = useState<TabContextMenuState | null>(null)
  const tabButtonRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const tabMenuItemRef = useRef<HTMLButtonElement | null>(null)
  const pendingTabChangeSourceRef = useRef<DashboardWorkspaceTabChangeSource>('sync')

  useEffect(() => {
    const nextActiveTabOverride = initialActiveTabId || null
    setActiveTabOverride(current => current === nextActiveTabOverride ? current : nextActiveTabOverride)
  }, [initialActiveTabId])

  useEffect(() => {
    setProfiles(previous => allowCustomization
      ? applyDefaultCardInsertions(normalizeWorkspaceProfiles(previous, defaultProfile, cardIds), defaultCardInsertions)
      : [defaultProfile])
  }, [allowCustomization, cardIdSignature, cardIds, defaultCardInsertionSignature, defaultCardInsertions, defaultProfile])

  useEffect(() => {
    if (allowCustomization) writeStoredJSON(storageKey, profiles)
  }, [allowCustomization, profiles, storageKey])

  useEffect(() => {
    if (allowCustomization) writeStoredJSON(activeStorageKey, activeState)
  }, [activeState, activeStorageKey, allowCustomization])

  useEffect(() => {
    if (allowCustomization) writeStoredJSON(cardLibraryStorageKey, cardLibraryCollapsed)
  }, [allowCustomization, cardLibraryCollapsed, cardLibraryStorageKey])

  useEffect(() => {
    if (!tabContextMenu) return undefined
    const triggerTabId = tabContextMenu.tabId
    const closeMenu = () => {
      setTabContextMenu(null)
      window.setTimeout(() => tabButtonRefs.current[triggerTabId]?.focus(), 0)
    }
    const closeOnEscape = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        closeMenu()
      }
    }
    const focusTimer = window.setTimeout(() => tabMenuItemRef.current?.focus(), 0)
    window.addEventListener('click', closeMenu)
    window.addEventListener('keydown', closeOnEscape)
    return () => {
      window.clearTimeout(focusTimer)
      window.removeEventListener('click', closeMenu)
      window.removeEventListener('keydown', closeOnEscape)
    }
  }, [tabContextMenu])

  const selectedProfile = useMemo(() => {
    if (activeState.autoApply) {
      const matched = chooseAutoProfile(profiles, context)
      if (matched) return matched
    }
    return profiles.find(profile => profile.id === activeState.profileId)
      || profiles.find(profile => profile.id === defaultProfile.id)
      || profiles[0]
  }, [activeState.autoApply, activeState.profileId, context, defaultProfile.id, profiles])

  const activeTab = (activeTabOverride ? selectedProfile.tabs.find(tab => tab.id === activeTabOverride) : undefined)
    || selectedProfile.tabs.find(tab => tab.id === selectedProfile.activeTabId)
    || selectedProfile.tabs[0]

  useEffect(() => {
    onActiveTabChange?.(activeTab.id, pendingTabChangeSourceRef.current)
  }, [activeTab.id, onActiveTabChange])

  useEffect(() => {
    pendingTabChangeSourceRef.current = 'sync'
  })

  const contextMenuTab = tabContextMenu
    ? selectedProfile.tabs.find(tab => tab.id === tabContextMenu.tabId)
    : null
  const activeCards = activeTab.cardIds.map(cardId => cardMap.get(cardId)).filter((card): card is DashboardWorkspaceCard => Boolean(card))
  const cardLibraryGroups = useMemo(() => {
    const groupMap = new Map<string, DashboardWorkspaceCard[]>()
    for (const card of cards) {
      const category = card.category?.trim() || 'General'
      const group = groupMap.get(category) || []
      group.push(card)
      groupMap.set(category, group)
    }
    return Array.from(groupMap.entries()).map(([category, groupedCards]) => ({ category, cards: groupedCards }))
  }, [cards])
  const toggleLibraryCategory = (category: string) => {
    setCollapsedLibraryCategories(current => ({ ...current, [category]: !current[category] }))
  }

  const updateProfile = (profileId: string, updater: (profile: DashboardWorkspaceProfile) => DashboardWorkspaceProfile) => {
    pendingTabChangeSourceRef.current = 'user'
    setProfiles(previous => previous.map(profile => (profile.id === profileId ? normalizeProfile(updater(profile), defaultProfile, cardIds) : profile)))
  }

  const selectProfile = (profileId: string) => {
    pendingTabChangeSourceRef.current = 'user'
    setActiveTabOverride(null)
    setActiveState({ profileId, autoApply: false })
  }

  const selectTab = (tabId: string) => {
    setActiveTabOverride(null)
    updateProfile(selectedProfile.id, profile => ({ ...profile, activeTabId: tabId }))
  }

  const addProfile = () => {
    pendingTabChangeSourceRef.current = 'user'
    const name = `Layout ${profiles.length + 1}`
    const next = createProfileCopy(defaultProfile, profiles.map(profile => profile.id), name)
    setProfiles(previous => [...previous, next])
    setActiveTabOverride(null)
    setActiveState({ profileId: next.id, autoApply: false })
  }

  const duplicateProfile = () => {
    pendingTabChangeSourceRef.current = 'user'
    const name = `${selectedProfile.name} Copy`
    const next = createProfileCopy(selectedProfile, profiles.map(profile => profile.id), name)
    setProfiles(previous => [...previous, next])
    setActiveTabOverride(null)
    setActiveState({ profileId: next.id, autoApply: false })
  }

  const deleteProfile = () => {
    if (profiles.length <= 1) return
    pendingTabChangeSourceRef.current = 'user'
    const nextProfiles = profiles.filter(profile => profile.id !== selectedProfile.id)
    setProfiles(nextProfiles)
    setActiveTabOverride(null)
    setActiveState({ profileId: nextProfiles[0]?.id || defaultProfile.id, autoApply: false })
  }

  const resetActiveProfile = () => {
    updateProfile(selectedProfile.id, profile => ({
      ...defaultProfile,
      id: profile.id,
      name: profile.name,
      matchEnabled: profile.matchEnabled,
      matchText: profile.matchText,
      priority: profile.priority,
    }))
  }

  const restoreDefaults = () => {
    pendingTabChangeSourceRef.current = 'user'
    const next = normalizeWorkspaceProfiles([defaultProfile], defaultProfile, cardIds)
    setProfiles(next)
    setActiveTabOverride(null)
    setActiveState({ profileId: defaultProfile.id, autoApply: true })
  }

  const saveProjectProfile = async (mode: 'save' | 'import') => {
    if (!onSaveToProject || projectSaveState === 'saving') return
    setProjectSaveState('saving')
    try {
      await onSaveToProject(selectedProfile, mode)
      setProjectSaveState('saved')
    } catch {
      setProjectSaveState('error')
    }
  }

  const openProjectProfile = () => {
    const source = projectProfiles.find(profile => profile.id === selectedProjectProfileId)
    if (!source) return
    pendingTabChangeSourceRef.current = 'user'
    const id = uniqueId(source.name, profiles.map(profile => profile.id))
    const imported = normalizeProfile({ ...source, id, name: `${source.name} (Project)` }, defaultProfile, cardIds)
    setProfiles([...profiles, imported])
    setActiveTabOverride(null)
    setActiveState({ profileId: imported.id, autoApply: false })
  }

  const addTab = () => {
    const label = newTabName.trim() || `Custom ${selectedProfile.tabs.length + 1}`
    const id = uniqueId(label, selectedProfile.tabs.map(tab => tab.id))
    updateProfile(selectedProfile.id, profile => ({
      ...profile,
      activeTabId: id,
      tabs: [...profile.tabs, { id, label, cardIds: [] }],
    }))
    setNewTabName('')
  }

  const removeTab = (tabId: string) => {
    if (selectedProfile.tabs.length <= 1) return
    const removedIndex = selectedProfile.tabs.findIndex(tab => tab.id === tabId)
    const focusTabId = selectedProfile.tabs[removedIndex + 1]?.id || selectedProfile.tabs[removedIndex - 1]?.id
    setTabContextMenu(null)
    updateProfile(selectedProfile.id, profile => {
      const removedTab = profile.tabs.find(tab => tab.id === tabId)
      const tabs = profile.tabs.filter(tab => tab.id !== tabId)
      return {
        ...profile,
        tabs,
        activeTabId: profile.activeTabId === tabId ? tabs[0]?.id : profile.activeTabId,
        unassignedCardIds: Array.from(new Set([...profile.unassignedCardIds, ...(removedTab?.cardIds || [])])),
        dismissedDefaultTabIds: defaultProfile.tabs.some(tab => tab.id === tabId)
          ? Array.from(new Set([...(profile.dismissedDefaultTabIds || []), tabId]))
          : profile.dismissedDefaultTabIds,
      }
    })
    window.setTimeout(() => {
      if (focusTabId) tabButtonRefs.current[focusTabId]?.focus()
    }, 0)
  }

  const copyCardToTab = (cardId: string, targetTabId: string, targetCardId?: string) => {
    if (!cardMap.has(cardId)) return
    updateProfile(selectedProfile.id, profile => ({
      ...profile,
      tabs: profile.tabs.map(tab => (tab.id === targetTabId
        ? { ...tab, cardIds: insertCardId(tab.cardIds, cardId, targetCardId) }
        : tab)),
    }))
  }

  const removeCard = (cardId: string, tabId: string) => {
    updateProfile(selectedProfile.id, profile => ({
      ...profile,
      tabs: profile.tabs.map(tab => {
        if (tab.id !== tabId) return tab
        return {
          ...tab,
          cardIds: tab.cardIds.filter(id => id !== cardId),
          cardWidths: withoutCardWidth(tab.cardWidths, cardId),
        }
      }),
      unassignedCardIds: profile.unassignedCardIds.includes(cardId) ? profile.unassignedCardIds : [...profile.unassignedCardIds, cardId],
    }))
  }

  const toggleCardWidth = (cardId: string, tabId: string) => {
    const card = cardMap.get(cardId)
    if (!card) return
    updateProfile(selectedProfile.id, profile => ({
      ...profile,
      tabs: profile.tabs.map(tab => {
        if (tab.id !== tabId) return tab
        const currentWidth = tab.cardWidths?.[cardId] || defaultCardWidth(card)
        return {
          ...tab,
          cardWidths: {
            ...(tab.cardWidths || {}),
            [cardId]: nextCardWidth(currentWidth),
          },
        }
      }),
    }))
  }

  const moveTab = (draggedId: string, targetId: string) => {
    updateProfile(selectedProfile.id, profile => {
      const order = moveId(profile.tabs.map(tab => tab.id), draggedId, targetId)
      return { ...profile, tabs: order.map(tabId => profile.tabs.find(tab => tab.id === tabId)!).filter(Boolean) }
    })
  }

  const moveCard = (cardId: string, sourceTabId: string, targetTabId: string, targetCardId?: string) => {
    updateProfile(selectedProfile.id, profile => {
      const card = cardMap.get(cardId)
      const sourceTab = profile.tabs.find(tab => tab.id === sourceTabId)
      const sourceWidth = sourceTab?.cardWidths?.[cardId] || (card ? defaultCardWidth(card) : undefined)
      const strippedTabs = removeCardFromTab(profile.tabs, cardId, sourceTabId).map(tab => {
        if (tab.id !== sourceTabId) return tab
        return { ...tab, cardWidths: withoutCardWidth(tab.cardWidths, cardId) }
      })
      const tabs = strippedTabs.map(tab => {
        if (tab.id !== targetTabId) return tab
        if (tab.cardIds.includes(cardId)) return tab
        return {
          ...tab,
          cardIds: insertCardId(tab.cardIds, cardId, targetCardId),
          cardWidths: sourceWidth ? { ...(tab.cardWidths || {}), [cardId]: sourceWidth } : tab.cardWidths,
        }
      })
      return {
        ...profile,
        tabs,
      }
    })
  }

  const handleTabKeyDown = (event: KeyboardEvent<HTMLButtonElement>, tabId: string) => {
    if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
      event.preventDefault()
      const rect = event.currentTarget.getBoundingClientRect()
      selectTab(tabId)
      setTabContextMenu({ tabId, x: rect.left, y: rect.bottom + 4 })
      return
    }
    const order = selectedProfile.tabs.map(tab => tab.id)
    const index = order.indexOf(tabId)
    if (index < 0) return
    if (event.shiftKey) {
      let nextOrder = order
      if (event.key === 'ArrowLeft') nextOrder = moveIdByOffset(order, tabId, -1)
      else if (event.key === 'ArrowRight') nextOrder = moveIdByOffset(order, tabId, 1)
      else if (event.key === 'Home') nextOrder = moveIdToEdge(order, tabId, 'start')
      else if (event.key === 'End') nextOrder = moveIdToEdge(order, tabId, 'end')
      else return
      event.preventDefault()
      updateProfile(selectedProfile.id, profile => ({ ...profile, tabs: nextOrder.map(id => profile.tabs.find(tab => tab.id === id)!).filter(Boolean) }))
      return
    }
    let targetTab: DashboardWorkspaceTab | undefined
    if (event.key === 'ArrowLeft') targetTab = selectedProfile.tabs[Math.max(0, index - 1)]
    else if (event.key === 'ArrowRight') targetTab = selectedProfile.tabs[Math.min(selectedProfile.tabs.length - 1, index + 1)]
    else if (event.key === 'Home') targetTab = selectedProfile.tabs[0]
    else if (event.key === 'End') targetTab = selectedProfile.tabs[selectedProfile.tabs.length - 1]
    else return
    event.preventDefault()
    if (!targetTab) return
    selectTab(targetTab.id)
    // preventDefault stops the shared tab-list handler, so move focus here.
    tabButtonRefs.current[targetTab.id]?.focus()
  }

  const handleCardKeyDown = (event: KeyboardEvent<HTMLButtonElement>, cardId: string, tabId: string) => {
    const tab = selectedProfile.tabs.find(item => item.id === tabId)
    if (!tab) return
    let nextIds = tab.cardIds
    if (event.key === 'ArrowUp') nextIds = moveIdByOffset(tab.cardIds, cardId, -1)
    else if (event.key === 'ArrowDown') nextIds = moveIdByOffset(tab.cardIds, cardId, 1)
    else if (event.key === 'Home') nextIds = moveIdToEdge(tab.cardIds, cardId, 'start')
    else if (event.key === 'End') nextIds = moveIdToEdge(tab.cardIds, cardId, 'end')
    else if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      const tabIndex = selectedProfile.tabs.findIndex(item => item.id === tabId)
      const targetTab = selectedProfile.tabs[tabIndex + (event.key === 'ArrowLeft' ? -1 : 1)]
      if (!targetTab) return
      event.preventDefault()
      moveCard(cardId, tabId, targetTab.id)
      return
    } else return
    event.preventDefault()
    updateProfile(selectedProfile.id, profile => ({
      ...profile,
      tabs: profile.tabs.map(item => item.id === tabId ? { ...item, cardIds: nextIds } : item),
    }))
  }

  const handleDragStart = (event: DragEvent<HTMLElement>, payload: DragPayload) => {
    event.dataTransfer.setData('application/json', JSON.stringify(payload))
    event.dataTransfer.effectAllowed = payload.type === 'library-card' ? 'copy' : 'move'
    if (payload.type === 'tab') setDraggedTabId(payload.id)
    if (payload.type === 'card' || payload.type === 'library-card') setDraggedCardId(payload.id)
  }

  const handleDropOnTab = (event: DragEvent<HTMLElement>, targetTabId: string) => {
    event.preventDefault()
    const payload = parseDragPayload(event.dataTransfer.getData('application/json'))
    if (!payload) return
    if (payload.type === 'tab') moveTab(payload.id, targetTabId)
    if (payload.type === 'card') moveCard(payload.id, payload.sourceTabId, targetTabId)
    if (payload.type === 'library-card') copyCardToTab(payload.id, targetTabId)
  }

  const handleDropOnCard = (event: DragEvent<HTMLElement>, targetTabId: string, targetCardId: string) => {
    event.preventDefault()
    const payload = parseDragPayload(event.dataTransfer.getData('application/json'))
    if (payload?.type === 'card') moveCard(payload.id, payload.sourceTabId, targetTabId, targetCardId)
    if (payload?.type === 'library-card') copyCardToTab(payload.id, targetTabId, targetCardId)
  }

  const handleTabContextMenu = (event: MouseEvent<HTMLElement>, tabId: string) => {
    event.preventDefault()
    event.stopPropagation()
    selectTab(tabId)
    setTabContextMenu({ tabId, x: event.clientX, y: event.clientY })
  }

  return (
    <section className={`dashboard-workspace ${customizing ? 'is-customizing' : 'is-reading'}`} aria-label={ariaLabel}>
      {allowCustomization && <button type="button" className="btn btn-secondary btn-sm" aria-pressed={customizing} onClick={() => setCustomizing(value => !value)}>{customizing ? 'Done customizing' : 'Customize view'}</button>}
      {allowCustomization && <nav aria-label="Dashboard connections"><a href={settingsHref('prometheus')}>Prometheus connection</a> · <a href={settingsHref('dashboards')}>Imported dashboards</a></nav>}
      {allowCustomization && <div className="dashboard-workspace-toolbar">
        <label>
          <span>Layout</span>
          <select aria-label={`${ariaLabel} layout profile`} value={selectedProfile.id} onChange={event => selectProfile(event.target.value)}>
            {profiles.map(profile => (
              <option key={profile.id} value={profile.id}>{profile.name}</option>
            ))}
          </select>
        </label>
        <label>
          <span>Profile name</span>
          <input
            aria-label={`${ariaLabel} profile name`}
            value={selectedProfile.name}
            onChange={event => updateProfile(selectedProfile.id, profile => ({ ...profile, name: event.target.value }))}
          />
        </label>
        <label>
          <span>Auto Match</span>
          <input
            aria-label={`${ariaLabel} auto match terms`}
            value={selectedProfile.matchText || ''}
            placeholder="scenario tag, metadata, protocol"
            onChange={event => updateProfile(selectedProfile.id, profile => ({ ...profile, matchText: event.target.value }))}
          />
        </label>
        <label>
          <span>Priority</span>
          <input
            aria-label={`${ariaLabel} auto match priority`}
            type="number"
            value={selectedProfile.priority ?? 0}
            onChange={event => updateProfile(selectedProfile.id, profile => ({ ...profile, priority: Number(event.target.value) || 0 }))}
          />
        </label>
        <label className="dashboard-workspace-check">
          <input
            aria-label={`${ariaLabel} enable profile match`}
            type="checkbox"
            checked={Boolean(selectedProfile.matchEnabled)}
            onChange={event => updateProfile(selectedProfile.id, profile => ({ ...profile, matchEnabled: event.target.checked }))}
          />
          <span>Use for auto</span>
        </label>
        <label className="dashboard-workspace-check">
          <input
            aria-label={`${ariaLabel} auto apply layouts`}
            type="checkbox"
            checked={activeState.autoApply}
            onChange={event => {
              pendingTabChangeSourceRef.current = 'user'
              setActiveState({ profileId: selectedProfile.id, autoApply: event.target.checked })
            }}
          />
          <span>Auto apply</span>
        </label>
        <div className="dashboard-workspace-actions">
          <button type="button" className="btn btn-sm btn-secondary" onClick={addProfile}>New Profile</button>
          <button type="button" className="btn btn-sm btn-ghost" onClick={duplicateProfile}>Duplicate</button>
          <button type="button" className="btn btn-sm btn-ghost" onClick={deleteProfile} disabled={profiles.length <= 1}>Delete Profile</button>
          <button type="button" className="btn btn-sm btn-ghost" onClick={resetActiveProfile}>Reset Layout</button>
          <button type="button" className="btn btn-sm btn-ghost" onClick={restoreDefaults}>Restore Defaults</button>
          {onSaveToProject && <button type="button" className="btn btn-sm btn-secondary" disabled={projectSaveState === 'saving'} onClick={() => { void saveProjectProfile('save') }}>Save to project</button>}
          {onSaveToProject && <button type="button" className="btn btn-sm btn-ghost" disabled={projectSaveState === 'saving'} onClick={() => { void saveProjectProfile('import') }}>Import local profile</button>}
          {projectProfiles.length > 0 && (
            <>
              <label className="dashboard-workspace-project-picker">
                <span>Project dashboards</span>
                <select aria-label={`${ariaLabel} project dashboards`} value={selectedProjectProfileId} onChange={event => setSelectedProjectProfileId(event.target.value)}>
                  <option value="">Choose shared dashboard</option>
                  {projectProfiles.map(profile => <option key={profile.id} value={profile.id}>{profile.name}</option>)}
                </select>
              </label>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!selectedProjectProfileId} onClick={openProjectProfile}>Open shared</button>
            </>
          )}
          {projectSaveState === 'saved' && <span role="status">Project dashboard saved</span>}
          {projectSaveState === 'error' && <span role="alert">Project dashboard could not be saved</span>}
        </div>
      </div>}

      <div className="dashboard-workspace-tab-tools">
        <TabList className="dashboard-workspace-tabs" role="tablist" aria-label={`${ariaLabel} tabs`} onKeyDown={handleTabKey}>
          {selectedProfile.tabs.map(tab => (
            <div
              key={tab.id}
              className={`dashboard-workspace-tab-shell ${draggedTabId === tab.id ? 'dragging' : ''}`}
              draggable={allowCustomization}
              onDragStart={allowCustomization ? event => handleDragStart(event, { type: 'tab', id: tab.id }) : undefined}
              onDragOver={allowCustomization ? event => event.preventDefault() : undefined}
              onDrop={allowCustomization ? event => handleDropOnTab(event, tab.id) : undefined}
              onDragEnd={allowCustomization ? () => setDraggedTabId(null) : undefined}
              onContextMenu={allowCustomization ? event => handleTabContextMenu(event, tab.id) : undefined}
            >
              <button
                ref={element => { tabButtonRefs.current[tab.id] = element }}
                type="button"
                className={`dashboard-workspace-tab ${activeTab.id === tab.id ? 'active' : ''}`}
                role="tab"
                aria-selected={activeTab.id === tab.id}
                aria-haspopup={allowCustomization ? 'menu' : undefined}
                aria-controls={allowCustomization && tabContextMenu?.tabId === tab.id ? `dashboard-workspace-tab-menu-${tab.id}` : undefined}
                onClick={() => selectTab(tab.id)}
                onKeyDown={allowCustomization ? event => handleTabKeyDown(event, tab.id) : undefined}
                title={allowCustomization ? 'Drag to reorder. Use Shift+Arrow to reorder with the keyboard. Press Shift+F10 for tab actions.' : undefined} tabIndex={(activeTab.id === tab.id) ? 0 : -1}
              >
                <span>{tab.label}</span>
                <small>{tab.cardIds.length}</small>
              </button>
            </div>
          ))}
        </TabList>
        {allowCustomization && <div className="dashboard-workspace-add-tab">
          <input
            aria-label={`${ariaLabel} new tab name`}
            value={newTabName}
            onChange={event => setNewTabName(event.target.value)}
            placeholder="New tab name"
          />
          <button type="button" className="btn btn-sm btn-secondary" onClick={addTab}>Add Tab</button>
        </div>}
      </div>

      {allowCustomization && contextMenuTab && tabContextMenu && (
        <div
          className="dashboard-workspace-tab-menu"
          id={`dashboard-workspace-tab-menu-${contextMenuTab.id}`}
          role="menu"
          tabIndex={-1}
          aria-label={`${contextMenuTab.label} tab actions`}
          style={{ left: tabContextMenu.x, top: tabContextMenu.y }}
        >
          <button
            ref={tabMenuItemRef}
            type="button"
            role="menuitem"
            disabled={selectedProfile.tabs.length <= 1}
            onClick={() => removeTab(contextMenuTab.id)}
          >
            Delete Tab
          </button>
        </div>
      )}

      <div className={`dashboard-workspace-body ${cardLibraryCollapsed ? 'library-collapsed' : ''}`}>
        <div
          className="dashboard-workspace-panel"
          role="tabpanel"
          aria-label={`${activeTab.label} tab`}
          onDragOver={allowCustomization ? event => event.preventDefault() : undefined}
          onDrop={allowCustomization ? event => handleDropOnTab(event, activeTab.id) : undefined}
        >
          {activeCards.length === 0 ? (
            <div className="dashboard-workspace-empty">
              No cards are assigned to {activeTab.label}.
            </div>
          ) : activeCards.map(card => {
            const cardWidth = resolvedCardWidth(activeTab, card)
            const nextWidth = nextCardWidth(cardWidth)
            const nextWidthLabel = cardWidthLabel(nextWidth).toLowerCase()
            return (
            <section
              key={card.id}
              className={`dashboard-workspace-card width-${cardWidth} ${draggedCardId === card.id ? 'dragging' : ''}`}
              data-card-id={card.id}
              data-card-width={cardWidth}
              draggable={allowCustomization}
              onDragStart={allowCustomization ? event => handleDragStart(event, { type: 'card', id: card.id, sourceTabId: activeTab.id }) : undefined}
              onDragOver={allowCustomization ? event => event.preventDefault() : undefined}
              onDrop={allowCustomization ? event => handleDropOnCard(event, activeTab.id, card.id) : undefined}
              onDragEnd={allowCustomization ? () => setDraggedCardId(null) : undefined}
            >
              <div className="dashboard-workspace-card-header">
                {allowCustomization && <button
                  type="button"
                  className="dashboard-workspace-grabber"
                  aria-label={`Reorder card ${card.title}`}
                  onKeyDown={event => handleCardKeyDown(event, card.id, activeTab.id)}
                >
                  ⋮⋮
                </button>}
                <strong>{card.title}</strong>
                {allowCustomization && <button
                  type="button"
                  className="dashboard-workspace-width-toggle"
                  aria-label={`Set card ${card.title} to ${nextWidthLabel} width`}
                  title={`Set ${nextWidthLabel} width`}
                  onClick={() => toggleCardWidth(card.id, activeTab.id)}
                >
                  {cardWidthLabel(cardWidth)}
                </button>}
                {allowCustomization && <button
                  type="button"
                  className="dashboard-workspace-remove"
                  aria-label={`Remove card ${card.title}`}
                  onClick={() => removeCard(card.id, activeTab.id)}
                >
                  ×
                </button>}
              </div>
              <div className="dashboard-workspace-card-body">
                {card.render()}
              </div>
            </section>
            )
          })}
        </div>

        {allowCustomization && <aside id={cardLibraryPanelId} className={`dashboard-workspace-card-library ${cardLibraryCollapsed ? 'collapsed' : ''}`} aria-label={`${ariaLabel} card library`}>
          {cardLibraryCollapsed ? (
            <PanelToggle className="dashboard-workspace-library-restore" side="end" expanded={false} panelName="card library" collapsedLabel="Cards" controls={cardLibraryPanelId} onToggle={() => setCardLibraryCollapsed(false)} />
          ) : (
            <>
              <div className="dashboard-workspace-library-header">
                <h3>Card Library</h3>
                <PanelToggle side="end" expanded panelName="card library" controls={cardLibraryPanelId} onToggle={() => setCardLibraryCollapsed(true)} />
              </div>
              <div className="dashboard-workspace-library-groups">
                {cardLibraryGroups.map(group => (
                  <section key={group.category} className="dashboard-workspace-library-group">
                    <button
                      type="button"
                      className="dashboard-workspace-library-group-header"
                      aria-expanded={!collapsedLibraryCategories[group.category]}
                      aria-controls={`dashboard-workspace-library-group-${slugifyWorkspaceId(group.category)}`}
                      onClick={() => toggleLibraryCategory(group.category)}
                    >
                      <span className="dashboard-workspace-library-group-title">{group.category}</span>
                      <span className="dashboard-workspace-library-group-meta">
                        {group.cards.filter(card => activeTab.cardIds.includes(card.id)).length}/{group.cards.length}
                      </span>
                      <span className="dashboard-workspace-library-group-chevron" aria-hidden="true">⌄</span>
                    </button>
                    <div
                      id={`dashboard-workspace-library-group-${slugifyWorkspaceId(group.category)}`}
                      className="dashboard-workspace-library-list"
                      hidden={Boolean(collapsedLibraryCategories[group.category])}
                    >
                      {group.cards.map(card => {
                        const alreadyOnActiveTab = activeTab.cardIds.includes(card.id)
                        return (
                          <div
                            key={card.id}
                            className={`dashboard-workspace-library-item ${alreadyOnActiveTab ? 'placed' : ''}`}
                            data-library-card-id={card.id}
                            draggable
                            onDragStart={event => handleDragStart(event, { type: 'library-card', id: card.id })}
                            onDragEnd={() => setDraggedCardId(null)}
                          >
                            <div>
                              <strong>{card.title}</strong>
                              {card.description && <p>{card.description}</p>}
                            </div>
                            <button
                              type="button"
                              className="btn btn-sm btn-secondary"
                              disabled={alreadyOnActiveTab}
                              onClick={() => copyCardToTab(card.id, activeTab.id)}
                            >
                              {alreadyOnActiveTab ? 'Added' : 'Add'}
                            </button>
                          </div>
                        )
                      })}
                    </div>
                  </section>
                ))}
              </div>
            </>
          )}
        </aside>}
      </div>
    </section>
  )
}
