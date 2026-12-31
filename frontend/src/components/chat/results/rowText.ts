import type { ChatRow } from '../model/row'

export function quotableTextForRow(row: ChatRow | null | undefined): string | null {
  switch (row?.kind) {
    case 'assistant-text':
    case 'assistant-thinking':
    case 'assistant-plan':
    case 'plan-execution':
    case 'user':
      return row.text.trim() || null
    default:
      return null
  }
}

function pushNonEmpty(parts: string[], value: unknown): void {
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (trimmed)
      parts.push(trimmed)
  }
}

/**
 * Extract user-visible searchable text from a Layer 2 `ChatRow` for live
 * in-memory Chat Find without ever decoding raw provider JSON bytes.
 */
export function searchableTextForRow(row: ChatRow | null | undefined): string {
  if (!row)
    return ''
  const parts: string[] = []
  switch (row.kind) {
    case 'assistant-text':
    case 'assistant-thinking':
    case 'assistant-plan':
    case 'plan-execution':
      pushNonEmpty(parts, row.text)
      break
    case 'user':
      pushNonEmpty(parts, row.text)
      for (const att of row.attachments)
        pushNonEmpty(parts, att.filename)
      break
    case 'artifactPublication':
      pushNonEmpty(parts, row.title)
      pushNonEmpty(parts, row.summary)
      pushNonEmpty(parts, row.fileName)
      break
    case 'artifactGroupPublication':
      pushNonEmpty(parts, row.title)
      pushNonEmpty(parts, row.summary)
      break
    case 'control-response':
      if (row.display.kind === 'label') {
        pushNonEmpty(parts, row.display.text)
      }
      else {
        pushNonEmpty(parts, row.display.message)
        for (const att of row.display.attachments)
          pushNonEmpty(parts, att.filename)
      }
      break
    case 'notification':
      for (const entry of row.thread.entries) {
        if ('text' in entry)
          pushNonEmpty(parts, entry.text)
        if ('label' in entry)
          pushNonEmpty(parts, entry.label)
        if ('prefix' in entry)
          pushNonEmpty(parts, entry.prefix)
        if ('entry' in entry)
          pushNonEmpty(parts, entry.entry)
        if ('error' in entry)
          pushNonEmpty(parts, entry.error)
        if ('detail' in entry)
          pushNonEmpty(parts, entry.detail)
        if ('name' in entry)
          pushNonEmpty(parts, entry.name)
      }
      break
    case 'tool': {
      const { call } = row
      pushNonEmpty(parts, call.title)
      pushNonEmpty(parts, call.label)
      const req = call.request as Record<string, unknown>
      for (const key of ['command', 'filePath', 'pattern', 'query', 'prompt', 'url']) {
        pushNonEmpty(parts, req[key])
      }
      if ('result' in call && call.result && typeof call.result === 'object') {
        const res = call.result as Record<string, unknown>
        for (const key of ['text', 'output', 'stdout', 'stderr', 'error']) {
          pushNonEmpty(parts, res[key])
        }
        if (Array.isArray(res.lines)) {
          for (const item of res.lines) {
            if (typeof item === 'object' && item !== null && 'text' in item)
              pushNonEmpty(parts, (item as { text?: unknown }).text)
          }
        }
        if (Array.isArray(res.content)) {
          for (const item of res.content) {
            if (typeof item === 'object' && item !== null && 'text' in item)
              pushNonEmpty(parts, (item as { text?: unknown }).text)
          }
        }
      }
      break
    }
    case 'divider':
    case 'hidden':
      break
  }
  return parts.join('\n')
}
