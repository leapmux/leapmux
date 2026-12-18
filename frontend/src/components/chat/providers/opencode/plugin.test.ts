import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import './plugin'

describe('openCodePlugin', () => {
  const plugin = providerFor(AgentProvider.OPENCODE)

  // OpenCode reads WebM as video and M4A as audio or video by its brand, so neither is offered as audio.
  it('offers the audio formats that the native session sends as audio', () => {
    expect(plugin?.configuration?.attachments?.audio).toEqual([
      'audio/wav',
      'audio/mpeg',
      'audio/mp3',
      'audio/aac',
      'audio/ogg',
      'audio/flac',
    ])
  })

  // OpenCode leaves any other binary file out of the model request.
  it('offers the video formats that the native session sends as video as its only binary files', () => {
    expect(plugin?.configuration?.attachments?.binary).toEqual([
      'video/mp4',
      'video/mpeg',
      'video/quicktime',
      'video/x-msvideo',
      'video/x-flv',
      'video/webm',
      'video/x-ms-wmv',
      'video/3gpp',
    ])
  })

  it('registers native transcript and control capabilities', () => {
    expect(plugin?.transcript.classify(input({
      type: 'session.execution.succeeded',
      data: { sessionID: 'ses_1' },
    }))).toEqual({ kind: 'result_divider' })
    expect(plugin?.configuration?.planMode?.groupKey).toBe('primaryAgent')
    expect(plugin?.configuration?.supportsSubagentSend).toBe(true)
  })

  it('resolves native supplemental tool records before classification', () => {
    expect(plugin?.transcript.resolveMessage).toBeDefined()
    expect(plugin?.transcript.classify(input({
      type: 'session.tool.called',
      data: {
        sessionID: 'ses_1',
        assistantMessageID: 'msg_1',
        id: 'c',
        name: 'shell',
        input: { command: 'pwd' },
      },
    }))).toEqual({ kind: 'tool_use' })
  })

  it('reads a native opening without requesting another row', () => {
    expect((plugin?.transcript.needsRequest?.(input({
      type: 'session.tool.called',
      data: {
        sessionID: 'ses_1',
        assistantMessageID: 'msg_1',
        id: 'c',
        name: 'shell',
        input: { command: 'pwd' },
      },
    }))) ?? false).toBe(false)
    expect(plugin?.transcript.needsRequest?.(input({ type: 'unknown' })) ?? false).toBe(false)
  })
})
