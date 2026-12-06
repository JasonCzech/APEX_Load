import { createContext, useContext, useEffect, useState } from 'react'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import type { ScriptDefinition } from '../types/scripts'

export type ImportRightRailTab = 'help' | 'coverage'
export type ImportReviewedHelpSurface = 'imported-metadata' | 'parameter-data'
export type ImportCoverageTone = 'success' | 'info' | 'warning' | 'danger' | 'neutral'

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

  const toggleCollapsed = () => {
    setCollapsed(previous => {
      const next = !previous
      writeStoredString(IMPORT_RAIL_COLLAPSED_KEY, String(next))
      return next
    })
  }

  const selectTab = (tab: ImportRightRailTab) => {
    setActiveTab(tab)
    writeStoredString(IMPORT_RAIL_TAB_KEY, tab)
  }

  return { collapsed, toggleCollapsed, activeTab, selectTab }
}

export const ImportReviewedHelpContext = createContext<((state: ImportReviewedHelpState) => void) | null>(null)
export const ImportCoverageContext = createContext<((coverage: ImportCoverageData | null) => void) | null>(null)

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
