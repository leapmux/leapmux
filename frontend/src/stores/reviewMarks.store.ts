import type { BranchChanges } from './branchChanges'
import type { RepoGitStore, RepoKey } from './repoGit'
import type { ClaimReviewDraftCommentsResponse, GitBranchChange, ReviewCommentSide, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { ReviewChanged } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { SendAgentInputRequest } from '~/lib/sendAgentInput'
import { Code, ConnectError } from '@connectrpc/connect'
import { onCleanup } from 'solid-js'
import { createStore, produce, reconcile } from 'solid-js/store'
import { workerGit } from '~/api/workerRpc'
import { ChannelError } from '~/lib/channelError'
import { createStableContext } from '~/lib/createStableContext'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { detectFlavor, join, relativeUnder, toPosixSeparators } from '~/lib/paths'
import { reviewMessage } from '~/lib/reviewMessage'
import { isRefusedInput, sendAgentInput } from '~/lib/sendAgentInput'
import { sleep } from '~/lib/sleep'
import { repoKeyParts } from './repoGit'

const log = createLogger('reviewMarks.store')

/** How many checkouts load at a time. Each load is two small queries on the Worker. */
const MAX_LOADS = 4

/**
 * How long a send can take. It is shorter than the claim of the Worker (`reviewClaimDuration`), so no
 * other device can claim the comments while this one still sends them.
 */
const SEND_TIMEOUT_MS = 45_000

/** The waits before a message goes out again whose answer was lost. */
const SEND_AGAIN_MS = [500, 2000]

/** `changed` is a file that changed after the user viewed it. */
export type FileReviewState = 'viewed' | 'changed' | 'unviewed'

export interface ReviewSummary {
  files: number
  viewed: number
  /** The added and the deleted lines of the files that are not viewed. */
  unreviewedLines: number
}

/** A draft comment before the Worker gives it an ID. */
export interface NewReviewComment {
  filePath: string
  startLine: number
  endLine: number
  side: ReviewCommentSide
  quotedHunk: string
  body: string
}

/** The agent that receives the comments of a review. */
export interface ReviewRecipient {
  agentId: string
  workerId: string
}

/** The viewed files of a branch, by path. The value is the blob that the user viewed, or '' for a deletion. */
type Marks = Record<string, string>

/** A message that an agent has, while the Worker still holds the drafts of its comments. */
interface SentMessage {
  /** The Worker deletes a claimed draft only for its claim. */
  claimId: string
  ids: readonly string[]
  /** Expected revision per draft ID so a delayed delete after claim expiry never removes an edited draft. */
  expectedRevisions: Readonly<Record<string, bigint>>
}

const NO_COMMENTS: readonly ReviewDraftComment[] = []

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
 * The review of each checkout with an open tab: the files that the user viewed, and the comments
 * that the user did not send yet. The Worker holds both for the branch, so another device and
 * `leapmux git review` show the same review, and `refresh` shows their changes at once.
 */
export function createReviewMarksStore(repoGit: Pick<RepoGitStore, 'branches'>) {
  const [marks, setMarks] = createStore<Record<RepoKey, Marks>>({})
  const [comments, setComments] = createStore<Record<RepoKey, ReviewDraftComment[]>>({})
  const [sent, setSent] = createStore<Record<RepoKey, readonly SentMessage[]>>({})
  /** The checkouts whose review this store keeps up to date. */
  const followed = new Set<RepoKey>()
  const sending = new Map<RepoKey, { agentId: string, sent: Promise<number> }>()
  /** Counts the changes of this browser, because a load that started before one does not hold it. */
  const changes = new Map<RepoKey, number>()

  const reload = createKeyedReload<RepoKey>(async (key, current) => {
    const { workerId, path } = repoKeyParts(key)
    const before = changes.get(key)
    try {
      const [marked, drafts] = await Promise.all([
        workerGit.listReviewMarks(workerId, { path }),
        workerGit.listReviewDraftComments(workerId, { path }),
      ])
      if (!current() || !followed.has(key) || changes.get(key) !== before)
        return
      setMarks(key, reconcile(Object.fromEntries(marked.marks.map(mark => [mark.filePath, mark.reviewedBlobOid]))))
      setComments(key, reconcile(drafts.comments, { key: 'id' }))
      const present = new Set(drafts.comments.map(({ id }) => id))
      const undeleted = (sent[key] ?? [])
        .map(({ claimId, ids, expectedRevisions }) => {
          const remaining = ids.filter(id => present.has(id))
          return {
            claimId,
            ids: remaining,
            expectedRevisions: Object.fromEntries(remaining.filter(id => id in expectedRevisions).map(id => [id, expectedRevisions[id]!])),
          }
        })
        .filter(({ ids }) => ids.length > 0)
      setSent(key, undeleted)
      if (undeleted.length > 0)
        void deleteSent(key)
    }
    catch (error) {
      // The last answer stays. The next event of the files loads both again.
      log.debug('cannot read the review of a branch', { path, error })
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
      setComments(produce((all) => {
        delete all[key]
      }))
      // `sent` stays. The checkout can come back before its drafts are gone.
    },
  }))

  /**
   * Read the review of a Worker again. `changed` is the repository that the Worker says has another
   * mark or comment, from this app, another device, or the command line. Without it, the app can have
   * missed such a signal, so it reads the review of each checkout.
   *
   * The signal also states the branch, but the branch of `repoGit.branches` cannot rule a checkout
   * out: it is the previous one while the list of a new branch loads, and after that load failed.
   */
  function refresh(workerId: string, changed?: Pick<ReviewChanged, 'repoRoot'>): void {
    for (const key of followed) {
      if (repoKeyParts(key).workerId !== workerId)
        continue
      const repoRoot = repoGit.branches.get(key)?.repoRoot
      // The repository is not known before the first list of its files.
      if (!changed || !repoRoot || repoRoot === changed.repoRoot)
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

  async function addComment(key: RepoKey, comment: NewReviewComment): Promise<void> {
    const { workerId, path } = repoKeyParts(key)
    const saved = await workerGit.saveReviewDraftComment(workerId, { path, comment })
    const created = saved.comment
    if (created)
      confirmed(key, () => setComments(key, (current = []) => [...current, created]))
  }

  async function deleteComments(
    key: RepoKey,
    ids: readonly string[],
    claimId = '',
    expectedRevisions?: Readonly<Record<string, bigint>>,
  ): Promise<void> {
    await workerGit.deleteReviewDraftComments(repoKeyParts(key).workerId, {
      ids: [...ids],
      claimId,
      ...(expectedRevisions && Object.keys(expectedRevisions).length > 0 ? { expectedRevisions: { ...expectedRevisions } } : {}),
    })
    confirmed(key, () => setComments(key, (current = []) => current.filter(comment => !ids.includes(comment.id))))
  }

  /** The drafts that no agent has yet. */
  function commentsOf(key: RepoKey): readonly ReviewDraftComment[] {
    const drafts = comments[key] ?? NO_COMMENTS
    const done = sent[key] ?? []
    return done.length === 0
      ? drafts
      : drafts.filter(({ id }) => !done.some(({ ids }) => ids.includes(id)))
  }

  /**
   * Delete the drafts that an agent has, and answer whether the Worker deleted all of them. After a
   * failure, the next load of the checkout tries again.
   */
  async function deleteSent(key: RepoKey): Promise<boolean> {
    const deleted = await Promise.all((sent[key] ?? []).map(async ({ claimId, ids, expectedRevisions }) => {
      try {
        await deleteComments(key, ids, claimId, expectedRevisions)
        return true
      }
      catch (error) {
        log.warn('cannot delete the review comments that an agent has', { path: repoKeyParts(key).path, error })
        return false
      }
    }))
    return deleted.every(Boolean)
  }

  /**
   * Put a message into the queue of the agent, and answer whether the queue or the agent has it. After
   * a lost answer, the same message goes out again: the user can write another comment after a failure,
   * and the next message then has another ID, so the agent would get these comments twice.
   */
  async function enqueue(input: SendAgentInputRequest & { signal: AbortSignal }): Promise<boolean> {
    let lost = false
    for (let attempt = 0; ; attempt++) {
      try {
        return (await sendAgentInput(input)).held
      }
      catch (error) {
        // A `ConnectError` comes from the Hub, before anything leaves, such as for an offline Worker.
        lost ||= !(error instanceof ConnectError)
        if (isRefusedInput(error) || !lost)
          throw error
        const wait = SEND_AGAIN_MS[attempt]
        if (wait === undefined || input.signal.aborted)
          throw new Error('The agent can have the comments already, because its answer did not arrive. Send them to the same agent again, which accepts them only once.', { cause: error })
        await sleep(wait)
      }
    }
  }

  /**
   * Send the message of a claim. The input IDs are the same on every device and for each retry, and
   * an agent takes an ID once. So the next ID is only for a message that somebody removed from the
   * queue of the agent.
   */
  async function deliver(agent: ReviewRecipient, { branch, comments: claimed, inputIds }: ClaimReviewDraftCommentsResponse): Promise<void> {
    const message = reviewMessage(branch, claimed)
    const signal = AbortSignal.timeout(SEND_TIMEOUT_MS)
    for (const inputId of inputIds) {
      if (await enqueue({ ...agent, message, mode: 'steer', inputId, signal }))
        return
    }
    throw new Error('Somebody removed this message from the input queue of the agent.')
  }

  async function send(key: RepoKey, agent: ReviewRecipient): Promise<number> {
    const ids = commentsOf(key).map(({ id }) => id)
    if (ids.length === 0)
      return 0
    const { workerId, path } = repoKeyParts(key)
    let claim: ClaimReviewDraftCommentsResponse
    try {
      claim = await workerGit.claimReviewDraftComments(workerId, { path, ids, agentId: agent.agentId })
    }
    catch (error) {
      // The checkout has no branch now, or another device sent or changed the comments. This list is old.
      if (followed.has(key))
        void reload.request(key)
      throw error
    }
    try {
      await deliver(agent, claim)
    }
    catch (error) {
      // The user can send the comments again at once, also to another agent. When this call fails,
      // the claim ends by itself after a minute.
      await workerGit.releaseReviewDraftComments(workerId, { claimId: claim.claimId })
        .catch((failure: unknown) => log.debug('cannot release the review comments', { path, error: failure }))
      throw error
    }
    if (followed.has(key))
      changes.set(key, (changes.get(key) ?? 0) + 1)
    // An earlier message can still wait for the deletion of its drafts.
    const expectedRevisions = Object.fromEntries(claim.comments.map(({ id, revision }) => [id, revision]))
    setSent(key, (earlier = []) => [...earlier, { claimId: claim.claimId, ids, expectedRevisions }])
    // The new count in `changes` drops a load that runs now, and only a deletion that succeeds
    // requests another one. That load tries the deletion once more.
    if (!await deleteSent(key) && followed.has(key))
      void reload.request(key)
    return ids.length
  }

  /**
   * Send the drafts of a branch to an agent as one message, and then delete them. It answers how many
   * the agent has, and it rejects when the agent has none. A second call for the same agent during a
   * send joins it. The Worker refuses another device during that time.
   */
  function sendComments(key: RepoKey, agent: ReviewRecipient): Promise<number> {
    const active = sending.get(key)
    if (active) {
      return active.agentId === agent.agentId
        ? active.sent
        : Promise.reject(new Error('These comments already go to another agent.'))
    }
    const sent = send(key, agent).finally(() => sending.delete(key))
    sending.set(key, { agentId: agent.agentId, sent })
    return sent
  }

  return {
    stateOf,
    summaryOf,
    reviewableLinesOf,
    viewedBlobOf,
    commentsOf,
    setViewed,
    addComment,
    deleteComments,
    sendComments,
    refresh,
  }
}

export type ReviewMarksStore = ReturnType<typeof createReviewMarksStore>

export const ReviewMarksContext = createStableContext<ReviewMarksStore>('stores/reviewMarks')
