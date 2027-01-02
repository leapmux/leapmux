import type { Component } from 'solid-js'
import type { PickPopoverPaneProps } from '~/components/browser/PickPopover'
import type { ComputerPick } from '~/generated/proto/leapmux/v1/computer_pb'
import { Show, useContext } from 'solid-js'
import { PickPopover } from '~/components/browser/PickPopover'
import { formatPickElementLabel } from '~/components/chat/model/browserPickBlock'
import { SideChatHostContext } from '~/components/sidechat/sideChatHost'
import { SideChatSourceKind } from '~/generated/proto/leapmux/v1/agent_pb'
import * as styles from './ComputerPane.css'
import { ARCHIVED_COMPUTER_REASON } from './computerSessionView'

export interface ComputerPickPopoverProps extends PickPopoverPaneProps {
  workerId: string
  pick: ComputerPick
  recognition?: 'pending' | 'failed' | undefined
  /** The picture that the pane made of the selection; empty for none. */
  cropPng: Uint8Array
  archived?: boolean | undefined
  onSaveCrop?: (() => Promise<void>) | undefined
}

export function computerPickHeadline(pick: Pick<ComputerPick, 'regionPick' | 'role' | 'name' | 'bounds'>): string {
  if (pick.regionPick) {
    const w = Math.round(pick.bounds?.width ?? 0)
    const h = Math.round(pick.bounds?.height ?? 0)
    return w > 0 && h > 0 ? `Region (${w}×${h})` : 'Selected region'
  }
  return formatPickElementLabel(pick.role, pick.name)
}

/** The pick popover of a Computer tab, for an element or a region, with the application of an element. */
export const ComputerPickPopover: Component<ComputerPickPopoverProps> = (props) => {
  const host = useContext(SideChatHostContext)
  const label = () => {
    const app = props.pick.appName
    const worker = host?.workers().find(worker => worker.workerId === props.workerId)
    return `${computerPickHeadline(props.pick)}${app ? ` in ${app}` : ''} on ${worker?.name || props.workerId}`
  }
  const refusal = () => {
    if (props.recognition === 'pending')
      return 'Reading text in the selected region…'
    if (props.recognition === 'failed')
      return 'Could not read the text. Select the region again.'
    if (props.pick.regionPick && !props.pick.ocrText.trim())
      return 'No text found in this region. Side chats take text only.'
    if (!props.pick.block)
      return 'Select the element again to get its description.'
    return undefined
  }
  return (
    <PickPopover
      sideChat={{
        workerId: props.workerId,
        kind: SideChatSourceKind.COMPUTER_ELEMENT,
        label,
        excerpt: props.pick.block,
        disabledReason: refusal(),
      }}
      pickId={props.pick.pickId}
      cropPng={props.cropPng}
      testIdPrefix="computer-pick"
      label="Point and Ask"
      title={props.pick.regionPick ? 'Region' : 'Desktop element'}
      headline={computerPickHeadline(props.pick)}
      refId={props.pick.refId}
      cropAlt={`Captured selection: ${computerPickHeadline(props.pick)}`}
      placeholder="Ask about this element or region…"
      noun="this selection"
      archivedReason={props.archived ? ARCHIVED_COMPUTER_REASON : undefined}
      anchor={() => props.anchor()}
      boundAgentId={props.boundAgentId}
      directory={props.directory}
      suggestions={props.suggestions}
      onSend={send => props.onSend(send)}
      onSaveCrop={props.onSaveCrop}
      onDismiss={() => props.onDismiss()}
    >
      {/* The breadcrumb begins with the application. */}
      <Show when={props.pick.breadcrumb || props.pick.appName}>
        {context => (
          <div class={styles.pickMeta} data-testid="computer-pick-context">
            {context()}
          </div>
        )}
      </Show>
      <Show when={props.pick.regionPick && refusal()}>
        {message => <div role="status" class={styles.pickMeta} data-testid="computer-pick-recognition">{message()}</div>}
      </Show>
      <Show when={props.pick.ocrText}>
        {ocr => (
          <div class={styles.pickMeta} data-testid="computer-pick-ocr">
            {`OCR: ${ocr()}`}
          </div>
        )}
      </Show>
    </PickPopover>
  )
}
