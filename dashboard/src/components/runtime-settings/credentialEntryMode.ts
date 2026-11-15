import { createContext, useContext } from 'react'
import { isProjectSecretReference } from './protocolCredentialLeaves'
import { REDACTED_SECRET } from './scenarioOverrideValues'

/**
 * A mount whose credentials must be {{secret.NAME}} references (an execution
 * plan entry: plans store runtime overrides as written, decision 8). Its
 * credential fields are visible text with a reference placeholder, and a
 * typed value is flagged beside the field before Apply.
 */
export const CredentialReferencesOnlyContext = createContext(false)

export function useCredentialReferencesOnly(): boolean {
  return useContext(CredentialReferencesOnlyContext)
}

/** The placeholder of a credential field that takes only a reference. */
export const SECRET_REFERENCE_PLACEHOLDER = '{{secret.NAME}}'

/** Why a reference-only credential field refuses its value. */
export const SECRET_REFERENCE_REQUIRED = 'Use a {{secret.NAME}} reference to a project secret. Execution plans store overrides as written, so typed credentials are not accepted.'

/** Whether a credential value is shown as text: one {{secret.NAME}} reference names a secret, it is not one. */
export function credentialShownAsText(value: unknown, referencesOnly: boolean): boolean {
  return referencesOnly || (typeof value === 'string' && isProjectSecretReference(value))
}

/** The reference-rule issue of a value typed into a reference-only credential field. */
export function referenceOnlyIssue(value: string | undefined, referencesOnly: boolean): string | undefined {
  if (!referencesOnly || !value || !value.trim() || value === REDACTED_SECRET) return undefined
  return isProjectSecretReference(value) ? undefined : SECRET_REFERENCE_REQUIRED
}
