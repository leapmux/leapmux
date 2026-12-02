import type { JSX } from 'solid-js'
import type { SubagentNavigation } from '../renderContext'
import { toolInputText } from '../toolStyles.css'
import { SubagentLink } from './SubagentLink'

/**
 * The recipient of a message one agent sent another, as a link when it identifies a
 * subagent of this session and as plain text otherwise.
 *
 * The recipient is the one thing such a row must lead with, and the shared title
 * renderers cannot compose it: the addressee is neither a path nor a pattern,
 * and a row that fell back to the generic header showed the message body with
 * the addressee invisible.
 *
 * `to` is the registry row key for a subagent of this session. Every other
 * recipient form -- a display name, another session, a `uds:`/`bridge:`/`did:`
 * address -- identifies no row here, so it stays plain text rather than
 * pretending to be somewhere the reader can go.
 */
export function SendMessageRecipient(props: {
  to: string
  /**
   * Resolving the recipient's row and opening its transcript. Assembled where the
   * session's navigation is in scope; the background-task registry itself never
   * reaches this component.
   */
  navigation: SubagentNavigation | undefined
}): JSX.Element {
  const row = () => props.navigation?.row(props.to)
  // The row's title is what the Background tasks list calls this subagent, so
  // the two show it the same way. The raw id is the honest fallback.
  const label = () => row()?.title || props.to

  return (
    <SubagentLink
      row={row()}
      navigation={props.navigation}
      testId="send-message-recipient"
      fallback={<span class={toolInputText}>{label()}</span>}
    >
      {label()}
    </SubagentLink>
  )
}
