import { For, Show } from 'solid-js'
import * as styles from './DeveloperTools.css'

export function SetupDiffView(props: { diff: string, truncated?: boolean }) {
  const lines = () => props.diff.split('\n')

  function lineClass(line: string): string {
    if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('@@'))
      return `${styles.diffLine} ${styles.diffMeta}`
    if (line.startsWith('+'))
      return `${styles.diffLine} ${styles.diffAdd}`
    if (line.startsWith('-'))
      return `${styles.diffLine} ${styles.diffRemove}`
    return styles.diffLine
  }

  return (
    <>
      <div class={styles.diffBox} role="region" aria-label="File diff">
        <For each={lines()}>
          {line => <span class={lineClass(line)}>{line || ' '}</span>}
        </For>
      </div>
      <Show when={props.truncated}>
        <small class={styles.metadata}>This comparison was truncated.</small>
      </Show>
    </>
  )
}
