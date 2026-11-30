import Undo2 from 'lucide-solid/icons/undo-2'
import X from 'lucide-solid/icons/x'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './chatOverlays.css'

export interface ChatBackChipProps {
  onBack: () => void
  onDismiss: () => void
}

export function ChatBackChip(props: ChatBackChipProps) {
  return (
    <div class={styles.backChip}>
      <Tooltip text="Return to previous position">
        <button
          type="button"
          class={styles.backButton}
          data-testid="chat-back-chip"
          onClick={() => props.onBack()}
        >
          <Icon icon={Undo2} size="xs" />
          <span>Back</span>
        </button>
      </Tooltip>
      <Tooltip text="Dismiss" ariaLabel>
        <button
          type="button"
          class={styles.backDismiss}
          data-testid="chat-back-chip-dismiss"
          onClick={() => props.onDismiss()}
        >
          <Icon icon={X} size="xs" />
        </button>
      </Tooltip>
    </div>
  )
}
