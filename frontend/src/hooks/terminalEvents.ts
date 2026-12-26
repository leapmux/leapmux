/**
 * The terminal lifecycle transitions, as module-level units.
 *
 * `handleTerminalEvent` in `useWorkspaceConnection` routes visible `FULL`
 * terminals through `markTerminalExited` and `applyTerminalStatusChange` so
 * xterm/Quake teardown stays in-band after trailing PTY bytes drain.
 * `handleTerminalNotification` serves desktop notifications from Option 1b
 * `TerminalSignalEvent`. Worker-authoritative `tab_attention` owns badges.
 */
import type { TerminalNotification, TerminalStatusChange } from '~/generated/proto/leapmux/v1/terminal_pb'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TerminalTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { isTabOnScreen } from '~/hooks/watchPlan'
import { notifyOs } from '~/lib/osNotification'
import { migrateErrorHintFromForResolvedRepo, upsertRepoGitFromProtoStatus } from '~/stores/repoGit'
import { tabKey } from '~/stores/tab.helpers'
import { recordTabAttentionEvent } from '~/stores/tabMetadata.store'

/**
 * The metadata half of a terminal TAB's exit, in one place.
 *
 * `applyShellExit` in `useWorkspaceConnection` is the one exit transition, and
 * it calls this for every terminal that is not a quake terminal. The three
 * fields are load-bearing together: `patch` skips undefined, so clearing
 * `startupMessage` explicitly prevents a terminal that died during startup from
 * keeping its phase label on restart.
 *
 * Attention badges come from Worker-authoritative `tab_attention` on Option 1b,
 * so this helper writes only the lifecycle status fields.
 */
export function markTerminalExited(
  metadata: TabMetadataStore,
  terminalId: string,
): void {
  metadata.patchLiveStatus(terminalId, {
    terminalStatus: TerminalStatus.EXITED,
    startupMessage: '',
    contentReady: true,
  })
}

/**
 * The terminal `statusChange` transition for visible `FULL` terminals.
 *
 * Each write of the lifecycle goes through `patchLiveStatus`, so an older
 * snapshot cannot replace it. Attention badges come from Worker-authoritative
 * `tab_attention` on Option 1b.
 */
export function applyTerminalStatusChange(
  metadata: TabMetadataStore,
  repoGitStore: ReturnType<typeof createRepoGitStore>,
  existingTab: TerminalTab | undefined,
  terminalId: string,
  sc: TerminalStatusChange,
  /**
   * The one exit transition, which a live `closed` event takes too.
   *
   * Required, so that no caller can apply EXITED by a second path. A quake
   * terminal must retract its panel on an exit, and only the caller holds the
   * quake store.
   */
  onExited: (terminalId: string) => void,
  /** Watch-stream worker id; used when the tab row is not joined yet. */
  streamWorkerId = '',
): void {
  const workerId = existingTab?.workerId || streamWorkerId || ''
  const migrateHint = existingTab
    ? migrateErrorHintFromForResolvedRepo(workerId, existingTab, sc.gitStatus)
    : undefined
  upsertRepoGitFromProtoStatus(repoGitStore, workerId, sc.gitStatus, migrateHint !== undefined
    ? { migrateErrorHintFrom: migrateHint }
    : {})
  if (sc.gitStatus !== undefined)
    metadata.patchLive(terminalId, { gitToplevel: sc.gitStatus.toplevel || undefined }, ['git'])
  switch (sc.status) {
    case TerminalStatus.STARTING:
      if (existingTab && existingTab.status !== TerminalStatus.READY && existingTab.status !== TerminalStatus.STARTING) {
        metadata.patchLiveStatus(terminalId, {
          terminalStatus: TerminalStatus.STARTING,
          startupMessage: sc.startupMessage || '',
        })
      }
      else if (existingTab?.status === TerminalStatus.STARTING && sc.startupMessage && sc.startupMessage !== existingTab.startupMessage) {
        metadata.patchLiveStatus(terminalId, { startupMessage: sc.startupMessage })
      }
      break
    case TerminalStatus.READY:
      if (existingTab?.status !== TerminalStatus.READY) {
        metadata.patchLiveStatus(terminalId, {
          terminalStatus: TerminalStatus.READY,
          startupError: '',
          startupMessage: '',
        })
      }
      break
    case TerminalStatus.STARTUP_FAILED: {
      metadata.patchLiveStatus(terminalId, {
        terminalStatus: TerminalStatus.STARTUP_FAILED,
        startupError: sc.startupError ?? '',
        startupMessage: '',
      })
      break
    }
    case TerminalStatus.EXITED:
      // The worker replays EXITED for a shell that exited before the watch
      // began, so a page that loads cold learns it here. It is the same
      // transition as a live exit, from any earlier status.
      onExited(terminalId)
      break
    case TerminalStatus.UNSPECIFIED:
      break
  }
}

