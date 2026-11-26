import { useCallback, useMemo } from 'react'

import type { RunDatasetImportResponse } from '../../types'
import { apiFetch, request } from '../apiClient'
import { withCallOptions, type ApiCallOptions } from './requestOptions'

export function useDatasetApi() {
  const downloadTestDataset = useCallback(
    async (id: string, options?: ApiCallOptions & { includeHar?: boolean }): Promise<Blob> => {
      const res = await apiFetch(
        `/tests/${encodeURIComponent(id)}/dataset${options?.includeHar ? '?include=har' : ''}`,
        withCallOptions(undefined, options),
      )
      if (!res.ok) {
        const body = await res.json().catch(() => ({ error: res.statusText }))
        throw new Error(body.error || res.statusText)
      }
      return res.blob()
    },
    [],
  )

  const importTestDataset = useCallback(
    (
      file: File,
      params: { projectId: string; applicationId?: string; releaseId?: string; name?: string },
      options?: ApiCallOptions,
    ) => {
      const body = new FormData()
      body.set('file', file)
      if (params.applicationId) body.set('application_id', params.applicationId)
      if (params.releaseId) body.set('release_id', params.releaseId)
      if (params.name?.trim()) body.set('name', params.name.trim())
      const query = new URLSearchParams({ project_id: params.projectId }).toString()
      return request<RunDatasetImportResponse>(
        `/tests/import?${query}`,
        withCallOptions({ method: 'POST', body, timeoutMs: options?.timeoutMs ?? 600_000 }, options),
      )
    },
    [],
  )

  return useMemo(
    () => ({
      downloadTestDataset,
      importTestDataset,
    }),
    [downloadTestDataset, importTestDataset],
  )
}
