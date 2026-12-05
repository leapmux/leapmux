interface HistoryListener {
  artifactId: string
  refresh: () => void
}

const listenersByWorker = new Map<string, Set<HistoryListener>>()

/** Only mounted, visible viewers subscribe to family invalidations. */
export function onArtifactHistoryChange(workerId: string, artifactId: string, refresh: () => void): () => void {
  const listeners = listenersByWorker.get(workerId) ?? new Set<HistoryListener>()
  listenersByWorker.set(workerId, listeners)
  const entry = { artifactId, refresh }
  listeners.add(entry)
  return () => {
    listeners.delete(entry)
    if (listeners.size === 0)
      listenersByWorker.delete(workerId)
  }
}

/** A readiness signal refreshes all visible families for the Worker. */
export function invalidateArtifactHistory(workerId: string, artifactId?: string): void {
  for (const entry of [
    ...(listenersByWorker.get(workerId) ?? []),
  ]) {
    if (artifactId === undefined || entry.artifactId === artifactId)
      entry.refresh()
  }
}
