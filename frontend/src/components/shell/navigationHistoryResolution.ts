import type { Accessor } from 'solid-js'
import type { ArchivedWorkspacesStore } from '~/stores/archivedWorkspaces.store'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { NavigationHistoryStore } from '~/stores/navigationHistory.store'
import type { HistoryEntry, HistoryTarget, TabSubLocation } from '~/stores/navigationHistory.types'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { createMemo } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'

export interface ResolvedNavigationHistoryItem {
  visitId: string
  entry: HistoryEntry
  title: string
  detail?: string | undefined
  workspaceName?: string | undefined
  tabType?: TabType | undefined
  tab?: Tab | undefined
  kind: HistoryTarget['kind']
  section: 'forward' | 'current' | 'back'
}

export interface ResolvedNavigationHistoryList {
  forward: ResolvedNavigationHistoryItem[]
  current: ResolvedNavigationHistoryItem | undefined
  back: ResolvedNavigationHistoryItem[]
}

export function formatHistoryItemDetail(
  item: Pick<ResolvedNavigationHistoryItem, 'workspaceName' | 'detail'>,
): string | undefined {
  const parts = [item.workspaceName, item.detail].filter((part): part is string => Boolean(part))
  return parts.length > 0
    ? parts.join(' \u00B7 ')
    : undefined
}

export function formatHistorySubLocationDetail(sub: TabSubLocation | undefined): string | undefined {
  if (!sub)
    return undefined
  switch (sub.kind) {
    case 'chat':
      return undefined
    case 'file': {
      if (sub.lineRange) {
        return sub.lineRange.startLine === sub.lineRange.endLine
          ? `Line ${sub.lineRange.startLine}`
          : `Lines ${sub.lineRange.startLine}\u2013${sub.lineRange.endLine}`
      }
      if (sub.fragment)
        return `#${sub.fragment}`
      return undefined
    }
    case 'artifact-group': {
      if (sub.headingId)
        return `#${sub.headingId}`
      if (sub.selection.kind === 'folder')
        return sub.selection.relativePath || 'Gallery'
      return undefined
    }
    case 'usage': {
      if (sub.mode === 'overview')
        return 'Overview'
      if (sub.mode === 'limits')
        return 'Limits'
      return 'Sessions'
    }
    // The question is private text of the Worker, and the history holds only IDs.
    case 'side-chats':
      return undefined
  }
}

export interface NavigationHistoryResolutionDeps {
  store: Pick<NavigationHistoryStore, 'peekReachable' | 'listReachable'>
  tabView: Pick<TabView, 'getById'>
  drafts: Pick<DraftTabStore, 'get'>
  workspaceStore: { state: { workspaces: readonly { id: string, name?: string | undefined }[] } }
  workspaceTitle?: ((workspaceId: string) => string | undefined) | undefined
  archivedWorkspaces: Pick<ArchivedWorkspacesStore, 'archivedIds' | 'layout'>
  hasReplacementLocator: boolean
  isNavigationBlocked?: Accessor<boolean> | undefined
}

export interface NavigationHistoryResolution {
  workspaceLabel: (workspaceId: string) => string | undefined
  isEntryReachable: (entry: HistoryEntry) => boolean
  isStepCandidate: (entry: HistoryEntry) => boolean
  isNavigationBlocked: Accessor<boolean>
  canGoBack: Accessor<boolean>
  canGoForward: Accessor<boolean>
  backDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  forwardDestination: Accessor<ResolvedNavigationHistoryItem | undefined>
  resolvedHistoryEntries: Accessor<ResolvedNavigationHistoryList>
}

/**
 * Resolves live labels, reachability, and Back/Forward derived memos for
 * navigation history entries without mutating store state.
 */
