import type { Component, JSX } from 'solid-js'
import type { AttentionQueueActions, TabAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import type { ControlRequest } from '~/stores/control.store'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { approvalReason, approvedText, wholePermission } from '~/components/chat/model/permissionPromptFormat'
import { requestInstanceId } from '~/stores/control.store'
import { AttentionAllow, CALL_IS_INCOMPLETE, CHANGES_FILES, TEXT_IS_CUT } from './AttentionAllow'
import { AttentionButton } from './AttentionButton'
import { AttentionChoice } from './AttentionChoice'
import { AttentionSnooze } from './AttentionSnooze'
import { AttentionText } from './AttentionText'
import * as css from './needsAttentionSection.css'
import { approvalDuration, permissionOf } from './permissionAnswers'
import { createPromptAnswers } from './promptAnswers'
import { requestedFiles, requestedFilesText } from './requestedFiles'
import { RequestedSize } from './RequestedFilesView'
import { effectiveTabDirectory } from './workspaceTabTree.model'

export interface AttentionActionsProps {
  item: TabAttentionItem
  request: ControlRequest
  row: AttentionRow
  actions: AttentionQueueActions
  place?: HTMLElement | undefined
  jumpToTab?: JSX.Element
}

/** What a prompt of an agent asks, and the answers that need no look at the chat. */
export const AttentionActions: Component<AttentionActionsProps> = (props) => {
  /** The files that the call changes, or `undefined` for a call that changes none. */
  const files = createMemo(() => {
    const requested = permissionOf(props.request)?.fileChanges
    return requested && requestedFiles(requested)
  })
  const text = createMemo(() => {
    const permission = permissionOf(props.request)
    const [changed, folder] = [files(), effectiveTabDirectory(props.item.tab)]
    return changed
      ? requestedFilesText(changed, folder)
      : permission && approvedText(wholePermission(permission), folder)
  })
  /**
   * What stands below the text in another font: why the program asks, and how long the approval holds. A text of the
   * agent cannot have this font.
   */
  const notes = createMemo(() => {
    const permission = permissionOf(props.request)
    return [permission && !files() && approvalReason(wholePermission(permission)), approvalDuration(props.request)].filter(note => typeof note === 'string')
  })
  /** Everything that the box says, apart from the size of a change. */
  const shownText = () => [text(), ...notes()].join('\n')
  const [fits, setFits] = createSignal<boolean>()
  /** Why the user must see more before the approval, or `undefined` when the box shows everything. */
  const review = () => {
    if (files())
      return CHANGES_FILES
    if (!text() || permissionOf(props.request)?.call?.isIncomplete)
      return CALL_IS_INCOMPLETE
    return fits()
      ? undefined
      : TEXT_IS_CUT
  }
  const answers = createPromptAnswers(() => props.request, () => props.actions, (button, id, action) => props.row.run(button, id, action))
  return (
    <div class={css.request}>
      <Show when={text()}>
        {shown => (
          <AttentionText code text={`${props.item.reasonLabel}\n${shownText()}`} tooltip={shownText()} place={props.place} onFits={setFits}>
            {shown()}
            <Show when={files()}>{changed => <RequestedSize files={changed()} />}</Show>
            <For each={notes()}>
              {note => (
                <>
                  {'\n'}
                  <span class={css.approvalNote}>{note}</span>
                </>
              )}
            </For>
          </AttentionText>
        )}
      </Show>
      <div class={css.actions} data-testid="needs-attention-actions">
        {/* Without an event of the tab, the Worker cannot hide the entry. */}
        <Show when={(props.item.tab.attentionSeq ?? 0n) > 0n}>
          <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        </Show>
        <Show when={permissionOf(props.request)} fallback={props.jumpToTab}>
          <div class={css.answers}>
            <AttentionButton id="deny" row={props.row} label={answers.denyLabel()} hint={answers.denyHint()} class={answers.denyHint() && css.longAction} refusal={answers.deny().refusal} look="danger" onPress={button => answers.send(button, 'deny')} />
            {props.jumpToTab}
            <AttentionAllow
              row={props.row}
              label="Allow"
              title={props.item.title}
              hint={answers.allowHint()}
              refusal={answers.allow().refusal}
              review={review()}
              // The Worker can learn more about a call while its prompt waits, and another device can change the mode.
              subject={JSON.stringify([requestInstanceId(props.request), shownText(), answers.choices()])}
              onAllow={button => answers.send(button, 'allow')}
              onReview={() => props.actions.review(props.item)}
              hasChoices={answers.choices().length > 0}
            >
              <For each={answers.choices()}>
                {({ preset, label }) => <AttentionChoice row={props.row} onChoose={button => answers.send(button, 'allow', preset)}>{label}</AttentionChoice>}
              </For>
            </AttentionAllow>
          </div>
        </Show>
      </div>
    </div>
  )
}
