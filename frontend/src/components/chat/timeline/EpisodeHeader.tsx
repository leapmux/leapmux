import type { Episode } from './episodes'
import type { ReturnPoint } from './readPosition'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import Undo2 from 'lucide-solid/icons/undo-2'
import X from 'lucide-solid/icons/x'
import { Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { LandmarkKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { shortcutHint } from '~/lib/shortcuts/display'
import * as styles from './EpisodeHeader.css'
import {
  EPISODE_STATE_PRESENTATION,
  episodePromptLabel,
} from './landmarkPresentation'
import { formatLandmarkTime, formatNewSinceLabel } from './landmarkTime'

const DEFAULT_OUTLINE_ID = 'chat-outline'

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
  /** Show the `[ ↩ | ↑ | ↓ ]` navigation pill on scrollable transcripts. */
  showStepButtons?: boolean
  canGoBack?: boolean
  onBack?: () => void
  canStepPreviousPrompt?: boolean
  canStepNextPrompt?: boolean
  onStepPrompt?: (direction: -1 | 1) => void
  toggleRef?: (el: HTMLButtonElement) => void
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

export function EpisodeHeader(props: EpisodeHeaderProps) {
  const statePresentation = () => EPISODE_STATE_PRESENTATION[props.episode.state]

  const displayLabel = () =>
    episodePromptLabel(props.episode.start !== undefined, props.promptLabel)

  const metaText = () => {
    const parts: string[] = []
    if (props.turn !== undefined && props.episode.turns > 1)
      parts.push(`turn ${props.turn} of ${props.episode.turns}`)
    const time = formatLandmarkTime(props.atMs, props.nowMs)
    if (time)
      parts.push(time)
    return parts.join(' · ')
  }

  const returnPointLabel = () => {
    const rp = props.returnPoint
    return rp
      ? formatNewSinceLabel(rp.atMs, props.nowMs)
      : ''
  }

  return (
    <div class={styles.header} data-testid="chat-episode-header">
      <button
        ref={el => props.toggleRef?.(el)}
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
        <ClippedText text={displayLabel()} class={styles.label} />
        <Show when={metaText()}>
          {m => (
            <span
              class={styles.meta}
              classList={{ [styles.metaCompactHidden]: !!props.returnPoint }}
            >
              {m()}
            </span>
          )}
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

      <Show when={props.showStepButtons && props.onStepPrompt !== undefined}>
        <div class={styles.stepGroup} data-testid="chat-episode-header-step-buttons">
          <Tooltip
            text={shortcutHint('Go Back in Chat', 'chat.navigateBack')}
            ariaLabel="Go Back in Chat"
          >
            <button
              type="button"
              class={styles.stepButton}
              classList={{ [styles.stepButtonBackActive]: !!props.canGoBack }}
              data-testid="chat-episode-header-back"
              disabled={!props.canGoBack}
              onClick={() => props.onBack?.()}
            >
              <Icon icon={Undo2} size="xs" />
            </button>
          </Tooltip>
          <Tooltip
            text={shortcutHint('Previous prompt', 'chat.previousPrompt')}
            ariaLabel="Previous prompt"
          >
            <button
              type="button"
              class={`${styles.stepButton} ${styles.stepButtonDivider}`}
              data-testid="chat-episode-header-previous-prompt"
              disabled={props.canStepPreviousPrompt === false}
              onClick={() => props.onStepPrompt?.(-1)}
            >
              <Icon icon={ArrowUp} size="xs" />
            </button>
          </Tooltip>
          <Tooltip
            text={shortcutHint('Next prompt', 'chat.nextPrompt')}
            ariaLabel="Next prompt"
          >
            <button
              type="button"
              class={`${styles.stepButton} ${styles.stepButtonDivider}`}
              data-testid="chat-episode-header-next-prompt"
              disabled={props.canStepNextPrompt === false}
              onClick={() => props.onStepPrompt?.(1)}
            >
              <Icon icon={ArrowDown} size="xs" />
            </button>
          </Tooltip>
        </div>
      </Show>
    </div>
  )
}
