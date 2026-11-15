// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { vi } from 'vitest'

import type { ScenarioRuntimeSettingsDraft } from '../../types'
import {
  EMPTY_RUNTIME_DRAFT,
  applyRuntimeOverrideEdit,
  prepareRuntimeLayer,
  prepareRuntimeOverrideReader,
} from '../runtimeSettingsModel'
import type { RuntimeOverrideTabContext } from './runtimeOverrideTabContext'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

/** A mounted root for one tab test, with helpers to drive its controls. */
export function createTabHarness() {
  let container: HTMLDivElement
  let root: Root
  return {
    setup() {
      container = document.createElement('div')
      document.body.appendChild(container)
      root = createRoot(container)
    },
    teardown() {
      act(() => root.unmount())
      container.remove()
    },
    render(node: ReactNode) {
      act(() => root.render(node))
    },
    get container() {
      return container
    },
  }
}

/**
 * A layer context over `row` that writes through the runtime settings model,
 * as the group editor's does; `commit` and `resetPaths` record the writes.
 */
export function overrideTabContext(row?: ScenarioRuntimeSettingsDraft) {
  const reader = prepareRuntimeOverrideReader(prepareRuntimeLayer(row))
  const commit = vi.fn<(next: ScenarioRuntimeSettingsDraft) => void>()
  const resetPaths = vi.fn<(...paths: string[]) => void>()
  const ctx: RuntimeOverrideTabContext = {
    row,
    draft: row ?? { ...EMPTY_RUNTIME_DRAFT },
    commit,
    editSection: (section, next) => commit(applyRuntimeOverrideEdit(row, section, next as Record<string, unknown>)),
    resetPaths,
    overridden: path => reader.isOverridden(path),
    overrideValue: path => reader.value(path),
    boolOverride: path => (reader.isOverridden(path) ? Boolean(reader.value(path)) : undefined),
    stringOverride: path => (reader.isOverridden(path) ? String(reader.value(path) ?? '') : undefined),
    triInherited: (_paths, inheritedValue) => inheritedValue,
    field: (path, _label, control) => <div key={path} data-override-path={path}>{control}</div>,
  }
  return { ctx, commit, resetPaths, lastCommit: () => commit.mock.calls[commit.mock.calls.length - 1]?.[0] }
}

export function changeValue(element: HTMLInputElement | HTMLSelectElement, value: string) {
  act(() => {
    const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event(element instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}
