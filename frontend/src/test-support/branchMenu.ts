import type { Mock } from 'vitest'
import type { BranchMenuActions, BranchMutationActions, BranchRefActions } from '~/components/workspace/branchActions'
import type { NewTabActions, WorkspaceStartActions } from '~/components/workspace/workspaceStartActions'
import { vi } from 'vitest'

/** A {@link BranchMutationActions} bundle whose every action is a spy. */
export type StubBranchMutationActions = { [K in keyof BranchMutationActions]: Mock<BranchMutationActions[K]> }

/** A {@link NewTabActions} bundle whose every action is a spy. */
export type StubNewTabActions = { [K in keyof NewTabActions]: Mock<NewTabActions[K]> }

/** A {@link BranchMenuActions} bundle whose every action is a spy. */
export type StubBranchMenuActions = { [K in keyof BranchMenuActions]: Mock<BranchMenuActions[K]> }

/** A {@link BranchRefActions} bundle whose every action is a spy. */
export type StubBranchRefActions = { [K in keyof BranchRefActions]: Mock<BranchRefActions[K]> }

/** Bound branch-mutation actions (`onChangeBranch`, `onDeleteBranch`) as spies. */
export function stubBranchMutationActions(): StubBranchMutationActions {
  return {
    onChangeBranch: vi.fn(),
    onDeleteBranch: vi.fn(),
  }
}

/** Bound new-tab actions (`onNewAgent*`, `onNewTerminal*`) as spies. */
export function stubNewTabActions(): StubNewTabActions {
  return {
    onNewAgent: vi.fn(),
    onNewAgentAdvanced: vi.fn(),
    onNewTerminalWithShell: vi.fn(),
    onNewTerminalAdvanced: vi.fn(),
    onNewBrowser: vi.fn(),
    onNewComputer: vi.fn(),
  }
}

/**
 * A complete BOUND bundle (branch mutations + new-tab actions), for composer
 * surfaces (`WorkingTreeChip`, `ComposerPlusMenu`) and `BranchContextMenu` tests.
 */
export function stubBranchMenuActions(): StubBranchMenuActions {
  return {
    ...stubBranchMutationActions(),
    ...stubNewTabActions(),
  }
}

/**
 * A complete UNBOUND branch-mutation bundle for the sidebar: every spy takes
 * the row's `BranchRef` as its first argument, so a test can assert which row
 * fired. Tab-creation spies live on {@link stubWorkspaceStartActions}.
 */
export function stubBranchRefActions(): StubBranchRefActions {
  return {
    onChangeBranch: vi.fn(),
    onDeleteBranch: vi.fn(),
  }
}

/** A {@link WorkspaceStartActions} bundle whose every action is a spy. */
export type StubWorkspaceStartActions = { [K in keyof WorkspaceStartActions]: Mock<WorkspaceStartActions[K]> }

/**
 * Location-scoped tab-creation actions ({@link WorkspaceStartActions}) as spies.
 *
 * Shared for the same reason as the branch bundles above: a new action added to
 * {@link WorkspaceStartActions} makes every caller fail to compile in ONE
 * place, instead of silently leaving the new item unwired in each suite.
 */
export function stubWorkspaceStartActions(): StubWorkspaceStartActions {
  return {
    onNewAgentAt: vi.fn(),
    onNewAgentWithProviderAt: vi.fn(),
    onNewTerminalAt: vi.fn(),
    onNewTerminalWithShellAt: vi.fn(),
    onNewBrowserAt: vi.fn(),
    onNewComputerAt: vi.fn(),
  }
}
