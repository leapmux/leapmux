import type { LocalBusyWork, LocalWorkerStatus, RelayReceiver, TunnelConfig } from './platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { RelayReadResponse } from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import type { SetDevtoolsRequest } from '~/generated/proto/leapmux/v1/setup_pb'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { createClient } from '@connectrpc/connect'
import { emit } from '@tauri-apps/api/event'
import { clearMocks, mockIPC, mockWindows } from '@tauri-apps/api/mocks'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED,
  TAURI_EVENT_SIDECAR_LOG,
  TAURI_EVENT_SSH_AUTH_PROMPT,
  TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED,
  TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
  TAURI_IPC_HEADER_SESSION_BINDING,
} from '~/generated/contracts/desktop'
import {
  BrowserAuthKind,
  EndDesktopSessionRequestSchema,
  EndDesktopSessionResponseSchema,
  HeaderValuesSchema,
  ProxyHttpResponseSchema,
  RelayCloseSchema,
  RelayReadBatchResponseSchema,
  RelayReadResponseSchema,
  TunnelBindFailureReason,
} from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import { ChannelClass, ChannelService, OpenChannelRequestSchema, OpenChannelResponseSchema } from '~/generated/proto/leapmux/v1/channel_pb'
import { SetDevtoolsRequestSchema, SetDevtoolsResponseSchema, SetupCliCommandState, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'
import { storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { setElevationPrompter } from '~/lib/elevationPrompt'
import { deferred, settle } from '~/test-support/async'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { DESKTOP_SESSION_HEADER, desktopFetch, desktopHub, desktopSetup, getCapabilities, GO_BACK_MENU_ID, GO_FORWARD_MENU_ID, isLocalBusyWorkEmpty, localWorkerId, localWorkerStatus, observeWindowMode, openExternalUrl, parseDesktopBehaviorRefusals, parseLaunchVisibility, parseQuitConfirmEvent, parseRelayClosePayload, platformBridge, readClipboardImage, resetDesktopBridgeStateForTests, resetPlatformRuntimeState, restoreWindowGeometry, setMenuItemEnabled, windowExitFullscreen, windowSetTitle } from './platformBridge'
import { decodeProxyResponse as decodeProxyResponseEnvelope } from './proxyResponse'
import { TauriRelayWebSocket } from './tauriRelaySocket'

// Only `openExternalUrl` reaches a toast from this module, and its contract is
// the MESSAGE it reports -- not oat's DOM, which jsdom has no host for.
const showWarnToastWithLoggedCause = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', () => ({ showWarnToastWithLoggedCause }))

function encodeProxyResponseEnvelope(response: {
  status: number
  headers: Record<string, string[]>
  body: ArrayBuffer
}): ArrayBuffer {
  const bytes = toBinary(ProxyHttpResponseSchema, create(ProxyHttpResponseSchema, {
    status: response.status,
    headers: Object.fromEntries(
      Object.entries(response.headers).map(([name, values]) => [
        name,
        create(HeaderValuesSchema, { values }),
      ]),
    ),
    body: new Uint8Array(response.body),
  }))
  return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer
}

type RelayReadItem
  = | { data: Uint8Array }
    | { close: { code: number, reason: string, wasClean: boolean } }
    | { channelOverflow: string }

function relayRead(cursor: bigint, item: RelayReadItem) {
  const value = 'data' in item
    ? { case: 'data' as const, value: item.data }
    : 'close' in item
      ? {
          case: 'close' as const,
          value: create(RelayCloseSchema, item.close),
        }
      : { case: 'channelOverflow' as const, value: item.channelOverflow }
  return create(RelayReadResponseSchema, { cursor, item: value })
}

/** The bytes of `view` alone, in a buffer that holds nothing else. */
function exactBuffer(view: Uint8Array): ArrayBuffer {
  return view.buffer.slice(view.byteOffset, view.byteOffset + view.byteLength) as ArrayBuffer
}

function encodeRelayRead(cursor: bigint, item: RelayReadItem): ArrayBuffer {
  return exactBuffer(toBinary(RelayReadResponseSchema, relayRead(cursor, item)))
}

describe('desktopFetch', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('passes the binary opening RPC through the raw desktop proxy', async () => {
    const request = create(OpenChannelRequestSchema, { workerId: 'worker', handshakePayload: Uint8Array.of(0, 255, 128) })
    const response = create(OpenChannelResponseSchema, { channelId: 'channel', handshakePayload: Uint8Array.of(255, 0, 192) })
    const invoke = vi.fn(async (_cmd: string, _body: unknown, _options: { headers: Record<string, string> }) =>
      encodeProxyResponseEnvelope({
        status: 200,
        headers: { 'content-type': ['application/proto'] },
        body: toBinary(OpenChannelResponseSchema, response).slice().buffer,
      }))
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = { invoke }
    const { channelTransport } = await import('./transport')
    const result = await createClient(ChannelService, channelTransport).openChannel(request)
    const [cmd, body, options] = invoke.mock.calls[0]!
    expect(cmd).toBe('proxy_http')
    expect(new Headers(JSON.parse(atob(options.headers['headers-b64']!))).get('content-type')).toBe('application/proto')
    expect(body).toEqual(toBinary(OpenChannelRequestSchema, request))
    expect(result).toEqual(response)
  })

  it('preserves repeated response header values', async () => {
    mockIPC((cmd) => {
      if (cmd === 'proxy_http') {
        return encodeProxyResponseEnvelope({
          status: 200,
          headers: {
            'x-repeated': ['one', 'two'],
          },
          body: new ArrayBuffer(0),
        })
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const response = await desktopFetch('https://hub.example/test')
    expect(response.headers.get('x-repeated')).toBe('one, two')
  })

  it('accepts raw response bytes serialized by Tauri fallback IPC', async () => {
    const wire = encodeProxyResponseEnvelope({
      status: 200,
      headers: {
        'content-type': [
          'text/plain',
        ],
      },
      body: new TextEncoder().encode('fallback').buffer,
    })
    mockIPC((cmd) => {
      if (cmd === 'proxy_http')
        return Array.from(new Uint8Array(wire))
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const response = await desktopFetch('https://hub.example/test')

    expect(await response.text()).toBe('fallback')
  })

  it('constructs a bodyless response for status 204', async () => {
    mockIPC((cmd) => {
      if (cmd === 'proxy_http') {
        return encodeProxyResponseEnvelope({
          status: 204,
          headers: {},
          body: new ArrayBuffer(0),
        })
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const response = await desktopFetch('https://hub.example/no-content')

    expect(response.status).toBe(204)
    expect(await response.text()).toBe('')
  })

  it('rejects with AbortError when the signal aborts while the call is in flight', async () => {
    const started = deferred<void>()
    const cancelled = deferred<void>()
    const reply = deferred<ArrayBuffer>()
    let proxyRequestId = ''
    let cancelledRequestId = ''
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {
      invoke: (cmd: string, args?: unknown, options?: { headers?: Record<string, string> }) => {
        if (cmd === 'proxy_http') {
          proxyRequestId = options?.headers?.['request-id'] ?? ''
          started.resolve()
          return reply.promise
        }
        if (cmd === 'cancel_request') {
          cancelledRequestId = (args as { requestId: string }).requestId
          cancelled.resolve()
          return Promise.resolve(null)
        }
        throw new Error(`unmocked Tauri command: ${cmd}`)
      },
    }

    const controller = new AbortController()
    const call = desktopFetch('https://hub.example/test', { signal: controller.signal })
    await started.promise
    const rejected = vi.fn()
    const observed = call.catch(rejected)
    controller.abort()
    try {
      await cancelled.promise
      // Drain the queued promise callbacks while the native reply is still held.
      await settle()
      expect(rejected).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ name: 'AbortError' }))
      expect(proxyRequestId).not.toBe('')
      expect(cancelledRequestId).toBe(proxyRequestId)
    }
    finally {
      reply.resolve(encodeProxyResponseEnvelope({
        status: 200,
        headers: {},
        body: new ArrayBuffer(0),
      }))
      await observed
    }
  })

  it('rejects with AbortError when the signal is already aborted', async () => {
    const invoked: string[] = []
    mockIPC((cmd) => {
      invoked.push(cmd)
      return encodeProxyResponseEnvelope({
        status: 200,
        headers: {},
        body: new ArrayBuffer(0),
      })
    })

    const controller = new AbortController()
    controller.abort()
    await expect(desktopFetch('https://hub.example/test', { signal: controller.signal }))
      .rejects
      .toMatchObject({ name: 'AbortError' })
    expect(invoked).toEqual([])
  })

  it('removes the abort listener once the call settles', async () => {
    mockIPC((cmd) => {
      if (cmd === 'proxy_http') {
        return encodeProxyResponseEnvelope({
          status: 200,
          headers: {},
          body: new ArrayBuffer(0),
        })
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const controller = new AbortController()
    const removed = vi.spyOn(controller.signal, 'removeEventListener')
    await desktopFetch('https://hub.example/test', { signal: controller.signal })
    expect(removed).toHaveBeenCalledWith('abort', expect.any(Function))
  })

  it('sends the request body raw and the request metadata in invoke headers', async () => {
    // mockIPC drops the InvokeOptions, and the metadata rides there -- hand-roll
    // the internals invoke so the headers are observable.
    const calls: Array<{ cmd: string, args: unknown, options?: { headers?: Record<string, string> } | undefined }> = []
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {
      invoke: (cmd: string, args?: unknown, options?: { headers?: Record<string, string> }) => {
        calls.push({ cmd, args, options })
        return Promise.resolve(encodeProxyResponseEnvelope({
          status: 200,
          headers: {},
          body: new ArrayBuffer(0),
        }))
      },
    }

    const body = new Uint8Array([1, 2, 3])
    await desktopFetch('https://hub.example/rpc/Method?x=1', {
      method: 'POST',
      headers: { 'content-type': 'application/grpc+proto' },
      body,
    })

    expect(calls).toHaveLength(1)
    expect(calls[0]!.cmd).toBe('proxy_http')
    // The body crosses as the raw invoke body: no base64 anywhere.
    expect(calls[0]!.args).toBe(body)
    const headers = calls[0]!.options?.headers ?? {}
    expect(headers.method).toBe('POST')
    expect(headers.path).toBe('/rpc/Method?x=1')
    expect(JSON.parse(atob(headers['headers-b64']!))).toEqual({
      'content-type': 'application/grpc+proto',
    })
  })
})

describe('ProxyHttpResponse wire data', () => {
  it('round-trips meta and a multi-KB binary body through encode and decode', () => {
    const body = new Uint8Array(4096)
    for (let i = 0; i < body.length; i++)
      body[i] = (i * 7) % 256
    const resp = {
      status: 201,
      headers: {
        'x-repeated': ['one', 'two'],
        'content-type': ['application/grpc+proto'],
      },
      body: body.buffer as ArrayBuffer,
    }

    const decoded = decodeProxyResponseEnvelope(encodeProxyResponseEnvelope(resp))

    expect(decoded.status).toBe(201)
    expect(decoded.headers).toEqual(resp.headers)
    // Array.from: jsdom typed arrays of another realm defeat toEqual.
    expect(Array.from(new Uint8Array(decoded.body))).toEqual(Array.from(body))
  })

  it('round-trips an empty body', () => {
    const decoded = decodeProxyResponseEnvelope(encodeProxyResponseEnvelope({
      status: 204,
      headers: {},
      body: new ArrayBuffer(0),
    }))
    expect(decoded.status).toBe(204)
    expect(decoded.headers).toEqual({})
    expect(decoded.body.byteLength).toBe(0)
  })

  it('rejects a truncated envelope instead of slicing past the buffer', () => {
    const encoded = encodeProxyResponseEnvelope({
      status: 200,
      headers: {},
      body: new ArrayBuffer(0),
    })
    expect(() => decodeProxyResponseEnvelope(encoded.slice(0, 2))).toThrow(/premature EOF/)
    expect(() => decodeProxyResponseEnvelope(new Uint8Array([0x1A, 0x05, 0x01]))).toThrow(/premature EOF/)
  })
})

describe('readClipboardImage', () => {
  let originalGetContext: typeof HTMLCanvasElement.prototype.getContext
  let originalToBlob: typeof HTMLCanvasElement.prototype.toBlob
  let originalImageData: typeof globalThis.ImageData | undefined

  beforeEach(() => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    // jsdom doesn't ship ImageData / a 2d context / toBlob — stub the shapes
    // readClipboardImage relies on. The fake context's putImageData is a no-op
    // and toBlob invents a Blob with the requested MIME so the File the
    // function returns has the right type.
    originalGetContext = HTMLCanvasElement.prototype.getContext
    originalToBlob = HTMLCanvasElement.prototype.toBlob
    originalImageData = (globalThis as { ImageData?: typeof globalThis.ImageData }).ImageData

    HTMLCanvasElement.prototype.getContext = vi.fn(() => ({
      putImageData: vi.fn(),
    })) as unknown as typeof HTMLCanvasElement.prototype.getContext
    HTMLCanvasElement.prototype.toBlob = function (cb: BlobCallback, type?: string) {
      cb(new Blob([
        new Uint8Array([0x89, 0x50, 0x4E, 0x47]),
      ], { type: type ?? 'image/png' }))
    } as typeof HTMLCanvasElement.prototype.toBlob
    ;(globalThis as { ImageData: unknown }).ImageData = class {
      constructor(public data: Uint8ClampedArray, public width: number, public height: number) {}
    }
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    HTMLCanvasElement.prototype.getContext = originalGetContext
    HTMLCanvasElement.prototype.toBlob = originalToBlob
    if (originalImageData)
      (globalThis as { ImageData: unknown }).ImageData = originalImageData
    else
      delete (globalThis as { ImageData?: unknown }).ImageData
  })

  it('returns null when not running in Tauri', async () => {
    expect(await readClipboardImage()).toBeNull()
  })

  it('returns a PNG File when the Tauri clipboard holds an image', async () => {
    mockIPC((cmd) => {
      if (cmd === 'plugin:clipboard-manager|read_image')
        return 1 // resource id
      if (cmd === 'plugin:image|rgba')
        return new Uint8Array([255, 0, 0, 255, 0, 255, 0, 255]) // 2 RGBA pixels
      if (cmd === 'plugin:image|size')
        return { width: 2, height: 1 }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const file = await readClipboardImage()
    expect(file).not.toBeNull()
    expect(file?.type).toBe('image/png')
    expect(file?.size).toBeGreaterThan(0)
  })

  it('returns null on a zero-sized image', async () => {
    mockIPC((cmd) => {
      if (cmd === 'plugin:clipboard-manager|read_image')
        return 1
      if (cmd === 'plugin:image|rgba')
        return new Uint8Array()
      if (cmd === 'plugin:image|size')
        return { width: 0, height: 0 }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    expect(await readClipboardImage()).toBeNull()
  })

  it('returns null when the plugin throws', async () => {
    mockIPC(() => {
      throw new Error('clipboard read failed')
    })

    expect(await readClipboardImage()).toBeNull()
  })

  it('releases the Image resource after a successful read', async () => {
    const calls: string[] = []
    mockIPC((cmd) => {
      calls.push(cmd)
      if (cmd === 'plugin:clipboard-manager|read_image')
        return 1
      if (cmd === 'plugin:image|rgba')
        return new Uint8Array([255, 0, 0, 255])
      if (cmd === 'plugin:image|size')
        return { width: 1, height: 1 }
      if (cmd === 'plugin:resources|close')
        return undefined
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    await readClipboardImage()
    expect(calls).toContain('plugin:resources|close')
  })

  it('releases the Image resource when decoding fails after acquisition', async () => {
    const calls: string[] = []
    mockIPC((cmd) => {
      calls.push(cmd)
      if (cmd === 'plugin:clipboard-manager|read_image')
        return 1
      if (cmd === 'plugin:image|rgba')
        throw new Error('rgba failed')
      if (cmd === 'plugin:resources|close')
        return undefined
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    expect(await readClipboardImage()).toBeNull()
    expect(calls).toContain('plugin:resources|close')
  })
})

describe('desktopSetup', () => {
  afterEach(() => {
    platformBridge.adoptSetupSession('')
    clearMocks()
  })

  it('cancels a native inspection while the sidecar is still reading', async () => {
    platformBridge.adoptSetupSession('reading-session')
    const entered = deferred<void>()
    const reply = deferred<ArrayBuffer>()
    const cancel = vi.fn()
    mockIPC((command, payload) => {
      if (command === 'get_developer_tools') {
        entered.resolve()
        return reply.promise
      }
      if (command === 'cancel_request')
        return cancel(payload)
      throw new Error(`Unexpected native command ${command}`)
    })
    const controller = new AbortController()
    const read = desktopSetup.getDevtools({}, { signal: controller.signal }).catch((err: unknown) => err)
    await entered.promise
    controller.abort()
    try {
      await vi.waitFor(() => expect(cancel).toHaveBeenCalledWith({
        requestId: expect.any(String),
      }))
    }
    finally {
      reply.resolve(new ArrayBuffer(0))
    }
    expect(await read).toMatchObject({ name: 'AbortError' })
  })

  it('sends typed protobuf and reads back developer tools status', async () => {
    platformBridge.adoptSetupSession('first-session')
    const restoreFailures = ['first', 'second'].map(name => ({
      instruction: `Restore ${name}`,
      sourcePath: `/backup/${name}`,
      destinationPath: `/skills/${name}`,
    }))
    const status = {
      destinationId: 'machine',
      terminal: {
        cliCommands: [
          { command: 'leapmux', state: SetupCliCommandState.MISSING },
          { command: 'lmx', state: SetupCliCommandState.EXTERNAL },
        ],
        notes: [
          { severity: SetupNoteSeverity.WARNING },
        ],
      },
      agents: {
        skillHealth: { current: 12, modified: 2 },
      },
    }
    const requests: SetDevtoolsRequest[] = []
    mockIPC((command, payload) => {
      expect(command).toBe('set_developer_tools')
      const request = fromBinary(SetDevtoolsRequestSchema, payload as Uint8Array)
      requests.push(request)
      return toBinary(SetDevtoolsResponseSchema, create(SetDevtoolsResponseSchema, {
        status,
        ...(request.resolveNoteIds.length
          ? { applyError: 'Partial setup', restoreFailures }
          : {}),
      }))
    })
    const invoke = vi.spyOn(window.__TAURI_INTERNALS__ as { invoke: typeof import('@tauri-apps/api/core').invoke }, 'invoke')
    try {
      const toggle = await desktopSetup.setDevtools({ terminal: true, expectedDestinationId: 'machine' })
      expect(toggle.status).toMatchObject(status)
      const result = await desktopSetup.setDevtools({
        resolveNoteIds: ['a', 'b'],
      })
      expect(result).toMatchObject({ status, applyError: 'Partial setup', restoreFailures })
      expect(requests).toMatchObject([
        { terminal: true, expectedDestinationId: 'machine', resolveNoteIds: [] },
        {
          expectedDestinationId: '',
          resolveNoteIds: ['a', 'b'],
        },
      ])
      expect(requests[1]?.terminal).toBeUndefined()
      expect(invoke).toHaveBeenCalledTimes(2)
      for (const call of invoke.mock.calls) {
        expect(call[2]).toMatchObject({
          headers: { [TAURI_IPC_HEADER_SESSION_BINDING]: 'first-session' },
        })
      }
    }
    finally {
      invoke.mockRestore()
    }
  })

  it('refuses the retired binding even when the webview reads the old session again', async () => {
    platformBridge.adoptSetupSession('outgoing')
    mockIPC((command, payload) => {
      expect(command).toBe('end_desktop_session')
      expect(fromBinary(EndDesktopSessionRequestSchema, payload as Uint8Array).expectedSessionBinding).toBe('outgoing')
      return toBinary(EndDesktopSessionResponseSchema, create(EndDesktopSessionResponseSchema, { hubLogoutConfirmed: true }))
    })
    await platformBridge.endDesktopSession('outgoing')
    platformBridge.adoptSetupSession('outgoing')
    await expect(desktopSetup.getDevtools({})).rejects.toThrow('Sign in again')
  })

  it('accepts a session binding only from the private envelope', async () => {
    const encoded = (binding: string) => toBinary(ProxyHttpResponseSchema, create(ProxyHttpResponseSchema, {
      status: 200,
      headers: {
        [DESKTOP_SESSION_HEADER]: {
          values: ['hub-supplied'],
        },
      },
      sessionBinding: binding,
    }))
    mockIPC(() => encoded('native-binding'))
    expect((await desktopFetch('https://hub.example/current')).headers.get(DESKTOP_SESSION_HEADER)).toBe('native-binding')
    mockIPC(() => encoded(''))
    expect((await desktopFetch('https://hub.example/current')).headers.has(DESKTOP_SESSION_HEADER)).toBe(false)
  })
})

describe('platformBridge tunnel operations', () => {
  const config: TunnelConfig = {
    workerId: 'worker',
    type: 'port_forward',
    targetAddr: '127.0.0.1',
    targetPort: 3000,
    bindAddr: '127.0.0.1',
    bindPort: 3010,
  }
  const info = { ...config, id: 'tunnel' }
  const list = {
    tunnels: [info],
    channelEpoch: 'outgoing-epoch',
  }
  let dispose: () => void
  let scope: WorkerTrustScope
  let account: AbortController

  function adopt(userId: string): WorkerTrustScope {
    account.abort()
    account = new AbortController()
    scope = {
      userId,
      storageAccount: storageAccountFor(TEST_HUB, userId),
      signal: account.signal,
      generation: scope.generation + 1,
    }
    return scope
  }

  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    account = new AbortController()
    scope = {
      userId: 'outgoing',
      storageAccount: storageAccountFor(TEST_HUB, 'outgoing'),
      signal: account.signal,
      generation: 1,
    }
    dispose = platformBridge.setWorkerTrustScope(() => scope)
  })

  afterEach(() => {
    dispose()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('resets the epoch returned by the sidecar for the outgoing account', async () => {
    const calls: unknown[] = []
    mockIPC((cmd, args) => {
      calls.push([cmd, args])
      if (cmd === 'list_tunnels')
        return list
      if (cmd === 'reset_tunnels')
        return undefined
      throw new Error(`unmocked: ${cmd}`)
    })
    await platformBridge.resetTunnels(scope)
    expect(calls).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'outgoing-epoch' },
      ],
    ])
  })

  it('blocks all operations during reset and coalesces explicit retries of its exact epoch', async () => {
    const firstReset = deferred<void>()
    const retryReset = deferred<void>()
    const resetStarted = deferred<void>()
    const retryStarted = deferred<void>()
    const calls: Array<[string, unknown]> = []
    let resets = 0
    const resetStatuses: unknown[] = []
    const stopThrowingStatus = platformBridge.onDesktopResetStatusChange((status) => {
      if (status === null)
        throw new Error('observer failed on reset success')
    })
    const stopResetStatus = platformBridge.onDesktopResetStatusChange(status => resetStatuses.push(status))
    mockIPC((cmd, args) => {
      calls.push([cmd, args])
      switch (cmd) {
        case 'list_tunnels':
          return {
            ...list,
            channelEpoch: resets < 2
              ? 'outgoing-epoch'
              : 'successor-epoch',
          }
        case 'reset_tunnels':
          resets++
          if (resets === 1) {
            resetStarted.resolve()
            return firstReset.promise
          }
          retryStarted.resolve()
          return retryReset.promise
        case 'create_tunnel':
          return { kind: 'created', info }
        case 'delete_tunnel':
          return undefined
        default:
          throw new Error(`unmocked: ${cmd}`)
      }
    })

    const reset = expect(platformBridge.resetTunnels(scope)).rejects.toMatchObject({
      cause: expect.objectContaining({ message: 'reply lost' }),
    })
    adopt('outgoing')
    const blockedList = expect(platformBridge.listTunnels(scope)).rejects.toThrow('finish the desktop tunnel reset')
    const blockedCreate = expect(platformBridge.createTunnel(config, scope, async () => 'key')).rejects.toThrow('finish the desktop tunnel reset')
    const blockedDelete = expect(platformBridge.deleteTunnel('tunnel', scope)).rejects.toThrow('finish the desktop tunnel reset')
    await resetStarted.promise
    expect(calls.map(([cmd]) => cmd)).toEqual(['list_tunnels', 'reset_tunnels'])
    firstReset.reject(new Error('reply lost'))
    await Promise.all([
      reset,
      blockedList,
      blockedCreate,
      blockedDelete,
    ])

    await expect(platformBridge.listTunnels(scope)).rejects.toThrow('finish the desktop tunnel reset')
    expect(resets).toBe(1)
    const create = platformBridge.createTunnel(config, scope, async () => 'key')
    const remove = platformBridge.deleteTunnel('tunnel', scope)
    await retryStarted.promise
    expect(calls).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'outgoing-epoch' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'outgoing-epoch' },
      ],
    ])
    retryReset.resolve()
    await expect(create).resolves.toEqual({ kind: 'created', info })
    await remove
    stopThrowingStatus()
    stopResetStatus()
    expect(resetStatuses).toHaveLength(3)
    expect(resetStatuses[0]).toBeNull()
    expect(resetStatuses[1]).toBeInstanceOf(Error)
    expect(resetStatuses[2]).toBeNull()
    expect(calls).toContainEqual([
      'create_tunnel',
      {
        config: {
          ...config,
          expectedWorkerKeysHex: 'key',
          expectedUserId: 'outgoing',
          channelEpoch: 'successor-epoch',
        },
      },
    ])
    expect(calls).toContainEqual([
      'delete_tunnel',
      { tunnelId: 'tunnel', channelEpoch: 'successor-epoch', expectedUserId: 'outgoing' },
    ])
    expect(resets).toBe(2)
  })

  it('retries the outgoing list only if reset failed before capturing an epoch', async () => {
    const calls: Array<[string, unknown]> = []
    mockIPC((cmd, args) => {
      calls.push([cmd, args])
      if (cmd === 'list_tunnels') {
        if (calls.length === 1)
          throw new Error('desktop unavailable')
        return list
      }
      return undefined
    })
    await expect(platformBridge.resetTunnels(scope)).rejects.toMatchObject({
      cause: expect.objectContaining({ message: 'desktop unavailable' }),
    })
    adopt('successor')
    await platformBridge.retryDesktopReset()
    await platformBridge.deleteTunnel('tunnel', scope)
    expect(calls).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'outgoing-epoch' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'successor' },
      ],
      [
        'delete_tunnel',
        { tunnelId: 'tunnel', channelEpoch: 'outgoing-epoch', expectedUserId: 'successor' },
      ],
    ])
  })

  it.each(['reply', 'rejection'] as const)('refuses a native list %s overtaken by account retirement', async (outcome) => {
    const nativeListing = deferred<typeof list>()
    const entered = deferred<void>()
    const nativeFailure = new Error('native list failed')
    let retireAfterScopeCheck = false
    dispose()
    dispose = platformBridge.setWorkerTrustScope(() => {
      const checked = scope
      if (retireAfterScopeCheck) {
        retireAfterScopeCheck = false
        queueMicrotask(() => adopt('outgoing'))
      }
      return checked
    })
    mockIPC(() => {
      entered.resolve()
      return nativeListing.promise.finally(() => {
        retireAfterScopeCheck = true
      })
    })

    const originalScope = scope
    const listing = expect(platformBridge.listTunnels(originalScope)).rejects.toMatchObject({ name: 'AbortError' })
    await entered.promise
    if (outcome === 'reply')
      nativeListing.resolve(list)
    else
      nativeListing.reject(nativeFailure)
    await listing
    expect(originalScope.signal.aborted).toBe(true)
  })

  it('serializes native snapshots without holding a later list across create trust', async () => {
    const heldListing = deferred<typeof list>()
    const firstReadStarted = deferred<void>()
    const trustStarted = deferred<void>()
    const trust = deferred<string>()
    const currentListing = { ...list, channelEpoch: 'replacement-epoch' }
    const calls: Array<[string, unknown]> = []
    let listings = 0
    mockIPC((cmd, args) => {
      calls.push([cmd, args])
      if (cmd === 'list_tunnels') {
        if (listings++ === 0) {
          firstReadStarted.resolve()
          return heldListing.promise
        }
        return currentListing
      }
      if (cmd === 'create_tunnel')
        return { kind: 'created', info }
      return undefined
    })

    const first = platformBridge.listTunnels(scope).catch((cause: unknown) => cause)
    await firstReadStarted.promise
    const create = platformBridge.createTunnel(config, scope, () => {
      trustStarted.resolve()
      return trust.promise
    })
    await settle()
    const beforeReply = [...calls]
    heldListing.resolve(list)
    const firstResult = await first
    await trustStarted.promise
    await expect(platformBridge.listTunnels(scope)).resolves.toEqual(currentListing)
    trust.resolve('key')
    await expect(create).resolves.toEqual({ kind: 'created', info })
    await platformBridge.resetTunnels(scope)

    expect(firstResult).toEqual(list)
    expect(beforeReply).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
    ])
    expect(calls).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'create_tunnel',
        {
          config: expect.objectContaining({ channelEpoch: 'replacement-epoch' }),
        },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'replacement-epoch' },
      ],
    ])
  })

  it('lets reset and the successor proceed while a retired native list is held', async () => {
    const heldListing = deferred<typeof list>()
    const oldReadStarted = deferred<void>()
    const calls: Array<[string, unknown]> = []
    let outgoingReads = 0
    let nativeEpoch = list.channelEpoch
    mockIPC((cmd, args) => {
      calls.push([cmd, args])
      switch (cmd) {
        case 'list_tunnels': {
          const { expectedUserId } = args as { expectedUserId: string }
          if (expectedUserId === 'outgoing' && ++outgoingReads === 2) {
            oldReadStarted.resolve()
            return heldListing.promise
          }
          return {
            tunnels: expectedUserId === 'outgoing'
              ? [info]
              : [],
            channelEpoch: nativeEpoch,
          }
        }
        case 'reset_tunnels':
          if ((args as { channelEpoch: string }).channelEpoch === nativeEpoch)
            nativeEpoch = 'successor-epoch'
          return undefined
        default:
          throw new Error(`unmocked: ${cmd}`)
      }
    })

    await expect(platformBridge.listTunnels(scope)).resolves.toEqual(list)
    const oldListing = platformBridge.listTunnels(scope).catch((err: unknown) => err)
    await oldReadStarted.promise
    const queuedListing = platformBridge.listTunnels(scope).catch((err: unknown) => err)
    await settle()
    nativeEpoch = 'replacement-epoch'
    const reset = platformBridge.resetTunnels(scope)
    adopt('successor')
    const successorListing = platformBridge.listTunnels(scope)
    await reset
    const successorResult = await successorListing
    heldListing.resolve(list)
    const [oldResult, queuedResult] = await Promise.all([oldListing, queuedListing])
    await platformBridge.resetTunnels(scope)

    expect(successorResult).toEqual({ tunnels: [], channelEpoch: 'successor-epoch' })
    expect(oldResult).toMatchObject({ name: 'AbortError' })
    expect(queuedResult).toMatchObject({ name: 'AbortError' })
    expect(calls).toEqual([
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'outgoing' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'replacement-epoch' },
      ],
      [
        'list_tunnels',
        { expectedUserId: 'successor' },
      ],
      [
        'reset_tunnels',
        { channelEpoch: 'successor-epoch' },
      ],
    ])
  })

  it('preserves a live native list failure and starts the next scoped read', async () => {
    const heldListing = deferred<typeof list>()
    const firstReadStarted = deferred<void>()
    const nativeFailure = new Error('native list failed')
    let calls = 0
    mockIPC(() => {
      if (++calls === 1) {
        firstReadStarted.resolve()
        return heldListing.promise
      }
      return list
    })

    const first = expect(platformBridge.listTunnels(scope)).rejects.toBe(nativeFailure)
    await firstReadStarted.promise
    const next = platformBridge.listTunnels(scope)
    heldListing.reject(nativeFailure)
    await first
    await expect(next).resolves.toEqual(list)
    expect(calls).toBe(2)
  })

  it('resolves trust after the epoch lookup and refuses dispatch when trust changes', async () => {
    const epoch = deferred<typeof list>()
    const entered = deferred<void>()
    const invocations: string[] = []
    mockIPC((cmd) => {
      invocations.push(cmd)
      entered.resolve()
      return epoch.promise
    })
    let approved = true
    const resolveTrust = vi.fn(async () => {
      if (!approved)
        throw new Error('verify the Worker key again')
      return 'approved-key'
    })
    const create = expect(platformBridge.createTunnel(config, scope, resolveTrust)).rejects.toThrow('verify the Worker key again')
    await entered.promise
    expect(resolveTrust).not.toHaveBeenCalled()
    approved = false
    epoch.resolve(list)
    await create
    expect(invocations).toEqual(['list_tunnels'])
  })

  it('refuses create if the epoch lookup outlives its identity, including same-user adoption', async () => {
    const epoch = deferred<typeof list>()
    const entered = deferred<void>()
    const invocations: string[] = []
    mockIPC((cmd) => {
      invocations.push(cmd)
      entered.resolve()
      return epoch.promise
    })
    const resolveTrust = vi.fn(async () => 'approved-key')
    const create = expect(platformBridge.createTunnel(config, scope, resolveTrust)).rejects.toMatchObject({ name: 'AbortError' })
    await entered.promise
    adopt('outgoing')
    epoch.resolve(list)
    await create
    expect(resolveTrust).not.toHaveBeenCalled()
    expect(invocations).toEqual(['list_tunnels'])
  })

  it('refuses native create when the final resolver returns no trust', async () => {
    const invocations: string[] = []
    mockIPC((cmd) => {
      invocations.push(cmd)
      return list
    })
    await expect(platformBridge.createTunnel(config, scope, async () => '')).rejects.toThrow('verified Worker key')
    expect(invocations).toEqual(['list_tunnels'])
  })

  it.each([TunnelBindFailureReason.ADDRESS_IN_USE, TunnelBindFailureReason.ADDRESS_UNAVAILABLE])('passes native bind failure reason %i to the caller', async (reason) => {
    const outcome = {
      kind: 'bindFailure',
      bindFailure: { reason, message: 'The requested socket is unavailable.' },
    }
    mockIPC(cmd => cmd === 'create_tunnel'
      ? outcome
      : list)

    await expect(platformBridge.createTunnel(config, scope, async () => 'verified-key')).resolves.toEqual(outcome)
  })

  it.each([TunnelBindFailureReason.UNSPECIFIED, 999])('rejects unknown native bind failure reason %i', async (reason) => {
    mockIPC(cmd => cmd === 'create_tunnel'
      ? {
          kind: 'bindFailure',
          bindFailure: { reason, message: 'The requested socket is unavailable.' },
        }
      : list)

    await expect(platformBridge.createTunnel(config, scope, async () => 'verified-key'))
      .rejects
      .toThrow('The desktop returned an unknown tunnel bind failure.')
  })

  it('replays deletion natively and derives bulk targets from the scoped list', async () => {
    const invocations: string[] = []
    const args: unknown[] = []
    mockIPC((cmd, value) => {
      invocations.push(cmd)
      args.push(value)
      return { ...list, tunnels: [] }
    })
    await platformBridge.deleteTunnel('removed', scope)
    await expect(platformBridge.deleteTunnels('w1', scope)).resolves.toEqual([])
    expect(invocations).toEqual(['list_tunnels', 'delete_tunnel', 'list_tunnels'])
    expect(args[1]).toEqual({
      tunnelId: 'removed',
      channelEpoch: list.channelEpoch,
      expectedUserId: scope.userId,
    })
  })

  it('keeps browser reset and list free of native invocations', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    await expect(platformBridge.resetTunnels(scope)).resolves.toBeUndefined()
    await expect(platformBridge.listTunnels(scope)).resolves.toEqual({ tunnels: [], channelEpoch: '' })
  })
})

