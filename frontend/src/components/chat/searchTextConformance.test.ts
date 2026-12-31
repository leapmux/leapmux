import type { NotificationThread } from './model/notification'
import type { ToolCallRow } from './model/row'
import type { ToolCall } from './model/toolCall'
import type { ChatRowExtraction } from './rowExtraction'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { SEARCH_MAX_TOOL_OUTPUT_INDEX_BYTES, SEARCH_TOOL_OUTPUT_HEAD_BYTES, SEARCH_TOOL_OUTPUT_TAIL_BYTES } from '~/generated/contracts/search'
import { AgentProvider, AssembledMessageKind, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { commandIsError } from './model/commandResult'
import { readFileBodyText } from './model/readFileResult'
import { isProseResult, isToolFailureResult, isUnparsedToolResult, typedResult } from './model/toolCall'
import { flattenNotificationEntries } from './notificationEntries'
import { providerFor } from './providers/registry'
import { prepareChatRow } from './rowPreparation'
import './providers'

interface SearchTextExpectedPart {
  field: string
  text: string
  tool_kind?: string
  truncated?: boolean
}

interface SearchTextCase {
  name: string
  provider: string
  source?: 'user' | 'agent' | 'leapmux'
  content: unknown
  supplemental?: unknown
  agent_session_id?: string
  assembled_kind?: 'text' | 'reasoning' | 'plan'
  completion?: 'complete' | 'interrupted' | 'error' | 'finished'
  span_id?: string
  span_type?: string
  parts: SearchTextExpectedPart[]
}

const fixturePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../testdata/search_text_conformance.json')
const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as { cases: SearchTextCase[] }

const PROVIDER_PREFIX = 'AGENT_PROVIDER_'

function providerOf(token: string): AgentProvider {
  const provider = AgentProvider[token.slice(PROVIDER_PREFIX.length) as keyof typeof AgentProvider]
  if (provider === undefined)
    throw new Error(`the case states the unknown provider ${token}`)
  return provider
}

const ASSEMBLED_KINDS = {
  text: AssembledMessageKind.TEXT,
  reasoning: AssembledMessageKind.REASONING,
  plan: AssembledMessageKind.PLAN,
} as const

const SOURCES = {
  user: MessageSource.USER,
  agent: MessageSource.AGENT,
  leapmux: MessageSource.LEAPMUX,
} as const

const COMPLETIONS = {
  complete: MessageCompletion.COMPLETE,
  interrupted: MessageCompletion.INTERRUPTED,
  error: MessageCompletion.ERROR,
  finished: MessageCompletion.FINISHED,
} as const

const DATA_URI_BASE64_RE = /data:[a-z0-9.+_-]+\/[a-z0-9.+_-]+(?:;[a-z0-9.=_-]+)*;base64,[a-z0-9+/=\r\n]+/gi
const RAW_BASE64_RUN_RE = /[A-Z0-9+/=]{256,}/gi

function looksLikeBase64Payload(value: string): boolean {
  let hasUpper = false
  let hasLower = false
  let hasDigit = false
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code >= 65 && code <= 90)
      hasUpper = true
    else if (code >= 97 && code <= 122)
      hasLower = true
    else if (code >= 48 && code <= 57)
      hasDigit = true
    if (hasUpper && hasLower && hasDigit)
      return true
  }
  return false
}

function stripBase64AndDataURIs(text: string): string {
  if (!text)
    return ''
  let out = text.includes(';base64,')
    ? text.replace(DATA_URI_BASE64_RE, '')
    : text
  if (out.length >= 256) {
    out = out.replace(RAW_BASE64_RUN_RE, match => looksLikeBase64Payload(match)
      ? ''
      : match)
  }
  return out
}

const utf8Encoder = new TextEncoder()
const utf8Decoder = new TextDecoder()

function capToolOutput(text: string): { text: string, truncated: boolean } {
  const bytes = utf8Encoder.encode(text)
  if (bytes.length <= SEARCH_MAX_TOOL_OUTPUT_INDEX_BYTES)
    return { text, truncated: false }
  if (SEARCH_TOOL_OUTPUT_HEAD_BYTES + SEARCH_TOOL_OUTPUT_TAIL_BYTES > bytes.length)
    return { text, truncated: false }
  let headEnd = SEARCH_TOOL_OUTPUT_HEAD_BYTES
  while (headEnd > 0 && ((bytes[headEnd] ?? 0) & 0xC0) === 0x80)
    headEnd--
  let tailStart = bytes.length - SEARCH_TOOL_OUTPUT_TAIL_BYTES
  while (tailStart < bytes.length && ((bytes[tailStart] ?? 0) & 0xC0) === 0x80)
    tailStart++
  if (headEnd >= tailStart)
    return { text, truncated: false }
  return {
    text: `${utf8Decoder.decode(bytes.subarray(0, headEnd))}\n…\n${utf8Decoder.decode(bytes.subarray(tailStart))}`,
    truncated: true,
  }
}

