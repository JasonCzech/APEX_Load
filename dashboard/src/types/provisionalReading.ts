import type { JsonSuccessResponseBody } from './generated/openapi'

/** What GET /tests/{id}/provisional-analysis answers. */
export type ProvisionalReadingsResponse = JsonSuccessResponseBody<'handleGetRCAProvisional', '200'>
/** What one ended load level of a run in progress showed. Held in memory by the controller; nothing decides on it. */
export type ProvisionalReading = ProvisionalReadingsResponse['readings'][number]
