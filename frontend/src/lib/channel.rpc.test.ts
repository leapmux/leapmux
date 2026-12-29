import type { DescMessage, MessageShape } from '@bufbuild/protobuf'
import type { ChannelManager } from './channel'
import type { Session } from './noise'
import type { ChannelMessage } from '~/generated/proto/leapmux/v1/channel_pb'
import type { LoggerCapture } from '~/test-support/loggerCapture'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MAX_CHUNK_SIZE } from '~/generated/contracts/wire'
import {
  ChannelMessageFlags,
  InnerMessageSchema,
  InnerRpcRequestSchema,
  InnerRpcResponseSchema,
} from '~/generated/proto/leapmux/v1/channel_pb'
import { StatFileRequestSchema, StatFileResponseSchema, WorkerFileService } from '~/generated/proto/leapmux/v1/file_pb'
import { WatchEventsRequestSchema, WatchEventsResponseSchema, WorkerWatchService } from '~/generated/proto/leapmux/v1/watch_pb'
import { WorkerSystemService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { settle } from '~/test-support/async'
import { openFrame, sealFrame } from '~/test-support/channelFrames'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { useTestStorage } from '~/test-support/persistentStorage'
import {
  agePastMaxAge,
  channelInternals,
  ChannelManagerTestHarness,
  createMockTransport,
  decodeWireMessage,
  encodeCloseMessage,
  encodeWireMessage,
  FIRST_TEST_REQUEST_ID,
  mockHandshake1,
  mockHandshake2,
  MockWebSocket,
  newTestChannelManager,
  sessions,
  sessionStateOf,
} from './channel.test-support'
import { ChannelError } from './channelError'
import { readWorkerKeyPin } from './keyPinStore'

vi.mock('@bufbuild/protobuf', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@bufbuild/protobuf')>()
  return { ...actual, fromBinary: vi.fn(actual.fromBinary) }
})

function sealWorker(session: Session, channelId: string, correlationId: bigint, flags: number, plaintext: Uint8Array): Uint8Array {
  return sealFrame(session.send, channelId, correlationId, flags, plaintext)
}

function openWorker(session: Pick<Session, 'receive'>, frame: Pick<ChannelMessage, 'channelId' | 'flags' | 'ciphertext'>): Uint8Array {
  return openFrame(session.receive, frame).chunk
}

// The pin decisions these opens make commit through the pin gateway, which
// needs somewhere to persist them.
useTestStorage()

