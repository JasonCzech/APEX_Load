import { LibraryCatalogItem, LibraryRemote, LibraryTransferResponse } from '../types/library'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'

export function formatLibraryDateTime(value?: string) {
  return formatDisplayDateTime(value, { fallback: 'Never' })
}

export function shortLibraryHash(value?: string) {
  return value ? value.slice(0, 12) : '-'
}

export function libraryStatusTone(status?: string) {
  switch ((status || '').toLowerCase()) {
    case 'synced':
    case 'healthy':
    case 'complete':
    case 'completed':
    case 'passed':
    case 'pass':
    case 'finished':
    case 'ready':
    case 'success':
    case 'succeeded':
      return 'healthy'
    case 'conflict':
    case 'unreachable':
    case 'missing credentials':
      return 'danger'
    case 'stale':
    case 'host only':
    case 'local only':
    case 'unknown':
      return 'warning'
    default:
      return ''
  }
}

export function remoteCredentialReady(remote?: LibraryRemote) {
  if (!remote) return false
  return remote.auth_method === 'none' || Boolean(remote.credential_configured)
}

export function normalizedRemoteBaseURL(remote?: LibraryRemote) {
  return (remote?.base_url || '').replace(/\/+$/, '')
}

export function hostLibraryHref(remote: LibraryRemote | undefined, item: LibraryCatalogItem) {
  const base = normalizedRemoteBaseURL(remote)
  if (!base) return ''
  const id = encodeURIComponent(item.remote_item_id || item.id)
  if (item.kind === 'script') {
    return `${base}/#/scripts?mode=edit&scriptId=${id}`
  }
  if (item.kind === 'result') {
    return `${base}/#/test/${id}`
  }
  return `${base}/#/tests`
}

export function libraryTransferSummary(action: 'pull' | 'push', response: LibraryTransferResponse) {
  const imported = response.import
  const conflicts = imported?.conflicts || []
  if (conflicts.length > 0) {
    return `${action === 'pull' ? 'Pull' : 'Push'} found ${conflicts.length} conflict${conflicts.length === 1 ? '' : 's'}: ${conflicts.map(conflict => conflict.reason).join('; ')}`
  }
  const count = imported?.items?.length || 0
  const done = `${action === 'pull' ? 'Pulled' : 'Pushed'} ${count} item${count === 1 ? '' : 's'}.`
  const warnings = imported?.warnings || []
  if (warnings.length === 0) return done
  // Each warning has clauses of its own, so they are set apart more plainly.
  const shown = warnings.slice(0, 3).join(' · ')
  // A push imports into the remote instance: its warnings are about that instance's project.
  const where = action === 'push' ? 'On the remote instance, needs attention' : 'Needs attention'
  return `${done} ${where}: ${shown}${warnings.length > 3 ? ` · and ${warnings.length - 3} more` : ''}`
}
