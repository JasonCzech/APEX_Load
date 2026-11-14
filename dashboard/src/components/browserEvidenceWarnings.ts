import type { ProtocolEvidence } from '../types/replay'

/**
 * Readable text for the browser evidence warning codes a step's protocol
 * evidence carries (protocol_evidence.warnings). Evidence withheld because the
 * run holds secret material is intended (pixels and raw HAR cannot be
 * scrubbed); the text says why so a missing screenshot or HAR is not a mystery.
 */
const BROWSER_EVIDENCE_WARNING_TEXT: Record<string, string> = {
  browser_har_unavailable_har_runtime_secrets: 'No HAR was recorded: this run uses secrets (a project secret or a typed override credential stored as a run secret).',
  browser_screenshot_unavailable_runtime_secrets: 'Screenshots were not kept: this run uses secrets (a project secret or a typed override credential stored as a run secret).',
}

/** Readable text for one browser evidence warning code, or undefined. */
export function browserEvidenceWarningText(code: string): string | undefined {
  return Object.prototype.hasOwnProperty.call(BROWSER_EVIDENCE_WARNING_TEXT, code) ? BROWSER_EVIDENCE_WARNING_TEXT[code] : undefined
}

export function browserEvidenceWarningMessages(evidence: ProtocolEvidence | undefined): string[] {
  const warnings = evidence?.warnings
  if (!Array.isArray(warnings)) return []
  const messages: string[] = []
  for (const code of warnings) {
    const text = typeof code === 'string' ? BROWSER_EVIDENCE_WARNING_TEXT[code] : undefined
    if (text && !messages.includes(text)) messages.push(text)
  }
  return messages
}