function normalizeParts(raw: SearchTextExpectedPart[]): SearchTextExpectedPart[] {
  const out: SearchTextExpectedPart[] = []
  for (const part of raw) {
    let text = stripBase64AndDataURIs(part.text).trim()
    if (!text)
      continue
    let truncated = part.truncated === true
    if (part.field === 'tool_output' || part.field === 'error') {
      const capped = capToolOutput(text)
      text = capped.text
      if (capped.truncated)
        truncated = true
    }
    out.push({
      field: part.field,
      text,
      ...(part.tool_kind
        ? { tool_kind: part.tool_kind }
        : {}),
      ...(truncated
        ? { truncated: true }
        : {}),
    })
  }
  return out
}

function joinLines(values: readonly (string | undefined)[]): string {
  return values
    .map(v => v?.trim() ?? '')
    .filter(Boolean)
    .join('\n')
}

function searchToolKind(call: ToolCall): string | undefined {
  if (call.kind === 'unspecified')
    return undefined
  // A result-only frame that carries no tool name falls back to a generic kind
  // ('other' or unnamed 'mcp') in Layer 1 because no tool identity is on the row.
  if (!call.name && (call.kind === 'other' || (call.kind === 'mcp' && !call.request.server && !call.request.tool)))
    return undefined
  return call.kind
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

function genericRequestLines(args: Record<string, unknown>): string[] {
  const lines: string[] = []
  for (const key of GENERIC_ARG_KEYS) {
    const val = args[key]
    if (typeof val === 'string' && val.trim())
      lines.push(val.trim())
  }
  return lines
}

function toolRequestLines(call: ToolCall): string[] {
  switch (call.kind) {
    case 'execute':
      return [call.request.command, call.request.description].filter((v): v is string => !!v?.trim())
    case 'read':
      return call.request.path.trim()
        ? [call.request.path.trim()]
        : []
    case 'edit':
    case 'write':
    case 'delete':
    case 'move':
      return call.request.changes.flatMap(change => [
        change.filePath,
        change.oldStr,
        change.newStr,
      ].filter((v): v is string => !!v?.trim()))
    case 'glob':
    case 'grep':
    case 'search':
      return [call.request.pattern, ...call.request.paths].filter(v => v.trim() !== '')
    case 'fetch':
      return call.request.url.trim()
        ? [call.request.url.trim()]
        : []
    case 'web_search':
      return Array.from(new Set([call.request.query, ...(call.request.queries ?? [])].map(v => v.trim()).filter(Boolean)))
    case 'agent':
      return [call.request.description, call.request.prompt].filter(v => v.trim() !== '')
    case 'message':
      return [call.request.text].filter(v => v.trim() !== '')
    case 'list':
      return call.request.path.trim() && call.request.path.trim() !== '.'
        ? [call.request.path.trim()]
        : []
    case 'think':
      return call.request.text.trim()
        ? [call.request.text.trim()]
        : []
    case 'image':
      return call.request.prompt?.trim()
        ? [call.request.prompt.trim()]
        : []
    case 'skill':
      return [call.request.name].filter((v): v is string => !!v?.trim())
    case 'question':
      return call.request.questions.map(q => q.question).filter(v => v.trim() !== '')
    case 'todo':
      return call.request.items.map(item => item.content).filter(v => v.trim() !== '')
    case 'mcp':
    case 'other':
    case 'unspecified':
      return genericRequestLines(call.request.args)
    case 'agents':
      return [call.request.query].filter((v): v is string => !!v?.trim())
    case 'chart':
      return [call.request.spec].filter(v => v.trim() !== '')
    case 'memory':
    case 'report':
      return call.request.payload
        ? genericRequestLines(call.request.payload)
        : []
    case 'switch_mode':
      return [call.request.mode, call.request.target].filter((v): v is string => !!v?.trim())
    case 'task':
      return [call.request.taskId].filter((v): v is string => !!v?.trim())
    case 'trigger':
      return [call.request.name, call.request.schedule].filter((v): v is string => !!v?.trim())
    case 'wait':
      return []
  }
}

function mcpContentText(items: readonly { type: string, text?: string }[]): string {
  return joinLines(items.map(item => item.type === 'text'
    ? item.text
    : undefined))
}

function toolResultPayload(call: ToolCall): { text: string, isError: boolean, truncated: boolean } | null {
  if (call.result === undefined)
    return null
  const statusFailed = call.status === 'failed' || call.status === 'declined'
  const baseTruncated = 'truncated' in call && call.truncated === true
  if (isToolFailureResult(call.result))
    return { text: call.result.text, isError: true, truncated: baseTruncated }
  if (isUnparsedToolResult(call.result))
    return { text: call.result.text, isError: statusFailed, truncated: baseTruncated }
  if (isProseResult(call.result))
    return { text: call.result.text, isError: statusFailed, truncated: baseTruncated }

  switch (call.kind) {
    case 'execute': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines(res.commands.map(cmd => cmd.output))
      const cmdFailed = res.commands.some(cmd => commandIsError(cmd))
      const cmdTruncated = res.commands.some(cmd => cmd.truncated === true)
      return { text, isError: statusFailed || cmdFailed, truncated: baseTruncated || cmdTruncated }
    }
    case 'read': {
      const res = typedResult(call)
      if (!res)
        return null
      return { text: res.fallbackContent || readFileBodyText(res), isError: statusFailed, truncated: baseTruncated }
    }
    case 'glob':
    case 'grep':
    case 'search': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = res.fallbackContent || res.content || res.filenames.join('\n')
      return { text, isError: statusFailed, truncated: baseTruncated || res.truncated }
    }
    case 'edit':
    case 'write':
    case 'delete':
    case 'move': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines(res.changes.flatMap(c => [c.filePath, c.oldStr, c.newStr]))
      return { text, isError: statusFailed, truncated: baseTruncated }
    }
    case 'fetch': {
      const res = typedResult(call)
      if (!res)
        return null
      return { text: res.result, isError: statusFailed, truncated: baseTruncated }
    }
    case 'web_search': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines([res.summary, ...res.links.flatMap(l => [l.title, l.url])])
      return { text, isError: statusFailed, truncated: baseTruncated }
    }
    case 'mcp':
    case 'other':
    case 'unspecified': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines([mcpContentText(res.content), res.error])
      return { text, isError: statusFailed || !!res.error, truncated: baseTruncated }
    }
    case 'agent': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines([res.launchOutput, ...res.agents.map(a => a.body)])
      return { text, isError: statusFailed, truncated: baseTruncated }
    }
    case 'task': {
      const res = typedResult(call)
      if (!res)
        return null
      return { text: joinLines([res.title, res.output]), isError: statusFailed || res.outcome === 'failed', truncated: baseTruncated }
    }
    case 'question': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines([res.note, ...res.answers.map(a => a.answer ?? undefined)])
      return { text, isError: statusFailed, truncated: baseTruncated }
    }
    case 'todo': {
      const res = typedResult(call)
      if (!res)
        return null
      const text = joinLines([res.note, ...res.items.map(item => item.content)])
      return { text, isError: statusFailed, truncated: baseTruncated }
    }
    case 'list': {
      const res = typedResult(call)
      if (!res)
        return null
      return { text: joinLines(res.entries.map(e => e.path)), isError: statusFailed, truncated: baseTruncated }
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
      return null
  }
}

