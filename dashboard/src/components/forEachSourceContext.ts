import { createContext, useContext } from 'react'
import type { ForEachSourceOption } from './dataWorkspaceModel'

export const ForEachSourceContext = createContext<ForEachSourceOption[]>([])

export function useForEachSources(): ForEachSourceOption[] {
  return useContext(ForEachSourceContext)
}
