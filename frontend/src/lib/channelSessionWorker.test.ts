import type { SessionCommand, SessionEvent } from './channelSessionProtocol'
import type { MediaPortMessage } from './media/mediaDecoderEndpoint'
import { create, toBinary } from '@bufbuild/protobuf'
import { p521 } from '@noble/curves/nist.js'
import { ml_kem1024 } from '@noble/post-quantum/ml-kem.js'
import { IDBKeyRange } from 'fake-indexeddb'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  ChannelMessageFlags,
  EncryptionMode,
  InnerMessageSchema,
  InnerStreamMessageSchema,
} from '~/generated/proto/leapmux/v1/channel_pb'
import { ComputerEventSchema, ComputerSessionStatus, WorkerComputerService } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { sealFrame } from '~/test-support/channelFrames'
import { useTestStorage } from '~/test-support/persistentStorage'
import {
  acceptingKeyPins,
  ChannelManagerTestHarness,
  createMockTransport,
  encodeCloseMessage,
  encodeWireMessage,
  mockHandshake1,
  mockHandshake2,
  MockWebSocket,
  newTestChannelManager,
  sessions,
  settleChannelSessions,
} from './channel.test-support'
import { yieldToEventLoop } from './workSlices'

useTestStorage()

/** The message handler of the test's global scope, before the worker module replaced it. */
const scopeMessageHandler = globalThis.onmessage

/**
 * Load the worker module afresh, with the `postMessage` and the `close` of a
 * worker's global scope stubbed, and return the stubs and its message handler.
 */
async function loadWorker() {
  const posted = vi.fn()
  const close = vi.fn()
  vi.stubGlobal('postMessage', posted)
  vi.stubGlobal('close', close)
  vi.resetModules()
  await import('./channelSessionWorker')
  const onmessage = globalThis.onmessage as (event: MessageEvent<SessionCommand>) => void
  return {
    posted,
    close,
    send: (command: SessionCommand) => onmessage(new MessageEvent('message', { data: command })),
  }
}

afterEach(() => {
  globalThis.onmessage = scopeMessageHandler
  vi.unstubAllGlobals()
})

describe('channelSessionWorker', () => {
  it('answers a command of the main thread through postMessage, and transfers the buffers of the event', async () => {
    const worker = await loadWorker()

    worker.send({
      type: 'beginHandshake',
      workerId: 'worker-1',
      requestId: 3,
      mode: EncryptionMode.POST_QUANTUM,
      keys: {
        p521PublicKey: p521.getPublicKey(p521.utils.randomSecretKey(), false),
        mlkemPublicKey: ml_kem1024.keygen().publicKey,
        slhdsaPublicKey: new Uint8Array(64),
      },
    })

    expect(worker.posted).toHaveBeenCalledOnce()
    const [event, options] = worker.posted.mock.calls[0]! as [SessionEvent, StructuredSerializeOptions]
    expect(event).toMatchObject({ type: 'handshakeBegun', requestId: 3 })
    const { message1 } = event as Extract<SessionEvent, { type: 'handshakeBegun' }>
    expect(message1.byteLength).toBeGreaterThan(0)
    expect(options).toEqual({
      transfer: [message1.buffer],
    })
  })

  it('stops the worker on shutdown, and answers nothing after it', async () => {
    const worker = await loadWorker()

    worker.send({ type: 'shutdown' })
    worker.send({ type: 'ensureReady', requestId: 4, channelId: 'ch-1' })

    expect(worker.close).toHaveBeenCalledOnce()
    expect(worker.posted).not.toHaveBeenCalled()
  })
})