describe('ChannelManager call', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  // Dropping a message must not desync the session.
  //
  // correlation_id is uint64 on the wire but a plain number in this client, so the
  // decode boundary refuses an id past the exact-integer range rather than rounding
  // it onto some other request's handler. That refusal is defensive -- a rounded id
  // is >= 2^53 and could only collide with an allocated id after ~450,000 years of
  // saturated traffic -- but WHERE it happens is not: Noise nonces are implicit and
  // sequential, so returning before the decrypt leaves this side's receive nonce
  // behind the peer's send nonce and every later message fails to decrypt.
  //
  // That is what this pins: the second half (a normal response still routes after
  // the drop) fails if the check is hoisted above the decrypt.
  it('stays usable after dropping a message with an out-of-range correlation id', async () => {
    const channelId = await h.openTestChannel('w1')
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array())
    const pair = sessions.get(channelId)!

    // 2^53 + 1 is not exactly representable and rounds DOWN onto 2^53, so a naive
    // Number() conversion would hand it to a live handler.
    const unsafeId = BigInt(Number.MAX_SAFE_INTEGER) + 1n
    const resp = create(InnerRpcResponseSchema, {
      result: {
        case: 'payload',
        value: new Uint8Array([9]),
      },
    })
    const envelope = create(InnerMessageSchema, {
      kind: { case: 'response', value: resp },
    })
    const ct = sealWorker(pair.responder, channelId, unsafeId, ChannelMessageFlags.UNSPECIFIED, toBinary(InnerMessageSchema, envelope))
    let settled = false
    void callPromise.then(() => {
      settled = true
    }, () => {
      settled = true
    })
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct))
    await h.settle()

    // The pending call is untouched: not resolved, not rejected.
    expect(settled).toBe(false)

    // ...and the real response still routes.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([4, 5, 6]))
    await expect(callPromise).resolves.toEqual(new Uint8Array([4, 5, 6]))
  })

  it('should send a request and receive a response', async () => {
    const channelId = await h.openTestChannel('w1')
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array([1, 2, 3]))
    await h.settle()

    const requestSentIndex = h.mockWs.sent.length - 1

    // Decrypt and verify the sent message.
    const sentFrame = h.mockWs.sent[requestSentIndex]
    if (sentFrame === undefined)
      throw new Error('expected a sent request frame')
    const sentMsg = decodeWireMessage(sentFrame)
    expect(sentMsg.channelId).toBe(channelId)
    const pair = sessions.get(channelId)!
    const sentPlaintext = openWorker(pair.responder, sentMsg)
    const sentEnvelope = fromBinary(InnerMessageSchema, sentPlaintext)
    expect(sentEnvelope.kind.case).toBe('request')
    const sentReq = fromBinary(InnerRpcRequestSchema, toBinary(InnerRpcRequestSchema, sentEnvelope.kind.value as any))
    expect(sentReq.method).toBe('TestMethod')
    expect(sentReq.payload).toEqual(new Uint8Array([1, 2, 3]))
    expect(Number(sentMsg.correlationId)).toBe(FIRST_TEST_REQUEST_ID)

    // Send a response from the worker.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([4, 5, 6]))

    const resp = await callPromise
    expect(resp).toEqual(new Uint8Array([4, 5, 6]))
  })

  it('should reject on error response', async () => {
    const channelId = await h.openTestChannel('w1')
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array())
    // Attach the expectation first: the call rejects while the reply settles.
    const rejected = expect(callPromise).rejects.toThrow('something went wrong')

    await h.sendErrorResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, 'something went wrong')

    await rejected
  })

  it('should reject if channel is not open', async () => {
    await expect(h.mgr.call('nonexistent', 'Test', new Uint8Array())).rejects.toThrow('channel not open')
  })

  it('should reject if channel is closed', async () => {
    const channelId = await h.openTestChannel('w1')
    await h.mgr.closeChannel(channelId)
    await expect(h.mgr.call(channelId, 'Test', new Uint8Array())).rejects.toThrow('channel not open')
  })

  // The message alone is not what a caller reads. A background load that fails
  // this way is explained by the outage the reconnect loop already announces, so
  // it must be recognisable as a dropped link -- and the `client` source must
  // survive, because widening it to `transport` feeds isWorkerUnreachable, which
  // retires a tab.
  it('marks a call onto a vanished channel as a dropped link, not a caller mistake', async () => {
    const err = await h.mgr.call('nonexistent', 'Test', new Uint8Array()).catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ChannelError)
    expect((err as ChannelError).disconnected).toBe(true)
    expect((err as ChannelError).source).toBe('client')
  })

  // The close reaches the session worker after the send, so the worker still
  // encrypts the request and posts its frame. The request already failed, and
  // the Hub dropped the channel.
  it('drops a frame that the session worker encrypted for a channel that closed meanwhile', async () => {
    const channelId = await h.openTestChannel('w1')
    const sentBefore = h.mockWs.sent.length
    const call = expect(h.mgr.call(channelId, 'Test', new Uint8Array([1]))).rejects.toThrow('channel closed')

    await h.mgr.closeChannel(channelId)
    await h.settle()

    await call
    expect(h.mockWs.sent).toHaveLength(sentBefore)
  })

  it('rejects promptly when the socket is not OPEN instead of hanging until the RPC timeout', async () => {
    const channelId = await h.openTestChannel('w1')
    // The socket goes to CLOSED WITHOUT its close event draining the channel
    // (a stale/superseded socket the current-socket fence dropped): the channel
    // is still 'verified', so a call reaches the send. The relay must THROW when
    // the session worker's frame reaches it rather than log-and-return, so the
    // manager closes the channel and fails the request at once -- otherwise the
    // request sits in pendingRequests until the ~15s timeout. No fake timers are
    // advanced, so this only resolves if the rejection is prompt.
    h.mockWs.readyState = MockWebSocket.CLOSED
    await expect(h.mgr.call(channelId, 'Test', new Uint8Array([1]))).rejects.toThrow(/WebSocket not open/)
  })

  it('should handle multiple concurrent calls', async () => {
    const channelId = await h.openTestChannel('w1')

    const call1 = h.mgr.call(channelId, 'Method1', new Uint8Array([1]))
    const call2 = h.mgr.call(channelId, 'Method2', new Uint8Array([2]))

    // Respond in reverse order.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID + 1, new Uint8Array([20]))
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([10]))

    const [resp1, resp2] = await Promise.all([call1, call2])
    expect(resp1).toEqual(new Uint8Array([10]))
    expect(resp2).toEqual(new Uint8Array([20]))
  })

  // The open is kept OUTSIDE the fake clock: the pin decision commits through
  // fake-indexeddb, whose requests complete on `setImmediate` -- a timer the
  // default fake clock owns, so an open under it never settles.
  it('should timeout after default rpcTimeout (15s)', async () => {
    const channelId = await h.openTestChannel('w1')
    vi.useFakeTimers()
    try {
      const callPromise = h.mgr.call(channelId, 'SlowMethod', new Uint8Array())

      vi.advanceTimersByTime(15_000)

      await expect(callPromise).rejects.toThrow('did not answer within 15 s')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('should honor a per-call timeout override', async () => {
    const channelId = await h.openTestChannel('w1')
    vi.useFakeTimers()
    try {
      const callPromise = h.mgr.call(channelId, 'SlowMethod', new Uint8Array(), 40_000)

      vi.advanceTimersByTime(39_999)
      await Promise.resolve()

      vi.advanceTimersByTime(1)
      await expect(callPromise).rejects.toThrow('did not answer within 40 s')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('rejects immediately when an already-aborted signal is passed', async () => {
    const channelId = await h.openTestChannel('w1')
    const controller = new AbortController()
    controller.abort(new Error('pre-aborted by caller'))
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
    await expect(callPromise).rejects.toThrow('pre-aborted by caller')
  })

  it('rejects the pending promise when the signal aborts mid-flight', async () => {
    const channelId = await h.openTestChannel('w1')
    const controller = new AbortController()
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
    controller.abort(new Error('caller dismissed the dialog'))
    await expect(callPromise).rejects.toThrow('caller dismissed the dialog')
  })

  it('drops the pending entry on abort so a late InnerRpcResponse is harmless', async () => {
    const channelId = await h.openTestChannel('w1')
    const controller = new AbortController()
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
    controller.abort(new Error('aborted'))
    await expect(callPromise).rejects.toThrow('aborted')
    // A late worker response for the same correlationId must NOT
    // throw, double-resolve, or surface as an unhandled rejection.
    // The pendingRequest entry was deleted at abort time, so the
    // dispatcher quietly drops the message.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([7, 8, 9]))
    // No assertion needed beyond "doesn't crash" — vitest fails
    // the test on unhandled rejections from the now-detached
    // promise, so the absence of those failures is the signal.
  })

  it('clears the timeout timer when aborted so it cannot fire later and double-reject', async () => {
    const channelId = await h.openTestChannel('w1')
    vi.useFakeTimers()
    try {
      const controller = new AbortController()
      const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
      controller.abort(new Error('aborted'))
      await expect(callPromise).rejects.toThrow('aborted')
      // Advance past the default timeout to prove the timer was
      // cleared — without cleanup, vitest's unhandled-rejection
      // detector would fire when the orphan timer rejected a
      // settled promise.
      vi.advanceTimersByTime(20_000)
    }
    finally {
      vi.useRealTimers()
    }
  })
})

// callWorker takes the method descriptor, so the procedure on the wire and the
// two message schemas come from one place and cannot be paired wrongly.
describe('ChannelManager callWorker', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  it('waits 90 seconds for a single pinned Stage response while a control call times out', async () => {
    const channelId = await h.openTestChannel('w1')
    const pin = await readWorkerKeyPin('w1')
    const guard = vi.fn()
    const method = WorkerSystemService.method.stageSshWorkerRefresh
    const sent = h.mockWs.sent.length
    await expect(h.mgr.callWorker('w1', method, {}, {
      existingOnly: true,
      requiredPin: { ...pin, removalRevision: pin.removalRevision + 1 },
    })).rejects.toThrow('The Worker key changed or was removed. Verify it separately.')
    expect(h.mockWs.sent).toHaveLength(sent)
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    try {
      const response = h.mgr.callWorker('w1', method, {}, {
        requiredPin: pin,
        existingOnly: true,
        waitWhileConnected: true,
        assertBeforeSend: guard,
      })
      await vi.waitFor(() => expect(guard).toHaveBeenCalledOnce())
      await h.settle()
      const frame = decodeWireMessage(h.mockWs.sent.at(-1)!)
      const timed = expect(h.mgr.callWorker('w1', WorkerSystemService.method.ping, {}, { timeoutMs: 1000 })).rejects.toThrow(/did not answer/)
      await h.settle()
      await vi.advanceTimersByTimeAsync(90000)
      await timed
      await h.sendResponseFromWorker(channelId, Number(frame.correlationId), toBinary(method.output, create(method.output, {
        build: { version: 'verified' },
      })))
      expect((await response).build?.version).toBe('verified')
      expect(guard).toHaveBeenCalledOnce()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it.each([
    WorkerSystemService.method.reviewWorkerLifecycle,
    WorkerSystemService.method.applyWorkerLifecycle,
    WorkerSystemService.method.stageSshWorkerRefresh,
    WorkerSystemService.method.discardSshWorkerRefresh,
    WorkerSystemService.method.applySshWorkerLifecycle,
  ] as const)('sends %s once after a pinned open and retires the pending reply on abort', async (method) => {
    const channelId = await h.openTestChannel('w1')
    const pin = await readWorkerKeyPin('w1')
    const operation = new AbortController()
    let lifetime: AbortSignal | undefined
    const sent = h.mockWs.sent.length
    const response = h.mgr.callWorker<DescMessage, DescMessage>('w1', method, {}, {
      signal: operation.signal,
      requiredPin: pin,
      existingOnly: true,
      waitWhileConnected: true,
      assertBeforeSend: signal => lifetime = signal,
    })
    const rejected = expect(response).rejects.toThrow(/abort|cancel/i)
    await vi.waitFor(() => expect(h.mockWs.sent).toHaveLength(sent + 1))
    const request = decodeWireMessage(h.mockWs.sent[sent]!)
    operation.abort()
    await rejected
    await h.sendResponseFromWorker(channelId, Number(request.correlationId), toBinary<DescMessage>(method.output, create<DescMessage>(method.output)))
    await h.settle()
    expect(h.mockWs.sent).toHaveLength(sent + 1)
    expect(lifetime?.aborted).toBe(false)
    await h.mgr.closeChannel(channelId)
    expect(lifetime?.aborted).toBe(true)
  })

  it('keeps encrypted RPC requests, replies, and failures private in debug logs', async () => {
    await h.openTestChannel('w1')
    const capture = captureLoggerOutput()
    const debug = vi.spyOn(console, 'debug')
    try {
      const open = vi.spyOn(h.mgr, 'getOrOpenChannel')
      const devtoolsMethod = WorkerSystemService.method.setDevtools
      const devtoolsResponse = create(devtoolsMethod.output, {
        status: { backupDirectory: '/secret-backup' },
      })
      const statMethod = WorkerFileService.method.statFile
      const statResponse = create(statMethod.output, {
        info: { name: 'secret-file', path: '/secret-stat-reply' },
      })
      vi.spyOn(h.mgr, 'call')
        .mockResolvedValueOnce(toBinary(devtoolsMethod.output, devtoolsResponse))
        .mockRejectedValueOnce(new Error('secret-devtools-error'))
        .mockResolvedValueOnce(toBinary(statMethod.output, statResponse))
        .mockRejectedValueOnce(new Error('secret-file-error'))
      const options = { existingOnly: true, waitWhileConnected: true }
      const result = await h.mgr.callWorker('w1', devtoolsMethod, {
        resolveNoteIds: ['secret-id'],
      }, options)
      expect(result.status?.backupDirectory).toBe('/secret-backup')
      await expect(h.mgr.callWorker('w1', devtoolsMethod, {})).rejects.toThrow('secret-devtools-error')

      const statResult = await h.mgr.callWorker('w1', statMethod, { path: '/secret-stat-req' })
      expect(statResult.info?.path).toBe('/secret-stat-reply')
      await expect(h.mgr.callWorker('w1', statMethod, { path: '/secret-fail' })).rejects.toThrow('secret-file-error')

      expect(JSON.stringify(debug.mock.calls)).not.toContain('secret-')
      expect(open.mock.calls[0]).toContain(true)
    }
    finally {
      capture.restore()
    }
  })

  it('sends the procedure of the descriptor and decodes the reply with its output schema', async () => {
    const channelId = await h.openTestChannel('w1')
    const sentBefore = h.mockWs.sent.length

    const callPromise = h.mgr.callWorker('w1', WorkerFileService.method.statFile, { path: '/repo/a.txt' })
    await h.settle()

    expect(h.mockWs.sent).toHaveLength(sentBefore + 1)
    const sentMsg = decodeWireMessage(h.mockWs.sent.at(-1)!)
    expect(sentMsg.channelId).toBe(channelId)
    const envelope = fromBinary(InnerMessageSchema, openWorker(sessions.get(channelId)!.responder, sentMsg))
    if (envelope.kind.case !== 'request')
      throw new Error('callWorker must send an inner request')
    // The worker registers each handler under this exact string.
    expect(envelope.kind.value.method).toBe('/leapmux.v1.WorkerFileService/StatFile')
    expect(fromBinary(StatFileRequestSchema, envelope.kind.value.payload).path).toBe('/repo/a.txt')

    await h.sendResponseFromWorker(channelId, Number(sentMsg.correlationId), toBinary(StatFileResponseSchema, create(StatFileResponseSchema, {
      info: { name: 'a.txt', path: '/repo/a.txt', size: 42n },
    })))
    const resp = await callPromise
    expect(resp.$typeName).toBe('leapmux.v1.StatFileResponse')
    expect(resp.info).toMatchObject({ name: 'a.txt', path: '/repo/a.txt', size: 42n })
  })

  it('waits while connected in place of the RPC deadline when the caller asks', async () => {
    await h.openTestChannel('w1')
    const call = vi.spyOn(h.mgr, 'call')

    const pending = h.mgr.callWorker('w1', WorkerFileService.method.statFile, { path: '/x' }, { waitWhileConnected: true, timeoutMs: 5 })
    pending.catch(() => {})
    await h.settle()

    expect(call).toHaveBeenCalledOnce()
    expect(call.mock.calls[0]?.[3]).toBe('while-connected')
  })

  // A caller that aborted before the call opens no channel, and the error
  // states the procedure it would have called.
  it('rejects an aborted call before it opens a channel', async () => {
    const controller = new AbortController()
    controller.abort('dismissed')

    const err = await h.mgr.callWorker('w-unopened', WorkerFileService.method.statFile, { path: '/x' }, { signal: controller.signal })
      .catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ChannelError)
    expect((err as ChannelError).message).toBe('RPC call \'/leapmux.v1.WorkerFileService/StatFile\' aborted')
    expect(h.mockWs.sent).toHaveLength(0)
  })

  it('validates the target after a shared handshake and immediately before send', async () => {
    const owner = h.mgr.getOrOpenChannel('w1')
    await h.mockWs.waitForOpenListener()
    let valid = true
    const assertBeforeSend = vi.fn((_signal: AbortSignal) => {
      if (!valid)
        throw new Error('target changed')
    })
    const send = () => h.mgr.callWorker('w1', WorkerSystemService.method.setDevtools, {}, { assertBeforeSend })
    const pending = send().catch((err: unknown) => err)
    valid = false
    h.mockWs.simulateOpen()
    await h.simulatePingAccept()
    const id = await owner
    await h.settle()
    expect(h.mockWs.sent).toHaveLength(1)
    expect(await pending).toEqual(new Error('target changed'))
    valid = true
    const accepted = send()
    await h.settle()
    expect(h.mockWs.sent).toHaveLength(2)
    const msg = decodeWireMessage(h.mockWs.sent.at(-1)!)
    openWorker(sessions.get(id)!.responder, msg)
    await h.sendResponseFromWorker(id, Number(msg.correlationId), new Uint8Array())
    await accepted
    expect(assertBeforeSend).toHaveBeenCalledTimes(2)
    const lifetime = assertBeforeSend.mock.calls[0]![0]
    expect(lifetime).toBe(assertBeforeSend.mock.calls[1]![0])
    expect(lifetime.aborted).toBe(false)
    await h.mgr.closeChannel(id)
    expect(lifetime.aborted).toBe(true)
    await h.openTestChannel('w1')
    const sent = h.mockWs.sent.length
    assertBeforeSend.mockImplementation((signal) => {
      if (signal !== lifetime)
        throw new Error('channel changed')
    })
    await expect(send()).rejects.toThrow('channel changed')
    expect(h.mockWs.sent).toHaveLength(sent)
  })

  it('cancels only the aborted caller while a shared Worker handshake is pending', async () => {
    const owner = h.mgr.getOrOpenChannel('w1')
    await h.mockWs.waitForOpenListener()
    const controller = new AbortController()
    const rejected = vi.fn()
    const mutation = h.mgr.callWorker('w1', WorkerSystemService.method.setDevtools, {}, {
      signal: controller.signal,
    }).catch(rejected)
    const reason = new Error('Closed setup')
    controller.abort(reason)
    await settle()
    const beforeHandshake = rejected.mock.calls.slice()
    h.mockWs.simulateOpen()
    await h.simulatePingAccept()
    await expect(owner).resolves.toBeTruthy()
    await mutation
    expect(beforeHandshake).toEqual([
      [reason],
    ])
    expect(h.mockWs.sent).toHaveLength(1)
  })

  it('rejects with the worker\'s in-band error', async () => {
    const channelId = await h.openTestChannel('w1')

    const callPromise = h.mgr.callWorker('w1', WorkerFileService.method.statFile, { path: '/missing' })
    await h.settle()
    const sentMsg = decodeWireMessage(h.mockWs.sent.at(-1)!)
    openWorker(sessions.get(channelId)!.responder, sentMsg)
    const rejected = expect(callPromise).rejects.toMatchObject({ source: 'rpc', code: 2, message: 'no such file' })
    await h.sendErrorResponseFromWorker(channelId, Number(sentMsg.correlationId), 'no such file')

    await rejected
  })
})

/** The serialized WatchEvents frame that acknowledges one update. */
function watchAckFrame(updateId: bigint): Uint8Array {
  return toBinary(WatchEventsResponseSchema, create(WatchEventsResponseSchema, {
    event: {
      case: 'updateAck',
      value: { updateId },
    },
  }))
}

/** The update ID of a WatchEvents message, which must be an acknowledgement. */
function ackedUpdateId(msg: MessageShape<typeof WatchEventsResponseSchema>): bigint {
  if (msg.event.case !== 'updateAck')
    throw new Error(`expected an update acknowledgement, got ${msg.event.case}`)
  return msg.event.value.updateId
}

/** Bytes that no protobuf message decodes: the field tag is truncated. */
const UNDECODABLE_FRAME = Uint8Array.of(0xFF)

describe('ChannelManager stream', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  /** Consume the opening request of a stream, and return what the worker reads. */
  async function readOpeningRequest(channelId: string) {
    await h.settle()
    const sent = decodeWireMessage(h.mockWs.sent.at(-1)!)
    const { kind } = fromBinary(InnerMessageSchema, openWorker(sessions.get(channelId)!.responder, sent))
    if (kind.case !== 'request')
      throw new Error(`expected a request, got ${kind.case}`)
    return kind.value
  }

  it('should receive stream messages, decoded with the output schema of the method', async () => {
    const channelId = await h.openTestChannel('w1')
    const updateIds: bigint[] = []
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onMessage((msg) => {
      updateIds.push(ackedUpdateId(msg))
    })

    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))
    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(2n))

    expect(updateIds).toEqual([1n, 2n])
  })

  it('decodes the inner envelope once across the session and the live stream listener', async () => {
    const channelId = await h.openTestChannel()
    const ids: bigint[] = []
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onMessage(message => ids.push(ackedUpdateId(message)))
    await readOpeningRequest(channelId)
    const decode = vi.mocked(fromBinary)
    decode.mockClear()
    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(5n))
    expect(ids).toEqual([5n])
    expect(decode.mock.calls.filter(([schema]) => schema === InnerMessageSchema)).toHaveLength(1)
  })

  it('delivers a live stream in order across a rekey acknowledgment', async () => {
    const channelId = await h.openTestChannel()
    const ids: bigint[] = []
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onMessage(message => ids.push(ackedUpdateId(message)))
    await readOpeningRequest(channelId)
    agePastMaxAge(sessionStateOf(channelId))
    h.mgr.checkChannelsAfterWake()
    await h.settle()
    expect(sessionStateOf(channelId).rekeyWait).not.toBeNull()
    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))
    expect(ids).toEqual([1n])
    await h.simulateRekeyAck()
    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(2n))
    expect(ids).toEqual([1n, 2n])
  })

  // A 64-bit id takes the whole path from init shape to the worker's decode.
  it('encodes the opening request with the input schema of the method', async () => {
    const channelId = await h.openTestChannel('w1')

    h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {
      updateId: 17n,
      agents: [
        { agentId: 'agent-1', replayId: (1n << 64n) - 1n },
      ],
    })

    const request = await readOpeningRequest(channelId)
    expect(request.method).toBe('/leapmux.v1.WorkerWatchService/WatchEvents')
    const decoded = fromBinary(WatchEventsRequestSchema, request.payload)
    expect(decoded.updateId).toBe(17n)
    expect(decoded.agents[0]).toMatchObject({ agentId: 'agent-1', replayId: (1n << 64n) - 1n })
  })

  it('encodes an empty request as an empty payload', async () => {
    const channelId = await h.openTestChannel('w1')

    h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})

    expect((await readOpeningRequest(channelId)).payload).toEqual(new Uint8Array())
  })

  it('delivers a frame with no payload as an empty message', async () => {
    const channelId = await h.openTestChannel('w1')
    const onMessage = vi.fn()
    const onError = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onMessage(onMessage)
    handle.onError(onError)

    await h.sendStreamMessageFromWorker(channelId, handle.requestId, new Uint8Array())

    expect(onMessage).toHaveBeenCalledOnce()
    expect(onMessage.mock.calls[0]?.[0].event.case).toBeUndefined()
    expect(onError).not.toHaveBeenCalled()
  })

  it('logs each decoded message at debug level', async () => {
    const capture = captureLoggerOutput()
    try {
      const channelId = await h.openTestChannel('w1')
      const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onMessage(() => {})

      await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))

      expect(capture.messages('debug', 'channel')).toContain('stream message')
    }
    finally {
      capture.restore()
    }
  })

  describe('a frame that does not decode', () => {
    function cancelFrameCount(channelId: string, sentBefore: number): number {
      const receive = sessions.get(channelId)!.responder.receive
      return h.mockWs.sent.slice(sentBefore).filter((frame) => {
        const decoded = decodeWireMessage(frame)
        const { kind } = fromBinary(InnerMessageSchema, openWorker({ receive }, decoded))
        return kind.case === 'streamRequest' && kind.value.action.case === 'cancel'
      }).length
    }

    it('ends the stream through onError and cancels it on the wire', async () => {
      const channelId = await h.openTestChannel('w1')
      const onMessage = vi.fn()
      const onEnd = vi.fn()
      const onError = vi.fn()
      const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onMessage(onMessage)
      handle.onEnd(onEnd)
      handle.onError(onError)
      await readOpeningRequest(channelId)
      const sentBefore = h.mockWs.sent.length

      await h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)

      expect(onMessage).not.toHaveBeenCalled()
      expect(onEnd).not.toHaveBeenCalled()
      expect(onError).toHaveBeenCalledOnce()
      const err = onError.mock.calls[0]?.[0]
      expect(err).toBeInstanceOf(ChannelError)
      expect(err.message).toContain('decode a message of stream /leapmux.v1.WorkerWatchService/WatchEvents')
      expect(err.source).toBe('client')
      expect(err.disconnected, 'the link is healthy, so this is no outage').toBe(false)
      expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
      expect(h.mgr.isOpen(channelId), 'one bad frame costs the stream, not the channel').toBe(true)
      expect(cancelFrameCount(channelId, sentBefore)).toBe(1)
    })

    it('drops the frames that the worker sent before it read the cancel', async () => {
      const channelId = await h.openTestChannel('w1')
      const onMessage = vi.fn()
      const onEnd = vi.fn()
      const onError = vi.fn()
      const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onMessage(onMessage)
      handle.onEnd(onEnd)
      handle.onError(onError)

      await h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)
      await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))
      await h.sendStreamEndFromWorker(channelId, handle.requestId)

      expect(onMessage).not.toHaveBeenCalled()
      expect(onEnd).not.toHaveBeenCalled()
      expect(onError).toHaveBeenCalledOnce()
    })

    // The rekey delays the cancel frame in the session worker, so the stream's
    // frames can still arrive. The registration ends at once, and the owner must
    // not hear of them.
    describe('while the cancel waits for a rekey', () => {
      async function failedDuringRekey() {
        const channelId = await h.openTestChannel('w1')
        const listeners = {
          onMessage: vi.fn(),
          onEnd: vi.fn(),
          onError: vi.fn(),
        }
        const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
        handle.onMessage(listeners.onMessage)
        handle.onEnd(listeners.onEnd)
        handle.onError(listeners.onError)
        await readOpeningRequest(channelId)
        agePastMaxAge(sessionStateOf(channelId))
        await h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)
        expect(listeners.onError).toHaveBeenCalledOnce()
        return { channelId, handle, listeners }
      }

      it('fires no listener for a later frame, and cancels after the rekey', async () => {
        const { channelId, handle, listeners } = await failedDuringRekey()

        await h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)
        await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))

        expect(listeners.onMessage).not.toHaveBeenCalled()
        expect(listeners.onError).toHaveBeenCalledOnce()
        expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId), 'the registration ends before the cancel leaves').toBe(false)

        await h.settle()
        await h.simulateRekeyAck()

        expect(Number(decodeWireMessage(h.mockWs.sent.at(-1)!).correlationId)).toBe(handle.requestId)
        expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
      })

      // The end frame retires the stream on both sides, so no cancel follows it.
      it('fires no listener for a later end frame', async () => {
        const { channelId, handle, listeners } = await failedDuringRekey()

        await h.sendStreamEndFromWorker(channelId, handle.requestId)

        expect(listeners.onEnd).not.toHaveBeenCalled()
        expect(listeners.onError).toHaveBeenCalledOnce()
        expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
      })

      it('fires no listener when the channel closes before the rekey ends', async () => {
        const { channelId, listeners } = await failedDuringRekey()

        await h.mgr.closeChannel(channelId)
        await h.settle()

        expect(listeners.onEnd).not.toHaveBeenCalled()
        expect(listeners.onError).toHaveBeenCalledOnce()
      })
    })

    it('still cancels the stream when onError throws', async () => {
      const channelId = await h.openTestChannel('w1')
      const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onError(() => {
        throw new Error('listener bug')
      })
      handle.onMessage(() => {})
      await readOpeningRequest(channelId)
      const sentBefore = h.mockWs.sent.length

      await expect(h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)).resolves.toBeUndefined()

      expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
      expect(cancelFrameCount(channelId, sentBefore)).toBe(1)
    })

    it('logs the failure when no onError listener is registered', async () => {
      const capture = captureLoggerOutput()
      try {
        const channelId = await h.openTestChannel('w1')
        const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
        handle.onMessage(() => {})

        await h.sendStreamMessageFromWorker(channelId, handle.requestId, UNDECODABLE_FRAME)

        expect(capture.messages('warn', 'channel')).toEqual(['stream decode failed with no onError listener'])
        expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
      }
      finally {
        capture.restore()
      }
    })

    // The channel decrypts before it decodes, so a bad frame leaves the Noise
    // session in step and a later stream on the channel still works.
    it('leaves the other streams of the channel running', async () => {
      const channelId = await h.openTestChannel('w1')
      const broken = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      broken.onMessage(() => {})
      const healthy = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
      const received: bigint[] = []
      healthy.onMessage(msg => received.push(ackedUpdateId(msg)))

      await h.sendStreamMessageFromWorker(channelId, broken.requestId, UNDECODABLE_FRAME)
      await h.sendStreamMessageFromWorker(channelId, healthy.requestId, watchAckFrame(5n))

      expect(received).toEqual([5n])
    })
  })

  it('should handle stream end', async () => {
    const channelId = await h.openTestChannel('w1')
    const endFn = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onEnd(endFn)

    await h.sendStreamEndFromWorker(channelId, handle.requestId)

    expect(endFn).toHaveBeenCalledOnce()
  })

  it('should handle stream error', async () => {
    const channelId = await h.openTestChannel('w1')
    const errorFn = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(errorFn)

    await h.sendStreamErrorFromWorker(channelId, handle.requestId, 'stream broke')

    expect(errorFn).toHaveBeenCalledOnce()
    expect(errorFn.mock.calls[0]?.[0]?.message).toBe('stream broke')
  })

  it('should error the stream when the worker replies with a unary error', async () => {
    // A streaming method whose error arrives as an InnerRpcResponse
    // rather than a stream frame: a gate rejection, a panic in a handler
    // registered as unary, or the dispatcher's Unimplemented reply for a
    // method it has no registration for at all -- which cannot know the
    // shape by construction. Dropping it left the subscription waiting
    // forever with nothing to retry from.
    const channelId = await h.openTestChannel('w1')
    const errorFn = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(errorFn)

    await h.sendErrorResponseFromWorker(channelId, handle.requestId, 'workspace not accessible')

    expect(errorFn).toHaveBeenCalledOnce()
    expect(errorFn.mock.calls[0]?.[0]?.message).toBe('workspace not accessible')
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
  })

  it('should ignore a non-error unary reply on a stream id', async () => {
    // The inverse guard: a success payload on a stream id is not
    // something a listener can interpret, so dropping it stays correct
    // and must not be mistaken for an error.
    const channelId = await h.openTestChannel('w1')
    const errorFn = vi.fn()
    const endFn = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(errorFn)
    handle.onEnd(endFn)

    await h.sendResponseFromWorker(channelId, handle.requestId, new Uint8Array([7]))

    expect(errorFn).not.toHaveBeenCalled()
    expect(endFn).not.toHaveBeenCalled()
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(true)
  })

  it('should throw if channel is not open', async () => {
    expect(() => h.mgr.stream('nonexistent', WorkerWatchService.method.watchEvents, {})).toThrow('channel not open')
  })

  it('surfaces a send failure through onError, and unregisters, when the socket is not OPEN', async () => {
    const channelId = await h.openTestChannel('w1')
    // Grab the channel object up front: the send failure closes the channel (a
    // 'transport' error) and removes it from the manager's map.
    const internals = channelInternals(h.mgr, channelId)
    // The socket is CLOSED but the channel is still 'verified' (a stale socket
    // whose close event was dropped). The relay must refuse the opening request
    // rather than drop it silently, or the stream listener stays registered
    // producing no data and no error until the channel is torn down.
    h.mockWs.readyState = MockWebSocket.CLOSED
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    const onError = vi.fn()
    const onEnd = vi.fn()
    handle.onError(onError)
    handle.onEnd(onEnd)
    await h.settle()

    expect(onError).toHaveBeenCalledOnce()
    expect(onError.mock.calls[0]![0].message).toMatch(/WebSocket not open/)
    expect(onEnd).not.toHaveBeenCalled()
    // The close unregistered the listener rather than leaking it.
    expect(internals.streamListeners.size).toBe(0)
    expect(h.mgr.isOpen(channelId)).toBe(false)
  })

  it('should unregister the stream even when onError throws', async () => {
    const channelId = await h.openTestChannel('w1')
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(() => {
      throw new Error('listener bug')
    })

    // A throwing terminal callback must not skip unregisterRequest: before the
    // fix the throw propagated out of deliverStream, leaving the listener and
    // its reassembly slot registered forever (four of them exhaust
    // MAX_INCOMPLETE_CHUNKED and wedge the channel). It must also not unwind
    // into the WebSocket message dispatch.
    await expect(h.sendStreamErrorFromWorker(channelId, handle.requestId, 'stream broke')).resolves.toBeUndefined()
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
  })

  it('should unregister the stream even when onEnd throws', async () => {
    const channelId = await h.openTestChannel('w1')
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onEnd(() => {
      throw new Error('listener bug')
    })

    await expect(h.sendStreamEndFromWorker(channelId, handle.requestId)).resolves.toBeUndefined()
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
  })

  it('should keep the stream live and isolated when onMessage throws mid-stream', async () => {
    const channelId = await h.openTestChannel('w1')
    const received: bigint[] = []
    const onError = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    let calls = 0
    handle.onError(onError)
    handle.onMessage((msg) => {
      calls++
      if (calls === 1)
        throw new Error('listener bug')
      received.push(ackedUpdateId(msg))
    })

    // A throwing per-chunk callback must be isolated (safeCall) so it neither
    // unwinds into the WS message dispatch nor stops later chunks arriving. It
    // is also no decode failure, so it must not end the stream.
    await expect(h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))).resolves.toBeUndefined()
    await expect(h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(2n))).resolves.toBeUndefined()
    expect(received).toEqual([2n])
    expect(onError).not.toHaveBeenCalled()
    // Still live: a non-terminal throw does not unregister.
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(true)
  })

  it('stream handle send and cancel route through sendOnStream', async () => {
    const channelId = await h.openTestChannel('w1')
    const receive = sessions.get(channelId)!.responder.receive
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    await h.settle()
    // The session decrypts in arrival order, so the opening frame comes first.
    openWorker({ receive }, decodeWireMessage(h.mockWs.sent.at(-1)!))
    const streamActionOfLastFrame = () => {
      const sentMsg = decodeWireMessage(h.mockWs.sent.at(-1)!)
      expect(Number(sentMsg.correlationId)).toBe(handle.requestId)
      const { kind } = fromBinary(InnerMessageSchema, openWorker({ receive }, sentMsg))
      if (kind.case !== 'streamRequest')
        throw new Error(`expected a stream request, got ${kind.case}`)
      return kind.value.action
    }

    const sentBefore = h.mockWs.sent.length
    handle.send({ updateId: 9n })
    await h.settle()
    expect(h.mockWs.sent.length).toBeGreaterThan(sentBefore)
    const revision = streamActionOfLastFrame()
    if (revision.case !== 'payload')
      throw new Error(`expected a payload, got ${revision.case}`)
    expect(fromBinary(WatchEventsRequestSchema, revision.value).updateId).toBe(9n)

    expect(() => handle.cancel()).not.toThrow()
    await h.settle()
    expect(streamActionOfLastFrame().case).toBe('cancel')
    expect(channelInternals(h.mgr, channelId).streamListeners.has(handle.requestId)).toBe(false)
  })

  it('cancel on a closed channel does not throw', async () => {
    const channelId = await h.openTestChannel('w1')
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    await h.mgr.closeChannel(channelId)
    expect(() => handle.cancel()).not.toThrow()
  })
})

