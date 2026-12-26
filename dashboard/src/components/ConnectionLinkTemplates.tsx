import { useEffect, useId, useMemo, useRef, useState } from 'react'

import { request } from '../hooks/apiClient'
import { useNavigationGuard } from '../hooks/NavigationGuardProvider'
import { getErrorMessage } from '../utils/errorUtils'

const EMPTY = { ui_url: '', trace_template: '', window_template: '', entity_template: '' }
type Templates = typeof EMPTY

// ConnectionLinks is a connection's saved templates and those in effect (Go
// ConnectionLinksResponse).
interface ConnectionLinks {
  revision: number
  settings: Partial<Templates>
  effective_trace_template?: string
  effective_window_template?: string
  // problem says why a template no longer fits the connection.
  problem?: string
}

const FIELDS: { key: Exclude<keyof Templates, 'ui_url'>; label: string; help: string }[] = [
  { key: 'trace_template', label: 'Trace link', help: 'Opens one trace. Use {trace_id}, and {from_utc} and {to_utc} for the time around it.' },
  { key: 'window_template', label: 'Time window link', help: 'Opens a part of a run. Use {from_utc} and {to_utc} only.' },
  { key: 'entity_template', label: 'Entity link (optional)', help: 'Opens one monitored entity from a hypothesis\'s next steps. Use {entity_id}, and {from_utc} and {to_utc} if the page takes a time. Without one there are no entity links.' },
]

const LABELS: Record<keyof Templates, string> = { ui_url: 'Kibana URL for links', trace_template: 'Trace link', window_template: 'Time window link', entity_template: 'Entity link' }

// blamed is the field a message of the controller names first, and the message in
// the form's words.
function blamed(message: string): { field?: keyof Templates; text: string } {
  const [, name, rest] = /^(ui_url|trace_template|window_template|entity_template)\b:?\s*([\s\S]*)$/.exec(message) || []
  return name ? { field: name as keyof Templates, text: `${LABELS[name as keyof Templates]}: ${rest}` } : { text: message }
}

const linksPath = (projectId: string, kind: string, connectionId: string) => `/projects/${encodeURIComponent(projectId)}/monitoring/connection-links/${kind}/${encodeURIComponent(connectionId)}`

// ConnectionLinkTemplates edits how reports open a connection's product: a
// trace, a time window and a monitored entity. The controller checks each
// template against the connection's hosts and refuses a save over another
// person's.
export default function ConnectionLinkTemplates({ projectId, kind, connectionId, name, revision }: { projectId: string; kind: 'dynatrace' | 'elk'; connectionId: string; name: string; revision?: number }) {
  const [open, setOpen] = useState(false)
  // Closing hides the form and keeps what was typed in it.
  const [opened, setOpened] = useState(false)
  // faulty says that at least one saved template no longer fits the connection, so that its card
  // tells it without being opened. The form says so once it has read them.
  const [faulty, setFaulty] = useState(false)
  const path = linksPath(projectId, kind, connectionId)
  const openNow = useRef(open)
  openNow.current = open
  useEffect(() => {
    if (openNow.current) return
    const controller = new AbortController()
    request<ConnectionLinks>(path, { signal: controller.signal })
      .then(read => { if (!controller.signal.aborted && !openNow.current) setFaulty(Boolean(read.problem)) })
      .catch(() => { /* opening the form reads them again, and says why it cannot */ })
    return () => controller.abort()
  }, [path, revision])
  return <details open={open} onToggle={event => {
    setOpen(event.currentTarget.open)
    if (event.currentTarget.open) setOpened(true)
  }}>
    <summary>Link templates<span className="sr-only"> of {name}</span>{faulty && <>: <strong>some no longer fit the connection</strong></>}</summary>
    {faulty && !open && <p className="form-error" role="note">Reports lack the links of those templates until they are fixed.</p>}
    {opened && <LinkTemplatesForm key={`${projectId}/${kind}/${connectionId}`} projectId={projectId} kind={kind} connectionId={connectionId} name={name} open={open} revision={revision} onRead={read => setFaulty(Boolean(read.problem))} />}
  </details>
}

