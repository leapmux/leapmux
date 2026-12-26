import type { ArtifactGroupLeafSelection } from './artifactGroupData'
import type { StorageAccount } from '~/lib/browserStorage'
import { createSignal } from 'solid-js'
import { onStorageAccountChange, storageAccountId } from '~/lib/browserStorage'

export interface PendingGroupLeafSelection {
  selection: ArtifactGroupLeafSelection
  /** Distinguishes two requests for the same artifact, such as two clicks on one thumbnail. */
  nonce: number
  /** The account of the request. Another account never sees it, also before the listener below runs. */
  account: StorageAccount | null
}

// The selection is a request to a view and not a property of the tab. It therefore
// stays in this browser and never enters the tab payload, which every client reads.
const [pending, setPending] = createSignal<ReadonlyMap<string, PendingGroupLeafSelection>>(new Map())
let nonce = 0

/** The artifact that the group tab has to show next. A reader tracks later requests. */
export function pendingGroupLeafSelection(tabId: string): PendingGroupLeafSelection | undefined {
  const entry = pending().get(tabId)
  return entry?.account === storageAccountId()
    ? entry
    : undefined
}

/** Ask a group tab, open or not mounted yet, to show one artifact. */
export function requestGroupLeafSelection(tabId: string, selection: ArtifactGroupLeafSelection): void {
  setPending(current => new Map(current).set(tabId, { selection, nonce: ++nonce, account: storageAccountId() }))
}

/** Remove the request of a tab. With `consumed`, a newer request stays. */
export function clearGroupLeafSelection(tabId: string, consumed?: PendingGroupLeafSelection): void {
  setPending((current) => {
    const entry = current.get(tabId)
    if (entry === undefined || (consumed !== undefined && entry.nonce !== consumed.nonce))
      return current
    const next = new Map(current)
    next.delete(tabId)
    return next
  })
}

onStorageAccountChange(() => {
  setPending(new Map())
})
