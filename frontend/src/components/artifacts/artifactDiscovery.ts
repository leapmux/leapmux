import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ChatRow } from '~/components/chat/model/row'
import type { PreparedMessage } from '~/components/chat/rowPreparation'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  ArtifactDiscoveryBatch,
  ArtifactRef,
  DiscoveredArtifactRevision,
  DiscoveredArtifactSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ImageResultSource } from '~/lib/imageBlocks'
import type { MarkdownArtifactCandidate, MarkdownSegment, RenderedMarkdown } from '~/lib/markdownSegments'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { sha256 } from '@noble/hashes/sha2.js'
import { createEffect, createRoot, createSignal, untrack } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { snapshotChart } from '~/components/chat/model/artifactChart'
import { imagesForRow } from '~/components/chat/results/rowImages'
import { extractPreparedRow, prepareMessage } from '~/components/chat/rowPreparation'
import { MAX_ARTIFACT_BATCH, MAX_ARTIFACT_SOURCE_BYTES, MAX_ARTIFACT_TITLE_CHARS } from '~/generated/contracts/artifacts'
import { MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  ArtifactDiscoveryBatchSchema,
  ArtifactKind,
  DiscoverArtifactsRequestSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartSnapshotSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { decodeImageBytes } from '~/lib/imageBlocks'
import { requestMarkdownDocument } from '~/lib/renderMarkdown'

type Block = MessageInitShape<typeof DiscoveredArtifactSchema>
const chunkSize = 48 * 1024
const memoryEntries = 1024
const encoder = new TextEncoder()
const rasterTypes = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
])

const markdownKinds: Readonly<Record<MarkdownArtifactCandidate['kind'], { kind: ArtifactKind, title: string }>> = {
  mermaid: { kind: ArtifactKind.MERMAID, title: 'Mermaid diagram' },
  carousel: { kind: ArtifactKind.CAROUSEL, title: 'Carousel' },
  table: { kind: ArtifactKind.TABLE, title: 'Table' },
  csv: { kind: ArtifactKind.CSV, title: 'CSV table' },
  tsv: { kind: ArtifactKind.TSV, title: 'TSV table' },
}

export function markdownArtifactLocator(part: number, candidate: MarkdownArtifactCandidate): string {
  return `md:v1:${part}:${candidate.startByte}:${candidate.endByte}`
}

function collectMarkdownBlocks(out: Block[], document: RenderedMarkdown, part: number): void {
  if (document.kind !== 'rich')
    return
  const append = (segment: MarkdownSegment): void => {
    if (segment.kind === 'html') {
      for (const slot of Object.values(segment.nestedSlots ?? {}))
        append(slot)
      return
    }
    const candidate = segment.artifact
    if (candidate !== undefined) {
      out.push({
        ...markdownKinds[candidate.kind],
        blockLocator: markdownArtifactLocator(part, candidate),
        source: encoder.encode(candidate.source),
      })
    }
  }
  for (const segment of document.segments)
    append(segment)
}

function waitForArtifactMarkdown(text: string, signal: AbortSignal): Promise<RenderedMarkdown> {
  return new Promise((resolve, reject) => {
    signal.throwIfAborted()
    createRoot((dispose) => {
      const abort = () => {
        dispose()
        reject(signal.reason)
      }
      signal.addEventListener('abort', abort, { once: true })
      createEffect(() => {
        const document = requestMarkdownDocument(text, () => true, true)
        if (document === undefined)
          return
        signal.removeEventListener('abort', abort)
        resolve(document)
        dispose()
      })
    })
  })
}

async function buildDiscoveryBatch(prepared: PreparedMessage, signal: AbortSignal, toolRow?: ChatRow): Promise<ArtifactDiscoveryBatch | undefined> {
  const { message } = prepared
  const extracted = extractPreparedRow(prepared)
  const row = toolRow ?? (extracted.kind === 'row'
    ? extracted.row
    : undefined)
  if (row === undefined)
    return undefined
  const blocks: Block[] = []
  if (row.kind === 'assistant-text') {
    const parts = row.segments === undefined
      ? [row.text]
      : row.segments.filter(segment => segment.kind === 'text').map(segment => segment.text)
    for (const [index, text] of parts.entries()) {
      if (blocks.length >= MAX_ARTIFACT_BATCH)
        break
      if (text !== '')
        collectMarkdownBlocks(blocks, await waitForArtifactMarkdown(text, signal), index)
    }
  }
  if (toolRow?.kind === 'tool' && toolRow.call.status === 'completed') {
    const call = toolRow.call
    if (call.kind === 'chart' && !('unparsed' in call.result)) {
      const snapshot = snapshotChart(call.result)
      blocks.push({
        blockLocator: 'chart:v1:0',
        kind: ArtifactKind.CHART,
        title: Array.from(snapshot.title || 'Chart').slice(0, MAX_ARTIFACT_TITLE_CHARS).join(''),
        source: encoder.encode(toJsonString(ArtifactChartSnapshotSchema, snapshot)),
      })
    }
    for (const [index, image] of imagesForRow(toolRow).entries()) {
      const blockLocator = embeddedImageArtifactLocator(image, index)
      if (blockLocator === undefined)
        continue
      const binary = decodeImageBytes(image)
      if (!binary || !rasterTypes.has(binary.mimeType) || binary.content.byteLength > MAX_ARTIFACT_SOURCE_BYTES)
        continue
      blocks.push({
        blockLocator,
        kind: ArtifactKind.IMAGE,
        title: 'Generated image',
        source: binary.content,
        mediaType: binary.mimeType,
      })
    }
  }

  if (blocks.length === 0)
    return undefined
  return create(ArtifactDiscoveryBatchSchema, {
    messageId: message.id,
    messageSha256: message.artifactDiscoveryFingerprint,
    blocks,
  })
}

