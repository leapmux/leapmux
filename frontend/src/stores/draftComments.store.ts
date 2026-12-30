import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AttachmentCapabilities } from '~/components/chat/providers/registry'
import type { AgentActivityState, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  ClaimReviewDraftCommentsResponse,
  ReviewDraftAttachment,
  ReviewDraftComment,
  ReviewDraftCommentSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import type { ReviewChanged } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { AgentInputAttachment, SendAgentInputRequest } from '~/lib/sendAgentInput'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { ConnectError } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'
import { workerGit } from '~/api/workerRpc'
import {
  describeUnsupportedAttachment,
  inferAttachmentDetails,
  isAttachmentSupported,
} from '~/components/chat/attachments'
import { providerFor } from '~/components/chat/providers/registry'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import {
  MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM,
  MAX_AGENT_INPUT_ITEM_BYTES,
} from '~/generated/contracts/agent-input'
import { MAX_CHECKOUT_ROOT_PATHS } from '~/generated/contracts/wire'
import { AgentActivityState as AgentActivityStateEnum } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onAccountDataDeleted } from '~/lib/browserStorage'
import { createStableContext } from '~/lib/createStableContext'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { createBudgetedLru } from '~/lib/mapLru'
import { cleanPath, detectFlavor, isAbsolute, join, pathEq, relativeUnder, toPosixSeparators } from '~/lib/paths'
import {
  compareReviewComments,
  partitionReviewCommentChunks,
  reviewMessage,
} from '~/lib/reviewMessage'
import { isRefusedInput, sendAgentInput } from '~/lib/sendAgentInput'
import { sleep } from '~/lib/sleep'
import { utf8ByteLength } from '~/lib/validate'
import { getEditorRef } from '~/stores/editorRef.store'
import { isSteerableAgentTab } from '~/stores/tab.helpers'

const log = createLogger('draftComments.store')

const MAX_LOADS = 4
const MAX_DELETE_RETRIES_PER_WORKER = 3
const SEND_TIMEOUT_MS = 45_000
const SEND_AGAIN_MS = [500, 2000]
const ATTACHMENT_CACHE_MAX_ENTRIES = 32
const ATTACHMENT_CACHE_MAX_BYTES = 20 * 1024 * 1024
const GENERATED_ID_LENGTH = 48

const utf8Encoder = new TextEncoder()

export interface WorkspaceDraftComment {
  workerId: string
  comment: ReviewDraftComment
}

export interface OfflineDraftWorker {
  workerId: string
  workerName: string
  draftCount: number
}

export interface TargetAgentOption {
  agentId: string
  workerId: string
  title: string
  agentProvider: AgentProvider
  branchLabel: string
  workingDir: string
  gitToplevel?: string | undefined
  activityState: AgentActivityState | undefined
  isBusy: boolean
  capabilities: AttachmentCapabilities | undefined
}

export interface DraftCommentsStoreDeps {
  workspaceId: () => string
  isWorkspaceArchived: () => boolean
  tabs: () => readonly Tab[]
  mruTabs?: () => readonly Tab[]
  activeTab: () => Tab | null
  visibleAgentIds: () => ReadonlySet<string>
  onlineWorkerIds: () => ReadonlySet<string>
  workerName?: (workerId: string) => string
  acceptsComposerText: (agentId: string) => boolean
  activityState?: (agentId: string) => AgentActivityState | undefined
  checkoutOf: (source: { workerId?: string | undefined, workingDir?: string | undefined, filePath?: string | undefined, gitToplevel?: string | undefined }) => string
  branchOf?: (workerId: string, workingDir: string) => string | undefined
  repoRootOf?: (workerId: string, workingDir: string) => string | undefined
}

export interface EditDraftCommentPatch {
  body: string
  attachments?: readonly NonNullable<MessageInitShape<typeof ReviewDraftCommentSchema>['attachments']>[number][] | undefined
  keepAttachmentIds?: readonly string[] | undefined
}

interface PendingSentClaim {
  workerId: string
  claimId: string
  ids: readonly string[]
  expectedRevisions: Readonly<Record<string, bigint>>
}

interface AcquiredClaim extends PendingSentClaim {
  comments: readonly ReviewDraftComment[]
  inputIds: readonly string[]
}

function sha256Hex(data: Uint8Array): string {
  return bytesToHex(sha256(data))
}

function deriveId(domain: string, parts: readonly string[]): string {
  let payload = domain
  for (const part of parts) {
    payload += `:${utf8ByteLength(part)}:${part}`
  }
  return sha256Hex(utf8Encoder.encode(payload)).slice(0, GENERATED_ID_LENGTH)
}

/**
 * Derives 3 deterministic 48-char input IDs for a multi-Worker chunk using
 * SHA-256 (`@noble/hashes/sha2.js`, safe on non-HTTPS origins) over `(agentId,
 * message, attachment (filename, mimeType, SHA-256(data)) tuples in canonical
 * wire order)`.
 */
