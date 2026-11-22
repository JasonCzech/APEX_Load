import { useCallback, useMemo } from 'react'
import { request } from '../apiClient'
import type {
  AdminSupportCredentialsResponse,
  AdminSupportRequestDetailResponse,
  AdminSupportStatus,
  AdminSupportTestWebhookResponse,
  CreateSupportRequestPayload,
  CreateSupportRequestResponse,
  ListAdminSupportRequestsResponse,
  SupportStatusResponse,
} from '../../types/support'

export function useSupportApi() {
  const getSupportStatus = useCallback(async (): Promise<SupportStatusResponse> => {
    return request<SupportStatusResponse>('/support/status', { silent: true })
  }, [])

  const createSupportRequest = useCallback(async (
    payload: CreateSupportRequestPayload,
    idempotencyKey?: string,
  ): Promise<CreateSupportRequestResponse> => {
    const headers: Record<string, string> = {}
    if (idempotencyKey) {
      headers['Idempotency-Key'] = idempotencyKey
    }
    return request<CreateSupportRequestResponse>('/support/requests', {
      method: 'POST',
      headers,
      body: JSON.stringify(payload),
    })
  }, [])

  const saveAdminSupportCredentials = useCallback(async (payload: {
    webhook_url?: string
    client_secret?: string
  }): Promise<AdminSupportCredentialsResponse> => {
    return request<AdminSupportCredentialsResponse>('/integrations/admin-support/credentials', {
      method: 'PUT',
      body: JSON.stringify(payload),
    })
  }, [])

  const deleteAdminSupportCredentials = useCallback(async (
    target: 'all' | 'webhook_url' | 'client_secret' = 'all',
  ): Promise<AdminSupportCredentialsResponse> => {
    const params = new URLSearchParams({ target })
    return request<AdminSupportCredentialsResponse>(`/integrations/admin-support/credentials?${params}`, {
      method: 'DELETE',
    })
  }, [])

  const testAdminSupportWebhook = useCallback(async (
    expectedRevision?: string,
  ): Promise<AdminSupportTestWebhookResponse> => {
    return request<AdminSupportTestWebhookResponse>('/system/settings/admin-support/test', {
      method: 'POST',
      body: JSON.stringify(expectedRevision ? { expected_revision: expectedRevision } : {}),
    })
  }, [])

  const listAdminSupportRequests = useCallback(async (params?: {
    status?: string
    delivery_status?: string
    limit?: number
    offset?: number
  }): Promise<ListAdminSupportRequestsResponse> => {
    const query = new URLSearchParams()
    if (params?.status) query.set('status', params.status)
    if (params?.delivery_status) query.set('delivery_status', params.delivery_status)
    if (params?.limit) query.set('limit', String(params.limit))
    if (params?.offset !== undefined) query.set('offset', String(params.offset))
    const qs = query.toString()
    return request<ListAdminSupportRequestsResponse>(`/system/support/requests${qs ? `?${qs}` : ''}`)
  }, [])

  const getAdminSupportRequest = useCallback(async (id: string): Promise<AdminSupportRequestDetailResponse> => {
    return request<AdminSupportRequestDetailResponse>(`/system/support/requests/${encodeURIComponent(id)}`)
  }, [])

  const updateAdminSupportRequestStatus = useCallback(async (
    id: string,
    expectedStatus: string,
    status: AdminSupportStatus,
  ): Promise<AdminSupportRequestDetailResponse> => {
    return request<AdminSupportRequestDetailResponse>(`/system/support/requests/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify({ expected_status: expectedStatus, status }),
    })
  }, [])

  const retryAdminSupportDelivery = useCallback(async (id: string): Promise<AdminSupportRequestDetailResponse> => {
    return request<AdminSupportRequestDetailResponse>(`/system/support/requests/${encodeURIComponent(id)}/retry`, {
      method: 'POST',
    })
  }, [])

  return useMemo(() => ({
    getSupportStatus,
    createSupportRequest,
    saveAdminSupportCredentials,
    deleteAdminSupportCredentials,
    testAdminSupportWebhook,
    listAdminSupportRequests,
    getAdminSupportRequest,
    updateAdminSupportRequestStatus,
    retryAdminSupportDelivery,
  }), [
    getSupportStatus,
    createSupportRequest,
    saveAdminSupportCredentials,
    deleteAdminSupportCredentials,
    testAdminSupportWebhook,
    listAdminSupportRequests,
    getAdminSupportRequest,
    updateAdminSupportRequestStatus,
    retryAdminSupportDelivery,
  ])
}
