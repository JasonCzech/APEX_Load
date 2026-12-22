import { describe, expect, it } from 'vitest'

import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import { isNoReusableCorrelationNote } from './importIssueWorkspaceModel'
import {
  activeSelectedSecretBindingCount,
  applyRecordingBaseScriptName,
  buildSecretBindingSignature,
  formatStepThinkTime,
  isDraftAttestationRejectedError,
  isPreClaimValidationError,
  normalizeRecordingCorrelations,
  recordedScriptSteps,
  sentenceCaseNote,
} from './recordingReviewModel'

const step = (overrides: Partial<ScriptActionDefinition>): ScriptActionDefinition => ({
  name: 'GET /',
  type: 'http',
  method: 'GET',
  target: '/',
  ...overrides,
})

describe('recordedScriptSteps', () => {
  it('numbers every leaf step across phases and opens containers', () => {
    const script = {
      name: 'Recorded',
      version: '1.0.0',
      protocol: 'http',
      config: {},
      init: [step({ name: 'Login', method: 'post', target: '/login' })],
      actions: [
        {
          name: 'Maybe',
          type: 'control_if',
          target: '',
          control: { steps: [step({ name: 'Then' })], else: [step({ name: 'Else' })] },
        } as ScriptActionDefinition,
      ],
      teardown: [step({ name: 'Logout' })],
    } as unknown as ScriptDefinition
    expect(recordedScriptSteps(script).map(row => [row.index, row.name, row.method])).toEqual([
      [1, 'Login', 'POST'],
      [2, 'Then', 'GET'],
      [3, 'Else', 'GET'],
      [4, 'Logout', 'GET'],
    ])
    expect(recordedScriptSteps(null)).toEqual([])
  })

  it('keeps ws_on_message as a single registration step instead of flattening callbacks', () => {
    const script = {
      name: 'WS Recorded',
      version: '1.0.0',
      protocol: 'websocket',
      config: {},
      actions: [
        {
          name: 'On chat message',
          type: 'ws_on_message',
          target: '',
          control: { steps: [{ name: 'Reply', type: 'ws_send', target: 'hi' }] },
        } as ScriptActionDefinition,
      ],
    } as unknown as ScriptDefinition
    expect(recordedScriptSteps(script).map(row => [row.index, row.name, row.method])).toEqual([
      [1, 'On chat message', 'WS_ON_MESSAGE'],
    ])
  })
})

describe('formatStepThinkTime', () => {
  it('words a step pause and leaves the script default blank', () => {
    expect(formatStepThinkTime(step({ think_time: { type: 'fixed', mean_ms: 850 } }))).toBe('850 ms before')
    expect(formatStepThinkTime(step({ think_time: { type: 'fixed', mean_ms: 2500 }, think_time_after: true }))).toBe('2.5 s after')
    expect(formatStepThinkTime(step({ think_time: { type: 'fixed', mean_ms: 900, ignore: true } }))).toBe('')
    expect(formatStepThinkTime(step({ think_time: { type: 'fixed', mean_ms: 0 } }))).toBe('')
    expect(formatStepThinkTime(step({}))).toBe('')
  })
})

describe('conversion notes', () => {
  it('tells the no-correlation note from warnings and capitalizes plain notes only', () => {
    expect(isNoReusableCorrelationNote('no reusable correlation values were detected across the provided samples')).toBe(true)
    expect(isNoReusableCorrelationNote('body was truncated')).toBe(false)
    expect(sentenceCaseNote(' body was truncated')).toBe('Body was truncated')
    expect(sentenceCaseNote('aura.token was not found')).toBe('aura.token was not found')
    expect(sentenceCaseNote('http://shop.example/cart returned 500')).toBe('http://shop.example/cart returned 500')
    expect(sentenceCaseNote('')).toBe('')
  })
})

