import type { JSX } from 'solid-js'
import type { MessageContextResolver } from './messageContextResolver'
import type { ToolCall } from './model/toolCall'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { createMemo, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { messageSpanIdentity } from '~/lib/messageSpan'
import { inlineFlex } from '~/styles/shared.css'
import { toolHintIcon } from './results/toolIconHints'
import { toolCallDisplayName } from './results/tools/header'
import { dispatchParts } from './results/tools/index'
import { extractedRow } from './rowExtraction'
import { extractPreparedRow, prepareMessage } from './rowPreparation'
import { toolUseIcon, toolUseTitle } from './toolStyles.css'

/** The tool call of a message, read as the transcript reads it. */
function toolCallOf(message: AgentChatMessage, messages: MessageContextResolver): ToolCall | undefined {
  // The result of a call can leave out the name and the arguments, so the request tells them.
  const request = messages.request(messageSpanIdentity(message))?.message ?? message
  const row = extractedRow(extractPreparedRow(prepareMessage(request)))
  return row?.kind === 'tool' ? row.call : undefined
}

/** What an agent does now, in one line: the icon, the name, and the title that the transcript shows for its tool call. */
export function ToolActivity(props: {
  message: AgentChatMessage
  messages: MessageContextResolver
  workingDir?: string | undefined
  /** Shows for a message that holds no readable tool call. */
  fallback: string
}): JSX.Element {
  const parts = createMemo(() => {
    const call = toolCallOf(props.message, props.messages)
    return call && dispatchParts(call)
  })
  return (
    <Show when={parts()} fallback={props.fallback}>
      {current => (
        <span class={toolUseTitle}>
          <span class={`${inlineFlex} ${toolUseIcon}`}><Icon icon={toolHintIcon(current().call.icon) ?? current().renderer.icon} size="sm" /></span>
          {/* The title of a command says what it does. The title of most other tools is only a path or a pattern. */}
          <Show when={!current().renderer.nameLeads && current().call.kind !== 'execute'}>
            <span>{toolCallDisplayName(current().call)}</span>
          </Show>
          {current().renderer.title(current().parsed, { workingDir: props.workingDir })}
        </span>
      )}
    </Show>
  )
}