export async function deriveMultiWorkerInputIds(
  agentId: string,
  message: string,
  attachments: readonly AgentInputAttachment[],
): Promise<string[]> {
  const parts: string[] = [agentId, message, String(attachments.length)]
  for (const att of attachments) {
    const dataHash = sha256Hex(att.data ?? new Uint8Array())
    parts.push(att.filename ?? '', att.mimeType ?? '', dataHash)
  }
  return [
    deriveId('leapmux review multi-worker message', [...parts, '1']),
    deriveId('leapmux review multi-worker message', [...parts, '2']),
    deriveId('leapmux review multi-worker message', [...parts, '3']),
  ]
}

function commentFileAnchor(comment: ReviewDraftComment): { filePath: string, workingDir: string } | undefined {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    case 'fileLines':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    case 'fileQuote':
      return { filePath: target.value.filePath, workingDir: target.value.workingDir }
    default:
      return undefined
  }
}

interface MatchFilePathContext {
  checkoutRoot?: string | undefined
  checkoutRepoRoot?: string | undefined
  checkoutBranch?: string | undefined
}

function matchesFilePath(
  comment: ReviewDraftComment,
  absoluteFilePath: string,
  ctx: MatchFilePathContext = {},
): boolean {
  const fileAnchor = commentFileAnchor(comment)
  if (!fileAnchor)
    return false
  const flavor = detectFlavor(absoluteFilePath)
  const cleanTarget = cleanPath(absoluteFilePath, flavor)

  const { checkoutRoot, checkoutRepoRoot, checkoutBranch } = ctx
  if (checkoutBranch && comment.branchName && checkoutBranch !== comment.branchName)
    return false

  // Direct match when filePath is already absolute or matches verbatim.
  if (pathEq(cleanPath(fileAnchor.filePath, flavor), cleanTarget, flavor))
    return true
  if (isAbsolute(fileAnchor.filePath, flavor))
    return false

  const bases: string[] = []
  const addBase = (candidate: string | undefined) => {
    if (candidate && !bases.some(existing => pathEq(cleanPath(existing, flavor), cleanPath(candidate, flavor), flavor)))
      bases.push(candidate)
  }

  if (fileAnchor.workingDir) {
    addBase(fileAnchor.workingDir)
    // Include repoRoot as well when workingDir is inside repoRoot (such as a subdirectory
    // checkout), but not when workingDir points to a separate sibling worktree.
    if (
      comment.repoRoot
      && (pathEq(cleanPath(fileAnchor.workingDir, flavor), cleanPath(comment.repoRoot, flavor), flavor)
        || relativeUnder(cleanPath(fileAnchor.workingDir, flavor), cleanPath(comment.repoRoot, flavor), flavor) !== null)
    ) {
      addBase(comment.repoRoot)
    }
  }
  else if (comment.repoRoot) {
    addBase(comment.repoRoot)
  }

  // Only allow the viewer's checkoutRoot as a base when the comment recorded no scope at all,
  // or when checkoutRoot resolves to the same Git repository as the comment (for example, a CLI
  // comment with empty workingDir viewed from a linked worktree on the same branch).
  if (checkoutRoot) {
    const cleanCheckout = cleanPath(checkoutRoot, flavor)
    const noCommentScope = !fileAnchor.workingDir && !comment.repoRoot
    const resolvedRoot = checkoutRepoRoot || checkoutRoot
    const sameRepo = Boolean(comment.repoRoot)
      && pathEq(cleanPath(resolvedRoot, flavor), cleanPath(comment.repoRoot, flavor), flavor)
    const sameWorkingDir = Boolean(fileAnchor.workingDir)
      && pathEq(cleanCheckout, cleanPath(fileAnchor.workingDir, flavor), flavor)
    if (noCommentScope || sameWorkingDir || (sameRepo && !fileAnchor.workingDir)) {
      addBase(checkoutRoot)
    }
    else if (sameRepo && fileAnchor.workingDir && checkoutBranch && comment.branchName && checkoutBranch === comment.branchName) {
      addBase(checkoutRoot)
    }
  }

  for (const base of bases) {
    const rel = relativeUnder(cleanTarget, base, flavor)
    if (rel) {
      const normalizedRel = flavor === 'posix' ? rel : toPosixSeparators(rel)
      const anchorNorm = toPosixSeparators(fileAnchor.filePath)
      if (flavor === 'win32'
        ? normalizedRel.toLowerCase() === anchorNorm.toLowerCase()
        : normalizedRel === anchorNorm) {
        return true
      }
    }
    const joined = join([base, ...toPosixSeparators(fileAnchor.filePath).split('/')], flavor)
    if (pathEq(cleanPath(joined, flavor), cleanTarget, flavor))
      return true
  }
  return false
}

/**
 * Unified workspace-scoped Draft Comments store: aggregates universal draft
 * comments across every online Worker participating in the active workspace,
 * manages on-demand attachment downloads, resolves writable target agents, and
 * orchestrates auto-chunked multi-Worker claim/send/delete flows.
 */
