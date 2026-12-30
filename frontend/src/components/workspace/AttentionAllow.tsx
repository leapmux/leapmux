import type { Component, JSX } from 'solid-js'
import type { AttentionRow } from './attentionRow'
import { createEffect, createMemo, on, Show } from 'solid-js'
import { MoreChoices } from '~/components/common/MoreChoices'
import { split, splitLabel } from '~/components/common/splitButton.css'
import { AttentionButton } from './AttentionButton'
import * as css from './needsAttentionSection.css'

/** Why the user must look at the whole text before the approval. */
export const TEXT_IS_CUT = 'This list does not show the whole text.'
/** Why the user must look at a prompt that changes files, however short its path is. */
export const CHANGES_FILES = 'This changes files. Look at the change first.'
/** Why the user must look at a prompt whose call nobody knows completely. */
export const CALL_IS_INCOMPLETE = 'LeapMux does not know every argument of this call.'

/**
 * The main button of an entry: the approval with the menu of its other forms, or **Review…** when the entry does not
 * show everything that an approval approves.
 */
export const AttentionAllow: Component<{
  row: AttentionRow
  label: string
  /** What the entry is about. The name of **Review…** has it, because several entries can have this button. */
  title: string
  /** What the tooltip says while the approval is on. */
  hint?: string
  /** Why nobody can approve now, or `undefined`. */
  refusal?: string | undefined
  /** Why the user must see the whole text first, or `undefined` when the entry shows it. */
  review: string | undefined
  /** What the entry asks about now. The buttons wait a moment after it changes. */
  subject: string
  onAllow: (button: HTMLButtonElement) => void
  /** Opens the whole text. It resolves when the user closed it. */
  onReview: () => Promise<void>
  hasChoices: boolean
  /** The entries of the menu. */
  children: JSX.Element
}> = (props) => {
  let element: HTMLElement | undefined
  // A prompt that nobody can approve here has no whole text that would help, so it says why.
  const review = () => props.refusal === undefined
    ? props.review
    : undefined
  const hasMenu = () => props.hasChoices && review() === undefined
  // A memo, because the queue gives new objects at each change of the memory, also for the same question.
  const shown = createMemo(() => `${review() === undefined}:${props.subject}`)
  createEffect(on(shown, () => props.row.settle(), { defer: true }))
  return (
    <div ref={(div) => { element = div }} class={split} role={review() ? undefined : 'group'} aria-label={review() ? undefined : props.label}>
      {/* It stays the same element when it changes, so it keeps the focus. */}
      <AttentionButton
        id={review() ? 'review' : 'allow'}
        row={props.row}
        label={review() ? 'Review…' : props.label}
        name={review() ? `Review: ${props.title}` : undefined}
        hint={review() ?? props.hint}
        opensDialog={review() !== undefined}
        refusal={props.refusal}
        class={hasMenu()
          ? splitLabel
          : undefined}
        onPress={(button) => {
          if (review())
            props.row.review(button, props.onReview)
          else
            props.onAllow(button)
        }}
      />
      <Show when={hasMenu()}>
        <MoreChoices
          label="More Ways to Allow"
          refusal={props.refusal}
          class={css.action}
          disabled={props.row.pressed() !== undefined}
          settling={props.row.settling()}
          testId="needs-attention-allow"
          anchor={() => element}
          align="end"
          subject={props.subject}
        >
          {props.children}
        </MoreChoices>
      </Show>
    </div>
  )
}
