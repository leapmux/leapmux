import type { Page, TestInfo } from '@playwright/test'
import type { WatchUpdateAck } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import type { SessionCommand, SessionEvent } from '../../../src/lib/channelSessionProtocol'
import type { LayoutBaseline } from '../../../src/lib/layout/layoutSync'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { WS_CHANNEL_ROUTE, WS_PARAM_LAYOUT_SYNC, WS_USER_EVENTS_ROUTE } from '../../../src/generated/contracts/wire'
import { ContentCompression, ListAgentMessagesRequestSchema, ListAgentMessagesResponseSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { InnerMessageSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { ResolveCheckoutRootsRequestSchema, ResolveCheckoutRootsResponseSchema } from '../../../src/generated/proto/leapmux/v1/git_pb'
import { NodeKind } from '../../../src/generated/proto/leapmux/v1/layout_pb'
import { CompressedLayoutRecordsSchema, LayoutRecordsSchema, LayoutSyncSchema, WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { WatchEventsRequestSchema, WatchEventsResponseSchema } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { WorkerPrivateEventSchema } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { unframeBytes } from '../../../src/lib/channelFraming'
import { applyLayoutRecords, decodeLayoutRecords } from '../../../src/lib/layout/layoutSync'
import { after } from '../../../src/lib/lexorank'

interface Traffic { count: number, bytes: number }

interface ReplayRows {
  id: bigint
  index?: number
  page: Set<string>
  stream: Set<string>
}

interface ReplayInterest {
  accepted: Map<string, ReplayRows>
  pending: Map<bigint, Map<string, ReplayRows>>
}

interface ObservedRequest {
  method: string
  replayInterest?: ReplayInterest
  historyReplay?: ReplayRows | undefined
}

interface ProtocolObserverOptions {
  expectedIds?: string[]
  expectedChatAgentId?: string
  content?: { kind: 'file' | 'chat', text: string } | null
  holdPrivateSnapshot?: boolean
}

function emptySummary() {
  return {
    setup: [] as { method: string, startMs: number, durationMs: number, responseBytes: number }[],
    layoutRevision: '0',
    resumeRequests: [] as boolean[],
    sockets: {} as Record<string, Traffic>,
    requests: {} as Record<string, number>,
    responses: {} as Record<string, number>,
    layouts: [] as { rev: string, workspaces: number, locations: number, bytes: number, tabs: number, raw: number, compressed: number, patch: number, decodeMs: number, syncDecodeMs: number, matched: number, encodingsMatch: boolean | null }[],
    watches: [] as number[],
    replays: [] as number[],
    checkoutPaths: 0,
    checkoutResults: 0,
    peakCheckoutRequests: 0,
    completions: 0,
    barriers: 0,
    reconciliations: 0,
    privateSnapshotPauses: 0,
    privateBatches: 0,
    firstPrivateBatchPayloads: 0,
    payloads: 0,
    workerResumes: 0,
    workerCheckpoints: 0,
    pageRows: 0,
    initialPages: 0,
    matchingRows: 0,
    duplicateRows: 0,
    landedRows: 0,
    matchingLandedRows: 0,
    chipMs: 0,
    contentMs: 0,
    metadataMs: 0,
    longTasksMs: [] as number[],
    inputQueueMs: [] as number[],
    inputDispatchMs: [] as number[],
    inputToFrameMs: [] as number[],
  }
}

// The browser decodes the records. Playwright compresses test inputs with
// Node's zstd encoder outside the measured interval.
async function compressRecords(raw: Uint8Array) {
  const data = Uint8Array.from(await window.compressProtocolRecords(Array.from(raw)))
  return { case: 'compressedRecords', value: create(CompressedLayoutRecordsSchema, { compression: ContentCompression.ZSTD, data }) } as const
}

export function protocolCounters(expectedIds: string[] = []) {
  const summary = emptySummary()
  const channels = new Map<string, Map<number, ObservedRequest>>()
  const checkoutRequests = new Set<ObservedRequest>()
  let baseline: LayoutBaseline | undefined
  let layouts = Promise.resolve()

  function forgetRequest(requests: Map<number, ObservedRequest> | undefined, correlationId: number) {
    const request = requests?.get(correlationId)
    if (request)
      checkoutRequests.delete(request)
    requests?.delete(correlationId)
  }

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
      const pending = decodeLayoutRecords(sync)
      const syncDecodeMs = performance.now() - start
      const records = await pending
      const decodeMs = performance.now() - start
      const rows = records.groups.flatMap(group => group.tabs)
      const raw = toBinary(LayoutRecordsSchema, records)
      const compressed = sync.body.case === 'compressedRecords' ? sync.body.value.data.length : 0
      let encodingsMatch: boolean | null = null
      if (!sync.baseId || sync.baseId === baseline?.id) {
        const original = applyLayoutRecords(sync, records, sync.userId, baseline)
        // An unchanged resume has zero bytes. The zstd decoder requires a positive size.
        if (raw.length) {
          const alternate = { ...sync, body: sync.body.case === 'records'
            ? await compressRecords(raw)
            : { case: 'records' as const, value: records } }
          const copy = applyLayoutRecords(alternate, await decodeLayoutRecords(alternate), alternate.userId, baseline)
          const serialize = (value: typeof original) =>
            JSON.stringify(value, (_, field) => typeof field === 'bigint' ? field.toString() : field)
          encodingsMatch = serialize(original) === serialize(copy)
        }
        baseline = original
      }
      else {
        baseline = undefined
      }
      summary.layoutRevision = sync.rev.toString()
      summary.layouts.push({
        rev: sync.rev.toString(),
        workspaces: records.workspaces.length,
        locations: records.workspaces.reduce((sum, row) => sum + row.locationRanks.length, 0),
        bytes,
        tabs: rows.length,
        raw: raw.length,
        compressed,
        patch: Number(Boolean(sync.baseId)),
        decodeMs,
        syncDecodeMs,
        matched: rows.filter((row, i) => row.tab?.tabId === expectedIds[i]).length,
        encodingsMatch,
      })
    })
  }

  function* possibleReplays(interest: ReplayInterest, agentId: string) {
    const accepted = interest.accepted.get(agentId)
    if (accepted)
      yield accepted
    for (const pending of interest.pending.values()) {
      const rows = pending.get(agentId)
      if (rows)
        yield rows
    }
  }

  function findReplay(interest: ReplayInterest, agentId: string, replayId: bigint) {
    for (const rows of possibleReplays(interest, agentId)) {
      if (rows.id === replayId)
        return rows
    }
    return undefined
  }

  function watch(request: ObservedRequest, payload: Uint8Array) {
    const { agents, updateId } = fromBinary(WatchEventsRequestSchema, payload)
    summary.watches.push(agents.length)
    const interest = request.replayInterest ??= { accepted: new Map(), pending: new Map() }
    interest.pending.set(updateId, new Map(agents.map(({ agentId, replayId }) =>
      [agentId, findReplay(interest, agentId, replayId) ?? { id: replayId, page: new Set(), stream: new Set() }],
    )))
  }

  function acknowledgeWatch(interest: ReplayInterest, ack: WatchUpdateAck) {
    if (!interest.pending.has(ack.updateId))
      return
    // A newer request can already be in flight when this ack arrives. Keep
    // its proposed tuples and replace the accepted set with the Worker's set.
    interest.accepted = new Map(ack.agentStates.map(({ agentId, replayId }) =>
      [agentId, findReplay(interest, agentId, replayId) ?? { id: replayId, page: new Set(), stream: new Set() }],
    ))
    for (const updateId of interest.pending.keys()) {
      if (updateId <= ack.updateId)
        interest.pending.delete(updateId)
    }
  }

  function observeRow(id: string, rows: Set<string>, otherRows: Set<string>) {
    rows.add(id)
    if (otherRows.has(id))
      summary.duplicateRows++
  }

  function session(message: SessionCommand | SessionEvent) {
    if (message.type === 'shutdown') {
      channels.clear()
      checkoutRequests.clear()
      return
    }
    if (message.type === 'close' || message.type === 'sessionEnded') {
      for (const request of channels.get(message.channelId)?.values() ?? [])
        checkoutRequests.delete(request)
      channels.delete(message.channelId)
      return
    }
    if (message.type !== 'send' && message.type !== 'release' && message.type !== 'deliver')
      return
    const { channelId, correlationId } = message
    const requests = channels.get(channelId)
    if (message.type === 'release') {
      forgetRequest(requests, correlationId)
      return
    }
    const kind = message.type === 'deliver'
      ? message.delivery
      : fromBinary(InnerMessageSchema, message.plaintext).kind
    if (kind.case === 'request') {
      const method = kind.value.method.split('/').at(-1)!
      const active = requests ?? new Map<number, ObservedRequest>()
      const request: ObservedRequest = { method }
      channels.set(channelId, active)
      forgetRequest(active, correlationId)
      if (method === 'ListAgentMessages') {
        const { agentId } = fromBinary(ListAgentMessagesRequestSchema, kind.value.payload)
        const watched = new Set<ReplayRows>()
        for (const { replayInterest } of active.values()) {
          if (replayInterest) {
            for (const rows of possibleReplays(replayInterest, agentId))
              watched.add(rows)
          }
        }
        // The unary request carries no replay ID. Compare only when its agent
        // has a unique replay on this channel when the history request starts.
        if (watched.size === 1)
          request.historyReplay = watched.values().next().value
      }
      active.set(correlationId, request)
      summary.requests[method] = (summary.requests[method] ?? 0) + 1
      if (method === 'ResolveCheckoutRoots') {
        checkoutRequests.add(request)
        summary.checkoutPaths += fromBinary(ResolveCheckoutRootsRequestSchema, kind.value.payload).workingDirs.length
        summary.peakCheckoutRequests = Math.max(summary.peakCheckoutRequests, checkoutRequests.size)
      }
      if (method === 'WatchEvents')
        watch(request, kind.value.payload)
      return
    }
    const request = requests?.get(correlationId)
    if (!request)
      return
    const { method } = request
    if (kind.case === 'streamRequest') {
      if (method === 'WatchEvents' && kind.value.action.case === 'payload')
        watch(request, kind.value.action.value)
      return
    }
    if (kind.case !== 'response' && kind.case !== 'stream')
      return
    summary.responses[method] = (summary.responses[method] ?? 0) + 1
    if (kind.case === 'response') {
      forgetRequest(requests, correlationId)
      if (method === 'ResolveCheckoutRoots' && kind.value.result.case === 'payload')
        summary.checkoutResults += fromBinary(ResolveCheckoutRootsResponseSchema, kind.value.result.value).results.length
      if (method === 'ListAgentMessages' && kind.value.result.case === 'payload') {
        const { messages } = fromBinary(ListAgentMessagesResponseSchema, kind.value.result.value)
        summary.pageRows += messages.length
        const replay = request.historyReplay
        if (replay) {
          for (const row of messages)
            observeRow(row.id, replay.page, replay.stream)
        }
      }
      return
    }
    if (kind.value.end || kind.value.error)
      forgetRequest(requests, correlationId)
    if (method === 'WatchWorkerPrivateEvents') {
      const { payload } = fromBinary(WorkerPrivateEventSchema, kind.value.payload)
      if (payload.case === 'stateBatch') {
        summary.privateBatches++
        let payloadCount = 0
        for (const { update } of payload.value.updates) {
          if (update.case === 'tabPayloadRegistered')
            payloadCount++
        }
        summary.payloads += payloadCount
        if (payload.value.baseCheckpointId !== undefined) {
          summary.firstPrivateBatchPayloads += payloadCount
          if (payload.value.baseCheckpointId)
            summary.workerResumes++
        }
      }
      if (payload.case === 'stateUpdate') {
        if (payload.value.update.case === 'tabPayloadRegistered')
          summary.payloads++
        if (payload.value.update.case === 'bootstrapComplete') {
          if (payload.value.update.value.checkpointId)
            summary.workerCheckpoints++
          summary.barriers++
        }
      }
    }
    const { replayInterest } = request
    if (!replayInterest)
      return
    const { event } = fromBinary(WatchEventsResponseSchema, kind.value.payload)
    if (event.case === 'updateAck') {
      acknowledgeWatch(replayInterest, event.value)
      return
    }
    if (event.case !== 'agentEvent' || !event.value.replay)
      return
    const { agentId, replay, event: item } = event.value
    const rows = findReplay(replayInterest, replay.agentId, replay.replayId)
    if (!rows)
      return
    const index = rows.index ??= summary.replays.push(0) - 1
    if (item.case === 'initialPage') {
      summary.initialPages++
      summary.pageRows += item.value.messages.length
      for (const [i, row] of item.value.messages.entries()) {
        if (expectedIds[i] === row.id)
          summary.matchingRows++
        if (agentId === replay.agentId)
          observeRow(row.id, rows.page, rows.stream)
      }
    }
    if (item.case === 'agentMessage') {
      summary.replays[index] = summary.replays[index]! + 1
      if (agentId === replay.agentId)
        observeRow(item.value.id, rows.stream, rows.page)
    }
    if (item.case === 'catchUpComplete')
      summary.completions++
  }
  // Compare within the page so the measurements never contain tab IDs or positions.
  function matchesRanks(workspaceId: string, rev: string, expected: string[][]) {
    const state = baseline?.state
    if (!state || state.rev.toString() !== rev || !state.workspaces[workspaceId])
      return false
    const tabs = new Map(Object.values(state.tabs).filter(tab => tab.workspaceId === workspaceId).map(tab => [tab.tabId, tab]))
    return expected.length === tabs.size && expected.every(([id, position, tileId]) => {
      const tab = id && tabs.get(id)
      return !!tab && tab.position === position && tab.tileId === tileId && tabs.delete(id)
    })
  }

  return { frame, session, summary, matchesRanks, decoded: () => layouts }
}

