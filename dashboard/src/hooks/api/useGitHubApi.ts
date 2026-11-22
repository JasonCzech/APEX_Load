import { useCallback, useMemo } from 'react'

import {
  GitHubProjectPolicy,
} from '../../types'
import type {
  GitHubAppInstallation,
  GitHubBranch,
  GitHubConfigResponse,
  GitHubConnectionResponse,
  GitHubContentsResponse,
  GitHubDiagnosticsResponse,
  GitHubImportRequest,
  GitHubPushRequest,
  GitHubPushResponse,
  GitHubRepo,
  GitHubScriptStatus,
  GitHubSyncJob,
  GitHubSyncJobRequest,
} from '../../types/github'
import { ScriptImportResult } from '../../types/scriptImports'
import { BASE, request } from '../apiClient'
import { canonicalImportURL, restoreImportAliases } from './importResponse'

const GITHUB_BASE = '/integrations/github'

export type { GitHubImportRequest, GitHubPushRequest, GitHubSyncJobRequest } from '../../types/github'

export function useGitHubApi() {
  const getConfig = useCallback(
    () => request<GitHubConfigResponse>(`${GITHUB_BASE}/config`),
    [],
  )

  const getConnection = useCallback(
    () => request<GitHubConnectionResponse>(`${GITHUB_BASE}/connection`),
    [],
  )

  const getDiagnostics = useCallback(
    () => request<GitHubDiagnosticsResponse>(`${GITHUB_BASE}/diagnostics`),
    [],
  )

  const listInstallations = useCallback(
    (refresh = false) => request<{ installations: GitHubAppInstallation[], count: number }>(`${GITHUB_BASE}/installations${refresh ? '?refresh=true' : ''}`),
    [],
  )

  const disconnect = useCallback(
    () => request<{ disconnected: boolean }>(`${GITHUB_BASE}/connection`, { method: 'DELETE' }),
    [],
  )

  // loginUrl builds the full OAuth connect URL; the browser is navigated here so
  // the GitHub (GHES) redirect can complete and set the connection cookie.
  const loginUrl = useCallback((returnTo?: string) => {
    const params = new URLSearchParams()
    if (returnTo?.trim()) {
      params.set('return_to', returnTo.trim())
    }
    const query = params.toString()
    return `${BASE}${GITHUB_BASE}/login${query ? `?${query}` : ''}`
  }, [])

  const listRepos = useCallback(
    () => request<{ repos: GitHubRepo[] }>(`${GITHUB_BASE}/repos`),
    [],
  )

  const listBranches = useCallback(
    (owner: string, repo: string) => {
      const params = new URLSearchParams({ owner, repo })
      return request<{ branches: GitHubBranch[] }>(`${GITHUB_BASE}/branches?${params.toString()}`)
    },
    [],
  )

  const getContents = useCallback(
    (owner: string, repo: string, path = '', ref = '') => {
      const params = new URLSearchParams({ owner, repo })
      if (path) params.set('path', path)
      if (ref) params.set('ref', ref)
      return request<GitHubContentsResponse>(`${GITHUB_BASE}/contents?${params.toString()}`)
    },
    [],
  )

  const importScript = useCallback(
    (body: GitHubImportRequest) =>
      request<ScriptImportResult>(canonicalImportURL('/scripts/import/github'), { method: 'POST', body: JSON.stringify(body) }).then(restoreImportAliases),
    [],
  )

  const pushScript = useCallback(
    (scriptId: string, body: GitHubPushRequest) =>
      request<GitHubPushResponse>(`/scripts/${encodeURIComponent(scriptId)}/github/push`, {
        method: 'POST',
        body: JSON.stringify(body),
      }),
    [],
  )

  const scriptStatus = useCallback(
    (scriptId: string) => request<GitHubScriptStatus>(`/scripts/${encodeURIComponent(scriptId)}/github/status`),
    [],
  )

  const getProjectPolicy = useCallback(
    (projectId: string) => request<GitHubProjectPolicy>(`/projects/${encodeURIComponent(projectId)}/github/policy`),
    [],
  )

  const updateProjectPolicy = useCallback(
    (projectId: string, policy: GitHubProjectPolicy) =>
      request<GitHubProjectPolicy>(`/projects/${encodeURIComponent(projectId)}/github/policy`, { method: 'PUT', body: JSON.stringify(policy) }),
    [],
  )

  const createSyncJob = useCallback(
    (body: GitHubSyncJobRequest) =>
      request<GitHubSyncJob>(`${GITHUB_BASE}/sync-jobs`, { method: 'POST', body: JSON.stringify(body) }),
    [],
  )

  return useMemo(
    () => ({
      getConfig,
      getConnection,
      getDiagnostics,
      listInstallations,
      disconnect,
      loginUrl,
      listRepos,
      listBranches,
      getContents,
      importScript,
      pushScript,
      scriptStatus,
      getProjectPolicy,
      updateProjectPolicy,
      createSyncJob,
    }),
    [getConfig, getConnection, getDiagnostics, listInstallations, disconnect, loginUrl, listRepos, listBranches, getContents, importScript, pushScript, scriptStatus, getProjectPolicy, updateProjectPolicy, createSyncJob],
  )
}
