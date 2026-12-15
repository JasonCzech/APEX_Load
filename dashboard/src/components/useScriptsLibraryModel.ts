import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useApi } from '../hooks/useApi'
import { StoredScript, TestSummary } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { parseDurationToSeconds } from '../utils/timeUtils'
import { assignmentSummary } from './libraryAssignmentModel'
import { formatActorSortValue, getLibraryCreatedTimestamp, resolveCreatorAttribution } from './objectAttribution'
import { loadAllTestSummaries } from './testCatalogPagination'

type SortValue = string | number

export const SCRIPT_RUN_CATALOG_CACHE_TTL_MS = 30_000

export type ScriptLibrarySortField = 'name' | 'protocol' | 'version' | 'folder' | 'authoring_health' | 'created_at' | 'created_by' | 'scenario_count' | 'assignment' | 'associated_releases' | 'scenario_run_releases' | 'last_run_at'
export type ScriptRunSortField = 'name' | 'status' | 'scenario_id' | 'release_id' | 'start_time' | 'duration'

interface UseScriptsLibraryModelOptions {
  api: ReturnType<typeof useApi>
  scripts: StoredScript[]
  projectId?: string
  folderNameById?: Record<string, string>
}

interface ScriptsLibraryModel {
  sortField: ScriptLibrarySortField
  sortDirection: 'asc' | 'desc'
  sortedScripts: StoredScript[]
  onSort: (field: ScriptLibrarySortField) => void
  expandedScriptId: string | null
  scriptRuns: Record<string, TestSummary[]>
  scriptRunErrors: Record<string, string>
  loadingRunsFor: string | null
  ensureScriptRuns: (script: StoredScript) => Promise<void>
  onToggleScriptRuns: (script: StoredScript) => Promise<void>
  onRetryScriptRuns: (script: StoredScript) => Promise<void>
  innerSortField: ScriptRunSortField
  innerSortDirection: 'asc' | 'desc'
  onInnerSort: (field: ScriptRunSortField) => void
  getSortedInnerRuns: (runs: TestSummary[]) => TestSummary[]
}

function getScriptSortValue(script: StoredScript, field: ScriptLibrarySortField, folderNameById: Record<string, string>): SortValue {
  if (field === 'created_at') {
    return getLibraryCreatedTimestamp(script.created_at, script.activity)
  }
  if (field === 'last_run_at') {
    const parsed = script.last_run_at ? new Date(script.last_run_at).getTime() : 0
    return Number.isFinite(parsed) ? parsed : 0
  }
  if (field === 'scenario_count') {
    return script.scenario_count || 0
  }
  if (field === 'associated_releases') {
    return (script.associated_releases || []).length
  }
  if (field === 'scenario_run_releases') {
    return (script.scenario_run_releases || []).length
  }
  if (field === 'authoring_health') {
    return script.authoring_health?.score ?? -1
  }
  if (field === 'assignment') {
    return assignmentSummary(script.library_assignment).toLowerCase()
  }
  if (field === 'created_by') {
    return formatActorSortValue(resolveCreatorAttribution(script.activity))
  }
  if (field === 'folder') {
    return script.folder_id ? (folderNameById[script.folder_id] || script.folder_id).toLowerCase() : '\uffff'
  }
  return String(script[field] || '').toLowerCase()
}

function getRunSortValue(run: TestSummary, field: ScriptRunSortField): SortValue {
  if (field === 'start_time') {
    return new Date(run.start_time || run.created_at || 0).getTime()
  }
  if (field === 'duration') return parseDurationToSeconds(run.duration)
  return String(run[field] || '').toLowerCase()
}

