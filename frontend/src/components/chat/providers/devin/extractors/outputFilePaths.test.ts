import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerToolCall } from '~/test-support/toolCallFixture'
import '../plugin'

const path = '/var/folders/T/devin-overflows-501/shell-ad6d43-52d3/content.txt'

function outputFilePaths(pointer: unknown, options: { status?: string, role?: 'request' | 'result', agentSessionId?: string } = {}) {
  const status = options.status ?? 'completed'
  const { agentSessionId = 'suave-muskox' } = options
  return providerToolCall(AgentProvider.DEVIN, {
    sessionUpdate: 'tool_call_update',
    toolCallId: 'call_1',
    status,
    kind: 'execute',
    rawInput: { command: 'seq 30000' },
    content: [
      {
        type: 'content',
        content: { type: 'text', text: '1\n[... 26450 lines omitted ...]\n30000' },
      },
    ],
    _meta: { 'cognition.ai/inferenceToolName': 'exec' },
  }, {
    spanId: 'call_1',
    spanType: 'execute',
    role: options.role ?? 'result',
    ...(agentSessionId
      ? { agentSessionId }
      : {}),
    supplementalContent: {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'call_1',
      status,
      outputFilePath: pointer,
    },
  })?.outputFilePaths
}

const pointer = { sessionId: 'suave-muskox', toolCallId: 'call_1', path }

describe('devin output file paths', () => {
  it('offers the file that holds the complete output', () => {
    expect(outputFilePaths(pointer)).toEqual([path])
    expect(outputFilePaths({ ...pointer, path: 'C:\\Temp\\devin-overflows\\content.txt' })).toEqual(['C:\\Temp\\devin-overflows\\content.txt'])
  })

  it.each([
    [
      'another session',
      { ...pointer, sessionId: 'other' },
    ],
    [
      'another call',
      { ...pointer, toolCallId: 'call_2' },
    ],
    [
      'a relative path',
      { ...pointer, path: 'content.txt' },
    ],
    [
      'a URL',
      { ...pointer, path: 'file:///content.txt' },
    ],
    [
      'no path',
      { sessionId: 'suave-muskox', toolCallId: 'call_1' },
    ],
    ['no record', 'text'],
  ])('refuses a pointer with %s', (_name, value) => {
    expect(outputFilePaths(value) ?? []).toEqual([])
  })

  it('offers nothing for a request row, for a call that did not complete, or without a session', () => {
    expect(outputFilePaths(pointer, { role: 'request' }) ?? []).toEqual([])
    expect(outputFilePaths(pointer, { status: 'failed' }) ?? []).toEqual([])
    expect(outputFilePaths(pointer, { agentSessionId: '' }) ?? []).toEqual([])
  })
})
