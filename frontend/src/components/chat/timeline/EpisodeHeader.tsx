import type { LucideIcon } from 'lucide-solid'
import type { Episode } from './episodes'
import type { ReturnPoint } from './readPosition'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowDownToLine from 'lucide-solid/icons/arrow-down-to-line'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import Search from 'lucide-solid/icons/search'
import Undo2 from 'lucide-solid/icons/undo-2'
import X from 'lucide-solid/icons/x'
import { onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { shortcutHint } from '~/lib/shortcuts/display'
import { ClippedMarkdownPreview } from '../ClippedMarkdownPreview'
import * as styles from './EpisodeHeader.css'
import {
  EPISODE_STATE_PRESENTATION,
  EPISODE_WITHOUT_PROMPT_LABEL,
  LANDMARK_PRESENTATION,
} from './landmarkPresentation'
import { formatLandmarkTime, formatNewSinceLabel } from './landmarkTime'

const DEFAULT_OUTLINE_ID = 'chat-outline'

export interface EpisodeHeaderNavigation {
  canGoBack: () => boolean
  onBack: () => void
  canStepPreviousPrompt: () => boolean
  canStepNextPrompt: () => boolean
  /** When true, the down step button jumps to the bottom instead of a later prompt. */
  nextPromptJumpsToBottom?: () => boolean
  onStepPrompt: (direction: -1 | 1) => void
}

export interface EpisodeHeaderProps {
  episode: Episode
  /** 1-based turn of the view inside the episode, or undefined with no turn end. */
  turn: number | undefined
  /** The time of the last landmark at or before the view. 0 when unknown. */
  atMs: number
  nowMs: number
  /** The label of the prompt. Undefined while unresolved, and for an episode with no start. */
  promptLabel: string | undefined
  outlineOpen: boolean
  outlineId?: string
  onToggleOutline: () => void
  returnPoint: ReturnPoint | undefined
  onJumpToReturnPoint: () => void
  onDismissReturnPoint: () => void
  /** Navigation controls for the `[ ↩ | ↑ | ↓ ]` pill; omit or pass undefined to hide the pill. */
  navigation?: EpisodeHeaderNavigation | undefined
  /** Optional handler to open the in-chat Find bar from the header. */
  onOpenFind?: (() => void) | undefined
  toggleRef?: (el: HTMLButtonElement | undefined) => void
}

/**
 * 1-based turn index of `currentSeq` inside `episode`, or undefined when the episode has no
 * turn end. Counts turn ends strictly below `currentSeq`, plus 1, capped at `episode.turns`.
 */
export function episodeTurnAt(episode: Episode, currentSeq: bigint): number | undefined {
  if (episode.turns <= 0)
    return undefined
  let completedBefore = 0
  for (const entry of episode.entries) {
    if (entry.seq >= currentSeq)
      break
    if (entry.kind === LandmarkKind.TURN_END)
      completedBefore++
  }
  return Math.min(completedBefore + 1, episode.turns)
}

interface NavPillButtonProps {
  label: string
  commandId: string
  testId: string
  icon: LucideIcon
  disabled: boolean
  active?: boolean
  onClick: () => void
}

function NavPillButton(props: NavPillButtonProps) {
  return (
    <Tooltip
      text={shortcutHint(props.label, props.commandId)}
      ariaLabel
    >
      <button
        type="button"
        class={styles.stepButton}
        classList={{ [styles.stepButtonBackActive]: !!props.active }}
        data-testid={props.testId}
        disabled={props.disabled}
        onClick={() => props.onClick()}
      >
        <Icon icon={props.icon} size="xs" />
      </button>
    </Tooltip>
  )
}

export function EpisodeHeader(props: EpisodeHeaderProps) {
  const statePresentation = () => EPISODE_STATE_PRESENTATION[props.episode.state]

  const hasStart = () => props.episode.start !== undefined

  const turnText = () => (
    props.turn !== undefined && props.episode.turns > 1
      ? `turn ${props.turn} of ${props.episode.turns}`
      : ''
  )

  const timeText = () => formatLandmarkTime(props.atMs, props.nowMs)

  const compactHideTime = () => Boolean(props.returnPoint && props.navigation !== undefined)

  const returnPointLabel = () => {
    const rp = props.returnPoint
    return rp
      ? formatNewSinceLabel(rp.atMs, props.nowMs)
      : ''
  }

  return (
    <div class={styles.header} data-testid="chat-episode-header">
      <button
        ref={(el) => {
          props.toggleRef?.(el)
          onCleanup(() => props.toggleRef?.(undefined))
        }}
        type="button"
        class={styles.toggle}
        data-testid="chat-episode-header-toggle"
        aria-expanded={props.outlineOpen}
        aria-controls={props.outlineId ?? DEFAULT_OUTLINE_ID}
        onClick={() => props.onToggleOutline()}
      >
        <span class={styles.stateIcon} style={{ color: `var(${statePresentation().tone})` }}>
          <Icon icon={statePresentation().icon} size="xs" />
        </span>
        <ClippedMarkdownPreview
          text={hasStart()
            ? props.promptLabel
            : undefined}
          fallback={hasStart()
            ? LANDMARK_PRESENTATION.prompt.label
            : EPISODE_WITHOUT_PROMPT_LABEL}
          class={styles.label}
          testId="chat-episode-header-label"
        />
        <Show when={turnText() || timeText()}>
          <span class={styles.meta}>
            <Show when={turnText()}>
              {t => <span>{t()}</span>}
            </Show>
            <Show when={timeText()}>
              {t => (
                <span classList={{
                  [styles.metaCompactHidden]: compactHideTime(),
                }}
                >
                  {turnText()
                    ? ` · ${t()}`
                    : t()}
                </span>
              )}
            </Show>
          </span>
        </Show>
        <span class={styles.chevron}>
          <Icon icon={props.outlineOpen ? ChevronUp : ChevronDown} size="xs" />
        </span>
      </button>

      <Show when={props.returnPoint}>
        <div class={styles.readPillGroup}>
          <button
            type="button"
            class={styles.readPill}
            data-testid="chat-read-marker-pill"
            onClick={() => props.onJumpToReturnPoint()}
          >
            {returnPointLabel()}
          </button>
          <Tooltip text="Dismiss" ariaLabel>
            <button
              type="button"
              class={styles.readDismiss}
              data-testid="chat-read-marker-dismiss"
              onClick={() => props.onDismissReturnPoint()}
            >
              <Icon icon={X} size="xs" />
            </button>
          </Tooltip>
        </div>
      </Show>

      <Show when={props.onOpenFind}>
        {openFind => (
          <div class={styles.stepGroup} data-testid="chat-episode-header-find-group">
            <NavPillButton
              label="Find in Chat"
              commandId="app.findInPane"
              testId="chat-episode-header-find"
              icon={Search}
              disabled={false}
              onClick={() => openFind()()}
            />
          </div>
        )}
      </Show>

      <Show when={props.navigation}>
        {nav => (
          <div class={styles.stepGroup} data-testid="chat-episode-header-step-buttons">
            <NavPillButton
              label="Go Back in Chat"
              commandId="chat.navigateBack"
              testId="chat-episode-header-back"
              icon={Undo2}
              disabled={!nav().canGoBack()}
              active={nav().canGoBack()}
              onClick={() => nav().onBack()}
            />
            <span class={styles.stepDivider} aria-hidden="true" />
            <NavPillButton
              label="Previous Prompt"
              commandId="chat.previousPrompt"
              testId="chat-episode-header-previous-prompt"
              icon={ArrowUp}
              disabled={!nav().canStepPreviousPrompt()}
              onClick={() => nav().onStepPrompt(-1)}
            />
            <span class={styles.stepDivider} aria-hidden="true" />
            <NavPillButton
              label={nav().nextPromptJumpsToBottom?.()
                ? 'Jump to Bottom'
                : 'Next Prompt'}
              commandId="chat.nextPrompt"
              testId="chat-episode-header-next-prompt"
              icon={nav().nextPromptJumpsToBottom?.()
                ? ArrowDownToLine
                : ArrowDown}
              disabled={!nav().canStepNextPrompt()}
              onClick={() => nav().onStepPrompt(1)}
            />
          </div>
        )}
      </Show>
    </div>
  )
}
