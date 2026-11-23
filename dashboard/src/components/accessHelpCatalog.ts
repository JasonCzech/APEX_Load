import type { DashboardAuthStatus } from '../types'
import { contextualHelpHash } from '../contextualHelp'
import { ACCESS_VIEWS, type AccessView } from './accessDestinations'
import { PURPOSE_PRESETS } from './accessUtils'
import { formatAuthMode } from './settingsPageFormatters'
import {
  describeSelectedSettingValues,
  formatCatalogText,
  getDestinationHelp,
  resolveSettingFieldFromEventTarget,
  SETTINGS_FIELD_HELP,
  type ResolvedSettingValueDetails,
  type SelectedSettingTarget,
  type SettingsDestinationHelp,
  type SettingsFieldHelp,
  type SettingsValueResolutionContext,
} from './settingsHelpCatalog'

export function formatRuntimeAuthModeLabel(mode?: string): string {
  switch (mode) {
    case 'dev':
    case 'local':
    case 'oidc':
    case 'trusted_headers':
      return formatAuthMode(mode)
    case 'disabled':
      return 'Disabled (development bypass)'
    default:
      return mode || 'Unknown'
  }
}

export interface DomainFeaturesSummary {
  domainId: string
  domainName: string
  enabledCount: number
  totalCount: number
  disabledCount: number
  dirty: boolean
  loading: boolean
}

export interface AccessUserDraftValueContext {
  mode: 'onboard' | 'edit'
  subject: string
  email: string
  displayName: string
  bindingCount: number
  active?: boolean
  dirty: boolean
  savedSubject?: string
  savedEmail?: string
  savedDisplayName?: string
  savedBindingCount?: number
  savedActive?: boolean
}

export interface AccessAccountDraftValueContext {
  mode: 'create' | 'edit'
  purpose?: string
  name: string
  description: string
  owner: string
  contact: string
  scopeCount: number
  globalRoleCount: number
  scopedRoleCount: number
  expiresAt: string
  rotationDays: string
  dirty: boolean
  savedName?: string
  savedDescription?: string
  savedOwner?: string
  savedContact?: string
  savedScopeCount?: number
  savedGlobalRoleCount?: number
  savedScopedRoleCount?: number
  savedExpiresAt?: string
  savedRotationDays?: string
}

export interface AccessFieldValueContext extends SettingsValueResolutionContext {
  authStatus?: DashboardAuthStatus
  deploymentRestricted?: boolean
  featureSummary?: DomainFeaturesSummary
  accessCounts?: {
    users?: number
    accounts?: number
    reviewAttention?: number
  }
  auditEventCount?: number
  userFilters?: {
    query: string
    status: string
    role: string
    domainID: string
    projectID: string
  }
  showUserMetadata?: boolean
  userDraft?: AccessUserDraftValueContext
  accountFilters?: {
    query: string
    status: string
    role: string
    scope: string
    domainID: string
    projectID: string
  }
  accountDraft?: AccessAccountDraftValueContext
  activityFilters?: {
    actorSubject: string
    actorType?: string
    domainID: string
    projectID: string
    action: string
    outcome: string
    createdAfter?: string
    createdBefore?: string
  }
  usageWindowLabel?: string
  reviewSummary?: {
    totalAttention: number
    usersFlagged: number
    accountsFlagged: number
    denials: number
  }
}

const ACCESS_DOCS_HREF = contextualHelpHash({ page: 'access' }) ?? '#/docs?guide=admin-guide&article=administration&section=the-access-console'

function makeViewHelp(
  id: AccessView,
  title: string,
  summary: string,
  implications: string,
  selectableFieldsHint = true,
): SettingsDestinationHelp {
  return {
    id,
    title,
    summary,
    implications,
    selectableFieldsHint,
    docsHref: ACCESS_DOCS_HREF,
  }
}

