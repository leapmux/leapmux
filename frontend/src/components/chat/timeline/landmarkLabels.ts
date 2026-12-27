import type { Accessor, Setter } from 'solid-js'
import type { ResolvedMessage } from '../messageContextResolver'
import type { ChatRowExtraction } from '../rowExtraction'
import type { TimelineEntry } from './landmark'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MessageRevision } from '~/lib/messageSpan'
import type { SettingsLabelRead } from '~/lib/settingsLabelCache'
import { batch, createSignal } from 'solid-js'
import { MESSAGE_PAGE_LIMIT } from '~/generated/contracts/chat-history'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { lowerBoundBySeq } from '~/lib/binarySearch'
import { capMapInsertionOrder } from '~/lib/mapLru'
import { isSettingsLabelReadCurrent, refreshSettingsLabelRead, settingsLabelCacheRevision } from '~/lib/settingsLabelCache'
import { truncatePreview } from '~/lib/textTruncate'
import { appendCompletionMarker } from '../assembledMessage'
import { rowRevisionKey } from '../chatRevisionKey'
import { flattenNotificationEntries } from '../notificationEntries'
import { controlResponsePreviewText } from '../persistedControlResponse'
import { quotableTextForRow } from '../results/rowText'
import { toolCallMeta } from '../results/tools/meta'
import { extractedRow } from '../rowExtraction'
import { prepareChatRow } from '../rowPreparation'

// ---------------------------------------------------------------------------
// Landmark labels -- extraction + cache + batched fetch
//
// Resolves the short plaintext label shown for a landmark in the rail lens,
// the episode header, and the outline, and caches it per agent and sequence.
// ---------------------------------------------------------------------------

/** Rows before a turn end that the label fetch asks for. */
export const TURN_END_LABEL_PRECEDING_ROWS = 3

/**
 * Maximum cached landmark labels per agent before oldest-first eviction.
 * Sessions exceeding this count during Outline search are tracked in
 * https://github.com/leapmux/leapmux/issues/723.
 */
export const MAX_LABEL_CACHE_ENTRIES_PER_AGENT = 2000

export interface LabelRequest {
  seq: bigint
  kind: LandmarkKind
  /** The sequence of the landmark before this one, or 0n. A turn end reads no row at or below it. */
  floorSeq: bigint
}

export interface MessageLookup {
  seq: bigint
  precedingRows: number
}

export interface LabelSources {
  peek: (seq: bigint) => ResolvedMessage | undefined
  /** The loaded rows that end at `seq`, newest last, when the window holds `seq` and `count` rows before it or the oldest row. */
  loadedEndingAt: (seq: bigint, count: number) => AgentChatMessage[] | undefined
  /** One `GetAgentMessages` call. `servedLookups` counts the lookups that the Worker served, from the first one. */
  fetchMessages: (lookups: MessageLookup[]) => Promise<{ messages: AgentChatMessage[], servedLookups: number }>
}

/** Narrow invalidation surface injected into `createChatStore` by the shell. */
export interface LandmarkLabelInvalidator {
  invalidate: (agentId: string, seqs: Iterable<bigint>) => void
  invalidateAbove: (agentId: string, ceilingSeq: bigint) => void
  forget: (agentId: string) => void
}

/** Per-app cache for resolved landmark labels and their in-flight fetch fences. */
export interface LandmarkLabelCache extends LandmarkLabelInvalidator {
  /**
   * Reactive read of a resolved landmark label: `undefined` until resolved, `''` when
   * resolved with no labelable text, otherwise the label snippet. Tracks only this
   * sequence's signal in the agent's bucket and the settings label catalog.
   */
  get: (agentId: string, seq: bigint, revision?: MessageRevision) => string | undefined
  /**
   * Ensure the labels for `requests` are resolved into the cache.
   * Resolves from the cache or loaded window synchronously when possible, then batches
   * out-of-window lookups through `sources.fetchMessages` in chunks of at most
   * `MESSAGE_PAGE_LIMIT` requested rows. Never rejects.
   */
  warm: (agentId: string, requests: readonly LabelRequest[], sources: LabelSources) => Promise<void>
}

/**
 * Resolve the plaintext label for one landmark message, read from the row model its own
 * provider produced. Returns null when the content carries no labelable text.
 */
