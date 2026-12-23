import type { Component } from 'solid-js'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { useCopyButton } from '~/hooks/useCopyButton'
import * as styles from './RegisterWorkerDialog.css'

/** One command of the instructions, with its copy button. */
export const CommandStep: Component<{ title: string, command: string, copyLabel: string, testId: string }> = (props) => {
  // A command with characters that could change its meaning refuses every clipboard
  // write; the user sees the refusal.
  const { copied, copy } = useCopyButton(() => props.command)
  return (
    <div class={styles.step}>
      <div class={styles.stepHeader}>
        <p class={styles.stepTitle}>{props.title}</p>
        <Tooltip text={props.copyLabel} ariaLabel>
          <button
            type="button"
            class={`outline ${styles.copyButton}${copied()
              ? ` ${styles.copyButtonCopied}`
              : ''}`}
            data-testid={`copy-${props.testId}`}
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
      </div>
      <pre class={styles.command} data-testid={props.testId}>{props.command}</pre>
    </div>
  )
}
