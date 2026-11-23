// @vitest-environment jsdom

import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import type { TrafficProfileAnalyzeResponse, TrafficProfileDeriveResponse } from '../types'
import CSVDrivenSourcePanel from './CSVDrivenSourcePanel'
import type { ScenarioUpsertPayload } from './scenarioPayloadUtils'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const inspection = {
  source: { kind: 'file' as const, file: { filename: 'schedule.csv', timestamp_column: '', value_columns: [] } },
  sheets: [{ name: 'CSV', columns: ['elapsed', 'checkout', 'art_ms'] }],
  series: [],
} satisfies TrafficProfileAnalyzeResponse

const analysis = {
  ...inspection,
  source: {
    kind: 'file' as const,
    file: {
      filename: 'schedule.csv',
      timestamp_column: 'elapsed',
      timestamp_mode: 'relative' as const,
      relative_start_time: '00:00',
      value_columns: ['checkout'],
      art_columns: ['art_ms'],
    },
  },
  series: [{
    series: {
      key: 'checkout',
      name: 'checkout',
      points: [
        { timestamp: '1970-01-01T00:00:00Z', value: 10 },
        { timestamp: '1970-01-01T00:00:05Z', value: 20 },
      ],
    },
    stats: { count: 2, start: '1970-01-01T00:00:00Z', end: '1970-01-01T00:00:05Z', min: 10, max: 20, mean: 15, detected_bucket: 5_000_000_000, gaps: 0 },
  }],
} satisfies TrafficProfileAnalyzeResponse

const derived = {
  traffic_profile: {
    version: 1,
    source: analysis.source,
    value_semantics: 'vusers' as const,
    runtime_target: 'vusers' as const,
    interpolation: 'step' as const,
    source_duration: '10s',
    target_duration: '10s',
    gap_policy: 'drop' as const,
    mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', peak_target: 20, points: [{ offset_ms: 0, target: 10 }, { offset_ms: 5_000, target: 20 }] }],
    refreshed_at: '2026-09-02T00:00:00Z',
  },
  preview: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', peak_target: 20, points: [{ offset_ms: 0, target: 10 }, { offset_ms: 5_000, target: 20 }] }],
  scenario_draft: { name: 'CSV Replay', duration: '10s', scenario_mode: 'vuser_driven' as const, script_shakeout: false, resource_baseline: false, groups: [{ name: 'Checkout', script_id: 'script-1', vusers: 20, initialization: 'at_runtime' as const }] },
} satisfies TrafficProfileDeriveResponse

const apiMock = {
  analyzeCSVDriven: vi.fn(),
  deriveCSVDriven: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({ useApi: () => apiMock }))
vi.mock('recharts', () => {
  const Wrapper = ({ children }: { children?: ReactNode }) => <div>{children}</div>
  const Chart = ({ children, data }: { children?: ReactNode; data?: unknown[] }) => <div data-testid="csv-preview-chart" data-chart={JSON.stringify(data || [])}>{children}</div>
  const MockLine = ({ type, name }: { type?: string; name?: string }) => <span data-testid="csv-preview-line" data-type={type} data-name={name} />
  return { CartesianGrid: Wrapper, Legend: Wrapper, Line: MockLine, LineChart: Chart, ResponsiveContainer: Wrapper, Tooltip: Wrapper, XAxis: Wrapper, YAxis: Wrapper }
})

const draft = {
  name: 'CSV Replay',
  duration: '1m',
  scenario_mode: 'vuser_driven' as const,
  script_shakeout: false,
  resource_baseline: false,
  groups: [{ name: 'Checkout', script_id: 'script-1', vusers: 10, initialization: 'at_runtime' as const }],
} satisfies ScenarioUpsertPayload

