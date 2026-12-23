import type { ScriptActionDefinition as Action, ScriptDefinition } from '../types/scripts'
import type { DslCatalogAction } from './dslActionCatalog'
import type { IssueDetail } from './IssueDetailsDialog'
import { humanizeActionType } from './scriptActionHelpers'
import { APPIUM_LAUNCH_APP_ACTION } from './scriptActionTemplates'
import { jsonPathForActionStepPath, phaseActionsForScript, resolveNestedAction, updateNestedAction, type AuthorCodeFocus } from './scriptEditorJsonModel'

export function humanActionType(type: string) {
  return humanizeActionType((type || '').replace(/^control_/, ''))
}

/**
 * Builds a structurally complete initial action draft for the selected type.
 * Container blocks include their required slots/branches so "Insert inside"
 * and the inspector can immediately populate them; protocol-scoped actions
 * default to `think_time_after: true`.
 */
export function buildInitialActionDraft(
  type: string,
  seed: Action,
  spec?: Pick<DslCatalogAction, 'type' | 'protocols'> | null,
  editedName?: string,
): Action {
  const isProtocolScoped = spec ? !spec.protocols.includes('*') : type === seed.type
  const base: Action = {
    name: editedName ?? '',
    target: '',
    type,
    ...(isProtocolScoped ? { think_time_after: true } : {}),
  }
  if (type === seed.type) {
    return {
      ...structuredClone(seed),
      name: editedName ?? '',
      type,
      ...(isProtocolScoped ? { think_time_after: seed.think_time_after ?? true } : {}),
    }
  }
  switch (type) {
    case 'control_loop':
      return { ...base, control: { count: 1, steps: [] } } as Action
    case 'control_if':
      return { ...base, control: { condition: { op: 'exists', left: '' }, steps: [] } } as Action
    case 'control_switch':
      return { ...base, control: { cases: [{ condition: { op: 'exists', left: '' }, steps: [] }], default: [] } } as Action
    case 'control_parallel':
      return { ...base, control: { branches: [{ name: 'Branch 1', steps: [] }, { name: 'Branch 2', steps: [] }], concurrency: 2 } } as Action
    case 'ws_on_message':
      return { ...base, control: { steps: [] } } as Action
    case 'http_sequence':
      return { ...base, params: { requests: [{ name: 'Request 1', type: 'GET', method: 'GET', target: '/' }] } } as Action
    case 'http_async_start':
      return { ...base, params: { id: 'async_1', pattern: 'poll', interval_ms: 1000, request: { name: 'Async Request', type: 'GET', method: 'GET', target: '/' } } } as Action
    case 'http_oauth2_token':
      return { ...base, params: { grant_type: 'client_credentials', token_url: '', client_id: '' } } as Action
    case 'native_javascript':
      return { ...base, params: { source: 'return {};', inputs: {}, timeout_ms: 5000 } } as Action
    case 'cookie_set':
      return { ...base, params: { name: '', value: '' } } as Action
    case 'appium_launch_app':
      // The mode is required; a launch starts as a cold one.
      return { ...base, params: { ...APPIUM_LAUNCH_APP_ACTION.params } } as Action
    default:
      return base
  }
}

export function actionBreadcrumb(script: ScriptDefinition, focus: AuthorCodeFocus) {
  const root = phaseActionsForScript(script, focus.phase)[focus.actionIndex]
  const names = [focus.phase === 'action' ? 'Actions' : humanActionType(focus.phase), root?.name || `Action ${focus.actionIndex + 1}`]
  for (let i = 0; root && i < (focus.stepPath?.length || 0); i++) {
    updateNestedAction(root, focus.stepPath!.slice(0, i + 1), action => { names.push(action.name || humanActionType(action.type)); return action })
  }
  return names.join(' › ')
}

export type InsertPosition = 'end' | 'before' | 'after' | 'inside'

