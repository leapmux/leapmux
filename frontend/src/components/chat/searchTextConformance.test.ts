import type { ChatRowExtraction } from './rowExtraction'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { AgentProvider, AssembledMessageKind, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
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

function searchPartsFromExtraction(extraction: ChatRowExtraction): SearchTextExpectedPart[] {
  if (extraction.kind !== 'row')
    return []
  const { row } = extraction
  switch (row.kind) {
    case 'assistant-text': {
      const text = row.text.trim()
      return text
        ? [{ field: 'reply', text }]
        : []
    }
    case 'assistant-thinking': {
      const text = row.text.trim()
      return text
        ? [{ field: 'thinking', text }]
        : []
    }
    case 'assistant-plan':
    case 'plan-execution': {
      const text = row.text.trim()
      return text
        ? [{ field: 'plan', text }]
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
        ? [{ field: 'prompt', text: joined }]
        : []
    }
    case 'artifactPublication': {
      const joined = [row.title, row.summary, row.fileName].map(v => v.trim()).filter(Boolean).join('\n')
      return joined
        ? [{ field: 'notification', text: joined }]
        : []
    }
    case 'artifactGroupPublication': {
      const joined = [row.title, row.summary].map(v => v.trim()).filter(Boolean).join('\n')
      return joined
        ? [{ field: 'notification', text: joined }]
        : []
    }
    case 'hidden':
    case 'divider':
    case 'control-response':
    case 'notification':
    case 'tool':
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
    })
    expect(searchPartsFromExtraction(prepareChatRow(message).extraction)).toEqual(tc.parts)
  })
})