// Run after the application measurements. Use the same rank and ID
// distributions as the encoder benchmark without storing any user data.
async function measureLayoutDecode() {
  const results = []
  for (const shape of ['random', 'repeated', 'long']) {
    let previous = ''
    let rank = ''
    const prefixes: number[] = []
    const tabs = (window.protocolObserverOptions.expectedIds ?? []).map((id, i) => {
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
    const body = await compressRecords(raw)
    const sync = create(LayoutSyncSchema, { snapshotId: 'A'.repeat(48), userId: 'u', body })
    const start = performance.now()
    const graph = applyLayoutRecords(sync, await decodeLayoutRecords(sync), 'u')
    const decodeMs = performance.now() - start
    results.push({ shape, decodeMs, raw: raw.length, compressed: body.value.data.length, tabs: Object.keys(graph.state.tabs).length })
  }
  return results
}

declare global {
  interface Window {
    disconnectProtocol: (channel: boolean) => Promise<void>
    releaseProtocol: () => void
    compressProtocolRecords: (data: number[]) => Promise<number[]>
    measureLayoutDecode: typeof measureLayoutDecode
    protocolObserverOptions: ProtocolObserverOptions
    matchesFirstProtocolResume: (checkpointId: string) => boolean
    releasePrivateSnapshot: () => void
    __leapmuxAfterFirstPrivateBatch?: () => Promise<void> | undefined
    __leapmuxObserveInitialChatWindow?: (agentId: string, messageIds: readonly string[]) => void
    protocolMeasurements: ReturnType<typeof emptySummary>
    matchesProtocolRanks: ReturnType<typeof protocolCounters>['matchesRanks']
    stopProtocolMeasurements: () => void
  }
}

function installObserver() {
  const { expectedIds, expectedChatAgentId, content, holdPrivateSnapshot } = window.protocolObserverOptions
  const { frame, session, summary, matchesRanks } = protocolCounters(expectedIds)
  window.matchesProtocolRanks = matchesRanks
  const socket = window.WebSocket
  const worker = window.Worker
  const controller = new AbortController()
  const { signal } = controller
  window.protocolMeasurements = summary
  window.measureLayoutDecode = measureLayoutDecode
  if (expectedChatAgentId) {
    window.__leapmuxObserveInitialChatWindow = (agentId, messageIds) => {
      if (agentId === expectedChatAgentId) {
        summary.landedRows = messageIds.length
        summary.matchingLandedRows = messageIds.filter((id, index) => id === expectedIds?.[index]).length
      }
    }
  }
  const open = new Map<string, WebSocket>()
  let firstResume: string | null = null
  window.matchesFirstProtocolResume = checkpointId => firstResume === checkpointId
  window.addEventListener('leapmux:worker-private-reconciled', () => {
    summary.reconciliations++
    summary.metadataMs = performance.now()
  }, { signal })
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
      if (path === WS_USER_EVENTS_ROUTE) {
        const resumeId = url.searchParams.get(WS_PARAM_LAYOUT_SYNC)
        if (summary.resumeRequests.length === 0)
          firstResume = resumeId
        summary.resumeRequests.push(resumeId !== null && resumeId !== 'full')
      }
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
  const [navigation] = performance.getEntriesByType('navigation') as PerformanceNavigationTiming[]
  let releaseSnapshot: (() => void) | undefined
  if (holdPrivateSnapshot && navigation?.type !== 'reload') {
    const pause = new Promise<void>((resolve) => {
      releaseSnapshot = resolve
    })
    window.__leapmuxAfterFirstPrivateBatch = () => {
      delete window.__leapmuxAfterFirstPrivateBatch
      summary.privateSnapshotPauses++
      return pause
    }
  }
  window.releasePrivateSnapshot = () => {
    delete window.__leapmuxAfterFirstPrivateBatch
    releaseSnapshot?.()
    releaseSnapshot = undefined
  }
  window.Worker = class extends worker {
    constructor(...args: ConstructorParameters<typeof Worker>) {
      super(...args)
      this.addEventListener('message', (event: MessageEvent<SessionEvent>) => {
        const data = event.data
        if (data?.type === 'sessionEnded' || data?.type === 'deliver')
          session(data)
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
  const input = (event: Event) => {
    const start = performance.now()
    summary.inputQueueMs.push(start - event.timeStamp)
    // Record at the target even if its handler stops propagation. When the
    // event reaches document delegation or window handlers, extend the sample.
    const targets = new Set([event.composedPath()[0] ?? event.target, document, window])
    let dispatchIndex: number | undefined
    const recordDispatch = (dispatched: Event) => {
      if (dispatched !== event)
        return
      dispatchIndex ??= summary.inputDispatchMs.length
      summary.inputDispatchMs[dispatchIndex] = performance.now() - start
    }
    for (const target of targets)
      target?.addEventListener(event.type, recordDispatch, { signal })
    requestAnimationFrame(() => {
      for (const target of targets)
        target?.removeEventListener(event.type, recordDispatch)
      if (!signal.aborted)
        summary.inputToFrameMs.push(performance.now() - event.timeStamp)
    })
  }
  for (const type of ['pointerdown', 'keydown'])
    window.addEventListener(type, input, { capture: true, signal })
  const visible = (el: HTMLElement) => el.checkVisibility({ visibilityProperty: true })
  const includesText = (el: HTMLElement) => visible(el) && (content ? el.textContent.includes(content.text) : el.textContent.trim() !== '')
  function contentVisible() {
    if (content?.kind === 'file') {
      const fileViews = document.querySelectorAll<HTMLElement>('[data-testid="file-viewer-content"] [data-code-view]')
      for (const view of fileViews) {
        if (includesText(view))
          return true
        for (const host of view.querySelectorAll('diffs-container')) {
          if ([...(host.shadowRoot?.querySelectorAll<HTMLElement>('[data-line]') ?? [])].some(includesText))
            return true
        }
      }
      return false
    }
    return [...document.querySelectorAll<HTMLElement>('[data-testid="chat-container"] [data-testid="message-bubble"][data-role="agent"]')].some(includesText)
  }
  function sample() {
    if (signal.aborted)
      return
    if (!summary.chipMs && [...document.querySelectorAll<HTMLElement>('[data-testid="tab-chip"]')].some(visible))
      summary.chipMs = performance.now()
    if (content !== null && !summary.contentMs && contentVisible())
      summary.contentMs = performance.now()
    if (!summary.chipMs || (content !== null && !summary.contentMs))
      requestAnimationFrame(sample)
  }
  requestAnimationFrame(sample)
  window.stopProtocolMeasurements = () => {
    window.releasePrivateSnapshot()
    delete window.__leapmuxObserveInitialChatWindow
    controller.abort()
    tasks.disconnect()
    window.WebSocket = socket
    window.Worker = worker
  }
}

if (process.env.LEAPMUX_PROTOCOL_OBSERVER === '1')
  installObserver()

export async function observeProtocol(page: Page, options: ProtocolObserverOptions = {}) {
  const { execFileSync } = await import('node:child_process')
  const content = execFileSync('bun', [
    'build',
    'tests/e2e/helpers/protocolMetrics.ts',
    '--target=browser',
    '--format=iife',
    '--external=node:child_process',
    '--external=node:zlib',
    '--define',
    'process.env.LEAPMUX_PROTOCOL_OBSERVER="1"',
  ], { encoding: 'utf8', maxBuffer: 4 * 1024 * 1024 })
  const { zstdCompressSync } = await import('node:zlib')
  const encoder = await page.exposeFunction('compressProtocolRecords', (data: number[]) => Array.from(zstdCompressSync(Uint8Array.from(data))))
  const script = await page.addInitScript({ content: `window.protocolObserverOptions = ${JSON.stringify(options)};\n${content}` })
  return { async [Symbol.asyncDispose]() {
    await script.dispose()
    await encoder.dispose()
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

export interface ProtocolActionSamples {
  inputQueueMs: number[]
  inputDispatchMs: number[]
  inputToFrameMs: number[]
}

export async function measureProtocolAction(page: Page, samples: ProtocolActionSamples, run: () => Promise<void>) {
  const counts = await page.evaluate(() => {
    const { inputQueueMs, inputDispatchMs, inputToFrameMs } = window.protocolMeasurements
    return [inputQueueMs.length, inputDispatchMs.length, inputToFrameMs.length] as const
  })
  await run()
  await page.waitForFunction(previous => window.protocolMeasurements.inputToFrameMs.length > previous, counts[2])
  const result = await page.evaluate(([queued, dispatched, framed]) => {
    const { inputQueueMs, inputDispatchMs, inputToFrameMs } = window.protocolMeasurements
    return {
      inputQueueMs: inputQueueMs.slice(queued),
      inputDispatchMs: inputDispatchMs.slice(dispatched),
      inputToFrameMs: inputToFrameMs.slice(framed),
    }
  }, counts)
  samples.inputQueueMs.push(...result.inputQueueMs)
  samples.inputDispatchMs.push(...result.inputDispatchMs)
  samples.inputToFrameMs.push(...result.inputToFrameMs)
}

export function protocolActionStatistics(samples: ProtocolActionSamples) {
  const stats = (values: number[]) => {
    const sorted = values.toSorted((a, b) => a - b)
    const count = sorted.length
    return { count, p50: sorted[Math.ceil(count * 0.50) - 1] ?? null, p95: sorted[Math.ceil(count * 0.95) - 1] ?? null }
  }
  return {
    inputQueueMs: stats(samples.inputQueueMs),
    inputDispatchMs: stats(samples.inputDispatchMs),
    inputToFrameMs: stats(samples.inputToFrameMs),
  }
}
