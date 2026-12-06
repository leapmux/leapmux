import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ChatRow } from '~/components/chat/model/row'
import type { ToolSpanContext } from '~/components/chat/rowExtractionTypes'
import type { PreparedMessage } from '~/components/chat/rowPreparation'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  ArtifactDiscoveryBatch,
  ArtifactRef,
  ArtifactRevisionView,
  DiscoveredArtifactRevision,
  DiscoveredArtifactSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ImageResultSource } from '~/lib/imageBlocks'
import type { MarkdownArtifactCandidate, MarkdownSegment, RenderedMarkdown } from '~/lib/markdownSegments'
import { create, toBinary, toJsonString } from '@bufbuild/protobuf'
import { BinaryWriter, WireType } from '@bufbuild/protobuf/wire'
import { sha256 } from '@noble/hashes/sha2.js'
import { batch, createEffect, createRoot, createSignal, untrack } from 'solid-js'
import { createStore } from 'solid-js/store'
import { workerArtifact } from '~/api/workerRpc'
import { snapshotChart } from '~/components/chat/model/artifactChart'
import { imagesForRow } from '~/components/chat/results/rowImages'
import { extractPreparedRow, prepareMessage } from '~/components/chat/rowPreparation'
import { MAX_ARTIFACT_BATCH, MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES, MAX_ARTIFACT_SOURCE_BYTES, MAX_ARTIFACT_TITLE_CHARS } from '~/generated/contracts/artifacts'
import { MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  ArtifactDiscoveryBatchSchema,
  ArtifactKind,
  DiscoverArtifactsRequestSchema,
  DiscoveredArtifactRevisionSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartSnapshotSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { decodeImageBytes } from '~/lib/imageBlocks'
import { requestMarkdownDocument } from '~/lib/renderMarkdown'
import { invalidateArtifactHistory } from './artifactHistory'
import { isArtifactRasterMediaType } from './artifactRasterSource'

type Block = MessageInitShape<typeof DiscoveredArtifactSchema>
const memoryEntries = 1024
const lookupBatchLimit = 100
const encoder = new TextEncoder()

export const markdownArtifactKinds: Readonly<Record<MarkdownArtifactCandidate['kind'], { kind: ArtifactKind, title: string }>> = {
  mermaid: { kind: ArtifactKind.MERMAID, title: 'Mermaid diagram' },
  carousel: { kind: ArtifactKind.CAROUSEL, title: 'Carousel' },
  table: { kind: ArtifactKind.TABLE, title: 'Table' },
  csv: { kind: ArtifactKind.CSV, title: 'CSV table' },
  tsv: { kind: ArtifactKind.TSV, title: 'TSV table' },
}

export function markdownArtifactLocator(part: number, candidate: MarkdownArtifactCandidate): string {
  return `md:v1:${part}:${candidate.startByte}:${candidate.endByte}`
}

export function artifactKindForLocator(locator: string | undefined, candidate?: MarkdownArtifactCandidate): ArtifactKind | undefined {
  if (candidate !== undefined)
    return markdownArtifactKinds[candidate.kind].kind
  if (locator === 'chart:v1:0')
    return ArtifactKind.CHART
  if (locator?.startsWith('image:v1:'))
    return ArtifactKind.IMAGE
  return undefined
}

export function artifactTitleForLocator(locator: string | undefined, candidate?: MarkdownArtifactCandidate): string {
  if (candidate !== undefined)
    return markdownArtifactKinds[candidate.kind].title
  if (locator === 'chart:v1:0')
    return 'Chart'
  if (locator?.startsWith('image:v1:'))
    return 'Generated image'
  return 'Artifact'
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
        ...markdownArtifactKinds[candidate.kind],
        blockLocator: markdownArtifactLocator(part, candidate),
        source: encoder.encode(candidate.source),
        markdownPreview: candidate.markdownPreview ?? '',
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
        const document = requestMarkdownDocument(text, () => true, { artifactBlocks: true })
        if (document === undefined)
          return
        signal.removeEventListener('abort', abort)
        resolve(document)
        dispose()
      })
    })
  })
}

