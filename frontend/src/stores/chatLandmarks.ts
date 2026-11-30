import type { AgentChatMessage, MessageCompletion, Landmark as ProtoLandmark } from '~/generated/proto/leapmux/v1/agent_pb'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { lowerBoundBySeq } from '~/lib/binarySearch'
import { createPerAgentStore } from './chatPerAgentStore'

// ---------------------------------------------------------------------------
// Landmarks tracker
//
// Owns the per-agent set of transcript landmarks (user prompts, control
// answers, turn ends, subagent reports, compactions, agent errors, and failed
// rows) plus the agent's whole-history seq range. The frontend never holds the
// full conversation (a ~150-message sliding window), so these landmarks -- and
// the min/max range -- come from the backend ListLandmarks RPC (seed) and are
// then kept current incrementally from live events (note / clear / remove),
// exactly as chatLiveTail keeps the true tail. A dropped-beyond-window live
// message still records its landmark, because addMessage calls note BEFORE the
// window drop.
//
// Mirrors chatLiveTail's shape: layers domain reconcilers on a createPerAgentStore
// leaf. The leaf is a whole AgentLandmarks object replaced on every write (never
// mutated in place -- the empty value is shared across unseeded agents).
// ---------------------------------------------------------------------------

export interface Landmark {
  seq: bigint
  /** Effective landmark kind, never UNSPECIFIED. */
  kind: LandmarkKind
  completion: MessageCompletion
  /** Date.parse(created_at), or 0 when unreadable. */
  atMs: number
}

/**
 * The reactive timeline data an agent exposes to the chat view: the landmarks and the
 * effective whole-history seq range the rail's track spans.
 * One named shape shared by the store's `getTimelineData` return and `ChatViewProps.timeline`,
 * so the two can't drift. The range (minSeq/maxSeq) is already window-aware -- the store
 * resolves it via {@link resolveRailRange}, so the view passes it straight through.
 */
export interface ChatTimelineData {
  /** True once the landmarks RPC has seeded this agent (reveals the timeline surfaces). */
  loaded: boolean
  /** Whole-history lowest seq the rail's seq-space track starts at (window-aware). */
  minSeq: bigint
  /** Whole-history highest seq the rail's seq-space track ends at (window-aware). */
  maxSeq: bigint
  /** The landmarks, ascending by seq. */
  landmarks: readonly Landmark[]
}

/** Handle returned by `beginSeed`, tracking sequences cleared while a seed is in flight. */
export interface SeedAttempt {
  end: () => void
}

/** Inputs to {@link resolveRailRange}: the seeded range, the live tail, and the loaded window. */
export interface RailRangeInputs {
  /** RPC-seeded whole-history lowest seq (`AgentLandmarks.minSeq`, lowered live by note). */
  seededMinSeq: bigint
  /** RPC-seeded whole-history highest seq at seed time (`AgentLandmarks.seedMaxSeq`). */
  seedMaxSeq: bigint
  /** liveTail's observed max (0n before liveTail has seen a message). */
  liveMaxSeq: bigint
  /** The loaded window's first and last sequence, or undefined for an empty window. */
  windowFirstSeq: bigint | undefined
  windowLastSeq: bigint | undefined
  /** Whether older messages remain unfetched below the loaded window. */
  hasOlderMessages: boolean
}

/**
 * Resolve the rail's effective whole-history seq range from the seeded range, the live tail,
 * and the loaded window. The SINGLE home for the window-aware min/max rule:
 *
 *  - min: when the oldest page is loaded, the window HEAD is the exact whole-history min, so
 *    the rail's floor tracks a delete of the oldest without waiting for a reseed; otherwise
 *    the RPC-seeded min (older history exists off-window).
 *  - max: liveTail is authoritative once populated -- it rises as the stream grows past the
 *    loaded window AND falls when the tail is deleted -- with the seed max as the pre-liveTail
 *    fallback. But the window TAIL wins when it has outrun both, so the thumb keeps shrinking
 *    as rows persist past the window before liveTail catches up.
 */
