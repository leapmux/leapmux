import type { Component, JSX } from 'solid-js'
import type { BranchMutationActions } from './branchActions'
import type { RepositoryCheckout } from './RepositoryMenuItems'
import type { NewTabActions } from './workspaceStartActions'
import type { ContextMenuTargetProps, DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { ChangeBranchMode } from '~/hooks/useGitModeState'
import { createSignal, Show } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { rowContextMenuTrigger } from '~/components/common/moreHorizontalTrigger'
import { workingTreeDeleteLabel } from '~/components/common/WorkingTree'
import { GitMode, gitModeMenuLabel } from '~/hooks/useGitModeState'
import { escapeMarkdownProse, formatFileMention } from '~/lib/quoteUtils'
import { dangerMenuItem } from '~/styles/shared.css'
import { RepositoryMenuItems } from './RepositoryMenuItems'
import { WorkerNewTabMenuItems } from './WorkerNewTabMenuItems'

/** Acts on every tab of one checkout. */
export interface CheckoutTabActions {
  onMoveToNewWorkspace: () => void
  onArchiveTabs: () => void
  /** Why this browser cannot create the new workspace now, or undefined when it can. */
  blockedReason?: string | undefined
}

interface BranchContextMenuProps extends ContextMenuTargetProps {
  'locationItems'?: JSX.Element
  /** Branch mutations (change / delete), already bound to one branch. */
  'actions': BranchMutationActions
  /** Absent when the workspace holds nothing but this checkout. */
  'tabActions'?: CheckoutTabActions | undefined
  /** Location-scoped tab-creation actions bound to this checkout, if wired. */
  'newTabActions'?: NewTabActions | undefined
  /**
   * The Worker the branch is checked out on. The menu lists THIS Worker's agent
   * providers and shells, and states whether it can open a Browser tab, which
   * is the whole point of asking for it: the lists
   * the app already holds belong to whichever Worker the active tab sits on,
   * and that is a different machine whenever the row is on another one.
   */
  'workerId': string
  'branchName'?: string | undefined
  'checkoutPath'?: string | undefined
  /**
   * True iff the row's checkout is a linked worktree. It labels the DELETE item
   * only: deleting a worktree removes a whole directory, and calling that
   * "Delete Branch..." is how a user destroys a directory they meant to keep.
   *
   * The three CHANGE items keep their names either way, because a worktree has
   * a branch checked out and the dialog still changes that branch.
   */
  'isWorktree': boolean
  /**
   * The checkout this branch sits in, which the `Repository` section acts on.
   * Omit to render no such section.
   *
   * Optional because the two composer surfaces that render this menu -- the
   * status bar's branch chip and the `[+]` menu -- hold a branch and a Worker
   * but neither the repository's origin URL nor whether that Worker is this
   * machine. Both answers live in the sidebar's tree, so the sidebar supplies
   * them and the composer omits the section rather than showing a thinner
   * copy of it.
   */
  'repository'?: () => RepositoryCheckout
  /**
   * Why branch management and tab creation are unavailable, if they are. Each action
   * runs on the Worker the repository is on -- one reads the branch state,
   * another mutates it, and the rest start an agent or a terminal there -- so
   * one reason disables the whole menu rather than one item at a time.
   *
   * The reason is the whole point of disabling rather than hiding: a row that
   * silently loses its menu reads as a bug, whereas a dimmed item that states a
   * reason says which machine to bring back. Dimming and the not-allowed cursor
   * come from oat's global `:disabled` rule, so `disabled` is the whole styling
   * contract here.
   *
   * Known limitation, accepted deliberately: a natively disabled button is out
   * of the focus order, so a keyboard user cannot open the tooltip from the
   * keyboard. `<Tooltip>` still leaves the reason in `aria-describedby` for as
   * long as the control is disabled, which is the route a screen reader takes.
   * `aria-disabled` plus a click guard would keep it focusable, but every other
   * menu in the app uses native `disabled` and takes its styling from that
   * global rule -- so a switch here alone would split the pattern and need its
   * own `[aria-disabled]` styling. Move all the menus together instead.
   */
  'disabledReason'?: string
  /**
   * Optional reason that disables ONLY branch-mutation actions (Switch, Create
   * branch, Create worktree, Delete) while keeping new-tab creation and the
   * Repository block enabled — e.g. an unborn HEAD with no commits yet.
   */
  'branchMutationDisabledReason'?: string
  /**
   * DropdownMenu `trigger` render-prop for the open affordance. Defaults to the
   * sidebar's kebab (`rowContextMenuTrigger()`); the composer's branch chip
   * supplies a branch-name button here so the same menu items surface from a
   * different trigger.
   */
  'trigger'?: (triggerProps: DropdownTriggerProps) => JSX.Element
  /** data-testid applied to the popover element. */
  'data-testid'?: string
}

// Per-row trigger+children wrapper around DropdownMenu. The menu items
// close over their row's branch data via the bound `actions` bundle, so
// there's no shared overlay state to thread.
export const BranchContextMenu: Component<BranchContextMenuProps> = (props) => {
  // Load worker lists on open so hidden branch menus do not start scans.
  // Provider availability is shared with other surfaces for the same worker.
  const [menuOpen, setMenuOpen] = createSignal(false)

  /** Reason blocking branch-specific mutations (offline worker OR unborn HEAD). */
  const branchMutationDisabledReason = () => props.disabledReason ?? props.branchMutationDisabledReason

  /** One change item. The three differ only in their mode. */
  const changeItem = (mode: ChangeBranchMode) => (
    <DisabledReasonMenuItem
      reason={branchMutationDisabledReason()}
      onClick={() => props.actions.onChangeBranch(mode)}
    >
      {gitModeMenuLabel(mode)}
    </DisabledReasonMenuItem>
  )

  return (
    <DropdownMenu
      trigger={props.trigger ?? rowContextMenuTrigger()}
      {...(props.contextMenuFor !== undefined
        ? { contextMenuFor: props.contextMenuFor }
        : {})}
      onToggle={setMenuOpen}
      data-testid={props['data-testid'] ?? 'branch-context-menu'}
    >
      {/* These children mount eagerly, which is safe even while this menu
          serves as a SUBMENU (the composer's `[+]` branch item):
          `DropdownMenu`'s roving focus skips an item inside a nested popover
          that is closed, so they are not ArrowDown stops or type-ahead
          matches until this menu opens.

          The three modes the Change branch dialog offers, each opening it with
          its own radio already selected. One item per mode, because a single
          "Change branch..." made the user open the dialog to discover that
          "Create new worktree" lived inside it.

          The label comes from `gitModeMenuLabel`, which is the dialog's own
          radio label plus the three dots an item that opens a dialog carries.
          One table, so the item the user picks states what they then see -- and
          renaming a radio cannot leave this menu stating the old name. */}
      {props.locationItems}
      {changeItem(GitMode.SwitchBranch)}
      {changeItem(GitMode.CreateBranch)}
      {changeItem(GitMode.CreateWorktree)}
      <Show when={menuOpen() && props.branchName}>
        {branchName => (
          <MentionInChatMenuItem
            source={{ workerId: props.workerId, gitToplevel: props.checkoutPath }}
            text={(destination) => {
              const path = props.checkoutPath
                ? formatFileMention(destination.formatSourcePath(props.checkoutPath))
                : undefined
              const name = escapeMarkdownProse(branchName())
              if (props.isWorktree && path)
                return `Worktree ${path} (branch ${name})`
              return path
                ? `Branch ${name} at ${path}`
                : `Branch ${name}`
            }}
            testId="branch-mention-button"
            separatorBefore
          />
        )}
      </Show>
      <Show when={props.tabActions}>
        {tabActions => (
          <>
            <hr />
            <DisabledReasonMenuItem
              reason={tabActions().blockedReason}
              data-testid="branch-move-to-new-workspace"
              onClick={() => tabActions().onMoveToNewWorkspace()}
            >
              Move Checkout to New Workspace
            </DisabledReasonMenuItem>
            <DisabledReasonMenuItem
              reason={tabActions().blockedReason}
              data-testid="branch-archive-tabs"
              onClick={() => tabActions().onArchiveTabs()}
            >
              Archive Checkout Tabs…
            </DisabledReasonMenuItem>
          </>
        )}
      </Show>
      <hr />
      <DisabledReasonMenuItem
        reason={branchMutationDisabledReason()}
        class={dangerMenuItem}
        onClick={() => props.actions.onDeleteBranch()}
      >
        {`${workingTreeDeleteLabel(props.isWorktree)}…`}
      </DisabledReasonMenuItem>
      <Show when={props.newTabActions}>
        {newTabActions => (
          <>
            <hr />
            {/* The same block the tab bar's + menu renders, WITHOUT its shortcut
                hints: those keys open a tab at the current tab's working directory,
                and these items open one at this branch's checkout. */}
            <WorkerNewTabMenuItems
              workerId={props.workerId}
              enabled={menuOpen()}
              {...(props.disabledReason !== undefined
                ? { disabledReason: props.disabledReason }
                : {})}
              actions={newTabActions()}
            />
          </>
        )}
      </Show>
      {/* Repository commands use the checkout details already available to the menu.
          They do not need a live connection to the checkout's Worker. */}
      {/* Mounted on OPEN, unlike everything above it. One of these menus
          exists per branch row of every workspace, and this block builds a
          resource of its own -- so an eager mount pays for a probe context
          on every row in the sidebar to serve the one menu a user opens. */}
      <Show when={menuOpen()
        ? props.repository
        : undefined}
      >
        {repository => (
          <>
            <hr />
            <RepositoryMenuItems checkout={repository()} />
          </>
        )}
      </Show>
    </DropdownMenu>
  )
}
