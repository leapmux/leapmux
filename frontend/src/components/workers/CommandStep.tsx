import type { Component } from 'solid-js'
import { CopyCommandButton } from './CopyCommandButton'
import * as styles from './RegisterWorkerDialog.css'

/** One command of the instructions, with its copy button. */
export const CommandStep: Component<{ title: string, command: string, copyLabel: string, testId: string }> = props => (
  <div class={styles.step}>
    <div class={styles.stepHeader}>
      <p class={styles.stepTitle}>{props.title}</p>
      <CopyCommandButton command={props.command} tooltip={props.copyLabel} testId={`copy-${props.testId}`} />
    </div>
    <pre class={styles.command} data-testid={props.testId}>{props.command}</pre>
  </div>
)