export function messageLabelText(message: AgentChatMessage): string | null {
  try {
    const { extraction } = prepareChatRow(message)
    const preview = rowPreviewText(extraction)
    if (preview === null)
      return null
    return truncatePreview(appendCompletionMarker(preview, extraction.completion))
  }
  catch (err) {
    console.warn('landmark label extraction failed', { id: message.id, err })
    return null
  }
}

/**
 * Resolve the plaintext label for a turn-end landmark from the rows ending at it.
 * Walks `rows` from newest to oldest, skips the turn-end row itself and every row at or
 * below `request.floorSeq`, and returns the text of the first `assistant-text` row through
 * `truncatePreview`. Falls back to `messageLabelText` of the turn-end row when none exists.
 */
export function turnEndLabelText(rows: readonly AgentChatMessage[], request: LabelRequest): string | null {
  let turnEndRow: AgentChatMessage | undefined
  for (let i = rows.length - 1; i >= 0; i--) {
    const row = rows[i]
    if (row === undefined)
      continue
    if (row.seq === request.seq) {
      turnEndRow = row
      continue
    }
    if (row.seq > request.seq || row.seq <= request.floorSeq)
      continue
    try {
      const { extraction } = prepareChatRow(row)
      const extracted = extractedRow(extraction)
      if (extracted?.kind === 'assistant-text') {
        const text = extracted.text.trim()
        if (text)
          return truncatePreview(text)
      }
    }
    catch (err) {
      console.warn('turn-end label extraction failed', { id: row.id, err })
    }
  }
  return turnEndRow !== undefined
    ? messageLabelText(turnEndRow)
    : null
}

/**
 * Build label requests for the given sequences from the ascending timeline entries.
 * Skips any sequence with no matching entry. Each request's `floorSeq` is the sequence
 * of the entry immediately before it, or `0n` for the first entry.
 */
export function labelRequestsFor(entries: readonly TimelineEntry[], seqs: readonly bigint[]): LabelRequest[] {
  const out: LabelRequest[] = []
  for (const seq of seqs) {
    const idx = lowerBoundBySeq(entries, seq)
    const entry = entries[idx]
    if (entry === undefined || entry.seq !== seq)
      continue
    out.push({
      seq: entry.seq,
      kind: entry.kind,
      floorSeq: idx > 0
        ? entries[idx - 1]!.seq
        : 0n,
    })
  }
  return out
}

function rowPreviewText(extraction: ChatRowExtraction): string | null {
  const row = extractedRow(extraction)
  if (row?.kind === 'tool')
    return toolCallMeta(row).previewText()
  if (row?.kind === 'control-response')
    return controlResponsePreviewText(row.display)
  if (row?.kind === 'notification') {
    const blocks = flattenNotificationEntries(row.thread.entries)
    for (let i = blocks.length - 1; i >= 0; i--) {
      const block = blocks[i]!
      if (block.kind === 'subagent-report') {
        const label = block.label?.trim() ?? ''
        const text = block.text.trim()
        if (label && text)
          return `${label}: ${text}`
        if (text || label)
          return text || label
      }
      else if (block.kind === 'command-output') {
        const title = block.title?.trim() ?? ''
        const command = block.command?.trim() ?? ''
        const output = block.result.output.trim()
        if (title)
          return title
        if (command)
          return command
        if (output)
          return output
      }
      else if (block.kind === 'auto-review') {
        const title = block.title.trim()
        if (title)
          return title
      }
      else {
        const text = block.text.trim()
        if (text)
          return text
      }
    }
    return null
  }
  const quotable = quotableTextForRow(row)
  if (quotable !== null)
    return quotable
  // A message can state files and no text.
  if (row?.kind === 'user')
    return row.attachments.flatMap(attachment => attachment.filename ?? []).join(', ') || null
  if (row?.kind === 'divider')
    return row.divider.label.trim() || null
  return null
}

interface LandmarkLabelBucket {
  entries: Map<string, LandmarkLabelEntry>
  signals: Map<string, [Accessor<number>, Setter<number>]>
}

interface LandmarkLabelEntry {
  seq: bigint
  floorSeq?: bigint
  revisionKey: string
  label: SettingsLabelRead<string>
}

