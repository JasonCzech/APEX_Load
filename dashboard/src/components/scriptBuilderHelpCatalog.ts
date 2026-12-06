import type { AuthoringComponent, AuthoringTemplate, StoredScript } from '../types'
import type { AuthoringImportSurface } from '../types/scriptImports'
import { formatImportLimitBytes, IMPORT_MAX_FILE_BYTES } from '../utils/importSizeLimits'
import { resolveImportGuide } from './importGuides'
import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export interface ScriptBuilderHelpContext {
  scripts?: readonly StoredScript[]
  templates?: readonly AuthoringTemplate[]
  components?: readonly AuthoringComponent[]
  importSurfaces?: readonly AuthoringImportSurface[]
  editors?: readonly { id: string; type: string; name: string; description: string }[]
}

const STATIC_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'workflow.existing': {
    id: 'workflow.existing',
    eyebrow: 'Script builder · Workflow',
    title: 'Copy workflow',
    summary: 'Clone any saved script in the active project into an independent draft with fresh revision history.',
    points: [
      'Inspect authoring health, blocker counts, and scenario usage before copying.',
      'Changes in the copy do not alter the original script or already-released scenarios.',
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Script authoring guide',
  },
  'workflow.start-new': {
    id: 'workflow.start-new',
    eyebrow: 'Script builder · Workflow',
    title: 'Create workflow',
    summary: 'Start a new draft from a Starter template, a Blank or assisted protocol editor, or a Reusable block.',
    points: [
      'Blank & assisted editors open a clean protocol workspace (HTTP, Web/Browser, SOAP, gRPC, WebSocket, Database, Network, JMS, Kafka).',
      'Starter templates pre-populate assertions, parameters, and suggested VUser/duration defaults.',
    ],
    docsHref: '#/docs?guide=user-guide&article=authoring',
    docsLabel: 'Script authoring guide',
  },
  'workflow.source': {
    id: 'workflow.source',
    eyebrow: 'Script builder · Workflow',
    title: 'Import workflow',
    summary: 'Generate or assess scripts from OpenAPI, Postman, Bruno, HAR captures, JMeter plans, LoadRunner archives, and legacy exports.',
    points: [
      'Two-stage importers run lossless validation and guided repair before saving anything to your project.',
      'Sources under Reviews inspect compatibility and correlation needs without creating runnable scripts.',
    ],
    relatedLinks: [
      { label: 'Shared assets → Secrets', href: '#/shared-assets?section=secrets' },
    ],
    docsHref: '#/docs?guide=user-guide&article=imports',
    docsLabel: 'Import & authoring guide',
  },
  'workflow.record': {
    id: 'workflow.record',
    eyebrow: 'Script builder · Recorder',
    title: 'Recording Studio',
    summary: 'Capture live user journeys in Chromium, route traffic through the HTTP proxy, or capture from phones and tablets.',
    points: [
      'Generates ranked CSS/role/text selectors with replay self-healing and optional companion HTTP scripts.',
      'Lets you scrub credentials, group transactions, and verify one iteration before saving.',
    ],
    docsHref: '#/docs?guide=user-guide&article=replay&section=recording-and-correlation',
    docsLabel: 'Recording & correlation guide',
  },
  'copy.search': {
    id: 'copy.search',
    eyebrow: 'Copy · Filter',
    title: 'Search scripts',
    summary: 'Filter saved scripts by script name, protocol, version, health score, release tag, or scenario count.',
    points: [
      'Matching runs client-side across the loaded library rows and updates the visible count immediately.',
      'Use Reset to clear search, protocol, and health filters together.',
    ],
  },
  'copy.protocol': {
    id: 'copy.protocol',
    eyebrow: 'Copy · Filter',
    title: 'Protocol filter',
    summary: 'Restrict the Copy table to scripts built for a single execution protocol (such as HTTP, Browser, SOAP, gRPC, Kafka, or JMS).',
  },
  'copy.health': {
    id: 'copy.health',
    eyebrow: 'Copy · Filter',
    title: 'Health filter',
    summary: 'Filter scripts by authoring readiness status (Ready, Warnings, Blocked, or Not scored).',
    points: [
      'Scripts marked Blocked have missing credential bindings or unresolved validation issues you will want to repair after copying.',
    ],
  },
  'copy.reset': {
    id: 'copy.reset',
    eyebrow: 'Copy · Filter',
    title: 'Reset filters',
    summary: 'Clears the search query, Protocol, and Health dropdowns and returns sorting to Script name (A–Z).',
  },
  'copy.migrate-secrets': {
    id: 'copy.migrate-secrets',
    eyebrow: 'Copy · Credentials',
    title: 'Import detected credential values',
    summary: 'Admin-only create option that seeds missing project secret bindings when cloning a script with detected literal credentials.',
    points: [
      'Create-only: existing project secrets under Shared assets → Secrets are never overwritten.',
    ],
    relatedLinks: [
      { label: 'Shared assets → Secrets', href: '#/shared-assets?section=secrets' },
    ],
  },
  'copy.col.name': {
    id: 'copy.col.name',
    eyebrow: 'Copy · Sort column',
    title: 'Script column',
    summary: 'Sorts alphabetically by script name. Displays the protocol badge, draft version, and reference key.',
  },
  'copy.col.health': {
    id: 'copy.col.health',
    eyebrow: 'Copy · Sort column',
    title: 'Health column',
    summary: 'Sorts by authoring health status and score, showing blocker and warning counts beside each badge.',
  },
  'copy.col.usage': {
    id: 'copy.col.usage',
    eyebrow: 'Copy · Sort column',
    title: 'Usage column',
    summary: 'Sorts by the number of scenarios referencing this script so you can identify canonical baselines.',
  },
  'copy.col.releases': {
    id: 'copy.col.releases',
    eyebrow: 'Copy · Sort column',
    title: 'Run releases column',
    summary: 'Sorts by associated scenario release count and lists release labels linked to this script.',
  },
  'copy.col.created': {
    id: 'copy.col.created',
    eyebrow: 'Copy · Sort column',
    title: 'Created column',
    summary: 'Sorts by initial script creation date.',
  },
  'copy.col.last_run': {
    id: 'copy.col.last_run',
    eyebrow: 'Copy · Sort column',
    title: 'Last run column',
    summary: 'Sorts by the timestamp of the most recent test execution using this script.',
  },
  'create.cat.templates': {
    id: 'create.cat.templates',
    eyebrow: 'Create · Category',
    title: 'Starter templates',
    summary: 'Pre-configured protocol scripts with baseline assertions, suggested scenario VUsers/durations, and required secret/env references.',
    points: [
      'Click Use on any template row to open an editable draft populated with those steps.',
    ],
  },
  'create.cat.editors': {
    id: 'create.cat.editors',
    eyebrow: 'Create · Category',
    title: 'Blank & assisted editors',
    summary: 'Clean protocol editors for building API, Web/Browser, SOAP, Java-over-HTTP, WebSocket, gRPC, Database, Network, JMS, or Kafka scripts from scratch.',
  },
  'create.cat.blocks': {
    id: 'create.cat.blocks',
    eyebrow: 'Create · Category',
    title: 'Reusable blocks',
    summary: 'Modular authentication flows, setup/teardown blocks, and request groups you can compose into new scripts or insert into existing ones.',
  },
  'import.search': {
    id: 'import.search',
    eyebrow: 'Import · Filter',
    title: 'Find a source format',
    summary: 'Search source importers by format name, file extension, protocol, or legacy tool (for example HAR, OpenAPI, Bruno, JMeter, or VuGen).',
  },
  'import.clear': {
    id: 'import.clear',
    eyebrow: 'Import · Filter',
    title: 'Clear search',
    summary: 'Clears the importer search query and restores the active category list.',
  },
  'import.cat.all': {
    id: 'import.cat.all',
    eyebrow: 'Import · Category',
    title: 'All source formats',
    summary: 'Lists every enabled contract importer, traffic capture converter, legacy migration wizard, and architecture review tool.',
    points: [
      'Use category tabs to narrow by source family or search by extension, protocol, or legacy tool name.',
      'Hover or focus any row to inspect limits, accepted file types, and watch-outs before launching.',
    ],
  },
}

