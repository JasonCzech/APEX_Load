import { describe, expect, it } from 'vitest'
import { resolveScriptBuilderHelpTopic } from './scriptBuilderHelpCatalog'
import type { AuthoringComponent, AuthoringTemplate, StoredScript } from '../types'
import type { AuthoringImportSurface } from '../types/scriptImports'

describe('resolveScriptBuilderHelpTopic', () => {
  const sampleScript: StoredScript = {
    id: 'scr-1',
    name: 'Checkout Baseline',
    protocol: 'http',
    version: '3',
    created_at: '2026-11-01T00:00:00Z',
    scenario_count: 2,
    authoring_health: {
      score: 65,
      status: 'blocked',
      inputs: [
        { key: 'secrets', status: 'blocker', summary: 'Missing API token binding' },
        { key: 'checks', status: 'warning', summary: 'No response SLA set' },
        { key: 'parse', status: 'pass', summary: 'Valid DSL' },
      ],
    },
  }

  const sampleTemplate: AuthoringTemplate = {
    id: 'tpl-auth',
    name: 'OAuth Checkout',
    protocol: 'http',
    use_case: 'api_checkout',
    description: 'Signed API checkout flow.',
    recommended_scenario: { vusers: 25, duration: '5m' },
    script: {
      name: 'OAuth Checkout',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://{{env.API_HOST}}' },
      actions: [
        {
          name: 'Auth',
          type: 'http_request',
          target: '/token',
          headers: { Authorization: 'Bearer {{secret.api_key}}' },
        },
      ],
    },
  }

  const sampleComponent: AuthoringComponent = {
    id: 'blk-login',
    kind: 'auth_flow',
    name: 'OIDC Login',
    protocols: ['http', 'browser'],
    summary: 'Sign-in flow returning bearer token.',
    tags: ['oidc', 'auth'],
  }

  const sampleImportSurface: AuthoringImportSurface = {
    id: 'imp-yaml',
    title: 'Swagger / OpenAPI YAML',
    description: 'Import OpenAPI 3 definitions into HTTP requests.',
    badge: 'API',
    category: 'APIs',
    order: 1,
    launcher: 'yaml',
    visible: true,
    modes: [{ id: 'single', label: 'Single flow', description: 'One linear script', default: true }],
  }

  it('resolves static hub workflows and returns null for unknown or empty keys', () => {
    expect(resolveScriptBuilderHelpTopic(null)).toBeNull()
    expect(resolveScriptBuilderHelpTopic('unknown.topic')).toBeNull()
    const workflow = resolveScriptBuilderHelpTopic('workflow.record')
    expect(workflow?.title).toBe('Recording Studio')
    expect(workflow?.docsHref).toContain('recording-and-correlation')
  })

  it('resolves copy rows with accurate authoring health blocker and warning counts', () => {
    const topic = resolveScriptBuilderHelpTopic('copy.row:scr-1', { scripts: [sampleScript] })
    expect(topic).not.toBeNull()
    expect(topic?.title).toBe('Checkout Baseline')
    expect(topic?.points?.join(' ')).toContain('1 blocker')
    expect(topic?.points?.join(' ')).toContain('1 warning')
    expect(topic?.points?.join(' ')).toContain('2 scenarios')
  })

  it('resolves starter templates, reusable blocks, blank editors, and import surfaces', () => {
    const templateTopic = resolveScriptBuilderHelpTopic('create.template:tpl-auth', { templates: [sampleTemplate] })
    expect(templateTopic?.eyebrow).toContain('Starter template · HTTP')
    expect(templateTopic?.points?.join(' ')).toContain('25 VUsers / 5m')
    expect(templateTopic?.points?.join(' ')).toContain('env.API_HOST')
    expect(templateTopic?.points?.join(' ')).toContain('secret.api_key')
    expect(templateTopic?.relatedLinks?.[0]?.href).toContain('secrets')

    const blockTopic = resolveScriptBuilderHelpTopic('create.block:blk-login', { components: [sampleComponent] })
    expect(blockTopic?.title).toBe('OIDC Login')
    expect(blockTopic?.points?.join(' ')).toContain('http, browser')

    const editorTopic = resolveScriptBuilderHelpTopic('create.editor:ed-http', {
      editors: [{ id: 'ed-http', type: 'HTTP', name: 'HTTP Blank', description: 'Start from an empty HTTP script.' }],
    })
    expect(editorTopic?.title).toBe('HTTP Blank')

    const importTopic = resolveScriptBuilderHelpTopic('import.surface:imp-yaml', { importSurfaces: [sampleImportSurface] })
    expect(importTopic?.title).toBe('Swagger / OpenAPI YAML')
    expect(importTopic?.points?.join(' ')).toContain('Single flow')
    expect(importTopic?.docsHref).toContain('imports')

    const allCategory = resolveScriptBuilderHelpTopic('import.cat:all', { importSurfaces: [sampleImportSurface] })
    expect(allCategory?.title).toBe('All source formats')
    const apiCategory = resolveScriptBuilderHelpTopic('import.cat:APIs', { importSurfaces: [sampleImportSurface] })
    expect(apiCategory?.summary).toContain('Swagger / OpenAPI YAML')
  })
})
