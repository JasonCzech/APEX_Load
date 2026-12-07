import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'

import './parityPanels.css'
import './recordingSharedControls.css'
import './RecordingProfilesCard.css'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import { useModalDialog } from '../hooks/useModalDialog'
import { useApi } from '../hooks/useApi'
import { dialogBackdropProps } from './dialogBackdropProps'
import PageViewToggle from './PageViewToggle'
import DialogLayer from './ux/DialogLayer'
import { confirmAction } from './ux/confirmAction'
import RecordingHelpPopover, { type RecordingHelpFieldId } from './RecordingHelpPopover'
import type {
  CorrelationRuleInfo,
  RecordingProfile,
  RecordingProfileCorrelation,
  RecordingProfileUserRule,
} from '../types/recordingProfiles'

// RecordingProfilesCard picks the project recording profile a recording
// applies and edits the project's profiles, grouped the way VuGen groups its
// Recording Options (General, Code generation, HTTP properties, Recording
// filters, Correlations). The server validates and stores them.

type Props = {
  projectId?: string
  selectedId: string
  onSelect: (id: string, profile?: RecordingProfile) => void
  disabled?: boolean
  canManage?: boolean
  showProfileList?: boolean
  hidden?: boolean
  onSelectHelpField?: (fieldId: RecordingHelpFieldId) => void
}

function summarizeProfile(profile: RecordingProfile): string {
  const parts: string[] = []
  if (profile.http_script_level === 'html') parts.push('HTML + embedded resources')
  else if (profile.http_script_level === 'url') parts.push('URL requests only')
  if (profile.include_hosts?.length) {
    parts.push(`${profile.include_hosts.length} included ${profile.include_hosts.length === 1 ? 'host' : 'hosts'}`)
  }
  if (profile.exclude_hosts?.length) {
    parts.push(`${profile.exclude_hosts.length} excluded ${profile.exclude_hosts.length === 1 ? 'host' : 'hosts'}`)
  }
  if (profile.correlation?.disabled) parts.push('correlation: off')
  else if (profile.correlation?.user_rules?.length) parts.push(`${profile.correlation.user_rules.length} project correlation rules`)
  return parts.length > 0 ? parts.join(' · ') : 'Custom recording options active for recordings using this profile.'
}

const RULE_FAMILIES = ['json', 'html', 'xml', 'header', 'cookie', 'form', 'messaging']

function splitList(text: string): string[] | undefined {
  const list = text.split(/[,\n]/).map(entry => entry.trim()).filter(Boolean)
  return list.length > 0 ? list : undefined
}

function optionalNumber(text: string): number | undefined {
  if (text.trim() === '') return undefined
  const value = Number(text)
  return Number.isFinite(value) ? Math.trunc(value) : undefined
}

function newProfileID(profiles: RecordingProfile[]): string {
  for (let n = profiles.length + 1; ; n++) {
    const id = `profile-${n}`
    if (!profiles.some(profile => profile.id.toLowerCase() === id)) return id
  }
}

// ListInput edits a string list as comma-separated text; it keeps the text
// the user typed and reports the parsed list.
function ListInput({ label, value, onChange, placeholder, disabled }: {
  label: string
  value?: string[]
  onChange: (list: string[] | undefined) => void
  placeholder?: string
  disabled?: boolean
}) {
  const [text, setText] = useState((value || []).join(', '))
  return (
    <label className="rec-profile-field">
      <span className="rec-label">{label}</span>
      <input
        className="rec-input"
        aria-label={label}
        value={text}
        disabled={disabled}
        placeholder={placeholder}
        onChange={event => {
          setText(event.target.value)
          onChange(splitList(event.target.value))
        }}
      />
    </label>
  )
}

