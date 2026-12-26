import type { AntigravityStep } from './toolCommon'
import type { TodoItem } from '~/models/todo'
import { normalizeTodoStatus } from '~/components/chat/normalizers/todo'
import { isObject, pickObject, pickString, scalarText } from '~/lib/jsonPick'
import { todoRowKey } from '~/models/todo'

/**
 * The raw `steps` array from an Antigravity `update_steps` call, or null when
 * the call states no list.
 *
 * `metadata.toolCall.argumentsJson` (already parsed onto `step.args`) holds the
 * structured array. When it is absent, `generic.args.steps` holds the same
 * array encoded as a JSON string.
 */
function rawUpdateSteps(step: AntigravityStep): unknown[] | null {
  if (Array.isArray(step.args.steps))
    return step.args.steps
  if (Object.keys(step.args).length > 0)
    return null
  const encoded = pickString(pickObject(pickObject(step.raw, 'generic'), 'args'), 'steps').trim()
  if (!encoded)
    return null
  try {
    const parsed: unknown = JSON.parse(encoded)
    return Array.isArray(parsed)
      ? parsed
      : null
  }
  catch {
    return null
  }
}

/**
 * The checklist items of an Antigravity `update_steps` call, or null when the
 * call carries no `steps` array (which degrades the row to the generic card).
 */
export function antigravityTodoItems(step: AntigravityStep): TodoItem[] | null {
  const raw = rawUpdateSteps(step)
  if (raw === null)
    return null
  const items: TodoItem[] = []
  for (const [index, entry] of raw.entries()) {
    if (!isObject(entry))
      continue
    const content = scalarText(entry.title).trim()
    if (!content)
      continue
    items.push({
      rowKey: todoRowKey(undefined, index, content),
      content,
      status: normalizeTodoStatus(entry.status),
      activeForm: '',
    })
  }
  return items
}