describe('restoreWindowGeometry', () => {
  let calls: Array<{ cmd: string, args: Record<string, unknown> }>

  // Record every IPC call and answer the window-state queries with `state`,
  // so the mode the save handler computes is controllable per test.
  // Returns the live state, so a test can move the window's mode part-way
  // through: the saver reads it on every resize, which is how "the user took
  // the mode back" is expressed.
  function installIPC(state: { fullscreen: boolean, maximized: boolean }) {
    mockIPC((cmd, args) => {
      calls.push({ cmd, args: (args ?? {}) as Record<string, unknown> })
      switch (cmd) {
        case 'plugin:window|is_fullscreen':
          return state.fullscreen
        case 'plugin:window|is_maximized':
          return state.maximized
        default:
          return null
      }
    })
    return state
  }

  const cmds = () => calls.map(c => c.cmd)
  const saved = () => calls.find(c => c.cmd === 'save_window_geometry')?.args

  beforeEach(() => {
    calls = []
    mockWindows('main')
  })

  afterEach(() => {
    clearMocks()
    vi.useRealTimers()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('sizes to the saved windowed geometry then enters fullscreen', async () => {
    installIPC({ fullscreen: true, maximized: false })
    await restoreWindowGeometry(1280, 800, 'fullscreen')

    expect(cmds()).toContain('plugin:window|set_size')
    expect(cmds()).toContain('plugin:window|show')
    expect(cmds()).not.toContain('plugin:window|maximize')
    const fs = calls.find(c => c.cmd === 'plugin:window|set_fullscreen')
    expect(fs?.args).toMatchObject({ value: true })
  })

  it('maximizes without entering fullscreen when mode is maximized', async () => {
    installIPC({ fullscreen: false, maximized: true })
    await restoreWindowGeometry(1280, 800, 'maximized')

    expect(cmds()).toContain('plugin:window|maximize')
    expect(cmds()).not.toContain('plugin:window|set_fullscreen')
  })

  it('never sets size when the saved windowed geometry is absent', async () => {
    installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(0, 0, 'normal')

    expect(cmds()).not.toContain('plugin:window|set_size')
    expect(cmds()).toContain('plugin:window|show')
  })

  it('saves fullscreen with zeroed dims so the windowed size is preserved', async () => {
    vi.useFakeTimers()
    installIPC({ fullscreen: true, maximized: false })
    await restoreWindowGeometry(1280, 800, 'fullscreen')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    expect(saved()).toMatchObject({ width: 0, height: 0, mode: 'fullscreen' })
  })

  it('saves the live viewport dimensions with normal mode when windowed', async () => {
    vi.useFakeTimers()
    installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(1000, 700, 'normal')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    expect(saved()).toMatchObject({
      width: window.innerWidth,
      height: window.innerHeight,
      mode: 'normal',
    })
  })

  it('saves maximized with zeroed dims so the windowed size is preserved', async () => {
    vi.useFakeTimers()
    installIPC({ fullscreen: false, maximized: true })
    await restoreWindowGeometry(1280, 800, 'maximized')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    expect(saved()).toMatchObject({ width: 0, height: 0, mode: 'maximized' })
  })

  it('prefers fullscreen over maximized when the window reports both', async () => {
    // A native-fullscreen window can simultaneously report zoomed; fullscreen
    // must win, else exiting fullscreen would restore into a maximized state
    // the user never chose.
    vi.useFakeTimers()
    installIPC({ fullscreen: true, maximized: true })
    await restoreWindowGeometry(1280, 800, 'fullscreen')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    expect(saved()).toMatchObject({ width: 0, height: 0, mode: 'fullscreen' })
  })

  it('replaces the resize saver on re-entry instead of stacking listeners', async () => {
    // The launcher can remount (switching connection mode returns to it), which
    // re-runs restoreWindowGeometry. Each re-entry must replace the prior saver,
    // not leak another resize listener -- otherwise one resize fans out into N
    // duplicate save_window_geometry IPC calls.
    vi.useFakeTimers()
    installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(1000, 700, 'normal')
    await restoreWindowGeometry(1000, 700, 'normal')
    await restoreWindowGeometry(1000, 700, 'normal')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    const saves = calls.filter(c => c.cmd === 'save_window_geometry')
    expect(saves).toHaveLength(1)
  })

  // The three launch states the Rust shell decides. Every test above is the
  // `normal` one; these two are what a login launch produces when the user
  // asked LeapMux to start out of the way.
  it('applies the saved size and mode but shows nothing for a hidden launch', async () => {
    installIPC({ fullscreen: false, maximized: true })
    await restoreWindowGeometry(1280, 800, 'maximized', 'hidden')

    // The size AND the maximized flag both land, so the first "Show LeapMux"
    // from the tray produces the window the user left behind. `maximize()`
    // sets a window-state flag an unmapped window keeps, and skipping it lost
    // the mode for every login launch, permanently -- the saver below then
    // overwrote the stored `maximized` with the `normal` it observed.
    expect(cmds()).toContain('plugin:window|set_size')
    expect(cmds()).toContain('plugin:window|maximize')
    expect(cmds()).not.toContain('plugin:window|show')
    expect(cmds()).not.toContain('plugin:window|set_fullscreen')
    expect(cmds()).not.toContain('plugin:window|minimize')
  })

  // Fullscreen is the one mode a launch that starts out of the way cannot
  // restore, because macOS performs the transition on a visible window only.
  // The saved preference must SURVIVE that, or the first resize after the user
  // reveals the window destroys it.
  it('keeps the saved fullscreen mode that a hidden launch could not apply', async () => {
    vi.useFakeTimers()
    installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(1280, 800, 'fullscreen', 'hidden')
    expect(cmds()).not.toContain('plugin:window|set_fullscreen')

    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)

    // The window reads as `normal` because the launch left it that way, not
    // because the user chose it, so the saved mode is what gets stored.
    expect(saved()).toMatchObject({ mode: 'fullscreen' })
  })

  it('lets the user take the mode back after a hidden launch', async () => {
    vi.useFakeTimers()
    const live = installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(1280, 800, 'fullscreen', 'hidden')

    // The user reveals the window from the tray and maximizes it. From that
    // observation on, what the window reports is the truth.
    live.maximized = true
    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)
    expect(saved()).toMatchObject({ mode: 'maximized' })

    live.maximized = false
    calls.length = 0
    window.dispatchEvent(new Event('resize'))
    await vi.advanceTimersByTimeAsync(600)
    expect(saved()).toMatchObject({ mode: 'normal' })
  })

  it('shows before it minimizes for a minimized launch', async () => {
    installIPC({ fullscreen: false, maximized: false })
    await restoreWindowGeometry(1280, 800, 'normal', 'minimized')

    // The window has to be mapped before it is minimized, or there is no
    // taskbar button or Dock tile to minimize into.
    expect(cmds()).toContain('plugin:window|minimize')
    expect(cmds().indexOf('plugin:window|show'))
      .toBeLessThan(cmds().indexOf('plugin:window|minimize'))
  })

  it('never enters fullscreen for a launch that starts out of the way', async () => {
    for (const launch of ['minimized', 'hidden'] as const) {
      calls = []
      installIPC({ fullscreen: false, maximized: false })
      await restoreWindowGeometry(1280, 800, 'fullscreen', launch)
      // Fullscreen takes over a macOS Space, which a window the user asked to
      // start minimized or hidden must never do.
      expect(cmds(), launch).not.toContain('plugin:window|set_fullscreen')
    }
  })

  it('treats an unstated launch as a normal one', async () => {
    installIPC({ fullscreen: false, maximized: true })
    await restoreWindowGeometry(1280, 800, 'maximized')

    expect(cmds()).toContain('plugin:window|show')
    expect(cmds()).toContain('plugin:window|maximize')
    expect(cmds()).not.toContain('plugin:window|minimize')
  })
})

