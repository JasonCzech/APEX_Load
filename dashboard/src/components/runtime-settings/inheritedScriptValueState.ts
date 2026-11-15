import { cloneElement, createContext, Fragment, isValidElement, useContext, type ReactNode } from 'react'

// A mount that stands for groups with no single script (scenario defaults,
// test overrides, a plan entry), or whose script has not loaded, cannot name
// the value an inheriting field resolves to: each group's script decides it.
// Its inherit options and placeholders then say so instead of printing the
// engine default as if it were the value that runs. The providers live in
// inheritedScriptValue.tsx.

/** What an inheriting field shows when its value comes from a script this mount does not know. */
export const INHERIT_SCRIPT_VALUE = 'Inherit (script default)'

/**
 * Marks the field a host element inside a section-wide control renders, so
 * its inherit text follows that field's path rather than the section's: a row
 * below that states one leaf of a section leaves the other leaves unknown.
 */
export const INHERIT_PATH_ATTRIBUTE = 'data-inherit-path'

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

/** Whether the value below this layer comes from a script the mount does not know, per path. */
export function useInheritedScriptValueAt(): InheritedScriptValueState['unknown'] {
  return useContext(InheritedScriptValueContext).unknown
}

const isInheritText = (value: unknown): value is string => typeof value === 'string' && value.startsWith('Inherit (')

/** An option's text, also when JSX builds it from several parts (`Inherit ({label})`). */
function optionText(children: unknown): string | undefined {
  if (typeof children === 'string') return children
  if (Array.isArray(children) && children.every(part => typeof part === 'string' || typeof part === 'number')) return children.join('')
  return undefined
}

/**
 * The control tree with every "Inherit (<value>)" placeholder, inherit
 * placeholder prop and empty select option reading INHERIT_SCRIPT_VALUE.
 * Host elements and fragments are walked; a component reads the state itself
 * (see TriStateOverrideSelect), since its own output is not part of this tree.
 * `unknown` applies to the whole tree; with `unknownAt`, an element carrying
 * INHERIT_PATH_ATTRIBUTE decides its own subtree by that path.
 */
export function withScriptValueInheritText(node: ReactNode, unknownAt?: InheritedScriptValueState['unknown'], unknown = true): ReactNode {
  if (Array.isArray(node)) {
    let changed = false
    const next = node.map(child => {
      const rewritten = withScriptValueInheritText(child, unknownAt, unknown)
      if (rewritten !== child) changed = true
      return rewritten
    })
    return changed ? next : node
  }
  if (!isValidElement(node)) return node
  const props = node.props as Record<string, unknown>
  const fieldPath = props[INHERIT_PATH_ATTRIBUTE]
  const here = unknownAt && typeof fieldPath === 'string' ? unknownAt([fieldPath]) : unknown
  const patch: Record<string, unknown> = {}
  if (here && isInheritText(props.placeholder)) patch.placeholder = INHERIT_SCRIPT_VALUE
  if (here && isInheritText(props.inheritPlaceholder)) patch.inheritPlaceholder = INHERIT_SCRIPT_VALUE
  let children: ReactNode = props.children as ReactNode
  if (node.type === 'option' && props.value === '') {
    if (here && isInheritText(optionText(children))) children = INHERIT_SCRIPT_VALUE
  } else if ((typeof node.type === 'string' || node.type === Fragment) && children !== undefined) {
    children = withScriptValueInheritText(children, unknownAt, here)
  }
  const childrenChanged = children !== props.children
  if (!childrenChanged && Object.keys(patch).length === 0) return node
  if (!childrenChanged) return cloneElement(node, patch)
  // Passed as arguments, so a static child list keeps needing no keys.
  return Array.isArray(children) ? cloneElement(node, patch, ...children) : cloneElement(node, patch, children)
}
