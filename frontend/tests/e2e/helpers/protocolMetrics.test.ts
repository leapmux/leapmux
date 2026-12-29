import type { MessageInitShape } from '@bufbuild/protobuf'
import { create, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { InnerMessageSchema, InnerRpcResponseSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { protocolCounters } from './protocolMetrics'

function encode(kind: NonNullable<MessageInitShape<typeof InnerMessageSchema>['kind']>) {
  return toBinary(InnerMessageSchema, create(InnerMessageSchema, { kind }))
}

describe('protocolCounters', () => {
  it('ignores unrelated sockets and counts framed bytes in each direction', () => {
    const { summary, frame } = protocolCounters()
    frame('/other', 'received', new Uint8Array(4))
    expect(summary.sockets).toEqual({})
    frame(WS_CHANNEL_ROUTE, 'sent', new Uint8Array(0))
    frame(WS_CHANNEL_ROUTE, 'received', new Uint8Array(9))
    expect(summary.sockets).toEqual({
      [`sent ${WS_CHANNEL_ROUTE}`]: { count: 1, bytes: 0 },
      [`received ${WS_CHANNEL_ROUTE}`]: { count: 1, bytes: 9 },
    })
  })

  it('separates identical request numbers and drops late replies after disconnect and navigation', () => {
    const { session, summary } = protocolCounters()
    for (const channelId of ['channel-first', 'channel-second']) {
      const method = channelId === 'channel-first' ? 'ReadFile' : 'GetGitInfo'
      const plaintext = encode({ case: 'request', value: { method: `/service/${method}`, payload: new TextEncoder().encode('private') } })
      session({ type: 'send', channelId, correlationId: 1, plaintext, startsRequest: true })
      structuredClone(plaintext, { transfer: [plaintext.buffer] })
      expect(plaintext.byteLength).toBe(0)
    }
    const reply = { type: 'deliver', correlationId: 1, delivery: { case: 'response', value: create(InnerRpcResponseSchema) } } as const
    session({ ...reply, channelId: 'channel-second' })
    session({ type: 'close', channelId: 'channel-second' })
    session({ ...reply, channelId: 'channel-second' })
    session({ ...reply, channelId: 'channel-first' })
    expect(summary.responses).toEqual({ GetGitInfo: 1, ReadFile: 1 })
    expect(JSON.stringify(summary)).not.toMatch(/channel-first|channel-second|private|service/u)
    const next = protocolCounters()
    next.session({ ...reply, channelId: 'channel-first' })
    expect(next.summary.responses).toEqual({})
  })
})
