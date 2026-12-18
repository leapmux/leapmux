import type { ProseResult } from '../toolCall'

/**
 * A call whose answer is a report. `StructuredOutput` sends a free-form payload,
 * so it rides raw until a schema types it.
 */
export interface ReportRequest { payload?: Record<string, unknown> }
export type ReportResult = ProseResult
