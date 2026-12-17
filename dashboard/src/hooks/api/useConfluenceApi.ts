import { useCallback, useMemo } from 'react'

import { request } from '../apiClient'
import type { BlockSnapshot, ReportDefinition } from '../../components/runReport/blocks/types'

export type ConfluenceDeploymentType = 'cloud' | 'data_center'
export type ConfluenceAuthMode = 'basic' | 'bearer_pat'

export interface ConfluenceConnection {
  id: string
  project_id: string
  name: string
  enabled: boolean
  deployment_type?: ConfluenceDeploymentType
  site_url: string
  auth_mode?: ConfluenceAuthMode
  email: string
  username?: string
  space_id: string
  space_key?: string
  parent_page_id: string
  has_token: boolean
  has_custom_ca?: boolean
  has_approved_private_networks?: boolean
  approved_cidrs?: string[]
  auto_publish: boolean
  status: string
  last_checked_at?: string
  last_check_status?: string
  last_check_message?: string
  created_at: string
  updated_at: string
}

export interface ConfluenceConnectionInput {
  name: string
  enabled: boolean
  deployment_type?: ConfluenceDeploymentType
  site_url: string
  auth_mode?: ConfluenceAuthMode
  email: string
  username?: string
  space_id: string
  space_key?: string
  parent_page_id: string
  token_secret_name?: string
  ca_pem?: string
  clear_custom_ca?: boolean
  approved_cidrs?: string[]
  auto_publish: boolean
  updated_at?: string
}

export interface ConfluenceConnectionsListResponse {
  connections: ConfluenceConnection[]
  count: number
  public_url_configured: boolean
  allow_data_center?: boolean
  allow_cloud?: boolean
  allow_html_attachments?: boolean
}

export interface ConfluencePublication {
  test_id: string
  project_id: string
  connection_id: string
  page_id?: string
  page_url?: string
  target_fingerprint?: string
  status: string
  error?: string
  attempts: number
  requested_by?: string
  created_at: string
  updated_at: string
}

export interface ConfluenceComposedPublishInput {
  connection_id: string
  definition: ReportDefinition
  snapshots?: BlockSnapshot[]
  time_zone?: string
  comparison_id?: string
  include_charts?: boolean
  include_light_html?: boolean
}

export interface ConfluenceComposedPublishOptions {
  signal?: AbortSignal
  population?: string
  from?: string
  to?: string
  vusersMin?: number
  vusersMax?: number
  vuserGroups?: readonly string[]
}

export function useConfluenceApi() {
  const listConfluenceConnections = useCallback(
    (projectId: string) => request<ConfluenceConnectionsListResponse>(`/projects/${encodeURIComponent(projectId)}/integrations/confluence-connections`),
    [],
  )
  const createConfluenceConnection = useCallback(
    (projectId: string, input: ConfluenceConnectionInput) => request<ConfluenceConnection>(`/projects/${encodeURIComponent(projectId)}/integrations/confluence-connections`, { method: 'POST', body: JSON.stringify(input) }),
    [],
  )
  const updateConfluenceConnection = useCallback(
    (projectId: string, id: string, input: ConfluenceConnectionInput) => request<ConfluenceConnection>(`/projects/${encodeURIComponent(projectId)}/integrations/confluence-connections/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(input) }),
    [],
  )
  const deleteConfluenceConnection = useCallback(
    (projectId: string, id: string) => request<void>(`/projects/${encodeURIComponent(projectId)}/integrations/confluence-connections/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    [],
  )
  const testConfluenceConnection = useCallback(
    (projectId: string, id: string) => request<{ status: string; message: string; checked_at: string }>(`/projects/${encodeURIComponent(projectId)}/integrations/confluence-connections/${encodeURIComponent(id)}/test`, { method: 'POST' }),
    [],
  )
  const getConfluencePublishStatus = useCallback(
    (testId: string) => request<{ connections: ConfluenceConnection[]; publications: ConfluencePublication[]; allow_html_attachments?: boolean }>(`/tests/${encodeURIComponent(testId)}/publish/confluence`),
    [],
  )
  const publishRunToConfluence = useCallback(
    (testId: string, connectionId: string, options?: { include_charts?: boolean; include_light_html?: boolean }) =>
      request<{ publication: ConfluencePublication }>(`/tests/${encodeURIComponent(testId)}/publish/confluence`, {
        method: 'POST',
        body: JSON.stringify(options ? { connection_id: connectionId, ...options } : { connection_id: connectionId }),
      }),
    [],
  )
  const publishComposedReportToConfluence = useCallback(
    (testId: string, input: ConfluenceComposedPublishInput, options?: ConfluenceComposedPublishOptions) => {
      const query = new URLSearchParams()
      if (options?.population) query.set('population', options.population)
      if (options?.from) query.set('from', options.from)
      if (options?.to) query.set('to', options.to)
      if (options?.vusersMin !== undefined) query.set('vusers_min', String(options.vusersMin))
      if (options?.vusersMax !== undefined) query.set('vusers_max', String(options.vusersMax))
      if (options?.vuserGroups?.length) {
        for (const group of options.vuserGroups) {
          if (group) query.append('vuser_group', group)
        }
      }
      const qs = query.toString()
      return request<{ publication: ConfluencePublication }>(`/tests/${encodeURIComponent(testId)}/report/publish/confluence${qs ? `?${qs}` : ''}`, {
        method: 'POST',
        body: JSON.stringify(input),
        signal: options?.signal,
      })
    },
    [],
  )
  return useMemo(
    () => ({
      listConfluenceConnections,
      createConfluenceConnection,
      updateConfluenceConnection,
      deleteConfluenceConnection,
      testConfluenceConnection,
      getConfluencePublishStatus,
      publishRunToConfluence,
      publishComposedReportToConfluence,
    }),
    [listConfluenceConnections, createConfluenceConnection, updateConfluenceConnection, deleteConfluenceConnection, testConfluenceConnection, getConfluencePublishStatus, publishRunToConfluence, publishComposedReportToConfluence],
  )
}
