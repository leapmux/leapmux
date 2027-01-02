import type { Page } from '@playwright/test'
import { create, toBinary } from '@bufbuild/protobuf'
import {
  WS_CHANNEL_MEDIA_ROUTE,
  WS_CHANNEL_ROUTE,
  WS_SUBPROTOCOL_CHANNEL_MEDIA_RELAY,
  WS_SUBPROTOCOL_CHANNEL_RELAY,
  WS_SUBPROTOCOL_USER_EVENTS_RELAY,
  WS_USER_EVENTS_ROUTE,
} from '../../../src/generated/contracts/wire'
import { HeaderValuesSchema, ProxyHttpResponseSchema, RelayCloseSchema, RelayReadBatchResponseSchema, RelayReadResponseSchema } from '../../../src/generated/proto/leapmux/desktop/v1/frame_pb'

/** A `DesktopRelayDelivery` in the types that a Playwright binding can carry. */
type RelayDeliveryForEncoding = {
  cursor: string
  data: number[]
} | {
  cursor: string
  close: { code: number, reason: string, wasClean: boolean }
}

export function encodeDesktopProxyResponse(response: {
  status: number
  headers: Record<string, string[]>
  body: ArrayBuffer | Uint8Array
  sessionBinding?: string
}): ArrayBuffer {
  const bytes = toBinary(ProxyHttpResponseSchema, create(ProxyHttpResponseSchema, {
    status: response.status,
    sessionBinding: response.sessionBinding ?? '',
    headers: Object.fromEntries(
      Object.entries(response.headers).map(([name, values]) => [
        name,
        create(HeaderValuesSchema, { values }),
      ]),
    ),
    body: response.body instanceof Uint8Array
      ? response.body
      : new Uint8Array(response.body),
  }))
  return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer
}

/** One item of a native relay: a frame, or the close that ends the relay. */
export type DesktopRelayItem = { data: Uint8Array } | { close: { code: number, reason: string, wasClean: boolean } }

/** One item of a native relay with the cursor that acknowledges it. */
export interface DesktopRelayDelivery {
  cursor: bigint
  item: DesktopRelayItem
}

function relayReadResponse({ cursor, item }: DesktopRelayDelivery) {
  return create(RelayReadResponseSchema, {
    cursor,
    item: 'data' in item
      ? { case: 'data', value: item.data }
      : { case: 'close', value: create(RelayCloseSchema, item.close) },
  })
}

function ownBuffer(bytes: Uint8Array): ArrayBuffer {
  return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer
}

/** Encode the answer to a relay read that returns one item. */
export function encodeDesktopRelayRead(cursor: bigint, item: DesktopRelayItem): ArrayBuffer {
  return ownBuffer(toBinary(RelayReadResponseSchema, relayReadResponse({ cursor, item })))
}

/** Encode the answer to a media relay read, which returns every item that waits. */
export function encodeDesktopRelayReadBatch(deliveries: readonly DesktopRelayDelivery[]): ArrayBuffer {
  return ownBuffer(toBinary(RelayReadBatchResponseSchema, create(RelayReadBatchResponseSchema, {
    items: deliveries.map(relayReadResponse),
  })))
}

export interface InstallDesktopBridgeMockOptions {
  /**
   * When true, skip the browser-side `handleSharedCommand` proxy/relay shim and
   * route `proxy_http` and every command of the channel, media and user-events relays through
   * `window.__TAURI_INVOKE__` (used by `desktopSidecarFixture` when backed by
   * a real `desktop/go` sidecar process).
   */
  delegateSharedCommands?: boolean
  /** The session binding returned by an emulated successful sign-in or session check. */
  sessionBinding?: string
}

/**
 * Installs the shared Tauri v2 desktop bridge mock (`__TAURI_INTERNALS__`,
 * `__TAURI_EVENT_PLUGIN_INTERNALS__`, `proxy_http`, and the channel, media and
 * user-events WebSocket relays) before page load.
 *
 * Spec-specific Tauri commands delegate to `window.__TAURI_INVOKE__`, which
 * each spec registers in its own init script.
 */