function setSelect(select: HTMLSelectElement, value: string) {
  select.value = value
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('CSVDrivenSourcePanel', () => {
  beforeEach(() => {
    apiMock.analyzeCSVDriven.mockReset().mockResolvedValueOnce(inspection).mockResolvedValueOnce(analysis)
    apiMock.deriveCSVDriven.mockReset().mockResolvedValue(derived)
  })

  it('keeps VUser schedules free of TPS, ART, and capacity controls', async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={vi.fn()} />) })

    expect(container.querySelector('[role="radio"][aria-checked="true"]')?.textContent).toContain('VUser driven')
    expect(container.textContent).not.toContain('Optional ART columns')
    expect(container.textContent).not.toContain('Minimum VUsers')
    expect(container.textContent).not.toContain('Maximum VUsers')

    await act(async () => root.unmount())
    container.remove()
  })

  it('inspects, maps, previews, and applies an exact relative VUser schedule', async () => {
    const onApply = vi.fn()
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={onApply} />) })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const file = new File(['elapsed,checkout\n0,10\n5,20'], 'schedule.csv', { type: 'text/csv' })
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })

    const inspect = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Inspect columns')
    await act(async () => { inspect?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(apiMock.analyzeCSVDriven).toHaveBeenCalledTimes(1)

    const selects = Array.from(container.querySelectorAll('select'))
    const timeColumn = selects.find(select => select.parentElement?.querySelector('span')?.textContent === 'Time column')
    const timeValues = selects.find(select => select.parentElement?.querySelector('span')?.textContent === 'Time values')
    const targetColumns = selects.find(select => select.parentElement?.querySelector('span')?.textContent === 'Target columns')
    expect(timeColumn && timeValues && targetColumns).toBeTruthy()
    await act(async () => {
      setSelect(timeColumn as HTMLSelectElement, 'elapsed')
      setSelect(timeValues as HTMLSelectElement, 'relative')
      Array.from((targetColumns as HTMLSelectElement).options).forEach(option => { option.selected = option.value === 'checkout' })
      targetColumns?.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const analyzeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Analyze schedule')
    await act(async () => { analyzeButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(apiMock.analyzeCSVDriven).toHaveBeenCalledTimes(2)

    const map = container.querySelector('[aria-label="Map checkout"]') as HTMLSelectElement
    await act(async () => setSelect(map, 'Checkout'))
    const preview = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Build exact schedule preview')
    await act(async () => { preview?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    expect(apiMock.deriveCSVDriven).toHaveBeenCalledWith(expect.objectContaining({
      value_semantics: 'vusers',
      gap_policy: 'drop',
      window: { mode: 'full' },
      mappings: [{ series_key: 'checkout', group_name: 'Checkout' }],
      scenario_draft: expect.objectContaining({ scenario_mode: 'vuser_driven' }),
      source: expect.objectContaining({ file: expect.not.objectContaining({ art_columns: expect.anything() }) }),
    }))
    const request = apiMock.deriveCSVDriven.mock.calls[0][0]
    expect(request).not.toHaveProperty('amplitude')
    expect(request).not.toHaveProperty('target_duration')
    expect(container.textContent).toContain('VUser schedule · 10s')
    expect(container.querySelector('[data-testid="csv-preview-line"]')?.getAttribute('data-type')).toBe('stepAfter')
    expect(JSON.parse(container.querySelector('[data-testid="csv-preview-chart"]')?.getAttribute('data-chart') || '[]')).toEqual([
      { offset: 0, group_0: 10 },
      { offset: 5000, group_0: 20 },
      { offset: 10000, group_0: 20 },
    ])

    const apply = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Apply CSV schedule')
    await act(async () => { apply?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(onApply).toHaveBeenCalledWith(derived)

    await act(async () => setSelect(timeColumn as HTMLSelectElement, 'checkout'))
    expect(container.textContent).not.toContain('VUser schedule · 10s')
    expect(Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Apply CSV schedule')).toBeUndefined()
    expect(container.textContent).toContain('Analyze schedule')

    await act(async () => root.unmount())
    container.remove()
  })

  it('shows the file being read in the drop zone while it is inspected and analyzed, but not while the preview is built', async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={vi.fn()} />) })
    const zoneStatus = () => container.querySelector('.import-dropzone [data-testid="drop-ingest-overlay"]')?.textContent ?? ''
    const zoneIsWorking = () => container.querySelector('.import-dropzone')?.className.includes('is-working')
    const button = (label: string) => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === label)

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0,10\n5,20'], 'schedule.csv', { type: 'text/csv' })] })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(zoneStatus()).toBe('')

    // First look at the file: the button says Inspecting…, and so does the zone.
    let finishInspection!: () => void
    apiMock.analyzeCSVDriven.mockReset().mockImplementationOnce(() => new Promise(resolve => { finishInspection = () => resolve(inspection) }))
    await act(async () => { button('Inspect columns')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(zoneIsWorking()).toBe(true)
    expect(zoneStatus()).toBe('Inspecting schedule.csv…')
    await act(async () => { finishInspection() })
    expect(zoneIsWorking()).toBe(false)
    expect(zoneStatus()).toBe('')

    const selects = Array.from(container.querySelectorAll('select'))
    const named = (label: string) => selects.find(select => select.parentElement?.querySelector('span')?.textContent === label) as HTMLSelectElement
    await act(async () => {
      setSelect(named('Time column'), 'elapsed')
      setSelect(named('Time values'), 'relative')
      Array.from(named('Target columns').options).forEach(option => { option.selected = option.value === 'checkout' })
      named('Target columns').dispatchEvent(new Event('change', { bubbles: true }))
    })

    // Analyzing again uploads the file again.
    let finishAnalysis!: () => void
    apiMock.analyzeCSVDriven.mockImplementationOnce(() => new Promise(resolve => { finishAnalysis = () => resolve(analysis) }))
    await act(async () => { button('Analyze schedule')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(zoneStatus()).toBe('Analyzing schedule.csv…')
    await act(async () => { finishAnalysis() })
    expect(zoneStatus()).toBe('')

    // Building the preview works from that analysis and never reads the file, so
    // the panel is busy but the zone is not.
    await act(async () => setSelect(container.querySelector('[aria-label="Map checkout"]') as HTMLSelectElement, 'Checkout'))
    let finishDerive!: () => void
    apiMock.deriveCSVDriven.mockReset().mockImplementationOnce(() => new Promise(resolve => { finishDerive = () => resolve(derived) }))
    await act(async () => { button('Build exact schedule preview')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(button('Building…')).toBeTruthy()
    expect(zoneIsWorking()).toBe(false)
    expect(zoneStatus()).toBe('')
    await act(async () => { finishDerive() })

    await act(async () => root.unmount())
    container.remove()
  })

  it('infers relative time from sampled values and says why Analyze is unavailable', async () => {
    apiMock.analyzeCSVDriven.mockReset().mockResolvedValueOnce({ ...inspection, sheets: [{ name: 'CSV', columns: ['time', 'orders'], samples: [['0s', '10'], ['60s', '20']] }] })
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={vi.fn()} />) })
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['time,orders\n0s,10\n60s,20'], 'schedule.csv', { type: 'text/csv' })] })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Inspect columns')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    const select = (label: string) => Array.from(container.querySelectorAll('select')).find(item => item.parentElement?.querySelector('span')?.textContent === label) as HTMLSelectElement
    expect(select('Time column').value).toBe('time')
    // "0s"/"60s" are elapsed offsets, not timestamps, even though the column is named "time".
    expect(select('Time values').value).toBe('relative')
    const analyzeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Analyze schedule')!
    expect(analyzeButton.disabled).toBe(true)
    expect(container.querySelector(`#${analyzeButton.getAttribute('aria-describedby')}`)?.textContent).toBe('Choose at least one target column to analyze the schedule.')
    await act(async () => root.unmount())
    container.remove()
  })

  it('reveals TPS ART and guardrail controls only in Goal driven mode', async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={vi.fn()} />) })

    const goal = Array.from(container.querySelectorAll('[role="radio"]')).find(element => element.textContent?.includes('Goal driven'))
    await act(async () => { goal?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['elapsed,checkout'], 'schedule.csv', { type: 'text/csv' })] })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    const inspect = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Inspect columns')
    await act(async () => { inspect?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    expect(container.textContent).toContain('Optional ART columns')
    expect(container.textContent).not.toContain('Minimum VUsers')

    await act(async () => root.unmount())
    container.remove()
  })

  it('requires scripts before deriving a mapped schedule', async () => {
    const container = document.createElement('div')
    document.body.appendChild(container)
    const root = createRoot(container)
    const draftWithoutScript = { ...draft, groups: [{ ...draft.groups[0], script_id: '' }] }
    await act(async () => { root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draftWithoutScript} onApply={vi.fn()} />) })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0,10\n5,20'], 'schedule.csv', { type: 'text/csv' })] })
    await act(async () => { fileInput.dispatchEvent(new Event('change', { bubbles: true })) })
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Inspect columns')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })

    const selects = Array.from(container.querySelectorAll('select'))
    const timeColumn = selects.find(select => select.parentElement?.querySelector('span')?.textContent === 'Time column') as HTMLSelectElement
    const targetColumns = selects.find(select => select.parentElement?.querySelector('span')?.textContent === 'Target columns') as HTMLSelectElement
    await act(async () => {
      setSelect(timeColumn, 'elapsed')
      Array.from(targetColumns.options).forEach(option => { option.selected = option.value === 'checkout' })
      targetColumns.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Analyze schedule')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await act(async () => setSelect(container.querySelector('[aria-label="Map checkout"]') as HTMLSelectElement, 'Checkout'))

    const preview = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Build exact schedule preview') as HTMLButtonElement
    expect(preview.disabled).toBe(true)
    expect(container.textContent).toContain('Assign a script to every scenario group')
    expect(apiMock.deriveCSVDriven).not.toHaveBeenCalled()

    await act(async () => root.unmount())
    container.remove()
  })
  it('invalidates a derived preview when the parent scenario changes and rejects a late result', async () => {
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onApply = vi.fn()
    const render = (value: ScenarioUpsertPayload) => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={value} onApply={onApply} />)
    await act(async () => render(draft))
    const input = container.querySelector('input[type=file]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,10\n5s,20'], 'schedule.csv')] })
    await act(async () => input.dispatchEvent(new Event('change', { bubbles: true })))
    const click = async (text: string) => act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === text)?.click() })
    await click('Inspect columns')
    expect(container.querySelector<HTMLSelectElement>('select')?.value).toBe('elapsed')
    await click('Analyze schedule')
    await click('Build exact schedule preview')
    expect(container.textContent).toContain('Apply CSV schedule')
    await act(async () => render({ ...draft, name: 'Changed scenario' }))
    expect(container.textContent).not.toContain('Apply CSV schedule')
    let finish!: (result: TrafficProfileDeriveResponse) => void
    apiMock.deriveCSVDriven.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await click('Build exact schedule preview')
    await act(async () => render({ ...draft, name: 'Changed again' }))
    await act(async () => finish(derived))
    expect(container.textContent).not.toContain('Apply CSV schedule')
    expect(onApply).not.toHaveBeenCalled()
    await act(async () => root.unmount()); container.remove()
  })

  it('reports unapplied CSV edits through onDirtyChange until applied', async () => {
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onApply = vi.fn(); const onDirtyChange = vi.fn()
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={onApply} onDirtyChange={onDirtyChange} />))
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    const input = container.querySelector('input[type=file]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,10\n5s,20'], 'schedule.csv')] })
    await act(async () => input.dispatchEvent(new Event('change', { bubbles: true })))
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    const click = async (text: string) => act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === text)?.click() })
    await click('Inspect columns')
    await click('Analyze schedule')
    await click('Build exact schedule preview')
    await click('Apply CSV schedule')
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    // Unrelated parent scenarioDraft name edits do not falsely mark CSV panel dirty.
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={{ ...draft, name: 'Renamed' }} onApply={onApply} onDirtyChange={onDirtyChange} />))
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    // Post-Apply ART / guardrail edits clear the stale preview and re-dirty the panel.
    const goalRadio = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find(btn => btn.textContent?.includes('Goal driven'))!
    await act(async () => goalRadio.click())
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    const artInput = container.querySelector<HTMLInputElement>('[aria-label="Estimated peak ART for Checkout"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(artInput, '200')
      artInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    const minInput = container.querySelector<HTMLInputElement>('label:has(span) input[type="number"][min="1"]')!
    await click('Build exact schedule preview')
    await click('Apply CSV schedule')
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(minInput, '5')
      minInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.textContent).not.toContain('Apply CSV schedule')
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)

    await act(async () => root.unmount()); container.remove()
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
  })

  it('keeps onDirtyChange true when re-uploading and analyzing a replacement CSV with identical columns', async () => {
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onApply = vi.fn(); const onDirtyChange = vi.fn()
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={onApply} onDirtyChange={onDirtyChange} />))
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label)
    const click = (label: string) => act(async () => { button(label)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const named = (label: string) => Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.querySelector('span')?.textContent === label) as HTMLSelectElement

    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,10\n5s,20'], 'schedule.csv', { type: 'text/csv', lastModified: 1000 })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    await click('Inspect columns')
    await act(async () => {
      setSelect(named('Time column'), 'elapsed')
      setSelect(named('Time values'), 'relative')
      Array.from(named('Target columns').options).forEach(option => { option.selected = option.value === 'checkout' })
      named('Target columns').dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Analyze schedule')
    await act(async () => setSelect(container.querySelector('[aria-label="Map checkout"]') as HTMLSelectElement, 'Checkout'))
    await click('Build exact schedule preview')
    await click('Apply CSV schedule')
    expect(onApply).toHaveBeenCalledTimes(1)
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    apiMock.analyzeCSVDriven.mockReset().mockResolvedValueOnce(inspection).mockResolvedValueOnce(analysis)
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,40\n5s,80'], 'schedule.csv', { type: 'text/csv', lastModified: 2000 })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    if (button('Inspect columns')) await click('Inspect columns')
    await click('Analyze schedule')
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)

    await click('Build exact schedule preview')
    await click('Apply CSV schedule')
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    await act(async () => root.unmount()); container.remove()
  })

  it('returns onDirtyChange to false when a picked CSV is cleared via Dropzone Remove', async () => {
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onDirtyChange = vi.fn()
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} onApply={vi.fn()} onDirtyChange={onDirtyChange} />))
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,10'], 'schedule.csv', { type: 'text/csv' })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)

    const remove = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove')!
    await act(async () => { remove.click() })
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    await act(async () => root.unmount()); container.remove()
  })

  it('returns onDirtyChange to false when Dropzone Remove restores an existing CSV profile', async () => {
    const existingProfile = {
      version: 1,
      source: { kind: 'file' as const, file: { filename: 'schedule.csv', timestamp_column: 'elapsed', timestamp_mode: 'relative' as const, relative_start_time: '00:00', value_columns: ['checkout'], timezone: 'UTC' } },
      value_semantics: 'vusers' as const,
      runtime_target: 'vusers' as const,
      interpolation: 'step' as const,
      source_duration: '10s',
      target_duration: '10s',
      gap_policy: 'hold' as const,
      mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', peak_target: 10, points: [{ offset_ms: 0, target: 10 }] }],
      refreshed_at: '2026-08-27T00:00:00Z',
    }
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onDirtyChange = vi.fn()
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} existingProfile={existingProfile} onApply={vi.fn()} onDirtyChange={onDirtyChange} />))
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,other\n0s,15'], 'replacement.csv', { type: 'text/csv' })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)

    const remove = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove')!
    await act(async () => { remove.click() })
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    await act(async () => root.unmount()); container.remove()
  })

  it('keeps onDirtyChange false on Post-Apply Dropzone Remove and restores Goal-Driven settings on Remove', async () => {
    const existingProfile = {
      version: 1,
      source: { kind: 'file' as const, file: { filename: 'schedule.csv', timestamp_column: 'elapsed', timestamp_mode: 'relative' as const, relative_start_time: '00:00', value_columns: ['checkout'], timezone: 'UTC' } },
      value_semantics: 'vusers' as const,
      runtime_target: 'vusers' as const,
      interpolation: 'step' as const,
      source_duration: '10s',
      target_duration: '10s',
      gap_policy: 'hold' as const,
      mappings: [{ series_key: 'checkout', series_name: 'checkout', group_name: 'Checkout', peak_target: 10, points: [{ offset_ms: 0, target: 10 }] }],
      refreshed_at: '2026-08-27T00:00:00Z',
    }
    const container = document.createElement('div'); document.body.appendChild(container)
    const root = createRoot(container); const onApply = vi.fn(); const onDirtyChange = vi.fn()
    await act(async () => root.render(<CSVDrivenSourcePanel groupNames={['Checkout']} scenarioDraft={draft} existingProfile={existingProfile} onApply={onApply} onDirtyChange={onDirtyChange} />))

    // Case A: Switch to Goal driven, pick replacement file, edit guardrails, then Dropzone Remove -> restores VUser driven & clean state.
    const goalRadio = Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="radio"]')).find(button => button.textContent?.includes('Goal driven'))!
    await act(async () => { goalRadio.click() })
    const input = container.querySelector('input[type="file"]') as HTMLInputElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,15'], 'schedule2.csv', { type: 'text/csv', lastModified: 1500 })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)
    const removeBtn = () => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Remove')!
    await act(async () => { removeBtn().click() })
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)
    expect(Array.from(container.querySelectorAll<HTMLButtonElement>('button[role="radio"]')).find(button => button.textContent?.includes('VUser driven'))?.getAttribute('aria-checked')).toBe('true')

    // Case B: Upload, analyze, apply, then click Dropzone Remove -> stays clean (false) until another setting changes.
    apiMock.analyzeCSVDriven.mockReset().mockResolvedValueOnce(inspection).mockResolvedValueOnce(analysis)
    const button = (label: string) => Array.from(container.querySelectorAll('button')).find(item => item.textContent === label)
    const click = (label: string) => act(async () => { button(label)?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const named = (label: string) => Array.from(container.querySelectorAll('select')).find(select => select.parentElement?.querySelector('span')?.textContent === label) as HTMLSelectElement
    Object.defineProperty(input, 'files', { configurable: true, value: [new File(['elapsed,checkout\n0s,10\n5s,20'], 'schedule.csv', { type: 'text/csv', lastModified: 2000 })] })
    await act(async () => { input.dispatchEvent(new Event('change', { bubbles: true })) })
    await click('Inspect columns')
    await act(async () => {
      setSelect(named('Time column'), 'elapsed')
      setSelect(named('Time values'), 'relative')
      Array.from(named('Target columns').options).forEach(option => { option.selected = option.value === 'checkout' })
      named('Target columns').dispatchEvent(new Event('change', { bubbles: true }))
    })
    await click('Analyze schedule')
    await act(async () => setSelect(container.querySelector('[aria-label="Map checkout"]') as HTMLSelectElement, 'Checkout'))
    await click('Build exact schedule preview')
    await click('Apply CSV schedule')
    expect(onApply).toHaveBeenCalledTimes(1)
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    await act(async () => { removeBtn().click() })
    expect(onDirtyChange).toHaveBeenLastCalledWith(false)

    await act(async () => { goalRadio.click() })
    expect(onDirtyChange).toHaveBeenLastCalledWith(true)

    await act(async () => root.unmount()); container.remove()
  })

})