export function useScriptsLibraryModel({ api, scripts, projectId, folderNameById = {} }: UseScriptsLibraryModelOptions): ScriptsLibraryModel {
  const [sortField, setSortField] = useState<ScriptLibrarySortField>('name')
  const [sortDirection, setSortDirection] = useState<'asc' | 'desc'>('asc')
  const [expandedScriptId, setExpandedScriptId] = useState<string | null>(null)
  const [scriptRuns, setScriptRuns] = useState<Record<string, TestSummary[]>>({})
  const [scriptRunErrors, setScriptRunErrors] = useState<Record<string, string>>({})
  const [loadingRunsFor, setLoadingRunsFor] = useState<string | null>(null)
  const [innerSortField, setInnerSortField] = useState<ScriptRunSortField>('start_time')
  const [innerSortDirection, setInnerSortDirection] = useState<'asc' | 'desc'>('desc')
  const currentProjectIDRef = useRef(projectId)
  const projectScopeGenerationRef = useRef(0)
  const runRequestGenerationRef = useRef(0)
  const runCatalogRef = useRef<{
    projectId?: string
    tests?: TestSummary[]
    expiresAt?: number
    promise?: Promise<TestSummary[]>
  } | null>(null)
  currentProjectIDRef.current = projectId

  useEffect(() => {
    projectScopeGenerationRef.current += 1
    runRequestGenerationRef.current += 1
    setExpandedScriptId(null)
    setScriptRuns({})
    setScriptRunErrors({})
    setLoadingRunsFor(null)
    runCatalogRef.current = null
  }, [projectId])

  const sortedScripts = useMemo(() => {
    return [...scripts].sort((a, b) => {
      const aValue = getScriptSortValue(a, sortField, folderNameById)
      const bValue = getScriptSortValue(b, sortField, folderNameById)
      if (aValue < bValue) return sortDirection === 'asc' ? -1 : 1
      if (aValue > bValue) return sortDirection === 'asc' ? 1 : -1
      return 0
    })
  }, [folderNameById, scripts, sortDirection, sortField])

  const onSort = useCallback((field: ScriptLibrarySortField) => {
    if (sortField === field) {
      setSortDirection((prev) => (prev === 'asc' ? 'desc' : 'asc'))
      return
    }

    setSortField(field)
    setSortDirection('asc')
  }, [sortField])

  const loadRunCatalog = useCallback(async (forceRefresh = false): Promise<TestSummary[]> => {
    const catalog = runCatalogRef.current
    if (catalog && catalog.projectId === projectId) {
      if (catalog.promise) return catalog.promise
      if (!forceRefresh && catalog.tests && (catalog.expiresAt ?? 0) > Date.now()) return catalog.tests
    }

    const promise = loadAllTestSummaries(
      api.listTests,
      projectId ? { project_id: projectId, summary: true } : { summary: true },
    ).then(response => response.tests || [])
    runCatalogRef.current = { projectId, promise }
    try {
      const tests = await promise
      if (runCatalogRef.current?.promise === promise) {
        runCatalogRef.current = {
          projectId,
          tests,
          expiresAt: Date.now() + SCRIPT_RUN_CATALOG_CACHE_TTL_MS,
        }
      }
      return tests
    } catch (error) {
      if (runCatalogRef.current?.promise === promise) runCatalogRef.current = null
      throw error
    }
  }, [api.listTests, projectId])

  const loadScriptRuns = useCallback(async (script: StoredScript, refreshCatalog = false) => {
    if (loadingRunsFor === script.id) return
    const requestProjectID = projectId
    const requestScopeGeneration = projectScopeGenerationRef.current
    const requestGeneration = ++runRequestGenerationRef.current
    const isCurrentProjectScope = () => (
      currentProjectIDRef.current === requestProjectID
      && projectScopeGenerationRef.current === requestScopeGeneration
      && runRequestGenerationRef.current === requestGeneration
    )
    setLoadingRunsFor(script.id)
    setScriptRuns({})
    setScriptRunErrors({})
    try {
      const tests = await loadRunCatalog(refreshCatalog)
      if (!isCurrentProjectScope()) return
      const linkedRuns = tests
        .filter((test: TestSummary) => !!test.scenario_id && (test.groups || []).some((group) => group.script_id === script.id))
        .sort((a: TestSummary, b: TestSummary) => {
          const aTime = new Date(a.start_time || a.created_at || 0).getTime()
          const bTime = new Date(b.start_time || b.created_at || 0).getTime()
          return bTime - aTime
        })
      setScriptRuns({ [script.id]: linkedRuns })
    } catch (error) {
      if (!isCurrentProjectScope()) return
      setScriptRunErrors({ [script.id]: getErrorMessage(error, 'Unable to load linked scenario runs') })
    } finally {
      if (isCurrentProjectScope()) setLoadingRunsFor(current => current === script.id ? null : current)
    }
  }, [loadRunCatalog, loadingRunsFor, projectId])

  const ensureScriptRuns = useCallback(async (script: StoredScript) => {
    await loadScriptRuns(script)
  }, [loadScriptRuns])

  const onToggleScriptRuns = useCallback(async (script: StoredScript) => {
    if (expandedScriptId === script.id) {
      runRequestGenerationRef.current += 1
      setExpandedScriptId(null)
      setLoadingRunsFor(null)
      return
    }

    setExpandedScriptId(script.id)
    await loadScriptRuns(script)
  }, [expandedScriptId, loadScriptRuns])

  const onRetryScriptRuns = useCallback(async (script: StoredScript) => {
    setExpandedScriptId(script.id)
    await loadScriptRuns(script, true)
  }, [loadScriptRuns])

  const onInnerSort = useCallback((field: ScriptRunSortField) => {
    if (innerSortField === field) {
      setInnerSortDirection((prev) => (prev === 'asc' ? 'desc' : 'asc'))
      return
    }

    setInnerSortField(field)
    setInnerSortDirection('asc')
  }, [innerSortField])

  const getSortedInnerRuns = useCallback((runs: TestSummary[]) => {
    return [...runs].sort((a, b) => {
      const aValue = getRunSortValue(a, innerSortField)
      const bValue = getRunSortValue(b, innerSortField)
      if (aValue < bValue) return innerSortDirection === 'asc' ? -1 : 1
      if (aValue > bValue) return innerSortDirection === 'asc' ? 1 : -1
      return 0
    })
  }, [innerSortDirection, innerSortField])

  return {
    sortField,
    sortDirection,
    sortedScripts,
    onSort,
    expandedScriptId,
    scriptRuns,
    scriptRunErrors,
    loadingRunsFor,
    ensureScriptRuns,
    onToggleScriptRuns,
    onRetryScriptRuns,
    innerSortField,
    innerSortDirection,
    onInnerSort,
    getSortedInnerRuns,
  }
}
