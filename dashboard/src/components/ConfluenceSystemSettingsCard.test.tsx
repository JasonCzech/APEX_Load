// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ConfluenceSystemSettingsCard from './ConfluenceSystemSettingsCard'
import { DEFAULT_SETTINGS, validateSettingsDetailed } from './settingsPageModel'
import type { DashboardSystemSettings } from '../types'
import type { DashboardConfluenceSystemSettings } from '../types/settings'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const baseSettings = (): DashboardConfluenceSystemSettings => ({
  enabled: true,
  allow_data_center: true,
  allow_cloud: true,
  allowed_hosts: ['confluence.azure.contoso.com'],
  approved_private_cidrs: ['10.20.0.0/16'],
  ca_cert_file: '',
  ca_cert_pem: '',
  has_ca_cert_pem: true,
  public_base_url: 'https://apexload.contoso.com',
  timeout_seconds: 30,
  max_attachment_mb: 15,
  allow_html_attachments: true,
})

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

describe('ConfluenceSystemSettingsCard', () => {
  it('shows read-only governance policy summary when user is not system admin', async () => {
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={vi.fn()}
          canEdit={false}
        />,
      ),
    )
    expect(container.textContent).toContain('Confluence Deployment Governance')
    expect(container.textContent).toContain('Confluence Data Center (8.5 LTS+)')
    expect(container.textContent).toContain('15 MB')
    expect(container.querySelectorAll('input, textarea')).toHaveLength(0)
  })

  it('edits allowed hosts, Azure VNet CIDRs, HTML attachment toggle, and clears saved CA PEM', async () => {
    const onChange = vi.fn()
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={onChange}
          canEdit
          hasUnsavedChanges
          onSave={vi.fn()}
        />,
      ),
    )

    const hostsArea = Array.from(container.querySelectorAll('label'))
      .find(l => l.textContent?.includes('Allowed Confluence Data Center hostnames'))
      ?.querySelector('textarea') as HTMLTextAreaElement
    expect(hostsArea.value).toBe('confluence.azure.contoso.com')

    const allowHtmlCheckbox = Array.from(container.querySelectorAll('label'))
      .find(l => l.textContent?.includes('Allow interactive HTML dashboard attachments'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      allowHtmlCheckbox.click()
    })
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ allow_html_attachments: false }))

    const clearCABox = Array.from(container.querySelectorAll('label'))
      .find(l => l.textContent?.includes('Clear saved inline Root CA bundle'))
      ?.querySelector('input') as HTMLInputElement
    await act(async () => {
      clearCABox.click()
    })
    expect(onChange).toHaveBeenCalledWith(expect.objectContaining({ clear_ca_cert_pem: true, ca_cert_pem: '' }))
  })

  it('resets textarea draft when external props revert and displays host/CIDR issues', async () => {
    const initial = baseSettings()
    const onChange = vi.fn()
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={initial}
          onChange={onChange}
          canEdit
          fieldIssues={field => (field === 'confluence.approved_private_cidrs' ? ['Invalid CIDR'] : [])}
        />,
      ),
    )
    const hostsArea = Array.from(container.querySelectorAll('label'))
      .find(l => l.textContent?.includes('Allowed Confluence Data Center hostnames'))
      ?.querySelector('textarea') as HTMLTextAreaElement
    const setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!
    await act(async () => {
      setter.call(hostsArea, 'temporary-unsaved.example')
      hostsArea.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(hostsArea.value).toBe('temporary-unsaved.example')

    // Controlled parent receives the edit, then reverts back to initial on Cancel.
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={{ ...initial, allowed_hosts: ['temporary-unsaved.example'] }}
          onChange={onChange}
          canEdit
          fieldIssues={field => (field === 'confluence.approved_private_cidrs' ? ['Invalid CIDR'] : [])}
        />,
      ),
    )
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={{ ...initial, allowed_hosts: ['confluence.azure.contoso.com'] }}
          onChange={onChange}
          canEdit
          fieldIssues={field => (field === 'confluence.approved_private_cidrs' ? ['Invalid CIDR'] : [])}
        />,
      ),
    )
    expect(hostsArea.value).toBe('confluence.azure.contoso.com')
    expect(container.textContent).toContain('Invalid CIDR')
  })

  it('accepts host:port allowlist entries and rejects malformed host:port or IP entries in validateSettingsDetailed', () => {
    const withHosts = (allowed_hosts: string[]): DashboardSystemSettings => ({
      ...DEFAULT_SETTINGS,
      confluence: {
        ...baseSettings(),
        allowed_hosts,
      },
    })

    const validErrors = validateSettingsDetailed(withHosts(['wiki.azure.internal', 'confluence.corp.internal:8443']))
      .filter(issue => issue.field === 'confluence.allowed_hosts')
    expect(validErrors).toHaveLength(0)

    for (const badHost of [
      'confluence.corp.internal:0',
      'confluence.corp.internal:70000',
      'confluence.corp.internal:08443',
      'https://confluence.corp.internal:8443',
      '10.20.1.5:8443',
      '[fd00::1]:8443',
    ]) {
      const errs = validateSettingsDetailed(withHosts([badHost]))
        .filter(issue => issue.field === 'confluence.allowed_hosts')
      expect(errs, `expected ${badHost} to fail allowed_hosts validation`).toHaveLength(1)
    }

    const withCIDRs = (approved_private_cidrs: string[]): DashboardSystemSettings => ({
      ...DEFAULT_SETTINGS,
      confluence: {
        ...baseSettings(),
        approved_private_cidrs,
      },
    })
    expect(validateSettingsDetailed(withCIDRs(['fd12:3456::/48'])).filter(i => i.field === 'confluence.approved_private_cidrs')).toHaveLength(0)
    for (const badCIDR of ['fc00::/7', 'fd00::/8', 'fd00:ec2::/64']) {
      expect(
        validateSettingsDetailed(withCIDRs([badCIDR])).filter(i => i.field === 'confluence.approved_private_cidrs'),
        `expected ${badCIDR} to fail approved_private_cidrs validation`,
      ).toHaveLength(1)
    }
  })

  it('surfaces inline validation issues and blur events for confluence.ca_cert_file', async () => {
    const onBlur = vi.fn()
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={vi.fn()}
          onFieldBlur={onBlur}
          canEdit
          fieldIssues={field => (field === 'confluence.ca_cert_file' ? ['Invalid CA file path'] : [])}
        />,
      ),
    )
    expect(container.textContent).toContain('Invalid CA file path')
    const caFileInput = container.querySelector('input[placeholder="/etc/ssl/certs/corp-root-ca.pem"]') as HTMLInputElement
    await act(async () => {
      caFileInput.focus()
      caFileInput.blur()
    })
    expect(onBlur).toHaveBeenCalledWith('confluence.ca_cert_file')
  })

  it('shows a neutral system admin notice when system settings are unavailable to the caller', async () => {
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={vi.fn()}
          canEdit={false}
          unavailable
        />,
      ),
    )
    expect(container.textContent).toContain('System Admin Policy')
    expect(container.textContent).toContain('Deployment governance summary requires system settings read access.')
    expect(container.textContent).not.toContain('Enabled')
  })

  it('keeps the editable form mounted with fieldset disabled while saving and shows loading state neutrally', async () => {
    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={vi.fn()}
          onSave={vi.fn()}
          canEdit
          hasUnsavedChanges
          saving
        />,
      ),
    )
    const section = container.querySelector('section[aria-label="Confluence system governance"]')
    expect(section).toBeTruthy()
    const fieldset = section?.querySelector('fieldset')
    expect(fieldset?.disabled).toBe(true)
    expect(section?.querySelector('button')?.textContent).toBe('Saving governance…')

    await act(async () =>
      root.render(
        <ConfluenceSystemSettingsCard
          value={baseSettings()}
          onChange={vi.fn()}
          canEdit={false}
          loading
        />,
      ),
    )
    expect(container.textContent).toContain('Loading deployment governance…')
    expect(container.textContent).not.toContain('requires system settings read access')
    expect(container.textContent).not.toContain('Enabled')
  })
})
