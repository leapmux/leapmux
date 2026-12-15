import type { MessageInitShape } from '@bufbuild/protobuf'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { frameBytes } from '../../../src/lib/channelFraming'
import { closeAllUserEventsSubscriptions, getUserEventsSubscription } from './layoutSync'

const hubUrl = 'http://layout-hub.test'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

/** A `/ws/userevents` socket that the test feeds with framed events, as the hub sends them. */
class FakeUserEventsSocket {
  static opened: FakeUserEventsSocket[] = []
  binaryType = ''
  private readonly listeners = new Map<string, Array<(event: unknown) => void>>()

  constructor(readonly url: string) {
    FakeUserEventsSocket.opened.push(this)
  }

  addEventListener(type: string, listener: (event: unknown) => void): void {
    this.listeners.set(type, [
      ...(this.listeners.get(type) ?? []),
      listener,
    ])
  }

  close(): void {
    this.emit('close', {})
  }

  /** Deliver one framed event in a binary message. */
  send(event: MessageInitShape<typeof WatchUserEventSchema>): void {
    const bytes = frameBytes(toBinary(WatchUserEventSchema, create(WatchUserEventSchema, event)))
    this.emit('message', {
      data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength),
    })
  }

  private emit(type: string, event: unknown): void {
    for (const listener of this.listeners.get(type) ?? [])
      listener(event)
  }
}

describe('getUserEventsSubscription', () => {
  afterEach(async () => {
    await closeAllUserEventsSubscriptions()
    FakeUserEventsSocket.opened = []
  })

  it('reads the root node of a new workspace from the layout delta frame', async () => {
    vi.stubGlobal('WebSocket', FakeUserEventsSocket)
    const opening = getUserEventsSubscription(hubUrl, 'leapmux-session=create-workspace')
    const socket = FakeUserEventsSocket.opened[0]
    if (!socket)
      throw new Error('The subscription opened no socket.')
    expect(socket.url).toBe('ws://layout-hub.test/ws/userevents')
    socket.send({
      event: {
        case: 'bootstrap',
        value: { rev: 3n },
      },
    })
    const subscription = await opening
    const root = subscription.awaitRootNodeId('ws-new')
    socket.send({
      event: {
        case: 'delta',
        value: {
          rev: 4n,
          layout: {
            userId: 'user-1',
            rev: 4n,
            workspaces: [
              { workspaceId: 'ws-new', rootNodeId: 'root-new' },
            ],
          },
        },
      },
    })
    await expect(root).resolves.toBe('root-new')
    expect(subscription.currentRev()).toBe(4n)
  })
})