export const ACCESS_VIEW_HELP: Readonly<Record<AccessView, SettingsDestinationHelp>> = {
  users: makeViewHelp(
    'users',
    'Users',
    'Inspect user access records, filter by domain, project, role, or status, open row details, and edit bindings or lifecycle state.',
    'Role bindings take effect immediately after saving; disabling a user blocks future sessions while preserving audit traceability.',
  ),
  onboard: makeViewHelp(
    'onboard',
    'Onboard users',
    'Create a dashboard authorization record matching an upstream identity subject and assign starting global, domain, repository, or project roles.',
    'Onboarding records permissions in APEX Load only; it does not send invitations, create passwords, or provision upstream IdP accounts.',
  ),
  'directory-mappings': makeViewHelp(
    'directory-mappings',
    'Directory mappings',
    'Map Microsoft Entra security groups and app roles to APEX Load grants.',
    'Changes take effect on the next authorized request.',
  ),
  accounts: makeViewHelp(
    'accounts',
    'Service accounts',
    'Manage non-human automation principals for CI, MCP, reporting, script import, or system workflows alongside rotation and expiry health.',
    'Issuing or rotating a service-account key reveals the secret token once; rotating immediately supersedes the previous credential.',
  ),
  'create-account': makeViewHelp(
    'create-account',
    'Create service account',
    'Provision a scoped automation credential from a least-privilege purpose preset or explicit capability and RBAC matrix.',
    'Plaintext API keys are shown once on creation and cannot be retrieved later; align key expiration and rotation intervals with automation policy.',
  ),
  events: makeViewHelp(
    'events',
    'Audit events',
    'Inspect recorded sign-ins, user/key mutations, permission denials, and security-setting changes with actor, scope, and outcome filters.',
    'Audit events are append-only controller records retained for governance review and access investigations.',
  ),
  usage: makeViewHelp(
    'usage',
    'Usage',
    'Review attributed run counts, peak VUsers, runtime duration, and VUser-seconds across interactive principals and automation accounts.',
    'Usage tables help identify dormant or heavy accounts before cleanup or quota adjustments without mutating access state.',
  ),
  review: makeViewHelp(
    'review',
    'Access review',
    'Triage dormant accounts, overdue or unconfigured rotations, expiring keys, broad wildcard scopes, and recent permission denials.',
    'Clicking a remediation shortcut opens the target user, service account, or event filter directly while keeping any other workspace drafts guarded.',
  ),
}

export function getAccessDestinationHelp(destinationId: string): SettingsDestinationHelp {
  if (destinationId in ACCESS_VIEW_HELP) {
    return ACCESS_VIEW_HELP[destinationId as AccessView]
  }
  return getDestinationHelp(destinationId)
}

function makeAccessFieldHelp(entry: SettingsFieldHelp): [string, SettingsFieldHelp] {
  return [entry.key, entry]
}

