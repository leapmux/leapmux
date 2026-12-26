import type { TodoItem } from '~/models/todo'
import { isObject, scalarText } from '~/lib/jsonPick'
import { todoRowKey } from '~/models/todo'

export function normalizeTodoStatus(raw: unknown): TodoItem['status'] {
  if (raw === 'blocked')
    return 'blocked'
  if (raw === 'failed')
    return 'failed'
  if (raw === 'skipped')
    return 'skipped'
  if (raw === 'completed' || raw === 'done')
    return 'completed'
  if (raw === 'in_progress' || raw === 'inProgress')
    return 'in_progress'
  if (raw === 'deleted' || raw === 'cancelled' || raw === 'canceled')
    return 'deleted'
  return 'pending'
}

export function rawTodosToItems(raw: unknown): TodoItem[] {
  if (!Array.isArray(raw))
    return []
  return raw.flatMap((entry, index) => {
    if (!isObject(entry))
      return []
    const content = scalarText(entry.content)
    return [
      {
        rowKey: todoRowKey(undefined, index, content),
        content,
        status: normalizeTodoStatus(entry.status),
        activeForm: scalarText(entry.activeForm),
      },
    ]
  })
}
