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
 * Test-only helper to rotate the in-memory tabInstanceId between test cases.
 */
export function resetTabInstanceIdForTest(customId?: string): string {
  tabInstanceId = customId ?? generateId()
  laneSeqs.clear()
  return tabInstanceId
}
