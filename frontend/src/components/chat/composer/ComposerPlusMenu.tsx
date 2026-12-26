import type { JSX } from 'solid-js'
import type { PermissionPresetKind, ProviderPermissionPreset, ProviderPermissionPresets, ProviderSettingChangeHandler } from '~/components/chat/providerSettings'
import type { WorkingTreeInfo } from '~/components/common/WorkingTree'
import type { BranchMenuActions } from '~/components/workspace/branchActions'
import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import type { EnterKeyMode } from '~/lib/browserPreferences'
import type { AgentRestartAction } from '~/stores/tab.types'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Paperclip from 'lucide-solid/icons/paperclip'
import Plus from 'lucide-solid/icons/plus'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { PERMISSION_PRESET_SPECS, permissionPresetActive, permissionPresetAvailable, samePermissionPreset, usablePresets } from '~/components/chat/providerSettings'
import { hasOptions } from '~/components/chat/settingsGroups'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { CheckoutRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { WorkingTreeTooltip } from '~/components/common/WorkingTree'
import { BranchContextMenu } from '~/components/workspace/BranchContextMenu'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { formatShortcut } from '~/lib/shortcuts/display'
import { menuSubTrigger, menuSubTriggerLabel } from '~/styles/shared.css'
import * as styles from './composer.css'
import { OptionGroupPopover } from './OptionGroupPopover'

/**
 * Props for the composer's `[+]` menu.
 */
export interface ComposerPlusMenuProps {
  /** The full option-group catalog. */
  optionGroups: AvailableOptionGroup[] | undefined
  /** Optimistic option-value map keyed by group id. */
  optionValues: Record<string, string>
  /**
   * The permission presets that the agent's provider offers, as the Worker
   * publishes them with the agent. Omit for none.
   */
  permissionPresets?: ProviderPermissionPresets
  /** Dispatch a settings change (any axis). Optional to match the panel's `onChange?`. */
  onSettingChange?: ProviderSettingChangeHandler
  /** Open the OS file picker. Disabled during a control request. */
  onAttachFile: () => void
  /** Whether attaching files is currently allowed (false during control requests). */
  canAttach: boolean
  /**
   * Whether the composer accepts input at all (false for a non-steerable
   * subagent). Such a composer can neither send nor apply a settings change,
   * so the settings submenus, the permission actions, and attach all honour it.
   * The view toggles below stay live: they are local preferences.
   */
  /**
   * Why the composer accepts no input, when it does not. Its PRESENCE is what
   * disables the attach item and every settings submenu, so a dead item with no
   * stated reason is unrepresentable.
   *
   * It is the SAME string the panel gives the editor as its disabled
   * placeholder, so the box and this menu state one reason and cannot disagree.
   */
  disabledReason?: string
  /** Specifies why only the attach item is unavailable. */
  attachmentDisabledReason?: string
  /**
   * Whether a settings change is in flight. A model or effort change relaunches
   * the session and takes seconds, and every settings surface flips its label
   * optimistically the moment the user picks a value — so without a busy marker the
   * user cannot tell an applied change from a pending one, and picks again.
   *
   * The marker lives on this menu's trigger, not on the status bar: the bar is a
   * preference this menu can switch off, which would otherwise take the only
   * feedback with it.
   */
  settingsLoading?: boolean
  /** Resolved Enter-key mode. */
  enterKeyMode: () => EnterKeyMode
  /** Toggle Enter-key mode. */
  onToggleEnterMode: () => void
  /** Whether the send key also steers the message into a running turn. */
  steerOnSend: () => boolean
  /** Toggle whether the send key also steers. */
  onToggleSteerOnSend: () => void
  /**
   * The checkout the branch submenu identifies, resolved from {@link repoGitView}.
   * The submenu renders only when its `name` is set, matching the status-bar
   * chip.
   *
   * REQUIRED, and passed whole — the same value the status bar receives, from
   * the same accessor. See {@link ComposerStatusBarProps.workingTree} for why
   * neither surface applies a default of its own.
   */
  workingTree: WorkingTreeInfo
  /**
   * Every branch-submenu action, already bound to this agent's branch. Omit to
   * hide the submenu — its trigger opens a menu, so a trigger with no actions
   * would open one of dead items.
   */
  branchActions?: BranchMenuActions
  /** The Worker the branch is checked out on, for the submenu's own lists. */
  branchWorkerId?: string
  /** Why every branch action is unusable (e.g. the Worker is offline). */
  branchDisabledReason?: string
  /** Whether the status bar is shown. */
  showStatusBar: () => boolean
  /** Toggle status-bar visibility. */
  onToggleStatusBar: () => void
  /**
   * Renders the agent-info rows (context usage, rate limits, session). Omit to
   * hide the item. The status bar shows the same rows behind its own trigger,
   * but the bar can be switched off — and unlike every settings axis, this
   * information has no other home, so the menu carries it too.
   *
   * A FUNCTION, not a rendered element, for the same reason as
   * `ComposerStatusBar.infoTrigger`: Solid turns a JSX prop VALUE into a getter,
   * so an element built inside one is rebuilt whenever the getter's
   * dependencies change. Here that discarded and recreated every row of an open
   * card — resetting each copy button's "copied" check and dropping any text
   * the user selected in it — on every status push.
   */
  agentInfo?: () => JSX.Element
  /**
   * Opens the secrets that the agent's runtime stores for its shell commands.
   * Omit to hide the item, as for an agent whose runtime stores none.
   */
  restartAction?: AgentRestartAction | undefined
  onOpenStoredSecrets?: () => void
}

/** Groups sorted by backend order, dropping empty groups. */
function sortedGroups(groups: AvailableOptionGroup[] | undefined): AvailableOptionGroup[] {
  return [
    ...(groups ?? []),
  ]
    .filter(hasOptions)
    .sort((a, b) => a.order - b.order)
}

/**
 * Everything that decides WHICH ROWS EXIST between the attach item and the two
 * view toggles. See the `structure` memo, which holds one of these still.
 */
interface MenuStructure {
  groupIds: string[]
  permissionActions: PermissionAction[]
  branchName?: string
  /**
   * Frozen WITH the branch name, because it identifies the destructive item rather
   * than merely labelling it. A live kind under a held name lets "Delete
   * branch..." become "Delete Worktree..." beneath a pointer already aimed at
   * it, which is the same hazard as a row sliding into that place — the user
   * now clicks an action that removes a directory after reading one that does
   * not. The other fields of the checkout (its directory, its diff badge) stay
   * live: those are labels, and staleness there would be its own bug.
   */
  isWorktree: boolean
  /**
   * Frozen WITH the branch name for the same reason the kind is: the submenu
   * renders only when both are present, so a live bundle under a held name
   * could leave the row on screen with nothing behind it. The bundle's own
   * closures still read the branch at CLICK time, so freezing it here holds the
   * row still without acting on stale data.
   */
  branchActions?: BranchMenuActions
  agentInfo?: () => JSX.Element
  restart?: AgentRestartAction
  openStoredSecrets?: () => void
}

/** Whether `s` draws anything BETWEEN the attach item and the view toggles. */
function hasMenuRows(s: MenuStructure): boolean {
  return s.groupIds.length > 0 || !!s.branchName || !!s.agentInfo || !!s.openStoredSecrets || !!s.restart || s.permissionActions.length > 0
}

interface PermissionAction {
  kind: PermissionPresetKind
  label: string
  testId: string
  preset: ProviderPermissionPreset
}

function permissionActionsFor(
  presets: ProviderPermissionPresets | undefined,
  groups: AvailableOptionGroup[] | undefined,
): PermissionAction[] {
  // The same `usablePresets` rule the control-request pill group follows, so the
  // menu and a banner's pills cannot offer different preset sets.
  const usable = usablePresets(presets, groups)
  const actions: PermissionAction[] = []
  for (const spec of PERMISSION_PRESET_SPECS) {
    const preset = usable[spec.kind]
    if (preset) {
      actions.push({
        kind: spec.kind,
        label: spec.fullLabel,
        testId: `composer-${spec.kind}-permissions`,
        preset,
      })
    }
  }
  return actions
}

/**
 * The composer's `[+]` menu: attach file, settings (one submenu per option
 * group + permission actions), the two send-key toggles, and the status-bar
 * toggle. This is the single comprehensive settings surface — the status-bar chips are
 * quick-access shortcuts to the same groups via the same `onSettingChange`.
 */
export function ComposerPlusMenu(props: ComposerPlusMenuProps): JSX.Element {
  // Only the ids drive the submenu list, so a catalog re-broadcast that leaves
  // the set of groups unchanged produces an identical array and `For` keeps
  // every submenu's DOM. Each submenu resolves its own group from the catalog.
  const liveGroupIds = createMemo(() => sortedGroups(props.optionGroups).map(g => g.id), undefined, {
    equals: shallowEqualArrays,
  })

  // `equals` for the same reason liveGroupIds carries one: a status push re-broadcasts
  // the whole catalog, and permissionActionsFor allocates a fresh array of fresh objects
  // every call. Without this, an identical catalog still produced a new value, the
  // `structure` memo re-ran, and `For` destroyed and rebuilt both permission rows.
  const livePermissionActions = createMemo(() => permissionActionsFor(props.permissionPresets, props.optionGroups), undefined, {
    equals: (a, b) => a.length === b.length
      && a.every((action, i) => action.kind === b[i]!.kind && samePermissionPreset(action.preset, b[i]!.preset)),
  })

  const [open, setOpen] = createSignal(false)

  /**
   * Hold the row structure while the menu is open.
   *
   * A status update can add groups, branch details, agent info, the stored
   * secrets, or permission actions above the two toggles. New rows can move the target under a pointer.
   * A user could then select a different action.
   *
   * Read `open()` first. When the open menu has rows, return `prev` before
   * reading live props. The memo then follows only `open` until the menu closes.
   * `hasMenuRows(prev)` reads a plain snapshot and adds no subscription.
   *
   * Keep one snapshot because `hasMiddleSection` depends on several fields.
   * Separate snapshots could draw a divider without the rows it separates.
   * An empty middle section has no rows to hold, so its first status update
   * can add rows while the menu stays open. Later additions wait for a close.
   * `./OptionGroupPopover` applies the same rule to its option list.
   *
   * An empty menu can still gain rows under a pointer. Holding it instead
   * would leave those actions unavailable until the user closes the menu.
   * Labels, selected state, disabled reasons, and the spinner stay live.
   */
  const structure = createMemo<MenuStructure>((prev) => {
    if (open() && prev !== undefined && hasMenuRows(prev))
      return prev
    // Built by assignment rather than one literal: the optional fields are set
    // only when they hold a value, which exactOptionalPropertyTypes demands and
    // `hasMenuRows`/`heldBranch` read the same either way.
    const next: MenuStructure = {
      groupIds: liveGroupIds(),
      permissionActions: livePermissionActions(),
      isWorktree: props.workingTree.isWorktree,
    }
    // The submenu needs BOTH a name to show and actions to run, so the two
    // travel as one fact: `branchName` is set only when the bundle is there,
    // and `hasMenuRows` below then fences the region correctly either way.
    const branchActions = props.branchActions
    if (branchActions) {
      next.branchActions = branchActions
      const name = props.workingTree.name
      if (name !== '')
        next.branchName = name
    }
    if (props.agentInfo !== undefined)
      next.agentInfo = props.agentInfo
    if (props.onOpenStoredSecrets !== undefined)
      next.openStoredSecrets = props.onOpenStoredSecrets
    if (props.restartAction)
      next.restart = props.restartAction
    return next
  })

  const liveRestart = () => {
    const held = structure().restart
    const action = props.restartAction
    return action && held?.agentId === action.agentId && held.kind === action.kind
      && !held.disabled && !action.disabled
      ? held
      : undefined
  }
  const groupIds = () => structure().groupIds
  const permissionActions = () => structure().permissionActions
  const branchName = () => structure().branchName
  const agentInfo = () => structure().agentInfo
  const openStoredSecrets = () => structure().openStoredSecrets
  /** The held facts of the branch submenu, or undefined when it draws none. */
  const heldBranch = () => {
    const { branchName: name, branchActions, isWorktree } = structure()
    return name && branchActions
      ? { name, actions: branchActions, isWorktree }
      : undefined
  }

  // Whether anything renders BETWEEN the attach item and the view toggles. Both
  // rules that fence that region are drawn only when it is non-empty: a fresh
  // tab before its first status push has no groups, no branch, no agent info, no
  // stored secrets and no permission actions, and two unconditional rules then
  // landed side by side.
  //
  // Derived from the HELD snapshot through the same predicate the freeze reads,
  // so the rules, the rows they fence, and the decision to hold them still
  // cannot disagree about what is drawn.
  const hasMiddleSection = () => hasMenuRows(structure())

  const attachDisabledReason = () => {
    if (props.disabledReason)
      return props.disabledReason
    if (props.attachmentDisabledReason)
      return props.attachmentDisabledReason
    return props.canAttach ? undefined : 'Answer the agent before you attach a file.'
  }

  const permissionActionAvailable = (action: PermissionAction) => {
    const currentPreset = props.permissionPresets?.[action.kind]
    return samePermissionPreset(currentPreset, action.preset) && permissionPresetAvailable(currentPreset, props.optionGroups)
  }

  return (
    <DropdownMenu
      // Drives the structure freeze above: the rows may not change shape under
      // a pointer that is already aimed at one of them.
      onToggle={setOpen}
      trigger={triggerProps => (
        <Tooltip text={props.settingsLoading ? 'Applying a settings change…' : 'Add, Settings, and More'} ariaLabel>
          <button
            type="button"
            class={styles.plusButton}
            data-testid="composer-plus-trigger"
            {...triggerProps}
          >
            {/* The in-flight marker rides the `[+]` button because this button
                is the one settings surface that is ALWAYS present: the status
                bar is a preference this very menu can switch off. The button
                stays clickable while it spins. */}
            <Show when={props.settingsLoading} fallback={<Icon icon={Plus} size="sm" />}>
              <Spinner size="xs" data-testid="settings-loading-spinner" />
            </Show>
          </button>
        </Tooltip>
      )}
      class={styles.plusPopover}
      data-testid="composer-plus-popover"
    >
      <DisabledReasonMenuItem
        reason={attachDisabledReason()}
        data-testid="composer-attach-file"
        onClick={() => props.onAttachFile()}
      >
        <Icon icon={Paperclip} size="xs" />
        Attach File…
      </DisabledReasonMenuItem>

      <Show when={hasMiddleSection()}><hr /></Show>

      {/* Keyed by group id, not by the group object: the worker re-broadcasts
          the whole catalog on every status push, so the group that the user
          changes arrives as a fresh object. Keying by object would dispose
          and recreate that submenu — the one whose popover is open — mid-click. */}
      <For each={groupIds()}>
        {id => (
          <PlusGroupSubmenu
            groupId={id}
            optionGroups={props.optionGroups}
            optionValues={props.optionValues}
            {...(props.onSettingChange === undefined
              ? {}
              : { onChange: props.onSettingChange })}
            {...(props.disabledReason === undefined
              ? {}
              : { disabledReason: props.disabledReason })}
          />
        )}
      </For>

      {/* Divide the two kinds of item: above are the axes that configure what
          the agent DOES, below is the session that it works in — its branch and
          its usage. Guarded on BOTH sides, so an agent that reports no option
          groups, or none of the session items, cannot leave this rule stranded
          against the one above or below it. */}
      <Show when={groupIds().length > 0 && (branchName() || agentInfo() || openStoredSecrets() || structure().restart)}>
        <hr />
      </Show>

      {/* The branch axis, for the same reason every option group is here: the
          status bar that normally hosts it is a preference this menu can switch
          off, and the only other route is the sidebar — which is itself hidden
          behind a toggle on a narrow layout. Same menu items, same guard. */}
      <Show when={heldBranch()}>
        {branch => (
          <BranchContextMenu
            isWorktree={branch().isWorktree}
            workerId={props.branchWorkerId ?? ''}
            branchName={branch().name}
            checkoutPath={props.workingTree.directory}
            actions={branch().actions}
            newTabActions={branch().actions}
            {...(props.branchDisabledReason === undefined
              ? {}
              : { disabledReason: props.branchDisabledReason })}
            data-testid="composer-plus-branch-popover"
            trigger={triggerProps => (
              // The trigger stays enabled — the items inside it are what the
              // Worker guard disables — so the reason needs a real tooltip here.
              // Absent a reason it carries what the status-bar chip carries: the
              // kind of checkout and its directory. This menu exists because the
              // status bar is a preference the user can switch off, so it has to
              // state everything the bar states, through the same component.
              //
              // The HELD kind and the HELD name, so the rows agree with the
              // item below them while the menu is open; the directory and the
              // badge stay live.
              <WorkingTreeTooltip
                {...(props.branchDisabledReason === undefined
                  ? {}
                  : { disabledReason: props.branchDisabledReason })}
                info={{
                  ...props.workingTree,
                  isWorktree: branch().isWorktree,
                  name: branch().name,
                  ...(props.workingTree.workerId ?? props.branchWorkerId
                    ? { workerId: props.workingTree.workerId ?? props.branchWorkerId }
                    : {}),
                }}
              >
                <button
                  type="button"
                  role="menuitem"
                  class={menuSubTrigger}
                  data-testid="composer-plus-branch"
                  {...triggerProps}
                >
                  <span class={menuSubTriggerLabel}>
                    <CheckoutRefIcons
                      kind={branch().isWorktree
                        ? 'worktree'
                        : 'branch'}
                      {...(props.workingTree.workerId ?? props.branchWorkerId
                        ? { workerId: props.workingTree.workerId ?? props.branchWorkerId }
                        : {})}
                      size="xs"
                    />
                    {branch().name}
                  </span>
                  <Icon icon={ChevronRight} size="xs" />
                </button>
              </WorkingTreeTooltip>
            )}
          />
        )}
      </Show>

      <Show when={agentInfo()}>
        {rows => (
          <DropdownMenu
            trigger={triggerProps => (
              <button
                type="button"
                role="menuitem"
                class={menuSubTrigger}
                data-testid="composer-agent-info"
                {...triggerProps}
              >
                Agent Info
                <Icon icon={ChevronRight} size="xs" />
              </button>
            )}
            // A card of labelled rows, not a list of items: `card` keeps a
            // click on a row (or a drag across it, to select the text) from
            // closing the card, and carries the same surface the status bar's
            // copy of this card uses.
            as="card"
            data-testid="composer-agent-info-popover"
          >
            {rows()()}
          </DropdownMenu>
        )}
      </Show>

      <Show when={openStoredSecrets()}>
        {open => (
          <button
            type="button"
            role="menuitem"
            data-testid="composer-stored-secrets"
            onClick={() => open()()}
          >
            Stored Secrets…
          </button>
        )}
      </Show>

      <Show when={structure().restart}>
        {held => (
          <button type="button" role="menuitem" disabled={!liveRestart()} onClick={() => liveRestart()?.run()}>
            {held().label}
          </button>
        )}
      </Show>

      <Show when={permissionActions().length > 0}>
        <hr />
        <For each={permissionActions()}>
          {action => (
            <button
              type="button"
              role="menuitem"
              data-testid={action.testId}
              disabled={!props.onSettingChange || !!props.disabledReason || !permissionActionAvailable(action)
                || permissionPresetActive(action.preset, props.optionGroups, props.optionValues)}
              onClick={() => props.onSettingChange?.({
                sets: { ...action.preset.sets },
                permissionPreset: action.kind,
              })}
            >
              {action.label}
            </button>
          )}
        </For>
      </Show>

      <Show when={hasMiddleSection()}><hr /></Show>

      <DropdownMenuCheckableItem
        kind="checkbox"
        label={`Send with ${formatShortcut('$mod+Enter')}`}
        checked={props.enterKeyMode() === 'cmd-enter-sends'}
        onSelect={() => props.onToggleEnterMode()}
      />

      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Send and Steer"
        checked={props.steerOnSend()}
        onSelect={() => props.onToggleSteerOnSend()}
      />

      <DropdownMenuCheckableItem
        kind="checkbox"
        label="Show Status Bar"
        checked={props.showStatusBar()}
        onSelect={() => props.onToggleStatusBar()}
      />
    </DropdownMenu>
  )
}

/**
 * One option-group submenu inside the `[+]` ▸ settings area, rendered with the
 * nested-DropdownMenu submenu pattern (the same one `WorkspaceContextMenu`'s
 * "Move to" uses).
 */
function PlusGroupSubmenu(props: {
  groupId: string
  optionGroups: AvailableOptionGroup[] | undefined
  optionValues: Record<string, string>
  onChange?: ProviderSettingChangeHandler
  /** Why the composer accepts no changes; its presence disables the options. */
  disabledReason?: string
}): JSX.Element {
  return (
    <OptionGroupPopover
      groupId={props.groupId}
      optionGroups={props.optionGroups}
      optionValues={props.optionValues}
      {...(props.onChange === undefined
        ? {}
        : { onChange: props.onChange })}
      {...(props.disabledReason === undefined
        ? {}
        : { disabledReason: props.disabledReason })}
      popoverClass={styles.subPopover}
      // The status-bar chip renders the SAME group with the same per-option
      // test ids, so a locator for an option matches twice. A name on this popover
      // lets a caller say which surface it means.
      popoverTestId={`composer-group-${props.groupId}-popover`}
      trigger={(triggerProps, view) => (
        <button
          type="button"
          role="menuitem"
          class={menuSubTrigger}
          data-testid={`composer-group-${props.groupId}`}
          {...triggerProps}
        >
          {view.label}
          <Icon icon={ChevronRight} size="xs" />
        </button>
      )}
    />
  )
}