async function buildDiscoveryBatch(prepared: PreparedMessage, signal: AbortSignal, messageSha256: Uint8Array, options: DiscoveryOptions): Promise<ArtifactDiscoveryBatch | undefined> {
  const { message } = prepared
  const extracted = extractPreparedRow(prepared, options.span
    ? { span: options.span }
    : {})
  const row = options.toolRow ?? (extracted.kind === 'row'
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
      if (text !== '')
        collectMarkdownBlocks(blocks, await waitForArtifactMarkdown(text, signal), index)
    }
  }
  if (row.kind === 'tool' && row.call.status === 'completed') {
    const call = row.call
    if (call.kind === 'chart' && !('unparsed' in call.result)) {
      const snapshot = snapshotChart(call.result)
      blocks.push({
        blockLocator: 'chart:v1:0',
        kind: ArtifactKind.CHART,
        title: Array.from(snapshot.title || 'Chart').slice(0, MAX_ARTIFACT_TITLE_CHARS).join(''),
        source: encoder.encode(toJsonString(ArtifactChartSnapshotSchema, snapshot)),
      })
    }
    for (const [index, image] of imagesForRow(row).entries()) {
      const blockLocator = embeddedImageArtifactLocator(image, index)
      if (blockLocator === undefined)
        continue
      const binary = decodeImageBytes(image)
      if (!binary || !isArtifactRasterMediaType(binary.mimeType) || binary.content.byteLength > MAX_ARTIFACT_SOURCE_BYTES)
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
    messageSha256,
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

function isArtifactToolResult(row: ChatRow | null | undefined): boolean {
  return row?.kind === 'tool' && row.call.status === 'completed'
    && (row.call.kind === 'chart' || imagesForRow(row).some(hasEmbeddedImage))
}

/** Split both the candidate count and byte total. Every batch has the same source proof. */
function* partitionDiscovery(batch: ArtifactDiscoveryBatch): Iterable<ArtifactDiscoveryBatch> {
  let total = 0
  let blocks: typeof batch.blocks = []
  for (const block of batch.blocks) {
    const size = block.source.length + encoder.encode(block.markdownPreview).length
    if (size > MAX_ARTIFACT_SOURCE_BYTES)
      continue
    if (blocks.length >= MAX_ARTIFACT_BATCH || total + size > MAX_ARTIFACT_SOURCE_BYTES) {
      yield create(ArtifactDiscoveryBatchSchema, { messageId: batch.messageId, messageSha256: batch.messageSha256, blocks })
      total = 0
      blocks = []
    }
    blocks.push(block)
    total += size
  }
  if (blocks.length > 0)
    yield create(ArtifactDiscoveryBatchSchema, { messageId: batch.messageId, messageSha256: batch.messageSha256, blocks })
}

async function discoverBatch(workerId: string, batch: ArtifactDiscoveryBatch, signal: AbortSignal): Promise<DiscoveredArtifactRevision[]> {
  const bytes = toBinary(ArtifactDiscoveryBatchSchema, batch)
  // The inline request wraps the encoded batch in one length-delimited field.
  const prefix = new BinaryWriter()
    .tag(DiscoverArtifactsRequestSchema.field.batch!.number, WireType.LengthDelimited)
    .uint32(bytes.length)
    .finish()
  if (prefix.length + bytes.length <= MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES) {
    const request = {
      input: { case: 'batch' as const, value: batch },
    }
    return (await workerArtifact.discoverArtifacts(workerId, request, { signal })).blocks
  }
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
      const next = Math.min(offset + MAX_ARTIFACT_DISCOVERY_CHUNK_BYTES, bytes.length)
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

function discoveryKey(workerId: string, message: Pick<AgentChatMessage, 'id'>): string {
  return JSON.stringify([workerId, message.id])
}

function saveKey(workerId: string, messageId: string, locator: string): string {
  return JSON.stringify([workerId, messageId, locator])
}

function candidateFromView(view: ArtifactRevisionView, messageId: string, seq: bigint, position?: number): ArtifactRevisionCandidate | undefined {
  const revision = view.revision
  const ref = revision?.ref
  if (!revision || !ref)
    return undefined
  return {
    ref,
    title: revision.title,
    kind: revision.kind,
    ordinal: revision.ordinal,
    messageId,
    seq,
    ...(position === undefined
      ? {}
      : { position }),
  }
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
  hasToolContext: boolean
}

export interface DiscoveryOptions {
  retry?: boolean
  replay?: boolean
  span?: ToolSpanContext
  toolRow?: ChatRow
}

interface PendingLookup {
  key: string
  message: AgentChatMessage
  queued: DiscoveryState
}

export function createArtifactDiscovery() {
  const [version, setVersion] = createSignal(0)
  const [rowVersions, setRowVersion] = createStore<Record<string, number | undefined>>({})
  const [savingBlocks, setSavingBlock] = createStore<Record<string, boolean | undefined>>({})
  const states = new Map<string, DiscoveryState>()
  const inactive = new Set<string>()
  const observers = new Map<string, number>()
  const pendingLookups = new Map<string, PendingLookup[]>()
  const inFlightSaves = new Map<string, Promise<DiscoveredArtifactRevision | undefined>>()
  let lookupScheduled = false
  let lifetime = new AbortController()

  function evictInactive() {
    while (inactive.size > memoryEntries) {
      const oldest = inactive.values().next().value
      if (oldest === undefined)
        break
      inactive.delete(oldest)
      states.delete(oldest)
      setRowVersion(oldest, undefined)
    }
  }

  const setState = (key: string, state: DiscoveryState) => {
    states.delete(key)
    states.set(key, state)
    inactive.delete(key)
    if (state.status !== 'queued' && !observers.has(key)) {
      inactive.add(key)
      evictInactive()
    }
    setRowVersion(key, current => (current ?? 0) + 1)
    setVersion(value => value + 1)
  }

  function mergeBlockResult(
    workerId: string,
    message: AgentChatMessage,
    fingerprint: string,
    result: DiscoveredArtifactRevision,
  ) {
    const key = discoveryKey(workerId, message)
    const current = states.get(key)
    const blocks = new Map(current?.fingerprint === fingerprint
      ? current.blocks
      : undefined)
    blocks.set(result.blockLocator, result)
    const candidates: ArtifactRevisionCandidate[] = []
    let position = 0
    for (const entry of blocks.values()) {
      position += 1
      if (entry.result.case === 'view') {
        const candidate = candidateFromView(entry.result.value, message.id, message.seq, position)
        if (candidate !== undefined)
          candidates.push(candidate)
      }
    }
    setState(key, {
      workerId,
      fingerprint,
      hasToolContext: current?.hasToolContext ?? false,
      status: 'complete',
      blocks,
      candidates,
    })
  }

  function applyLookupResult(
    items: readonly PendingLookup[],
    byMessage: ReadonlyMap<string, DiscoveredArtifactRevision[]>,
  ) {
    batch(() => {
      for (const item of items) {
        if (states.get(item.key) !== item.queued)
          continue
        if (uint8ArrayToBase64(item.message.artifactDiscoveryFingerprint) !== item.queued.fingerprint) {
          states.delete(item.key)
          setRowVersion(item.key, undefined)
          setVersion(value => value + 1)
          continue
        }
        const blocks = new Map<string, DiscoveredArtifactRevision>()
        const candidates: ArtifactRevisionCandidate[] = []
        for (const entry of byMessage.get(item.message.id) ?? []) {
          blocks.set(entry.blockLocator, entry)
          if (entry.result.case === 'view') {
            const candidate = candidateFromView(entry.result.value, item.message.id, item.message.seq, blocks.size)
            if (candidate !== undefined)
              candidates.push(candidate)
          }
        }
        setState(item.key, {
          ...item.queued,
          status: 'complete',
          blocks,
          candidates,
        })
      }
    })
  }

  function markLookupFailed(items: readonly PendingLookup[]) {
    batch(() => {
      for (const item of items) {
        if (states.get(item.key) !== item.queued)
          continue
        setState(item.key, {
          ...item.queued,
          status: 'failed',
        })
      }
    })
  }

  async function fetchLookupChunk(workerId: string, chunk: readonly PendingLookup[], signal: AbortSignal): Promise<void> {
    const active = chunk.filter(item => states.get(item.key) === item.queued)
    if (active.length === 0 || signal.aborted)
      return
    try {
      const response = await workerArtifact.listMessageArtifacts(workerId, {
        messageIds: active.map(item => item.message.id),
      }, { signal })
      if (signal.aborted)
        return
      const byMessage = new Map<string, DiscoveredArtifactRevision[]>()
      for (const entry of response.entries) {
        if (!entry.view)
          continue
        const list = byMessage.get(entry.messageId) ?? []
        list.push(create(DiscoveredArtifactRevisionSchema, {
          blockLocator: entry.blockLocator,
          result: { case: 'view', value: entry.view },
        }))
        byMessage.set(entry.messageId, list)
      }
      if (!response.truncated) {
        applyLookupResult(active, byMessage)
        return
      }
      // The response hit the Worker payload budget. Every returned message except
      // possibly the trailing entry's message is complete; retry the remaining
      // messages in smaller batches so cut-off messages are never marked empty.
      if (active.length === 1) {
        const only = active[0]!
        if (byMessage.has(only.message.id))
          applyLookupResult(active, byMessage)
        else
          markLookupFailed(active)
        return
      }
      const trailingMessageId = response.entries.at(-1)?.messageId
      const completed: PendingLookup[] = []
      const remaining: PendingLookup[] = []
      for (const item of active) {
        if (byMessage.has(item.message.id) && item.message.id !== trailingMessageId)
          completed.push(item)
        else
          remaining.push(item)
      }
      if (completed.length > 0)
        applyLookupResult(completed, byMessage)
      if (remaining.length < active.length) {
        await fetchLookupChunk(workerId, remaining, signal)
        return
      }
      const mid = Math.ceil(remaining.length / 2)
      await Promise.all([
        fetchLookupChunk(workerId, remaining.slice(0, mid), signal),
        fetchLookupChunk(workerId, remaining.slice(mid), signal),
      ])
    }
    catch {
      if (signal.aborted)
        return
      markLookupFailed(active)
    }
  }

  async function flushLookups() {
    lookupScheduled = false
    const { signal } = lifetime
    if (signal.aborted)
      return
    const batches = Array.from(pendingLookups.entries())
    pendingLookups.clear()
    const tasks: Promise<void>[] = []
    for (const [workerId, items] of batches) {
      for (let start = 0; start < items.length; start += lookupBatchLimit) {
        tasks.push(fetchLookupChunk(workerId, items.slice(start, start + lookupBatchLimit), signal))
      }
    }
    await Promise.all(tasks)
  }

  function enqueueLookup(workerId: string, item: PendingLookup) {
    const list = pendingLookups.get(workerId) ?? []
    list.push(item)
    pendingLookups.set(workerId, list)
    if (!lookupScheduled) {
      lookupScheduled = true
      queueMicrotask(() => {
        void flushLookups()
      })
    }
  }

  const offer = (workerId: string, message: AgentChatMessage, prepared?: PreparedMessage, options: DiscoveryOptions = {}) => {
    const key = discoveryKey(workerId, message)
    if (message.source !== MessageSource.AGENT && message.source !== MessageSource.LEAPMUX)
      return
    const messageSha256 = message.artifactDiscoveryFingerprint
    const fingerprint = uint8ArrayToBase64(messageSha256)
    const state = states.get(key)
    if (options.toolRow !== undefined && !isArtifactToolResult(options.toolRow))
      return
    const hasToolContext = options.span?.request !== undefined || options.toolRow !== undefined
    if (state?.fingerprint === fingerprint) {
      const shouldRetry = state.status === 'failed' && (options.retry || options.replay)
      if (!shouldRetry)
        return
    }
    const origin = { workerId, fingerprint, hasToolContext }
    if (messageSha256.length !== 32) {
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
    enqueueLookup(workerId, { key, message, queued })
  }

  const saveBlock = async (
    workerId: string,
    message: AgentChatMessage,
    locator: string,
    prepared?: PreparedMessage,
    options: DiscoveryOptions = {},
  ): Promise<DiscoveredArtifactRevision | undefined> => {
    const messageSha256 = message.artifactDiscoveryFingerprint
    if (messageSha256.length !== 32)
      return undefined
    const fingerprint = uint8ArrayToBase64(messageSha256)
    const key = discoveryKey(workerId, message)
    const existing = states.get(key)
    if (existing?.fingerprint === fingerprint) {
      const saved = existing.blocks.get(locator)
      if (saved?.result.case === 'view') {
        invalidateArtifactHistory(workerId, saved.result.value.revision?.ref?.artifactId)
        return saved
      }
    }
    const inflightKey = saveKey(workerId, message.id, locator)
    const pending = inFlightSaves.get(inflightKey)
    if (pending !== undefined)
      return pending

    const { signal } = lifetime
    setSavingBlock(inflightKey, true)
    const work = (async (): Promise<DiscoveredArtifactRevision | undefined> => {
      try {
        signal.throwIfAborted()
        const fullBatch = await buildDiscoveryBatch(prepared ?? prepareMessage(message), signal, messageSha256, options)
        if (signal.aborted || fullBatch === undefined)
          return undefined
        const block = fullBatch.blocks.find(candidate => candidate.blockLocator === locator)
        if (block === undefined)
          return undefined
        const singleBatch = create(ArtifactDiscoveryBatchSchema, {
          messageId: fullBatch.messageId,
          messageSha256: fullBatch.messageSha256,
          blocks: [block],
        })
        let saved: DiscoveredArtifactRevision | undefined
        for (const part of partitionDiscovery(singleBatch)) {
          for (const result of await discoverBatch(workerId, part, signal)) {
            if (!signal.aborted && uint8ArrayToBase64(message.artifactDiscoveryFingerprint) === fingerprint) {
              mergeBlockResult(workerId, message, fingerprint, result)
              if (result.blockLocator === locator)
                saved = result
            }
          }
        }
        if (saved?.result.case === 'view')
          invalidateArtifactHistory(workerId, saved.result.value.revision?.ref?.artifactId)
        return saved
      }
      finally {
        inFlightSaves.delete(inflightKey)
        setSavingBlock(inflightKey, undefined)
      }
    })()
    inFlightSaves.set(inflightKey, work)
    return work
  }

  return {
    offer,
    saveBlock,
    saving(workerId: string, messageId: string, locator: string): boolean {
      return savingBlocks[saveKey(workerId, messageId, locator)] === true
    },
    observe(workerId: string, message: AgentChatMessage, prepared?: PreparedMessage, options?: DiscoveryOptions): () => void {
      const key = discoveryKey(workerId, message)
      observers.set(key, (observers.get(key) ?? 0) + 1)
      inactive.delete(key)
      offer(workerId, message, prepared, options)
      const { signal } = lifetime
      return () => {
        if (signal.aborted)
          return
        const count = observers.get(key) ?? 0
        if (count > 1) {
          observers.set(key, count - 1)
          return
        }
        observers.delete(key)
        const state = states.get(key)
        if (state !== undefined && state.status !== 'queued') {
          inactive.add(key)
          if (inactive.size > memoryEntries) {
            evictInactive()
            setVersion(value => value + 1)
          }
        }
      }
    },
    state(workerId: string, message: AgentChatMessage): DiscoveryState | undefined {
      const key = discoveryKey(workerId, message)
      // A row reads only its own version. The picker observes the full list.
      void rowVersions[key]
      const value = states.get(key)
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
      return Array.from(result.values()).reverse()
    },
    dispose() {
      lifetime.abort()
      lifetime = new AbortController()
      pendingLookups.clear()
      inFlightSaves.clear()
      lookupScheduled = false
      const keys = [
        ...states.keys(),
      ]
      const savingKeys = Object.keys(savingBlocks)
      states.clear()
      inactive.clear()
      observers.clear()
      batch(() => {
        for (const key of keys)
          setRowVersion(key, undefined)
        for (const key of savingKeys)
          setSavingBlock(key, undefined)
        setVersion(value => value + 1)
      })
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