const RETIRED_ID_MESSAGE = 'dropped a late frame for a retired correlation id'
const NEVER_ALLOCATED_ID_MESSAGE = 'dropped a frame for a correlation id that this client never allocated'

// The worker answers every request, so a request that this client stops waiting
// for still receives its final frames: the response to an aborted or timed-out
// call, and the end frame that answers a stream cancel. The client drops those
// frames on purpose, so it must not warn about them -- that warning made healthy
// traffic look broken in the console. A frame for an id that this client never
// allocated is a protocol violation and still warns.
describe('ChannelManager late frames', () => {
  const h = new ChannelManagerTestHarness()
  let capture: LoggerCapture
  beforeEach(() => {
    h.setup()
    capture = captureLoggerOutput()
  })
  afterEach(() => {
    capture.restore()
    h.teardown()
  })

  function retiredDrops(): unknown[] {
    return capture.messages('debug', 'channel').filter(message => message === RETIRED_ID_MESSAGE)
  }

  it('logs the late response to an aborted call at debug level instead of warning', async () => {
    const channelId = await h.openTestChannel('w1')
    const controller = new AbortController()
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
    controller.abort(new Error('aborted'))
    await expect(callPromise).rejects.toThrow('aborted')

    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([1]))

    expect(capture.messages('warn', 'channel')).toEqual([])
    expect(retiredDrops()).toHaveLength(1)

    // The drop leaves the channel healthy: the next call still gets its answer.
    const nextCall = h.mgr.call(channelId, 'TestMethod', new Uint8Array())
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID + 1, new Uint8Array([2]))
    await expect(nextCall).resolves.toEqual(new Uint8Array([2]))
  })

  it('logs the late response to a timed-out call at debug level instead of warning', async () => {
    const channelId = await h.openTestChannel('w1')
    vi.useFakeTimers()
    try {
      const callPromise = h.mgr.call(channelId, 'SlowMethod', new Uint8Array(), 1_000)
      vi.advanceTimersByTime(1_000)
      await expect(callPromise).rejects.toThrow('did not answer within 1 s')

      await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([1]))

      // The timeout warns once. The late response adds no warning.
      expect(capture.messages('warn', 'channel')).toEqual(['inner RPC request timed out'])
      expect(retiredDrops()).toHaveLength(1)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('logs the frames that answer a stream cancel at debug level instead of warning', async () => {
    const channelId = await h.openTestChannel('w1')
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    const onMessage = vi.fn()
    const onEnd = vi.fn()
    handle.onMessage(onMessage)
    handle.onEnd(onEnd)
    handle.cancel()

    // An event that the worker sent before it read the cancel, then the end frame
    // that the cancel itself produces (watchSession.run sends End when its
    // context ends).
    await h.sendStreamMessageFromWorker(channelId, handle.requestId, watchAckFrame(1n))
    await h.sendStreamEndFromWorker(channelId, handle.requestId)

    expect(onMessage).not.toHaveBeenCalled()
    expect(onEnd).not.toHaveBeenCalled()
    expect(capture.messages('warn', 'channel')).toEqual([])
    expect(retiredDrops()).toHaveLength(2)
  })

  it('logs each chunk of a late chunked response at debug level and buffers nothing', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const controller = new AbortController()
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array(), undefined, controller.signal)
    controller.abort(new Error('aborted'))
    await expect(callPromise).rejects.toThrow('aborted')

    const resp = create(InnerRpcResponseSchema, {
      result: {
        case: 'payload',
        value: new Uint8Array([9, 9]),
      },
    })
    const plaintext = toBinary(InnerMessageSchema, create(InnerMessageSchema, {
      kind: { case: 'response', value: resp },
    }))
    const mid = Math.floor(plaintext.length / 2)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, plaintext.slice(0, mid)), { flags: ChannelMessageFlags.MORE }))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.LAST, plaintext.slice(mid)), { flags: ChannelMessageFlags.LAST }))
    await h.settle()

    expect(capture.messages('warn', 'channel')).toEqual([])
    expect(retiredDrops()).toHaveLength(2)
    expect(sessionStateOf(channelId).reassembly.size()).toBe(0)
  })

  // The documented cost of reading the allocation range instead of recording why
  // each id retired: a duplicate reply to a completed call looks the same as a
  // late reply to an aborted one.
  it('logs a duplicate response to a completed call at debug level', async () => {
    const channelId = await h.openTestChannel('w1')
    const callPromise = h.mgr.call(channelId, 'TestMethod', new Uint8Array())
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([1]))
    await expect(callPromise).resolves.toEqual(new Uint8Array([1]))

    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([2]))

    expect(capture.messages('warn', 'channel')).toEqual([])
    expect(retiredDrops()).toHaveLength(1)
  })

  it('warns for a frame whose correlation id this client never allocated', async () => {
    const channelId = await h.openTestChannel('w1')

    // FIRST_TEST_REQUEST_ID is the next id that the counter hands out, and no
    // call has taken it yet.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([1]))

    expect(capture.messages('warn', 'channel')).toEqual([NEVER_ALLOCATED_ID_MESSAGE])
    expect(retiredDrops()).toEqual([])
  })
})

