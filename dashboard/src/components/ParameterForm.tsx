import { useEffect, useMemo, useState, type ReactNode } from 'react'

import type { ScriptDataSource, ScriptParameterDefinition } from '../types/scripts'
import { dataSourceColumns } from './inlineDataCodec'
import {
  CUSTOM_PARAMETER_FORMAT_VALUE,
  parameterFormatForType,
  parameterFormatPresetsForType,
} from './scriptParameterFormat'
import {
  canonicalParameterType,
  inapplicableParameterFields,
  parameterFieldOptions,
  parameterFieldsForType,
  parameterTypeMeta,
  type DslParameterCatalog,
  type DslParameterFieldGroup,
  type DslParameterFieldMeta,
} from './dslParameterCatalog'
import {
  PARAMETER_ENUM_DEFAULTS,
  PARAMETER_FORMAT_DIALECT_LABELS,
  PARAMETER_GROUP_LABELS,
  parameterOptionLabel,
} from './parameterChoiceCopy'
import './ParameterForm.css'

export type ParameterFormMode = 'author' | 'import' | 'override'

/** A value of undefined removes the field (author/import) or removes the override (override mode). */
export type ParameterPatch = Partial<Record<keyof ScriptParameterDefinition, unknown>>

export interface ParameterFormProps {
  parameter: ScriptParameterDefinition
  catalog: DslParameterCatalog
  mode: ParameterFormMode
  dataSources: ScriptDataSource[]
  /** Names offered for "Same row as": the host passes only compatible parameters, never this one. */
  parameterNames: string[]
  onChange: (patch: ParameterPatch) => void
  /** Override mode: the script's own definition. Enables "Reset to script value". */
  inherited?: ScriptParameterDefinition
  readOnlyFields?: string[]
  /** Render only these groups. Default: all six. */
  groups?: DslParameterFieldGroup[]
  /** Columns of a data source. Default: dataSourceColumns */
  columnsForSource?: (source: ScriptDataSource) => string[]
  /** Field name -> message, shown under the field with role="alert". */
  errors?: Record<string, string>
  disabled?: boolean
  /** Author mode: replaces the read-only name with the host's rename control. */
  nameControl?: ReactNode
  /** How the data source picker names a dataset. Default: its name. */
  sourceLabel?: (source: ScriptDataSource) => string
  /** Controls shown under a field (by field name), such as linking a data pool. */
  fieldActions?: Partial<Record<string, ReactNode>>
}

const GROUP_ORDER: DslParameterFieldGroup[] = [
  'identity',
  'selection',
  'allocation',
  'generation',
  'format',
  'source_owned',
]

// eslint-disable-next-line react-refresh/only-export-components
export function parseParameterListInput(value: string): string[] {
  // One value per line, kept verbatim: surrounding whitespace and deliberately
  // blank entries are real values, and dropping the trailing blank line would
  // swallow the newline the operator just typed to start the next value.
  const entries = value.split(/\r?\n/)
  return entries.length === 1 && entries[0] === '' ? [] : entries
}

function isAdvancedFieldSet(
  parameter: Record<string, unknown>,
  field: DslParameterFieldMeta,
  error?: string,
  overridden?: boolean,
): boolean {
  if (error || overridden) return true
  const value = parameter[field.name]
  if (field.name === 'start_row' && value === 1) {
    return false
  }
  if (field.kind === 'optional_int64') {
    return value !== undefined && value !== null
  }
  if (value === undefined || value === null || value === '' || value === 0 || value === false) {
    return false
  }
  if (Array.isArray(value) && value.length === 0) {
    return false
  }
  return true
}

const COMPACT_NUMBER_FIELDS = new Set([
  'start_row',
  'block_size',
  'step',
  'end',
  'min',
  'max',
  'length',
  'min_length',
  'max_length',
  'pad_width',
  'offset_seconds',
])

function formatInheritedValue(value: unknown): string {
  if (value === undefined || value === null || value === '') return 'Not set'
  if (Array.isArray(value)) return value.length > 0 ? value.join(', ') : 'Not set'
  return String(value)
}

interface ParameterFormatFieldProps {
  parameter: ScriptParameterDefinition
  canonicalType: string
  parameterName: string
  ariaLabel: string
  disabled: boolean
  clearFormatValue?: ''
  onChange: (patch: ParameterPatch) => void
}

