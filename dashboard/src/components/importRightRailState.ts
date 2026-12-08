import { createContext, type DependencyList, type ReactNode, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import type { ScriptDefinition } from '../types/scripts'

export type ImportRightRailTab = 'review' | 'help' | 'coverage'
export type ImportActiveReviewTab = 'review' | 'credentials' | 'data' | 'runtime' | 'dsl' | 'source'
export type ImportReviewedHelpSurface = 'imported-metadata' | 'parameter-data'
export type ImportCoverageTone = 'success' | 'info' | 'warning' | 'danger' | 'neutral'
export type ImportReviewRailTone = 'ready' | 'warning' | 'blocked' | 'saved' | 'info' | 'neutral'

export interface ImportCoverageItem {
  id: string
  label: string
  detail?: string
  meta?: string
}

export interface ImportCoverageSection {
  key: string
  tone: ImportCoverageTone
  title: string
  unitSingular: string
  unitPlural: string
  preview?: string
  hint?: string
  items: ImportCoverageItem[]
}

export interface ImportCoverageExample {
  title: string
  coverage: string
  test: string
}

export interface ImportCoverageSubgroup {
  id: string
  title: string
  description?: string
  ariaLabel?: string
  items?: ImportCoverageItem[]
  sections?: ImportCoverageSection[]
  examples?: ImportCoverageExample[]
  notes?: string[]
}

export interface ImportCoverageData {
  subtitle?: string
  supportedProtocols?: string[]
  sections: ImportCoverageSection[]
  notes?: string[]
  subgroups?: ImportCoverageSubgroup[]
}

export interface ImportReviewedHelpState {
  script: ScriptDefinition | null
  surface: ImportReviewedHelpSurface
}

export interface ImportReviewRailReadiness {
  tone: ImportReviewRailTone
  headline: string
  summaryText?: string
  summaryClassName?: string
  summaryAriaLabel?: string
  blockers?: number
  warnings?: number
  notes?: number
  credentialsToConfigure?: number
  preservedCredentials?: number
  keptAsRecordedCredentials?: number
  requiredDataCount?: number
  optionalDataCount?: number
  onSelectCredentials?: () => void
  onSelectData?: () => void
  onSelectReview?: () => void
}

export interface ImportReviewRailScriptItem {
  id: string
  title: string
  meta?: string
  statusLabel?: string
  statusClassName?: string
  isBlocker?: boolean
  isRunning?: boolean
  rowClassName?: string
  error?: string
  selected: boolean
  disabled?: boolean
  ariaLabel?: string
  onSelect: () => void
  onRevalidate?: () => void
  revalidateDisabled?: boolean
  revalidateLabel?: string
  revalidateTitle?: string
  onRemove?: () => void
  removeDisabled?: boolean
  removeLabel?: string
}

export interface ImportReviewRailScriptsSection {
  title: string
  countLabel?: string
  listAriaLabel?: string
  listClassName?: string
  pickerLabel?: string
  pickerDisabled?: boolean
  selectedId?: string
  onSelectById?: (id: string) => void
  pickerOptions?: Array<{ id: string; label: string }>
  items: ImportReviewRailScriptItem[]
  pagination?: {
    ariaLabel: string
    statusText: string
    prevLabel: string
    prevDisabled: boolean
    onPrev: () => void
    nextLabel: string
    nextDisabled: boolean
    onNext: () => void
  }
}

export interface ImportReviewRailData {
  active: boolean
  activeReviewTab?: ImportActiveReviewTab
  readiness?: ImportReviewRailReadiness | null
  sessionExpiry?: {
    label: string
    expired?: boolean
    urgent?: boolean
  } | null
  protectedSessionNote?: string | null
  credentialRecoveryNote?: string | null
  scriptsSection?: ImportReviewRailScriptsSection | null
  lanesSection?: ImportReviewRailScriptsSection | null
  destination?: ReactNode
  extraTargets?: ReactNode
  secondaryTargets?: ReactNode
  saveDisabledReason?: string | null
  referenceSection?: {
    title?: string
    facts?: Array<{ label: string; value: string | number }>
    notes?: Array<{ id: string; title: string; description?: string }>
    extraContent?: ReactNode
  } | null
}

export interface ImportReviewRailStore {
  getSnapshot: () => ImportReviewRailData | null
  subscribe: (listener: () => void) => () => void
  setLayer: (layer: 'base' | 'host', value: Partial<ImportReviewRailData> | null) => void
  reset: () => void
}

export function createImportReviewRailStore(): ImportReviewRailStore {
  let baseLayer: Partial<ImportReviewRailData> | null = null
  let hostLayer: Partial<ImportReviewRailData> | null = null
  let snapshot: ImportReviewRailData | null = null
  const listeners = new Set<() => void>()

  const recompute = () => {
    const active = Boolean(hostLayer?.active ?? baseLayer?.active)
    if (!active && !baseLayer && !hostLayer) {
      if (snapshot === null) return
      snapshot = null
    } else {
      snapshot = {
        active,
        activeReviewTab: hostLayer?.activeReviewTab ?? baseLayer?.activeReviewTab ?? 'review',
        readiness: hostLayer?.readiness !== undefined ? hostLayer.readiness : (baseLayer?.readiness ?? null),
        sessionExpiry: hostLayer?.sessionExpiry !== undefined ? hostLayer.sessionExpiry : (baseLayer?.sessionExpiry ?? null),
        protectedSessionNote: hostLayer?.protectedSessionNote !== undefined ? hostLayer.protectedSessionNote : (baseLayer?.protectedSessionNote ?? null),
        credentialRecoveryNote: hostLayer?.credentialRecoveryNote !== undefined ? hostLayer.credentialRecoveryNote : (baseLayer?.credentialRecoveryNote ?? null),
        scriptsSection: hostLayer?.scriptsSection !== undefined ? hostLayer.scriptsSection : (baseLayer?.scriptsSection ?? null),
        lanesSection: hostLayer?.lanesSection !== undefined ? hostLayer.lanesSection : (baseLayer?.lanesSection ?? null),
        destination: hostLayer?.destination !== undefined ? hostLayer.destination : baseLayer?.destination,
        extraTargets: baseLayer?.extraTargets !== undefined && hostLayer?.extraTargets !== undefined
          ? baseLayer.extraTargets
          : (hostLayer?.extraTargets !== undefined ? hostLayer.extraTargets : baseLayer?.extraTargets),
        secondaryTargets: baseLayer?.extraTargets !== undefined && hostLayer?.extraTargets !== undefined
          ? hostLayer.extraTargets
          : null,
        saveDisabledReason: hostLayer?.saveDisabledReason !== undefined ? hostLayer.saveDisabledReason : (baseLayer?.saveDisabledReason ?? null),
        referenceSection: hostLayer?.referenceSection !== undefined ? hostLayer.referenceSection : (baseLayer?.referenceSection ?? null),
      }
    }
    listeners.forEach(listener => listener())
  }

  return {
    getSnapshot: () => snapshot,
    subscribe: listener => {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    setLayer: (layer, value) => {
      if (layer === 'base') baseLayer = value
      else hostLayer = value
      recompute()
    },
    reset: () => {
      if (!baseLayer && !hostLayer && snapshot === null) return
      baseLayer = null
      hostLayer = null
      snapshot = null
      listeners.forEach(listener => listener())
    },
  }
}

export interface ImportReviewRailHostInfo {
  hosted: boolean
  railCollapsed: boolean
  reviewPanelVisible: boolean
  openRailReview: () => void
  destinationLabel: string
}

const DEFAULT_RAIL_HOST_INFO: ImportReviewRailHostInfo = {
  hosted: false,
  railCollapsed: false,
  reviewPanelVisible: false,
  openRailReview: () => {},
  destinationLabel: '',
}

export const IMPORT_RAIL_COLLAPSED_KEY = 'apexload.scripts.importRailCollapsed'
export const IMPORT_RAIL_TAB_KEY = 'apexload.scripts.importRailTab'

function readInitialCollapsed(): boolean {
  return readStoredString(IMPORT_RAIL_COLLAPSED_KEY) === 'true'
}

function readInitialTab(): ImportRightRailTab {
  return readStoredString(IMPORT_RAIL_TAB_KEY) === 'coverage' ? 'coverage' : 'help'
}

export function useImportRightRailState() {
  const [collapsed, setCollapsed] = useState<boolean>(readInitialCollapsed)
  const [activeTab, setActiveTab] = useState<ImportRightRailTab>(readInitialTab)

  const toggleCollapsed = useCallback(() => {
    setCollapsed(previous => {
      const next = !previous
      writeStoredString(IMPORT_RAIL_COLLAPSED_KEY, String(next))
      return next
    })
  }, [])

  const expandRail = useCallback(() => {
    setCollapsed(false)
    writeStoredString(IMPORT_RAIL_COLLAPSED_KEY, 'false')
  }, [])

  const selectTab = useCallback((tab: ImportRightRailTab) => {
    setActiveTab(tab)
    if (tab !== 'review') {
      writeStoredString(IMPORT_RAIL_TAB_KEY, tab)
    }
  }, [])

  const openRailReview = useCallback(() => {
    setCollapsed(false)
    writeStoredString(IMPORT_RAIL_COLLAPSED_KEY, 'false')
    setActiveTab('review')
  }, [])

  return useMemo(() => ({
    collapsed,
    toggleCollapsed,
    expandRail,
    activeTab,
    selectTab,
    openRailReview,
  }), [activeTab, collapsed, expandRail, openRailReview, selectTab, toggleCollapsed])
}

export const ImportReviewedHelpContext = createContext<((state: ImportReviewedHelpState) => void) | null>(null)
export const ImportCoverageContext = createContext<((coverage: ImportCoverageData | null) => void) | null>(null)
export const ImportReviewRailStoreContext = createContext<ImportReviewRailStore | null>(null)
export const ImportReviewRailHostContext = createContext<ImportReviewRailHostInfo>(DEFAULT_RAIL_HOST_INFO)

export function useImportReviewRailHost(): ImportReviewRailHostInfo {
  return useContext(ImportReviewRailHostContext)
}

export function useImportReviewRailData(storeProp?: ImportReviewRailStore | null): ImportReviewRailData | null {
  const contextStore = useContext(ImportReviewRailStoreContext)
  const store = storeProp ?? contextStore
  const subscribe = useCallback(
    (onStoreChange: () => void) => (store ? store.subscribe(onStoreChange) : () => {}),
    [store],
  )
  const getSnapshot = useCallback(
    () => (store ? store.getSnapshot() : null),
    [store],
  )
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

export function usePublishImportReviewRail(
  layer: 'base' | 'host',
  data: Partial<ImportReviewRailData> | null,
  deps: DependencyList,
) {
  const store = useContext(ImportReviewRailStoreContext)
  const latestRef = useRef(data)
  latestRef.current = data

  useEffect(() => {
    if (!store) return
    store.setLayer(layer, latestRef.current)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [layer, store, ...deps])

  useEffect(() => {
    if (!store) return
    return () => {
      store.setLayer(layer, null)
    }
  }, [layer, store])
}

export function usePublishReviewedImportScript(
  script: ScriptDefinition | null | undefined,
  surface: ImportReviewedHelpSurface = 'imported-metadata',
) {
  const publish = useContext(ImportReviewedHelpContext)
  useEffect(() => {
    if (!publish) return
    publish({ script: script ?? null, surface })
    return () => {
      publish({ script: null, surface: 'imported-metadata' })
    }
  }, [publish, script, surface])
}

export function usePublishImportCoverage(coverage: ImportCoverageData | null | undefined) {
  const publish = useContext(ImportCoverageContext)
  useEffect(() => {
    if (!publish) return
    publish(coverage ?? null)
    return () => {
      publish(null)
    }
  }, [publish, coverage])
}
