import type { GitHubScriptStatus, StoredScript } from '../types'
import { LibraryCatalogItem } from '../types/library'
import { type ScriptValidationResponse } from '../types/scripts'
import { formatLibraryDateTime, shortLibraryHash } from './libraryFederationUtils'
import { authoringHealthCounts, prioritizeHealthInputs } from './authoringHealthInputs'
import type { IssueDetail } from './IssueDetailsDialog'
import { isAddressableScriptId } from './scriptIdentity'
import { secretDisplayName } from './secretBindingUtils'

export function formatScriptDate(value?: string) {
  return value ? new Date(value).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' }) : 'Never'
}

export function authoringHealthSummary(script: StoredScript) {
  const prioritizedInputs = prioritizeHealthInputs(script.authoring_health?.inputs || [])
  const notableInputs = prioritizedInputs.filter(input => input.status !== 'pass' && input.status !== 'info')
  const detailInputs = notableInputs.length > 0 ? notableInputs : prioritizedInputs.slice(0, 3)
  return { ...authoringHealthCounts(script), detailInputs, summaryInput: detailInputs[0] }
}

export function githubStatusLabel(status?: GitHubScriptStatus) {
  if (!status?.linked) return ''
  switch (status.status) {
    case 'synced':
      return 'GitHub synced'
    case 'synced_local':
      return 'GitHub linked'
    case 'local_drift':
      return 'GitHub local drift'
    case 'remote_drift':
      return 'GitHub remote drift'
    case 'diverged':
      return 'GitHub diverged'
    case 'remote_missing':
      return 'GitHub missing'
    default:
      return 'GitHub linked'
  }
}

export function githubStatusClass(status?: GitHubScriptStatus) {
  if (!status?.linked) return ''
  if (status.status === 'synced') return 'healthy'
  if (status.status === 'local_drift' || status.status === 'remote_drift' || status.status === 'synced_local') return 'warning'
  if (status.status === 'diverged' || status.status === 'remote_missing') return 'danger'
  return ''
}

export function remoteItemMetadata(item: LibraryCatalogItem) {
  return [
    `Project ${item.project_id || 'unmapped'}`,
    `Hash ${shortLibraryHash(item.content_hash)}`,
    item.dependencies?.length ? `${item.dependencies.length} dependencies` : '',
  ].filter(Boolean)
}

export function formatRemoteScriptActivity(value?: string) {
  return formatLibraryDateTime(value)
}

export function buildMissingSecretIssuePayload(
  script: StoredScript,
  missingSecrets: string[],
  secretLabels: Map<string, string>,
): { title: string; issues: IssueDetail[] } {
  return {
    title: `${script.name} missing secrets`,
    issues: missingSecrets.map((name, index) => {
      const label = secretDisplayName(secretLabels, name)
      return {
        id: `${name}-${index}`,
        severity: 'warning',
        title: label,
        description: label === name
          ? 'This required project secret has not been configured.'
          : `This required project secret, ${name}, has not been configured.`,
        source: 'Project secrets',
      }
    }),
  }
}

export function buildWarningIssuePayload(script: StoredScript): { title: string; issues: IssueDetail[] } {
  return {
    title: `${script.name} warnings`,
    issues: (script.authoring_health?.inputs || [])
      .filter(input => input.status === 'warning' || input.status === 'needs_review')
      .map((input, index) => ({
        id: `${input.key}-${index}`,
        severity: 'warning' as const,
        title: input.key.replace(/_/g, ' '),
        description: input.summary,
        count: input.count,
        source: input.status === 'needs_review' ? 'Needs review' : 'Authoring health',
      })),
  }
}

export async function resolveScriptBlockerIssues(
  script: StoredScript,
  onValidateScriptDetails: ((id: string) => Promise<ScriptValidationResponse>) | undefined,
  onProgress: (payload: { title: string; issues: IssueDetail[] }) => void,
) {
  const blockerInputs = script.authoring_health?.inputs.filter(input => input.status === 'blocker') || []
  const validationInput = blockerInputs.find(input => input.key === 'validation_issues')
  const summaryIssues: IssueDetail[] = blockerInputs
    .filter(input => input.key !== 'validation_issues')
    .map((input, index) => ({
      id: `${input.key}-${index}`,
      severity: 'blocker',
      title: input.key.replace(/_/g, ' '),
      description: input.summary,
      count: input.count,
      source: 'Authoring health',
    }))

  if (!validationInput || !onValidateScriptDetails || !isAddressableScriptId(script.id)) {
    onProgress({
      title: `${script.name} blockers`,
      issues: [
        ...(validationInput ? [{
          id: 'validation-issues',
          severity: 'blocker' as const,
          title: 'validation issues',
          description: validationInput.summary,
          count: validationInput.count,
          source: 'Authoring health',
        }] : []),
        ...summaryIssues,
      ],
    })
    return
  }

  onProgress({
    title: `${script.name} blockers`,
    issues: [{
      id: 'validation-loading',
      severity: 'info',
      title: 'Loading validation details',
      description: 'Checking the stored script for exact validation failures…',
      source: 'Script validation',
    }],
  })

  try {
    const result = await onValidateScriptDetails(script.id)
    const exactIssues: IssueDetail[] = (result.issues || []).map((issue, index) => ({
      id: `validation-${index}`,
      severity: 'blocker',
      title: `Validation issue ${index + 1}`,
      description: issue,
      source: 'Script validation',
    }))
    onProgress({
      title: `${script.name} blockers`,
      issues: [
        ...(exactIssues.length > 0 ? exactIssues : [{
          id: 'validation-empty',
          severity: 'info' as const,
          title: 'Validation passed',
          description: 'No current validation issues were returned. Refresh the library to update its health summary.',
          source: 'Script validation',
        }]),
        ...summaryIssues,
      ],
    })
  } catch (error) {
    onProgress({
      title: `${script.name} blockers`,
      issues: [{
        id: 'validation-error',
        severity: 'warning',
        title: 'Validation details unavailable',
        description: error instanceof Error ? error.message : 'The validation request failed.',
        source: 'Script validation',
      }, ...summaryIssues],
    })
  }
}
