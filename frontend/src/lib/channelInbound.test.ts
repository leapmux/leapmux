import type { InboundChannel } from './channelInbound'
import type { ChannelDelivery } from './channelSessionProtocol'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import {
  ChannelClass,
  ChannelMessageFlags,
  ChannelMessageSchema,
  InnerRpcResponseSchema,
  InnerStreamMessageSchema,
} from '~/generated/proto/leapmux/v1/channel_pb'
import { ChannelError } from './channelError'
import { ChannelInbound } from './channelInbound'
import { ChannelRpcMux } from './channelRpc'

function makeChannel(overrides?: Partial<InboundChannel>): InboundChannel {
  return {
    channelId: 'ch-1',
    workerId: 'w1',
    channelClass: ChannelClass.CONTROL,
    pendingRequests: new Map(),
    streamListeners: new Map(),
    nextRequestId: 1,
    state: 'verified',
    ...overrides,
  }
}

function makeInbound(ch: InboundChannel) {
  const rpc = new ChannelRpcMux({
    send: () => {},
    release: () => {},
    onSendFailure: () => {},
    rpcTimeoutFn: () => 50,
    notifyError: () => {},
    safeCall: (fn) => {
      try {
        fn()
      }
      catch { /* isolate */ }
    },
  })
  const forwardInbound = vi.fn()
  const closedByPeer = vi.fn()
  const inbound = new ChannelInbound({
    getChannel: id => id === ch.channelId
      ? ch
      : undefined,
    rpc,
    session: { forwardInbound },
    closedByPeer,
  })
  return { inbound, forwardInbound, closedByPeer }
}

function frame(flags: ChannelMessageFlags, channelId = 'ch-1') {
  return create(ChannelMessageSchema, {
    channelId,
    ciphertext: new Uint8Array([1, 2, 3]),
    flags,
  })
}

function responseDelivery(): ChannelDelivery {
  return {
    case: 'response',
    value: create(InnerRpcResponseSchema, { result: { case: 'payload', value: new Uint8Array([7]) } }),
  }
}

function streamDelivery(): ChannelDelivery {
  return { case: 'stream', value: create(InnerStreamMessageSchema, { payload: new Uint8Array([8]) }) }
}

describe('ChannelInbound handleMessage', () => {
  it('calls closedByPeer for a CLOSE frame, and forwards nothing', () => {
    const ch = makeChannel()
    const { inbound, forwardInbound, closedByPeer } = makeInbound(ch)

    inbound.handleMessage('ch-1', create(ChannelMessageSchema, {
      channelId: 'ch-1',
      flags: ChannelMessageFlags.CLOSE,
    }), ChannelClass.CONTROL)

    expect(closedByPeer).toHaveBeenCalledExactlyOnceWith('ch-1')
    expect(forwardInbound).not.toHaveBeenCalled()
  })

  it('forwards a frame to the cipher when it has a payload', () => {
    const { inbound, forwardInbound, closedByPeer } = makeInbound(makeChannel())
    const withPayload = frame(ChannelMessageFlags.CLOSE)

    inbound.handleMessage('ch-1', withPayload, ChannelClass.CONTROL)

    expect(forwardInbound).toHaveBeenCalledExactlyOnceWith('ch-1', withPayload)
    expect(closedByPeer).not.toHaveBeenCalled()
  })

  it('ignores frames for unknown channel ids', () => {
    const ch = makeChannel()
    const { inbound, forwardInbound, closedByPeer } = makeInbound(ch)

    inbound.handleMessage('missing', frame(ChannelMessageFlags.UNSPECIFIED, 'missing'), ChannelClass.CONTROL)
    inbound.handleMessage('missing', create(ChannelMessageSchema, {
      channelId: 'missing',
      flags: ChannelMessageFlags.CLOSE,
    }), ChannelClass.CONTROL)

    expect(forwardInbound).not.toHaveBeenCalled()
    expect(closedByPeer).not.toHaveBeenCalled()
  })

  it('forwards a data frame unchanged to the session worker', () => {
    const ch = makeChannel()
    const { inbound, forwardInbound } = makeInbound(ch)
    const more = frame(ChannelMessageFlags.MORE)
    const final = frame(ChannelMessageFlags.UNSPECIFIED)

    inbound.handleMessage('ch-1', more, ChannelClass.CONTROL)
    inbound.handleMessage('ch-1', final, ChannelClass.CONTROL)

    expect(forwardInbound.mock.calls).toEqual([
      ['ch-1', more],
      ['ch-1', final],
    ])
  })

  it.each([
    { own: ChannelClass.CONTROL, source: ChannelClass.MEDIA },
    { own: ChannelClass.MEDIA, source: ChannelClass.CONTROL },
  ] as const)('drops the data and the CLOSE of a class $own channel that arrive on the relay of class $source', ({ own, source }) => {
    const { inbound, forwardInbound, closedByPeer } = makeInbound(makeChannel({ channelClass: own }))

    inbound.handleMessage('ch-1', frame(ChannelMessageFlags.UNSPECIFIED), source)
    inbound.handleMessage('ch-1', create(ChannelMessageSchema, {
      channelId: 'ch-1',
      flags: ChannelMessageFlags.CLOSE,
    }), source)

    expect(forwardInbound).not.toHaveBeenCalled()
    expect(closedByPeer).not.toHaveBeenCalled()
  })
})

