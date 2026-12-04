import type { DescMessage, DescMethodServerStreaming, MessageInitShape, MessageShape } from '@bufbuild/protobuf'
import type { Mock } from 'vitest'
import type { ChannelStream } from '~/lib/channel'
import { fromBinary, toBinary } from '@bufbuild/protobuf'
import { vi } from 'vitest'
import { deferred } from './async'

/** `ChannelManager.stream` for the one method that a fake channel serves. */
type OpenStream<I extends DescMessage, O extends DescMessage> = (
  channelId: string,
  method: DescMethodServerStreaming<I, O>,
  request: MessageInitShape<I>,
) => ChannelStream<I, O>

/**
 * One stream that a fake channel opened. The test drives it: it delivers each
 * frame, error, and end that the test states, and records each follow-up
 * request and each cancel.
 */
export interface FakeStream<I extends DescMessage, O extends DescMessage> {
  /** The request that opened the stream. */
  request: MessageInitShape<I>
  /** The stream as the code under test holds it. */
  handle: ChannelStream<I, O>
  /** Each follow-up request that the code under test sent. */
  send: Mock<(request: MessageInitShape<I>) => void>
  cancel: Mock<() => void>
  /**
   * Resolves once the code under test registered its message, error and end
   * listeners, so a test that awaits it delivers nothing to a missing listener.
   */
  ready: Promise<void>
  /** Deliver one response through its wire form, as a real channel stream does. */
  message: (response: MessageShape<O>) => void
  error: (error: Error) => void
  end: () => void
}

function fakeStream<I extends DescMessage, O extends DescMessage>(
  method: DescMethodServerStreaming<I, O>,
  request: MessageInitShape<I>,
  requestId: number,
): FakeStream<I, O> {
  type Handle = ChannelStream<I, O>
  let onMessage: Parameters<Handle['onMessage']>[0] | undefined
  let onError: Parameters<Handle['onError']>[0] | undefined
  let onEnd: Parameters<Handle['onEnd']>[0] | undefined
  const registered = deferred<void>()
  const noteRegistration = () => {
    if (onMessage && onError && onEnd)
      registered.resolve()
  }
  const send = vi.fn<(request: MessageInitShape<I>) => void>()
  const cancel = vi.fn<() => void>()
  const handle: Handle = {
    requestId,
    onMessage: (listener) => {
      onMessage = listener
      noteRegistration()
    },
    onError: (listener) => {
      onError = listener
      noteRegistration()
    },
    onEnd: (listener) => {
      onEnd = listener
      noteRegistration()
    },
    send,
    cancel,
  }
  return {
    request,
    handle,
    send,
    cancel,
    ready: registered.promise,
    message: (response) => {
      if (!onMessage)
        throw new Error('The test stream has no message listener.')
      onMessage(fromBinary(method.output, toBinary(method.output, response)))
    },
    error: (error) => {
      if (!onError)
        throw new Error('The test stream has no error listener.')
      onError(error)
    },
    end: () => {
      if (!onEnd)
        throw new Error('The test stream has no end listener.')
      onEnd()
    },
  }
}

/**
 * A channel that serves one streaming method, whose streams the test drives.
 * Each `stream` call opens a new `FakeStream`, so a test reads a reconnect as
 * the next stream. A call for another method throws, because the fake would
 * deliver the wrong message type.
 */
export function fakeStreamChannel<I extends DescMessage, O extends DescMessage>(method: DescMethodServerStreaming<I, O>) {
  const streams: Array<FakeStream<I, O>> = []
  const waiters = new Map<number, ReturnType<typeof deferred<FakeStream<I, O>>>>()
  const waiterAt = (index: number) => {
    let waiter = waiters.get(index)
    if (!waiter) {
      waiter = deferred<FakeStream<I, O>>()
      waiters.set(index, waiter)
    }
    return waiter
  }
  const channel = {
    getOrOpenChannel: vi.fn(async (_workerId: string) => 'native-channel'),
    stream: vi.fn<OpenStream<I, O>>((_channelId, opened, request) => {
      if (opened !== method)
        throw new Error(`The test channel serves ${method.name}, not ${opened.name}.`)
      const stream = fakeStream(method, request, streams.length + 1)
      waiterAt(streams.length).resolve(stream)
      streams.push(stream)
      return stream.handle
    }),
  }
  return {
    channel,
    /** Each stream that the code under test opened, in order. */
    streams,
    /**
     * Resolves with the stream at `index` once the code under test opened it
     * and registered its listeners.
     */
    opened: async (index = 0): Promise<FakeStream<I, O>> => {
      const stream = await waiterAt(index).promise
      await stream.ready
      return stream
    },
    /** The stream at `index`; throws when the code under test opened fewer. */
    at: (index: number): FakeStream<I, O> => {
      const stream = streams[index]
      if (!stream)
        throw new Error(`The code under test opened no stream at index ${index}.`)
      return stream
    },
    /** The stream that the code under test opened last; throws when it opened none. */
    last: (): FakeStream<I, O> => {
      const stream = streams.at(-1)
      if (!stream)
        throw new Error('The code under test opened no stream.')
      return stream
    },
  }
}

export type FakeStreamChannel<I extends DescMessage, O extends DescMessage> = ReturnType<typeof fakeStreamChannel<I, O>>