describe('parseLaunchVisibility', () => {
  it('passes through the three states the shell reports', () => {
    expect(parseLaunchVisibility('normal')).toBe('normal')
    expect(parseLaunchVisibility('minimized')).toBe('minimized')
    expect(parseLaunchVisibility('hidden')).toBe('hidden')
  })

  // Failing towards a VISIBLE window is the only safe direction here: the
  // other way leaves an app the user cannot reach.
  it('narrows anything else to normal', () => {
    for (const raw of [
      undefined,
      null,
      '',
      'Hidden',
      'invisible',
      0,
      {},
      ['hidden'],
    ])
      expect(parseLaunchVisibility(raw), JSON.stringify(raw ?? null)).toBe('normal')
  })
})

describe('parseDesktopBehaviorRefusals', () => {
  it('narrows the two choices the operating system can refuse', () => {
    expect(parseDesktopBehaviorRefusals([
      { setting: 'trayEnabled', message: 'no library' },
    ]))
      .toEqual([
        { setting: 'trayEnabled', message: 'no library' },
      ])
    expect(parseDesktopBehaviorRefusals([
      { setting: 'startOnLogin', message: 'declined' },
    ]))
      .toEqual([
        { setting: 'startOnLogin', message: 'declined' },
      ])
  })

  // Both at once is the case the list exists for: a Linux desktop with no
  // status-icon library can also be one whose system declines a login item.
  it('keeps every refusal of one push', () => {
    expect(parseDesktopBehaviorRefusals([
      { setting: 'trayEnabled', message: 'no library' },
      { setting: 'startOnLogin', message: 'declined' },
    ])).toEqual([
      { setting: 'trayEnabled', message: 'no library' },
      { setting: 'startOnLogin', message: 'declined' },
    ])
  })

  // An entry the shape check refuses is DROPPED, not fatal to the list: one
  // unrecognized `setting` must not hide a real refusal reported beside it.
  it('drops an unrecognizable entry and keeps the rest', () => {
    expect(parseDesktopBehaviorRefusals([
      { setting: 'trayOnClose', message: 'not refusable' },
      { setting: 'startOnLogin', message: 'declined' },
    ])).toEqual([
      { setting: 'startOnLogin', message: 'declined' },
    ])
  })

  // Anything else belongs to no row. Printing a transport error beside a
  // toggle explains nothing, and a `setting` that points at a row which does
  // not exist would put the message nowhere while the caller believed it
  // reported one.
  it('reports nothing for anything that is not a refusal list', () => {
    for (const err of [
      undefined,
      null,
      'no library',
      new Error('ipc closed'),
      // The old single-object shape is not a list, so it reports nothing.
      { setting: 'trayEnabled', message: 'no library' },
      [undefined],
      [null],
      ['no library'],
      [
        { message: 'no setting' },
      ],
      [
        { setting: 'trayEnabled' },
      ],
      [
        { setting: 'trayEnabled', message: '' },
      ],
      [
        { setting: 'trayEnabled', message: 42 },
      ],
      [
        { setting: 'trayOnClose', message: 'not refusable' },
      ],
      [
        { setting: 'desktop.trayEnabled', message: 'a row id, not a field' },
      ],
    ])
      expect(parseDesktopBehaviorRefusals(err), JSON.stringify(err ?? null)).toEqual([])
  })
})

describe('platformBridge desktop log', () => {
  beforeEach(() => {
    window.__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete window.__TAURI_INTERNALS__
  })

  it('reads the path from the shell and lets the shell choose the folder to open', async () => {
    const calls: { cmd: string, args: unknown }[] = []
    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      return cmd === 'get_desktop_log_file'
        ? '/state/desktop/logs/start.log'
        : null
    })

    await expect(platformBridge.getDesktopLogFile()).resolves.toBe('/state/desktop/logs/start.log')
    await expect(platformBridge.openDesktopLogFolder()).resolves.toBeUndefined()

    // No path goes to the shell, so a page cannot open another folder with it.
    expect(calls).toEqual([
      { cmd: 'get_desktop_log_file', args: {} },
      { cmd: 'open_desktop_log_folder', args: {} },
    ])
  })
})

describe('platformBridge getStartupInfo', () => {
  const WIRE_BUILD = {
    version: '1.2.3',
    commit_hash: 'abc',
    commit_time: 't1',
    build_time: 't2',
    branch: 'main',
  }
  const WIRE_CONFIG = {
    mode: 'solo',
    hub_url: '',
    window_width: 0,
    window_height: 0,
    window_mode: 'normal',
  }

  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('carries the launch decision the shell reported', async () => {
    mockIPC(() => ({ config: WIRE_CONFIG, build_info: WIRE_BUILD, launch_visibility: 'hidden' }))
    await expect(platformBridge.getStartupInfo()).resolves.toMatchObject({ launchVisibility: 'hidden' })
  })

  // The field is snake_case on the wire and camelCase in the app, and a shell
  // too old to report it sends nothing. Both must land on a visible window.
  it('reads a missing launch decision as normal', async () => {
    mockIPC(() => ({ config: WIRE_CONFIG, build_info: WIRE_BUILD }))
    await expect(platformBridge.getStartupInfo()).resolves.toMatchObject({ launchVisibility: 'normal' })
  })
})

