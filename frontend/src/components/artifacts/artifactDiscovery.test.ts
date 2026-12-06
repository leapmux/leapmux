import * as protobuf from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { createComputed, createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { toolCallRow } from '~/components/chat/model/row'
import { prepareMessage } from '~/components/chat/rowPreparation'
import { MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES } from '~/generated/contracts/artifacts'
import { AgentChatMessageSchema, AgentProvider, AssembledMessageKind, ContentCompression, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  ArtifactDiscoveryBatchSchema,
  ArtifactDiscoveryProgressSchema,
  ArtifactKind,
  DiscoverArtifactsRequestSchema,
  DiscoverArtifactsResponseSchema,
  DiscoveredArtifactRevisionSchema,
  ListMessageArtifactsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { base64ToUint8Array } from '~/lib/base64'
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
  it('hydrates saved blocks via read-only listMessageArtifacts without auto-saving', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockRejectedValue(new Error('unexpected auto-save'))
    const list = vi.spyOn(workerArtifact, 'listMessageArtifacts').mockResolvedValue(create(ListMessageArtifactsResponseSchema, {
      entries: [
        {
          messageId: 'saved-msg',
          blockLocator: 'md:v1:0:0:24',
          view: {
            revision: {
              ref: { artifactId: 'saved-art', revisionId: 'saved-rev' },
              title: 'Table',
              kind: ArtifactKind.TABLE,
              ordinal: 1n,
            },
            source: {
              reference: { case: 'messageId', value: 'saved-msg' },
            },
          },
        },
      ],
    }))
    const queue = createArtifactDiscovery()
    const savedMsg = storedMarkdown('saved-msg', '| Job |\n| --- |\n| Test |')
    const unsavedMsg = storedMarkdown('unsaved-msg', '| Job |\n| --- |\n| Other |')
    try {
      queue.offer('worker', savedMsg)
      queue.offer('worker', unsavedMsg)
      await vi.waitFor(() => expect(queue.state('worker', unsavedMsg)?.status).toBe('complete'))
      expect(discover).not.toHaveBeenCalled()
      expect(list).toHaveBeenCalledOnce()
      expect(list.mock.calls[0]?.[1].messageIds).toEqual(['saved-msg', 'unsaved-msg'])
      expect(queue.state('worker', savedMsg)?.blocks.get('md:v1:0:0:24')?.result.case).toBe('view')
      expect(queue.state('worker', unsavedMsg)?.blocks.size).toBe(0)
      expect(queue.candidates('worker', ArtifactKind.TABLE, '')).toMatchObject([
        {
          ref: { artifactId: 'saved-art', revisionId: 'saved-rev' },
          messageId: 'saved-msg',
        },
      ])
    }
    finally {
      queue.dispose()
    }
  })

  it.each([-1, 0, 1])('selects direct or staged discovery on demand at %s byte relative to the inline limit', async (delta) => {
    const limit = MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES
    const encoder = new TextEncoder()
    const locator = (size: number) => `md:v1:0:0:${size + 11}`
    const batchFor = (size: number) => create(ArtifactDiscoveryBatchSchema, {
      messageId: 'capacity',
      messageSha256: new Uint8Array(32).fill(19),
      blocks: [
        {
          blockLocator: locator(size),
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
      await queue.saveBlock('worker', message, locator(size))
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

  it('saves only the requested embedded tool image on demand and leaves live paths alone', async () => {
    const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aCgkAAAAASUVORK5CYII='
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema, {
      blocks: [
        create(DiscoveredArtifactRevisionSchema, {
          blockLocator: 'image:v1:1',
          result: {
            case: 'view',
            value: {
              revision: {
                ref: { artifactId: 'img-art', revisionId: 'img-rev' },
                title: 'Generated image',
                kind: ArtifactKind.IMAGE,
                ordinal: 1n,
              },
              source: {
                reference: { case: 'messageId', value: 'tool-image-message' },
              },
            },
          },
        }),
      ],
    }))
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
      const saved = await queue.saveBlock('tool-image-worker', message, 'image:v1:1', undefined, { toolRow: row })
      expect(saved?.result.case).toBe('view')
      expect(discover).toHaveBeenCalledOnce()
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

  it('saves a block from a later text segment with the exact Worker proof', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const table = '| Task | Seconds |\n| --- | --- |\n| Test | 12 |'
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
        text: `${table}\n[STEERING steer-c1: received]\n${table}`,
      })),
      artifactDiscoveryFingerprint: fingerprint,
    })
    const secondLocator = `md:v1:1:1:${table.length + 1}`
    try {
      await queue.saveBlock('segmented-worker', message, secondLocator)
      expect(discover).toHaveBeenCalledOnce()
      const input = discover.mock.calls[0]?.[1].input
      expect(input?.case).toBe('batch')
      if (input?.case !== 'batch')
        throw new Error('Expected batch input')
      expect(input.value.messageSha256).toEqual(fingerprint)
      expect(input.value.blocks).toHaveLength(1)
      expect(input.value.blocks?.[0]?.blockLocator).toBe(secondLocator)
    }
    finally {
      queue.dispose()
    }
  })

  it('retries read-only lookup on replay after a failed lookup', async () => {
    const list = vi.spyOn(workerArtifact, 'listMessageArtifacts')
      .mockRejectedValueOnce(new Error('Channel disconnected'))
      .mockResolvedValue(create(ListMessageArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const worker = 'replay-worker'
    const message = storedMarkdown('replay', '| Task |\n| --- |\n| Test |')
    try {
      queue.offer(worker, message)
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('failed'))
      queue.offer(worker, message)
      expect(list).toHaveBeenCalledOnce()
      queue.offer(worker, message, undefined, { replay: true })
      await vi.waitFor(() => expect(queue.state(worker, message)?.status).toBe('complete'))
      expect(list).toHaveBeenCalledTimes(2)
    }
    finally {
      queue.dispose()
    }
  })

  it('keeps displayed occurrences while unrelated rows complete and rehydrates an evicted occurrence', async () => {
    const list = vi.spyOn(workerArtifact, 'listMessageArtifacts').mockImplementation(async (_worker, { messageIds }) =>
      create(ListMessageArtifactsResponseSchema, {
        entries: (messageIds ?? [])
          .filter(id => id === 'displayed' || id === 'offscreen')
          .map(id => ({
            messageId: id,
            blockLocator: 'md:v1:0:0:26',
            view: {
              revision: {
                ref: { artifactId: `art-${id}`, revisionId: `rev-${id}` },
                title: 'Format tasks',
                kind: ArtifactKind.TABLE,
                ordinal: 1n,
              },
              source: {
                reference: { case: 'messageId' as const, value: id },
              },
            },
          })),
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
            ref: { revisionId: 'rev-displayed' },
          },
        },
      })
      expect(queue.state(worker, offscreen)).toBeUndefined()
      const callsBefore = list.mock.calls.length
      const releaseRehydrated = queue.observe(worker, offscreen)
      await vi.waitFor(() => expect(queue.state(worker, offscreen)?.status).toBe('complete'))
      expect(list.mock.calls.length).toBeGreaterThan(callsBefore)
      releaseRehydrated()
      release()
    }
    finally {
      queue.dispose()
    }
  })

  it('extracts a completed chart with the committed span request when saved on demand', async () => {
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
      await queue.saveBlock('span-worker', result, 'chart:v1:0', undefined, {
        span: {
          request: prepareMessage(request).resolved,
          role: 'result',
          visibleRows: { request: true },
        },
      })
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

  it('uses the rendered tool result when saving a chart on demand and skips duplicate saves', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema, {
      blocks: [
        create(DiscoveredArtifactRevisionSchema, {
          blockLocator: 'chart:v1:0',
          result: {
            case: 'view',
            value: {
              revision: {
                ref: { artifactId: 'chart-art', revisionId: 'chart-rev' },
                title: 'Timing',
                kind: ArtifactKind.CHART,
                ordinal: 1n,
              },
              source: {
                reference: { case: 'messageId', value: 'chart-message' },
              },
            },
          },
        }),
      ],
    }))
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
      await queue.saveBlock(worker, message, 'chart:v1:0', undefined, { toolRow: row })
      expect(discover).toHaveBeenCalledOnce()
      const input = discover.mock.calls[0]?.[1].input
      expect(input?.case).toBe('batch')
      if (input?.case !== 'batch')
        throw new Error('The chart did not reach the discovery batch.')
      expect(input.value.messageId).toBe(message.id)
      expect(input.value.blocks).toMatchObject([
        { blockLocator: 'chart:v1:0', kind: ArtifactKind.CHART, title: 'Timing' },
      ])
      expect(new TextDecoder().decode(input.value.blocks?.[0]?.source)).toContain('42')

      // Saving the same already-saved block again reuses cached revision with no second RPC.
      await queue.saveBlock(worker, message, 'chart:v1:0', undefined, { toolRow: row })
      expect(discover).toHaveBeenCalledOnce()
    }
    finally {
      queue.dispose()
    }
  })

  it('retries cut-off messages when ListMessageArtifacts reports truncated instead of marking them empty', async () => {
    const viewFor = (messageId: string, artifactId: string) => ({
      messageId,
      blockLocator: 'md:v1:0:0:20',
      view: {
        revision: {
          ref: { artifactId, revisionId: `${artifactId}-r1` },
          title: artifactId,
          kind: ArtifactKind.TABLE,
          ordinal: 1n,
        },
        source: {
          reference: { case: 'messageId' as const, value: messageId },
        },
      },
    })
    const listSpy = vi.spyOn(workerArtifact, 'listMessageArtifacts')
      .mockResolvedValueOnce(create(ListMessageArtifactsResponseSchema, {
        entries: [
          viewFor('msg-1', 'art-1'),
          viewFor('msg-2', 'art-2-partial'),
        ],
        truncated: true,
      }))
      .mockResolvedValueOnce(create(ListMessageArtifactsResponseSchema, {
        entries: [
          viewFor('msg-2', 'art-2-full'),
          viewFor('msg-3', 'art-3'),
        ],
        truncated: false,
      }))

    const queue = createArtifactDiscovery()
    const makeMsg = (id: string, seq: bigint, fill: number) => create(AgentChatMessageSchema, {
      id,
      source: MessageSource.AGENT,
      seq,
      contentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode('{}'),
      artifactDiscoveryFingerprint: new Uint8Array(32).fill(fill),
    })
    const m1 = makeMsg('msg-1', 1n, 1)
    const m2 = makeMsg('msg-2', 2n, 2)
    const m3 = makeMsg('msg-3', 3n, 3)

    try {
      queue.offer('worker-1', m1)
      queue.offer('worker-1', m2)
      queue.offer('worker-1', m3)
      await vi.waitFor(() => {
        expect(queue.state('worker-1', m1)?.status).toBe('complete')
        expect(queue.state('worker-1', m2)?.status).toBe('complete')
        expect(queue.state('worker-1', m3)?.status).toBe('complete')
      })
      expect(listSpy).toHaveBeenCalledTimes(2)
      expect(listSpy.mock.calls[1]?.[1].messageIds).toEqual(['msg-2', 'msg-3'])
      expect(queue.state('worker-1', m1)?.candidates[0]?.ref.artifactId).toBe('art-1')
      expect(queue.state('worker-1', m2)?.candidates[0]?.ref.artifactId).toBe('art-2-full')
      expect(queue.state('worker-1', m3)?.candidates[0]?.ref.artifactId).toBe('art-3')
    }
    finally {
      queue.dispose()
    }
  })
})