/**
 * A target array inside a container action, named by its step-path segment
 * prefix without the trailing index (`loop`, `then`, `else`, `default`,
 * `case[c]`, `branches[b].steps`, `requests`).
 */
export interface InsertInsideSlot {
  value: string
  label: string
}

/**
 * Lists every container slot `insertAuthorAction(..., 'inside', ...)` can
 * append to for `action`.
 */
export function insertInsideSlotsForAction(action: Action | null | undefined): InsertInsideSlot[] {
  if (!action) return []
  switch ((action.type || '').trim().toLowerCase()) {
    case 'control_loop':
      return [{ value: 'loop', label: 'Loop body' }]
    case 'control_if':
      return [
        { value: 'then', label: 'Then branch' },
        { value: 'else', label: 'Else branch' },
      ]
    case 'control_switch': {
      const cases = (action.control?.cases || []).map((_, index) => ({
        value: `case[${index}]`,
        label: `Case ${index + 1}`,
      }))
      return [...cases, { value: 'default', label: 'Default' }]
    }
    case 'control_parallel':
      return (action.control?.branches || []).map((branch, index) => ({
        value: `branches[${index}].steps`,
        label: branch.name?.trim() ? `Branch: ${branch.name.trim()}` : `Branch ${index + 1}`,
      }))
    case 'ws_on_message':
      return [{ value: 'then', label: 'Callback steps' }]
    case 'http_async_start':
      return [
        { value: 'on_response', label: 'On response' },
        { value: 'on_request', label: 'Before request' },
        { value: 'on_body_chunk', label: 'On body chunk' },
      ]
    case 'http_sequence':
      return [{ value: 'requests', label: 'Sequence requests' }]
    default:
      return []
  }
}

export const HTTP_ASYNC_CALLBACK_NAMES = new Set(['on_request', 'on_response', 'on_body_chunk'])
export const MAX_HTTP_ASYNC_CALLBACK_STEPS = 64

const HTTP_SUPPORTED_METHODS = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)$/i
const HTTP_SEQUENCE_CHILD_TYPES = /^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|request|llm_request)$/i
const PARALLEL_FORBIDDEN_TYPES = new Set(['control_parallel', 'rendezvous', 'http_async_start', 'http_async_stop', 'http_sync'])
const ASYNC_CALLBACK_FORBIDDEN_TYPES = new Set(['http_async_start', 'http_sync', 'control_parallel', 'rendezvous'])
const LOOP_CONTROL_TYPES = new Set(['control_break', 'control_continue'])

function canonicalSlotActionType(actionType: string): string {
  const lower = (actionType || '').trim().toLowerCase()
  return lower.startsWith('loadrunner_') ? `source_${lower.slice('loadrunner_'.length)}` : lower
}

/**
 * Reports whether the chosen insertion point targets the `params.requests`
 * array of an `http_sequence`.
 */
export function isHTTPSequenceSlot(
  root: Action | null | undefined,
  position: InsertPosition,
  anchorStepPath?: string[],
  insideSlot?: string,
): boolean {
  if (!root || position === 'end') return false
  const path = anchorStepPath || []
  const parentSteps = position === 'inside' ? path : path.slice(0, -1)
  const parent = resolveNestedAction(root ?? undefined, parentSteps)
  if (!parent || canonicalSlotActionType(parent.type) !== 'http_sequence') return false
  const targetSlot = position === 'inside'
    ? (insideSlot || insertInsideSlotsForAction(parent)[0]?.value || '')
    : (path[path.length - 1] || '').replace(/\[\d+\]$/, '')
  return targetSlot === 'requests'
}

/**
 * Reports whether the chosen insertion point targets the `params.requests`
 * array of a concurrent `http_sequence` (where `llm_request` and non-zero
 * child think time are forbidden).
 */
