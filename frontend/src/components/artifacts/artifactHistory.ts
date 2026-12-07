interface HistoryListener {
  artifactId: string | undefined
  refresh: () => void
  queued: boolean
}

const listenersByWorker = new Map<string, Set<HistoryListener>>()

/**
 * Subscribe to artifact revision/catalog invalidations on a Worker.
 * Pass `artifactId = undefined` to listen to all artifact changes on `workerId`
 * (used by the Artifacts Sidebar Section and Artifacts Library Tab).
 */
export function onArtifactHistoryChange(
  workerId: string,
  artifactId: string | undefined,
  refresh: () => void,
): () => void {
  const listeners = listenersByWorker.get(workerId) ?? new Set<HistoryListener>()
  listenersByWorker.set(workerId, listeners)
  const entry: HistoryListener = { artifactId, refresh, queued: false }
  listeners.add(entry)
  return () => {
    listeners.delete(entry)
    if (listeners.size === 0 && listenersByWorker.get(workerId) === listeners)
      listenersByWorker.delete(workerId)
  }
}

/** A readiness signal refreshes all visible families (and wildcard catalog subscribers) for the Worker. */
export function invalidateArtifactHistory(workerId: string, artifactId?: string): void {
  const listeners = listenersByWorker.get(workerId)
  if (!listeners)
    return
  for (const entry of listeners) {
    if (entry.queued || (artifactId !== undefined && entry.artifactId !== undefined && entry.artifactId !== artifactId))
      continue
    entry.queued = true
    queueMicrotask(() => {
      entry.queued = false
      if (listeners.has(entry))
        entry.refresh()
    })
  }
}
