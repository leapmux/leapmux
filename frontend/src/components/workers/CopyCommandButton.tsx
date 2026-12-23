import type { Component } from 'solid-js'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { useCopyButton } from '~/hooks/useCopyButton'
import * as styles from './WorkerSetupPanel.css'

/** The button that copies one command of the instructions for a Worker. */
export const CopyCommandButton: Component<{ command: string, tooltip: string, testId: string }> = (props) => {
  // A command with characters that could change its meaning refuses every clipboard
  // write; the user sees the refusal.
  const { copied, copy } = useCopyButton(() => props.command)
  return (
    <Tooltip text={props.tooltip} ariaLabel>
      <button
        type="button"
        class={`outline ${styles.compactButton}${copied()
          ? ` ${styles.copyButtonCopied}`
          : ''}`}
        data-testid={props.testId}
        onClick={() => void copy()}
      >
        <Icon
          icon={copied()
            ? Check
            : Copy}
          size="xs"
        />
        <span>
          {copied()
            ? 'Copied'
            : 'Copy'}
        </span>
      </button>
    </Tooltip>
  )
}
