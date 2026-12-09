import type { ReportAnnotations, ReportAnnotationsInput, ReportCommentarySection, ReportFinding, ReportGeneratedBasis } from '../../../types'
import type { DraftBaseProfile, DraftBlock } from '../blocks/draftStore'
import { catalogEntry } from '../blocks/registry'
import { blockIsCaptured } from './builderModel'
import { expectedVerdictRevision } from '../verdictRevision'

/**
 * The analyst commentary of one report audience (EX6.2): what the composer
 * edited, now edited in the builder. It is saved through the annotations
 * route, one document per base profile.
 */
export interface ReportCommentary {
  title: string
  prepared_by: string
  executive_narrative: string
  section_comments: Record<string, string>
  /** The analyst assessment ("Pass", "Conditional Pass", "Fail"), shared by every audience. */
  verdict_override: string
  verdict_explanation: string
  findings: ReportFinding[]
}

/**
 * A commentary field the server prints inside a section: the narrative, the
 * curated findings, the analyst assessment, or one commentary section's text
 * (`comment:<section id>`). Title and prepared by print in the report header.
 */
export type CommentaryField = 'narrative' | 'findings' | 'verdict' | `comment:${string}`

/** The analyst assessment's values, as the annotations route takes them. */
export const VERDICT_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: 'No analyst assessment' },
  { value: 'Pass', label: 'Pass' },
  { value: 'Conditional Pass', label: 'Conditional pass' },
  { value: 'Fail', label: 'Fail' },
]

/**
 * Which commentary each server section prints (pkg/api/report_section_templates.go).
 * `comment:*` is every commentary section of the audience.
 */
const SECTION_COMMENTARY: Readonly<Record<string, readonly CommentaryField[]>> = {
  executive_overview: ['narrative', 'comment:decision', 'comment:business_impact'],
  technical_overview: ['narrative', 'comment:overview'],
  // The verdict section carries the analyst assessment only when the report
  // has no Sign-off section (AnalystAssessmentInVerdict, report_run_verdict.go).
  verdict: ['verdict'],
  signoff: ['verdict'],
  sla_rollup: ['comment:sla'],
  sla_detail: ['comment:sla'],
  graphs: ['comment:performance'],
  risk_summary: ['findings', 'comment:risks'],
  root_cause: ['findings', 'comment:bottlenecks', 'comment:errors'],
  recommendations: ['comment:recommendations'],
  report_authorship: ['verdict', 'comment:*'],
}

export function commentaryFromAnnotations(annotations: Partial<ReportAnnotations> | null | undefined): ReportCommentary {
  return {
    title: annotations?.title || '',
    prepared_by: annotations?.prepared_by || '',
    executive_narrative: annotations?.executive_narrative || '',
    section_comments: { ...(annotations?.section_comments || {}) },
    verdict_override: annotations?.verdict_override || '',
    verdict_explanation: annotations?.verdict_explanation || '',
    findings: (annotations?.findings || []).map(finding => ({ ...finding })),
  }
}

/** A stable text of the commentary, to tell an edited one from the saved one. */
export function commentarySnapshot(commentary: ReportCommentary): string {
  return JSON.stringify({
    title: commentary.title,
    prepared_by: commentary.prepared_by,
    executive_narrative: commentary.executive_narrative,
    section_comments: Object.fromEntries(Object.entries(commentary.section_comments).filter(([, text]) => text !== '').sort(([left], [right]) => left.localeCompare(right))),
    verdict_override: commentary.verdict_override,
    verdict_explanation: commentary.verdict_explanation,
    findings: commentary.findings,
  })
}

/**
 * Whether the analyst assessment is the only edit: the commentary, with the
 * verdict it was loaded with, is the saved one. Such a save sends the verdict
 * alone (verdict-only), so it never resends commentary.
 */
export function onlyVerdictEdited(commentary: ReportCommentary, loaded: ReportAnnotations, savedSnapshot: string | null): boolean {
  if (savedSnapshot === null || commentarySnapshot(commentary) === savedSnapshot) return false
  return commentarySnapshot({ ...commentary, verdict_override: loaded.verdict_override || '', verdict_explanation: loaded.verdict_explanation || '' }) === savedSnapshot
}

/**
 * The save request for the commentary, against the revisions it was loaded
 * at. Findings with no title are dropped (the server derives the list when
 * none is curated, and fills in missing F-0n ids). An unchanged narrative
 * keeps the population it was written for; an edited one was written for
 * the population the page shows. `basis` is the generated basis of the
 * read (or save) `loaded` came from: sent back, the generated text resent
 * unedited is recognised without the run's archive.
 */
