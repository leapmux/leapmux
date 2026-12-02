import type { JSX } from 'solid-js'
import type { SubagentNavigation } from '../renderContext'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import { Show } from 'solid-js'
import { opensSubagentTranscript } from '~/stores/chatBackgroundTasks'
import { toolRecipientLink } from '../toolStyles.css'

/**
 * A link that opens a subagent's tab from its registry row, inside a one-line tool header.
 *
 * The card links only when it can open something: the registry holds the row, the row owns a transcript (a shell
 * row, or a subagent whose provider never linked one, has no tab to open), and the host supplies an opener. Otherwise
 * it draws `fallback`, so a label never poses as a control.
 */
export function SubagentLink(props: {
  row: BackgroundTaskItem | undefined
  navigation: SubagentNavigation | undefined
  testId: string
  fallback: JSX.Element
  children: JSX.Element
}): JSX.Element {
  const openable = () => props.navigation?.open && props.row && opensSubagentTranscript(props.row)
    ? props.row
    : undefined
  return (
    <Show when={openable()} fallback={props.fallback}>
      {item => (
        <button
          type="button"
          class={toolRecipientLink}
          data-testid={props.testId}
          onClick={() => props.navigation?.open?.(item())}
        >
          {props.children}
        </button>
      )}
    </Show>
  )
}
