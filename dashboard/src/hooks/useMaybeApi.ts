import { useApi } from './useApi'
import type { ApiServices } from './ApiProvider'

/**
 * Reads unified API services when rendered inside `<ApiProvider>` or a test
 * mocking `useApi`, returning `null` in providerless domain-hook tests.
 */
export function useMaybeApi(): Partial<ApiServices> | null {
  try {
    return useApi()
  } catch {
    return null
  }
}
