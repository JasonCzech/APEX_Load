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
  saveTestReportVerdict: vi.fn(),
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
    // A verdict-only save answers with the commentary as stored (an empty title here) and the new verdict.
    api.saveTestReportVerdict.mockReset().mockImplementation(async (_id: string, profile: string, input: { verdict_override: string; verdict_explanation: string }) => {
      const base = stored(profile, '')
      return { ...base, annotations: { ...base.annotations, verdict_override: input.verdict_override, verdict_explanation: input.verdict_explanation, verdict_updated_at: 'verdict-rev-2' } }
    })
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

  it('sends back the generated basis it loaded, then the one its save returned; a verdict-only save keeps it', async () => {
    const readBasis = { title: 'a'.repeat(64), section_comments: { risks: 'b'.repeat(64) } }
    const savedBasis = { section_comments: { risks: 'b'.repeat(64) } }
    api.getTestReportAnnotations.mockImplementationOnce(async (_id: string, profile: string) => ({ ...stored(profile, `${profile} title`), generated_basis: readBasis }))
    api.saveTestReportAnnotations.mockImplementationOnce(async (_id: string, profile: string, input: { title: string }) => ({ ...stored(profile, input.title), generated_basis: savedBasis }))
    await render('executive')
    await act(async () => state.update({ title: 'Executive edits' }))
    await act(async () => { await state.save() })
    expect(api.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({ title: 'Executive edits', generated_basis: readBasis })
    // The assessment alone: sent without commentary; the basis still applies after.
    await act(async () => state.update({ verdict_override: 'Pass' }))
    await act(async () => { await state.save() })
    expect(api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
    await act(async () => state.update({ title: 'Executive edits again' }))
    await act(async () => { await state.save() })
    expect(api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({ title: 'Executive edits again', generated_basis: savedBasis })
  })

  it('sends no generated basis when the server gave none', async () => {
    await render('executive')
    await act(async () => state.update({ title: 'Executive edits' }))
    await act(async () => { await state.save() })
    expect(api.saveTestReportAnnotations.mock.calls[0][2]).not.toHaveProperty('generated_basis')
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

    it('resends after a cleared starter comment was saved: the read seeds it again, the revision is the same', async () => {
      api.getTestReportAnnotations.mockResolvedValueOnce({ ...stored('executive', 'executive title'), annotations: { ...stored('executive', 'executive title').annotations, section_comments: { risks: 'Generated starter' } } })
      await render('executive')
      // The analyst clears the starter comment and saves: the response echoes the cleared comment.
      await act(async () => state.setComment('risks', ''))
      api.saveTestReportAnnotations.mockImplementationOnce(async (_id: string, profile: string, input: { title: string; section_comments: Record<string, string> }) => {
        const base = stored(profile, input.title)
        return { ...base, annotations: { ...base.annotations, section_comments: input.section_comments, updated_at: `${profile}-rev-2` } }
      })
      await act(async () => { await state.save() })
      expect(state.dirty).toBe(false)
      // A reviewer sets the verdict (the row keeps its revision); the analyst edits again.
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      // The read seeds the cleared comment with generated text: not a change of revision.
      const latest = withVerdict('executive', 'executive title', 'executive-rev-2')
      api.getTestReportAnnotations.mockResolvedValueOnce({ ...latest, annotations: { ...latest.annotations, section_comments: { risks: 'Generated starter' } } })
      api.saveTestReportAnnotations.mockImplementationOnce(async (_id: string, profile: string, input: { title: string; verdict_override: string; verdict_explanation: string }) => {
        const base = withVerdict(profile, input.title, `${profile}-rev-3`)
        return { ...base, annotations: { ...base.annotations, verdict_override: input.verdict_override, verdict_explanation: input.verdict_explanation } }
      })
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(true)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(3)
      expect(api.saveTestReportAnnotations.mock.calls[2][2]).toMatchObject({
        title: 'Executive edits',
        section_comments: { risks: '' },
        expected_updated_at: 'executive-rev-2',
        verdict_override: 'Fail',
        verdict_explanation: 'Set by a reviewer',
        expected_verdict_updated_at: 'verdict-rev-2',
      })
      expect(state.value).toMatchObject({ title: 'Executive edits', verdict_override: 'Fail' })
      expect(state.conflict).toBe(false)
      expect(state.dirty).toBe(false)
    })

    it('stays a conflict when this audience\'s revision moved, even with the same commentary', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'executive title', 'executive-rev-2'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(onSaved).toHaveBeenCalledTimes(1)
      expect(onSaved.mock.calls[0][0]).toMatchObject({ updated_at: 'executive-rev-2', verdict_override: 'Fail' })
      expect(state.conflict).toBe(true)
      expect(state.value.title).toBe('Executive edits')
      // Saving again is refused until a reload: nothing is sent.
      await act(async () => { await expect(state.save()).resolves.toBe(false) })
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(state.error).toContain('analyst assessment was changed elsewhere')
    })

    it('stays a commentary conflict when the commentary itself changed elsewhere, and still reports the latest verdict', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'Someone else', 'executive-rev-2'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      // The page learns the verdict the server holds, though nothing was resent.
      expect(onSaved).toHaveBeenCalledTimes(1)
      expect(onSaved.mock.calls[0]).toEqual([expect.objectContaining({ updated_at: 'executive-rev-2', verdict_override: 'Fail' }), 'executive'])
      expect(state.conflict).toBe(true)
      expect(state.value.title).toBe('Executive edits')
    })

    it('keeps the original conflict when reading the latest commentary fails', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockRejectedValueOnce(new Error('network down'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(onSaved).not.toHaveBeenCalled()
      expect(state.conflict).toBe(true)
      expect(state.error).toContain('analyst assessment was changed elsewhere')
      expect(state.value.title).toBe('Executive edits')
    })

    it('does not resend when the audience switches while the latest commentary loads', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      let latestLoaded: () => void = () => undefined
      api.getTestReportAnnotations.mockImplementationOnce(() => new Promise(resolve => { latestLoaded = () => resolve(withVerdict('executive', 'executive title')) }))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await render('engineer')
      expect(state.value.title).toBe('engineer title')
      await act(async () => latestLoaded())
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(state.value.title).toBe('engineer title')
      expect(state.conflict).toBe(false)
      expect(state.error).toBe('')
    })

    it.each([
      ['a commentary conflict', () => new ApiError('report annotations changed since they were loaded', 409, { error: 'report annotations changed since they were loaded' }), 'The commentary was changed elsewhere'],
      ['another verdict conflict', () => verdictConflict('verdict_conflict', STALE), 'analyst assessment was changed elsewhere'],
    ])('resends only once: a resend refused with %s stays refused', async (_label, refusal, message) => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict', STALE))
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'executive title'))
      api.saveTestReportAnnotations.mockRejectedValueOnce(refusal())
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(2)
      expect(state.conflict).toBe(true)
      expect(state.error).toContain(message)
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

    it('treats the sent commentary as saved but not the refused verdict when the reload fails', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', verdict_override: 'Pass' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict_commentary_saved', SAVED_ANYWAY))
      api.getTestReportAnnotations.mockRejectedValueOnce(new Error('network down'))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(state.conflict).toBe(true)
      expect(state.error).toContain('Reload to see the latest assessment')
      // The refused verdict is still an unsaved edit; the saved title is not.
      expect(state.dirty).toBe(true)
      await act(async () => state.update({ verdict_override: '' }))
      expect(state.dirty).toBe(false)
      await act(async () => state.update({ verdict_override: 'Pass' }))
      // Preview, export or closing the builder does not pass as settled, and
      // nothing is resent against the revision the saved commentary replaced.
      let settled!: Promise<boolean>
      await act(async () => { settled = state.settle() })
      await expect(settled).resolves.toBe(false)
      await act(async () => { await expect(state.save()).resolves.toBe(false) })
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(state.error).toContain('Reload to see the latest assessment')
      // A reload clears the conflict and loads the server's verdict.
      api.getTestReportAnnotations.mockResolvedValueOnce(withVerdict('executive', 'Executive edits', 'executive-rev-2'))
      await act(async () => { await state.reload() })
      expect(state.conflict).toBe(false)
      expect(state.dirty).toBe(false)
      expect(state.value).toMatchObject({ title: 'Executive edits', verdict_override: 'Fail' })
    })

    it('holds the conflict while a reload is in flight, so a save in that window sends nothing', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', verdict_override: 'Pass' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(verdictConflict('verdict_conflict_commentary_saved', SAVED_ANYWAY))
      api.getTestReportAnnotations.mockRejectedValueOnce(new Error('network down'))
      await act(async () => { await state.save() })
      await tick()
      expect(state.conflict).toBe(true)
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)

      let resolveReload!: (value: ReturnType<typeof withVerdict>) => void
      api.getTestReportAnnotations.mockImplementationOnce(() => new Promise(resolve => { resolveReload = resolve }))
      let reloading!: Promise<void>
      await act(async () => { reloading = state.reload() })
      // The latest revision has not loaded: the save is refused, not sent
      // against the revision the saved commentary replaced.
      expect(state.conflict).toBe(true)
      await act(async () => { await expect(state.save()).resolves.toBe(false) })
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(1)

      await act(async () => {
        resolveReload(withVerdict('executive', 'Executive edits', 'executive-rev-2'))
        await reloading
      })
      expect(state.conflict).toBe(false)
      await act(async () => state.update({ title: 'Executive edits, again' }))
      await act(async () => { await expect(state.save()).resolves.toBe(true) })
      expect(api.saveTestReportAnnotations).toHaveBeenCalledTimes(2)
      expect(api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({ expected_updated_at: 'executive-rev-2' })
    })
  })

  describe('a save that changes only the assessment', () => {
    it('sends the verdict alone and keeps the commentary as loaded', async () => {
      await render('executive')
      await act(async () => state.update({ verdict_override: 'Pass', verdict_explanation: ' Signed off. ' }))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(true)
      expect(api.saveTestReportAnnotations).not.toHaveBeenCalled()
      expect(api.saveTestReportVerdict).toHaveBeenCalledWith('run-1', 'executive', { verdict_override: 'Pass', verdict_explanation: 'Signed off.', expected_verdict_updated_at: 'verdict-rev-1' })
      expect(state.value).toMatchObject({ title: 'executive title', verdict_override: 'Pass', verdict_explanation: 'Signed off.' })
      expect(onSaved.mock.calls[0][0]).toMatchObject({ title: 'executive title', updated_at: 'executive-rev-1', verdict_updated_at: 'verdict-rev-2' })
      expect(state.dirty).toBe(false)
      expect(state.status).toBe('Analyst assessment saved.')

      // The next commentary save expects the verdict revision just saved and the commentary revision loaded.
      await act(async () => state.update({ title: 'Executive edits' }))
      await act(async () => { await state.save() })
      expect(api.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({ title: 'Executive edits', verdict_override: 'Pass', expected_updated_at: 'executive-rev-1', expected_verdict_updated_at: 'verdict-rev-2' })
    })

    it('sends the combined save when the commentary changed too', async () => {
      await render('executive')
      await act(async () => state.update({ title: 'Executive edits', verdict_override: 'Fail' }))
      await act(async () => { await state.save() })
      expect(api.saveTestReportVerdict).not.toHaveBeenCalled()
      expect(api.saveTestReportAnnotations.mock.calls[0][2]).toMatchObject({ title: 'Executive edits', verdict_override: 'Fail' })
    })

    it('reports a verdict changed elsewhere as a conflict, keeping the edit', async () => {
      await render('executive')
      await act(async () => state.update({ verdict_override: 'Fail' }))
      const message = 'the analyst verdict was changed from another report audience since it was loaded; reload the latest revision before saving'
      api.saveTestReportVerdict.mockRejectedValueOnce(new ApiError(message, 409, { error: message, code: 'verdict_conflict' }))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(api.saveTestReportVerdict).toHaveBeenCalledTimes(1)
      expect(api.getTestReportAnnotations).toHaveBeenCalledTimes(1)
      expect(state.conflict).toBe(true)
      expect(state.error).toContain('analyst assessment was changed elsewhere')
      expect(state.value.verdict_override).toBe('Fail')
    })

    it('says the assessment, not the commentary, was not saved when the save fails', async () => {
      await render('executive')
      await act(async () => state.update({ verdict_override: 'Fail' }))
      api.saveTestReportVerdict.mockRejectedValueOnce(new ApiError('sign-off requires the release approver role.', 403, { error: 'sign-off requires the release approver role.' }))
      let result!: Promise<boolean>
      await act(async () => { result = state.save() })
      await tick()
      await expect(result).resolves.toBe(false)
      expect(state.error).toBe('The analyst assessment was not saved: sign-off requires the release approver role.')
      expect(state.conflict).toBe(false)
      expect(state.value.verdict_override).toBe('Fail')

      // A commentary save that fails still says the commentary.
      await act(async () => state.update({ title: 'Executive edits' }))
      api.saveTestReportAnnotations.mockRejectedValueOnce(new ApiError('server unavailable', 500, { error: 'server unavailable' }))
      await act(async () => { await state.save() })
      expect(state.error).toBe('The commentary was not saved: server unavailable.')
    })
  })

  it('reloads only after a save in flight lands, so the reload shows the revision that save wrote', async () => {
    let finish: () => void = () => undefined
    api.saveTestReportAnnotations.mockImplementationOnce((_id: string, profile: string, input: { title: string }) => new Promise(resolve => {
      finish = () => resolve({ ...stored(profile, input.title), annotations: { ...stored(profile, input.title).annotations, updated_at: `${profile}-rev-2` } })
    }))
    await render('executive')
    await act(async () => state.update({ title: 'Executive edits' }))
    let saving!: Promise<boolean>
    await act(async () => { saving = state.save() })
    let reloading!: Promise<void>
    await act(async () => { reloading = state.reload() })
    // Not read while the save is in flight: that read could predate the save's write.
    expect(api.getTestReportAnnotations).toHaveBeenCalledTimes(1)
    api.getTestReportAnnotations.mockResolvedValueOnce({ ...stored('executive', 'Executive edits'), annotations: { ...stored('executive', 'Executive edits').annotations, updated_at: 'executive-rev-2' } })
    await act(async () => {
      finish()
      await saving
      await reloading
    })
    expect(api.getTestReportAnnotations).toHaveBeenCalledTimes(2)
    expect(state.conflict).toBe(false)
    await act(async () => state.update({ title: 'Executive edits, again' }))
    await act(async () => { await expect(state.save()).resolves.toBe(true) })
    expect(api.saveTestReportAnnotations.mock.calls[1][2]).toMatchObject({ expected_updated_at: 'executive-rev-2' })
  })
})