export function isConcurrentHTTPSequenceSlot(
  root: Action | null | undefined,
  position: InsertPosition,
  anchorStepPath?: string[],
  insideSlot?: string,
): boolean {
  if (!isHTTPSequenceSlot(root, position, anchorStepPath, insideSlot)) return false
  const path = anchorStepPath || []
  const parentSteps = position === 'inside' ? path : path.slice(0, -1)
  const parent = resolveNestedAction(root ?? undefined, parentSteps)
  return String(parent?.params?.execution_mode || '').trim().toLowerCase() === 'concurrent'
}

function validateParallelSubtree(actions: readonly Action[], loopDepth: number): string | null {
  for (const action of actions) {
    const canonical = canonicalSlotActionType(action.type)
    if (PARALLEL_FORBIDDEN_TYPES.has(canonical)) {
      return `${humanActionType(canonical)} is not permitted inside a parallel branch.`
    }
    if (LOOP_CONTROL_TYPES.has(canonical) && loopDepth === 0) {
      return `${humanActionType(canonical)} requires a loop inside the same parallel branch.`
    }
    const control = action.control
    if (!control) continue
    if (control.steps?.length) {
      const nextDepth = canonical === 'control_loop' ? loopDepth + 1 : loopDepth
      const nested = validateParallelSubtree(control.steps, nextDepth)
      if (nested) return nested
    }
    if (control.else?.length) {
      const nested = validateParallelSubtree(control.else, loopDepth)
      if (nested) return nested
    }
    if (control.cases?.length) {
      for (const switchCase of control.cases) {
        if (switchCase.steps?.length) {
          const nested = validateParallelSubtree(switchCase.steps, loopDepth)
          if (nested) return nested
        }
      }
    }
    if (control.default?.length) {
      const nested = validateParallelSubtree(control.default, loopDepth)
      if (nested) return nested
    }
    if (control.branches?.length) {
      for (const branch of control.branches) {
        if (branch.steps?.length) {
          const nested = validateParallelSubtree(branch.steps, loopDepth)
          if (nested) return nested
        }
      }
    }
  }
  return null
}

function validateAsyncCallbackSubtree(actions: readonly Action[], loopDepth: number): string | null {
  for (const action of actions) {
    const canonical = canonicalSlotActionType(action.type)
    if (ASYNC_CALLBACK_FORBIDDEN_TYPES.has(canonical)) {
      return `${humanActionType(canonical)} is not permitted inside an async conversation callback.`
    }
    if (LOOP_CONTROL_TYPES.has(canonical) && loopDepth === 0) {
      return `${humanActionType(canonical)} inside an async conversation callback requires a loop inside the same callback.`
    }
    const control = action.control
    if (!control) continue
    if (control.steps?.length) {
      const nextDepth = canonical === 'control_loop' ? loopDepth + 1 : loopDepth
      const nested = validateAsyncCallbackSubtree(control.steps, nextDepth)
      if (nested) return nested
    }
    if (control.else?.length) {
      const nested = validateAsyncCallbackSubtree(control.else, loopDepth)
      if (nested) return nested
    }
    if (control.cases?.length) {
      for (const switchCase of control.cases) {
        if (switchCase.steps?.length) {
          const nested = validateAsyncCallbackSubtree(switchCase.steps, loopDepth)
          if (nested) return nested
        }
      }
    }
    if (control.default?.length) {
      const nested = validateAsyncCallbackSubtree(control.default, loopDepth)
      if (nested) return nested
    }
    if (control.branches?.length) {
      for (const branch of control.branches) {
        if (branch.steps?.length) {
          const nested = validateAsyncCallbackSubtree(branch.steps, loopDepth)
          if (nested) return nested
        }
      }
    }
  }
  return null
}

/**
 * Checks whether adding `addedCount` steps to an `http_async_start` or
 * `ws_on_message` callback branch would exceed `MAX_HTTP_ASYNC_CALLBACK_STEPS` (64).
 */
