import type { Component } from 'solid-js'
import type { FileReview } from './fileReview'
import type { FileDiffBase, FileViewMode } from '~/stores/tab.types'
import { createSignal, Show } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import * as styles from './DiffModeToolbar.css'

export interface DiffModeToolbarProps {
  mode: FileViewMode
  diffBase?: FileDiffBase
  hasStagedAndUnstaged?: boolean
  /**
   * Whether the viewer can start a diff or has one selected. Base, HEAD, and
   * Working stay visible so they can navigate between revisions.
   */
  diffAvailable?: boolean
  onModeChange: (mode: FileViewMode) => void
  onDiffBaseChange?: (base: FileDiffBase) => void
  /** Adds the review controls, when the branch changes the file. */
  review?: FileReview | undefined
  /** Whether the view shows the file as it is on the disk, which **Mark Viewed** requires. */
  showsPresentFile: () => Promise<boolean>
}

/** The review state of a file, and the checkbox that changes it. */
const ReviewControls: Component<{ review: FileReview, showsPresentFile: () => Promise<boolean> }> = (props) => {
  // The answer of the Worker can take a moment, so the checkbox shows the choice until then.
  const [pending, setPending] = createSignal<boolean>()
  const viewed = () => props.review.state() === 'viewed'

  async function setViewed(next: boolean) {
    setPending(next)
    try {
      if (next && !await props.showsPresentFile())
        throw new Error('The file changed. Look at it again, and then mark it.')
      await props.review.setViewed(next)
    }
    catch (error) {
      showWarnToast(next
        ? 'Cannot mark the file as viewed'
        : 'Cannot remove the mark of the file', error)
    }
    finally {
      setPending(undefined)
    }
  }

  return (
    <>
      <Show when={props.review.state() === 'changed'}>
        <span class="badge compact" data-variant="warning" data-testid="review-changed">Changed since last review</span>
      </Show>
      <Tooltip text={props.review.disabledReason()}>
        <label class={styles.markViewed}>
          <input
            type="checkbox"
            checked={pending() ?? viewed()}
            disabled={props.review.disabledReason() !== undefined || pending() !== undefined}
            data-testid="review-mark-viewed"
            onChange={event => void setViewed(event.currentTarget.checked)}
          />
          Mark Viewed
        </label>
      </Tooltip>
    </>
  )
}

export const DiffModeToolbar: Component<DiffModeToolbarProps> = (props) => {
  const btn = (label: string, mode: FileViewMode, testId?: string) => (
    <button
      type="button"
      class={`${styles.toolbarButton}${props.mode === mode
        ? ` ${styles.toolbarButtonActive}`
        : ''}`}
      onClick={() => props.onModeChange(mode)}
      data-testid={testId}
    >
      {label}
    </button>
  )

  return (
    <div class={styles.toolbarWrapper}>
      <div class={styles.toolbar} data-testid="diff-mode-toolbar">
        {btn('Base', 'merge-base', 'diff-mode-base')}
        {btn('HEAD', 'head', 'diff-mode-head')}
        {btn('Working', 'working', 'diff-mode-working')}
        <Show when={props.diffAvailable}>
          {btn('Unified', 'unified-diff', 'diff-mode-unified')}
          {btn('Split', 'split-diff', 'diff-mode-split')}
        </Show>
        <Show when={props.diffAvailable && props.hasStagedAndUnstaged}>
          <div class={styles.separator} />
          <button
            type="button"
            class={`${styles.toolbarButton}${props.diffBase === 'head-vs-working'
              ? ` ${styles.toolbarButtonActive}`
              : ''}`}
            onClick={() => props.onDiffBaseChange?.('head-vs-working')}
          >
            vs Working
          </button>
          <button
            type="button"
            class={`${styles.toolbarButton}${props.diffBase === 'head-vs-staged'
              ? ` ${styles.toolbarButtonActive}`
              : ''}`}
            onClick={() => props.onDiffBaseChange?.('head-vs-staged')}
          >
            vs Staged
          </button>
        </Show>
      </div>
      <Show when={props.review?.change()
        ? props.review
        : undefined}
      >
        {review => <ReviewControls review={review()} showsPresentFile={props.showsPresentFile} />}
      </Show>
    </div>
  )
}