export function resolveRailRange(inp: RailRangeInputs): { minSeq: bigint, maxSeq: bigint } {
  const seededOrLiveMax = inp.liveMaxSeq > 0n
    ? inp.liveMaxSeq
    : inp.seedMaxSeq
  return {
    minSeq: !inp.hasOlderMessages
      ? (inp.windowFirstSeq ?? inp.seededMinSeq)
      : inp.seededMinSeq,
    maxSeq: inp.windowLastSeq !== undefined && inp.windowLastSeq > seededOrLiveMax
      ? inp.windowLastSeq
      : seededOrLiveMax,
  }
}

export interface AgentLandmarks {
  /** True once the seed RPC has populated this agent at least once. */
  loaded: boolean
  /** Whole-history lowest seq (0n = empty / unseeded). */
  minSeq: bigint
  /** Whole-history highest seq at seed time (chatLiveTail supersedes it live). */
  seedMaxSeq: bigint
  /** Landmarks, ascending, deduped. */
  landmarks: readonly Landmark[]
}

const EMPTY_LANDMARKS: AgentLandmarks = {
  loaded: false,
  minSeq: 0n,
  seedMaxSeq: 0n,
  landmarks: [],
}

function parseTimestampMs(createdAt: string): number {
  const parsed = Date.parse(createdAt)
  return Number.isNaN(parsed)
    ? 0
    : parsed
}

/** Convert a proto Landmark from ListLandmarks into a store Landmark, or undefined if unusable. */
export function landmarkFromProto(landmark: ProtoLandmark): Landmark | undefined {
  if (landmark.seq <= 0n || landmark.kind === LandmarkKind.UNSPECIFIED)
    return undefined
  return {
    seq: landmark.seq,
    kind: landmark.kind,
    completion: landmark.completion,
    atMs: parseTimestampMs(landmark.createdAt),
  }
}

/** Extract a store Landmark from an AgentChatMessage, or undefined if it has no landmark. */
export function landmarkOfMessage(
  message: Pick<AgentChatMessage, 'seq' | 'landmarkKind' | 'completion' | 'createdAt'>,
): Landmark | undefined {
  if (message.seq <= 0n || message.landmarkKind === LandmarkKind.UNSPECIFIED)
    return undefined
  return {
    seq: message.seq,
    kind: message.landmarkKind,
    completion: message.completion,
    atMs: parseTimestampMs(message.createdAt),
  }
}

function landmarksEqual(a: Landmark, b: Landmark): boolean {
  return a.seq === b.seq
    && a.kind === b.kind
    && a.completion === b.completion
    && a.atMs === b.atMs
}

/**
 * Insert or replace `landmark` keeping `landmarks` ascending by seq. Returns the SAME array
 * reference when an equal landmark is already present (same seq, kind, completion, and atMs),
 * so callers can skip a no-op reactive write. Replaces the entry when a field differs.
 */
export function upsertLandmarkSorted(landmarks: readonly Landmark[], landmark: Landmark): readonly Landmark[] {
  const idx = lowerBoundBySeq(landmarks, landmark.seq)
  const existing = landmarks[idx]
  if (existing !== undefined && existing.seq === landmark.seq) {
    if (landmarksEqual(existing, landmark))
      return landmarks
    const next = landmarks.slice()
    next[idx] = { ...landmark }
    return next
  }
  const next = landmarks.slice()
  next.splice(idx, 0, { ...landmark })
  return next
}

/**
 * Remove the landmark at `seq`. Returns the SAME array reference when `seq` is absent,
 * so callers can skip a no-op reactive write.
 */
export function removeLandmarkAt(landmarks: readonly Landmark[], seq: bigint): readonly Landmark[] {
  const idx = lowerBoundBySeq(landmarks, seq)
  if (idx >= landmarks.length || landmarks[idx]?.seq !== seq)
    return landmarks
  const next = landmarks.slice()
  next.splice(idx, 1)
  return next
}

