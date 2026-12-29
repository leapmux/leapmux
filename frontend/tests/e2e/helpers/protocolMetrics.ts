import type { Page, TestInfo } from '@playwright/test'
import type { SessionCommand, SessionEvent } from '../../../src/lib/channelSessionProtocol'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { WS_CHANNEL_ROUTE, WS_PARAM_LAYOUT_SYNC, WS_USER_EVENTS_ROUTE } from '../../../src/generated/contracts/wire'
import { ListAgentMessagesResponseSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { InnerMessageSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { ResolveCheckoutRootsRequestSchema, ResolveCheckoutRootsResponseSchema } from '../../../src/generated/proto/leapmux/v1/git_pb'
import { NodeKind } from '../../../src/generated/proto/leapmux/v1/layout_pb'
import { LayoutRecordsSchema, LayoutSyncSchema, WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { WatchEventsRequestSchema, WatchEventsResponseSchema } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { WorkerPrivateEventSchema } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { unframeBytes } from '../../../src/lib/channelFraming'
import { applyLayoutRecords, decodeLayoutRecords } from '../../../src/lib/layout/layoutSync'
import { after } from '../../../src/lib/lexorank'

interface Traffic { count: number, bytes: number }

function emptySummary() {
  return {
    setup: [] as { method: string, startMs: number, durationMs: number, responseBytes: number }[],
    layoutRevision: 0,
    resumeRequests: [] as boolean[],
    sockets: {} as Record<string, Traffic>,
    requests: {} as Record<string, number>,
    responses: {} as Record<string, number>,
    layouts: [] as { bytes: number, tabs: number, raw: number, compressed: number, patch: number, decodeMs: number, matched: number }[],
    watches: [] as number[],
    replays: [] as number[],
    checkoutPaths: 0,
    checkoutResults: 0,
    peakCheckoutRequests: 0,
    completions: 0,
    barriers: 0,
    payloads: 0,
    workerResumes: 0,
    workerCheckpoints: 0,
    firstPayloadMs: 0,
    pageRows: 0,
    initialPages: 0,
    matchingRows: 0,
    duplicateRows: 0,
    chipMs: 0,
    contentMs: 0,
    metadataMs: 0,
    longTasksMs: [] as number[],
    inputDispatchMs: [] as number[],
    inputToFrameMs: [] as number[],
  }
}

// Keep all decoding in the isolated document. Only counters leave the browser.
export function protocolCounters(expectedIds: string[] = []) {
  const summary = emptySummary()
  const channels = new Map<string, Map<number, { method: string, replays: Map<string, number> }>>()
  let layouts = Promise.resolve()
  const history = new Set<string>()
  const replayed = new Set<string>()

  function frame(path: string, direction: 'sent' | 'received', data: Uint8Array) {
    if (path !== WS_CHANNEL_ROUTE && path !== WS_USER_EVENTS_ROUTE)
      return
    const counter = summary.sockets[`${direction} ${path}`] ??= { count: 0, bytes: 0 }
    counter.count++
    counter.bytes += data.byteLength
    if (path !== WS_USER_EVENTS_ROUTE || direction !== 'received')
      return
    const message = unframeBytes(data)
    if (!message.ok)
      return
    const { event } = fromBinary(WatchUserEventSchema, message.payload)
    if (event.case !== 'bootstrap' && event.case !== 'delta')
      return
    const sync = event.value.layoutSync
    if (!sync)
      return
    const bytes = data.byteLength
    layouts = layouts.then(async () => {
      const start = performance.now()
      const records = await decodeLayoutRecords(sync)
      const decodeMs = performance.now() - start
      const rows = records.groups.flatMap(group => group.tabs)
      const raw = toBinary(LayoutRecordsSchema, records)
      const compressed = sync.body.case === 'gzipRecords' ? sync.body.value.length : 0
      if (!sync.baseId && expectedIds.length && rows.length) {
        const plain = applyLayoutRecords(sync, records, sync.userId)
        if (!compressed) {
          const zipped = new Blob([raw.slice()]).stream().pipeThrough(new CompressionStream('gzip'))
          const value = new Uint8Array(await new Response(zipped).arrayBuffer())
          const unpacked = await decodeLayoutRecords({ ...sync, body: { case: 'gzipRecords', value } })
          const copy = applyLayoutRecords(sync, unpacked, sync.userId)
          if (JSON.stringify(Object.keys(plain.state.tabs)) !== JSON.stringify(Object.keys(copy.state.tabs)))
            throw new Error('Compressed tab order differs')
        }
      }
      summary.layoutRevision = Number(sync.rev)
      summary.layouts.push({
        bytes,
        tabs: rows.length,
        raw: raw.length,
        compressed,
        patch: Number(Boolean(sync.baseId)),
        decodeMs,
        matched: rows.filter((row, i) => row.tab?.tabId === expectedIds[i]).length,
      })
    })
  }

  function watch(payload: Uint8Array) {
    summary.watches.push(fromBinary(WatchEventsRequestSchema, payload).agents.length)
  }

  function session(message: SessionCommand | SessionEvent) {
    if (message.type === 'shutdown') {
      channels.clear()
      return
    }
    if (message.type === 'close' || message.type === 'sessionEnded') {
      channels.delete(message.channelId)
      return
    }
    if (message.type !== 'send' && message.type !== 'release' && message.type !== 'deliver')
      return
    const { channelId, correlationId } = message
    const requests = channels.get(channelId)
    if (message.type === 'release') {
      requests?.delete(correlationId)
      return
    }
    const kind = message.type === 'deliver'
      ? message.delivery
      : fromBinary(InnerMessageSchema, message.plaintext).kind
    if (kind.case === 'request') {
      const method = kind.value.method.split('/').at(-1)!
      const active = requests ?? new Map()
      channels.set(channelId, active)
      active.set(correlationId, { method, replays: new Map() })
      summary.requests[method] = (summary.requests[method] ?? 0) + 1
      if (method === 'ResolveCheckoutRoots') {
        summary.checkoutPaths += fromBinary(ResolveCheckoutRootsRequestSchema, kind.value.payload).workingDirs.length
        summary.peakCheckoutRequests = Math.max(summary.peakCheckoutRequests, summary.requests[method] - (summary.responses[method] ?? 0))
      }
      if (method === 'WatchEvents')
        watch(kind.value.payload)
      return
    }
    const request = requests?.get(correlationId)
    if (!request)
      return
    const { method, replays } = request
    if (kind.case === 'streamRequest') {
      if (method === 'WatchEvents' && kind.value.action.case === 'payload')
        watch(kind.value.action.value)
      return
    }
    if (kind.case !== 'response' && kind.case !== 'stream')
      return
    summary.responses[method] = (summary.responses[method] ?? 0) + 1
    if (kind.case === 'response') {
      if (method === 'ResolveCheckoutRoots' && kind.value.result.case === 'payload')
        summary.checkoutResults += fromBinary(ResolveCheckoutRootsResponseSchema, kind.value.result.value).results.length
      if (method === 'ListAgentMessages' && kind.value.result.case === 'payload') {
        for (const row of fromBinary(ListAgentMessagesResponseSchema, kind.value.result.value).messages) {
          history.add(row.id)
          summary.pageRows++
          if (replayed.has(row.id))
            summary.duplicateRows++
        }
      }
      return
    }
    if (method === 'WatchWorkerPrivateEvents') {
      const { payload } = fromBinary(WorkerPrivateEventSchema, kind.value.payload)
      if (payload.case === 'stateBatch') {
        if (payload.value.baseCheckpointId)
          summary.workerResumes++
        for (const { update } of payload.value.updates) {
          if (update.case === 'tabPayloadRegistered') {
            summary.firstPayloadMs ||= performance.now()
            summary.payloads++
          }
        }
      }
      if (payload.case === 'stateUpdate') {
        if (payload.value.update.case === 'tabPayloadRegistered')
          summary.payloads++
        if (payload.value.update.case === 'bootstrapComplete') {
          if (payload.value.update.value.checkpointId)
            summary.workerCheckpoints++
          summary.barriers++
          summary.metadataMs = performance.now()
        }
      }
    }
    if (method !== 'WatchEvents')
      return
    const { event } = fromBinary(WatchEventsResponseSchema, kind.value.payload)
    if (event.case !== 'agentEvent' || !event.value.replay)
      return
    const { replay, event: item } = event.value
    const key = `${replay.agentId}:${replay.replayId}`
    let index = replays.get(key)
    if (index === undefined) {
      index = summary.replays.push(0) - 1
      replays.set(key, index)
    }
    if (item.case === 'initialPage') {
      summary.initialPages++
      summary.pageRows += item.value.messages.length
      for (const [i, row] of item.value.messages.entries()) {
        if (expectedIds[i] === row.id)
          summary.matchingRows++
        history.add(row.id)
        if (replayed.has(row.id))
          summary.duplicateRows++
      }
    }
    if (item.case === 'agentMessage') {
      summary.replays[index] = summary.replays[index]! + 1
      replayed.add(item.value.id)
      if (history.has(item.value.id))
        summary.duplicateRows++
    }
    if (item.case === 'catchUpComplete')
      summary.completions++
  }
  return { frame, session, summary }
}

// Run after the application measurements. Use the same rank and ID
// distributions as the encoder benchmark without storing any user data.
async function measureLayoutDecode() {
  const results = []
  for (const shape of ['random', 'repeated', 'long']) {
    let previous = ''
    let rank = ''
    const prefixes: number[] = []
    const tabs = window.expectedProtocolRows.map((id, i) => {
      rank = after(rank)
      const position = shape === 'long' ? `${'z'.repeat(128)}${rank}` : rank
      let prefix = 0
      while (prefix < previous.length && previous[prefix] === position[prefix])
        prefix++
      prefixes.push(prefix)
      previous = position
      const tabId = shape === 'repeated' ? String(i).padStart(48, '0') : id
      return { tab: { tabId, tabType: TabType.FILE }, position: position.slice(prefix) }
    })
    const records = create(LayoutRecordsSchema, {
      workspaces: [{ workspaceId: 'ws', rootNodeId: 'leaf' }],
      nodes: [{ nodeId: 'leaf', workspaceId: 'ws', kind: NodeKind.LEAF }],
      groups: [{ workspaceId: 'ws', tileId: 'leaf', workerId: 'worker', tabs, sharedPrefixLengths: prefixes }],
    })
    const raw = toBinary(LayoutRecordsSchema, records)
    const zipped = new Blob([raw.slice()]).stream().pipeThrough(new CompressionStream('gzip'))
    const value = new Uint8Array(await new Response(zipped).arrayBuffer())
    const sync = create(LayoutSyncSchema, { snapshotId: 'A'.repeat(48), userId: 'u', body: { case: 'gzipRecords', value } })
    const start = performance.now()
    const graph = applyLayoutRecords(sync, await decodeLayoutRecords(sync), 'u')
    const decodeMs = performance.now() - start
    results.push({ shape, decodeMs, raw: raw.length, compressed: value.length, tabs: Object.keys(graph.state.tabs).length })
  }
  return results
}

declare global {
  interface Window {
    disconnectProtocol: (channel: boolean) => Promise<void>
    releaseProtocol: () => void
    measureLayoutDecode: typeof measureLayoutDecode
    expectedProtocolRows: string[]
    protocolMeasurements: ReturnType<typeof emptySummary>
    stopProtocolMeasurements: () => void
  }
}

function installObserver() {
  const { frame, session, summary } = protocolCounters(window.expectedProtocolRows)
  const socket = window.WebSocket
  const worker = window.Worker
  const controller = new AbortController()
  const { signal } = controller
  window.protocolMeasurements = summary
  window.measureLayoutDecode = measureLayoutDecode
  const open = new Map<string, WebSocket>()
  // Hold the close notification until the other client has finished its
  // edit. The socket itself is already closed throughout the interval.
  window.disconnectProtocol = (channel) => {
    const ws = open.get(channel ? WS_CHANNEL_ROUTE : WS_USER_EVENTS_ROUTE)
    if (!ws || ws.readyState !== socket.OPEN)
      throw new Error('Expected an open protocol socket')
    return new Promise<void>((resolve) => {
      ws.addEventListener('close', (event) => {
        event.stopImmediatePropagation()
        window.releaseProtocol = () => ws.dispatchEvent(new CloseEvent('close', { code: event.code }))
        resolve()
      }, { capture: true, once: true })
      ws.close()
    })
  }
  window.WebSocket = class extends socket {
    constructor(...args: ConstructorParameters<typeof WebSocket>) {
      super(...args)
      const url = new URL(this.url)
      const path = url.pathname
      if (path === WS_USER_EVENTS_ROUTE)
        summary.resumeRequests.push((url.searchParams.get(WS_PARAM_LAYOUT_SYNC)?.length ?? 0) === 48)
      open.set(path, this)
      this.addEventListener('message', (event) => {
        if (event.data instanceof ArrayBuffer)
          frame(path, 'received', new Uint8Array(event.data))
      }, { signal })
    }

    override send(data: Parameters<WebSocket['send']>[0]) {
      if (!signal.aborted && (data instanceof ArrayBuffer || ArrayBuffer.isView(data)))
        frame(new URL(this.url).pathname, 'sent', data instanceof ArrayBuffer ? new Uint8Array(data) : new Uint8Array(data.buffer, data.byteOffset, data.byteLength))
      super.send(data)
    }
  }
  window.Worker = class extends worker {
    constructor(...args: ConstructorParameters<typeof Worker>) {
      super(...args)
      this.addEventListener('message', (event: MessageEvent<SessionEvent>) => {
        if (event.data?.type === 'deliver' || event.data?.type === 'sessionEnded')
          session(event.data)
      }, { signal })
    }

    override postMessage(message: SessionCommand, options?: Transferable[] | StructuredSerializeOptions) {
      if (message?.type && !signal.aborted)
        session(message)
      if (Array.isArray(options))
        super.postMessage(message, options)
      else
        super.postMessage(message, options)
    }
  }
  const tasks = new PerformanceObserver((list) => {
    for (const entry of list.getEntries())
      summary.longTasksMs.push(entry.duration)
  })
  if (PerformanceObserver.supportedEntryTypes.includes('longtask'))
    tasks.observe({ type: 'longtask' })
  const starts = new WeakMap<Event, number>()
  const input = (event: Event) => {
    const start = performance.now()
    starts.set(event, start)
    requestAnimationFrame(() => summary.inputToFrameMs.push(performance.now() - start))
  }
  for (const type of ['pointerdown', 'keydown']) {
    window.addEventListener(type, input, { capture: true, signal })
    window.addEventListener(type, (event) => {
      const start = starts.get(event)
      if (start !== undefined)
        summary.inputDispatchMs.push(performance.now() - start)
    }, { signal })
  }
  function sample() {
    if (signal.aborted)
      return
    const visible = (selector: string) => [...document.querySelectorAll(selector)].some(el => el.checkVisibility({ visibilityProperty: true }))
    if (!summary.chipMs && visible('[data-testid="tab-chip"]'))
      summary.chipMs = performance.now()
    if (!summary.contentMs && visible('[data-testid="chat-container"], [data-testid="file-viewer-content"]:not(:has([data-testid="file-viewer-loading"]))'))
      summary.contentMs = performance.now()
    if (!summary.contentMs || !summary.chipMs)
      requestAnimationFrame(sample)
  }
  requestAnimationFrame(sample)
  window.stopProtocolMeasurements = () => {
    controller.abort()
    tasks.disconnect()
    window.WebSocket = socket
    window.Worker = worker
  }
}

if (process.env.LEAPMUX_PROTOCOL_OBSERVER === '1')
  installObserver()

export async function observeProtocol(page: Page, expectedIds: string[] = []) {
  const { execFileSync } = await import('node:child_process')
  const content = execFileSync('bun', [
    'build',
    'tests/e2e/helpers/protocolMetrics.ts',
    '--target=browser',
    '--format=iife',
    '--external=node:child_process',
    '--define',
    'process.env.LEAPMUX_PROTOCOL_OBSERVER="1"',
  ], { encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 })
  const script = await page.addInitScript({ content: `window.expectedProtocolRows = ${JSON.stringify(expectedIds)};\n${content}` })
  return { async [Symbol.asyncDispose]() {
    await script.dispose()
    if (!page.isClosed())
      await page.evaluate(() => window.stopProtocolMeasurements?.())
  } }
}

export async function protocolSummary(page: Page, info?: TestInfo, label = 'protocol') {
  const metrics = await page.evaluate(() => {
    const summary = window.protocolMeasurements
    summary.setup = []
    for (const entry of performance.getEntriesByType('resource') as PerformanceResourceTiming[]) {
      const method = new URL(entry.name).pathname.split('/').at(-1)
      if (method === 'GetWorkerHandshakeParams' || method === 'OpenChannel') {
        summary.setup.push({
          method,
          startMs: entry.startTime,
          durationMs: entry.duration,
          responseBytes: entry.encodedBodySize,
        })
      }
    }
    return summary
  })
  if (info)
    await info.attach(label, { body: JSON.stringify(metrics), contentType: 'application/json' })
  return metrics
}
