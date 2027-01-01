import type { JSX } from 'solid-js'
import type { ProviderSettingChangeHandler } from '~/components/chat/providerSettings'
import type { WorkingTreeInfo } from '~/components/common/WorkingTree'
import type { BranchMenuActions } from '~/components/workspace/branchActions'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import { Show } from 'solid-js'
import { pluginFor } from '~/components/chat/providers/registry'
import { groupHasOptions, OPTION_ID_EFFORT, OPTION_ID_MODEL } from '~/components/chat/settingsGroups'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './composer.css'
import { OptionAxisChip } from './OptionAxisChip'
import { WorkingTreeChip } from './WorkingTreeChip'

/**
 * Props for the composer status bar.
 */
export interface ComposerStatusBarProps {
  /** The agent (carries option groups, git status, provider). */
  agent?: AgentInfo
  /** Optimistic option-value map keyed by group id. */
  optionValues: Record<string, string>
  /** Dispatch a settings change for the model/effort/mode chips. Optional to match the panel's `onChange?`. */
  onSettingChange?: ProviderSettingChangeHandler
  /**
   * The checkout the branch chip names, resolved from {@link repoGitView}.
   *
   * REQUIRED, and passed whole. The bar owns no git state and applies no
   * default: the panel above it resolves the whole value once, so the chip here
   * and the `[+]` menu's branch row — the two surfaces one preference toggles
   * between — cannot read two different answers. An optional prop with a
   * `?? false` repair here would let a new host omit the kind and paint a
   * worktree as a branch, with no compile error.
   */
  workingTree: WorkingTreeInfo
  /**
   * Every branch-chip action, already bound to this agent's branch. Undefined
   * leaves the chip out: the panel resolves it and the guard together, so a
   * chip with no actions would be a trigger that opens a menu of dead items.
   */
  branchActions?: BranchMenuActions
  /** The Worker the branch is checked out on, for the menu's own lists. */
  branchWorkerId?: string
  /** Why the branch actions are unusable (e.g. worker offline). */
  branchDisabledReason?: string
  /**
   * Why the composer accepts no input at all, when it does not (a non-steerable
   * subagent). The chips dispatch real settings RPCs, so they must honour it —
   * and its PRESENCE is what disables them, so a dead chip always states the
   * same reason the rest of the composer states.
   */
  disabledReason?: string
  /**
   * Renders the right-cluster info trigger (ContextUsage + RateLimit popover).
   * Omit when the agent has nothing to show.
   *
   * A FUNCTION, not a rendered element. Solid turns a JSX prop VALUE into a
   * getter, so an element built inside one is discarded and rebuilt whenever the
   * getter's dependencies change — and the panel's `agent` prop takes a new
   * identity on every tab update, several times per active turn. The insert
   * effect would then swap the live node, disposing the popover the user is
   * reading. A stable function reference cannot churn: `Show`'s
   * truthiness memo below absorbs everything except an actual appear/disappear.
   */
  infoTrigger?: () => JSX.Element
  onOpenSideChat?: (() => void) | undefined
  /** Whether somebody can answer about this agent in a side chat. */
  canAskSideChat?: boolean | undefined
}

/** A group is present and offers at least one option. */
function hasGroup(agent: AgentInfo | undefined, id: string): boolean {
  return groupHasOptions(agent?.optionGroups, id)
}

/**
 * The slim status bar beneath the composer box: left cluster = working-tree
 * chip + Model/Effort/Mode chips; right cluster = the session info trigger
 * (ContextUsage + RateLimit). Each chip is hidden when its underlying group is
 * absent (pre-handshake model, a provider without effort, etc.), mirroring the
 * fused trigger label's `hasGroup` test.
 */
export function ComposerStatusBar(props: ComposerStatusBarProps): JSX.Element {
  // The provider-declared mode axis (permissionMode for Claude, collaboration_mode
  // for Codex, primaryAgent for OpenCode, …). Reused verbatim from the old
  // fused trigger label so the chip shows the same "mode" the panel does.
  const modeGroupKey = () => pluginFor(props.agent?.agentProvider)?.configuration?.triggerModeGroupKey
  // The provider's reasoning-effort axis. An Agent Client Protocol agent reports it
  // under an id of its own (Devin's thought_level), so the plugin states the id,
  // and every other provider uses the well-known one.
  const effortGroupKey = () => pluginFor(props.agent?.agentProvider)?.configuration?.effortGroupKey ?? OPTION_ID_EFFORT

  return (
    <div class={styles.statusBar} data-testid="composer-status-bar">
      <div class={styles.statusBarLeft}>
        <WorkingTreeChip
          workingTree={props.workingTree}
          {...(props.branchDisabledReason === undefined
            ? {}
            : { disabledReason: props.branchDisabledReason })}
          {...(props.branchActions === undefined
            ? {}
            : { actions: props.branchActions })}
          workerId={props.branchWorkerId ?? ''}
        />
        <Show when={hasGroup(props.agent, OPTION_ID_MODEL)}>
          <OptionAxisChip
            groupId={OPTION_ID_MODEL}
            optionGroups={props.agent?.optionGroups}
            optionValues={props.optionValues}
            {...(props.onSettingChange === undefined
              ? {}
              : { onChange: props.onSettingChange })}
            {...(props.disabledReason === undefined
              ? {}
              : { disabledReason: props.disabledReason })}
            testIdPrefix="composer-model"
          />
        </Show>
        <Show when={hasGroup(props.agent, effortGroupKey())}>
          <OptionAxisChip
            groupId={effortGroupKey()}
            optionGroups={props.agent?.optionGroups}
            optionValues={props.optionValues}
            {...(props.onSettingChange === undefined
              ? {}
              : { onChange: props.onSettingChange })}
            {...(props.disabledReason === undefined
              ? {}
              : { disabledReason: props.disabledReason })}
            optional
            testIdPrefix="composer-effort"
          />
        </Show>
        <Show when={modeGroupKey() && hasGroup(props.agent, modeGroupKey()!)}>
          <OptionAxisChip
            groupId={modeGroupKey()!}
            optionGroups={props.agent?.optionGroups}
            optionValues={props.optionValues}
            {...(props.onSettingChange === undefined
              ? {}
              : { onChange: props.onSettingChange })}
            {...(props.disabledReason === undefined
              ? {}
              : { disabledReason: props.disabledReason })}
            optional
            testIdPrefix="composer-mode"
          />
        </Show>
      </div>
      <div class={styles.statusBarRight}>
        <Show when={props.onOpenSideChat}>
          <Tooltip text={props.canAskSideChat ? 'Ask in a read-only side chat' : 'Side chats are unavailable for this agent.'}>
            <button type="button" class={styles.axisChip} data-testid="composer-btw" disabled={!props.canAskSideChat} onClick={() => props.onOpenSideChat?.()}>/btw</button>
          </Tooltip>
        </Show>
        <Show when={props.infoTrigger}>
          {render => render()()}
        </Show>
      </div>
    </div>
  )
}