describe('channel relay bridge', () => {
  beforeEach(() => {
    window.__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete window.__TAURI_INTERNALS__
  })

  it('acknowledges a raw frame before reading its following close', async () => {
    const firstRead = deferred<ArrayBuffer>()
    mockIPC((cmd, args) => {
      if (cmd === 'open_channel_relay' || cmd === 'close_channel_relay')
        return null
      if (cmd === 'read_channel_relay') {
        const after = (args as { afterCursor: string }).afterCursor
        if (after === '0')
          return firstRead.promise
        if (after === '1') {
          return encodeRelayRead(2n, {
            close: { code: 1001, reason: 'going away', wasClean: true },
          })
        }
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const socket = new TauriRelayWebSocket(ChannelClass.CONTROL)
    const delivered: (ArrayBuffer | CloseEvent)[] = []
    socket.onmessage = event => delivered.push(event.data as ArrayBuffer)
    socket.onclose = event => delivered.push(event)
    const opened = deferred<void>()
    socket.onopen = () => opened.resolve()
    await opened.promise

    expect(delivered).toEqual([])
    const frame = new Uint8Array(1024).fill(255)
    firstRead.resolve(encodeRelayRead(1n, { data: frame }))
    await vi.waitFor(() => expect(delivered).toHaveLength(2))
    expect(Array.from(new Uint8Array(delivered[0] as ArrayBuffer))).toEqual(Array.from(frame))
    expect(delivered[1]).toMatchObject({ code: 1001, reason: 'going away', wasClean: true })
  })

  it('accepts a raw frame serialized by Tauri fallback IPC', async () => {
    const hold = deferred<ArrayBuffer>()
    mockIPC((cmd, args) => {
      if (cmd === 'open_channel_relay')
        return null
      if (cmd === 'read_channel_relay') {
        if ((args as { afterCursor: string }).afterCursor === '0') {
          return Array.from(new Uint8Array(encodeRelayRead(1n, {
            data: new Uint8Array([1, 2, 3]),
          })))
        }
        return hold.promise
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })
    const socket = new TauriRelayWebSocket(ChannelClass.CONTROL)
    const opened = deferred<void>()
    const frame = deferred<ArrayBuffer>()
    socket.onopen = () => opened.resolve()
    socket.onmessage = event => frame.resolve(event.data as ArrayBuffer)
    await opened.promise

    expect(Array.from(new Uint8Array(await frame.promise))).toEqual([1, 2, 3])
  })

  // A shed channel is one channel's end, not the relay's: the pump hands the
  // notice to the receiver in order and keeps reading the frames after it.
  it('passes a channel overflow on and keeps reading', async () => {
    const hold = deferred<ArrayBuffer>()
    mockIPC((cmd, args) => {
      if (cmd === 'open_channel_relay')
        return null
      if (cmd === 'read_channel_relay') {
        switch ((args as { afterCursor: string }).afterCursor) {
          case '0':
            return encodeRelayRead(1n, {
              data: new Uint8Array([1]),
            })
          case '1':
            return encodeRelayRead(2n, { channelOverflow: 'ch-1' })
          case '2':
            return encodeRelayRead(3n, {
              data: new Uint8Array([2]),
            })
          default:
            return hold.promise
        }
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    let abandoned = false
    const delivered: string[] = []
    await expect(platformBridge.openChannelRelay(7, {
      isAbandoned: () => abandoned,
      onMessage: message => delivered.push(message instanceof ArrayBuffer
        ? `data:${Array.from(new Uint8Array(message)).join(',')}`
        : `close:${message.code}`),
      onChannelOverflow: channelId => delivered.push(`overflow:${channelId}`),
    })).resolves.toBe(true)

    await vi.waitFor(() => expect(delivered).toEqual(['data:1', 'overflow:ch-1', 'data:2']))
    abandoned = true
    hold.resolve(encodeRelayRead(4n, {
      data: new Uint8Array([3]),
    }))
  })

  // Only the control and media relays carry channels. A shed on the user-events relay is
  // a protocol error, and closes that relay like any other.
  it.each([false, true])('rejects overflow on the user-events relay with overflow callback present %s', async (hasCallback) => {
    mockIPC((cmd) => {
      if (cmd === 'open_userevents_relay')
        return null
      if (cmd === 'read_userevents_relay')
        return encodeRelayRead(1n, { channelOverflow: 'ch-1' })
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })

    const closed = deferred<{ code: number, reason: string }>()
    const onChannelOverflow = vi.fn()
    const receiver = {
      isAbandoned: () => false,
      onMessage: (message) => {
        if (!(message instanceof ArrayBuffer))
          closed.resolve(message)
      },
      ...(hasCallback
        ? { onChannelOverflow }
        : {}),
    } satisfies RelayReceiver
    await platformBridge.openUserEventsRelay(8, receiver)

    const close = await closed.promise
    expect(close.code).toBe(1006)
    expect(close.reason).toMatch(/carries none/)
    expect(onChannelOverflow).not.toHaveBeenCalled()
  })

  it('skips IPC when the attempt ends before the Tauri import settles', async () => {
    const invoke = vi.fn()
    mockIPC(invoke)
    let abandoned = false
    const open = platformBridge.openUserEventsRelay(42, {
      isAbandoned: () => abandoned,
      onMessage: vi.fn(),
    })

    abandoned = true
    await expect(open).resolves.toBe(false)
    expect(invoke).not.toHaveBeenCalled()
  })

  it('closes the wrapper when the open is rejected before reaching Rust', async () => {
    mockIPC((cmd) => {
      throw new Error(`IPC refused the command: ${cmd}`)
    })
    const socket = new TauriRelayWebSocket(ChannelClass.CONTROL)
    const failed = deferred<void>()
    socket.onclose = () => failed.resolve()
    await failed.promise

    expect(socket.readyState).toBe(WebSocket.CLOSED)
  })
})

describe('media relay bridge', () => {
  /** One reply of read_media_relay_batch, which holds `items` in order. */
  const batch = (...items: RelayReadResponse[]) => exactBuffer(toBinary(
    RelayReadBatchResponseSchema,
    create(RelayReadBatchResponseSchema, { items }),
  ))
  const data = (cursor: bigint, value: number) => relayRead(cursor, { data: new Uint8Array([value]) })

  /**
   * Open a media relay whose reads answer `replies` by their `afterCursor`. A read
   * that has no reply waits forever.
   */
  async function openMedia(replies: Record<string, ArrayBuffer>, abandonAfter = Infinity) {
    const commands: string[] = []
    mockIPC((cmd, args) => {
      if (cmd === 'open_media_relay') {
        commands.push(cmd)
        return null
      }
      if (cmd === 'read_media_relay_batch') {
        const { afterCursor } = args as { afterCursor: string }
        commands.push(`read ${afterCursor}`)
        return replies[afterCursor] ?? new Promise(() => {})
      }
      throw new Error(`unmocked Tauri command: ${cmd}`)
    })
    const delivered: string[] = []
    await platformBridge.openMediaRelay(7, {
      isAbandoned: () => delivered.length >= abandonAfter,
      onMessage: message => delivered.push(message instanceof ArrayBuffer
        ? `data:${Array.from(new Uint8Array(message)).join(',')}`
        : `close:${message.code}:${message.reason}`),
      onChannelOverflow: channelId => delivered.push(`overflow:${channelId}`),
    })
    return { commands, delivered }
  }

  beforeEach(() => {
    window.__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete window.__TAURI_INTERNALS__
  })

  it('delivers the items of a batch in order, and acknowledges the whole batch with the next read', async () => {
    const { commands, delivered } = await openMedia({
      0: batch(data(1n, 1), relayRead(2n, { channelOverflow: 'ch-1' }), data(3n, 2)),
      3: batch(data(4n, 3)),
    })

    await vi.waitFor(() => expect(commands).toEqual(['open_media_relay', 'read 0', 'read 3', 'read 4']))
    expect(delivered).toEqual(['data:1', 'overflow:ch-1', 'data:2', 'data:3'])
  })

  it('stops at a close in the middle of a batch', async () => {
    const { commands, delivered } = await openMedia({
      0: batch(data(1n, 1), relayRead(2n, { close: { code: 1008, reason: 'forbidden', wasClean: true } }), data(3n, 2)),
    })

    await vi.waitFor(() => expect(delivered).toEqual(['data:1', 'close:1008:forbidden']))
    await settle()
    expect(delivered).toHaveLength(2)
    expect(commands).toEqual(['open_media_relay', 'read 0'])
  })

  it('delivers nothing after its receiver abandons the relay inside a batch', async () => {
    const { commands, delivered } = await openMedia({
      0: batch(data(1n, 1), data(2n, 2)),
    }, 1)

    await vi.waitFor(() => expect(delivered).toEqual(['data:1']))
    await settle()
    expect(delivered).toEqual(['data:1'])
    expect(commands).toEqual(['open_media_relay', 'read 0'])
  })

  it.each([
    { name: 'a cursor that does not advance', reply: batch(data(1n, 1), data(1n, 2)), before: ['data:1'], reason: /cursor did not advance/ },
    { name: 'an empty batch', reply: batch(), before: [], reason: /returned no items/ },
    { name: 'an item without a value', reply: batch(create(RelayReadResponseSchema, { cursor: 1n })), before: [], reason: /returned no item$/ },
  ])('closes the relay with 1006 for $name, and reads no more', async ({ reply, before, reason }) => {
    const { commands, delivered } = await openMedia({ 0: reply })

    await vi.waitFor(() => expect(delivered).toHaveLength(before.length + 1))
    expect(delivered.slice(0, -1)).toEqual(before)
    expect(delivered.at(-1)).toMatch(/^close:1006:/)
    expect(delivered.at(-1)).toMatch(reason)
    await settle()
    expect(delivered).toHaveLength(before.length + 1)
    expect(commands).toEqual(['open_media_relay', 'read 0'])
  })
})

// The relay ids the sidecar fences on are only useful if they reach it: an open or
// close that dropped its id would be indistinguishable from any other attempt's, and
// the sidecar would be back to inferring intent from goroutine scheduling order.
describe('userevents relay bridge', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('forwards the relay id with the user events subscription on open', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    mockIPC((cmd, args) => {
      if (cmd === 'read_userevents_relay')
        return new Promise(() => {})
      calls.push({ cmd, args })
      return null
    })

    await platformBridge.openUserEventsRelay(42, {
      isAbandoned: () => false,
      onMessage: vi.fn(),
    }, ['ws-1'])

    expect(calls).toEqual([
      {
        cmd: 'open_userevents_relay',
        args: {
          relayId: 42,
          workspaceIds: ['ws-1'],
          clientId: null,
          layoutSync: null,
        },
      },
    ])
  })

  it('forwards clientId on open_userevents_relay', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    mockIPC((cmd, args) => {
      if (cmd === 'read_userevents_relay')
        return new Promise(() => {})
      calls.push({ cmd, args })
      return null
    })

    await platformBridge.openUserEventsRelay(7, {
      isAbandoned: () => false,
      onMessage: vi.fn(),
    }, ['ws-1'], {
      clientId: 'tab-inst-9',
      layoutSync: 'A'.repeat(48),
    })

    expect(calls).toEqual([
      {
        cmd: 'open_userevents_relay',
        args: {
          relayId: 7,
          workspaceIds: ['ws-1'],
          clientId: 'tab-inst-9',
          layoutSync: 'A'.repeat(48),
        },
      },
    ])
  })

  it('forwards the relay id on close', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      return null
    })

    await platformBridge.closeUserEventsRelay(42)

    expect(calls).toEqual([
      {
        cmd: 'close_userevents_relay',
        args: { relayId: 42 },
      },
    ])
  })
})

// The behavior tests above mock the IPC layer, so they bypass Tauri's
// permission allowlist entirely. A window command the frontend invokes but
// the Rust capabilities never grant fails only at runtime -- exactly the
// `set_fullscreen not allowed` class of bug. This guard drives the real
// restore path, captures the commands it emits, and asserts each is granted
// in capabilities/default.json so the two stay in sync.
describe('desktop window capabilities', () => {
  // `plugin:window|set_fullscreen` -> `core:window:allow-set-fullscreen`.
  function permissionFor(ipcCommand: string): string {
    const command = ipcCommand.replace('plugin:window|', '').replace(/_/g, '-')
    return `core:window:allow-${command}`
  }

  function grantedPermissions(): string[] {
    // import.meta.dirname is frontend/src/api; the capabilities live at the
    // repo root under desktop/rust.
    const path = resolve(
      (import.meta as { dirname: string }).dirname,
      '../../../desktop/rust/capabilities/default.json',
    )
    const config = JSON.parse(readFileSync(path, 'utf8')) as { permissions: string[] }
    return config.permissions
  }

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('grants every window command the geometry-restore path invokes', async () => {
    const invoked = new Set<string>()
    mockWindows('main')
    mockIPC((cmd) => {
      if (cmd.startsWith('plugin:window|'))
        invoked.add(cmd)
      return null
    })

    // Both branches together exercise every mutating command on the restore
    // path: set_size + show (shared), maximize (maximized), set_fullscreen
    // (fullscreen). No resize is dispatched, so only mutating commands --
    // which must be granted explicitly -- are captured, not the is_* reads
    // that ride on core:default.
    await restoreWindowGeometry(1280, 800, 'fullscreen')
    await restoreWindowGeometry(1280, 800, 'maximized')

    const commands = [...invoked]
    const granted = grantedPermissions()
    expect(commands).toContain('plugin:window|set_fullscreen')
    for (const cmd of commands) {
      expect(granted, `${cmd} needs ${permissionFor(cmd)} in capabilities/default.json`)
        .toContain(permissionFor(cmd))
    }
  })
})

describe('observeWindowMode', () => {
  // Answer the window-state reads so the derived mode is controllable, and
  // give the event listener a real rid so onResized resolves cleanly.
  function installIPC(state: { fullscreen: boolean, maximized: boolean }) {
    mockIPC((cmd) => {
      switch (cmd) {
        case 'plugin:window|is_fullscreen':
          return state.fullscreen
        case 'plugin:window|is_maximized':
          return state.maximized
        case 'plugin:event|listen':
          return 1
        default:
          return null
      }
    })
  }

  beforeEach(() => {
    mockWindows('main')
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('pushes the derived mode once on attach', async () => {
    installIPC({ fullscreen: false, maximized: true })
    const onChange = vi.fn()

    const dispose = observeWindowMode(onChange)
    await vi.waitFor(() => expect(onChange).toHaveBeenCalledTimes(1))

    expect(onChange).toHaveBeenCalledWith('maximized')
    expect(() => dispose()).not.toThrow()
  })

  it('reports fullscreen even when the window also reports maximized', async () => {
    installIPC({ fullscreen: true, maximized: true })
    const onChange = vi.fn()

    observeWindowMode(onChange)
    await vi.waitFor(() => expect(onChange).toHaveBeenCalledTimes(1))

    expect(onChange).toHaveBeenCalledWith('fullscreen')
  })

  it('is inert outside the Tauri app (no window global)', () => {
    // No mockWindows here -> isTauriApp() is false; the observer must no-op
    // and hand back a disposer that is safe to call.
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    const onChange = vi.fn()

    const dispose = observeWindowMode(onChange)

    expect(onChange).not.toHaveBeenCalled()
    expect(() => dispose()).not.toThrow()
  })
})

describe('windowExitFullscreen', () => {
  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('invokes set_fullscreen(false) on the current window', async () => {
    // The CustomTitlebar tests mock this bridge, so they can't catch a
    // setFullscreen(true) copy-paste bug -- assert the actual IPC value here.
    const calls: Array<{ cmd: string, args: Record<string, unknown> }> = []
    mockWindows('main')
    mockIPC((cmd, args) => {
      calls.push({ cmd, args: (args ?? {}) as Record<string, unknown> })
      return null
    })

    await windowExitFullscreen()

    const fs = calls.find(c => c.cmd === 'plugin:window|set_fullscreen')
    expect(fs).toBeDefined()
    expect(fs!.args).toMatchObject({ value: false })
  })

  it('is inert outside the Tauri app (no window global)', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    await expect(windowExitFullscreen()).resolves.toBeUndefined()
  })
})

describe('windowSetTitle', () => {
  afterEach(() => {
    clearMocks()
    resetDesktopBridgeStateForTests()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('invokes set_title on the current window and deduplicates identical consecutive titles', async () => {
    const calls: Array<{ cmd: string, args: Record<string, unknown> }> = []
    mockWindows('main')
    mockIPC((cmd, args) => {
      calls.push({ cmd, args: (args ?? {}) as Record<string, unknown> })
      return null
    })

    await windowSetTitle('Agent · Repo – LeapMux Desktop')
    await windowSetTitle('Agent · Repo – LeapMux Desktop')

    const titleCalls = calls.filter(c => c.cmd === 'plugin:window|set_title')
    expect(titleCalls).toHaveLength(1)
    expect(titleCalls[0]!.args).toMatchObject({ label: 'main', value: 'Agent · Repo – LeapMux Desktop' })
  })

  it('coalesces concurrent updates into latest-wins order', async () => {
    const seen: string[] = []
    let releaseFirst!: () => void
    const firstGate = new Promise<void>((resolve) => {
      releaseFirst = resolve
    })
    mockWindows('main')
    mockIPC(async (cmd, args) => {
      if (cmd !== 'plugin:window|set_title')
        return null
      const value = String((args as Record<string, unknown>).value)
      seen.push(value)
      if (seen.length === 1)
        await firstGate
      return null
    })

    const first = windowSetTitle('First')
    await Promise.resolve()
    void windowSetTitle('Second')
    void windowSetTitle('Third')
    releaseFirst()
    await first

    expect(seen).toEqual(['First', 'Third'])
  })

  it('skips a second IPC call when concurrent updates revert to the in-flight title', async () => {
    const seen: string[] = []
    let releaseFirst!: () => void
    const firstGate = new Promise<void>((resolve) => {
      releaseFirst = resolve
    })
    mockWindows('main')
    mockIPC(async (cmd, args) => {
      if (cmd !== 'plugin:window|set_title')
        return null
      seen.push(String((args as Record<string, unknown>).value))
      await firstGate
      return null
    })

    const first = windowSetTitle('First')
    await Promise.resolve()
    void windowSetTitle('Second')
    void windowSetTitle('First')
    releaseFirst()
    await first

    expect(seen).toEqual(['First'])
  })

  it('drops an in-flight update invalidated by resetDesktopBridgeStateForTests', async () => {
    const seen: string[] = []
    let releaseStale!: () => void
    const staleGate = new Promise<void>((resolve) => {
      releaseStale = resolve
    })
    mockWindows('main')
    mockIPC(async (cmd, args) => {
      if (cmd !== 'plugin:window|set_title')
        return null
      const value = String((args as Record<string, unknown>).value)
      seen.push(value)
      if (value === 'Stale')
        await staleGate
      return null
    })

    const stale = windowSetTitle('Stale')
    await Promise.resolve()
    void windowSetTitle('Queued stale')
    resetDesktopBridgeStateForTests()
    await windowSetTitle('Fresh')
    releaseStale()
    await stale

    expect(seen).toEqual(['Stale', 'Fresh'])
  })

  it('swallows IPC errors and retries on the next call with the same title', async () => {
    let attempts = 0
    mockWindows('main')
    mockIPC((cmd) => {
      if (cmd !== 'plugin:window|set_title')
        return null
      attempts++
      if (attempts === 1)
        throw new Error('permission denied')
      return null
    })

    await expect(windowSetTitle('Retry title')).resolves.toBeUndefined()
    await expect(windowSetTitle('Retry title')).resolves.toBeUndefined()
    expect(attempts).toBe(2)
  })

  it('is inert outside the Tauri app (no window global)', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    await expect(windowSetTitle('Tab · Workspace – LeapMux Web')).resolves.toBeUndefined()
  })
})

describe('parseRelayClosePayload', () => {
  it('passes through a well-formed sidecar close payload', () => {
    expect(parseRelayClosePayload({ code: 1000, reason: 'bye', wasClean: true }))
      .toEqual({ code: 1000, reason: 'bye', wasClean: true })
  })

  it('defaults each field when the payload is missing or wrong-typed', () => {
    // A malformed close uses 1006 (abnormal closure) as its default code.
    expect(parseRelayClosePayload(null)).toEqual({ code: 1006, reason: '', wasClean: false })
    expect(parseRelayClosePayload({ code: '1000', reason: 42, wasClean: 'yes' }))
      .toEqual({ code: 1006, reason: '', wasClean: false })
  })

  it('does not treat a truthy-but-non-true wasClean as clean', () => {
    expect(parseRelayClosePayload({ wasClean: 1 }).wasClean).toBe(false)
  })
})

describe('openExternalUrl', () => {
  let openSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    showWarnToastWithLoggedCause.mockClear()
    // jsdom's window.open is a stub that logs "not implemented"; replace it so
    // the browser branch is observable and quiet.
    openSpy = vi.spyOn(window, 'open').mockReturnValue(null)
  })

  afterEach(() => {
    openSpy.mockRestore()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('opens a new tab with no opener in the browser build', async () => {
    await openExternalUrl('https://example.test/path')

    expect(openSpy).toHaveBeenCalledWith('https://example.test/path', '_blank', 'noopener,noreferrer')
  })

  it('routes to the opener plugin under the desktop shell', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: { cmd: string, args: unknown }[] = []
    mockIPC((cmd, args) => {
      invoked.push({ cmd, args })
      return null
    })

    await openExternalUrl('https://example.test/path')

    // The same command the opener plugin's own click listener runs for an
    // `<a target="_blank">`, which is the whole reason no capability changes.
    expect(invoked.map(i => i.cmd)).toContain('plugin:opener|open_url')
    // And never the browser branch: window.open returns null in the webview.
    expect(openSpy).not.toHaveBeenCalled()
  })

  it('reports a refused open instead of rejecting', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    mockIPC(() => {
      throw new Error('opener.open_url not allowed. Command not found')
    })

    // Must not reject: the caller fires this from an event handler with no
    // error sink, and a rejection there becomes "Something went wrong".
    await expect(openExternalUrl('https://example.test/')).resolves.toBeUndefined()
    expect(showWarnToastWithLoggedCause).toHaveBeenCalledWith('Could not open the link', expect.any(Error))
  })

  it.each([
    ['mailto:someone@example.test'],
    ['tel:+15550100'],
  ])('hands %s to the opener too, matching the plugin scope', async (url) => {
    // This gateway mirrors `allow-default-urls`, which is wider than the
    // TERMINAL policy: `classifyUntrustedLink` refuses both of these before a
    // click ever reaches here, and a first-party `mailto:` link must still work.
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: string[] = []
    mockIPC((cmd) => {
      invoked.push(cmd)
      return null
    })

    await openExternalUrl(url)

    expect(invoked).toContain('plugin:opener|open_url')
  })

  it.each([
    ['file:///etc/passwd'],
    ['javascript:alert(1)'],
    ['vscode://file/etc/passwd'],
    ['not a url at all'],
  ])('refuses %s without reaching either backend', async (url) => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: string[] = []
    mockIPC((cmd) => {
      invoked.push(cmd)
      return null
    })

    await openExternalUrl(url)

    expect(invoked).toEqual([])
    expect(openSpy).not.toHaveBeenCalled()
  })
})