function extractTemplateRefs(template: AuthoringTemplate): string[] {
  const content = JSON.stringify(template.script || {})
  const refs = new Set<string>()
  const pattern = /\{\{(env|secret)\.([A-Za-z0-9_.-]+)[^}]*\}\}/g
  let match: RegExpExecArray | null
  while ((match = pattern.exec(content)) !== null) {
    refs.add(`${match[1]}.${match[2]}`)
  }
  return Array.from(refs).sort((a, b) => a.localeCompare(b))
}

export function resolveScriptBuilderHelpTopic(
  topicKey: string | null | undefined,
  context: ScriptBuilderHelpContext = {},
): WorkspaceHelpTopic | null {
  if (!topicKey) return null
  if (STATIC_TOPICS[topicKey]) {
    return STATIC_TOPICS[topicKey]
  }

  if (topicKey.startsWith('copy.row:')) {
    const id = topicKey.slice('copy.row:'.length)
    const script = context.scripts?.find(item => item.id === id)
    if (!script) return null
    const healthInputs = script.authoring_health?.inputs || []
    const blockers = healthInputs.filter(input => input.status === 'blocker').length
    const warnings = healthInputs.filter(input => input.status === 'warning').length
    const status = (script.authoring_health?.status || 'not scored').replace(/_/g, ' ')
    const points = [
      `Protocol: ${script.protocol.toUpperCase()} · Draft version: v${script.version || '—'}`,
      `Authoring health: ${status}${blockers > 0 ? ` (${blockers} blocker${blockers === 1 ? '' : 's'})` : ''}${warnings > 0 ? ` (${warnings} warning${warnings === 1 ? '' : 's'})` : ''}`,
      `Used by ${script.scenario_count || 0} scenario${(script.scenario_count || 0) === 1 ? '' : 's'}.`,
    ]
    return {
      id: topicKey,
      eyebrow: 'Copy · Script baseline',
      title: script.name,
      summary: 'Copies this script into an independent draft without modifying the original or releasing scenarios.',
      points,
      docsHref: '#/docs?guide=user-guide&article=authoring',
      docsLabel: 'Script authoring guide',
    }
  }

  if (topicKey.startsWith('create.template:')) {
    const id = topicKey.slice('create.template:'.length)
    const template = context.templates?.find(item => item.id === id)
    if (!template) return null
    const refs = extractTemplateRefs(template)
    const scenarioText = template.recommended_scenario
      ? `${template.recommended_scenario.vusers || 1} VUsers / ${template.recommended_scenario.duration || 'script default'}`
      : 'Not specified (defaults to script pacing)'
    return {
      id: topicKey,
      eyebrow: `Starter template · ${template.protocol.toUpperCase()}`,
      title: template.name.trim() || 'Starter template',
      summary: template.description || 'Seed a new draft with baseline requests, checks, and runtime settings.',
      points: [
        `Use case: ${template.use_case.replace(/_/g, ' ')}`,
        `Recommended scenario: ${scenarioText}`,
        refs.length > 0
          ? `Required references: ${refs.join(', ')}`
          : 'No pre-bound env or secret placeholders required before opening.',
      ],
      relatedLinks: refs.some(ref => ref.startsWith('secret.'))
        ? [{ label: 'Shared assets → Secrets', href: '#/shared-assets?section=secrets' }]
        : undefined,
      docsHref: '#/docs?guide=user-guide&article=authoring',
      docsLabel: 'Script authoring guide',
    }
  }

  if (topicKey.startsWith('create.editor:')) {
    const id = topicKey.slice('create.editor:'.length)
    const editor = context.editors?.find(item => item.id === id)
    if (!editor) return null
    return {
      id: topicKey,
      eyebrow: `Blank editor · ${editor.type}`,
      title: editor.name,
      summary: editor.description,
      points: [
        'Opens a clean draft where you can author actions, extractors, assertions, datasets, and runtime settings.',
        'Run a 1-VUser Debug pass after adding your first step to confirm connectivity and response checks.',
      ],
      docsHref: '#/docs?guide=user-guide&article=authoring',
      docsLabel: 'Script authoring guide',
    }
  }

  if (topicKey.startsWith('create.block:')) {
    const id = topicKey.slice('create.block:'.length)
    const component = context.components?.find(item => item.id === id)
    if (!component) return null
    return {
      id: topicKey,
      eyebrow: `Reusable block · ${component.kind.replace(/_/g, ' ')}`,
      title: component.name,
      summary: component.summary,
      points: [
        `Supported protocols: ${component.protocols.includes('*') ? 'All protocols' : component.protocols.join(', ')}`,
        component.tags?.length ? `Tags: ${component.tags.join(', ')}` : 'Click Compose to start a script draft with this block.',
      ],
      docsHref: '#/docs?guide=user-guide&article=authoring',
      docsLabel: 'Script authoring guide',
    }
  }

  if (topicKey.startsWith('import.cat:')) {
    const category = topicKey.slice('import.cat:'.length)
    if (category === 'all') {
      return STATIC_TOPICS['import.cat.all']
    }
    const matching = context.importSurfaces?.filter(surface => surface.category === category) || []
    return {
      id: topicKey,
      eyebrow: 'Import · Category',
      title: category,
      summary: category === 'Reviews'
        ? 'Inspect legacy source assets for protocol signals, correlation readiness, and migration posture without saving a script.'
        : `Includes ${matching.length} source format${matching.length === 1 ? '' : 's'}: ${matching.map(item => item.title).join(', ')}.`,
      points: [
        'Hover or focus any row in the table to view accepted extensions, size limits, and conversion watch-outs.',
      ],
      docsHref: '#/docs?guide=user-guide&article=imports',
      docsLabel: 'Import & authoring guide',
    }
  }

  if (topicKey.startsWith('import.surface:')) {
    const id = topicKey.slice('import.surface:'.length)
    const surface = context.importSurfaces?.find(item => item.id === id || item.launcher === id)
    if (!surface) return null
    const guide = resolveImportGuide(surface.launcher)
    const maxLimit = formatImportLimitBytes(IMPORT_MAX_FILE_BYTES[guide.sizeKind])
    const modeSummary = surface.modes?.length
      ? `Available modes: ${surface.modes.map(mode => `${mode.label} (${mode.description})`).join(' · ')}`
      : null
    return {
      id: topicKey,
      eyebrow: `Import · ${surface.category}`,
      title: surface.title,
      summary: surface.description,
      points: [
        `Accepted: ${guide.extensions} (max ${maxLimit})`,
        `Target protocols: ${guide.targetProtocols}`,
        ...(modeSummary ? [modeSummary] : []),
        ...guide.pitfalls,
      ],
      relatedLinks: [
        { label: 'Shared assets → Secrets', href: '#/shared-assets?section=secrets' },
      ],
      docsHref: surface.launcher === 'enterprise_archive'
        ? '#/docs?guide=user-guide&article=lr-web'
        : '#/docs?guide=user-guide&article=imports',
      docsLabel: surface.launcher === 'enterprise_archive' ? 'LoadRunner import guide' : 'Import & authoring guide',
    }
  }

  return null
}
