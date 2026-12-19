import type { MessageCategory } from '../messageClassifier'
import type { MessageContentRenderContext } from '~/test-support/messageContentRenderer'
import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import './claude/plugin'
import './opencode/plugin'
import '~/components/chat/providers'

const { renderMessageContent } = await import('~/test-support/messageContentRenderer')

function renderClaudeToolResult(parsed: Record<string, unknown>, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_result' }
  const result = renderMessageContent(parsed, context, category, AgentProvider.CLAUDE_CODE)
  return render(() => result)
}

function makeResult(toolUseResult: Record<string, unknown> | undefined, content: string) {
  return {
    type: 'user',
    message: {
      role: 'user',
      content: [
        { type: 'tool_result', tool_use_id: 'r1', content },
      ],
    },
    ...(toolUseResult
      ? { tool_use_result: toolUseResult }
      : {}),
  }
}

function renderGrokUpdate(toolUse: Record<string, unknown>, context?: MessageContentRenderContext) {
  const category: MessageCategory = { kind: 'tool_use' }
  const result = renderMessageContent(toolUse, context, category, AgentProvider.GROK_BUILD)
  return render(() => result)
}

describe('claude WebFetch tool_result rendering', () => {
  it('renders HTTP status and body via the shared body', async () => {
    const parsed = makeResult({
      tool_name: 'WebFetch',
      code: 200,
      codeText: 'OK',
      bytes: 1024,
      durationMs: 200,
      result: '# Hello WebFetchBody',
    }, '')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'WebFetch' })
    await settleWorkerReplies()
    const text = container.textContent ?? ''
    expect(text).toContain('200')
    expect(text).toContain('OK')
    expect(text).toContain('1.0 KiB')
    expect(text).toContain('Hello WebFetchBody')
  })

  it('falls through to text rendering when tool_use_result lacks code', async () => {
    const parsed = makeResult({ tool_name: 'WebFetch' }, 'plain webfetch fallback')
    const { container } = renderClaudeToolResult(parsed, { spanType: 'WebFetch' })
    await settleWorkerReplies()
    expect(container.textContent ?? '').toContain('plain webfetch fallback')
  })
})

describe('grok fetch tool_call_update rendering', () => {
  it('renders the shared WebFetchResultBody when rawOutput carries code', async () => {
    const { container } = renderGrokUpdate({
      sessionUpdate: 'tool_call_update',
      kind: 'fetch',
      status: 'completed',
      title: 'Fetch https://example.com',
      rawOutput: {
        code: 200,
        codeText: 'OK',
        bytes: 1024,
        durationMs: 200,
        result: '# Hello AcpWebFetchBody',
      },
    })
    await settleWorkerReplies()
    const text = container.textContent ?? ''
    expect(text).toContain('200')
    expect(text).toContain('OK')
    expect(text).toContain('1.0 KiB')
    expect(text).toContain('Hello AcpWebFetchBody')
  })

  it('falls back to the generic text branch when no recognizable HTTP shape', async () => {
    const { container } = renderGrokUpdate({
      sessionUpdate: 'tool_call_update',
      kind: 'fetch',
      status: 'completed',
      title: 'Fetch https://example.com',
      content: [
        {
          type: 'content',
          content: { text: 'opaque acp fetch output' },
        },
      ],
    })
    await settleWorkerReplies()
    expect(container.textContent ?? '').toContain('opaque acp fetch output')
  })
})