function searchPartsFromToolRow(row: ToolCallRow): SearchTextExpectedPart[] {
  const { call } = row
  const parts: SearchTextExpectedPart[] = []
  const kind = searchToolKind(call)
  const reqLines = toolRequestLines(call)
  if (reqLines.length > 0 || (row.role === 'request' && call.name.trim())) {
    const text = joinLines([call.name, ...reqLines])
    if (text) {
      parts.push({
        field: 'tool_call',
        text,
        ...(kind
          ? { tool_kind: kind }
          : {}),
      })
    }
  }
  const result = toolResultPayload(call)
  if (result && result.text.trim()) {
    parts.push({
      field: result.isError
        ? 'error'
        : 'tool_output',
      text: result.text,
      ...(kind
        ? { tool_kind: kind }
        : {}),
      ...(result.truncated
        ? { truncated: true }
        : {}),
    })
  }
  return parts
}

function searchPartsFromNotificationThread(thread: NotificationThread): SearchTextExpectedPart[] {
  const parts: SearchTextExpectedPart[] = []
  for (const block of flattenNotificationEntries(thread.entries)) {
    switch (block.kind) {
      case 'text':
      case 'divider':
        if (block.text.trim())
          parts.push({ field: 'notification', text: block.text })
        break
      case 'subagent-report':
        if (block.text.trim())
          parts.push({ field: 'notification', text: block.text })
        break
      case 'command-output': {
        const text = joinLines([block.title, block.command, block.result.output])
        if (text) {
          parts.push({
            field: commandIsError(block.result)
              ? 'error'
              : 'notification',
            text,
          })
        }
        break
      }
      case 'auto-review': {
        const text = joinLines([block.title, block.rationale])
        if (text)
          parts.push({ field: 'notification', text })
        break
      }
    }
  }
  return parts
}