export function commentaryInput(commentary: ReportCommentary, loaded: ReportAnnotations, population?: string, basis?: ReportGeneratedBasis | null): ReportAnnotationsInput {
  const narrative = commentary.executive_narrative.trim()
  const unchanged = narrative === (loaded.executive_narrative || '').trim()
  const input: ReportAnnotationsInput = {
    expected_updated_at: loaded.updated_at,
    title: commentary.title.trim(),
    prepared_by: commentary.prepared_by.trim(),
    executive_narrative: narrative,
    section_comments: commentary.section_comments,
    verdict_override: commentary.verdict_override,
    verdict_explanation: commentary.verdict_explanation.trim(),
    // A run with no verdict yet expects none (the zero revision): a verdict
    // set elsewhere while the builder was open then conflicts instead of
    // being cleared by the empty verdict loaded here.
    expected_verdict_updated_at: expectedVerdictRevision(loaded.verdict_updated_at),
    findings: commentary.findings
      .map(finding => ({ ...finding, title: finding.title.trim() }))
      .filter(finding => finding.title !== ''),
  }
  const narrativePopulation = unchanged ? loaded.narrative_population : population
  if (narrativePopulation) input.narrative_population = narrativePopulation
  if (basis) input.generated_basis = basis
  return input
}

/**
 * The server sections a block renders: its own for a section block; a card
 * that is not captured (every card of an Audit report) renders its fallback
 * sections. A captured card prints its snapshot, and no commentary.
 */
export function blockServerSections(block: string, profile: DraftBaseProfile): string[] {
  if (block.startsWith('section.')) return [block.slice('section.'.length)]
  if (profile !== 'audit' && blockIsCaptured(block)) return []
  const entry = catalogEntry(block)
  if (!entry) return []
  return [...(entry.fallbackByProfile?.[profile] ?? entry.sectionFallback)]
}

/** Every commentary field of an audience whose commentary sections are known. */
export function commentaryFields(sections: readonly ReportCommentarySection[]): CommentaryField[] {
  return ['narrative', 'verdict', 'findings', ...sections.map(section => `comment:${section.id}` as const)]
}

/**
 * Where each commentary field is edited: beside the first shown block whose
 * server section prints it. A field no shown block prints stays with the
 * report's own commentary (`unplaced`), in its usual order.
 */
export function placeCommentary(blocks: readonly DraftBlock[], profile: DraftBaseProfile, sections: readonly ReportCommentarySection[]): { byBlock: Map<string, CommentaryField[]>; unplaced: CommentaryField[] } {
  const all = commentaryFields(sections)
  const known = new Set(all)
  const placed = new Set<CommentaryField>()
  const byBlock = new Map<string, CommentaryField[]>()
  const shown = blocks.filter(block => !block.hidden)
  // A report with a Sign-off section prints the assessment there, not in the verdict.
  const hasSignoff = shown.some(block => blockServerSections(block.block, profile).includes('signoff'))
  for (const block of shown) {
    const fields: CommentaryField[] = []
    for (const section of blockServerSections(block.block, profile)) {
      if (section === 'verdict' && hasSignoff) continue
      for (const field of SECTION_COMMENTARY[section] ?? []) {
        const expanded: CommentaryField[] = field === 'comment:*' ? sections.map(item => `comment:${item.id}` as const) : [field]
        for (const candidate of expanded) {
          if (!known.has(candidate) || placed.has(candidate)) continue
          placed.add(candidate)
          fields.push(candidate)
        }
      }
    }
    if (fields.length) byBlock.set(block.id, fields)
  }
  return { byBlock, unplaced: all.filter(field => !placed.has(field)) }
}

/** The narrative's heading for an audience. */
export function summaryLabel(profile: DraftBaseProfile): string {
  return profile === 'audit' ? 'Audit summary' : 'Executive summary'
}

/** Text added after what a field holds, a blank line apart. */
export function appendText(current: string, addition: string): string {
  const body = addition.trim()
  if (!body) return current
  return current.trim() ? `${current.trimEnd()}\n\n${body}` : body
}

/** A test note's first line, without a Markdown heading mark, cut to 90 characters. */
export function firstNoteLine(body: string): string {
  const line = body.split(/\r?\n/).find(entry => entry.trim())?.trim() || 'Test note'
  const normalized = line.replace(/^#{1,6}\s+/, '')
  return normalized.length > 90 ? `${normalized.slice(0, 87)}...` : normalized
}
