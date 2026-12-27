/** What a change concerns: some artifacts, a group, or both. */
export interface ArtifactHistoryTarget {
  /** The root group of the tree that changed. */
  groupId?: string | undefined
  artifactIds?: readonly string[] | undefined
}

interface HistoryListener {
  /** Undefined for a listener that wants every change of the Worker. */
  target: ArtifactHistoryTarget | undefined
  refresh: () => void
  queued: boolean
}

const listenersByWorker = new Map<string, Set<HistoryListener>>()

function historyTarget(target: string | ArtifactHistoryTarget | undefined): ArtifactHistoryTarget | undefined {
  return typeof target === 'string'
    ? { artifactIds: [target] }
    : target
}

/** Tell whether two targets share an artifact or a group. An empty ID matches nothing. */
function overlaps(left: ArtifactHistoryTarget, right: ArtifactHistoryTarget): boolean {
  return Boolean(left.groupId && left.groupId === right.groupId)
    || Boolean(left.artifactIds?.some(id => id !== '' && right.artifactIds?.includes(id)))
}

/**
 * Subscribe to changes of artifacts and of groups on a Worker.
 *
 * A string is the ID of one artifact. Pass `undefined` to listen to every change on
 * `workerId`, as the Artifacts section and the Artifacts Library do.
 */
export function onArtifactHistoryChange(
  workerId: string,
  target: string | ArtifactHistoryTarget | undefined,
  refresh: () => void,
): () => void {
  const listeners = listenersByWorker.get(workerId) ?? new Set<HistoryListener>()
  listenersByWorker.set(workerId, listeners)
  const entry: HistoryListener = { target: historyTarget(target), refresh, queued: false }
  listeners.add(entry)
  return () => {
    listeners.delete(entry)
    if (listeners.size === 0 && listenersByWorker.get(workerId) === listeners)
      listenersByWorker.delete(workerId)
  }
}

/**
 * Report a change on a Worker.
 *
 * `undefined` reports that any change can be missing, so it refreshes every listener.
 * An empty target is not the same: it reaches only the listeners of every change.
 */
export function invalidateArtifactHistory(workerId: string, target?: string | ArtifactHistoryTarget): void {
  const listeners = listenersByWorker.get(workerId)
  if (!listeners)
    return
  const changed = historyTarget(target)
  for (const entry of listeners) {
    if (entry.queued || (changed !== undefined && entry.target !== undefined && !overlaps(changed, entry.target)))
      continue
    entry.queued = true
    queueMicrotask(() => {
      entry.queued = false
      if (listeners.has(entry))
        entry.refresh()
    })
  }
}
