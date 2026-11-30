import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './chatOverlays.css'

export interface ChatStepButtonsProps {
  active: boolean
  onStep: (direction: -1 | 1) => void
}

export function ChatStepButtons(props: ChatStepButtonsProps) {
  return (
    <div
      class={`${styles.stepButtons}${props.active
        ? ''
        : ` ${styles.stepButtonsIdle}`}`}
      data-testid="chat-step-buttons"
    >
      <Tooltip text="Previous prompt" ariaLabel>
        <button
          type="button"
          class={`outline icon ${styles.stepButton}`}
          data-testid="chat-step-previous-prompt"
          onClick={() => props.onStep(-1)}
        >
          <Icon icon={ChevronUp} size="sm" />
        </button>
      </Tooltip>
      <Tooltip text="Next prompt" ariaLabel>
        <button
          type="button"
          class={`outline icon ${styles.stepButton}`}
          data-testid="chat-step-next-prompt"
          onClick={() => props.onStep(1)}
        >
          <Icon icon={ChevronDown} size="sm" />
        </button>
      </Tooltip>
    </div>
  )
}
