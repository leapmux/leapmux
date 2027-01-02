import type { Accessor } from 'solid-js'
import type { MemoryTarget } from '~/components/memory/memoryShell'
import type { SearchWorkerOption } from '~/components/search/SearchExperience'
import type { PendingSearchJumps } from '~/components/shell/searchHitTargets'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { FileNavigationRequest } from '~/lib/linkFragments'
import type { WorkspaceDraftComment } from '~/stores/draftComments.store'
import type { TabSubLocation } from '~/stores/navigationHistory.types'
import type { SearchRuntimeContext, SearchStore } from '~/stores/search.store'
import type { FileOpenSource, FileTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createMemo, createSignal, onCleanup, onMount } from 'solid-js'
import { artifactGroupLinkAddress, artifactLinkAddress } from '~/components/artifacts/artifactLinks'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  buildArtifactSearchQuery,
  buildCodeHitOpenPlan,
  extractHighlightQuery,
  memoryTargetFromSearchHit,
} from './searchHitTargets'

export interface SearchPreviousAttemptTarget {
  readonly agentId: string
  readonly workerId: string
  /** The title of the agent that the user sees now. An attempt has no title of its own. */
  readonly agentTitle?: string | undefined
  readonly workingDir?: string | undefined
  readonly targetSeq?: bigint | undefined
  readonly targetMessageId?: string | undefined
  readonly targetPartId?: string | undefined
  readonly targetPartField?: string | undefined
  readonly highlightQuery?: string | undefined
}

export interface SearchAutomationRef {
  readonly automationId: string
  readonly name: string
  readonly workerId: string
  readonly workspaceId: string
}

export interface SearchControllerDeps {
  readonly activeTabId?: () => string | undefined
  readonly searchStore: SearchStore
  readonly pendingSearchJumps: PendingSearchJumps
  readonly isMobileLayout: Accessor<boolean>
  readonly activeWorkspaceId: () => string | null | undefined
  readonly getLocalActiveWorkingDir: () => string | undefined
  readonly workers: () => readonly { readonly id: string, readonly online: boolean }[]
  readonly getWorkerName: (workerId: string) => string | undefined
  readonly allTabs: () => readonly Tab[]
  readonly tabsForWorkspace: (workspaceId: string) => readonly Tab[]
  readonly loadArchivedWorkspaceOfTab: (tabId: string) => Promise<string | undefined>
  readonly locateTabOnHub: (tabId: string) => Promise<string | undefined>
  readonly revealTab: (tab: Tab) => void
  readonly revealChatTarget: (opts: {
    workerId: string
    agentId: string
    seq: bigint
    messageId: string
    partId?: string | undefined
    partField?: string | undefined
    query?: string | undefined
    navigationCause?: 'visit' | 'cycle' | undefined
  }) => Promise<boolean | void>
  readonly openFile: (
    path: string,
    openSource: FileOpenSource | undefined,
    at: { workerId: string, workingDir: string },
    target?: FileNavigationRequest,
  ) => void
  readonly resolveArtifactTargetTileId: (workspaceId: string) => string
  readonly openArtifactGroup: (address: ArtifactGroupAddress, opts: { workerId: string, tileId: string, workspaceId: string, title: string }) => void
  readonly openArtifact: (address: ArtifactAddress, opts: { workerId: string, tileId: string, workspaceId: string, title: string }) => void
  readonly openMemory: (target: MemoryTarget) => void
  readonly showWorkspace: (workspaceId: string) => void
  readonly allDraftComments: () => readonly WorkspaceDraftComment[]
  readonly jumpToDraftComment: (entry: WorkspaceDraftComment) => void
  readonly openDraftsDrawer: () => void
  readonly findAutomation: (automationId: string) => {
    readonly workerId: string
    readonly automation: { readonly name: string, readonly workspaceId: string }
  } | undefined
  readonly openAutomationRuns: (ref: SearchAutomationRef) => void
  readonly editAutomation: (ref: SearchAutomationRef) => void
  readonly closeOverview: () => void
  readonly onAccountEnd: (listener: () => void) => () => void
  readonly navigationHistory?: {
    readonly captureDeparting: () => void
    readonly withCause: <T>(cause: 'visit' | 'cycle', fn: () => T) => T
    readonly withArrivalSubLocation: <T>(tab: Tab, subLocation: TabSubLocation, fn: () => T) => T
  } | undefined
}