function labelRevisionKey(revision: MessageRevision | undefined): string {
  return revision === undefined
    ? `missing:${String(revision)}`
    : rowRevisionKey({ own: revision })
}

function fetchedMessageRevision(message: AgentChatMessage | undefined): MessageRevision | undefined {
  if (message === undefined)
    return undefined
  return {
    id: message.id,
    seq: message.seq,
    contentVersion: 0,
    supplementalRevision: message.supplementalRevision,
  }
}

function readMessageLabel(message: AgentChatMessage | undefined): SettingsLabelRead<string> {
  return refreshSettingsLabelRead(undefined, () => message === undefined
    ? ''
    : (messageLabelText(message) ?? ''))
}

function readTurnEndLabel(rows: readonly AgentChatMessage[], request: LabelRequest): SettingsLabelRead<string> {
  return refreshSettingsLabelRead(undefined, () => turnEndLabelText(rows, request) ?? '')
}

function emptyLabelRead(): SettingsLabelRead<string> {
  return refreshSettingsLabelRead(undefined, () => '')
}

function cacheKey(agentId: string, seq: bigint): string {
  return `${agentId}:${seq}`
}

function cachePrefix(agentId: string): string {
  return `${agentId}:`
}

interface ClaimedLookup {
  request: LabelRequest
  precedingRows: number
  key: string
  token: number
  startRevisionKey: string | undefined
}

function sortMessagesBySeq(messages: readonly AgentChatMessage[]): AgentChatMessage[] {
  let alreadySorted = true
  for (let i = 1; i < messages.length; i++) {
    if (messages[i - 1]!.seq > messages[i]!.seq) {
      alreadySorted = false
      break
    }
  }
  if (alreadySorted)
    return messages as AgentChatMessage[]
  return [...messages].sort((a, b) => (a.seq < b.seq
    ? -1
    : a.seq > b.seq
      ? 1
      : 0))
}

/**
 * Create an isolated landmark-label cache scoped to one app shell (or test).
 * Holds per-agent reactive label buckets and monotonic in-flight fetch tokens.
 */
