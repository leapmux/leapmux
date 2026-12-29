import type { Component } from 'solid-js'
import type { FileReview, NewFileComment } from './fileReview'
import type { AgentSelectionDestination } from '~/components/common/selectionDestination'
import { createEffect, createSignal, For, on, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import { reviewCommentLines } from '~/lib/reviewMessage'
import * as styles from './ReviewCommentsBar.css'

export interface ReviewCommentsBarProps {
  review: FileReview
  /** The agent that gets the comments. */
  destination: AgentSelectionDestination | undefined
  sinceLastReview: boolean
  onSinceLastReviewChange: (shown: boolean) => void
  /** The selected lines that the user comments on. The text of the comment stays here. */
  newComment: Omit<NewFileComment, 'body'> | undefined
  onNewCommentClose: () => void
}

/** The review of a branch, below the file that the viewer shows: the drafts on this file, and what is left to do. */
export const ReviewCommentsBar: Component<ReviewCommentsBarProps> = (props) => {
  const [body, setBody] = createSignal('')
  const [saving, setSaving] = createSignal(false)
  const [deleting, setDeleting] = createSignal<ReadonlySet<string>>(new Set())
  const [sending, setSending] = createSignal(false)
  let input: HTMLTextAreaElement | undefined

  // Other lines for a comment that the user already writes move it there, so its text stays.
  createEffect(on(() => props.newComment, comment => comment && input?.focus()))

  function closeForm() {
    setBody('')
    props.onNewCommentClose()
  }

  async function save() {
    const lines = props.newComment
    const text = body().trim()
    if (!lines || !text || saving())
      return
    setSaving(true)
    try {
      await props.review.addComment({ ...lines, body: text })
      closeForm()
    }
    catch (error) {
      showWarnToast('Cannot save the comment', error)
    }
    finally {
      setSaving(false)
    }
  }

  async function remove(id: string) {
    setDeleting(current => new Set([...current, id]))
    try {
      await props.review.deleteComment(id)
    }
    catch (error) {
      showWarnToast('Cannot delete the comment', error)
    }
    finally {
      setDeleting(current => new Set([...current].filter(other => other !== id)))
    }
  }

  async function send() {
    const to = props.destination
    if (!to || sending())
      return
    setSending(true)
    try {
      const count = await props.review.send(to)
      if (count > 0)
        showInfoToast(`Sent ${pluralize(count, 'review comment')} to ${to.title}.`)
    }
    catch (error) {
      showWarnToast('Cannot send the review comments', error)
    }
    finally {
      setSending(false)
    }
  }

  const summaryText = () => {
    const { files, viewed, unreviewedLines } = props.review.summary()
    if (files === 0) {
      return props.review.error?.()
        ? 'The changes of this branch are unavailable.'
        : 'This branch changes no files.'
    }
    return viewed === files
      ? 'You viewed every changed file.'
      : `${pluralize(unreviewedLines, 'unreviewed line')} across ${pluralize(files - viewed, 'file')}`
  }
  const sendRefusal = () => props.review.disabledReason() ?? (props.destination
    ? undefined
    : 'No agent in this workspace accepts messages.')

  return (
    <section class={styles.bar} aria-label="Branch review" data-testid="review-comments-bar">
      <Show when={props.newComment || props.review.drafts().length > 0}>
        <div class={styles.cards}>
          <Show when={props.newComment}>
            {lines => (
              <div class={styles.card} role="group" aria-label="New review comment" data-testid="review-comment-form">
                <div class={styles.cardTitle}>{`New review comment · ${reviewCommentLines(lines())}`}</div>
                <textarea
                  ref={input}
                  class={styles.commentInput}
                  aria-label="Text of the comment"
                  placeholder="Ask a question or describe a change…"
                  value={body()}
                  disabled={saving()}
                  data-testid="review-comment-input"
                  onInput={event => setBody(event.currentTarget.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                      event.preventDefault()
                      void save()
                    }
                  }}
                />
                <div class={actionsFooter}>
                  <button type="button" class="outline small" disabled={saving()} onClick={closeForm}>Cancel</button>
                  <button
                    type="button"
                    class="small"
                    disabled={saving() || !body().trim()}
                    data-testid="review-comment-save"
                    onClick={() => void save()}
                  >
                    Add Comment
                  </button>
                </div>
              </div>
            )}
          </Show>
          <For each={props.review.drafts()}>
            {(draft, index) => (
              <div class={styles.card} data-testid="review-comment-draft">
                <div class={styles.cardHeader}>
                  <span class={styles.cardTitle}>{`Draft review comment · ${reviewCommentLines(draft)}`}</span>
                  {/* One message sends every draft of the branch, also those on other files. */}
                  <Show when={index() === 0}>
                    <span class="badge compact" data-variant="secondary" data-testid="review-comment-batch">
                      {`${props.review.draftCount()} queued in batch`}
                    </span>
                  </Show>
                  <button
                    type="button"
                    class="outline small"
                    disabled={deleting().has(draft.id) || sending()}
                    data-testid="review-comment-delete"
                    onClick={() => void remove(draft.id)}
                  >
                    Delete
                  </button>
                </div>
                <p class={styles.cardBody}>{draft.body}</p>
              </div>
            )}
          </For>
        </div>
      </Show>
      <div class={styles.footer}>
        <span class={styles.summary} data-testid="review-summary">{summaryText()}</span>
        <Show when={props.review.state() === 'changed'}>
          <Tooltip text={props.review.disabledReason() ?? 'Show what changed since you viewed this file.'}>
            <button
              type="button"
              class={`outline small ${styles.toggle}`}
              aria-pressed={props.sinceLastReview}
              disabled={props.review.disabledReason() !== undefined}
              data-testid="review-since-last"
              onClick={() => props.onSinceLastReviewChange(!props.sinceLastReview)}
            >
              Since Last Review
            </button>
          </Tooltip>
        </Show>
        <Show when={props.review.draftCount() > 0}>
          <Tooltip text={sendRefusal() ?? `Send to ${props.destination?.title}`}>
            <button
              type="button"
              class="small"
              aria-busy={sending()}
              disabled={sendRefusal() !== undefined || sending()}
              data-testid="review-send"
              onClick={() => void send()}
            >
              {`Send ${pluralize(props.review.draftCount(), 'Review Comment')}`}
            </button>
          </Tooltip>
        </Show>
      </div>
    </section>
  )
}
