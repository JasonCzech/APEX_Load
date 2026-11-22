import ReferenceField from './ReferenceField'
import { bodyLanguage } from './actionBodyModel'
import { HTTPActionVersionFields } from './HTTPActionVersionFields'
import type { HTTP3ScriptContext } from './httpQUICModel'
import { OpenActionBody } from './actionInspectorContext'
// Per-protocol action field editors and the shared header/extractor/assertion
// section editors used by the ScriptEditor ActionEditor. Extracted from
// ScriptEditor.tsx: these are self-contained presentational components driven
// entirely by props (no parent state, hooks, or shared mutable helpers).

import { type MouseEvent as ReactMouseEvent, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type {
  ScriptActionDefinition,
} from '../types/scripts'
import { headerListToCompatibilityMap } from './scriptActionHelpers'
import CodeLineWrapToggle from './CodeLineWrapToggle'
import SourceCodeViewer from './SourceCodeViewer'
import { useCodeLineWrapPreference } from './codeLineWrapPreference'
import { formatXMLForDisplay } from './xmlDisplayFormat'
import { BODY_ENCODING_OPTIONS, bodyEncodingLabel, knownBodyEncoding } from './bodyEncodings'

type Action = ScriptActionDefinition

const FORBIDDEN_KV_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

interface InlineKeyValueDraftRowProps {
  keyPlaceholder: string
  keyAriaLabel: string
  valueAriaLabel: string
  existingKeys?: readonly string[]
  onCommit: (key: string, value: string) => void
  onCancel: () => void
}

function InlineKeyValueDraftRow({
  keyPlaceholder,
  keyAriaLabel,
  valueAriaLabel,
  existingKeys,
  onCommit,
  onCancel,
}: InlineKeyValueDraftRowProps) {
  const [draftKey, setDraftKey] = useState('')
  const [draftValue, setDraftValue] = useState('')
  const [error, setError] = useState('')
  const keyInputRef = useRef<HTMLInputElement>(null)
  const errorId = useId()

  useEffect(() => {
    keyInputRef.current?.focus()
  }, [])

  const submit = () => {
    const trimmedKey = draftKey.trim()
    if (!trimmedKey) return
    if (FORBIDDEN_KV_KEYS.has(trimmedKey)) {
      setError(`Key name "${trimmedKey}" is not allowed.`)
      keyInputRef.current?.focus()
      return
    }
    if (existingKeys?.includes(trimmedKey)) {
      setError(`Key "${trimmedKey}" already exists.`)
      keyInputRef.current?.focus()
      return
    }
    setError('')
    onCommit(trimmedKey, draftValue)
  }

  return (
    <>
      <div className="kv-row kv-row-draft">
        <input
          ref={keyInputRef}
          className="kv-key"
          aria-label={keyAriaLabel}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          placeholder={keyPlaceholder}
          value={draftKey}
          onChange={event => {
            setDraftKey(event.target.value)
            if (error) setError('')
          }}
          onKeyDown={event => {
            if (event.key === 'Enter') {
              event.preventDefault()
              submit()
            } else if (event.key === 'Escape') {
              event.preventDefault()
              onCancel()
            }
          }}
        />
        <input
          className="kv-val"
          aria-label={valueAriaLabel}
          placeholder="Value"
          value={draftValue}
          onChange={event => setDraftValue(event.target.value)}
          onKeyDown={event => {
            if (event.key === 'Enter') {
              event.preventDefault()
              submit()
            } else if (event.key === 'Escape') {
              event.preventDefault()
              onCancel()
            }
          }}
        />
        <button type="button" className="btn btn-sm btn-primary" disabled={!draftKey.trim()} onClick={submit}>
          Add
        </button>
        <button type="button" className="btn btn-sm btn-ghost" onClick={onCancel}>
          Cancel
        </button>
      </div>
      {error && (
        <p id={errorId} className="kv-draft-error" role="alert" style={{ color: 'var(--error, #ef4444)', fontSize: '0.78rem', margin: '0.25rem 0 0' }}>
          {error}
        </p>
      )}
    </>
  )
}

interface ActionBodyTextareaProps {
  onChange: (value: string) => void
  onContextMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  placeholder: string
  rows: number
  value: string
}

function ActionBodyTextarea({ onChange, onContextMenu, placeholder, rows, value }: ActionBodyTextareaProps) {
  const [wrapLines] = useCodeLineWrapPreference()
  return (
    <textarea
      className="body-textarea"
      data-word-wrap={wrapLines ? 'true' : 'false'}
      value={value}
      onChange={event => onChange(event.target.value)}
      onContextMenu={onContextMenu}
      placeholder={placeholder}
      rows={rows}
      wrap={wrapLines ? 'soft' : 'off'}
    />
  )
}

function ActionBodyWrapToggle() {
  const [wrapLines, setWrapLines] = useCodeLineWrapPreference()
  return <CodeLineWrapToggle wrapLines={wrapLines} onChange={setWrapLines} />
}

export interface BrowserActionFieldsProps {
  action: Action
  index: number
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

export function BrowserActionFields({ action, index, onUpdate }: BrowserActionFieldsProps) {
  const waitFor = action.wait_for || {}
  const capture = action.capture || {}
  const params = action.params || {}
  const sync = action.sync || {}

  return (
    <>
      {action.type === 'browser_wait' && (
        <div className="sub-section browser-action-section" data-dsl-field="wait_for">
          <div className="sub-header"><h4>Wait Condition</h4></div>
          <div className="browser-action-grid">
            <label>
              <span>Type</span>
              <select
                value={waitFor.type || 'selector'}
                onChange={e => onUpdate(index, 'wait_for', { ...waitFor, type: e.target.value })}
              >
                <option value="selector">Selector visible</option>
                <option value="hidden">Selector hidden</option>
                <option value="text">Text appears</option>
                <option value="url_contains">URL contains</option>
                <option value="duration">Duration</option>
              </select>
            </label>
            <label>
              <span>Value</span>
              <input
                value={waitFor.value || ''}
                onChange={e => onUpdate(index, 'wait_for', { ...waitFor, value: e.target.value })}
                placeholder={waitFor.type === 'duration' ? '1000ms' : '#ready or expected text'}
              />
            </label>
            <label>
              <span>Timeout (ms)</span>
              <input
                type="number"
                min="0"
                value={waitFor.timeout_ms ?? 10000}
                onChange={e => onUpdate(index, 'wait_for', { ...waitFor, timeout_ms: Math.max(0, Number(e.target.value) || 0) })}
              />
            </label>
          </div>
        </div>
      )}

      {action.type === 'browser_long_press' && (
        <div className="sub-section browser-action-section">
          <div className="sub-header"><h4>Long Press</h4></div>
          <div className="browser-action-grid">
            <label data-dsl-field="params.duration_ms">
              <span>Duration (ms)</span>
              <input
                type="number"
                min="1"
                value={typeof params.duration_ms === 'number' ? params.duration_ms : 350}
                onChange={e => onUpdate(index, 'params', { ...params, duration_ms: Math.max(1, Number(e.target.value) || 1) })}
              />
            </label>
          </div>
        </div>
      )}

      {action.type === 'browser_swipe' && (
        <div className="sub-section browser-action-section">
          <div className="sub-header"><h4>Swipe Gesture</h4></div>
          <div className="browser-action-grid">
            <label data-dsl-field="params.direction">
              <span>Direction</span>
              <select
                value={typeof params.direction === 'string' ? params.direction : 'left'}
                onChange={e => onUpdate(index, 'params', { ...params, direction: e.target.value })}
              >
                <option value="left">Left</option>
                <option value="right">Right</option>
                <option value="up">Up</option>
                <option value="down">Down</option>
              </select>
            </label>
            <label data-dsl-field="params.distance">
              <span>Distance (px)</span>
              <input
                type="number"
                min="1"
                value={typeof params.distance === 'number' ? params.distance : 180}
                onChange={e => onUpdate(index, 'params', { ...params, distance: Math.max(1, Number(e.target.value) || 1) })}
              />
            </label>
          </div>
        </div>
      )}

      {action.type === 'browser_drag_and_drop' && (
        <div className="sub-section browser-action-section">
          <div className="sub-header"><h4>Drag Target</h4></div>
          <div className="browser-action-grid">
            <label className="full-width" data-dsl-field="params.target">
              <span>Drop Target Selector</span>
              <input
                value={typeof params.target === 'string' ? params.target : ''}
                onChange={e => onUpdate(index, 'params', { ...params, target: e.target.value })}
                placeholder="#drop-zone"
              />
            </label>
          </div>
        </div>
      )}

      <details className="browser-action-section" data-dsl-field="sync"><summary>Advanced: synchronization and capture</summary><div className="sub-section browser-action-section">
        <div className="sub-header"><h4>Post-Action Sync</h4></div>
        <div className="browser-action-grid">
          <label>
            <span>Type</span>
            <select value={sync.type || ''} onChange={e => onUpdate(index, 'sync', { ...sync, type: e.target.value || undefined })}>
              <option value="">Default</option>
              <option value="network_idle">Network idle</option>
              <option value="dom_stable">DOM stable</option>
              <option value="element_visible">Element visible</option>
              <option value="load">Load event</option>
              <option value="domcontentloaded">DOM content loaded</option>
              <option value="duration">Duration</option>
            </select>
          </label>
          <label>
            <span>Value</span>
            <input
              value={sync.value || ''}
              onChange={e => onUpdate(index, 'sync', { ...sync, value: e.target.value || undefined })}
              placeholder={sync.type === 'duration' ? '750ms' : '#ready'}
            />
          </label>
          <label>
            <span>Timeout (ms)</span>
            <input
              type="number"
              min="0"
              value={sync.timeout_ms ?? ''}
              onChange={e => onUpdate(index, 'sync', { ...sync, timeout_ms: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0) })}
            />
          </label>
          <label>
            <span>Stable (ms)</span>
            <input
              type="number"
              min="0"
              value={sync.stable_ms ?? ''}
              onChange={e => onUpdate(index, 'sync', { ...sync, stable_ms: e.target.value === '' ? undefined : Math.max(0, Number(e.target.value) || 0) })}
            />
          </label>
        </div>
      </div>

      <div className="sub-section browser-action-section" data-dsl-field="capture">
        <div className="sub-header"><h4>Capture</h4></div>
        <div className="browser-capture-row">
          <label className="checkbox-label">
            <input
              type="checkbox"
              checked={!!capture.screenshot || action.type === 'browser_screenshot'}
              disabled={action.type === 'browser_screenshot'}
              onChange={e => onUpdate(index, 'capture', { ...capture, screenshot: e.target.checked })}
            />
            <span>Screenshot</span>
          </label>
          <label className="checkbox-label">
            <input
              type="checkbox"
              checked={!!capture.full_page}
              onChange={e => onUpdate(index, 'capture', { ...capture, full_page: e.target.checked })}
            />
            <span>Full page</span>
          </label>
          <label className="checkbox-label">
            <input
              type="checkbox"
              checked={!!capture.html}
              onChange={e => onUpdate(index, 'capture', { ...capture, html: e.target.checked })}
            />
            <span>HTML</span>
          </label>
        </div>
      </div>
    </details>
    </>
  )
}

function formatActionStringList(value: unknown): string {
  if (Array.isArray(value)) return value.map(item => String(item ?? '')).join('\n')
  if (typeof value === 'string') return value
  return ''
}

function parseActionStringList(value: string): string[] {
  return value.split(/\n|,/).map(item => item.trim()).filter(Boolean)
}

export interface WebSocketActionFieldsProps {
  action: Action
  index: number
  onRemoveHeader: (ai: number, k: string) => void
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
}

export function WebSocketActionFields({
  action,
  index,
  onRemoveHeader,
  onSelectionMenu,
  onUpdate,
  onUpdateHeader,
}: WebSocketActionFieldsProps) {
  const params = action.params || {}
  return (
    <>
      <div className="sub-section">
        <div className="sub-header">
          <h4>WebSocket Operation</h4>
          {action.type === 'ws_send' && <ActionBodyWrapToggle />}
        </div>
        <div className="form-grid">
          {(action.type === 'ws_send' || action.type === 'ws_receive') && (
            <label>
              <span>Message Type</span>
              <select value={typeof params.type === 'string' ? params.type : 'text'} onChange={e => onUpdate(index, 'params', { ...params, type: e.target.value })}>
                <option value="text">Text</option>
                <option value="binary">Binary</option>
                <option value="json">JSON</option>
              </select>
            </label>
          )}
          {(action.type === 'ws_receive' || action.type === 'ws_connect') && (
            <label>
              <span>Timeout (ms)</span>
              <input type="number" value={typeof params.timeout_ms === 'number' ? params.timeout_ms : 30000}
                onChange={e => onUpdate(index, 'params', { ...params, timeout_ms: Number(e.target.value) || undefined })} />
            </label>
          )}
          {action.type === 'ws_receive' && (
            <label className="full-width">
              <span>Expected Message Text</span>
              <input value={typeof params.expected === 'string' ? params.expected : ''} onChange={e => onUpdate(index, 'params', { ...params, expected: e.target.value })} placeholder="created, pong, or {{var.expected_event}}" />
            </label>
          )}
          {action.type === 'ws_send' && (
            <label className="full-width">
              <span>Message Body</span>
              <ActionBodyTextarea
                onChange={value => onUpdate(index, 'body', value)}
                onContextMenu={onSelectionMenu}
                placeholder='{"type":"ping","id":"{{param.request_id}}"}'
                rows={5}
                value={action.body || ''}
              />
            </label>
          )}
        </div>
      </div>

      {action.type === 'ws_connect' && (
        <ProtocolHeadersSection action={action} index={index} onRemoveHeader={onRemoveHeader} onUpdate={onUpdate} onUpdateHeader={onUpdateHeader} />
      )}

    </>
  )
}

export interface GrpcActionFieldsProps {
  action: Action
  index: number
  onRemoveHeader: (ai: number, k: string) => void
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
}

export function GrpcActionFields({
  action,
  index,
  onRemoveHeader,
  onSelectionMenu,
  onUpdate,
  onUpdateHeader,
}: GrpcActionFieldsProps) {
  const params = action.params || {}
  return (
    <>
      <div className="sub-section">
        <div className="sub-header"><h4>gRPC Message</h4><ActionBodyWrapToggle /></div>
        <div className="form-grid">
          <label>
            <span>Timeout (ms)</span>
            <input type="number" value={typeof params.timeout_ms === 'number' ? params.timeout_ms : 30000}
              onChange={e => onUpdate(index, 'params', { ...params, timeout_ms: Number(e.target.value) || undefined })} />
          </label>
          {(action.type === 'grpc_server_stream' || action.type === 'grpc_bidi_stream') && (
            <label>
              <span>Max Messages</span>
              <input type="number" value={typeof params.max_messages === 'number' ? params.max_messages : 1}
                onChange={e => onUpdate(index, 'params', { ...params, max_messages: Number(e.target.value) || undefined })} />
            </label>
          )}
          {(action.type === 'grpc_client_stream' || action.type === 'grpc_bidi_stream') && (
            <label className="full-width">
              <span>Stream Messages</span>
              <ActionBodyTextarea
                rows={5}
                value={formatActionStringList(params.messages)}
                onChange={value => onUpdate(index, 'params', { ...params, messages: parseActionStringList(value) })}
                onContextMenu={onSelectionMenu}
                placeholder={'{"id":"1"}\n{"id":"2"}'}
              />
            </label>
          )}
          {(action.type === 'grpc_unary' || action.type === 'grpc_server_stream') && (
            <label className="full-width">
              <span>Request body</span>
              <ActionBodyTextarea
                onChange={value => onUpdate(index, 'body', value)}
                onContextMenu={onSelectionMenu}
                placeholder='{"id":"{{param.order_id}}"}'
                rows={5}
                value={action.body || ''}
              />
            </label>
          )}
        </div>
      </div>

      <ProtocolHeadersSection action={action} index={index} onRemoveHeader={onRemoveHeader} onUpdate={onUpdate} onUpdateHeader={onUpdateHeader} />
    </>
  )
}

export interface DatabaseActionFieldsProps {
  action: Action
  index: number
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

export function DatabaseActionFields({
  action,
  index,
  onSelectionMenu,
  onUpdate,
}: DatabaseActionFieldsProps) {
  const params = action.params || {}
  const isSQLAction = ['db_query', 'db_exec', 'db_procedure'].includes(action.type)
  return (
    <>
      {isSQLAction && (
        <div className="sub-section">
          <div className="sub-header"><h4>SQL And Binds</h4><ActionBodyWrapToggle /></div>
          <div className="form-grid">
            <label className="full-width">
              <span>{action.type === 'db_procedure' ? 'Procedure / Call' : 'SQL'}</span>
              <ActionBodyTextarea
                onChange={value => onUpdate(index, 'target', value)}
                onContextMenu={onSelectionMenu}
                placeholder={action.type === 'db_query' ? 'select id, name from users where id = ?' : 'update users set last_seen = current_timestamp where id = ?'}
                rows={5}
                value={action.target || ''}
              />
            </label>
            <label className="full-width">
              <span>Bind Parameters</span>
              <ActionBodyTextarea
                rows={3}
                value={formatActionStringList(params.binds)}
                onChange={value => onUpdate(index, 'params', { ...params, binds: parseActionStringList(value) })}
                onContextMenu={onSelectionMenu}
                placeholder={'{{param.user_id}}\n{{data.orders.id}}'}
              />
            </label>
            <label>
              <span>Max Rows</span>
              <input type="number" value={typeof params.max_rows === 'number' ? params.max_rows : ''}
                onChange={e => onUpdate(index, 'params', { ...params, max_rows: Number(e.target.value) || undefined })} placeholder="Use runtime default" />
            </label>
          </div>
        </div>
      )}

    </>
  )
}

export interface NetworkActionFieldsProps {
  action: Action
  index: number
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

export function NetworkActionFields({
  action,
  index,
  onSelectionMenu,
  onUpdate,
}: NetworkActionFieldsProps) {
  const params = action.params || {}
  const hasPayload = ['tcp_request', 'udp_request', 'smtp_send'].includes(action.type)
  const hasCommand = ['ftp_command', 'pop3_command', 'imap_command'].includes(action.type)
  return (
    <>
      <div className="sub-section">
        <div className="sub-header">
          <h4>Protocol Controls</h4>
          {hasPayload && <ActionBodyWrapToggle />}
        </div>
        <div className="form-grid">
          {action.type === 'dns_query' && (
            <label>
              <span>Record Type</span>
              <select value={typeof params.record_type === 'string' ? params.record_type : 'A'} onChange={e => onUpdate(index, 'params', { ...params, record_type: e.target.value })}>
                <option value="A">A</option>
                <option value="AAAA">AAAA</option>
                <option value="CNAME">CNAME</option>
                <option value="MX">MX</option>
                <option value="NS">NS</option>
                <option value="TXT">TXT</option>
              </select>
            </label>
          )}
          {(action.type === 'tcp_request' || action.type === 'udp_request') && (
            <>
              <label className="checkbox-label">
                <input type="checkbox" checked={Boolean(params.read)}
                  onChange={e => onUpdate(index, 'params', { ...params, read: e.target.checked })} />
                <span>Read response</span>
              </label>
              <label>
                <span>Read Bytes</span>
                <input type="number" value={typeof params.read_bytes === 'number' ? params.read_bytes : 4096}
                  onChange={e => onUpdate(index, 'params', { ...params, read_bytes: Number(e.target.value) || undefined })} />
              </label>
            </>
          )}
          {hasCommand && (
            <label className="full-width">
              <span>Command</span>
              <input value={typeof params.command === 'string' ? params.command : action.body || ''} onChange={e => onUpdate(index, 'params', { ...params, command: e.target.value })} placeholder="NOOP, STAT, CAPABILITY" />
            </label>
          )}
          {(action.type === 'smtp_send' || action.type === 'ldap_bind' || action.type === 'ldap_search') && (
            <>
              <label>
                <span>Username</span>
                <input value={typeof params.username === 'string' ? params.username : ''} onChange={e => onUpdate(index, 'params', { ...params, username: e.target.value })} />
              </label>
              <label>
                <span>Password</span>
                <input type="password" value={typeof params.password === 'string' ? params.password : ''} onChange={e => onUpdate(index, 'params', { ...params, password: e.target.value })} />
              </label>
            </>
          )}
          {action.type === 'ldap_search' && (
            <>
              <label className="full-width">
                <span>LDAP Filter</span>
                <input value={typeof params.filter === 'string' ? params.filter : '(objectClass=*)'} onChange={e => onUpdate(index, 'params', { ...params, filter: e.target.value })} />
              </label>
              <label>
                <span>Max Entries</span>
                <input type="number" value={typeof params.max_entries === 'number' ? params.max_entries : 100} onChange={e => onUpdate(index, 'params', { ...params, max_entries: Number(e.target.value) || undefined })} />
              </label>
            </>
          )}
          {hasPayload && (
            <label className="full-width">
              <span>Payload</span>
              <ActionBodyTextarea
                onChange={value => onUpdate(index, 'body', value)}
                onContextMenu={onSelectionMenu}
                placeholder={action.type === 'smtp_send' ? 'Subject: Smoke\n\nHello' : 'ping'}
                rows={5}
                value={action.body || ''}
              />
            </label>
          )}
        </div>
      </div>

    </>
  )
}

export interface JmsActionFieldsProps {
  action: Action
  index: number
  onRemoveHeader: (ai: number, k: string) => void
  onRemoveMetadata: (ai: number, k: string) => void
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
  onUpdateMetadata: (ai: number, ok: string, nk: string, v: string) => void
}

export function JmsActionFields({
  action,
  index,
  onRemoveHeader,
  onRemoveMetadata,
  onSelectionMenu,
  onUpdate,
  onUpdateHeader,
  onUpdateMetadata,
}: JmsActionFieldsProps) {
  const params = action.params || {}
  const [addingHeader, setAddingHeader] = useState(false)
  const [addingMetadata, setAddingMetadata] = useState(false)
  const addHeaderBtnRef = useRef<HTMLButtonElement>(null)
  const addMetadataBtnRef = useRef<HTMLButtonElement>(null)
  const returnHeaderFocusRef = useRef(false)
  const returnMetadataFocusRef = useRef(false)

  useEffect(() => {
    returnHeaderFocusRef.current = false
    returnMetadataFocusRef.current = false
    setAddingHeader(false)
    setAddingMetadata(false)
  }, [index])

  useLayoutEffect(() => {
    if (!addingHeader && returnHeaderFocusRef.current) {
      returnHeaderFocusRef.current = false
      addHeaderBtnRef.current?.focus()
    }
  }, [addingHeader])

  useLayoutEffect(() => {
    if (!addingMetadata && returnMetadataFocusRef.current) {
      returnMetadataFocusRef.current = false
      addMetadataBtnRef.current?.focus()
    }
  }, [addingMetadata])

  return (
    <>
      <div className="sub-section">
        <div className="sub-header">
          <h4>Message</h4>
          {(action.type === 'jms_publish' || action.type === 'jms_request_reply') && <ActionBodyWrapToggle />}
        </div>
        <div className="form-grid">
          {(action.type === 'jms_publish' || action.type === 'jms_request_reply') && (
            <label className="full-width">
              <span>Body</span>
              <ActionBodyTextarea
                onChange={value => onUpdate(index, 'body', value)}
                onContextMenu={onSelectionMenu}
                placeholder='{"orderId": "{{data.orders.id}}"}'
                rows={5}
                value={action.body || ''}
              />
            </label>
          )}
          <label>
            <span>Correlation ID</span>
            <input
              value={typeof params.correlation_id === 'string' ? params.correlation_id : ''}
              onChange={e => onUpdate(index, 'params', { ...params, correlation_id: e.target.value })}
              placeholder="{{var.jms_message_id}} or {{fn.uuid()}}"
            />
          </label>
          {(action.type === 'jms_request_reply' || action.type === 'jms_publish' || action.type === 'jms_consume') && (
            <label>
              <span>Timeout (ms)</span>
              <input
                type="number"
                min="0"
                value={typeof params.timeout_ms === 'number' ? params.timeout_ms : ''}
                onChange={e => onUpdate(index, 'params', { ...params, timeout_ms: Number(e.target.value) || undefined })}
                placeholder="Use script default"
              />
            </label>
          )}
          {action.type === 'jms_request_reply' && (
            <label className="full-width">
              <span>Reply To Override</span>
              <input
                value={typeof params.reply_to === 'string' ? params.reply_to : ''}
                onChange={e => onUpdate(index, 'params', { ...params, reply_to: e.target.value })}
                placeholder="orders.reply"
              />
            </label>
          )}
        </div>
      </div>

      <div className="sub-section">
        <div className="sub-header">
          <h4>Message Headers</h4>
          <button
            ref={addHeaderBtnRef}
            type="button"
            className="btn btn-sm btn-ghost"
            aria-label="Add message header"
            onClick={() => setAddingHeader(true)}
          >
            + Add
          </button>
        </div>
        {Object.entries(action.headers || {}).map(([key, value]) => (
          <div key={key} className="kv-row">
            <input className="kv-key" aria-label={`Message header ${key} name`} value={key} onChange={e => onUpdateHeader(index, key, e.target.value, value)} placeholder="Header" />
            <input className="kv-val" aria-label={`Message header ${key} value`} value={value} onChange={e => onUpdateHeader(index, key, key, e.target.value)} placeholder="Value" />
            <button type="button" aria-label={`Remove header ${key}`} className="btn-icon danger" onClick={() => onRemoveHeader(index, key)}>✕</button>
          </div>
        ))}
        {addingHeader && (
          <InlineKeyValueDraftRow
            keyPlaceholder="Header"
            keyAriaLabel="New message header name"
            valueAriaLabel="New message header value"
            existingKeys={Object.keys(action.headers || {})}
            onCommit={(key, value) => {
              onUpdateHeader(index, key, key, value)
              returnHeaderFocusRef.current = true
              setAddingHeader(false)
            }}
            onCancel={() => {
              returnHeaderFocusRef.current = true
              setAddingHeader(false)
            }}
          />
        )}
      </div>

      <div className="sub-section">
        <div className="sub-header">
          <h4>Message Properties</h4>
          <button
            ref={addMetadataBtnRef}
            type="button"
            className="btn btn-sm btn-ghost"
            aria-label="Add message property"
            onClick={() => setAddingMetadata(true)}
          >
            + Add
          </button>
        </div>
        {Object.entries(action.metadata || {}).map(([key, value]) => (
          <div key={key} className="kv-row">
            <input className="kv-key" aria-label={`Message property ${key} name`} value={key} onChange={e => onUpdateMetadata(index, key, e.target.value, String(value || ''))} placeholder="Property" />
            <input className="kv-val" aria-label={`Message property ${key} value`} value={String(value || '')} onChange={e => onUpdateMetadata(index, key, key, e.target.value)} placeholder="Value" />
            <button type="button" aria-label={`Remove property ${key}`} className="btn-icon danger" onClick={() => onRemoveMetadata(index, key)}>✕</button>
          </div>
        ))}
        {addingMetadata && (
          <InlineKeyValueDraftRow
            keyPlaceholder="Property"
            keyAriaLabel="New message property name"
            valueAriaLabel="New message property value"
            existingKeys={Object.keys(action.metadata || {})}
            onCommit={(key, value) => {
              onUpdateMetadata(index, key, key, value)
              returnMetadataFocusRef.current = true
              setAddingMetadata(false)
            }}
            onCancel={() => {
              returnMetadataFocusRef.current = true
              setAddingMetadata(false)
            }}
          />
        )}
      </div>


    </>
  )
}

export interface HttpActionFieldsProps {
  protocol: string
  scriptHTTPVersion?: string
  scriptHTTPContext?: HTTP3ScriptContext
  action: Action
  index: number
  isBrowserScript: boolean
  isSoapScript: boolean
  onRemoveHeader: (ai: number, k: string) => void
  onSelectionMenu: (event: ReactMouseEvent<HTMLTextAreaElement>) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
}

export function HttpActionFields({
  protocol,
  scriptHTTPVersion,
  scriptHTTPContext,
  action,
  index,
  isBrowserScript,
  isSoapScript,
  onRemoveHeader,
  onSelectionMenu,
  onUpdate,
  onUpdateHeader,
}: HttpActionFieldsProps) {
  const openBody = useContext(OpenActionBody)
  const [wrapLines, setWrapLines] = useCodeLineWrapPreference()
  const method = (action.method || action.type || '').trim().toUpperCase()
  const bodyVisible = action.body !== undefined
    || action.body_encoding !== undefined
    || ['POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS'].includes(method)
  const bodyEncoding = action.body_encoding || ''
  const knownEncoding = knownBodyEncoding(bodyEncoding)
  const bodyEncodingKnown = Boolean(knownEncoding)
  const bodyEncodingSelection = knownEncoding ? knownEncoding.value : bodyEncoding
  const formattedXmlBody = useMemo(
    () => wrapLines || bodyEncodingSelection === 'base64' || bodyEncodingSelection === 'c_escaped' ? null : formatXMLForDisplay(action.body || ''),
    [action.body, bodyEncodingSelection, wrapLines],
  )
  const showFormattedXmlBody = !wrapLines && Boolean(formattedXmlBody)

  return (
    <>
      <HTTPActionVersionFields action={action} index={index} protocol={protocol} scriptVersion={scriptHTTPVersion} scriptContext={scriptHTTPContext} onUpdate={onUpdate} />
      {isSoapScript && (
        <SoapActionFields action={action} index={index} onUpdate={onUpdate} />
      )}

      {!isBrowserScript && (
        <ProtocolHeadersSection
          action={action}
          index={index}
          onRemoveHeader={onRemoveHeader}
          onUpdate={onUpdate}
          onUpdateHeader={onUpdateHeader}
        />
      )}

      {!isBrowserScript && bodyVisible && openBody && <div className="sub-section"><h4>Request body</h4><p>{(action.body || '').length.toLocaleString()} characters · {action.body_encoding ? bodyEncodingLabel(action.body_encoding) : bodyLanguage(action).toUpperCase()}</p><button type="button" className="btn btn-secondary" onClick={openBody}>Edit request body in center</button></div>}
      {!isBrowserScript && bodyVisible && !openBody && (
        <div className="sub-section">
          <div className="sub-header">
            <h4>Body</h4>
            <CodeLineWrapToggle wrapLines={wrapLines} onChange={setWrapLines} />
          </div>
          <div className="form-grid">
            <label>
              <span>Body representation</span>
              <select
                value={bodyEncodingSelection}
                onChange={event => onUpdate(index, 'body_encoding', event.target.value || undefined)}
              >
                {BODY_ENCODING_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                {!bodyEncodingKnown && <option value={bodyEncoding}>Legacy/unknown: {bodyEncoding}</option>}
              </select>
            </label>
          </div>
          {knownEncoding?.note && (
            <p className="sequence-summary-note">{knownEncoding.note}</p>
          )}
          {!bodyEncodingKnown && (
            <p className="sequence-summary-note">
              The runtime does not decode this representation and sends the body text as authored. Select an explicit representation to remove ambiguity.
            </p>
          )}
          {showFormattedXmlBody ? (
            <>
              <p className="body-xml-display-note" role="status">
                Formatted XML preview only. The stored request body and executable DSL payload are unchanged.
              </p>
              <div className="body-xml-formatted-view">
                <SourceCodeViewer
                  ariaLabel="Formatted XML body preview"
                  sourcePath="request-body.xml"
                  value={formattedXmlBody || ''}
                />
              </div>
              <details className="body-xml-raw-editor">
                <summary>Edit raw XML payload</summary>
                <p>Changes here update the exact request body sent by the Go engine.</p>
                <ActionBodyTextarea
                  onChange={value => onUpdate(index, 'body', value)}
                  onContextMenu={onSelectionMenu}
                  placeholder='<root />'
                  rows={8}
                  value={action.body || ''}
                />
              </details>
            </>
          ) : (
            <ActionBodyTextarea
              onChange={value => onUpdate(index, 'body', value)}
              onContextMenu={onSelectionMenu}
              placeholder='{"key": "value"}'
              rows={4}
              value={action.body || ''}
            />
          )}
        </div>
      )}
    </>
  )
}

export interface SoapActionFieldsProps {
  action: Action
  index: number
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
}

export function SoapActionFields({ action, index, onUpdate }: SoapActionFieldsProps) {
  return (
    <div className="sub-section">
      <div className="sub-header"><h4>SOAP Action</h4></div>
      <div className="form-grid">
        <label>
          <span>SOAPAction</span>
          <input value={action.soap?.action || ''} onChange={e => onUpdate(index, 'soap', { ...(action.soap || {}), action: e.target.value })} placeholder="urn:CreateOrder" />
        </label>
        <label>
          <span>Operation</span>
          <input value={action.soap?.operation || ''} onChange={e => onUpdate(index, 'soap', { ...(action.soap || {}), operation: e.target.value })} placeholder="CreateOrder" />
        </label>
        <label>
          <span>Body Mode</span>
          <select value={action.soap?.body_mode || 'raw_xml'} onChange={e => onUpdate(index, 'soap', { ...(action.soap || {}), body_mode: e.target.value })}>
            <option value="raw_xml">raw_xml</option>
            <option value="generated">generated</option>
          </select>
        </label>
      </div>
    </div>
  )
}

export interface ProtocolHeadersSectionProps {
  action: Action
  index: number
  onRemoveHeader: (ai: number, k: string) => void
  onUpdate: (i: number, f: keyof Action, v: unknown) => void
  onUpdateHeader: (ai: number, ok: string, nk: string, v: string) => void
}

export function ProtocolHeadersSection({ action, index, onRemoveHeader, onUpdate, onUpdateHeader }: ProtocolHeadersSectionProps) {
  const [addingCompatibilityHeader, setAddingCompatibilityHeader] = useState(false)
  const addHeaderBtnRef = useRef<HTMLButtonElement>(null)
  const returnFocusRef = useRef(false)

  useEffect(() => {
    returnFocusRef.current = false
    setAddingCompatibilityHeader(false)
  }, [index])

  useLayoutEffect(() => {
    if (!addingCompatibilityHeader && returnFocusRef.current) {
      returnFocusRef.current = false
      addHeaderBtnRef.current?.focus()
    }
  }, [addingCompatibilityHeader])
  const orderedHeaders = action.header_list
  const usesOrderedHeaders = Array.isArray(orderedHeaders)
    && (orderedHeaders.length > 0 || Object.keys(action.headers || {}).length === 0)
  const orderedHeaderNames = new Set(
    (orderedHeaders || []).map(header => header.name.trim().toLowerCase()).filter(Boolean),
  )
  const compatibilityOnlyHeaders = Object.fromEntries(
    Object.entries(action.headers || {})
      .filter(([name]) => !orderedHeaderNames.has(name.trim().toLowerCase())),
  )
  const updateOrderedHeaders = (next: NonNullable<Action['header_list']>) => {
    onUpdate(index, 'header_list', next)
    onUpdate(index, 'headers', headerListToCompatibilityMap(next, compatibilityOnlyHeaders))
  }
  const addHeader = () => {
    if (usesOrderedHeaders && orderedHeaders) {
      updateOrderedHeaders([...orderedHeaders, { name: '', value: '' }])
      return
    }
    setAddingCompatibilityHeader(true)
  }
  const renameCompatibilityOnlyHeader = (oldName: string, nextName: string, value: string) => {
    if (orderedHeaders && orderedHeaderNames.has(nextName.trim().toLowerCase())) {
      const remainingCompatibilityHeaders = { ...compatibilityOnlyHeaders }
      delete remainingCompatibilityHeaders[oldName]
      const next = [...orderedHeaders, { name: nextName, value }]
      onUpdate(index, 'header_list', next)
      onUpdate(index, 'headers', headerListToCompatibilityMap(next, remainingCompatibilityHeaders))
      return
    }
    onUpdateHeader(index, oldName, nextName, value)
  }

  return (
    <div className="sub-section" data-dsl-field={usesOrderedHeaders && orderedHeaders ? 'header_list' : 'headers'}>
      <div className="sub-header">
        <h4>Headers</h4>
        <button
          ref={addHeaderBtnRef}
          type="button"
          className="btn btn-sm btn-ghost"
          aria-label="Add header"
          onClick={addHeader}
        >
          + Add
        </button>
      </div>
      {usesOrderedHeaders && orderedHeaders
        ? <>
          {orderedHeaders.map((header, headerIndex) => (
            <div key={headerIndex} className="kv-row">
              <input
                aria-label={`Header ${headerIndex + 1} name`}
                className="kv-key"
                value={header.name}
                onChange={event => updateOrderedHeaders(orderedHeaders.map((entry, entryIndex) => (
                  entryIndex === headerIndex ? { ...entry, name: event.target.value } : entry
                )))}
                placeholder="Key"
              />
              <ReferenceField
                value={header.value}
                onChange={value => updateOrderedHeaders(orderedHeaders.map((entry, entryIndex) => (
                  entryIndex === headerIndex ? { ...entry, value } : entry
                )))}
                field={['header_list', headerIndex, 'value']}
                label={`header ${header.name || headerIndex + 1}`}
                inputProps={{ 'aria-label': `Header ${headerIndex + 1} value`, className: 'kv-val', placeholder: 'Value' }}
              />
              <button
                type="button"
                aria-label={`Remove header ${headerIndex + 1}`}
                className="btn-icon danger"
                onClick={() => updateOrderedHeaders(orderedHeaders.filter((_, entryIndex) => entryIndex !== headerIndex))}
              >
                ✕
              </button>
            </div>
          ))}
          {Object.entries(compatibilityOnlyHeaders).map(([key, value]) => (
            <div key={`compatibility-${key}`} className="kv-row">
              <input aria-label={`Header ${key} name`} className="kv-key" value={key} onChange={e => renameCompatibilityOnlyHeader(key, e.target.value, value)} placeholder="Key" />
              <ReferenceField value={value} onChange={next => onUpdateHeader(index, key, key, next)} field={['headers', key]} label={`header ${key}`} inputProps={{ 'aria-label': `Header ${key} value`, className: 'kv-val', placeholder: 'Value' }} />
              <button type="button" aria-label={`Remove header ${key}`} className="btn-icon danger" onClick={() => onRemoveHeader(index, key)}>✕</button>
            </div>
          ))}
        </>
        : <>
          {Object.entries(action.headers || {}).map(([key, value]) => (
            <div key={key} className="kv-row">
              <input aria-label={`Header ${key} name`} className="kv-key" value={key} onChange={e => onUpdateHeader(index, key, e.target.value, value)} placeholder="Key" />
              <ReferenceField value={value} onChange={next => onUpdateHeader(index, key, key, next)} field={['headers', key]} label={`header ${key}`} inputProps={{ 'aria-label': `Header ${key} value`, className: 'kv-val', placeholder: 'Value' }} />
              <button type="button" aria-label={`Remove header ${key}`} className="btn-icon danger" onClick={() => onRemoveHeader(index, key)}>✕</button>
            </div>
          ))}
          {addingCompatibilityHeader && (
            <InlineKeyValueDraftRow
              keyPlaceholder="Header"
              keyAriaLabel="New header name"
              valueAriaLabel="New header value"
              existingKeys={Object.keys(action.headers || {})}
              onCommit={(key, value) => {
                onUpdateHeader(index, key, key, value)
                returnFocusRef.current = true
                setAddingCompatibilityHeader(false)
              }}
              onCancel={() => {
                returnFocusRef.current = true
                setAddingCompatibilityHeader(false)
              }}
            />
          )}
        </>}
    </div>
  )
}

