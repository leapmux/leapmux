import * as protobuf from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { createComputed, createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { toolCallRow } from '~/components/chat/model/row'
import { prepareMessage } from '~/components/chat/rowPreparation'
import { MAX_ARTIFACT_BATCH, MAX_ARTIFACT_BLOCKS, MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES } from '~/generated/contracts/artifacts'
import { AgentChatMessageSchema, AgentProvider, AssembledMessageKind, ContentCompression, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactDiscoveryBatchSchema, ArtifactDiscoveryProgressSchema, ArtifactKind, DiscoverArtifactsRequestSchema, DiscoverArtifactsResponseSchema, DiscoveredArtifactRevisionSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { base64ToUint8Array } from '~/lib/base64'
import { deferred } from '~/test-support/async'
import { createArtifactDiscovery } from './artifactDiscovery'

const { create, toBinary } = protobuf

vi.mock('@bufbuild/protobuf', { spy: true })

vi.mock('~/lib/renderMarkdown', async () => {
  const { renderPlainOrSource } = await import('~/lib/markdownProcessor')
  return {
    requestMarkdownDocument: (text: string, _urgent: () => boolean, options?: { artifactBlocks?: boolean, sourceLines?: boolean }) => renderPlainOrSource(text, options).document,
  }
})

afterEach(() => vi.restoreAllMocks())

function storedMarkdown(id: string, text: string) {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    agentProvider: AgentProvider.CLAUDE_CODE,
    assembledKind: AssembledMessageKind.TEXT,
    completion: MessageCompletion.COMPLETE,
    contentCompression: ContentCompression.NONE,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'assembled_message',
      kind: 'text',
      completion: 'complete',
      text,
    })),
    artifactDiscoveryFingerprint: new Uint8Array(32).fill(19),
  })
}

