import type { ChatRow } from '../../../model/row'
import type { RowExtractionInput } from '../../../rowExtractionTypes'
import { leapmuxPlanExecutionRow, leapmuxUserRow } from '../../../leapmuxRows'
import { toolCallRow } from '../../../model/row'
import { hermesToolCall } from './toolCall'

export function hermesExtractRow(input: RowExtractionInput): ChatRow | null {
  const payload = input.resolved.parentObject
  switch (input.category.kind) {
    case 'user_content':
      return leapmuxUserRow(payload)
    case 'plan_execution':
      return leapmuxPlanExecutionRow(payload)
    case 'tool_use':
    case 'tool_result': {
      if (input.span.role === 'none')
        return null
      const call = hermesToolCall(input)
      if (!call)
        return null
      const role = input.span.role === 'other'
        ? input.category.kind === 'tool_use'
          ? 'request'
          : 'result'
        : input.span.role
      return toolCallRow(call, role, input.span.visibleRows)
    }
    default:
      return null
  }
}
