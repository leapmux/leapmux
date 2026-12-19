import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { outputFilePathFixture } from '~/test-support/outputFilePathFixture'
import { providerToolCall } from '~/test-support/toolCallFixture'
import '../plugin'

const frame = {
  type: 'session.tool.success',
  data: {
    sessionID: 'ses_1',
    assistantMessageID: 'msg_1',
    id: 'call_1',
    name: 'shell',
    input: { command: 'printf preview' },
    content: [
      { type: 'text', text: 'preview' },
    ],
    metadata: { truncated: true, outputPath: '/native/data/shell/shl_1/output' },
  },
}
const options = { spanId: 'worker-span', agentSessionId: 'ses_1' }

describe('openCodeOutputFilePaths', () => {
  /** A truncated native shell result whose only text part is `text`, for the shell of `metadata`. */
  const shellResult = (text: string, metadata: Record<string, unknown> = { truncated: true, shellID: 'sh_1' }) => ({
    ...frame,
    data: {
      ...frame.data,
      content: [
        { type: 'text', text },
      ],
      metadata,
    },
  })
  const savedTo = 'full output saved to /native/shell/sh_1.out]'

  // OpenCode 2.5.1 keeps the start and the end of a long shell output and puts its cut note between them.
  it.each([
    ['a line range', `head\n\n[lines 289-7717 of 8001 cut (652 KB); ${savedTo}\n\ntail`],
    ['part of a line', `head\n\n[part of line 3 of 5 cut (1.2 MB); ${savedTo}\n\ntail`],
    ['an unknown line count', `head\n\n[652 KB cut; ${savedTo}\n\ntail`],
    ['an empty end', `head\n\n[lines 9-10 of 10 cut (1 byte); ${savedTo}`],
    ['an empty start', `[lines 1-2 of 10 cut (5 bytes); ${savedTo}\n\ntail`],
    ['an output file that stopped early', `head\n\n[lines 2-9 of 10 cut (2 KB); ${savedTo}\n\ntail\n\n[output file /native/shell/sh_1.out stopped early: EIO]`],
  ])('reads the native shell cut note with %s when v2 omits the structured pointer', (_case, text) => {
    expect(providerToolCall(AgentProvider.OPENCODE, shellResult(text), options)?.outputFilePaths).toEqual(['/native/shell/sh_1.out'])
  })

  it.each([
    { truncated: false, shellID: 'sh_1' },
    { truncated: true, shellID: 'other' },
    { truncated: true },
  ])('rejects an unverified cut note for %j', (metadata) => {
    const native = shellResult(`head\n\n[lines 2-9 of 10 cut (2 KB); ${savedTo}\n\ntail`, metadata)
    expect(providerToolCall(AgentProvider.OPENCODE, native, options)?.outputFilePaths).toBeUndefined()
  })

  it.each([
    ['an inline note', `head [lines 2-9 of 10 cut (2 KB); ${savedTo} tail`],
    ['the footer of an older shell', `tail\n\n[showing lines 10-20 of 20; ${savedTo}`],
    // The kept output can print a note of its own. Two notes that name different files leave the real one unknown.
    ['two notes that name different files', `[lines 1-2 of 3 cut (1 KB); full output saved to /forged/sh_1.out]\n\n[lines 2-9 of 10 cut (2 KB); ${savedTo}\n\ntail`],
  ])('reads no path from %s', (_case, text) => {
    expect(providerToolCall(AgentProvider.OPENCODE, shellResult(text), options)?.outputFilePaths).toBeUndefined()
  })

  it('reads one path from two notes that name the same file', () => {
    const native = shellResult(`[lines 1-2 of 3 cut (1 KB); ${savedTo}\n\n[lines 2-9 of 10 cut (2 KB); ${savedTo}\n\ntail`)
    expect(providerToolCall(AgentProvider.OPENCODE, native, options)?.outputFilePaths).toEqual(['/native/shell/sh_1.out'])
  })

  it('attaches the native pointer without reading or changing the inline result', () => {
    const before = JSON.stringify(frame)
    const call = providerToolCall(AgentProvider.OPENCODE, frame, options)
    expect(call?.outputFilePaths).toEqual(['/native/data/shell/shl_1/output'])
    expect(JSON.stringify(frame)).toBe(before)
  })

  it.each(['request', 'none', 'other'] as const)('omits paths from the %s side', (role) => {
    expect(outputFilePathFixture(AgentProvider.OPENCODE, frame, options)(frame, { role })).toEqual([])
  })

  it.each([
    'https://example.com/output',
    'file:///output',
    'relative/output',
    ' ',
    '/bad\0path',
  ])('rejects a non-filesystem pointer %j', (outputPath) => {
    const read = outputFilePathFixture(AgentProvider.OPENCODE, frame, options)
    expect(read({
      ...frame,
      data: {
        ...frame.data,
        metadata: { outputPath },
      },
    })).toEqual([])
  })
})
