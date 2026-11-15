// @vitest-environment jsdom
import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ErrorsLoggingOverrideTab, { type ErrorsLoggingOverrideTabProps } from './ErrorsLoggingOverrideTab'
import { EMPTY_RUNTIME_DRAFT } from '../runtimeSettingsModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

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

function mount(props: Partial<ErrorsLoggingOverrideTabProps> = {}) {
  const handlers = { editSection: vi.fn(), setPath: vi.fn(), resetPaths: vi.fn() }
  act(() => root.render(
    <ErrorsLoggingOverrideTab
      draft={{ ...EMPTY_RUNTIME_DRAFT }}
      showMessageDetail={false}
      showPropertyAnalytics={false}
      inheritedError={{}}
      effectiveError={{}}
      inheritedLog={{}}
      effectiveLog={{}}
      overridden={() => false}
      overrideValue={() => undefined}
      boolOverride={() => undefined}
      triInherited={(_path, inheritedValue) => inheritedValue}
      renderField={(path: string, _label: string, control: ReactNode) => <div key={path} data-override-path={path}>{control}</div>}
      {...handlers}
      {...props}
    />,
  ))
  return handlers
}

function change(element: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(element, value)
    element.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

function checkbox(label: string): HTMLInputElement {
  const input = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'))
    .find(candidate => candidate.closest('label')?.textContent?.includes(label))
  if (!input) throw new Error(`no checkbox: ${label}`)
  return input
}

describe('ErrorsLoggingOverrideTab', () => {
  it('groups every log control under a Logging heading and none outside it', () => {
    mount()
    const logging = container.querySelector<HTMLElement>('[data-testid="error-handling-logging"]')!
    expect(logging.querySelector('h5')?.textContent).toBe('Logging')
    const logPaths = Array.from(container.querySelectorAll('[data-override-path^="log."]')).map(node => node.getAttribute('data-override-path'))
    expect(logPaths).toEqual(expect.arrayContaining(['log.level', 'log.max_response_bytes', 'log.error_buffer_bytes', 'log.on_error_only', 'log.extended_options']))
    for (const node of Array.from(container.querySelectorAll('[data-override-path^="log."]'))) {
      expect(logging.contains(node), node.getAttribute('data-override-path') ?? '').toBe(true)
    }
    expect(logging.querySelector('[data-override-path^="error_handling."]')).toBeNull()
  })

  it('reads continue on error as on inside a scenario unless a layer disables it', () => {
    mount()
    const select = container.querySelector<HTMLSelectElement>('[data-override-path="error_handling.continue_on_error"] select')!
    expect(select.options[0].textContent).toContain('Enabled')
    mount({ explicitInheritedContinueOnError: false })
    expect(container.querySelector<HTMLSelectElement>('[data-override-path="error_handling.continue_on_error"] select')!.options[0].textContent).toContain('Disabled')
  })

  it('writes the whole retry_on list on a toggle and keeps the last condition', () => {
    const handlers = mount({ effectiveError: { retry_on: ['5xx'] }, inheritedError: {} })
    // The last ticked condition cannot be unticked on its own.
    const ticked = Array.from(container.querySelectorAll<HTMLInputElement>('fieldset input[type="checkbox"]')).filter(input => input.checked)
    expect(ticked).toHaveLength(1)
    expect(ticked[0].disabled).toBe(true)
    // Any error (no filter) over no inherited list returns the field to inherited.
    act(() => checkbox('Any error (no filter)').click())
    expect(handlers.resetPaths).toHaveBeenCalledWith('error_handling.retry_on')
    const other = Array.from(container.querySelectorAll<HTMLInputElement>('fieldset input[type="checkbox"]')).find(input => !input.checked && !input.disabled && input.getAttribute('aria-label') !== 'Any error (no filter)')!
    act(() => other.click())
    expect(handlers.setPath).toHaveBeenCalledWith('error_handling.retry_on', expect.arrayContaining(['5xx']))
    const calls = handlers.setPath.mock.calls
    expect((calls[calls.length - 1][1] as string[]).length).toBe(2)
  })

  it('adds an extended log option to the effective list through the log section', () => {
    const handlers = mount({ effectiveLog: { extended_options: ['data_returned'] } })
    act(() => checkbox('Parameter substitution').click())
    expect(handlers.editSection).toHaveBeenCalledWith('log', { extended_options: ['data_returned', 'parameter_substitution'] })
  })

  it('shows message detail and property analytics only where they apply, and the panel list after the fields', () => {
    mount({ children: <p data-testid="panel-overrides">rest</p> })
    expect(container.textContent).not.toContain('Property analytics')
    expect(container.lastElementChild?.getAttribute('data-testid')).toBe('panel-overrides')
  })

  it('overrides one HTTP/3 protocol-mix threshold by its own path and resets an emptied one', () => {
    const handlers = mount({ showProtocolMix: true, inheritedResults: { protocol_mix: { min_samples: 40 } } })
    const input = (key: string) => container.querySelector<HTMLInputElement>(`[data-override-path="results.protocol_mix.${key}"] input`)!
    expect(input('min_samples').placeholder).toBe('Inherit (40)')
    expect(input('max_fallback_ratio').placeholder).toBe('Inherit (0.05)')
    change(input('max_fallback_ratio'), '0.2')
    expect(handlers.setPath).toHaveBeenLastCalledWith('results.protocol_mix.max_fallback_ratio', 0.2)
    const set = (path: string) => path === 'results.protocol_mix.max_fallback_ratio'
    const overriding = mount({ showProtocolMix: true, overridden: set, overrideValue: path => (set(path) ? 0.2 : undefined) })
    expect(input('max_fallback_ratio').value).toBe('0.2')
    change(input('max_fallback_ratio'), '')
    expect(overriding.resetPaths).toHaveBeenLastCalledWith('results.protocol_mix.max_fallback_ratio')
  })

  it('shows no protocol mix where the group protocols never read it', () => {
    mount()
    expect(container.querySelector('[data-testid="scenario-protocol-mix-overrides"]')).toBeNull()
  })

})