function hasEmbeddedImage(source: ImageResultSource): boolean {
  return Boolean(source.data || source.url?.startsWith('data:'))
}

export function embeddedImageArtifactLocator(source: ImageResultSource, index: number | undefined): string | undefined {
  return index !== undefined && index >= 0 && hasEmbeddedImage(source)
    ? `image:v1:${index}`
    : undefined
}

export function isArtifactToolResult(row: ChatRow | null | undefined): boolean {
  return row?.kind === 'tool' && row.call.status === 'completed'
    && (row.call.kind === 'chart' || imagesForRow(row).some(hasEmbeddedImage))
}

/** Split both the candidate count and byte total. Every batch has the same source proof. */
function* partitionDiscovery(batch: ArtifactDiscoveryBatch): Iterable<ArtifactDiscoveryBatch> {
  let total = 0
  let blocks: typeof batch.blocks = []
  for (const block of batch.blocks) {
    if (block.source.length > MAX_ARTIFACT_SOURCE_BYTES)
      continue
    if (blocks.length >= MAX_ARTIFACT_BATCH || total + block.source.length > MAX_ARTIFACT_SOURCE_BYTES) {
      yield create(ArtifactDiscoveryBatchSchema, { messageId: batch.messageId, messageSha256: batch.messageSha256, blocks })
      total = 0
      blocks = []
    }
    blocks.push(block)
    total += block.source.length
  }
  if (blocks.length > 0)
    yield create(ArtifactDiscoveryBatchSchema, { messageId: batch.messageId, messageSha256: batch.messageSha256, blocks })
}

async function discoverBatch(workerId: string, batch: ArtifactDiscoveryBatch, signal: AbortSignal): Promise<DiscoveredArtifactRevision[]> {
  const request = create(DiscoverArtifactsRequestSchema, {
    input: { case: 'batch', value: batch },
  })
  if (toBinary(DiscoverArtifactsRequestSchema, request).length <= chunkSize)
    return (await workerArtifact.discoverArtifacts(workerId, request, { signal })).blocks
  const bytes = toBinary(ArtifactDiscoveryBatchSchema, batch)
  const stage = await workerArtifact.stageArtifactDiscovery(workerId, {
    action: {
      case: 'start',
      value: {
        messageId: batch.messageId,
        size: BigInt(bytes.length),
        sha256: sha256(bytes),
      },
    },
  }, { signal })
  if (!stage.transferId || stage.received !== 0n)
    throw new Error('Worker did not start discovery')
  let committed = false
  try {
    let offset = 0
    while (offset < bytes.length) {
      const next = Math.min(offset + chunkSize, bytes.length)
      const progress = await workerArtifact.stageArtifactDiscovery(workerId, {
        action: {
          case: 'append',
          value: {
            transferId: stage.transferId,
            offset: BigInt(offset),
            data: bytes.subarray(offset, next),
          },
        },
      }, { signal })
      if (progress.transferId !== stage.transferId || progress.received !== BigInt(next))
        throw new Error('Worker returned invalid discovery progress')
      offset = next
    }
    const response = await workerArtifact.discoverArtifacts(workerId, {
      input: { case: 'stagedTransferId', value: stage.transferId },
    }, { signal })
    committed = true
    return response.blocks
  }
  finally {
    if (!committed && !signal.aborted) {
      void workerArtifact.stageArtifactDiscovery(workerId, {
        action: {
          case: 'cancelTransferId',
          value: stage.transferId,
        },
      }, { signal }).catch(() => undefined)
    }
  }
}

function discoveryKey(workerId: string, message: AgentChatMessage): string {
  return JSON.stringify([workerId, message.id])
}

export interface ArtifactRevisionCandidate {
  ref: Pick<ArtifactRef, 'artifactId' | 'revisionId'>
  messageId: string
  seq: bigint
  title: string
  kind: ArtifactKind
  ordinal: bigint
  position?: number
}

interface DiscoveryState {
  status: 'queued' | 'complete' | 'failed'
  blocks: ReadonlyMap<string, DiscoveredArtifactRevision>
  fingerprint: string
  workerId: string
  candidates: readonly ArtifactRevisionCandidate[]
  renderedToolRow: boolean
}

