import type { Component } from 'solid-js'
import type { IconSizeName } from '~/components/common/Icon'
import type { Tab } from '~/stores/tab.types'
import Brain from 'lucide-solid/icons/brain'
import BarChart3 from 'lucide-solid/icons/chart-column'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import FileText from 'lucide-solid/icons/file-text'
import Folder from 'lucide-solid/icons/folder'
import Globe from 'lucide-solid/icons/globe'
import ImageIcon from 'lucide-solid/icons/image'
import LayoutDashboard from 'lucide-solid/icons/layout-dashboard'
import Library from 'lucide-solid/icons/library'
import MessageCircleQuestionMark from 'lucide-solid/icons/message-circle-question-mark'
import Monitor from 'lucide-solid/icons/monitor'
import RotateCcwClock from 'lucide-solid/icons/rotate-ccw-clock'
import Search from 'lucide-solid/icons/search'
import Terminal from 'lucide-solid/icons/terminal'
import Zap from 'lucide-solid/icons/zap'
import { Match, Show, Switch } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { isSubagentTab } from '~/stores/tab.helpers'
import { isAgentTab } from '~/stores/tab.types'
import { iconSize } from '~/styles/tokens'
import * as styles from './TabTypeIcon.css'

export interface TabTypeIconProps {
  tab: Tab
  size?: IconSizeName
  class?: string
  /** Applies the rotating comet-frame indicator on agent and terminal icons. */
  working?: boolean
  /** Replaces the tab type icon with a spinner while a tab close is in flight. */
  closing?: boolean
}

/**
 * Align every working comet frame to document timeline zero so tabs that enter
 * the working state at different moments rotate in one shared phase.
 */
function syncWorkingAnimationPhase(event: AnimationEvent & { currentTarget: HTMLSpanElement }): void {
  for (const animation of event.currentTarget.getAnimations?.({ subtree: true }) ?? [])
    animation.startTime = 0
}

// Shared per-tab-type icon. Used by TabBar (tab strip) and
// WorkspaceTabTree (sidebar tree) so the two surfaces always agree on
// which icon represents which tab type. A subagent (child) tab wraps the
// provider icon in a relative span with a small corner overlay glyph so it is
// distinguishable from its root parent at a glance.
export const TabTypeIcon: Component<TabTypeIconProps> = (props) => {
  const tokenSize = (): IconSizeName => props.size ?? 'sm'
  // Spread as a getter so the class stays ABSENT when unset, and the read
  // stays reactive, rather than freezing the decision at mount.
  const classProps = () => (props.class !== undefined
    ? { class: props.class }
    : {})
  return (
    <Show
      when={!props.closing}
      fallback={(
        <Spinner
          size={tokenSize()}
          data-testid="tab-closing-spinner"
          {...classProps()}
        />
      )}
    >
      <Switch>
        <Match when={isAgentTab(props.tab)
          ? props.tab
          : false}
        >
          {(tab) => {
            // Spread-ready provider, as a GETTER like `classProps` below: the
            // row updates in place (the tree's fingerprint skips provider
            // changes), so the read must stay in the spread's reactive scope.
            // One read per evaluation keeps presence and value decided
            // together -- a second `tab().agentProvider` beside the first
            // could not be narrowed.
            const providerProps = () => {
              const provider = tab().agentProvider
              return provider !== undefined
                ? { provider }
                : {}
            }
            return (
              <span
                class={styles.wrapper}
                classList={{ [styles.working]: props.working }}
                data-working={props.working
                  ? 'true'
                  : undefined}
              >
                <Show when={props.working}>
                  <span
                    class={styles.workingFrame}
                    aria-hidden="true"
                    onAnimationStart={syncWorkingAnimationPhase}
                  />
                </Show>
                <AgentProviderIcon
                  {...providerProps()}
                  size={iconSize[tokenSize()]}
                  {...classProps()}
                />
                <Show when={isSubagentTab(tab())}>
                  <span class={styles.subagentOverlay}>
                    <CornerDownRight size={Math.round(iconSize[tokenSize()] * 0.6)} />
                  </span>
                </Show>
              </span>
            )
          }}
        </Match>
        <Match when={props.tab.type === TabType.FILE}>
          <Icon icon={FileText} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.IMAGE}>
          <Icon icon={ImageIcon} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.ARTIFACT}>
          <Icon icon={FileChartColumn} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.ARTIFACT_GROUP}>
          <Icon icon={Folder} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.ARTIFACTS}>
          <Icon icon={Library} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.USAGE}>
          <Icon icon={BarChart3} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.SIDE_CHATS}>
          <Icon icon={MessageCircleQuestionMark} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.MEMORY}>
          <Icon icon={Brain} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.AUTOMATION}>
          <Icon icon={Zap} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.PREVIOUS_ATTEMPT}>
          <Icon icon={RotateCcwClock} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.OVERVIEW}>
          <Icon icon={LayoutDashboard} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.SEARCH}>
          <Icon icon={Search} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.TERMINAL}>
          <span
            class={styles.wrapper}
            classList={{ [styles.working]: props.working }}
            data-working={props.working
              ? 'true'
              : undefined}
          >
            <Show when={props.working}>
              <span
                class={styles.workingFrame}
                aria-hidden="true"
                onAnimationStart={syncWorkingAnimationPhase}
              />
            </Show>
            <Icon icon={Terminal} size={tokenSize()} {...classProps()} />
          </span>
        </Match>
        <Match when={props.tab.type === TabType.BROWSER}>
          <Icon icon={Globe} size={tokenSize()} {...classProps()} />
        </Match>
        <Match when={props.tab.type === TabType.COMPUTER}>
          <Icon icon={Monitor} size={tokenSize()} {...classProps()} />
        </Match>
      </Switch>
    </Show>
  )
}
