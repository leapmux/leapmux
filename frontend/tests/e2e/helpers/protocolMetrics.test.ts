import type { MessageInitShape } from '@bufbuild/protobuf'
import { Buffer } from 'node:buffer'
import { create, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { WS_CHANNEL_ROUTE, WS_USER_EVENTS_ROUTE } from '../../../src/generated/contracts/wire'
import { ListAgentMessagesRequestSchema, ListAgentMessagesResponseSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { InnerMessageSchema, InnerRpcResponseSchema, InnerStreamMessageSchema } from '../../../src/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { ResolveCheckoutRootsRequestSchema } from '../../../src/generated/proto/leapmux/v1/git_pb'
import { NodeKind } from '../../../src/generated/proto/leapmux/v1/layout_pb'
import { WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { WatchEventsRequestSchema, WatchEventsResponseSchema, WatchRejectionReason } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { frameBytes } from '../../../src/lib/channelFraming'
import { protocolActionStatistics, protocolCounters } from './protocolMetrics'

function encode(kind: NonNullable<MessageInitShape<typeof InnerMessageSchema>['kind']>) {
  return toBinary(InnerMessageSchema, create(InnerMessageSchema, { kind }))
}

describe('protocolCounters', () => {
  it('compares a location-only patch on the matching graph without disclosing identifiers', async () => {
    const { zstdCompressSync } = await import('node:zlib')
    const previous = globalThis.window
    vi.stubGlobal('window', {
      compressProtocolRecords: async (data: number[]) => Array.from(zstdCompressSync(Uint8Array.from(data))),
    })
    try {
      const { frame, summary, decoded, matchesRanks } = protocolCounters()
      const start = 2n ** 60n
      for (const [index, code] of ['A', 'B', 'C', 'D'].entries()) {
        const payload = create(WatchUserEventSchema, { event: { case: 'delta', value: { layoutSync: {
          userId: 'owner',
          rev: start + BigInt(index),
          baseId: index ? ['', 'A', 'B', 'X'][index]!.repeat(48) : '',
          snapshotId: code.repeat(48),
          body: { case: 'records', value: index === 1
            ? {}
            : {
                groups: index
                  ? []
                  : [{
                      workspaceId: 'workspace',
                      tileId: 'leaf',
                      workerId: 'private-worker',
                      sharedPrefixLengths: [0, 2],
                      tabs: [
                        { tab: { tabId: 'first-tab', tabType: TabType.FILE }, position: 'abc' },
                        { tab: { tabId: 'second-tab', tabType: TabType.FILE }, position: 'd' },
                      ],
                    }],
                nodes: index ? [] : [{ nodeId: 'leaf', workspaceId: 'workspace', kind: NodeKind.LEAF }],
                workspaces: [{ workspaceId: 'workspace', rootNodeId: 'leaf', locationsArranged: true, locationRanks: index ? [1, 2].map(n => ({ workerId: 'private-worker', locationId: new Uint8Array(32).fill(n) })) : [] }],
              } },
        } } } })
        frame(WS_USER_EVENTS_ROUTE, 'received', frameBytes(toBinary(WatchUserEventSchema, payload)))
        await decoded()
        const rev = String(start + BigInt(index))
        const first = ['first-tab', 'abc', 'leaf']
        const second = ['second-tab', 'abd', 'leaf']
        expect(matchesRanks('workspace', rev, [second, first])).toBe(index !== 3)
        expect(matchesRanks('workspace', rev, [first, ['second-tab', 'd', 'leaf']])).toBe(false)
        expect(matchesRanks('workspace', rev, [first, ['second-tab', 'abd', 'other']])).toBe(false)
        expect(matchesRanks('workspace', rev, [first, first])).toBe(false)
        expect(matchesRanks('workspace', rev, [first])).toBe(false)
        expect(matchesRanks('workspace', String(start - 1n), [first, second])).toBe(false)
      }
      expect(summary.layouts).toMatchObject([
        { rev: String(start), locations: 0, encodingsMatch: true },
        { rev: String(start + 1n), raw: 0, tabs: 0, patch: 1, encodingsMatch: null },
        { rev: String(start + 2n), workspaces: 1, locations: 2, tabs: 0, patch: 1, encodingsMatch: true },
        { rev: String(start + 3n), locations: 2, encodingsMatch: null },
      ])
      const report = JSON.stringify(summary)
      expect(report).not.toContain('private-worker')
      expect(report).not.toContain('first-tab')
      expect(report).not.toContain('abd')
      for (const byte of [1, 2]) {
        const id = new Uint8Array(32).fill(byte)
        expect(report).not.toContain(JSON.stringify(id))
        expect(report).not.toContain(JSON.stringify([...id]))
        expect(report).not.toContain(Buffer.from(id).toString('base64'))
        expect(report).not.toContain(Buffer.from(id).toString('hex'))
      }
    }
    finally {
      vi.unstubAllGlobals()
      expect(globalThis.window).toBe(previous)
    }
  })

  it('ignores unrelated sockets and counts framed bytes in each direction', () => {
    const { summary, frame } = protocolCounters()
    frame('/other', 'received', new Uint8Array(4))
    expect(summary.sockets).toEqual({})
    frame(WS_CHANNEL_ROUTE, 'sent', new Uint8Array(0))
    frame(WS_CHANNEL_ROUTE, 'received', new Uint8Array(9))
    expect(summary.sockets).toEqual({
      [`sent ${WS_CHANNEL_ROUTE}`]: { count: 1, bytes: 0 },
      [`received ${WS_CHANNEL_ROUTE}`]: { count: 1, bytes: 9 },
    })
  })

  it('separates identical request numbers and drops late replies after disconnect and navigation', () => {
    const { session, summary } = protocolCounters()
    const payloadMarker = 'unreportable-payload-7f3a2d'
    for (const channelId of ['channel-first', 'channel-second']) {
      const method = channelId === 'channel-first' ? 'ReadFile' : 'GetGitInfo'
      const plaintext = encode({ case: 'request', value: { method: `/service/${method}`, payload: new TextEncoder().encode(payloadMarker) } })
      session({ type: 'send', channelId, correlationId: 1, plaintext, startsRequest: true })
      structuredClone(plaintext, { transfer: [plaintext.buffer] })
      expect(plaintext.byteLength).toBe(0)
    }
    const reply = { type: 'deliver', correlationId: 1, delivery: { case: 'response', value: create(InnerRpcResponseSchema) } } as const
    session({ ...reply, channelId: 'channel-second' })
    session({ type: 'close', channelId: 'channel-second' })
    session({ ...reply, channelId: 'channel-second' })
    session({ ...reply, channelId: 'channel-first' })
    expect(summary.responses).toEqual({ GetGitInfo: 1, ReadFile: 1 })
    const report = JSON.stringify(summary)
    expect(report).not.toMatch(/channel-first|channel-second|service/u)
    expect(report).not.toContain(payloadMarker)
    const next = protocolCounters()
    next.session({ ...reply, channelId: 'channel-first' })
    expect(next.summary.responses).toEqual({})
  })
})

describe('protocol request lifetimes', () => {
  it('counts only active checkout requests when computing peak concurrency', () => {
    const { session, summary } = protocolCounters()
    const payload = toBinary(ResolveCheckoutRootsRequestSchema, create(ResolveCheckoutRootsRequestSchema, { workingDirs: ['/fixture'] }))
    const plaintext = encode({ case: 'request', value: { method: '/service/ResolveCheckoutRoots', payload } })
    const start = (channelId: string, correlationId: number) =>
      session({ type: 'send', channelId, correlationId, plaintext, startsRequest: true })
    const respond = (channelId: string, correlationId: number) =>
      session({ type: 'deliver', channelId, correlationId, delivery: { case: 'response', value: create(InnerRpcResponseSchema) } })

    start('first', 1)
    session({ type: 'release', channelId: 'first', correlationId: 1 })
    respond('first', 1)
    start('first', 1)
    session({
      type: 'sessionEnded',
      channelId: 'first',
      error: { source: 'transport', message: 'Disconnected', code: 0, fatal: false, disconnected: true },
    })
    start('second', 1)
    session({ type: 'close', channelId: 'second' })
    start('third', 1)
    session({ type: 'shutdown' })
    start('fourth', 1)
    respond('fourth', 1)
    start('fourth', 2)
    expect(summary.peakCheckoutRequests).toBe(1)
    expect(summary.checkoutPaths).toBe(6)

    start('fifth', 2)
    expect(summary.peakCheckoutRequests).toBe(2)
    expect(summary.responses).toEqual({ ResolveCheckoutRoots: 1 })
  })

  it.each(['pending', 'lookup failed'] as const)('counts old replay rows while replacement is %s', (replacement) => {
    const { session, summary } = protocolCounters()
    const oldAgent = { agentId: 'agent', replayId: 1n }
    const newAgent = { agentId: 'agent', replayId: 2n }
    function watch(updateId: bigint, agent: typeof oldAgent) {
      const payload = toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, { updateId, agents: [agent] }))
      const plaintext = encode(updateId === 1n
        ? { case: 'request', value: { method: '/service/WatchEvents', payload } }
        : { case: 'streamRequest', value: { action: { case: 'payload', value: payload } } })
      session({ type: 'send', channelId: 'channel', correlationId: 1, plaintext, startsRequest: updateId === 1n })
    }
    function deliver(event: NonNullable<MessageInitShape<typeof WatchEventsResponseSchema>['event']>) {
      const payload = toBinary(WatchEventsResponseSchema, create(WatchEventsResponseSchema, { event }))
      session({
        type: 'deliver',
        channelId: 'channel',
        correlationId: 1,
        delivery: { case: 'stream', value: create(InnerStreamMessageSchema, { payload }) },
      })
    }
    function replay(origin: typeof oldAgent, initial: boolean) {
      const message = { id: 'same-row' }
      deliver({
        case: 'agentEvent',
        value: {
          agentId: origin.agentId,
          replay: origin,
          event: initial
            ? { case: 'initialPage', value: { messages: [message] } }
            : { case: 'agentMessage', value: message },
        },
      })
    }

    watch(1n, oldAgent)
    deliver({ case: 'updateAck', value: { updateId: 1n, agentStates: [oldAgent] } })
    replay(oldAgent, true)
    watch(2n, newAgent)
    if (replacement === 'lookup failed') {
      deliver({
        case: 'updateAck',
        value: {
          updateId: 2n,
          rejectedAgents: [{ entityId: newAgent.agentId, reason: WatchRejectionReason.LOOKUP_FAILED }],
          agentStates: [oldAgent],
        },
      })
    }
    replay(oldAgent, false)
    expect(summary.duplicateRows).toBe(1)
    expect(summary.replays).toEqual([1])

    watch(3n, newAgent)
    deliver({ case: 'updateAck', value: { updateId: 3n, agentStates: [newAgent] } })
    deliver({ case: 'updateAck', value: { updateId: 2n, agentStates: [oldAgent] } })
    replay(oldAgent, false)
    replay(newAgent, false)
    expect(summary.duplicateRows).toBe(1)
    expect(summary.replays).toEqual([1, 1])
  })

  it('compares page and replay rows only within the same channel, agent, and replay lifetime', () => {
    const { session, summary } = protocolCounters()
    const row = { id: 'same-row' }
    function startWatch(channelId: string, correlationId: number, agents: { agentId: string, replayId: bigint }[]) {
      const payload = toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, { agents }))
      session({
        type: 'send',
        channelId,
        correlationId,
        plaintext: encode({ case: 'request', value: { method: '/service/WatchEvents', payload } }),
        startsRequest: true,
      })
    }
    function replay(channelId: string, correlationId: number, agentId: string, replayId: bigint, initial: boolean) {
      const payload = toBinary(WatchEventsResponseSchema, create(WatchEventsResponseSchema, {
        event: {
          case: 'agentEvent',
          value: {
            agentId,
            replay: { agentId, replayId },
            event: initial
              ? { case: 'initialPage', value: { messages: [row] } }
              : { case: 'agentMessage', value: row },
          },
        },
      }))
      session({ type: 'deliver', channelId, correlationId, delivery: { case: 'stream', value: create(InnerStreamMessageSchema, { payload }) } })
    }
    function readHistory(channelId: string, agentId: string) {
      const payload = toBinary(ListAgentMessagesRequestSchema, create(ListAgentMessagesRequestSchema, { agentId }))
      session({
        type: 'send',
        channelId,
        correlationId: 2,
        plaintext: encode({ case: 'request', value: { method: '/service/ListAgentMessages', payload } }),
        startsRequest: true,
      })
      const value = toBinary(ListAgentMessagesResponseSchema, create(ListAgentMessagesResponseSchema, { messages: [row] }))
      session({
        type: 'deliver',
        channelId,
        correlationId: 2,
        delivery: { case: 'response', value: create(InnerRpcResponseSchema, { result: { case: 'payload', value } }) },
      })
      session({ type: 'release', channelId, correlationId: 2 })
    }
    const agents = [{ agentId: 'agent-a', replayId: 1n }, { agentId: 'agent-b', replayId: 1n }]
    startWatch('first', 1, agents)
    startWatch('second', 1, [agents[0]!])
    replay('first', 1, 'agent-a', 1n, true)
    replay('second', 1, 'agent-a', 1n, false)
    replay('first', 1, 'agent-b', 1n, false)
    expect(summary.duplicateRows).toBe(0)

    readHistory('second', 'agent-a')
    expect(summary.duplicateRows).toBe(1)
    replay('first', 1, 'agent-a', 1n, false)
    expect(summary.duplicateRows).toBe(2)

    session({ type: 'release', channelId: 'first', correlationId: 1 })
    startWatch('first', 1, [{ agentId: 'agent-a', replayId: 2n }])
    replay('first', 1, 'agent-a', 2n, false)
    expect(summary.duplicateRows).toBe(2)
    expect(summary.pageRows).toBe(2)
    expect(summary.replays).toEqual([1, 1, 1, 1])
  })
})

describe('protocolActionStatistics', () => {
  it('reports an independent sample count and percentiles for each input phase', () => {
    expect(protocolActionStatistics({
      inputQueueMs: [32, 1, 12, 3, 6],
      inputDispatchMs: [],
      inputToFrameMs: [53, 20, 39, 21, 32],
    })).toEqual({
      inputQueueMs: { count: 5, p50: 6, p95: 32 },
      inputDispatchMs: { count: 0, p50: null, p95: null },
      inputToFrameMs: { count: 5, p50: 32, p95: 53 },
    })
  })
})
