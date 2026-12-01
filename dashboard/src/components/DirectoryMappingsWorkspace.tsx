import './Access.css'
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { ApiError, request } from '../hooks/apiClient'
import { useNavigationGuard, useNavigationGuardRunner, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import EntraGrantEditor from './EntraGrantEditor'
import EntraDirectorySearch from './EntraDirectorySearch'
import type { ApplicationRepository, Domain, Project } from '../types'
import type { DirectoryGrantInput, DirectoryMapping } from '../types/auth'
import { emptyEntraGrant, maxEntraGrantOperations, roleOptionsForScope } from './accessUtils'
import { confirmAction } from './ux/confirmAction'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'

const mappingPath = '/auth/directory-mappings'

function grantKey(grant: DirectoryGrantInput) {
  return JSON.stringify([grant.scope_type, grant.scope_id, grant.role])
}

function hiddenGrantMessage(count: number) {
  return `${count} ${count === 1 ? 'grant' : 'grants'} managed elsewhere`
}

export default function DirectoryMappingsWorkspace({ projects, domains, repository, allowGlobal, graphEnabled }: { projects: Project[]; domains: Domain[]; repository?: ApplicationRepository | null; allowGlobal: boolean; graphEnabled: boolean }) {
  const [items, setItems] = useState<DirectoryMapping[]>([])
  const [cursor, setCursor] = useState('')
  const [loading, setLoading] = useState(true)
  const [editing, setEditing] = useState<DirectoryMapping | 'new' | null>(null)
  const [source, setSource] = useState<DirectoryMapping['source_type']>('group')
  const [externalID, setExternalID] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [description, setDescription] = useState('')
  const [grants, setGrants] = useState<DirectoryGrantInput[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const loadGeneration = useRef(0)
  const { runGuarded } = useNavigationGuardRunner()

  const isDirty = useMemo(() => {
    if (!editing) return false
    if (editing === 'new') {
      return Boolean(
        externalID.trim()
        || displayName.trim()
        || description.trim()
        || grants.length !== 1
        || grantKey(grants[0]) !== grantKey(emptyEntraGrant),
      )
    }
    const baseGrants = editing.grants.map(grantKey).sort().join('|')
    const draftGrants = grants.map(grantKey).sort().join('|')
    return (
      displayName !== editing.display_name
      || description !== (editing.description || '')
      || draftGrants !== baseGrants
    )
  }, [description, displayName, editing, externalID, grants])

  const saveMappingRef = useRef<() => Promise<boolean>>(async () => false)
  const canSaveMapping = Boolean(
    editing
    && !(grants.length === 0 && (editing === 'new' || !editing.hidden_grant_count))
    && (editing !== 'new' || externalID.trim()),
  )
  const mappingGuard = useMemo<NavigationGuard>(() => ({
    id: 'directory-mapping-draft',
    label: 'Directory mapping draft',
    isDirty: () => isDirty,
    save: () => saveMappingRef.current(),
    discard: () => setEditing(null),
    canSave: canSaveMapping,
  }), [canSaveMapping, isDirty])
  useNavigationGuard(mappingGuard, isDirty)

  const load = useCallback(async (after = '') => {
    const generation = ++loadGeneration.current
    setLoading(true)
    try {
      const page = await request<{ items: DirectoryMapping[]; next_cursor?: string }>(mappingPath + (after ? '?cursor=' + encodeURIComponent(after) : ''))
      if (generation !== loadGeneration.current) return
      setItems(previous => after ? [...previous, ...page.items] : page.items)
      setCursor(page.next_cursor || '')
    } catch (cause) {
      if (generation === loadGeneration.current) {
        setError(cause instanceof Error ? cause.message : 'Unable to load directory mappings.')
      }
    } finally {
      if (generation === loadGeneration.current) setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
    return () => { loadGeneration.current += 1 }
  }, [load])

  const start = (mapping: DirectoryMapping | 'new') => {
    setEditing(mapping)
    setError('')
    setSource(mapping === 'new' ? 'group' : mapping.source_type)
    setExternalID(mapping === 'new' ? '' : mapping.external_id)
    setDisplayName(mapping === 'new' ? '' : mapping.display_name)
    setDescription(mapping === 'new' ? '' : mapping.description || '')
    setGrants(mapping === 'new' ? [{ ...emptyEntraGrant }] : mapping.grants)
  }

  const submitSave = async (): Promise<boolean> => {
    if (!editing || busy) return false
    setBusy(true)
    setError('')
    try {
      const desired = grants.map(({ scope_type, scope_id, role }) => ({ scope_type, scope_id: scope_id.trim(), role }))
      if (editing === 'new') {
        if (desired.length > maxEntraGrantOperations) throw new Error(`Create a mapping with at most ${maxEntraGrantOperations} grants, then add more through edits.`)
        await request<DirectoryMapping>(mappingPath, {
          method: 'POST',
          body: JSON.stringify({ source_type: source, external_id: externalID.trim(), display_name: displayName.trim(), description: description.trim(), grants: desired }),
        })
      } else {
        const old = new Set(editing.grants.map(grantKey))
        const next = new Set(desired.map(grantKey))
        const add = desired.filter(grant => !old.has(grantKey(grant)))
        const remove = editing.grants.filter(grant => !next.has(grantKey(grant))).map(grant => grant.id)
        if (add.length + remove.length > maxEntraGrantOperations) throw new Error(`Save at most ${maxEntraGrantOperations} grant changes at a time.`)
        await request<DirectoryMapping>(mappingPath + '/' + encodeURIComponent(editing.id), {
          method: 'PATCH',
          headers: { 'If-Match': `"${editing.revision}"` },
          body: JSON.stringify({
            add,
            remove,
            ...(allowGlobal && displayName.trim() !== editing.display_name ? { display_name: displayName.trim() } : {}),
            ...(allowGlobal && description.trim() !== (editing.description || '') ? { description: description.trim() } : {}),
          }),
        })
      }
      setEditing(null)
      await load()
      return true
    } catch (cause) {
      if (cause instanceof ApiError && cause.status === 412 && editing !== 'new') {
        try {
          start(await request<DirectoryMapping>(mappingPath + '/' + encodeURIComponent(editing.id)))
          setError('This mapping changed. Review the latest grants and reapply your edits.')
        } catch {
          setEditing(null)
          await load()
          setError('This mapping is no longer available. The list has been refreshed.')
        }
      } else {
        setError(cause instanceof Error ? cause.message : 'Unable to save mapping.')
      }
      return false
    } finally {
      setBusy(false)
    }
  }

  saveMappingRef.current = submitSave

  const save = async (event: FormEvent) => {
    event.preventDefault()
    await submitSave()
  }

  const remove = async (mapping: DirectoryMapping) => {
    const accepted = await confirmAction(
      `Delete directory mapping "${mapping.display_name || mapping.external_id}"? Role grants provided by this mapping will be revoked.`,
      { title: 'Delete directory mapping?', confirmLabel: 'Delete mapping', destructive: true },
    )
    if (!accepted) return
    setBusy(true)
    setError('')
    try {
      await request<void>(mappingPath + '/' + encodeURIComponent(mapping.id), { method: 'DELETE', headers: { 'If-Match': `"${mapping.revision}"` } })
      setEditing(null)
      await load()
    } catch (cause) {
      if (cause instanceof ApiError && cause.status === 412) {
        setEditing(null)
        await load()
      }
      setError(cause instanceof Error ? cause.message : 'Unable to delete mapping.')
    } finally {
      setBusy(false)
    }
  }

  const scopeName = (grant: DirectoryGrantInput) => grant.scope_type === 'global' ? 'Global'
    : projects.find(project => grant.scope_type === 'project' && project.id === grant.scope_id)?.name
      || domains.find(domain => grant.scope_type === 'domain' && domain.id === grant.scope_id)?.name
      || grant.scope_id

  return (
    <section className="access-workspace access-workspace-full" aria-label="Directory mappings">
      <article className="access-panel">
        <div className="access-panel-header">
          <h3 data-access-section-heading="directory-mappings" tabIndex={-1}>Directory mappings</h3>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => runGuarded(() => start('new'))}>Create mapping</button>
        </div>
        {error && <p role="alert">{error}</p>}
        {editing && (
          <form onSubmit={event => { void save(event) }}>
            <fieldset className="access-form-grid" disabled={busy}>
              <legend>{editing === 'new' ? 'Create mapping' : 'Edit mapping'}</legend>
              <label>Source <select value={source} disabled={editing !== 'new'} onChange={event => setSource(event.target.value as DirectoryMapping['source_type'])}>
                <option value="group">Entra security group</option><option value="app_role">Entra app role</option>
              </select></label>
              {editing === 'new' && source === 'group' && graphEnabled && <EntraDirectorySearch kind="groups" onSelect={item => {
                setExternalID(item.id)
                setDisplayName(item.display_name)
              }} />}
              <label>{source === 'group' ? 'Group object ID' : 'App role value'}
                <input required value={externalID} readOnly={editing !== 'new'} onChange={event => setExternalID(event.target.value)} />
              </label>
              {(editing === 'new' || allowGlobal) && <>
                <label>Display name <input value={displayName} onChange={event => setDisplayName(event.target.value)} /></label>
                <label>Description <textarea value={description} onChange={event => setDescription(event.target.value)} /></label>
              </>}
              {editing !== 'new' && Boolean(editing.hidden_grant_count) && <p>{hiddenGrantMessage(editing.hidden_grant_count || 0)}</p>}
              <EntraGrantEditor grants={grants} onChange={setGrants} projects={projects} domains={domains} repository={repository} allowGlobal={allowGlobal} limitRows={editing === 'new'} />
              <div className="access-account-actions">
                <button type="button" className="btn btn-secondary" onClick={() => setEditing(null)}>Cancel</button>
                <button type="submit" className="btn btn-primary" disabled={grants.length === 0 && (editing === 'new' || !editing.hidden_grant_count)}>{editing === 'new' ? 'Create' : 'Save'}</button>
              </div>
            </fieldset>
          </form>
        )}
        {loading && <LoadingState inline what="directory mappings" />}
        {!loading && !error && items.length === 0 && <EmptyState title="No directory mappings yet." />}
        {items.map(mapping => (
          <div key={mapping.id} className="access-panel-header">
            <div>
              <strong>{mapping.display_name || mapping.external_id}</strong>
              <p>{mapping.source_type === 'group' ? 'Entra security group' : 'Entra app role'}</p>
              <ul>{mapping.grants.map(grant => <li key={grant.id}>{scopeName(grant)} · {roleOptionsForScope(grant.scope_type).find(role => role.id === grant.role)?.label || grant.role}</li>)}</ul>
              {Boolean(mapping.hidden_grant_count) && <p>{hiddenGrantMessage(mapping.hidden_grant_count || 0)}</p>}
            </div>
            <button type="button" className="btn btn-secondary" disabled={busy} onClick={() => runGuarded(() => start(mapping))}>Edit</button>
            {!mapping.hidden_grant_count && <button type="button" className="btn btn-danger-outline" disabled={busy} onClick={() => { void remove(mapping) }}>Delete mapping</button>}
          </div>
        ))}
        {cursor && <button type="button" className="btn btn-secondary" disabled={loading || busy} onClick={() => { void load(cursor) }}>Load more mappings</button>}
      </article>
    </section>
  )
}