function NumberInput({ label, value, onChange, placeholder, disabled }: {
  label: string
  value?: number
  onChange: (value: number | undefined) => void
  placeholder?: string
  disabled?: boolean
}) {
  return (
    <label className="rec-profile-field">
      <span className="rec-label">{label}</span>
      <input
        className="rec-input"
        aria-label={label}
        type="number"
        min={0}
        value={value ?? ''}
        disabled={disabled}
        placeholder={placeholder}
        onChange={event => onChange(optionalNumber(event.target.value))}
      />
    </label>
  )
}

function UserRulesEditor({ rules, onChange, disabled }: {
  rules: RecordingProfileUserRule[]
  onChange: (rules: RecordingProfileUserRule[]) => void
  disabled?: boolean
}) {
  const idPrefix = useId()
  const update = (index: number, patch: Partial<RecordingProfileUserRule>) =>
    onChange(rules.map((rule, i) => (i === index ? { ...rule, ...patch } : rule)))
  return (
    <div className="rec-profile-rules" data-testid="recording-profile-user-rules">
      {rules.length === 0 && <p className="rec-hint">No project rules. Automatic detection still runs unless it is turned off above.</p>}
      {rules.map((rule, index) => {
        const nameId = `${idPrefix}-rule-${index}-name`
        const typeId = `${idPrefix}-rule-${index}-type`
        const regexId = `${idPrefix}-rule-${index}-regex`
        const leftId = `${idPrefix}-rule-${index}-left`
        const rightId = `${idPrefix}-rule-${index}-right`
        const hostsId = `${idPrefix}-rule-${index}-hosts`
        const enabledId = `${idPrefix}-rule-${index}-enabled`
        return (
          <div key={`${index}-${rules.length}`} className="rec-profile-rule">
            <div className="rec-profile-field">
              <label className="rec-label" htmlFor={nameId}>Parameter name</label>
              <input id={nameId} className="rec-input" aria-label={`Rule ${index + 1} parameter name`} value={rule.name} disabled={disabled} placeholder="ParameterName" onChange={event => update(index, { name: event.target.value })} />
            </div>
            <div className="rec-profile-field">
              <label className="rec-label" htmlFor={typeId}>Match type</label>
              <select id={typeId} className="rec-input" aria-label={`Rule ${index + 1} match type`} value={rule.type} disabled={disabled} onChange={event => update(index, { type: event.target.value === 'regex' ? 'regex' : 'boundary' })}>
                <option value="boundary">Boundaries</option>
                <option value="regex">Regular expression</option>
              </select>
            </div>
            {rule.type === 'regex' ? (
              <div className="rec-profile-field">
                <label className="rec-label" htmlFor={regexId}>Regex</label>
                <input id={regexId} className="rec-input rec-profile-rule-wide" aria-label={`Rule ${index + 1} regex`} value={rule.regex || ''} disabled={disabled} placeholder="id=(\d+)" onChange={event => update(index, { regex: event.target.value })} />
              </div>
            ) : (
              <>
                <div className="rec-profile-field">
                  <label className="rec-label" htmlFor={leftId}>Left boundary</label>
                  <input id={leftId} className="rec-input" aria-label={`Rule ${index + 1} left boundary`} value={rule.left || ''} disabled={disabled} placeholder="Left boundary" onChange={event => update(index, { left: event.target.value })} />
                </div>
                <div className="rec-profile-field">
                  <label className="rec-label" htmlFor={rightId}>Right boundary</label>
                  <input id={rightId} className="rec-input" aria-label={`Rule ${index + 1} right boundary`} value={rule.right || ''} disabled={disabled} placeholder="Right boundary" onChange={event => update(index, { right: event.target.value })} />
                </div>
              </>
            )}
            <div className="rec-profile-field">
              <label className="rec-label" htmlFor={hostsId}>Hosts</label>
              <input id={hostsId} className="rec-input" aria-label={`Rule ${index + 1} hosts`} defaultValue={(rule.hosts || []).join(', ')} disabled={disabled} placeholder="Hosts (all)" onChange={event => update(index, { hosts: splitList(event.target.value) })} />
            </div>
            <label className="rec-checkbox-row" htmlFor={enabledId}>
              <input id={enabledId} type="checkbox" aria-label={`Rule ${index + 1} enabled`} checked={!rule.disabled} disabled={disabled} onChange={event => update(index, { disabled: !event.target.checked || undefined })} />
              <span>Enabled</span>
            </label>
            <button type="button" className="btn btn-sm btn-secondary" aria-label={`Remove rule ${index + 1}`} disabled={disabled} onClick={() => onChange(rules.filter((_, i) => i !== index))}>Remove</button>
          </div>
        )
      })}
      <button type="button" className="btn btn-sm btn-secondary" disabled={disabled} onClick={() => onChange([...rules, { name: '', type: 'boundary' }])}>Add rule</button>
    </div>
  )
}