export async function installDesktopBridgeMock(
  page: Page,
  options: InstallDesktopBridgeMockOptions = {},
): Promise<void> {
  const delegateSharedCommands = options.delegateSharedCommands === true
  const encoderBinding = `__leapmuxEncodeProxyResponse${crypto.randomUUID().replaceAll('-', '')}`
  const relayEncoderBinding = `__leapmuxEncodeRelayRead${crypto.randomUUID().replaceAll('-', '')}`
  if (!delegateSharedCommands) {
    await page.exposeFunction(encoderBinding, (response: {
      status: number
      headers: Record<string, string[]>
      body: number[]
      sessionBinding?: string
    }) => Array.from(new Uint8Array(encodeDesktopProxyResponse({
      ...response,
      body: Uint8Array.from(response.body),
    }))))
    await page.exposeFunction(relayEncoderBinding, (deliveries: RelayDeliveryForEncoding[], batch: boolean) => {
      const decoded = deliveries.map((delivery): DesktopRelayDelivery => ({
        cursor: BigInt(delivery.cursor),
        item: 'data' in delivery
          ? { data: Uint8Array.from(delivery.data) }
          : { close: delivery.close },
      }))
      return Array.from(new Uint8Array(batch
        ? encodeDesktopRelayReadBatch(decoded)
        : encodeDesktopRelayRead(decoded[0]!.cursor, decoded[0]!.item)))
    })
  }

  await page.addInitScript(({ encoderBinding, relayEncoderBinding, delegateSharedCommands, sessionBinding, endpoints }) => {
    const win = window as any

    interface RelaySocket {
      relayId: number
      socket: WebSocket
      nextCursor: bigint
      deliveries: Array<{
        cursor: bigint
        message: ArrayBuffer | { code: number, reason: string, wasClean: boolean }
      }>
      waiters: Set<() => void>
    }
    type RelayKind = keyof typeof endpoints
    const relays: Partial<Record<RelayKind, RelaySocket>> = {}
    const intentionallyClosedSockets = new WeakSet<WebSocket>()

    /** Close the relay of `kind`. A `relayId` of an older relay closes nothing. */
    const closeRelay = (kind: RelayKind, relayId = relays[kind]?.relayId) => {
      const relay = relays[kind]
      if (!relay || relay.relayId !== relayId)
        return
      delete relays[kind]
      intentionallyClosedSockets.add(relay.socket)
      relay.socket.close()
      for (const waiter of relay.waiters)
        waiter()
      relay.waiters.clear()
    }

    const pushRelayMessage = (
      relay: RelaySocket,
      message: ArrayBuffer | { code: number, reason: string, wasClean: boolean },
    ) => {
      relay.deliveries.push({ cursor: relay.nextCursor++, message })
      for (const waiter of relay.waiters)
        waiter()
      relay.waiters.clear()
    }

    const attachRelaySocket = (relay: RelaySocket) => {
      relay.socket.binaryType = 'arraybuffer'
      relay.socket.addEventListener('message', (event) => {
        pushRelayMessage(relay, event.data)
      })
      relay.socket.addEventListener('close', (event) => {
        if (!intentionallyClosedSockets.has(relay.socket)) {
          pushRelayMessage(relay, {
            code: event.code,
            reason: event.reason,
            wasClean: event.wasClean,
          })
        }
      })
    }

    /** Replace the relay of `kind` with a new WebSocket, and wait until it opens. */
    const openRelay = (kind: RelayKind, relayId: number, query = '') => {
      closeRelay(kind)
      const protocol = window.location.protocol === 'https:'
        ? 'wss:'
        : 'ws:'
      const { route, subprotocol } = endpoints[kind]
      const socket = new WebSocket(`${protocol}//${window.location.host}${route}${query}`, [subprotocol])
      const relay: RelaySocket = {
        relayId,
        socket,
        nextCursor: 1n,
        deliveries: [],
        waiters: new Set(),
      }
      relays[kind] = relay
      attachRelaySocket(relay)
      return new Promise<void>((resolve, reject) => {
        socket.addEventListener('open', () => resolve(), { once: true })
        socket.addEventListener('error', () => reject(new Error(`${kind} relay failed`)), { once: true })
      })
    }

    const sendRelay = (kind: RelayKind, data: any) => {
      relays[kind]?.socket.send(data instanceof Uint8Array
        ? data
        : new Uint8Array(data))
      return Promise.resolve()
    }

    /** Drop the items up to `afterCursor`, wait for the next one, and encode it, or with `batch` every item that waits. */
    const readRelay = async (
      kind: RelayKind,
      relayId: number,
      afterCursor: string,
      batch = false,
    ): Promise<number[]> => {
      const acknowledged = BigInt(afterCursor)
      while (true) {
        const relay = relays[kind]
        if (!relay || relay.relayId !== relayId)
          throw new Error('relay receiver is closed or superseded')
        while (true) {
          const first = relay.deliveries[0]
          if (!first || first.cursor > acknowledged)
            break
          relay.deliveries.shift()
        }
        if (relay.deliveries.length > 0) {
          const selected = batch
            ? relay.deliveries
            : relay.deliveries.slice(0, 1)
          return win[relayEncoderBinding](selected.map(({ cursor, message }) => message instanceof ArrayBuffer
            ? {
                cursor: cursor.toString(),
                data: Array.from(new Uint8Array(message)),
              }
            : {
                cursor: cursor.toString(),
                close: message,
              }), batch)
        }
        await new Promise<void>(resolve => relay.waiters.add(resolve))
      }
    }

    const handleSharedCommand = (cmd: string, args: any, options?: any): Promise<unknown> | null => {
      switch (cmd) {
        // The raw-byte contract: the request body rides the invoke body, the
        // metadata rides InvokeOptions headers, and the reply is a raw
        // ProxyHttpResponse protobuf byte array.
        case 'proxy_http': {
          const method = options?.headers?.method ?? 'POST'
          const path = options?.headers?.path ?? '/'
          const headers = JSON.parse(atob(options?.headers?.['headers-b64'] ?? '') || '{}')
          const body: Uint8Array<ArrayBuffer> | null = args instanceof Uint8Array
            ? args as Uint8Array<ArrayBuffer>
            : args instanceof ArrayBuffer
              ? new Uint8Array(args)
              : null
          return fetch(window.location.origin + path, {
            method,
            headers,
            body: body && body.byteLength > 0
              ? body
              : null,
          }).then(async (response) => {
            const responseHeaders: Record<string, string[]> = {}
            response.headers.forEach((value, name) => {
              (responseHeaders[name] ??= []).push(value)
            })
            return win[encoderBinding]({
              status: response.status,
              sessionBinding: response.ok && /\/(?:GetCurrentUser|Login)$/.test(path)
                ? sessionBinding
                : '',
              headers: responseHeaders,
              body: Array.from(new Uint8Array(await response.arrayBuffer())),
            })
          })
        }
        case 'open_channel_relay':
          return openRelay('channel', args.relayId)
        case 'read_channel_relay':
          return readRelay('channel', args.relayId, args.afterCursor)
        case 'send_channel_message':
          return sendRelay('channel', args)
        case 'close_channel_relay':
          closeRelay('channel', args.relayId)
          return Promise.resolve()
        case 'open_media_relay':
          return openRelay('media', args.relayId)
        case 'read_media_relay_batch':
          return readRelay('media', args.relayId, args.afterCursor, true)
        case 'send_media_message':
          return sendRelay('media', args)
        case 'close_media_relay':
          closeRelay('media', args.relayId)
          return Promise.resolve()
        case 'open_userevents_relay': {
          const params = new URLSearchParams()
          if (args.workspaceIds?.length)
            params.set('workspace_ids', args.workspaceIds.join(','))
          if (args.layoutSync)
            params.set('layout_sync', args.layoutSync)
          if (args.clientId)
            params.set('client_id', args.clientId)
          const qs = params.toString()
          return openRelay('userEvents', args.relayId, qs
            ? `?${qs}`
            : '')
        }
        case 'read_userevents_relay':
          return readRelay('userEvents', args.relayId, args.afterCursor)
        case 'close_userevents_relay':
          closeRelay('userEvents', args.relayId)
          return Promise.resolve()
        default:
          return null
      }
    }

    // Tauri v2 routes all APIs through __TAURI_INTERNALS__. The callback and
    // window metadata are required before app.tsx registers native listeners
    // and restores window geometry; mocking only the legacy
    // __TAURI_INVOKE__ hook leaves the app on the launcher screen.
    const callbacks = new Map<number, (payload: any) => unknown>()
    const eventListeners = new Map<string, Set<number>>()
    let nextCallbackId = 1
    const unregisterCallback = (id: number) => callbacks.delete(id)
    const unregisterListener = (event: string, id: number) => {
      eventListeners.get(event)?.delete(id)
      unregisterCallback(id)
    }
    const emitEvent = (event: string, payload: unknown) => {
      for (const id of eventListeners.get(event) ?? [])
        callbacks.get(id)?.({ event, id, payload })
    }

    win.__TAURI_INTERNALS__ = {
      callbacks,
      metadata: {
        currentWindow: { label: 'main' },
        currentWebview: { label: 'main', windowLabel: 'main' },
      },
      transformCallback: (callback: (payload: any) => unknown) => {
        const id = nextCallbackId++
        callbacks.set(id, callback)
        return id
      },
      unregisterCallback,
      runCallback: (id: number, payload: any) => callbacks.get(id)?.(payload),
      emitEvent,
      invoke: (cmd: string, args: any = {}, options?: any) => {
        if (cmd === 'plugin:event|listen') {
          const listeners = eventListeners.get(args.event) ?? new Set<number>()
          listeners.add(args.handler)
          eventListeners.set(args.event, listeners)
          return Promise.resolve(args.handler)
        }
        if (cmd === 'plugin:event|unlisten') {
          unregisterListener(args.event, args.eventId)
          return Promise.resolve()
        }
        if (cmd === 'plugin:event|emit') {
          emitEvent(args.event, args.payload)
          return Promise.resolve()
        }
        if (cmd === 'plugin:window|is_fullscreen' || cmd === 'plugin:window|is_maximized')
          return Promise.resolve(false)
        if (cmd.startsWith('plugin:window|'))
          return Promise.resolve()
        if (!delegateSharedCommands) {
          const shared = handleSharedCommand(cmd, args, options)
          if (shared !== null)
            return shared
        }
        if (typeof win.__TAURI_INVOKE__ === 'function')
          return win.__TAURI_INVOKE__(cmd, args, options)
        return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
      },
    }
    win.__TAURI_EVENT_PLUGIN_INTERNALS__ = { unregisterListener }
  }, {
    encoderBinding,
    relayEncoderBinding,
    delegateSharedCommands,
    sessionBinding: options.sessionBinding ?? '',
    endpoints: {
      channel: { route: WS_CHANNEL_ROUTE, subprotocol: WS_SUBPROTOCOL_CHANNEL_RELAY },
      media: { route: WS_CHANNEL_MEDIA_ROUTE, subprotocol: WS_SUBPROTOCOL_CHANNEL_MEDIA_RELAY },
      userEvents: { route: WS_USER_EVENTS_ROUTE, subprotocol: WS_SUBPROTOCOL_USER_EVENTS_RELAY },
    },
  })
}
