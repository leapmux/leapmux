import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { readDevinCommandResult } from './commandResult'

/** A model request that holds `content` as the result of the call `command`. */
function request(content: unknown): MockModelRequestRecord {
  return {
    protocol: 'openai-chat-completions',
    path: '/exa.api_server_pb.ApiServerService/GetChatMessage',
    body: {
      messages: [
        { role: 'tool', tool_call_id: 'command', content },
      ],
    },
  } as MockModelRequestRecord
}

describe('readDevinCommandResult', () => {
  it.each([
    { label: 'one line', output: 'out\n', exitCode: 0 },
    { label: 'output without a final line break', output: 'out', exitCode: 3 },
    { label: 'no output', output: '', exitCode: 0 },
    { label: 'output that repeats the exit text', output: 'a\n\nExit code: 7\n', exitCode: -1 },
  ])('reads $label', ({ output, exitCode }) => {
    expect(readDevinCommandResult(request(`Output from command in shell f5d9b1:\n${output}\n\nExit code: ${exitCode}`), 'command')).toEqual({ text: output, exitCode })
  })

  it.each([
    'Output from command in shell f5d9b1. The full terminal output is being written live to /tmp/x; read or grep it for more.\n\nExit code: 0',
    'Output from command in shell f5d9b1:\nout',
    'out',
    '',
  ])('refuses a result that is not whole: %j', (content) => {
    expect(() => readDevinCommandResult(request(content), 'command')).toThrow('its whole output and its exit code')
  })
})
