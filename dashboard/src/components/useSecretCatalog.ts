import { useEffect, useState } from 'react'

import { useApi } from '../hooks/useApi'
import type { SecretCatalogEntry } from './referenceScopeModel'

/**
 * The stored secrets a script can reference, with their plain bound values,
 * for the reference picker: the application's secrets (when the script is in
 * one) ahead of the project's, as runs resolve them. Loaded only while
 * `enabled`; a failed load leaves the catalog empty, so the picker still
 * lists the secrets the script already references.
 *
 * The catalog answers for one project and application: another scope's never
 * shows. It loads again when `refreshKey` changes (a binding the editor just
 * configured) and when the window regains focus (a field added in another
 * tab); a failed reload keeps the scope's last catalog.
 */
export function useSecretCatalog(projectId: string | undefined, applicationId: string | undefined, enabled: boolean, refreshKey = 0): SecretCatalogEntry[] | undefined {
  const api = useApi()
  const scopeKey = `${projectId || ''}:${applicationId || ''}`
  const [loaded, setLoaded] = useState<{ scopeKey: string; catalog: SecretCatalogEntry[] | undefined } | null>(null)
  const [focusGeneration, setFocusGeneration] = useState(0)
  useEffect(() => {
    if (!enabled || typeof window === 'undefined') return
    const onFocus = () => setFocusGeneration(generation => generation + 1)
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [enabled])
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
        setLoaded({ scopeKey, catalog: [...byName.values()].sort((left, right) => left.name.localeCompare(right.name)) })
      } catch {
        if (current) setLoaded(previous => previous?.scopeKey === scopeKey ? previous : { scopeKey, catalog: undefined })
      }
    })()
    return () => { current = false }
  }, [api, applicationId, enabled, projectId, scopeKey, refreshKey, focusGeneration])
  return loaded?.scopeKey === scopeKey ? loaded.catalog : undefined
}
