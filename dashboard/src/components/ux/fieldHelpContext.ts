import { createContext } from 'react'

/**
 * Set to true by ScriptEditor workspaces whose inline field guidance lives in the
 * right-rail Help tab instead of cluttered inline "?" triggers. Modals reset it to false.
 */
export const SuppressWorkspaceFieldHelpContext = createContext(false)
