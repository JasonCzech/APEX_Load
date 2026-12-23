// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { DraftJSONReview, ImportedRuntimeParityReview, ImportReviewCommitPanel, SourceMappingReviewDocument } from './ScriptImportReviewView'
import { formatParityAreaButtonLabel } from './scriptEditorRuntimeSettingsModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('DraftJSONReview', () => {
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

  const baseline: ScriptDefinition = {
    name: 'Baseline',
    version: '1.0.0',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    actions: [],
  }
  const current: ScriptDefinition = {
    name: 'Current',
    version: '1.0.0',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    actions: [],
  }

  async function renderReview(jsonTextLength = 100) {
    await act(async () => {
      root.render(<DraftJSONReview reviewBaselineScript={baseline} script={current} jsonTextLength={jsonTextLength} />)
    })
  }

  async function expandReview() {
    const details = container.querySelector('details') as HTMLDetailsElement
    await act(async () => {
      details.open = true
      details.dispatchEvent(new Event('toggle'))
    })
  }

  it('does not render either JSON preview while collapsed', async () => {
    await renderReview()

    expect(container.querySelectorAll('pre')).toHaveLength(0)
    expect(container.textContent).not.toContain('Baseline')
    expect(container.textContent).not.toContain('Current')
  })

  it('renders both JSON previews only after expansion', async () => {
    await renderReview()
    await expandReview()

    const previews = Array.from(container.querySelectorAll('pre')).map(element => element.textContent)
    expect(previews).toHaveLength(2)
    expect(previews[0]).toContain('Baseline')
    expect(previews[1]).toContain('Current')
  })

  it('keeps oversized scripts out of the DOM after expansion', async () => {
    await renderReview(250_001)
    await expandReview()

    expect(container.querySelectorAll('pre')).toHaveLength(0)
    expect(container.textContent).toContain('Script too large to preview inline.')
  })

  it('derives live script size lazily when jsonTextLength is omitted', async () => {
    const grownCurrent: ScriptDefinition = {
      ...current,
      actions: [{ name: 'Large', type: 'GET', method: 'GET', target: `/${'a'.repeat(260_000)}` }],
    }
    await act(async () => {
      root.render(<DraftJSONReview reviewBaselineScript={baseline} script={grownCurrent} />)
    })
    await expandReview()
    expect(container.querySelectorAll('pre')).toHaveLength(0)
    expect(container.textContent).toContain('Script too large to preview inline.')

    const largeBaseline: ScriptDefinition = {
      ...baseline,
      actions: [{ name: 'Huge baseline', type: 'GET', method: 'GET', target: `/${'b'.repeat(260_000)}` }],
    }
    await act(async () => {
      root.render(<DraftJSONReview reviewBaselineScript={largeBaseline} script={current} />)
    })
    const previews = Array.from(container.querySelectorAll('pre')).map(element => element.textContent)
    expect(previews).toHaveLength(1)
    expect(previews[0]).toContain('Current')
    expect(container.textContent).toContain('Script too large to preview inline.')
  })
})

const script: ScriptDefinition = { name: 'Recorded HTTP output', version: '1', protocol: 'http', config: { base_url: '' }, actions: [], metadata: { import: { source: 'har', preserved: { recording_environment: { version: 1, observation_source: 'agent_reported', engine: 'chromium', emulated: false, physical_device_qualification: 'unverified' } } } } }