/** Ascending, deduped copy of a seeded landmarks list (defensive against a mis-ordered RPC). */
function normalizeSeed(landmarks: readonly Landmark[], dropped?: ReadonlySet<bigint>): Landmark[] {
  let alreadySorted = true
  for (let i = 1; i < landmarks.length; i++) {
    const prev = landmarks[i - 1]
    const cur = landmarks[i]
    if (prev === undefined || cur === undefined)
      break
    if (prev.seq > cur.seq) {
      alreadySorted = false
      break
    }
  }
  const sorted = alreadySorted
    ? landmarks
    : [...landmarks].sort((a, b) => (a.seq < b.seq
        ? -1
        : a.seq > b.seq
          ? 1
          : 0))
  const out: Landmark[] = []
  for (const landmark of sorted) {
    if (landmark.seq <= 0n || landmark.kind === LandmarkKind.UNSPECIFIED)
      continue
    if (dropped !== undefined && dropped.has(landmark.seq))
      continue
    if (out.length > 0 && out[out.length - 1]?.seq === landmark.seq)
      continue
    out.push({
      seq: landmark.seq,
      kind: landmark.kind,
      completion: landmark.completion,
      atMs: landmark.atMs,
    })
  }
  return out
}

interface InternalSeedAttempt {
  cleared: Set<bigint>
  ended: boolean
}

