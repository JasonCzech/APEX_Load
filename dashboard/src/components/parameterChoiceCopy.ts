import type { DslParameterFieldGroup } from './dslParameterCatalog'

export type ParameterChoiceField = 'type' | 'update' | 'selection' | 'on_exhaustion'
export type MutableParameterChoiceField = Exclude<ParameterChoiceField, 'type'>

export interface ParameterChoiceOption {
  description: string
  label: string
  value: string
}

export interface ParameterChoiceDefinition {
  description: string
  options: ParameterChoiceOption[]
  title: string
}

export const PARAMETER_CHOICE_DEFINITIONS: Record<ParameterChoiceField, ParameterChoiceDefinition> = {
  type: {
    title: 'Parameter type',
    description: 'Choose how this named parameter gets its value during execution.',
    options: [
      { value: 'list', label: 'List', description: 'Uses inline values or a mapped data source column, then advances according to the selection rule.' },
      { value: 'file', label: 'File', description: 'Reads values from a data source file or imported source parameter file mapping.' },
      { value: 'random_number', label: 'Random number', description: 'Generates a number between the configured minimum and maximum values.' },
      { value: 'date_time', label: 'Date and time', description: 'Formats the current date and time with the configured layout, timezone, and offset.' },
      { value: 'timestamp', label: 'Timestamp', description: 'Generates a timestamp in a standard format such as Unix, Unix ms, or ISO 8601.' },
      { value: 'counter', label: 'Counter', description: 'Increments from the configured start value by the configured step.' },
      { value: 'current_iteration', label: 'Current iteration', description: 'Uses the current VUser iteration number, with optional padding and offset settings.' },
      { value: 'vuser_id', label: 'VUser ID', description: 'Uses the stable one-based identifier of the current virtual user.' },
      { value: 'host', label: 'Host', description: 'Uses the current host value, or a host override list when one is provided.' },
      { value: 'time', label: 'Time', description: 'Formats the current time of day using the configured time layout.' },
      { value: 'random_string', label: 'Random string', description: 'Generates a string using the configured length and optional character set.' },
      { value: 'uuid', label: 'UUID', description: 'Generates a UUID when the parameter refreshes.' },
    ],
  },
  update: {
    title: 'Update cadence',
    description: 'Choose when the runtime refreshes this parameter value.',
    options: [
      { value: 'once', label: 'Once', description: 'Resolve the value once and reuse it for the full VUser run.' },
      { value: 'each_iteration', label: 'Each iteration', description: 'Refresh the value at the start of every VUser iteration.' },
      { value: 'each_occurrence', label: 'Each occurrence', description: 'Refresh the value every time the parameter token appears in an action.' },
    ],
  },
  selection: {
    title: 'Selection strategy',
    description: 'Choose how row-backed parameter values are selected from the source.',
    options: [
      { value: 'sequential', label: 'Sequential', description: 'Read rows in order, which is useful for deterministic replay and imported source behavior.' },
      { value: 'random', label: 'Random', description: 'Pick a row at random for each refresh, which spreads usage across the data set.' },
      { value: 'unique', label: 'Unique', description: 'Reserve unique rows so concurrent VUsers do not reuse the same value until the source is exhausted.' },
    ],
  },
  on_exhaustion: {
    title: 'Exhaustion behavior',
    description: 'Choose what happens when the source runs out of available parameter values.',
    options: [
      { value: 'wrap', label: 'Wrap', description: 'Start over at the beginning of the source when all rows have been used.' },
      { value: 'last', label: 'Continue with last row', description: 'Keep resolving to the last available row or value after the source is exhausted.' },
      { value: 'empty', label: 'Empty', description: 'Resolve the parameter as an empty string after the source is exhausted.' },
      { value: 'error', label: 'Error', description: 'Fail the VUser action when no value is available.' },
    ],
  },
}

export function parameterOptionLabel(field: string, value: string): string {
  const def = PARAMETER_CHOICE_DEFINITIONS[field as ParameterChoiceField]
  const option = def?.options.find(candidate => candidate.value === value)
  return option ? option.label : value.replace(/_/g, ' ')
}

export function parameterOptionDescription(field: string, value: string): string {
  const def = PARAMETER_CHOICE_DEFINITIONS[field as ParameterChoiceField]
  const option = def?.options.find(candidate => candidate.value === value)
  return option?.description ?? ''
}

export const PARAMETER_FORMAT_DIALECT_LABELS: Record<string, string> = {
  '': 'Go layout (default)',
  loadrunner_strftime: 'LoadRunner strftime',
  java_simple_date_format: 'Java SimpleDateFormat',
}

export const PARAMETER_GROUP_LABELS: Record<DslParameterFieldGroup, string> = {
  identity: 'Identity',
  selection: 'Values and selection',
  allocation: 'Allocation',
  generation: 'Generated value',
  format: 'Date & time format',
  source_owned: 'Imported behavior',
}

export const PARAMETER_ENUM_DEFAULTS: Record<string, string> = {
  update: 'each_iteration',
  selection: 'sequential',
  on_exhaustion: 'wrap',
}

const DATASET_FILE_TYPE_LABELS: Readonly<Record<string, string>> = {
  csv: 'CSV',
  dat: 'DAT',
  jsonl: 'JSONL',
  file: 'File',
  data_pool: 'Data pool',
}

const PARAMETER_TYPE_ALIASES: Readonly<Record<string, string>> = {
  hostname: 'host',
}

/** Format a script parameter type code into human-readable sentence case (e.g. random_number -> Random number). */
export function formatParameterTypeLabel(type?: string | null): string {
  const normalized = (type || 'list').trim().toLowerCase()
  const canonical = PARAMETER_TYPE_ALIASES[normalized] ?? normalized
  return parameterOptionLabel('type', canonical)
}

/** Format a dataset source file type code cleanly (CSV, DAT, JSONL, Data pool). */
export function formatDatasetFileTypeLabel(type?: string | null): string {
  const normalized = (type || 'csv').trim().toLowerCase()
  return DATASET_FILE_TYPE_LABELS[normalized] ?? normalized.replace(/_/g, ' ')
}
