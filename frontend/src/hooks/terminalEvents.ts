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
import type { TerminalStateLevel } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { TerminalTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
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
 * Both the ordered FULL exit and release of deferred interest use this
 * transition for a workspace terminal. Clear the restart ID and startup
 * message explicitly because the metadata store skips undefined fields.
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
    shellInstanceId: '',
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

function isWorkspaceActiveTerminal(terminalId: string, deps: TerminalBadgeDeps): boolean {
  const { selection, getActiveWorkspaceId, view, isDetachedOnScreen, visibleKeyForTile } = deps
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
      visibleKeyForTile,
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
  visibleKeyForTile: (tileId: string) => string | null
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
  if (isWorkspaceActiveTerminal(terminalId, deps))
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
  if (isWorkspaceActiveTerminal(terminalId, deps))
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

// A FULL exit proves that this shell's last bytes reached the client. Private
// levels identify the current shell, but can precede those bytes on the wire.
interface TerminalDelivery {
  privateLevel?: { shell: string, status: TerminalStatus }
  deferred?: { shell: string, quake: boolean }
  drained?: string
  screenReady?: boolean
  earlyQuakeExit?: string
  quakeRemoved?: boolean
}

export function createTerminalWatchInterest({ metadata, view, quakeStore }: {
  metadata: TabMetadataStore
  view: TabView
  quakeStore: QuakeTerminalStore
}) {
  const workers = new Map<string, Map<string, TerminalDelivery>>()

  function applyShellExit(workerId: string, id: string, quake: boolean) {
    if (quake) {
      if (quakeStore.entryForTerminal(id)?.workerId === workerId)
        quakeStore.handleShellExit(id)
    }
    else if (view.getTerminalTab(id)?.workerId === workerId && metadata.get(id)?.terminalStatus !== TerminalStatus.EXITED) {
      markTerminalExited(metadata, id)
    }
  }

  function onTerminalInterestChanged(workerId: string, ids: ReadonlySet<string>) {
    const previous = workers.get(workerId)
    const current = new Map<string, TerminalDelivery>()
    for (const id of ids)
      current.set(id, previous?.get(id) ?? {})
    if (current.size)
      workers.set(workerId, current)
    else
      workers.delete(workerId)
    for (const [id, state] of previous ?? []) {
      if (!ids.has(id) && (state.deferred || state.earlyQuakeExit !== undefined))
        applyShellExit(workerId, id, state.deferred?.quake ?? true)
    }
  }

  function resetTerminal(workerId: string, id: string) {
    const current = workers.get(workerId)
    if (current?.has(id))
      current.set(id, {})
  }

  function onFullExit(workerId: string, id: string, shell: string) {
    const current = workers.get(workerId)?.get(id)
    // The Worker registers live output before sending the initial screen.
    // A Quake exit retracts the panel, so it must wait for that screen.
    if (current && !current.screenReady && quakeStore.isQuakeTerminal(id)) {
      current.earlyQuakeExit = shell
      return
    }
    const cached = metadata.get(id)
    const knownShell = current?.privateLevel?.shell ?? cached?.shellInstanceId
    const status = current?.privateLevel?.status ?? cached?.terminalStatus
    if (current) {
      // During startup, wait for a private level to identify the shell. An
      // exit after an unknown prior exit may also belong to a replacement.
      const matchesPrivateShell = current.deferred
        ? current.deferred.shell === shell
        : knownShell
          ? knownShell === shell
          : status !== TerminalStatus.STARTING && status !== TerminalStatus.EXITED
      if (!matchesPrivateShell) {
        current.drained = shell
        return
      }
      delete current.deferred
      if (current.drained === shell)
        delete current.drained
    }
    else if (knownShell && knownShell !== shell) {
      return
    }
    applyShellExit(workerId, id, quakeStore.isQuakeTerminal(id))
  }

  function onScreenReady(workerId: string, id: string) {
    const current = workers.get(workerId)?.get(id)
    if (!current)
      return
    current.screenReady = true
    if (current.earlyQuakeExit !== undefined) {
      const shell = current.earlyQuakeExit
      delete current.earlyQuakeExit
      onFullExit(workerId, id, shell)
    }
  }

  function deferQuakeRemoval(workerId: string, id: string, shell: string) {
    const current = workers.get(workerId)?.get(id)
    if (!current || !shell || current.drained === shell)
      return false
    // Private coalescing can replace EXITED with this removal.
    current.quakeRemoved = true
    current.deferred = { shell, quake: true }
    return true
  }

  function deferPrivateExit(workerId: string, level: TerminalStateLevel) {
    const { terminalId: id, shellInstanceId: shell, status } = level
    const current = workers.get(workerId)?.get(id)
    if (!current)
      return false
    current.privateLevel = { shell, status }
    delete current.deferred
    if (status !== TerminalStatus.EXITED) {
      if (status === TerminalStatus.STARTUP_FAILED || (shell && shell !== current.drained))
        delete current.drained
      return false
    }
    if (current.drained === shell) {
      delete current.drained
      applyShellExit(workerId, id, level.isQuake)
    }
    else if (metadata.get(id)?.terminalStatus !== TerminalStatus.EXITED) {
      current.deferred = { shell, quake: level.isQuake }
    }
    return true
  }

  function replacePrivateSnapshot(workerId: string) {
    for (const state of workers.get(workerId)?.values() ?? []) {
      if (!state.quakeRemoved)
        delete state.deferred
      delete state.privateLevel
    }
  }

  function onWorkerBootChanged(workerId: string) {
    for (const state of workers.get(workerId)?.values() ?? []) {
      // The replacement snapshot can confirm a shell whose FULL exit arrived
      // before the bootstrap barrier reported the new boot ID.
      // An unknown shell ID cannot establish continuity across Worker boots.
      const shell = state.privateLevel?.shell
      if (!shell || state.drained !== shell)
        delete state.drained
    }
  }

  function resetWorker(workerId: string) {
    const current = workers.get(workerId)
    if (current) {
      for (const id of current.keys())
        current.set(id, {})
    }
  }

  return { onTerminalInterestChanged, onFullExit, onScreenReady, deferQuakeRemoval, deferPrivateExit, resetTerminal, replacePrivateSnapshot, onWorkerBootChanged, resetWorker, clear: () => workers.clear() }
}