describe('applyRecordingBaseScriptName', () => {
  it('renames a single HTTP proxy script originally ending with (HTTP) without appending a duplicate (HTTP) suffix', () => {
    const singleHttp: ScriptDefinition[] = [{
      name: 'Login (HTTP)',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [],
    }]
    const renamed = applyRecordingBaseScriptName(singleHttp, 'Login Flow', 'Login (HTTP)', 'Recorded Script')
    expect(renamed.map(s => s.name)).toEqual(['Login Flow'])
  })

  it('preserves transaction suffixes and companion (HTTP) suffixes when base names contain em-dashes', () => {
    const multi: ScriptDefinition[] = [
      { name: 'Checkout — Sign in', version: '1.0.0', protocol: 'browser', config: { base_url: '' }, actions: [] },
      { name: 'Checkout — Place order', version: '1.0.0', protocol: 'browser', config: { base_url: '' }, actions: [] },
      { name: 'Checkout (HTTP)', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [] },
    ]
    const renamedOnce = applyRecordingBaseScriptName(multi, 'Team A — Checkout', 'Checkout')
    expect(renamedOnce.map(s => s.name)).toEqual([
      'Team A — Checkout — Sign in',
      'Team A — Checkout — Place order',
      'Team A — Checkout (HTTP)',
    ])

    // Re-applying with the updated previousBaseName is a clean no-op, and renaming again replaces the full em-dash base cleanly.
    const sameAgain = applyRecordingBaseScriptName(renamedOnce, 'Team A — Checkout', 'Team A — Checkout')
    expect(sameAgain.map(s => s.name)).toEqual([
      'Team A — Checkout — Sign in',
      'Team A — Checkout — Place order',
      'Team A — Checkout (HTTP)',
    ])

    const renamedTwice = applyRecordingBaseScriptName(renamedOnce, 'Team B — Checkout', 'Team A — Checkout')
    expect(renamedTwice.map(s => s.name)).toEqual([
      'Team B — Checkout — Sign in',
      'Team B — Checkout — Place order',
      'Team B — Checkout (HTTP)',
    ])
  })
})

describe('buildSecretBindingSignature', () => {
  it('returns an identical signature across background store-probe transitions and key ordering', () => {
    expect(buildSecretBindingSignature([], { valid: true, selectedBindingCount: 0 }, {}, 0)).toBe('none')
    expect(buildSecretBindingSignature(undefined, { valid: true, selectedBindingCount: 1 }, { 'req-a': { usesProjectSecret: true, secretName: 'TOKEN_A' } }, 0)).toBe('none')

    const reqs = [{ id: 'req-a' }, { id: 'req-b' }]
    const beforeProbe = buildSecretBindingSignature(
      reqs,
      { valid: true, configureLaterCount: 2, selectedBindingCount: 2 } as { valid: boolean; selectedBindingCount: number },
      {
        'req-b': { usesProjectSecret: true, readyForExecution: false, secretName: 'TOKEN_B', guidance: 'Configure before running' } as { usesProjectSecret: boolean; secretName: string },
        'req-a': { usesProjectSecret: true, readyForExecution: false, secretName: 'TOKEN_A', guidance: 'Configure before running' } as { usesProjectSecret: boolean; secretName: string },
      },
      0,
    )
    const afterProbe = buildSecretBindingSignature(
      reqs,
      { valid: true, configureLaterCount: 0, selectedBindingCount: 2 } as { valid: boolean; selectedBindingCount: number },
      {
        'req-a': { usesProjectSecret: true, readyForExecution: true, secretName: 'TOKEN_A', guidance: 'Configured in Project Secrets' } as { usesProjectSecret: boolean; secretName: string },
        'req-b': { usesProjectSecret: true, readyForExecution: true, secretName: 'TOKEN_B', guidance: 'Configured in Project Secrets' } as { usesProjectSecret: boolean; secretName: string },
      },
      0,
    )
    expect(afterProbe).toBe(beforeProbe)
  })

  it('produces an identical signature before and after child re-render when applySecretBindings removes bound requirements (mixed [req-a, req-b] -> [req-b])', () => {
    const remainingReqs = [{ id: 'req-b' }]
    // Attempt 1 (pre-render): SecretBindingReview has not yet re-rendered with remainingReqs, so prepared still has selectedBindingCount: 1 and destState still contains resolved req-a.
    const preRenderAttempt1 = buildSecretBindingSignature(
      remainingReqs,
      { valid: true, selectedBindingCount: 1 },
      {
        'req-a': { usesProjectSecret: true, secretName: 'TOKEN_A' },
        'req-b': { usesProjectSecret: false, secretName: '' },
      },
      0,
    )
    // Attempt 2 (post-render): SecretBindingReview has re-rendered with remainingReqs, updating prepared.selectedBindingCount to 0 and destState to only req-b.
    const postRenderAttempt2 = buildSecretBindingSignature(
      remainingReqs,
      { valid: true, selectedBindingCount: 0 },
      {
        'req-b': { usesProjectSecret: false, secretName: '' },
      },
      0,
    )
    expect(preRenderAttempt1).toBe(postRenderAttempt2)
    expect(activeSelectedSecretBindingCount(
      remainingReqs,
      { selectedBindingCount: 1 },
      {
        'req-a': { usesProjectSecret: true },
        'req-b': { usesProjectSecret: false },
      },
      1,
    )).toBe(0)
  })

  it('produces a distinct signature whenever user-controlled secret binding state changes', () => {
    const reqs = [{ id: 'req-1' }]
    const base = buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 1 },
      { 'req-1': { usesProjectSecret: true, secretName: 'TOKEN_A' } },
      0,
    )
    expect(buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 1 },
      { 'req-1': { usesProjectSecret: true, secretName: 'TOKEN_B' } },
      0,
    )).not.toBe(base)
    expect(buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 0 },
      { 'req-1': { usesProjectSecret: false, secretName: '' } },
      0,
    )).not.toBe(base)
    expect(buildSecretBindingSignature(
      reqs,
      { valid: false, selectedBindingCount: 1 },
      { 'req-1': { usesProjectSecret: true, secretName: 'TOKEN_A' } },
      0,
    )).not.toBe(base)
    expect(buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 1 },
      { 'req-1': { usesProjectSecret: true, secretName: 'TOKEN_A' } },
      1,
    )).not.toBe(base)
    // Fallback when destState has not populated any active IDs yet:
    expect(buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 1 },
      {},
      0,
    )).not.toBe(buildSecretBindingSignature(
      reqs,
      { valid: true, selectedBindingCount: 0 },
      {},
      0,
    ))
  })
})

