import type { ScenarioRuntimeSettingsDraft } from '../../types/runtimeSettings'
import { isRuntimeSensitiveName } from './runtimeCredentialNames'
import {
  CREDENTIAL_SHAPED_TEXT,
  credentialFieldPathsOf,
  hasReservedSecretReference,
  type ProtocolCredentialKind,
  type ProtocolCredentialLeaf,
  urlCarriesTypedCredential,
} from './protocolCredentialLeaves'
import { REDACTED_SECRET as REDACTED } from './scenarioOverrideValues'

// Client mirror of pkg/api/runtime_apply_credentials.go: the credential leaves
// of the non-protocol fields Apply to groups copies (http, base_url,
// browser_config, java_vuser), which are never copied between groups.

/** The copied fields whose credentials this module classifies. */
export const COPY_CREDENTIAL_FIELDS = ['base_url', 'http', 'browser_config', 'java_vuser'] as const
export type CopyCredentialField = (typeof COPY_CREDENTIAL_FIELDS)[number]

function leaf(path: string, kind: ProtocolCredentialKind, value: unknown, extra: Partial<ProtocolCredentialLeaf> = {}): ProtocolCredentialLeaf[] {
  return typeof value === 'string' ? [{ path, fieldPath: path, kind, value, ...extra }] : []
}

/** runtimeCopyCredentialLeaves: a list element's field path is the whole list. */
export function copyCredentialLeaves(row: ScenarioRuntimeSettingsDraft | undefined | null, field: Exclude<CopyCredentialField, 'java_vuser'>): ProtocolCredentialLeaf[] {
  if (!row) return []
  const leaves: ProtocolCredentialLeaf[] = []
  if (field === 'base_url') {
    leaves.push(...leaf('base_url', 'url', row.base_url ?? ''))
  }
  const http = row.http
  if (field === 'http' && http) {
    const auth = http.auth ?? {}
    const proxy = http.proxy ?? {}
    leaves.push(
      ...leaf('http.auth.username', 'identity', auth.username ?? '', { active: Boolean(auth.type || auth.password || auth.token) }),
      ...leaf('http.auth.password', 'secret', auth.password ?? ''),
      ...leaf('http.auth.token', 'secret', auth.token ?? ''),
      ...leaf('http.proxy.url', 'url', proxy.url ?? ''),
      ...leaf('http.proxy.pac_url', 'url', proxy.pac_url ?? ''),
      ...leaf('http.proxy.username', 'secret', proxy.username ?? ''),
      ...leaf('http.proxy.password', 'secret', proxy.password ?? ''),
    )
    for (const key of Object.keys(http.default_headers ?? {}).sort()) {
      leaves.push(...leaf(`http.default_headers.${key}`, 'header', http.default_headers?.[key], { key }))
    }
    ;(http.default_header_list ?? []).forEach((header, index) => {
      leaves.push(...leaf(`http.default_header_list.${index}`, 'header', header.value ?? '', { fieldPath: 'http.default_header_list', key: header.name ?? '' }))
    })
  }
  const browser = row.browser_config
  if (field === 'browser_config' && browser) {
    leaves.push(
      ...leaf('browser.http_credentials.username', 'secret', browser.http_credentials?.username ?? ''),
      ...leaf('browser.http_credentials.password', 'secret', browser.http_credentials?.password ?? ''),
      ...leaf('browser.proxy.server', 'url', browser.proxy?.server ?? ''),
      ...leaf('browser.proxy.username', 'secret', browser.proxy?.username ?? ''),
      ...leaf('browser.proxy.password', 'secret', browser.proxy?.password ?? ''),
      ...leaf('browser.storage_state', 'secret', browser.storage_state ?? ''),
    )
    ;(browser.client_certificates ?? []).forEach((certificate, index) => {
      leaves.push(...leaf(`browser.client_certificates.${index}.passphrase`, 'secret', certificate.passphrase ?? '', { fieldPath: 'browser.client_certificates' }))
    })
    ;(browser.session?.identities ?? []).forEach((identity, index) => {
      leaves.push(
        ...leaf(`browser.session.identities.${index}.password`, 'secret', identity.password ?? '', { fieldPath: 'browser.session.identities' }),
        ...leaf(`browser.session.identities.${index}.storage_state`, 'secret', identity.storage_state ?? '', { fieldPath: 'browser.session.identities' }),
      )
    })
    if (browser.session?.jwt) leaves.push(...leaf('browser.session.jwt.private_key', 'secret', browser.session.jwt.private_key ?? ''))
  }
  return leaves
}

/** javaVMParameterCarriesCredential: a credential-named -D property (any value) or credential material. */
export function javaVMParameterCarriesCredential(parameter: string): boolean {
  const property = /^-D([^=]+)=(.*)$/i.exec(parameter.trim())
  if (property && isRuntimeSensitiveName(property[1])) return true
  const value = property ? property[2] : parameter
  return parameter.includes(REDACTED) || hasReservedSecretReference(parameter)
    || CREDENTIAL_SHAPED_TEXT.test(value.trim()) || urlCarriesTypedCredential(value)
}

/** runtimeCopyCredentialFieldPaths: the paths of the credentials a copied field holds. */
export function copyCredentialFieldPaths(row: ScenarioRuntimeSettingsDraft | undefined | null, field: CopyCredentialField): string[] {
  if (!row) return []
  if (field === 'java_vuser') {
    return (row.java_vuser?.additional_vm_parameters ?? []).some(javaVMParameterCarriesCredential)
      ? ['java_vuser.additional_vm_parameters']
      : []
  }
  return credentialFieldPathsOf(copyCredentialLeaves(row, field))
}