export function asyncCallbackStepCountProblem(
  root: Action | null | undefined,
  position: InsertPosition,
  anchorStepPath?: string[],
  insideSlot?: string,
  addedCount = 1,
): string | null {
  if (!root || position === 'end' || addedCount <= 0 || (position !== 'inside' && !anchorStepPath?.length)) return null
  const path = anchorStepPath || []
  const parentSteps = position === 'inside' ? path : path.slice(0, -1)
  const parent = resolveNestedAction(root ?? undefined, parentSteps)
  if (!parent) return null
  const parentType = canonicalSlotActionType(parent.type)
  if (parentType !== 'http_async_start' && parentType !== 'ws_on_message') return null
  if (parentType === 'ws_on_message') {
    const existing = parent.control?.steps?.length || 0
    if (existing + addedCount > MAX_HTTP_ASYNC_CALLBACK_STEPS) {
      return `A WebSocket message callback can hold at most ${MAX_HTTP_ASYNC_CALLBACK_STEPS} steps.`
    }
    return null
  }
  let existing = 0
  if (position === 'inside') {
    const slot = insideSlot || insertInsideSlotsForAction(parent)[0]?.value || ''
    const branch = parent.control?.branches?.find(candidate => (candidate.name || '').trim() === slot)
    existing = branch?.steps?.length || 0
  } else {
    const match = /^branches\[(\d+)\]\.steps\[\d+\]$/.exec(path[path.length - 1] || '')
    existing = match ? (parent.control?.branches?.[Number(match[1])]?.steps?.length || 0) : 0
  }
  if (existing + addedCount > MAX_HTTP_ASYNC_CALLBACK_STEPS) {
    return `An async conversation callback can hold at most ${MAX_HTTP_ASYNC_CALLBACK_STEPS} steps.`
  }
  return null
}

function hasNonZeroThinkTime(thinkTime: Action['think_time']): boolean {
  if (!thinkTime) return false
  return Boolean(
    thinkTime.mean_ms
    || thinkTime.std_ms
    || thinkTime.min_ms
    || thinkTime.max_ms
    || thinkTime.min_percent
    || thinkTime.max_percent,
  )
}

/**
 * Checks whether an action (including any nested control.* subtree) is
 * permitted at the chosen insertion point inside `root` (top-level action of
 * the phase). Returns a user-facing error message when forbidden, or null
 * when allowed.
 */