describe('ChannelInbound deliver', () => {
  it('routes a response to its pending request', () => {
    const ch = makeChannel()
    const { inbound } = makeInbound(ch)
    const resolve = vi.fn()
    ch.pendingRequests.set(3, {
      resolve,
      reject: () => {},
    })

    inbound.deliver('ch-1', 3, responseDelivery())

    expect(resolve).toHaveBeenCalledExactlyOnceWith(new Uint8Array([7]))
    expect(ch.pendingRequests.has(3)).toBe(false)
  })

  it('routes a stream message to its listener', () => {
    const ch = makeChannel()
    const { inbound } = makeInbound(ch)
    const onMessage = vi.fn()
    ch.streamListeners.set(5, {
      onMessage,
      onEnd: () => {},
      onError: () => {},
    })

    inbound.deliver('ch-1', 5, streamDelivery())

    expect(onMessage).toHaveBeenCalledOnce()
    expect(onMessage.mock.calls[0]![0].payload).toEqual(new Uint8Array([8]))
  })

  it('drops a message for a closed or a missing channel', () => {
    const ch = makeChannel({ state: 'closed' })
    const { inbound } = makeInbound(ch)
    const resolve = vi.fn()
    ch.pendingRequests.set(3, {
      resolve,
      reject: () => {},
    })

    inbound.deliver('ch-1', 3, responseDelivery())
    inbound.deliver('missing', 3, responseDelivery())

    expect(resolve).not.toHaveBeenCalled()
    expect(ch.pendingRequests.has(3)).toBe(true)
  })
})

describe('ChannelInbound reassemblyFailed', () => {
  it('rejects the pending request with a client error that carries the message', async () => {
    const ch = makeChannel()
    const { inbound } = makeInbound(ch)
    const reject = vi.fn()
    ch.pendingRequests.set(3, {
      resolve: () => {},
      reject,
    })

    inbound.reassemblyFailed('ch-1', 3, 'too many incomplete chunked messages')

    expect(reject).toHaveBeenCalledOnce()
    const err = reject.mock.calls[0]![0] as ChannelError
    expect(err).toBeInstanceOf(ChannelError)
    expect(err.source).toBe('client')
    expect(err.message).toBe('too many incomplete chunked messages')
    expect(ch.pendingRequests.has(3)).toBe(false)
  })

  it('errors a stream listener that waits on the id', () => {
    const ch = makeChannel()
    const { inbound } = makeInbound(ch)
    const onError = vi.fn()
    ch.streamListeners.set(4, {
      onMessage: () => {},
      onEnd: () => {},
      onError,
    })

    inbound.reassemblyFailed('ch-1', 4, 'chunked message too large: 60 bytes exceeds 50 byte limit')

    expect(onError).toHaveBeenCalledOnce()
    expect(onError.mock.calls[0]![0]).toMatchObject({ source: 'client', message: 'chunked message too large: 60 bytes exceeds 50 byte limit' })
  })

  it('does nothing for a missing channel', () => {
    const ch = makeChannel()
    const { inbound } = makeInbound(ch)
    expect(() => inbound.reassemblyFailed('missing', 3, 'too many incomplete chunked messages')).not.toThrow()
  })
})
