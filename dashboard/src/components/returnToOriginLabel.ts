/** Formats the contextual "Return to ..." label for a sanitized `returnTo` hash. */
export function returnToOriginLabel(returnTo: string): string {
  if (/^#\/command-center(?:\/[^?#]+)?(?:\?|$)/.test(returnTo)) return 'Return to Command Center'
  if (/^#\/test\/[^?#]+(?:\?|$)/.test(returnTo)) return 'Return to Run details'
  if (/^#\/report\/[^?#]+(?:\?|$)/.test(returnTo)) return 'Return to Run report'
  if (/^#\/repository(?:\?|$)/.test(returnTo)) return 'Return to repository'
  if (/^#\/settings(?:\?|$)/.test(returnTo)) return 'Return to Settings'
  if (/^#\/access(?:\?|$)/.test(returnTo)) return 'Return to Access'
  return 'Return to originating workflow'
}