export const ACCESS_FIELD_HELP: Readonly<Record<string, SettingsFieldHelp>> = Object.fromEntries([
  makeAccessFieldHelp({
    key: 'features.domain',
    label: 'Feature policy domain',
    destinationId: 'features',
    scopeLabel: 'Active domain',
    whatItDoes: 'Selects which tenancy domain’s feature-enablement policy is inspected or edited in the capability matrix.',
    implications: 'Feature disables cascade from parent workflow groups to child capabilities for all projects within the selected domain.',
  }),
  makeAccessFieldHelp({
    key: 'features.toggle',
    label: 'Domain Feature Gate',
    destinationId: 'features',
    scopeLabel: 'Active domain',
    whatItDoes: 'Enables or disables an individual capability or parent category across every project inside the selected domain.',
    implications: 'Disabling a parent feature suspends dependent child capabilities even when child toggles remain checked. Changes require clicking Save domain feature policy.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.filters',
    label: 'User Directory Filters',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Filters loaded user accounts by search query, active/disabled status, assigned role, domain, or project scope.',
    implications: 'Filtering narrows the table view only and does not modify any user records or server-side permissions.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.columns',
    label: 'User Metadata Columns',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Toggles email, timestamps, and usage summary columns inside the Users table.',
    implications: 'Display-only table density control; full user metadata remains visible in the right Details inspector when a row is selected.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.subject',
    label: 'User Subject Identifier',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Unique identity key matching the subject claim or header passed by your identity provider on sign-in.',
    implications: 'Must match the upstream provider’s stable subject exactly; mismatched subjects prevent the incoming identity from inheriting these bindings.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.email',
    label: 'User Email',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Optional contact email stored on the user access record for operator identification and directory search.',
    implications: 'Used for display and directory filtering; authentication matches on Subject rather than email unless configured upstream.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.display_name',
    label: 'User Display Name',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Human-readable name shown across access tables, details inspectors, and audit views.',
    implications: 'Informational label only; changing display name preserves existing role bindings and session history.',
  }),
  makeAccessFieldHelp({
    key: 'access.users.bindings',
    label: 'Role bindings matrix',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Assigns one or more Global, Domain, Repository, or Project RBAC roles to this user.',
    implications: 'Role permissions are additive across scopes; grant the narrowest scope needed instead of global administrative roles.',
    options: [
      { value: 'viewer', label: 'Viewer', description: 'Read-only access to results, scripts, and dashboards within bound scopes.' },
      { value: 'editor', label: 'Editor', description: 'Author scripts, manage test plans/scenarios, and execute performance runs within bound scopes.' },
      { value: 'project_admin', label: 'Project Admin', description: 'Manage scoped settings, projects, secrets, redaction rules, and user role bindings across bound domains, repositories, or projects.' },
      { value: 'system_admin', label: 'System Admin', description: 'Full controller administration, authentication configuration, service accounts, and global access review.' },
    ],
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.filters',
    label: 'Service Account Filters',
    destinationId: 'accounts',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Filters automation accounts by keyword, active/disabled status, RBAC role, token scope, domain, or project.',
    implications: 'Does not revoke or alter credentials; use filters to audit keys scoped to specific projects or automation roles.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.preset',
    label: 'Service Account Purpose Preset',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Applies a starting combination of token capability scopes and default role posture tailored to common automation integrations.',
    implications: 'Review scopes and bound domains/projects after choosing a preset; broad system presets grant elevated permissions.',
    options: [
      ...PURPOSE_PRESETS.map(preset => ({
        value: preset.id,
        label: preset.label,
        description: preset.description,
      })),
      { value: 'custom', label: 'Custom', description: 'Manual capability scopes and RBAC bindings without preset defaults.' },
    ],
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.name',
    label: 'Service account name',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Descriptive identifier displayed in service-account tables, audit trails, and access review findings.',
    implications: 'Required on creation; pick a unique name reflecting the owning pipeline or integration.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.description',
    label: 'Service Account Description',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Documents why this automation principal exists, which pipeline uses it, and expected blast radius.',
    implications: 'Visible to operators reviewing rotation findings and governance audits.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.owner',
    label: 'Service Account Owner',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Team or human owner responsible for rotating and retiring this credential.',
    implications: 'Accounts without a named owner surface in the Access review unowned-accounts queue.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.contact',
    label: 'Owner contact email',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Email address used during access reviews and rotation escalation for this service account.',
    implications: 'Validated as an email address when provided; empty or unmonitored contacts delay urgent key revocations.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.scopes',
    label: 'Capability Scopes',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Restricts which API capability families a service-account token may invoke in addition to RBAC role checks.',
    implications: 'A request must pass both token scope and RBAC role checks; avoid automation:* outside tightly audited system automation.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.global_roles',
    label: 'Service Account Global Roles',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Assigns deployment-wide RBAC roles across all domains and projects for this automation principal.',
    implications: 'Prefer domain or project-scoped roles whenever automation targets a single workspace.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.scoped_roles',
    label: 'Scoped Service Account Roles',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Assigns domain, repository, or project-specific RBAC roles limiting where this key can read or mutate assets.',
    implications: 'Scoped roles enforce workspace isolation even if an API key is compromised.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.expires_at',
    label: 'Key Expiration Date',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Optional hard expiration timestamp after which requests presenting this key are automatically rejected.',
    implications: 'Expiring keys appear in Access review before cutoff; leave empty only when regular rotation intervals govern renewal.',
  }),
  makeAccessFieldHelp({
    key: 'access.accounts.rotation_days',
    label: 'Key Rotation Cadence',
    destinationId: 'create-account',
    scopeLabel: 'Entire deployment',
    bounds: 'Positive integer days (0 disables in edit mode)',
    whatItDoes: 'Target maximum age in days between service-account key rotations.',
    implications: 'Accounts exceeding this cadence or left without a rotation interval are flagged in Access review and topbar attention badges.',
  }),
  makeAccessFieldHelp({
    key: 'access.events.filters',
    label: 'Audit event filters',
    destinationId: 'events',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Filters controller audit events by actor subject, domain, project, action name, or outcome.',
    implications: 'Applies to live controller queries without altering historical audit records.',
  }),
  makeAccessFieldHelp({
    key: 'access.usage.window',
    label: 'Usage Attribution Window',
    destinationId: 'usage',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Controls the time range and sorting used to aggregate run counts, VUsers, and VUser-seconds per principal.',
    implications: 'Summarizes completed/active test execution attribution without altering quotas or user state.',
  }),
  makeAccessFieldHelp({
    key: 'access.review.queue',
    label: 'Access Review Triage Queue',
    destinationId: 'review',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Aggregates overdue key rotations, expiring keys, dormant users, unowned accounts, broad scopes, and recent denials.',
    implications: 'Use action links to jump directly into remediation in Users, Service accounts, or Audit events.',
  }),
  makeAccessFieldHelp({
    key: 'access.identity.users',
    label: 'Users directory',
    destinationId: 'users',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Displays interactive principals directory entries, current role assignments, account status, and last-seen activity.',
    implications: 'Use table filters and row selection to inspect or update user access and lifecycle controls.',
  }),
  makeAccessFieldHelp({
    key: 'access.identity.service_accounts',
    label: 'Service accounts',
    destinationId: 'accounts',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Displays non-human automation principals, token scopes, key expiry, and rotation cadence status.',
    implications: 'Rotating or disabling a service account immediately changes whether existing automation bearer tokens are accepted.',
  }),
  makeAccessFieldHelp({
    key: 'access.identity.review',
    label: 'Access review queue',
    destinationId: 'review',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Summarizes open identity and key hygiene findings across dormant users, unowned accounts, expiring credentials, and denials.',
    implications: 'Inspect flagged principals directly from the queue or refresh after remediation to confirm findings cleared.',
  }),
  makeAccessFieldHelp({
    key: 'access.governance.roles',
    label: 'Roles & access matrix',
    destinationId: 'roles',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Shows built-in RBAC role definitions, route-level operation permissions, current session effective grants, and the principal role preview.',
    implications: 'API keys and user bindings are bounded both by RBAC roles and any narrowed service-account token scopes.',
  }),
  makeAccessFieldHelp({
    key: 'access.simulator.principal',
    label: 'Role permissions preview',
    destinationId: 'roles',
    scopeLabel: 'Active project',
    whatItDoes: 'Simulates which role operations a user or service account would receive in the currently selected workspace scope.',
    implications: 'Role preview evaluates RBAC bindings only; account status, token scopes, and route policies still apply at request time.',
  }),
  makeAccessFieldHelp({
    key: 'access.governance.audit',
    label: 'Governance audit',
    destinationId: 'audit',
    scopeLabel: 'Entire deployment',
    whatItDoes: 'Queries and exports deployment-wide governance audit records across actors, projects, actions, statuses, and time ranges.',
    implications: 'Audit records are append-only controller history used for compliance review and access troubleshooting.',
  }),
])

