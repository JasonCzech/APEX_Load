import { defaultReportPopulation, reportPopulationActions, type MetricPopulation } from './runReport/reportPresentation'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { useApi } from '../hooks/useApi'
import {
  RunArchiveAnalysisResponse,
  RunArchiveActionStats,
  RunArchiveReport,
  TestSummary,
  TransactionEvent,
} from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { downloadBlob } from '../utils/fileUtils'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { saveApiResourceViaBridge, startDesktopBrowserDownload } from '../desktop/desktopFiles'
import { hasDesktopApiCapability } from '../hooks/apiClient'

export const ARCHIVE_PAGE_SIZE_DEFAULT = 50
export const ARCHIVE_PAGE_SIZE_OPTIONS = [10, 25, 50] as const
const MAX_ARCHIVE_SORT_WINDOW = 100_000

export type ArchiveTransactionSortKey = 'time' | 'status' | 'duration' | 'bytes' | 'error'
export type ArchiveTransactionSortDir = 'asc' | 'desc'
export type ArchiveTransactionSort = {
  key: ArchiveTransactionSortKey
  direction: ArchiveTransactionSortDir
} | null

export type ArchiveTransactionFilterField = keyof ArchiveTransactionFilters

export interface ArchiveTransactionFilters {
	region: string
	networkProfile: string
	sourceTransaction: string
	hierarchy: string
	phase: string
	detail: string
  timeFrom: string
  timeTo: string
  status: string
  minDurationMs: string
  maxDurationMs: string
  minBytes: string
  maxBytes: string
  errorContains: string
}

export const DEFAULT_ARCHIVE_TRANSACTION_FILTERS: ArchiveTransactionFilters = {
	region: '',
	networkProfile: '',
	sourceTransaction: '',
	hierarchy: '',
	phase: '',
	detail: '',
  timeFrom: '',
  timeTo: '',
  status: '',
  minDurationMs: '',
  maxDurationMs: '',
  minBytes: '',
  maxBytes: '',
  errorContains: '',
}

interface ExecutionArchiveModel {
  archivePopulation?: MetricPopulation
  hasArchive: boolean
  retryArchiveReport: () => void
  archiveError: string
  archiveLoading: boolean
  archiveReport: RunArchiveReport | null
  archiveAnalysis: RunArchiveAnalysisResponse | null
  archiveAnalysisLoading: boolean
  archiveAnalysisError: string
  archiveActionEntries: Array<[string, RunArchiveActionStats]>
  selectedArchiveAction: string
  onSelectedArchiveActionChange: (value: string) => void
  archiveSOAPOperationEntries: Array<[string, RunArchiveActionStats]>
  selectedArchiveSOAPOperation: string
  onSelectedArchiveSOAPOperationChange: (value: string) => void
  archiveGroups: string[]
  selectedArchiveGroup: string
  onSelectedArchiveGroupChange: (value: string) => void
  archiveErrorsOnly: boolean
  onArchiveErrorsOnlyChange: (value: boolean) => void
  archiveTransactionSort: ArchiveTransactionSort
  onArchiveTransactionSortChange: (key: ArchiveTransactionSortKey) => void
  archiveTransactionFilters: ArchiveTransactionFilters
  archiveTransactionFiltersActive: boolean
  onArchiveTransactionFilterChange: (field: ArchiveTransactionFilterField, value: string) => void
  onArchiveTransactionFiltersReset: () => void
  archiveTransactionsLoading: boolean
  archiveTransactionsTotal: number
  hasMoreArchiveTransactions: boolean
  onLoadMoreTransactions: () => void
  archivePageStart: number
  archivePageEnd: number
  archiveTransactionsOffset: number
  archivePageSize: number
  onPageSizeChange: (size: number) => void
  onPreviousPage: () => void
  onNextPage: () => void
  archiveTransactions: TransactionEvent[]
  expandedArchiveEvent: string | null
  onExpandedArchiveEventChange: (value: string | null) => void
  onDownloadArchive: () => Promise<void>
  onDownloadBrowserDiagnostics: () => Promise<void>
  onDownloadArchiveArtifact: (artifactName: string) => Promise<void>
}

