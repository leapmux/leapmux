import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { Icon } from '~/components/common/Icon'
import { useCopyButton } from '~/hooks/useCopyButton'
import * as styles from './DeveloperTools.css'

export function CommandSnippet(props: { command: string, copyLabel?: string }) {
  const copy = useCopyButton(() => props.command)
  return (
    <div class={styles.commandBox}>
      <code class={styles.commandCode}>{props.command}</code>
      <button
        type="button"
        class="outline"
        onClick={() => void copy.copy()}
      >
        <Icon
          icon={copy.copied()
            ? Check
            : Copy}
          size="xs"
          aria-hidden="true"
        />
        {' '}
        {copy.copied()
          ? 'Copied'
          : (props.copyLabel ?? 'Copy')}
      </button>
    </div>
  )
}