function searchPartsFromExtraction(extraction: ChatRowExtraction): SearchTextExpectedPart[] {
  if (extraction.kind !== 'row')
    return []
  const { row } = extraction
  switch (row.kind) {
    case 'assistant-text': {
      const text = row.text.trim()
      return text
        ? normalizeParts([{ field: 'reply', text }])
        : []
    }
    case 'assistant-thinking': {
      const text = row.text.trim()
      return text
        ? normalizeParts([{ field: 'thinking', text }])
        : []
    }
    case 'assistant-plan':
    case 'plan-execution': {
      const text = row.text.trim()
      return text
        ? normalizeParts([{ field: 'plan', text }])
        : []
    }
    case 'user': {
      const fragments: string[] = []
      const trimmed = row.text.trim()
      if (trimmed)
        fragments.push(trimmed)
      for (const att of row.attachments) {
        const name = att.filename?.trim()
        if (name)
          fragments.push(name)
      }
      const joined = fragments.join('\n')
      return joined
        ? normalizeParts([{ field: 'prompt', text: joined }])
        : []
    }
    case 'artifactPublication': {
      const joined = [row.title, row.summary, row.fileName].map(v => v.trim()).filter(Boolean).join('\n')
      return joined
        ? normalizeParts([{ field: 'notification', text: joined }])
        : []
    }
    case 'artifactGroupPublication': {
      const joined = [row.title, row.summary].map(v => v.trim()).filter(Boolean).join('\n')
      return joined
        ? normalizeParts([{ field: 'notification', text: joined }])
        : []
    }
    case 'notification':
      return normalizeParts(searchPartsFromNotificationThread(row.thread))
    case 'tool':
      return normalizeParts(searchPartsFromToolRow(row))
    case 'hidden':
    case 'divider':
    case 'control-response':
      return []
  }
}

describe('search text conformance', () => {
  it('loads a nonempty corpus', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
  })

  it('has positive and negative cases for every registered provider', () => {
    const registered = Object.values(AgentProvider)
      .filter((value): value is AgentProvider => typeof value === 'number' && value !== AgentProvider.UNSPECIFIED)
      .filter(provider => providerFor(provider) !== undefined)
    expect(registered.length).toBeGreaterThan(0)
    for (const provider of registered) {
      const cases = fixture.cases.filter(tc => providerOf(tc.provider) === provider)
      expect(cases.some(tc => tc.parts.length > 0), `${AgentProvider[provider]} has no positive search text case`).toBe(true)
      expect(cases.some(tc => tc.parts.length === 0), `${AgentProvider[provider]} has no negative search text case`).toBe(true)
    }
  })

  it('covers tool_call, tool_output, error, notification, tool_kind, and truncated parts', () => {
    const allParts = fixture.cases.flatMap(tc => tc.parts)
    for (const field of ['prompt', 'reply', 'thinking', 'plan', 'tool_call', 'tool_output', 'error', 'notification'])
      expect(allParts.some(p => p.field === field), `corpus has no ${field} case`).toBe(true)
    expect(allParts.some(p => typeof p.tool_kind === 'string' && p.tool_kind.length > 0), 'corpus has no tool_kind case').toBe(true)
    expect(allParts.some(p => p.truncated === true), 'corpus has no truncated case').toBe(true)
  })

  it.each(fixture.cases)('$name', (tc) => {
    const message = makeMessage({
      agentProvider: providerOf(tc.provider),
      source: tc.source
        ? SOURCES[tc.source]
        : MessageSource.AGENT,
      content: rawContent(tc.content),
      ...(tc.supplemental === undefined
        ? {}
        : { supplementalContent: rawContent(tc.supplemental) }),
      ...(tc.agent_session_id === undefined
        ? {}
        : { agentSessionId: tc.agent_session_id }),
      ...(tc.assembled_kind === undefined
        ? {}
        : { assembledKind: ASSEMBLED_KINDS[tc.assembled_kind] }),
      ...(tc.completion === undefined
        ? {}
        : { completion: COMPLETIONS[tc.completion] }),
      ...(tc.span_id === undefined
        ? {}
        : { spanId: tc.span_id }),
      ...(tc.span_type === undefined
        ? {}
        : { spanType: tc.span_type }),
    })
    expect(searchPartsFromExtraction(prepareChatRow(message).extraction)).toEqual(tc.parts)
  })
})
