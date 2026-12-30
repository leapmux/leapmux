import type { Accessor } from 'solid-js'
import type { PendingReason, TabTree, WorkerProjectionEntry } from './workspaceTabTree.model'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab } from '~/stores/tab.types'
import { createMemo, on, useContext } from 'solid-js'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { tabSortOrder } from './workspaceListState'
import { buildTree, isPendingCandidateTab, tabBuildKey, workerProjectionsEqual } from './workspaceTabTree.model'

export interface WorkspaceTreeInputs {
  tabs: Tab[]
  workspaceId: string
  pins?: Accessor<readonly ResolvedPin[]> | undefined
  workerInfoFn?: ((id: string) => WorkerInfo | null) | undefined
  isWorkerKnownOnline?: ((workerId: string) => boolean) | undefined
  resolvePendingReason?: ((workerId: string) => PendingReason) | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

function resolvedPinsEqual(a: readonly ResolvedPin[], b: readonly ResolvedPin[]): boolean {
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]!
    const y = b[i]!
    if (x.pinId !== y.pinId || x.workerId !== y.workerId || x.path !== y.path || x.state !== y.state || x.mismatch !== y.mismatch
      || x.gitToplevel !== y.gitToplevel || x.repoRoot !== y.repoRoot || x.originUrl !== y.originUrl || x.repositoryKey !== y.repositoryKey
      || x.branchName !== y.branchName || x.isWorktree !== y.isWorktree || x.repoLabel !== y.repoLabel) {
      return false
    }
  }
  return true
}

/**
 * The places of one workspace. The row of the workspace, its menu, and its tab tree all read
 * this one memo, so they always agree on whether the workspace has one place or more.
 *
 * Each projection holds what the tree reads, and it changes only with its value. So a title or
 * a status, which a row renders live, never builds the tree again.
 */
export function createWorkspaceTree(props: WorkspaceTreeInputs): Accessor<TabTree> {
  const pins = useContext(CheckoutPinsContext)
  const places = createMemo<readonly ResolvedPin[]>(
    () => props.pins?.() ?? pins?.forWorkspace(props.workspaceId) ?? [],
    [],
    { equals: resolvedPinsEqual },
  )

  const tabsProjection = createMemo<readonly string[]>(
    () => {
      const { key } = tabSortOrder()
      return props.tabs.map((t) => {
        const label = key === 'title' || key === 'type' ? tabDisplayLabel(t) : ''
        return `${tabBuildKey(t, props.repoGitStore)}\0${t.createdRev ?? 0n}\0${label}`
      })
    },
    [],
    { equals: shallowEqualArrays },
  )
  const workersProjection = createMemo<readonly WorkerProjectionEntry[]>(
    () => {
      const fn = props.workerInfoFn
      if (!fn)
        return []
      const ids = new Set(places().map(p => p.workerId))
      for (const t of props.tabs) {
        if (t.workerId)
          ids.add(t.workerId)
      }
      return [...ids].sort().map(id => ({
        id,
        info: fn(id),
        cachedName: fn === workerInfoStore.workerInfo
          ? (workerInfoStore.getName(id) || undefined)
          : undefined,
      }))
    },
    [],
    { equals: workerProjectionsEqual },
  )
  const effectiveResolvePendingReason = (): ((workerId: string) => PendingReason) | undefined => {
    if (props.resolvePendingReason)
      return props.resolvePendingReason
    const onlineFn = props.isWorkerKnownOnline
    if (!onlineFn)
      return undefined
    return (workerId: string): PendingReason => (onlineFn(workerId)
      ? 'loading'
      : 'offline')
  }
  const onlineProjection = createMemo<readonly string[]>(
    () => {
      const reasonFn = effectiveResolvePendingReason()
      if (!reasonFn)
        return []
      const ids = new Set<string>()
      for (const t of props.tabs) {
        if (t.workerId && isPendingCandidateTab(t))
          ids.add(t.workerId)
      }
      if (ids.size === 0)
        return []
      return [...ids].sort().map(id => `${id}:${reasonFn(id)}`)
    },
    [],
    { equals: shallowEqualArrays },
  )
  return createMemo(
    on(
      () => [
        tabsProjection(),
        tabSortOrder(),
        workersProjection(),
        onlineProjection(),
        places(),
      ] as const,
      () => buildTree(
        props.tabs,
        props.repoGitStore,
        { tabs: tabSortOrder() },
        props.workerInfoFn,
        effectiveResolvePendingReason(),
        places(),
      ),
    ),
  )
}