function isTerminalStatus(status?: string): boolean {
  return status === 'COMPLETE' || status === 'FAILED' || status === 'ABORTED'
}

function buildArchiveDownloadName(test: TestSummary): string {
  return `${test.name.replace(/\s+/g, '-').toLowerCase()}-${test.id}`
}

function parseNumberFilter(value: string): number | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const parsed = Number(trimmed)
  return Number.isFinite(parsed) ? parsed : undefined
}

function parseTimeFilter(value: string): string | undefined {
  const trimmed = value.trim()
  if (!trimmed) return undefined
  const parsed = new Date(trimmed)
  if (Number.isNaN(parsed.getTime())) return undefined
  return parsed.toISOString()
}

export function useExecutionArchiveModel(test: TestSummary | null, includeReleaseTrend = true, comparisonBaselineId?: string, populationChoice?: MetricPopulation | null): ExecutionArchiveModel {
  const api = useApi()
  const [archiveReport, setArchiveReport] = useState<RunArchiveReport | null>(null)
  const [archiveAnalysis, setArchiveAnalysis] = useState<RunArchiveAnalysisResponse | null>(null)
  const [archiveTransactions, setArchiveTransactions] = useState<TransactionEvent[]>([])
  const [archiveTransactionsTotal, setArchiveTransactionsTotal] = useState(0)
  const [archiveLoading, setArchiveLoading] = useState(false)
  const [archiveAnalysisLoading, setArchiveAnalysisLoading] = useState(false)
  const [archiveTransactionsLoading, setArchiveTransactionsLoading] = useState(false)
  const [archiveError, setArchiveError] = useState('')
  const [reportAttempt, setReportAttempt] = useState(0)
  const retryArchiveReport = useCallback(() => setReportAttempt(value => value + 1), [])
  const [archiveAnalysisError, setArchiveAnalysisError] = useState('')
  const [selectedArchiveAction, setSelectedArchiveAction] = useState('')
  const [selectedArchiveSOAPOperation, setSelectedArchiveSOAPOperation] = useState('')
  const [selectedArchiveGroup, setSelectedArchiveGroup] = useState('')
  const [archiveErrorsOnly, setArchiveErrorsOnly] = useState(false)
  const [archiveTransactionSort, setArchiveTransactionSort] = useState<ArchiveTransactionSort>(null)
  const [archiveTransactionFilters, setArchiveTransactionFilters] = useState<ArchiveTransactionFilters>(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
  const [committedArchiveTransactionFilters, setCommittedArchiveTransactionFilters] = useState<ArchiveTransactionFilters>(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
  const [archiveTransactionsOffset, setArchiveTransactionsOffset] = useState(0)
  const [archivePageSize, setArchivePageSize] = useState(ARCHIVE_PAGE_SIZE_DEFAULT)
  const [expandedArchiveEvent, setExpandedArchiveEvent] = useState<string | null>(null)

  const archivePopulation = populationChoice === undefined ? (archiveReport?.metric_populations ? 'action' : undefined) : populationChoice || defaultReportPopulation(archiveReport)
  const archiveActionEntries = useMemo(() => {
    if (!archiveReport) return []
    const stats = reportPopulationActions(archiveReport, archivePopulation)
    return Object.entries(stats || {}).sort((a, b) => b[1].transactions - a[1].transactions)
  }, [archiveReport, archivePopulation])
  const hasArchive = Boolean(test?.archive)
  const testID = test?.id || ''
  const defaultActionKey = archiveReport ? `${testID}::${archivePopulation || ''}` : ''
  const [appliedDefaultActionKey, setAppliedDefaultActionKey] = useState('')
  const prevDefaultActionKeyRef = useRef('')
  useEffect(() => {
    if (!defaultActionKey) {
      prevDefaultActionKeyRef.current = ''
      setAppliedDefaultActionKey('')
      setSelectedArchiveAction('')
      return
    }
    const initializingKey = prevDefaultActionKeyRef.current !== defaultActionKey
    prevDefaultActionKeyRef.current = defaultActionKey
    setAppliedDefaultActionKey(defaultActionKey)
    setSelectedArchiveAction(current => {
      if (initializingKey) {
        if (current && archiveActionEntries.some(([name]) => name === current)) return current
        return archiveActionEntries[0]?.[0] || ''
      }
      if (current === '' || archiveActionEntries.some(([name]) => name === current)) return current
      return archiveActionEntries[0]?.[0] || ''
    })
    setSelectedArchiveSOAPOperation('')
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [archiveActionEntries, defaultActionKey])
  const testStatus = test?.status
  const archiveCompletedAt = test?.archive?.completed_at || ''
  const archiveAnalysisBaselineID = comparisonBaselineId ?? test?.comparison_baseline?.source_test_id ?? ''
  const archiveFilterQueryParams = useMemo(() => ({
    action: selectedArchiveAction || undefined,
    ...(archiveReport?.metric_populations && archivePopulation ? { population: archivePopulation } : {}),
    soap_operation: selectedArchiveSOAPOperation || undefined,
    group: selectedArchiveGroup || undefined,
	region: committedArchiveTransactionFilters.region.trim() || undefined,
	network_profile: committedArchiveTransactionFilters.networkProfile.trim() || undefined,
	source_transaction: committedArchiveTransactionFilters.sourceTransaction.trim() || undefined,
	hierarchy: committedArchiveTransactionFilters.hierarchy.trim() || undefined,
	phase: committedArchiveTransactionFilters.phase.trim() || undefined,
	has_detail: committedArchiveTransactionFilters.detail === 'true' ? true : committedArchiveTransactionFilters.detail === 'false' ? false : undefined,
    success: archiveErrorsOnly ? false : undefined,
    time_from: parseTimeFilter(committedArchiveTransactionFilters.timeFrom),
    time_to: parseTimeFilter(committedArchiveTransactionFilters.timeTo),
    status: committedArchiveTransactionFilters.status.trim() || undefined,
    min_duration_ms: parseNumberFilter(committedArchiveTransactionFilters.minDurationMs),
    max_duration_ms: parseNumberFilter(committedArchiveTransactionFilters.maxDurationMs),
    min_bytes: parseNumberFilter(committedArchiveTransactionFilters.minBytes),
    max_bytes: parseNumberFilter(committedArchiveTransactionFilters.maxBytes),
    error_contains: committedArchiveTransactionFilters.errorContains.trim() || undefined,
    sort_by: archiveTransactionSort?.key,
    sort_dir: archiveTransactionSort?.direction,
  }), [
    archiveReport?.metric_populations,
    archivePopulation,
    archiveErrorsOnly,
    committedArchiveTransactionFilters,
    archiveTransactionSort,
    selectedArchiveAction,
    selectedArchiveGroup,
    selectedArchiveSOAPOperation,
  ])

  const archiveTransactionQueryParams = useMemo(() => ({
    ...archiveFilterQueryParams,
    limit: archivePageSize,
    offset: archiveTransactionsOffset,
  }), [archiveFilterQueryParams, archivePageSize, archiveTransactionsOffset])

  const archiveAnalysisQueryParams = useMemo(() => ({
    ...archiveFilterQueryParams,
    limit: ARCHIVE_PAGE_SIZE_DEFAULT,
    offset: 0,
  }), [archiveFilterQueryParams])

  const committedFiltersRef = useRef(committedArchiveTransactionFilters)
  committedFiltersRef.current = committedArchiveTransactionFilters

  useEffect(() => {
    if (archiveTransactionFilters === committedFiltersRef.current) return
    const timer = window.setTimeout(() => {
      setCommittedArchiveTransactionFilters(archiveTransactionFilters)
      setArchiveTransactionsOffset(0)
      setExpandedArchiveEvent(null)
    }, 300)
    return () => window.clearTimeout(timer)
  }, [archiveTransactionFilters])

  useEffect(() => {
    if (!hasArchive || !isTerminalStatus(testStatus)) {
      setArchiveReport(null)
      setArchiveAnalysis(null)
      setArchiveTransactions([])
      setArchiveTransactionsTotal(0)
      setArchiveLoading(false)
      setArchiveAnalysisLoading(false)
      setArchiveTransactionsLoading(false)
      setArchiveError('')
      setArchiveAnalysisError('')
      setSelectedArchiveAction('')
      setSelectedArchiveSOAPOperation('')
      setSelectedArchiveGroup('')
      setArchiveErrorsOnly(false)
      setArchiveTransactionSort(null)
      setArchiveTransactionFilters(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
      setCommittedArchiveTransactionFilters(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
      setArchiveTransactionsOffset(0)
      setExpandedArchiveEvent(null)
      return
    }

    let cancelled = false

    const loadArchiveReport = async () => {
      setArchiveReport(null)
      setExpandedArchiveEvent(null)
      setArchiveLoading(true)
      setArchiveError('')
      try {
        const report = await api.getTestArchiveReport(testID, ...(includeReleaseTrend ? [] : [{ includeReleaseTrend: false }]))
        if (cancelled) return
        const operationNames = Object.keys(report.by_soap_operation || {})
        setArchiveReport(report)
        setSelectedArchiveSOAPOperation((current) => (current && operationNames.includes(current) ? current : ''))
        setArchiveTransactionsOffset(0)
      } catch (error: unknown) {
        if (cancelled) return
        setArchiveReport(null)
        setArchiveError(getErrorMessage(error, 'Unable to load archive report'))
      } finally {
        if (!cancelled) {
          setArchiveLoading(false)
        }
      }
    }

    loadArchiveReport()

    return () => {
      cancelled = true
    }
  }, [api, archiveCompletedAt, hasArchive, testID, testStatus, includeReleaseTrend, reportAttempt])

  useEffect(() => {
    if (!hasArchive || !isTerminalStatus(testStatus) || !archiveReport || appliedDefaultActionKey !== defaultActionKey) {
      setArchiveTransactions([])
      setArchiveTransactionsTotal(0)
      setArchiveTransactionsLoading(false)
      return
    }

    let cancelled = false

    const loadArchiveTransactions = async () => {
      setArchiveTransactionsLoading(true)
      if (archiveTransactionsOffset === 0) {
        setArchiveTransactions([])
        setArchiveTransactionsTotal(0)
      }
      try {
        const response = await api.getTestArchiveTransactions(testID, archiveTransactionQueryParams)
        if (cancelled) return
        const incoming = response.transactions || []
        setArchiveTransactions(prev => {
          if (archiveTransactionsOffset === 0) return incoming
          const seenIds = new Set(prev.map(item => item.event_id).filter((id): id is string => Boolean(id)))
          const merged = [...prev]
          for (const item of incoming) {
            if (item.event_id) {
              if (seenIds.has(item.event_id)) continue
              seenIds.add(item.event_id)
            }
            merged.push(item)
          }
          return merged
        })
        setArchiveTransactionsTotal(response.total || 0)
      } catch (error: unknown) {
        if (cancelled) return
        if (archiveTransactionsOffset === 0) {
          setArchiveTransactions([])
          setArchiveTransactionsTotal(0)
        }
        setArchiveError(getErrorMessage(error, 'Unable to load archive transactions'))
      } finally {
        if (!cancelled) {
          setArchiveTransactionsLoading(false)
        }
      }
    }

    loadArchiveTransactions()

    return () => {
      cancelled = true
    }
  }, [api, appliedDefaultActionKey, archiveReport, archiveTransactionQueryParams, archiveTransactionsOffset, defaultActionKey, hasArchive, testID, testStatus])

  useEffect(() => {
    if (!hasArchive || !isTerminalStatus(testStatus) || !archiveReport || appliedDefaultActionKey !== defaultActionKey) {
      setArchiveAnalysis(null)
      setArchiveAnalysisLoading(false)
      setArchiveAnalysisError('')
      return
    }

    let cancelled = false

    const loadArchiveAnalysis = async () => {
      const baselineID = archiveAnalysisBaselineID && archiveAnalysisBaselineID !== testID ? archiveAnalysisBaselineID : undefined
      setArchiveAnalysisLoading(true)
      setArchiveAnalysis(null)
      setArchiveAnalysisError('')
      try {
        const response = await api.getTestArchiveAnalysis(testID, {
          ...archiveAnalysisQueryParams,
          baseline_id: baselineID,
        })
        if (cancelled) return
        setArchiveAnalysis(response)
      } catch (error: unknown) {
        if (cancelled) return
        if (baselineID) {
          try {
            const response = await api.getTestArchiveAnalysis(testID, archiveAnalysisQueryParams)
            if (cancelled) return
            setArchiveAnalysis(response)
            setArchiveAnalysisError(`${getErrorMessage(error, 'Unable to load baseline archive analysis')} Showing current archive only.`)
          } catch (fallbackError: unknown) {
            if (cancelled) return
            setArchiveAnalysis(null)
            setArchiveAnalysisError(getErrorMessage(fallbackError, 'Unable to load archive analysis'))
          }
          return
        }
        setArchiveAnalysis(null)
        setArchiveAnalysisError(getErrorMessage(error, 'Unable to load archive analysis'))
      } finally {
        if (!cancelled) {
          setArchiveAnalysisLoading(false)
        }
      }
    }

    loadArchiveAnalysis()

    return () => {
      cancelled = true
    }
  }, [api, appliedDefaultActionKey, archiveAnalysisBaselineID, archiveAnalysisQueryParams, archiveReport, defaultActionKey, hasArchive, testID, testStatus])

  const archiveSOAPOperationEntries = useMemo(() => {
    if (!archiveReport) return []
    return Object.entries(archiveReport.by_soap_operation || {}).sort((a, b) => b[1].transactions - a[1].transactions)
  }, [archiveReport])

  const archiveGroups = useMemo(() => test?.groups?.map((group) => group.name) || [], [test?.groups])

  const archivePageStart = archiveTransactionsTotal === 0 || archiveTransactions.length === 0 ? 0 : 1
  const archivePageEnd = Math.min(archiveTransactions.length, archiveTransactionsTotal)
  const effectiveMax = archiveTransactionSort ? Math.min(archiveTransactionsTotal, MAX_ARCHIVE_SORT_WINDOW) : archiveTransactionsTotal
  const hasMoreArchiveTransactions = archiveTransactions.length < effectiveMax
  const archiveTransactionFiltersActive = Object.values(archiveTransactionFilters).some(value => value.trim() !== '')

  const onSelectedArchiveActionChange = useCallback((value: string) => {
    setSelectedArchiveAction(value)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onSelectedArchiveSOAPOperationChange = useCallback((value: string) => {
    setSelectedArchiveSOAPOperation(value)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onSelectedArchiveGroupChange = useCallback((value: string) => {
    setSelectedArchiveGroup(value)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onArchiveErrorsOnlyChange = useCallback((value: boolean) => {
    setArchiveErrorsOnly(value)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onArchiveTransactionSortChange = useCallback((key: ArchiveTransactionSortKey) => {
    setArchiveTransactionSort(current => {
      if (current?.key === key) {
        return { key, direction: current.direction === 'asc' ? 'desc' : 'asc' }
      }
      return { key, direction: key === 'time' ? 'desc' : 'asc' }
    })
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onArchiveTransactionFilterChange = useCallback((field: ArchiveTransactionFilterField, value: string) => {
    setArchiveTransactionFilters(current => ({
      ...current,
      [field]: value,
    }))
  }, [])

  const onArchiveTransactionFiltersReset = useCallback(() => {
    setArchiveTransactionFilters(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
    setCommittedArchiveTransactionFilters(DEFAULT_ARCHIVE_TRANSACTION_FILTERS)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onLoadMoreTransactions = useCallback(() => {
    if (!hasMoreArchiveTransactions || archiveTransactionsLoading) return
    setArchiveTransactionsOffset(archiveTransactions.length)
  }, [archiveTransactions.length, archiveTransactionsLoading, hasMoreArchiveTransactions])

  const onPageSizeChange = useCallback((size: number) => {
    setArchivePageSize(size)
    setArchiveTransactionsOffset(0)
    setExpandedArchiveEvent(null)
  }, [])

  const onPreviousPage = useCallback(() => {
    setArchiveTransactionsOffset((current) => Math.max(0, current - archivePageSize))
    setExpandedArchiveEvent(null)
  }, [archivePageSize])

  const onNextPage = useCallback(() => {
    setArchiveTransactionsOffset((current) => current + archivePageSize)
    setExpandedArchiveEvent(null)
  }, [archivePageSize])

  const onDownloadArchive = useCallback(async () => {
    if (!test) return
    try {
      const filename = `${buildArchiveDownloadName(test)}.zip`
      const resourcePath = `/api/v1/tests/${encodeURIComponent(test.id)}/archive`
      const nativeOutcome = await saveApiResourceViaBridge(resourcePath, filename)
      if (nativeOutcome !== 'unavailable') return
      if (!isDesktopSurface() && hasDesktopApiCapability()) {
        await startDesktopBrowserDownload(resourcePath, filename)
        return
      }
      const blob = await api.downloadTestArchive(test.id)
      await downloadBlob(blob, filename)
    } catch (error: unknown) {
      setArchiveError(getErrorMessage(error, 'Unable to download archive bundle'))
    }
  }, [api, test])

  const onDownloadBrowserDiagnostics = useCallback(async () => {
    if (!test) return
    try {
      const filename = `${buildArchiveDownloadName(test)}-browser-diagnostics.zip`
      const resourcePath = `/api/v1/tests/${encodeURIComponent(test.id)}/archive/browser-diagnostics`
      const nativeOutcome = await saveApiResourceViaBridge(resourcePath, filename)
      if (nativeOutcome !== 'unavailable') return
      if (!isDesktopSurface() && hasDesktopApiCapability()) {
        await startDesktopBrowserDownload(resourcePath, filename)
        return
      }
      const blob = await api.downloadTestArchiveBrowserDiagnostics(test.id)
      await downloadBlob(blob, filename)
    } catch (error: unknown) {
      setArchiveError(getErrorMessage(error, 'Unable to download browser diagnostics bundle'))
    }
  }, [api, test])

  const onDownloadArchiveArtifact = useCallback(async (artifactName: string) => {
    if (!test) return
    try {
      const declaredCSV = archiveReport?.manifest?.csv_exports?.some(exported => exported.file_name === artifactName && exported.status === 'complete')
      const filename = declaredCSV ? artifactName : `${buildArchiveDownloadName(test)}-${artifactName}`
      const resourcePath = `/api/v1/tests/${encodeURIComponent(test.id)}/archive/files/${encodeURIComponent(artifactName)}`
      const nativeOutcome = await saveApiResourceViaBridge(resourcePath, filename)
      if (nativeOutcome !== 'unavailable') return
      if (!isDesktopSurface() && hasDesktopApiCapability()) {
        await startDesktopBrowserDownload(resourcePath, filename)
        return
      }
      const blob = await api.downloadTestArchiveArtifact(test.id, artifactName)
      await downloadBlob(blob, filename)
    } catch (error: unknown) {
      setArchiveError(getErrorMessage(error, `Unable to download ${artifactName}`))
    }
  }, [api, test, archiveReport])

  return {
    archivePopulation,
    hasArchive,
    archiveError,
    retryArchiveReport,
    archiveLoading,
    archiveReport,
    archiveAnalysis,
    archiveAnalysisLoading,
    archiveAnalysisError,
    archiveActionEntries,
    selectedArchiveAction,
    onSelectedArchiveActionChange,
    archiveSOAPOperationEntries,
    selectedArchiveSOAPOperation,
    onSelectedArchiveSOAPOperationChange,
    archiveGroups,
    selectedArchiveGroup,
    onSelectedArchiveGroupChange,
    archiveErrorsOnly,
    onArchiveErrorsOnlyChange,
    archiveTransactionSort,
    onArchiveTransactionSortChange,
    archiveTransactionFilters,
    archiveTransactionFiltersActive,
    onArchiveTransactionFilterChange,
    onArchiveTransactionFiltersReset,
    archiveTransactionsLoading,
    archiveTransactionsTotal,
    hasMoreArchiveTransactions,
    onLoadMoreTransactions,
    archivePageStart,
    archivePageEnd,
    archiveTransactionsOffset,
    archivePageSize,
    onPageSizeChange,
    onPreviousPage,
    onNextPage,
    archiveTransactions,
    expandedArchiveEvent,
    onExpandedArchiveEventChange: setExpandedArchiveEvent,
    onDownloadArchive,
    onDownloadBrowserDiagnostics,
    onDownloadArchiveArtifact,
  }
}
