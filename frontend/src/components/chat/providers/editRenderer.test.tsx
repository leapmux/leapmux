import type { MessageCategory } from '../messageClassifier'
import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { composedTextContent } from '~/test-support/shadowDomQueries'
import './claude/plugin'
import '~/components/chat/providers'

const { renderMessageContent, renderPendingMessageContent } = await import('~/test-support/messageContentRenderer')

/** Build a Claude-style Edit tool_use message. */
function makeEditToolUse(input: Record<string, unknown>) {
  return {
    type: 'assistant',
    message: {
      content: [
        {
          type: 'tool_use',
          id: 'toolu_edit_1',
          name: 'Edit',
          input,
        },
      ],
    },
  }
}

/** The request row of a running edit, and the pending row below it that states the change it asks for. */
function renderEditToolUse(input: Record<string, unknown>) {
  const msg = makeEditToolUse(input)
  const category: MessageCategory = { kind: 'tool_use' }
  return render(() => (
    <>
      {renderMessageContent(msg, undefined, category, AgentProvider.CLAUDE_CODE)}
      {renderPendingMessageContent(msg, undefined, category, AgentProvider.CLAUDE_CODE)}
    </>
  ))
}

describe('claude Edit tool_use rendering', () => {
  it('appends "(replace all)" next to diff stats when replace_all is true', () => {
    const { container } = renderEditToolUse({
      file_path: '/tmp/example.ts',
      old_string: 'const oldValue = 1;\n',
      new_string: 'const newValue = 1;\n',
      replace_all: true,
    })

    const text = composedTextContent(container)
    expect(text).toContain('(replace all)')
  })

  // The pending row draws the shared "Requested changes" card, which states the
  // substitution the call ASKS for and claims nothing about the file. The result
  // row replaces it with the diff that landed.
  it('states the substitution it requests, under the shared request heading', async () => {
    const { container } = renderEditToolUse({
      file_path: '/tmp/example.ts',
      old_string: 'const beforeExpansion = true;\n',
      new_string: 'const afterExpansion = true;\n',
      replace_all: false,
    })
    await settleWorkerReplies()

    const text = composedTextContent(container)
    // Header surfaces the file path.
    expect(text).toContain('example.ts')
    expect(text).toContain('Requested changes')
    expect(text).toContain('beforeExpansion')
    expect(text).toContain('afterExpansion')
  })
})
