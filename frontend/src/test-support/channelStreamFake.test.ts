import type { FakeStreamChannel } from './channelStreamFake'
import type { WatchEventsResponse } from '~/generated/proto/leapmux/v1/watch_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { WatchEventsResponseSchema, WorkerWatchService } from '~/generated/proto/leapmux/v1/watch_pb'
import { settle } from './async'
import { fakeStreamChannel } from './channelStreamFake'

const WATCH_EVENTS = WorkerWatchService.method.watchEvents

/** Open one stream on `fake`, as the code under test does. */
function open(fake: FakeStreamChannel<typeof WATCH_EVENTS.input, typeof WATCH_EVENTS.output>, updateId: bigint) {
  return fake.channel.stream('native-channel', WATCH_EVENTS, { updateId })
}

describe('fakeStreamChannel', () => {
  it('opens a channel for any Worker', async () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)

    await expect(fake.channel.getOrOpenChannel('w-1')).resolves.toBe('native-channel')
    expect(fake.channel.getOrOpenChannel).toHaveBeenCalledExactlyOnceWith('w-1')
  })

  it('opens a new stream for each call, in order, with the request that opened it', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)

    const first = open(fake, 1n)
    const second = open(fake, 2n)

    expect(fake.streams).toHaveLength(2)
    expect(fake.at(0).handle).toBe(first)
    expect(fake.at(1).handle).toBe(second)
    expect(fake.last().handle).toBe(second)
    expect(fake.at(0).request).toEqual({ updateId: 1n })
    expect(fake.at(1).request).toEqual({ updateId: 2n })
    expect([first.requestId, second.requestId]).toEqual([1, 2])
  })

  // The fake decodes each response with the method's output type, so a stream
  // of another method would receive messages of the wrong type.
  it('refuses a stream of a method that it does not serve', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    const other = WorkerWatchService.method.watchSemanticEvents as unknown as typeof WATCH_EVENTS

    expect(() => fake.channel.stream('native-channel', other, {})).toThrow(`The test channel serves ${WATCH_EVENTS.name}, not ${other.name}.`)
    expect(fake.streams).toEqual([])
  })

  it('throws from at and last for a stream that the code under test did not open', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)

    expect(() => fake.last()).toThrow('The code under test opened no stream.')
    expect(() => fake.at(0)).toThrow('The code under test opened no stream at index 0.')
    open(fake, 1n)
    expect(() => fake.at(1)).toThrow('The code under test opened no stream at index 1.')
    expect(() => fake.at(-1)).toThrow('The code under test opened no stream at index -1.')
  })

  // A test that awaits `opened` must not deliver a frame to a listener that
  // the code under test has not registered yet.
  it('resolves opened only once the stream has its message, error and end listeners', async () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    let resolved = false
    const opened = fake.opened().then((stream) => {
      resolved = true
      return stream
    })

    const handle = open(fake, 1n)
    handle.onMessage(() => {})
    handle.onError(() => {})
    await settle()
    expect(resolved).toBe(false)

    handle.onEnd(() => {})
    expect(await opened).toBe(fake.at(0))
  })

  it('resolves opened for a later stream once the code under test opens it', async () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    const secondOpened = fake.opened(1)

    for (const updateId of [1n, 2n]) {
      const handle = open(fake, updateId)
      handle.onMessage(() => {})
      handle.onError(() => {})
      handle.onEnd(() => {})
    }

    expect(await secondOpened).toBe(fake.at(1))
    expect(await fake.opened(0)).toBe(fake.at(0))
  })

  // A real channel stream hands the listener a message that it decoded from
  // bytes, never the object that the sender built.
  it('delivers a message through its wire form', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    const handle = open(fake, 1n)
    const received: WatchEventsResponse[] = []
    handle.onMessage(message => received.push(message))
    const sent = create(WatchEventsResponseSchema, {
      event: {
        case: 'terminalEvent',
        value: {
          terminalId: 't-1',
          event: {
            case: 'data',
            value: {
              data: new Uint8Array([1, 2, 3]),
              endOffset: 3n,
            },
          },
        },
      },
    })

    fake.at(0).message(sent)

    expect(received).toHaveLength(1)
    expect(received[0]).toEqual(sent)
    expect(received[0]).not.toBe(sent)
  })

  it('delivers an error and an end to their listeners', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    const handle = open(fake, 1n)
    const onError = vi.fn()
    const onEnd = vi.fn()
    handle.onError(onError)
    handle.onEnd(onEnd)
    const failure = new Error('the channel closed')

    fake.at(0).error(failure)
    fake.at(0).end()

    expect(onError).toHaveBeenCalledExactlyOnceWith(failure)
    expect(onEnd).toHaveBeenCalledOnce()
  })

  // A delivery to a missing listener would vanish, and the test would pass
  // for a stream that the code under test never listened to.
  it('throws for a delivery to a listener that the code under test did not register', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    open(fake, 1n)
    const stream = fake.at(0)

    expect(() => stream.message(create(WatchEventsResponseSchema))).toThrow('The test stream has no message listener.')
    expect(() => stream.error(new Error('the channel closed'))).toThrow('The test stream has no error listener.')
    expect(() => stream.end()).toThrow('The test stream has no end listener.')
  })

  it('records each follow-up request and each cancel of a stream', () => {
    const fake = fakeStreamChannel(WATCH_EVENTS)
    const first = open(fake, 1n)
    const second = open(fake, 2n)

    first.send({ updateId: 3n })
    second.cancel()

    expect(fake.at(0).send).toHaveBeenCalledExactlyOnceWith({ updateId: 3n })
    expect(fake.at(0).cancel).not.toHaveBeenCalled()
    expect(fake.at(1).send).not.toHaveBeenCalled()
    expect(fake.at(1).cancel).toHaveBeenCalledOnce()
  })
})
