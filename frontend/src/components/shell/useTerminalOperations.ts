import type { Accessor } from 'solid-js'
import type { NewTabTarget } from './AppShellDialogs'
import type { TabContext } from './tabContext'
import type { TabCreationCoordinator } from './useTabCreation'
import type { WorktreeCloseChoice } from '~/components/shell/closeTabOnWorker'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { InputQueueDrain } from '~/lib/inputQueue'
import type { TerminalTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'

import { untrack } from 'solid-js'
import { apiLoadingTimeoutMs } from '~/api/transport'
import { workerTerminal } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { closeTabOnWorker, NO_WORKTREE_CHOICE } from '~/components/shell/closeTabOnWorker'
import { disposeTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { createInflightCache } from '~/lib/inflightCache'
import { createSharedInputQueues } from '~/lib/inputQueue'
import { createKeyedQueue } from '~/lib/keyedQueue'
import { CTRL_D_EOT, DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS, ENTER_KEY_CR } from '~/lib/terminal'
import { terminalDisplayStatus } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { emitRemoveTab } from '~/stores/tabOps'
import { resolveLaunchContext } from './launchContext'
import { suggestedFolderHandlers } from './launchFolder'

// xterm emits Enter as a single CR byte and Ctrl+D as a single EOT byte on
// non-modifier / Ctrl presses. We limit the EXITED-tab restart and close flows
// to those exact single bytes so stray keystrokes do not trigger them. The
// byte constants live in ~/lib/terminal with the other PTY wire constants.

// The pending input queue for each terminal, drained one SendInput at a time
// by the hook below. Created at MODULE scope, like the terminal instances it
// feeds (TerminalView keeps the same module-level map for the same reason):
// the one-in-flight invariant must hold across every hook instance, not per
// instance. An error-boundary remount of the shell creates a fresh hook while
// an old drain still parks on its in-flight RPC; a per-instance queue would
// let the next keystroke start a SECOND concurrent SendInput for the same
// terminal, which is the transposed-write race this queue exists to prevent.
// The mechanism and its unit tests live in ~/lib/inputQueue.
const terminalInputQueues = createSharedInputQueues<string, TerminalInputContext>()

// A shell remount can leave a resize RPC in flight for the same terminal ID.
const terminalResizeQueue = createKeyedQueue()

interface TerminalResizeIntent {
  cols: number
  rows: number
  scheduled?: Promise<void>
}

/** What the input drain needs to route one SendInput. */
interface TerminalInputContext {
  workerId?: string
}

export interface UseTerminalOperationsProps {
  creation: TabCreationCoordinator
  view: TabView
  metadata: TabMetadataStore
  activeWorkspace: Accessor<Workspace | null>
  isActiveWorkspaceMutatable: Accessor<boolean>
  getCurrentTabContext: () => Pick<TabContext, 'workerId' | 'workingDir'>
  isWorkerAvailableForLaunch: (workerId: string) => boolean
  openTerminalDraft: (target: NewTabTarget) => void
  setNewTerminalLoading: (v: boolean) => void
  setNewShellLoading: (v: boolean) => void
  /** Whether a terminal id is a quake companion rather than a tab. */
  isQuakeTerminal: (terminalId: string) => boolean
  /** Whether this client's watch stream reaches a worker. See `WorkerOnlineStore.isOnline`. */
  isWorkerStreamOnline: (workerId: string) => boolean
  /** Close an exited terminal tab through the normal tab-close flow (worktree guard, focus migration, undo). */
  onCloseExitedTab: (tab: TerminalTab) => Promise<boolean> | void
  /** Optional direct-input hook for auto-promoting `DELEGATED` terminal tabs to `NORMAL`. */
  onDirectInput?: ((tab: TerminalTab) => void) | undefined
}

export function useTerminalOperations(props: UseTerminalOperationsProps) {
  // Populates the tab-bar's "new terminal" dropdown. The hook re-fetches
  // on workerId change and skips while the source returns null (worker
  // still resolving).
  const { shells: availableShells, defaultShell } = useAvailableShells(
    () => props.getCurrentTabContext().workerId,
    () => true,
  )
  // Dedup concurrent restartTerminal RPCs. Held Enter (autorepeat) would
  // otherwise fire one RPC per keystroke, and the backend rejects every
  // redundant call with FailedPrecondition while the first restart is
  // starting up — yielding a toast burst. The has-check below early-
  // returns on overlapping presses so they never reach the shared
  // promise's eventual rejection (which would multi-toast).
  const restartInflight = createInflightCache<string, void>()
  const openVersions = new Map<(loading: boolean) => void, number>()

  // One input drain per hook instance, built once. It captures ONLY `view`
  // (not the whole props graph), so the module-level queue below retains a
  // single store reference for as long as one of its bursts is open. The
  // queue takes the drain from the newest enqueue, so a remounted hook takes
  // its own terminals back on the next keystroke.
  const view = props.view
  const terminalInputDrain: InputQueueDrain<string, TerminalInputContext> = {
    // Re-resolve the tab before each batch. Only a tab that is gone, or a
    // terminal that EXITED, stops the drain. The stored status decides, and
    // not `terminalDisplayStatus`: a lost watch stream must not silently
    // discard what the user already typed, because the data path can still
    // deliver. The send attempt itself decides, and a failed attempt keeps
    // draining for a reconnect.
    resolve: (id) => {
      const t = view.getTerminalTab(id)
      if (!t || t.status === TerminalStatus.EXITED)
        return undefined
      // `send` falls back to '' for a missing workerId, so the key can stay
      // absent rather than carry an explicit undefined.
      return t.workerId === undefined
        ? {}
        : { workerId: t.workerId }
    },
    send: async (id, t, batch) => {
      await workerTerminal.sendInput(t.workerId ?? '', { terminalId: id, data: batch })
    },
    // The deadline the queue races each send against is the canonical RPC
    // deadline (1.5 × the worker's context deadline, ~/api/transport), for
    // two reasons. It satisfies the sizing rule every channel RPC follows —
    // the client must out-wait the worker's own deadline, or the drain's
    // next batch would run while the previous send can still deliver, which
    // re-opens the transposed-write race the queue exists to close. And it
    // covers legs a per-RPC timeout cannot reach: the RPC timer arms only
    // after the channel is open, so a reconnecting worker would otherwise
    // park the queue on the channel-open chain for far longer.
    sendDeadlineMs: apiLoadingTimeoutMs,
  }

  // Shared open path for both the default-shell quick-action and the
  // shell-picker dropdown. The only call-site differences captured by
  // the args are which loading setter fires, which `shell` is sent, and
  // whether `shellStartDir` is part of the tab seed (the default-shell
  // path remembers the directory so a later restart lands back there;
  // the per-shell path leaves it unset and falls back to workingDir).
  // Title is left out of the request: the worker picks "Terminal <Name>"
  // server-side and returns it in the response (one pool, one place —
  // see worker/service/tab_names.go). Optimistic git seed comes from
  // the active tab so the sidebar doesn't flash the new tab under the
  // workspace before the worker's TerminalStatusChange phase-1 broadcast
  // lands.
  //
  // `args.target` says WHERE the terminal runs, and `resolveLaunchContext`
  // states the rule. Omit it and the terminal follows the active tab, as the
  // tab bar needs. The branch context menu passes the branch's own worker and
  // checkout instead -- that branch is often on a different machine than the
  // focused tab. The target does NOT decide the workspace: the tab is placed on
  // the ACTIVE workspace's focused tile, so a caller acting on another
  // workspace's branch selects that workspace first.
  const openTerminalCore = async (
    args: { shell: string, shellStartDir?: string, target?: NewTabTarget, setLoading: (v: boolean) => void },
  ) => {
    if (!props.isActiveWorkspaceMutatable())
      return
    const ws = props.activeWorkspace()
    if (!ws)
      return
    const current = props.getCurrentTabContext()
    // A start directory is a path on the machine of the active tab, so the
    // terminal belongs to that machine, as if the caller had given it.
    const target = args.target ?? (args.shellStartDir
      ? { workerId: current.workerId, workingDir: current.workingDir }
      : {})
    const ctx = resolveLaunchContext(target, current)
    // The launcher resolves the same target by the same rule. It then replaces
    // the location of an active tab that is offline or lost its folder.
    const openLauncher = () => props.openTerminalDraft({
      ...target,
      ...(args.shellStartDir
        ? { shellStartDir: args.shellStartDir }
        : {}),
      ...(args.shell
        ? { shell: args.shell }
        : {}),
    })
    if (!ctx.workerId || !ctx.workingDir || !props.isWorkerAvailableForLaunch(ctx.workerId)) {
      openLauncher()
      return
    }
    const onError = (error: unknown) => showWarnToast('Failed to open terminal', error)
    const version = (openVersions.get(args.setLoading) ?? 0) + 1
    openVersions.set(args.setLoading, version)
    args.setLoading(true)
    try {
      await props.creation.openTerminal({
        workspaceId: ws.id,
        workerId: ctx.workerId,
        retryKey: 'terminal-operations',
        request: {
          cols: DEFAULT_TERMINAL_COLS,
          rows: DEFAULT_TERMINAL_ROWS,
          workingDir: ctx.workingDir,
          ...(args.target?.checkoutPinId
            ? { checkoutPinId: args.target.checkoutPinId }
            : {}),
          shell: args.shell,
          shellStartDir: args.shellStartDir ?? '',
        },
        ...(ctx.exact
          ? { onError }
          : suggestedFolderHandlers(ctx, openLauncher, onError)),
      })
    }
    finally {
      if (openVersions.get(args.setLoading) === version) {
        openVersions.delete(args.setLoading)
        args.setLoading(false)
      }
    }
  }

  // Files actions specify their displayed checkout. A caller that omits the
  // target gets the active tab's checkout.
  const handleOpenTerminal = (shellStartDir?: string, target?: NewTabTarget) =>
    openTerminalCore({
      shell: '',
      shellStartDir: shellStartDir ?? '',
      ...(target === undefined
        ? {}
        : { target }),
      setLoading: props.setNewTerminalLoading,
    })

  const handleOpenTerminalWithShell = (shell: string, target?: NewTabTarget) =>
    openTerminalCore({
      shell,
      ...(target === undefined
        ? {}
        : { target }),
      setLoading: props.setNewShellLoading,
    })

  /**
   * Start a shell in a terminal whose shell exited or never started. `shell`
   * replaces the shell of the terminal; without it, the same one starts.
   */
  const restartTerminal = async (terminalId: string, shell?: string) => {
    const tab = view.getTerminalTab(terminalId)
    if (!tab || tab.automationRunStartedAt || !props.isActiveWorkspaceMutatable() || props.isQuakeTerminal(terminalId) || restartInflight.has(terminalId))
      return
    if (tab.status !== TerminalStatus.EXITED && tab.status !== TerminalStatus.STARTUP_FAILED)
      return
    try {
      await restartInflight.run(terminalId, async () => {
        await workerTerminal.restartTerminal(tab.workerId ?? '', {
          terminalId,
          cols: tab.cols ?? DEFAULT_TERMINAL_COLS,
          rows: tab.rows ?? DEFAULT_TERMINAL_ROWS,
          ...(shell === undefined
            ? {}
            : { shell }),
        })
      })
      props.onDirectInput?.(tab)
    }
    catch (err) {
      showWarnToast('Failed to restart terminal', err)
    }
  }

  const handleTerminalInput = async (terminalId: string, data: Uint8Array, meta?: { fromUser?: boolean }) => {
    if (!props.isActiveWorkspaceMutatable())
      return
    const tab = props.view.getTerminalTab(terminalId)
    if (!tab)
      return
    const fromUser = meta?.fromUser !== false

    if (terminalDisplayStatus(tab, props.isWorkerStreamOnline) === TerminalStatus.READY) {
      if (fromUser && !props.isQuakeTerminal(terminalId))
        props.onDirectInput?.(tab)
      return terminalInputQueues.enqueue(terminalId, data, terminalInputDrain)
    }

    // A COMPANION terminal has no restart contract: its shell exiting ends it,
    // and the next open spawns a fresh one. Returning here closes a real window
    // -- the close event lands, the panel begins its retract, xterm still holds
    // focus, and an Enter in that moment would restart a terminal the store is
    // about to release.
    if (props.isQuakeTerminal(terminalId))
      return

    // On an exited terminal, Enter restarts the shell and Ctrl+D closes the
    // tab through the normal tab-close flow. Other input is silently swallowed.
    if (tab.status === TerminalStatus.EXITED) {
      if (!fromUser || data.length !== 1)
        return
      if (restartInflight.has(terminalId))
        return
      if (data[0] === ENTER_KEY_CR)
        return restartTerminal(terminalId)
      if (data[0] === CTRL_D_EOT) {
        try {
          await props.onCloseExitedTab(tab)
        }
        catch (err) {
          showWarnToast('Failed to close terminal', err)
        }
      }
    }
  }

  // Hold the latest intent until its own acknowledgement arrives. An older
  // acknowledgement cannot erase a newer size that is waiting for reconnect.
  const unsentSizes = new Map<string, TerminalResizeIntent>()

  /**
   * Find a terminal that can receive a resize now.
   *
   * There is no PTY to signal for an EXITED or a STARTUP_FAILED terminal. Its
   * xterm still reflows in TerminalView, for a user who reads the dead output.
   *
   * This does not require READY: the ResizeObserver's first fit() fires before
   * the backend broadcasts READY, and the backend stashes that resize so the PTY
   * spawns at the final size.
   */
  const resizeTarget = (terminalId: string): TerminalTab | undefined => {
    const tab = view.getTerminalTab(terminalId)
    if (!tab) {
      unsentSizes.delete(terminalId)
      return undefined
    }
    const status = terminalDisplayStatus(tab, props.isWorkerStreamOnline)
    if (status === TerminalStatus.EXITED || status === TerminalStatus.STARTUP_FAILED) {
      unsentSizes.delete(terminalId)
      return undefined
    }
    return status === TERMINAL_DISCONNECTED
      ? undefined
      : tab
  }

  const sendSize = (terminalId: string, intent: TerminalResizeIntent): Promise<void> | undefined => {
    if (intent.scheduled !== undefined || resizeTarget(terminalId) === undefined)
      return intent.scheduled

    intent.scheduled = terminalResizeQueue.run(terminalId, async () => {
      if (unsentSizes.get(terminalId) !== intent)
        return
      const tab = resizeTarget(terminalId)
      if (tab === undefined)
        return

      try {
        await workerTerminal.resizeTerminal(tab.workerId ?? '', { terminalId, cols: intent.cols, rows: intent.rows })
        if (unsentSizes.get(terminalId) === intent)
          unsentSizes.delete(terminalId)
      }
      catch {
        // Keep the latest size available for the next reconnect.
      }
    }).finally(() => {
      delete intent.scheduled
    })
    return intent.scheduled
  }

  const sendLatestSize = (terminalId: string, cols: number, rows: number) => {
    const previous = unsentSizes.get(terminalId)
    const intent = previous?.cols === cols && previous.rows === rows
      ? previous
      : { cols, rows }
    unsentSizes.set(terminalId, intent)
    return sendSize(terminalId, intent)
  }

  const handleTerminalResize = async (terminalId: string, cols: number, rows: number) => {
    const tab = props.view.getTerminalTab(terminalId)
    if (!tab)
      return
    // Mirror the live xterm dims into the tab so a later
    // RestartTerminal sends the user's actual window size, not the
    // dims persisted at last exit. Updated on every fit() (including
    // for EXITED tabs) so the post-exit window shrink/grow is captured.
    if (tab.cols !== cols || tab.rows !== rows)
      props.metadata.patch(terminalId, { cols, rows })
    await sendLatestSize(terminalId, cols, rows)
  }

  /**
   * Send the current size of each terminal of `workerId` whose size did not
   * reach its PTY. For a worker that this client reconnected to.
   *
   * Each terminal retains only its latest requested size, so the resizes of
   * one outage collapse into one RPC. Other terminals keep their current size.
   */
  const resendUnsentSizes = (workerId: string) => {
    // `untrack`: a caller can run this inside an effect, and the tab list must
    // not become that effect's dependency.
    untrack(() => {
      for (const terminalId of unsentSizes.keys()) {
        const tab = view.getTerminalTab(terminalId)
        if (tab === undefined) {
          unsentSizes.delete(terminalId)
          continue
        }
        if (tab.workerId !== workerId)
          continue
        if (tab.cols === undefined || tab.rows === undefined)
          unsentSizes.delete(terminalId)
        else
          void sendLatestSize(terminalId, tab.cols, tab.rows)
      }
    })
  }

  // Close a terminal.
  //
  // Symmetric to handleAgentClose: store mutations run synchronously;
  // the worker close RPC and Hub unregister are fire-and-forget with
  // failure surfaced via toast.
  const handleTerminalClose = (terminalId: string, worktree: WorktreeCloseChoice = NO_WORKTREE_CHOICE, committedWorkerId?: string): Promise<TabCloseOutcome | undefined> => {
    const workerId = committedWorkerId ?? props.view.getTerminalTab(terminalId)?.workerId ?? ''
    unsentSizes.delete(terminalId)
    // Release the xterm immediately on local close, before removing the tab.
    //
    // Order matters, and so does `captureScreen: false`. `emitRemoveTab`
    // applies to `speculativeState` synchronously and bumps `pendingVersion`,
    // so Solid flushes `liveTabIdSet` and the `dropTabs` sweep before the
    // next statement runs. Disposing after it would fire the screen sink for
    // a tab the sweep had just reclaimed. The sink writes through
    // `patchExisting`, so that write is now a no-op rather than a resurrected
    // row — but the order still stands, because a no-op capture is a full
    // buffer serialization thrown away. Capturing at all is pointless here:
    // the tab is destroyed, so the bytes have no future reader.
    disposeTerminalInstance(terminalId, { captureScreen: false })
    if (committedWorkerId === undefined)
      emitRemoveTab(TabType.TERMINAL, terminalId)

    // `emitRemoveTab` above emitted the TombstoneTab op via the CRDT
    // bridge; the hub broadcasts it to peer clients via /ws/userevents.
    //
    // Background: PTY close, DB close, optional worktree removal. The
    // resolved result lets the delete-branch flow report the actual
    // worktree outcome.
    return closeTabOnWorker(workerId, { type: TabType.TERMINAL, id: terminalId }, worktree, 'Failed to close terminal')
  }

  return {
    // Signals
    availableShells,
    defaultShell,
    restartTerminal,

    // Handlers
    handleOpenTerminal,
    handleOpenTerminalWithShell,
    handleTerminalInput,
    handleTerminalResize,
    resendUnsentSizes,
    handleTerminalClose,
  }
}
