// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { ScriptParameterDefinition } from '../types/scripts'
import { parameterFieldsForType } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'
import { PARAMETER_CHOICE_DEFINITIONS } from './parameterChoiceCopy'
import ParameterForm, { parseParameterListInput, type ParameterFormProps } from './ParameterForm'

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

function renderForm(overrides: Partial<ParameterFormProps> = {}) {
  const props: ParameterFormProps = {
    parameter: { name: 'p', type: 'list' },
    catalog: FALLBACK_DSL_PARAMETER_CATALOG,
    mode: 'author',
    dataSources: [],
    parameterNames: [],
    onChange: vi.fn(),
    ...overrides,
  }
  act(() => {
    root.render(<ParameterForm {...props} />)
  })
  return props
}

function setControlValue(control: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) {
  const proto = control instanceof HTMLSelectElement
    ? HTMLSelectElement.prototype
    : control instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : HTMLInputElement.prototype
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')!.set!
  act(() => {
    setter.call(control, value)
    control.dispatchEvent(new Event(control instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  })
}

describe('ParameterForm', () => {
  it('renders exactly the catalog fields for each type', () => {
    for (const typeMeta of FALLBACK_DSL_PARAMETER_CATALOG.types) {
      renderForm({ parameter: { name: 'p', type: typeMeta.type } })
      const controls = Array.from(container.querySelectorAll<HTMLElement>('[aria-label]'))
        .map(el => el.getAttribute('aria-label') || '')
        .filter(label => label.endsWith(' for p'))

      const expectedLabels = parameterFieldsForType(typeMeta.type, FALLBACK_DSL_PARAMETER_CATALOG)
        .filter(field => {
          if (field.name === 'name' || field.name === 'type') return false
          if (field.name === 'same_line_as') return false
          if (field.group === 'source_owned') return false
          if (field.name === 'values' && typeMeta.type === 'file') return false
          return true
        })
        .map(field => `${field.label} for p`)

      expect(controls.sort()).toEqual(expectedLabels.sort())
    }
  })

  it('uuid offers only update cadence and letter case', () => {
    renderForm({ parameter: { name: 'p', type: 'uuid' } })
    const controls = Array.from(container.querySelectorAll<HTMLElement>('input, select, textarea'))
      .map(el => el.getAttribute('aria-label'))
    expect(controls).toEqual(['Update cadence for p', 'Format for p'])
  })

  it('counter offers Selection with Sequential and Unique, and Block size', () => {
    const onChange = vi.fn()
    renderForm({ parameter: { name: 'p', type: 'counter', start: 1, step: 2 }, onChange })
    const selection = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for p"]')!
    expect(Array.from(selection.options).map(option => option.value)).toEqual(['sequential', 'unique'])
    expect(container.querySelector('input[aria-label="Block size for p"]')).not.toBeNull()

    setControlValue(selection, 'unique')
    expect(onChange).toHaveBeenCalledWith({ selection: 'unique', step: 1, end: undefined })
  })

  it('blank numeric removes the field', () => {
    const onChange = vi.fn()
    renderForm({ parameter: { name: 'p', type: 'random_number', min: 5, max: 10 }, onChange })
    const minInput = container.querySelector<HTMLInputElement>('input[aria-label="Minimum for p"]')!
    setControlValue(minInput, '')
    expect(onChange).toHaveBeenCalledWith({ min: undefined })
  })

  it('values keep blank entries and a trailing newline', () => {
    expect(parseParameterListInput('a\n\n b \n')).toEqual(['a', '', ' b ', ''])

    const onChange = vi.fn()
    renderForm({ parameter: { name: 'p', type: 'list', values: ['a', '', ' b '] }, onChange })
    const textarea = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Values for p"]')!
    setControlValue(textarea, 'a\n\n b \n')
    expect(onChange).toHaveBeenCalledWith({ values: ['a', '', ' b ', ''] })

    onChange.mockClear()
    setControlValue(textarea, '')
    expect(onChange).toHaveBeenCalledWith({ values: undefined })
  })

  it('auto allocate is disabled until selection is unique and clears when switching away', () => {
    renderForm({ parameter: { name: 'p', type: 'file', selection: 'sequential' } })
    const autoAllocate = container.querySelector<HTMLInputElement>('input[aria-label="Allocate blocks automatically for p"]')!
    expect(autoAllocate.disabled).toBe(true)

    renderForm({ parameter: { name: 'p', type: 'file', selection: 'random', auto_allocate: true } })
    const strayChecked = container.querySelector<HTMLInputElement>('input[aria-label="Allocate blocks automatically for p"]')!
    expect(strayChecked.disabled).toBe(false)
    expect(strayChecked.checked).toBe(true)

    const onChange = vi.fn()
    renderForm({ parameter: { name: 'p', type: 'file', selection: 'unique', auto_allocate: true }, onChange })
    const selection = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for p"]')!
    setControlValue(selection, 'sequential')
    expect(onChange).toHaveBeenCalledWith({
      selection: 'sequential',
      same_line_as: undefined,
      auto_allocate: undefined,
    })
  })

  it('imported behavior rows are read-only', () => {
    renderForm({
      parameter: {
        name: 'p',
        type: 'random_number',
        scope: 'source_engine',
        scope_id: 'n1',
        random_algorithm: 'java48',
      },
    })
    expect(container.textContent).toContain('source_engine')
    expect(container.textContent).toContain('n1')
    expect(container.textContent).toContain('java48')
    const controls = Array.from(container.querySelectorAll<HTMLElement>('input, select, textarea'))
      .map(el => el.getAttribute('aria-label') || '')
    expect(controls.some(label => /^(Scope|Scope ID|Random algorithm)/.test(label))).toBe(false)
  })

  it('ignored settings can be removed', () => {
    const onChange = vi.fn()
    renderForm({
      parameter: { name: 'p', type: 'list', values: ['a'], length: 12 },
      onChange,
    })
    const removeButton = container.querySelector<HTMLButtonElement>('button[aria-label="Remove Length from p"]')!
    act(() => {
      removeButton.click()
    })
    expect(onChange).toHaveBeenCalledWith({ length: undefined })
  })

  it('override mode hides identity and offers reset', () => {
    const onChange = vi.fn()
    renderForm({
      mode: 'override',
      parameter: { name: 'p', type: 'random_number', min: 1, max: 50 },
      inherited: { name: 'p', type: 'random_number', min: 1, max: 9 },
      onChange,
    })
    expect(container.querySelector('[aria-label^="Type for"]')).toBeNull()
    expect(container.querySelector('button[aria-label="Reset Minimum to script value"]')).toBeNull()
    const resetMax = container.querySelector<HTMLButtonElement>('button[aria-label="Reset Maximum to script value"]')!
    expect(container.textContent).toContain('Script value: 9')
    act(() => {
      resetMax.click()
    })
    expect(onChange).toHaveBeenCalledWith({ max: undefined })
  })

  it('type is never editable', () => {
    renderForm({ parameter: { name: 'p', type: 'list' } })
    const editableControls = Array.from(container.querySelectorAll<HTMLElement>('input, select, textarea'))
      .map(el => el.getAttribute('aria-label') || '')
    expect(editableControls.some(label => label.startsWith('Type for'))).toBe(false)
  })

  it('handles unknown types, dialect formats, unsupported enum values, readOnlyFields, and disabled safely', () => {
    renderForm({ parameter: { name: 'weird', type: 'nonexistent', length: 9 } as ScriptParameterDefinition })
    expect(container.querySelector('[aria-label="Type for weird: nonexistent"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="Ignored settings"]')).toBeNull()

    renderForm({
      parameter: {
        name: 'ts',
        type: 'date_time',
        format_dialect: 'loadrunner_strftime',
        format: '%Y-%m-%d',
      },
    })
    const dialectFormat = container.querySelector<HTMLInputElement>('input[aria-label="Format for ts"]')!
    expect(dialectFormat.value).toBe('%Y-%m-%d')

    renderForm({
      mode: 'override',
      parameter: { name: 'c', type: 'counter', selection: 'random' },
      readOnlyFields: ['selection'],
      disabled: false,
    })
    const counterSelection = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for c"]')!
    expect(counterSelection.disabled).toBe(true)
    expect(Array.from(counterSelection.options).map(o => o.textContent)).toContain('random (not supported)')

    renderForm({
      parameter: { name: 'legacy_ts', type: 'timestamp', format: 'rfc2822' },
    })
    const tsFormat = container.querySelector<HTMLSelectElement>('select[aria-label="Format for legacy_ts"]')!
    expect(tsFormat.value).toBe('rfc2822')
    expect(Array.from(tsFormat.options).map(o => o.textContent)).toContain('rfc2822 (not supported)')

    renderForm({
      parameter: { name: '', type: 'uuid', length: 9 },
    })
    expect(container.querySelector('button[aria-label="Remove Length from parameter"]')).not.toBeNull()
  })

  it('PARAMETER_CHOICE_DEFINITIONS covers every catalog option and type', () => {
    expect(PARAMETER_CHOICE_DEFINITIONS.type.options.map(option => option.value).sort()).toEqual(
      FALLBACK_DSL_PARAMETER_CATALOG.types.map(typeMeta => typeMeta.type).sort(),
    )

    const fieldByName = new Map(FALLBACK_DSL_PARAMETER_CATALOG.fields.map(field => [field.name, field]))
    for (const fieldName of ['update', 'selection', 'on_exhaustion'] as const) {
      const catalogField = fieldByName.get(fieldName)!
      const optionSet = new Set<string>(catalogField.options ?? [])
      for (const perTypeOptions of Object.values(catalogField.type_options ?? {})) {
        for (const opt of perTypeOptions) optionSet.add(opt)
      }
      const defValues = PARAMETER_CHOICE_DEFINITIONS[fieldName].options.map(option => option.value)
      for (const option of optionSet) {
        expect(defValues).toContain(option)
      }
    }
  })
})