describe('saved recording environment review', () => {
  let container: HTMLDivElement, root: Root
  beforeEach(() => { container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container) })
  afterEach(() => { act(() => root.unmount()); container.remove() })
  it('shows the HTTP recording receipt independently of source-review existence and preserves importer provenance', () => {
    const controller = { importMetadata: script.metadata?.import, sourceReview: null, trueClientPromotionReview: null, importSummary: { runtimeSettingsParity: [], correlationSuggestions: [] }, importedCorrelationFocusTargets: [], focusSourceMapping: () => {} } as unknown as Parameters<typeof SourceMappingReviewDocument>[0]['controller']
    act(() => root.render(<SourceMappingReviewDocument controller={controller} script={script} onSelectAction={() => {}} />))
    const panel = container.querySelector('[aria-label="Recording environment"]')!
    expect(panel).not.toBeNull()
    expect(panel.textContent).toContain('Chromium')
    expect(panel.textContent).toContain('Recording agent reported')
    expect(panel.textContent).toContain('Not applicable (HTTP output)')
    expect(panel.textContent).toContain('Unverified')
    expect(script.metadata?.import?.source).toBe('har')
  })

  it('renders concise nowrap correlation action buttons with WCAG 2.5.3 aria-labels in source and commit panels', async () => {
    const onSelectAction = vi.fn()
    const longZeroSpaceLocation = `Action_${'CheckoutAuthorizationTransactionStep_'.repeat(6)}001`
    expect(longZeroSpaceLocation.length).toBeGreaterThan(220)

    const correlation = {
      name: 'csrf_token',
      source: 'header',
      expression: 'x-csrf-token',
      found_at: longZeroSpaceLocation,
      used_at: [`Use_${longZeroSpaceLocation}_A`, `Use_${longZeroSpaceLocation}_B`, `Use_${longZeroSpaceLocation}_C`],
      sample_value: 'tok_live_123',
    }
    const controller = {
      importMetadata: script.metadata?.import,
      sourceReview: null,
      trueClientPromotionReview: null,
      draftDiffSummary: null,
      reviewBaselineScript: null,
      importSummary: {
        runtimeSettingsParity: [],
        correlationSuggestions: [correlation],
      },
      importedCorrelationFocusTargets: [{
        correlation,
        foundAtActionIndex: 1,
        foundAtLabel: `Step 2 · ${longZeroSpaceLocation}`,
        usedAtLocations: [
          { location: correlation.used_at[0], actionIndex: 3, label: `Step 4 · ${correlation.used_at[0]}` },
          { location: correlation.used_at[1], actionIndex: 5, label: `Step 6 · ${correlation.used_at[1]}` },
          { location: correlation.used_at[2], actionIndex: 7, label: `Step 8 · ${correlation.used_at[2]}` },
        ],
        usedAtTargets: [
          { location: correlation.used_at[0], actionIndex: 3, label: `Step 4 · ${correlation.used_at[0]}` },
          { location: correlation.used_at[1], actionIndex: 5, label: `Step 6 · ${correlation.used_at[1]}` },
          { location: correlation.used_at[2], actionIndex: 7, label: `Step 8 · ${correlation.used_at[2]}` },
        ],
      }],
      focusSourceMapping: () => {},
    } as unknown as Parameters<typeof SourceMappingReviewDocument>[0]['controller']

    await act(async () => {
      root.render(
        <div>
          <SourceMappingReviewDocument controller={controller} script={script} onSelectAction={onSelectAction} />
          <ImportReviewCommitPanel
            assistantChangeLog={[]}
            controller={controller}
            editorHistoryPastCount={0}
            jsonTextLength={120}
            migrationSuggestions={[]}
            onApplyMigrationSuggestion={() => {}}
            onSelectAction={onSelectAction}
            script={script}
          />
        </div>,
      )
    })

    const sourceButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-correlation-card button'))
    expect(sourceButtons.map(button => button.textContent)).toEqual(['Open source', 'Open use', 'Open use', 'Open use'])
    for (const button of sourceButtons) {
      expect(button.style.whiteSpace).toBe('nowrap')
      const visibleText = button.textContent || ''
      const ariaLabel = button.getAttribute('aria-label') || ''
      expect(ariaLabel.startsWith(visibleText)).toBe(true)
      expect(ariaLabel).toContain('for csrf_token')
      expect(ariaLabel).toContain(longZeroSpaceLocation)
    }

    await act(async () => {
      sourceButtons[0].click()
      sourceButtons[2].click()
    })
    expect(onSelectAction).toHaveBeenNthCalledWith(1, 1)
    expect(onSelectAction).toHaveBeenNthCalledWith(2, 5)

    const inspectorButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.utility-inline-actions button'))
    expect(inspectorButtons.map(button => button.textContent)).toEqual(['Open source', 'Open use', 'Open use', '+1 more use'])
    for (const button of inspectorButtons) {
      expect(button.style.whiteSpace).toBe('nowrap')
    }
    expect(inspectorButtons[0].getAttribute('aria-label')).toBe(`Open source Step 2 · ${longZeroSpaceLocation} for csrf_token`)
    expect(inspectorButtons[1].getAttribute('aria-label')).toBe(`Open use Step 4 · ${correlation.used_at[0]} for csrf_token`)
  })

  it('falls back to step and correlation nouns in aria-label when labels or names are whitespace-only', async () => {
    const whitespaceCorrelation = {
      name: '   ',
      source: 'body',
      expression: '$.token',
      found_at: '   ',
      used_at: ['   '],
    }
    const controller = {
      importMetadata: script.metadata?.import,
      sourceReview: null,
      trueClientPromotionReview: null,
      draftDiffSummary: null,
      reviewBaselineScript: null,
      importSummary: {
        runtimeSettingsParity: [],
        correlationSuggestions: [whitespaceCorrelation],
      },
      importedCorrelationFocusTargets: [{
        correlation: whitespaceCorrelation,
        foundAtActionIndex: 0,
        foundAtLabel: '   ',
        usedAtLocations: [{ location: '   ', actionIndex: 1, label: '   ' }],
        usedAtTargets: [{ location: '   ', actionIndex: 1, label: '   ' }],
      }],
      focusSourceMapping: () => {},
    } as unknown as Parameters<typeof SourceMappingReviewDocument>[0]['controller']

    await act(async () => {
      root.render(
        <div>
          <SourceMappingReviewDocument controller={controller} script={script} onSelectAction={() => {}} />
          <ImportReviewCommitPanel
            assistantChangeLog={[]}
            controller={controller}
            editorHistoryPastCount={0}
            jsonTextLength={120}
            migrationSuggestions={[]}
            onApplyMigrationSuggestion={() => {}}
            onSelectAction={() => {}}
            script={script}
          />
        </div>,
      )
    })

    const sourceButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-correlation-card button'))
    expect(sourceButtons.map(button => button.getAttribute('aria-label'))).toEqual([
      'Open source step for correlation',
      'Open use step for correlation',
    ])
    const inspectorButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('.utility-inline-actions button'))
    expect(inspectorButtons.map(button => button.getAttribute('aria-label'))).toEqual([
      'Open source step for correlation',
      'Open use step for correlation',
    ])
  })

  it('falls back from runtime-archive viewMode to mapping when no runtime archive exists', async () => {
    const controller = {
      importMetadata: script.metadata?.import,
      sourceReview: {
        source_files: [{ path: 'trace.har', language: 'json', content: '{"log":{}}' }],
        mappings: [{
          id: 'm1',
          source_file: 'trace.har',
          start_line: 1,
          end_line: 1,
          function: 'web_custom_request',
          target_path: 'actions[0]',
          target_kind: 'action',
          status: 'converted',
        }],
      },
      trueClientPromotionReview: null,
      draftDiffSummary: null,
      reviewBaselineScript: null,
      importSummary: { runtimeSettingsParity: [], correlationSuggestions: [] },
      importedCorrelationFocusTargets: [],
      sourceMappingFocus: { mappingId: '', requestId: 0 },
      sourceMappingWorkspaceMaximized: false,
      toggleSourceMappingWorkspaceMaximized: () => {},
      focusSourceMapping: () => {},
    } as unknown as Parameters<typeof SourceMappingReviewDocument>[0]['controller']

    await act(async () => {
      root.render(
        <SourceMappingReviewDocument
          controller={controller}
          script={script}
          viewMode="runtime-archive"
          importedSourceArchive={{
            importedRuntimeFileNames: [],
            importedRuntimeFiles: {},
            importedRuntimeDispositions: {},
            importedDispositionSummary: { mapped: 0, compatibility: 0, nonApplicable: 0, unclassified: 0, total: 0 },
            onNavigateConfigField: () => {},
          }}
          onSelectAction={() => {}}
        />,
      )
    })

    expect(container.querySelector('#imported-source-mapping')).not.toBeNull()
    expect(container.textContent).not.toContain('Preserved source files')
  })

  it('preserves acronyms and proper nouns while lowercasing generic parity area labels', () => {
    expect(formatParityAreaButtonLabel('Run Logic')).toBe('Open run logic settings')
    expect(formatParityAreaButtonLabel('Logging')).toBe('Open logging settings')
    expect(formatParityAreaButtonLabel('HTTP')).toBe('Open HTTP settings')
    expect(formatParityAreaButtonLabel('TLS / SSL')).toBe('Open TLS / SSL settings')
    expect(formatParityAreaButtonLabel('Java over HTTP')).toBe('Open Java over HTTP settings')
  })

  it('separates explicitly set unsupported settings from collapsed unused source entries in ImportedRuntimeParityReview', async () => {
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 81% across 2 active settings (2 unused/not-set source entries excluded). No imported runtime settings matched the selected block statuses: blocked.',
      importSummary: {
        runtimeSettingReadiness: {
          score_pct: 81,
          blocked: false,
          applicable_count: 2,
          excluded_unused_count: 2,
          unsupported_explicit_count: 1,
          summary: 'Migration readiness score 81%',
          blocking_statuses: [],
          blocking_settings: [],
        },
        runtimeSettingsParity: [
          {
            id: 'http_transport',
            area: 'HTTP',
            concept: 'Timeouts, redirects, and connection reuse',
            status: 'executed',
            source_state: 'explicit',
            runtime_files: ['default.cfg'],
          },
          {
            id: 'runtime_unmapped',
            area: 'Runtime Settings',
            concept: 'Source settings preserved without execution',
            status: 'compatibility_only',
            source_state: 'explicit',
            notes: '[General] automatic_nested_transactions',
            runtime_files: ['default.cfg'],
          },
          {
            id: 'runtime_non_applicable',
            area: 'Runtime Settings',
            concept: 'Source rows with no runtime meaning',
            status: 'non_applicable',
            source_state: 'unset_or_unused',
            runtime_files: ['default.cfg'],
          },
          {
            id: 'browser_selection',
            area: 'Browser Emulation',
            concept: 'Specific browser selection',
            status: 'non_applicable',
            source_state: 'unset_or_unused',
            runtime_files: ['default.cfg'],
          },
        ],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']

    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })

    const bar = container.querySelector('.imported-runtime-parity-bar')!
    expect(bar.textContent).toContain('Migration readiness 81% (2 active) · 2 unused in source · No blocked settings')
    expect(container.querySelector('[data-testid="parity-group-explicit-unsupported"]')?.textContent).toContain('Explicitly set — unsupported or partial (1)')
    expect(container.textContent).not.toContain('automatic_nested_transactions')
    expect(container.querySelector('[data-testid="parity-group-executed"]')?.textContent).toContain('Executed for replay (1)')
    const unusedDisclosure = container.querySelector<HTMLDetailsElement>('[data-testid="parity-group-unused"]')!
    expect(unusedDisclosure).not.toBeNull()
    expect(unusedDisclosure.open).toBe(false)
    expect(unusedDisclosure.querySelector('summary')?.textContent).toContain('Present in source, not set / unused — no replay impact (2)')
  })

  it('says the unused group blocks the import when the policy blocks non-applicable settings', async () => {
    const entry = { id: 'analog', area: 'HTTP', concept: 'Analog mode', status: 'non_applicable', source_state: 'unset_or_unused', runtime_files: ['default.cfg'] }
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 100%.',
      importSummary: {
        runtimeSettingReadiness: { score_pct: 100, blocked: true, applicable_count: 0, excluded_unused_count: 1, unsupported_explicit_count: 0, summary: '', blocking_statuses: ['non_applicable'], blocking_settings: [entry] },
        runtimeSettingsParity: [entry],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']
    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })
    const unused = container.querySelector('[data-testid="parity-group-unused"]')!
    expect(unused.querySelector('summary')?.textContent).toBe('Present in source, not set / unused — blocks this import (1)')
    expect(unused.querySelector('p')?.textContent).toContain('treats non-applicable settings as blockers: HTTP / Analog mode.')
    expect(container.textContent).not.toMatch(/no replay impact|no impact|zero impact/)
  })

  it('says which entries come from the draft and which a draft edit changed', async () => {
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 50%.',
      importSummary: {
        runtimeSettingReadiness: null,
        runtimeSettingsParity: [
          { id: 'additional_attributes', area: 'Additional attributes', concept: 'Custom attributes', status: 'compatibility_only', draft_only: true, runtime_files: [] },
          { id: 'http_idle_timeout', area: 'HTTP', concept: 'Keep-alive idle timeout', status: 'executed', import_status: 'non_applicable', import_notes: 'Unset in the source.', runtime_files: ['default.cfg'] },
          { id: 'think_time', area: 'Think Time', concept: 'Delays', status: 'partial', runtime_files: ['default.cfg'] },
        ],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']
    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })
    const explicit = container.querySelector('[data-testid="parity-group-explicit-unsupported"]')!
    expect(explicit.querySelector('p')?.textContent).toBe('Configured in the source script or on the draft without identical native execution — review for replay fidelity impact.')
    const cards = [...container.querySelectorAll('.import-correlation-card')].map(card => card.textContent || '')
    expect(cards.find(text => text.includes('Custom attributes'))).toContain("From the draft's configuration; the import reported no source setting")
    expect(cards.find(text => text.includes('Keep-alive idle timeout'))).toMatch(/Changed on the draft — .+ at import/)
    expect(cards.find(text => text.includes('Delays'))).not.toMatch(/on the draft/)
  })

  it('omits active/unused bar qualifiers on legacy readiness without counts and keeps mismatched blocked entries explicit', async () => {
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 50%.',
      importSummary: {
        runtimeSettingReadiness: {
          score_pct: 50,
          blocked: true,
          summary: 'Migration readiness score 50%.',
          blocking_statuses: ['blocked'],
          blocking_settings: [
            {
              id: 'tls',
              area: 'Security',
              concept: 'TLS version',
              status: 'blocked',
              source_state: 'unset_or_unused',
              runtime_files: ['default.cfg'],
            },
          ],
        },
        runtimeSettingsParity: [
          {
            id: 'tls',
            area: 'Security',
            concept: 'TLS version',
            status: 'blocked',
            source_state: 'unset_or_unused',
            runtime_files: ['default.cfg'],
          },
          {
            id: 'runtime_non_applicable',
            area: 'Runtime Settings',
            concept: 'Source rows with no runtime meaning',
            status: 'non_applicable',
            runtime_files: ['default.cfg'],
          },
        ],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']

    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })

    const bar = container.querySelector('.imported-runtime-parity-bar')!
    expect(bar.textContent).toContain('Imported runtime settings · Migration readiness 50% · 1 blocking setting')
    expect(bar.textContent).not.toContain('active')
    expect(bar.textContent).not.toContain('unused in source')
    const summary = container.querySelector('details.imported-runtime-parity > summary')!
    expect(summary.textContent).toContain('View migration readiness & parity details (2 entries)')
    expect(summary.textContent).not.toContain('active')
    expect(summary.textContent).not.toContain('unused in source')
    expect(container.querySelector('[data-testid="parity-group-explicit-unsupported"]')?.textContent).toContain('Blocked: Security')
    expect(container.querySelector('[data-testid="parity-group-unused"]')?.textContent).not.toContain('Blocked: Security')
  })

  it('does not render (0 active) on Go-decoded legacy readiness with zero counts and empty parity list', async () => {
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 50%.',
      importSummary: {
        runtimeSettingReadiness: {
          score_pct: 50,
          blocked: true,
          applicable_count: 0,
          excluded_unused_count: 0,
          unsupported_explicit_count: 0,
          summary: 'Migration readiness score 50%.',
          blocking_statuses: ['blocked'],
          blocking_settings: [
            {
              id: 'tls',
              area: 'Security',
              concept: 'TLS version',
              status: 'blocked',
              source_state: 'explicit',
              runtime_files: ['default.cfg'],
            },
          ],
        },
        runtimeSettingsParity: [],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']

    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })

    const bar = container.querySelector('.imported-runtime-parity-bar')!
    expect(bar.textContent).toContain('Imported runtime settings · Migration readiness 50% · 1 blocking setting')
    expect(bar.textContent).not.toContain('0 active')
    const summary = container.querySelector('details.imported-runtime-parity > summary')!
    expect(summary.textContent).toContain('View migration readiness & parity details (1 entry)')
    expect(summary.textContent).not.toContain('0 active')
  })

  it('omits parenthetical count on Go-decoded legacy zero-count readiness when both parity and blocking lists are empty', async () => {
    const controller = {
      runtimeSettingReadinessSummary: 'Migration readiness score 100%.',
      importSummary: {
        runtimeSettingReadiness: {
          score_pct: 100,
          blocked: false,
          applicable_count: 0,
          excluded_unused_count: 0,
          unsupported_explicit_count: 0,
          summary: 'Migration readiness score 100%.',
          blocking_statuses: [],
          blocking_settings: [],
        },
        runtimeSettingsParity: [],
      },
    } as unknown as Parameters<typeof ImportedRuntimeParityReview>[0]['controller']

    await act(async () => {
      root.render(<ImportedRuntimeParityReview controller={controller} onOpenRuntimeSettings={vi.fn()} />)
    })

    const summary = container.querySelector('details.imported-runtime-parity > summary')!
    expect(summary.textContent?.trim()).toBe('View migration readiness & parity details')
  })
})