// LinkTemplatesForm reads the templates each time it is opened, and when the
// connection's revision changes, whose hosts the default templates are of.
function LinkTemplatesForm({ projectId, kind, connectionId, name, open, revision, onRead }: { projectId: string; kind: 'dynatrace' | 'elk'; connectionId: string; name: string; open: boolean; revision?: number; onRead: (read: ConnectionLinks) => void }) {
  const path = linksPath(projectId, kind, connectionId)
  const [links, setLinks] = useState<ConnectionLinks | null>(null)
  const [draft, setDraft] = useState<Templates>(EMPTY)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // outdated says that what is shown is not what is saved, or that nothing could
  // be read: loading again, which drops what was typed, is the way on.
  const [outdated, setOutdated] = useState(false)
  // wrong is the field the error is about.
  const [wrong, setWrong] = useState<keyof Templates | undefined>()
  const id = useId()
  const formRef = useRef<HTMLDivElement>(null)
  const [notice, setNotice] = useState('')
  const [reload, setReload] = useState(0)
  const reading = useRef<AbortController | null>(null)
  // loaded is the last reload that was answered: one that closing the section or
  // a new revision interrupted is made again.
  const loaded = useRef(0)

  const tell = useRef(onRead)
  tell.current = onRead
  const show = (read: ConnectionLinks) => {
    setLinks(read)
    tell.current(read)
    setDraft({ ...EMPTY, ...read.settings })
  }
  useEffect(() => {
    // What was typed is kept, at the revision it was typed over: only loading
    // again drops it.
    if (!open || now.current.dirty && reload === loaded.current) return
    const drop = reload !== loaded.current
    const controller = new AbortController()
    reading.current = controller
    setError('')
    setNotice('')
    setOutdated(false)
    request<ConnectionLinks>(path, { signal: controller.signal })
      .then(read => {
        if (controller.signal.aborted) return
        loaded.current = reload
        if (drop || !now.current.dirty) show(read)
      })
      .catch(err => {
        if (controller.signal.aborted) return
        loaded.current = reload
        if (!drop && now.current.dirty) return
        setError(getErrorMessage(err, 'Unable to load the link templates'))
        setOutdated(true)
      })
    return () => controller.abort()
  }, [path, reload, open, revision])

  const saved: Templates = { ...EMPTY, ...links?.settings }
  const dirty = Boolean(links) && (Object.keys(EMPTY) as (keyof Templates)[]).some(key => draft[key].trim() !== saved[key])
  const save = async () => {
    if (!links || busy) return false
    // What is still being read is older than what this saves, and is not to be
    // read again over what is typed next.
    reading.current?.abort()
    loaded.current = reload
    setBusy(true)
    setError('')
    setWrong(undefined)
    setOutdated(false)
    setNotice('')
    try {
      show(await request<ConnectionLinks>(path, { method: 'PUT', body: JSON.stringify({ revision: links.revision, ...(Object.fromEntries(Object.entries(draft).map(([key, value]) => [key, value.trim()]))) }) }))
      setNotice('Link templates saved. Reports use them at once.')
      return true
    } catch (err) {
      // The controller answers 409 to every save it could not store: another
      // person's change is told from the rest by the revision there is now.
      const changed = (err as { status?: number })?.status === 409 &&
        await request<ConnectionLinks>(path).then(now => now.revision !== links.revision, () => false)
      setOutdated(changed)
      const refusal = blamed(getErrorMessage(err, 'Unable to save the link templates'))
      setWrong(changed ? undefined : refusal.field)
      setError(changed
        ? 'The link templates changed since they were loaded, so yours were not saved. Load them again and repeat your change.'
        : refusal.text)
      return false
    } finally {
      setBusy(false)
    }
  }

  // The field at fault takes the focus once it can.
  useEffect(() => {
    if (wrong && !busy) formRef.current?.querySelector<HTMLInputElement>(`[name="${wrong}"]`)?.focus()
  }, [busy, wrong])

  const now = useRef({ dirty, save, discard: () => setDraft(saved) })
  now.current = { dirty, save, discard: () => setDraft(saved) }
  const guard = useMemo(() => ({
    id: `connection-links-${kind}-${connectionId}`,
    label: `link templates of ${name}`,
    isDirty: () => now.current.dirty,
    save: () => now.current.save(),
    discard: () => now.current.discard(),
  }), [connectionId, kind, name])
  useNavigationGuard(guard, dirty)

  const effective = { trace_template: links?.effective_trace_template, window_template: links?.effective_window_template, entity_template: undefined }
  const change = (key: keyof Templates, value: string) => {
    setNotice('')
    if (key === wrong) setWrong(undefined)
    setDraft(current => ({ ...current, [key]: value }))
  }
  const problem = links?.problem && !error ? blamed(links.problem) : null
  const faulty = wrong || problem?.field
  const fault = (key: keyof Templates) => ({ name: key, ...(faulty === key ? { 'aria-invalid': true, 'aria-describedby': wrong ? `${id}-error` : `${id}-problem` } : {}) })
  return <div ref={formRef} role="group" aria-label={`Link templates of ${name}`}>
    {error && <p id={`${id}-error`} className="form-error" role="alert">{error}</p>}
    {error && outdated && <button type="button" className="btn btn-secondary btn-sm" disabled={busy} onClick={() => setReload(value => value + 1)}>Load again</button>}
    {problem && <p id={`${id}-problem`} className="form-error" role="note">A template no longer fits the connection, so reports lack its links until it is fixed. {problem.text}</p>}
    {notice && <p role="status">{notice}</p>}
    {!links && !error && <p role="status">Loading the link templates…</p>}
    {links && <>
      <p>Each is an HTTPS address on one of the connection's own hosts{kind === 'elk' ? ' or on Kibana\'s' : ''}, with the values to fill in.</p>
      <div className="capture-form-grid">
        {kind === 'elk' && <label><span>Kibana URL for links</span><input type="url" {...fault('ui_url')} value={draft.ui_url} placeholder="https://kibana.example.com" disabled={busy} onChange={event => change('ui_url', event.target.value)} /><small>With it, trace and time window links open Discover unless a template says otherwise.</small></label>}
        {FIELDS.map(field => <label key={field.key}><span>{field.label}</span><input type="text" {...fault(field.key)} autoComplete="off" spellCheck={false} maxLength={2048} value={draft[field.key]} placeholder={effective[field.key] || ''} disabled={busy} onChange={event => change(field.key, event.target.value)} /><small>{field.help}{!saved[field.key] && effective[field.key] ? ' The one shown is used while this is empty.' : ''}</small></label>)}
      </div>
      <button type="button" className="btn btn-primary btn-sm" disabled={busy || !dirty} onClick={() => void save()}>{busy ? 'Saving…' : 'Save link templates'}</button>
    </>}
  </div>
}
