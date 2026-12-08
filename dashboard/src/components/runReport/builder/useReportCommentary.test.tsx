// @vitest-environment jsdom

import { act, useLayoutEffect } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../../../hooks/apiClient'
import type { ReportAnnotations } from '../../../types'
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
  const onSaved = vi.fn<(annotations: ReportAnnotations, profile: DraftBaseProfile) => void>()

  /** Holds the hook's state; with `saveOnSwitch`, saves in the same commit as an audience switch (before the hook's effects run). */
  function Harness({ profile, saveOnSwitch = false }: { profile: DraftBaseProfile; saveOnSwitch?: boolean }) {
    state = useReportCommentary({ testId: 'run-1', profile, canSave: true, onSaved })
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
    onSaved.mockReset()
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

  describe('a verdict set elsewhere while the builder is open', () => {
    const verdictConflict = (code: string, message: string) => new ApiError(message, 409, { error: message, code })
    const STALE = 'the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving'
    const SAVED_ANYWAY = 'report commentary was saved, but the analyst verdict changed from another report audience at the same time; reload and set the verdict again'
    const withVerdict = (profile: string, title: string, updatedAt = `${profile}-rev-1`) => {
      const base = stored(profile, title)
      return { ...base, annotations: { ...base.annotations, updated_at: updatedAt, verdict_override: 'Fail', verdict_explanation: 'Set by a reviewer', verdict_updated_at: 'verdict-rev-2' } }
    }

    it('resends commentary edits once against the latest verdict when this save did not touch the verdict', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', executive_narrative: 'My narrative' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'executive title'))
      api.saveTestReportAnnotations.mockImplementationOnce(async (_id: string, profile: string, input: { title: string; executive_narrative: string; verdict_override: string; verdict_explanation: string }) => {
        const base = withVerdict(profile, input.title, `${profile}-rev-2`)
        return { ...base, annotations: { ...base.annotations, executive_narrative: input.executive_narrative, verdict_override: input.verdict_override, verdict_explanation: input.verdict_explanation } }
      })
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(true)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(2)
      expect(api.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({ verdict_override: '', expected_verdict_updated_at: 'verdict-rev-1' })
      expect(api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({
        title: 'Executive edits',
        executive_narrative: 'My narrative',
        expected_updated_at: 'executive-rev-1',
        verdict_override: 'Fail',
        verdict_explanation: 'Set by a reviewer',
        expected_verdict_updated_at: 'verdict-rev-2',
      })
      expect(onSaved).toHaveBeenCalledTimes(1)
      expect(onSaved.mock.calls[0][0]).toMatchObject({ updated_at: 'executive-rev-2', verdict_override: 'Fail' })
      expect(state.value).toMatchObject({ title: 'Executive edits', executive_narrative: 'My narrative', verdict_override: 'Fail' })
      expect(state.conflict).toBe(false)
      expect(state.error).toBe('')
      expect(state.status).toContain('Commentary saved')
      expect(state.dirty).toBe(false)
    })

    it('keeps the conflict when the user edited the verdict', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', verdict_override: 'Pass' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(onSaved).not.toHaveBeenCalled()
      expect(state.conflict).toBe(true)
      expect(state.error).toContain('analyst assessment was changed elsewhere')
      expect(state.value).toMatchObject({ title: 'Executive edits', verdict_override: 'Pass' })
    })

    it('stays a commentary conflict when the commentary revision changed too', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'Someone else', 'executive-rev-2'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(onSaved).not.toHaveBeenCalled()
      expect(state.conflict).toBe(true)
      expect(state.value.title).toBe('Executive edits')
    })

    it('says the commentary was saved and reloads when only the verdict was refused', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', verdict_override: 'Pass' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict_commentary_saved', SAVED_ANYWAY))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'Executive edits', 'executive-rev-2'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(onSaved).toHaveBeenCalledTimes(1)
      expect(onSaved.mock.calls[0][0]).toMatchObject({ updated_at: 'executive-rev-2', verdict_override: 'Fail' })
      expect(state.conflict).toBe(false)
      expect(state.error).toContain('The commentary was saved')
      expect(state.error).not.toContain('your edits here are replaced')
      expect(state.value).toMatchObject({ title: 'Executive edits', verdict_override: 'Fail' })
      expect(state.dirty).toBe(false)
    })
  })
})
