interface HistoryListener {
  artifactId: string
  refresh: () => void
  queued: boolean
}

const listenersByWorker = new Map<string, Set<HistoryListener>>()

/** Only mounted, visible viewers subscribe to family invalidations. */
export function onArtifactHistoryChange(workerId: string, artifactId: string, refresh: () => void): () => void {
  const listeners = listenersByWorker.get(workerId) ?? new Set<HistoryListener>()
  listenersByWorker.set(workerId, listeners)
  const entry = { artifactId, refresh, queued: false }
  listeners.add(entry)
  return () => {
    listeners.delete(entry)
    if (listeners.size === 0 && listenersByWorker.get(workerId) === listeners)
      listenersByWorker.delete(workerId)
  }
}

/** A readiness signal refreshes all visible families for the Worker. */
export function invalidateArtifactHistory(workerId: string, artifactId?: string): void {
  const listeners = listenersByWorker.get(workerId)
  if (!listeners)
    return
  for (const entry of listeners) {
    if (entry.queued || (artifactId !== undefined && entry.artifactId !== artifactId))
      continue
    entry.queued = true
    queueMicrotask(() => {
      entry.queued = false
      if (listeners.has(entry))
        entry.refresh()
    })
  }
}