// pkg/recordingprofile Profile.ExcludedAuraDescriptors: Aura sub-action
// descriptors or Apex classname.method targets (case-insensitive substring)
// whose /aura POST batches a HAR import omits when every sub-action matches.
type EditableRecordingProfile = RecordingProfile & { excluded_aura_descriptors?: string[] }

function ProfileEditor({ profile, rules, onChange, disabled, onSelectHelpField }: {
  profile: EditableRecordingProfile
  rules: CorrelationRuleInfo[]
  onChange: (profile: EditableRecordingProfile) => void
  disabled?: boolean
  onSelectHelpField?: (fieldId: RecordingHelpFieldId) => void
}) {
  const httpLevelId = useId()
  const resourceModeId = useId()
  const set = (patch: Partial<EditableRecordingProfile>) => onChange({ ...profile, ...patch })
  const correlation = profile.correlation || {}
  const setCorrelation = (patch: Partial<RecordingProfileCorrelation>) => set({ correlation: { ...correlation, ...patch } })
  const disabledRules = new Set((correlation.disabled_rules || []).map(rule => rule.toLowerCase()))
  const toggleRule = (id: string, on: boolean) => {
    const next = new Set(disabledRules)
    if (on) next.delete(id)
    else next.add(id)
    setCorrelation({ disabled_rules: next.size > 0 ? [...next] : undefined })
  }
  return (
    <div className="rec-profile-editor" data-testid="recording-profile-editor">
      <fieldset className="rec-profile-group">
        <legend>General</legend>
        <label className="rec-profile-field">
          <span className="rec-label">Profile name</span>
          <input className="rec-input" aria-label="Profile name" value={profile.name} disabled={disabled} onChange={event => set({ name: event.target.value })} />
        </label>
        <label className="rec-profile-field">
          <span className="rec-label">Description</span>
          <input className="rec-input" aria-label="Profile description" value={profile.description || ''} disabled={disabled} onChange={event => set({ description: event.target.value || undefined })} />
        </label>
        <div className="rec-profile-field">
          <div className="rec-field-with-help">
            <label className="rec-label" htmlFor={httpLevelId}>HTTP script level</label>
            <RecordingHelpPopover fieldId="http_script_level" onSelectHelpField={onSelectHelpField} />
          </div>
          <select id={httpLevelId} className="rec-input" aria-label="Profile HTTP script level" value={profile.http_script_level || ''} disabled={disabled} onChange={event => set({ http_script_level: (event.target.value || undefined) as RecordingProfile['http_script_level'] })}>
            <option value="">Recorder default (URL-based)</option>
            <option value="url">URL-based</option>
            <option value="html">HTML-based</option>
          </select>
        </div>
        <div className="rec-profile-field">
          <div className="rec-field-with-help">
            <label className="rec-label" htmlFor={resourceModeId}>Non-HTML resources</label>
            <RecordingHelpPopover fieldId="resource_mode" onSelectHelpField={onSelectHelpField} />
          </div>
          <select id={resourceModeId} className="rec-input" aria-label="Profile non-HTML resources" value={profile.resource_mode || ''} disabled={disabled} onChange={event => set({ resource_mode: (event.target.value || undefined) as RecordingProfile['resource_mode'] })}>
            <option value="">Recorder default (downloaded at replay)</option>
            <option value="runtime">Downloaded at replay (not recorded)</option>
            <option value="in_step">In the page step (EXTRARES)</option>
            <option value="separate">Separate steps</option>
          </select>
        </div>
        <NumberInput label="Think-time threshold (ms)" value={profile.think_time_threshold_ms} placeholder="500" disabled={disabled} onChange={value => set({ think_time_threshold_ms: value })} />
      </fieldset>

      <fieldset className="rec-profile-group">
        <legend>Code generation</legend>
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={profile.page_title_checks !== false} disabled={disabled} onChange={event => set({ page_title_checks: event.target.checked ? undefined : false })} />
          <span>Add page title checks</span>
        </label>
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={profile.async_scan !== false} disabled={disabled} onChange={event => set({ async_scan: event.target.checked ? undefined : false })} />
          <span>Scan for asynchronous traffic (polling, long-polling, push)</span>
        </label>
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={profile.background_requests?.length !== 0} disabled={disabled} onChange={event => set({ background_requests: event.target.checked ? undefined : [] })} />
          <span>Send app logging and analytics calls as background requests, outside transaction times</span>
        </label>
        {profile.background_requests?.length !== 0 && (
          <ListInput key={`${profile.id}-background`} label="Background request paths" value={profile.background_requests} placeholder="Defaults: connect/proxy/app-analytics-logging, nebulaLogger, analyticsEvent" disabled={disabled} onChange={list => set({ background_requests: list })} />
        )}
      </fieldset>

      <fieldset className="rec-profile-group">
        <legend>HTTP properties: headers</legend>
        <ListInput key={`${profile.id}-record`} label="Always record headers" value={profile.record_headers} placeholder="User-Agent, Accept-Language" disabled={disabled} onChange={list => set({ record_headers: list })} />
        <ListInput key={`${profile.id}-drop`} label="Never record headers" value={profile.drop_headers} placeholder="X-Debug-Token" disabled={disabled} onChange={list => set({ drop_headers: list })} />
      </fieldset>

      <fieldset className="rec-profile-group">
        <legend>Recording filters</legend>
        <ListInput key={`${profile.id}-include`} label="Record only hosts" value={profile.include_hosts} placeholder="*.example.com" disabled={disabled} onChange={list => set({ include_hosts: list })} />
        <ListInput key={`${profile.id}-exclude`} label="Exclude hosts" value={profile.exclude_hosts} placeholder="analytics.example.com" disabled={disabled} onChange={list => set({ exclude_hosts: list })} />
        <ListInput key={`${profile.id}-types`} label="Exclude content types" value={profile.exclude_content_types} placeholder="image/*, font/woff2" disabled={disabled} onChange={list => set({ exclude_content_types: list })} />
        <ListInput key={`${profile.id}-aura`} label="Exclude Aura actions" value={profile.excluded_aura_descriptors} placeholder="ComponentLogger.saveComponentLogEntries" disabled={disabled} onChange={list => set({ excluded_aura_descriptors: list })} />
        <NumberInput label="Body capture limit (bytes)" value={profile.body_capture_limit_bytes} placeholder="Recorder default" disabled={disabled} onChange={value => set({ body_capture_limit_bytes: value })} />
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={profile.capture_cookies === true} disabled={disabled} onChange={event => set({ capture_cookies: event.target.checked ? true : undefined })} />
          <span>Record Cookie headers (replay's cookie jar sends them otherwise)</span>
        </label>
        <div className="rec-field-with-help">
          <label className="rec-checkbox-row">
            <input type="checkbox" checked={profile.scrub_sensitive === true} disabled={disabled} onChange={event => set({ scrub_sensitive: event.target.checked ? true : undefined })} />
            <span>Scrub sensitive credentials and headers in recorded script</span>
          </label>
          <RecordingHelpPopover fieldId="scrub_sensitive" onSelectHelpField={onSelectHelpField} />
        </div>
      </fieldset>

      <fieldset className="rec-profile-group">
        <legend>Correlations: configuration</legend>
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={!correlation.disabled} disabled={disabled} onChange={event => setCorrelation({ disabled: event.target.checked ? undefined : true })} />
          <span>Detect correlations automatically</span>
        </label>
        <div className="rec-profile-families" role="group" aria-label="Automatic rule families">
          {RULE_FAMILIES.map(family => (
            <label key={family} className="rec-checkbox-row">
              <input type="checkbox" checked={!disabledRules.has(family)} disabled={disabled || correlation.disabled} onChange={event => toggleRule(family, event.target.checked)} />
              <span>{family}</span>
            </label>
          ))}
        </div>
        {rules.length > 0 && (
          <details className="rec-profile-rule-catalog">
            <summary>Individual automatic rules ({rules.length})</summary>
            {rules.map(rule => (
              <label key={rule.id} className="rec-checkbox-row" title={rule.description}>
                <input type="checkbox" checked={!disabledRules.has(rule.id.toLowerCase()) && !disabledRules.has(rule.family)} disabled={disabled || correlation.disabled || disabledRules.has(rule.family)} onChange={event => toggleRule(rule.id.toLowerCase(), event.target.checked)} />
                <span>{rule.title} <span className="rec-hint">({rule.family})</span></span>
              </label>
            ))}
          </details>
        )}
        <ListInput key={`${profile.id}-values`} label="Never correlate values" value={correlation.excluded_values} disabled={disabled} onChange={list => setCorrelation({ excluded_values: list })} />
        <ListInput key={`${profile.id}-ctypes`} label="Skip response content types" value={correlation.excluded_content_types} placeholder="text/css" disabled={disabled} onChange={list => setCorrelation({ excluded_content_types: list })} />
        <NumberInput label="Minimum value length" value={correlation.min_value_length} placeholder="4" disabled={disabled} onChange={value => setCorrelation({ min_value_length: value })} />
        <NumberInput label="Maximum value length" value={correlation.max_value_length} placeholder="400" disabled={disabled} onChange={value => setCorrelation({ max_value_length: value })} />
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={!!correlation.case_insensitive} disabled={disabled} onChange={event => setCorrelation({ case_insensitive: event.target.checked || undefined })} />
          <span>Match rule boundaries without regard to case</span>
        </label>
        <label className="rec-checkbox-row">
          <input type="checkbox" checked={!!correlation.prefer_regex} disabled={disabled} onChange={event => setCorrelation({ prefer_regex: event.target.checked || undefined })} />
          <span>Generate regular expressions instead of boundaries</span>
        </label>
      </fieldset>

      <fieldset className="rec-profile-group">
        <legend>Correlations: project rules</legend>
        <UserRulesEditor key={profile.id} rules={correlation.user_rules || []} disabled={disabled} onChange={next => setCorrelation({ user_rules: next.length > 0 ? next : undefined })} />
      </fieldset>
    </div>
  )
}

export default function RecordingProfilesCard({ projectId, selectedId, onSelect, disabled, canManage = true, showProfileList = false, hidden = false, onSelectHelpField }: Props) {
  const api = useApi()
  const modalRef = useRef<HTMLDivElement>(null)
  const modalTitleId = useId()
  const [profiles, setProfiles] = useState<RecordingProfile[]>([])
  const [loadedProjectId, setLoadedProjectId] = useState('')
  const [rules, setRules] = useState<CorrelationRuleInfo[]>([])
  const [updatedAt, setUpdatedAt] = useState('')
  const [draft, setDraft] = useState<RecordingProfile[] | null>(null)
  const [editingId, setEditingId] = useState('')
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const clearedSelectedIdRef = useRef('')
  const mountedRef = useRef(true)
  const activeProjectIdRef = useRef(projectId)
  activeProjectIdRef.current = projectId
  const selectedIdRef = useRef(selectedId)
  selectedIdRef.current = selectedId
  const profilesRef = useRef(profiles)
  profilesRef.current = profiles
  const onSelectRef = useRef(onSelect)
  onSelectRef.current = onSelect
  const discardGenerationRef = useRef(0)
  const savingRef = useRef(saving)
  const saveInFlightRef = useRef<Promise<boolean> | null>(null)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    discardGenerationRef.current += 1
    savingRef.current = false
    saveInFlightRef.current = null
    setProfiles([])
    setLoadedProjectId('')
    setUpdatedAt('')
    setDraft(null)
    setError('')
    setSaving(false)
    if (!projectId) return
    let current = true
    api.getRecordingProfiles(projectId).then(
      response => {
        if (!current) return
        setProfiles(response.profiles || [])
        setRules(response.rules || [])
        setUpdatedAt(response.updated_at || '')
        setLoadedProjectId(projectId)
      },
      (failure: Error) => {
        if (current) setError(failure.message)
      },
    )
    return () => {
      current = false
    }
  }, [api, projectId])

  // Clear a non-empty selection only once the project's profiles have loaded
  // (or been saved) and no longer include it — never re-fire onSelect on list
  // refreshes when an unchanged selected profile still exists.
  useEffect(() => {
    if (!selectedId) {
      clearedSelectedIdRef.current = ''
      return
    }
    if (!projectId || loadedProjectId !== projectId) return
    if (profiles.some(profile => profile.id === selectedId)) {
      clearedSelectedIdRef.current = ''
      return
    }
    if (clearedSelectedIdRef.current === selectedId) return
    clearedSelectedIdRef.current = selectedId
    onSelect('', undefined)
  }, [loadedProjectId, onSelect, profiles, projectId, selectedId])

  const loaded = Boolean(projectId) && loadedProjectId === projectId
  const editing = useMemo(() => draft?.find(profile => profile.id === editingId) || null, [draft, editingId])

  const openEditor = (targetId?: string) => {
    if (disabled || !canManage || !loaded) return
    const copy = profiles.map(profile => structuredClone(profile))
    setDraft(copy)
    setEditingId(targetId || selectedId || copy[0]?.id || '')
    setError('')
  }

  const addProfile = (base?: RecordingProfile) => {
    if (!draft || savingRef.current) return
    const id = newProfileID(draft)
    const profile: RecordingProfile = base ? { ...structuredClone(base), id, name: `${base.name} copy` } : { id, name: 'New profile' }
    setDraft([...draft, profile])
    setEditingId(id)
  }

  const save = useCallback((): Promise<boolean> => {
    if (saveInFlightRef.current) return saveInFlightRef.current
    if (!projectId || !draft) return Promise.resolve(true)
    const saveProjectId = projectId
    const startedDiscardGeneration = discardGenerationRef.current
    savingRef.current = true
    setSaving(true)
    setError('')
    const runSave = async (): Promise<boolean> => {
      try {
        const response = await api.saveRecordingProfiles(saveProjectId, draft, updatedAt)
        if (
          !mountedRef.current
          || activeProjectIdRef.current !== saveProjectId
          || discardGenerationRef.current !== startedDiscardGeneration
        ) {
          return false
        }
        const currentSelectedId = selectedIdRef.current
        const previousSelected = currentSelectedId
          ? profilesRef.current.find(profile => profile.id === currentSelectedId)
          : undefined
        const nextProfiles = response.profiles || []
        const updatedSelected = currentSelectedId
          ? nextProfiles.find(profile => profile.id === currentSelectedId)
          : undefined
        setProfiles(nextProfiles)
        setRules(response.rules || rules)
        setUpdatedAt(response.updated_at || '')
        setLoadedProjectId(saveProjectId)
        setDraft(null)
        if (
          currentSelectedId
          && updatedSelected
          && JSON.stringify(previousSelected) !== JSON.stringify(updatedSelected)
        ) {
          onSelectRef.current(currentSelectedId, updatedSelected)
        }
        return true
      } catch (failure) {
        if (
          !mountedRef.current
          || activeProjectIdRef.current !== saveProjectId
          || discardGenerationRef.current !== startedDiscardGeneration
        ) {
          return false
        }
        setError((failure as Error).message)
        return false
      } finally {
        if (saveInFlightRef.current === promise) {
          saveInFlightRef.current = null
          savingRef.current = false
        }
        if (
          mountedRef.current
          && activeProjectIdRef.current === saveProjectId
          && discardGenerationRef.current === startedDiscardGeneration
        ) {
          setSaving(false)
        }
      }
    }
    const promise = runSave()
    saveInFlightRef.current = promise
    return promise
  }, [api, draft, projectId, rules, updatedAt])

  // Unsaved profile edits ask before the page is left, as other editors do.
  const draftDirty = draft !== null && JSON.stringify(draft) !== JSON.stringify(profiles)
  const draftDirtyRef = useRef(draftDirty)
  draftDirtyRef.current = draftDirty
  const requestCloseEditor = useCallback(async () => {
    if (savingRef.current) return
    if (
      draftDirtyRef.current
      && !(await confirmAction('Discard unsaved changes to recording profiles?', {
        title: 'Discard profile changes?',
        confirmLabel: 'Discard changes',
        destructive: true,
      }))
    ) {
      return
    }
    setDraft(null)
    setError('')
  }, [])
  useModalDialog({
    dialogRef: modalRef,
    enabled: draft !== null && !hidden,
    onClose: () => {
      void requestCloseEditor()
    },
  })
  const saveRef = useRef(save)
  saveRef.current = save
  const navigationGuard = useMemo<NavigationGuard>(() => ({
    id: 'recording-profiles',
    label: 'Recording profiles editor',
    isDirty: () => draftDirtyRef.current,
    save: () => saveRef.current(),
    discard: () => {
      discardGenerationRef.current += 1
      savingRef.current = false
      saveInFlightRef.current = null
      setSaving(false)
      setDraft(null)
      setError('')
    },
  }), [])
  useNavigationGuard(navigationGuard, draftDirty)

  const selectedProfile = useMemo(
    () => profiles.find(profile => profile.id === selectedId),
    [profiles, selectedId],
  )

  if (!projectId) return null
  return (
    <div className="rec-controls-card rec-profiles-card" data-testid="recording-profiles-card" hidden={hidden || undefined}>
      <div className="rec-profile-picker">
        <label className="rec-profile-field" data-help-topic="recording_profile">
          <span className="rec-label">Recording profile</span>
          <select className="rec-input" aria-label="Recording profile" value={selectedId} disabled={disabled} onChange={event => onSelect(event.target.value, profiles.find(profile => profile.id === event.target.value))}>
            <option value="">None (recorder defaults)</option>
            {profiles.map(profile => (
              <option key={profile.id} value={profile.id}>{profile.name}</option>
            ))}
          </select>
        </label>
        <button type="button" className="rec-inline-action" disabled={disabled || !canManage || !loaded} onClick={() => openEditor()}>Manage profiles</button>
      </div>
      {selectedProfile && (
        <p className="rec-hint rec-profile-summary" data-testid="recording-profile-summary">
          {summarizeProfile(selectedProfile)}
        </p>
      )}
      {showProfileList && loadedProjectId === projectId && (
        profiles.length === 0 ? (
          <p className="rec-hint" data-testid="recording-profiles-empty">This project has no saved recording profiles yet.</p>
        ) : (
          <ul className="rec-profile-list" aria-label="Saved recording profiles">
            {profiles.map(profile => (
              <li key={profile.id} className={`rec-profile-list-item${profile.id === selectedId ? ' selected' : ''}`}>
                <div className="rec-profile-list-copy">
                  <strong>{profile.name}</strong>
                  <span>{summarizeProfile(profile)}</span>
                </div>
                <div className="rec-profile-list-actions">
                  <button type="button" className="btn btn-sm btn-ghost" aria-pressed={profile.id === selectedId} onClick={() => onSelect(profile.id, profile)}>
                    {profile.id === selectedId ? 'Selected' : 'Inspect'}
                  </button>
                  {canManage && (
                    <button type="button" className="btn btn-sm btn-secondary" disabled={disabled} onClick={() => openEditor(profile.id)}>
                      Edit
                    </button>
                  )}
                </div>
              </li>
            ))}
          </ul>
        )
      )}
      {!draft && error && <div className="rec-feedback error" role="alert">{error}</div>}
      {draft && !hidden && (
        <DialogLayer>
          <div
            className="pp-modal-overlay"
            {...dialogBackdropProps(() => {
              void requestCloseEditor()
            })}
          >
            <div
              ref={modalRef}
              className="pp-modal rec-profiles-modal"
              role="dialog"
              aria-modal="true"
              aria-labelledby={modalTitleId}
            >
              <div className="pp-modal-header">
                <h3 id={modalTitleId}>Recording profiles</h3>
                <button
                  type="button"
                  className="pp-modal-close btn-icon"
                  aria-label="Close recording profiles dialog"
                  disabled={saving}
                  onClick={() => {
                    void requestCloseEditor()
                  }}
                >
                  ×
                </button>
              </div>
              <div className="pp-modal-form">
                {error && <div className="rec-feedback error" role="alert">{error}</div>}
                <div className="rec-profiles-manager">
                  <div className="rec-profile-tabs">
                    {draft.length > 0 && (
                      <PageViewToggle
                        value={editingId}
                        ariaLabel="Recording profiles"
                        className="rec-profile-toggle script-page-toggle"
                        onChange={(nextId) => {
                          if (savingRef.current) return
                          setEditingId(nextId)
                        }}
                        options={draft.map(profile => ({
                          value: profile.id,
                          label: profile.name || profile.id,
                          disabled: saving,
                        }))}
                      />
                    )}
                    <button type="button" className="btn btn-sm btn-secondary" disabled={saving} onClick={() => addProfile()}>New profile</button>
                    {editing && <button type="button" className="btn btn-sm btn-secondary" disabled={saving} onClick={() => addProfile(editing)}>Duplicate</button>}
                    {editing && (
                      <button type="button" className="btn btn-sm btn-danger" disabled={saving} onClick={() => {
                        if (savingRef.current) return
                        const rest = draft.filter(profile => profile.id !== editing.id)
                        setDraft(rest)
                        setEditingId(rest[0]?.id || '')
                      }}>Delete</button>
                    )}
                  </div>
                  {editing ? (
                    <ProfileEditor
                      key={editing.id}
                      profile={editing}
                      rules={rules}
                      disabled={saving}
                      onSelectHelpField={onSelectHelpField}
                      onChange={next => setDraft(draft.map(profile => (profile.id === editing.id ? next : profile)))}
                    />
                  ) : (
                    <p className="rec-hint">This project has no recording profiles. A profile saves recording options once for every recording that selects it.</p>
                  )}
                </div>
              </div>
              <div className="pp-modal-actions pp-modal-actions-sticky">
                <button type="button" className="btn btn-secondary" disabled={saving} onClick={() => { void requestCloseEditor() }}>Cancel</button>
                <button type="button" className="btn btn-primary" disabled={saving} onClick={() => { void save() }}>{saving ? 'Saving…' : 'Save profiles'}</button>
              </div>
            </div>
          </div>
        </DialogLayer>
      )}
    </div>
  )
}
