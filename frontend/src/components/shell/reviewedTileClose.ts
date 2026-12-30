import type { Launcher } from './useLauncher'
import type { StructuralClose } from './useTabOperations'
import type { SetTabParentCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { TabCloseTopology } from '~/lib/layout'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch, createSignal } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { descendantsLeavesFirst, getLayoutBridge, tabWorkspaces } from '~/lib/layout'
import { isDraftDirty } from '~/stores/draftTabs.store'
import { submitMoveTabsAndClose } from '~/stores/tabOps'
import {
  buildCloseFloatingWindowCommand,
  buildCloseTileCommand,
  buildMoveTabsAndCloseCommand,
  buildReplaceGridWithLeafCommand,
} from '~/stores/tileOps'
import { cleanupAfterWindowDisposal } from './tileLifecycle'

export interface DraftCloseReview {
  count: number
  choose: (discard: boolean) => void
  cancel: () => void
}

export interface ReviewedTileCloseOpts {
  view: TabView
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore>
  drafts?: DraftTabStore
  launcher?: Launcher
  closeTabTree: (tabs: readonly Tab[], structure: StructuralClose) => Promise<boolean>
  isWorkspaceOnScreen: (workspaceId: string) => boolean
  isWorkspaceMutatable: (workspaceId: string) => boolean
  getWindowIdForTile: (tileId: string) => string | null
  collectGridTileIds: (gridId: string, ownerTileId: string) => readonly string[]
}

