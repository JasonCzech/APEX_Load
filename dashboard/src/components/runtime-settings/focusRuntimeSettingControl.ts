// Moves focus to the control a rail search hit stands for, once the pill has
// opened the panel that renders it. Controls carry their config path as
// data-override-path (override editors) or data-catalog-path (Author view).

const PATH_ATTRIBUTES = ['data-override-path', 'data-catalog-path'] as const
// Value controls first, so a field's own input wins over its Reset button.
const VALUE_CONTROL = 'input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled])'
const ANY_CONTROL = `${VALUE_CONTROL}, button:not([disabled])`

function barePath(path: string): string {
  return path.replace(/^config\./, '')
}

function isUnder(path: string, root: string): boolean {
  return path === root || path.startsWith(`${root}.`)
}

/**
 * Scrolls to and focuses the first control for the given config paths (with
 * or without the config. prefix): an exact path first, then a control inside
 * a matched subtree, then a sub-editor that holds the path. Returns whether a
 * control was found.
 */
export function focusRuntimeSettingControl(root: ParentNode | null | undefined, paths: readonly string[]): boolean {
  if (!root || paths.length === 0) return false
  const targets = paths.map(barePath)
  const candidates: Array<{ element: Element; path: string }> = []
  for (const attribute of PATH_ATTRIBUTES) {
    for (const element of Array.from(root.querySelectorAll(`[${attribute}]`))) {
      candidates.push({ element, path: barePath(element.getAttribute(attribute) ?? '') })
    }
  }
  const match = (test: (candidate: string, target: string) => boolean) => {
    for (const target of targets) {
      const found = candidates.find(candidate => candidate.path && test(candidate.path, target))
      if (found) return found.element
    }
    return undefined
  }
  const element = match((candidate, target) => candidate === target)
    ?? match((candidate, target) => isUnder(candidate, target))
    ?? match((candidate, target) => isUnder(target, candidate))
  if (!element) return false
  const control = element.matches(ANY_CONTROL)
    ? element
    : element.querySelector(VALUE_CONTROL) ?? element.querySelector(ANY_CONTROL)
  const focusTarget = (control ?? element) as HTMLElement
  focusTarget.scrollIntoView?.({ block: 'nearest' })
  focusTarget.focus?.()
  return true
}

/**
 * Scrolls a canonical group's sub-group into view inside a panel shared by
 * several groups (the Kafka section's Security, proxy & auth block, for one).
 * The rail's own pills carry the same attribute and are skipped. Returns
 * whether a block was found.
 */
export function scrollToCanonicalGroupBlock(root: ParentNode | null | undefined, groupId: string): boolean {
  if (!root) return false
  const block = Array.from(root.querySelectorAll(`[data-canonical-group="${groupId}"]`))
    .find(element => !element.closest('[data-testid="runtime-settings-canonical-groups"]'))
  if (!block) return false
  ;(block as HTMLElement).scrollIntoView?.({ block: 'start' })
  return true
}
