import { describe, expectTypeOf, it } from 'vitest'

import type { IsUntypedJsonObject, RequiredKeysOf } from './contractGuards'
import type { JsonRequestBody, JsonSuccessResponseBody } from './generated/openapi'
import type {
  RcaAcceptCauseRequest, RcaAcceptedCause, RcaAnalysisResponse, RcaAnalystVerdict, RcaCritique, RcaHistory, RcaHypothesisCharts,
  RcaMappingCandidates, RcaMappingDecision, RcaMetricKindDecision, ReportRootCauseSummary, RcaRevisionDiff, RcaVerdictRequest, RcaWindowLinks,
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

type IsList<T> = NonNullable<T> extends readonly unknown[] ? true : false
/** Whether a value of one side can be one of the other: a scalar of the same kind, or an enum's value that the other has. */
type Alike<Hand, Wire> = [Hand] extends [Wire] ? string extends Wire ? true : number extends Wire ? true : [Wire] extends [Hand] ? true : false : false

/** Paths of fields that both have and that are not of one type: a list, a record, text, a number, a yes or no, or an enum of other values. */
type Mistyped<Hand, Wire, D extends number = 8> = [D] extends [never] ? never
  : { [K in keyof Item<Hand> & keyof Item<Wire> & string]:
    unknown extends Item<Wire>[K] ? never
      : IsList<Item<Hand>[K]> extends IsList<Item<Wire>[K]>
        ? Item<Item<Hand>[K]> extends object
          ? Item<Item<Wire>[K]> extends object
            ? string extends keyof Item<Item<Hand>[K]> ? never
              : Mistyped<Item<Hand>[K], Item<Wire>[K], Depth[D]> extends infer P extends string ? `${K}.${P}` : never
            : K
          : Alike<Item<Item<Hand>[K]>, Item<Item<Wire>[K]>> extends true ? never : K
        : K
  }[keyof Item<Hand> & keyof Item<Wire> & string]

type Analysis = JsonSuccessResponseBody<'handleGetRCAAssessmentV2', '200'>
type History = JsonSuccessResponseBody<'handleGetRCAHistory', '200'>
type Diff = JsonSuccessResponseBody<'handleGetRCARevisionDiff', '200'>
type Charts = JsonSuccessResponseBody<'handleGetRCACharts', '200'>
type Links = JsonSuccessResponseBody<'handleGetRCAWindowLinks', '200'>
type Critique = JsonSuccessResponseBody<'handleCreateRCACritique', '201'>
type Verdict = JsonSuccessResponseBody<'handleCreateRCAVerdict', '201'>
type Accepted = JsonSuccessResponseBody<'handleAcceptRCACause', '200'>
type Candidates = JsonSuccessResponseBody<'handleRCAMappingCandidates', '200'>
type Summary = NonNullable<NonNullable<JsonSuccessResponseBody<'handleGetRunArchiveReport', '200'>>['root_cause_summary']>
type MetricKind = JsonSuccessResponseBody<'handleAnalysisDefinitions_22', '200'>
type Mapping = JsonSuccessResponseBody<'handleAnalysisDefinitions_17', '200'>
type VerdictBody = JsonRequestBody<'handleCreateRCAVerdict'>
type AcceptBody = JsonRequestBody<'handleAcceptRCACause'>

describe('the dashboard root-cause types', () => {
  it('are compared with typed records', () => {
    expectTypeOf<IsUntypedJsonObject<Analysis>>().toEqualTypeOf<false>()
    expectTypeOf<IsUntypedJsonObject<NonNullable<NonNullable<Analysis['assessment']>['hypotheses']>[number]>>().toEqualTypeOf<false>()
    expectTypeOf<Unsent<{ a: { b: string }[] }, { a: { c: string }[] }>>().toEqualTypeOf<'a.b'>()
    expectTypeOf<Presumed<{ a: { b: string }[] }, { a: { b?: string }[] | null }>>().toEqualTypeOf<'a.b'>()
    expectTypeOf<Mistyped<{ a: { b: string; c: number[]; d: 'x' | 'y'; e: { f: string }; g: string }[] }, { a: { b: number; c: number; d: 'x' | 'z'; e: string; g: string }[] | null }>>().toEqualTypeOf<'a.b' | 'a.c' | 'a.d' | 'a.e'>()
    expectTypeOf<Mistyped<{ a?: 'x' }, { a: 'x' | 'y' }>>().toEqualTypeOf<'a'>()
    expectTypeOf<Mistyped<{ a?: 'x'; b: number }, { a?: string | null; b: number }>>().toEqualTypeOf<never>()
    expectTypeOf<IsUntypedJsonObject<NonNullable<Candidates['candidates']>[number]>>().toEqualTypeOf<false>()
    expectTypeOf<IsUntypedJsonObject<Summary>>().toEqualTypeOf<false>()
    expectTypeOf<IsUntypedJsonObject<MetricKind>>().toEqualTypeOf<false>()
  })

  it('give each field the type the controller sends', () => {
    expectTypeOf<Mistyped<RcaAnalysisResponse, Analysis>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaHistory, History>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaRevisionDiff, Diff>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaHypothesisCharts, Charts>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaWindowLinks, Links>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaCritique, Critique>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaAnalystVerdict, Verdict>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaAcceptedCause, Accepted>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaVerdictRequest, VerdictBody>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaAcceptCauseRequest, AcceptBody>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<RcaMappingCandidates, Candidates>>().toEqualTypeOf<never>()
    expectTypeOf<Mistyped<ReportRootCauseSummary, Summary>>().toEqualTypeOf<never>()
    // The form offers the kinds of RCA_METRIC_KINDS, which is generated.
    expectTypeOf<Mistyped<RcaMetricKindDecision, MetricKind>>().toEqualTypeOf<'definition.kind'>()
    expectTypeOf<Mistyped<RcaMappingDecision, Mapping>>().toEqualTypeOf<never>()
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
    expectTypeOf<Unsent<RcaMappingCandidates, Candidates>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<Candidates, RcaMappingCandidates>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<ReportRootCauseSummary, Summary>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaMetricKindDecision, MetricKind>>().toEqualTypeOf<never>()
    expectTypeOf<Unsent<RcaMappingDecision, Mapping>>().toEqualTypeOf<never>()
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
    expectTypeOf<Presumed<RcaMappingCandidates, Candidates>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<ReportRootCauseSummary, Summary>>().toEqualTypeOf<never>()
    expectTypeOf<Presumed<RcaMetricKindDecision, MetricKind>>().toEqualTypeOf<never>()
  })
})