export function createReviewedTileClose(opts: ReviewedTileCloseOpts) {
  const {
    view,
    selection,
    layoutStore,
    floatingWindowStore,
    drafts,
    launcher,
    closeTabTree,
    isWorkspaceOnScreen,
    isWorkspaceMutatable,
    getWindowIdForTile,
    collectGridTileIds,
  } = opts
  const [draftClose, setDraftClose] = createSignal<DraftCloseReview>()

  // Locate the tile that should inherit `tileId`'s tabs when the user picks
  // "move tabs" in the close-tile dialog. Same-root sibling first; for the
  // floating-window-single-tile case (no in-window heir), fall back to the
  // first leaf in the main layout.
  const findHeirForTile = (tileId: string, workspaceId: string): string | null => {
    const windowId = getWindowIdForTile(tileId)
    if (windowId) {
      const fws = floatingWindowStore
      // Bail if the window's gone — there's nowhere to redirect.
      if (!fws || !fws.getWindow(windowId))
        return null
      const sameRootHeir = fws.owner(windowId).findHeirTile(tileId)
      return sameRootHeir ?? layoutStore.firstLeafIdFor(workspaceId)
    }
    return layoutStore.owner().findHeirTile(tileId)
  }

  // Snapshot the displayed tabs at request time. The canonical builder below
  // derives destructive physical membership again from the layout state,
  // including when this displayed list is empty.
  const collectTabsFromTiles = (tileIds: readonly string[]) =>
    tileIds.flatMap(id => [
      ...view.forTile(id),
    ])

  const requestReviewedClose = (
    tabs: Tab[],
    kind: 'tile' | 'grid' | 'window',
    id: string,
    clickedTile?: string,
  ) => {
    const state = getLayoutBridge()?.speculativeState()
    const initialRoot = kind === 'window'
      ? state?.floatingWindows[id]?.rootNodeId
      : id
    const workspaceId = state && tabWorkspaces(state)(initialRoot ?? '')
    if (!workspaceId) {
      showWarnToast('The layout is unavailable. Reopen the close action to try again.')
      return
    }
    const captureDrafts = (tiles: ReadonlySet<string>) => drafts?.all().flatMap((draft) => {
      const tile = drafts.effectiveTileId(draft)
      return draft.workspaceId === workspaceId && tiles.has(tile)
        ? [{ draft, tile, confirmedTile: draft.tileId, version: drafts.editVersion(draft.id), edited: draft.phase === 'editing' && isDraftDirty(draft) }]
        : []
    }) ?? []
    type DraftScope = ReturnType<typeof captureDrafts>
    const scopeMatches = (first: DraftScope, second: DraftScope) => first.length === second.length && first.every((entry, index) => {
      const next = second[index]!
      return next.draft === entry.draft && next.tile === entry.tile && next.confirmedTile === entry.confirmedTile
        && next.version === entry.version && next.edited === entry.edited
    })
    const askDisposition = (scope: DraftScope, choose: (discard: boolean) => void, cancel = () => {}) => {
      const count = scope.filter(entry => entry.edited).length
      if (!count) {
        choose(false)
        return
      }
      setDraftClose({
        count,
        choose: (discard) => {
          setDraftClose(undefined)
          choose(discard)
        },
        cancel: () => {
          setDraftClose(undefined)
          cancel()
        },
      })
    }
    const initialDrafts = captureDrafts(new Set(state && initialRoot ? descendantsLeavesFirst(state, initialRoot) : []))
    const generation = drafts?.generation()
    const originalBridge = getLayoutBridge()
    const isOriginalContext = () => getLayoutBridge() === originalBridge && generation === drafts?.generation()
      && isWorkspaceOnScreen(workspaceId) && isWorkspaceMutatable(workspaceId)
    const proceed = (discard: boolean) => {
      if (!isOriginalContext())
        return
      const settleDrafts = (scope: DraftScope, discard: boolean, promoted?: ReadonlyMap<string, string>, survivingTileId?: string) => {
        if (!drafts || generation !== drafts.generation())
          return
        for (const [from, to] of promoted ?? [])
          drafts.remapConfirmed(from, to)
        const retainedBySource = new Map<string, Set<string>>()
        for (const { draft, confirmedTile, version, edited } of scope) {
          if (drafts.get(draft.id) !== draft || draft.tileId !== confirmedTile)
            continue
          if (drafts.editVersion(draft.id) !== version) {
            drafts.update(draft.id, { review: 'This draft changed. Review it before launching.' })
          }
          else if (draft.phase !== 'editing') {
            drafts.closeDraft(draft.id)
          }
          else if (discard && edited) {
            if (launcher)
              launcher.close(draft, undefined, { showUndoToast: false, selectSibling: false })
            else
              drafts.remove(draft.id)
            continue
          }
          if (!retainedBySource.has(confirmedTile))
            retainedBySource.set(confirmedTile, new Set())
          retainedBySource.get(confirmedTile)!.add(draft.id)
        }
        if (survivingTileId) {
          for (const [source, ids] of retainedBySource)
            drafts.remapConfirmed(source, survivingTileId, ids)
        }
      }
      const release = initialDrafts.length ? drafts?.deferRelocation(initialDrafts.map(entry => entry.draft)) : undefined
      void closeTabTree(tabs, {
        workspaceId,
        build: (state) => {
          const floating = kind === 'window'
            ? state.floatingWindows[id]
            : kind === 'grid' && !state.nodes[id]?.parentId
              ? Object.values(state.floatingWindows).find(window => window.rootNodeId === id)
              : undefined
          const root = floating?.rootNodeId ?? id
          const node = state.nodes[root]
          if (!node || tabWorkspaces(state)(root) !== workspaceId
            || (kind === 'window' && !floating)
            || (kind === 'grid' && node.kind !== NodeKind.GRID)
            || (kind === 'tile' && (node.kind !== NodeKind.LEAF || !node.parentId))) {
            return undefined
          }
          const tileIds = descendantsLeavesFirst(state, root)
          const tileIdSet = new Set(tileIds)
          const local = captureDrafts(tileIdSet)
          let disposition = scopeMatches(initialDrafts, local) ? { scope: local, discard } : undefined
          const confirmDrafts = (confirm: () => void, cancel = () => {}) => {
            if (!isOriginalContext()) {
              cancel()
              return
            }
            const current = captureDrafts(tileIdSet)
            if (disposition && scopeMatches(disposition.scope, current)) {
              confirm()
              return
            }
            askDisposition(current, (discard) => {
              if (!isOriginalContext()) {
                cancel()
                return
              }
              if (!scopeMatches(current, captureDrafts(tileIdSet))) {
                confirmDrafts(confirm, cancel)
                return
              }
              disposition = { scope: current, discard }
              confirm()
            }, cancel)
          }
          const localReview = {
            prepareClose: () => new Promise<boolean>(resolve => confirmDrafts(() => resolve(true), () => resolve(false))),
            deferDraftRelocation: () => disposition && drafts?.deferRelocation(disposition.scope.map(entry => entry.draft)),
          }
          const settleReviewedDrafts = (promoted?: ReadonlyMap<string, string>, survivingTileId?: string) => {
            if (disposition)
              settleDrafts(disposition.scope, disposition.discard, promoted, survivingTileId)
          }
          const physicalTabs = Object.values(state.tabs)
            .filter(tab => tileIdSet.has(tab.tileId))
            .map(tab => ({ tabType: tab.tabType, tabId: tab.tabId }))
          const physicalTabIds = new Set(physicalTabs.map(tab => tab.tabId))
          const buildClosePayload = (topology: TabCloseTopology, reparents: readonly SetTabParentCommand[]) => ({
            tabGuards: topology.guards,
            expectedPhysicalTabs: physicalTabs,
            enforceExpectedPhysicalTabs: true,
            additionalCloseTabs: [
              ...topology.ordinary,
              ...topology.native,
            ]
              .filter(tab => !physicalTabIds.has(tab.tabId))
              .map(tab => ({ tabType: tab.tabType, tabId: tab.tabId })),
            reparents,
          })
          const ownerWindowId = getWindowIdForTile(root)
          const closedTileIds = ownerWindowId
            ? new Set(tileIds)
            : undefined
          const repairClosedTileFocus = (actual: ReadonlyMap<string, string>) => {
            const focused = layoutStore.focusedTileIdFor(workspaceId)
            const remappedFocus = focused ? actual.get(focused) : undefined
            if (remappedFocus) {
              layoutStore.setFocusedTile(remappedFocus, workspaceId)
            }
            else if (focused && ownerWindowId && closedTileIds?.has(focused)) {
              const replacementTileId = floatingWindowStore?.getWindow(ownerWindowId)?.focusedTileId
                ?? layoutStore.firstLeafIdFor(workspaceId)
              if (replacementTileId)
                layoutStore.setFocusedTile(replacementTileId, workspaceId)
            }
          }
          const target = kind === 'window'
            ? layoutStore.firstLeafIdFor(workspaceId)
            : kind === 'tile' ? findHeirForTile(id, workspaceId) : undefined
          const command = buildMoveTabsAndCloseCommand(state, workspaceId, kind, id, target)
          const onMove = command && (() => confirmDrafts(() => {
            const focused = kind === 'window' ? floatingWindowStore?.getWindow(id)?.focusedTileId : layoutStore.focusedTileId()
            const sourceActive = [focused, clickedTile, ...tileIds]
              .filter((tile): tile is string => !!tile && tileIdSet.has(tile))
              .map(tile => selection.activeTabForTile(tile))
              .find(Boolean)
            batch(() => {
              const destination = submitMoveTabsAndClose(command, layoutStore.placement, drafts, (actual, actualPromotions) => {
                settleReviewedDrafts(actualPromotions, actual)
                if (kind === 'window')
                  cleanupAfterWindowDisposal(layoutStore, tileIds, workspaceId)
                else if (kind === 'tile')
                  repairClosedTileFocus(actualPromotions)
              })
              if (!destination) {
                showWarnToast('The layout changed. Review the tabs again.')
                return
              }
              selection.claimTileIfUnclaimed(sourceActive, destination)
            })
          }))
          const keepMainRoot = kind === 'grid' && !node.parentId && !floating
          if (floating) {
            return {
              physicalTabs,
              onMove,
              ...localReview,
              buildCommand: (topology, reparents) =>
                buildCloseFloatingWindowCommand(floating.windowId, buildClosePayload(topology, reparents)),
              onCommitted: () => {
                settleReviewedDrafts(undefined, layoutStore.firstLeafIdFor(workspaceId) ?? undefined)
                cleanupAfterWindowDisposal(layoutStore, tileIds, workspaceId)
              },
            }
          }
          if (keepMainRoot) {
            return {
              physicalTabs,
              onMove,
              ...localReview,
              buildCommand: (topology, reparents) =>
                buildReplaceGridWithLeafCommand(state, root, {
                  migrateTabs: false,
                  close: buildClosePayload(topology, reparents),
                }).command,
              onCommitted: () => {
                settleReviewedDrafts(undefined, root)
              },
            }
          }
          const promoted = new Map<string, string>()
          const emptyLeaf = kind === 'tile' && !physicalTabs.length && !drafts?.hasLiveDraftsOnTile(root)
          return {
            physicalTabs,
            onMove,
            ...localReview,
            ...(emptyLeaf && { projectedPromotions: promoted }),
            buildCommand: (topology, reparents) => {
              promoted.clear()
              return buildCloseTileCommand(state, root, {
                expectedWorkspaceId: workspaceId,
                recursive: kind === 'grid',
                close: buildClosePayload(topology, reparents),
                promoted,
              })
            },
            onCommitted: (actual = promoted) => {
              settleReviewedDrafts(actual, undefined)
              repairClosedTileFocus(actual)
            },
          }
        },
      }).finally(release)
    }
    askDisposition(initialDrafts, proceed)
  }

  const requestCloseTile = (tileId: string) => requestReviewedClose(collectTabsFromTiles([tileId]), 'tile', tileId)

  const requestCloseFloatingWindow = (windowId: string) => {
    const tiles = floatingWindowStore?.getWindowTileIdSet(windowId)
    if (!tiles) {
      showWarnToast('The layout is unavailable. Reopen the close action to try again.')
      return
    }
    requestReviewedClose(collectTabsFromTiles([...tiles]), 'window', windowId)
  }

  const requestCloseGrid = (gridId: string, ownerTileId: string) => {
    const tileIds = collectGridTileIds(gridId, ownerTileId)
    const tabs = collectTabsFromTiles(tileIds)
    requestReviewedClose(tabs, 'grid', gridId, ownerTileId)
  }

  return {
    draftClose,
    requestCloseTile,
    requestCloseGrid,
    requestCloseFloatingWindow,
  }
}
