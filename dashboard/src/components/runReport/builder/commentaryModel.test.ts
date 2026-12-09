import { describe, expect, it } from 'vitest'

import type { ReportAnnotations } from '../../../types'
import { appendText, blockServerSections, commentaryFromAnnotations, commentaryInput, commentarySnapshot, firstNoteLine, placeCommentary } from './commentaryModel'
import { ZERO_VERDICT_REVISION } from '../verdictRevision'

const executiveSections = [
  { id: 'decision', label: 'Decision Context' },
  { id: 'business_impact', label: 'Business Impact' },
  { id: 'sla', label: 'SLA / Release Gate' },
  { id: 'risks', label: 'Top Risks' },
  { id: 'recommendations', label: 'Recommendation & Sign-Off' },
]

const loaded: ReportAnnotations = {
  test_id: 'run-1', profile: 'executive', title: 'Title', prepared_by: '', executive_narrative: 'Generated', narrative_population: 'action',
  section_comments: {}, verdict_override: '', verdict_explanation: '', findings: [], updated_at: 'u1', updated_by: '', verdict_updated_at: 'v1',
}

describe('commentaryModel', () => {
  it('places each field beside the first shown block whose server section prints it', () => {
    const { byBlock, unplaced } = placeCommentary([
      { id: 'b0', block: 'section.root_cause', hidden: true },
      { id: 'b1', block: 'section.executive_overview' },
      { id: 'b2', block: 'section.risk_summary' },
      { id: 'b3', block: 'section.root_cause' },
      { id: 'b4', block: 'card.kpi_scorecard' },
    ], 'executive', executiveSections)
    expect(byBlock.get('b1')).toEqual(['narrative', 'comment:decision', 'comment:business_impact'])
    // A hidden block prints nothing: its fields go to the next block that prints them.
    expect(byBlock.has('b0')).toBe(false)
    expect(byBlock.get('b2')).toEqual(['findings', 'comment:risks'])
    // Root cause's own comments are not this audience's; findings are already placed.
    expect(byBlock.has('b3')).toBe(false)
    // A captured card prints its snapshot, not the commentary.
    expect(byBlock.has('b4')).toBe(false)
    expect(unplaced).toEqual(['verdict', 'comment:sla', 'comment:recommendations'])
  })

  it('edits the analyst assessment beside Sign-off when the report has one, as the server prints it', () => {
    const verdictFirst = placeCommentary([
      { id: 'v', block: 'section.verdict' },
      { id: 's', block: 'section.signoff' },
    ], 'executive', executiveSections)
    expect(verdictFirst.byBlock.has('v')).toBe(false)
    expect(verdictFirst.byBlock.get('s')).toEqual(['verdict'])
    // A hidden Sign-off prints nothing: the verdict section carries the assessment.
    const hiddenSignoff = placeCommentary([
      { id: 'v', block: 'section.verdict' },
      { id: 's', block: 'section.signoff', hidden: true },
    ], 'executive', executiveSections)
    expect(hiddenSignoff.byBlock.get('v')).toEqual(['verdict'])
    expect(hiddenSignoff.byBlock.has('s')).toBe(false)
  })

  it('reads an Audit card from its server sections, and the authorship section takes every comment', () => {
    expect(blockServerSections('card.kpi_scorecard', 'audit')).toEqual(['technical_overview'])
    expect(blockServerSections('card.kpi_scorecard', 'engineer')).toEqual([])
    expect(blockServerSections('section.sla_detail', 'engineer')).toEqual(['sla_detail'])
    const sections = [{ id: 'audit_scope', label: 'Audit Scope' }, { id: 'approvals', label: 'Approval Notes' }]
    const { byBlock, unplaced } = placeCommentary([{ id: 'a1', block: 'section.report_authorship' }], 'audit', sections)
    expect(byBlock.get('a1')).toEqual(['verdict', 'comment:audit_scope', 'comment:approvals'])
    expect(unplaced).toEqual(['narrative', 'findings'])
  })

  it('builds the save request: trimmed text, no empty findings, the loaded revisions', () => {
    const commentary = { ...commentaryFromAnnotations(loaded), title: ' New ', verdict_explanation: ' why ', findings: [{ id: '', title: ' ', severity: 'minor' as const }, { id: 'F-02', title: ' Kept ', severity: 'info' as const }] }
    const input = commentaryInput(commentary, loaded, 'transaction')
    expect(input).toMatchObject({ expected_updated_at: 'u1', expected_verdict_updated_at: 'v1', title: 'New', verdict_explanation: 'why', findings: [{ id: 'F-02', title: 'Kept', severity: 'info' }] })
    // An unchanged narrative keeps the population it was written for; an edited one takes the page's.
    expect(input.narrative_population).toBe('action')
    expect(commentaryInput({ ...commentary, executive_narrative: 'Edited' }, loaded, 'transaction').narrative_population).toBe('transaction')
    // The generated basis of the read is sent back as given, and only when there is one.
    expect(input).not.toHaveProperty('generated_basis')
    const basis = { title: 'a'.repeat(64) }
    expect(commentaryInput(commentary, loaded, 'transaction', basis).generated_basis).toBe(basis)
    expect(commentaryInput(commentary, loaded, 'transaction', null)).not.toHaveProperty('generated_basis')
  })

  it('expects the zero verdict revision when the run had no verdict at load', () => {
    const noVerdict: ReportAnnotations = { ...loaded, verdict_updated_at: undefined }
    const input = commentaryInput(commentaryFromAnnotations(noVerdict), noVerdict)
    // Not undefined: the server skips its verdict check for a request that names no revision.
    expect(input.expected_verdict_updated_at).toBe(ZERO_VERDICT_REVISION)
    expect(input.expected_verdict_updated_at).toBe('0001-01-01T00:00:00Z')
  })

  it('tells edited commentary from saved, ignoring an emptied comment that was never saved', () => {
    const saved = commentaryFromAnnotations(loaded)
    expect(commentarySnapshot({ ...saved, section_comments: { sla: '' } })).toBe(commentarySnapshot(saved))
    expect(commentarySnapshot({ ...saved, prepared_by: 'Jordan' })).not.toBe(commentarySnapshot(saved))
  })

  it('appends note text and names a note by its first line', () => {
    expect(appendText('', ' Note ')).toBe('Note')
    expect(appendText('Before  ', 'Note')).toBe('Before\n\nNote')
    expect(firstNoteLine('\n## Heading\nbody')).toBe('Heading')
    expect(firstNoteLine('x'.repeat(100))).toHaveLength(90)
  })
})