export function createDraftCommentsStore(deps: DraftCommentsStoreDeps) {
  const [draftsByWorker, setDraftsByWorker] = createStore<Record<string, ReviewDraftComment[]>>({})
  const [pendingSent, setPendingSent] = createStore<Record<string, readonly PendingSentClaim[]>>({})
  /** Per-overlay anchor resolution map: `overlayKey -> commentId -> moved` (`true` = unresolved, `false` = resolved). */
  const [overlayAnchors, setOverlayAnchors] = createStore<Record<string, Record<string, boolean>>>({})
  const [selectedTargetAgentId, setSelectedTargetAgentId] = createSignal<string | undefined>(undefined)
  const [sending, setSending] = createSignal(false)

  /** Incremented on every workspace switch and account clear to discard stale RPC replies. */
  let workspaceGeneration = 0
  let lastWorkspaceId = untrack(deps.workspaceId)
  let activeSend: { targetAgentId: string, promise: Promise<number> } | undefined

  /** Capped LRU cache for downloaded attachment bytes (`workerId:commentId:attachmentId`). */
  const attachmentCache = createBudgetedLru<string, ReviewDraftAttachment>({
    maxEntries: ATTACHMENT_CACHE_MAX_ENTRIES,
    maxCost: ATTACHMENT_CACHE_MAX_BYTES,
    cost: (_key, att) => att.data.byteLength,
  })

  /** Counts local mutations per Worker so older in-flight list replies do not overwrite them. */
  const localChanges = new Map<string, number>()
  /** Caps automatic reload-triggered delete retries per Worker on persistent failure. */
  const deleteRetries = new Map<string, number>()
  /** Tracks Workers with an in-flight deleteSentForWorker call to avoid duplicate concurrent deletes. */
  const activeDeletes = new Set<string>()
  /** Suppresses immediate delete retry on the single reload spawned right after a delete failure. */
  const skipDeleteRetryOnReload = new Set<string>()

  function isCurrentGeneration(gen: number): boolean {
    return gen === workspaceGeneration
  }

  function clearAttachmentCache(commentId?: string): void {
    if (!commentId) {
      attachmentCache.clear()
      return
    }
    attachmentCache.deleteWhere(key => key.includes(`:${commentId}:`))
  }

  function cacheAttachment(key: string, att: ReviewDraftAttachment): void {
    if (att.data.byteLength > ATTACHMENT_CACHE_MAX_BYTES)
      return
    attachmentCache.set(key, att)
  }

  function reportOverlayAnchors(overlayKey: string, states: ReadonlyMap<string, boolean>): void {
    if (states.size === 0) {
      if (overlayKey in overlayAnchors)
        setOverlayAnchors(overlayKey, undefined!)
      return
    }
    const next: Record<string, boolean> = {}
    for (const [id, moved] of states)
      next[id] = moved
    setOverlayAnchors(overlayKey, reconcile(next))
  }

  function clearOverlayAnchors(overlayKey: string): void {
    if (overlayKey in overlayAnchors)
      setOverlayAnchors(overlayKey, undefined!)
  }

  function isAnchorMoved(commentId: string): boolean {
    let anyMoved = false
    for (const key of Object.keys(overlayAnchors)) {
      const state = overlayAnchors[key]?.[commentId]
      if (state === false)
        return false
      if (state === true)
        anyMoved = true
    }
    return anyMoved
  }

  const workspaceTabs = createMemo(() => {
    const wsId = deps.workspaceId()
    if (!wsId)
      return []
    return deps.tabs().filter(tab => tab.workspaceId === wsId)
  })

  const checkoutPathsByWorker = createMemo(() => {
    const map = new Map<string, string[]>()
    const seenPerWorker = new Map<string, Set<string>>()
    for (const tab of workspaceTabs()) {
      const workerId = tab.workerId
      if (!workerId)
        continue
      let list = map.get(workerId)
      let seen = seenPerWorker.get(workerId)
      if (!list) {
        list = []
        seen = new Set()
        map.set(workerId, list)
        seenPerWorker.set(workerId, seen)
      }
      const candidate = deps.checkoutOf(tab) || tab.workingDir || ''
      if (candidate && !seen!.has(candidate) && list.length < MAX_CHECKOUT_ROOT_PATHS) {
        seen!.add(candidate)
        list.push(candidate)
      }
    }
    return map
  })

  const reload = createKeyedReload<string>(async (workerId, current) => {
    const wsId = untrack(deps.workspaceId)
    if (!wsId || !untrack(deps.onlineWorkerIds).has(workerId))
      return
    const gen = workspaceGeneration
    const before = localChanges.get(workerId) ?? 0
    const checkoutPaths = untrack(() => checkoutPathsByWorker().get(workerId) ?? [])
    try {
      const resp = await workerGit.listReviewDraftComments(workerId, {
        workspaceId: wsId,
        checkoutPaths: [...checkoutPaths],
      })
      if (!current() || !isCurrentGeneration(gen) || (localChanges.get(workerId) ?? 0) !== before)
        return
      setDraftsByWorker(workerId, reconcile(resp.comments, { key: 'id' }))

      // Reconcile pending sent deletions against what the Worker still holds for this workspace,
      // keeping claims belonging to other workspaces intact so switching back never resurfaces them.
      const skipRetry = skipDeleteRetryOnReload.delete(workerId)
      const present = new Set(resp.comments.map(c => c.id))
      const existingClaims = pendingSent[workerId] ?? []
      if (existingClaims.length > 0 && !skipRetry && !activeDeletes.has(workerId)) {
        const hasPendingForPresent = existingClaims.some(entry => entry.ids.some(id => present.has(id)))
        if (hasPendingForPresent && (deleteRetries.get(workerId) ?? 0) < MAX_DELETE_RETRIES_PER_WORKER) {
          void deleteSentForWorker(workerId)
        }
      }
    }
    catch (error) {
      log.debug('cannot list workspace draft comments', { workerId, wsId, error })
    }
  }, MAX_LOADS)

  function resetWorkspaceState(nextWorkspaceId: string, opts: { clearPendingSent: boolean }): void {
    workspaceGeneration++
    lastWorkspaceId = nextWorkspaceId
    localChanges.clear()
    deleteRetries.clear()
    skipDeleteRetryOnReload.clear()
    clearAttachmentCache()
    setSelectedTargetAgentId(undefined)
    reload.clear()
    setDraftsByWorker(reconcile({}))
    if (opts.clearPendingSent)
      setPendingSent(reconcile({}))
    setOverlayAnchors(reconcile({}))
  }

  function clearAll(): void {
    resetWorkspaceState('', { clearPendingSent: true })
  }

  onCleanup(onAccountDataDeleted(clearAll))

  // Reload whenever active workspace, participating online workers, or checkout paths change.
  createEffect(() => {
    const wsId = deps.workspaceId()
    const online = deps.onlineWorkerIds()
    const pathsMap = checkoutPathsByWorker()

    if (wsId !== lastWorkspaceId) {
      resetWorkspaceState(wsId, { clearPendingSent: false })
    }
    if (!wsId)
      return

    for (const workerId of pathsMap.keys()) {
      if (online.has(workerId))
        void reload.request(workerId)
    }
  })

  function refresh(workerId: string, changed?: Pick<ReviewChanged, 'repoRoot' | 'workspaceId'>): void {
    const wsId = untrack(deps.workspaceId)
    if (!wsId || !untrack(deps.onlineWorkerIds).has(workerId))
      return
    if (changed) {
      const matchesWs = Boolean(changed.workspaceId) && changed.workspaceId === wsId
      const hasRepoRoot = Boolean(changed.repoRoot)
      const paths = untrack(() => checkoutPathsByWorker().get(workerId) ?? [])
      const matchesRepo = hasRepoRoot && (
        paths.length === 0
        || paths.some((p) => {
          const root = deps.repoRootOf?.(workerId, p)
          return !root || root === changed.repoRoot
        })
      )
      if (changed.workspaceId && !matchesWs && !matchesRepo)
        return
      if (!changed.workspaceId && hasRepoRoot && !matchesRepo)
        return
    }
    else {
      // Full reconnect/bootstrap refresh: reset retry cap and retry any pending sent deletions.
      deleteRetries.delete(workerId)
      skipDeleteRetryOnReload.delete(workerId)
      if ((pendingSent[workerId]?.length ?? 0) > 0)
        void deleteSentForWorker(workerId)
    }
    skipDeleteRetryOnReload.delete(workerId)
    void reload.request(workerId)
  }

  function hiddenSentIds(workerId: string): ReadonlySet<string> {
    const claims = pendingSent[workerId]
    if (!claims || claims.length === 0)
      return new Set()
    const set = new Set<string>()
    for (const claim of claims) {
      for (const id of claim.ids)
        set.add(id)
    }
    return set
  }

  const allDrafts = createMemo<WorkspaceDraftComment[]>(() => {
    const result: WorkspaceDraftComment[] = []
    for (const workerId of Object.keys(draftsByWorker)) {
      const list = draftsByWorker[workerId]
      if (!list || list.length === 0)
        continue
      const hidden = hiddenSentIds(workerId)
      for (const comment of list) {
        if (!hidden.has(comment.id))
          result.push({ workerId, comment })
      }
    }
    return result.toSorted((a, b) => compareReviewComments(a.comment, b.comment))
  })

  const draftCount = createMemo(() => allDrafts().length)

  function draftsForFile(workerId: string, filePath: string, checkoutRoot?: string): WorkspaceDraftComment[] {
    const checkoutRepoRoot = checkoutRoot ? deps.repoRootOf?.(workerId, checkoutRoot) : undefined
    const checkoutBranch = checkoutRoot ? deps.branchOf?.(workerId, checkoutRoot) : undefined
    return allDrafts().filter(entry =>
      entry.workerId === workerId
      && matchesFilePath(entry.comment, filePath, { checkoutRoot, checkoutRepoRoot, checkoutBranch }),
    )
  }

  function draftsForArtifact(workerId: string, artifactId: string, revisionId?: string): WorkspaceDraftComment[] {
    return allDrafts().filter((entry) => {
      if (entry.workerId !== workerId)
        return false
      const target = entry.comment.anchor?.target
      if (target?.case !== 'artifact')
        return false
      if (target.value.artifactId !== artifactId)
        return false
      return revisionId === undefined || target.value.artifactRevisionId === revisionId
    })
  }

  function draftsForChat(workerId: string, agentId: string): WorkspaceDraftComment[] {
    return allDrafts().filter((entry) => {
      if (entry.workerId !== workerId)
        return false
      const target = entry.comment.anchor?.target
      return target?.case === 'chatMessage' && target.value.agentId === agentId
    })
  }

  const offlineDraftWorkers = createMemo<OfflineDraftWorker[]>(() => {
    const online = deps.onlineWorkerIds()
    const counts = new Map<string, number>()
    for (const entry of allDrafts()) {
      if (!online.has(entry.workerId))
        counts.set(entry.workerId, (counts.get(entry.workerId) ?? 0) + 1)
    }
    return [...counts.entries()].map(([workerId, count]) => ({
      workerId,
      workerName: deps.workerName?.(workerId) || workerId,
      draftCount: count,
    }))
  })

  async function getAttachment(
    workerId: string,
    commentId: string,
    attachmentId: string,
  ): Promise<ReviewDraftAttachment> {
    const cacheKey = `${workerId}:${commentId}:${attachmentId}`
    const cached = attachmentCache.get(cacheKey)
    if (cached)
      return cached
    const gen = workspaceGeneration
    const resp = await workerGit.getReviewDraftAttachment(workerId, { commentId, attachmentId })
    if (!resp.attachment)
      throw new Error('The attachment does not exist.')
    if (isCurrentGeneration(gen))
      cacheAttachment(cacheKey, resp.attachment)
    return resp.attachment
  }

  function markLocalChange(workerId: string): void {
    localChanges.set(workerId, (localChanges.get(workerId) ?? 0) + 1)
  }

  async function saveComment(
    workerId: string,
    req: {
      path?: string
      comment: MessageInitShape<typeof ReviewDraftCommentSchema>
      keepAttachmentIds?: readonly string[]
      isUpdate: boolean
    },
  ): Promise<ReviewDraftComment> {
    const gen = workspaceGeneration
    const resp = await workerGit.saveReviewDraftComment(workerId, {
      path: req.path ?? '',
      comment: req.comment,
      ...(req.keepAttachmentIds !== undefined ? { keepAttachmentIds: [...req.keepAttachmentIds] } : {}),
    })
    if (!resp.comment)
      throw new Error(req.isUpdate ? 'The Worker returned no updated comment.' : 'The Worker returned no saved comment.')
    const saved = resp.comment
    if (isCurrentGeneration(gen)) {
      if (req.isUpdate)
        clearAttachmentCache(saved.id)
      markLocalChange(workerId)
      setDraftsByWorker(workerId, (current: readonly ReviewDraftComment[] = []) => (
        current.some(c => c.id === saved.id)
          ? current.map(c => c.id === saved.id ? saved : c)
          : [...current, saved]
      ))
      void reload.request(workerId)
    }
    return saved
  }

  async function addComment(
    workerId: string,
    req: { path?: string, comment: MessageInitShape<typeof ReviewDraftCommentSchema> },
  ): Promise<ReviewDraftComment> {
    const wsId = deps.workspaceId()
    return saveComment(workerId, {
      ...(req.path !== undefined ? { path: req.path } : {}),
      comment: {
        ...req.comment,
        workspaceId: req.comment.workspaceId ?? wsId,
      },
      isUpdate: false,
    })
  }

  async function updateComment(
    workerId: string,
    req: {
      path?: string
      comment: MessageInitShape<typeof ReviewDraftCommentSchema>
      keepAttachmentIds?: string[]
    },
  ): Promise<ReviewDraftComment> {
    return saveComment(workerId, {
      ...(req.path !== undefined ? { path: req.path } : {}),
      comment: req.comment,
      keepAttachmentIds: req.keepAttachmentIds ?? [],
      isUpdate: true,
    })
  }

  async function editComment(
    workerId: string,
    existing: ReviewDraftComment,
    patch: EditDraftCommentPatch,
  ): Promise<ReviewDraftComment> {
    const fallbackPath = existing.workspaceId
      ? ''
      : (existing.repoRoot || commentFileAnchor(existing)?.workingDir || '')
    return saveComment(workerId, {
      path: fallbackPath,
      comment: {
        id: existing.id,
        workspaceId: existing.workspaceId,
        repoRoot: existing.repoRoot,
        branchName: existing.branchName,
        anchor: existing.anchor,
        quotedHunk: existing.quotedHunk,
        body: patch.body,
        attachments: patch.attachments ? [...patch.attachments] : [],
      },
      keepAttachmentIds: patch.keepAttachmentIds ?? [],
      isUpdate: true,
    })
  }

  async function deleteComment(workerId: string, id: string): Promise<void> {
    const gen = workspaceGeneration
    await workerGit.deleteReviewDraftComments(workerId, { ids: [id] })
    if (isCurrentGeneration(gen)) {
      clearAttachmentCache(id)
      markLocalChange(workerId)
      setDraftsByWorker(workerId, (current = []) => current.filter(c => c.id !== id))
      void reload.request(workerId)
    }
  }

  // ---------------------------------------------------------------------------
  // Target Agent Directory
  // ---------------------------------------------------------------------------

  const isWritableAgent = (tab: Tab): tab is AgentTab => {
    if (tab.type !== TabType.AGENT)
      return false
    if (!tab.workerId || !deps.onlineWorkerIds().has(tab.workerId))
      return false
    if (!isSteerableAgentTab(tab))
      return false
    if (!deps.acceptsComposerText(tab.id))
      return false
    if (getEditorRef(tab.id)?.writable() === false)
      return false
    return true
  }

  const writableAgents = createMemo<TargetAgentOption[]>(() => {
    if (deps.isWorkspaceArchived())
      return []
    const wsId = deps.workspaceId()
    if (!wsId)
      return []
    const ordered = (deps.mruTabs?.() ?? deps.tabs()).filter(tab => tab.workspaceId === wsId)
    const out: TargetAgentOption[] = []
    for (const tab of ordered) {
      if (!isWritableAgent(tab))
        continue
      const workerId = tab.workerId!
      const provider = tab.agentProvider
      const workingDir = tab.workingDir ?? ''
      const title = tab.title?.trim() || agentProviderLabel(provider)
      const activity = deps.activityState?.(tab.id)
      const isBusy = activity === AgentActivityStateEnum.WORKING
        || activity === AgentActivityStateEnum.WAITING_FOR_USER
      const branchLabel = deps.branchOf?.(workerId, workingDir) ?? ''
      out.push({
        agentId: tab.id,
        workerId,
        title,
        agentProvider: provider ?? 0,
        branchLabel,
        workingDir,
        gitToplevel: tab.gitToplevel,
        activityState: activity,
        isBusy,
        capabilities: provider !== undefined ? providerFor(provider)?.configuration?.attachments : undefined,
      })
    }
    return out
  })

  function resolvedTargetAgent(source?: { workerId?: string | undefined, workingDir?: string | undefined, gitToplevel?: string | undefined }): TargetAgentOption | undefined {
    const options = writableAgents()
    if (options.length === 0)
      return undefined

    const chosenId = selectedTargetAgentId()
    if (chosenId) {
      const explicit = options.find(opt => opt.agentId === chosenId)
      if (explicit)
        return explicit
    }

    const active = deps.activeTab()
    if (active && active.type === TabType.AGENT) {
      const activeMatch = options.find(opt => opt.agentId === active.id)
      if (activeMatch)
        return activeMatch
    }

    const refSource = source ?? (active
      ? {
          workerId: active.workerId,
          workingDir: active.workingDir,
          filePath: active.type === TabType.FILE ? active.filePath : undefined,
          gitToplevel: active.gitToplevel,
        }
      : undefined)
    const refWorkerId = refSource?.workerId
    const refCheckout = refWorkerId ? deps.checkoutOf(refSource!) : ''
    if (refWorkerId && refCheckout) {
      const visible = deps.visibleAgentIds()
      const flavor = detectFlavor(refCheckout)
      const cleanRef = cleanPath(refCheckout, flavor)
      const sameCheckoutVisible = options.find(opt =>
        visible.has(opt.agentId)
        && opt.workerId === refWorkerId
        && pathEq(cleanPath(deps.checkoutOf({ workerId: opt.workerId, workingDir: opt.workingDir, gitToplevel: opt.gitToplevel }), flavor), cleanRef, flavor),
      )
      if (sameCheckoutVisible)
        return sameCheckoutVisible
    }

    return options[0]
  }

  function summarizeAttachmentDetails(drafts: readonly WorkspaceDraftComment[]) {
    const unique = new Map<string, ReturnType<typeof inferAttachmentDetails>>()
    for (const { comment } of drafts) {
      for (const att of comment.attachments) {
        const bytes = att.data.byteLength > 0 || att.sizeBytes === 0n ? att.data : undefined
        const details = inferAttachmentDetails(att.filename, att.mimeType, bytes)
        const key = `${details.kind}\0${details.mimeType}`
        if (!unique.has(key))
          unique.set(key, details)
      }
    }
    return [...unique.values()]
  }

  const allDraftsAttachmentDetails = createMemo(() => summarizeAttachmentDetails(allDrafts()))

  function unsupportedAttachmentsFor(
    target: TargetAgentOption,
    drafts?: readonly WorkspaceDraftComment[],
  ): string[] {
    const detailsList = drafts === undefined || drafts === allDrafts()
      ? allDraftsAttachmentDetails()
      : summarizeAttachmentDetails(drafts)
    if (detailsList.length === 0)
      return []
    const warnings = new Set<string>()
    for (const details of detailsList) {
      if (!isAttachmentSupported(details.kind, target.capabilities, details.mimeType)) {
        warnings.add(describeUnsupportedAttachment(details.kind, target.title, target.capabilities))
      }
    }
    return [...warnings]
  }

  // ---------------------------------------------------------------------------
  // Multi-Worker Auto-Chunked Send
  // ---------------------------------------------------------------------------

  async function deleteSentForWorker(workerId: string): Promise<boolean> {
    if (activeDeletes.has(workerId))
      return false
    const gen = workspaceGeneration
    const entries = [...(pendingSent[workerId] ?? [])]
    if (entries.length === 0)
      return true
    activeDeletes.add(workerId)
    try {
      const succeededClaimIds = new Set<string>()
      const results = await Promise.all(entries.map(async ({ claimId, ids, expectedRevisions }) => {
        try {
          await workerGit.deleteReviewDraftComments(workerId, {
            ids: [...ids],
            claimId,
            ...(Object.keys(expectedRevisions).length > 0 ? { expectedRevisions: { ...expectedRevisions } } : {}),
          })
          succeededClaimIds.add(claimId)
          for (const id of ids)
            clearAttachmentCache(id)
          if (isCurrentGeneration(gen)) {
            markLocalChange(workerId)
            setDraftsByWorker(workerId, (current = []) => current.filter(c => !ids.includes(c.id)))
          }
          return true
        }
        catch (error) {
          log.warn('cannot delete sent draft comments', { workerId, error })
          return false
        }
      }))

      if (succeededClaimIds.size > 0) {
        setPendingSent(workerId, (current = []) => current.filter(entry => !succeededClaimIds.has(entry.claimId)))
      }
      const allSucceeded = results.every(Boolean)
      if (allSucceeded) {
        deleteRetries.delete(workerId)
        skipDeleteRetryOnReload.delete(workerId)
        if (isCurrentGeneration(gen))
          void reload.request(workerId)
        return true
      }
      const retries = (deleteRetries.get(workerId) ?? 0) + 1
      deleteRetries.set(workerId, retries)
      if (isCurrentGeneration(gen)) {
        skipDeleteRetryOnReload.add(workerId)
        void reload.request(workerId)
      }
      return false
    }
    finally {
      activeDeletes.delete(workerId)
    }
  }

  async function enqueueWithRetry(input: SendAgentInputRequest & { signal: AbortSignal }): Promise<boolean> {
    let lost = false
    for (let attempt = 0; ; attempt++) {
      try {
        return (await sendAgentInput(input)).held
      }
      catch (error) {
        lost ||= !(error instanceof ConnectError)
        if (isRefusedInput(error) || !lost)
          throw error
        const wait = SEND_AGAIN_MS[attempt]
        if (wait === undefined || input.signal.aborted) {
          throw new Error(
            'The agent may already have these comments because its reply did not arrive. Send them to the same agent again; it accepts each message only once.',
            { cause: error },
          )
        }
        await sleep(wait)
      }
    }
  }

  async function deliverChunk(
    target: Pick<TargetAgentOption, 'agentId' | 'workerId'>,
    message: string,
    attachments: readonly AgentInputAttachment[],
    inputIds: readonly string[],
  ): Promise<void> {
    const signal = AbortSignal.timeout(SEND_TIMEOUT_MS)
    for (const inputId of inputIds) {
      if (await enqueueWithRetry({
        agentId: target.agentId,
        workerId: target.workerId,
        message,
        attachments,
        mode: 'steer',
        inputId,
        signal,
      })) {
        return
      }
    }
    throw new Error('Somebody removed this message from the input queue of the agent.')
  }

  function sendDrafts(
    target: Pick<TargetAgentOption, 'agentId' | 'workerId'>,
    ids?: readonly string[],
  ): Promise<number> {
    if (deps.isWorkspaceArchived())
      return Promise.reject(new Error('Unarchive this workspace before sending draft comments.'))
    if (activeSend) {
      if (!ids && activeSend.targetAgentId === target.agentId)
        return activeSend.promise
      return Promise.reject(new Error('Draft comments are already being sent.'))
    }

    const gen = workspaceGeneration
    const wsId = deps.workspaceId()
    const currentDrafts = allDrafts()
    const idFilter = ids ? new Set(ids) : undefined
    const selected = idFilter
      ? currentDrafts.filter(entry => idFilter.has(entry.comment.id))
      : currentDrafts
    if (selected.length === 0)
      return Promise.resolve(0)

    // Refuse sending when any owning Worker of the selected drafts is offline.
    const online = deps.onlineWorkerIds()
    const offlineNames = new Set<string>()
    for (const entry of selected) {
      if (!online.has(entry.workerId))
        offlineNames.add(deps.workerName?.(entry.workerId) || entry.workerId)
    }
    if (offlineNames.size > 0) {
      return Promise.reject(new Error(`Cannot send draft comments while Worker is offline: ${[...offlineNames].join(', ')}.`))
    }

    const workerByCommentId = new Map<string, string>()
    for (const entry of selected)
      workerByCommentId.set(entry.comment.id, entry.workerId)

    const chunks = partitionReviewCommentChunks(selected.map(entry => entry.comment))
    const acquiredClaims: AcquiredClaim[] = []
    const affectedWorkers = new Set<string>()

    setSending(true)
    const run = (async (): Promise<number> => {
      try {
        interface PreparedChunk {
          message: string
          attachments: AgentInputAttachment[]
          inputIds: readonly string[]
        }

        // Claim and validate every chunk upfront before delivering chunk 1 so a validation or
        // concurrency failure on a later chunk aborts cleanly with zero partial deliveries.
        const partCount = chunks.length
        const preparedChunks: PreparedChunk[] = []
        for (let i = 0; i < chunks.length; i++) {
          const chunk = chunks[i]!
          const part = partCount > 1 ? { index: i + 1, count: partCount } : undefined

          const byWorker = new Map<string, string[]>()
          for (const comment of chunk) {
            const wId = workerByCommentId.get(comment.id)!
            affectedWorkers.add(wId)
            const list = byWorker.get(wId) ?? []
            list.push(comment.id)
            byWorker.set(wId, list)
          }

          const claimSettled = await Promise.allSettled([...byWorker.entries()].map(async ([wId, workerCommentIds]) => {
            const checkoutPaths = untrack(() => checkoutPathsByWorker().get(wId) ?? [])
            const claimResp: ClaimReviewDraftCommentsResponse = await workerGit.claimReviewDraftComments(wId, {
              workspaceId: wsId,
              checkoutPaths: [...checkoutPaths],
              ids: workerCommentIds,
              agentId: target.agentId,
              partIndex: part ? part.index : 0,
              partCount: part ? part.count : 0,
            })
            const expectedRevisions = Object.fromEntries(claimResp.comments.map(c => [c.id, c.revision]))
            const acquired: AcquiredClaim = {
              workerId: wId,
              claimId: claimResp.claimId,
              ids: workerCommentIds,
              expectedRevisions,
              comments: claimResp.comments,
              inputIds: claimResp.inputIds,
            }
            return acquired
          }))

          const chunkClaims: AcquiredClaim[] = []
          let firstClaimError: unknown
          for (const res of claimSettled) {
            if (res.status === 'fulfilled') {
              acquiredClaims.push(res.value)
              chunkClaims.push(res.value)
            }
            else if (firstClaimError === undefined) {
              firstClaimError = res.reason
            }
          }
          if (firstClaimError !== undefined)
            throw firstClaimError

          const claimedSorted = chunkClaims
            .flatMap(c => c.comments)
            .toSorted(compareReviewComments)
          const message = reviewMessage(claimedSorted, part)
          const attachments: AgentInputAttachment[] = []
          let totalAttachmentBytes = 0
          for (const comment of claimedSorted) {
            for (const att of comment.attachments) {
              totalAttachmentBytes += att.data.byteLength
              attachments.push({
                filename: att.filename,
                mimeType: att.mimeType,
                data: att.data,
              })
            }
          }

          if (attachments.length > MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM) {
            throw new Error(`Chunk exceeds the ${MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM} attachment limit.`)
          }
          if (utf8ByteLength(message) + totalAttachmentBytes > MAX_AGENT_INPUT_ITEM_BYTES) {
            throw new Error('Chunk exceeds the 10 MiB input limit.')
          }

          const inputIds = chunkClaims.length === 1
            ? chunkClaims[0]!.inputIds
            : await deriveMultiWorkerInputIds(target.agentId, message, attachments)

          preparedChunks.push({ message, attachments, inputIds })
        }

        // Deliver chunks sequentially in canonical part order.
        for (const prepared of preparedChunks) {
          await deliverChunk(target, prepared.message, prepared.attachments, prepared.inputIds)
        }

        // Every chunk succeeded: record pendingSent (even across workspace switches) and delete on each owning Worker.
        const claimsByWorker = new Map<string, PendingSentClaim[]>()
        for (const claim of acquiredClaims) {
          const list = claimsByWorker.get(claim.workerId) ?? []
          list.push({
            workerId: claim.workerId,
            claimId: claim.claimId,
            ids: claim.ids,
            expectedRevisions: claim.expectedRevisions,
          })
          claimsByWorker.set(claim.workerId, list)
        }
        for (const [wId, list] of claimsByWorker.entries()) {
          if (isCurrentGeneration(gen))
            markLocalChange(wId)
          setPendingSent(wId, (earlier = []) => [...earlier, ...list])
        }
        await Promise.all([...claimsByWorker.keys()].map(async (wId) => {
          await deleteSentForWorker(wId)
        }))
        return selected.length
      }
      catch (error) {
        await Promise.allSettled(acquiredClaims.map(claim =>
          workerGit.releaseReviewDraftComments(claim.workerId, { claimId: claim.claimId })
            .catch((releaseErr: unknown) => log.debug('cannot release draft comment claim', { workerId: claim.workerId, error: releaseErr })),
        ))
        if (isCurrentGeneration(gen)) {
          for (const wId of affectedWorkers)
            void reload.request(wId)
        }
        throw error
      }
      finally {
        activeSend = undefined
        setSending(false)
      }
    })()

    activeSend = { targetAgentId: target.agentId, promise: run }
    return run
  }

  return {
    allDrafts,
    draftCount,
    draftsForFile,
    draftsForArtifact,
    draftsForChat,
    offlineDraftWorkers,
    getAttachment,
    addComment,
    updateComment,
    editComment,
    deleteComment,
    writableAgents,
    selectedTargetAgentId,
    setSelectedTargetAgentId,
    resolvedTargetAgent,
    unsupportedAttachmentsFor,
    sending,
    sendDrafts,
    reportOverlayAnchors,
    clearOverlayAnchors,
    isAnchorMoved,
    refresh,
    clearAll,
  }
}

export type DraftCommentsStore = ReturnType<typeof createDraftCommentsStore>

export const DraftCommentsContext = createStableContext<DraftCommentsStore>('stores/draftComments')
