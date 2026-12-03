import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerFor } from '../registry'
import './plugin'

const plugin = providerFor(AgentProvider.ANTIGRAVITY_CLI)!

describe('antigravity plugin metadata', () => {
  it('registers every capability', () => {
    expect(plugin.transcript.classify).toBeDefined()
    expect(plugin.transcript.extractRow).toBeDefined()
    expect(plugin.transcript.extractDivider).toBeDefined()
    expect(plugin.configuration?.attachments).toEqual({
      text: true,
      image: true,
      pdf: true,
      audio: true,
      binary: true,
    })
    expect(plugin.configuration?.supportsSubagentSend).toBe(true)
  })
})
