// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { renderProtocolOverrideFields } from './ProtocolOverrideTab'
import { REDACTED_SECRET } from '../runtime-settings/scenarioOverrideValues'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('renderProtocolOverrideFields run secret hint', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
  })

  const renderWith = (values: Record<string, string>) => {
    act(() => root.render(<>{renderProtocolOverrideFields({
      section: 'kafka',
      paths: Object.keys(values),
      effectiveAt: path => values[path],
      inheritedAt: () => undefined,
      overridden: path => path in values,
      overrideValue: path => values[path],
      edit: () => {},
      renderField: (path, _label, control) => <div key={path} data-path={path}>{control}</div>,
    })}</>))
  }
  const hint = (path: string) => container.querySelector(`[data-path="${path}"] .runtime-override-run-secret-hint`)

  it('shows the hint for a URL only when it carries a credential', () => {
    renderWith({ 'kafka.schema_registry_url': 'https://registry.example.test:8081' })
    expect(hint('kafka.schema_registry_url')).toBeNull()
    renderWith({ 'kafka.schema_registry_url': 'https://svc:typed-pass@registry.example.test:8081' })
    expect(hint('kafka.schema_registry_url')).not.toBeNull()
    renderWith({ 'kafka.schema_registry_url': REDACTED_SECRET })
    expect(hint('kafka.schema_registry_url')).not.toBeNull()
  })
})