function isWorkspaceActiveTerminal(
  terminalId: string,
  selection: TabSelectionStore,
  getActiveWorkspaceId: () => string | null,
  // `getTerminalTab` returns a TerminalTab whose optional fields may be
  // explicitly undefined (the proto convention), so the view param admits it.
  view?: { getTerminalTab: (id: string) => { tileId?: string | undefined, workspaceId?: string | undefined } | undefined },
  isDetachedOnScreen?: (terminalId: string) => boolean,
  isTileCoveredByDraft?: (tileId: string) => boolean,
): boolean {
  // Asked FIRST, because a quake terminal has no tile and would otherwise
  // fall to the workspace-key branch below, which can never match an id that is
  // not a tab -- so an OPEN, focused quake panel would count as off-screen and
  // raise a desktop notification on every OSC 9 the user watches happen.
  if (isDetachedOnScreen?.(terminalId))
    return true
  const tab = view?.getTerminalTab(terminalId)
  if (tab?.tileId) {
    // Tile-placed: the shared on-screen rule.
    return isTabOnScreen(
      {
        tileId: tab.tileId,
        ...(tab.workspaceId !== undefined
          ? { workspaceId: tab.workspaceId }
          : {}),
        type: TabType.TERMINAL,
        id: terminalId,
      },
      getActiveWorkspaceId(),
      tileId => (isTileCoveredByDraft?.(tileId)
        ? null
        : selection.activeKeyForTile(tileId)),
    )
  }
  // No tile placement yet — fall back to the workspace-active key.
  return selection.activeKeyForWorkspace(getActiveWorkspaceId() ?? '') === tabKey({ type: TabType.TERMINAL, id: terminalId })
}

export interface TerminalBadgeDeps {
  metadata: TabMetadataStore
  selection: TabSelectionStore
  getActiveWorkspaceId: () => string | null
  view?: { getTerminalTab: (id: string) => { tileId?: string | undefined, workspaceId?: string | undefined } | undefined }
  isTileCoveredByDraft?: (tileId: string) => boolean
  /**
   * Whether a terminal with no tab is on screen: the quake shell behind an open
   * panel whose working directory the focused tab shares.
   */
  isDetachedOnScreen?: (terminalId: string) => boolean
  /**
   * A rendered TAB in the working directory a terminal with no tab belongs to,
   * if any is left. Clicking a desktop notification reveals that tab.
   */
  detachedOwnerOf?: (terminalId: string) => string | undefined
  /**
   * Bring the tab with this id on screen, as a click on it in the sidebar
   * does. A click on a terminal's desktop notification reveals the tab that
   * stands for the terminal. A tab that is gone by then is not revealed.
   */
  revealTabById?: (tabId: string) => void
  /**
   * Optional attention-policy gate for OS notifications and detached-Quake
   * badges (`true` by default when omitted).
   */
  allowOsNotification?: (tabId: string) => boolean
}

/**
 * The tab that stands for a terminal: a tab in the directory for a quake
 * terminal, the terminal itself otherwise.
 */
function terminalBadgeTabId(terminalId: string, deps: TerminalBadgeDeps): string {
  return deps.detachedOwnerOf?.(terminalId) ?? terminalId
}

/**
 * Terminal bell from Option 1b `TerminalSignalEvent`: placed terminals receive
 * unread badges from Worker-authoritative `tab_attention`, while detached Quake
 * terminals have no placed tab on the Worker and therefore badge their owning
 * tab here when the Quake panel is off screen.
 */
export function handleTerminalBell(terminalId: string, deps: TerminalBadgeDeps): void {
  const ownerTabId = deps.detachedOwnerOf?.(terminalId)
  if (!ownerTabId)
    return
  if (deps.allowOsNotification && !deps.allowOsNotification(ownerTabId))
    return
  if (isWorkspaceActiveTerminal(terminalId, deps.selection, deps.getActiveWorkspaceId, deps.view, deps.isDetachedOnScreen, deps.isTileCoveredByDraft))
    return
  recordTabAttentionEvent(deps.metadata, ownerTabId, {
    kind: 'activity',
    at: Date.now(),
  })
}

/**
 * OSC notification from Option 1b `TerminalSignalEvent`: raise an OS desktop
 * notification when the terminal is not on screen. A click on the OS
 * notification reveals the tab that stands for the terminal, resolved at click
 * time so a quake terminal's directory may have another tab by then.
 * Placed terminal badges come from Worker-authoritative `tab_attention`;
 * detached Quake terminals badge their owning tab locally here.
 */
export function handleTerminalNotification(
  terminalId: string,
  value: TerminalNotification,
  deps: TerminalBadgeDeps,
): void {
  // Skip the desktop notification when the user is already looking at this tab.
  if (isWorkspaceActiveTerminal(terminalId, deps.selection, deps.getActiveWorkspaceId, deps.view, deps.isDetachedOnScreen, deps.isTileCoveredByDraft))
    return
  const badgeTabId = terminalBadgeTabId(terminalId, deps)
  if (deps.allowOsNotification && !deps.allowOsNotification(badgeTabId))
    return
  const ownerTabId = deps.detachedOwnerOf?.(terminalId)
  if (ownerTabId) {
    recordTabAttentionEvent(deps.metadata, ownerTabId, {
      kind: 'activity',
      at: Date.now(),
    })
  }
  const title = value.title || 'Terminal'
  const body = value.body || ''
  const reveal = deps.revealTabById
  notifyOs({
    title,
    body,
    tag: terminalId,
    ...(reveal
      ? {
          open: () => reveal(terminalBadgeTabId(terminalId, deps)),
        }
      : {}),
  })
}