describe('ChannelManager message routing', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  it('should ignore messages for unknown channels', async () => {
    await h.openTestChannel('w1')
    // Should not throw.
    h.mockWs.simulateMessage(encodeWireMessage('unknown-channel', new Uint8Array([1, 2, 3])))
    await h.settle()
  })

  it('should route messages to the correct channel', async () => {
    const ch1 = await h.openTestChannel('w1')
    const ch2 = await h.openTestChannel('w2')

    const call1 = h.mgr.call(ch1, 'M1', new Uint8Array())
    const call2 = h.mgr.call(ch2, 'M2', new Uint8Array())

    await h.sendResponseFromWorker(ch2, FIRST_TEST_REQUEST_ID, new Uint8Array([20]))
    await h.sendResponseFromWorker(ch1, FIRST_TEST_REQUEST_ID, new Uint8Array([10]))

    const [resp1, resp2] = await Promise.all([call1, call2])
    expect(resp1).toEqual(new Uint8Array([10]))
    expect(resp2).toEqual(new Uint8Array([20]))
  })
})

describe('ChannelManager chunking', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  it('should send a single chunk for small plaintext', async () => {
    const channelId = await h.openTestChannel('w1')
    const sentBefore = h.mockWs.sent.length

    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array([1, 2, 3]))
    await h.settle()

    const sentAfter = h.mockWs.sent.length
    expect(sentAfter - sentBefore).toBe(1) // Just 1 frame

    const sentFrame = h.mockWs.sent[sentAfter - 1]
    if (sentFrame === undefined)
      throw new Error('expected a sent frame')
    const msg = decodeWireMessage(sentFrame)
    expect(msg.flags).toBe(0) // UNSPECIFIED

    // Complete the call so it doesn't stay pending during cleanup.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([42]))
    await callPromise
  })

  it('should send multiple chunks for large plaintext', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const sentBefore = h.mockWs.sent.length
    const payload = Uint8Array.from({ length: MAX_CHUNK_SIZE * 2 + 10 }, (_, i) => i % 251)

    const callPromise = h.mgr.call(channelId, 'Test', payload)
    await h.settle()

    // The envelope is a little longer than the payload, so it takes three chunks.
    const frames = h.mockWs.sent.slice(sentBefore).map(frame => decodeWireMessage(frame))
    expect(frames.map(frame => ({
      id: Number(frame.correlationId),
      flags: frame.flags,
    }))).toEqual([
      { id: FIRST_TEST_REQUEST_ID, flags: ChannelMessageFlags.MORE },
      { id: FIRST_TEST_REQUEST_ID, flags: ChannelMessageFlags.MORE },
      { id: FIRST_TEST_REQUEST_ID, flags: ChannelMessageFlags.LAST },
    ])
    // The Worker decrypts them in wire order and joins them into the request.
    const chunks = frames.map(frame => openWorker(pair.responder, frame))
    const joined = new Uint8Array(chunks.reduce((total, chunk) => total + chunk.length, 0))
    let offset = 0
    for (const chunk of chunks) {
      joined.set(chunk, offset)
      offset += chunk.length
    }
    const envelope = fromBinary(InnerMessageSchema, joined)
    if (envelope.kind.case !== 'request')
      throw new Error('the chunks must join into an inner request')
    expect(envelope.kind.value.method).toBe('Test')
    expect(envelope.kind.value.payload).toEqual(payload)

    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([42]))
    await expect(callPromise).resolves.toEqual(new Uint8Array([42]))
  })

  // The Worker reads its receive nonce in wire order, so a single-frame call
  // that the caller sends after a chunked one must follow its last chunk.
  it('sends the chunks of a call and a later single-frame call in nonce order', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const sentBefore = h.mockWs.sent.length

    const big = h.mgr.call(channelId, 'Big', new Uint8Array(MAX_CHUNK_SIZE + 10))
    const small = h.mgr.call(channelId, 'Small', new Uint8Array([1]))
    await h.settle()

    const frames = h.mockWs.sent.slice(sentBefore).map(frame => decodeWireMessage(frame))
    expect(frames.map(frame => ({
      id: Number(frame.correlationId),
      flags: frame.flags,
    }))).toEqual([
      { id: FIRST_TEST_REQUEST_ID, flags: ChannelMessageFlags.MORE },
      { id: FIRST_TEST_REQUEST_ID, flags: ChannelMessageFlags.LAST },
      { id: FIRST_TEST_REQUEST_ID + 1, flags: ChannelMessageFlags.UNSPECIFIED },
    ])
    // A frame out of nonce order would fail to decrypt here.
    for (const frame of frames)
      expect(() => openWorker(pair.responder, frame)).not.toThrow()

    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([1]))
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID + 1, new Uint8Array([2]))
    await expect(big).resolves.toEqual(new Uint8Array([1]))
    await expect(small).resolves.toEqual(new Uint8Array([2]))
  })

  it('should reassemble multi-chunk response', async () => {
    const channelId = await h.openTestChannel('w1')
    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array())

    const pair = sessions.get(channelId)!

    // Build a response InnerMessage.
    const resp = create(InnerRpcResponseSchema, {
      result: {
        case: 'payload',
        value: new Uint8Array([10, 20, 30, 40, 50]),
      },
    })
    const envelope = create(InnerMessageSchema, {
      kind: { case: 'response', value: resp },
    })
    const plaintext = toBinary(InnerMessageSchema, envelope)

    // Split the plaintext into 2 chunks (simulate chunking).
    const mid = Math.floor(plaintext.length / 2)
    const chunk1 = plaintext.slice(0, mid)
    const chunk2 = plaintext.slice(mid)

    // Encrypt each chunk separately.
    const ct1 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, chunk1)
    const ct2 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.LAST, chunk2)

    // Send chunk1 with flags=MORE.
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct1, { flags: ChannelMessageFlags.MORE }))

    // Send chunk2 with flags=LAST.
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct2, { flags: ChannelMessageFlags.LAST }))

    const result = await callPromise
    expect(result).toEqual(new Uint8Array([10, 20, 30, 40, 50]))
  })

  // An out-of-spec flags value, which no conformant sender emits, must be dropped -- not read as "final chunk" and delivered
  // truncated -- and the drop must come AFTER the decrypt so the receive
  // nonce stays in step with the peer (mirrors the Go receivers'
  // channelwire.ChunkContinuation).
  it('drops a frame with out-of-spec flags without desyncing the receive nonce', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array([1]))

    const resp = create(InnerRpcResponseSchema, {
      result: {
        case: 'payload',
        value: new Uint8Array([9]),
      },
    })
    const envelope = create(InnerMessageSchema, {
      kind: { case: 'response', value: resp },
    })
    const ct1 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), 9, toBinary(InnerMessageSchema, envelope))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct1, { flags: 9 }))

    // The dropped frame advanced the receive nonce: the peer's NEXT
    // ciphertext still decrypts and resolves the call.
    await h.sendResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, new Uint8Array([42]))
    const result = await callPromise
    expect(result).toEqual(new Uint8Array([42]))
  })

  it('should drop oversized chunked messages', async () => {
    // Create a manager with a very small max message size.
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })

    const openPromise = smallMgr.openChannel('w1')
    await h.settle()
    await h.mockWs.waitForOpenListener()
    h.mockWs.simulateOpen()
    await h.settle()
    await h.simulatePingAccept()

    const channelId = await openPromise
    const pair = sessions.get(channelId)!

    const callPromise = smallMgr.call(channelId, 'Test', new Uint8Array())

    // Send a chunk that's within limits.
    const chunk1Data = new Uint8Array(30)
    const ct1 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, chunk1Data)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct1, { flags: ChannelMessageFlags.MORE }))

    // Send another chunk that exceeds the 50-byte limit (total 60 > 50).
    const chunk2Data = new Uint8Array(30)
    const ct2 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, chunk2Data)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct2, { flags: ChannelMessageFlags.MORE }))

    // The call should be rejected with an error about the size limit.
    await expect(callPromise).rejects.toThrow('exceeds')

    smallMgr.closeAll()
  })

  // The size limit must hold when the FINAL chunk is what breaches it, not just
  // when a MORE chunk does. A peer chooses its own framing, so a limit enforced on
  // only one of the two paths is not a limit on the message at all -- it just
  // moves the bypass to the other framing.
  it('should drop a chunked message whose final chunk exceeds the limit', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })

    const openPromise = smallMgr.openChannel('w1')
    await h.settle()
    await h.mockWs.waitForOpenListener()
    h.mockWs.simulateOpen()
    await h.settle()
    await h.simulatePingAccept()

    const channelId = await openPromise
    const pair = sessions.get(channelId)!

    const callPromise = smallMgr.call(channelId, 'Test', new Uint8Array())

    // A MORE chunk within limits.
    const ct1 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct1, { flags: ChannelMessageFlags.MORE }))

    // The LAST chunk pushes the total to 60 > 50.
    const ct2 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.LAST, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct2, { flags: ChannelMessageFlags.LAST }))

    await expect(callPromise).rejects.toThrow('exceeds')

    smallMgr.closeAll()
  })

  it('should reject too many incomplete chunked sequences', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!

    // Start MAX_INCOMPLETE_CHUNKED (4) chunked sequences.
    for (let i = 1; i <= 4; i++) {
      const chunk = new Uint8Array([i])
      const ct = sealWorker(pair.responder, channelId, BigInt(i), ChannelMessageFlags.MORE, chunk)
      h.mockWs.simulateMessage(encodeWireMessage(channelId, ct, { flags: ChannelMessageFlags.MORE }))
    }

    // 5th should be dropped (exceeded MAX_INCOMPLETE_CHUNKED).
    const chunk5 = new Uint8Array([5])
    const ct5 = sealWorker(pair.responder, channelId, 5n, ChannelMessageFlags.MORE, chunk5)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct5, { flags: ChannelMessageFlags.MORE }))
    await h.settle()
    expect(h.mgr.isOpen(channelId)).toBe(true)

    // Channel should still be functional — close notification works.
    h.mockWs.simulateMessage(encodeCloseMessage(channelId))
    expect(h.mgr.isOpen(channelId)).toBe(false)
  })

  it('should throw on send when plaintext exceeds maxMessageSize', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })

    const openPromise = smallMgr.openChannel('w1')
    await h.settle()
    await h.mockWs.waitForOpenListener()
    h.mockWs.simulateOpen()
    await h.settle()
    await h.simulatePingAccept()

    const channelId = await openPromise

    // A large payload should cause call() to reject with "message too large".
    await expect(smallMgr.call(channelId, 'Test', new Uint8Array(200))).rejects.toThrow('message too large')

    smallMgr.closeAll()
  })

  it('should reject on final chunk oversize', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })

    const openPromise = smallMgr.openChannel('w1')
    await h.settle()
    await h.mockWs.waitForOpenListener()
    h.mockWs.simulateOpen()
    await h.settle()
    await h.simulatePingAccept()

    const channelId = await openPromise
    const pair = sessions.get(channelId)!

    const callPromise = smallMgr.call(channelId, 'Test', new Uint8Array())

    // Send a first chunk within limits (30 bytes).
    const chunk1 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, chunk1, { flags: ChannelMessageFlags.MORE }))

    // Send a final chunk that pushes over (30 + 30 = 60 > 50).
    const chunk2 = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.LAST, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, chunk2, { flags: ChannelMessageFlags.LAST }))

    await expect(callPromise).rejects.toThrow('exceeds')

    smallMgr.closeAll()
  })

  it('should route chunking errors to stream listeners', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })

    const openPromise = smallMgr.openChannel('w1')
    await h.settle()
    await h.mockWs.waitForOpenListener()
    h.mockWs.simulateOpen()
    await h.settle()
    await h.simulatePingAccept()

    const channelId = await openPromise
    const pair = sessions.get(channelId)!

    const errorFn = vi.fn()
    const handle = smallMgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(errorFn)

    // Send chunks that exceed the limit, targeted at the stream's requestId.
    const chunk1 = sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, chunk1, { flags: ChannelMessageFlags.MORE }))

    const chunk2 = sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, chunk2, { flags: ChannelMessageFlags.MORE }))
    await h.settle()

    expect(errorFn).toHaveBeenCalledOnce()
    expect(errorFn.mock.calls[0]?.[0]?.message).toContain('exceeds')

    smallMgr.closeAll()
  })

  it('should clear reassembly on close', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array())

    // Start a chunked sequence for the live call.
    const chunk = new Uint8Array([1, 2, 3])
    const ct = sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, chunk)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, ct, { flags: ChannelMessageFlags.MORE }))
    await h.settle()
    const session = sessionStateOf(channelId)
    expect(session.reassembly.size()).toBe(1)
    const rejected = expect(callPromise).rejects.toThrow('channel closed')

    // Close the channel — should not crash and should clean up.
    await h.mgr.closeChannel(channelId)
    await h.settle()
    expect(h.mgr.isOpen(channelId)).toBe(false)
    await rejected
    expect(session.ended).toBe(true)
    expect(session.reassembly.size()).toBe(0)
  })

  /** Open a channel on a manager sharing the suite's h.mockWs (already connected after the first open). */
  async function openOn(cm: ChannelManager, workerId = 'w1'): Promise<string> {
    const openPromise = cm.openChannel(workerId)
    await h.settle()
    if (h.mockWs.readyState !== MockWebSocket.OPEN) {
      await h.mockWs.waitForOpenListener()
      h.mockWs.simulateOpen()
      await h.settle()
    }
    await h.simulatePingAccept()
    return openPromise
  }

  // A payload the client refuses to send must not leave its bookkeeping behind.
  // call() installs the pending entry and the timeout timer BEFORE the send, inside
  // the Promise executor -- and a throw from an executor rejects the promise without
  // unwinding anything it had set up.
  it('leaves no pending entry behind when a payload is too large to send', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })
    try {
      const channelId = await openOn(smallMgr)

      await expect(smallMgr.call(channelId, 'Test', new Uint8Array(200))).rejects.toThrow('message too large')

      expect(channelInternals(smallMgr, channelId).pendingRequests.size).toBe(0)
    }
    finally {
      smallMgr.closeAll()
    }
  })

  // stream() is the worse half: the throw escapes BEFORE the handle is returned, so
  // the caller never learns the requestId and can never removeStreamListener. The
  // entry would live as long as the channel.
  it('leaves no stream listener behind when a payload is too large to send', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })
    try {
      const channelId = await openOn(smallMgr)

      const oversized = {
        agents: [
          {
            agentId: 'a'.repeat(200),
          },
        ],
      }
      expect(() => smallMgr.stream(channelId, WorkerWatchService.method.watchEvents, oversized)).toThrow('message too large')

      expect(channelInternals(smallMgr, channelId).streamListeners.size).toBe(0)
    }
    finally {
      smallMgr.closeAll()
    }
  })

  // One caller's oversized payload must not cost every other caller the channel: the
  // session never encrypted a byte, so it is still perfectly good.
  it('keeps the channel usable after refusing an oversized payload', async () => {
    sessions.clear()
    const smallMgr = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: 50,
      testReassembledCeiling: 50,
    })
    try {
      const channelId = await openOn(smallMgr)
      const sentBefore = h.mockWs.sent.length
      await expect(smallMgr.call(channelId, 'Test', new Uint8Array(200))).rejects.toThrow('message too large')
      await h.settle()

      // The refusal is synchronous and posts nothing to the session worker.
      expect(h.mockWs.sent).toHaveLength(sentBefore)
      expect(smallMgr.isOpen(channelId)).toBe(true)
      // The next call goes out on the same channel and round-trips normally.
      const callPromise = smallMgr.call(channelId, 'Test', new Uint8Array([7]))
      await h.settle()
      const sentMsg = decodeWireMessage(h.mockWs.sent.at(-1)!)
      const pair = sessions.get(channelId)!
      openWorker(pair.responder, sentMsg)
      await h.sendResponseFromWorker(channelId, Number(sentMsg.correlationId), new Uint8Array([42]))
      await expect(callPromise).resolves.toEqual(new Uint8Array([42]))
      expect(await smallMgr.getOrOpenChannel('w1')).toBe(channelId)
    }
    finally {
      smallMgr.closeAll()
    }
  })

  // An encrypt failure is the opposite case: the Noise send state is finished (nonce
  // ceiling) or a chunked send left the peer's receive nonce ahead of ours, so every
  // later send on this channel is garbage. Left in the pool, getOrOpenChannel would
  // hand it to every later caller and each would fail identically for up to an hour.
  it('closes the channel when encrypting a call fails, so pooled callers re-resolve', async () => {
    const channelId = await h.openTestChannel('w1')
    sessionStateOf(channelId).session.send.encrypt = () => {
      throw new Error('noise: nonce overflow (hard limit)')
    }

    await expect(h.mgr.call(channelId, 'Test', new Uint8Array([1]))).rejects.toThrow('nonce overflow')
    expect(h.mgr.isOpen(channelId)).toBe(false)
    expect(h.mgr.hasOpenChannel('w1')).toBe(false)

    // The pooled caller gets a NEW channel rather than the dead one.
    const nextPromise = h.mgr.getOrOpenChannel('w1')
    await h.settle()
    await h.simulatePingAccept()
    const nextId = await nextPromise
    expect(nextId).not.toBe(channelId)
    expect(h.mgr.isOpen(nextId)).toBe(true)
  })

  it('closes the channel when encrypting a stream request fails', async () => {
    const channelId = await h.openTestChannel('w1')
    sessionStateOf(channelId).session.send.encrypt = () => {
      throw new Error('noise: nonce overflow (hard limit)')
    }

    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    const onError = vi.fn()
    handle.onError(onError)
    await h.settle()

    expect(onError).toHaveBeenCalledOnce()
    expect(onError.mock.calls[0]![0]).toMatchObject({ source: 'transport' })
    expect(onError.mock.calls[0]![0].message).toMatch(/nonce overflow/)
    expect(h.mgr.isOpen(channelId)).toBe(false)
  })
})

