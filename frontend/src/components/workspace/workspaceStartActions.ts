import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'

/**
 * Where a new tab opened from a workspace, checkout, or folder row starts.
 *
 * `workspaceId` is here for the same reason it is on a `BranchRef`: the sidebar
 * lists EVERY workspace's rows, so the row the user clicked often belongs to a
 * workspace they are not looking at, and the tab has to land in that one rather
 * than in whichever is active.
 */
export interface WorkspaceStartAt {
  workspaceId: string
  workerId: string
  workingDir: string
  checkoutPinId?: string | undefined
}

/**
 * Bound tab-creation actions targeting one location (branch checkout, folder,
 * or composer working tree). Shared by `BranchContextMenu`,
 * `FolderContextMenu`, and `WorkerNewTabMenuItems`.
 */
export interface NewTabActions {
  /** Open an agent with this provider at this location, without a dialog. */
  onNewAgent: (provider: AgentProvider) => void
  /** Open the Agent launcher with the fields set with this location. */
  onNewAgentAdvanced: () => void
  /** Open a terminal with this shell at this location, without a dialog. */
  onNewTerminalWithShell: (shell: string) => void
  /** Open the Terminal launcher with the fields set with this location. */
  onNewTerminalAdvanced: () => void
  /** Show the Browser launcher for this Worker and location. */
  onNewBrowser: () => void
  /** Show the Computer launcher for this Worker and location. */
  onNewComputer: () => void
}

/**
 * A workspace can span Workers. The launcher lets the user choose one.
 * Checkout and folder rows also offer direct provider and shell actions.
 *
 * A type of its own rather than a synthetic {@link BranchRef}: that type
 * promises `branchName` and `tabs`, and a fake ref survives exactly until
 * someone reads them. Creating a tab knows a directory, not a branch.
 */
export interface WorkspaceStartActions {
  /** Open the Agent launcher with the fields set with this checkout. */
  onNewAgentAt: (at: WorkspaceStartAt) => void
  /** Start an agent with the chosen provider directly at this location. */
  onNewAgentWithProviderAt: (at: WorkspaceStartAt, provider: AgentProvider) => void
  /** Open the Terminal launcher with the fields set with this checkout. */
  onNewTerminalAt: (at: WorkspaceStartAt) => void
  /** Start a terminal with the chosen shell directly at this location. */
  onNewTerminalWithShellAt: (at: WorkspaceStartAt, shell: string) => void
  /** Show the Browser launcher for this Worker and location. */
  onNewBrowserAt: (at: WorkspaceStartAt) => void
  /** Show the Computer launcher for this Worker and location. */
  onNewComputerAt: (at: WorkspaceStartAt) => void
}

/**
 * Bind location-scoped {@link WorkspaceStartActions} to one lazy target so
 * menus (`BranchContextMenu`, `FolderContextMenu`) share a single binding seam.
 */
export function bindNewTabActions(
  actions: WorkspaceStartActions,
  getAt: () => WorkspaceStartAt | undefined,
): NewTabActions {
  const run = (fn: (at: WorkspaceStartAt) => void) => {
    const at = getAt()
    if (at)
      fn(at)
  }
  return {
    onNewAgent: provider => run(at => actions.onNewAgentWithProviderAt(at, provider)),
    onNewAgentAdvanced: () => run(at => actions.onNewAgentAt(at)),
    onNewTerminalWithShell: shell => run(at => actions.onNewTerminalWithShellAt(at, shell)),
    onNewTerminalAdvanced: () => run(at => actions.onNewTerminalAt(at)),
    onNewBrowser: () => run(at => actions.onNewBrowserAt(at)),
    onNewComputer: () => run(at => actions.onNewComputerAt(at)),
  }
}