describe('getCapabilities', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    resetPlatformRuntimeState()
  })

  afterEach(() => {
    clearMocks()
    resetPlatformRuntimeState()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  // A capability the shell has not confirmed stays false, so no local-only
  // feature shows before the runtime state answers.
  it('reports every local capability false before the shell answers, under Tauri', () => {
    expect(getCapabilities()).toEqual({
      mode: 'tauri-desktop-distributed',
      tunnels: false,
      localWorker: false,
      appControl: false,
      windowControl: false,
      systemPermissions: false,
      localSolo: false,
      sshInteractiveAuth: false,
      seeThroughWindow: false,
    })
  })
})

describe('platformBridge connectDistributed', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    resetPlatformRuntimeState()
  })

  afterEach(() => {
    clearMocks()
    resetPlatformRuntimeState()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('reads the runtime state again after the command succeeds', async () => {
    let runtimeStateReads = 0
    const commands: string[] = []
    mockIPC((cmd) => {
      commands.push(cmd)
      if (cmd === 'connect_distributed')
        return undefined
      if (cmd === 'get_runtime_state') {
        runtimeStateReads++
        return runtimeStateReads === 1
          // The state before the connect: the launcher, not yet connected.
          ? {
              shellMode: 'launcher',
              connected: false,
              hubUrl: '',
              localWorkerRunning: false,
              localWorkerId: '',
              capabilities: getCapabilities(),
            }
          : {
              shellMode: 'distributed',
              connected: true,
              hubUrl: 'https://hub.example',
              localWorkerRunning: false,
              localWorkerId: '',
              capabilities: {
                mode: 'tauri-desktop-distributed',
                tunnels: false,
                localWorker: true,
                appControl: true,
                windowControl: true,
                systemPermissions: true,
                localSolo: false,
              },
            }
      }
      return undefined
    })

    await platformBridge.getRuntimeState()
    expect(runtimeStateReads).toBe(1)

    await platformBridge.connectDistributed('https://hub.example')

    // The command alone would leave the pre-connect state cached; the refresh
    // is what makes the connected Hub observable here.
    expect(runtimeStateReads).toBe(2)
    expect(desktopHub()).toEqual({ kind: 'remote', url: 'https://hub.example' })

    // The first runtime-state read starts the sidecar log listener on a
    // floating import chain; let it land before the mock goes away.
    await vi.waitFor(() => expect(commands).toContain('plugin:event|listen'))
  })
})

describe('platformBridge startBrowserAuth', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
  })

  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('starts each ceremony kind through one command carrying the kind', async () => {
    const invoked: Array<[string, unknown]> = []
    mockIPC((cmd, args) => {
      invoked.push([cmd, args])
      return { ceremonyId: 'c-1', authorizeUrl: 'https://hub.example/authorize' }
    })

    await expect(platformBridge.startBrowserAuth('sign-in')).resolves.toEqual({
      ceremonyId: 'c-1',
      authorizeUrl: 'https://hub.example/authorize',
    })
    await expect(platformBridge.startBrowserAuth('step-up')).resolves.toEqual({
      ceremonyId: 'c-1',
      authorizeUrl: 'https://hub.example/authorize',
    })

    expect(invoked).toEqual([
      [
        'start_browser_auth',
        { kind: BrowserAuthKind.SIGN_IN },
      ],
      [
        'start_browser_auth',
        { kind: BrowserAuthKind.STEP_UP },
      ],
    ])
  })
})

describe('platformBridge beginSwitchMode and switch-mode coordination', () => {
  let logs: ReturnType<typeof captureLoggerOutput>

  beforeEach(() => {
    logs = captureLoggerOutput()
  })

  afterEach(() => {
    logs.restore()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('proceeds without invoking IPC outside Tauri', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'proceed', switchId: 0 })
    await expect(platformBridge.resolveSwitchModeConfirmation(1, true)).resolves.toBe(0)
    await expect(platformBridge.resolveSwitchModeConfirmation(1, false)).resolves.toBeNull()
    await expect(platformBridge.cancelSwitchMode(1)).resolves.toBeUndefined()
    expect(logs.messages('warn', 'platformBridge')).toEqual([])
  })

  it('invokes begin_switch_mode and normalizes proceed, confirm, blocked, and malformed payloads', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: string[] = []
    const responses: unknown[] = [
      { kind: 'proceed', switchId: 5 },
      {
        kind: 'confirm',
        promptId: 9,
        busyWork: {
          agents: [
            {
              tabId: 'agent-1',
              title: 'Refactor auth',
              activeBackgroundTasks: ['Run unit tests'],
              activeChildAgents: ['Codebase reviewer'],
            },
          ],
          terminals: [
            {
              tabId: 'term-1',
              title: 'Dev server',
              processes: [
                { pid: 51234, name: 'node' },
              ],
              totalCount: 2,
            },
          ],
          computers: [],
          sideChats: [],
        },
      },
      { kind: 'blocked' },
      { kind: 'proceed', switchId: 0 },
      {
        kind: 'confirm',
        promptId: 10,
        busyWork: { agents: [], terminals: [], computers: [], sideChats: [] },
      },
      null,
      'invalid',
    ]
    let idx = 0
    mockIPC((cmd) => {
      invoked.push(cmd)
      return responses[idx++]
    })

    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'proceed', switchId: 5 })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({
      kind: 'confirm',
      promptId: 9,
      busyWork: {
        agents: [
          {
            tabId: 'agent-1',
            title: 'Refactor auth',
            activeBackgroundTasks: ['Run unit tests'],
            activeChildAgents: ['Codebase reviewer'],
          },
        ],
        terminals: [
          {
            tabId: 'term-1',
            title: 'Dev server',
            processes: [
              { pid: 51234, name: 'node' },
            ],
            totalCount: 2,
          },
        ],
        computers: [],
        sideChats: [],
      },
    })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    expect(invoked).toHaveLength(7)
    expect(invoked.every(cmd => cmd === 'begin_switch_mode')).toBe(true)
  })

  it('forwards resolve_switch_mode_confirmation, cancel_switch_mode, and switch_mode switchId', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: Array<[string, unknown]> = []
    mockIPC((cmd, args) => {
      invoked.push([cmd, args])
      if (cmd === 'resolve_switch_mode_confirmation')
        return (args as { confirm?: boolean }).confirm ? 17 : null
      if (cmd === 'get_runtime_state')
        return { shellMode: 'launcher', connected: false, hubUrl: '' }
      return undefined
    })

    await expect(platformBridge.resolveSwitchModeConfirmation(4, true)).resolves.toBe(17)
    await expect(platformBridge.resolveSwitchModeConfirmation(4, false)).resolves.toBeNull()
    await platformBridge.cancelSwitchMode(17)
    await platformBridge.switchMode(17)
    await platformBridge.switchMode()

    expect(invoked).toEqual([
      [
        'resolve_switch_mode_confirmation',
        { promptId: 4, confirm: true },
      ],
      [
        'resolve_switch_mode_confirmation',
        { promptId: 4, confirm: false },
      ],
      [
        'cancel_switch_mode',
        { switchId: 17 },
      ],
      [
        'switch_mode',
        { switchId: 17 },
      ],
      ['get_runtime_state', {}],
      ['switch_mode', {}],
      ['get_runtime_state', {}],
    ])
  })

  it('blocks cleanly when begin_switch_mode IPC throws', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    mockIPC(() => {
      throw new Error('sidecar unavailable')
    })

    await expect(platformBridge.beginSwitchMode()).resolves.toEqual({ kind: 'blocked' })
    expect(logs.messages('warn', 'platformBridge')).toEqual([
      'begin_switch_mode failed',
    ])
  })
})

describe('platformBridge ackQuitConfirmation', () => {
  let logs: ReturnType<typeof captureLoggerOutput>

  beforeEach(() => {
    logs = captureLoggerOutput()
  })

  afterEach(() => {
    logs.restore()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('returns false outside Tauri without invoking IPC', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    await expect(platformBridge.ackQuitConfirmation(1)).resolves.toBe(false)
    expect(logs.messages('warn', 'platformBridge')).toEqual([])
  })

  it('forwards promptId and coerces strictly to boolean true', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: Array<[string, unknown]> = []
    const responses: unknown[] = [true, false, null, 'true']
    let idx = 0
    mockIPC((cmd, args) => {
      invoked.push([cmd, args])
      return responses[idx++]
    })

    await expect(platformBridge.ackQuitConfirmation(1)).resolves.toBe(true)
    await expect(platformBridge.ackQuitConfirmation(2)).resolves.toBe(false)
    await expect(platformBridge.ackQuitConfirmation(3)).resolves.toBe(false)
    await expect(platformBridge.ackQuitConfirmation(4)).resolves.toBe(false)

    expect(invoked).toEqual([
      [
        'ack_quit_confirmation',
        { promptId: 1 },
      ],
      [
        'ack_quit_confirmation',
        { promptId: 2 },
      ],
      [
        'ack_quit_confirmation',
        { promptId: 3 },
      ],
      [
        'ack_quit_confirmation',
        { promptId: 4 },
      ],
    ])
  })

  it('returns false without throwing when IPC throws', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    mockIPC(() => {
      throw new Error('ack failed')
    })

    await expect(platformBridge.ackQuitConfirmation(7)).resolves.toBe(false)
    expect(logs.messages('warn', 'platformBridge')).toEqual([
      'ack_quit_confirmation failed',
    ])
  })
})

describe('platformBridge resolveQuitConfirmation', () => {
  let logs: ReturnType<typeof captureLoggerOutput>

  beforeEach(() => {
    logs = captureLoggerOutput()
  })

  afterEach(() => {
    logs.restore()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('does nothing outside Tauri without invoking IPC', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    await expect(platformBridge.resolveQuitConfirmation(1, true)).resolves.toBeUndefined()
    expect(logs.messages('warn', 'platformBridge')).toEqual([])
  })

  it('forwards promptId and confirm to resolve_quit_confirmation', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    const invoked: Array<[string, unknown]> = []
    mockIPC((cmd, args) => {
      invoked.push([cmd, args])
      return null
    })

    await expect(platformBridge.resolveQuitConfirmation(5, true)).resolves.toBeUndefined()
    await expect(platformBridge.resolveQuitConfirmation(6, false)).resolves.toBeUndefined()

    expect(invoked).toEqual([
      [
        'resolve_quit_confirmation',
        { promptId: 5, confirm: true },
      ],
      [
        'resolve_quit_confirmation',
        { promptId: 6, confirm: false },
      ],
    ])
  })

  it('resolves without throwing when IPC throws', async () => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    mockIPC(() => {
      throw new Error('resolve failed')
    })

    await expect(platformBridge.resolveQuitConfirmation(5, false)).resolves.toBeUndefined()
    expect(logs.messages('warn', 'platformBridge')).toEqual([
      'resolve_quit_confirmation failed',
    ])
  })
})

describe('isLocalBusyWorkEmpty', () => {
  const none: LocalBusyWork = { agents: [], terminals: [], computers: [], sideChats: [] }

  it.each<[string, Partial<LocalBusyWork>, boolean]>([
    ['nothing', {}, true],
    ['an agent', { agents: [
      { tabId: 'agent-1', title: 'Refactor auth', activeBackgroundTasks: [], activeChildAgents: [] },
    ] }, false],
    ['a terminal', { terminals: [
      { tabId: 'term-1', title: 'Dev server', processes: [], totalCount: 1 },
    ] }, false],
    ['a recording', { computers: [
      { tabId: 'screen', title: 'Workstation', recording: true, applications: false },
    ] }, false],
    ['a side chat', { sideChats: [
      { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
    ] }, false],
  ])('reports whether %s is no work', (_name, work, empty) => {
    expect(isLocalBusyWorkEmpty({ ...none, ...work })).toBe(empty)
  })
})

describe('parseQuitConfirmEvent', () => {
  it('asks about a side chat without any tab, and normalizes it', () => {
    expect(parseQuitConfirmEvent({
      promptId: 9,
      busyWork: {
        agents: [],
        terminals: [],
        computers: [],
        sideChats: [
          null,
          { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
          { chatId: 7 },
        ],
      },
    })).toEqual({
      promptId: 9,
      busyWork: {
        agents: [],
        terminals: [],
        computers: [],
        sideChats: [
          { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
          { chatId: '', title: '' },
        ],
      },
    })
  })

  it('normalizes valid and partial entries and rejects empty or malformed payloads', () => {
    expect(parseQuitConfirmEvent(null)).toBeNull()
    expect(parseQuitConfirmEvent([])).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: 0,
      busyWork: {
        agents: [
          { tabId: 'a1' },
        ],
        terminals: [],
        computers: [],
        sideChats: [],
      },
    })).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: -1,
      busyWork: {
        agents: [
          { tabId: 'a1' },
        ],
        terminals: [],
        computers: [],
        sideChats: [],
      },
    })).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: Number.NaN,
      busyWork: {
        agents: [
          { tabId: 'a1' },
        ],
        terminals: [],
        computers: [],
        sideChats: [],
      },
    })).toBeNull()
    expect(parseQuitConfirmEvent({ promptId: 1, busyWork: null })).toBeNull()
    expect(parseQuitConfirmEvent({ promptId: 1, busyWork: {} })).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: 1,
      busyWork: {
        agents: [
          { tabId: 'a1' },
        ],
        terminals: [],
      },
    })).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: 1,
      busyWork: { agents: [], terminals: [], computers: [], sideChats: [] },
    })).toBeNull()
    expect(parseQuitConfirmEvent({
      promptId: 1,
      busyWork: {
        agents: [null, 'bad'],
        terminals: [null],
        computers: [],
        sideChats: [],
      },
    })).toBeNull()

    expect(parseQuitConfirmEvent({
      promptId: 9,
      busyWork: {
        agents: [
          null,
          {
            tabId: 'a1',
            title: 'Agent 1',
            activeBackgroundTasks: ['t1', 42],
            activeChildAgents: null,
          },
        ],
        terminals: [
          null,
          {
            tabId: 'term-1',
            title: 'Shell',
            processes: [
              null,
              { pid: 123, name: 'vite' },
              { pid: Number.POSITIVE_INFINITY, name: 99 },
            ],
            totalCount: 'bad',
          },
        ],
        computers: [],
        sideChats: [],
      },
    })).toEqual({
      promptId: 9,
      busyWork: {
        agents: [
          {
            tabId: 'a1',
            title: 'Agent 1',
            activeBackgroundTasks: ['t1'],
            activeChildAgents: [],
          },
        ],
        terminals: [
          {
            tabId: 'term-1',
            title: 'Shell',
            processes: [
              { pid: 123, name: 'vite' },
              { pid: 0, name: '' },
            ],
            totalCount: 2,
          },
        ],
        computers: [],
        sideChats: [],
      },
    })
  })
})