export function createNavigationHistoryResolution(
  deps: NavigationHistoryResolutionDeps,
): NavigationHistoryResolution {
  const workspaceLabel = (workspaceId: string): string | undefined => {
    const titled = deps.workspaceTitle?.(workspaceId)?.trim()
    if (titled)
      return titled
    const row = deps.workspaceStore.state.workspaces.find(w => w.id === workspaceId)
    return row?.name?.trim() || undefined
  }

  const isEntryReachable = (entry: HistoryEntry): boolean => {
    const target = entry.target
    switch (target.kind) {
      case 'tab': {
        if (deps.tabView.getById(target.tabType, target.tabId))
          return true
        // An unloaded archived workspace may still contain this tab until
        // read-only layout loading resolves; an already-loaded layout lacking
        // the tab is immediately unreachable.
        return Boolean(
          deps.archivedWorkspaces.archivedIds()?.has(target.workspaceHintId)
          && !deps.archivedWorkspaces.layout(target.workspaceHintId),
        )
      }
      case 'draft': {
        const draft = deps.drafts.get(target.draftId)
        return Boolean(draft && !draft.implicit)
      }
      case 'workspace': {
        return deps.workspaceStore.state.workspaces.some(w => w.id === target.workspaceId)
          || Boolean(deps.archivedWorkspaces.archivedIds()?.has(target.workspaceId))
      }
    }
  }

  const isStepCandidate = (entry: HistoryEntry): boolean =>
    isEntryReachable(entry)
    || (
      deps.hasReplacementLocator
      && entry.target.kind === 'tab'
      && entry.target.tabType === TabType.AGENT
    )

  const resolveHistoryItem = (
    entry: HistoryEntry,
    section: 'forward' | 'current' | 'back',
  ): ResolvedNavigationHistoryItem => {
    const target = entry.target
    const detail = formatHistorySubLocationDetail(entry.subLocation)
    switch (target.kind) {
      case 'tab': {
        const live = deps.tabView.getById(target.tabType, target.tabId)
        return {
          visitId: entry.visitId,
          entry,
          title: live ? tabDisplayLabel(live) : 'Archived Tab',
          detail,
          workspaceName: workspaceLabel(live?.workspaceId ?? target.workspaceHintId),
          tabType: target.tabType,
          ...(live ? { tab: live } : {}),
          kind: 'tab',
          section,
        }
      }
      case 'draft': {
        const draft = deps.drafts.get(target.draftId)
        return {
          visitId: entry.visitId,
          entry,
          title: draft ? draftTabLabel(draft) : 'New Tab',
          detail,
          workspaceName: workspaceLabel(draft?.workspaceId ?? target.workspaceHintId),
          kind: 'draft',
          section,
        }
      }
      case 'workspace': {
        return {
          visitId: entry.visitId,
          entry,
          title: workspaceLabel(target.workspaceId) ?? 'Workspace',
          detail,
          workspaceName: undefined,
          kind: 'workspace',
          section,
        }
      }
    }
  }

  const isNavigationBlocked = () => Boolean(deps.isNavigationBlocked?.())
  const backEntry = createMemo(() => deps.store.peekReachable(-1, isEntryReachable))
  const forwardEntry = createMemo(() => deps.store.peekReachable(1, isEntryReachable))
  const canGoBack = createMemo(() => !isNavigationBlocked() && backEntry() !== undefined)
  const canGoForward = createMemo(() => !isNavigationBlocked() && forwardEntry() !== undefined)

  const backDestination = createMemo(() => {
    const entry = backEntry()
    return entry ? resolveHistoryItem(entry, 'back') : undefined
  })

  const forwardDestination = createMemo(() => {
    const entry = forwardEntry()
    return entry ? resolveHistoryItem(entry, 'forward') : undefined
  })

  const resolvedHistoryEntries = createMemo<ResolvedNavigationHistoryList>(() => {
    const list = deps.store.listReachable(isEntryReachable)
    return {
      forward: list.forward.map(entry => resolveHistoryItem(entry, 'forward')),
      current: list.current ? resolveHistoryItem(list.current, 'current') : undefined,
      back: list.back.map(entry => resolveHistoryItem(entry, 'back')),
    }
  })

  return {
    workspaceLabel,
    isEntryReachable,
    isStepCandidate,
    isNavigationBlocked,
    canGoBack,
    canGoForward,
    backDestination,
    forwardDestination,
    resolvedHistoryEntries,
  }
}