export function validateActionSubtreeForInsertSlot(
  action: Action,
  root: Action | null | undefined,
  position: InsertPosition,
  anchorStepPath?: string[],
  insideSlot?: string,
): string | null {
  if (!root || position === 'end' || (position !== 'inside' && !anchorStepPath?.length)) return null
  const canonical = canonicalSlotActionType(action.type)
  const path = anchorStepPath || []
  const parentSteps = position === 'inside' ? path : path.slice(0, -1)
  const parent = resolveNestedAction(root ?? undefined, parentSteps)
  const targetSlot = position === 'inside'
    ? (insideSlot || insertInsideSlotsForAction(parent)[0]?.value || '')
    : (path[path.length - 1] || '').replace(/\[\d+\]$/, '')

  if (isHTTPSequenceSlot(root, position, anchorStepPath, insideSlot)) {
    if (!HTTP_SEQUENCE_CHILD_TYPES.test(canonical)) {
      return 'HTTP sequences can only contain HTTP request actions.'
    }
    const rawMethod = (action.method || '').trim().toUpperCase()
    const kind = canonical.toUpperCase()
    const effectiveMethod = rawMethod || (canonical === 'llm_request' ? 'POST' : kind)
    if (!HTTP_SUPPORTED_METHODS.test(effectiveMethod)) {
      return 'HTTP sequence requests require a supported HTTP method.'
    }
    if (action.body_multipart && (action.body || action.body_file || action.body_encoding)) {
      return 'HTTP sequence children cannot combine body_multipart with body, body_file, or body_encoding.'
    }
    if (isConcurrentHTTPSequenceSlot(root, position, anchorStepPath, insideSlot)) {
      if (canonical === 'llm_request') {
        return 'LLM requests cannot run inside a concurrent HTTP sequence.'
      }
      if (kind !== '' && kind !== 'REQUEST' && kind !== effectiveMethod) {
        return 'Concurrent HTTP sequence children must be HTTP requests matching their method.'
      }
      if (action.body_file) {
        return 'Concurrent HTTP sequence children must use inline bodies (body_file is not allowed).'
      }
      if (action.control) {
        return 'Concurrent HTTP sequence children cannot contain control blocks.'
      }
      if (action.params?.html_step !== undefined) {
        return 'HTML-mode steps (params.html_step) cannot run in a concurrent HTTP sequence.'
      }
      if (hasNonZeroThinkTime(action.think_time)) {
        return 'Concurrent HTTP sequence child think time must be zero; use the group think time.'
      }
    }
    return null
  }

  const countProblem = asyncCallbackStepCountProblem(root, position, anchorStepPath, insideSlot, 1)
  if (countProblem) return countProblem

  // Walk the enclosing chain to check parallel-branch and async-callback runtime safety rules.
  let current: Action | null = root
  let insideParallel = false
  let loopDepthInParallel = 0
  let insideAsyncCallback = false
  let loopDepthInAsyncCallback = 0
  for (const segment of parentSteps) {
    if (!current) break
    const currentType = canonicalSlotActionType(current.type)
    if (currentType === 'control_parallel' && /^branches\[\d+\]\.steps\[\d+\]$/.test(segment)) {
      insideParallel = true
      loopDepthInParallel = 0
    } else if (insideParallel && currentType === 'control_loop' && /^loop\[\d+\]$/.test(segment)) {
      loopDepthInParallel++
    }
    if (currentType === 'http_async_start' && /^branches\[\d+\]\.steps\[\d+\]$/.test(segment)) {
      insideAsyncCallback = true
      loopDepthInAsyncCallback = 0
    } else if (insideAsyncCallback && currentType === 'control_loop' && /^loop\[\d+\]$/.test(segment)) {
      loopDepthInAsyncCallback++
    }
    current = resolveNestedAction(current, [segment])
  }
  const currentType = current ? canonicalSlotActionType(current.type) : ''
  if (currentType === 'control_parallel' && /^branches\[\d+\]\.steps$/.test(targetSlot)) {
    insideParallel = true
    loopDepthInParallel = 0
  } else if (insideParallel && currentType === 'control_loop' && targetSlot === 'loop') {
    loopDepthInParallel++
  }
  if (currentType === 'http_async_start' && (HTTP_ASYNC_CALLBACK_NAMES.has(targetSlot) || /^branches\[\d+\]\.steps$/.test(targetSlot))) {
    insideAsyncCallback = true
    loopDepthInAsyncCallback = 0
  } else if (insideAsyncCallback && currentType === 'control_loop' && targetSlot === 'loop') {
    loopDepthInAsyncCallback++
  }

  if (insideParallel) {
    const parallelProblem = validateParallelSubtree([action], loopDepthInParallel)
    if (parallelProblem) return parallelProblem
  }
  if (insideAsyncCallback) {
    return validateAsyncCallbackSubtree([action], loopDepthInAsyncCallback)
  }
  return null
}

/**
 * Checks whether `actionType` is permitted at the chosen insertion point
 * inside `root` (top-level action of the phase). Returns a user-facing error
 * message when forbidden, or null when allowed.
 */
export function validateActionForInsertSlot(
  actionType: string,
  root: Action | null | undefined,
  position: InsertPosition,
  anchorStepPath?: string[],
  insideSlot?: string,
): string | null {
  return validateActionSubtreeForInsertSlot(
    { name: '', type: actionType, target: '' },
    root,
    position,
    anchorStepPath,
    insideSlot,
  )
}

