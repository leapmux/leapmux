/**
 * Node.js E2EE channel transport for e2e tests.
 *
 * Provides a FetchChannelTransport that uses raw fetch() + JSON for RPC,
 * allowing the shared ChannelManager to work in Node.js/Bun test environments.
 * Authentication uses session cookies (Cookie header) instead of Bearer tokens.
 */

import type { EncryptionMode } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import type { ChannelSocket, ChannelTransport, WorkerKeyBundle } from '../../../src/lib/channel'
import type { ChannelRelayClass } from '../../../src/lib/channelPool'
import { Buffer } from 'node:buffer'
import { create, fromJson, toJsonString } from '@bufbuild/protobuf'
import { WS_CHANNEL_MEDIA_ROUTE, WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { ChannelClass, GetWorkerHandshakeParamsResponseSchema, OpenChannelRequestSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { hydrateStorageAccount, setStorageAccount, storageAccountFor } from '../../../src/lib/browserStorage'
import { ChannelManager, KeyPinStore } from '../../../src/lib/channel'
import { createInProcessSessionHost } from '../../../src/lib/channelSessionInProcess'
import { isIndexedDbAvailable } from '../../../src/lib/idb'
import { authedHeaders, fetchHub, hubTransportUrl } from './hubTransport'

// ---- Base64 helper for the bytes of a JSON response ----

function base64ToBytes(b64: string): Uint8Array {
  return new Uint8Array(Buffer.from(b64, 'base64'))
}

// ---- Fetch-based channel transport for Node.js ----

const HTTP_TO_WS_RE = /^http/

/** Exported for its test. */
export class FetchChannelTransport implements ChannelTransport {
  constructor(private hubUrl: string, private cookie: string) {}

  async getWorkerHandshakeParams(workerId: string): Promise<{ keys: WorkerKeyBundle, encryptionMode: EncryptionMode }> {
    const resp = await fetchHub(`${this.hubUrl}/leapmux.v1.ChannelService/GetWorkerHandshakeParams`, {
      method: 'POST',
      headers: authedHeaders(this.cookie),
      body: JSON.stringify({ workerId }),
    })
    if (!resp.ok) {
      const body = await resp.text().catch(() => '')
      throw new Error(`GetWorkerHandshakeParams failed: ${resp.status} ${body}`)
    }
    // Decode through the schema, so the nested keys and an omitted empty key
    // read exactly as the browser's Connect client reads them.
    const params = fromJson(GetWorkerHandshakeParamsResponseSchema, await resp.json())
    return {
      keys: {
        p521PublicKey: params.keys?.p521 ?? new Uint8Array(),
        mlkemPublicKey: params.keys?.mlkem ?? new Uint8Array(),
        slhdsaPublicKey: params.keys?.slhdsa ?? new Uint8Array(),
      },
      encryptionMode: params.encryptionMode,
    }
  }

  async openChannel(workerId: string, handshakePayload: Uint8Array, channelClass: ChannelRelayClass): Promise<{ channelId: string, handshakePayload: Uint8Array, userId: string, maxMessageSize: number }> {
    const resp = await fetchHub(`${this.hubUrl}/leapmux.v1.ChannelService/OpenChannel`, {
      method: 'POST',
      headers: authedHeaders(this.cookie),
      body: toJsonString(OpenChannelRequestSchema, create(OpenChannelRequestSchema, { workerId, handshakePayload, channelClass })),
    })
    if (!resp.ok) {
      const body = await resp.text().catch(() => '')
      throw new Error(`OpenChannel failed: ${resp.status} ${body}`)
    }
    // Protobuf JSON may encode uint64 as a string; Number() matches BrowserChannelTransport.
    const data = await resp.json() as { channelId: string, handshakePayload: string, userId?: string, maxMessageSize?: number | string }
    return {
      channelId: data.channelId,
      handshakePayload: base64ToBytes(data.handshakePayload),
      userId: data.userId ?? '',
      maxMessageSize: Number(data.maxMessageSize),
    }
  }

  async closeChannel(channelId: string): Promise<void> {
    await fetchHub(`${this.hubUrl}/leapmux.v1.ChannelService/CloseChannel`, {
      method: 'POST',
      headers: authedHeaders(this.cookie),
      body: JSON.stringify({ channelId }),
    })
  }

  createWebSocket(channelClass: ChannelRelayClass): ChannelSocket {
    const route = channelClass === ChannelClass.MEDIA ? WS_CHANNEL_MEDIA_ROUTE : WS_CHANNEL_ROUTE
    const wsUrl = `${this.hubUrl.replace(HTTP_TO_WS_RE, 'ws')}${route}`
    // Bun/Node.js WebSocket doesn't send cookies automatically like browsers do.
    // Pass the session cookie via the headers option so the server can authenticate.
    const transportUrl = hubTransportUrl(wsUrl)
    const ws = new WebSocket(transportUrl, {
      headers: { Cookie: this.cookie },
    } as any)
    ws.binaryType = 'arraybuffer'
    return ws
  }
}

/**
 * Create a ChannelManager with a fetch-based transport for e2e tests.
 *
 * `readUserId` reads the user of `cookie` from the hub. The caller supplies it, because the
 * hub calls live in `./api`, which imports this module.
 */
export async function createTestChannelManager(hubUrl: string, cookie: string, readUserId: () => Promise<string>): Promise<ChannelManager> {
  const userId = await readUserId()
  // The Node test process needs IndexedDB to run the same strict pin
  // transactions as the browser.
  if (!isIndexedDbAvailable()) {
    const { IDBFactory, IDBKeyRange } = await import('fake-indexeddb')
    if (!isIndexedDbAvailable()) {
      Object.assign(globalThis, {
        indexedDB: new IDBFactory(),
        IDBKeyRange,
      })
    }
  }
  // This harness drives the app's own channel + key-pin code in NODE, where no
  // AuthProvider ever runs. Every `leapmux:` key is scoped to an account and an
  // access with none set throws, so the harness makes the same statement the
  // app's auth context makes: these calls are this user's. The account is the
  // (hub, user) pair, exactly as `AuthContext.setUser` composes it.
  //
  // HYDRATE FIRST, exactly as `AuthContext` does. The synchronous tier reads an
  // in-memory mirror of an IndexedDB-backed store, and `setStorageAccount`
  // refuses an account it was not run for. Node has no IndexedDB, so this
  // resolves immediately with an empty mirror -- which is the right answer here:
  // the harness starts from nothing and pins whatever the worker serves.
  const account = storageAccountFor(new URL(hubUrl).origin, userId)
  await hydrateStorageAccount(account)
  setStorageAccount(account)
  // Use a longer RPC timeout for e2e tests since OpenAgent spawns a subprocess
  // that can take up to 30s to start, and the E2EE round-trip adds overhead.
  //
  // expectedUserId mirrors what the app wires from its auth context: without it
  // the manager's identity cross-check (open-time reject + pooled identity-drift
  // eviction) short-circuits to "no expectation" and the whole feature runs
  // unexercised in e2e.
  const identity = {
    userId,
    storageAccount: account,
    generation: 1,
    signal: new AbortController().signal,
  }
  return new ChannelManager(new FetchChannelTransport(hubUrl, cookie), {
    // Node has no Worker, so the channel sessions run in process, behind a
    // MessageChannel pair. closeAll shuts the host down, which closes its ports.
    spawnSessionWorker: createInProcessSessionHost().spawn,
    // OpenAgent can spend 30 seconds starting a subprocess before replying.
    rpcTimeoutFn: () => 60_000,
    workerTrustScope: () => identity,
    keyPins: new KeyPinStore({
      confirmKeyPin: async () => 'reject',
    }),
  })
}
