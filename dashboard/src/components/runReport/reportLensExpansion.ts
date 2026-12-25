import { useEffect } from 'react'

import type { ReportLens } from '../../appRouting'

/** The page's result sections, as the audience lens weighs them. */
export type LensArea = 'Verdict' | 'Performance' | 'Time' | 'Errors' | 'Infrastructure' | 'Comparison' | 'Browser' | 'Device' | 'Setup'

/**
 * How a section's collapsible cards open for an audience: all expanded, all
 * collapsed, or as each card is authored (its main panels open, its detail
 * cards closed).
 */
export type LensCardState = 'expanded' | 'collapsed' | 'as-authored'

/**
 * Executive reads the verdict and workload: Verdict and Performance show as
 * authored, the rest is collapsed. Engineer expands everything. Audit lands
 * on Setup & evidence with its cards expanded, keeps Verdict as authored and
 * collapses the rest. A collapsed card still holds its data: the lens
 * re-weights the page, it never hides anything.
 */
export function lensCardState(lens: ReportLens, area: LensArea): LensCardState {
  if (lens === 'engineer') return 'expanded'
  if (area === 'Verdict') return 'as-authored'
  if (lens === 'audit') return area === 'Setup' ? 'expanded' : 'collapsed'
  return area === 'Performance' ? 'as-authored' : 'collapsed'
}

/** The section an audience opens on when the address names none. */
export function lensLandingSection(lens: ReportLens): 'setup' | undefined {
  return lens === 'audit' ? 'setup' : undefined
}

// The section's result cards. Authoring forms (timeline annotations, a new
// analytics panel, the journey policy form of an unconfigured Journey risk
// card) are not results and keep their own state.
const CARD_SELECTOR = 'details.run-report-disclosure:not(.run-annotations-panel):not(.native-panel-authoring):not(.journey-risk)'

/** Marks a result card that opens by default; every other card is authored closed. */
export const AUTHORED_OPEN_ATTRIBUTE = 'data-authored-open'

/**
 * Opens or closes the section's result cards to the lens: the cards there now,
 * and each card that appears later (cards load at their own pace) once. "As
 * authored" is what the markup says: a card that opens by default carries
 * `data-authored-open`, so a card the page opened itself (a deep link) never
 * counts as authored-open. A card the reader then toggles keeps the reader's
 * choice until the lens or section changes, and a card holding the focused
 * element (a jump the page just made to it) is not collapsed.
 */
export function useReportLensExpansion(panel: HTMLElement | null, state: LensCardState, scopeKey: string) {
  useEffect(() => {
    if (!panel) return
    const applied = new WeakSet<Element>()
    const apply = () => {
      for (const card of Array.from(panel.querySelectorAll<HTMLDetailsElement>(CARD_SELECTOR))) {
        if (applied.has(card)) continue
        applied.add(card)
        const open = state === 'as-authored' ? card.hasAttribute(AUTHORED_OPEN_ATTRIBUTE) : state === 'expanded'
        const active = card.ownerDocument.activeElement
        if (!open && active && card.contains(active)) continue
        if (card.open !== open) card.open = open
      }
    }
    apply()
    if (typeof MutationObserver === 'undefined') return
    const observer = new MutationObserver(apply)
    observer.observe(panel, { childList: true, subtree: true })
    return () => observer.disconnect()
  }, [panel, state, scopeKey])
}