describe('createArtifactDiscovery', () => {
  it.each([-1, 0, 1])('selects direct or staged discovery at %s byte relative to the inline limit', async (delta) => {
    const limit = MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES
    const encoder = new TextEncoder()
    const batchFor = (size: number) => create(ArtifactDiscoveryBatchSchema, {
      messageId: 'capacity',
      messageSha256: new Uint8Array(32).fill(19),
      blocks: [
        {
          blockLocator: `md:v1:0:0:${size + 11}`,
          kind: ArtifactKind.CSV,
          title: 'CSV table',
          source: encoder.encode('n'.repeat(size)),
        },
      ],
    })
    const inlineSize = (size: number) => toBinary(DiscoverArtifactsRequestSchema, create(DiscoverArtifactsRequestSchema, {
      input: {
        case: 'batch',
        value: batchFor(size),
      },
    })).length
    const sample = limit - 512
    const size = sample + limit + delta - inlineSize(sample)
    expect(inlineSize(size)).toBe(limit + delta)
    const bytes = toBinary(ArtifactDiscoveryBatchSchema, batchFor(size))
    const encoding = vi.mocked(protobuf.toBinary)
    encoding.mockClear()
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const chunks: number[] = []
    const stage = vi.spyOn(workerArtifact, 'stageArtifactDiscovery').mockImplementation(async (_worker, { action }) => {
      if (action?.case === 'start') {
        expect(action.value.size).toBe(BigInt(bytes.length))
        expect(Array.from(action.value.sha256 ?? [])).toEqual(Array.from(sha256(bytes)))
        return create(ArtifactDiscoveryProgressSchema, { transferId: 'prepared' })
      }
      if (action?.case !== 'append' || !action.value.data)
        throw new Error('Expected a staged append.')
      chunks.push(...action.value.data)
      return create(ArtifactDiscoveryProgressSchema, {
        transferId: 'prepared',
        received: BigInt(chunks.length),
      })
    })
    const queue = createArtifactDiscovery()
    const message = storedMarkdown('capacity', `\`\`\`csv\n${'n'.repeat(size)}\n\`\`\``)
    try {
      queue.offer('worker', message)
      await vi.waitFor(() => expect(queue.state('worker', message)?.status).toBe('complete'))
      expect(discover.mock.calls[0]?.[1].input?.case).toBe(delta > 0
        ? 'stagedTransferId'
        : 'batch')
      if (delta > 0) {
        expect(chunks).toEqual(Array.from(bytes))
        expect(encoding.mock.calls.filter(([schema]) => schema === DiscoverArtifactsRequestSchema)).toHaveLength(0)
      }
      else {
        expect(stage).not.toHaveBeenCalled()
      }
    }
    finally {
      queue.dispose()
    }
  })

  it('saves embedded tool images in their rendered order and leaves live paths alone', async () => {
    const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aCgkAAAAASUVORK5CYII='
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const message = create(AgentChatMessageSchema, {
      id: 'tool-image-message',
      source: MessageSource.AGENT,
      seq: 4n,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode('{}'),
      artifactDiscoveryFingerprint: new Uint8Array(32).fill(17),
    })
    const row = toolCallRow({
      id: 'image-tool',
      kind: 'mcp',
      status: 'completed',
      name: 'show',
      images: [],
      request: { server: 'pictures', tool: 'show', args: {} },
      result: {
        content: [
          {
            type: 'image',
            source: { filePath: '/work/live.png' },
          },
          { type: 'text', text: 'A PNG snapshot follows.' },
          {
            type: 'image',
            source: { data: png, mimeType: 'image/png' },
          },
        ],
      },
    }, 'result', { request: true })
    try {
      queue.offer('tool-image-worker', message, undefined, { toolRow: row })
      await vi.waitFor(() => expect(discover).toHaveBeenCalledOnce())
      const input = discover.mock.calls[0]?.[1].input
      expect(input?.case).toBe('batch')
      if (input?.case !== 'batch')
        throw new Error('The embedded image did not reach the discovery batch.')
      expect(input.value.blocks).toMatchObject([
        {
          blockLocator: 'image:v1:1',
          kind: ArtifactKind.IMAGE,
          mediaType: 'image/png',
          source: base64ToUint8Array(png),
        },
      ])
    }
    finally {
      queue.dispose()
    }
  })

  it('partitions candidates and keeps later text segments and the exact Worker proof', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const table = '| Task | Seconds |\n| --- | --- |\n| Test | 12 |'
    const first = Array.from({ length: MAX_ARTIFACT_BATCH }).fill(table).join('\n\n')
    const fingerprint = Uint8Array.from({ length: 32 }, (_, index) => (index * 73 + 11) % 256)
    const message = create(AgentChatMessageSchema, {
      id: 'segmented',
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.KIRO,
      assembledKind: AssembledMessageKind.TEXT,
      completion: MessageCompletion.COMPLETE,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'assembled_message',
        kind: 'text',
        completion: 'complete',
        text: `${first}\n[STEERING steer-c1: received]\n${table}`,
      })),
      artifactDiscoveryFingerprint: fingerprint,
    })
    try {
      queue.offer('segmented-worker', message)
      await vi.waitFor(() => expect(queue.state('segmented-worker', message)?.status).toBe('complete'))
      const batches = discover.mock.calls.flatMap(([, { input }]) => input?.case === 'batch'
        ? [input.value]
        : [])
      expect(batches.map(batch => batch.blocks?.length)).toEqual([MAX_ARTIFACT_BATCH, 1])
      for (const batch of batches)
        expect(batch.messageSha256).toEqual(fingerprint)
      expect(batches[1]?.blocks?.[0]?.blockLocator).toMatch(/^md:v1:1:/u)
    }
    finally {
      queue.dispose()
    }
  })

  it('retries the same proof on replay after a failed discovery', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts')
      .mockRejectedValueOnce(new Error('Channel disconnected'))
      .mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const worker = 'replay-worker'
    const message = create(AgentChatMessageSchema, {
      id: 'replay',
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.CLAUDE_CODE,
      assembledKind: AssembledMessageKind.TEXT,
      completion: MessageCompletion.COMPLETE,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'assembled_message',
        kind: 'text',
        completion: 'complete',
        text: '| Task |\n| --- |\n| Test |',
      })),
      artifactDiscoveryFingerprint: new Uint8Array(32).fill(19),
    })
    try {
      queue.offer(worker, message)
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('failed'))
      queue.offer(worker, message)
      expect(discover).toHaveBeenCalledOnce()
      queue.offer(worker, message, undefined, { replay: true })
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('complete'))
      expect(discover).toHaveBeenCalledTimes(2)
      expect(discover.mock.calls[1]?.[1]).toEqual(discover.mock.calls[0]?.[1])
    }
    finally {
      queue.dispose()
    }
  })

  it('saves every table locator within a Markdown part that exceeds the native report block limit', async () => {
    const table = '| Job | Seconds |\n| --- | --- |\n| Format | 12 |'
    const count = MAX_ARTIFACT_BLOCKS + 3
    const markdown = Array.from({ length: count }).fill(table).join('\n\n')
    const message = storedMarkdown('many-tables', markdown)
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    try {
      queue.offer('worker', message)
      await vi.waitFor(() => expect(queue.state('worker', message)?.status).toBe('complete'))
      const batches = discover.mock.calls.flatMap(([, { input }]) => input?.case === 'batch'
        ? [
            create(ArtifactDiscoveryBatchSchema, input.value),
          ]
        : [])
      expect(batches.map(batch => batch.blocks.length)).toEqual([MAX_ARTIFACT_BATCH, count - MAX_ARTIFACT_BATCH])
      expect(batches.flatMap(batch => batch.blocks.map(block => block.blockLocator))).toEqual(
        Array.from({ length: count }, (_, index) => {
          const start = index * (table.length + 2)
          return `md:v1:0:${start}:${start + table.length}`
        }),
      )
      expect(batches.every(batch => batch.messageSha256.every(byte => byte === 19))).toBe(true)
    }
    finally {
      queue.dispose()
    }
  })

  it('coalesces replay during the outstanding request into one retry with the same proof', async () => {
    const outstanding = deferred<never>()
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts')
      .mockReturnValueOnce(outstanding.promise)
      .mockRejectedValueOnce(new Error('Worker still unavailable'))
    const queue = createArtifactDiscovery()
    const message = storedMarkdown('queued-replay', '| Job |\n| --- |\n| Format |')
    try {
      queue.offer('worker', message)
      await vi.waitFor(() => expect(discover).toHaveBeenCalledOnce())
      queue.offer('worker', message, undefined, { replay: true })
      queue.offer('worker', message, undefined, { replay: true })
      expect(discover).toHaveBeenCalledOnce()
      outstanding.reject(new Error('Worker disconnected'))
      await vi.waitFor(() => expect(discover).toHaveBeenCalledTimes(2))
      expect(queue.state('worker', message)?.status).toBe('failed')
      expect(discover.mock.calls[1]?.[1]).toEqual(discover.mock.calls[0]?.[1])
    }
    finally {
      queue.dispose()
    }
  })

  it('keeps displayed occurrences while unrelated rows complete and rehydrates an evicted occurrence', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockImplementation(async (_worker, { input }) =>
      create(DiscoverArtifactsResponseSchema, {
        blocks: input?.case === 'batch'
          ? create(ArtifactDiscoveryBatchSchema, input.value).blocks.map(block => create(DiscoveredArtifactRevisionSchema, {
              blockLocator: block.blockLocator,
              result: {
                case: 'view',
                value: {
                  revision: {
                    ref: { artifactId: 'format-tasks', revisionId: 'initial' },
                    title: 'Format tasks',
                    kind: block.kind,
                    ordinal: 1n,
                  },
                  source: {
                    reference: { case: 'messageId', value: input.value.messageId ?? '' },
                  },
                },
              },
            }))
          : [],
      }))
    const queue = createArtifactDiscovery()
    const worker = 'worker'
    const markdown = '| Job |\n| --- |\n| Format |'
    const displayed = storedMarkdown('displayed', markdown)
    const offscreen = storedMarkdown('offscreen', markdown)
    try {
      queue.offer(worker, displayed)
      queue.offer(worker, offscreen)
      await vi.waitFor(() => expect(queue.state(worker, offscreen)?.status).toBe('complete'))
      const release = queue.observe(worker, displayed)
      const displayedUpdate = vi.fn()
      const dispose = createRoot((dispose) => {
        createComputed(() => displayedUpdate(queue.state(worker, displayed)))
        return dispose
      })
      const unrelated = Array.from({ length: 1030 }, (_, index) => storedMarkdown(`plain-${index}`, 'An ordinary message.'))
      try {
        for (const message of unrelated)
          queue.offer(worker, message)
        await vi.waitFor(() => expect(queue.state(worker, unrelated.at(-1)!)?.status).toBe('complete'))
        expect(displayedUpdate.mock.calls).toHaveLength(1)
      }
      finally {
        dispose()
      }
      expect(queue.state(worker, displayed)?.blocks.values().next().value?.result).toMatchObject({
        case: 'view',
        value: {
          revision: {
            ref: { revisionId: 'initial' },
          },
        },
      })
      expect(queue.state(worker, offscreen)).toBeUndefined()
      const releaseRehydrated = queue.observe(worker, offscreen)
      await vi.waitFor(() => expect(queue.state(worker, offscreen)?.status).toBe('complete'))
      expect(discover).toHaveBeenCalledTimes(3)
      releaseRehydrated()
      release()
    }
    finally {
      queue.dispose()
    }
  })

  it('extracts a completed chart with the committed span request before rendering', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const message = (id: string, value: Record<string, unknown>) => create(AgentChatMessageSchema, {
      id,
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.KILO,
      spanId: 'chart-call',
      spanType: 'tool_call_update',
      completion: MessageCompletion.COMPLETE,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify(value)),
      artifactDiscoveryFingerprint: new Uint8Array(32).fill(7),
    })
    const request = message('request', {
      sessionUpdate: 'tool_call',
      toolCallId: 'chart-call',
      kind: 'other',
      title: 'chart',
      status: 'pending',
      rawInput: { spec: '{"type":"bar"}', title: 'Sales' },
    })
    const result = message('result', {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'chart-call',
      status: 'completed',
      content: [
        {
          type: 'content',
          content: { type: 'text', text: '{"type":"bar","data":{"labels":["Q1"],"datasets":[{"label":"Sales","data":[1]}]}}' },
        },
      ],
      rawOutput: {
        metadata: { title: 'Quarterly sales' },
      },
    })
    try {
      queue.offer('span-worker', result, undefined, {
        span: {
          request: prepareMessage(request).resolved,
          role: 'result',
          visibleRows: { request: true },
        },
      })
      await vi.waitFor(() => expect(queue.state('span-worker', result)?.status).toBe('complete'))
      const input = discover.mock.calls[0]?.[1].input
      expect(input).toMatchObject({
        case: 'batch',
        value: {
          blocks: [
            { kind: ArtifactKind.CHART, title: 'Quarterly sales' },
          ],
        },
      })
    }
    finally {
      queue.dispose()
    }
  })

  it('accepts the same receipt bytes only from the Worker and refuses a malformed receipt', () => {
    const receipt = {
      artifactId: 'build-artifact',
      revisionId: 'immutable-build',
      ordinal: 1,
      kind: 'report',
      title: 'CI queue',
      summary: '',
      inline: false,
      mediaType: 'application/json',
      fileName: 'queue.json',
      sourceSize: 17,
    }
    const queue = createArtifactDiscovery()
    const workerId = 'publication-worker'
    try {
      for (const source of [MessageSource.LEAPMUX, MessageSource.AGENT, MessageSource.USER]) {
        queue.offer(workerId, create(AgentChatMessageSchema, {
          id: `publication-${source}`,
          source,
          contentCompression: ContentCompression.NONE,
          content: new TextEncoder().encode(JSON.stringify({ artifactPublication: receipt })),
        }))
      }
      queue.offer(workerId, create(AgentChatMessageSchema, {
        id: 'malformed-publication',
        source: MessageSource.LEAPMUX,
        contentCompression: ContentCompression.NONE,
        content: new TextEncoder().encode(JSON.stringify({
          artifactPublication: { ...receipt, ordinal: 0 },
        })),
      }))
      expect(queue.candidates(workerId, ArtifactKind.REPORT, '')).toMatchObject([
        {
          ref: { artifactId: 'build-artifact', revisionId: 'immutable-build' },
          messageId: `publication-${MessageSource.LEAPMUX}`,
        },
      ])
    }
    finally {
      queue.dispose()
    }
  })

  it('uses the rendered tool result when its stored message needs the request to identify the tool', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const worker = 'chart-worker'
    const message = create(AgentChatMessageSchema, {
      id: 'chart-message',
      source: MessageSource.AGENT,
      seq: 2n,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode('{}'),
      artifactDiscoveryFingerprint: new Uint8Array(32).fill(11),
    })
    const row = toolCallRow({
      id: 'chart-call',
      name: 'chart',
      kind: 'chart',
      status: 'completed',
      images: [],
      request: { spec: '{}' },
      result: {
        title: 'Timing',
        shape: 'bar',
        labels: ['Build'],
        series: [
          {
            label: 'Seconds',
            values: [42],
          },
        ],
      },
    }, 'result', { request: true })
    try {
      queue.offer(worker, message)
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('complete'))
      expect(discover).not.toHaveBeenCalled()

      queue.offer(worker, message, undefined, { toolRow: row })
      await vi.waitFor(() => expect(discover).toHaveBeenCalledOnce())
      const input = discover.mock.calls[0]?.[1].input
      expect(input?.case).toBe('batch')
      if (input?.case !== 'batch')
        throw new Error('The chart did not reach the discovery batch.')
      expect(input.value.messageId).toBe(message.id)
      expect(input.value.blocks).toMatchObject([
        { blockLocator: 'chart:v1:0', kind: ArtifactKind.CHART, title: 'Timing' },
      ])
      expect(new TextDecoder().decode(input.value.blocks?.[0]?.source)).toContain('42')

      queue.offer(worker, message, undefined, { toolRow: row })
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('complete'))
      expect(discover).toHaveBeenCalledOnce()
    }
    finally {
      queue.dispose()
    }
  })
})
