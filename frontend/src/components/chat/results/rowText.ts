import type { ChatRow } from '../model/row'
import type { ToolCall } from '../model/toolCall'
import { readFileBodyText } from '../model/readFileResult'
import { isProseResult, isToolFailureResult, isUnparsedToolResult, typedResult } from '../model/toolCall'
import { flattenNotificationEntries } from '../notificationEntries'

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

const GENERIC_ARG_KEYS = [
  'command',
  'cmd',
  'file_path',
  'filePath',
  'path',
  'target_file',
  'old_path',
  'new_path',
  'pattern',
  'query',
  'glob',
  'url',
  'uri',
  'description',
  'title',
  'prompt',
  'message',
  'plan',
  'old_string',
  'new_string',
  'oldText',
  'newText',
  'content',
] as const

function pushGenericArgs(parts: string[], args: Record<string, unknown> | undefined): void {
  if (!args)
    return
  for (const key of GENERIC_ARG_KEYS) {
    pushNonEmpty(parts, args[key])
  }
}

function pushToolRequestText(parts: string[], call: ToolCall): void {
  switch (call.kind) {
    case 'execute':
      pushNonEmpty(parts, call.request.command)
      pushNonEmpty(parts, call.request.description)
      break
    case 'read':
      pushNonEmpty(parts, call.request.path)
      break
    case 'edit':
    case 'write':
    case 'delete':
    case 'move':
      for (const change of call.request.changes) {
        pushNonEmpty(parts, change.filePath)
        pushNonEmpty(parts, change.oldStr)
        pushNonEmpty(parts, change.newStr)
      }
      break
    case 'glob':
    case 'grep':
    case 'search':
      pushNonEmpty(parts, call.request.pattern)
      for (const p of call.request.paths)
        pushNonEmpty(parts, p)
      break
    case 'fetch':
      pushNonEmpty(parts, call.request.url)
      break
    case 'web_search':
      for (const q of new Set([call.request.query, ...(call.request.queries ?? [])].map(v => v.trim()).filter(Boolean)))
        parts.push(q)
      break
    case 'agent':
      pushNonEmpty(parts, call.request.description)
      pushNonEmpty(parts, call.request.prompt)
      break
    case 'message':
      pushNonEmpty(parts, call.request.text)
      break
    case 'list':
      if (call.request.path.trim() !== '.')
        pushNonEmpty(parts, call.request.path)
      break
    case 'think':
      pushNonEmpty(parts, call.request.text)
      break
    case 'image':
      pushNonEmpty(parts, call.request.prompt)
      break
    case 'skill':
      pushNonEmpty(parts, call.request.name)
      break
    case 'question':
      for (const q of call.request.questions)
        pushNonEmpty(parts, q.question)
      break
    case 'todo':
      for (const item of call.request.items)
        pushNonEmpty(parts, item.content)
      break
    case 'mcp':
    case 'other':
    case 'unspecified':
      pushGenericArgs(parts, call.request.args)
      break
    case 'agents':
      pushNonEmpty(parts, call.request.query)
      break
    case 'chart':
      pushNonEmpty(parts, call.request.spec)
      break
    case 'memory':
    case 'report':
      pushGenericArgs(parts, call.request.payload)
      break
    case 'switch_mode':
      pushNonEmpty(parts, call.request.mode)
      pushNonEmpty(parts, call.request.target)
      break
    case 'task':
      pushNonEmpty(parts, call.request.taskId)
      break
    case 'trigger':
      pushNonEmpty(parts, call.request.name)
      pushNonEmpty(parts, call.request.schedule)
      break
    case 'wait':
      break
  }
}

function pushToolResultText(parts: string[], call: ToolCall): void {
  if (call.result === undefined)
    return
  if (isToolFailureResult(call.result) || isUnparsedToolResult(call.result) || isProseResult(call.result)) {
    pushNonEmpty(parts, call.result.text)
    return
  }

  switch (call.kind) {
    case 'execute': {
      const res = typedResult(call)
      if (!res)
        return
      for (const cmd of res.commands)
        pushNonEmpty(parts, cmd.output)
      break
    }
    case 'read': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.fallbackContent || readFileBodyText(res))
      break
    }
    case 'glob':
    case 'grep':
    case 'search': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.fallbackContent || res.content || res.filenames.join('\n'))
      break
    }
    case 'edit':
    case 'write':
    case 'delete':
    case 'move': {
      const res = typedResult(call)
      if (!res)
        return
      for (const change of res.changes) {
        pushNonEmpty(parts, change.filePath)
        pushNonEmpty(parts, change.oldStr)
        pushNonEmpty(parts, change.newStr)
      }
      break
    }
    case 'fetch': {
      const res = typedResult(call)
      if (res)
        pushNonEmpty(parts, res.result)
      break
    }
    case 'web_search': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.summary)
      for (const link of res.links) {
        pushNonEmpty(parts, link.title)
        pushNonEmpty(parts, link.url)
      }
      break
    }
    case 'mcp':
    case 'other':
    case 'unspecified': {
      const res = typedResult(call)
      if (!res)
        return
      for (const item of res.content) {
        if (item.type === 'text')
          pushNonEmpty(parts, item.text)
      }
      pushNonEmpty(parts, res.error)
      break
    }
    case 'agent': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.launchOutput)
      for (const agent of res.agents)
        pushNonEmpty(parts, agent.body)
      break
    }
    case 'task': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.title)
      pushNonEmpty(parts, res.output)
      break
    }
    case 'question': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.note)
      for (const a of res.answers)
        pushNonEmpty(parts, a.answer)
      break
    }
    case 'todo': {
      const res = typedResult(call)
      if (!res)
        return
      pushNonEmpty(parts, res.note)
      for (const item of res.items)
        pushNonEmpty(parts, item.content)
      break
    }
    case 'list': {
      const res = typedResult(call)
      if (!res)
        return
      for (const entry of res.entries)
        pushNonEmpty(parts, entry.path)
      break
    }
    case 'chart':
    case 'image':
    case 'agents':
    case 'memory':
    case 'message':
    case 'report':
    case 'skill':
    case 'switch_mode':
    case 'think':
    case 'trigger':
    case 'wait':
      break
  }
}

/**
 * Extract user-visible searchable text from a Layer 2 `ChatRow` for live
 * in-memory Chat Find and Global Search previews without decoding raw provider JSON bytes.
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
      for (const block of flattenNotificationEntries(row.thread.entries)) {
        switch (block.kind) {
          case 'text':
          case 'divider':
          case 'subagent-report':
            pushNonEmpty(parts, block.text)
            break
          case 'command-output':
            pushNonEmpty(parts, block.title)
            pushNonEmpty(parts, block.command)
            pushNonEmpty(parts, block.result.output)
            break
          case 'auto-review':
            pushNonEmpty(parts, block.title)
            pushNonEmpty(parts, block.rationale)
            break
        }
      }
      break
    case 'tool': {
      const { call } = row
      pushNonEmpty(parts, call.title)
      pushNonEmpty(parts, call.label)
      pushNonEmpty(parts, call.name)
      pushToolRequestText(parts, call)
      pushToolResultText(parts, call)
      break
    }
    case 'divider':
    case 'hidden':
      break
  }
  return parts.join('\n')
}
