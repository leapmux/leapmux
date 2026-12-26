import type { Component } from 'solid-js'
import type { AttentionQueueActions, MemoryAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import type { QuestionAnswer } from '~/stores/memory.store'
import { createMemo, Show } from 'solid-js'
import { split, splitLabel } from '~/components/common/splitButton.css'
import { Tooltip } from '~/components/common/Tooltip'
import { QuestionText, questionTooltip } from '~/components/memory/QuestionText'
import { fromChange } from '~/components/memory/textChange'
import { workspaceOnlyNames, WorkspaceOnlyText } from '~/components/memory/WorkspaceOnlyText'
import { AttentionButton } from './AttentionButton'
import { AttentionChoice, AttentionMoreChoices } from './AttentionMoreChoices'
import { AttentionSnooze } from './AttentionSnooze'
import * as css from './needsAttentionSection.css'

/** What a question about the memory shows in the queue, with its answers. */
export const MemoryQuestionActions: Component<{
  item: MemoryAttentionItem
  row: AttentionRow
  actions: AttentionQueueActions
}> = (props) => {
  const question = () => props.item.question
  const pieces = createMemo(() => fromChange(question().pieces))
  const hasMenu = () => question().canEdit
  let allowButton: HTMLElement | undefined

  const send = (button: HTMLButtonElement, id: string, answer: Pick<QuestionAnswer, 'allow' | 'level'>) => {
    const { actions, item } = props
    void props.row.run(button, id, () => actions.answerQuestion(item.question, answer))
  }

  return (
    <div class={css.request}>
      <Show when={pieces().length > 0}>
        <Tooltip text={questionTooltip(question().pieces)} showWhen="clipped">
          <div class={`${css.subject} ${css.prose}`} data-testid="needs-attention-subject">
            <QuestionText pieces={pieces()} />
          </div>
        </Tooltip>
      </Show>
      <div class={css.actions} data-testid="needs-attention-actions">
        <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        <AttentionButton
          id="deny"
          row={props.row}
          label={question().words.deny}
          look={question().change
            ? 'danger'
            : 'outline'}
          onPress={button => send(button, 'deny', { allow: false })}
        />
        <div ref={(element) => { allowButton = element }} class={split} role="group" aria-label={question().words.allow}>
          <AttentionButton
            id="allow"
            row={props.row}
            label={question().words.allow}
            refusal={question().refusal}
            class={hasMenu()
              ? splitLabel
              : undefined}
            onPress={button => send(button, 'allow', { allow: true })}
          />
          <Show when={hasMenu()}>
            <AttentionMoreChoices
              label="More Ways to Allow"
              class={css.action}
              disabled={props.row.pressed() !== undefined}
              settling={props.row.settling()}
              testId="needs-attention-allow"
              anchor={() => allowButton}
              align="end"
              subject={question().view.changeId}
            >
              <Show when={question().workspaceOnly}>
                {only => (
                  <AttentionChoice row={props.row} {...workspaceOnlyNames(only())} onChoose={button => send(button, 'allow', { allow: true, level: only().level })}>
                    <WorkspaceOnlyText only={only()} />
                  </AttentionChoice>
                )}
              </Show>
              <AttentionChoice row={props.row} onChoose={() => props.actions.editQuestion(question())}>Edit Before Allowing…</AttentionChoice>
            </AttentionMoreChoices>
          </Show>
        </div>
      </div>
    </div>
  )
}