describe('ChannelManager reassembly lifetime', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  async function openSmallMgr(maxMessageSize: number): Promise<{ cm: ChannelManager, channelId: string }> {
    sessions.clear()
    const cm = newTestChannelManager(createMockTransport(h.mockWs, { maxMessageSize: false }), {
      session: { handshake1: mockHandshake1, handshake2: mockHandshake2 },
      testPayloadBudget: maxMessageSize,
      testReassembledCeiling: maxMessageSize,
    })
    const openPromise = cm.openChannel('w1')
    await h.settle()
    if (h.mockWs.readyState !== MockWebSocket.OPEN) {
      await h.mockWs.waitForOpenListener()
      h.mockWs.simulateOpen()
      await h.settle()
    }
    await h.simulatePingAccept()
    return { cm, channelId: await openPromise }
  }

  // (a) A breach must POISON the id, not delete its buffer. Deleting it erased the
  // only record that the id had failed: the next chunk found no buffer, passed the
  // cap check (the deleted bytes no longer counted), allocated a fresh one and let
  // the peer re-accumulate to the limit -- silently, since the breach had already
  // unregistered the handler. That cycle repeats for as long as the peer keeps
  // sending.
  it('drops the rest of a chunked message after it breaches the size limit', async () => {
    const { cm, channelId } = await openSmallMgr(50)
    try {
      const pair = sessions.get(channelId)!
      const errorFn = vi.fn()
      const handle = cm.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onError(errorFn)

      // 30 + 30 > 50: the breach.
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      await h.settle()
      expect(errorFn).toHaveBeenCalledOnce()

      // The peer keeps shovelling. Not one byte may be buffered, and the failure is
      // not re-reported.
      for (let i = 0; i < 200; i++) {
        h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      }
      await h.settle()
      expect(errorFn).toHaveBeenCalledOnce()

      const ch = sessionStateOf(channelId)
      const tombstone = ch.reassembly.get(handle.requestId)
      expect(tombstone).toBeDefined()
      expect(tombstone!.poisoned).toBe(true)
      expect(tombstone!.parts).toHaveLength(0)
      expect(tombstone!.total).toBe(0)
      // A tombstone holds no bytes, so it must not hold a cap slot either.
      expect(ch.reassembly.liveCount()).toBe(0)

      // The message's final chunk reaps the tombstone.
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.LAST, new Uint8Array(30)), { flags: ChannelMessageFlags.LAST }))
      await h.settle()
      expect(ch.reassembly.size()).toBe(0)
      expect(errorFn).toHaveBeenCalledOnce()
    }
    finally {
      cm.closeAll()
    }
  })

  // A throwing stream onError must NOT undo the reassembly poison. The session
  // worker tombstones the id BEFORE it tells the main thread, which then invokes
  // the app's onError; the release that follows keeps the tombstone. Without the
  // tombstone every later chunk of the oversize message would re-enter the
  // unknown-id path -- the per-chunk storm the tombstone exists to prevent.
  it('still poisons a breached id when the stream onError throws', async () => {
    const { cm, channelId } = await openSmallMgr(50)
    try {
      const pair = sessions.get(channelId)!
      let errorCalls = 0
      const handle = cm.stream(channelId, WorkerWatchService.method.watchEvents, {})
      handle.onError(() => {
        errorCalls++
        throw new Error('listener boom')
      })

      // 30 + 30 > 50: the breach. The throwing onError must not escape the message
      // dispatch.
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      await h.settle()
      expect(errorCalls).toBe(1)

      // The id is tombstoned despite the throw, so the remaining chunks are dropped
      // silently rather than re-accumulating and re-reporting.
      const ch = sessionStateOf(channelId)
      expect(ch.reassembly.get(handle.requestId)?.poisoned).toBe(true)
      expect(ch.reassembly.liveCount()).toBe(0)

      for (let i = 0; i < 50; i++)
        h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      await h.settle()
      expect(errorCalls).toBe(1)
    }
    finally {
      cm.closeAll()
    }
  })

  // (b) Every inbound chunked message answers a request THIS side registered, so a
  // first chunk for an id with no live handler can never complete. Buffering it would
  // pin up to maxMessageSize forever, and four such orphans would exhaust the cap and
  // permanently reject every later chunked message on a healthy channel.
  it('drops a chunk for an unknown correlation id without consuming a cap slot', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!

    for (let id = 100; id < 104; id++) {
      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(id), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
    }
    await h.settle()

    const ch = sessionStateOf(channelId)
    expect(ch.reassembly.size()).toBe(0)
    expect(ch.reassembly.liveCount()).toBe(0)

    // The cap is untouched: a real chunked response still reassembles.
    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array())
    const resp = create(InnerRpcResponseSchema, {
      result: {
        case: 'payload',
        value: new Uint8Array([9, 9]),
      },
    })
    const envelope = create(InnerMessageSchema, {
      kind: { case: 'response', value: resp },
    })
    const plaintext = toBinary(InnerMessageSchema, envelope)
    const mid = Math.floor(plaintext.length / 2)
    h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, plaintext.slice(0, mid)), { flags: ChannelMessageFlags.MORE }))
    h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.LAST, plaintext.slice(mid)), { flags: ChannelMessageFlags.LAST }))

    await expect(callPromise).resolves.toEqual(new Uint8Array([9, 9]))
  })

  // (c) A reassembly buffer exists only to feed one request, so it must die with it.
  // The timeout drops the handler; nothing else would ever come back for the bytes.
  it('reaps the reassembly buffer when its request times out', async () => {
    const { cm, channelId } = await openSmallMgr(1024)
    // The fake clock holds the call's timeout alone, so the test ends it.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    try {
      const pair = sessions.get(channelId)!
      const callPromise = cm.call(channelId, 'Test', new Uint8Array(), 1_000)

      h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(FIRST_TEST_REQUEST_ID), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
      await h.settle()
      const ch = sessionStateOf(channelId)
      expect(ch.reassembly.size()).toBe(1)
      expect(ch.reassembly.liveCount()).toBe(1)

      const rejected = expect(callPromise).rejects.toThrow('did not answer')
      await vi.advanceTimersByTimeAsync(1_000)
      await rejected
      await h.settle()

      expect(ch.reassembly.size()).toBe(0)
      expect(ch.reassembly.liveCount()).toBe(0)
    }
    finally {
      vi.useRealTimers()
      cm.closeAll()
    }
  })

  it('reaps the reassembly buffer when a stream listener is removed', async () => {
    const channelId = await h.openTestChannel('w1')
    const pair = sessions.get(channelId)!
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})

    h.mockWs.simulateMessage(encodeWireMessage(channelId, sealWorker(pair.responder, channelId, BigInt(handle.requestId), ChannelMessageFlags.MORE, new Uint8Array(30)), { flags: ChannelMessageFlags.MORE }))
    await h.settle()
    const ch = sessionStateOf(channelId)
    expect(ch.reassembly.size()).toBe(1)

    h.mgr.removeStreamListener(channelId, handle.requestId)
    await h.settle()
    expect(ch.reassembly.size()).toBe(0)
    expect(ch.reassembly.liveCount()).toBe(0)
  })
})