export function createLandmarkLabelCache(): LandmarkLabelCache {
  const buckets = new Map<string, LandmarkLabelBucket>()
  const inflight = new Map<string, number>()
  let nextFetchToken = 0

  function bucketFor(agentId: string): LandmarkLabelBucket {
    const existing = buckets.get(agentId)
    if (existing)
      return existing
    const bucket: LandmarkLabelBucket = {
      entries: new Map(),
      signals: new Map(),
    }
    buckets.set(agentId, bucket)
    return bucket
  }

  function signalForKey(bucket: LandmarkLabelBucket, key: string): [Accessor<number>, Setter<number>] {
    const existing = bucket.signals.get(key)
    if (existing)
      return existing
    const pair = createSignal(0)
    bucket.signals.set(key, pair)
    return pair
  }

  function bumpBucketKey(bucket: LandmarkLabelBucket, key: string): void {
    bucket.signals.get(key)?.[1](version => version + 1)
  }

  function peekBucketEntry(agentId: string, seq: bigint): LandmarkLabelEntry | undefined {
    return buckets.get(agentId)?.entries.get(seq.toString())
  }

  function setCached(
    agentId: string,
    seq: bigint,
    revision: MessageRevision | undefined,
    label: SettingsLabelRead<string>,
    floorSeq?: bigint,
  ): void {
    const key = seq.toString()
    const bucket = bucketFor(agentId)
    bucket.entries.set(key, {
      seq,
      ...(floorSeq !== undefined
        ? { floorSeq }
        : {}),
      revisionKey: labelRevisionKey(revision),
      label,
    })
    capMapInsertionOrder(bucket.entries, MAX_LABEL_CACHE_ENTRIES_PER_AGENT)
    bumpBucketKey(bucket, key)
  }

  function isTokenCurrent(item: ClaimedLookup): boolean {
    return inflight.get(item.key) === item.token
  }

  function releaseToken(item: ClaimedLookup): void {
    if (inflight.get(item.key) === item.token)
      inflight.delete(item.key)
  }

  function get(agentId: string, seq: bigint, revision?: MessageRevision): string | undefined {
    const key = seq.toString()
    const bucket = bucketFor(agentId)
    signalForKey(bucket, key)[0]()
    const entry = bucket.entries.get(key)
    if (entry === undefined || !isSettingsLabelReadCurrent(entry.label))
      return undefined
    return revision === undefined || entry.revisionKey === labelRevisionKey(revision)
      ? entry.label.value
      : undefined
  }

  async function warm(
    agentId: string,
    requests: readonly LabelRequest[],
    sources: LabelSources,
  ): Promise<void> {
    // Subscribe callers in a computation to settings label changes before any early return.
    settingsLabelCacheRevision()

    const pending: ClaimedLookup[] = []
    const seenSeqs = new Set<bigint>()

    batch(() => {
      for (const request of requests) {
        if (request.seq <= 0n || seenSeqs.has(request.seq))
          continue
        seenSeqs.add(request.seq)

        const k = cacheKey(agentId, request.seq)
        const local = sources.peek(request.seq)
        const cached = peekBucketEntry(agentId, request.seq)
        if (cached !== undefined
          && isSettingsLabelReadCurrent(cached.label)
          && (local === undefined || cached.revisionKey === labelRevisionKey(local.revision))
          && (request.kind !== LandmarkKind.TURN_END || cached.floorSeq === request.floorSeq)) {
          continue
        }

        // Prefer synchronous resolution from the loaded window before checking in-flight
        // RPCs, deleting the in-flight key to fence any older fetch for this sequence.
        if (request.kind === LandmarkKind.TURN_END) {
          const windowRows = sources.loadedEndingAt(request.seq, TURN_END_LABEL_PRECEDING_ROWS)
          if (windowRows !== undefined) {
            inflight.delete(k)
            setCached(agentId, request.seq, local?.revision, readTurnEndLabel(windowRows, request), request.floorSeq)
            continue
          }
        }
        else if (local !== undefined) {
          inflight.delete(k)
          setCached(agentId, request.seq, local.revision, readMessageLabel(local.message))
          continue
        }

        if (inflight.has(k))
          continue

        const token = ++nextFetchToken
        inflight.set(k, token)
        pending.push({
          request,
          precedingRows: request.kind === LandmarkKind.TURN_END
            ? TURN_END_LABEL_PRECEDING_ROWS
            : 0,
          key: k,
          token,
          startRevisionKey: local !== undefined
            ? labelRevisionKey(local.revision)
            : undefined,
        })
      }
    })

    let offset = 0
    try {
      while (offset < pending.length) {
        let rowBudget = 0
        let end = offset
        while (end < pending.length) {
          const cost = 1 + pending[end]!.precedingRows
          if (end > offset && rowBudget + cost > MESSAGE_PAGE_LIMIT)
            break
          rowBudget += cost
          end++
        }

        const chunk = pending.slice(offset, end)
        const lookups: MessageLookup[] = chunk.map(item => ({
          seq: item.request.seq,
          precedingRows: item.precedingRows,
        }))

        let response: { messages: AgentChatMessage[], servedLookups: number }
        try {
          response = await sources.fetchMessages(lookups)
        }
        catch {
          // Transient RPC failure: finally releases this chunk and every unsent lookup so a later run retries.
          return
        }

        const served = Math.min(Math.max(0, response.servedLookups), chunk.length)
        if (served === 0) {
          // The first lookup alone exceeded the payload budget: cache '' so we never ask for it again.
          const first = chunk[0]!
          if (isTokenCurrent(first)) {
            setCached(
              agentId,
              first.request.seq,
              sources.peek(first.request.seq)?.revision,
              emptyLabelRead(),
              first.request.kind === LandmarkKind.TURN_END
                ? first.request.floorSeq
                : undefined,
            )
          }
          releaseToken(first)
          offset += 1
          continue
        }

        const sortedRows = sortMessagesBySeq(response.messages)
        const bySeq = new Map<bigint, AgentChatMessage>()
        for (const msg of sortedRows)
          bySeq.set(msg.seq, msg)

        batch(() => {
          for (let i = 0; i < served; i++) {
            const item = chunk[i]!
            if (isTokenCurrent(item)) {
              const row = bySeq.get(item.request.seq)
              const local = sources.peek(item.request.seq)
              if (item.request.kind === LandmarkKind.TURN_END) {
                const windowRows = sources.loadedEndingAt(item.request.seq, TURN_END_LABEL_PRECEDING_ROWS)
                if (windowRows !== undefined) {
                  setCached(agentId, item.request.seq, local?.revision, readTurnEndLabel(windowRows, item.request), item.request.floorSeq)
                }
                else {
                  // Keep the loaded partial-window row's revision when it did not change while
                  // the RPC was in flight; otherwise stamp the fetched revision so stale RPC
                  // data can never mask a newer local update.
                  const localUnchanged = local !== undefined
                    && item.startRevisionKey !== undefined
                    && labelRevisionKey(local.revision) === item.startRevisionKey
                  const revision = localUnchanged
                    ? local.revision
                    : fetchedMessageRevision(row)
                  if (row === undefined)
                    setCached(agentId, item.request.seq, revision, emptyLabelRead(), item.request.floorSeq)
                  else
                    setCached(agentId, item.request.seq, revision, readTurnEndLabel(sortedRows, item.request), item.request.floorSeq)
                }
              }
              else if (local !== undefined) {
                setCached(agentId, item.request.seq, local.revision, readMessageLabel(local.message))
              }
              else if (row === undefined) {
                setCached(agentId, item.request.seq, fetchedMessageRevision(undefined), emptyLabelRead())
              }
              else {
                setCached(agentId, item.request.seq, fetchedMessageRevision(row), readMessageLabel(row))
              }
            }
            releaseToken(item)
          }
        })
        offset += served
      }
    }
    finally {
      // Defensive: ensure no claimed token can ever leak if anything unexpected throws.
      for (let i = offset; i < pending.length; i++)
        releaseToken(pending[i]!)
    }
  }

  /**
   * Drop cached labels (and fence in-flight fetches) for `seqs`, plus any cached
   * turn-end label whose `(floorSeq, seq]` window includes one of those sequences.
   */
  function invalidate(agentId: string, seqs: Iterable<bigint>): void {
    const list = Array.from(seqs).filter(seq => seq > 0n)
    if (list.length === 0)
      return
    const bucket = buckets.get(agentId)
    batch(() => {
      const affected = new Set<string>()
      for (const seq of list) {
        const key = seq.toString()
        inflight.delete(cacheKey(agentId, seq))
        if (bucket?.entries.delete(key))
          affected.add(key)
      }
      if (bucket !== undefined) {
        for (const [key, entry] of bucket.entries) {
          if (entry.floorSeq === undefined)
            continue
          for (const seq of list) {
            if (seq > entry.floorSeq && seq <= entry.seq) {
              bucket.entries.delete(key)
              inflight.delete(cacheKey(agentId, entry.seq))
              affected.add(key)
              break
            }
          }
        }
        for (const key of affected)
          bumpBucketKey(bucket, key)
      }
    })
  }

  /** Drop cached labels and in-flight fetches for sequences strictly above `ceilingSeq`. */
  function invalidateAbove(agentId: string, ceilingSeq: bigint): void {
    const bucket = buckets.get(agentId)
    const prefix = cachePrefix(agentId)
    batch(() => {
      for (const k of inflight.keys()) {
        if (!k.startsWith(prefix))
          continue
        const rawSeq = k.slice(prefix.length)
        if (/^\d+$/.test(rawSeq) && BigInt(rawSeq) > ceilingSeq)
          inflight.delete(k)
      }
      if (bucket !== undefined) {
        for (const [key, entry] of bucket.entries) {
          if (entry.seq > ceilingSeq) {
            bucket.entries.delete(key)
            bumpBucketKey(bucket, key)
          }
        }
      }
    })
  }

  /** Drop every cached landmark label and in-flight fetch fence for `agentId`. */
  function forget(agentId: string): void {
    const bucket = buckets.get(agentId)
    buckets.delete(agentId)
    const prefix = cachePrefix(agentId)
    for (const k of inflight.keys()) {
      if (k.startsWith(prefix))
        inflight.delete(k)
    }
    if (bucket !== undefined) {
      bucket.entries.clear()
      batch(() => {
        for (const [, setVersion] of bucket.signals.values())
          setVersion(version => version + 1)
      })
    }
  }

  return {
    get,
    warm,
    invalidate,
    invalidateAbove,
    forget,
  }
}
