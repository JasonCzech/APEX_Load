// @vitest-environment jsdom

import { act } from 'react'
import type { ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TestSummary } from '../types'
import TestExecutionLiveControls from './TestExecutionLiveControls'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

vi.mock('recharts', () => {
  const Mock = ({ children }: { children?: ReactNode }) => <g>{children}</g>
  const MockChart = ({ children }: { children?: ReactNode }) => (
    <svg data-testid="mock-preview-chart" width="640" height="220">
      {children}
    </svg>
  )
  const labelText = (label?: string | { value?: string }) => (typeof label === 'string' ? label : label?.value ?? '')

  return {
    Area: Mock,
    AreaChart: MockChart,
    CartesianGrid: Mock,
    Legend: Mock,
    Line: Mock,
    ReferenceArea: Mock,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
    Tooltip: Mock,
    XAxis: ({ label }: { label?: string | { value?: string } }) => <g data-testid="mock-x-axis" data-label={labelText(label)} />,
    YAxis: ({ label }: { label?: string | { value?: string } }) => <g data-testid="mock-y-axis" data-label={labelText(label)} />,
  }
})

describe('TestExecutionLiveControls', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('shows a group with a device list without VUser controls', async () => {
    const base = buildRunningTest()
    const render = (run: Partial<typeof base>) => act(async () => {
      root.render(
        <TestExecutionLiveControls
          showControls
          onToggleControls={vi.fn()}
          test={{ ...base, groups: [{ ...base.groups[0], protocol: 'appium', device_count: 3, vusers: 3 }], ...run }}
          vuserTargets={{ Checkout: 3 }}
          onVuserTargetChange={vi.fn()}
          vuserGroupActions={{ Checkout: 'run' }}
          onVuserGroupActionChange={vi.fn()}
          vuserRampEnabled={false}
          onVuserRampEnabledChange={vi.fn()}
          vuserRampDuration="1m"
          onVuserRampDurationChange={vi.fn()}
          onScaleVUsers={vi.fn()}
          onPauseAllVUsers={vi.fn()}
          durationInput="10m"
          onDurationInputChange={vi.fn()}
          onAdjustDuration={vi.fn()}
          isRunning
          isPaused={false}
          isStopping={false}
          onPause={vi.fn()}
          onResume={vi.fn()}
          onStop={vi.fn()}
          onAbort={vi.fn()}
          liveControlPreview={{ points: [], currentTotal: 3, projectedTotal: 3, remainingSeconds: 600, projectedDurationSeconds: 600, vuserTransitionSeconds: 30, isGradualVuserChange: false, hasActiveVuserRamp: false, hasPendingChanges: false }}
          controlFeedback=""
          groupColors={['#00a3ff']}
        />,
      )
    })
    await render({})
    expect(container.querySelector('.vuser-control-fixed')?.textContent).toContain('one VUser per listed device')
    expect(container.querySelector('[aria-label="Checkout VUser action"]')).toBeNull()
    expect(container.querySelector('[aria-label="Checkout VUser target value"]')).toBeNull()
    // Nothing is left that Pause VUsers could pause.
    const pause = toolbarButtonByText('Pause VUsers')
    expect(pause?.hasAttribute('disabled')).toBe(true)
    expect(document.getElementById(pause?.getAttribute('aria-describedby') ?? '')?.textContent).toContain('Only groups with a device list are running')
    // The duration field beside it is the whole run's, so the note names the dialog that ends one group.
    expect(container.querySelector('#live-controls-panel .vuser-control-fixed')?.textContent).toContain('use Adjust run')
    // With a fixed duration that dialog cannot end it either.
    for (const fixed of [{ stop_at: '2026-12-22T00:00:00Z' }, { termination_mode: 'iterations' as const }]) {
      await render(fixed)
      const note = container.querySelector('#live-controls-panel .vuser-control-fixed')?.textContent
      expect(note).toContain('one VUser per listed device')
      expect(note).not.toContain('Adjust run')
    }
  })

  it('renders per-group VUser action choices and disables the target controls for pause', async () => {
    const onVuserGroupActionChange = vi.fn()
    const onPauseAllVUsers = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          showControls
          onToggleControls={vi.fn()}
          test={buildRunningTest()}
          vuserTargets={{ Checkout: 12 }}
          onVuserTargetChange={vi.fn()}
          vuserGroupActions={{ Checkout: 'pause' }}
          onVuserGroupActionChange={onVuserGroupActionChange}
          vuserRampEnabled={false}
          onVuserRampEnabledChange={vi.fn()}
          vuserRampDuration="1m"
          onVuserRampDurationChange={vi.fn()}
          onScaleVUsers={vi.fn()}
          onPauseAllVUsers={onPauseAllVUsers}
          durationInput="10m"
          onDurationInputChange={vi.fn()}
          onAdjustDuration={vi.fn()}
          isRunning
          isPaused={false}
          isStopping={false}
          onPause={vi.fn()}
          onResume={vi.fn()}
          onStop={vi.fn()}
          onAbort={vi.fn()}
          liveControlPreview={{
            points: [],
            currentTotal: 12,
            projectedTotal: 0,
            remainingSeconds: 600,
            projectedDurationSeconds: 600,
            vuserTransitionSeconds: 30,
            isGradualVuserChange: false,
            hasActiveVuserRamp: false,
            hasPendingChanges: true,
          }}
          controlFeedback=""
          groupColors={['#00a3ff']}
        />,
      )
    })

    const actionSelect = container.querySelector<HTMLSelectElement>('select[aria-label="Checkout VUser action"]')
    expect(actionSelect).not.toBeNull()
    expect(Array.from(actionSelect?.options ?? []).map(option => option.value)).toEqual(['run', 'pause'])
    expect(actionSelect?.value).toBe('pause')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target value"]')?.disabled).toBe(true)
    expect(container.querySelector('#live-controls-panel .run-actions-card')).toBeNull()
    expect(container.querySelector('.run-actions-drawer')).toBeNull()
    expect(toolbarButtonByText('Pause')).not.toBeUndefined()
    expect(toolbarButtonByText('Pause VUsers')).not.toBeUndefined()
    expect(toolbarButtonByText('Stop run')).not.toBeUndefined()
    expect(toolbarButtonByText('Abort')).not.toBeUndefined()
    expect(container.querySelector('[data-testid="mock-x-axis"]')?.getAttribute('data-label')).toBe('Elapsed time')
    expect(container.querySelector('[data-testid="mock-y-axis"]')?.getAttribute('data-label')).toBe('VUsers')

    await act(async () => {
      setSelectValue(actionSelect!, 'run')
    })

    expect(onVuserGroupActionChange).toHaveBeenCalledWith('Checkout', 'run')

    await act(async () => {
      toolbarButtonByText('Pause VUsers')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(onPauseAllVUsers).toHaveBeenCalledTimes(1)
  })

  it('keeps run actions available when live controls are collapsed', async () => {
    const onAbort = vi.fn()
    const onPause = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          showControls={false}
          onToggleControls={vi.fn()}
          test={buildRunningTest()}
          vuserTargets={{ Checkout: 12 }}
          onVuserTargetChange={vi.fn()}
          vuserGroupActions={{ Checkout: 'run' }}
          onVuserGroupActionChange={vi.fn()}
          vuserRampEnabled={false}
          onVuserRampEnabledChange={vi.fn()}
          vuserRampDuration="1m"
          onVuserRampDurationChange={vi.fn()}
          onScaleVUsers={vi.fn()}
          onPauseAllVUsers={vi.fn()}
          durationInput="10m"
          onDurationInputChange={vi.fn()}
          onAdjustDuration={vi.fn()}
          isRunning
          isPaused={false}
          isStopping={false}
          onPause={onPause}
          onResume={vi.fn()}
          onStop={vi.fn()}
          onAbort={onAbort}
          liveControlPreview={{
            points: [],
            currentTotal: 12,
            projectedTotal: 12,
            remainingSeconds: 600,
            projectedDurationSeconds: 600,
            vuserTransitionSeconds: 0,
            isGradualVuserChange: false,
            hasActiveVuserRamp: false,
            hasPendingChanges: false,
          }}
          controlFeedback=""
          groupColors={['#00a3ff']}
        />,
      )
    })

    expect(container.querySelector('#live-controls-panel')).toBeNull()
    expect(container.querySelector('.run-actions-inline')?.textContent).toContain('Active')
    expect(toolbarButtonByText('Pause')).not.toBeUndefined()
    expect(toolbarButtonByText('Pause VUsers')).not.toBeUndefined()
    expect(toolbarButtonByText('Stop run')).not.toBeUndefined()
    expect(toolbarButtonByText('Abort')).not.toBeUndefined()
    expect(document.body.querySelector('.run-actions-drawer')).toBeNull()

    await act(async () => {
      toolbarButtonByText('Pause')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onPause).toHaveBeenCalledTimes(1)

    await act(async () => {
      toolbarButtonByText('Abort')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onAbort).toHaveBeenCalledTimes(1)
  })

  it('keeps Abort enabled while a graceful stop is in progress', async () => {
    const onAbort = vi.fn()

    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          showControls={false}
          onToggleControls={vi.fn()}
          test={buildRunningTest()}
          vuserTargets={{ Checkout: 12 }}
          onVuserTargetChange={vi.fn()}
          vuserGroupActions={{ Checkout: 'run' }}
          onVuserGroupActionChange={vi.fn()}
          vuserRampEnabled={false}
          onVuserRampEnabledChange={vi.fn()}
          vuserRampDuration="1m"
          onVuserRampDurationChange={vi.fn()}
          onScaleVUsers={vi.fn()}
          onPauseAllVUsers={vi.fn()}
          durationInput="10m"
          onDurationInputChange={vi.fn()}
          onAdjustDuration={vi.fn()}
          isRunning
          isPaused={false}
          isStopping
          onPause={vi.fn()}
          onResume={vi.fn()}
          onStop={vi.fn()}
          onAbort={onAbort}
          liveControlPreview={{
            points: [],
            currentTotal: 12,
            projectedTotal: 12,
            remainingSeconds: 600,
            projectedDurationSeconds: 600,
            vuserTransitionSeconds: 0,
            isGradualVuserChange: false,
            hasActiveVuserRamp: false,
            hasPendingChanges: false,
          }}
          controlFeedback=""
          groupColors={['#00a3ff']}
        />,
      )
    })

    expect(container.querySelector('.run-actions-inline')?.textContent).toContain('Stopping')
    // Stop run stays disabled once a graceful stop is underway, but Abort must remain the escalation path.
    const stopButton = toolbarButtonByText('Stop run') as HTMLButtonElement | undefined
    expect(stopButton?.disabled).toBe(true)
    const abortButton = toolbarButtonByText('Abort') as HTMLButtonElement | undefined
    expect(abortButton).not.toBeUndefined()
    expect(abortButton?.disabled).toBe(false)

    await act(async () => {
      abortButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onAbort).toHaveBeenCalledTimes(1)
  })

  it('caps observer target controls at 5 and preserves the load-group 1000000 limit', async () => {
    const onVuserTargetChange = vi.fn()
    const baseProps = {
      showControls: true,
      onToggleControls: vi.fn(),
      vuserGroupActions: { Checkout: 'run' as const },
      onVuserGroupActionChange: vi.fn(),
      vuserRampEnabled: false,
      onVuserRampEnabledChange: vi.fn(),
      vuserRampDuration: '1m',
      onVuserRampDurationChange: vi.fn(),
      onScaleVUsers: vi.fn(),
      onPauseAllVUsers: vi.fn(),
      durationInput: '10m',
      onDurationInputChange: vi.fn(),
      onAdjustDuration: vi.fn(),
      isRunning: true,
      isPaused: false,
      isStopping: false,
      onPause: vi.fn(),
      onResume: vi.fn(),
      onStop: vi.fn(),
      onAbort: vi.fn(),
      liveControlPreview: {
        points: [],
        currentTotal: 10,
        projectedTotal: 10,
        remainingSeconds: 600,
        projectedDurationSeconds: 600,
        vuserTransitionSeconds: 0,
        isGradualVuserChange: false,
        hasActiveVuserRamp: false,
        hasPendingChanges: false,
      },
      controlFeedback: '',
      groupColors: ['#00a3ff'],
    }
    const observerTest = {
      ...buildRunningTest(),
      total_vusers: 5,
      groups: [{ ...buildRunningTest().groups[0], role: 'observer' as const, protocol: 'browser', vusers: 5 }],
    }
    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          {...baseProps}
          test={observerTest}
          vuserTargets={{ Checkout: 5 }}
          onVuserTargetChange={onVuserTargetChange}
        />,
      )
    })

    const observerSlider = container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target"]')
    const observerInput = container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target value"]')
    expect(observerSlider?.max).toBe('5')
    expect(observerInput?.max).toBe('5')
    expect(observerInput).toBeTruthy()
    if (!observerInput) return
    await act(async () => {
      setInputValue(observerInput, '42')
    })
    expect(onVuserTargetChange).toHaveBeenCalledWith('Checkout', 5)

    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          {...baseProps}
          test={buildRunningTest()}
          vuserTargets={{ Checkout: 12 }}
          onVuserTargetChange={onVuserTargetChange}
        />,
      )
    })
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target value"]')?.max).toBe('1000000')
  })

  it('disables live duration adjustment while keeping VUser scaling enabled when stop_at is active', async () => {
    await act(async () => {
      root.render(
        <TestExecutionLiveControls
          showControls
          onToggleControls={vi.fn()}
          test={{ ...buildRunningTest(), stop_at: '2026-05-12T20:30:00Z' }}
          vuserTargets={{ Checkout: 20 }}
          onVuserTargetChange={vi.fn()}
          vuserGroupActions={{ Checkout: 'run' }}
          onVuserGroupActionChange={vi.fn()}
          vuserRampEnabled={false}
          onVuserRampEnabledChange={vi.fn()}
          vuserRampDuration="1m"
          onVuserRampDurationChange={vi.fn()}
          onScaleVUsers={vi.fn()}
          onPauseAllVUsers={vi.fn()}
          durationInput="15m"
          onDurationInputChange={vi.fn()}
          onAdjustDuration={vi.fn()}
          isRunning
          isPaused={false}
          isStopping={false}
          onPause={vi.fn()}
          onResume={vi.fn()}
          onStop={vi.fn()}
          onAbort={vi.fn()}
          liveControlPreview={{
            points: [],
            currentTotal: 12,
            projectedTotal: 20,
            remainingSeconds: 600,
            projectedDurationSeconds: 600,
            vuserTransitionSeconds: 0,
            isGradualVuserChange: false,
            hasActiveVuserRamp: false,
            hasPendingChanges: true,
          }}
          controlFeedback=""
          groupColors={['#00a3ff']}
        />,
      )
    })

    expect(container.textContent).toContain('Stop time override — vacates by')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Checkout VUser target value"]')?.disabled).toBe(false)
    const durationRow = container.querySelector('.duration-control-row')!
    expect(durationRow.querySelector<HTMLInputElement>('input')?.disabled).toBe(true)
    expect(durationRow.querySelector<HTMLButtonElement>('button.btn-primary')?.disabled).toBe(true)
  })

  function toolbarButtonByText(label: string) {
    return Array.from(container.querySelectorAll('.run-actions-inline button')).find(button => button.textContent === label)
  }
})

function setSelectValue(select: HTMLSelectElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('change', { bubbles: true }))
}

function buildRunningTest(): TestSummary {
  return {
    id: 'test-1',
    name: 'Checkout Journey',
    status: 'RUNNING',
    total_vusers: 12,
    duration: '10m',
    created_at: '2026-05-12T20:00:00Z',
    started_at: '2026-05-12T20:00:00Z',
    groups: [
      {
        name: 'Checkout',
        script_id: 'script-1',
        script_name: 'Checkout Script',
        protocol: 'http',
        vusers: 12,
      },
    ],
  }
}