function resolveInsideSlotArray(parent: Action, slot: string): Action[] {
  if (slot === 'loop' || slot === 'then') {
    parent.control = { ...parent.control, steps: parent.control?.steps || [] }
    return parent.control.steps!
  }
  if (slot === 'else') {
    parent.control = { ...parent.control, else: parent.control?.else || [] }
    return parent.control.else!
  }
  if (slot === 'default') {
    parent.control = { ...parent.control, default: parent.control?.default || [] }
    return parent.control.default!
  }
  const caseMatch = /^case\[(\d+)\]$/.exec(slot)
  if (caseMatch) {
    const switchCase = parent.control?.cases?.[Number(caseMatch[1])]
    if (!switchCase) throw new Error('The selected switch case no longer exists.')
    switchCase.steps = switchCase.steps || []
    return switchCase.steps
  }
  const branchMatch = /^branches\[(\d+)\]\.steps$/.exec(slot)
  if (branchMatch) {
    const branch = parent.control?.branches?.[Number(branchMatch[1])]
    if (!branch) throw new Error('The selected parallel branch no longer exists.')
    branch.steps = branch.steps || []
    return branch.steps
  }
  if (slot === 'requests') {
    const existing = Array.isArray(parent.params?.requests) ? (parent.params!.requests as Action[]) : []
    parent.params = { ...(parent.params || {}), requests: existing }
    return existing
  }
  throw new Error('The selected branch or slot no longer exists.')
}

export function insertAuthorAction(
  script: ScriptDefinition,
  action: Action,
  phase: 'init' | 'action' | 'teardown',
  position: InsertPosition,
  anchor?: AuthorCodeFocus | null,
  insideSlot?: string,
) {
  const next = structuredClone(script)
  const collection = phase === 'action' ? 'actions' : phase
  const list = next[collection] || (next[collection] = [])
  let index = list.length
  let stepPath: string[] | undefined
  let containerPath = ''
  if (position !== 'end') {
    if (!anchor || anchor.phase !== phase || !list[anchor.actionIndex]) throw new Error('Select an action in this phase first.')
    index = anchor.actionIndex
    if (position === 'inside' || anchor.stepPath?.length) {
      const root = list[index]
      const parentSteps = position === 'inside' ? anchor.stepPath || [] : anchor.stepPath!.slice(0, -1)
      let inserted = false
      list[index] = updateNestedAction(root, parentSteps, parent => {
        const parentPath = `${collection}[${index}]${jsonPathForActionStepPath(parentSteps)}`
        let segment = ''
        let items: Action[] | undefined
        if (position === 'inside') {
          const slots = insertInsideSlotsForAction(parent)
          if (slots.length === 0) throw new Error('Select a loop, if, switch, parallel, WebSocket callback, async conversation, or HTTP sequence block to insert inside.')
          const slot = insideSlot || slots[0].value
          if (!slots.some(candidate => candidate.value === slot)) throw new Error('The selected branch or slot no longer exists.')
          if (canonicalSlotActionType(parent.type) === 'http_async_start' && HTTP_ASYNC_CALLBACK_NAMES.has(slot)) {
            const branches = [...(parent.control?.branches || [])]
            let branchIdx = branches.findIndex(branch => (branch.name || '').trim() === slot)
            if (branchIdx < 0) {
              branches.push({ name: slot, steps: [] })
              branchIdx = branches.length - 1
            } else {
              branches[branchIdx] = { ...branches[branchIdx], steps: [...(branches[branchIdx].steps || [])] }
            }
            // http_async_start.control accepts only branches; preserve no extra fields.
            parent.control = { branches }
            items = branches[branchIdx].steps!
            segment = `branches[${branchIdx}].steps[${items.length}]`
          } else {
            items = resolveInsideSlotArray(parent, slot)
            segment = `${slot}[${items.length}]`
          }
        } else {
          segment = anchor.stepPath![anchor.stepPath!.length - 1]
          const suffix = jsonPathForActionStepPath([segment])
          const tokens = suffix.match(/[^.[\]]+/g) || []
          let node: unknown = parent
          for (const token of tokens.slice(0, -1)) node = node && typeof node === 'object' ? (node as Record<string, unknown>)[token] : undefined
          if (Array.isArray(node)) items = node as Action[]
        }
        if (!items) throw new Error('The selected insertion point no longer exists.')
        const match = /\[(\d+)\]$/.exec(segment)!
        const at = Number(match[1]) + (position === 'after' ? 1 : 0)
        items.splice(at, 0, structuredClone(action))
        stepPath = [...parentSteps, segment.replace(/\[\d+\]$/, `[${at}]`)]
        containerPath = parentPath + jsonPathForActionStepPath([segment]).replace(/\[\d+\]$/, '')
        inserted = true
        return parent
      })
      if (!inserted) throw new Error('The selected insertion point no longer exists.')
    } else {
      index += position === 'after' ? 1 : 0
      list.splice(index, 0, structuredClone(action))
    }
  } else list.push(structuredClone(action))
  return { script: next, focus: { phase, actionIndex: index, stepPath } as AuthorCodeFocus, containerPath }
}

