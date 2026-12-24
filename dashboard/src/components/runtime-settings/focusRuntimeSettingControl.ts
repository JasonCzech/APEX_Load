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

// A setting the current mode hides (a Gaussian think time's deviation while
// the mode is Fixed, a proxy URL while the proxy is off) is governed by a mode
// control of one of its ancestors: think_time.type, http.proxy_mode,
// http.auth.type, results.message_detail.mode.
const GOVERNING_CONTROL_SUFFIXES = ['.type', '.mode', '_mode'] as const
// Governing controls the naming rule above does not find. Only these: an
// unrelated *_mode control in the same section (run_logic.termination_mode,
// http.html_parse_mode) never stands in for a setting it does not reveal.
const EXTRA_GOVERNING_CONTROLS: Readonly<Record<string, string>> = {
  // Retry delay and backoff show once a retry count is set.
  'error_handling.retry_delay_ms': 'error_handling.max_retries',
  'error_handling.retry_backoff': 'error_handling.max_retries',
  // VUsers per JVM shows once JVM sharing is shared or threads.
  'java_vuser.vusers_per_jvm': 'java_vuser.jvm_sharing',
  // The in-flight arrival limit shows for the open workload model.
  'run_logic.max_in_flight': 'run_logic.workload_model',
  // The checkpoint container shows for processor consumers, the owner level
  // for exclusive ones.
  'eventhubs.checkpoint_container_url': 'eventhubs.consumer_mode',
  'eventhubs.owner_level': 'eventhubs.consumer_mode',
  // The cloud options and the app file show for a device cloud.
  'appium.provider.options': 'appium.provider.name',
  'appium.app.file.file_name': 'appium.provider.name',
  'appium.app.file.storage_ref': 'appium.provider.name',
  'appium.app.file.sha256': 'appium.provider.name',
  'appium.app.file.size_bytes': 'appium.provider.name',
}

/**
 * Whether a rendered control (bare path) is the mode control that reveals a
 * setting (bare path) the current mode hides: a .type, .mode or _mode control
 * of one of the setting's ancestors, or one EXTRA_GOVERNING_CONTROLS names.
 */
export function isGoverningRuntimeControl(candidate: string, target: string): boolean {
  if (candidate === target) return false
  if (EXTRA_GOVERNING_CONTROLS[target] === candidate) return true
  const segments = target.split('.')
  for (let length = segments.length - 1; length >= 1; length--) {
    const ancestor = segments.slice(0, length).join('.')
    if (GOVERNING_CONTROL_SUFFIXES.some(suffix => candidate === `${ancestor}${suffix}`)) return true
  }
  return false
}

/**
 * Scrolls to and focuses the first control for the given config paths (with
 * or without the config. prefix): an exact path first, then a control inside
 * a matched subtree, then a sub-editor that holds the path, then the mode
 * control that reveals a setting the current mode hides. Returns whether a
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
    ?? match((candidate, target) => isGoverningRuntimeControl(candidate, target))
  if (!element) return false
  const control = element.matches(ANY_CONTROL)
    ? element
    : element.querySelector(VALUE_CONTROL) ?? element.querySelector(ANY_CONTROL)
  const focusTarget = (control ?? element) as HTMLElement
  // A control inside a closed disclosure cannot take focus: open its way there.
  for (let box = focusTarget.closest('details'); box; box = box.parentElement?.closest('details') ?? null) box.open = true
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