function ParameterFormatField({
  parameter,
  canonicalType,
  parameterName,
  ariaLabel,
  disabled,
  clearFormatValue,
  onChange,
}: ParameterFormatFieldProps) {
  const presets = parameterFormatPresetsForType(canonicalType)
  const currentFormat = parameter.format ?? (parameterFormatForType(canonicalType, '') || '')
  const selectedPreset = presets.find(preset => preset.value === currentFormat)
  const allowsCustom = canonicalType === 'date_time' || canonicalType === 'time'
  const [customSelected, setCustomSelected] = useState(false)

  useEffect(() => {
    setCustomSelected(false)
  }, [parameter.name, canonicalType])

  const selectValue = customSelected || (allowsCustom && !selectedPreset)
    ? CUSTOM_PARAMETER_FORMAT_VALUE
    : selectedPreset
      ? selectedPreset.value
      : currentFormat || (presets[0]?.value ?? '')

  const handleSelectChange = (value: string) => {
    if (value === CUSTOM_PARAMETER_FORMAT_VALUE) {
      setCustomSelected(true)
      onChange({ format: currentFormat || clearFormatValue })
      return
    }
    const preset = presets.find(candidate => candidate.value === value)
    if (!preset) return
    setCustomSelected(false)
    if (preset.timezone !== undefined) {
      onChange({ format: preset.value, timezone: preset.timezone })
    } else {
      onChange({ format: preset.value })
    }
  }

  return (
    <div className="parameter-format-control">
      <select
        aria-label={ariaLabel}
        value={selectValue}
        disabled={disabled}
        onChange={event => handleSelectChange(event.target.value)}
      >
        {!allowsCustom && !selectedPreset && currentFormat && (
          <option value={currentFormat}>{currentFormat} (not supported)</option>
        )}
        {presets.map(preset => (
          <option key={preset.value} value={preset.value}>{preset.label}</option>
        ))}
        {allowsCustom && <option value={CUSTOM_PARAMETER_FORMAT_VALUE}>Custom Go layout</option>}
      </select>
      {allowsCustom && selectValue === CUSTOM_PARAMETER_FORMAT_VALUE && (
        <input
          type="text"
          aria-label={`Custom format for ${parameterName}`}
          disabled={disabled}
          value={parameter.format || ''}
          onChange={event => onChange({ format: event.target.value === '' ? clearFormatValue : event.target.value })}
          placeholder="Go time layout"
        />
      )}
    </div>
  )
}

