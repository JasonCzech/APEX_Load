import { useEffect, useState } from 'react'

import { useApi } from '../hooks/useApi'
import type { SecretCatalogEntry } from './referenceScopeModel'

/**
 * The stored secrets a script can reference, with their plain bound values,
 * for the reference picker: the application's secrets (when the script is in
 * one) ahead of the project's, as runs resolve them. Loaded only while
 * `enabled`; a failed load leaves the catalog empty, so the picker still
 * lists the secrets the script already references.
 */
export function useSecretCatalog(projectId: string | undefined, applicationId: string | undefined, enabled: boolean): SecretCatalogEntry[] | undefined {
  const api = useApi()
  const [catalog, setCatalog] = useState<SecretCatalogEntry[] | undefined>(undefined)
  useEffect(() => {
    if (!enabled || !projectId) return
    let current = true
    void (async () => {
      try {
        const [projectSecrets, applicationSecrets] = await Promise.all([
          api.listProjectSecrets(projectId),
          applicationId ? api.listApplicationSecrets(applicationId) : Promise.resolve(null),
        ])
        if (!current) return
        const byName = new Map<string, SecretCatalogEntry>()
        for (const secret of projectSecrets.secrets || []) byName.set(secret.name, { name: secret.name, boundValues: secret.bound_values })
        // An application secret replaces the project secret of that name, bound values included.
        for (const secret of applicationSecrets?.secrets || []) byName.set(secret.name, { name: secret.name, boundValues: secret.bound_values })
        setCatalog([...byName.values()].sort((left, right) => left.name.localeCompare(right.name)))
      } catch {
        if (current) setCatalog(undefined)
      }
    })()
    return () => { current = false }
  }, [api, applicationId, enabled, projectId])
  return catalog
}