describe('media channel isolation and session-worker media demux', () => {
  beforeEach(() => {
    vi.stubGlobal('IDBKeyRange', IDBKeyRange)
  })

  function sealStream(channelId: string, correlationId: number, msg: { payload?: Uint8Array, end?: boolean }): ArrayBuffer {
    const pair = sessions.get(channelId)!
    const envelope = create(InnerMessageSchema, {
      kind: {
        case: 'stream',
        value: create(InnerStreamMessageSchema, {
          payload: msg.payload ?? new Uint8Array(0),
          end: msg.end ?? false,
        }),
      },
    })
    const ciphertext = sealFrame(
      pair.responder.send,
      channelId,
      BigInt(correlationId),
      ChannelMessageFlags.UNSPECIFIED,
      toBinary(InnerMessageSchema, envelope),
    )
    return encodeWireMessage(channelId, ciphertext)
  }

  it('isolates media relay drains and mismatched CLOSE frames from control channels, and demuxes media packets + clearFrame fences in order', async () => {
    sessions.clear()
    const ctrlWs = new MockWebSocket()
    const mediaWs = new MockWebSocket()
    const transport = createMockTransport(ctrlWs, { mediaWs })
    const mgr = newTestChannelManager(transport, {
      keyPins: acceptingKeyPins(),
      installWakeListener: false,
      session: {
        handshake1: mockHandshake1,
        handshake2: mockHandshake2,
        idleRekeyIntervalMs: 0,
      },
    })
    const harness = new ChannelManagerTestHarness()
    harness.mockWs = ctrlWs

    try {
      // Open one control channel on ctrlWs and one media channel on mediaWs for the same Worker.
      const ctrlOpen = mgr.getOrOpenChannel('w-1')
      await ctrlWs.waitForOpenListener()
      ctrlWs.simulateOpen()
      await harness.simulatePingAccept(ctrlWs)
      const ctrlChannelId = await ctrlOpen

      const mediaOpen = mgr.getOrOpenMediaChannel('w-1')
      await mediaWs.waitForOpenListener()
      mediaWs.simulateOpen()
      await harness.simulatePingAccept(mediaWs)
      const mediaChannelId = await mediaOpen

      expect(mediaChannelId).not.toBe(ctrlChannelId)
      expect(mgr.isOpen(ctrlChannelId)).toBe(true)
      expect(mgr.isOpen(mediaChannelId)).toBe(true)

      // Mismatched-class CLOSE frame arriving on mediaWs targeting ctrlChannelId must be ignored!
      mediaWs.simulateMessage(encodeCloseMessage(ctrlChannelId))
      await settleChannelSessions()
      expect(mgr.isOpen(ctrlChannelId)).toBe(true)

      // Start WatchComputer stream on mediaChannelId and register a MessageChannel port.
      const { port1: decoderPort, port2: sessionPort } = new MessageChannel()
      const receivedOnPort: MediaPortMessage[] = []
      decoderPort.onmessage = (ev: MessageEvent<MediaPortMessage>) => {
        receivedOnPort.push(ev.data)
      }

      const mainThreadEvents: Array<ReturnType<typeof create<typeof ComputerEventSchema>>> = []
      const stream = mgr.stream(mediaChannelId, WorkerComputerService.method.watchComputer, { tabId: 'tab-cu' })
      mgr.registerMediaStream(mediaChannelId, stream.requestId, 'computer', 5, sessionPort)
      stream.onMessage(ev => mainThreadEvents.push(ev))
      await settleChannelSessions()

      // 1. Send a MediaVideoFrame -> heavy payload transfers to decoderPort, main thread gets stripped metadata.
      const videoEv = toBinary(ComputerEventSchema, create(ComputerEventSchema, {
        event: {
          case: 'media',
          value: {
            packet: {
              case: 'video',
              value: {
                seq: 1n,
                codec: MediaCodec.JPEG,
                encodedWidth: 800,
                encodedHeight: 600,
                sessionGeneration: 1n,
                data: new Uint8Array([0xFF, 0xD8, 0xFF, 0xD9]),
              },
            },
          },
        },
      }))
      mediaWs.simulateMessage(sealStream(mediaChannelId, stream.requestId, { payload: videoEv }))

      // 2. Send an in-band ComputerClearFrameEvent (gen 2) -> clearFrame with minGeneration=2n and NO minStreamEpoch bump.
      const clearEv = toBinary(ComputerEventSchema, create(ComputerEventSchema, {
        event: {
          case: 'clearFrame',
          value: { sessionGeneration: 2n },
        },
      }))
      mediaWs.simulateMessage(sealStream(mediaChannelId, stream.requestId, { payload: clearEv }))

      // 3. Send non-ACTIVE ComputerState (AWAITING_HANDBACK, gen 3) -> clearFrame with minGeneration=3n and NO minStreamEpoch bump.
      const pausedEv = toBinary(ComputerEventSchema, create(ComputerEventSchema, {
        event: {
          case: 'state',
          value: { tabId: 'tab-cu', status: ComputerSessionStatus.AWAITING_HANDBACK, sessionGeneration: 3n },
        },
      }))
      mediaWs.simulateMessage(sealStream(mediaChannelId, stream.requestId, { payload: pausedEv }))

      // 4. Stream end -> clearFrame advancing minStreamEpoch = streamEpoch + 1 (= 6).
      mediaWs.simulateMessage(sealStream(mediaChannelId, stream.requestId, { end: true }))

      await settleChannelSessions()
      await yieldToEventLoop()
      await yieldToEventLoop()

      expect(receivedOnPort).toHaveLength(4)
      expect(receivedOnPort[0]).toMatchObject({ type: 'packet', streamEpoch: 5 })
      expect(receivedOnPort[1]).toEqual({ type: 'clearFrame', minGeneration: 2n })
      expect(receivedOnPort[2]).toEqual({ type: 'clearFrame', minGeneration: 3n })
      expect(receivedOnPort[3]).toEqual({ type: 'clearFrame', minStreamEpoch: 6 })

      // Main thread received stripped video metadata (0-byte data) plus clearFrame and state.
      expect(mainThreadEvents).toHaveLength(3)
      const firstEv = mainThreadEvents[0]!
      expect(firstEv.event.case).toBe('media')
      if (firstEv.event.case === 'media' && firstEv.event.value.packet.case === 'video') {
        expect(firstEv.event.value.packet.value.seq).toBe(1n)
        expect(firstEv.event.value.packet.value.data.byteLength).toBe(0)
      }

      // Closing mediaWs drains ONLY mediaChannelId; ctrlChannelId stays open and unaffected!
      mediaWs.simulateClose()
      await settleChannelSessions()
      expect(mgr.isOpen(mediaChannelId)).toBe(false)
      expect(mgr.isOpen(ctrlChannelId)).toBe(true)

      decoderPort.close()
    }
    finally {
      mgr.closeAll()
    }
  })
})
