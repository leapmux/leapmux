import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { toolCallRow } from '~/components/chat/model/row'
import { AgentChatMessageSchema, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactKind, DiscoverArtifactsResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { base64ToUint8Array } from '~/lib/base64'
import { createArtifactDiscovery } from './artifactDiscovery'

afterEach(() => vi.restoreAllMocks())

describe('createArtifactDiscovery', () => {
  it('saves embedded tool images in their rendered order and leaves live paths alone', async () => {
    const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aCgkAAAAASUVORK5CYII='
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const message = create(AgentChatMessageSchema, {
      id: 'tool-image-message',
      source: MessageSource.AGENT,
      seq: 4n,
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

  it('uses the rendered tool result when its stored message needs the request to identify the tool', async () => {
    const discover = vi.spyOn(workerArtifact, 'discoverArtifacts').mockResolvedValue(create(DiscoverArtifactsResponseSchema))
    const queue = createArtifactDiscovery()
    const worker = 'chart-worker'
    const message = create(AgentChatMessageSchema, {
      id: 'chart-message',
      source: MessageSource.AGENT,
      seq: 2n,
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