describe('desktop local worker', () => {
  const makeScope = (userId: string): WorkerTrustScope => ({
    userId,
    storageAccount: null,
    generation: 1,
    signal: new AbortController().signal,
  })

  const distributedRuntimeState = {
    shellMode: 'distributed' as const,
    connected: true,
    hubUrl: 'https://hub.example',
    localWorkerRunning: false,
    localWorkerId: '',
    capabilities: {
      mode: 'tauri-desktop-distributed' as const,
      tunnels: true,
      localWorker: true,
      appControl: true,
      windowControl: true,
      systemPermissions: true,
      localSolo: false,
    },
  }

  function makeStatus(overrides: Partial<LocalWorkerStatus> = {}): LocalWorkerStatus {
    return {
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      resetEpoch: 1,
      instanceId: overrides.workerId
        ? `run-${overrides.workerId}`
        : '',
      refuseWorkerCalls: false,
      ...overrides,
    }
  }

  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
  })

  afterEach(() => {
    clearMocks()
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('skips local Worker commands in Solo mode both before and after getRuntimeState resolves', async () => {
    const invoked: string[] = []
    mockIPC((cmd) => {
      invoked.push(cmd)
      if (cmd === 'get_runtime_state') {
        return {
          shellMode: 'solo',
          connected: true,
          hubUrl: '',
          localWorkerRunning: false,
          localWorkerId: '',
          capabilities: {
            mode: 'tauri-desktop-solo',
            tunnels: true,
            localWorker: false,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: true,
          },
        }
      }
      return undefined
    })

    const scope = makeScope('user-1')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      // With cold runtimeStateCache on desktop, resetLocalWorker resolves runtime state first,
      // sees Solo (localWorker: false), and skips all local Worker sidecar commands.
      await platformBridge.resetLocalWorker(scope)
      expect(await platformBridge.getLocalWorkerStatus(scope)).toEqual({
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        resetEpoch: 0,
        refuseWorkerCalls: false,
        instanceId: '',
      })
      await expect(platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', 'run-1')).rejects.toThrow(/only in LeapMux Desktop/)
      await expect(platformBridge.setLocalWorkerEnabled(scope, true)).rejects.toThrow(/only in LeapMux Desktop/)
      await expect(platformBridge.setLocalWorkerRefuseCalls(scope, true)).rejects.toThrow(/only in LeapMux Desktop/)
      await expect(platformBridge.reconcileLocalWorker(scope)).rejects.toThrow(/only in LeapMux Desktop/)
      expect(invoked.filter(cmd => !cmd.startsWith('plugin:event|'))).toEqual(['get_runtime_state'])

      await platformBridge.getRuntimeState()
      await platformBridge.resetLocalWorker(scope)
      expect(await platformBridge.getLocalWorkerStatus(scope)).toMatchObject({ state: 'disabled', resetEpoch: 0 })
      expect(invoked.filter(cmd => !cmd.startsWith('plugin:event|'))).toEqual(['get_runtime_state'])
    }
    finally {
      disposeScope()
    }
  })

  const live = () => makeStatus({
    enabled: true,
    state: 'reconnecting',
    workerId: 'wrk-live',
    instanceId: 'run-1',
  })
  const instanceChanged = 'The local Worker instance changed'
  const invalidSession = 'Could not read the desktop local Worker session'

  it('blocks wake on web, mobile and retired scopes, including during reset', async () => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const reset = deferred<{ resetEpoch: number }>()
    const wake = vi.fn()
    const run = () => platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', 'run-1')
    const agent = vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue('iPhone')
    try {
      await expect(run()).rejects.toThrow(/only in LeapMux Desktop/)
      agent.mockRestore()
      delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
      await expect(run()).rejects.toThrow(/only in LeapMux Desktop/)
      ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
      mockIPC((cmd) => {
        if (cmd === 'get_runtime_state')
          return distributedRuntimeState
        if (cmd === 'get_local_worker_status')
          return live()
        if (cmd === 'reset_local_worker')
          return reset.promise
        if (cmd === 'wake_local_worker_reconnect')
          return wake()
      })
      await platformBridge.getLocalWorkerStatus(scope)
      const resetting = platformBridge.resetLocalWorker(scope)
      const pending = run()
      await settle()
      expect(wake).not.toHaveBeenCalled()
      reset.resolve({ resetEpoch: 2 })
      await resetting
      await expect(pending).rejects.toThrow(instanceChanged)
      await expect(platformBridge.wakeLocalWorkerReconnect({
        ...scope,
        signal: AbortSignal.abort(),
      }, 'wrk-live', 'run-1')).rejects.toMatchObject({ name: 'AbortError' })
      expect(wake).not.toHaveBeenCalled()
    }
    finally {
      agent.mockRestore()
      dispose()
    }
  })

  it.each(['disabled', 'replaced', 'stopping'] as const)('sends one reviewed disable and detects a %s status event', async (event) => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const target = {
      resetEpoch: 1,
      stopReview: { workerId: 'wrk-live', instanceId: 'run-1', reviewId: 'review' },
    }
    const reply = deferred<LocalWorkerStatus>()
    const calls: unknown[] = []
    const connected = makeStatus({
      ...live(),
      state: 'connected',
    })
    mockIPC((cmd, args) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return connected
      if (cmd === 'set_local_worker_enabled') {
        calls.push(args)
        return reply.promise
      }
      return undefined
    }, { shouldMockEvents: true })
    try {
      await platformBridge.getLocalWorkerStatus(scope)
      await expect(platformBridge.stopReviewedLocalWorker(scope, { ...target, resetEpoch: 2 })).rejects.toThrow(instanceChanged)
      await expect(platformBridge.stopReviewedLocalWorker(scope, {
        ...target,
        stopReview: { ...target.stopReview, instanceId: 'other' },
      })).rejects.toThrow(instanceChanged)
      await expect(platformBridge.stopReviewedLocalWorker(makeScope('usr-1'), target)).rejects.toThrow('The account changed. Open the local Worker action again.')
      expect(calls).toHaveLength(0)
      const pending = platformBridge.stopReviewedLocalWorker(scope, target)
      await vi.waitFor(() => expect(calls).toEqual([
        { ...target, expectedUserId: 'usr-1', enabled: false },
      ]))
      const next = event === 'disabled'
        ? makeStatus()
        : event === 'stopping'
          ? makeStatus({ ...connected, state: 'stopping' })
          : { ...connected, instanceId: 'other' }
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, next)
      reply.resolve(makeStatus())
      if (event !== 'replaced')
        await expect(pending).resolves.toEqual(makeStatus())
      else
        await expect(pending).rejects.toThrow(instanceChanged)
      expect(localWorkerStatus()).toEqual(next)
      expect(calls).toHaveLength(1)
    }
    finally {
      dispose()
    }
  })

  it('wakes only the listed instance and preserves a newer event while awaiting the reply', async () => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const reply = deferred<LocalWorkerStatus>()
    const calls: unknown[] = []
    let listing: unknown = live()
    mockIPC((cmd, args) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return listing
      if (cmd === 'wake_local_worker_reconnect') {
        calls.push(args)
        return reply.promise
      }
      return undefined
    }, { shouldMockEvents: true })
    try {
      const wake = () => platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', 'run-1')
      await platformBridge.getLocalWorkerStatus(scope)
      await expect(platformBridge.wakeLocalWorkerReconnect(scope, ' ', 'run-1')).rejects.toThrow(instanceChanged)
      await expect(platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', '')).rejects.toThrow(instanceChanged)
      await expect(platformBridge.wakeLocalWorkerReconnect(makeScope('usr-1'), 'wrk-live', 'run-1')).rejects.toThrow('The account changed')
      for (const [field, value, reason] of [
        ['enabled', false, instanceChanged],
        ['state', 'starting', instanceChanged],
        ['state', 'error', instanceChanged],
        ['workerId', 'other', instanceChanged],
        ['instanceId', 'run-2', instanceChanged],
        ['resetEpoch', 2, instanceChanged],
        ['instanceId', undefined, invalidSession],
        ['instanceId', 1, invalidSession],
        ['resetEpoch', 0, invalidSession],
        ['resetEpoch', -1, invalidSession],
        ['resetEpoch', 1.5, invalidSession],
        ['resetEpoch', Number.MAX_SAFE_INTEGER + 1, invalidSession],
        ['refuseWorkerCalls', undefined, invalidSession],
      ] as const) {
        listing = {
          ...live(),
          [field]: value,
        }
        await expect(wake()).rejects.toThrow(reason)
        expect(localWorkerStatus()).toEqual(live())
      }
      listing = {
        ...live(),
        state: 'connected',
      }
      await expect(wake()).resolves.toEqual(listing)
      expect(calls).toEqual([])
      listing = live()
      await platformBridge.getLocalWorkerStatus(scope)
      const pending = wake()
      await vi.waitFor(() => expect(calls).toEqual([
        {
          expectedUserId: 'usr-1',
          resetEpoch: 1,
          workerId: 'wrk-live',
          instanceId: 'run-1',
        },
      ]))
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus())
      reply.resolve(live())
      await expect(pending).resolves.toEqual(live())
      expect(localWorkerStatus()).toEqual(makeStatus())
    }
    finally {
      dispose()
    }
  })

  it.each(['disabled', 'replaced'] as const)('keeps the accepted local Worker state after reconcile returns for a %s instance', async (change) => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const reply = deferred<LocalWorkerStatus>()
    const entered = deferred<void>()
    const wake = vi.fn()
    const failed = makeStatus({ enabled: true, state: 'error' })
    const accepted = change === 'disabled'
      ? makeStatus()
      : {
          ...live(),
          instanceId: 'run-2',
        }
    let listing = failed
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return listing
      if (cmd === 'reconcile_local_worker') {
        entered.resolve()
        return reply.promise
      }
      if (cmd === 'wake_local_worker_reconnect')
        return wake()
      return undefined
    }, { shouldMockEvents: true })
    try {
      await platformBridge.getLocalWorkerStatus(scope)
      expect(localWorkerStatus()).toEqual(failed)
      const pending = platformBridge.reconcileLocalWorker(scope)
      await entered.promise
      listing = accepted
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, accepted)
      expect(localWorkerStatus()).toEqual(accepted)

      const stale = live()
      reply.resolve(stale)
      await expect(pending).resolves.toEqual(stale)
      expect(localWorkerStatus()).toEqual(accepted)
      await expect(platformBridge.wakeLocalWorkerReconnect(scope, stale.workerId, stale.instanceId)).rejects.toThrow(/instance changed/)
      expect(wake).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('wakes after a newer disconnect overtakes a connected listing', async () => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const read = deferred<LocalWorkerStatus>()
    const wake = vi.fn(live)
    let hold = false
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        return hold
          ? read.promise
          : live()
      }
      if (cmd === 'wake_local_worker_reconnect')
        return wake()
      return undefined
    }, { shouldMockEvents: true })
    try {
      await platformBridge.getLocalWorkerStatus(scope)
      hold = true
      const pending = platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', 'run-1')
      await settle()
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, {
        ...live(),
        state: 'connected',
      })
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, live())
      read.resolve({
        ...live(),
        state: 'connected',
      })
      await pending
      expect(wake).toHaveBeenCalledOnce()
      expect(localWorkerStatus()).toEqual(live())
    }
    finally {
      dispose()
    }
  })

  it('rejects stale wake listings and invalid replies without adopting another instance', async () => {
    const scope = makeScope('usr-1')
    const dispose = platformBridge.setWorkerTrustScope(() => scope)
    const read = deferred<LocalWorkerStatus>()
    let hold = false
    let response: unknown
    const wake = vi.fn(() => {
      if (response instanceof Error)
        throw response
      return response
    })
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        return hold
          ? read.promise
          : live()
      }
      if (cmd === 'wake_local_worker_reconnect')
        return wake()
      return undefined
    }, { shouldMockEvents: true })
    try {
      await platformBridge.getLocalWorkerStatus(scope)
      const run = () => platformBridge.wakeLocalWorkerReconnect(scope, 'wrk-live', 'run-1')
      for (const [field, value, reason] of [
        ['instanceId', 'run-2', instanceChanged],
        ['instanceId', '', instanceChanged],
        ['workerId', '', instanceChanged],
        ['resetEpoch', 2, instanceChanged],
        ['state', 'unknown', invalidSession],
      ] as const) {
        response = {
          ...live(),
          [field]: value,
        }
        await expect(run()).rejects.toThrow(reason)
      }
      response = new Error('sidecar closed')
      await expect(run()).rejects.toThrow(/sidecar closed/)
      expect(localWorkerStatus()).toEqual(live())
      wake.mockClear()
      hold = true
      const pending = run()
      await settle()
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, {
        ...live(),
        instanceId: 'run-2',
      })
      read.resolve(live())
      await expect(pending).rejects.toThrow(instanceChanged)
      await expect(run()).rejects.toThrow(instanceChanged)
      expect(wake).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('invokes getLocalWorkerStatus, setLocalWorkerEnabled, reconcileLocalWorker, resetLocalWorker, and inspectLocalBusyWork with epoch fencing', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    let epoch = 1
    let enabled = false
    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        return makeStatus({
          enabled,
          state: enabled ? 'connected' : 'disabled',
          workerId: enabled ? 'wrk-local-1' : '',
          resetEpoch: epoch,
        })
      }
      if (cmd === 'set_local_worker_enabled') {
        const req = args as { enabled: boolean }
        enabled = req.enabled
        return makeStatus({
          enabled,
          state: enabled ? 'connected' : 'disabled',
          workerId: enabled ? 'wrk-local-1' : '',
          resetEpoch: epoch,
        })
      }
      if (cmd === 'reconcile_local_worker') {
        return makeStatus({
          enabled,
          state: enabled ? 'connected' : 'disabled',
          workerId: enabled ? 'wrk-local-1' : '',
          resetEpoch: epoch,
        })
      }
      if (cmd === 'reset_local_worker') {
        epoch++
        enabled = false
        return { resetEpoch: epoch }
      }
      if (cmd === 'inspect_local_busy_work') {
        return {
          agents: [
            {
              tabId: 'tab-1',
              title: 'Build agent',
              activeBackgroundTasks: ['lint'],
              activeChildAgents: [],
            },
          ],
          terminals: [
            {
              tabId: 'term-1',
              title: 'Shell',
              processes: [
                { pid: 42, name: 'vitest' },
              ],
              totalCount: 1,
            },
          ],
          computers: [],
          sideChats: [],
        }
      }
      return undefined
    })

    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      await platformBridge.getRuntimeState()
      expect(localWorkerId()).toBe('')
      expect(localWorkerStatus()).toBeNull()

      const initial = await platformBridge.getLocalWorkerStatus(scope)
      expect(initial).toEqual(makeStatus({
        enabled: false,
        state: 'disabled',
        workerId: '',
        resetEpoch: 1,
      }))
      expect(localWorkerStatus()).toEqual(initial)

      const started = await platformBridge.setLocalWorkerEnabled(scope, true)
      expect(started).toEqual(makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-local-1',
        resetEpoch: 1,
      }))
      expect(localWorkerId()).toBe('wrk-local-1')
      expect(localWorkerId({ localWorker: true })).toBe('wrk-local-1')
      expect(localWorkerId({ localWorker: false })).toBe('')
      expect(platformBridge.localWorkerStatus()).toEqual(started)
      expect(calls.find(c => c.cmd === 'set_local_worker_enabled')?.args).toEqual({
        expectedUserId: 'user-a',
        resetEpoch: 1,
        enabled: true,
      })

      const reconciled = await platformBridge.reconcileLocalWorker(scope)
      expect(reconciled.workerId).toBe('wrk-local-1')
      expect(calls.find(c => c.cmd === 'reconcile_local_worker')?.args).toEqual({
        expectedUserId: 'user-a',
        resetEpoch: 1,
      })

      const busy = await platformBridge.inspectLocalBusyWork()
      expect(busy).toEqual({
        agents: [
          {
            tabId: 'tab-1',
            title: 'Build agent',
            activeBackgroundTasks: ['lint'],
            activeChildAgents: [],
          },
        ],
        terminals: [
          {
            tabId: 'term-1',
            title: 'Shell',
            processes: [
              { pid: 42, name: 'vitest' },
            ],
            totalCount: 1,
          },
        ],
        computers: [],
        sideChats: [],
      })

      await platformBridge.resetLocalWorker(scope)
      expect(calls.find(c => c.cmd === 'reset_local_worker')?.args).toEqual({
        resetEpoch: 1,
      })
      expect(localWorkerId()).toBe('')
      expect(localWorkerStatus()).toBeNull()
    }
    finally {
      disposeScope()
    }
  })

  it('sends the choice about the other Workers, shows the answer, and follows later events', async () => {
    const requests: unknown[] = []
    const running = makeStatus({ enabled: true, state: 'connected', workerId: 'wrk-1' })
    mockIPC((cmd, args) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return running
      if (cmd === 'set_local_worker_refuse_calls') {
        requests.push(args)
        return { ...running, refuseWorkerCalls: (args as { refuseWorkerCalls: boolean }).refuseWorkerCalls }
      }
      return undefined
    }, { shouldMockEvents: true })
    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      expect((await platformBridge.getLocalWorkerStatus(scope)).refuseWorkerCalls).toBe(false)
      const refusing = { ...running, refuseWorkerCalls: true }
      expect(await platformBridge.setLocalWorkerRefuseCalls(scope, true)).toEqual(refusing)
      expect(localWorkerStatus()).toEqual(refusing)
      expect(requests).toEqual([
        { expectedUserId: 'user-a', resetEpoch: 1, refuseWorkerCalls: true },
      ])
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, running)
      expect(localWorkerStatus()).toEqual(running)
    }
    finally {
      disposeScope()
    }
  })

  // The app outside the webview registers the Worker, so the transport never sees the
  // refusal of the Hub.
  describe('when the Hub needs a proven factor', () => {
    const refused = { elevationRequired: true }
    const started = makeStatus({ enabled: true, state: 'starting', instanceId: 'run-1' })

    async function enableWith(answers: object[], prove: (switchAccount: () => void) => boolean) {
      let requests = 0
      mockIPC((cmd) => {
        if (cmd === 'get_runtime_state')
          return distributedRuntimeState
        if (cmd === 'get_local_worker_status')
          return makeStatus()
        if (cmd === 'set_local_worker_enabled')
          return answers[requests++]
        return undefined
      })
      const scope = makeScope('user-a')
      let current = scope
      const prompt = vi.fn(async () => prove(() => {
        current = makeScope('user-b')
      }))
      setElevationPrompter(prompt)
      const disposeScope = platformBridge.setWorkerTrustScope(() => current)
      try {
        const result = await platformBridge.setLocalWorkerEnabled(scope, true).then(
          status => ({ status }),
          (err: unknown) => ({ error: (err as Error).message }),
        )
        return { ...result, prompts: prompt.mock.calls.length, requests }
      }
      finally {
        disposeScope()
        setElevationPrompter(null)
      }
    }

    it('asks for the factor and repeats the request', async () => {
      expect(await enableWith([refused, started], () => true)).toEqual({ status: started, prompts: 1, requests: 2 })
    })

    it('explains the refusal after the user dismissed the prompt', async () => {
      expect(await enableWith([refused], () => false)).toEqual({
        error: 'Verify your identity to use this computer as a Worker.',
        prompts: 1,
        requests: 1,
      })
    })

    it('asks only once', async () => {
      expect(await enableWith([refused, refused], () => true)).toEqual({
        error: 'Verify your identity to use this computer as a Worker.',
        prompts: 1,
        requests: 2,
      })
    })

    it('sends no second request for an account that signed out while the prompt was open', async () => {
      const result = await enableWith([refused, started], (switchAccount) => {
        switchAccount()
        return true
      })
      expect(result).toMatchObject({
        error: expect.stringContaining('The account changed'),
        requests: 1,
      })
    })
  })

  it('updates reactive localWorkerId and localWorkerStatus on getRuntimeState and status events', async () => {
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state') {
        return {
          ...distributedRuntimeState,
          localWorkerRunning: true,
          localWorkerId: 'wrk-initial',
        }
      }
      return undefined
    }, { shouldMockEvents: true })

    await platformBridge.getRuntimeState()
    expect(localWorkerId()).toBe('wrk-initial')
    expect(localWorkerStatus()).toBeNull()

    // Background listener installed by getRuntimeState updates both localWorkerId
    // and localWorkerStatus without requiring a per-component listener.
    await vi.waitFor(async () => {
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-bg',
        resetEpoch: 2,
      }))
      expect(localWorkerId()).toBe('wrk-bg')
      expect(localWorkerStatus()?.workerId).toBe('wrk-bg')
    })

    await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
      enabled: true,
      state: 'connected',
      workerId: 'wrk-rotated',
      resetEpoch: 2,
    }))
    await vi.waitFor(() => expect(localWorkerId()).toBe('wrk-rotated'))
    expect(localWorkerStatus()?.workerId).toBe('wrk-rotated')

    await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
      enabled: false,
      state: 'disabled',
      workerId: '',
      resetEpoch: 3,
    }))
    await vi.waitFor(() => expect(localWorkerId()).toBe(''))
    expect(localWorkerStatus()?.state).toBe('disabled')

    await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
      enabled: true,
      state: 'error',
      workerId: 'wrk-stale',
      errorMessage: 'keys refused',
      resetEpoch: 3,
    }))
    await vi.waitFor(() => expect(localWorkerStatus()?.state).toBe('error'))
    expect(localWorkerStatus()?.errorMessage).toBe('keys refused')
    expect(localWorkerId()).toBe('')
  })

  it('installs the local worker status listener from getLocalWorkerStatus even before getRuntimeState', async () => {
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        return makeStatus({
          enabled: false,
          state: 'disabled',
          workerId: '',
          resetEpoch: 1,
        })
      }
      return undefined
    }, { shouldMockEvents: true })

    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      await platformBridge.getLocalWorkerStatus(scope)
      expect(localWorkerStatus()?.state).toBe('disabled')

      await vi.waitFor(async () => {
        await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
          enabled: true,
          state: 'connected',
          workerId: 'wrk-early-listener',
          resetEpoch: 1,
        }))
        expect(localWorkerStatus()?.workerId).toBe('wrk-early-listener')
      })
      expect(localWorkerId()).toBe('wrk-early-listener')
    }
    finally {
      disposeScope()
    }
  })

  it('surfaces failed reset_local_worker via desktop reset listeners and clears on retryDesktopReset', async () => {
    let resetAttempts = 0
    let epoch = 1
    const statuses: unknown[] = []
    const stopStatus = platformBridge.onDesktopResetStatusChange(status => statuses.push(status))
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return makeStatus({ resetEpoch: epoch })
      if (cmd === 'reset_local_worker') {
        resetAttempts++
        if (resetAttempts === 1)
          throw new Error('transient sidecar reset failure')
        epoch++
        return { resetEpoch: epoch }
      }
      return undefined
    })

    const outgoing = makeScope('user-a')
    const incoming = makeScope('user-b')
    let activeScope = outgoing
    const disposeScope = platformBridge.setWorkerTrustScope(() => activeScope)
    try {
      await platformBridge.getRuntimeState()
      await expect(platformBridge.resetLocalWorker(outgoing)).rejects.toThrow(/stopping the local Worker/)

      // Status reads stay fenced until the user triggers retryDesktopReset (or an explicit mutation).
      activeScope = incoming
      await expect(platformBridge.getLocalWorkerStatus(incoming)).rejects.toThrow(/stopping the local Worker/)
      expect(resetAttempts).toBe(1)
      expect(statuses).toHaveLength(2)
      expect(statuses[0]).toBeNull()
      expect(statuses[1]).toBeInstanceOf(Error)

      await platformBridge.retryDesktopReset()
      expect(resetAttempts).toBe(2)
      expect(statuses).toHaveLength(3)
      expect(statuses[2]).toBeNull()

      const res = await platformBridge.getLocalWorkerStatus(incoming)
      expect(res.resetEpoch).toBe(2)
    }
    finally {
      stopStatus()
      disposeScope()
    }
  })

  it('does not retry a failed local Worker reset when waking a connection', async () => {
    const outgoing = makeScope('user-a')
    const incoming = makeScope('user-b')
    let activeScope = outgoing
    const disposeScope = platformBridge.setWorkerTrustScope(() => activeScope)
    const reset = vi.fn(() => ({ resetEpoch: 2 })).mockImplementationOnce(() => {
      throw new Error('transient sidecar reset failure')
    })
    const read = vi.fn(() => makeStatus())
    const wake = vi.fn()
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return read()
      if (cmd === 'reset_local_worker')
        return reset()
      if (cmd === 'wake_local_worker_reconnect')
        return wake()
    })

    try {
      await expect(platformBridge.resetLocalWorker(outgoing)).rejects.toThrow(/stopping the local Worker/)
      activeScope = incoming
      read.mockClear()

      for (let attempt = 0; attempt < 2; attempt++) {
        const pending = platformBridge.wakeLocalWorkerReconnect(incoming, 'wrk-live', 'run-1')
        const outcome = await pending.catch((failure: unknown) => failure)
        expect(reset).toHaveBeenCalledTimes(1)
        expect(outcome).toMatchObject({
          message: expect.stringMatching(/stopping the local Worker/),
        })
      }
      expect(read).not.toHaveBeenCalled()
      expect(wake).not.toHaveBeenCalled()
    }
    finally {
      disposeScope()
    }
  })

  it('combines tunnel and local Worker reset failures and clears each independently on retryDesktopReset', async () => {
    let tunnelResets = 0
    let localWorkerResets = 0
    let localWorkerEpoch = 1
    const statuses: unknown[] = []
    const stopStatus = platformBridge.onDesktopResetStatusChange(status => statuses.push(status))
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'list_tunnels')
        return { tunnels: [], channelEpoch: 'tunnel-epoch-1' }
      if (cmd === 'reset_tunnels') {
        tunnelResets++
        if (tunnelResets === 1)
          throw new Error('tunnel reset failed')
        return undefined
      }
      if (cmd === 'get_local_worker_status')
        return makeStatus({ resetEpoch: localWorkerEpoch })
      if (cmd === 'reset_local_worker') {
        localWorkerResets++
        if (localWorkerResets <= 2)
          throw new Error('local worker reset failed')
        localWorkerEpoch++
        return { resetEpoch: localWorkerEpoch }
      }
      return undefined
    })

    const outgoing = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => outgoing)
    try {
      await platformBridge.getRuntimeState()
      await expect(platformBridge.resetTunnels(outgoing)).rejects.toThrow(/desktop tunnel reset/)
      await expect(platformBridge.resetLocalWorker(outgoing)).rejects.toThrow(/stopping the local Worker/)

      const combined = statuses.at(-1)
      expect(combined).toBeInstanceOf(Error)
      expect((combined as Error).message).toContain('desktop tunnel reset')
      expect((combined as Error).message).toContain('stopping the local Worker')

      // First retry clears tunnel reset, while local Worker reset still fails and stays visible.
      await expect(platformBridge.retryDesktopReset()).rejects.toThrow(/stopping the local Worker/)
      const remaining = statuses.at(-1)
      expect(remaining).toBeInstanceOf(Error)
      expect((remaining as Error).message).not.toContain('desktop tunnel reset')
      expect((remaining as Error).message).toContain('stopping the local Worker')

      // Second retry clears the remaining local Worker reset failure without re-running tunnel reset.
      await platformBridge.retryDesktopReset()
      expect(tunnelResets).toBe(2)
      expect(localWorkerResets).toBe(3)
      expect(statuses.at(-1)).toBeNull()
    }
    finally {
      stopStatus()
      disposeScope()
    }
  })

  it('does not let stale local Worker RPC replies overwrite newer status events or retired account clears', async () => {
    const getStatusGate = deferred<LocalWorkerStatus>()
    const setEnabledGate = deferred<LocalWorkerStatus>()
    const reconcileGate = deferred<LocalWorkerStatus>()
    let listCalls = 0

    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        listCalls++
        if (listCalls === 1)
          return getStatusGate.promise
        return makeStatus({
          enabled: false,
          state: 'disabled',
          workerId: '',
          resetEpoch: 1,
        })
      }
      if (cmd === 'set_local_worker_enabled')
        return setEnabledGate.promise
      if (cmd === 'reconcile_local_worker')
        return reconcileGate.promise
      return undefined
    }, { shouldMockEvents: true })

    let activeScope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => activeScope)
    try {
      await platformBridge.getRuntimeState()
      // Ensure background status listener is attached.
      await vi.waitFor(async () => {
        await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
          enabled: true,
          state: 'connected',
          workerId: 'wrk-initial',
          resetEpoch: 1,
        }))
        expect(localWorkerId()).toBe('wrk-initial')
      })

      // 1. Stale getLocalWorkerStatus resolving after a newer DISABLED event must not restore wrk-stale.
      const pendingStatus = platformBridge.getLocalWorkerStatus(activeScope)
      await vi.waitFor(() => expect(listCalls).toBe(1))
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
        enabled: false,
        state: 'disabled',
        workerId: '',
        resetEpoch: 2,
      }))
      await vi.waitFor(() => expect(localWorkerId()).toBe(''))
      getStatusGate.resolve(makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-stale-get',
        resetEpoch: 1,
      }))
      await pendingStatus
      expect(localWorkerId()).toBe('')

      // 2. Stale setLocalWorkerEnabled resolving after a newer DISABLED event must not restore wrk-stale-set.
      const pendingSet = platformBridge.setLocalWorkerEnabled(activeScope, true)
      await vi.waitFor(() => expect(listCalls).toBe(2))
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
        enabled: false,
        state: 'disabled',
        workerId: '',
        resetEpoch: 3,
      }))
      await vi.waitFor(() => expect(localWorkerId()).toBe(''))
      setEnabledGate.resolve(makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-stale-set',
        resetEpoch: 2,
      }))
      await pendingSet
      expect(localWorkerId()).toBe('')

      // 3. Account change racing reconcileLocalWorker must reject without writing retired user's workerId.
      const retiringScope = activeScope
      const pendingReconcile = platformBridge.reconcileLocalWorker(retiringScope)
      await settle()
      activeScope = makeScope('user-b')
      reconcileGate.resolve(makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-retired-user',
        resetEpoch: 3,
      }))
      await expect(pendingReconcile).rejects.toThrow(/account changed/)
      expect(localWorkerId()).toBe('')
    }
    finally {
      disposeScope()
    }
  })

  it('ignores out-of-order local worker status events whose resetEpoch is older than the latest accepted epoch', async () => {
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status') {
        return makeStatus({
          enabled: true,
          state: 'connected',
          workerId: 'wrk-1',
          resetEpoch: 2,
        })
      }
      if (cmd === 'reset_local_worker')
        return { resetEpoch: 3 }
      return undefined
    }, { shouldMockEvents: true })

    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      await platformBridge.getRuntimeState()
      // Ensure background status listener is attached before reset advances epoch floor.
      await vi.waitFor(async () => {
        await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
          enabled: true,
          state: 'connected',
          workerId: 'wrk-1',
          resetEpoch: 2,
        }))
        expect(localWorkerStatus()?.workerId).toBe('wrk-1')
      })

      await platformBridge.resetLocalWorker(scope)
      expect(localWorkerId()).toBe('')
      expect(localWorkerStatus()).toBeNull()

      // Stale event from epoch 2 arrives after reset advanced the floor to epoch 3.
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-stale-epoch',
        resetEpoch: 2,
      }))
      await settle()

      expect(localWorkerId()).toBe('')
      expect(localWorkerStatus()).toBeNull()

      // Newer event from epoch 3 is accepted.
      await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
        enabled: true,
        state: 'connected',
        workerId: 'wrk-epoch-3',
        resetEpoch: 3,
      }))
      await vi.waitFor(() => expect(localWorkerId()).toBe('wrk-epoch-3'))
      expect(localWorkerStatus()?.workerId).toBe('wrk-epoch-3')
    }
    finally {
      disposeScope()
    }
  })

  it('preserves localWorkerRunning true when a starting status event lands before getRuntimeState resolves', async () => {
    const runtimeGate = deferred<typeof distributedRuntimeState>()
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return runtimeGate.promise
      return undefined
    }, { shouldMockEvents: true })

    const pending = platformBridge.getRuntimeState()
    // Allow background local worker status listener to register, then emit STARTING (workerId is empty).
    await settle()
    await emit(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, makeStatus({
      enabled: true,
      state: 'starting',
      workerId: '',
      resetEpoch: 1,
    }))
    await settle()

    runtimeGate.resolve({
      ...distributedRuntimeState,
      localWorkerRunning: false,
      localWorkerId: '',
    })
    const state = await pending
    expect(state.localWorkerRunning).toBe(true)
    expect(state.localWorkerId).toBe('')
  })

  it('drops stale in-flight getRuntimeState results after resetPlatformRuntimeState and retries after rejection', async () => {
    const staleGate = deferred<typeof distributedRuntimeState>()
    let calls = 0
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state') {
        calls++
        if (calls === 1)
          return staleGate.promise
        if (calls === 2)
          return Promise.reject(new Error('sidecar temporarily unavailable'))
        return {
          ...distributedRuntimeState,
          hubUrl: 'https://fresh.example',
        }
      }
      return undefined
    })

    // 1. Stale in-flight getRuntimeState must not populate runtimeStateCache after reset.
    const stalePromise = platformBridge.getRuntimeState()
    await vi.waitFor(() => expect(calls).toBe(1))
    resetPlatformRuntimeState()
    staleGate.resolve({
      ...distributedRuntimeState,
      hubUrl: 'https://stale.example',
    })
    await stalePromise
    expect(desktopHub()).toBeNull()

    // 2. Rejected getRuntimeState clears runtimeStateFetch so the next call retries and succeeds.
    await expect(platformBridge.getRuntimeState()).rejects.toThrow('sidecar temporarily unavailable')
    const fresh = await platformBridge.getRuntimeState()
    expect(fresh.hubUrl).toBe('https://fresh.example')
    expect(calls).toBe(3)
  })

  it('runs resetLocalWorker when runtimeStateCache is cold in Distributed mode and clears failed reset on switchMode', async () => {
    const invoked: string[] = []
    let failReset = true
    const statuses: unknown[] = []
    const stopStatus = platformBridge.onDesktopResetStatusChange(status => statuses.push(status))
    mockIPC((cmd) => {
      invoked.push(cmd)
      if (cmd === 'get_runtime_state') {
        return failReset
          ? distributedRuntimeState
          : {
              shellMode: 'solo',
              connected: true,
              hubUrl: '',
              localWorkerRunning: false,
              localWorkerId: '',
              capabilities: {
                mode: 'tauri-desktop-solo',
                tunnels: true,
                localWorker: false,
                appControl: true,
                windowControl: true,
                systemPermissions: true,
                localSolo: true,
              },
            }
      }
      if (cmd === 'get_local_worker_status')
        return makeStatus({ resetEpoch: 1 })
      if (cmd === 'reset_local_worker') {
        if (failReset)
          throw new Error('distributed reset failed')
        return { resetEpoch: 2 }
      }
      if (cmd === 'switch_mode')
        return undefined
      return undefined
    })

    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      // Cold cache (runtimeStateCache is null): resetLocalWorker still resolves runtime state and invokes reset_local_worker.
      await expect(platformBridge.resetLocalWorker(scope)).rejects.toThrow(/stopping the local Worker/)
      expect(invoked).toContain('reset_local_worker')
      expect(statuses.at(-1)).toBeInstanceOf(Error)

      // Switching mode to Solo clears the failed Distributed reset state and error banner.
      failReset = false
      await platformBridge.switchMode(1)
      expect(statuses.at(-1)).toBeNull()
    }
    finally {
      stopStatus()
      disposeScope()
    }
  })

  it('ignores a stale in-flight reset_local_worker rejection after resetPlatformRuntimeState clears the reset', async () => {
    const resetGate = deferred<unknown>()
    const statuses: unknown[] = []
    const stopStatus = platformBridge.onDesktopResetStatusChange(status => statuses.push(status))
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state')
        return distributedRuntimeState
      if (cmd === 'get_local_worker_status')
        return makeStatus({ resetEpoch: 1 })
      if (cmd === 'reset_local_worker')
        return resetGate.promise
      return undefined
    })

    const scope = makeScope('user-a')
    const disposeScope = platformBridge.setWorkerTrustScope(() => scope)
    try {
      await platformBridge.getRuntimeState()
      const pending = platformBridge.resetLocalWorker(scope)
      await settle()

      resetPlatformRuntimeState()
      resetGate.reject(new Error('sidecar closed during mode switch'))
      await pending

      expect(statuses.at(-1)).toBeNull()
    }
    finally {
      stopStatus()
      disposeScope()
    }
  })
})

