import type { Component } from 'solid-js'
import type { FileReview } from './fileReview'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import { createMemo, For, Show, useContext } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { getDraftSendDisabledReason, sendDraftsWithToast } from '~/components/review/draftCommentActions'
import { draftTargetPickerProps } from '~/components/review/draftTargetAgent'
import { TargetAgentPicker } from '~/components/review/TargetAgentPicker'
import { pluralize } from '~/lib/plural'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import * as styles from './ReviewCommentsBar.css'

export interface ReviewCommentsBarProps {
  review?: FileReview | undefined
  workerId: string
  workingDir?: string | undefined
  workspaceArchived?: boolean | undefined
  sinceLastReview: boolean
  onSinceLastReviewChange: (shown: boolean) => void
  onOpenDraftsDrawer?: (() => void) | undefined
  draftsDrawerOpen?: boolean | undefined
  /** The draft comments and the open side chats of this file that no line shows. */
  hiddenCards?: readonly HiddenCards[] | undefined
}

export interface HiddenCards {
  kind: 'comment' | 'side-chat'
  count: number
  /** Where they are, such as "in another version". */
  where: string
  /** Absent where nothing can open the version, as in the preview of an archived workspace. */
  onShow?: (() => void) | undefined
}

const HIDDEN_CARD_NOUNS = {
  'comment': { noun: 'comment', title: 'Show Comment' },
  'side-chat': { noun: 'side chat', title: 'Show Side Chat' },
} as const

/** Slim single-row review footer below `FileViewer`: branch review summary, Since Last Review toggle, Drafts drawer link, Target Agent Picker, and Send button. */
export const ReviewCommentsBar: Component<ReviewCommentsBarProps> = (props) => {
  const draftComments = useContext(DraftCommentsContext)

  const draftCount = () => draftComments?.draftCount() ?? 0
  const source = () => ({ workerId: props.workerId, workingDir: props.workingDir })
  const resolvedTarget = createMemo(() => draftComments?.resolvedTargetAgent(source()))
  const offlineWorkers = createMemo(() => draftComments?.offlineDraftWorkers() ?? [])

  const summaryText = () => {
    const rev = props.review
    if (!rev)
      return undefined
    const { files, viewed, unreviewedLines } = rev.summary()
    if (files === 0) {
      return rev.error?.()
        ? 'The changes of this branch are unavailable.'
        : 'This branch changes no files.'
    }
    return viewed === files
      ? 'You viewed every changed file.'
      : `${pluralize(unreviewedLines, 'unreviewed line')} across ${pluralize(files - viewed, 'file')}`
  }

  const sendRefusal = createMemo<string | undefined>(() =>
    getDraftSendDisabledReason({
      workspaceArchived: props.workspaceArchived,
      drafts: draftComments?.allDrafts() ?? [],
      resolvedTarget: resolvedTarget(),
      offlineWorkers: offlineWorkers(),
    }),
  )

  async function send() {
    const target = resolvedTarget()
    if (!draftComments || !target || sendRefusal() || draftComments.sending())
      return
    await sendDraftsWithToast(draftComments, target)
  }

  return (
    <section class={styles.bar} aria-label="Draft review footer" data-testid="review-comments-bar">
      <div class={styles.footer}>
        <Show when={summaryText()}>
          {text => <ClippedText text={text()} class={styles.summary} testId="review-summary" />}
        </Show>
        <div class={styles.controls}>
          <For each={props.hiddenCards}>
            {hidden => (
              <span class={styles.hiddenCards} data-testid={`review-hidden-${hidden.kind}s`}>
                <span>{`${pluralize(hidden.count, HIDDEN_CARD_NOUNS[hidden.kind].noun)} ${hidden.where}`}</span>
                <Show when={hidden.onShow}>
                  {show => <button type="button" class="outline small" aria-label={HIDDEN_CARD_NOUNS[hidden.kind].title} data-testid={`review-show-${hidden.kind}`} onClick={() => show()()}>Show</button>}
                </Show>
              </span>
            )}
          </For>
          <Show when={props.review?.state() === 'changed'}>
            <Tooltip text={props.review!.disabledReason() ?? 'Show what changed since you viewed this file.'}>
              <button
                type="button"
                class={`outline small ${styles.toggle}`}
                aria-pressed={props.sinceLastReview}
                disabled={props.review!.disabledReason() !== undefined}
                data-testid="review-since-last"
                onClick={() => props.onSinceLastReviewChange(!props.sinceLastReview)}
              >
                Since Last Review
              </button>
            </Tooltip>
          </Show>
          <Show when={draftCount() > 0 && props.onOpenDraftsDrawer}>
            <Tooltip text="Open Draft Comments Drawer">
              <button
                type="button"
                class={`outline small ${styles.draftsButton}`}
                aria-expanded={props.draftsDrawerOpen === true}
                data-testid="review-open-drafts"
                onClick={() => props.onOpenDraftsDrawer?.()}
              >
                <span>{`Drafts (${draftCount()})`}</span>
                <Icon icon={ChevronUp} size="xs" />
              </button>
            </Tooltip>
          </Show>
          <Show when={draftCount() > 0}>
            <TargetAgentPicker
              {...draftTargetPickerProps(draftComments, source, () => undefined)}
              disabled={props.workspaceArchived || draftComments?.sending()}
              testId="review-target-agent"
            />
            <Tooltip text={sendRefusal() ?? `Send to ${resolvedTarget()?.title}`}>
              <button
                type="button"
                class="small"
                aria-busy={draftComments?.sending()}
                disabled={sendRefusal() !== undefined || draftComments?.sending()}
                data-testid="review-send"
                onClick={() => void send()}
              >
                {`Send ${pluralize(draftCount(), 'Comment')}`}
              </button>
            </Tooltip>
          </Show>
        </div>
      </div>
    </section>
  )
}