export function getAccessFieldHelp(key: string): SettingsFieldHelp | undefined {
  return ACCESS_FIELD_HELP[key] ?? SETTINGS_FIELD_HELP[key]
}

const INTERACTIVE_SKIP_SELECTOR = 'button, a[href], [role="tab"]'

export function resolveAccessFieldFromEventTarget(
  target: EventTarget | null,
  fieldIdPrefix = '',
): SelectedSettingTarget | null {
  if (!(target instanceof HTMLElement)) return null
  const actionEl = target.closest(INTERACTIVE_SKIP_SELECTOR)
  if (actionEl && !actionEl.hasAttribute('data-setting-field')) {
    return null
  }
  const annotated = target.closest<HTMLElement>('[data-setting-field]')
  if (annotated) {
    const key = annotated.dataset.settingField
    if (key && (key in ACCESS_FIELD_HELP || key in SETTINGS_FIELD_HELP)) {
      const rowAttr = annotated.dataset.settingRowIndex
      const rowIndex = rowAttr !== undefined && rowAttr !== '' && Number.isInteger(Number(rowAttr))
        ? Number(rowAttr)
        : undefined
      return { key, rowIndex }
    }
  }
  return resolveSettingFieldFromEventTarget(target, fieldIdPrefix)
}

function summarizeActiveFilterCount(values: Record<string, string | undefined> | undefined): number {
  if (!values) return 0
  return Object.values(values).filter(v => Boolean(v && v.trim())).length
}