describe('sidecar log listener resilience', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
  })

  afterEach(() => {
    clearMocks()
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('resets listener state on listen failure and ignores unknown log levels', async () => {
    let sidecarLogListenAttempts = 0
    let failFirstListen = true

    mockIPC((cmd, args) => {
      if (cmd === 'get_runtime_state') {
        return {
          shellMode: 'solo',
          connected: true,
          hubUrl: '',
          localWorkerRunning: false,
          localWorkerId: '',
          capabilities: {
            mode: 'tauri-desktop-solo',
            tunnels: true,
            localWorker: false,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: true,
            sshInteractiveAuth: true,
            seeThroughWindow: false,
          },
        }
      }
      if (cmd === 'plugin:event|listen') {
        const record = args as { event?: string }
        if (record.event === TAURI_EVENT_SIDECAR_LOG) {
          sidecarLogListenAttempts++
          if (failFirstListen) {
            failFirstListen = false
            throw new Error('event bridge unavailable')
          }
        }
        return 1
      }
      return undefined
    })

    // First call triggers installSidecarLogListener which fails once.
    await platformBridge.getRuntimeState()
    await settle()
    expect(sidecarLogListenAttempts).toBe(1)

    // Second call (after resetting runtime state cache) must retry because
    // the failed listen reset sidecarLogListening instead of leaving it stuck.
    resetPlatformRuntimeState()
    clearMocks()
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    mockIPC((cmd) => {
      if (cmd === 'get_runtime_state') {
        return {
          shellMode: 'solo',
          connected: true,
          hubUrl: '',
          localWorkerRunning: false,
          localWorkerId: '',
          capabilities: {
            mode: 'tauri-desktop-solo',
            tunnels: true,
            localWorker: false,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: true,
            sshInteractiveAuth: true,
            seeThroughWindow: false,
          },
        }
      }
      return undefined
    }, { shouldMockEvents: true })

    try {
      await platformBridge.getRuntimeState()
      // Verify the recovered listener actually receives valid sidecar logs.
      await vi.waitFor(async () => {
        await emit(TAURI_EVENT_SIDECAR_LOG, {
          level: 'warn',
          time: '2026-01-01T00:00:00Z',
          message: 'recovered sidecar listener',
        })
        expect(warnSpy).toHaveBeenCalled()
      })

      // Emitting an unknown level must not throw TypeError inside the listener.
      await expect(
        emit(TAURI_EVENT_SIDECAR_LOG, {
          level: 'bogus',
          time: '2026-01-01T00:00:00Z',
          message: 'unknown level should be ignored',
        }),
      ).resolves.toBeUndefined()
    }
    finally {
      warnSpy.mockRestore()
    }
  })
})

