import type { ProseResult } from '../../../model/toolCall'
import { proseResult } from '../../../model/toolCall'

/**
 * The report that a workflow agent returns through its `finish` call.
 *
 * The finish step answers with its own arguments, so the report is the `result` argument. The workflow script's
 * schema decides its shape: a string schema sends text, which reads as Markdown, and any other schema sends a JSON
 * value, which reads as a JSON code block. It returns undefined when the call states no result.
 */
export function antigravityFinishReport(args: Record<string, unknown>): ProseResult | undefined {
  const result = args.result
  if (result === undefined || result === null)
    return undefined
  if (typeof result === 'string') {
    return result.trim() === ''
      ? undefined
      : proseResult(result, 'markdown')
  }
  return proseResult(`\`\`\`json\n${JSON.stringify(result, null, 2)}\n\`\`\``, 'markdown')
}
