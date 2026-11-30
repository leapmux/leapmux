import type { Landmark, LandmarksStore } from './chatLandmarks'
import { workerAgent } from '~/api/workerRpc'
import { landmarkFromProto } from './chatLandmarks'

// ---------------------------------------------------------------------------
// Landmark seeder (the seed-race machine)
//
// Owns the per-agent machine that seeds an agent's transcript landmarks from
// the backend ListLandmarks RPC and keeps re-seeding until the snapshot
// "sticks". The race-fencing sibling of createLandmarksStore.
// ---------------------------------------------------------------------------

export const MAX_LANDMARK_SEED_ATTEMPTS = 3
export const LANDMARK_SEED_RETRY_DELAY_MS = 250
export const MAX_LANDMARK_SEED_RESCHEDULES = 5

/** Dependencies the seeder needs from the store: the landmarks data store, and an optional RPC override. */
export interface LandmarkSeederDeps {
  /** The landmarks data store this seeder seeds/reseeds (createLandmarksStore). */
  landmarks: LandmarksStore
  /**
   * The ListLandmarks RPC. Optional: defaults to the real RPC, and is resolved lazily inside
   * `load` (never at construction) so building the store stays free of the RPC surface.
   */
  listLandmarks?: typeof workerAgent.listLandmarks
}

/**
 * The transcript landmark seeder: the seed-race state machine behind the store's public
 * `loadLandmarks`.
 */
export function createLandmarkSeeder(deps: LandmarkSeederDeps) {
  const { landmarks } = deps

  const seedEpoch = new Map<string, number>()
  let seedEpochSeq = 0
  const seedRetryTimers = new Map<string, ReturnType<typeof setTimeout>>()
  const clearSeedRetry = (agentId: string) => {
    const timer = seedRetryTimers.get(agentId)
    if (timer === undefined)
      return
    clearTimeout(timer)
    seedRetryTimers.delete(agentId)
  }

  async function load(workerId: string, agentId: string, watchSignal?: AbortSignal, rescheduleDepth = 0) {
    const listLandmarks = deps.listLandmarks ?? workerAgent.listLandmarks
    clearSeedRetry(agentId)
    if (!workerId || watchSignal?.aborted)
      return
    const epoch = ++seedEpochSeq
    seedEpoch.set(agentId, epoch)
    let revision = landmarks.liveRevision(agentId)

    const scheduleRetry = (reason: string) => {
      if (seedEpoch.get(agentId) !== epoch || watchSignal?.aborted)
        return
      if (rescheduleDepth + 1 >= MAX_LANDMARK_SEED_RESCHEDULES) {
        console.warn('landmarks seed gave up after retries', { agentId, reason, rescheduleDepth })
        return
      }
      console.warn('landmarks seed retry scheduled', { agentId, reason, rescheduleDepth })
      const timer = setTimeout(() => {
        seedRetryTimers.delete(agentId)
        if (seedEpoch.get(agentId) === epoch && !watchSignal?.aborted)
          void load(workerId, agentId, watchSignal, rescheduleDepth + 1)
      }, LANDMARK_SEED_RETRY_DELAY_MS)
      seedRetryTimers.set(agentId, timer)
    }

    try {
      for (let attemptIdx = 0; attemptIdx < MAX_LANDMARK_SEED_ATTEMPTS; attemptIdx++) {
        const attempt = landmarks.beginSeed(agentId)
        try {
          const resp = await listLandmarks(workerId, { agentId }, watchSignal !== undefined
            ? { signal: watchSignal }
            : {})
          if (seedEpoch.get(agentId) !== epoch || watchSignal?.aborted)
            return
          const currentRevision = landmarks.liveRevision(agentId)
          if (currentRevision !== revision) {
            revision = currentRevision
            continue
          }
          const parsed: Landmark[] = []
          for (const item of resp.landmarks) {
            const converted = landmarkFromProto(item)
            if (converted !== undefined)
              parsed.push(converted)
          }
          landmarks.seed(agentId, parsed, resp.minSeq, resp.maxSeq, attempt)
          if (resp.minSeq === undefined || resp.maxSeq === undefined) {
            scheduleRetry(landmarks.get(agentId).loaded
              ? 'reseed range indeterminate'
              : 'first seed range indeterminate')
          }
          return
        }
        finally {
          attempt.end()
        }
      }
      scheduleRetry('live updates kept racing the seed')
    }
    catch (err) {
      if (watchSignal?.aborted)
        return
      console.warn('failed to load landmarks', { agentId, err })
      scheduleRetry('list landmarks rpc failed')
    }
  }

  function forget(agentId: string) {
    clearSeedRetry(agentId)
    seedEpoch.delete(agentId)
  }

  return { load, forget }
}
