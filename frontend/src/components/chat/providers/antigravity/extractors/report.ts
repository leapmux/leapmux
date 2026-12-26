import type { ProseResult } from '../../../model/toolCall'
import { prettifyJson } from '~/lib/jsonFormat'
import { proseResult } from '../../../model/toolCall'
import { preprocessAntigravityPlannerMarkdown } from './plannerMarkdown'
import { isBlankPlannerText } from './toolCommon'

/**
 * The report of a workflow agent as Markdown: the text that the agent returned through its `finish` call, which reads
 * as Markdown, or the JSON value that it returned, which reads as a JSON code block. The workflow script's schema
 * decides the shape: a string schema sends text, and any other schema sends a JSON value.
 *
 * `json` is the value's own JSON text, when the caller has it, as a line of the workflow log does. The layout then keeps
 * each token of that text, so a large number keeps its digits. It returns undefined for no value, a null value, and a
 * blank text.
 */
export function antigravityReportMarkdown(value: unknown, json?: string): string | undefined {
  if (value === undefined || value === null)
    return undefined
  if (typeof value === 'string') {
    if (isBlankPlannerText(value))
      return undefined
    const processed = preprocessAntigravityPlannerMarkdown(value)
    return isBlankPlannerText(processed)
      ? undefined
      : processed
  }
  return `\`\`\`json\n${prettifyJson(json ?? value).trimEnd()}\n\`\`\``
}

/**
 * The report that a workflow agent returns through its `finish` call.
 *
 * The finish step answers with its own arguments, so the report is the `result` argument. It returns undefined when the
 * call states no result.
 */
export function antigravityFinishReport(args: Record<string, unknown>): ProseResult | undefined {
  const text = antigravityReportMarkdown(args.result)
  return text === undefined
    ? undefined
    : proseResult(text, 'markdown')
}
