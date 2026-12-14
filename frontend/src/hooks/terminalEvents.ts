/**
 * The terminal lifecycle transitions, as module-level units.
 *
 * `handleTerminalEvent` in `useWorkspaceConnection` routes every terminal,
 * whatever its workspace, through these. Which workspace a terminal lives in
 * decides whether there is an xterm instance to write `data` to, and nothing
 * else: status and git fields drive the SIDEBAR, which renders every workspace
 * at once. A handler that re-stated a subset for one workspace is how the
 * status half once went missing.
 */
import type { TerminalNotification, TerminalProgress, TerminalStatusChange, TerminalTitleChanged } from '~/generated/proto/leapmux/v1/terminal_pb'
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
 * fields are load-bearing together: the old store's `{...prev, ...fields}`
 * spread let an `undefined` CLEAR `startupMessage`, while `patch` skips
 * undefined -- so a terminal that died DURING startup kept its phase label and
 * never set `contentReady`, and the restart rendered the spinner labelled with
 * the previous attempt's text.
 *
 * It is a live status write, so it goes through `patchLiveStatus`: a
 * `ListTerminals` reply that was pending holds an older answer and must not
 * replace it. See `TabMetadataStore.liveStatusEpoch`.
 */
export interface TerminalExitOptions {
  /** True only for live `closed` events; false for catch-up `EXITED` replays. */
  live?: boolean
  exitCode?: number | undefined
}

export function markTerminalExited(
  metadata: TabMetadataStore,
  terminalId: string,
  opts?: TerminalExitOptions,
  badgeDeps?: TerminalBadgeDeps,
): void {
  metadata.patchLiveStatus(terminalId, {
    terminalStatus: TerminalStatus.EXITED,
    startupMessage: '',
    contentReady: true,
  })
  if (!opts?.live)
    return
  if (badgeDeps && isWorkspaceActiveTerminal(terminalId, badgeDeps.selection, badgeDeps.getActiveWorkspaceId, badgeDeps.view, badgeDeps.isDetachedOnScreen, badgeDeps.isTileCoveredByDraft))
    return
  recordTabAttentionEvent(metadata, terminalId, {
    kind: 'exit',
    at: Date.now(),
    ...(opts.exitCode !== undefined
      ? { exitCode: opts.exitCode }
      : {}),
  })
}

/**
 * The terminal `statusChange` transition, in one place.
 *
 * `handleTerminalEvent` routes every terminal through it, whatever its
 * workspace: which workspace a terminal lives in decides whether there is an
 * xterm instance to write `data` to, and nothing else. Status and git fields
 * drive the SIDEBAR, which renders every workspace at once.
 *
 * The background arm used to patch git fields only, so a STARTING -> READY or
 * STARTUP_FAILED transition for a terminal the user was not looking at never
 * reached `WorkspaceTabTree`'s `data-terminal-status` -- the row kept its
 * startup spinner until the user switched in and the resubscribe's catch-up
 * marker repaired it. `useTabHydrators` could not re-arm it either: `hydrated`
 * is write-once.
 *
 * Each write of the lifecycle goes through `patchLiveStatus`, so a
 * `ListTerminals` reply that was pending holds an older answer and must not
 * replace it. See `TabMetadataStore.liveStatusEpoch`. An event that the checks
 * below drop writes nothing and counts for nothing, because a count would hold
 * back a pending reply that still applies.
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
  badgeDeps?: TerminalBadgeDeps,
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
          // `''`, not `undefined`: `patch` SKIPS undefined by design, so
          // `|| undefined` was a no-op that let the PREVIOUS attempt's
          // phase label survive onto this one. A restart reuses the same
          // terminal id, hence the same metadata row.
          startupMessage: sc.startupMessage || '',
        })
      }
      else if (existingTab?.status === TerminalStatus.STARTING && sc.startupMessage && sc.startupMessage !== existingTab.startupMessage) {
        // Same-status STARTING event with an updated phase label —
        // refresh the overlay text without re-triggering the
        // status-change observers.
        metadata.patchLiveStatus(terminalId, { startupMessage: sc.startupMessage })
      }
      break
    case TerminalStatus.READY:
      // READY states that the shell runs, so it applies from any status. The
      // check drops only a READY that repeats the status of the tab, which every
      // replay sends: see the note on counting above.
      if (existingTab?.status !== TerminalStatus.READY) {
        // `''`, not `undefined`: `patch` SKIPS undefined so a caller can
        // send a partial row without blanking fields another source owns.
        // Clearing therefore has to be an explicit empty value — the same
        // idiom `buildAgentStatusTabUpdate` uses for these two fields.
        metadata.patchLiveStatus(terminalId, {
          terminalStatus: TerminalStatus.READY,
          startupError: '',
          startupMessage: '',
        })
      }
      break
    case TerminalStatus.STARTUP_FAILED: {
      const liveFailure = existingTab?.status === TerminalStatus.STARTING
      metadata.patchLiveStatus(terminalId, {
        terminalStatus: TerminalStatus.STARTUP_FAILED,
        startupError: sc.startupError ?? '',
        startupMessage: '',
      })
      if (liveFailure && (!badgeDeps || !isWorkspaceActiveTerminal(terminalId, badgeDeps.selection, badgeDeps.getActiveWorkspaceId, badgeDeps.view, badgeDeps.isDetachedOnScreen, badgeDeps.isTileCoveredByDraft))) {
        recordTabAttentionEvent(metadata, terminalId, {
          kind: 'error',
          at: Date.now(),
        })
      }
      break
    }
    case TerminalStatus.EXITED:
      // The worker replays EXITED for a shell that exited before the watch
      // began, so a page that loads cold learns it here. It is the same
      // transition as a live exit, from any earlier status.
      onExited(terminalId)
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
    // Tile-placed: the shared on-screen rule (same source as tabWatchMode).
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
   * if any is left.
   *
   * The badge is written on the row a surface RENDERS, and no surface renders a
   * quake terminal: the tab strip and the sidebar tree both derive from the
   * placed tabs, so a `hasNotification` on its own row shows nothing. Worse,
   * nothing clears it -- the one clear site runs from tab selection, and a
   * quake terminal is never selected -- so the flag would sit on an invisible
   * row until the shell exits. A tab in its directory IS rendered, and it is
   * where the user goes to reach the panel, so the badge belongs there.
   */
  detachedOwnerOf?: (terminalId: string) => string | undefined
  /**
   * Bring the tab with this id on screen, as a click on it in the sidebar
   * does. A click on a terminal's desktop notification reveals the tab that
   * holds the terminal's badge. A tab that is gone by then is not revealed.
   */
  revealTabById?: (tabId: string) => void
}

