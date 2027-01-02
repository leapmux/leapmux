import type { Page } from '@playwright/test'
import { fromBinary } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { decodeProxyResponse } from '~/api/proxyResponse'
import { RelayReadBatchResponseSchema, RelayReadResponseSchema } from '../../../src/generated/proto/leapmux/desktop/v1/frame_pb'
import { encodeDesktopProxyResponse, encodeDesktopRelayRead, installDesktopBridgeMock } from './desktopProxyMock'

describe('encodeDesktopProxyResponse', () => {
  it('returns raw ProxyHttpResponse protobuf bytes', () => {
    const body = new TextEncoder().encode('hub response')

    const decoded = decodeProxyResponse(encodeDesktopProxyResponse({
      status: 200,
      headers: {
        'content-type': [
          'application/proto',
        ],
      },
      body: body.buffer,
    }))

    expect(decoded.status).toBe(200)
    expect(decoded.headers).toEqual({
      'content-type': [
        'application/proto',
      ],
    })
    expect([...decoded.body]).toEqual([...body])
  })
})

describe('encodeDesktopRelayRead', () => {
  it('returns an acknowledged relay item with its cursor', () => {
    const decoded = fromBinary(
      RelayReadResponseSchema,
      new Uint8Array(encodeDesktopRelayRead(17n, {
        data: new Uint8Array([1, 2, 3]),
      })),
    )

    expect(decoded.cursor).toBe(17n)
    expect(decoded.item.case).toBe('data')
    expect(decoded.item.value).toEqual(new Uint8Array([1, 2, 3]))
  })

  it('preserves an acknowledged close item', () => {
    const decoded = fromBinary(
      RelayReadResponseSchema,
      new Uint8Array(encodeDesktopRelayRead(18n, {
        close: {
          code: 1006,
          reason: 'relay overflow',
          wasClean: false,
        },
      })),
    )

    expect(decoded.cursor).toBe(18n)
    expect(decoded.item.case).toBe('close')
    expect(decoded.item.value).toEqual(expect.objectContaining({
      code: 1006,
      reason: 'relay overflow',
      wasClean: false,
    }))
  })
})

describe('installDesktopBridgeMock', () => {
  /** A WebSocket that the test drives: it opens at once and records what the relay sends. */
  class FakeSocket extends EventTarget {
    static opened: FakeSocket[] = []
    binaryType = ''
    closed = false
    readonly sent: Uint8Array[] = []

    constructor(readonly url: string, readonly protocols: string[]) {
      super()
      FakeSocket.opened.push(this)
      queueMicrotask(() => this.dispatchEvent(new Event('open')))
    }

    send(data: Uint8Array): void {
      this.sent.push(data)
    }

    close(): void {
      this.closed = true
    }

    receive(...data: number[]): void {
      this.dispatchEvent(new MessageEvent('message', { data: Uint8Array.from(data).buffer }))
    }
  }

  /** Run the init script of the mock against a window of this test, and return the native `invoke`. */
  async function installBridge() {
    const win: Record<string, unknown> = { location: { protocol: 'http:', host: 'hub.test' } }
    vi.stubGlobal('window', win)
    vi.stubGlobal('WebSocket', FakeSocket)
    FakeSocket.opened = []
    const page = {
      exposeFunction: async (name: string, handler: unknown) => { win[name] = handler },
      addInitScript: async (script: (arg: unknown) => void, arg: unknown) => script(arg),
    }
    await installDesktopBridgeMock(page as unknown as Page)
    return (win.__TAURI_INTERNALS__ as { invoke: (command: string, args?: unknown) => Promise<unknown> }).invoke
  }

  const readBatch = async (invoke: Awaited<ReturnType<typeof installBridge>>, relayId: number, afterCursor: string) =>
    fromBinary(RelayReadBatchResponseSchema, Uint8Array.from(await invoke('read_media_relay_batch', { relayId, afterCursor }) as number[])).items

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('relays media frames in batches over the media WebSocket', async () => {
    const invoke = await installBridge()
    await invoke('open_media_relay', { relayId: 7 })
    const socket = FakeSocket.opened[0]!
    expect(socket.url).toBe('ws://hub.test/ws/channel-media')
    expect(socket.protocols).toEqual(['channel-media-relay'])

    await invoke('send_media_message', Uint8Array.from([9, 8]))
    expect(socket.sent).toEqual([Uint8Array.from([9, 8])])

    // The read waits for a frame, and the next read returns every frame that arrived in the meantime.
    const waiting = readBatch(invoke, 7, '0')
    socket.receive(1)
    expect((await waiting).map(item => [item.cursor, item.item.value])).toEqual([[1n, Uint8Array.from([1])]])
    socket.receive(2)
    socket.dispatchEvent(new CloseEvent('close', { code: 1001, reason: 'gone', wasClean: true }))
    const rest = await readBatch(invoke, 7, '1')
    expect(rest.map(item => [item.cursor, item.item.case])).toEqual([[2n, 'data'], [3n, 'close']])
    expect(rest[1]!.item.value).toMatchObject({ code: 1001, reason: 'gone', wasClean: true })
  })

  it('closes only the media relay that the command addresses, and ends its waiting read', async () => {
    const invoke = await installBridge()
    await invoke('open_channel_relay', { relayId: 1 })
    await invoke('open_media_relay', { relayId: 2 })
    const [channel, media] = FakeSocket.opened
    await invoke('close_media_relay', { relayId: 1 })
    expect(media!.closed).toBe(false)
    const waiting = readBatch(invoke, 2, '0')
    await invoke('close_media_relay', { relayId: 2 })
    expect(media!.closed).toBe(true)
    expect(channel!.closed).toBe(false)
    await expect(waiting).rejects.toThrow('closed or superseded')
  })

  it('returns one item for each read of the channel relay', async () => {
    const invoke = await installBridge()
    await invoke('open_channel_relay', { relayId: 3 })
    FakeSocket.opened[0]!.receive(4)
    FakeSocket.opened[0]!.receive(5)
    const read = async (afterCursor: string) => fromBinary(RelayReadResponseSchema, Uint8Array.from(await invoke('read_channel_relay', { relayId: 3, afterCursor }) as number[]))
    expect((await read('0')).item.value).toEqual(Uint8Array.from([4]))
    expect((await read('1')).item.value).toEqual(Uint8Array.from([5]))
  })
})
