import type { BranchChanges } from './branchChanges'
import type { RepoGitStore, RepoKey } from './repoGit'
import type { GitBranchChange } from '~/generated/proto/leapmux/v1/git_pb'
import type { ReviewChanged } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { Code } from '@connectrpc/connect'
import { onCleanup } from 'solid-js'
import { createStore, produce, reconcile } from 'solid-js/store'
import { workerGit } from '~/api/workerRpc'
import { ChannelError } from '~/lib/channelError'
import { createStableContext } from '~/lib/createStableContext'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { detectFlavor, join, relativeUnder, toPosixSeparators } from '~/lib/paths'
import { repoKeyParts } from './repoGit'

const log = createLogger('reviewMarks.store')

/** How many checkouts load at a time. */
const MAX_LOADS = 4

/** `changed` is a file that changed after the user viewed it. */
export type FileReviewState = 'viewed' | 'changed' | 'unviewed'

export interface ReviewSummary {
  files: number
  viewed: number
  /** The added and the deleted lines of the files that are not viewed. */
  unreviewedLines: number
}

/** The viewed files of a branch, by path. The value is the blob that the user viewed, or '' for a deletion. */
type Marks = Record<string, string>

/** The absolute path of a file of a checkout, on the Worker. */
export function fileOfCheckout(key: RepoKey, file: string): string {
  const { path } = repoKeyParts(key)
  return join([path, ...file.split('/')], detectFlavor(path))
}

/** The path of a file inside its checkout, as Git writes it, or undefined for a file outside. */
export function fileInCheckout(key: RepoKey, absolutePath: string): string | undefined {
  const { path } = repoKeyParts(key)
  const flavor = detectFlavor(path)
  const relative = relativeUnder(absolutePath, path, flavor)
  if (!relative)
    return undefined
  return flavor === 'posix'
    ? relative
    : toPosixSeparators(relative)
}

/**
 * Viewed-file review marks for each Git checkout with an open tab. The Worker
 * stores marks per repository branch so another device and `leapmux git review`
 * stay in sync, and `refresh` reloads marks on `ReviewChanged` events.
 */
export function createReviewMarksStore(repoGit: Pick<RepoGitStore, 'branches'>) {
  const [marks, setMarks] = createStore<Record<RepoKey, Marks>>({})
  const [settled, setSettled] = createStore<Record<RepoKey, boolean>>({})
  /** The checkouts whose marks this store keeps up to date. */
  const followed = new Set<RepoKey>()
  /** Counts the changes of this browser, because a load that started before one does not hold it. */
  const changes = new Map<RepoKey, number>()

  const reload = createKeyedReload<RepoKey>(async (key, current) => {
    const { workerId, path } = repoKeyParts(key)
    const before = changes.get(key)
    try {
      const marked = await workerGit.listReviewMarks(workerId, { path })
      if (!current() || !followed.has(key) || changes.get(key) !== before)
        return
      setMarks(key, reconcile(Object.fromEntries(marked.marks.map(mark => [mark.filePath, mark.reviewedBlobOid]))))
      setSettled(key, true)
    }
    catch (error) {
      // The last answer stays. The next event of the files loads marks again.
      if (current() && followed.has(key))
        setSettled(key, true)
      log.debug('cannot read the review marks of a branch', { path, error })
    }
  }, MAX_LOADS)

  onCleanup(repoGit.branches.listen({
    onLoad(key) {
      followed.add(key)
      void reload.request(key)
    },
    onDrop(key) {
      followed.delete(key)
      reload.drop(key)
      changes.delete(key)
      setMarks(produce((all) => {
        delete all[key]
      }))
      setSettled(produce((all) => {
        delete all[key]
      }))
    },
  }))

  /**
   * Read the review marks of a Worker again. `changed` is the repository that
   * the Worker says changed, from this app, another device, or the command line.
   * Without it, the app may have missed a signal, so it reloads every followed checkout.
   */
  function refresh(workerId: string, changed?: Pick<ReviewChanged, 'repoRoot'>): void {
    for (const key of followed) {
      if (repoKeyParts(key).workerId !== workerId)
        continue
      const repoRoot = repoGit.branches.get(key)?.repoRoot
      // The repository is not known before the first list of its files.
      if (!changed || !changed.repoRoot || !repoRoot || repoRoot === changed.repoRoot)
        void reload.request(key)
    }
  }

  /** Apply a change that the Worker confirmed, and then read what else changed meanwhile. */
  function confirmed(key: RepoKey, apply: () => void): void {
    if (!followed.has(key))
      return
    changes.set(key, (changes.get(key) ?? 0) + 1)
    apply()
    void reload.request(key)
  }

  /** The blob that the user viewed, `''` for a deletion, or undefined without a mark. */
  const viewedBlobOf = (key: RepoKey, file: string): string | undefined => marks[key]?.[file]

  /** Whether `listReviewMarks` has settled at least once (success or error) for `key`. */
  const marksSettled = (key: RepoKey): boolean => Boolean(settled[key])

  function stateOf(key: RepoKey, file: Pick<GitBranchChange, 'path' | 'blobOid'>): FileReviewState {
    const viewed = viewedBlobOf(key, file.path)
    if (viewed === undefined)
      return 'unviewed'
    // Both are empty for a file whose deletion the user viewed.
    return viewed === file.blobOid
      ? 'viewed'
      : 'changed'
  }

  function summaryOf(key: RepoKey, branch: BranchChanges | undefined = repoGit.branches.get(key)): ReviewSummary {
    const summary: ReviewSummary = { files: 0, viewed: 0, unreviewedLines: 0 }
    for (const file of branch?.files ?? []) {
      summary.files++
      if (stateOf(key, file) === 'viewed')
        summary.viewed++
      else
        summary.unreviewedLines += file.linesAdded + file.linesDeleted
    }
    return summary
  }

  /**
   * The lines that the user can still review. Nobody can mark a file on a detached HEAD, so its lines
   * are no debt that a review can clear.
   */
  function reviewableLinesOf(key: RepoKey): number {
    return repoGit.branches.get(key)?.branch
      ? summaryOf(key).unreviewedLines
      : 0
  }

  /**
   * Mark a file as viewed, or remove its mark. `blobOid` is the content that the user saw, and the
   * Worker refuses the mark when the file differs from it.
   */
  async function setViewed(key: RepoKey, file: string, blobOid: string, viewed: boolean): Promise<void> {
    try {
      const { mark } = await workerGit.markFileReviewed(repoKeyParts(key).workerId, {
        path: fileOfCheckout(key, file),
        reviewed: viewed,
        expectedBlobOid: viewed
          ? blobOid
          : '',
      })
      confirmed(key, () => setMarks(produce((all) => {
        const marked = all[key] ??= {}
        if (mark)
          marked[file] = mark.reviewedBlobOid
        else
          delete marked[file]
      })))
    }
    catch (error) {
      // The list is older than the file, so load it, and the user sees the new state.
      if (error instanceof ChannelError && error.source === 'rpc' && error.code === Code.Aborted)
        void repoGit.branches.load(key)
      throw error
    }
  }

  return {
    stateOf,
    summaryOf,
    reviewableLinesOf,
    viewedBlobOf,
    marksSettled,
    setViewed,
    refresh,
  }
}

export type ReviewMarksStore = ReturnType<typeof createReviewMarksStore>

export const ReviewMarksContext = createStableContext<ReviewMarksStore>('stores/reviewMarks')
