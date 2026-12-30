import type { RepoKey } from './repoGit'
import type { GitBranchChange } from '~/generated/proto/leapmux/v1/git_pb'
import { ConnectError } from '@connectrpc/connect'
import { createEffect, on, untrack } from 'solid-js'
import { createStore, produce, reconcile } from 'solid-js/store'
import { workerGit } from '~/api/workerRpc'
import { formatErrorMessage } from '~/lib/errors'
import { branchRef } from '~/lib/gitRefs'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { repoKeyParts } from './repoGit'
import { reviewBaseOf, reviewBases, setReviewBase } from './reviewBases'

const log = createLogger('branchChanges')

/**
 * How many checkouts load at a time. Each load runs three Git commands on the Worker, and the start
 * of the app asks for every checkout with an open tab.
 */
const MAX_LOADS = 4

/** What a branch changes since its merge base, committed or not. */
export interface BranchChanges {
  /** The shared root of the repository. Empty before the first answer. */
  repoRoot: string
  /** Empty while HEAD is detached, and before the first answer. {@link isHeadDetached} tells them apart. */
  branch: string
  /** The base of `files`. Empty until the Worker resolved the default base. */
  baseRef: string
  /** The base that the user chose for this load, as a full ref. Empty for the default base. */
  chosenBase: string
  /** What the default base was in the last answer that used it. Empty before the first one. */
  defaultBaseRef: string
  /** Ordered by path. */
  files: GitBranchChange[]
  /** The Worker cut the list. */
  truncated: boolean
  /** Why the last load failed. The other fields then hold the last answer for the same base. */
  error: string
}

/** Another part of the review state of a checkout, which loads at the same moments. */
export interface BranchLoadListener {
  onLoad: (key: RepoKey) => void
  /** Nothing shows the checkout any more. */
  onDrop: (key: RepoKey) => void
}

/** Before the first answer. A new object each time, because the store changes its list in place. */
function noChanges(): BranchChanges {
  return { repoRoot: '', branch: '', baseRef: '', chosenBase: '', defaultBaseRef: '', files: [], truncated: false, error: '' }
}

/**
 * Whether the last list says that the checkout has no branch. A list that failed leaves the branch
 * unknown, which is no detached HEAD. The Worker then decides about each request.
 */
export function isHeadDetached(changes: BranchChanges | undefined): boolean {
  return changes !== undefined && !changes.branch && !changes.error
}

/** Whether the checkout lists its branches, and the ref is not among them. */
async function isBranchGone(workerId: string, path: string, ref: string): Promise<boolean> {
  try {
    const { branches } = await workerGit.listGitBranches(workerId, { path })
    return !branches.some(branch => branchRef(branch) === ref)
  }
  catch {
    return false
  }
}

export function createBranchChanges(currentBranchOf?: (key: RepoKey) => string | undefined) {
  const [changes, setChanges] = createStore<Record<RepoKey, BranchChanges>>({})
  /** The followed checkouts, with the base of the last request for each one. */
  const watched = new Map<RepoKey, string>()
  const listeners = new Set<BranchLoadListener>()

  const reload = createKeyedReload<RepoKey>(async (key, current) => {
    const { workerId, path } = repoKeyParts(key)
    const chosenBase = reviewBaseOf(key)
    try {
      const { repoRoot, branch, baseRef, files, truncated } = await workerGit.listGitBranchChanges(workerId, { path, baseRef: chosenBase })
      if (!current())
        return
      const defaultBaseRef = chosenBase
        ? changes[key]?.defaultBaseRef ?? ''
        : baseRef
      setChanges(key, reconcile({ repoRoot, branch, baseRef, chosenBase, defaultBaseRef, files, truncated, error: '' }, { key: 'path' }))
    }
    catch (error) {
      const gone = chosenBase !== '' && await isBranchGone(workerId, path, chosenBase)
      if (!current())
        return
      if (gone) {
        // Somebody deleted the chosen branch. The change of the choice loads the checkout again.
        if (reviewBaseOf(key) === chosenBase)
          setReviewBase(key, '')
        return
      }
      log.debug('cannot list the changes of a branch', { path, error })
      const last = changes[key] ?? noChanges()
      const currentBranch = currentBranchOf?.(key)
      const branchChanged = currentBranch !== undefined && last.branch !== '' && currentBranch !== last.branch
      setChanges(key, {
        ...last,
        // The files of another base or branch would answer a question that nobody asked.
        ...(last.chosenBase === chosenBase && !branchChanged
          ? {}
          : {
              ...(branchChanged ? { branch: currentBranch } : {}),
              baseRef: chosenBase,
              chosenBase,
              files: [],
              truncated: false,
            }),
        error: error instanceof ConnectError
          ? error.rawMessage
          : formatErrorMessage(error),
      })
    }
  }, MAX_LOADS)

  function request(key: RepoKey): Promise<void> {
    watched.set(key, untrack(() => reviewBaseOf(key)))
    return reload.request(key)
  }

  // Another tab of the browser can change a choice also.
  createEffect(on(reviewBases, () => {
    for (const [key, base] of watched) {
      if (reviewBaseOf(key) !== base)
        void request(key)
    }
  }, { defer: true }))

  /** Load the changes of a followed checkout again. For another checkout, it does nothing. */
  function load(key: RepoKey): Promise<void> {
    if (!watched.has(key))
      return Promise.resolve()
    for (const listener of listeners)
      listener.onLoad(key)
    return request(key)
  }

  function drop(key: RepoKey): void {
    watched.delete(key)
    reload.drop(key)
    setChanges(produce((all) => {
      delete all[key]
    }))
    for (const listener of listeners)
      listener.onDrop(key)
  }

  return {
    get: (key: RepoKey): BranchChanges | undefined => changes[key],
    load,
    /** Follow exactly these checkouts. A new one loads at once. */
    watch(keys: ReadonlySet<RepoKey>): void {
      for (const key of watched.keys()) {
        if (!keys.has(key))
          drop(key)
      }
      for (const key of keys) {
        if (watched.has(key))
          continue
        watched.set(key, '')
        void load(key)
      }
    },
    listen(listener: BranchLoadListener): () => void {
      listeners.add(listener)
      return () => void listeners.delete(listener)
    },
    clear(): void {
      for (const key of [...watched.keys()])
        drop(key)
    },
  }
}
