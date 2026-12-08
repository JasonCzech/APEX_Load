// @vitest-environment jsdom

import { act, useLayoutEffect } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DraftBaseProfile } from '../blocks/draftStore'
import { useReportCommentary, type ReportCommentaryState } from './useReportCommentary'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const stored = (profile: string, title: string) => ({
  sections: [],
  annotations: {
    test_id: 'run-1',
    profile,
    title,
    prepared_by: '',
    executive_narrative: '',
    section_comments: {},
    verdict_override: '',
    verdict_explanation: '',
    findings: [],
    updated_at: `${profile}-rev-1`,
    verdict_updated_at: 'verdict-rev-1',
  },
})

const api = vi.hoisted(() => ({
  getTestReportAnnotations: vi.fn(),
  saveTestReportAnnotations: vi.fn(),
  listTestNotes: vi.fn(),
}))
vi.mock('../../../hooks/useApi', () => ({ useApi: () => api }))

const tick = async () => { await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) }) }

describe('useReportCommentary', () => {
  let container: HTMLDivElement
  let root: Root
  let state: ReportCommentaryState
  const onSwitchSave = vi.fn<(result: Promise<boolean>) => void>()

  /** Holds the hook's state; with `saveOnSwitch`, saves in the same commit as an audience switch (before the hook's effects run). */
  function Harness({ profile, saveOnSwitch = false }: { profile: DraftBaseProfile; saveOnSwitch?: boolean }) {
    state = useReportCommentary({ testId: 'run-1', profile, canSave: true })
    const save = state.save
    useLayoutEffect(() => {
      if (saveOnSwitch) onSwitchSave(save())
    }, [profile, save, saveOnSwitch])
    return null
  }
  const render = async (profile: DraftBaseProfile, saveOnSwitch = false) => {
    await act(async () => root.render(<Harness profile={profile} saveOnSwitch={saveOnSwitch} />))
    await tick()
  }

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    api.getTestReportAnnotations.mockReset().mockImplementation(async (_id: string, profile: string) => stored(profile, `${profile} title`))
    api.saveTestReportAnnotations.mockReset().mockImplementation(async (_id: string, profile: string, input: { title: string }) => ({ ...stored(profile, input.title), sections: undefined }))
    api.listTestNotes.mockReset().mockResolvedValue({ notes: [] })
    onSwitchSave.mockReset()
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('never saves one audience\'s commentary as another\'s in the render that switches them', async () => {
    await render('executive')
    expect(state.loaded).toBe(true)
    await act(async () => state.update({ title: 'Executive edits' }))
    // The switch's first commit still holds the Executive commentary: a save there is refused.
    await render('engineer', true)
    expect(onSwitchSave).toHaveBeenCalled()
    await expect(onSwitchSave.mock.calls[0][0]).resolves.toBe(false)
    expect(api.saveTestReportAnnotations).not.toHaveBeenCalled()
    expect(state.value.title).toBe('engineer title')
  })

  it('waits for another audience\'s save in flight, then sends this audience\'s edits', async () => {
    let finish: () => void = () => undefined
    api.saveTestReportAnnotations.mockImplementationOnce((_id: string, profile: string, input: { title: string }) => new Promise(resolve => { finish = () => resolve(stored(profile, input.title)) }))
    await render('executive')
    await act(async () => state.update({ title: 'Executive edits' }))
    let first!: Promise<boolean>
    await act(async () => { first = state.save() })
    await render('engineer')
    expect(state.value.title).toBe('engineer title')
    await act(async () => state.update({ title: 'Engineer edits' }))
    let second!: Promise<boolean>
    await act(async () => { second = state.save() })
    // Not joined to the Executive save: it is held until that one lands.
    expect(second).not.toBe(first)
    expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    await act(async () => finish())
    await tick()
    await expect(first).resolves.toBe(true)
    await expect(second).resolves.toBe(true)
    expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(2)
    expect(api.saveTestReportAnnotations.mock.calls[1].slice(0, 2)).toEqual(['run-1', 'engineer'])
    expect(api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({ title: 'Engineer edits', expected_updated_at: 'engineer-rev-1' })
    expect(state.dirty).toBe(false)
  })

  it('says so when a save held behind another audience\'s runs before this audience has loaded', async () => {
    let finish: () => void = () => undefined
    api.saveTestReportAnnotations.mockImplementationOnce((_id: string, profile: string, input: { title: string }) => new Promise(resolve => { finish = () => resolve(stored(profile, input.title)) }))
    let engineerLoaded: () => void = () => undefined
    await render('executive')
    api.getTestReportAnnotations.mockImplementationOnce((_id: string, profile: string) => new Promise(resolve => { engineerLoaded = () => resolve(stored(profile, `${profile} title`)) }))
    await act(async () => state.update({ title: 'Executive edits' }))
    let first!: Promise<boolean>
    await act(async () => { first = state.save() })
    await render('engineer')
    expect(state.loaded).toBe(false)
    let second!: Promise<boolean>
    await act(async () => { second = state.save() })
    await act(async () => finish())
    await tick()
    await expect(first).resolves.toBe(true)
    await expect(second).resolves.toBe(false)
    expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
    expect(state.error).toContain('has not loaded yet')
    await act(async () => engineerLoaded())
    await tick()
    expect(state.value.title).toBe('engineer title')
    // The refusal is cleared once the audience has loaded.
    expect(state.error).toBe('')
  })
})