describe('ChannelManager observability hooks onChannelError', () => {
  const h = new ChannelManagerTestHarness()
  beforeEach(() => h.setup())
  afterEach(() => h.teardown())

  it('should fire on RPC error (non-transport)', async () => {
    const channelId = await h.openTestChannel('w1')
    const cb = vi.fn()
    h.mgr.onChannelError(cb)

    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array())
    const rejected = expect(callPromise).rejects.toThrow('rpc failed')
    await h.sendErrorResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, 'rpc failed')
    await rejected

    expect(cb).toHaveBeenCalledOnce()
    expect(cb.mock.calls[0]?.[0]).toBe('w1')
    expect(cb.mock.calls[0]?.[1]?.source).toBe('rpc')
  })

  it('should fire on stream error (non-transport)', async () => {
    const channelId = await h.openTestChannel('w1')
    const cb = vi.fn()
    h.mgr.onChannelError(cb)

    const errorFn = vi.fn()
    const handle = h.mgr.stream(channelId, WorkerWatchService.method.watchEvents, {})
    handle.onError(errorFn)

    await h.sendStreamErrorFromWorker(channelId, handle.requestId, 'stream broke')

    expect(cb).toHaveBeenCalledOnce()
    expect(cb.mock.calls[0]?.[0]).toBe('w1')
    expect(cb.mock.calls[0]?.[1]?.source).toBe('stream')
  })

  it('should not fire after unsubscribe', async () => {
    const channelId = await h.openTestChannel('w1')
    const cb = vi.fn()
    const unsub = h.mgr.onChannelError(cb)
    unsub()

    const callPromise = h.mgr.call(channelId, 'Test', new Uint8Array())
    const rejected = expect(callPromise).rejects.toThrow('rpc failed')
    await h.sendErrorResponseFromWorker(channelId, FIRST_TEST_REQUEST_ID, 'rpc failed')
    await rejected

    expect(cb).not.toHaveBeenCalled()
  })
})
