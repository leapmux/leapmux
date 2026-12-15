import { generateId } from './id'

export type SyncLane = 'layout' | 'workspaces' | 'sections' | 'prefs' | 'worker-meta' | (string & {})

// Strictly module-memory per page load: never persist in sessionStorage or
// localStorage, because browser tab duplication clones sessionStorage verbatim
// and would cause two live tabs to collide on user_client_acks watermarks.
let tabInstanceId: string | null = null
const laneSeqs = new Map<string, bigint>()

export function getTabInstanceId(): string {
  if (tabInstanceId === null) {
    tabInstanceId = generateId()
  }
  return tabInstanceId
}

export function laneClientId(lane: SyncLane): string {
  return `${getTabInstanceId()}:${lane}`
}

export function nextLaneClientSeq(lane: SyncLane): bigint {
  const next = (laneSeqs.get(lane) ?? 0n) + 1n
  laneSeqs.set(lane, next)
  return next
}

/**
 * Advances the per-lane clientSeq high-water mark so future commands on this
 * tabInstanceId + lane always exceed an authoritative ackedClientSeq watermark.
 */
export function floorLaneClientSeq(lane: SyncLane, minSeq: bigint | number): void {
  let floor: bigint
  if (typeof minSeq === 'bigint') {
    floor = minSeq
  }
  else {
    if (!Number.isFinite(minSeq) || minSeq <= 0)
      return
    floor = BigInt(Math.floor(minSeq))
  }
  const current = laneSeqs.get(lane) ?? 0n
  if (floor > current) {
    laneSeqs.set(lane, floor)
  }
}

/**
 * Test-only helper to rotate the in-memory tabInstanceId between test cases.
 */
export function resetTabInstanceIdForTest(customId?: string): string {
  tabInstanceId = customId ?? generateId()
  laneSeqs.clear()
  return tabInstanceId
}
