import type { Component } from 'solid-js'
import type { AttentionQueueActions, MemoryAttentionItem } from './attentionQueue'
import type { AttentionRow } from './attentionRow'
import type { QuestionAnswer } from '~/stores/memory.store'
import { createMemo, createSignal, Show } from 'solid-js'
import { AttentionAllow, TEXT_IS_CUT } from './AttentionAllow'
import { AttentionButton } from './AttentionButton'
import { AttentionSnooze } from './AttentionSnooze'
import { AttentionText } from './AttentionText'
import * as css from './needsAttentionSection.css'

/** What a question about the memory (`remoteChange` or `fileMatch`) shows in the queue, with its answers. */
export const MemoryQuestionActions: Component<{
  item: MemoryAttentionItem
  row: AttentionRow
  actions: AttentionQueueActions
}> = (props) => {
  const question = () => props.item.question
  const bodyText = createMemo(() => {
    const { entryTitle, entryText } = question()
    if (!entryTitle)
      return entryText
    return entryText ? `${entryTitle}\n${entryText}` : entryTitle
  })
  const hasBody = () => bodyText().length > 0
  const [fits, setFits] = createSignal<boolean>()
  const subject = () => {
    const { view } = question()
    return JSON.stringify([view.changeId, view.present?.changeId ?? ''])
  }

  const send = (button: HTMLButtonElement, id: string, answer: Pick<QuestionAnswer, 'allow'>) => {
    const { actions, item } = props
    void props.row.run(button, id, () => actions.answerQuestion(item.question, answer))
  }

  return (
    <div class={css.request}>
      <Show when={hasBody()}>
        <AttentionText
          text={JSON.stringify([bodyText(), question().note, question().place])}
          tooltip={bodyText()}
          onFits={setFits}
        >
          <Show when={question().entryTitle}>
            <span class={css.entryTitle}>{question().entryTitle}</span>
            {'\n'}
          </Show>
          <Show
            when={question().note}
            fallback={question().entryText}
          >
            {note => <span class={css.questionNote}>{note()}</span>}
          </Show>
        </AttentionText>
      </Show>
      <div class={css.actions} data-testid="needs-attention-actions">
        <AttentionSnooze row={props.row} onSnooze={until => props.actions.snooze(props.item, until)} />
        <div class={css.answers}>
          <AttentionButton
            id="deny"
            row={props.row}
            label={question().words.deny}
            look="outline"
            onPress={button => send(button, 'deny', { allow: false })}
          />
          <AttentionAllow
            row={props.row}
            label={question().words.allow}
            title={question().entryTitle || question().title}
            review={question().reviewReason ?? (!hasBody() || fits()
              ? undefined
              : TEXT_IS_CUT)}
            subject={subject()}
            onAllow={button => send(button, 'allow', { allow: true })}
            onReview={() => props.actions.review(props.item)}
            hasChoices={false}
          >
            {null}
          </AttentionAllow>
        </div>
      </div>
    </div>
  )
}
