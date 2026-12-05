import type { SharedAssetsSection } from './sharedAssetsNavigation'
import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const SHARED_ASSETS_DEFAULT_HELP_TOPIC: WorkspaceHelpTopic = {
  id: 'shared-assets-overview',
  eyebrow: 'Shared assets guide',
  title: 'Reusable data, credentials, and authoring rules',
  summary:
    'Everything on this page is shared across scripts and scenarios in the selected project (or overridden per application for secrets).',
  points: [
    'Use Test data to manage snapshot data pools and bounded project live tables.',
    'Configure {{secret.NAME}} credentials under Secrets so scripts never embed plaintext tokens.',
    'Review where each pool, ruleset, object repository, or block is referenced before archiving or deleting.',
  ],
  relatedLinks: [
    { label: 'Script library', href: '#/scripts' },
    { label: 'Scenario library', href: '#/tests' },
    { label: 'Repository catalog', href: '#/repository' },
  ],
  docsHref: '#/docs?guide=user-guide&article=authoring',
  docsLabel: 'Shared assets & authoring guide',
}

const SHARED_ASSETS_SECTION_HELP: Record<SharedAssetsSection, WorkspaceHelpTopic> = {
  'test-data': {
    id: 'shared-assets-test-data',
    eyebrow: 'Test data',
    title: 'Data pools and project live tables',
    summary:
      'Snapshot pools copy rows when a test starts (`{{data.alias.column}}`). Project live tables keep bounded shared rows across concurrent virtual users and runs.',
    points: [
      'Scripts link data pools and live tables; a scenario\'s Data step lists what its scripts read.',
      'Import CSV or JSON files with dry-run validation before committing changes.',
    ],
    relatedLinks: [
      { label: 'Scenario data step', href: '#/tests?view=builder&step=data' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Data & parameterization guide',
  },
  secrets: {
    id: 'shared-assets-secrets',
    eyebrow: 'Credentials',
    title: 'Project and application secrets',
    summary:
      'Secrets bind named placeholders (`{{secret.NAME}}`) to encrypted storage or configured external key vaults. Application-scoped values override matching project secrets.',
    points: [
      'Switch scope above the table to manage Project defaults vs. Application overrides.',
      'Secret values are write-only; rotated secrets take effect on the next started run.',
    ],
    relatedLinks: [
      { label: 'Import credential policy', href: '#/access?setting=imports' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=data',
    docsLabel: 'Parameters, data & secrets guide',
  },
  'correlation-rules': {
    id: 'shared-assets-correlation-rules',
    eyebrow: 'Correlation rules',
    title: 'Saved dynamic value extractors',
    summary:
      'Store reusable regex, JSONPath, XPath, or header extraction rules learned from recordings or imports and apply them to scripts with diff previews.',
    points: [
      'Preview matches before applying so existing extractors are never overwritten unexpectedly.',
      'Inspect applied scripts before removing a ruleset.',
    ],
    relatedLinks: [
      { label: 'Recording Studio', href: '#/scripts?mode=record' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Correlation guide',
  },
  'object-repositories': {
    id: 'shared-assets-object-repositories',
    eyebrow: 'Object repositories',
    title: 'Shared UI selector catalogs',
    summary:
      'Centralize multi-candidate CSS, XPath, role, and text selectors for browser scripts and promote self-healed candidates discovered during replay.',
    points: [
      'Promote high-confidence self-healed locators so future browser runs stay resilient.',
    ],
    relatedLinks: [
      { label: 'Recording Studio', href: '#/scripts?mode=record' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Browser scripting guide',
  },
  'saved-blocks': {
    id: 'shared-assets-saved-blocks',
    eyebrow: 'Saved blocks',
    title: 'Reusable script action blocks',
    summary:
      'Save authenticated login flows, shared setup requests, or teardown steps so scripts compose standard building blocks across a project.',
    points: [
      'Open the Script builder Create tab to insert saved blocks into new scripts.',
    ],
    relatedLinks: [
      { label: 'Script builder', href: '#/scripts?mode=create&workflow=start-new&category=blocks' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Reusable blocks guide',
  },
  'recording-profiles': {
    id: 'shared-assets-recording-profiles',
    eyebrow: 'Recording profiles',
    title: 'Project recording defaults',
    summary:
      'Manage reusable host filters, HTTP script level, resource exclusions, cookie handling, and automatic correlation rules selected by Recording Studio.',
    points: [
      'Updates here apply automatically whenever authors pick the profile in Recording Studio.',
    ],
    relatedLinks: [
      { label: 'Recording Studio', href: '#/scripts?mode=record' },
      { label: 'Script library', href: '#/scripts' },
    ],
    docsHref: '#/docs?guide=user-guide&article=recording-profiles',
    docsLabel: 'Recording profiles guide',
  },
}

export function getSharedAssetsHelpTopic(section: SharedAssetsSection): WorkspaceHelpTopic {
  return SHARED_ASSETS_SECTION_HELP[section] ?? SHARED_ASSETS_DEFAULT_HELP_TOPIC
}
