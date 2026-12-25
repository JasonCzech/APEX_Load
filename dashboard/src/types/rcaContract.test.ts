import { describe, expectTypeOf, it } from 'vitest'

import type { IsUntypedJsonObject, RequiredKeysOf } from './contractGuards'
import type { JsonRequestBody, JsonSuccessResponseBody } from './generated/openapi'
import type {
  RcaAcceptCauseRequest, RcaAcceptedCause, RcaAnalysisResponse, RcaAnalystVerdict, RcaCritique, RcaHistory, RcaHypothesisCharts,
  RcaRevisionDiff, RcaVerdictRequest, RcaWindowLinks,
} from './rca'

// types/rca.ts is written by hand, and so is every fixture made of it. These
// compare it, record by record, with what the controller's own types publish. A
// field that the dashboard does not read is no fault.

type Item<T> = NonNullable<T> extends readonly (infer E)[] ? NonNullable<E> : NonNullable<T>
type Depth = [never, 0, 1, 2, 3, 4, 5, 6, 7]

/** Paths of fields that `Hand` declares and the controller does not send. */
type Unsent<Hand, Wire, D extends number = 8> = [D] extends [never] ? never
  : Item<Hand> extends object
    ? string extends keyof Item<Hand> ? never
      : { [K in keyof Item<Hand> & string]: K extends keyof Item<Wire>
        ? Unsent<Item<Hand>[K], Item<Wire>[K], Depth[D]> extends infer P extends string ? `${K}.${P}` : never
        : K }[keyof Item<Hand> & string]
    : never

/** Paths of fields that `Hand` always has and the controller may leave out. */
type Presumed<Hand, Wire, D extends number = 8> = [D] extends [never] ? never
  : Item<Hand> extends object
    ? string extends keyof Item<Hand> ? never
      : { [K in keyof Item<Hand> & keyof Item<Wire> & string]:
        | (K extends RequiredKeysOf<Item<Hand>> ? K extends RequiredKeysOf<Item<Wire>> ? never : K : never)
        | (Presumed<Item<Hand>[K], Item<Wire>[K], Depth[D]> extends infer P extends string ? `${K}.${P}` : never)
      }[keyof Item<Hand> & keyof Item<Wire> & string]
    : never

type Analysis = JsonSuccessResponseBody<'handleGetRCAAssessmentV2', '200'>
type History = JsonSuccessResponseBody<'handleGetRCAHistory', '200'>
type Diff = JsonSuccessResponseBody<'handleGetRCARevisionDiff', '200'>
type Charts = JsonSuccessResponseBody<'handleGetRCACharts', '200'>
type Links = JsonSuccessResponseBody<'handleGetRCAWindowLinks', '200'>
type Critique = JsonSuccessResponseBody<'handleCreateRCACritique', '201'>
type Verdict = JsonSuccessResponseBody<'handleCreateRCAVerdict', '201'>
type Accepted = JsonSuccessResponseBody<'handleAcceptRCACause', '200'>
type VerdictBody = JsonRequestBody<'handleCreateRCAVerdict'>
type AcceptBody = JsonRequestBody<'handleAcceptRCACause'>

describe('the dashboard root-cause types', () => {
  it('are compared with typed records', () => {
    expectTypeOf<IsUntypedJsonObject<Analysis>>().toEqualTypeOf<false>()
    expectTypeOf<IsUntypedJsonObject<NonNullable<NonNullable<Analysis['assessment']>['hypotheses']>[number]>>().toEqualTypeOf<false>()
    expectTypeOf<Unsent<{ a: { b: string }[] }, { a: { c: string }[] }>>().toEqualTypeOf<'a.b'>()
    expectTypeOf<Presumed<{ a: { b: string }[] }, { a: { b?: string }[] | null }>>().toEqualTypeOf<'a.b'>()
  })

  it('declare no field that the controller does not send', () => {
    // normalizeRcaResponse puts the response's titles there.
    expectTypeOf<Unsent<RcaAnalysisResponse, Analysis>>().toEqualTypeOf<'assessment.series_titles'>()
    expectTypeOf<Unsent<RcaHistory, History>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaRevisionDiff, Diff>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaHypothesisCharts, Charts>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaWindowLinks, Links>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaCritique, Critique>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaAnalystVerdict, Verdict>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaAcceptedCause, Accepted>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaVerdictRequest, VerdictBody>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaAcceptCauseRequest, AcceptBody>>().toEqualTypeOf<never>()
  })

  it('do not count on a field that the controller may leave out', () => {
    // normalizeRcaAssessment makes these lists present.
    expectTypeOf<Presumed<RcaAnalysisResponse, Analysis>>()
      .toEqualTypeOf<'assessment.browser_selection.reasons' | 'assessment.browser_selection.rejected'>()
    expectTypeOf<Presumed<RcaHistory, History>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<RcaRevisionDiff, Diff>>().toEqualTypeOf<never>()
    // A stored chart has no titles; every response has.
    expectTypeOf<Presumed<RcaHypothesisCharts, Charts>>().toEqualTypeOf<'charts.series.title' | 'charts.series.role_title'>()
    expectTypeOf<Presumed<RcaWindowLinks, Links>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<RcaCritique, Critique>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<RcaAnalystVerdict, Verdict>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<RcaAcceptedCause, Accepted>>().toEqualTypeOf<never>()
  })
})
