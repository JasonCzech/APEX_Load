import type { ExternalResultImport, TestSummary } from '../types'
import type { LibraryCatalogItem } from '../types/library'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'
import { libraryStatusTone } from './libraryFederationUtils'
import type { LibraryAssetSourceKind } from './useLibraryFederation'

export interface ResultSourceRow {
  rowKey: string
  source: LibraryAssetSourceKind
  syncStatus: string
  name: string
  status: string
  startedAt?: string
  duration?: string
  durationSeconds?: number
  applicationId?: string
  releaseId?: string
  releaseName?: string
  hasArchive: boolean
  archiveCount?: number
  totalVusers?: number
  groupCount?: number
  createdBySubject?: string
  createdByDisplayName?: string
  startedBySubject?: string
  startedByDisplayName?: string
  test?: TestSummary
  externalImport?: ExternalResultImport
  item?: LibraryCatalogItem
}

export function formatShortRunId(id: string): string {
  return id.length > 12 ? id.slice(0, 8) : id
}

export function formatBaselinePin(value?: string): string {
  return value ? formatDisplayDateTime(value, { seconds: true }) : 'Pinned baseline'
}

export function resultSourceStatusTone(status?: string): string {
  switch ((status || '').toLowerCase()) {
    case 'complete':
    case 'completed':
    case 'passed':
    case 'pass':
    case 'finished':
    case 'success':
    case 'succeeded':
      return 'healthy'
    case 'failed':
    case 'aborted':
      return 'danger'
    default:
      return libraryStatusTone(status)
  }
}
