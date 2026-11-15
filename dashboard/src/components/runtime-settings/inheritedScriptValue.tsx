import { createElement, Fragment, type ReactNode } from 'react'

import {
  InheritedScriptValueContext,
  OverrideFieldPathsContext,
  withScriptValueInheritText,
  type InheritedScriptValueState,
} from './inheritedScriptValueState'

// The providers and wrapper behind inheritedScriptValueState: a mount with no
// single script says INHERIT_SCRIPT_VALUE ("Inherit (script default)") where it cannot name the inherited value.

export function InheritedScriptValueProvider({ unknown, children }: InheritedScriptValueState & { children: ReactNode }) {
  return <InheritedScriptValueContext.Provider value={{ unknown }}>{children}</InheritedScriptValueContext.Provider>
}

/** The override paths of the field a control renders in (RuntimeOverrideField). */
export function OverrideFieldPathsProvider({ paths, children }: { paths: readonly string[]; children: ReactNode }) {
  return <OverrideFieldPathsContext.Provider value={paths}>{children}</OverrideFieldPathsContext.Provider>
}

/**
 * The control tree as withScriptValueInheritText reads it when `unknown`, else
 * unchanged; with `unknownAt`, each element marked with INHERIT_PATH_ATTRIBUTE
 * follows its own field's path.
 */
export function ScriptValueInheritText({ unknown, unknownAt, children }: { unknown: boolean; unknownAt?: InheritedScriptValueState['unknown']; children: ReactNode }) {
  const shown = unknown || unknownAt ? withScriptValueInheritText(children, unknownAt, unknown) : children
  // A static child list stays a list of arguments, so it needs no keys.
  return Array.isArray(shown) ? createElement(Fragment, null, ...shown) : <>{shown}</>
}
