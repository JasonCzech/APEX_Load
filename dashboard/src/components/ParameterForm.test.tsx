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
  it('names data sources with sourceLabel and shows a field\'s actions beside it', () => {
    renderForm({
      parameter: { name: 'p', type: 'list', data_source: 'users' },
      dataSources: [
        { name: 'users', type: 'data_pool', strategy: 'sequential', first_row_header: false, pool_name: 'Customers' },
        { name: 'rows', type: 'csv', strategy: 'sequential', first_row_header: true },
      ],
      sourceLabel: source => (source.type === 'data_pool' ? `${source.name} (data pool ${source.pool_name})` : source.name),
      fieldActions: { data_source: <button type="button">Link a data pool</button> },
    })
    const options = Array.from(container.querySelectorAll('option')).map(option => option.textContent)
    expect(options).toContain('users (data pool Customers)')
    expect(options).toContain('rows')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Link a data pool')).toBe(true)
  })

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
          if (field.name === 'block_size' && typeMeta.type === 'counter') return false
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

  it('counter offers Selection with Sequential and Unique, and Block size only for unique counters', () => {
    const onChange = vi.fn()
    renderForm({ parameter: { name: 'p', type: 'counter', start: 1, step: 2 }, onChange })
    const selection = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for p"]')!
    expect(Array.from(selection.options).map(option => option.value)).toEqual(['sequential', 'unique'])
    expect(container.querySelector('input[aria-label="Block size for p"]')).toBeNull()

    setControlValue(selection, 'unique')
    expect(onChange).toHaveBeenCalledWith({ selection: 'unique', step: 1, end: undefined })

    renderForm({ parameter: { name: 'p', type: 'counter', selection: 'unique', start: 1, step: 1 }, onChange })
    expect(container.querySelector('input[aria-label="Block size for p"]')).not.toBeNull()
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
    expect(container.querySelector('button[aria-label="Reset to inherited (Minimum)"]')).toBeNull()
    const resetMax = container.querySelector<HTMLButtonElement>('button[aria-label="Reset to inherited (Maximum)"]')!
    expect(container.textContent).toContain('Inherited value: 9')
    expect(resetMax.textContent).toBe('Reset to inherited')
    expect(container.querySelectorAll('label button')).toHaveLength(0)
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

  it('override mode clears inherited booleans, numbers, strings, lists, and sequential counters explicitly while keeping seed undefined on blank', () => {
    const onChange = vi.fn()
    renderForm({
      mode: 'override',
      parameter: {
        name: 'row',
        type: 'list',
        selection: 'unique',
        auto_allocate: true,
        values: ['alice', 'bob'],
      },
      inherited: {
        name: 'row',
        type: 'list',
        selection: 'unique',
        auto_allocate: true,
        values: ['alice', 'bob'],
      },
      onChange,
    })

    const autoAlloc = container.querySelector<HTMLInputElement>('input[aria-label="Allocate blocks automatically for row"]')!
    act(() => {
      autoAlloc.click()
    })
    expect(onChange).toHaveBeenLastCalledWith({ auto_allocate: false })

    const valuesBox = container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Values for row"]')!
    act(() => {
      setControlValue(valuesBox, '')
    })
    expect(onChange).toHaveBeenLastCalledWith({ values: [] })

    renderForm({
      mode: 'override',
      parameter: { name: 'cnt', type: 'counter', selection: 'unique', block_size: 10 },
      inherited: { name: 'cnt', type: 'counter', selection: 'unique', block_size: 10 },
      onChange,
    })
    const cntSelection = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for cnt"]')!
    act(() => {
      setControlValue(cntSelection, 'sequential')
    })
    expect(onChange).toHaveBeenLastCalledWith({ selection: 'sequential' })

    const blockSize = container.querySelector<HTMLInputElement>('input[aria-label="Block size for cnt"]')!
    act(() => {
      setControlValue(blockSize, '')
    })
    expect(onChange).toHaveBeenLastCalledWith({ block_size: 0 })

    renderForm({
      mode: 'override',
      parameter: { name: 'rnd', type: 'random_number', min: 1, max: 10, seed: 42 },
      inherited: { name: 'rnd', type: 'random_number', min: 1, max: 10, seed: 42 },
      onChange,
    })
    const seedInput = container.querySelector<HTMLInputElement>('input[aria-label="Seed for rnd"]')!
    act(() => {
      setControlValue(seedInput, '')
    })
    expect(onChange).toHaveBeenLastCalledWith({ seed: undefined })
  })

  it('enforces numeric lower bounds, resets incompatible format on dialect change, preserves Advanced toggle, reads headerless columns, and locks source-owned fields', () => {
    const onChange = vi.fn()
    renderForm({
      parameter: {
        name: 'f',
        type: 'file',
        data_source: 'hdrless',
        start_row: 2,
      },
      dataSources: [
        {
          name: 'hdrless',
          type: 'csv',
          strategy: 'sequential',
          delimiter: ',',
          first_row_header: false,
          inline_data: 'a,b\n1,2',
        },
      ],
      onChange,
    })

    const colSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Column for f"]')!
    expect(Array.from(colSelect.options).map(o => o.value)).toEqual(['', 'col_1', 'col_2'])

    const startRow = container.querySelector<HTMLInputElement>('input[aria-label="Start row for f"]')!
    act(() => {
      setControlValue(startRow, '0')
    })
    expect(onChange).toHaveBeenLastCalledWith({ start_row: 1 })

    const blockSize = container.querySelector<HTMLInputElement>('input[aria-label="Block size for f"]')!
    expect(blockSize.value).toBe('')
    act(() => {
      setControlValue(blockSize, '-3')
    })
    expect(onChange).toHaveBeenLastCalledWith({ block_size: 0 })

    act(() => {
      setControlValue(blockSize, '7')
    })
    expect(onChange).toHaveBeenLastCalledWith({ block_size: 7 })

    act(() => {
      setControlValue(blockSize, '0')
    })
    expect(onChange).toHaveBeenLastCalledWith({ block_size: 0 })

    const details = container.querySelector<HTMLDetailsElement>('details.parameter-form-advanced')!
    expect(details.open).toBe(true)
    act(() => {
      details.open = false
      details.dispatchEvent(new Event('toggle'))
    })
    expect(details.open).toBe(false)

    renderForm({
      parameter: {
        name: 'dt',
        type: 'date_time',
        format: '2006-01-02 15:04:05',
      },
      onChange,
    })
    const dialect = container.querySelector<HTMLSelectElement>('select[aria-label="Format syntax for dt"]')!
    act(() => {
      setControlValue(dialect, 'loadrunner_strftime')
    })
    expect(onChange).toHaveBeenLastCalledWith({ format_dialect: 'loadrunner_strftime', format: undefined })

    renderForm({
      parameter: {
        name: 'dt2',
        type: 'date_time',
        format_dialect: 'loadrunner_strftime',
        format: '%Y-%m-%d',
      },
      onChange,
    })
    const dialectBack = container.querySelector<HTMLSelectElement>('select[aria-label="Format syntax for dt2"]')!
    act(() => {
      setControlValue(dialectBack, '')
    })
    expect(onChange).toHaveBeenLastCalledWith({ format_dialect: undefined, format: '2006-01-02 15:04:05' })

    renderForm({
      parameter: { name: 'tm', type: 'time', offset_seconds: 0 },
      onChange,
    })
    const offsetInput = container.querySelector<HTMLInputElement>('input[aria-label="Offset seconds for tm"]')!
    expect(offsetInput.value).toBe('0')
    act(() => {
      setControlValue(offsetInput, '-60')
    })
    expect(onChange).toHaveBeenLastCalledWith({ offset_seconds: -60 })

    renderForm({
      parameter: { name: 'c_num', type: 'counter', start: 0 },
      onChange,
    })
    const counterStart = container.querySelector<HTMLInputElement>('input[aria-label="Start for c_num"]')!
    const counterStep = container.querySelector<HTMLInputElement>('input[aria-label="Step for c_num"]')!
    expect(counterStart.value).toBe('0')
    expect(counterStep.value).toBe('')
    act(() => {
      setControlValue(counterStep, '3')
    })
    expect(onChange).toHaveBeenLastCalledWith({ step: 3 })

    renderForm({
      parameter: { name: 'c_seq', type: 'counter', selection: 'sequential', pad_width: 3, scope: 'Unique', random_algorithm: 'mersenne' },
      onChange,
    })
    expect(container.querySelector('input[aria-label="Block size for c_seq"]')).toBeNull()
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Update cadence for c_seq"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="On exhaustion for c_seq"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Pad width for c_seq"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Pad character for c_seq"]')?.disabled).toBe(true)

    // Catalog default start_row: 1 and promoted format_dialect do not force Advanced open.
    renderForm({
      parameter: { name: 'sub', type: 'file', data_source: 'hdrless', start_row: 1 },
      dataSources: [{ name: 'hdrless', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'a\n1' }],
    })
    expect(Array.from(container.querySelectorAll<HTMLDetailsElement>('details.parameter-form-advanced')).every(el => !el.open)).toBe(true)
    renderForm({
      parameter: { name: 'p_datetime', type: 'time', format_dialect: 'loadrunner_strftime', format: '%H:%M:%S' },
    })
    const formatSection = container.querySelector('section[aria-label="Date & time format"]')
    expect(formatSection).toBeTruthy()
    expect(formatSection?.querySelector('select[aria-label="Format syntax for p_datetime"]')).toBeTruthy()
    expect(Array.from(formatSection?.querySelectorAll<HTMLDetailsElement>('details.parameter-form-advanced') || []).every(el => !el.open)).toBe(true)
  })

  it('omits per-field prose descriptions across parameter types while preserving validation alerts and group notices', () => {
    const cases: ScriptParameterDefinition[] = [
      { name: 'p_file', type: 'file', data_source: 'users', column: 'id' },
      { name: 'p_datetime', type: 'date_time', format: '2006-01-02', timezone: 'UTC' },
      { name: 'p_rand', type: 'random_number', min: 1, max: 10 },
      { name: 'p_uuid', type: 'uuid' },
      { name: 'p_counter', type: 'counter', selection: 'unique' },
    ]
    for (const parameter of cases) {
      renderForm({ parameter })
      expect(container.querySelectorAll('.parameter-form-field .parameter-info-help')).toHaveLength(0)
    }

    expect(container.querySelector('[role="alert"]')?.textContent).toBe('A unique counter needs a block size.')

    renderForm({
      parameter: { name: 'p_imp', type: 'random_number', min: 1, max: 10, length: 12, scope: 'source_engine' },
    })
    expect(container.querySelectorAll('.parameter-form-field .parameter-info-help')).toHaveLength(0)
    expect(container.querySelector('[aria-label="Imported behavior"] .parameter-info-help')).not.toBeNull()
    expect(container.querySelector('[aria-label="Ignored settings"] .parameter-info-help')).not.toBeNull()
  })

  it('keeps an unmatched same_line_as reference visible and clearable when parameterNames is empty', () => {
    const onChange = vi.fn()
    renderForm({
      parameter: {
        name: 'password',
        type: 'file',
        data_source: 'shared_creds',
        column: 'password',
        selection: 'unique',
        auto_allocate: true,
        same_line_as: 'username',
      },
      dataSources: [{ name: 'shared_creds', type: 'data_pool', strategy: 'sequential', first_row_header: false, pool_id: 'p1', columns: ['password'] }],
      parameterNames: [],
      onChange,
    })

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Same row as for password"]')!
    expect(select.disabled).toBe(false)
    expect(select.value).toBe('username')
    expect(Array.from(select.options).map(opt => opt.textContent)).toEqual(['— None —', 'username (unmatched)'])

    act(() => {
      setControlValue(select, '')
    })
    expect(onChange).toHaveBeenCalledWith({ same_line_as: undefined, selection: 'sequential', auto_allocate: undefined })
  })

  it('matches same_line_as candidates case-insensitively and ignores whitespace-only same_line_as', () => {
    renderForm({
      parameter: {
        name: 'password',
        type: 'file',
        data_source: 'users',
        column: 'password',
        same_line_as: 'Username',
      },
      dataSources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,pw\n' }],
      parameterNames: ['username'],
      onChange: vi.fn(),
    })

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="Same row as for password"]')!
    expect(select.value).toBe('username')
    expect(Array.from(select.options).map(opt => opt.textContent)).toEqual(['— None —', 'username'])

    renderForm({
      parameter: {
        name: 'password',
        type: 'file',
        data_source: 'users',
        column: 'password',
        same_line_as: '   ',
      },
      dataSources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true, inline_data: 'username,password\nalice,pw\n' }],
      parameterNames: [],
      onChange: vi.fn(),
    })
    const selectionSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Selection for password"]')!
    expect(selectionSelect.value).toBe('sequential')
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="Same row as for password"]')).toBeNull()

    // In override mode, clearing unmatched same_line_as clears only same_line_as without forcing selection.
    const overrideOnChange = vi.fn()
    renderForm({
      mode: 'override',
      parameter: {
        name: 'password',
        type: 'file',
        data_source: 'shared_creds',
        column: 'password',
        same_line_as: 'username',
      },
      inherited: {
        name: 'password',
        type: 'file',
        data_source: 'users',
        column: 'password',
        same_line_as: 'username',
      },
      dataSources: [{ name: 'shared_creds', type: 'data_pool', strategy: 'sequential', first_row_header: false, pool_id: 'p1', columns: ['password'] }],
      parameterNames: [],
      onChange: overrideOnChange,
    })
    const overrideSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Same row as for password"]')!
    act(() => {
      setControlValue(overrideSelect, '')
    })
    expect(overrideOnChange).toHaveBeenCalledWith({ same_line_as: '' })
  })
})
