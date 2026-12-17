import { useEffect, useId, useState } from 'react'

import type { DashboardConfluenceSystemSettings } from '../types/settings'
import './CaptureConnections.css'

interface Props {
  value: DashboardConfluenceSystemSettings
  onChange: (next: DashboardConfluenceSystemSettings) => void
  canEdit?: boolean
  loading?: boolean
  unavailable?: boolean
  unavailableReason?: string
  hasUnsavedChanges?: boolean
  saving?: boolean
  onSave?: () => void
  fieldIssues?: (field: string) => string[]
  onFieldBlur?: (field: string) => void
}

function splitLines(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map(item => item.trim())
    .filter(Boolean)
}

export default function ConfluenceSystemSettingsCard({
  value,
  onChange,
  canEdit = false,
  loading = false,
  unavailable = false,
  unavailableReason,
  hasUnsavedChanges = false,
  saving = false,
  onSave,
  fieldIssues,
  onFieldBlur,
}: Props) {
  const idPrefix = useId()
  const domId = (name: string) => `${idPrefix}-${name}`
  const [hostsDraft, setHostsDraft] = useState<string | null>(null)
  const [cidrsDraft, setCidrsDraft] = useState<string | null>(null)
  const externalHostsText = (value.allowed_hosts || []).join('\n')
  const externalCIDRsText = (value.approved_private_cidrs || []).join('\n')

  useEffect(() => {
    setHostsDraft(current => {
      if (current === null) return null
      return splitLines(current).join('\n') === externalHostsText ? current : null
    })
  }, [externalHostsText])

  useEffect(() => {
    setCidrsDraft(current => {
      if (current === null) return null
      return splitLines(current).join('\n') === externalCIDRsText ? current : null
    })
  }, [externalCIDRsText])

  const update = (patch: Partial<DashboardConfluenceSystemSettings>) => {
    onChange({ ...value, ...patch })
  }

  const renderIssues = (key: string) => {
    const messages = fieldIssues?.(key) || []
    if (!messages.length) return null
    return (
      <div id={`settings-issue-${key}`} role="alert">
        {messages.map(message => (
          <p key={message} className="settings-error-inline settings-field-error">
            {message}
          </p>
        ))}
      </div>
    )
  }

  if (loading) {
    return (
      <section className="settings-subsection" aria-label="Confluence system governance summary">
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">Confluence Deployment Governance</span>
            <span className="setting-desc">
              System administrators govern allowed Data Center hostnames, Azure VNet private CIDR ranges, Root CA certificates, and attachment limits.
            </span>
          </div>
          <strong>Loading…</strong>
        </div>
        <p className="capture-help" role="status">
          Loading deployment governance…
        </p>
      </section>
    )
  }

  if (!canEdit) {
    if (unavailable) {
      return (
        <section className="settings-subsection" aria-label="Confluence system governance summary">
          <div className="settings-manager-summary">
            <div>
              <span className="setting-label">Confluence Deployment Governance</span>
              <span className="setting-desc">
                System administrators govern allowed Data Center hostnames, Azure VNet private CIDR ranges, Root CA certificates, and attachment limits.
              </span>
            </div>
            <strong>System Admin Policy</strong>
          </div>
          <p className="capture-help">
            {unavailableReason || 'Deployment governance summary requires system settings read access.'}
          </p>
        </section>
      )
    }
    return (
      <section className="settings-subsection" aria-label="Confluence system governance summary">
        <div className="settings-manager-summary">
          <div>
            <span className="setting-label">Confluence Deployment Governance</span>
            <span className="setting-desc">
              System administrators govern allowed Data Center hostnames, Azure VNet private CIDR ranges, Root CA certificates, and attachment limits.
            </span>
          </div>
          <strong>{value.enabled ? 'Enabled' : 'Disabled'}</strong>
        </div>
        <p className="capture-help">
          Allowed targets: {[value.allow_data_center && 'Confluence Data Center (8.5 LTS+)', value.allow_cloud && 'Confluence Cloud'].filter(Boolean).join(' · ') || 'None'} ·
          {' '}Max attachment: {value.max_attachment_mb ?? 15} MB ·
          {' '}{value.allow_html_attachments ? 'Interactive HTML attachments allowed' : 'Interactive HTML attachments blocked by policy'}.
        </p>
      </section>
    )
  }

  return (
    <section className="settings-subsection" aria-label="Confluence system governance">
      <div className="settings-manager-summary">
        <div>
          <span className="setting-label">Confluence Deployment Governance (System Admin)</span>
          <span className="setting-desc">
            Control Confluence Data Center (self-managed in Azure) and Confluence Cloud outbound access, private VNet CIDRs, enterprise Root CA trust, and attachment limits.
          </span>
        </div>
        <strong>{value.enabled ? 'Enabled' : 'Disabled'}</strong>
      </div>

      <fieldset className="settings-fieldset" disabled={saving}>
        <div className="capture-form-grid">
        <label className="capture-checkbox">
          <input
            id={domId('enabled')}
            type="checkbox"
            checked={value.enabled}
            onChange={event => update({ enabled: event.target.checked })}
          />
          <span>Enable Confluence publishing across projects</span>
        </label>

        <label className="capture-checkbox">
          <input
            id={domId('allow-dc')}
            type="checkbox"
            checked={value.allow_data_center}
            disabled={!value.enabled}
            onChange={event => update({ allow_data_center: event.target.checked })}
          />
          <span>Allow self-managed Confluence Data Center (8.5 LTS+)</span>
        </label>

        <label className="capture-checkbox">
          <input
            id={domId('allow-cloud')}
            type="checkbox"
            checked={value.allow_cloud}
            disabled={!value.enabled}
            onChange={event => update({ allow_cloud: event.target.checked })}
          />
          <span>Allow Atlassian Confluence Cloud</span>
        </label>

        <label className="capture-checkbox">
          <input
            id={domId('allow-html')}
            type="checkbox"
            checked={value.allow_html_attachments}
            disabled={!value.enabled}
            onChange={event => update({ allow_html_attachments: event.target.checked })}
          />
          <span>Allow interactive HTML dashboard attachments (.html)</span>
        </label>

        <label htmlFor={domId('allowed-hosts')}>
          <span>Allowed Confluence Data Center hostnames (one per line)</span>
          <textarea
            id={domId('allowed-hosts')}
            placeholder="confluence.azure.contoso.com"
            value={hostsDraft ?? externalHostsText}
            onBlur={() => {
              setHostsDraft(null)
              onFieldBlur?.('confluence.allowed_hosts')
            }}
            onChange={event => {
              setHostsDraft(event.target.value)
              update({ allowed_hosts: splitLines(event.target.value) })
            }}
          />
          {renderIssues('confluence.allowed_hosts')}
        </label>

        <label htmlFor={domId('approved-cidrs')}>
          <span>Approved private Azure VNet CIDRs (one per line)</span>
          <textarea
            id={domId('approved-cidrs')}
            placeholder="10.20.0.0/16"
            value={cidrsDraft ?? externalCIDRsText}
            onBlur={() => {
              setCidrsDraft(null)
              onFieldBlur?.('confluence.approved_private_cidrs')
            }}
            onChange={event => {
              setCidrsDraft(event.target.value)
              update({ approved_private_cidrs: splitLines(event.target.value) })
            }}
          />
          <small>Azure IMDS (169.254.169.254), Azure wireserver (168.63.129.16), and loopback are always blocked.</small>
          {renderIssues('confluence.approved_private_cidrs')}
        </label>

        <label htmlFor={domId('public-base-url')}>
          <span>Public APEX Load base URL (for backlinks &amp; auto-publish)</span>
          <input
            id={domId('public-base-url')}
            type="url"
            placeholder="https://apexload.contoso.com"
            value={value.public_base_url || ''}
            onBlur={() => onFieldBlur?.('confluence.public_base_url')}
            onChange={event => update({ public_base_url: event.target.value })}
          />
          {renderIssues('confluence.public_base_url')}
        </label>

        <label htmlFor={domId('ca-cert-file')}>
          <span>Mounted controller Root CA bundle file path (optional)</span>
          <input
            id={domId('ca-cert-file')}
            type="text"
            placeholder="/etc/ssl/certs/corp-root-ca.pem"
            value={value.ca_cert_file || ''}
            onBlur={() => onFieldBlur?.('confluence.ca_cert_file')}
            onChange={event => update({ ca_cert_file: event.target.value })}
          />
          {renderIssues('confluence.ca_cert_file')}
        </label>

        <label htmlFor={domId('ca-cert-pem')}>
          <span>Inline Enterprise Root CA PEM bundle {value.has_ca_cert_pem ? '(saved bundle active — leave blank to keep)' : '(optional)'}</span>
          <textarea
            id={domId('ca-cert-pem')}
            placeholder="-----BEGIN CERTIFICATE-----"
            value={value.ca_cert_pem || ''}
            onChange={event => update({ ca_cert_pem: event.target.value, clear_ca_cert_pem: undefined })}
          />
        </label>

        {value.has_ca_cert_pem && (
          <label className="capture-checkbox">
            <input
              id={domId('clear-ca-pem')}
              type="checkbox"
              checked={Boolean(value.clear_ca_cert_pem)}
              onChange={event => update({ clear_ca_cert_pem: event.target.checked || undefined, ...(event.target.checked ? { ca_cert_pem: '' } : {}) })}
            />
            <span>Clear saved inline Root CA bundle</span>
          </label>
        )}

        <label htmlFor={domId('timeout-seconds')}>
          <span>Request timeout (5–120 seconds)</span>
          <input
            id={domId('timeout-seconds')}
            type="number"
            min={5}
            max={120}
            value={value.timeout_seconds === 0 ? '' : (value.timeout_seconds ?? 30)}
            onBlur={() => onFieldBlur?.('confluence.timeout_seconds')}
            onChange={event => update({ timeout_seconds: event.target.value === '' ? 0 : Number(event.target.value) })}
          />
          {renderIssues('confluence.timeout_seconds')}
        </label>

        <label htmlFor={domId('max-attachment-mb')}>
          <span>Max attachment size per file (1–50 MB)</span>
          <input
            id={domId('max-attachment-mb')}
            type="number"
            min={1}
            max={50}
            value={value.max_attachment_mb === 0 ? '' : (value.max_attachment_mb ?? 15)}
            onBlur={() => onFieldBlur?.('confluence.max_attachment_mb')}
            onChange={event => update({ max_attachment_mb: event.target.value === '' ? 0 : Number(event.target.value) })}
          />
          {renderIssues('confluence.max_attachment_mb')}
        </label>
        </div>
      </fieldset>

      {onSave && (
        <div className="capture-actions">
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={!hasUnsavedChanges || saving}
            onClick={onSave}
          >
            {saving ? 'Saving governance…' : 'Save Confluence governance'}
          </button>
        </div>
      )}
    </section>
  )
}