export function createArtifactDiscovery() {
  const [version, setVersion] = createSignal(0)
  const states = new Map<string, DiscoveryState>()
  let lifetime = new AbortController()
  let queue = Promise.resolve()

  const setState = (key: string, state: DiscoveryState) => {
    states.delete(key)
    states.set(key, state)
    if (state.status !== 'queued' && states.size > memoryEntries) {
      for (const [oldKey, oldState] of states) {
        if (oldState.status !== 'queued' && oldKey !== key) {
          states.delete(oldKey)
          break
        }
      }
    }
    setVersion(value => value + 1)
  }

  const offer = (workerId: string, message: AgentChatMessage, prepared?: PreparedMessage, options: { retry?: boolean, toolRow?: ChatRow } = {}) => {
    const key = discoveryKey(workerId, message)
    if (message.source !== MessageSource.AGENT && message.source !== MessageSource.LEAPMUX)
      return
    const fingerprint = uint8ArrayToBase64(message.artifactDiscoveryFingerprint)
    const state = states.get(key)
    const toolRow = options.toolRow
    const renderedToolRow = isArtifactToolResult(toolRow)
    if (toolRow !== undefined && !renderedToolRow)
      return
    if (state?.fingerprint === fingerprint && (!renderedToolRow || state.renderedToolRow) && (state.status !== 'failed' || !options.retry))
      return
    const origin = { workerId, fingerprint, renderedToolRow }
    if (message.artifactDiscoveryFingerprint.length !== 32) {
      const extracted = message.source === MessageSource.LEAPMUX
        ? extractPreparedRow(prepared ?? prepareMessage(message))
        : undefined
      const row = extracted?.kind === 'row'
        ? extracted.row
        : undefined
      const candidates: ArtifactRevisionCandidate[] = row?.kind === 'artifactPublication'
        ? [
            {
              ref: { artifactId: row.artifactId, revisionId: row.revisionId },
              title: row.title,
              kind: row.artifactKind,
              ordinal: BigInt(row.ordinal),
              messageId: message.id,
              seq: message.seq,
            },
          ]
        : []
      if (candidates.length || state) {
        setState(key, {
          ...origin,
          status: 'complete',
          blocks: new Map(),
          candidates,
        })
      }
      return
    }
    const queued: DiscoveryState = {
      ...origin,
      status: 'queued',
      blocks: new Map(),
      candidates: [],
    }
    setState(key, queued)
    const { signal } = lifetime
    queue = queue.then(async () => {
      if (signal.aborted || states.get(key) !== queued)
        return
      const blocks = new Map<string, DiscoveredArtifactRevision>()
      const candidates: ArtifactRevisionCandidate[] = []
      try {
        signal.throwIfAborted()
        const batch = await buildDiscoveryBatch(prepared ?? prepareMessage(message), signal, renderedToolRow ? toolRow : undefined)
        if (batch !== undefined) {
          for (const part of partitionDiscovery(batch)) {
            for (const result of await discoverBatch(workerId, part, signal)) {
              blocks.set(result.blockLocator, result)
              if (result.result.case === 'revision') {
                const revision = result.result.value
                const ref = revision.address?.ref
                if (ref) {
                  candidates.push({
                    ref,
                    title: revision.title,
                    kind: revision.kind,
                    ordinal: revision.ordinal,
                    messageId: message.id,
                    seq: message.seq,
                    position: blocks.size,
                  })
                }
              }
            }
          }
        }
        if (!signal.aborted && states.get(key) === queued) {
          setState(key, {
            ...origin,
            status: 'complete',
            blocks,
            candidates,
          })
        }
      }
      catch {
        if (!signal.aborted && states.get(key) === queued) {
          setState(key, {
            ...origin,
            status: 'failed',
            blocks,
            candidates,
          })
        }
      }
    })
  }

  return {
    offer,
    state(workerId: string, message: AgentChatMessage): DiscoveryState | undefined {
      version()
      const value = states.get(discoveryKey(workerId, message))
      return value?.fingerprint === uint8ArrayToBase64(message.artifactDiscoveryFingerprint)
        ? value
        : undefined
    },
    candidates(workerId: string, kind: ArtifactKind, exceptFamily: string): readonly ArtifactRevisionCandidate[] {
      version()
      const result = new Map<string, ArtifactRevisionCandidate>()
      for (const entry of states.values()) {
        if (entry.workerId !== workerId)
          continue
        for (const candidate of entry.candidates) {
          if (candidate.kind === kind && candidate.ref.artifactId !== exceptFamily)
            result.set(candidate.ref.revisionId, candidate)
        }
      }
      return Array.from(result.values()).reverse().slice(0, 50)
    },
    dispose() {
      lifetime.abort()
      lifetime = new AbortController()
      queue = Promise.resolve()
      states.clear()
      setVersion(value => value + 1)
    },
  }
}

const workspaces = new Map<string, ReturnType<typeof createArtifactDiscovery>>()
onStorageAccountChange(() => {
  for (const queue of workspaces.values())
    queue.dispose()
  workspaces.clear()
})

export function workspaceArtifactDiscovery(workspaceId: string): ReturnType<typeof createArtifactDiscovery> {
  let queue = workspaces.get(workspaceId)
  if (queue === undefined) {
    queue = untrack(createArtifactDiscovery)
    workspaces.set(workspaceId, queue)
  }
  return queue
}