export default function ParameterForm({
  parameter,
  catalog,
  mode,
  dataSources,
  parameterNames,
  onChange,
  inherited,
  readOnlyFields,
  groups,
  columnsForSource,
  errors,
  disabled = false,
  nameControl,
  sourceLabel,
  fieldActions,
}: ParameterFormProps) {
  const rawCanonical = canonicalParameterType(parameter.type, catalog)
  const canonical = rawCanonical || (mode !== 'author' ? 'list' : '')
  const typeMeta = parameterTypeMeta(canonical, catalog)
  const parameterName = parameter.name || 'parameter'
  const parameterRecord = parameter as unknown as Record<string, unknown>
  const inheritedRecord = inherited as unknown as Record<string, unknown> | undefined
  const isOverride = mode === 'override'
  const sourceLocked = Boolean(parameter.scope || parameter.scope_id || parameter.random_algorithm)
  const [advancedOpenByGroup, setAdvancedOpenByGroup] = useState<Partial<Record<DslParameterFieldGroup, boolean>>>({})

  useEffect(() => {
    setAdvancedOpenByGroup({})
  }, [parameter.name, canonical, mode])

  const allFields = useMemo(() => {
    const rawFields = typeMeta
      ? parameterFieldsForType(canonical, catalog)
      : catalog.fields.filter(field => field.name === 'name' || field.name === 'type')

    return rawFields.filter(field => {
      if (isOverride) {
        if (field.group === 'identity' || field.group === 'source_owned' || !field.overridable) {
          return false
        }
      }
      if (groups && !groups.includes(field.group)) {
        return false
      }
      if (field.name === 'block_size' && canonical === 'counter' && parameter.selection !== 'unique') {
        return false
      }
      if (
        field.name === 'same_line_as'
        && !parameter.same_line_as?.trim()
        && !(isOverride && inheritedRecord?.same_line_as && String(inheritedRecord.same_line_as).trim())
      ) {
        return false
      }
      if (field.name === 'values' && canonical === 'file' && !(parameter.values && parameter.values.length > 0)) {
        return false
      }
      return true
    })
  }, [catalog, canonical, groups, inheritedRecord, isOverride, parameter.same_line_as, parameter.selection, parameter.values, typeMeta])

  const ignoredFields = useMemo(() => {
    if (isOverride) return []
    return inapplicableParameterFields(
      canonical && canonical !== parameterRecord.type ? { ...parameterRecord, type: canonical } : parameterRecord,
      catalog,
    ).filter(
      field => field.group !== 'source_owned',
    )
  }, [canonical, catalog, isOverride, parameterRecord])

  const fieldsByGroup = useMemo(() => {
    const grouped = new Map<DslParameterFieldGroup, DslParameterFieldMeta[]>()
    for (const group of GROUP_ORDER) grouped.set(group, [])
    for (const field of allFields) {
      grouped.get(field.group)?.push(field)
    }
    return grouped
  }, [allFields])

  const readColumns = (source: ScriptDataSource): string[] =>
    (columnsForSource ? columnsForSource(source) : dataSourceColumns(source)).filter(Boolean)

  const renderField = (field: DslParameterFieldMeta) => {
    const fieldName = field.name
    const key = fieldName as keyof ScriptParameterDefinition
    const ariaLabel = `${field.label} for ${parameterName}`
    const lockedBySource = sourceLocked && (fieldName === 'update' || fieldName === 'on_exhaustion' || fieldName === 'pad_width' || fieldName === 'pad_char')
    const fieldDisabled = disabled || Boolean(readOnlyFields?.includes(fieldName)) || lockedBySource
    const rawValue = parameterRecord[fieldName]
    const inheritedValue = inheritedRecord?.[fieldName]
    const errorMessage = errors?.[fieldName]
    const isOverridden = Boolean(
      isOverride
      && inheritedRecord
      && JSON.stringify(rawValue ?? null) !== JSON.stringify(inheritedValue ?? null),
    )
    const clearString = (name: string): '' | undefined => {
      const prev = inheritedRecord?.[name]
      return isOverride && typeof prev === 'string' && prev !== '' ? '' : undefined
    }
    const clearBoolean = (checked: boolean) => {
      if (checked) return true
      return isOverride && Boolean(inheritedValue) ? false : undefined
    }
    const fieldMin = fieldName === 'start_row' || fieldName === 'length'
      ? 1
      : fieldName === 'block_size' || fieldName === 'pad_width' || fieldName === 'min_length' || fieldName === 'max_length'
        ? 0
        : undefined

    let extraAlert: ReactNode = null
    let wrapWithDiv = false
    let control: ReactNode = null

    const emitNumberChange = (rawInput: string) => {
      const trimmed = rawInput.trim()
      if (trimmed === '') {
        if (
          isOverride
          && field.kind === 'int'
          && typeof inheritedValue === 'number'
          && inheritedValue !== 0
          && fieldName !== 'step'
          && fieldName !== 'length'
        ) {
          if (fieldName === 'start_row') {
            onChange({ [key]: inheritedValue > 1 ? 1 : undefined })
            return
          }
          onChange({ [key]: 0 })
          return
        }
        onChange({ [key]: undefined })
        return
      }
      const parsed = Number(trimmed)
      if (!Number.isInteger(parsed)) return
      onChange({ [key]: fieldMin !== undefined ? Math.max(fieldMin, parsed) : parsed })
    }

    switch (fieldName) {
      case 'name': {
        wrapWithDiv = true
        control = nameControl && mode === 'author'
          ? nameControl
          : <span className="parameter-info-readonly cell-mono">{parameter.name}</span>
        break
      }
      case 'type': {
        wrapWithDiv = true
        const typeLabel = typeMeta?.label ?? parameter.type
        control = (
          <span
            className="parameter-info-readonly parameter-type-readonly"
            title="Parameter type is set when the parameter is created"
            aria-label={`Type for ${parameter.name}: ${typeLabel}`}
          >
            <strong>{typeLabel}</strong>
            <span className="cell-mono">{parameter.type}</span>
          </span>
        )
        break
      }
      case 'format': {
        if (parameter.format_dialect) {
          control = (
            <input
              type="text"
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={parameter.format || ''}
              onChange={event => onChange({ format: event.target.value === '' ? clearString('format') : event.target.value })}
            />
          )
        } else if (canonical === 'timestamp' || canonical === 'date_time' || canonical === 'time') {
          wrapWithDiv = true
          control = (
            <ParameterFormatField
              parameter={parameter}
              canonicalType={canonical}
              parameterName={parameterName}
              ariaLabel={ariaLabel}
              disabled={fieldDisabled}
              clearFormatValue={clearString('format')}
              onChange={onChange}
            />
          )
        } else if (canonical === 'uuid') {
          control = (
            <select
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={parameter.format === 'uppercase' ? 'uppercase' : ''}
              onChange={event => onChange({ format: event.target.value === 'uppercase' ? 'uppercase' : clearString('format') })}
            >
              <option value="">Lowercase (default)</option>
              <option value="uppercase">Uppercase</option>
            </select>
          )
        }
        break
      }
      case 'format_dialect': {
        const options = parameterFieldOptions(field, canonical, catalog)
        const currentDialect = parameter.format_dialect || ''
        control = (
          <select
            aria-label={ariaLabel}
            disabled={fieldDisabled}
            value={currentDialect}
            onChange={event => {
              const nextDialect = event.target.value
              const nextFormat = nextDialect === ''
                ? (parameterFormatForType(canonical, '') || clearString('format'))
                : clearString('format')
              onChange({
                format_dialect: nextDialect === '' ? clearString('format_dialect') : nextDialect,
                ...(nextDialect !== currentDialect ? { format: nextFormat } : {}),
              })
            }}
          >
            <option value="">{PARAMETER_FORMAT_DIALECT_LABELS['']}</option>
            {currentDialect && !options.includes(currentDialect) && (
              <option value={currentDialect}>{currentDialect} (not supported)</option>
            )}
            {options.map(opt => (
              <option key={opt} value={opt}>{PARAMETER_FORMAT_DIALECT_LABELS[opt] ?? opt}</option>
            ))}
          </select>
        )
        break
      }
      case 'selection': {
        const options = parameterFieldOptions(field, canonical, catalog)
        if (canonical === 'file' || canonical === 'list') {
          const selectValue = parameter.same_line_as?.trim()
            ? 'same_line_as'
            : (parameter.selection || PARAMETER_ENUM_DEFAULTS.selection || '')
          const unsupported = selectValue && selectValue !== 'same_line_as' && !options.includes(selectValue)
          const sameLineDisabled = parameterNames.length === 0 && !parameter.same_line_as?.trim()
          control = (
            <select
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={selectValue}
              onChange={event => {
                const value = event.target.value
                if (value === 'same_line_as') {
                  onChange({ same_line_as: parameter.same_line_as?.trim() || parameterNames[0] })
                  return
                }
                const patch: ParameterPatch = {
                  selection: value,
                  same_line_as: clearString('same_line_as'),
                }
                if (value !== 'unique' && parameter.auto_allocate) {
                  patch.auto_allocate = isOverride && Boolean(inheritedRecord?.auto_allocate) ? false : undefined
                }
                onChange(patch)
              }}
            >
              {unsupported && (
                <option value={selectValue}>{selectValue} (not supported)</option>
              )}
              {options.map(opt => (
                <option key={opt} value={opt}>{parameterOptionLabel(fieldName, opt)}</option>
              ))}
              <option value="same_line_as" disabled={sameLineDisabled}>Same row as parameter</option>
            </select>
          )
        } else if (canonical === 'counter') {
          const selectValue = parameter.selection || PARAMETER_ENUM_DEFAULTS.selection || ''
          const unsupported = Boolean(selectValue) && !options.includes(selectValue)
          control = (
            <select
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={selectValue}
              onChange={event => {
                const value = event.target.value
                if (value === 'unique') {
                  onChange({
                    selection: 'unique',
                    step: 1,
                    end: isOverride && typeof inheritedRecord?.end === 'number' && inheritedRecord.end !== 0 ? 0 : undefined,
                  })
                } else if (value === 'sequential') {
                  const inheritedSelection = typeof inheritedRecord?.selection === 'string' ? inheritedRecord.selection : ''
                  onChange({
                    selection: isOverride && inheritedSelection && inheritedSelection !== 'sequential' ? 'sequential' : undefined,
                  })
                } else {
                  onChange({ selection: value })
                }
              }}
            >
              {unsupported && (
                <option value={selectValue}>{selectValue} (not supported)</option>
              )}
              {options.map(opt => (
                <option key={opt} value={opt}>{parameterOptionLabel(fieldName, opt)}</option>
              ))}
            </select>
          )
        }
        break
      }
      case 'auto_allocate': {
        const checked = Boolean(parameter.auto_allocate)
        const isUnique = (parameter.selection || 'sequential') === 'unique'
        control = (
          <input
            type="checkbox"
            aria-label={ariaLabel}
            checked={checked}
            disabled={fieldDisabled || (!isUnique && !checked)}
            title={!isUnique ? 'Requires unique selection' : undefined}
            onChange={event => onChange({ auto_allocate: clearBoolean(event.target.checked) })}
          />
        )
        break
      }
      case 'value_for_each_vuser': {
        const hasBlockSize = (parameter.block_size ?? 0) > 0
        control = (
          <input
            type="checkbox"
            aria-label={ariaLabel}
            checked={Boolean(rawValue)}
            disabled={fieldDisabled || hasBlockSize}
            title={hasBlockSize ? 'Block size takes precedence' : undefined}
            onChange={event => onChange({ value_for_each_vuser: clearBoolean(event.target.checked) })}
          />
        )
        break
      }
      case 'step':
      case 'end': {
        const uniqueCounter = canonical === 'counter' && parameter.selection === 'unique'
        control = (
          <input
            type="number"
            step={1}
            className="compact-fit-number"
            aria-label={ariaLabel}
            disabled={fieldDisabled || uniqueCounter}
            title={uniqueCounter ? 'Unique counters step by 1 with no end' : undefined}
            value={rawValue === undefined || rawValue === null ? '' : String(rawValue)}
            onChange={event => emitNumberChange(event.target.value)}
          />
        )
        break
      }
      case 'block_size': {
        if (canonical === 'counter' && parameter.selection === 'unique' && !(parameter.block_size && parameter.block_size > 0)) {
          extraAlert = <span role="alert">A unique counter needs a block size.</span>
        }
        break
      }
      default:
        break
    }

    if (control === null) {
      switch (field.kind) {
        case 'int':
        case 'optional_int64': {
          control = (
            <input
              type="number"
              step={1}
              min={fieldMin}
              className={COMPACT_NUMBER_FIELDS.has(fieldName) ? 'compact-fit-number' : undefined}
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={rawValue === undefined || rawValue === null ? '' : String(rawValue)}
              onChange={event => emitNumberChange(event.target.value)}
            />
          )
          break
        }
        case 'string': {
          control = (
            <input
              type="text"
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              maxLength={fieldName === 'pad_char' ? 1 : undefined}
              value={typeof rawValue === 'string' ? rawValue : ''}
              onChange={event => onChange({ [key]: event.target.value === '' ? clearString(fieldName) : event.target.value })}
            />
          )
          break
        }
        case 'bool': {
          control = (
            <input
              type="checkbox"
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              checked={Boolean(rawValue)}
              onChange={event => onChange({ [key]: clearBoolean(event.target.checked) })}
            />
          )
          break
        }
        case 'enum': {
          const options = parameterFieldOptions(field, canonical, catalog)
          const currentEnum = typeof rawValue === 'string' ? rawValue : ''
          const selectValue = currentEnum || PARAMETER_ENUM_DEFAULTS[fieldName] || ''
          const unsupported = Boolean(selectValue) && !options.includes(selectValue)
          control = (
            <select
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={selectValue}
              onChange={event => onChange({ [key]: event.target.value })}
            >
              {unsupported && (
                <option value={selectValue}>{selectValue} (not supported)</option>
              )}
              {options.map(opt => (
                <option key={opt} value={opt}>{parameterOptionLabel(fieldName, opt)}</option>
              ))}
            </select>
          )
          break
        }
        case 'string_list': {
          const listValue = Array.isArray(rawValue) ? rawValue.map(item => String(item)) : []
          control = (
            <textarea
              aria-label={ariaLabel}
              disabled={fieldDisabled}
              value={listValue.join('\n')}
              onChange={event => {
                const entries = parseParameterListInput(event.target.value)
                const hasInheritedList = isOverride && Array.isArray(inheritedValue) && inheritedValue.length > 0
                onChange({ [key]: entries.length === 0 ? (hasInheritedList ? [] : undefined) : entries })
              }}
            />
          )
          break
        }
        case 'reference': {
          const rawString = typeof rawValue === 'string' ? rawValue : ''
          const currentRef = fieldName === 'same_line_as' ? rawString.trim() : rawString
          let candidates: string[] = []
          if (fieldName === 'data_source') {
            candidates = Array.from(new Set(dataSources.map(source => source.name).filter(Boolean)))
          } else if (fieldName === 'column') {
            const targetSourceName = (parameter.data_source || '').trim().toLowerCase()
            const matchedSource = dataSources.find(source => source.name.trim().toLowerCase() === targetSourceName)
            candidates = matchedSource ? Array.from(new Set(readColumns(matchedSource))) : []
          } else if (fieldName === 'same_line_as') {
            candidates = parameterNames
          }

          if (candidates.length === 0 && (!currentRef || fieldName !== 'same_line_as')) {
            if (fieldName === 'same_line_as') {
              control = (
                <select aria-label={ariaLabel} disabled value="">
                  <option value="">No compatible parameters</option>
                </select>
              )
            } else {
              control = (
                <input
                  type="text"
                  aria-label={ariaLabel}
                  disabled={fieldDisabled}
                  value={currentRef}
                  onChange={event => onChange({ [key]: event.target.value === '' ? clearString(fieldName) : event.target.value })}
                />
              )
            }
          } else {
            const matchedCandidate = currentRef && fieldName === 'same_line_as'
              ? candidates.find(candidate => candidate.toLowerCase() === currentRef.toLowerCase())
              : undefined
            const selectValue = matchedCandidate ?? currentRef
            const unmatched = Boolean(currentRef) && (
              fieldName === 'same_line_as' ? !matchedCandidate : !candidates.includes(currentRef)
            )
            control = (
              <select
                aria-label={ariaLabel}
                disabled={fieldDisabled}
                value={selectValue}
                onChange={event => {
                  const nextVal = event.target.value
                  if (fieldName === 'same_line_as' && nextVal === '') {
                    onChange(isOverride
                      ? { same_line_as: clearString('same_line_as') }
                      : {
                        same_line_as: undefined,
                        selection: 'sequential',
                        ...(parameter.auto_allocate ? { auto_allocate: undefined } : {}),
                      })
                    return
                  }
                  onChange({ [key]: nextVal === '' ? clearString(fieldName) : nextVal })
                }}
              >
                <option value="">— None —</option>
                {unmatched && (
                  <option value={currentRef}>{currentRef} (unmatched)</option>
                )}
                {candidates.map(candidate => {
                  const candidateSource = fieldName === 'data_source' && sourceLabel
                    ? dataSources.find(source => source.name === candidate)
                    : undefined
                  return <option key={candidate} value={candidate}>{candidateSource ? sourceLabel!(candidateSource) : candidate}</option>
                })}
              </select>
            )
          }
          break
        }
        default:
          break
      }
    }

    const isBooleanField = fieldName === 'auto_allocate' || fieldName === 'value_for_each_vuser' || field.kind === 'bool'
    const hasFieldAction = Boolean(fieldActions?.[fieldName])
    const fieldClass = `parameter-form-field${isOverridden ? ' overridden' : ''}${isBooleanField ? ' parameter-form-field-checkbox' : ''}`
    const resetControl = isOverridden && inheritedRecord ? (
      <>
        <small className="parameter-form-inherited">
          Inherited value: {formatInheritedValue(inheritedRecord[fieldName])}
        </small>
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          disabled={disabled}
          aria-label={`Reset to inherited (${field.label})`}
          onClick={() => onChange({ [key]: undefined })}
        >
          Reset to inherited
        </button>
      </>
    ) : null

    if (isBooleanField) {
      return (
        <div key={fieldName} data-parameter-field={fieldName} className={fieldClass}>
          <label className="checkbox-label">
            {control}
            <span>{field.label}</span>
          </label>
          {hasFieldAction && <span className="parameter-form-actions">{fieldActions?.[fieldName]}</span>}
          {extraAlert}
          {errorMessage && <span role="alert">{errorMessage}</span>}
          {resetControl}
        </div>
      )
    }

    if (wrapWithDiv || hasFieldAction || resetControl || extraAlert) {
      return (
        <div key={fieldName} data-parameter-field={fieldName} className={fieldClass}>
          <div className="parameter-form-field-head">
            <span>{field.label}</span>
            {hasFieldAction && <span className="parameter-form-actions">{fieldActions?.[fieldName]}</span>}
          </div>
          {control}
          {extraAlert}
          {errorMessage && <span role="alert">{errorMessage}</span>}
          {resetControl}
        </div>
      )
    }

    return (
      <label key={fieldName} data-parameter-field={fieldName} className={fieldClass}>
        <span>{field.label}</span>
        {control}
        {errorMessage && <span role="alert">{errorMessage}</span>}
      </label>
    )
  }

  return (
    <div className="parameter-form">
      {GROUP_ORDER.map(group => {
        const groupFields = fieldsByGroup.get(group) || []
        if (groupFields.length === 0) return null

        if (group === 'source_owned') {
          const setSourceFields = groupFields.filter(field => {
            const value = parameterRecord[field.name]
            return value !== undefined && value !== null && value !== ''
          })
          if (setSourceFields.length === 0) return null
          return (
            <section
              key={group}
              className="parameter-info-group parameter-form-group"
              aria-label={PARAMETER_GROUP_LABELS[group]}
            >
              <h4 className="parameter-info-group-title">{PARAMETER_GROUP_LABELS[group]}</h4>
              {setSourceFields.map(field => (
                <div key={field.name} data-parameter-field={field.name} className="parameter-form-readonly-row">
                  <span>{field.label}</span>
                  <span className="parameter-info-readonly cell-mono">{String(parameterRecord[field.name])}</span>
                </div>
              ))}
              <small className="parameter-info-help">
                Set by the importer to reproduce source behavior. These settings cannot be edited.
              </small>
            </section>
          )
        }

        const isRegularField = (field: DslParameterFieldMeta) => !field.advanced || field.name === 'format_dialect'
        const regularFields = groupFields.filter(isRegularField)
        const advancedFields = groupFields.filter(field => !isRegularField(field))
        const renderedRegular = regularFields.map(renderField).filter(Boolean)
        const renderedAdvanced = advancedFields.map(renderField).filter(Boolean)
        if (renderedRegular.length === 0 && renderedAdvanced.length === 0) return null
        const advancedOpen = advancedFields.some(field => {
          const rawValue = parameterRecord[field.name]
          const isOverridden = Boolean(
            isOverride
            && inheritedRecord
            && JSON.stringify(rawValue ?? null) !== JSON.stringify(inheritedRecord[field.name] ?? null),
          )
          return isAdvancedFieldSet(parameterRecord, field, errors?.[field.name], isOverridden)
        })
        const isDetailsOpen = advancedOpenByGroup[group] ?? advancedOpen

        return (
          <section
            key={group}
            className="parameter-info-group parameter-form-group"
            aria-label={PARAMETER_GROUP_LABELS[group]}
          >
            <h4 className="parameter-info-group-title">{PARAMETER_GROUP_LABELS[group]}</h4>
            {renderedRegular.length > 0 && (
              <div className="parameter-settings-grid">
                {renderedRegular}
              </div>
            )}
            {renderedAdvanced.length > 0 && (
              <details
                className="parameter-form-advanced"
                open={isDetailsOpen}
                onToggle={event => {
                  const nextOpen = event.currentTarget.open
                  setAdvancedOpenByGroup(prev => (prev[group] === nextOpen ? prev : { ...prev, [group]: nextOpen }))
                }}
              >
                <summary>Advanced</summary>
                <div className="parameter-settings-grid">
                  {renderedAdvanced}
                </div>
              </details>
            )}
          </section>
        )
      })}

      {ignoredFields.length > 0 && (
        <section
          className="parameter-info-group parameter-form-ignored"
          aria-label="Ignored settings"
        >
          <h4 className="parameter-info-group-title">Ignored settings</h4>
          <p className="parameter-info-help">
            {typeMeta?.label ?? parameter.type} parameters do not use these settings.
          </p>
          <ul>
            {ignoredFields.map(field => (
              <li key={field.name}>
                <span>{field.label}: {String(parameterRecord[field.name])}</span>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  disabled={disabled}
                  aria-label={`Remove ${field.label} from ${parameterName}`}
                  onClick={() => onChange({ [field.name as keyof ScriptParameterDefinition]: undefined })}
                >
                  Remove
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}