describe('desktop interactive SSH authentication', () => {
  beforeEach(() => {
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
  })

  afterEach(() => {
    clearMocks()
    resetPlatformRuntimeState()
    resetDesktopBridgeStateForTests()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('forwards all eight SSH auth commands and parses all three SSH auth events', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    const sampleSettings = {
      interactiveAuthEnabled: true,
      idleTimeout: '4h' as const,
      maxLifetime: '12h' as const,
      lockOnSleepOrScreenLock: false,
    }
    const sampleDiagnostics = {
      sshAvailable: true,
      sshVersion: 'OpenSSH_9.9p1',
      interactiveSupported: true,
      agentSource: 'login_shell' as const,
      agentDetail: '/tmp/agent.sock',
      keyringAvailable: true,
      keyringLabel: 'macOS Keychain',
      keyringUnavailableReason: '',
      unlockedKeyCount: 1,
      sessionPasswordCount: 0,
    }

    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      if (cmd === 'begin_ssh_sign_in')
        return { grantId: 'grant-1', expiresAtMs: 1700000030000 }
      if (cmd === 'get_ssh_auth_settings' || cmd === 'update_ssh_auth_settings')
        return { settings: sampleSettings, diagnostics: sampleDiagnostics }
      if (cmd === 'lock_ssh_credentials' || cmd === 'forget_ssh_host_credentials')
        return { ...sampleDiagnostics, unlockedKeyCount: 0 }
      return undefined
    }, { shouldMockEvents: true })

    const grant = await platformBridge.beginSshSignIn({
      gatewayWorkerId: 'gw-local',
      hostId: 'host-1',
      target: 'prod.example',
      action: 'connect',
      user: 'alice',
      port: 2222,
    })
    expect(grant).toEqual({ grantId: 'grant-1', expiresAtMs: 1700000030000 })

    await platformBridge.cancelSshSignIn('grant-1', true)
    await platformBridge.respondSshAuthPrompt({
      promptId: 'prompt-1',
      cancelled: false,
      secret: 'pw',
      persistence: 'session',
    })
    const loaded = await platformBridge.getSshAuthSettings(true)
    expect(loaded.settings).toEqual(sampleSettings)
    const updated = await platformBridge.updateSshAuthSettings({
      ...sampleSettings,
      lockOnSleepOrScreenLock: true,
    })
    expect(updated.diagnostics.sshVersion).toBe('OpenSSH_9.9p1')
    const locked = await platformBridge.lockSshCredentials()
    expect(locked.unlockedKeyCount).toBe(0)
    const forgotten = await platformBridge.forgetSshHostCredentials('host-1')
    expect(forgotten.unlockedKeyCount).toBe(0)
    await platformBridge.openSshConfig()

    const invokeNames = calls.filter(c => !c.cmd.startsWith('plugin:event|')).map(c => c.cmd)
    expect(invokeNames).toEqual([
      'begin_ssh_sign_in',
      'cancel_ssh_sign_in',
      'respond_ssh_auth_prompt',
      'get_ssh_auth_settings',
      'update_ssh_auth_settings',
      'lock_ssh_credentials',
      'forget_ssh_host_credentials',
      'open_ssh_config',
    ])

    const prompts: unknown[] = []
    const closed: unknown[] = []
    const states: unknown[] = []
    const stopPrompt = await platformBridge.onSshAuthPrompt(evt => prompts.push(evt))
    const stopClosed = await platformBridge.onSshAuthPromptClosed(evt => closed.push(evt))
    const stopState = await platformBridge.onSshAuthStateChanged(diag => states.push(diag))

    await emit(TAURI_EVENT_SSH_AUTH_PROMPT, {
      promptId: 'p-1',
      grantId: 'g-1',
      hostLabel: 'Prod',
      hopLabel: 'alice@prod',
      kind: 'key_passphrase',
      promptText: '/Users/alice/.ssh/id_ed25519',
      remoteNotice: '',
      keyPath: '/Users/alice/.ssh/id_ed25519',
      keyFingerprint: 'SHA256:abc',
      defaultPersistence: 'session',
      allowSessionPersistence: true,
      allowKeyringPersistence: true,
      keyringLabel: 'macOS Keychain',
      inlineError: '',
    })
    // Malformed prompt payload is dropped safely.
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT, { promptId: '', kind: 'unknown' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-1', reason: 'completed' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-2', reason: 'cancelled' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-3', reason: 'expired' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-4', reason: 'superseded' })
    // Unknown, empty, or missing close reasons and empty promptIds are dropped safely.
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-bad-1', reason: 'answered' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-bad-2', reason: '' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: 'p-bad-3' })
    await emit(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, { promptId: '', reason: 'cancelled' })
    await emit(TAURI_EVENT_SSH_AUTH_STATE_CHANGED, sampleDiagnostics)

    await vi.waitFor(() => {
      expect(prompts).toHaveLength(1)
      expect(closed).toHaveLength(4)
      expect(states).toHaveLength(1)
    })
    expect(closed).toEqual([
      { promptId: 'p-1', reason: 'completed' },
      { promptId: 'p-2', reason: 'cancelled' },
      { promptId: 'p-3', reason: 'expired' },
      { promptId: 'p-4', reason: 'superseded' },
    ])
    expect(states[0]).toEqual(sampleDiagnostics)

    stopPrompt()
    stopClosed()
    stopState()
  })

  it('normalizes unknown SSH auth enum tokens and rejects invalid sign-in actions at the IPC boundary', async () => {
    mockIPC((cmd) => {
      if (cmd === 'get_ssh_auth_settings') {
        return {
          settings: {
            interactiveAuthEnabled: true,
            idleTimeout: 'bogus-timeout',
            maxLifetime: 'bogus-lifetime',
            lockOnSleepOrScreenLock: true,
          },
          diagnostics: {
            sshAvailable: true,
            sshVersion: 'OpenSSH_9.9p1',
            interactiveSupported: true,
            agentSource: 'bogus-source',
            agentDetail: '',
            keyringAvailable: false,
            keyringLabel: '',
            keyringUnavailableReason: '',
            unlockedKeyCount: Number.NaN,
            sessionPasswordCount: 2,
          },
        }
      }
      return undefined
    })

    const state = await platformBridge.getSshAuthSettings(false)
    expect(state.settings).toEqual({
      interactiveAuthEnabled: true,
      idleTimeout: '4h',
      maxLifetime: '12h',
      lockOnSleepOrScreenLock: true,
    })
    expect(state.diagnostics.agentSource).toBe('none')
    expect(state.diagnostics.unlockedKeyCount).toBe(0)
    expect(state.diagnostics.sessionPasswordCount).toBe(2)

    await expect(platformBridge.beginSshSignIn({
      gatewayWorkerId: 'gw-local',
      target: 'prod.example',
      action: 'bogus' as never,
    })).rejects.toThrow(/Invalid SSH sign-in action/)
  })
})

// The desktop app shows a notification through its plugin. A click on it
// reaches the listener of every window with the id that the notification was
// shown under, and the shell brings the main window forward by itself.
describe('platformBridge showNotification', () => {
  let shown: Array<{ title: string, options: { body?: string, id?: number } }>
  let clickListener: { onmessage: (payload: unknown) => void } | undefined
  let registrations: number

  beforeEach(() => {
    resetDesktopBridgeStateForTests()
    ;(window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {}
    shown = []
    clickListener = undefined
    registrations = 0
    // The plugin shows a notification through `window.Notification`, which
    // its init script replaces in the app.
    class RecordedNotification {
      static permission = 'granted'
      constructor(title: string, options: { body?: string, id?: number }) {
        shown.push({ title, options })
      }
    }
    vi.stubGlobal('Notification', RecordedNotification)
    mockIPC((cmd, args) => {
      if (cmd === 'plugin:notification|register_listener') {
        registrations++
        clickListener = (args as { handler: { onmessage: (payload: unknown) => void } }).handler
      }
      return null
    })
  })

  afterEach(() => {
    clearMocks()
    vi.unstubAllGlobals()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  function click(actionId: string, id: number | undefined) {
    if (!clickListener)
      throw new Error('The bridge registered no click listener.')
    clickListener.onmessage({
      actionId,
      inputValue: null,
      notification: id === undefined
        ? null
        : { id, title: 'Done', extra: {} },
    })
  }

  it('shows a notification under an id, and a click on it opens what it is about', async () => {
    const open = vi.fn()
    await platformBridge.showNotification({ title: 'Done', body: 'All green', open })

    expect(shown).toHaveLength(1)
    expect(shown[0]!.title).toBe('Done')
    expect(shown[0]!.options.body).toBe('All green')
    const id = shown[0]!.options.id
    expect(Number.isInteger(id)).toBe(true)
    expect(id).toBeGreaterThanOrEqual(1)
    expect(id).toBeLessThanOrEqual(0x7FFFFFFF)
    expect(open).not.toHaveBeenCalled()

    click('tap', id)
    expect(open).toHaveBeenCalledOnce()
  })

  it('never draws a zero notification id when crypto returns 0 or 1', async () => {
    const samples = [0, 1]
    const spy = vi.spyOn(crypto, 'getRandomValues').mockImplementation((arr) => {
      if (arr instanceof Uint32Array)
        arr[0] = samples.shift() ?? 2
      return arr
    })
    try {
      await platformBridge.showNotification({
        title: 'First',
        body: '',
        open: vi.fn(),
      })
      await platformBridge.showNotification({
        title: 'Second',
        body: '',
        open: vi.fn(),
      })
      expect(shown).toHaveLength(2)
      for (const entry of shown) {
        expect(entry.options.id).toBeGreaterThanOrEqual(1)
        expect(entry.options.id).toBeLessThanOrEqual(0x7FFFFFFF)
      }
      expect(shown[0]!.options.id).not.toBe(shown[1]!.options.id)
    }
    finally {
      spy.mockRestore()
    }
  })

  it('listens once for every notification of the page', async () => {
    const first = vi.fn()
    const second = vi.fn()
    await platformBridge.showNotification({ title: 'One', body: '', open: first })
    await platformBridge.showNotification({ title: 'Two', body: '', open: second })

    expect(registrations).toBe(1)
    click('tap', shown[1]!.options.id)
    expect(second).toHaveBeenCalledOnce()
    expect(first).not.toHaveBeenCalled()
  })

  it('shows a notification with nothing to open under no id, and registers no listener', async () => {
    await platformBridge.showNotification({ title: 'Done', body: '' })

    expect(shown).toHaveLength(1)
    expect(shown[0]!.options.id).toBeUndefined()
    expect(registrations).toBe(0)
  })

  it('shows nothing without the permission', async () => {
    ;(globalThis.Notification as unknown as { permission: string }).permission = 'denied'
    const open = vi.fn()

    await expect(platformBridge.showNotification({ title: 'Done', body: '', open })).rejects.toThrow('notification permission denied')
    expect(shown).toHaveLength(0)
    expect(registrations).toBe(0)
  })

  // A browser shows its notifications through `showDesktopNotification`
  // itself, so the bridge has nothing to show and nothing to listen for.
  it('shows nothing outside the desktop app', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    await expect(platformBridge.showNotification({
      title: 'Done',
      body: '',
      open: vi.fn(),
    })).resolves.toBeUndefined()
    expect(shown).toHaveLength(0)
    expect(registrations).toBe(0)
  })

  // The notification still tells the user, and a click still brings the
  // window forward; only the tab stays closed. The next notification tries
  // to listen again.
  it('shows a notification under no id while it cannot listen for clicks, and listens again for the next one', async () => {
    const logs = captureLoggerOutput()
    try {
      let refusing = true
      mockIPC((cmd, args) => {
        // The core API retries a refused registration under the camelCase
        // command name, so a refusal must cover both names.
        if (cmd === 'plugin:notification|register_listener' || cmd === 'plugin:notification|registerListener') {
          if (refusing)
            throw new Error('the plugin refused the listener')
          registrations++
          clickListener = (args as { handler: { onmessage: (payload: unknown) => void } }).handler
        }
        return null
      })
      const first = vi.fn()
      const second = vi.fn()

      await platformBridge.showNotification({ title: 'One', body: '', open: first })
      expect(shown).toHaveLength(1)
      expect(shown[0]!.options.id).toBeUndefined()
      expect(logs.messages('warn', 'desktop-notification-clicks')).toEqual(['cannot listen for clicks on desktop notifications'])

      refusing = false
      await platformBridge.showNotification({ title: 'Two', body: '', open: second })
      expect(registrations).toBe(1)
      const id = shown[1]!.options.id
      expect(id).toBeTypeOf('number')
      click('tap', id)
      expect(second).toHaveBeenCalledOnce()
      expect(first).not.toHaveBeenCalled()
    }
    finally {
      logs.restore()
    }
  })

  // The plugin reports a press on one of a notification's action buttons to
  // the same listener; only a click on the notification itself opens it.
  it('opens nothing for an action button of a notification', async () => {
    const open = vi.fn()
    await platformBridge.showNotification({ title: 'Done', body: '', open })

    click('dismiss', shown[0]!.options.id)
    expect(open).not.toHaveBeenCalled()
  })

  it('retries zero-masked random values and emits a positive 32-bit notification id', async () => {
    const draws = [0, 0x80000000, 0x8000002A]
    let index = 0
    const spy = vi.spyOn(globalThis.crypto, 'getRandomValues').mockImplementation((arr) => {
      const view = arr as Uint32Array
      view[0] = draws[index++] ?? 1
      return arr
    })
    try {
      await platformBridge.showNotification({
        title: 'Done',
        body: '',
        open: vi.fn(),
      })
      expect(shown).toHaveLength(1)
      expect(shown[0]!.options.id).toBe(0x2A)
      expect(index).toBe(3)
    }
    finally {
      spy.mockRestore()
    }
  })
})

describe('platformBridge getRelaySeqFloors', () => {
  afterEach(() => {
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('returns null outside the Tauri app', async () => {
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
    await expect(platformBridge.getRelaySeqFloors()).resolves.toBeNull()
  })

  it('returns validated non-negative floors from get_relay_seq_floors in Tauri', async () => {
    mockWindows('main')
    mockIPC((cmd) => {
      if (cmd === 'get_relay_seq_floors')
        return { channel: 40960, media: 8192, userEvents: 12288 }
      return null
    })
    await expect(platformBridge.getRelaySeqFloors()).resolves.toEqual({
      channel: 40960,
      media: 8192,
      userEvents: 12288,
    })
  })

  it('normalizes invalid floor fields to 0 and returns null for non-object payloads', async () => {
    mockWindows('main')
    mockIPC((cmd) => {
      if (cmd === 'get_relay_seq_floors')
        return { channel: -5, media: -1, userEvents: 'bad' }
      return null
    })
    await expect(platformBridge.getRelaySeqFloors()).resolves.toEqual({
      channel: 0,
      media: 0,
      userEvents: 0,
    })

    mockIPC((cmd) => {
      if (cmd === 'get_relay_seq_floors')
        return 'unexpected'
      return null
    })
    await expect(platformBridge.getRelaySeqFloors()).resolves.toBeNull()
  })
})

describe('setMenuItemEnabled', () => {
  let logs: ReturnType<typeof captureLoggerOutput>

  beforeEach(() => {
    logs = captureLoggerOutput()
  })

  afterEach(() => {
    logs.restore()
    clearMocks()
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__
  })

  it('invokes set_menu_item_enabled with itemId and enabled inside Tauri', async () => {
    const calls: Array<{ cmd: string, args: unknown }> = []
    mockWindows('main')
    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      return null
    })

    setMenuItemEnabled(GO_BACK_MENU_ID, true)
    setMenuItemEnabled(GO_FORWARD_MENU_ID, false)
    await vi.waitFor(() => expect(calls).toHaveLength(2))

    expect(calls).toEqual([
      { cmd: 'set_menu_item_enabled', args: { itemId: GO_BACK_MENU_ID, enabled: true } },
      { cmd: 'set_menu_item_enabled', args: { itemId: GO_FORWARD_MENU_ID, enabled: false } },
    ])
    expect(logs.messages('warn', 'platformBridge')).toEqual([])
  })

  it('is a no-op outside the Tauri app without invoking IPC', async () => {
    // Preload the Tauri core module so a bypassed `!isTauriApp()` guard rejects
    // and emits a warning before `settle()` resolves even if this test runs first.
    await import('@tauri-apps/api/core')
    const calls: Array<{ cmd: string, args: unknown }> = []
    mockIPC((cmd, args) => {
      calls.push({ cmd, args })
      return null
    })
    delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__

    setMenuItemEnabled(GO_BACK_MENU_ID, true)
    await settle()

    expect(calls).toEqual([])
    expect(logs.messages('warn', 'platformBridge')).toEqual([])
  })
})