export function dedupeAuthorIssues(issues: IssueDetail[]) {
  const seen = new Set<string>()
  return issues.filter(issue => {
    const normalized = issue.title.toLowerCase().replace(/^(validation failed:\s*)/, '').replace(/\s+/g, ' ').trim()
    const key = `${issue.severity}:${issue.source || ''}:${normalized}`
    if (seen.has(key)) return false
    seen.add(key)
    return true
  })
}

export function changedDocumentLines(before: string, after: string) {
  const a = before.split('\n'), b = after.split('\n')
  let prefix = 0
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) prefix++
  let suffix = 0
  while (suffix < a.length - prefix && suffix < b.length - prefix && a[a.length - 1 - suffix] === b[b.length - 1 - suffix]) suffix++
  return { line: prefix + 1, removed: a.slice(prefix, a.length - suffix).join('\n'), added: b.slice(prefix, b.length - suffix).join('\n') }
}

/**
 * Keep each existing breakpoint attached to its action when a sibling is
 * inserted.
 */
export function remapInsertedBreakpoints(breakpoints: import('../types').ScriptDebugBreakpoint[], focus: AuthorCodeFocus) {
  return breakpoints.map(bp => {
    if ((bp.phase || 'action') !== focus.phase) return bp
    if (!focus.stepPath?.length) return bp.action_index >= focus.actionIndex ? { ...bp, action_index: bp.action_index + 1 } : bp
    if (bp.action_index !== focus.actionIndex) return bp
    const inserted = focus.stepPath
    // Bare request_index only targets a top-level http_sequence (matching Go's
    // hasBreakpointLocked len(StepPath) <= 1 invariant). Nested sequence
    // requests use step_path and fall through to the segment-shift branch below.
    if (!bp.step_path?.length && bp.request_index != null) {
      if (inserted.length !== 1) return bp
      const at = /^requests\[(\d+)\]$/.exec(inserted[0])
      if (!at || bp.request_index < Number(at[1])) return bp
      return { ...bp, request_index: bp.request_index + 1 }
    }
    const path = bp.step_path || []
    const depth = inserted.length - 1
    if (path.length <= depth || inserted.slice(0, depth).some((segment, index) => path[index] !== segment)) return bp
    const a = /^(.*)\[(\d+)\]$/.exec(inserted[depth]), b = /^(.*)\[(\d+)\]$/.exec(path[depth])
    if (!a || !b || a[1] !== b[1] || Number(b[2]) < Number(a[2])) return bp
    const moved = [...path]; moved[depth] = `${b[1]}[${Number(b[2]) + 1}]`
    return { ...bp, step_path: moved }
  })
}
