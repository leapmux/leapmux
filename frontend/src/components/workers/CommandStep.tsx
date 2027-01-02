import type { Component } from 'solid-js'
import { CommandSnippet } from '~/components/common/CommandSnippet'
import * as styles from './RegisterWorkerDialog.css'

/** One command of the instructions, with its copy button. */
export const CommandStep: Component<{ title: string, command: string, copyLabel: string, testId: string }> = props => (
  <div class={styles.step}>
    <p class={styles.stepTitle}>{props.title}</p>
    <CommandSnippet command={props.command} tooltip={props.copyLabel} testId={props.testId} copyTestId={`copy-${props.testId}`} />
  </div>
)