/**
 * The tab that stands for a terminal: a tab in the directory for a quake
 * terminal, the terminal itself otherwise. See `detachedOwnerOf` for why the
 * quake terminal's own row is the wrong target.
 */
function terminalBadgeTabId(terminalId: string, deps: TerminalBadgeDeps): string {
  return deps.detachedOwnerOf?.(terminalId) ?? terminalId
}

/**
 * Badge a terminal tab when it is not on screen. Returns whether the tab was
 * active (so callers that have a follow-up action for the non-active case —
 * e.g. raising an OS notification — can gate on it without recomputing the
 * on-screen predicate. Both the bell and notification arms share this prelude.
 */
function badgeTerminalIfNotOnScreen(terminalId: string, deps: TerminalBadgeDeps): boolean {
  const active = isWorkspaceActiveTerminal(terminalId, deps.selection, deps.getActiveWorkspaceId, deps.view, deps.isDetachedOnScreen, deps.isTileCoveredByDraft)
  if (!active) {
    recordTabAttentionEvent(deps.metadata, terminalBadgeTabId(terminalId, deps), {
      kind: 'activity',
      at: Date.now(),
    })
  }
  return active
}

/** NOTIFY-class bell: badge when the tab is not on-screen (tile-active). */
export function handleTerminalBell(terminalId: string, deps: TerminalBadgeDeps): void {
  badgeTerminalIfNotOnScreen(terminalId, deps)
}

/**
 * NOTIFY-class OSC notification: badge + optional OS notification when not
 * focused. A click on the OS notification reveals the tab that holds the
 * badge, which it resolves at the click: a quake terminal's directory may have
 * another tab by then.
 */
export function handleTerminalNotification(
  terminalId: string,
  value: TerminalNotification,
  deps: TerminalBadgeDeps,
): void {
  // Skip the desktop notification when the user is already looking at this tab.
  if (badgeTerminalIfNotOnScreen(terminalId, deps))
    return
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

/**
 * NOTIFY-class PTY title from OSC 0/2.
 *
 * Patches only `ptyTitle` so an explicit user rename in `title` keeps winning
 * `tabDisplayLabel`. An empty OSC is a no-op (never clears a rename).
 */
export function handleTerminalTitleChanged(
  terminalId: string,
  value: TerminalTitleChanged,
  metadata: TabMetadataStore,
): void {
  if (!value.title)
    return
  metadata.patch(terminalId, { ptyTitle: value.title })
}

/** NOTIFY-class task progress (OSC 9;4). */
export function handleTerminalProgress(
  terminalId: string,
  value: TerminalProgress,
  metadata: TabMetadataStore,
): void {
  metadata.patch(terminalId, {
    progressState: value.state,
    progressPercent: value.percent,
  })
}