export function createLandmarksStore() {
  const base = createPerAgentStore<AgentLandmarks>(EMPTY_LANDMARKS)
  // A seed captures this revision before requesting landmarks. Any exact deletion
  // or landmark mutation can invalidate that response.
  const liveRevisions = new Map<string, number>()
  const activeAttempts = new Map<string, Set<InternalSeedAttempt>>()
  const attemptMeta = new WeakMap<SeedAttempt, InternalSeedAttempt>()

  const bump = (agentId: string) => {
    liveRevisions.set(agentId, (liveRevisions.get(agentId) ?? 0) + 1)
  }

  function recordRemoval(agentId: string, current: AgentLandmarks, landmarks: readonly Landmark[]): void {
    if (landmarks !== current.landmarks)
      base.set(agentId, { ...current, landmarks })
    bump(agentId)
  }

  return {
    /** The reactive id -> AgentLandmarks map (read by id for reactivity). */
    get byAgent() {
      return base.byAgent
    },
    /** The landmarks state for an agent (EMPTY_LANDMARKS when unseeded; treat as read-only). */
    get: base.get,
    /** The live landmark revision captured before each seed request. */
    liveRevision(agentId: string): number {
      return liveRevisions.get(agentId) ?? 0
    },
    /**
     * Begin tracking sequences cleared during an in-flight seed request for `agentId`.
     * Call `attempt.end()` on every exit path of the seed request.
     */
    beginSeed(agentId: string): SeedAttempt {
      const internal: InternalSeedAttempt = {
        cleared: new Set(),
        ended: false,
      }
      let set = activeAttempts.get(agentId)
      if (set === undefined) {
        set = new Set()
        activeAttempts.set(agentId, set)
      }
      set.add(internal)
      const handle: SeedAttempt = {
        end() {
          if (internal.ended)
            return
          internal.ended = true
          const currentSet = activeAttempts.get(agentId)
          if (currentSet === undefined)
            return
          currentSet.delete(internal)
          if (currentSet.size === 0)
            activeAttempts.delete(agentId)
        },
      }
      attemptMeta.set(handle, internal)
      return handle
    },
    /**
     * Replace cached landmarks with the worker's snapshot. Drops any sequences cleared
     * during `attempt` so a stale snapshot cannot restore a landmark that a later row
     * update removed. An indeterminate range retains the known endpoints.
     */
    seed(
      agentId: string,
      landmarks: readonly Landmark[],
      minSeq: bigint | undefined,
      maxSeq: bigint | undefined,
      attempt?: SeedAttempt,
    ) {
      const cur = base.get(agentId)
      const internal = attempt !== undefined
        ? attemptMeta.get(attempt)
        : undefined
      const dropped = internal !== undefined && internal.cleared.size > 0
        ? internal.cleared
        : undefined
      base.set(agentId, {
        loaded: cur.loaded || (minSeq !== undefined && maxSeq !== undefined),
        minSeq: minSeq !== undefined
          ? minSeq
          : cur.minSeq,
        seedMaxSeq: maxSeq !== undefined
          ? maxSeq
          : cur.seedMaxSeq,
        landmarks: normalizeSeed(landmarks, dropped),
      })
    },
    /**
     * Record a live message's landmark. Ignores invalid sequences and UNSPECIFIED kinds.
     * Removes the sequence from every active seed attempt's cleared set. Upserts via
     * upsertLandmarkSorted, lowers minSeq if needed, and bumps liveRevision only on a
     * real change.
     */
    note(agentId: string, landmark: Landmark): void {
      if (landmark.seq <= 0n || landmark.kind === LandmarkKind.UNSPECIFIED)
        return
      const attempts = activeAttempts.get(agentId)
      if (attempts !== undefined) {
        for (const attempt of attempts)
          attempt.cleared.delete(landmark.seq)
      }
      const cur = base.get(agentId)
      const nextLandmarks = upsertLandmarkSorted(cur.landmarks, landmark)
      const nextMin = cur.minSeq === 0n || landmark.seq < cur.minSeq
        ? landmark.seq
        : cur.minSeq
      if (nextLandmarks === cur.landmarks && nextMin === cur.minSeq)
        return
      base.set(agentId, { ...cur, minSeq: nextMin, landmarks: nextLandmarks })
      bump(agentId)
    },
    /**
     * Clear a landmark at `seq` when an existing row updated and lost its landmark kind.
     * Records `seq` on every active seed attempt for `agentId`. Only mutates the list and
     * bumps liveRevision when a landmark was actually stored at `seq`.
     */
    clear(agentId: string, seq: bigint): void {
      if (seq <= 0n)
        return
      const attempts = activeAttempts.get(agentId)
      if (attempts !== undefined) {
        for (const attempt of attempts)
          attempt.cleared.add(seq)
      }
      const cur = base.get(agentId)
      const nextLandmarks = removeLandmarkAt(cur.landmarks, seq)
      if (nextLandmarks === cur.landmarks)
        return
      base.set(agentId, { ...cur, landmarks: nextLandmarks })
      bump(agentId)
    },
    /** Drop a deleted or moved sequence's landmark and always raise liveRevision. */
    remove(agentId: string, seq: bigint): void {
      if (seq <= 0n)
        return
      const cur = base.get(agentId)
      recordRemoval(agentId, cur, removeLandmarkAt(cur.landmarks, seq))
    },
    /** Remove a validated set of deleted sequences in one pass over cached landmarks. */
    removeSequences(agentId: string, sequences: ReadonlySet<bigint>): void {
      if (sequences.size === 0)
        return
      const cur = base.get(agentId)
      if (sequences.size === 1) {
        recordRemoval(agentId, cur, removeLandmarkAt(cur.landmarks, sequences.values().next().value!))
        return
      }
      const kept = cur.landmarks.filter(landmark => !sequences.has(landmark.seq))
      recordRemoval(agentId, cur, kept.length === cur.landmarks.length
        ? cur.landmarks
        : kept)
    },
    /** Report whether any seed attempt is currently in flight for `agentId`. */
    hasActiveAttempt(agentId: string): boolean {
      const attempts = activeAttempts.get(agentId)
      return attempts !== undefined && attempts.size > 0
    },
    /** Remove every cached landmark matching `includes` and bump liveRevision if any matched. */
    removeMatching(agentId: string, includes: (landmark: Landmark) => boolean): boolean {
      const cur = base.get(agentId)
      const kept = cur.landmarks.filter(landmark => !includes(landmark))
      if (kept.length === cur.landmarks.length)
        return false
      recordRemoval(agentId, cur, kept)
      return true
    },
    /** Drop an agent's landmarks, live-revision counter, and active seed attempts. */
    forget(agentId: string) {
      base.remove(agentId)
      liveRevisions.delete(agentId)
      const attempts = activeAttempts.get(agentId)
      if (attempts !== undefined) {
        for (const attempt of attempts)
          attempt.ended = true
        activeAttempts.delete(agentId)
      }
    },
  }
}

export type LandmarksStore = ReturnType<typeof createLandmarksStore>