function isAccountTextFieldUnsaved(
  current: string,
  saved: string | undefined,
  dirty: boolean,
  mode: 'create' | 'edit',
): boolean {
  if (mode === 'edit') {
    return current.trim() !== (saved || '').trim()
  }
  if (!dirty) return false
  return saved !== undefined ? current.trim() !== saved.trim() : Boolean(current.trim())
}

function isAccountCountFieldUnsaved(
  current: number,
  saved: number | undefined,
  dirty: boolean,
  mode: 'create' | 'edit',
): boolean {
  if (mode === 'edit') {
    return current !== saved
  }
  if (!dirty) return false
  return saved !== undefined ? current !== saved : current > 0
}

export function describeAccessFieldValues(
  target: SelectedSettingTarget,
  context: AccessFieldValueContext,
): ResolvedSettingValueDetails {
  if (target.key in SETTINGS_FIELD_HELP) {
    const isDeploymentKey =
      !target.key.startsWith('personal.')
      && !target.key.startsWith('domain.')
      && !target.key.startsWith('project.')
    if (context.deploymentRestricted && isDeploymentKey) {
      if (target.key === 'auth.mode') {
        const runtimeMode = context.authStatus?.mode
        if (runtimeMode) {
          const hasOption = SETTINGS_FIELD_HELP['auth.mode']?.options?.some(opt => opt.value === runtimeMode)
          return {
            currentValueText: formatRuntimeAuthModeLabel(runtimeMode),
            defaultValueText: 'Dev Bypass',
            activeOptionValue: hasOption ? runtimeMode : undefined,
            unsaved: false,
            nonDefault: runtimeMode !== 'dev',
          }
        }
      }
      return {
        currentValueText: 'System admin required for policy edit',
        unsaved: false,
        nonDefault: false,
      }
    }
    return describeSelectedSettingValues(target, context)
  }

  if (target.key === 'features.domain') {
    const summary = context.featureSummary
    if (!summary || summary.loading) {
      return { currentValueText: summary?.loading ? 'Loading…' : 'Not loaded', unsaved: false, nonDefault: false }
    }
    return {
      currentValueText: summary.domainName || summary.domainId || 'Active domain',
      defaultValueText: 'Active domain',
      unsaved: false,
      nonDefault: false,
    }
  }

  if (target.key === 'features.toggle') {
    const summary = context.featureSummary
    if (!summary || summary.loading) {
      return { currentValueText: summary?.loading ? 'Loading…' : 'Not loaded', unsaved: false, nonDefault: false }
    }
    const text = summary.totalCount > 0
      ? `${summary.enabledCount}/${summary.totalCount} features enabled`
      : 'No features available'
    return {
      currentValueText: text,
      defaultValueText: `${summary.totalCount}/${summary.totalCount} enabled`,
      unsaved: summary.dirty,
      nonDefault: summary.disabledCount > 0,
    }
  }

  if (target.key === 'access.users.filters') {
    const activeCount = summarizeActiveFilterCount(context.userFilters)
    return {
      currentValueText: activeCount > 0 ? `${activeCount} filter${activeCount === 1 ? '' : 's'} active` : 'All users shown',
      defaultValueText: 'All users shown',
      unsaved: false,
      nonDefault: activeCount > 0,
    }
  }

  if (target.key === 'access.users.columns') {
    const expanded = Boolean(context.showUserMetadata)
    return {
      currentValueText: expanded ? 'All metadata columns' : 'Compact columns',
      defaultValueText: 'Compact columns',
      unsaved: false,
      nonDefault: expanded,
    }
  }

  if (
    target.key === 'access.users.subject'
    || target.key === 'access.users.email'
    || target.key === 'access.users.display_name'
    || target.key === 'access.users.bindings'
  ) {
    const draft = context.userDraft
    if (!draft) {
      return { currentValueText: 'Configured in editor', unsaved: false, nonDefault: false }
    }
    if (target.key === 'access.users.subject') {
      const saved = draft.mode === 'edit' ? draft.savedSubject : undefined
      const unsaved = draft.mode === 'edit' ? draft.subject.trim() !== (saved || '').trim() : Boolean(draft.subject.trim())
      return {
        currentValueText: formatCatalogText(draft.subject),
        savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(saved) : undefined,
        defaultValueText: 'Required',
        unsaved,
        nonDefault: Boolean(draft.subject.trim()),
      }
    }
    if (target.key === 'access.users.email') {
      const saved = draft.mode === 'edit' ? draft.savedEmail : undefined
      const unsaved = draft.mode === 'edit' ? draft.email.trim() !== (saved || '').trim() : Boolean(draft.email.trim())
      return {
        currentValueText: formatCatalogText(draft.email, 'None'),
        savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(saved, 'None') : undefined,
        defaultValueText: 'None',
        unsaved,
        nonDefault: Boolean(draft.email.trim()),
      }
    }
    if (target.key === 'access.users.display_name') {
      const saved = draft.mode === 'edit' ? draft.savedDisplayName : undefined
      const unsaved = draft.mode === 'edit' ? draft.displayName.trim() !== (saved || '').trim() : Boolean(draft.displayName.trim())
      return {
        currentValueText: formatCatalogText(draft.displayName, 'None'),
        savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(saved, 'None') : undefined,
        defaultValueText: 'None',
        unsaved,
        nonDefault: Boolean(draft.displayName.trim()),
      }
    }
    const label = `${draft.bindingCount} binding${draft.bindingCount === 1 ? '' : 's'}`
    const savedLabel = draft.savedBindingCount !== undefined
      ? `${draft.savedBindingCount} binding${draft.savedBindingCount === 1 ? '' : 's'}`
      : undefined
    return {
      currentValueText: label,
      savedValueText: draft.mode === 'edit' && draft.dirty && savedLabel ? savedLabel : undefined,
      defaultValueText: '0 bindings',
      unsaved: draft.dirty,
      nonDefault: draft.bindingCount > 0,
    }
  }

  if (target.key === 'access.accounts.filters') {
    const activeCount = summarizeActiveFilterCount(context.accountFilters)
    return {
      currentValueText: activeCount > 0 ? `${activeCount} filter${activeCount === 1 ? '' : 's'} active` : 'All service accounts shown',
      defaultValueText: 'All service accounts shown',
      unsaved: false,
      nonDefault: activeCount > 0,
    }
  }

  if (target.key.startsWith('access.accounts.')) {
    const draft = context.accountDraft
    if (!draft) {
      return { currentValueText: 'Configured in editor', unsaved: false, nonDefault: false }
    }
    switch (target.key) {
      case 'access.accounts.preset': {
        const matchedPreset = PURPOSE_PRESETS.find(preset => preset.id === draft.purpose)
        const defaultPreset = PURPOSE_PRESETS.find(preset => preset.id === 'ci')
        return {
          currentValueText: matchedPreset?.label || (draft.purpose ? formatCatalogText(draft.purpose, 'Custom') : 'Custom'),
          defaultValueText: defaultPreset?.label || 'CI runner',
          activeOptionValue: matchedPreset ? matchedPreset.id : (draft.purpose || 'custom'),
          unsaved: false,
          nonDefault: Boolean(draft.purpose && draft.purpose !== 'ci'),
        }
      }
      case 'access.accounts.name': {
        const unsaved = isAccountTextFieldUnsaved(draft.name, draft.savedName, draft.dirty, draft.mode)
        return {
          currentValueText: formatCatalogText(draft.name),
          savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(draft.savedName) : undefined,
          unsaved,
          nonDefault: Boolean(draft.name.trim()),
        }
      }
      case 'access.accounts.description': {
        const unsaved = isAccountTextFieldUnsaved(draft.description, draft.savedDescription, draft.dirty, draft.mode)
        return {
          currentValueText: formatCatalogText(draft.description, 'None'),
          savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(draft.savedDescription, 'None') : undefined,
          defaultValueText: 'None',
          unsaved,
          nonDefault: Boolean(draft.description.trim()),
        }
      }
      case 'access.accounts.owner': {
        const unsaved = isAccountTextFieldUnsaved(draft.owner, draft.savedOwner, draft.dirty, draft.mode)
        return {
          currentValueText: formatCatalogText(draft.owner, 'Unassigned'),
          savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(draft.savedOwner, 'Unassigned') : undefined,
          defaultValueText: 'Unassigned',
          unsaved,
          nonDefault: Boolean(draft.owner.trim()),
        }
      }
      case 'access.accounts.contact': {
        const unsaved = isAccountTextFieldUnsaved(draft.contact, draft.savedContact, draft.dirty, draft.mode)
        return {
          currentValueText: formatCatalogText(draft.contact, 'None'),
          savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(draft.savedContact, 'None') : undefined,
          defaultValueText: 'None',
          unsaved,
          nonDefault: Boolean(draft.contact.trim()),
        }
      }
      case 'access.accounts.scopes':
        return {
          currentValueText: `${draft.scopeCount} scope${draft.scopeCount === 1 ? '' : 's'}`,
          savedValueText: draft.mode === 'edit' && draft.savedScopeCount !== undefined && draft.scopeCount !== draft.savedScopeCount
            ? `${draft.savedScopeCount} scope${draft.savedScopeCount === 1 ? '' : 's'}`
            : undefined,
          unsaved: isAccountCountFieldUnsaved(draft.scopeCount, draft.savedScopeCount, draft.dirty, draft.mode),
          nonDefault: draft.scopeCount > 0,
        }
      case 'access.accounts.global_roles':
        return {
          currentValueText: `${draft.globalRoleCount} global role${draft.globalRoleCount === 1 ? '' : 's'}`,
          savedValueText: draft.mode === 'edit' && draft.savedGlobalRoleCount !== undefined && draft.globalRoleCount !== draft.savedGlobalRoleCount
            ? `${draft.savedGlobalRoleCount} global role${draft.savedGlobalRoleCount === 1 ? '' : 's'}`
            : undefined,
          defaultValueText: '0 global roles',
          unsaved: isAccountCountFieldUnsaved(draft.globalRoleCount, draft.savedGlobalRoleCount, draft.dirty, draft.mode),
          nonDefault: draft.globalRoleCount > 0,
        }
      case 'access.accounts.scoped_roles':
        return {
          currentValueText: `${draft.scopedRoleCount} scoped binding${draft.scopedRoleCount === 1 ? '' : 's'}`,
          savedValueText: draft.mode === 'edit' && draft.savedScopedRoleCount !== undefined && draft.scopedRoleCount !== draft.savedScopedRoleCount
            ? `${draft.savedScopedRoleCount} scoped binding${draft.savedScopedRoleCount === 1 ? '' : 's'}`
            : undefined,
          defaultValueText: '0 scoped bindings',
          unsaved: isAccountCountFieldUnsaved(draft.scopedRoleCount, draft.savedScopedRoleCount, draft.dirty, draft.mode),
          nonDefault: draft.scopedRoleCount > 0,
        }
      case 'access.accounts.expires_at': {
        const unsaved = isAccountTextFieldUnsaved(draft.expiresAt, draft.savedExpiresAt, draft.dirty, draft.mode)
        return {
          currentValueText: formatCatalogText(draft.expiresAt, 'No expiration'),
          savedValueText: draft.mode === 'edit' && unsaved ? formatCatalogText(draft.savedExpiresAt, 'No expiration') : undefined,
          defaultValueText: 'No expiration',
          unsaved,
          nonDefault: Boolean(draft.expiresAt.trim()),
        }
      }
      case 'access.accounts.rotation_days': {
        const baseline = draft.mode === 'create'
          ? (draft.savedRotationDays || '90')
          : (draft.savedRotationDays || '')
        const trimmed = draft.rotationDays.trim()
        const formatted = trimmed && trimmed !== '0' ? `${trimmed} days` : 'Not scheduled'
        const savedTrimmed = baseline.trim()
        const savedFormatted = savedTrimmed && savedTrimmed !== '0' ? `${savedTrimmed} days` : 'Not scheduled'
        const unsaved = draft.mode === 'edit'
          ? trimmed !== savedTrimmed
          : draft.dirty && trimmed !== savedTrimmed
        return {
          currentValueText: formatted,
          savedValueText: draft.mode === 'edit' && unsaved ? savedFormatted : undefined,
          defaultValueText: draft.mode === 'create' ? savedFormatted : 'Not scheduled',
          unsaved,
          nonDefault: draft.mode === 'edit'
            ? Boolean(trimmed && trimmed !== '0')
            : trimmed !== savedTrimmed,
        }
      }
    }
  }

  if (target.key === 'access.events.filters') {
    const activeCount = summarizeActiveFilterCount(context.activityFilters)
    return {
      currentValueText: activeCount > 0 ? `${activeCount} filter${activeCount === 1 ? '' : 's'} active` : 'All events shown',
      defaultValueText: 'All events shown',
      unsaved: false,
      nonDefault: activeCount > 0,
    }
  }

  if (target.key === 'access.usage.window') {
    return {
      currentValueText: context.usageWindowLabel || 'All recorded activity',
      defaultValueText: 'All recorded activity',
      unsaved: false,
      nonDefault: Boolean(context.usageWindowLabel && context.usageWindowLabel !== 'All recorded activity'),
    }
  }

  if (target.key === 'access.review.queue' || target.key === 'access.identity.review') {
    const attention = context.reviewSummary?.totalAttention ?? context.accessCounts?.reviewAttention ?? 0
    return {
      currentValueText: attention > 0 ? `${attention} item${attention === 1 ? '' : 's'} needing review` : 'Clear',
      defaultValueText: 'Clear',
      unsaved: false,
      nonDefault: attention > 0,
    }
  }

  if (target.key === 'access.identity.users') {
    const count = context.accessCounts?.users
    return {
      currentValueText: typeof count === 'number' ? `${count} user${count === 1 ? '' : 's'}` : 'Loaded in directory',
      unsaved: Boolean(context.userDraft?.dirty),
      nonDefault: false,
    }
  }

  if (target.key === 'access.identity.service_accounts') {
    const count = context.accessCounts?.accounts
    return {
      currentValueText: typeof count === 'number' ? `${count} service account${count === 1 ? '' : 's'}` : 'Loaded in directory',
      unsaved: Boolean(context.accountDraft?.dirty),
      nonDefault: false,
    }
  }

  if (target.key === 'access.governance.roles') {
    return {
      currentValueText: 'Built-in RBAC reference & effective grants',
      unsaved: false,
      nonDefault: false,
    }
  }

  if (target.key === 'access.simulator.principal') {
    return {
      currentValueText: context.selectedProject?.name || context.selectedDomain?.name || 'Global scope',
      defaultValueText: 'Active project & domain',
      unsaved: false,
      nonDefault: false,
    }
  }

  if (target.key === 'access.governance.audit') {
    const count = context.auditEventCount
    return {
      currentValueText: typeof count === 'number'
        ? `${count} recent event${count === 1 ? '' : 's'}`
        : 'Recent security & policy audit trail',
      unsaved: false,
      nonDefault: false,
    }
  }

  return { currentValueText: 'Configured in panel', unsaved: false, nonDefault: false }
}

export function isAccessWorkspaceView(value: string): value is AccessView {
  return (ACCESS_VIEWS as readonly string[]).includes(value)
}