describe('batch error classification helpers', () => {
  it('identifies 409 draft attestation rejections by code or server message', () => {
    expect(isDraftAttestationRejectedError(
      Object.assign(new Error('conflict'), { status: 409, code: 'import_draft_attestation_invalid' }),
    )).toBe(true)
    expect(isDraftAttestationRejectedError(
      Object.assign(new Error('imported script 1 draft is invalid or expired; run the conversion again'), { status: 409 }),
    )).toBe(true)
    expect(isDraftAttestationRejectedError(
      Object.assign(new Error('imported script 2 is missing its server capability; run the conversion again'), { status: 409 }),
    )).toBe(true)
    // Other 409 conflicts (e.g. in-flight operation_id or unrelated conflict) must NOT be classified as attestation rejection
    expect(isDraftAttestationRejectedError(
      Object.assign(new Error('operation_id is already in progress'), { status: 409, code: 'operation_in_progress' }),
    )).toBe(false)
    expect(isDraftAttestationRejectedError(
      Object.assign(new Error('imported script 1 draft is invalid or expired; run the conversion again'), { status: 500 }),
    )).toBe(false)
    expect(isDraftAttestationRejectedError(null)).toBe(false)
  })

  it('identifies pre-claim validation errors (400, 403, 404, 422) and excludes 409/5xx/network errors', () => {
    for (const status of [400, 403, 404, 422]) {
      expect(isPreClaimValidationError(Object.assign(new Error('validation failed'), { status }))).toBe(true)
    }
    for (const status of [409, 429, 500, 502, 503, 504]) {
      expect(isPreClaimValidationError(Object.assign(new Error('transient or conflict'), { status }))).toBe(false)
    }
    expect(isPreClaimValidationError(new Error('network reset'))).toBe(false)
    expect(isPreClaimValidationError(undefined)).toBe(false)
  })
})

describe('normalizeRecordingCorrelations', () => {
  it('handles omitted, null, and step-indexed correlation fields safely', () => {
    expect(normalizeRecordingCorrelations(null)).toEqual([])
    expect(normalizeRecordingCorrelations([
      null,
      { name: '' },
      { name: 'auraToken', found_in_seq: 1, review_action: 'manual_review_required' },
      { name: 'stepToken', source: 'header', extract_type: 'json', found_in_step: 3, used_in_steps: [4, 'bad', 5], pre_applied: true, sample_value: 'abc' },
      { name: 'nullSeqs', used_in_seqs: null, reasons: ['matched', ''] },
    ])).toEqual([
      {
        name: 'auraToken',
        extractType: undefined,
        source: undefined,
        foundInSeq: 1,
        usedInSeqs: [],
        confidence: undefined,
        ruleId: undefined,
        reasons: [],
        sampleValue: undefined,
        preApplied: false,
        reviewAction: 'manual_review_required',
      },
      {
        name: 'stepToken',
        extractType: 'json',
        source: 'header',
        foundInSeq: 3,
        usedInSeqs: [4, 5],
        confidence: undefined,
        ruleId: undefined,
        reasons: [],
        sampleValue: 'abc',
        preApplied: true,
        reviewAction: undefined,
      },
      {
        name: 'nullSeqs',
        extractType: undefined,
        source: undefined,
        foundInSeq: undefined,
        usedInSeqs: [],
        confidence: undefined,
        ruleId: undefined,
        reasons: ['matched'],
        sampleValue: undefined,
        preApplied: false,
        reviewAction: undefined,
      },
    ])
  })
})
