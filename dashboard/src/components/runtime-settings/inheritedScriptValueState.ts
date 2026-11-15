import { cloneElement, createContext, Fragment, isValidElement, useContext, type ReactNode } from 'react'

// A mount that stands for groups with no single script (scenario defaults,
// test overrides, a plan entry), or whose script has not loaded, cannot name
// the value an inheriting field resolves to: each group's script decides it.
// Its inherit options and placeholders then say so instead of printing the
// engine default as if it were the value that runs. The providers live in
// inheritedScriptValue.tsx.

/** What an inheriting field shows when its value comes from a script this mount does not know. */
export const INHERIT_SCRIPT_VALUE = 'Inherit (script value)'

export interface InheritedScriptValueState {
  /** True when the value below this layer at `paths` comes from a script the mount does not know. */
  unknown: (paths: readonly string[]) => boolean
}

const KNOWN: InheritedScriptValueState = { unknown: () => false }

export const InheritedScriptValueContext = createContext<InheritedScriptValueState>(KNOWN)
export const OverrideFieldPathsContext = createContext<readonly string[] | null>(null)

/**
 * Whether an inheriting control at `paths` (else the field it renders in)
 * resolves to a script value this mount does not know.
 */
export function useInheritsUnknownScriptValue(paths?: readonly string[]): boolean {
  const state = useContext(InheritedScriptValueContext)
  const fieldPaths = useContext(OverrideFieldPathsContext)
  return state.unknown(paths ?? fieldPaths ?? [])
}

const isInheritText = (value: unknown): value is string => typeof value === 'string' && value.startsWith('Inherit (')

/**
 * The control tree with every "Inherit (<value>)" placeholder, inherit
 * placeholder prop and empty select option reading INHERIT_SCRIPT_VALUE.
 * Host elements and fragments are walked; a component reads the state itself
 * (see TriStateOverrideSelect), since its own output is not part of this tree.
 */
export function withScriptValueInheritText(node: ReactNode): ReactNode {
  if (Array.isArray(node)) {
    let changed = false
    const next = node.map(child => {
      const rewritten = withScriptValueInheritText(child)
      if (rewritten !== child) changed = true
      return rewritten
    })
    return changed ? next : node
  }
  if (!isValidElement(node)) return node
  const props = node.props as Record<string, unknown>
  const patch: Record<string, unknown> = {}
  if (isInheritText(props.placeholder)) patch.placeholder = INHERIT_SCRIPT_VALUE
  if (isInheritText(props.inheritPlaceholder)) patch.inheritPlaceholder = INHERIT_SCRIPT_VALUE
  let children: ReactNode = props.children as ReactNode
  if (node.type === 'option' && props.value === '' && isInheritText(children)) {
    children = INHERIT_SCRIPT_VALUE
  } else if ((typeof node.type === 'string' || node.type === Fragment) && children !== undefined) {
    children = withScriptValueInheritText(children)
  }
  const childrenChanged = children !== props.children
  if (!childrenChanged && Object.keys(patch).length === 0) return node
  if (!childrenChanged) return cloneElement(node, patch)
  // Passed as arguments, so a static child list keeps needing no keys.
  return Array.isArray(children) ? cloneElement(node, patch, ...children) : cloneElement(node, patch, children)
}