/**
 * Owns Global Search orchestration extracted from AppShell:
 * runtime search context wiring, tab/archive/failover resolution,
 * 6-domain hit opening, previous-attempt dialog target state,
 * mobile vs dialog opening, and account-end cleanup.
 */
export function createSearchController(deps: SearchControllerDeps) {
  const [previousAttempt, setPreviousAttempt] = createSignal<SearchPreviousAttemptTarget | undefined>(undefined)

  onCleanup(deps.onAccountEnd(() => {
    setPreviousAttempt(undefined)
  }))

  const workerOptions = createMemo<readonly SearchWorkerOption[]>(() =>
    deps.workers().map(w => ({
      id: w.id,
      label: deps.getWorkerName(w.id) || w.id,
    })),
  )

  const readSearchContext = (wsId = deps.activeWorkspaceId() ?? ''): SearchRuntimeContext => {
    const onlineIds: string[] = []
    const offlineIds: string[] = []
    for (const w of deps.workers()) {
      if (w.online)
        onlineIds.push(w.id)
      else
        offlineIds.push(w.id)
    }
    const workspaceRootsByWorker = new Map<string, string[]>()
    if (wsId) {
      for (const tab of deps.tabsForWorkspace(wsId)) {
        const wid = tab.workerId
        const wd = tab.workingDir?.trim()
        if (!wid || !wd)
          continue
        const list = workspaceRootsByWorker.get(wid) ?? []
        if (!list.includes(wd))
          list.push(wd)
        workspaceRootsByWorker.set(wid, list)
      }
    }
    return {
      activeWorkspaceId: wsId,
      activeWorkingDir: deps.getLocalActiveWorkingDir() ?? '',
      onlineWorkerIds: onlineIds,
      offlineWorkerIds: offlineIds,
      workspaceRootsByWorker,
    }
  }

  onMount(() => {
    onCleanup(deps.searchStore.setContextProvider(readSearchContext))
  })

  const resolveTabForSearch = async (tabId: string): Promise<Tab | undefined> => {
    const existing = deps.allTabs().find(candidate => candidate.id === tabId)
    if (existing)
      return existing
    let targetId = tabId
    const located = await deps.loadArchivedWorkspaceOfTab(targetId).catch(() => undefined)
    if (typeof located === 'string' && located)
      targetId = located
    const afterArchived = deps.allTabs().find(candidate => candidate.id === targetId)
    if (afterArchived)
      return afterArchived
    try {
      const resolvedId = await deps.locateTabOnHub(targetId)
      if (resolvedId && resolvedId !== targetId) {
        targetId = resolvedId
        let successor = deps.allTabs().find(candidate => candidate.id === targetId)
        if (!successor) {
          await deps.loadArchivedWorkspaceOfTab(targetId).catch(() => undefined)
          successor = deps.allTabs().find(candidate => candidate.id === targetId)
        }
        return successor
      }
    }
    catch {
      // Ignore lookup failures; caller falls back gracefully.
    }
    return undefined
  }

  const runWithNavigationCause = <T>(cause: 'visit' | 'cycle', fn: () => T): T => (
    cause === 'cycle' && deps.navigationHistory
      ? deps.navigationHistory.withCause('cycle', fn)
      : fn()
  )

  /** Shows a message of an earlier attempt in its dialog, over the tab that the agent has now. */
  const showAttemptMessage = (
    liveTab: Tab | undefined,
    target: Omit<SearchPreviousAttemptTarget, 'agentTitle' | 'workingDir'>,
    cause: 'visit' | 'cycle' = 'visit',
  ): void => {
    if (liveTab) {
      deps.navigationHistory?.captureDeparting()
      runWithNavigationCause(cause, () => deps.revealTab(liveTab))
    }
    setPreviousAttempt({ ...target, agentTitle: liveTab?.title, workingDir: liveTab?.workingDir })
  }

  const handleOpenHit = (hit: SearchHit, options?: { cause?: 'visit' | 'cycle', query?: string }): void => {
    deps.closeOverview()
    const cause = options?.cause ?? 'visit'
    const query = (options?.query ?? deps.searchStore.rawQuery()).trim()
    const highlightQuery = extractHighlightQuery(query, hit)

    switch (hit.target.case) {
      case 'chat': {
        const chatTarget = hit.target.value
        const attemptTarget = {
          agentId: chatTarget.agentId,
          workerId: hit.workerId,
          targetSeq: chatTarget.seq,
          targetMessageId: chatTarget.messageId,
          targetPartId: hit.locator?.partId || undefined,
          targetPartField: chatTarget.partField || undefined,
          highlightQuery,
        }
        if (chatTarget.isHistoricalAttempt) {
          if (hit.isClosed && !chatTarget.liveAgentId)
            return
          deps.navigationHistory?.captureDeparting()
          void (async () => {
            const liveTab = chatTarget.liveAgentId
              ? await resolveTabForSearch(chatTarget.liveAgentId)
              : undefined
            showAttemptMessage(liveTab, attemptTarget, cause)
          })()
          return
        }
        if (hit.isClosed)
          return
        deps.navigationHistory?.captureDeparting()
        void (async () => {
          const resolved = await resolveTabForSearch(chatTarget.agentId)
          if (resolved && resolved.id !== chatTarget.agentId) {
            showAttemptMessage(resolved, attemptTarget, cause)
            return
          }
          await deps.revealChatTarget({
            workerId: hit.workerId,
            agentId: chatTarget.agentId,
            seq: chatTarget.seq,
            messageId: chatTarget.messageId,
            partId: hit.locator?.partId || undefined,
            partField: chatTarget.partField || undefined,
            query: highlightQuery,
            ...(cause === 'cycle' ? { navigationCause: cause } : {}),
          })
        })()
        return
      }
      case 'code': {
        const plan = buildCodeHitOpenPlan(hit, query, deps.pendingSearchJumps.fileSearchWindow.nextNonce())
        if (!plan)
          return
        deps.navigationHistory?.captureDeparting()
        deps.pendingSearchJumps.fileSearchWindow.set(plan.windowRequest)
        const existingFile = deps.allTabs().find(
          (candidate): candidate is FileTab => candidate.type === TabType.FILE
            && candidate.workerId === hit.workerId
            && candidate.filePath === plan.path,
        )
        const openCodeHit = () => deps.openFile(plan.path, undefined, plan.at, plan.target)
        runWithNavigationCause(cause, () => {
          if (existingFile && plan.target?.lineRange && deps.navigationHistory) {
            deps.navigationHistory.withArrivalSubLocation(
              existingFile,
              {
                kind: 'file',
                filePath: existingFile.filePath,
                lineRange: plan.target.lineRange,
                ...(plan.target.fragment ? { fragment: plan.target.fragment } : {}),
              },
              openCodeHit,
            )
            return
          }
          openCodeHit()
        })
        return
      }
      case 'artifact': {
        const artTarget = hit.target.value
        const wsId = deps.activeWorkspaceId()
        const tileId = wsId ? deps.resolveArtifactTargetTileId(wsId) : ''
        if (!wsId || !tileId)
          return
        deps.navigationHistory?.captureDeparting()
        runWithNavigationCause(cause, () => {
          if (artTarget.isGroup && artTarget.groupId) {
            deps.openArtifactGroup(
              artifactGroupLinkAddress({
                workspaceId: wsId,
                workerId: hit.workerId,
                groupId: artTarget.groupId,
                sourceKind: 'library',
                sourceId: '',
              }),
              { workerId: hit.workerId, tileId, workspaceId: wsId, title: hit.title },
            )
          }
          else if (artTarget.artifactId && artTarget.revisionId) {
            deps.pendingSearchJumps.artifactSearchQuery.set(
              buildArtifactSearchQuery(hit, query, deps.pendingSearchJumps.artifactSearchQuery.nextNonce()),
            )
            deps.openArtifact(
              artifactLinkAddress({
                workspaceId: wsId,
                workerId: hit.workerId,
                artifactId: artTarget.artifactId,
                revisionId: artTarget.revisionId,
                sourceKind: 'library',
                sourceId: '',
              }),
              { workerId: hit.workerId, tileId, workspaceId: wsId, title: hit.title },
            )
          }
        })
        return
      }
      case 'memory': {
        const memTarget = hit.target.value
        deps.navigationHistory?.captureDeparting()
        runWithNavigationCause(cause, () => deps.openMemory(memoryTargetFromSearchHit(memTarget)))
        return
      }
      case 'review': {
        const revTarget = hit.target.value
        deps.navigationHistory?.captureDeparting()
        runWithNavigationCause(cause, () => {
          if (revTarget.workspaceId && revTarget.workspaceId !== deps.activeWorkspaceId())
            deps.showWorkspace(revTarget.workspaceId)
          const existing = deps.allDraftComments().find(
            entry => entry.workerId === hit.workerId && entry.comment.id === revTarget.commentId,
          )
          if (existing) {
            deps.jumpToDraftComment(existing)
            return
          }
          if (revTarget.anchor) {
            const synthesized: WorkspaceDraftComment = {
              workerId: hit.workerId,
              comment: create(ReviewDraftCommentSchema, {
                id: revTarget.commentId,
                workspaceId: revTarget.workspaceId,
                repoRoot: revTarget.repoRoot,
                branchName: revTarget.branch,
                anchor: revTarget.anchor,
                body: hit.snippet.map(s => s.text).join(''),
              }),
            }
            deps.jumpToDraftComment(synthesized)
            return
          }
          deps.openDraftsDrawer()
        })
        return
      }
      case 'automation': {
        const autoTarget = hit.target.value
        deps.navigationHistory?.captureDeparting()
        runWithNavigationCause(cause, () => {
          if (autoTarget.workspaceId && autoTarget.workspaceId !== deps.activeWorkspaceId())
            deps.showWorkspace(autoTarget.workspaceId)
          if (autoTarget.automationId) {
            const known = deps.findAutomation(autoTarget.automationId)
            const ref: SearchAutomationRef = {
              automationId: autoTarget.automationId,
              name: known?.automation.name || hit.title,
              workerId: known?.workerId || hit.workerId,
              workspaceId: known?.automation.workspaceId || autoTarget.workspaceId,
            }
            if (autoTarget.isRun || autoTarget.runId)
              deps.openAutomationRuns(ref)
            else
              deps.editAutomation(ref)
          }
        })
        break
      }
      case undefined:
        break
    }
  }

  const openGlobalSearch = (initialQuery?: string): void => {
    if (deps.isMobileLayout())
      deps.searchStore.openMobile(initialQuery)
    else
      deps.searchStore.openDialog(initialQuery)
  }

  const tabSearches = new Map<string, SearchStore>()
  function registerTab(id: string, store: SearchStore) {
    tabSearches.set(id, store)
    onCleanup(() => {
      if (tabSearches.get(id) === store)
        tabSearches.delete(id)
    })
  }

  const step = (direction: 'stepNextResult' | 'stepPreviousResult') => {
    const store = tabSearches.get(deps.activeTabId?.() ?? '') ?? deps.searchStore
    const hit = store[direction]()
    if (hit)
      handleOpenHit(hit, { cause: 'cycle', query: store.rawQuery() })
  }

  return {
    registerTab,
    previousAttempt,
    clearPreviousAttempt: () => setPreviousAttempt(undefined),
    workerOptions,
    readSearchContext,
    resolveTabForSearch,
    showAttemptMessage,
    handleOpenHit,
    openGlobalSearch,
    stepNextResult: () => step('stepNextResult'),
    stepPreviousResult: () => step('stepPreviousResult'),
  }
}

export type SearchController = ReturnType<typeof createSearchController>
