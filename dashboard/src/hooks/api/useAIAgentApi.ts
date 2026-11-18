import { useCallback, useMemo } from 'react'

import { request } from '../apiClient'
import type { DashboardAuthEffectiveAccess } from '../../types/auth'
import type { ScriptDefinition } from '../../types/scripts'
import type { AIAgentCredentialsResponse, AIAgentTestConnectionResponse } from '../../types/settings'

export type AIAgentStatusReason =
  | 'ready'
  | 'disabled_by_policy'
  | 'disabled_for_project'
  | 'provider_not_allowed'
  | 'not_configured'
  | 'missing_credential'
  | string

export interface AIAgentStatusResponse {
  enabled: boolean
  configured: boolean
  provider?: string
  model?: string
  status_reason: AIAgentStatusReason
}

export interface AIAgentTokenUsage {
  prompt_tokens?: number
  completion_tokens?: number
  total_tokens?: number
}

export interface AIAgentChatHistoryMessage {
  role: 'user' | 'assistant'
  content: string
}

export interface AIAgentSelectedActionRef {
  phase?: string
  action_index: number
  step_path?: string[]
}

export interface AIAgentDebugContextInput {
  phase?: string
  action_index?: number
  action_name?: string
  success?: boolean
  status_code?: number
  duration_ms?: number
  diagnosis_category?: string
  diagnosis_severity?: string
  diagnosis_cause?: string
  unresolved_variables?: string[]
  session_override_paths?: string[]
}

export interface AIAgentPageContext {
  workspace?: string
  active_tab?: string
  active_group?: string
  active_section?: string
  selected_field_path?: string
  selected_action?: AIAgentSelectedActionRef
  selected_parameter?: string
  data_section?: string
  debug_context?: AIAgentDebugContextInput
}

export interface AIAgentChatRequest {
  project_id?: string
  script_id?: string
  script?: ScriptDefinition
  message: string
  history?: AIAgentChatHistoryMessage[]
  page_context?: AIAgentPageContext
}

export interface AIAgentSettingProposal {
  path: string
  label: string
  baseline_value?: unknown
  proposed_value: unknown
  reason: string
  caution?: boolean
  caution_reason?: string
}

export interface AIAgentChatResponse {
  reply: string
  provider: string
  model: string
  usage?: AIAgentTokenUsage
  proposals?: AIAgentSettingProposal[]
}

const AI_AGENT_CHAT_TIMEOUT_MS = 135_000

export function useAIAgentApi() {
  const getAIAgentStatus = useCallback((projectId?: string | null, signal?: AbortSignal) => {
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : ''
    return request<AIAgentStatusResponse>(`/ai/agent/status${query}`, { signal })
  }, [])

  const getEffectiveAccess = useCallback((projectId?: string | null, signal?: AbortSignal) => {
    const query = projectId ? `?project_id=${encodeURIComponent(projectId)}` : ''
    return request<DashboardAuthEffectiveAccess>(`/auth/effective-access${query}`, { signal })
  }, [])

  const sendAIAgentChat = useCallback((payload: AIAgentChatRequest, signal?: AbortSignal) => (
    request<AIAgentChatResponse>('/ai/agent/chat', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
      timeoutMs: AI_AGENT_CHAT_TIMEOUT_MS,
    })
  ), [])

  const testAIAgentConnection = useCallback(
    () => request<AIAgentTestConnectionResponse>('/integrations/ai-agent/test-connection', { method: 'POST' }),
    [],
  )

  const putAIAgentCredentials = useCallback(
    (apiKey: string) => request<AIAgentCredentialsResponse>('/integrations/ai-agent/credentials', {
      method: 'PUT',
      body: JSON.stringify({ api_key: apiKey }),
    }),
    [],
  )

  const deleteAIAgentCredentials = useCallback(
    () => request<AIAgentCredentialsResponse>('/integrations/ai-agent/credentials', { method: 'DELETE' }),
    [],
  )

  return useMemo(() => ({
    getAIAgentStatus,
    getEffectiveAccess,
    sendAIAgentChat,
    testAIAgentConnection,
    putAIAgentCredentials,
    deleteAIAgentCredentials,
  }), [getAIAgentStatus, getEffectiveAccess, sendAIAgentChat, testAIAgentConnection, putAIAgentCredentials, deleteAIAgentCredentials])
}
