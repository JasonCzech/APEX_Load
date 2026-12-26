import type { RcaMappingCandidate, RcaMappingDecision, RcaMappingDefinition } from '../../types/rca'
import { rcaMappingTargetText } from './rcaModel'

// The controller's limit for a definition's name and a component's name.
const MAX_NAME_BYTES = 256

export interface RcaCandidateGroup {
  dependency: string
  ambiguous: boolean
  candidates: RcaMappingCandidate[]
}

// rcaCandidateGroups gathers the components one dependency may be, where the
// first of them stood: the controller sorts those that help most first.
export function rcaCandidateGroups(candidates: RcaMappingCandidate[]): RcaCandidateGroup[] {
  const groups = new Map<string, RcaCandidateGroup>()
  for (const candidate of candidates) {
    const group = groups.get(candidate.dependency) || { dependency: candidate.dependency, ambiguous: false, candidates: [] }
    group.candidates.push(candidate)
    group.ambiguous = group.ambiguous || Boolean(candidate.ambiguous) || group.candidates.length > 1
    groups.set(candidate.dependency, group)
  }
  return [...groups.values()]
}

const samePair = (a: RcaMappingDefinition, b: RcaMappingDefinition) => a.dependency === b.dependency
  && (a.node_id || '') === (b.node_id || '') && (a.provider || '') === (b.provider || '') && (a.entity_id || '') === (b.entity_id || '')

// rcaDecisionFor is the decision about a pair. Projects that decided a pair
// twice before that was refused may hold an approval and a rejection; the
// approval is the one in force.
export function rcaDecisionFor(decisions: RcaMappingDecision[], pair: RcaMappingDefinition): RcaMappingDecision | undefined {
  const about = decisions.filter(d => samePair(d.definition, pair))
  return about.find(d => d.definition.decision === 'approved') || about[0]
}

export function rcaDecisionOverridden(decisions: RcaMappingDecision[], row: RcaMappingDecision): boolean {
  return row.definition.decision === 'rejected' && rcaDecisionFor(decisions, row.definition)?.definition.decision === 'approved'
}

// rcaCandidateDecided reports whether a decision answers a candidate: about
// that pair, or approving another component for its dependency.
export function rcaCandidateDecided(decisions: RcaMappingDecision[], candidate: RcaMappingCandidate): boolean {
  return Boolean(rcaDecisionFor(decisions, rcaMappingDefinition(candidate, 'approved')))
    || decisions.some(d => d.definition.dependency === candidate.dependency && d.definition.decision === 'approved')
}

export function clipRcaName(text: string): string {
  let bytes = 0
  let out = ''
  for (const char of text) {
    bytes += new TextEncoder().encode(char).length
    if (bytes > MAX_NAME_BYTES) break
    out += char
  }
  return out
}

export function rcaMappingDefinition(candidate: RcaMappingCandidate, decision: RcaMappingDefinition['decision']): RcaMappingDefinition {
  return candidate.node_id
    ? { dependency: candidate.dependency, node_id: candidate.node_id, decision }
    : { dependency: candidate.dependency, provider: candidate.provider, entity_id: candidate.entity_id, entity_name: clipRcaName(candidate.label) || undefined, decision }
}

export const rcaMappingPair = (definition: RcaMappingDefinition) => `${definition.dependency} is ${rcaMappingTargetText(definition)}`

export const rcaMappingName = (definition: RcaMappingDefinition) => clipRcaName(rcaMappingPair(definition))
