import { SOAP_INACTIVE_BLOCKS, SOAP_NAMESPACES_BODY_MODE_NOTE, type SoapInactiveBlock } from './soapInactiveSettings'

/** The status pill that says a block of settings does not act on POST XML SOAP requests. */
export default function SoapInactiveBadge({ block }: { block: SoapInactiveBlock }) {
  const note = SOAP_INACTIVE_BLOCKS[block]
  return <span className="repository-status-pill" data-testid={note.testId}>{note.text}</span>
}

/** The status pill beside SOAP namespaces: they are declared on generated envelopes only. */
export function SoapNamespacesBodyModeBadge() {
  return <span className="repository-status-pill" data-testid="soap-namespaces-body-mode-badge">{SOAP_NAMESPACES_BODY_MODE_NOTE}</span>
}
